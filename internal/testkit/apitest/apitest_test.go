package apitest

import (
	"net/http"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// probe is a module with one route that echoes the caller and one hook that counts requests.
type probe struct{ hooked int }

func (p *probe) Name() string { return "probe" }

func (p *probe) Routes(r *httpx.Router) {
	r.Handle("POST /api/probe", func(w http.ResponseWriter, req *http.Request) error {
		who, err := auth.Require(req.Context())
		if err != nil {
			return err
		}
		var in struct {
			Word string `json:"word"`
		}
		if err := httpx.ReadJSON(req, &in); err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"user": who.UserID.String(), "word": in.Word})
	})
}

func (p *probe) Jobs() []sched.Job { return nil }

func (p *probe) Hooks() []httpx.Hook { return []httpx.Hook{func(*http.Request) { p.hooked++ }} }

func TestChainAroundAModule(t *testing.T) {
	p := &probe{}
	s := New(t, p)
	id := s.Enroll(100)

	anon := s.Do(t, "POST", "/api/probe", map[string]string{"word": "hi"})
	if anon.Status != http.StatusUnauthorized || anon.ErrorCode(t) == "" {
		t.Fatalf("anonymous: %d %s", anon.Status, anon.Body)
	}

	got := s.Do(t, "POST", "/api/probe", map[string]string{"word": "hi"}, Bearer(100))
	if got.Status != http.StatusOK {
		t.Fatalf("signed in: %d %s", got.Status, got.Body)
	}
	var out struct {
		User string `json:"user"`
		Word string `json:"word"`
	}
	got.Data(t, &out)
	if out.User != id.String() || out.Word != "hi" {
		t.Fatalf("body %s", got.Body)
	}
	if p.hooked != 1 {
		t.Fatalf("hook ran %d times, want 1 (only for the request the chain let through)", p.hooked)
	}
	if got.Header.Get("X-Content-Type-Options") == "" {
		t.Fatal("no security headers")
	}

	if got := s.Do(t, "GET", "/api/unknown", nil, Bearer(100)); got.Status != http.StatusNotFound {
		t.Fatalf("unknown route: %d %s", got.Status, got.Body)
	}
}
