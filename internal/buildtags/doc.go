// Package buildtags reads which build tags an executable was built with and
// whether its bytes hold the dev build's mark. A release checker uses it to
// refuse a binary that is not a release build: the authority host's release
// builder and its no-AI check both do.
//
// Go writes the build tags into every executable's build information, so an
// executable built with the canary, owner-channel or dev launch build tag
// names it there ([TagsOf]). The dev launch build adds a second, independent
// sign: a constant text, the mark ([Mark]), in its own bytes, which a build
// with the tag carries and a release build never does. [Inspect] looks for
// both in one pass over a file's bytes and, for a Go executable whose build
// information cannot be read, says so ([Result.Unreadable]): an executable
// that is not a Go program with readable build information fails closed.
//
// The package is a leaf and an inert reader. It imports only the standard
// library and, of that, only what reading needs: no os, os/exec, os/signal,
// syscall, net, crypto/tls, unsafe, C or plugin (a test checks the list). It
// reads through an [io.ReaderAt] the caller opens, so a caller that confines
// its file reads (an [os.Root], a byte budget) keeps that confinement. It has
// no build constraint on any file: it is in every build.
//
// The mark is assembled at run time ([Mark]) and is never written whole in
// this package: not in a source file, a test, a fixture or a document, and so
// not in the binary of any program that links the package. The one place that
// holds it as a run of bytes is the dev build's own tagged file. Were it
// written whole here, the checker would carry the very sign it looks for, and
// a scan of the repository for the mark could not tell a checker from a dev
// build. A constant built by concatenation is folded by the compiler into one
// run of bytes, so it is built from a reversed text.
//
// The tag list and the mark are not dev-only code. The row that deletes the
// dev launch build tag and its files keeps both, with the refusals that use
// them, for good: a release must go on refusing such a binary after the tag
// is gone, and a binary built long ago with it is still such a binary.
//
// The tests build a small fixture program (testdata/fixture) with each tag and
// with the mark, through package buildtagstest, which only test files import.
// No file of the repository holds a build constraint that names a tag for it:
// the tags come from the command line of the test's own build only.
package buildtags
