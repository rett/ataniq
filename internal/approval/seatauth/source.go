package seatauth

import (
	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

// sessionLen is the length of a gate session id.
const sessionLen = 16

// ValidSession reports whether s has the form of a gate session id: exactly 16
// lower-case hexadecimal digits. It is the rule of package presence's
// ValidSession, restated here because this package may not import presence; a
// test holds the two equal.
func ValidSession(s string) bool { return record.IsLowerHex(s, sessionLen) }

// checkPrincipal holds a principal the caller gave to its form: empty (the
// scratch owner channel) or one a record can hold.
func checkPrincipal(principal string) error {
	if principal != "" && !record.ValidPrincipalID(principal) {
		return ErrPrincipal
	}
	return nil
}

// SeatOnly refuses a source that is not a seat: its surface must be
// [ownerwire.SurfaceSeat], its session well formed ([ValidSession]), and it
// never the decider ([ErrNotSeat]); and a principal it names must be of its
// form ([ErrPrincipal]).
func SeatOnly(src ownerwire.Source) error {
	if src.Surface != ownerwire.SurfaceSeat || src.Decider || !ValidSession(src.Session) {
		return ErrNotSeat
	}
	return checkPrincipal(src.Principal)
}

// CheckGate holds the gate's values to their form ([ownerwire.Gate.Valid]):
// [ErrGate] when they are not.
func CheckGate(g ownerwire.Gate) error {
	if !g.Valid() {
		return ErrGate
	}
	return nil
}

// AssertionShaped reports whether an assertion is within the bounds of
// ownerwire.Assertion, which the gate's decoder holds it to before it is
// passed on. A call asks again before it takes a challenge, so that a caller
// that skipped the decoder burns nothing with it.
func AssertionShaped(a ownerwire.Assertion) bool {
	in := func(b []byte, min, max int) bool { return len(b) >= min && len(b) <= max }
	return in(a.CredentialID, ownerwire.MinCredentialIDBytes, ownerwire.MaxCredentialIDBytes) &&
		in(a.AuthenticatorData, ownerwire.MinAuthenticatorDataBytes, ownerwire.MaxAuthenticatorDataBytes) &&
		in(a.ClientDataJSON, 1, ownerwire.MaxClientDataBytes) &&
		in(a.Signature, 1, ownerwire.MaxSignatureBytes)
}

// InputOf is an assertion as the verifier takes it.
func InputOf(a ownerwire.Assertion) credkind.AssertionInput {
	return credkind.AssertionInput{
		CredentialID: a.CredentialID, ClientDataJSON: a.ClientDataJSON,
		AuthenticatorData: a.AuthenticatorData, Signature: a.Signature,
	}
}
