package seatkeys

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"ataniq/internal/approval/record"
	"golang.org/x/sys/unix"
)

// EnrollmentMarker holds the same canonical record as the first line after the header.
const EnrollmentMarker = "keys.enrolled"

// NewFor is how long a newly added credential is marked new. Only the
// enrollment's first credential can approve key changes during that time.
const NewFor = 24 * time.Hour

// Keep the gate words local to this leaf package, which cannot import ownerwire.
type changeError string

func (e changeError) Error() string    { return "seatkeys: " + string(e) }
func (e changeError) GateCode() string { return string(e) }

var (
	ErrProbation = changeError("key-probation")
	ErrClockBack = changeError("clock-back")

	// ErrFirstCredentialUncertain identifies the credential append after the
	// enrollment and marker synced, including when a later head update failed.
	ErrFirstCredentialUncertain = errors.New("seatkeys: first credential commit uncertain")
	ErrOwnerRecovery            = errors.New("seatkeys: owner recovery needed")
	ErrEnrolled                 = errors.New("seatkeys: first enrollment already completed")
)

// OpenGateKeys retains a refusing store on damage so the daemon can serve
// recovery refusals and the independent stop-only break-glass operation.
func OpenGateKeys(path string) (*KeyFile, error) {
	k, err := OpenKeys(path)
	if errors.Is(err, ErrDamaged) || errors.Is(err, ErrOwnerRecovery) || errors.Is(err, ErrNotPrivate) {
		return &KeyFile{damaged: errors.Join(ErrOwnerRecovery, err)}, nil
	}
	return k, err
}

func (k *KeyFile) writeMarker(r keyRecord) error {
	b, err := record.Marshal(&r, "record")
	if err != nil {
		return err
	}
	fd, err := unix.Openat(int(k.dir.Fd()), EnrollmentMarker, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), EnrollmentMarker)
	defer f.Close()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = k.dir.Sync()
	}
	if err != nil {
		k.broken = true
	}
	return err
}

// EnrollmentKeys returns the credentials for authentication. An empty result
// means the list is pristine. Keys remains the historical list for inspection.
func (k *KeyFile) EnrollmentKeys() ([]StoredKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.enrollmentLocked(); err != nil {
		return nil, err
	}
	return k.copyKeys(), nil
}

func (k *KeyFile) enrollmentLocked() error {
	if err := k.usable(); err != nil {
		if errors.Is(err, ErrClosed) {
			return err
		}
		return errors.Join(ErrOwnerRecovery, err)
	}
	if k.changed() {
		if err := k.verify(); err != nil {
			return errors.Join(ErrOwnerRecovery, err)
		}
	}
	fd, err := unix.Openat(int(k.dir.Fd()), EnrollmentMarker, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) && k.list.records == 0 {
		return nil
	}
	if err != nil {
		return errors.Join(ErrOwnerRecovery, err)
	}
	f := os.NewFile(uintptr(fd), EnrollmentMarker)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return errors.Join(ErrOwnerRecovery, err)
	}
	if !privateFile(info) || k.list.enrollment.Type != keyEnrolled {
		return ErrOwnerRecovery
	}
	want, err := record.Marshal(&k.list.enrollment, "record")
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(len(want)+1)))
	if err != nil {
		return errors.Join(ErrOwnerRecovery, err)
	}
	if !bytes.Equal(b, want) {
		return ErrOwnerRecovery
	}
	if !HasLiveOwnerPasskey(k.list.keys) {
		return ErrOwnerRecovery
	}
	return nil
}

// HasLiveOwnerPasskey reports whether any owner still has an unrevoked passkey.
func HasLiveOwnerPasskey(keys []StoredKey) bool {
	for _, key := range keys {
		if !key.Revoked && key.Class == ClassOwner && passkeyKind(key.Kind) {
			return true
		}
	}
	return false
}

// RecordPairRejection keeps rejection evidence separate so a rejected first
// pairing leaves the bootstrap list pristine.
func (k *KeyFile) RecordPairRejection(r RejectedPairing) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.enrollmentLocked(); err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(k.path), "pair-rejections.log")
	audit, err := openKeys(path, false)
	if err != nil {
		return err
	}
	return errors.Join(audit.AppendRejected(r), audit.Close())
}

// FirstAdded returns the display id of the enrollment's first credential, or
// "" on a pristine list. Pass the full EnrollmentKeys result in append order,
// including revoked keys. Neither revocation nor a clock step moves the exemption.
func FirstAdded(keys []StoredKey) string {
	if len(keys) == 0 {
		return ""
	}
	return keys[0].ID
}

func (s StoredKey) liveOwner(principal string) bool {
	return !s.Revoked && s.Class == ClassOwner && s.Principal == principal
}

func (l *keyList) probationary(key StoredKey, at time.Time) bool {
	return key.ID != FirstAdded(l.keys) && at.Sub(key.PairedAt) < NewFor
}

// checkSigner also checks the signed count so a change cannot land against
// a different number of live credentials.
func (l *keyList) checkSigner(principal, signer string, count int, at time.Time) error {
	i := l.find(signer)
	if i < 0 || !l.keys[i].liveOwner(principal) {
		return ErrKeyUnknown
	}
	live := 0
	for _, key := range l.keys {
		if key.liveOwner(principal) {
			live++
		}
	}
	if live != count {
		return ErrKeyUnknown
	}
	if l.probationary(l.keys[i], at) {
		return ErrProbation
	}
	return nil
}

// CardDigests holds the two full SHA-256 digests signed on a key-add card.
type CardDigests struct {
	CredentialSHA256 string
	KeySHA256        string
}

// AddOwnerKey commits a verified key-add decision. The caller supplies the
// wall time at commit and the newest record time in the control journal.
// The time of the earlier pairing confirmation does not count toward probation.
func (k *KeyFile) AddOwnerKey(principal, signer string, held NewKey, cardDigests CardDigests, count int, at, journalFloor time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.enrollmentLocked(); err != nil {
		return err
	}
	if at.Before(k.list.newestAt) || at.Before(journalFloor) {
		return ErrClockBack
	}
	if err := k.list.checkSigner(principal, signer, count, at); err != nil {
		return err
	}
	if held.Principal != principal {
		return ErrKeyUnknown
	}
	held.PairedAt = at
	r, err := k.addedRecord(held)
	if err != nil {
		return err
	}
	if record.Digest(r.CredentialID) != cardDigests.CredentialSHA256 || record.Digest(r.PublicKey) != cardDigests.KeySHA256 {
		return errors.New("seatkeys: held credential does not match the card")
	}
	_, err = k.appendKey(r, false)
	return err
}

// RemoveOwnerKey commits a verified decision against the current enrollment.
// A last-key removal enters recovery. Otherwise at least one remaining key
// must be able to approve a key change, even when the clock has moved back.
func (k *KeyFile) RemoveOwnerKey(principal, signer, target string, count int, at time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.enrollmentLocked(); err != nil {
		return err
	}
	i := k.list.find(target)
	if i < 0 || !k.list.keys[i].liveOwner(principal) {
		return ErrKeyUnknown
	}
	if err := k.list.checkSigner(principal, signer, count, at); err != nil {
		return err
	}
	if count > 1 {
		eligible := false
		for _, key := range k.list.keys {
			if key.ID != target && key.liveOwner(principal) && !k.list.probationary(key, at) {
				eligible = true
				break
			}
		}
		if !eligible {
			return ErrProbation
		}
	}
	return k.commit([]keyRecord{k.stamp(keyRevoked, at, target, 0)})
}
