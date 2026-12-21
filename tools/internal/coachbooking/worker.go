package coachbooking

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"os/exec"
	"time"
)

// The phone only sends length-prefixed tls-attest messages. Admission and
// completion are private worker callbacks, never decoded from the HTTP body.
const (
	refused   byte = 0
	more      byte = 1
	confirmed byte = 2
)

func readBlock(src io.Reader, limit uint32) ([]byte, bool) {
	var n uint32
	if binary.Read(src, binary.BigEndian, &n) != nil || n == 0 || n > limit {
		return nil, false
	}
	b := make([]byte, n)
	_, err := io.ReadFull(src, b)
	return b, err == nil
}

func readProposal(in io.Reader) (proposal, bool) {
	var q proposal
	for _, dest := range []*string{&q.method, &q.authority, &q.path} {
		var size uint16
		if binary.Read(in, binary.BigEndian, &size) != nil || size == 0 || size > 256 {
			return proposal{}, false
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(in, b); err != nil {
			return proposal{}, false
		}
		*dest = string(b)
	}
	var hidden uint16
	if _, err := io.ReadFull(in, q.login.prefix[:]); err != nil || binary.Read(in, binary.BigEndian, &hidden) != nil {
		return proposal{}, false
	}
	q.login.hidden = int(hidden)
	return q, true
}

func (s *DevStream) exchange(ctx context.Context, body io.Reader, w http.ResponseWriter, admit func(proposal) check) []byte {
	frame, ok := readBlock(body, maxFrame)
	if !ok || ctx.Err() != nil {
		return nil
	}
	defer clear(frame)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	child := exec.CommandContext(ctx, s.binary, s.receipt)
	child.Dir, child.Env = "/", []string{}
	child.WaitDelay = time.Second
	in, err := child.StdinPipe()
	if err != nil {
		return nil
	}
	out, err := child.StdoutPipe()
	if err != nil || child.Start() != nil {
		_ = in.Close()
		return nil
	}
	defer func() {
		if child.ProcessState == nil {
			cancel()
			_ = child.Wait()
		}
	}()
	b := bridge{in: in, out: out, admit: admit}
	budget := maxStream
	for turn := 0; turn <= 512; turn++ {
		if turn > 0 {
			frame, ok = readBlock(body, maxFrame)
			if !ok || ctx.Err() != nil {
				return nil
			}
		}
		packet := b.step(frame)
		clear(frame)
		budget -= len(packet)
		if packet == nil || budget < 0 || ctx.Err() != nil {
			return nil
		}
		if packet[0] == confirmed {
			_ = in.Close()
			var extra [1]byte
			if n, err := out.Read(extra[:]); n != 0 || err != io.EOF || child.Wait() != nil {
				return nil
			}
			return packet
		}
		_, err := w.Write(packet)
		clear(packet)
		if err != nil || http.NewResponseController(w).Flush() != nil {
			return nil
		}
	}
	return nil
}

type bridge struct {
	in    io.Writer
	out   io.Reader
	admit func(proposal) check
	apply check
}

// Each request message has one batch of replies, possibly empty. The
// terminal batch is withheld until both the policy and the worker succeed.
func (b *bridge) step(frame []byte) []byte {
	if binary.Write(b.in, binary.BigEndian, uint32(len(frame))) != nil {
		return nil
	}
	if _, err := b.in.Write(frame); err != nil {
		return nil
	}
	if b.apply == nil {
		if !b.signal('A') {
			return nil
		}
		q, ok := readProposal(b.out)
		if !ok {
			return nil
		}
		b.apply = b.admit(q)
		if b.apply == nil || !b.allow() {
			return nil
		}
	}
	var kind byte
	if binary.Read(b.out, binary.BigEndian, &kind) != nil {
		return nil
	}
	switch kind {
	case 'C':
		q, ok := readProposal(b.out)
		var status uint16
		if !ok || binary.Read(b.out, binary.BigEndian, &status) != nil {
			return nil
		}
		raw, ok := readBlock(b.out, 1<<20)
		defer clear(raw)
		if !ok || !b.apply(completed{q, int(status), raw}) || !b.allow() || !b.signal(confirmed) {
			return nil
		}
		kind = confirmed
	case more:
	default:
		return nil
	}
	var count uint16
	if binary.Read(b.out, binary.BigEndian, &count) != nil || count > 32 || (kind == confirmed && count == 0) {
		return nil
	}
	batch := binary.BigEndian.AppendUint16([]byte{kind}, count)
	for range count {
		msg, ok := readBlock(b.out, maxFrame)
		if !ok {
			return nil
		}
		batch = binary.BigEndian.AppendUint32(batch, uint32(len(msg)))
		batch = append(batch, msg...)
		clear(msg)
	}
	return batch
}

func (b *bridge) signal(want byte) bool {
	var code byte
	return binary.Read(b.out, binary.BigEndian, &code) == nil && code == want
}

func (b *bridge) allow() bool {
	_, err := b.in.Write([]byte{1})
	return err == nil
}
