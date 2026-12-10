//go:build !ataniq_devlaunch

package activation

// The release profile is the managed activation record of N6: signed by the
// owner, read with its signature and its signer pin, and with no member of its
// own beyond the shared ones. A build without the dev launch tag has this
// profile and no other; a dev record is not in it.

const (
	// Namespace is the SSHSIG namespace of the record's signature and the
	// prefix of its digest.
	Namespace = "ataniq.managed.activation.v1"
	// Format is the record's format member.
	Format = "ataniq-managed-activation"
)

// Waiver holds the members only a dev profile adds: none in a release build.
type Waiver struct{}

// encoded is the waiver as the encoder writes it: none in a release build.
func (w Waiver) encoded() Waiver { return w }

// signedProfile is nil: this profile's record is signed, so Verify and
// ParseSigners work.
func signedProfile() *Error { return nil }

// renderBuilds is false: a release record's builds holds the six executables
// and never the render pair.
const renderBuilds = false

// memberSet returns the member names the record's top level must have exactly.
func memberSet(any) []string { return baseKeys }

// waiver reads the profile's own members. The release profile has none.
func (d *dec) waiver(object) Waiver { return Waiver{} }

// validatePhase holds the rule of phase: 1 or 2.
func (r Record) validatePhase() *Error {
	if r.Phase != 1 && r.Phase != 2 {
		return invalid("phase: expected 1 or 2")
	}
	return nil
}

// validateLists holds the rules of the three lists: every one is required.
func (r Record) validateLists() *Error {
	if err := r.validateProfileDigests(); err != nil {
		return err
	}
	if err := r.validateReportDigest(); err != nil {
		return err
	}
	return r.validateProviders()
}

// validateWaiver holds the rules of the profile's own members: none.
func (r Record) validateWaiver() *Error { return nil }
