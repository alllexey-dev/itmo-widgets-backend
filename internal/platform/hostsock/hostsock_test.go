package hostsock

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// serve answers every connection with reply and returns the path of the socket.
func serve(t *testing.T, reply func(conn net.Conn, request string)) string {
	t.Helper()
	// macOS limits a socket path to about 100 bytes, so the directory stays under /tmp.
	dir, err := os.MkdirTemp("/tmp", "hs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "a.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				reply(c, line)
			}()
		}
	}()
	return path
}

func TestAskSendsOneLineAndReturnsTheFirstLineOfTheAnswer(t *testing.T) {
	got := make(chan string, 1)
	path := serve(t, func(c net.Conn, request string) {
		got <- request
		_, _ = c.Write([]byte("{\"a\":1}\nmore\n"))
	})
	line, failure := Ask(context.Background(), path, []byte(`{"q":1}`), 5*time.Second, 7)
	if string(line) != `{"a":1}` || failure != "" {
		t.Fatalf("%q %q", line, failure)
	}
	if request := <-got; request != "{\"q\":1}\n" {
		t.Fatalf("request %q", request)
	}
}

func TestAskNamesEveryFailure(t *testing.T) {
	silent := serve(t, func(net.Conn, string) { time.Sleep(time.Second) })
	cut := serve(t, func(c net.Conn, _ string) { _, _ = c.Write([]byte("half")) })
	long := serve(t, func(c net.Conn, _ string) { _, _ = c.Write([]byte(strings.Repeat("a", 100) + "\n")) })
	for _, c := range []struct {
		name, path string
		timeout    time.Duration
		want       Failure
	}{
		{"no socket", "/tmp/hostsock-nobody.sock", time.Second, Unavailable},
		{"silent", silent, 50 * time.Millisecond, Timeout},
		{"no newline", cut, 5 * time.Second, Broken},
		{"over the limit", long, 5 * time.Second, Broken},
	} {
		if line, got := Ask(context.Background(), c.path, []byte("{}"), c.timeout, 50); got != c.want || line != nil {
			t.Errorf("%s: %q %q, want %q", c.name, line, got, c.want)
		}
	}
}

func TestACancelledCallEndsAtOnce(t *testing.T) {
	path := serve(t, func(net.Conn, string) { time.Sleep(2 * time.Second) })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	started := time.Now()
	if _, failure := Ask(ctx, path, []byte("{}"), 10*time.Second, 50); failure == "" {
		t.Fatal("an answer after the cancel")
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("took %s", took)
	}
}
