package app

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A client that stops sending its body is cut off; a handler that has read its body may take longer than the limit.
func TestBodyDeadline(t *testing.T) {
	const limit = 200 * time.Millisecond
	readErr := make(chan error, 1)
	srv := httptest.NewServer(bodyDeadline(limit)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if r.URL.Path == "/slow-client" {
			readErr <- err
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case <-time.After(3 * limit): // a long answer after the body
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "done")
	})))
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/slow-handler", "text/plain", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "done" {
		t.Fatalf("slow handler: %d %q", resp.StatusCode, b)
	}

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /slow-client HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\npartial")
	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("the stalled body was read to its end")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled body was not cut off")
	}
	_, _ = bufio.NewReader(conn).ReadString('\n')
}
