package ownerjournal

import (
	"errors"
	"time"

	"ataniq/internal/approval/seatkeys"
)

// This file is the journal's names for the list of the owner's paired seat
// credentials, which lives in package seatkeys. They are kept so that the owner
// channel and the daemon that import this package do not change: every type is
// an alias of seatkeys's, every constant equals seatkeys's, and every function
// only calls seatkeys. There is no rule of the list here, and no second copy of
// one.

// The errors that name a fact of the list are seatkeys's own values, so
// errors.Is finds them under either name.
var (
	ErrOwnerRecovery = seatkeys.ErrOwnerRecovery
	ErrEnrolled      = seatkeys.ErrEnrolled
	// ErrKeysFull is [seatkeys.ErrKeysFull].
	ErrKeysFull = seatkeys.ErrKeysFull
	// ErrKeyExists is [seatkeys.ErrKeyExists].
	ErrKeyExists = seatkeys.ErrKeyExists
	// ErrKeyUnknown is [seatkeys.ErrKeyUnknown].
	ErrKeyUnknown = seatkeys.ErrKeyUnknown
	// ErrHeadBehind is [seatkeys.ErrHeadBehind].
	ErrHeadBehind = seatkeys.ErrHeadBehind
	// ErrNoKeys is [seatkeys.ErrNoKeys].
	ErrNoKeys = seatkeys.ErrNoKeys
)

// The types of the list are seatkeys's.
type (
	// StoredKey is [seatkeys.StoredKey].
	StoredKey = seatkeys.StoredKey
	// NewKey is [seatkeys.NewKey].
	NewKey = seatkeys.NewKey
	// RejectedPairing is [seatkeys.RejectedPairing].
	RejectedPairing = seatkeys.RejectedPairing
	// KeysSnapshot is [seatkeys.KeysSnapshot].
	KeysSnapshot = seatkeys.KeysSnapshot
)

// The constants of the list equal seatkeys's.
const (
	// KeysFileName is [seatkeys.KeysFileName].
	KeysFileName = seatkeys.KeysFileName
	// KeysHeadFileName is [seatkeys.KeysHeadFileName].
	KeysHeadFileName = seatkeys.KeysHeadFileName
	// MaxKeys is [seatkeys.MaxKeys].
	MaxKeys = seatkeys.MaxKeys
	// MaxKeyRecords is [seatkeys.MaxKeyRecords].
	MaxKeyRecords = seatkeys.MaxKeyRecords
	// FingerprintWords is [seatkeys.FingerprintWords].
	FingerprintWords = seatkeys.FingerprintWords
	// DisplayIDLength is [seatkeys.DisplayIDLength].
	DisplayIDLength = seatkeys.DisplayIDLength

	minCredentialIDLen = seatkeys.MinCredentialIDLen
	maxCredentialIDLen = seatkeys.MaxCredentialIDLen
)

// storeSentinels pairs each error of seatkeys that this package's store has a
// name for with that name. The errors that name a fact of the list are the same
// values here and there and need no pair.
var storeSentinels = []struct{ keys, journal error }{
	{seatkeys.ErrLocked, ErrLocked},
	{seatkeys.ErrNotPrivate, ErrNotPrivate},
	{seatkeys.ErrDamaged, ErrDamaged},
	{seatkeys.ErrClosed, ErrClosed},
	{seatkeys.ErrUncertain, ErrUncertain},
}

// keysError is an error of seatkeys that is also the journal's own error:
// its text is the original's, and errors.Is finds the original and every
// sentinel of this package that the original matches.
type keysError struct {
	err     error
	journal []error
}

func (e *keysError) Error() string { return e.err.Error() }

func (e *keysError) Unwrap() []error { return append([]error{e.err}, e.journal...) }

// keysErr passes the error of a call of seatkeys to the caller of this package.
// It returns nil for nil, and an error that matches none of the five store
// errors of seatkeys unchanged. Otherwise it returns an error with the same text
// that also matches this package's name for each of them it matches, so a
// joined error that matches two matches both.
func keysErr(err error) error {
	if err == nil {
		return nil
	}
	var journal []error
	for _, s := range storeSentinels {
		if errors.Is(err, s.keys) {
			journal = append(journal, s.journal)
		}
	}
	if journal == nil {
		return err
	}
	return &keysError{err: err, journal: journal}
}

// KeyDisplayID is [seatkeys.KeyDisplayID].
func KeyDisplayID(credentialID []byte) string { return seatkeys.KeyDisplayID(credentialID) }

// KeyFile is the open list of the owner's paired credentials: the journal's
// name for [seatkeys.KeyFile]. Make one with [OpenKeys] and end it with
// [KeyFile.Close]. Its methods may be called from several goroutines.
type KeyFile struct {
	f *seatkeys.KeyFile
}

// OpenKeys opens the list in the file at path: [seatkeys.OpenKeys], with its
// errors that are the journal's own matching the journal's names.
func OpenKeys(path string) (*KeyFile, error) {
	f, err := seatkeys.OpenKeys(path)
	if err != nil {
		return nil, keysErr(err)
	}
	return &KeyFile{f: f}, nil
}

// OpenGateKeys retains the recovery refusal if enrollment evidence is damaged.
func OpenGateKeys(path string) (*KeyFile, error) {
	f, err := seatkeys.OpenGateKeys(path)
	if err != nil {
		return nil, keysErr(err)
	}
	return &KeyFile{f: f}, nil
}

// VerifyKeys checks the list in the file at path read only: [seatkeys.VerifyKeys],
// with its errors that are the journal's own matching the journal's names.
func VerifyKeys(path string) (KeysSnapshot, error) {
	s, err := seatkeys.VerifyKeys(path)
	return s, keysErr(err)
}

// Keys is [seatkeys.KeyFile.Keys].
func (k *KeyFile) Keys() ([]StoredKey, error) {
	keys, err := k.f.Keys()
	return keys, keysErr(err)
}

// AddKey is [seatkeys.KeyFile.AddKey].
func (k *KeyFile) AddKey(n NewKey) (StoredKey, error) {
	s, err := k.f.AddKey(n)
	return s, keysErr(err)
}

// RevokeKeys is [seatkeys.KeyFile.RevokeKeys].
func (k *KeyFile) RevokeKeys(ids []string, at time.Time) error {
	return keysErr(k.f.RevokeKeys(ids, at))
}

// AppendRejected is [seatkeys.KeyFile.AppendRejected].
func (k *KeyFile) AppendRejected(r RejectedPairing) error {
	return keysErr(k.f.AppendRejected(r))
}

// RaiseCounter is [seatkeys.KeyFile.RaiseCounter].
func (k *KeyFile) RaiseCounter(id string, counter uint32, at time.Time) error {
	return keysErr(k.f.RaiseCounter(id, counter, at))
}

// Close is [seatkeys.KeyFile.Close].
func (k *KeyFile) Close() error { return keysErr(k.f.Close()) }

func (k *KeyFile) AddFirstKey(n NewKey) (StoredKey, error) {
	s, err := k.f.AddFirstKey(n)
	return s, keysErr(err)
}
func (k *KeyFile) EnrollmentKeys() ([]StoredKey, error) {
	s, err := k.f.EnrollmentKeys()
	return s, keysErr(err)
}

func (k *KeyFile) RecordPairRejection(r RejectedPairing) error {
	return keysErr(k.f.RecordPairRejection(r))
}
