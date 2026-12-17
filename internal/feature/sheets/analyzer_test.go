package sheets

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

const analyzerSheet = "1AbcSyntheticSheetId_-9"

var analyzerFP = strings.Repeat("a", 64)

// analyzerServer is an in-process unix socket server that answers each connection with reply.
type analyzerServer struct {
	path     string
	mu       sync.Mutex
	requests []string
	reply    func(conn net.Conn)
	logs     bytes.Buffer
}

func answer(line string) func(net.Conn) {
	return func(c net.Conn) { _, _ = c.Write([]byte(line + "\n")) }
}

func newAnalyzerServer(t *testing.T) *analyzerServer {
	// macOS limits a socket path to about 100 bytes, so the directory stays under /tmp.
	dir, err := os.MkdirTemp("/tmp", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &analyzerServer{path: filepath.Join(dir, "a.sock"),
		reply: answer(`{"version":1,"status":"ok","fingerprint":"` + analyzerFP + `"}`)}
	l, err := net.Listen("unix", s.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				s.mu.Lock()
				s.requests = append(s.requests, strings.TrimSuffix(line, "\n"))
				reply := s.reply
				s.mu.Unlock()
				reply(c)
			}()
		}
	}()
	return s
}

func (s *analyzerServer) setReply(reply func(net.Conn)) {
	s.mu.Lock()
	s.reply = reply
	s.mu.Unlock()
}

func (s *analyzerServer) client(fingerprintTimeout time.Duration) *socketAnalyzer {
	return &socketAnalyzer{path: s.path, fingerprintTimeout: fingerprintTimeout, analyzeTimeout: 5 * time.Second,
		log: slog.New(slog.NewTextHandler(&s.logs, nil))}
}

func TestFingerprintRequestIsOneJSONLineAndAnswerCarriesFingerprintOnly(t *testing.T) {
	s := newAnalyzerServer(t)
	result := s.client(5*time.Second).Call(context.Background(), OpFingerprint, analyzerSheet)

	if result.Failure != "" || result.Fingerprint != analyzerFP || result.Rule != nil {
		t.Fatalf("result %+v", result)
	}
	if len(s.requests) != 1 || s.requests[0] != `{"version":1,"op":"fingerprint","sheet_id":"`+analyzerSheet+`"}` {
		t.Errorf("requests %q", s.requests)
	}
}

func TestAnalysisReturnsTheRuleAndLogsNeitherSheetNorRule(t *testing.T) {
	s := newAnalyzerServer(t)
	s.setReply(answer(`{"version":1,"status":"ok","fingerprint":"` + analyzerFP + `","rule":{"summary":"секретная сводка"}}`))

	result := s.client(5*time.Second).Call(context.Background(), OpAnalyze, analyzerSheet)

	if result.Failure != "" || result.Rule.get("summary").str != "секретная сводка" {
		t.Fatalf("result %+v", result)
	}
	var request map[string]any
	if err := json.Unmarshal([]byte(s.requests[0]), &request); err != nil || request["op"] != "analyze" {
		t.Errorf("request %q", s.requests[0])
	}
	logs := s.logs.String()
	if !strings.Contains(logs, `msg="Sheet analyzer" op=analyze status=ok code=null durationMs=`) {
		t.Errorf("logs %s", logs)
	}
	if strings.Contains(logs, analyzerSheet) || strings.Contains(logs, "сводка") {
		t.Errorf("logs carry the sheet or the rule: %s", logs)
	}
}

func TestEveryAnalyzerFailureStatusMapsToItsOwnCode(t *testing.T) {
	s := newAnalyzerServer(t)
	for _, status := range analyzerFailures {
		s.setReply(answer(`{"version":1,"status":"` + status + `","code":"short-code"}`))
		if got := s.client(5*time.Second).Call(context.Background(), OpAnalyze, analyzerSheet); got.Failure != status {
			t.Errorf("%s: got %+v", status, got)
		}
	}
	if !strings.Contains(s.logs.String(), "op=analyze status=busy code=short-code") {
		t.Errorf("logs %s", s.logs.String())
	}
}

func TestBrokenAnswerIsAProtocolFailure(t *testing.T) {
	s := newAnalyzerServer(t)
	for _, a := range []string{
		`{"version":2,"status":"ok","fingerprint":"` + analyzerFP + `"}`,
		`{"status":"ok","fingerprint":"` + analyzerFP + `"}`,
		`{"version":1.5,"status":"ok","fingerprint":"` + analyzerFP + `"}`,
		`{"version":1,"status":"exploded"}`,
		`{"version":1,"status":"ok"}`,
		`{"version":1,"status":"ok","fingerprint":"ABC"}`,
		`{"version":1,"status":"ok","fingerprint":"` + analyzerFP + `","rule":[1]}`,
		`{"version":1,"status":"ok","fingerprint":"` + analyzerFP + `"}x`,
		`not json`,
		`{"version":1,"status":"ok","status":"closed","fingerprint":"` + analyzerFP + `"}`,
		`[]`,
	} {
		s.setReply(answer(a))
		if got := s.client(5*time.Second).Call(context.Background(), OpAnalyze, analyzerSheet); got.Failure != statusProtocol {
			t.Errorf("%s: got %+v", a, got)
		}
	}
}

func TestAnswerWithoutNewlineOrOverTheLimitIsAProtocolFailure(t *testing.T) {
	s := newAnalyzerServer(t)
	s.setReply(func(c net.Conn) { _, _ = c.Write([]byte(`{"version":1,"status":"busy"}`)) })
	if got := s.client(5*time.Second).Call(context.Background(), OpFingerprint, analyzerSheet); got.Failure != statusProtocol {
		t.Errorf("no newline: %+v", got)
	}
	s.setReply(answer(`{"version":1,"status":"ok","fingerprint":"` + analyzerFP + `","rule":{"x":"` +
		strings.Repeat("a", maxResponseBytes) + `"}}`))
	if got := s.client(5*time.Second).Call(context.Background(), OpAnalyze, analyzerSheet); got.Failure != statusProtocol {
		t.Errorf("over the limit: %+v", got)
	}
}

func TestSilentAnalyzerTimesOutWithTheTimeoutOfTheOperation(t *testing.T) {
	s := newAnalyzerServer(t)
	s.setReply(func(net.Conn) { time.Sleep(2 * time.Second) })
	started := time.Now()
	if got := s.client(200*time.Millisecond).Call(context.Background(), OpFingerprint, analyzerSheet); got.Failure != statusTimeout {
		t.Errorf("got %+v", got)
	}
	if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
		t.Errorf("took %s", elapsed)
	}
}

func TestNoSocketIsUnavailable(t *testing.T) {
	s := newAnalyzerServer(t)
	missing := &socketAnalyzer{path: filepath.Join(filepath.Dir(s.path), "missing.sock"), fingerprintTimeout: time.Second,
		analyzeTimeout: time.Second, log: slog.New(slog.NewTextHandler(&s.logs, nil))}
	if got := missing.Call(context.Background(), OpAnalyze, analyzerSheet); got.Failure != statusUnavailable {
		t.Errorf("got %+v", got)
	}
}

func TestAnalyzerIsNeverCalledInsideATransaction(t *testing.T) {
	s := newAnalyzerServer(t)
	d := pgtest.New(t)
	var got Result
	if err := d.InTx(context.Background(), func(ctx context.Context) error {
		got = s.client(5*time.Second).Call(ctx, OpFingerprint, analyzerSheet)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got.Failure != statusProtocol || len(s.requests) != 0 {
		t.Errorf("got %+v, requests %q", got, s.requests)
	}
}
