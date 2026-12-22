package summary

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// Built from parts, so a search for leaked keys stays empty.
var testKey = "AIza" + strings.Repeat("0", 35)

const (
	testModel  = "gemini-test-model"
	testSystem = "Синтетическая системная инструкция"
	testUser   = "Синтетический текст отзывов"
	testSchema = `{"type": "OBJECT", "properties": {"a": {"type": "INTEGER"}}}`
	okBody     = `{"candidates": [{"content": {"parts": [{"text": "{}"}]}, "finishReason": "STOP"}]}`
)

type geminiReply struct {
	status int
	body   string
	delay  time.Duration
}

type geminiSeen struct {
	method, url, apiKey, userAgent, contentType, accept, body string
}

// fakeProxy plays the egress proxy: for an http:// target the client sends the absolute URL to it, so the test sees
// the Gemini host without any network or DNS.
type fakeProxy struct {
	mu    sync.Mutex
	reply geminiReply
	seen  []geminiSeen
}

func (p *fakeProxy) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.seen = append(p.seen, geminiSeen{r.Method, r.URL.String(), r.Header.Get("x-goog-api-key"), r.Header.Get("User-Agent"),
			r.Header.Get("Content-Type"), r.Header.Get("Accept"), string(body)})
		reply := p.reply
		p.mu.Unlock()
		if reply.delay > 0 {
			select {
			case <-time.After(reply.delay):
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(reply.status)
		_, _ = w.Write([]byte(reply.body))
	})
}

func (p *fakeProxy) set(r geminiReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reply = r
}

func (p *fakeProxy) last() geminiSeen {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[len(p.seen)-1]
}

func newProxy(t *testing.T) (*fakeProxy, int) {
	p := &fakeProxy{reply: geminiReply{status: 200, body: okBody}}
	server := httptest.NewServer(p.handler())
	t.Cleanup(server.Close)
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return p, n
}

func geminiConfig(proxyPort int, thinking *int) config.AISummary {
	return config.AISummary{
		Enabled: true, Provider: "gemini", Model: testModel, BaseURL: "http://generativelanguage.test",
		ProxyHost: "127.0.0.1", ProxyPort: proxyPort, DailyRequestBudget: 10, Temperature: 0.2, MaxOutputTokens: 2048,
		ThinkingBudget: thinking, ConnectTimeout: 2 * time.Second, RequestTimeout: 500 * time.Millisecond,
	}
}

func geminiClient(t *testing.T, proxyPort int, thinking *int) *Gemini {
	t.Helper()
	g, err := NewGemini(geminiConfig(proxyPort, thinking))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func testRequest() Request {
	return Request{SystemInstruction: testSystem, UserText: testUser, ResponseSchema: json.RawMessage(testSchema)}
}

func geminiError(code int, status, reason string) string {
	details := []any{}
	if reason != "" {
		details = append(details, map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason})
	}
	data, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": code, "message": "synthetic upstream message", "status": status, "details": details,
	}})
	return string(data)
}

func failureOf(t *testing.T, err error) *Failure {
	t.Helper()
	f, ok := err.(*Failure)
	if !ok {
		t.Fatalf("error = %v, want a *Failure", err)
	}
	return f
}

func TestTheRequestGoesThroughTheProxyWithTheKeyOnlyInItsHeader(t *testing.T) {
	p, port := newProxy(t)
	if _, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest()); err != nil {
		t.Fatal(err)
	}
	seen := p.last()
	if seen.method != "POST" || seen.url != "http://generativelanguage.test/v1beta/models/"+testModel+":generateContent" {
		t.Fatalf("request = %s %s", seen.method, seen.url)
	}
	if strings.Contains(seen.url, testKey) || seen.apiKey != testKey || seen.contentType != "application/json" ||
		seen.accept != "application/json" || seen.userAgent != GeminiUserAgent {
		t.Fatalf("headers = %+v", seen)
	}
}

