package holderctl

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"ataniq/internal/leadholder/wire"
	"golang.org/x/sys/unix"
)

// StepError says which step of a [Call] failed.
type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string { return e.Step + ": " + e.Err.Error() }
func (e *StepError) Unwrap() error { return e.Err }

// Call does one request on the control socket sock, as the daemon would: it
// takes the exclusive lock on the file lockPath, writes this process's pid into
// it, connects, sends req, reads the answer and lets go of the lock.
//
// The error is for a conversation that did not happen (no lock, no socket, no
// answer, an answer that breaks the protocol), and it can name a path. A
// refusal by the holder is a response with OK false, not an error. [Client] is
// the simpler way to call a holder.
func Call(sock, lockPath string, req wire.Request, w Waits) (wire.Response, error) {
	payload, err := wire.EncodeRequest(req)
	if err != nil {
		return wire.Response{}, &StepError{"request", err}
	}
	lf, err := lockAsDaemon(lockPath, w.Lock)
	if err != nil {
		return wire.Response{}, &StepError{"daemon lock", err}
	}
	// The unlock is explicit: a child that is being forked can keep a copy of
	// the descriptor for a moment, and closing alone would leave it locked.
	defer func() {
		unix.Flock(int(lf.Fd()), unix.LOCK_UN)
		lf.Close()
	}()

	conn, err := (&net.Dialer{Timeout: w.Exchange}).Dial("unix", sock)
	if err != nil {
		return wire.Response{}, &StepError{"control socket", err}
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(w.Exchange)); err != nil {
		return wire.Response{}, err
	}
	if err := wire.NewWriter(conn, wire.ControlRequests).WriteFrame(wire.TypeRequest, payload); err != nil {
		return wire.Response{}, &StepError{"send", err}
	}
	fr, err := wire.NewReader(conn, wire.ControlResponses).Next()
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return wire.Response{}, errors.New("the holder closed the connection without an answer")
		}
		return wire.Response{}, &StepError{"receive", err}
	}
	resp, err := wire.DecodeResponse(fr.Payload)
	if err != nil {
		return wire.Response{}, &StepError{"answer", err}
	}
	return resp, nil
}

// lockAsDaemon returns the lock file, locked and with this process's pid in it.
func lockAsDaemon(path string, wait time.Duration) (*os.File, error) {
	f, err := OpenPrivate(path, os.O_RDWR, true)
	if err != nil {
		return nil, err
	}
	err = flockWait(f, unix.LOCK_EX, wait)
	if err == nil {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// NewCommandID returns a fresh command id that starts with prefix.
func NewCommandID(prefix string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(b[:]), nil
}
