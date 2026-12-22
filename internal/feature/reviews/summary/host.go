package summary

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/hostsock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

const (
	hostProtocol  = 1
	hostMaxAnswer = 64 * 1024
)

var hostCode = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// Host asks the model behind the host's sheet-analyzer (its `complete` operation) over a unix socket: Codex today. The
// login and the choice of the CLI, the model and the effort stay on the host, so changing them needs no release here.
type Host struct {
	socket  string
	timeout time.Duration
}

func checkHost(cfg config.AISummary) string {
	if !filepath.IsAbs(cfg.Socket) {
		return "AI_SUMMARY_SOCKET is not an absolute path"
	}
	return ""
}

// NewHost is the client of cfg.Socket.
func NewHost(cfg config.AISummary) *Host { return &Host{socket: cfg.Socket, timeout: cfg.HostTimeout} }

// Generate sends the instruction with the schema of the answer, which this provider cannot enforce, and the reviews.
func (h *Host) Generate(ctx context.Context, _ string, req Request) (Response, error) {
	if db.Active(ctx) {
		return Response{}, ErrInTransaction
	}
	body, err := jsonx.Marshal(struct {
		Version int    `json:"version"`
		Op      string `json:"op"`
		System  string `json:"system"`
		Input   string `json:"input"`
	}{hostProtocol, "complete", req.SystemInstruction + "\n\nСхема ответа:\n" + string(req.ResponseSchema), req.UserText})
	if err != nil {
		return Response{}, fmt.Errorf("summary: host request: %w", err)
	}
	line, failure := hostsock.Ask(ctx, h.socket, body, h.timeout, hostMaxAnswer)
	if failure != "" {
		return Response{}, &Failure{Category: FailHost, Reason: string(failure)}
	}
	return parseHost(line)
}

func parseHost(line []byte) (Response, error) {
	broken := &Failure{Category: FailHost, Reason: string(hostsock.Broken)}
	tree, err := parseTree(line, true)
	if err != nil {
		return Response{}, broken
	}
	version, status := intOf(path(tree, "version")), textOf(path(tree, "status"))
	if version == nil || *version != hostProtocol || status == nil || !hostCode.MatchString(*status) {
		return Response{}, broken
	}
	if *status != "ok" {
		code := textOf(path(tree, "code"))
		if code == nil || !hostCode.MatchString(*code) {
			return Response{}, &Failure{Category: FailHost, Reason: *status}
		}
		switch *code {
		case "cli_limit":
			return Response{}, &Failure{Category: FailRateLimited, Reason: *code}
		case "cli_auth":
			return Response{}, &Failure{Category: FailAuth, Reason: *code}
		}
		return Response{}, &Failure{Category: FailHost, Reason: *status + " " + *code}
	}
	text, model := textOf(path(tree, "text")), textOf(path(tree, "model"))
	if text == nil {
		return Response{}, broken
	}
	out := Response{Candidates: []Candidate{{FinishReason: ptr("STOP"), Text: *text}}}
	if model != nil && hostCode.MatchString(*model) {
		out.Model = *model
	}
	return out, nil
}
