package screen

import (
	"context"
	"errors"
	"io"
	"strconv"
	"time"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/exchange/gitenv"
)

const (
	// maxStderr is how much standard error of git is read. It is dropped:
	// git may quote lead data in it.
	maxStderr = 64 << 10
	// smallOutput is the least output cap of a git run.
	smallOutput = 16 << 10
)

// errBadOutput is the error of a sink that cannot read what git wrote.
var errBadOutput = errors.New("screen: unexpected output of git")

// gitError is the error of a git run that did not end well. Its text names
// the subcommand and how it ended, never what git wrote or was given.
type gitError struct {
	sub string
	how string
	// cause is a sentinel or a context error, never an error that carries
	// git's output.
	cause error
}

func (e *gitError) Error() string { return "screen: git " + e.sub + " " + e.how }

func (e *gitError) Unwrap() error { return e.cause }

// git runs one git subcommand (args[0]) in the repository. Standard output
// goes to sink, which bounds and reads it as it arrives, and maxOut caps it.
// errStop from sink comes back as it is. Output over maxOut is the kind
// limit: it is counted, and errStop comes back. Every other error is a
// [*gitError]. The run gets the time that is left of the check's deadline.
func (r *run) git(ctx context.Context, args []string, stdin io.Reader, maxOut int64, sink io.Writer) error {
	sub := args[0]
	c := gitenv.Cmd{GitDir: r.gitDir, Args: args}
	argv, err := r.gitExe.Argv(c)
	if err != nil {
		return &gitError{sub: sub, how: "was refused by the git wrapper"}
	}
	left := r.s.cfg.Timeout
	if dl, ok := ctx.Deadline(); ok {
		left = time.Until(dl)
	}
	if err := ctx.Err(); err != nil || left <= 0 {
		if err == nil {
			err = context.DeadlineExceeded
		}
		return &gitError{sub: sub, how: "did not start: the check is out of time or cancelled", cause: err}
	}
	_, err = boundedexec.Run(ctx, boundedexec.Cmd{
		Argv:      argv,
		Env:       r.gitExe.Env(c),
		Stdin:     stdin,
		Stdout:    sink,
		Timeout:   left,
		MaxStdout: max(maxOut, smallOutput),
		MaxStderr: maxStderr,
	})
	if err == nil {
		return nil
	}
	var ee *boundedexec.ExitError
	switch {
	case errors.Is(err, errStop):
		return errStop
	case errors.Is(err, errBadOutput):
		return &gitError{sub: sub, how: "wrote output the screen cannot read", cause: errBadOutput}
	case ctx.Err() != nil:
		// The context ended while git ran; whatever the run's own error,
		// that is the cause.
		return &gitError{sub: sub, how: "was stopped: the check is out of time or cancelled", cause: ctx.Err()}
	case errors.As(err, &ee):
		return &gitError{sub: sub, how: "failed with status " + strconv.Itoa(ee.Exit)}
	case errors.Is(err, boundedexec.ErrOutputLimit):
		return r.limit()
	case errors.Is(err, boundedexec.ErrTimeout):
		return &gitError{sub: sub, how: "ran out of time", cause: boundedexec.ErrTimeout}
	}
	return &gitError{sub: sub, how: "failed"}
}
