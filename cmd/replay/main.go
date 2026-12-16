// Command replay is the replay stand of the Go rewrite (docs/go-rewrite/replay.md): the driver that sends the same
// requests to the Kotlin and the Go backend and reports every difference, and the two small processes of the stand
// (the fake outside world and the port forwarder). deploy/replay/stand.sh brings the stand up and down.
//
//	replay run   -stand DIR [-only REGEXP] [-settle 65s] [-skip-db]   run the scenarios, write the report
//	replay bench -stand DIR [-rounds 50] [-warmup 10] [-c 8]          latency of the main routes on both sides
//	replay smoke -stand DIR -url URL [-isu N]                       the smoke checks of one backend (rehearsal)
//	replay list                                                     the scenarios
//	replay keys -dir DIR                                            the stand CA, certificate and realm key
//	replay identity-key                                             a CONNECTIONS_IDENTITY_KEY for the stand
//	replay fake -state DIR                                          the fake outside world (in the stand)
//	replay fwd LISTEN=TARGET...                                     the port forwarder (in the stand)
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
	_ "github.com/alllexey-dev/itmo-widgets-backend/internal/replay/scenarios"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	code := 0
	switch os.Args[1] {
	case "run":
		code, err = run(ctx, os.Args[2:])
	case "bench":
		err = bench(ctx, os.Args[2:])
	case "smoke":
		code, err = smoke(os.Args[2:])
	case "list":
		for _, s := range replay.Scenarios(nil) {
			fmt.Println(s.Name)
		}
	case "keys":
		fs := flag.NewFlagSet("keys", flag.ExitOnError)
		dir := fs.String("dir", "", "the state directory")
		_ = fs.Parse(os.Args[2:])
		if err = stand.MakeKeys(*dir); err == nil {
			err = stand.MakeFirebaseKey(*dir)
		}
	case "identity-key":
		var k string
		k, err = stand.IdentityKey()
		fmt.Println(k)
	case "fake":
		err = runFake(ctx, os.Args[2:])
	case "fwd":
		err = forward(ctx, os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "replay:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: replay run|bench|list|keys|identity-key|fake|fwd ... (see docs/go-rewrite/replay.md)")
	os.Exit(2)
}

// root is the repository root: the nearest directory up from here with go.mod.
func root() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod above the working directory")
		}
		dir = parent
	}
}

func standFlag(fs *flag.FlagSet) *string {
	return fs.String("stand", os.Getenv("REPLAY_STATE"), "the stand's state directory (deploy/replay/stand.sh prints it)")
}

func run(ctx context.Context, args []string) (int, error) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dir := standFlag(fs)
	only := fs.String("only", "", "run only the scenarios whose name matches this regular expression")
	settle := fs.Duration("settle", 0, "wait this long before reading the databases (over 1m also compares stats_daily)")
	skipDB := fs.Bool("skip-db", false, "do not compare the databases")
	out := fs.String("out", "", "the report directory (default: <stand>/reports/<time>)")
	_ = fs.Parse(args)
	st, err := stand.Load(*dir)
	if err != nil {
		return 0, err
	}
	rt, err := root()
	if err != nil {
		return 0, err
	}
	opt := replay.Options{Stand: st, Root: rt, Settle: *settle, SkipDB: *skipDB, Out: *out}
	if *only != "" {
		if opt.Only, err = regexp.Compile(*only); err != nil {
			return 0, err
		}
	}
	if opt.Out == "" {
		opt.Out = filepath.Join(st.Dir, stand.ReportsDir, time.Now().Format("20060102-150405"))
	}
	r, err := replay.NewRunner(opt)
	if err != nil {
		return 0, err
	}
	runErr := r.Run(ctx)
	rep := r.Report()
	if err := rep.Write(opt.Out); err != nil {
		return 0, err
	}
	latest := filepath.Join(st.Dir, stand.ReportsDir, "latest")
	_ = os.Remove(latest)
	_ = os.Symlink(opt.Out, latest)
	fmt.Print(rep.Summary())
	fmt.Printf("report: %s\n", filepath.Join(opt.Out, "report.md"))
	if runErr != nil {
		return 0, runErr
	}
	if rep.Failed() {
		return 1, nil
	}
	return 0, nil
}

