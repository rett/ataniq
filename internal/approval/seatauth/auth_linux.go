package seatauth

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
)

// KeyStore is the list of the owner's deciding keys, the credentials of the
// phones he paired, as this package uses it: the reads and the writes the
// seat's own calls make, and no revocation, which is the desk's. An opened
// seatkeys.KeyFile is one, and so is the owner channel's KeyStore, whose
// types are seatkeys's.
//
// Every error of a store other than the three of package seatkeys that name a
// fact of the list ([seatkeys.ErrKeysFull], [seatkeys.ErrKeyExists] and
// [seatkeys.ErrKeyUnknown]) means the list cannot be used, and [KeysErr] makes
// it [ErrKeysUnavailable].
type KeyStore interface {
	// Keys returns every credential, in the order they were added.
	EnrollmentKeys() ([]seatkeys.StoredKey, error)
	// AddKey puts a credential on the list.
	AddFirstKey(n seatkeys.NewKey) (seatkeys.StoredKey, error)
	// AppendRejected journals a pairing the owner rejected.
	RecordPairRejection(r seatkeys.RejectedPairing) error
	// RaiseCounter records the sign counter a verified login or decision of
	// the credential with this display id reported: the list keeps the highest
	// seen and never lowers it, and a counter that is not higher writes
	// nothing. An id no credential has is [seatkeys.ErrKeyUnknown].
	RaiseCounter(id string, counter uint32, at time.Time) error
}

// Config is what an [Auth] is made of. Only Now is required.
type Config struct {
	// Keys is the list of keys. Without it every use of the list is
	// [ErrKeysUnavailable].
	Keys KeyStore
	// KindPolicy, when set, gives the policy of a project on the kinds of
	// credential (package credkind) that may decide its cards; ok false names a
	// project the caller does not know, which accepts no kind. Without it every
	// kind the verifier knows is accepted.
	KindPolicy func(project string) (p credkind.Policy, ok bool)
	// PairRand is the random source of the pairing codes, crypto/rand when nil.
	PairRand io.Reader
	// ChallengeRand is the random source of the challenges' ids and nonces,
	// crypto/rand when nil.
	ChallengeRand io.Reader
	// Now is the clock: the reading as the clock gave it, whose monotonic part
	// (when it has one) the lifetimes of challenges and pairings are measured
	// by, and the wall reading, which is what is shown and given to the list.
	// A caller that watches the clock for steps back gives its own reading.
	Now func() (raw, wall time.Time)
	// SeatLog, when set, is called with one line for each outstanding
	// challenge that expires or is dropped. A line names the gate session and
	// never holds anything the seat sent.
	SeatLog func(line string)
	// Notice, when set, is called with a line for the operator that is about
	// the host and no principal. NoticeAbout is called with a line about a
	// credential of a principal ("" for a legacy one), which the caller tells
	// the operator and that principal's notices. A caller that sets no
	// NoticeAbout gets those lines through Notice, without the principal. No
	// line goes to both.
	Notice      func(line string)
	NoticeAbout func(principal, line string)
}

// Auth is the seat's authentication: one [Store], the memory of the sign
// counters and the one pairing. It is safe for concurrent
// use; see the package documentation for what each lock guards.
type Auth struct {
	cfg   Config
	store *Store

	// cmu makes the compare and the raise of a sign counter one step, so that
	// verifications at once are compared in turn (see [Auth.Verified]). It
	// guards counters and roomTold: by display id, the highest counter a
	// verified assertion reported while the Auth lived, and the keys whose
	// counter the list had no room left to keep, which the operator was told
	// of. Both are in memory only. No code that holds cmu takes another lock of
	// this package.
	cmu      sync.Mutex
	counters map[string]uint32
	roomTold map[string]bool

	// pmu guards the one pairing and the state kept with it, and serialises the
	// pairing's calls, which read the list of keys under it. It is taken before
	// the list is read and never while cmu is held.
	pmu sync.Mutex
	pr  *pairing
}

// New makes an Auth with no outstanding challenge.
func New(cfg Config) (*Auth, error) {
	if cfg.Now == nil {
		return nil, errors.New("seatauth: Config.Now is required")
	}
	a := &Auth{cfg: cfg, store: NewStore(cfg.ChallengeRand, cfg.SeatLog)}
	a.pr = newPairing(cfg)
	return a, nil
}

func newPairing(cfg Config) *pairing {
	pr := &pairing{}
	pr.p = seatpair.NewPairing(cfg.PairRand, func() time.Time { return pr.at })
	return pr
}