func TestTheBodyCarriesTheInstructionOneUserPartAndTheGenerationConfig(t *testing.T) {
	p, port := newProxy(t)
	if _, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest()); err != nil {
		t.Fatal(err)
	}
	var body struct {
		SystemInstruction struct{ Parts []struct{ Text string } } `json:"systemInstruction"`
		Contents          []struct {
			Role  string
			Parts []struct{ Text string }
		} `json:"contents"`
		GenerationConfig map[string]json.RawMessage `json:"generationConfig"`
	}
	if err := json.Unmarshal([]byte(p.last().body), &body); err != nil {
		t.Fatal(err)
	}
	if body.SystemInstruction.Parts[0].Text != testSystem || len(body.Contents) != 1 || body.Contents[0].Role != "user" ||
		len(body.Contents[0].Parts) != 1 || body.Contents[0].Parts[0].Text != testUser {
		t.Fatalf("body = %s", p.last().body)
	}
	g := body.GenerationConfig
	var schema, want any
	_ = json.Unmarshal(g["responseSchema"], &schema)
	_ = json.Unmarshal([]byte(testSchema), &want)
	if string(g["responseMimeType"]) != `"application/json"` || !reflect.DeepEqual(schema, want) ||
		string(g["temperature"]) != "0.2" || string(g["maxOutputTokens"]) != "2048" {
		t.Fatalf("generation config = %s", p.last().body)
	}
	if _, ok := g["thinkingConfig"]; ok {
		t.Fatal("thinking config without a budget")
	}

	if _, err := geminiClient(t, port, ptr(0)).Generate(context.Background(), testKey, testRequest()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.last().body, `"thinkingConfig":{"thinkingBudget":0}`) {
		t.Fatalf("body = %s", p.last().body)
	}
}

func TestASuccessfulAnswerDropsThoughtPartsAndKeepsTheFinishReasonAndTokenCounts(t *testing.T) {
	p, port := newProxy(t)
	p.set(geminiReply{status: 200, body: `
		{"candidates": [{"content": {"role": "model", "parts": [
			{"text": "internal reasoning", "thought": true}, {"text": "{\"a\":"}, {"text": "1}"}]},
		  "finishReason": "STOP", "index": 0, "safetyRatings": []}],
		 "usageMetadata": {"promptTokenCount": 1050, "candidatesTokenCount": 349, "thoughtsTokenCount": 12, "totalTokenCount": 1411},
		 "modelVersion": "synthetic", "responseId": "synthetic"}`})
	got, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := Response{Candidates: []Candidate{{FinishReason: ptr("STOP"), Text: `{"a":1}`}}, PromptTokens: ptr(1050), OutputTokens: ptr(349), ThoughtsTokens: ptr(12)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %#v", got)
	}
}

func TestABlockedPromptHasABlockReasonAndNoCandidates(t *testing.T) {
	p, port := newProxy(t)
	p.set(geminiReply{status: 200, body: `{"promptFeedback": {"blockReason": "SAFETY"}, "usageMetadata": {"promptTokenCount": 10}}`})
	got, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
	if err != nil || !reflect.DeepEqual(got, Response{BlockReason: ptr("SAFETY"), PromptTokens: ptr(10)}) {
		t.Fatalf("response = %v, %v", got, err)
	}
}

func TestErrorStatusesMapToBoundedCategories(t *testing.T) {
	p, port := newProxy(t)
	for _, c := range []struct {
		reply geminiReply
		want  string
	}{
		{geminiReply{status: 429, body: geminiError(429, "RESOURCE_EXHAUSTED", "RATE_LIMIT_EXCEEDED")}, "RATE_LIMITED 429"},
		{geminiReply{status: 403, body: geminiError(403, "PERMISSION_DENIED", "PERMISSION_DENIED")}, "AUTH 403"},
		{geminiReply{status: 401}, "AUTH 401"},
		{geminiReply{status: 400, body: geminiError(400, "INVALID_ARGUMENT", "API_KEY_INVALID")}, "AUTH 400 API_KEY_INVALID"},
		{geminiReply{status: 400, body: geminiError(400, "FAILED_PRECONDITION", "")}, "LOCATION 400"},
		{geminiReply{status: 400, body: geminiError(400, "INVALID_ARGUMENT", "SOMETHING_ELSE")}, "HTTP 400"},
		{geminiReply{status: 503, body: geminiError(503, "UNAVAILABLE", "")}, "HTTP 503"},
		{geminiReply{status: 500, body: "<html>synthetic upstream page</html>"}, "HTTP 500"},
	} {
		p.set(c.reply)
		_, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
		f := failureOf(t, err)
		if f.Summary() != c.want || f.Error() != "AI provider request failed" {
			t.Fatalf("%d: failure = %q, want %q", c.reply.status, f.Summary(), c.want)
		}
	}
}

