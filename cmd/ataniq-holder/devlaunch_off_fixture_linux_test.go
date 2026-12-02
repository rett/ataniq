//go:build linux && !ataniq_devlaunch

package main

import "ataniq/internal/activation"

// The managed fixture's activation record in a build without the dev launch
// tag, the release among them: a record signed by the fixture's owner key,
// verified with activation.Verify. Its dev launch counterpart is
// devlaunch_fixture_linux_test.go.

// fixtureSigned says the fixture's record is signed and can pin profile
// digests: the cases that need either exist only where it is true.
const fixtureSigned = true

// profileRecord sets the members of the build's profile: a release record has
// none.
func profileRecord(*activation.Record) {}

// verifyRecord is the build's reader of the fixture's file: the signature
// against the pin.
func verifyRecord(file []byte, sig string, pin []byte) (activation.Verified, error) {
	return activation.Verify(file, sig, pin)
}

// unverifiable makes the spec's record one the reader refuses: signed by
// another key than the pinned one.
func unverifiable(s *actSpec) { s.signer = testOtherActKey() }
