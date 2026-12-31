package localagent

import (
	"errors"
	"fmt"
)

var (
	// ErrExists is a new agent with the name of one that is there.
	ErrExists = errors.New("the agent exists")
	// ErrNoAgent is a name that no agent has.
	ErrNoAgent = errors.New("no such agent")
	// ErrOutdated is an agent that another version of Ataniq wrote, or whose copy
	// of the client this one does not accept. See [Store.Renew].
	ErrOutdated = errors.New("the agent is of another version")
	// ErrNewer is an agent that a newer Ataniq wrote, which this one cannot read.
	ErrNewer = errors.New("the agent is of a newer version")
)

// Refusal is a "no" with its reason in words for the user. Every other error of
// the package is a failure of the machine, such as a full disk.
type Refusal struct {
	Text string
	Err  error // what is behind it, or nil
}

func (r *Refusal) Error() string { return r.Text }
func (r *Refusal) Unwrap() error { return r.Err }

func refuse(err error, format string, args ...any) error {
	return &Refusal{Text: fmt.Sprintf(format, args...), Err: err}
}
