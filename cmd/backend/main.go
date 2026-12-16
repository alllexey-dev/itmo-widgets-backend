// Command backend is ITMO.Widgets Backend: the configuration from the environment, JSON logs to stdout, and the app
// until SIGTERM or SIGINT. It exits 0 after a clean shutdown and 1 when the configuration is invalid, the port is
// taken, or the schema does not match this binary.
//
// `backend healthcheck [-health]` is the probe of a container's healthcheck (the image has no shell tools): it asks
// the instance on this host, GET http://127.0.0.1:${SERVER_PORT:-8080}/api/ready (with -health /api/health, which is
// 200 only on the active instance), and exits 0 on 200, 1 otherwise. It reads no configuration but the port.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/app"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/health"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(os.Args[2:], os.Getenv("SERVER_PORT"), os.Stderr))
	}
	os.Exit(run())
}

// probeTimeout bounds the whole probe; /api/ready itself pings the database within 2 s.
const probeTimeout = 5 * time.Second

// healthcheck probes the local instance; port is SERVER_PORT ("" is 8080).
func healthcheck(args []string, port string, stderr io.Writer) int {
	flags := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	flags.SetOutput(stderr)
	active := flags.Bool("health", false, "probe /api/health (the active instance) instead of /api/ready")
	if err := flags.Parse(args); err != nil {
		return 1
	}
	if port == "" {
		port = "8080"
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		fmt.Fprintln(stderr, "healthcheck: SERVER_PORT must be a port")
		return 1
	}
	path := health.ReadyPath
	if *active {
		path = health.HealthPath
	}
	client := &http.Client{Timeout: probeTimeout}
	resp, err := client.Get("http://127.0.0.1:" + port + path)
	if err != nil {
		fmt.Fprintln(stderr, "healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(stderr, "healthcheck:", path, "answered", resp.StatusCode)
		return 1
	}
	return 0
}

func run() int {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)

	// The error names the variables and the rule they break, never a value.
	cfg, err := config.FromEnv()
	if err != nil {
		log.Error("invalid configuration", "error", err.Error())
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		stop() // a second signal kills the process at once
	}()

	a, err := app.New(ctx, cfg, app.Options{Log: log})
	if err != nil {
		log.Error("startup failed", "error", err.Error())
		return 1
	}
	if err := a.Run(ctx); err != nil {
		log.Error("backend stopped with an error", "error", err.Error())
		return 1
	}
	return 0
}
