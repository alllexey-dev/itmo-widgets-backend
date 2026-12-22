package sheets

import (
	"context"
	"log/slog"
	"regexp"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/hostsock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Op is an analyzer operation.
type Op string

const (
	OpFingerprint Op = "fingerprint"
	OpAnalyze     Op = "analyze"
)

// The analyzer's own failure statuses (protocol version 1) become reason codes as they are; the last three are
// Backend's: no socket, no answer in time, a broken answer.
const (
	statusClosed       = "closed"
	statusTooLarge     = "too_large"
	statusNotFound     = "not_found"
	statusNetwork      = "network"
	statusBusy         = "busy"
	statusModelFailed  = "model_failed"
	statusRejected     = "rejected"
	statusInsufficient = "insufficient"
	statusUnavailable  = string(hostsock.Unavailable)
	statusTimeout      = string(hostsock.Timeout)
	statusProtocol     = string(hostsock.Broken)
)

var analyzerFailures = []string{statusClosed, statusTooLarge, statusNotFound, statusNetwork, statusBusy, statusModelFailed,
	statusRejected, statusInsufficient}

// Result is what one analyzer call ended with. Failure is a reason code of the wire set, never analyzer text; "" on
// success. Rule is set only for OpAnalyze and is untrusted until the shape check accepts it.
type Result struct {
	Failure     string
	Fingerprint string
	Rule        *node
}

// Analyzer is the host's sheet-analyzer (ADR 0038): one request per connection.
type Analyzer interface {
	Call(ctx context.Context, op Op, sheetID string) Result
}

const (
	protocolVersion  = 1
	maxResponseBytes = 256 * 1024
)

var (
	fingerprintRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	codeRe        = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
)

// socketAnalyzer speaks newline-framed JSON over the unix socket at path: one request line, one response line of at
// most maxResponseBytes, then the connection closes. Logs carry the operation, the status, the analyzer's short code
// and the duration only: never the sheet id or the rule.
type socketAnalyzer struct {
	path               string
	fingerprintTimeout time.Duration
	analyzeTimeout     time.Duration
	log                *slog.Logger
}

func (a *socketAnalyzer) Call(ctx context.Context, op Op, sheetID string) Result {
	// Analyzer I/O never holds a transaction open: such a call is a bug of the caller and does not reach the socket.
	if db.Active(ctx) {
		a.log.Error("Sheet analyzer called inside a transaction", "op", string(op))
		return Result{Failure: statusProtocol}
	}
	started := time.Now()
	timeout := a.fingerprintTimeout
	if op == OpAnalyze {
		timeout = a.analyzeTimeout
	}
	result, code := a.exchange(ctx, op, sheetID, timeout)
	status := result.Failure
	if status == "" {
		status = "ok"
	}
	logged := "null"
	if code != nil {
		logged = *code
	}
	attrs := []any{"op", string(op), "status", status, "code", logged, "durationMs", time.Since(started).Milliseconds()}
	switch result.Failure {
	case "", statusClosed, statusNotFound, statusInsufficient:
		a.log.Info("Sheet analyzer", attrs...)
	default:
		a.log.Warn("Sheet analyzer", attrs...)
	}
	return result
}

// exchange is the result and the analyzer's short code for the log.
func (a *socketAnalyzer) exchange(ctx context.Context, op Op, sheetID string, timeout time.Duration) (Result, *string) {
	request, err := jsonx.Marshal(struct {
		Version int    `json:"version"`
		Op      string `json:"op"`
		SheetID string `json:"sheet_id"`
	}{protocolVersion, string(op), sheetID})
	if err != nil {
		return Result{Failure: statusProtocol}, nil
	}
	line, failure := hostsock.Ask(ctx, a.path, request, timeout, maxResponseBytes)
	if failure != "" {
		return Result{Failure: string(failure)}, nil
	}
	return parseAnswer(op, line)
}

// parseAnswer reads one answer line of protocol version 1.
func parseAnswer(op Op, line []byte) (Result, *string) {
	protocol := Result{Failure: statusProtocol}
	n, err := parseStrict(line)
	if err != nil || n.kind != kindObject {
		return protocol, nil
	}
	if v, ok := n.get("version").int64Value(); !ok || v != protocolVersion {
		return protocol, nil
	}
	status := n.get("status")
	if !status.isString() {
		return protocol, nil
	}
	var code *string
	if c := n.get("code"); c.isString() && codeRe.MatchString(c.str) {
		code = &c.str
	}
	if status.str != "ok" {
		for _, f := range analyzerFailures {
			if status.str == f {
				return Result{Failure: f}, code
			}
		}
		return protocol, code
	}
	fingerprint := n.get("fingerprint")
	if !fingerprint.isString() || !fingerprintRe.MatchString(fingerprint.str) {
		return protocol, nil
	}
	if op == OpFingerprint {
		return Result{Fingerprint: fingerprint.str}, nil
	}
	rule := n.get("rule")
	if rule == nil || rule.kind != kindObject {
		return protocol, nil
	}
	return Result{Fingerprint: fingerprint.str, Rule: rule}, nil
}
