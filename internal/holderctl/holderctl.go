// Package holderctl talks to a lead holder where no daemon runs. A command
// that uses it stands in for the daemon for the length of one call.
//
// A holder accepts a control connection only from the process whose pid is in
// the daemon lock file while that file is locked. So each call takes the lock,
// writes its own pid, does one request and gives the lock back. Two commands
// that call at the same time are served one after the other. The kernel drops
// the lock of a process that died, and the next call writes over its pid.
//
// The caller names the folders and makes them; the package fixes only the file
// names in them.
package holderctl

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"time"

	"ataniq/internal/leadholder/wire"
)

// Waits bounds one call.
type Waits struct {
	Lock     time.Duration // for a lock that another command holds
	Exchange time.Duration // for connecting, and again for the request and its answer
}

// DefaultWaits is what a [Client] uses for a wait that is zero. The lock wait
// is longer than a whole call to a holder that does not answer, so a call
// beside such a call still gets its turn.
var DefaultWaits = Waits{Lock: 15 * time.Second, Exchange: 5 * time.Second}

// Client calls one holder. Its methods may be used by several goroutines and
// processes at once. No error of a method names a path.
//
// The methods that talk to the holder take the epoch from the caller and do
// not read the epoch file: a start holds that file locked until its holder has
// answered. A refusal by the holder is a [*Refusal]; any other error means
// that the holder may or may not have taken the request.
type Client struct {
	State   string // the folder of the epoch and daemon.lock files
	Runtime string // the folder of control.sock
	Waits   Waits
}

// Refusal is the holder's answer to a request that it did not take.
type Refusal struct {
	Code string // a refusal code of package wire
	Text string
}

func (r *Refusal) Error() string { return "refused: " + r.Code + ": " + r.Text }

// Status asks for the holder's status.
func (c Client) Status(epoch uint64) (wire.Status, error) {
	resp, err := c.do(wire.Request{Op: wire.OpStatus, Epoch: epoch})
	if err != nil {
		return wire.Status{}, err
	}
	if resp.Status == nil {
		return wire.Status{}, errors.New("the holder answered ok without a status")
	}
	return *resp.Status, nil
}

// Stop asks the holder to stop. It returns when the holder has taken the
// request, which is before the holder has ended.
func (c Client) Stop(epoch uint64) error {
	_, err := c.do(wire.Request{Op: wire.OpStop, Epoch: epoch})
	return err
}

// ReleaseWriter removes the current writer.
func (c Client) ReleaseWriter(epoch uint64) error {
	_, err := c.do(wire.Request{Op: wire.OpReleaseWriter, Epoch: epoch})
	return err
}

// Ticket mints an attach ticket for role and registers it with the holder. The
// ticket is a secret: the caller must not print it. The caller also checks the
// holder's build first, which this package does not do.
func (c Client) Ticket(epoch uint64, role wire.Role) (string, error) {
	ticket, err := wire.NewTicket()
	if err != nil {
		return "", fmt.Errorf("cannot mint a ticket: %w", err)
	}
	if _, err := c.do(wire.Request{Op: wire.OpTicket, Epoch: epoch, Role: role, Ticket: ticket}); err != nil {
		return "", err
	}
	return ticket, nil
}

// Epoch returns the epoch of the last start. It is [ErrNeverStarted] or
// [ErrNoEpoch] when there is none.
func (c Client) Epoch() (uint64, error) {
	n, err := ReadEpoch(c.epochFile(), c.waits().Lock)
	return n, withoutPath(err)
}

// NextEpoch takes the next epoch for a start; see [EpochHold].
func (c Client) NextEpoch() (*EpochHold, error) {
	h, err := NextEpoch(c.epochFile(), c.waits().Lock)
	return h, withoutPath(err)
}

func (c Client) epochFile() string { return filepath.Join(c.State, "epoch") }

func (c Client) waits() Waits {
	w := c.Waits
	if w.Lock == 0 {
		w.Lock = DefaultWaits.Lock
	}
	if w.Exchange == 0 {
		w.Exchange = DefaultWaits.Exchange
	}
	return w
}

func (c Client) do(req wire.Request) (wire.Response, error) {
	id, err := NewCommandID("holderctl")
	if err != nil {
		return wire.Response{}, err
	}
	req.CommandID = id
	resp, err := Call(filepath.Join(c.Runtime, "control.sock"), filepath.Join(c.State, "daemon.lock"), req, c.waits())
	if err != nil {
		return wire.Response{}, withoutPath(err)
	}
	if !resp.OK {
		return wire.Response{}, &Refusal{Code: resp.Code, Text: resp.Text}
	}
	return resp, nil
}

// withoutPath drops the path that a file or socket error carries and keeps its
// cause and the step that failed.
func withoutPath(err error) error {
	var se *StepError
	if errors.As(err, &se) {
		return &StepError{Step: se.Step, Err: withoutPath(se.Err)}
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		return oe.Err
	}
	return err
}
