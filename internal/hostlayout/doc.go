// Package hostlayout is the one table of every fixed host path, account name,
// group name, executable name and unit prefix of the managed code.
//
// The table is data: a [Layout] value of strings, returned by [Current]. The
// production values are in every build. The dev launch values exist only in a
// build with the dev launch tag, and there [Current] returns them instead.
// The production values stay in that build too, because the refusals that
// protect a production host name production paths.
//
// The package is a leaf. It is pure data and read-only checks over arguments:
// it has no caller of its own, opens no socket, starts no unit, writes no file
// and does no I/O at package level. The checks of a dev build read only
// through the [io/fs.FS] root and the strings their caller gives them, so a
// test can run them over a temporary tree, and a process reads its real host
// by passing the root of the host's file system. Nothing here starts a managed
// lead or a unit.
//
// The checks of the dev build refuse, and never repair: a production marker
// found under the root, an executable outside the dev trust root, a key whose
// fingerprint is listed as a production key, a machine other than the one a
// waiver names, and a start after the compiled sunset date. The sunset date
// stops starts only; stops of running units still work. Every refusal is a
// [Refusal] with a stable code, so a caller can log the code and the marker.
//
// A dev build is never paired with the canary or the owner channel tag: a
// file of this package names the three tags together only so that the pairing
// fails to build.
//
// Packages in the desk binary's closure and in the closure of the repository's
// ./tests/ package never import this package. They take the paths they need as
// arguments.
package hostlayout
