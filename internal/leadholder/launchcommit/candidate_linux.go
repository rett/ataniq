package launchcommit

import (
	"bytes"
	"slices"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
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
// hex values for this exchange. The caller is responsible for freshness.
type Facts struct {
	ApprovedSHA256       string
	Binding              wire.LaunchBinding
	DirectoryRole        string
	DirectoryLaunch      wire.LaunchID
	ActualBuild          wire.HolderBuild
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

// VerifyCandidate checks one offline candidate using the independent
// per-launch secret. It requires the workload credentials and final mount
// namespace described by delivery.Verify. Keep all inputs stable throughout.
// Success returns measurement counts only and grants no release authority.
func VerifyCandidate(c Candidate, f Facts, secret []byte) (delivery.Evidence, error) {
	return verifyCandidate(c, f, secret, delivery.Verify)
}

func verifyCandidate(c Candidate, f Facts, secret []byte,
	measure func(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error),
) (delivery.Evidence, error) {
	body, pin, err := managedprovision.DecodeCommitted(c.Wrapper, f.ApprovedSHA256)
	if err != nil || f.DirectoryRole != f.Binding.Role || f.DirectoryLaunch != f.Binding.Launch() {
		return delivery.Evidence{}, ErrInvalid
	}
	expected, err := Derive(c.Manifest, pin, Inputs{
		Binding: f.Binding, Definition: body, RequestedDigest: f.RequestedDigest,
		SandboxProfileDigest: f.SandboxProfileDigest, Declaration: f.Declaration,
		Policy: f.Policy, HelperSHA256: f.HelperSHA256,
	})
	if err != nil || f.ActualBuild != expected.Want.Build {
		return delivery.Evidence{}, ErrInvalid
	}
	layout, err := f.Layout.bindLayout()
	pinned := expected.Binds.Layout
	if err != nil || layout.Config != pinned.Config || layout.Tree != pinned.Tree ||
		!slices.Equal(layout.CoreRows, pinned.CoreRows) {
		return delivery.Evidence{}, ErrInvalid
	}

	if c.Offer.Binding != f.Binding || c.Offer.DaemonNonce != f.DaemonNonce || c.Hello.HolderNonce != f.HolderNonce ||
		wire.VerifyLaunchAuthHello(secret, c.Offer, c.Hello) != nil ||
		wire.VerifyLaunchAuthProof(secret, c.Offer, c.Hello, c.Proof) != nil {
		return delivery.Evidence{}, ErrInvalid
	}
	local := wire.VersionRange{Min: wire.LaunchAuthVersion, Max: wire.LaunchAuthVersion}
	if _, err := wire.NegotiateLaunchAuth(local, &c.Hello, expected.Want, c.Payload); err != nil ||
		!bytes.Equal(c.Payload, expected.Payload) {
		return delivery.Evidence{}, ErrInvalid
	}
	evidence, err := measure(expected.Manifest.Identity, expected.Binds, expected.Manifest)
	if err != nil {
		return delivery.Evidence{}, delivery.ErrDelivery
	}
	return evidence, nil
}
