package summary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
)

// Summarizer is the AI provider: one generation call per summary. The key is the stored credential of the provider.
type Summarizer interface {
	Generate(ctx context.Context, apiKey string, req Request) (Response, error)
}

// Request is the prompt of one summary; review texts never appear in its String.
type Request struct {
	SystemInstruction string
	UserText          string
	ResponseSchema    json.RawMessage
}

func (Request) String() string   { return "GeminiRequest(redacted)" }
func (Request) GoString() string { return "GeminiRequest(redacted)" }

// Response is the parsed answer; the model output stays in memory and is never logged.
type Response struct {
	BlockReason    *string
	Candidates     []Candidate
	PromptTokens   *int
	OutputTokens   *int
	ThoughtsTokens *int
}

func (r Response) String() string {
	return fmt.Sprintf("GeminiResponse(blockReason=%s, candidates=%d, promptTokens=%s, outputTokens=%s, thoughtsTokens=%s)",
		str(r.BlockReason), len(r.Candidates), num(r.PromptTokens), num(r.OutputTokens), num(r.ThoughtsTokens))
}

func (r Response) GoString() string { return r.String() }

// Candidate is one answer; Text joins its parts without the thought ones.
type Candidate struct {
	FinishReason *string
	Text         string
}

func (c Candidate) String() string {
	return "GeminiCandidate(finishReason=" + str(c.FinishReason) + ", redacted)"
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
)

// Failure is a failed provider call. Reason is the key error reason that made it AUTH, such as API_KEY_INVALID.
type Failure struct {
	Category FailureCategory
	Status   int // 0 for none
	Reason   string
}

func (f *Failure) Error() string { return "Gemini request failed" }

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
var ErrInTransaction = errors.New("summary: Gemini I/O requires no transaction")

// GeminiUserAgent names the summaries to Gemini.
const GeminiUserAgent = "ITMO.Widgets summaries"

const geminiMaxBody = 1 << 20

var (
	keyReasons   = []string{"API_KEY_INVALID", "API_KEY_EXPIRED"}
	knownReasons = append(slices.Clone(keyReasons),
		"RATE_LIMIT_EXCEEDED", "RESOURCE_EXHAUSTED", "FAILED_PRECONDITION", "PERMISSION_DENIED", "INVALID_ARGUMENT")
)

// Gemini talks to the Gemini API only through the configured HTTP proxy. The proxy host is resolved on every
// connection, and the key travels only in the x-goog-api-key header, never in the URL.
type Gemini struct {
	endpoint        *url.URL
	http            *outbound.Client
	temperature     float64
	maxOutputTokens int
	thinkingBudget  *int
}

// NewGemini is the client of cfg; cfg must name a model and a proxy host.
func NewGemini(cfg config.AISummary) (*Gemini, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	endpoint, err := url.Parse(base + "/v1beta/models/" + cfg.Model + ":generateContent")
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, errors.New("summary: the Gemini base URL must be an http(s) URL")
	}
	if cfg.ProxyHost == "" || cfg.ProxyPort < 1 || cfg.ProxyPort > 65535 {
		return nil, errors.New("summary: the Gemini proxy is not set")
	}
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort(cfg.ProxyHost, strconv.Itoa(cfg.ProxyPort))}
	return &Gemini{
		endpoint: endpoint,
		http: outbound.New(outbound.Options{
			ConnectTimeout: cfg.ConnectTimeout,
			Timeout:        cfg.RequestTimeout,
			MaxBody:        geminiMaxBody,
			Redirects:      outbound.RedirectNever,
			Proxy:          http.ProxyURL(proxy),
		}),
		temperature:     cfg.Temperature,
		maxOutputTokens: cfg.MaxOutputTokens,
		thinkingBudget:  cfg.ThinkingBudget,
	}, nil
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiBody struct {
	SystemInstruction struct {
		Parts []geminiPart `json:"parts"`
	} `json:"systemInstruction"`
	Contents         []geminiContent  `json:"contents"`
	GenerationConfig generationConfig `json:"generationConfig"`
}

type geminiContent struct {
	Role  string       `json:"role"`
	Parts []geminiPart `json:"parts"`
}

type generationConfig struct {
	ResponseMimeType string          `json:"responseMimeType"`
	ResponseSchema   json.RawMessage `json:"responseSchema"`
	Temperature      float64         `json:"temperature"`
	MaxOutputTokens  int             `json:"maxOutputTokens"`
	ThinkingConfig   *thinkingConfig `json:"thinkingConfig,omitempty"`
}

