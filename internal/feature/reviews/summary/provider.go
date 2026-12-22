package summary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Summarizer is an AI provider: one generation call per summary. key is the stored credential of the provider, "" for
// one that needs none. A failed call is a *Failure and stops the run; an answer that is no summary is a Response the
// validator rejects.
type Summarizer interface {
	Generate(ctx context.Context, key string, req Request) (Response, error)
}

// provider is one way to build summaries. To add one, write its Summarizer and name it in providers; the prompt, the
// check of the answer, the budget and the queue do not know which one answers.
type provider struct {
	// key is the credential it pays with; "" for none.
	key wire.ServiceCredential
	// check says which setting keeps it from running on this node; "" for none.
	check func(cfg config.AISummary) string
	open  func(cfg config.AISummary) (Summarizer, error)
}

// providers are the values of AI_SUMMARY_PROVIDER.
var providers = map[string]provider{
	"gemini": {
		key:   wire.ServiceCredentialGeminiApiKey,
		check: checkGemini,
		open:  func(cfg config.AISummary) (Summarizer, error) { return NewGemini(cfg) },
	},
	"host": {
		check: checkHost,
		open:  func(cfg config.AISummary) (Summarizer, error) { return NewHost(cfg), nil },
	},
}

// Request is the prompt of one summary; review texts never appear in its String.
type Request struct {
	SystemInstruction string
	UserText          string
	ResponseSchema    json.RawMessage
}

func (Request) String() string   { return "SummaryRequest(redacted)" }
func (Request) GoString() string { return "SummaryRequest(redacted)" }

// Response is the parsed answer; the model output stays in memory and is never logged.
type Response struct {
	// Model is the model that answered, when the provider says so; "" is the configured one.
	Model          string
	BlockReason    *string
	Candidates     []Candidate
	PromptTokens   *int
	OutputTokens   *int
	ThoughtsTokens *int
}

func (r Response) String() string {
	return fmt.Sprintf("SummaryResponse(blockReason=%s, candidates=%d, promptTokens=%s, outputTokens=%s, thoughtsTokens=%s)",
		str(r.BlockReason), len(r.Candidates), num(r.PromptTokens), num(r.OutputTokens), num(r.ThoughtsTokens))
}

func (r Response) GoString() string { return r.String() }

// Candidate is one answer; Text joins its parts without the thought ones.
type Candidate struct {
	FinishReason *string
	Text         string
}

func (c Candidate) String() string {
	return "SummaryCandidate(finishReason=" + str(c.FinishReason) + ", redacted)"
}

func (c Candidate) GoString() string { return c.String() }

func str(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}

func num(n *int) string {
	if n == nil {
		return "null"
	}
	return strconv.Itoa(*n)
}

// FailureCategory is a bounded operational category, never a provider message or payload.
type FailureCategory string

const (
	FailNetwork     FailureCategory = "NETWORK"
	FailHTTP        FailureCategory = "HTTP"
	FailRateLimited FailureCategory = "RATE_LIMITED"
	FailAuth        FailureCategory = "AUTH"
	FailLocation    FailureCategory = "LOCATION"
	FailMapping     FailureCategory = "MAPPING"
	// FailHost is a failure of the host's own service; its Reason says which.
	FailHost FailureCategory = "HOST"
)

// Failure is a failed provider call. Reason is a short code of a fixed set: the key error that made it AUTH, such as
// API_KEY_INVALID, or what the host's service answered.
type Failure struct {
	Category FailureCategory
	Status   int // 0 for none
	Reason   string
}

func (f *Failure) Error() string { return "AI provider request failed" }

// Summary is a short technical line such as `AUTH 400 API_KEY_INVALID`, safe for logs and last_error.
func (f *Failure) Summary() string {
	parts := []string{string(f.Category)}
	if f.Status != 0 {
		parts = append(parts, strconv.Itoa(f.Status))
	}
	if f.Reason != "" {
		parts = append(parts, f.Reason)
	}
	return strings.Join(parts, " ")
}

// ErrInTransaction is a call of the provider inside a database transaction: a programming error.
var ErrInTransaction = errors.New("summary: provider I/O requires no transaction")
