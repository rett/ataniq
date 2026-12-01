package command

import "errors"

// ErrTextMissing is what TextStore.Get wraps when there is no text for the id.
var ErrTextMissing = errors.New("command: no side text for the command")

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

// sideText reads the text of the desk send c and checks it against the digest
// and size of its creation record. lost says why the text is lost (missing or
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
	return text, "", nil
}
