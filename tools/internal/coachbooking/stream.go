package coachbooking

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

const (
	probePath = "/api/dev/coach-booking"
	probeType = "application/vnd.itmo-widgets.coach-booking.v1"
	maxFrame  = 1 << 16
	maxStream = 2 << 20
)

// DevStream is an optional module for a separate development host. There is
// no registration in cmd/backend. A request cannot choose a verifier, a
// receipt policy, a target site or the caller. The zero value has no routes.
type DevStream struct {
	pilot   Pilot
	binary  string
	receipt string
	busy    chan struct{}
}

// NewDevStream expects a trusted, read-only directory containing the host
// and its sibling Rust worker. Only the host chooses a validated receipt.
func NewDevStream(p Pilot, receipt string) *DevStream {
	host, err := os.Executable()
	if err != nil || !filepath.IsAbs(host) || (receipt != "ping" && receipt != "key-update") ||
		p.Clock == nil || p.Users == nil || p.Sessions == nil || p.Tokens == nil {
		return &DevStream{}
	}
	return &DevStream{pilot: p, binary: filepath.Join(filepath.Dir(host), "coach-verifier"),
		receipt: receipt, busy: make(chan struct{}, 1)}
}

func (*DevStream) Name() string      { return "coach_booking_pilot" }
func (*DevStream) Jobs() []sched.Job { return nil }
func (s *DevStream) Routes(r *httpx.Router) {
	if s.binary != "" {
		r.Handle("POST "+probePath, s.probe)
	}
}

// Use one directly authenticated, full-duplex request. No client-visible
// attempt id, follow-up lookup, request replay or persistent storage.
func (s *DevStream) probe(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	if !auth.From(r.Context()).IsBearer() || len(r.Header.Values("Authorization")) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return nil
	}
	if r.Host != "dev.widgets.alllexey.dev" || r.ProtoMajor != 2 || r.TLS == nil ||
		r.URL.RawQuery != "" || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != probeType || r.ContentLength > maxStream {
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	select {
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	// Server cancellation need not close the HTTP/2 stream on the peer.
	// Release a stalled read and the admission slot without waiting 30s.
	stop := context.AfterFunc(ctx, func() { _ = r.Body.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	rc := http.NewResponseController(w)
	if rc.SetReadDeadline(deadline) != nil || rc.SetWriteDeadline(deadline) != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return nil
	}
	body := io.LimitReader(r.Body, maxStream)
	var date [10]byte
	var coach int64
	if _, err := io.ReadFull(body, date[:]); err != nil || binary.Read(body, binary.BigEndian, &coach) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	w.Header().Set("Content-Type", probeType)
	var terminal []byte
	p := s.pilot
	p.exchange = func(admit func(proposal) check) bool {
		terminal = s.exchange(ctx, body, w, admit)
		return terminal != nil
	}
	if !p.Confirm(r.WithContext(ctx), coach, string(date[:])) || ctx.Err() != nil {
		_, _ = w.Write([]byte{refused})
		return nil
	}
	defer clear(terminal)
	_, _ = w.Write(terminal)
	return nil
}
