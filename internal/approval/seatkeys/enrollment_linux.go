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

var (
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
	for _, key := range k.list.keys {
		if !key.Revoked && key.Class == ClassOwner && passkeyKind(key.Kind) {
			return nil
		}
	}
	return ErrOwnerRecovery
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

// RemoveOwnerKey commits a verified decision against the current enrollment.
// Count is signed so that a card cannot unexpectedly remove the last key.
func (k *KeyFile) RemoveOwnerKey(principal, signer, target string, count int, at time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.enrollmentLocked(); err != nil {
		return err
	}
	live := 0
	signerOK, targetOK := false, false
	for _, key := range k.list.keys {
		if key.Revoked || key.Class != ClassOwner || key.Principal != principal {
			continue
		}
		live++
		signerOK = signerOK || key.ID == signer
		targetOK = targetOK || key.ID == target
	}
	if !signerOK || !targetOK || live != count {
		return ErrKeyUnknown
	}
	return k.commit([]keyRecord{k.stamp(keyRevoked, at, target, 0)})
}
