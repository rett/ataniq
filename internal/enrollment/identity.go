package enrollment

import (
	"encoding/json"

	"ataniq/internal/checkpoint"
)

// Identity pins the locked root and regular ledger file at enrollment. The
// filesystem members are the f_fsid of fstatfs, which belongs to the filesystem
// (on btrfs to the subvolume) and not to one mount or one boot.
//
// An Identity read from a version 1 record holds that record's device numbers
// instead, and its exported members are zero. The two forms never compare
// equal, and only the version 2 form is written into a new record.
type Identity struct {
	RootFilesystem, RootInode, LedgerFilesystem, LedgerInode uint64

	version1 bool
	device   identityV1
}

// identityV1 is the pin of a version 1 record: st_dev and st_ino. A device
// number can change with a boot, so a new record never holds one.
type identityV1 struct{ RootDevice, RootInode, LedgerDevice, LedgerInode uint64 }

// identityV2 has the members of a version 2 record, in their order.
type identityV2 struct{ RootFilesystem, RootInode, LedgerFilesystem, LedgerInode uint64 }

func (i Identity) version() int {
	if i.version1 {
		return 1
	}
	return 2
}

// complete reports whether a version 2 pin names both filesystems.
func (i Identity) complete() bool { return i.RootFilesystem != 0 && i.LedgerFilesystem != 0 }

// MarshalJSON writes the form the identity was read in or made with.
func (i Identity) MarshalJSON() ([]byte, error) {
	if i.version1 {
		return json.Marshal(i.device)
	}
	return json.Marshal(identityV2{i.RootFilesystem, i.RootInode, i.LedgerFilesystem, i.LedgerInode})
}

// UnmarshalJSON accepts exactly one of the two forms, byte for byte. A version
// 2 pin without a filesystem identifier pins nothing and is refused.
func (i *Identity) UnmarshalJSON(raw []byte) error {
	var old identityV1
	if exactJSON(raw, &old) == nil {
		*i = Identity{version1: true, device: old}
		return nil
	}
	var v identityV2
	if err := exactJSON(raw, &v); err != nil {
		return err
	}
	pin := Identity{RootFilesystem: v.RootFilesystem, RootInode: v.RootInode, LedgerFilesystem: v.LedgerFilesystem, LedgerInode: v.LedgerInode}
	if !pin.complete() {
		return checkpoint.ErrRefused
	}
	*i = pin
	return nil
}

// liveIdentity is what the open root and ledger are now, in both forms, so
// that a pin is compared in the form it was made in.
type liveIdentity struct {
	device     identityV1
	filesystem Identity
	err        error // why a filesystem identifier could not be read
}

// like returns the live identity in the form of pin.
func (l liveIdentity) like(pin Identity) Identity {
	if pin.version1 {
		return Identity{version1: true, device: l.device}
	}
	return l.filesystem
}

// match refuses a pin that is not the live root and ledger. A version 1 pin
// needs no filesystem identifier and is not affected by a failure to read one.
func (l liveIdentity) match(pin Identity) error {
	if !pin.version1 {
		if l.err != nil {
			return refuse(Insecure, l.err)
		}
		if !pin.complete() {
			return refuse(IdentityMismatch, nil)
		}
	}
	if l.like(pin) != pin {
		return refuse(IdentityMismatch, nil)
	}
	return nil
}