func TestASlowAnswerAndAClosedProxyPortAreNetworkFailures(t *testing.T) {
	p, port := newProxy(t)
	p.set(geminiReply{status: 200, body: okBody, delay: time.Second})
	_, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
	if f := failureOf(t, err); f.Category != FailNetwork || f.Summary() != "NETWORK" {
		t.Fatalf("slow = %q", f.Summary())
	}
	_, err = geminiClient(t, freePort(t), nil).Generate(context.Background(), testKey, testRequest())
	if f := failureOf(t, err); f.Category != FailNetwork {
		t.Fatalf("closed = %q", f.Summary())
	}
}

func TestAnOversizedOrUnreadableSuccessfulAnswerIsAMappingFailure(t *testing.T) {
	p, port := newProxy(t)
	for _, body := range []string{strings.Repeat("x", 1<<20+1), "{not json", "[]", `{"candidates": {}}`} {
		p.set(geminiReply{status: 200, body: body})
		_, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
		if f := failureOf(t, err); f.Summary() != "MAPPING" {
			t.Fatalf("%.20s: failure = %q", body, f.Summary())
		}
	}
}

func TestTheProxyAddressIsResolvedOnConnectionSoAProxyStartedLaterWorks(t *testing.T) {
	port := freePort(t)
	client := geminiClient(t, port, nil)
	p := &fakeProxy{reply: geminiReply{status: 200, body: okBody}}
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Skip("the port was taken meanwhile")
	}
	server := &httptest.Server{Listener: l, Config: &http.Server{Handler: p.handler()}}
	server.Start()
	defer server.Close()
	got, err := client.Generate(context.Background(), testKey, testRequest())
	if err != nil || *got.Candidates[0].FinishReason != "STOP" {
		t.Fatalf("response = %v, %v", got, err)
	}
}

func TestNoMessageOrTextCarriesTheKeyThePromptOrTheAnswer(t *testing.T) {
	p, port := newProxy(t)
	secret := "synthetic-answer-body"
	var texts []string
	for _, r := range []geminiReply{
		{status: 500, body: secret},
		{status: 400, body: geminiError(400, "INVALID_ARGUMENT", "API_KEY_INVALID")},
		{status: 200, body: "{" + secret},
	} {
		p.set(r)
		_, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
		f := failureOf(t, err)
		texts = append(texts, f.Error(), f.Summary(), fmt.Sprintf("%v %+v %#v", f, f, f))
	}
	p.set(geminiReply{status: 200, body: `{"candidates": [{"content": {"parts": [{"text": "` + secret + `"}]}, "finishReason": "STOP"}]}`})
	resp, err := geminiClient(t, port, nil).Generate(context.Background(), testKey, testRequest())
	if err != nil {
		t.Fatal(err)
	}
	texts = append(texts, fmt.Sprint(testRequest()), fmt.Sprintf("%v %+v %#v", resp, resp, resp))
	for _, text := range texts {
		for _, secretText := range []string{testKey, testUser, secret} {
			if strings.Contains(text, secretText) {
				t.Fatalf("%q carries a secret", text)
			}
		}
	}
	if fmt.Sprint(testRequest()) != "SummaryRequest(redacted)" {
		t.Fatal(fmt.Sprint(testRequest()))
	}
}

func TestACallInsideATransactionFailsBeforeAnyRequest(t *testing.T) {
	p, port := newProxy(t)
	client := geminiClient(t, port, nil)
	err := pgtest.New(t).InTx(context.Background(), func(ctx context.Context) error {
		if _, err := client.Generate(ctx, testKey, testRequest()); err != ErrInTransaction {
			t.Errorf("error = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.seen) != 0 {
		t.Fatal("a request went out")
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
