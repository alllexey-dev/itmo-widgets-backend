package fake

import (
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"
)

// The fake is also the HTTP proxy the Gemini client must use in production (gemini-proxy, GEMINI_PROXY_HOST=fake,
// GEMINI_PROXY_PORT=80): a CONNECT on the plain port is answered by the fake itself over TLS, and every request in the
// tunnel is answered and recorded like a direct one, with the side of the backend that opened the tunnel.

// proxyOr answers CONNECT and hands everything else to next.
func (s *Server) proxyOr(next http.Handler, conf *tls.Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			next.ServeHTTP(w, r)
			return
		}
		s.tunnel(w, r, conf)
	})
}

func (s *Server) tunnel(w http.ResponseWriter, r *http.Request, conf *tls.Config) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "no tunnel", http.StatusInternalServerError)
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return
	}
	if _, err := conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		_ = conn.Close()
		return
	}
	remote := r.RemoteAddr
	inner := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = remote
			s.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// The TLS server's own config learns h2 once it serves; the tunnel speaks HTTP/1.1 only.
	plain := conf.Clone()
	plain.NextProtos = []string{"http/1.1"}
	_ = inner.Serve(&oneConn{conn: tls.Server(conn, plain)})
}

// oneConn is a listener that accepts one connection and then reports itself closed once that connection is done.
type oneConn struct {
	mu   sync.Mutex
	conn net.Conn
	done chan struct{}
}

func (l *oneConn) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	if l.done == nil {
		l.done = make(chan struct{})
	}
	done := l.done
	l.mu.Unlock()
	if c != nil {
		return &closeNotify{Conn: c, done: done}, nil
	}
	<-done
	return nil, net.ErrClosed
}

func (l *oneConn) Close() error { return nil }

func (l *oneConn) Addr() net.Addr { return &net.TCPAddr{} }

type closeNotify struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func (c *closeNotify) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}
