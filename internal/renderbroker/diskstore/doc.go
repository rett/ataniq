// Package diskstore keeps the render broker's two durable domains, the store
// and the witness (formats.md section 1), in private folders on a Linux disk.
// It is the host side of rbstate's Store and Witness: the core hands it a
// domain's whole canonical bytes and reads them back, and this package
// decides how they lie on the disk.
//
// # Layout
//
// Each domain has a folder of its own, mode 0700, that only its owner can
// reach: the subfolder "store" or "witness" of the state folder the caller
// names, which must be private too. The package makes, reads, lists and
// removes nothing in the state folder but its own subfolder, so other files
// can live there (the render state folder keeps the broker key beside the
// store). In the domain folder:
//
//   - root: the commit point, a canonical JSON object that holds the domain
//     without its envelopes, the name, size and sha256 of the file of each
//     envelope, and the sha256 of the whole domain;
//   - envelopes/: one file per envelope, named by the sha256 of its bytes;
//     the file holds the envelope's entry, and the name, size and sha256 of
//     each output body it keeps outside the entry;
//   - outputs/: in the store's folder, one file per output body, the raw
//     bytes (up to MaxOutputBytes each), named by their sha256.
//
// An open makes the domain folder and its subfolders when they are missing,
// and syncs the folder each one lies in before it returns, also when it was
// there already: a folder an earlier open made but did not sync is then
// durable too. A failed sync refuses the open.
//
// Every file is mode 0600. Every name is opened relative to the folder held
// open, with O_NOFOLLOW: a symbolic link, a file or folder of another user,
// one the group or others can reach, or anything but a plain file or folder
// is refused.
//
// # A write
//
// A save writes, for each envelope and output that changed, a temporary
// file in its folder, syncs it and renames it to its name (renameat), then
// syncs the folder. It then writes the root the same way and syncs the
// domain folder: renaming the root is the commit. A crash anywhere before it
// leaves the old root and every file it names in place, so the domain reads
// back as it was; a crash after it reads back the new one. Files no root
// names are removed after the commit, and temporary files at the next open.
//
// A save that fails once it has started writing breaks the store: every
// later save and load answers ErrBroken until the store is closed and opened
// again, which is a restart of the process. After a failed sync the kernel
// may have dropped the data it could not write, so nothing the process still
// holds is trusted. A save refused before it writes anything (bytes that are
// not a canonical domain, an output too large) leaves the store as it was.
//
// # A read
//
// A load reads the root and every file it names, checks each file's size
// and sha256 against the name the root or envelope file gives it, and
// checks the sha256 of the domain it puts back together against the root.
// Any difference is ErrDamaged. The bytes a load returns are exactly the
// bytes the last committed save was given.
//
// # One writer
//
// OpenStore and OpenWitness take an exclusive flock on the domain folder and
// hold it until Close, so one process at a time, and one Store or Witness
// in it, writes a domain. A second open answers ErrLocked at once.
package diskstore
