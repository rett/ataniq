package phonesetup

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

// maxLine is more than any answer needs. The rest of a longer line is dropped.
const maxLine = 200

var errNoInput = errors.New("the input has ended, and a question is open")

// line is a line that the user typed, with the number of questions asked before
// it came.
type line struct {
	text  string
	after int64
}

// listenToUser reads from now on, so that a wait sees the end of the input and a
// question can tell what was typed before it. The caller calls end.
func (c *command) listenToUser() (end func()) {
	c.lines = make(chan line)
	stop := make(chan struct{})
	go c.read(stop)
	return func() { close(stop) }
}

func (c *command) read(stop <-chan struct{}) {
	defer close(c.lines)
	buf := make([]byte, 1024)
	var text []byte
	for {
		n, err := c.In.Read(buf)
		after := c.asked.Load()
		for _, b := range buf[:n] {
			if b != '\n' {
				if len(text) < maxLine {
					text = append(text, b)
				}
				continue
			}
			select {
			case c.lines <- line{string(text), after}:
			case <-stop:
				return
			}
			text = text[:0]
		}
		if err == io.EOF || err != nil && n == 0 {
			return
		}
	}
}

// ask prints text in one piece and waits for the line that answers it. Lines that
// came before the text was printed do not count.
func (c *command) ask(ctx context.Context, text string) (string, error) {
	now := c.asked.Add(1)
	io.WriteString(c.Out, text)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case l, ok := <-c.lines:
			switch {
			case ctx.Err() != nil:
				return "", ctx.Err()
			case !ok:
				return "", errNoInput
			case l.after == now:
				return strings.TrimSpace(l.text), nil
			}
		}
	}
}

// agree takes nothing but the word yes for a yes.
func (c *command) agree(ctx context.Context, text string) (bool, error) {
	answer, err := c.ask(ctx, text+"Type yes, or anything else for no: ")
	return err == nil && answer == "yes", err
}

// pause waits for d and drops what is typed meanwhile.
func (c *command) pause(ctx context.Context, d time.Duration) error {
	over := c.After(d)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-over:
			return nil
		case _, ok := <-c.lines:
			if !ok {
				return errNoInput
			}
		}
	}
}

// within is ctx with an end after d of the world's clock.
func (c *command) within(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	over := c.After(d)
	go func() {
		select {
		case <-over:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}
