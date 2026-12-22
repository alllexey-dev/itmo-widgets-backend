package summary

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// hostService answers one connection after another with the given lines and hands over the requests.
func hostService(t *testing.T, answers ...string) (string, <-chan string) {
	t.Helper()
	// macOS limits a socket path to about 100 bytes, so the directory stays under /tmp.
	dir, err := os.MkdirTemp("/tmp", "sum")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	requests := make(chan string, len(answers))
	go func() {
		for _, answer := range answers {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			requests <- line
			_, _ = c.Write([]byte(answer + "\n"))
			_ = c.Close()
		}
	}()
	return socket, requests
}

func hostClient(socket string) *Host {
	return NewHost(config.AISummary{Socket: socket, HostTimeout: 5 * time.Second})
}

func TestTheHostIsAskedForACompletionAndNamesTheModel(t *testing.T) {
	socket, requests := hostService(t, `{"version":1,"status":"ok","model":"gpt-synthetic","text":"{\"a\":1}"}`)

	resp, err := hostClient(socket).Generate(context.Background(), "", testRequest())

	if err != nil || resp.Model != "gpt-synthetic" || len(resp.Candidates) != 1 || resp.Candidates[0].Text != `{"a":1}` ||
		*resp.Candidates[0].FinishReason != "STOP" {
		t.Fatalf("%+v %v", resp, err)
	}
	var request map[string]any
	if err := json.Unmarshal([]byte(<-requests), &request); err != nil {
		t.Fatal(err)
	}
	system, _ := request["system"].(string)
	if len(request) != 4 || request["version"] != 1.0 || request["op"] != "complete" || request["input"] != testUser ||
		!strings.HasPrefix(system, testSystem) || !strings.HasSuffix(system, testSchema) {
		t.Fatalf("request %v", request)
	}
}

func TestEveryAnswerOfTheHostThatIsNoTextIsABoundedFailure(t *testing.T) {
	for _, c := range []struct{ answer, want string }{
		{`{"version":1,"status":"model_failed","code":"cli_limit"}`, "RATE_LIMITED cli_limit"},
		{`{"version":1,"status":"model_failed","code":"cli_auth"}`, "AUTH cli_auth"},
		{`{"version":1,"status":"model_failed","code":"cli_error"}`, "HOST model_failed cli_error"},
		{`{"version":1,"status":"busy"}`, "HOST busy"},
		{`{"version":1,"status":"busy","code":"a synthetic long story"}`, "HOST busy"},
		{`{"version":1,"status":"no such status"}`, "HOST protocol"},
		{`{"version":2,"status":"ok","text":"{}"}`, "HOST protocol"},
		{`{"version":1,"status":"ok"}`, "HOST protocol"},
		{`not json`, "HOST protocol"},
	} {
		socket, _ := hostService(t, c.answer)
		_, err := hostClient(socket).Generate(context.Background(), "", testRequest())
		if f := failureOf(t, err); f.Summary() != c.want {
			t.Errorf("%s: %q, want %q", c.answer, f.Summary(), c.want)
		}
	}
	_, err := hostClient("/tmp/no-such-summary.sock").Generate(context.Background(), "", testRequest())
	if f := failureOf(t, err); f.Summary() != "HOST unavailable" {
		t.Errorf("no socket: %q", f.Summary())
	}
}

func TestTheHostIsNeverAskedInsideATransaction(t *testing.T) {
	d := pgtest.New(t)
	err := d.InTx(context.Background(), func(ctx context.Context) error {
		_, err := hostClient("/tmp/no-such-summary.sock").Generate(ctx, "", testRequest())
		return err
	})
	if !errors.Is(err, ErrInTransaction) {
		t.Fatal(err)
	}
}

func TestTheHostNeedsAnAbsoluteSocketPath(t *testing.T) {
	for socket, want := range map[string]string{"": "AI_SUMMARY_SOCKET is not an absolute path", "a.sock": "AI_SUMMARY_SOCKET is not an absolute path", "/run/a.sock": ""} {
		eq(t, socket, checkHost(config.AISummary{Socket: socket}), want)
	}
}

func TestAProviderWithoutAKeyRunsWithoutOneAndLeavesTheGeminiKeyAlone(t *testing.T) {
	h := newHarness(t)
	h.creds = &fakeCredentials{clock: h.clock}
	cfg := testConfig(true)
	cfg.Provider, cfg.Model, cfg.Socket = "host", "", "/run/synthetic.sock"
	h.module = h.build(cfg, nil)
	h.teachers([2]int{teacherA, 7}, [2]int{teacherB, 5})
	h.ai.answers[teacherA] = func() (Response, error) {
		resp := validAnswer("STOP", "")
		resp.Model = "gpt-synthetic"
		return resp, nil
	}
	h.ai.answers[teacherB] = func() (Response, error) {
		return Response{}, &Failure{Category: FailAuth, Reason: "cli_auth"}
	}

	h.run()

	eq(t, "calls", h.ai.calls, []int{teacherA, teacherB})
	eq(t, "keys", h.ai.keys, []string{"", ""})
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "READY", teacherB: "PENDING"})
	eq(t, "model", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1 AND model = 'gpt-synthetic'`, teacherA), 1)
	st := h.state()
	eq(t, "outcome", outcomeOf(st), wire.SummaryRunOutcomeAuthFailed)
	eq(t, "error", *st.LastError, "AUTH cli_auth")
	key, _ := h.creds.State(h.ctx, geminiKey)
	if key.Present || key.LastError != nil || key.LastUsedAt != nil {
		t.Fatalf("key = %+v", key)
	}
	if p := h.module.Admin().Provider(); p.Name != "host" || p.Key != "" || p.Model != "" {
		t.Fatalf("provider = %+v", p)
	}
}
