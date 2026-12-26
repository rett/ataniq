package leaddaemon

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/unitid"
)

// launchSecrets is the only place the daemon keeps a managed launch's secret
// (N7 5.1): 32 bytes from crypto/rand, drawn when the composer makes the
// launch's handle, kept in memory only, behind one mutex, keyed by the
// launch's holder unit name (one-to-one with the launch's stem). No file
// holds a secret, in stage 1 or after a restart, but the one named below: a
// restarted daemon has none and so proves no holder, views no lead and controls
// none; it stops the managed launches it finds open (N7 5.1, O3).
// managed-start-drive draws a secret at the composer's handle and forgets it
// when the launch is closed or retired.
//
// The one exception is a planned restart of a dev launch build. The daemon
// that stops writes the secrets of its released launches to a one-use file in
// memory storage, and the next daemon takes the file at its start and puts the
// secret of each lead that it takes back into its own table, as released. It
// stops the other launches as above. That code, with the table's two methods
// for it, is in devlaunch_handover_linux.go and in no other build.
//
// This file imports nothing that writes a file or encodes bytes: it can write
// no file and encode no secret. Every value that holds a secret formats
// without it.
type launchSecrets struct {
	mu      sync.Mutex
	r       io.Reader
	entries map[string]*heldSecret
}

// heldSecret is one launch's secret, in a fixed array that forget zeroes.
type heldSecret struct {
	b        [wire.LaunchAuthSecretSize]byte
	released bool
}

// Format prints that a secret is held, never a byte of it.
func (heldSecret) Format(f fmt.State, _ rune) { io.WriteString(f, "launch secret (redacted)") }

var (
	// errSecretKey is a key that is not a holder unit name.
	errSecretKey = errors.New("leaddaemon: a launch secret is keyed by a holder unit name")
	// errSecretHeld is a second draw for a holder that has a secret.
	errSecretHeld = errors.New("leaddaemon: the launch has a secret already")
	// errSecretDraw is a draw that did not give a whole secret.
	errSecretDraw = errors.New("leaddaemon: the launch secret cannot be drawn")
)

// newLaunchSecrets makes an empty table that draws from r; nil means
// crypto/rand.Reader.
func newLaunchSecrets(r io.Reader) *launchSecrets {
	if r == nil {
		r = rand.Reader
	}
	return &launchSecrets{r: r, entries: map[string]*heldSecret{}}
}

func holderKey(holder string) error {
	if _, p, err := unitid.ParseName(holder); err != nil || p != unitid.Holder {
		return errSecretKey
	}
	return nil
}

// draw reads exactly wire.LaunchAuthSecretSize bytes for the holder's launch,
// stores them and returns a fresh copy (fit for pk4Config.Secret). A short
// read, an all-zero draw, a name that is not a holder's and a holder that has
// a secret already store nothing.
func (s *launchSecrets) draw(holder string) ([]byte, error) {
	if err := holderKey(holder); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[holder] != nil {
		return nil, errSecretHeld
	}
	h := &heldSecret{}
	if _, err := io.ReadFull(s.r, h.b[:]); err != nil {
		clear(h.b[:])
		return nil, errSecretDraw
	}
	if err := wire.CheckLaunchAuthSecret(h.b[:]); err != nil {
		clear(h.b[:])
		return nil, errSecretDraw
	}
	s.entries[holder] = h
	return append([]byte(nil), h.b[:]...), nil
}

// secret returns a fresh copy of the holder's secret, and whether it has one.
func (s *launchSecrets) secret(holder string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.entries[holder]
	if h == nil {
		return nil, false
	}
	return append([]byte(nil), h.b[:]...), true
}

// markReleased records the drive's release while the launch is still held.
func (s *launchSecrets) markReleased(holder string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.entries[holder]
	if h == nil {
		return false
	}
	h.released = true
	return true
}

// releasedSecret gives the view source a copy only after the drive's release.
func (s *launchSecrets) releasedSecret(holder string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.entries[holder]
	if h == nil || !h.released {
		return nil, false
	}
	return append([]byte(nil), h.b[:]...), true
}

// forget zeroes the holder's secret and removes it. Forgetting a holder that
// has none does nothing.
func (s *launchSecrets) forget(holder string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.entries[holder]; h != nil {
		clear(h.b[:])
		delete(s.entries, holder)
	}
}

// Format prints the number of secrets held, never a byte of one.
func (s *launchSecrets) Format(f fmt.State, _ rune) {
	s.mu.Lock()
	n := len(s.entries)
	s.mu.Unlock()
	fmt.Fprintf(f, "launch secrets (%d held, redacted)", n)
}
