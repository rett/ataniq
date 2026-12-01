// Package seatkeys is the list of the owner's paired seat credentials: the
// public keys of the phones the owner paired, kept in an append-only file with
// a chain of digests and a head file beside it.
//
// The file format is the owner channel's, unchanged: the header
// "ataniq-ownerkeys 1" for the list ([OpenKeys], file keys.log) and
// "ataniq-ownerkeys-head 1" for its head (keys.head). Nothing is migrated: a
// list written before this package was made opens as it was.
//
// The package is a leaf. It imports package record, golang.org/x/sys/unix and
// the standard library, and no file of it has a build constraint that names a
// tag. It is built for Linux only: its files rely on file locks, on opening a
// file by its folder's descriptor and on renaming without replacing. Today it is
// called by the wrappers of package ownerjournal, which keep that package's
// names for it.
//
// # The file
//
// The file is lines of text. The first is a header naming the file's kind and
// version. Each later line is the hexadecimal SHA-256 digest of the line before
// it chained with this record, a space, and one record in the canonical JSON
// form of package record: a number, a type (added, revoked, rejected or
// counter), a time and the credential's display id, and for an added credential
// its id, its public key, its kind and the eight words of its fingerprint, and
// what its authenticator claimed at the pairing: its AAGUID, its backup
// eligibility and backup state, and its sign counter. A rejected pairing is
// written with its display id and words only, and a counter record with the
// display id and the new highest sign counter only. An added credential may name
// the enrolled control principal it is bound to; one that names none is a legacy
// credential, bound to none.
//
// The list only grows: a credential is added ([KeyFile.AddKey]), revoked
// ([KeyFile.RevokeKeys]; a revoked credential stays listed and is never made
// good again), and a rejected pairing is noted ([KeyFile.AppendRejected]) with
// its display id and words and no key. The highest sign counter of a credential
// is raised by [KeyFile.RaiseCounter] and never lowered. At most [MaxKeys]
// credentials are held, revoked ones included, and at most [MaxKeyRecords]
// records. The display id of a credential, [KeyDisplayID], is the first 8 bytes
// of the SHA-256 of its id, in hexadecimal.
//
// Every append is on the disk when it returns: the record is written and
// synced, then the head is written (a temporary name, synced, renamed over, the
// folder synced). The file is read, and every record of it checked, when it is
// opened, and the list is what that replay makes.
//
// # What is checked
//
// The same trust checks hold for the file, the head and the folder: the path is
// absolute and clean with no link as its last part, the folder is the user's own
// with mode 0700, the files are plain files of the user with mode 0600 and one
// name ([ErrNotPrivate]), and one open at a time holds the list ([ErrLocked]).
// A file that does not hold is refused with [ErrDamaged] and never repaired,
// started again or taken for an empty list, so a damaged file can never make
// the list empty.
//
// The digests find damage: a changed, missing, reordered or half-written
// record. They are not a signature: whoever can write the file can write digests
// that hold. Two things beside them keep the chain honest. While the list is
// open it is read again and checked whole before every append, and by
// [KeyFile.Keys] when the file's size, times or inode (or the head's) are not
// what they were when last checked, so damage in place, of the same length, is
// found, and the list is marked damaged and refuses every call with
// [ErrDamaged]. And the head file keeps the number of records and the digest of
// the last. At open a file with fewer records than the head, or whose digest at
// the head's count is not the head's, is damaged ("suffix lost"), so records
// lost from the end, a revocation among them, are found. A file ahead of the
// head by records that chain from it is a crash between the two writes (one
// record, or the several of one revocation of many credentials): it is accepted
// and the head is made right. A head missing for a list that has records is
// damage; for a list with none it is made. What remains: whoever can write both
// files can write both consistently. What keeps the files from being written is
// the folder's mode.
//
// [VerifyKeys] is the same checks read only, for a check from outside the
// daemon: the folder, the file and the head under the trust checks above, on
// the descriptors it holds, and the file's bytes under the replay of the open,
// with a head that must be exact. It creates, repairs, locks and writes nothing:
// where the open would make a list or a head, or make a lagging head right, it
// refuses ([ErrNoKeys], [ErrDamaged], [ErrHeadBehind]). It takes no lock, so it
// can run while a daemon holds the list; a record appended while it reads is
// refused, and it is run again.
//
// A list that fails a check is left as it is. A torn last line (a crash in the
// middle of an append, or a disk that lost its tail) makes the file damaged for
// good until the owner repairs it by hand, as follows: stop the daemon; keep a
// copy of keys.log and keys.head; read keys.head, whose second-to-last field is
// the number of records the list had when it last wrote the head, and count the
// whole lines of keys.log after its header; if the torn line is a partial line
// after as many whole records as the head says (or one more, which a crash
// between the append and the head would make), remove that partial line only,
// and start the daemon, which then repairs the head if it is one behind; if the
// file has fewer whole records than the head says, records were lost and the
// list must not be trusted: look at the copy, and put back the last good copy of
// both files, or start a new list and pair the phones again. Never edit
// keys.head to make a list open.
package seatkeys