// Store returns the Auth's store of challenges, which a caller that draws
// challenges of its own (a decision) uses with [Auth.SeatKey] and the rest.
func (a *Auth) Store() *Store { return a.store }

func (a *Auth) notice(line string) {
	if a.cfg.Notice != nil {
		a.cfg.Notice(line)
	}
}

// noticeAbout tells a line about a credential of a principal, to one of the two
// callbacks. The line itself never names the principal, since Notice may get it.
func (a *Auth) noticeAbout(principal, line string) {
	if a.cfg.NoticeAbout != nil {
		a.cfg.NoticeAbout(principal, line)
		return
	}
	a.notice(line)
}

// CredentialOf is a row of the list of keys as the verifier takes it.
func CredentialOf(k seatkeys.StoredKey) credkind.Credential {
	return credkind.Credential{
		Kind: k.Kind, CredentialID: k.CredentialID, SPKI: k.PublicKey, AAGUID: k.AAGUID,
		BackupEligible: k.BackupEligible, BackupState: k.BackupState && k.BackupEligible, SignCount: k.Counter,
	}
}

// FormatAAGUID writes an AAGUID in the lower-case 8-4-4-4-12 form of the wire,
// or "" when it is all zero.
func FormatAAGUID(id [16]byte) string {
	if id == ([16]byte{}) {
		return ""
	}
	h := hex.EncodeToString(id[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// KeysErr turns an error of the store into what this package answers. The
// facts of the list keep their own error; anything else means the list cannot
// be used, and the error is wrapped so that the log has it and the wire does
// not.
func KeysErr(err error) error {
	switch {
	case err == nil:
		return nil
	case err == seatkeys.ErrOwnerRecovery:
		return ErrOwnerRecovery
	case errors.Is(err, seatkeys.ErrOwnerRecovery):
		return fmt.Errorf("%w: %w", ErrOwnerRecovery, err)
	case errors.Is(err, seatkeys.ErrEnrolled):
		return ErrEnrolled
	case errors.Is(err, seatkeys.ErrKeysFull):
		return ErrKeysFull
	case errors.Is(err, seatkeys.ErrKeyUnknown):
		return ErrKeyUnknown
	case errors.Is(err, seatkeys.ErrKeyExists):
		return ErrCredentialInvalid
	}
	return fmt.Errorf("%w: %w", ErrKeysUnavailable, err)
}

// keyStore returns the list, or [ErrKeysUnavailable] when there is none.
func (a *Auth) keyStore() (KeyStore, error) {
	if a.cfg.Keys == nil {
		return nil, ErrKeysUnavailable
	}
	return a.cfg.Keys, nil
}

// usableKeys returns the list and its keys, or the error that says it cannot
// be used. Reading the list is the check that it can be.
func (a *Auth) usableKeys() (KeyStore, []seatkeys.StoredKey, error) {
	ks, err := a.keyStore()
	if err != nil {
		return nil, nil, err
	}
	keys, err := ks.EnrollmentKeys()
	if err != nil {
		return nil, nil, KeysErr(err)
	}
	return ks, keys, nil
}

// revokedOnList reports whether the full list, read as history, holds this
// credential of the principal as revoked. A store that cannot give its history,
// or a list that cannot be read, says no.
func (a *Auth) revokedOnList(principal, id string) bool {
	h, ok := a.cfg.Keys.(interface {
		Keys() ([]seatkeys.StoredKey, error)
	})
	if !ok {
		return false
	}
	all, err := h.Keys()
	if err != nil {
		return false
	}
	for _, k := range all {
		if k.ID == id && keyOf(k, principal) && k.Revoked {
			return true
		}
	}
	return false
}

// keyOf reports whether a credential on the list belongs to the principal:
// bound to it, or, for the scratch owner channel, bound to none.
func keyOf(k seatkeys.StoredKey, principal string) bool {
	return k.Principal == principal
}

// SeatKey finds the credential with this display id on the list, among the
// credentials of a principal: one that is not on it is [ErrKeyUnknown], one
// that is revoked [ErrKeyRevoked], and a list that cannot be used
// [ErrKeysUnavailable]. A credential of another principal, and a legacy one
// asked for by a principal, are not on it as far as the caller can tell: they
// are [ErrKeyUnknown], whether they were revoked or not.
func (a *Auth) SeatKey(principal, id string) (seatkeys.StoredKey, error) {
	_, keys, err := a.usableKeys()
	if err != nil {
		if errors.Is(err, ErrOwnerRecovery) && a.revokedOnList(principal, id) {
			// Owner recovery has no usable key, but a credential the list
			// shows as revoked is still told so, so that its session ends.
			// The answer is a refusal and grants nothing.
			return seatkeys.StoredKey{}, ErrKeyRevoked
		}
		return seatkeys.StoredKey{}, err
	}
	for _, k := range keys {
		if k.ID == id && keyOf(k, principal) {
			if k.Revoked {
				return seatkeys.StoredKey{}, ErrKeyRevoked
			}
			if k.Class != seatkeys.ClassOwner {
				return seatkeys.StoredKey{}, ErrKindRefused
			}
			return k, nil
		}
	}
	return seatkeys.StoredKey{}, ErrKeyUnknown
}

// Policy is the kind policy of a project: the one [Config].KindPolicy gives,
// every kind when there is none. ok is false for a project the policy does not
// know, which accepts no kind.
func (a *Auth) Policy(project string) (credkind.Policy, bool) {
	if a.cfg.KindPolicy == nil {
		return credkind.Policy{}, true
	}
	return a.cfg.KindPolicy(project)
}

// KindAccepted reports whether a stored kind is one the verifier knows and,
// for a project (a login has none: ""), one the project accepts.
func (a *Auth) KindAccepted(kind, project string) bool {
	if _, ok := credkind.ByName(kind); !ok {
		return false
	}
	if project == "" {
		return true
	}
	p, ok := a.Policy(project)
	return ok && p.Accepts(kind)
}

// Verified is what a verified assertion leaves: the counter it reported is
// raised on the list, and a counter that did not grow while one of the two is
// not zero is told as a possible clone. Neither refuses the assertion: a
// counter is a claim, and the highest one stays.
//
// The compare and the raise are one step under the counter lock, against the
// highest counter known now, not the one in k, the row read before the
// assertion was verified: two verifications at once read the same row, and the
// second of them, a copy that reports the counter the first raised, is told.
// The highest is the larger of the list's, read again under the lock, and the
// one kept in memory for the key. The memory keeps what the list cannot: the
// records of the counters share the list's spare room with rejected pairings,
// and once it is used up (seatkeys.ErrKeysFull) the list's counter stays where
// it was. Then the operator is told once for the key, and the counter is
// checked against the memory until the Auth is made again. A passkey that
// reports 0 every time, as a synced one does, needs no record and is never
// told.
func (a *Auth) Verified(k seatkeys.StoredKey, res credkind.Result, session string) {
	a.cmu.Lock()
	defer a.cmu.Unlock()
	stored := k.Counter
	if a.cfg.Keys != nil {
		if keys, err := a.cfg.Keys.EnrollmentKeys(); err == nil {
			for _, fresh := range keys {
				if fresh.ID == k.ID && fresh.Counter > stored {
					stored = fresh.Counter
				}
			}
		}
	}
	highest := max(stored, a.counters[k.ID])
	if (res.Counter != 0 || highest != 0) && res.Counter <= highest {
		a.noticeAbout(k.Principal, "the passkey "+k.ID+" reported a sign counter that did not grow, through gate session "+session+": it may have been copied; it was not refused")
	}
	if res.Counter > a.counters[k.ID] {
		if a.counters == nil {
			a.counters = map[string]uint32{}
		}
		a.counters[k.ID] = res.Counter
	}
	if res.Counter <= stored || a.cfg.Keys == nil {
		return
	}
	_, wall := a.cfg.Now()
	err := a.cfg.Keys.RaiseCounter(k.ID, res.Counter, wall)
	switch {
	case err == nil:
	case errors.Is(err, seatkeys.ErrKeysFull):
		if !a.roomTold[k.ID] {
			if a.roomTold == nil {
				a.roomTold = map[string]bool{}
			}
			a.roomTold[k.ID] = true
			a.noticeAbout(k.Principal, "the list of deciding keys has no room left for the sign counter of the passkey "+k.ID+
				": its highest counter is kept in memory only, until the daemon restarts, so after a restart a copy of it may go untold; a passkey that reports no counter, as a phone's synced passkey does, is not affected")
		}
	default:
		line := "the sign counter of the passkey " + k.ID + " could not be kept"
		if a.cfg.NoticeAbout != nil {
			// The error can name the list's file, so Notice does not get it.
			line += ": " + KeysErr(err).Error()
		}
		a.noticeAbout(k.Principal, line)
	}
}