func bench(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	dir := standFlag(fs)
	rounds := fs.Int("rounds", 50, "measured rounds per route and phase")
	warmup := fs.Int("warmup", 10, "warm-up rounds per side")
	conc := fs.Int("c", 8, "workers of the concurrent phase")
	_ = fs.Parse(args)
	st, err := stand.Load(*dir)
	if err != nil {
		return err
	}
	rt, err := root()
	if err != nil {
		return err
	}
	r, err := replay.NewRunner(replay.Options{Stand: st, Root: rt})
	if err != nil {
		return err
	}
	memBefore := dockerStats(st)
	table, err := r.Bench(ctx, replay.BenchOptions{Rounds: *rounds, Warmup: *warmup, Concurrency: *conc})
	if err != nil {
		return err
	}
	fmt.Print(table)
	fmt.Printf("\nMemory before the bench:\n%s\nMemory after the bench:\n%s", memBefore, dockerStats(st))
	return nil
}

func smoke(args []string) (int, error) {
	fs := flag.NewFlagSet("smoke", flag.ExitOnError)
	dir := standFlag(fs)
	url := fs.String("url", "", "the backend")
	isu := fs.Int("isu", 399001, "the made-up ISU number the checks sign in as")
	seen := fs.String("seen", "", "comma-separated ISU numbers signed in before, whose profiles must be readable")
	_ = fs.Parse(args)
	var earlier []int
	for _, f := range strings.FieldsFunc(*seen, func(r rune) bool { return r == ',' }) {
		var n int
		if _, err := fmt.Sscan(f, &n); err != nil {
			return 0, fmt.Errorf("-seen: %w", err)
		}
		earlier = append(earlier, n)
	}
	key, err := stand.ReadRealmKey(*dir)
	if err != nil {
		return 0, err
	}
	lines, ok := replay.Smoke(*url, &stand.Realm{Key: key}, *isu, earlier)
	for _, l := range lines {
		fmt.Println(l)
	}
	if !ok {
		return 1, nil
	}
	return 0, nil
}

func dockerStats(st *stand.Stand) string {
	var names []string
	for _, s := range []string{"kotlin", "go"} {
		names = append(names, st.Project()+"-"+s+"-1")
	}
	args := append([]string{"stats", "--no-stream", "--format", "{{.Name}}\t{{.MemUsage}}\t{{.CPUPerc}}"}, names...)
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		return "docker stats: " + err.Error() + "\n"
	}
	return string(out)
}

func runFake(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("fake", flag.ExitOnError)
	dir := fs.String("state", "/state", "the state directory with the certificate and the realm key")
	control := fs.String("control", ":8081", "the control API address")
	_ = fs.Parse(args)
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	key, err := stand.ReadRealmKey(*dir)
	if err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(*dir, stand.LeafCertFile), filepath.Join(*dir, stand.LeafKeyFile))
	if err != nil {
		return err
	}
	srv := &fake.Server{Realm: &stand.Realm{Key: key}, Log: log}
	log.Info("fake outside world up", "hosts", strings.Join(stand.Hosts, ","))
	return srv.Run(ctx, cert, *control)
}

func forward(ctx context.Context, args []string) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	errs := make(chan error, len(args))
	for _, a := range args {
		listen, target, ok := strings.Cut(a, "=")
		if !ok {
			return fmt.Errorf("fwd: %q is not LISTEN=TARGET", a)
		}
		go func() { errs <- stand.Forward(ctx, log, listen, target) }()
		log.Info("forwarding", "listen", listen, "target", target)
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-errs:
		return err
	}
}