type thinkingConfig struct {
	ThinkingBudget int `json:"thinkingBudget"`
}

func (g *Gemini) Generate(ctx context.Context, apiKey string, req Request) (Response, error) {
	var body geminiBody
	body.SystemInstruction.Parts = []geminiPart{{Text: req.SystemInstruction}}
	body.Contents = []geminiContent{{Role: "user", Parts: []geminiPart{{Text: req.UserText}}}}
	body.GenerationConfig = generationConfig{
		ResponseMimeType: "application/json", ResponseSchema: req.ResponseSchema,
		Temperature: g.temperature, MaxOutputTokens: g.maxOutputTokens,
	}
	if g.thinkingBudget != nil {
		body.GenerationConfig.ThinkingConfig = &thinkingConfig{ThinkingBudget: *g.thinkingBudget}
	}
	payload, err := jsonx.MarshalOmitNull(body)
	if err != nil {
		return Response{}, fmt.Errorf("summary: Gemini body: %w", err)
	}
	header := http.Header{}
	header.Set("x-goog-api-key", apiKey)
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "application/json")
	header.Set("User-Agent", GeminiUserAgent)
	resp, err := g.http.Send(ctx, outbound.Request{URL: g.endpoint, Method: http.MethodPost, Header: header, Body: payload})
	if errors.Is(err, outbound.ErrInTransaction) {
		return Response{}, ErrInTransaction
	}
	if err != nil {
		return Response{}, &Failure{Category: FailNetwork}
	}
	// A body over the limit reads as none, so a 200 maps to MAPPING and an error to its status alone.
	var data []byte
	if resp.BodyState == outbound.BodyRead {
		data = resp.Body
	}
	if resp.Status == http.StatusOK {
		if data == nil {
			return Response{}, &Failure{Category: FailMapping}
		}
		return parseGemini(data)
	}
	return Response{}, geminiFailure(resp.Status, data)
}

func parseGemini(data []byte) (Response, error) {
	tree, err := parseTree(data, false)
	root, ok := tree.(*object)
	if err != nil || !ok {
		return Response{}, &Failure{Category: FailMapping}
	}
	out := Response{BlockReason: textOf(path(root, "promptFeedback", "blockReason"))}
	if candidates, present := root.get("candidates"); present && candidates != nil {
		list, ok := candidates.([]any)
		if !ok {
			return Response{}, &Failure{Category: FailMapping}
		}
		for _, node := range list {
			c, ok := node.(*object)
			if !ok {
				return Response{}, &Failure{Category: FailMapping}
			}
			var text strings.Builder
			if parts, ok := path(c, "content", "parts").([]any); ok {
				for _, p := range parts {
					part, ok := p.(*object)
					if !ok || boolOf(path(part, "thought")) {
						continue
					}
					if t := textOf(path(part, "text")); t != nil {
						text.WriteString(*t)
					}
				}
			}
			out.Candidates = append(out.Candidates, Candidate{FinishReason: textOf(path(c, "finishReason")), Text: text.String()})
		}
	}
	out.PromptTokens = intOf(path(root, "usageMetadata", "promptTokenCount"))
	out.OutputTokens = intOf(path(root, "usageMetadata", "candidatesTokenCount"))
	out.ThoughtsTokens = intOf(path(root, "usageMetadata", "thoughtsTokenCount"))
	return out, nil
}

// geminiFailure reads only the status and the whitelisted reasons of the error; the body itself is dropped.
func geminiFailure(status int, data []byte) *Failure {
	var errorStatus *string
	var keyReason string
	if data != nil {
		if tree, err := parseTree(data, false); err == nil {
			e := path(tree, "error")
			errorStatus = textOf(path(e, "status"))
			if details, ok := path(e, "details").([]any); ok {
				for _, d := range details {
					r := textOf(path(d, "reason"))
					if r != nil && slices.Contains(knownReasons, *r) && slices.Contains(keyReasons, *r) {
						keyReason = *r
						break
					}
				}
			}
		}
	}
	switch {
	case status == http.StatusTooManyRequests:
		return &Failure{Category: FailRateLimited, Status: status}
	case status == http.StatusUnauthorized || status == http.StatusForbidden || keyReason != "":
		return &Failure{Category: FailAuth, Status: status, Reason: keyReason}
	case errorStatus != nil && *errorStatus == "FAILED_PRECONDITION":
		return &Failure{Category: FailLocation, Status: status}
	default:
		return &Failure{Category: FailHTTP, Status: status}
	}
}
