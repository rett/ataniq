package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"ataniq/internal/activation"
	"ataniq/internal/homeserve"
)

// seenName is the file of the highest activation epoch the home accepted, in
// the binding directory beside launches.head and never under the state root,
// so that a restore of the state root cannot roll it back.
const seenName = "activation.seen"

// maxSeenBytes bounds the file: a decimal epoch, a space, 64 hex digits, LF.
const maxSeenBytes = 20 + 1 + 64 + 1

// seenFile keeps the seen activation epoch for the backend. Only the backend
// calls Accept, inside a bind; the command never does.
type seenFile struct {
	dir string // the binding directory
	mu  sync.Mutex
}

var _ homeserve.EpochStore = (*seenFile)(nil)

// Seen returns the epoch and digest the home accepted, the zero value while
// the file is absent. A file that is not exactly one line "EPOCH DIGEST", or
// not the home's private regular 0600 file with one link, is an error.
func (s *seenFile) Seen() (activation.Seen, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := directory(s.dir, false)
	if err != nil {
		return activation.Seen{}, fmt.Errorf("%s: %w", seenName, err)
	}
	defer d.Close()
	return readSeen(d)
}

func readSeen(d *os.File) (activation.Seen, error) {
	ok, err := present(d, seenName)
	if err != nil || !ok {
		return activation.Seen{}, err
	}
	raw, err := readRegular(d, seenName, maxSeenBytes, true)
	if err != nil {
		return activation.Seen{}, fmt.Errorf("%s: %w", seenName, err)
	}
	return parseSeen(raw)
}

func parseSeen(raw []byte) (activation.Seen, error) {
	bad := fmt.Errorf("%s: expected one line EPOCH DIGEST", seenName)
	line, ok := bytes.CutSuffix(raw, []byte("\n"))
	if !ok {
		return activation.Seen{}, bad
	}
	fields := strings.Split(string(line), " ")
	if len(fields) != 2 || !lowerHex(fields[1], 64) {
		return activation.Seen{}, bad
	}
	epoch, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || epoch == 0 || strconv.FormatUint(epoch, 10) != fields[0] {
		return activation.Seen{}, bad
	}
	return activation.Seen{Epoch: epoch, Digest: fields[1]}, nil
}

// Accept records a higher epoch durably: through a temporary file, a sync, a
// rename and a sync of the directory. An epoch below the stored one is
// refused, and so is a stored file that cannot be read.
func (s *seenFile) Accept(v activation.Seen) error {
	if v.Epoch == 0 || !lowerHex(v.Digest, 64) {
		return fmt.Errorf("%s: not an epoch and a digest", seenName)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := directory(s.dir, false)
	if err != nil {
		return fmt.Errorf("%s: %w", seenName, err)
	}
	defer d.Close()
	cur, err := readSeen(d)
	if err != nil {
		return err
	}
	if v.Epoch < cur.Epoch {
		return errors.New(seenName + ": the epoch is below the one seen")
	}
	if err := replaceFile(d, seenName, []byte(strconv.FormatUint(v.Epoch, 10)+" "+v.Digest+"\n")); err != nil {
		return fmt.Errorf("%s: %w", seenName, err)
	}
	return nil
}
