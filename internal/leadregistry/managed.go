package leadregistry

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"

	"ataniq/internal/assignment/wire"
)

// ErrCrossMode means the journal is of the other mode than the open that was
// asked for: OpenManaged refuses a journal of version 1 or 2 (scratch), and
// Open refuses one of version 3 (managed). So do the calls that exist for one
// mode only, on a registry of the other. Nothing is written first.
var ErrCrossMode = errors.New("leadregistry: the registry is of the other mode (version 3 is managed; versions 1 and 2 are scratch)")

// HomePins are what a managed registry is pinned to, from the caller's
// configuration and never read from the registry itself: the home's public
// key, the ledger and the launch log it serves, and the boot the daemon runs
// in. The registry reads no file for them.
type HomePins struct {
	// Key is the home's Ed25519 public key. Every binding the registry
	// records is verified against it.
	Key ed25519.PublicKey
	// LedgerID is the home ledger's ID: 32 lower-case hex digits.
	LedgerID string
	// LaunchLogID is the launch log's ID (launchrec Header.LogID): 32
	// lower-case hex digits. A new log needs a new registry.
	LaunchLogID string
	// BootID is the current boot's identity, as the caller read it from
	// /proc/sys/kernel/random/boot_id: 36 bytes of lower-case hex, with dashes
	// at 8, 13, 18 and 23.
	BootID string
}

func (p HomePins) validate() error {
	switch {
	case len(p.Key) != ed25519.PublicKeySize:
		return invalid("home key is not an Ed25519 public key")
	case len(p.LedgerID) != 32 || !isLowerHex([]byte(p.LedgerID)):
		return invalid("ledger id is not 32 lower-case hex characters")
	case len(p.LaunchLogID) != 32 || !isLowerHex([]byte(p.LaunchLogID)):
		return invalid("launch log id is not 32 lower-case hex characters")
	case !validBootID(p.BootID):
		return invalid("boot id is not a boot identity")
	}
	return nil
}

func (p HomePins) clone() HomePins {
	p.Key = append(ed25519.PublicKey(nil), p.Key...)
	return p
}

// keyID is the header's home_key_id.
func (p HomePins) keyID() string { return wire.KeyID(p.Key) }

// validBootID has the shape of a boot identity: 36 bytes of lower-case hex
// with dashes at 8, 13, 18 and 23.
func validBootID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validKeyID has the form of wire.KeyID: "SHA256:" and 43 unpadded standard
// base64 characters of a 32-byte digest.
func validKeyID(s string) bool {
	rest, ok := strings.CutPrefix(s, "SHA256:")
	if !ok || len(rest) != 43 {
		return false
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(rest)
	return err == nil && len(raw) == 32
}

// validHomeMembers checks the three members a version 3 header adds.
func validHomeMembers(keyID, ledgerID, launchLogID string) bool {
	return validKeyID(keyID) &&
		len(ledgerID) == 32 && isLowerHex([]byte(ledgerID)) &&
		len(launchLogID) == 32 && isLowerHex([]byte(launchLogID))
}

// Managed reports whether the registry is a managed one (version 3), opened by
// OpenManaged.
func (r *Registry) Managed() bool { return r.pins != nil }

// v3 reports whether the registry reads and writes the version 3 records.
func (r *Registry) v3() bool { return r.pins != nil }

// LaunchHead returns the highest launch sequence of a binding the registry
// records: 0 for none, and always 0 for a registry that is not managed. The
// home client sends it as registry_launch_seq.
func (r *Registry) LaunchHead() (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, ErrClosed
	}
	return r.launchSeq, nil
}
