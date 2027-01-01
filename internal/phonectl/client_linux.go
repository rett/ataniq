package phonectl

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress/ownsocket"
)

// ErrNotRunning means that no service listens.
var ErrNotRunning = errors.New("the phone service is not running")

// Refusal is what the service says when it cannot do what a call asks for.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Client calls the service. Its zero value does not work: use [NewClient].
type Client struct {
	folder string
	peer   func(net.Conn) (uint32, error)
}

// NewClient returns a client for the service at folder, which is
// [Places.Control]. Each call connects for itself and ends with ctx or after
// half a minute.
func NewClient(folder string) *Client { return &Client{folder, ownsocket.PeerUID} }

func (c *Client) State(ctx context.Context) (State, error) {
	a, err := c.call(ctx, request{Call: callState})
	if err != nil {
		return State{}, err
	}
	if a.State == nil {
		return State{}, errNoMember
	}
	return *a.State, nil
}

// StartPairing opens a pairing for five minutes and returns its code, which is a
// secret until then. A pairing that is open ends. The phone opens the page /pair
// of the origin, and /pair#CODE fills in the code.
func (c *Client) StartPairing(ctx context.Context) (code string, err error) {
	a, err := c.call(ctx, request{Call: callStart})
	if err == nil && a.Code == "" {
		err = errNoMember
	}
	return a.Code, err
}

func (c *Client) Pairing(ctx context.Context) (Pairing, error) {
	a, err := c.call(ctx, request{Call: callPairing})
	if err != nil {
		return Pairing{}, err
	}
	if a.Pairing == nil {
		return Pairing{}, errNoMember
	}
	return *a.Pairing, nil
}

// Confirm pairs the phone whose key has this id of [Pairing]. Call it only when
// the user has found the same words on the phone.
func (c *Client) Confirm(ctx context.Context, id string) error {
	_, err := c.call(ctx, request{callConfirm, id})
	return err
}

// Reject ends the pairing, whether a key waits or the code is still open.
func (c *Client) Reject(ctx context.Context) error {
	_, err := c.call(ctx, request{Call: callReject})
	return err
}

// Forget ends what the phone with this id of [Phone] can do, at once and for
// good.
func (c *Client) Forget(ctx context.Context, id string) error {
	_, err := c.call(ctx, request{callForget, id})
	return err
}

func (c *Client) TestNotice(ctx context.Context) (Test, error) {
	a, err := c.call(ctx, request{Call: callTest})
	if err != nil {
		return Test{}, err
	}
	if a.Test == nil {
		return Test{}, errNoMember
	}
	return *a.Test, nil
}

var errNoMember = errors.New("the phone service left out the answer")

func (c *Client) call(ctx context.Context, r request) (answer, error) {
	a, err := c.exchange(ctx, r)
	switch {
	case ctx.Err() != nil:
		return answer{}, ctx.Err()
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ECONNREFUSED):
		return answer{}, ErrNotRunning
	case err != nil:
		return answer{}, fmt.Errorf("the phone service does not answer as it should (%w): it may be of another version of Ataniq, so start it again", err)
	case a.Error != "":
		return answer{}, Refusal(a.Error)
	}
	return a, nil
}

func (c *Client) exchange(ctx context.Context, r request) (a answer, err error) {
	ctx, cancel := context.WithTimeout(ctx, answerTime+transferTime)
	defer cancel()
	conn, err := ownsocket.Dial(ctx, c.folder, SocketName)
	if err != nil {
		return a, err
	}
	defer conn.Close()
	if err := checkPeer(conn, c.peer); err != nil {
		return a, err
	}
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	message, err := appendPart([]byte(greeting), r)
	if err != nil {
		return a, err
	}
	conn.SetWriteDeadline(time.Now().Add(transferTime))
	if _, err := conn.Write(message); err != nil {
		return a, err
	}
	if err := conn.CloseWrite(); err != nil {
		return a, err
	}
	if err := readPart(conn, maxAnswer, &a); err != nil {
		return a, err
	}
	conn.SetReadDeadline(time.Now().Add(transferTime))
	if !ends(conn) {
		return a, errors.New("the answer does not end")
	}
	return a, nil
}
