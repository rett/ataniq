package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
	"ataniq/internal/localask"
	"ataniq/internal/phoneapp"
	"ataniq/internal/phonectl"
)

// control does what the command on the computer asks for. Its errors are for the
// user, and the log has no code and no words.
type control struct {
	app   *phoneapp.App
	keys  *seatkeys.KeyFile
	queue *localask.Queue
	// settings are those of the start.
	settings phonectl.Settings
	log      func(string)
}

func (c *control) State() (phonectl.State, error) {
	keys, err := c.keys.Keys()
	if err != nil {
		return phonectl.State{}, fmt.Errorf("the list of the phones cannot be read: %w", err)
	}
	s := phonectl.State{
		Version: version, Origin: c.settings.Origin, Notices: c.settings.Notices, Open: len(c.queue.List()),
		Phones: []phonectl.Phone{},
	}
	for _, k := range keys {
		if !k.Revoked {
			s.Phones = append(s.Phones, phonectl.Phone{ID: k.ID, Paired: k.PairedAt.UTC()})
		}
	}
	return s, nil
}

func (c *control) StartPairing() (string, error) {
	code, err := c.app.StartPairing()
	if err != nil {
		return "", fmt.Errorf("a pairing cannot be started: %w", err)
	}
	c.log("a pairing was started on the computer")
	return code, nil
}

func (c *control) Pairing() phonectl.Pairing {
	p := c.app.Pairing()
	return phonectl.Pairing{Open: p.Open, Words: p.Words, ID: p.ID}
}

func (c *control) Confirm(id string) error {
	err := c.app.ConfirmPairing(id)
	switch {
	case err == nil:
		c.log("a phone was paired")
		return nil
	case errors.Is(err, seatpair.ErrNotPending), errors.Is(err, seatpair.ErrPendingID), errors.Is(err, seatpair.ErrPendingExpired):
		return errors.New("this pairing has ended: start a new one")
	case errors.Is(err, seatkeys.ErrKeysFull):
		return fmt.Errorf("the list of the phones is full: it holds %d, with those that were forgotten", seatkeys.MaxKeys)
	}
	return fmt.Errorf("the phone could not be paired: %w", err)
}

func (c *control) Reject() {
	c.app.EndPairing()
	c.log("the pairing was ended on the computer")
}

func (c *control) Forget(id string) error {
	err := c.keys.RevokeKeys([]string{id}, time.Now().Round(0))
	if errors.Is(err, seatkeys.ErrKeyUnknown) {
		return errors.New("there is no such phone")
	}
	if err != nil {
		return fmt.Errorf("the phone could not be forgotten: %w", err)
	}
	c.log("the phone " + id + " was forgotten")
	if err := c.app.ForgetNotices(id); err != nil {
		return fmt.Errorf("the phone is forgotten and can do nothing any more, but its address for notices could not be deleted: %w", err)
	}
	return nil
}

func (c *control) TestNotice(ctx context.Context) (phonectl.Test, error) {
	phones, taken, err := c.app.TestNotice(ctx)
	if errors.Is(err, phoneapp.ErrNoNotices) {
		return phonectl.Test{}, errors.New("notices are turned off in the settings")
	}
	// At the end of the time the numbers say how far it came.
	return phonectl.Test{Phones: phones, Taken: taken}, nil
}
