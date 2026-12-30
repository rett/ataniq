package launchcommit

import (
	"bytes"
	"slices"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
)

// Candidate holds untrusted documents and one control v3 transcript.
// Payload is the original launch spec, including every byte as received.
type Candidate struct {
	Wrapper, Manifest []byte
	Offer             wire.LaunchAuthOffer
	Hello             wire.LaunchAuthHello
	Proof             wire.LaunchAuthProof
	Payload           []byte
}

func (Candidate) String() string     { return "launchcommit.Candidate{redacted}" }
func (c Candidate) GoString() string { return c.String() }

// Facts must be verified outside the candidate. The approval covers the
// complete wrapper for Binding. DirectoryRole and DirectoryLaunch come
// from the current directory selection. ActualBuild identifies the running
// holder. The two nonce strings are the independently retained lower-case
// hex values for this exchange. ActualHelloSHA256 is the lower-case SHA-256
// of wire.EncodeLaunchAuthHello retained by the holder when it sent its
// hello, never computed from Candidate. The caller ensures freshness.
type Facts struct {
	ApprovedSHA256       string
	Binding              wire.LaunchBinding
	DirectoryRole        string
	DirectoryLaunch      wire.LaunchID
	ActualBuild          wire.HolderBuild
	ActualHelloSHA256    string
	DaemonNonce          string
	HolderNonce          string
	RequestedDigest      string
	SandboxProfileDigest string
	Layout               Layout
	Declaration          map[string][]byte
	Policy               *lp.Policy
	HelperSHA256         string
}

func (Facts) String() string     { return "launchcommit.Facts{redacted}" }
func (f Facts) GoString() string { return f.String() }

// Expectation owns the secret-free pins and derived requirements. Crossing into the
// workload requires separate authenticated transport bound to this launch.
type Expectation struct {
	Binds    lp.DeliveryBinds
	Manifest lp.DeliveryEvidence
	want     wire.LaunchRequirements
}

// DeliveryInputs supplies delivery.Verify in the final workload namespace.
func (e Expectation) DeliveryInputs() (lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) {
	return e.Manifest.Identity, e.Binds, e.Manifest
}

// VerifyCandidate runs only in the holder with the independent per-launch
// secret. Keep inputs stable throughout. Agreement proves neither receipt
// of an ACK nor delivery and grants no release authority.
func VerifyCandidate(c Candidate, f Facts, secret []byte) (Expectation, error) {
	body, pin, err := managedprovision.DecodeCommitted(c.Wrapper, f.ApprovedSHA256)
	if err != nil || f.DirectoryRole != f.Binding.Role || f.DirectoryLaunch != f.Binding.Launch() {
		return Expectation{}, ErrInvalid
	}
	expected, err := Derive(c.Manifest, pin, Inputs{
		Binding: f.Binding, Definition: body, RequestedDigest: f.RequestedDigest,
		SandboxProfileDigest: f.SandboxProfileDigest, Declaration: f.Declaration,
		Policy: f.Policy, HelperSHA256: f.HelperSHA256,
	})
	if err != nil || f.ActualBuild != expected.Want.Build {
		return Expectation{}, ErrInvalid
	}
	layout, err := f.Layout.bindLayout()
	pinned := expected.Binds.Layout
	if err != nil || layout.Config != pinned.Config || layout.Tree != pinned.Tree ||
		!slices.Equal(layout.CoreRows, pinned.CoreRows) {
		return Expectation{}, ErrInvalid
	}

	if c.Offer.Binding != f.Binding || c.Offer.DaemonNonce != f.DaemonNonce || c.Hello.HolderNonce != f.HolderNonce ||
		wire.VerifyLaunchAuthHello(secret, c.Offer, c.Hello) != nil ||
		wire.VerifyLaunchAuthProof(secret, c.Offer, c.Hello, c.Proof) != nil {
		return Expectation{}, ErrInvalid
	}
	// The v3 MACs omit the build, packs and capabilities. Negotiation
	// alone would accept an edited hello advertising extra support.
	hello, err := wire.EncodeLaunchAuthHello(c.Hello)
	if err != nil || managedprovision.Digest(hello) != f.ActualHelloSHA256 {
		return Expectation{}, ErrInvalid
	}
	local := wire.VersionRange{Min: wire.LaunchAuthVersion, Max: wire.LaunchAuthVersion}
	if _, err := wire.NegotiateLaunchAuth(local, &c.Hello, expected.Want, c.Payload); err != nil ||
		!bytes.Equal(c.Payload, expected.Payload) {
		return Expectation{}, ErrInvalid
	}
	return Expectation{Binds: expected.Binds, Manifest: expected.Manifest, want: expected.Want}, nil
}
