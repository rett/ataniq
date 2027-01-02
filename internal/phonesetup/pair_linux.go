package phonesetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"ataniq/internal/localjobs"
	"ataniq/internal/phonectl"
	"ataniq/internal/qr"
)

var codeForm = regexp.MustCompile(`^[0-9A-Z]{20}$`)

// pair pairs one phone. Unless it returns nil, nothing of the pairing is left.
func (c *command) pair(ctx context.Context, origin string) (err error) {
	// Before the start, because a start that was interrupted can have opened one.
	defer func() {
		if err != nil {
			c.reject(ctx)
		}
	}()
	code, err := c.link.StartPairing(ctx)
	if err != nil {
		return running(err)
	}
	if !codeForm.MatchString(code) {
		return errors.New("the phone service gave no code that a phone takes: it may be of another version of Ataniq")
	}
	io.WriteString(c.Out, c.invitation(origin, code))

	p, err := c.key(ctx)
	if err != nil {
		return err
	}
	limit, cancel := c.within(ctx, answerTime)
	defer cancel()
	yes, err := c.agree(limit, fmt.Sprintf("\nA phone made a passkey. Its words are:\n\n  %s\n\n"+
		"Does your phone show the same words, in the same order? If not, it is another phone.\n", localjobs.Printable(p.Words)))
	switch {
	case err != nil && ctx.Err() == nil && limit.Err() != nil:
		return errors.New("no answer came within five minutes, so no phone was paired. Try again with: ataniq phone pair")
	case err != nil:
		return err
	case !yes:
		return errors.New("no phone was paired, because you did not type yes. Try again with: ataniq phone pair")
	}
	// The yes counts, and a Ctrl-C after it must not leave open whether it did.
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTime)
	defer cancel()
	if err := c.link.Confirm(last, p.ID); err != nil {
		return fmt.Errorf("the phone may not be paired: %w. See your phones with: ataniq phone", err)
	}
	c.say("The phone is paired.")
	return nil
}

// reject ends the pairing, also when ctx has ended.
func (c *command) reject(ctx context.Context) {
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), rejectTime)
	defer cancel()
	// The pairing is only in the memory of the service.
	if err := c.link.Reject(last); err != nil && !errors.Is(err, phonectl.ErrNotRunning) {
		c.say("\nThe pairing could not be ended here. The code ends by itself after five minutes, and no phone is paired without your yes.")
	}
}

// key waits until a phone with the code has made its key.
func (c *command) key(ctx context.Context) (phonectl.Pairing, error) {
	for {
		p, err := c.link.Pairing(ctx)
		switch {
		case err != nil:
			return p, running(err)
		case p.ID != "" && p.Words != "":
			return p, nil
		case !p.Open:
			return p, errors.New("the pairing ended without a phone: the five minutes are over, or a wrong code came five times. Try again with: ataniq phone pair")
		}
		if err := c.pause(ctx, poll); err != nil {
			return p, err
		}
	}
}

// invitation is the QR code, if the window has room for it, with the address and
// the code below it.
func (c *command) invitation(origin, code string) string {
	page := origin + "/pair"
	below := []string{
		"",
		"Address  " + localjobs.Printable(page),
		"Code     " + strings.Join([]string{code[:4], code[4:8], code[8:12], code[12:16], code[16:]}, "-"),
		"Waiting for your phone for five minutes. Ctrl-C ends this.",
	}
	how := "Open this address on your phone and type the code. (For a QR code the window is too small.)"
	cols, rows, _ := c.Terminal()
	var b strings.Builder
	if picture := drawn(page+"#"+code, cols, rows-height(below, cols)-1); picture != nil && c.Getenv("TERM") != "dumb" {
		how = "Point the camera of your phone at this, or open the address and type the code."
		b.WriteString(how + "\n")
		// Black on white, whatever the colours of the terminal are.
		for _, row := range picture {
			b.WriteString("\x1b[38;2;0;0;0;48;2;255;255;255m" + row + "\x1b[0m\n")
		}
	} else {
		b.WriteString(how + "\n")
	}
	for _, text := range below {
		b.WriteString(text + "\n")
	}
	return b.String()
}

func height(lines []string, cols int) int {
	n := 0
	for _, l := range lines {
		n += max(1, (len(l)+cols-1)/max(cols, 1))
	}
	return n
}

// drawn is the QR code of text in at most so many columns and rows, or nil.
func drawn(text string, cols, rows int) []string {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return nil
	}
	for _, quiet := range []int{qr.DefaultQuiet, qr.MinQuiet} {
		// A row in the last column would wrap on some terminals.
		if d := code.HalfBlocks(quiet); len(d) <= rows && utf8.RuneCountInString(d[0]) < cols {
			return d
		}
	}
	return nil
}
