// Package activation is the owner-signed managed activation record: its
// format, its canonical encoder, its strict decoder, its digest, the check of
// its SSHSIG against a pinned signer, the pure checks every consumer makes, and
// one reader of the three fixed root-owned files.
//
// The record names the exact state the owner qualified (instance, home,
// witness, scope, phase, builds, profiles, providers). Four parts each verify
// it themselves, at the same fixed paths: the home, the daemon, the root
// launcher and the holder. Before the owner signs one, no record exists, and
// nothing managed starts. The paths are the build's layout
// (internal/hostlayout): the reader takes them from hostlayout.Current and
// nowhere else. RecordPath, SignaturePath and SignersPath are variables that
// hold the layout's values for a caller's comparison; the reader never reads
// them, and no exported function takes a path, so no config, flag or
// assignment can point two consumers at different files.
//
// The package has two profiles, chosen by the dev launch build tag. The release
// profile is the record above, signed by the owner. The dev profile
// (profile_devlaunch.go) is the dev waiver of a dev launch build: a root-owned
// file with no signature, which names the machine it is for and the time it
// ends, and the checks of the managed path that build lacks. Both share one
// decoder, one digest function (over their own namespace), one epoch, scope,
// phase and build-hash check, and one reader of root-owned files; the profile
// files supply the values and the extra rules. A release build is compiled
// without the dev profile, and its reader never reads a clock. A dev build
// verifies no signature: Verify and ParseSigners refuse every call there.
//
// The package reads the files of its profile (the release record, its signature
// and its pin; or the waiver and the production pins file) and the machine
// identity under a dev tag, and calls nothing else: it starts no process,
// opens no socket and makes no network or systemd call, and only the dev
// reader reads the clock, through a function the tests replace. It is a leaf:
// its non-test files import only the standard library, golang.org/x/sys/unix,
// ataniq/internal/assignment, ataniq/internal/assignment/wire,
// ataniq/internal/hostlayout and ataniq/internal/leadrole. The consumers pass
// their own values in as strings.
//
// A file is the RFC 8785 bytes of the record followed by exactly one LF.
// Decode refuses anything else, so a record has one byte form, and Digest, the
// signature and the file all cover the same bytes.
//
// A stop path never calls this package: stops and the brake must work with no
// record at all. Deactivation is root removing the record and its signature,
// which Load reports as Off.
package activation
