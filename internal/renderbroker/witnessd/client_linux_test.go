package witnessd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
)

// The client reads the whole answer by the exchange's one deadline: a server
// that sends the first byte in time and the rest of the frame after the
// deadline does not get a second wait that starts at the first byte. The
// fake witness greets with the real hello, reads the request, and then sends
// its answer's first byte before the deadline and the rest after it.
func TestWitnessClientOneAnswerDeadline(t *testing.T) {
	const timeout = 600 * time.Millisecond
	socket := filepath.Join(shortDir(t), SocketName)
	l, err := ipc.Listen(socket, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	served := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			served <- err
			return
		}
		defer c.Close()
		var hello bytes.Buffer
		_ = ipc.WriteFrame(&hello, helloBody(), maxFrame)
		if err := peercred.SendCredentials(c, hello.Bytes()); err != nil {
			served <- err
			return
		}
		if _, err := ipc.ReadFrame(c, maxFrame, 5*time.Second, 5*time.Second); err != nil {
			served <- err
			return
		}
		frame := []byte{0, 0, 0, 2, '{', '}'}
		time.Sleep(timeout / 2)
		if _, err := c.Write(frame[:1]); err != nil {
			served <- err
			return
		}
		time.Sleep(timeout * 3 / 4)
		_, err = c.Write(frame[1:])
		served <- err
	}()

	a, err := OpenAnchor(brokerDir(t))
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(ClientConfig{Socket: socket, WitnessUID: uint32(os.Geteuid()), Anchor: a, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = c.LoadWitness()
	took := time.Since(start)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a frame that ends after the deadline: %v", err)
	}
	if took > timeout+timeout/4 {
		t.Fatalf("the read went on for %v past a deadline of %v", took, timeout)
	}
	<-served
}
