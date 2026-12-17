// Package health is the outermost middleware of Backend: it names the node on every response and answers the two
// probes of several hosts (docs/go-rewrite/multi-node.md, "Backend" and "Deploy").
//
//   - Every response carries X-Node: <NODE_NAME>, the 401 and 404 of the security chain included.
//   - GET /api/health is 200 only on the active instance: it holds the leader lease, its database is a primary and
//     it has finished its migrations. Elsewhere, and from the moment shutdown begins, it is 503. It reads memory
//     only, so it answers at once. Caddy picks the upstream by it; clients probe it through every entry.
//   - GET /api/ready is 200 whenever the process is up and its local database answers a ping within 2 s, whatever
//     the role; 503 otherwise. Deploys wait for it (a standby answers 503 on /api/health by design).
//
// Both run before the HTTP counter and before authentication: they are anonymous and not counted. HEAD is answered
// like GET; any other method on these paths falls through to the normal chain. The bodies are small plain JSON, not
// the envelope: {"status":"active","node":"n1"} or "standby"; {"status":"ready","node":"n1"} or "unavailable".
package health

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// The probe paths.
const (
	HealthPath = "/api/health"
	ReadyPath  = "/api/ready"
)

// NodeHeader names the node that answered.
const NodeHeader = "X-Node"

// PingTimeout bounds the database ping of /api/ready.
const PingTimeout = 2 * time.Second

// Options are what the middleware asks.
type Options struct {
	// Node is NODE_NAME.
	Node string
	// Active reports whether this instance is the active one. It must read memory only.
	Active func() bool
	// Ping checks the local database.
	Ping func(ctx context.Context) error
	// PingTimeout bounds Ping; zero means PingTimeout.
	PingTimeout time.Duration
}

type body struct {
	Status string `json:"status"`
	Node   string `json:"node"`
}

// Middleware sets X-Node on every response and answers /api/health and /api/ready.
func Middleware(opt Options) func(http.Handler) http.Handler {
	if opt.PingTimeout <= 0 {
		opt.PingTimeout = PingTimeout
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(NodeHeader, opt.Node)
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}
			switch r.URL.Path {
			case HealthPath:
				if opt.Active != nil && opt.Active() {
					answer(w, http.StatusOK, "active", opt.Node)
				} else {
					answer(w, http.StatusServiceUnavailable, "standby", opt.Node)
				}
			case ReadyPath:
				if ready(r.Context(), opt) {
					answer(w, http.StatusOK, "ready", opt.Node)
				} else {
					answer(w, http.StatusServiceUnavailable, "unavailable", opt.Node)
				}
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

func ready(ctx context.Context, opt Options) bool {
	if opt.Ping == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, opt.PingTimeout)
	defer cancel()
	return opt.Ping(ctx) == nil
}

func answer(w http.ResponseWriter, status int, state, node string) {
	b, err := json.Marshal(body{Status: state, Node: node})
	if err != nil {
		status, b = http.StatusInternalServerError, nil
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
