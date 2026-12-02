package command

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrTextMissing is what TextStore.Get wraps when there is no text for the id.
var ErrTextMissing = errors.New("command: no side text for the command")

// maxTextsLeft bounds the ids whose text removal failed and is retried. Beyond
// it the oldest id is left for the orphan sweep of the next RestoreDesk.
const maxTextsLeft = 4096

// TextStore keeps the side texts of desk sends, one per command id, out of the
// journal (N4 3.3, F2.3). The machine passes only ids that match ValidName.
type TextStore interface {
	// Put stores the text of a new command and makes it durable before it
	// returns nil. It refuses an id that exists.
	Put(id, text string) error
	// Get returns the text, or an error wrapping ErrTextMissing when there is
	// none.
	Get(id string) (string, error)
	// Remove deletes the text. Removing an absent id is not an error.
	Remove(id string) error
	// List returns the ids that have a text.
	List() ([]string, error)
}

// TempSweeper is what a TextStore may also offer: removal of what a crash left
// of a text that was being written, which List does not name. RestoreDesk calls
// it with the sweep of the orphan texts, so a text that never became a send's
// is not kept (N4 3.3).
type TempSweeper interface {
	SweepTemp() error
}

// dropText removes the side text of a desk send whose ending record is
// durable. A failed removal never undoes the record: the id is kept to be
// retried by Tick and shown as View.TextsLeft.
func (m *Machine) dropText(id string) {
	if err := m.parts.Texts.Remove(id); err != nil {
		for _, x := range m.textsLeft {
			if x == id {
				return
			}
		}
		m.textsLeft = append(m.textsLeft, id)
		if n := len(m.textsLeft); n > maxTextsLeft {
			m.textsLeft = append([]string(nil), m.textsLeft[n-maxTextsLeft:]...)
		}
	}
}

// retryTexts tries again to remove the texts whose removal failed.
func (m *Machine) retryTexts() {
	if len(m.textsLeft) == 0 {
		return
	}
	var kept []string
	for _, id := range m.textsLeft {
		if err := m.parts.Texts.Remove(id); err != nil {
			kept = append(kept, id)
		}
	}
	m.textsLeft = kept
}

// sideText reads the text of the desk send c and checks it against the digest
// and size of its creation record and by the rules of admission (its header,
// then CheckBody on the body). lost says why the text is lost (missing or
// not matching), and is empty when the text is good. err is any other error of
// the store.
func (m *Machine) sideText(c *command) (text, lost string, err error) {
	text, err = m.parts.Texts.Get(c.id)
	switch {
	case errors.Is(err, ErrTextMissing):
		return "", "the side text is missing", nil
	case err != nil:
		return "", "", err
	case len(text) != c.desk.size || textDigest(text) != c.desk.digest:
		return "", "the side text does not match its digest and size", nil
	}
	// A digest only says the text is the one the record names: the record
	// can be written by anyone who can write both. The text must also be one
	// admission could have made, its header and a body of the body rule.
	header := HeaderLine(c.id, c.sender, c.kind) + "\n"
	if !strings.HasPrefix(text, header) {
		return "", "the side text does not start with the header of the command", nil
	}
	if reason, detail := CheckBody(text[len(header):]); reason != "" {
		return "", "the side text's body is refused (" + string(reason) + "): " + detail, nil
	}
	return text, "", nil
}

// loseIfLost resolves the desk send c as text-lost, from its state, when its
// text is missing or does not match. It returns the store's other errors and
// the journal's.
func (m *Machine) loseIfLost(c *command, now time.Time) error {
	_, lost, err := m.sideText(c)
	if err != nil || lost == "" {
		return err
	}
	_, err = m.loseText(c, lost, now)
	return err
}

// loseText journals that the text of c is lost: c is resolved as text-lost
// and its text removed. It returns the refusal to give the caller.
func (m *Machine) loseText(c *command, lost string, now time.Time) (*Refusal, error) {
	r := base(c, now)
	r.From, r.To, r.Reason, r.Detail = c.state, StateResolved, ReasonTextLost, lost
	if err := m.commit(r); err != nil {
		return nil, err
	}
	return refusal(ReasonTextLost, c.id, "desk send %q is resolved: %s", c.id, lost), nil
}

// sweepTexts removes every stored text that no live desk send needs.
func (m *Machine) sweepTexts() error {
	ids, err := m.parts.Texts.List()
	if err != nil {
		return fmt.Errorf("command: list the side texts: %w", err)
	}
	for _, id := range ids {
		if c := m.cmds[id]; c != nil && c.live() {
			continue
		}
		if err := m.parts.Texts.Remove(id); err != nil {
			return fmt.Errorf("command: remove the side text of %q: %w", safeField(id, 70), err)
		}
	}
	if ts, ok := m.parts.Texts.(TempSweeper); ok {
		if err := ts.SweepTemp(); err != nil {
			return fmt.Errorf("command: sweep the partly written side texts: %w", err)
		}
	}
	m.textsLeft = nil
	return nil
}
