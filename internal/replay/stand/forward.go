package stand

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

// Forward accepts TCP connections on listen and pipes each to target, until ctx ends. The forwarder container sits
// on the stand's internal network and on a normal one, so the host reaches the backends, the database and the
// fake's control API through published ports while the backends themselves have no route out.
func Forward(ctx context.Context, log *slog.Logger, listen, target string) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go pipe(log, c, target)
	}
}

func pipe(log *slog.Logger, c net.Conn, target string) {
	defer c.Close()
	t, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		log.Debug("forward: target down", "target", target, "err", err)
		return
	}
	defer t.Close()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(t, c)
		if tc, ok := t.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(c, t)
		if cc, ok := c.(*net.TCPConn); ok {
			_ = cc.CloseWrite()
		}
	}()
	wg.Wait()
}
