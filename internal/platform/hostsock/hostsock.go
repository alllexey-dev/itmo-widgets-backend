// Package hostsock asks a service of the host over its unix socket: one JSON line out, one line back, then the
// connection closes (docs/ops/sheet-rules.md#analyzer-protocol).
package hostsock

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

// Failure is why there is no answer line; "" is success.
type Failure string

const (
	// Unavailable: no socket or nobody listens on it.
	Unavailable Failure = "unavailable"
	// Timeout: no whole answer in time.
	Timeout Failure = "timeout"
	// Broken: the connection ended or the answer grew over the limit before its newline.
	Broken Failure = "protocol"
)

// Ask writes request and a newline to the socket at path and returns the first line of the answer without its newline.
// A cancelled ctx closes the connection. The caller must not hold a database transaction.
func Ask(ctx context.Context, path string, request []byte, timeout time.Duration, maxAnswer int) ([]byte, Failure) {
	deadline := time.Now().Add(timeout)
	dialCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(dialCtx, "unix", path)
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return nil, Timeout
		}
		return nil, Unavailable
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, Broken
	}
	if _, err := conn.Write(append(request[:len(request):len(request)], '\n')); err != nil {
		return nil, failureOf(err)
	}
	line, err := bufio.NewReader(io.LimitReader(conn, int64(maxAnswer)+1)).ReadBytes('\n')
	if err != nil {
		return nil, failureOf(err)
	}
	return line[:len(line)-1], ""
}

func failureOf(err error) Failure {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return Timeout
	}
	return Broken
}
