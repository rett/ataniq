package leaddaemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"golang.org/x/sys/unix"
)

// The clean seal binds elapsed-time evidence to the exact journal. A live
// pin has no seal. Never infer elapsed time from a wall-clock difference.
// Group lines in the same monotonic second by the last append (at most
// one second of extra waiting). One hour covers every managed rate limit.
type spendBand struct {
	Through uint64
	At      time.Duration
}

type spendClock struct {
	Boot  string
	Tick  time.Duration
	Bands []spendBand
	// A start request spends spacing without appending a record. Remember
	// its latest possible time across all targets, never the grant itself.
	Start *time.Duration
}

func monotonic() (time.Duration, error) {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	return time.Duration(ts.Nano()), err
}

func (c *spendClock) resume(boot string) error {
	now, err := monotonic()
	if err != nil {
		return err
	}
	return c.advance(boot, now)
}

func (c *spendClock) advance(boot string, now time.Duration) error {
	if boot != c.Boot {
		// Retain time already earned and credit only this boot's uptime.
		for i := range c.Bands {
			c.Bands[i].At -= c.Tick
		}
		if c.Start != nil {
			*c.Start -= c.Tick
		}
		c.Boot, c.Tick = boot, 0
	}
	if now < c.Tick {
		return errors.New("control monotonic clock regressed")
	}
	c.Tick = now
	for len(c.Bands) > 1 && c.Bands[1].At <= now-time.Hour {
		c.Bands = c.Bands[1:]
	}
	if len(c.Bands) > 0 && c.Bands[0].At < now-time.Hour {
		c.Bands[0].At = now - time.Hour
	}
	if c.Start != nil && *c.Start <= now-time.Hour {
		c.Start = nil
	}
	return nil
}

func (c *spendClock) append(n uint64) error {
	if err := c.resume(c.Boot); err != nil {
		return err
	}
	band := spendBand{n, c.Tick}
	if i := len(c.Bands) - 1; i >= 0 && c.Bands[i].At >= 0 && c.Bands[i].At/time.Second == c.Tick/time.Second {
		c.Bands[i] = band
	} else {
		c.Bands = append(c.Bands, band)
	}
	return nil
}

func (c *spendClock) age(n uint64) time.Duration {
	i := sort.Search(len(c.Bands), func(i int) bool { return c.Bands[i].Through >= n })
	if i == len(c.Bands) {
		return 0
	}
	return c.Tick - c.Bands[i].At
}

func (j *managedJournal) startSpent() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.active || !j.log.Available() {
		return errors.New("control journal unavailable")
	}
	if err := j.verifyPin(); err != nil {
		j.log.Break()
		return err
	}
	if err := j.clock.resume(j.clock.Boot); err != nil {
		j.log.Break()
		return err
	}
	at := j.clock.Tick
	j.clock.Start = &at
	return nil
}

func (j *managedJournal) cleanValue() string {
	b, _ := json.Marshal(j.clock)
	payload := j.value() + string(b) + "\n"
	return fmt.Sprintf("%s%x\n", payload, sha256.Sum256([]byte(payload)))
}

// sealDigest names a clean seal: the SHA-256, in hex, of the pin's bytes.
func sealDigest(seal string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(seal)))
}

// seal returns the digest of the seal that it published.
func (j *managedJournal) seal() (string, error) {
	// Include even an empty run and the initial header.
	if n := len(j.clock.Bands); n == 0 || j.clock.Bands[n-1].Through < j.lines {
		if err := j.clock.append(j.lines); err != nil {
			return "", err
		}
	} else if err := j.clock.resume(j.clock.Boot); err != nil {
		return "", err
	}
	// A failed sync must not make the live pin look sealed, even to a
	// reader that can see the dirty page cache. Publish only synced bytes.
	// A cut after rename leaves either a complete seal or a refusal.
	state := filepath.Dir(j.pin.Name())
	root, err := os.Open(state)
	if err != nil {
		return "", err
	}
	defer root.Close()
	path := filepath.Join(state, controlSeal)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	value := j.cleanValue()
	err = j.writePin(f, value)
	if err == nil {
		_, err = checkControlFile(f, j.uid)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if err = j.verifyPin(); err != nil {
		return "", err
	}
	if err = os.Rename(path, j.pin.Name()); err != nil {
		return "", err
	}
	if err = root.Sync(); err != nil {
		return "", err
	}
	return sealDigest(value), nil
}

// recoverSealed returns the digest of the seal that it accepted.
func (j *managedJournal) recoverSealed(boot string, now func() time.Time, restore func(*managedJournal) error) (string, error) {
	if err := j.readClean(); err != nil {
		return "", err
	}
	// resume advances the in-memory spending evidence. Keep the exact
	// original seal for the final check before opening for append.
	seal := j.cleanValue()
	if err := j.clock.resume(boot); err != nil {
		return "", err
	}
	if err := restore(j); err != nil {
		return "", err
	}
	if now().Before(j.newest) {
		return "", errors.New("control clock behind sealed history")
	}
	if err := j.verifyValue(seal); err != nil {
		return "", err
	}
	if err := j.checkHistorySize(); err != nil {
		return "", err
	}
	return sealDigest(seal), nil
}

func (j *managedJournal) readClean() error {
	info, err := checkControlFile(j.pin, j.uid)
	if err != nil {
		return err
	}
	// One hour of second buckets plus a boundary for older history.
	if info.Size() > 512<<10 {
		return errors.New("oversized control pin")
	}
	b, err := io.ReadAll(io.NewSectionReader(j.pin, 0, info.Size()))
	if err != nil {
		return err
	}
	parts := bytes.Split(b, []byte{'\n'})
	if len(parts) != 4 || json.Unmarshal(parts[1], &j.clock) != nil || string(b) != j.cleanValue() {
		return errors.New("unsealed run or control journal does not match its pin")
	}
	c := j.clock
	bad := errors.New("invalid control spending evidence")
	if c.Tick < 0 || (c.Boot == "" && j.lines != 2) || c.Start != nil && (*c.Start > c.Tick || *c.Start < c.Tick-time.Hour) {
		return bad
	}
	var n uint64
	at := c.Tick - time.Hour
	for _, band := range c.Bands {
		if band.Through <= n || band.At < at || band.At > c.Tick {
			return bad
		}
		n, at = band.Through, band.At
	}
	if n != j.lines {
		return bad
	}
	return j.checkHistorySize()
}

func (j *managedJournal) checkHistorySize() error {
	history, err := checkControlFile(j.history, j.uid)
	if err != nil || history.Size() != j.size {
		return errors.New("control history changed during verification")
	}
	return nil
}
