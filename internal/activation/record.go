package activation

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadrole"
)

// The fixed values of the record and its files. Namespace (the SSHSIG
// namespace of a release record's signature and the prefix of its digest) and
// Format (the record's format member) are the build's profile's: see
// profile_release.go and profile_devlaunch.go.
const (
	// Schema is the record's schema member.
	Schema = 1
	// MaxRecordBytes is the longest record file.
	MaxRecordBytes = 16 << 10
	// MaxScope is the most entries of the scope list.
	MaxScope = 64
)

// RecordPath, SignaturePath and SignersPath are the paths of the three files,
// as the build's layout (internal/hostlayout) names them: root:root, not
// writable by group or others. The reader never reads these variables: it takes
// the paths from the layout itself, so assigning one cannot redirect Load. They
// exist so that a caller can compare its own layout with the record's.
var (
	RecordPath    = hostlayout.Current().RecordPath
	SignaturePath = hostlayout.Current().RecordSigPath
	SignersPath   = hostlayout.Current().RecordSignersPath
)

// The list bounds and identifier lengths of the record.
const (
	maxProfiles    = 64
	maxProviders   = 64
	maxProviderLen = 128
	maxRelease     = 64
	signedAtLayout = "2006-01-02T15:04:05Z"
)

// Record is the managed activation record, member by member. The wire forms
// are in the comments; a counter is a decimal string on the wire.
type Record struct {
	Format          string   // format
	Schema          int      // schema
	ActivationEpoch uint64   // activation_epoch, at least 1
	Instance        Instance // instance
	Home            Home     // home
	Witness         Witness  // witness
	Scope           []Scope  // scope, sorted by home then project
	Phase           int      // phase, 1 or 2
	Builds          Builds   // builds
	ProfileDigests  []string // profile_digests, sorted
	ReportDigest    string   // report_digest
	Providers       []Provider
	SignedAt        string // signed_at, information only
	// Waiver holds the members only the build's profile has: none in a release
	// build, the waiver's five in a dev launch build.
	Waiver Waiver
}

// Instance names the daemon: its authority (64 lower hex) and its incarnation
// (32 lower hex).
type Instance struct {
	Authority   string `json:"authority"`
	Incarnation string `json:"incarnation"`
}

// Home names the home as `ataniq-home pins` prints it. It has no log id: the
// launch log does not exist before the first record.
type Home struct {
	KeyID       string `json:"key_id"`      // SHA256: and 43 base64 characters
	LedgerID    string `json:"ledger_id"`   // 32 lower hex
	Store       string `json:"store"`       // printable ASCII, 1 to assignment.MaxReferenceBytes
	Incarnation string `json:"incarnation"` // 32 lower hex
}

// Slot is the witness slot, each member as the home's config holds it.
type Slot struct {
	Witness   string `json:"witness"`
	Authority string `json:"authority"`
	Store     string `json:"store"`
}

// Witness is the witness the home trusts.
type Witness struct {
	Slot            Slot
	SlotEpoch       uint64 // slot_epoch, at least 1
	PublicKeySHA256 string // public_key_sha256, 64 lower hex, WitnessKeySHA256 of the key
}

// Scope is one {home, project} pair the record covers. Home is a 64 lower hex
// authority, so a foreign home's project fits without a format change.
type Scope struct {
	Home    string `json:"home"`
	Project string `json:"project"`
}

// Builds is the release name and the SHA-256 (64 lower hex) of each executable.
// Render and RenderWitness are the render broker's and the render witness's:
// a dev waiver may hold the pair (both or neither, see renderBuilds), a release
// record never does, and an empty pair is no member of the file.
type Builds struct {
	Release       string `json:"release"`
	Ataniqd       string `json:"ataniqd"`
	Holder        string `json:"ataniq-holder"`
	Launcher      string `json:"ataniq-launcher"`
	Probe         string `json:"ataniq-probe"`
	Hook          string `json:"ataniq-hook"`
	Home          string `json:"ataniq-home"`
	Render        string `json:"ataniq-render,omitempty"`
	RenderWitness string `json:"ataniq-render-witness,omitempty"`
}

// Provider is a provider pack and the build qualified for it.
type Provider struct {
	Pack  string `json:"pack"`
	Build string `json:"build"`
}

// WitnessKeySHA256 is the form of the witness's public_key_sha256: the lower
// hex SHA-256 of the 32 raw Ed25519 key bytes, as the home's config holds the
// key.
func WitnessKeySHA256(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// printable reports whether s is lo to hi bytes of ASCII from first to '~'.
func printable(s string, first byte, lo, hi int) bool {
	if len(s) < lo || len(s) > hi {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < first || s[i] > '~' {
			return false
		}
	}
	return true
}

func identifier(s string) bool { return printable(s, ' ', 1, assignment.MaxReferenceBytes) }

func keyID(s string) bool {
	rest, ok := strings.CutPrefix(s, "SHA256:")
	if !ok || len(rest) != 43 {
		return false
	}
	b, err := base64.RawStdEncoding.Strict().DecodeString(rest)
	return err == nil && len(b) == sha256.Size
}

func release(s string) bool {
	if len(s) < 1 || len(s) > maxRelease {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'z') && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

func signedAt(s string) bool {
	t, err := time.Parse(signedAtLayout, s)
	return len(s) == len(signedAtLayout) && err == nil && t.UTC().Format(signedAtLayout) == s
}

// validate checks every rule of the record. The error names the member and the
// rule, never a value.
func (r Record) validate() *Error {
	if r.Format != Format {
		return invalid("format: expected %q", Format)
	}
	if r.Schema != Schema {
		return invalid("schema: expected %d", Schema)
	}
	if r.ActivationEpoch < 1 {
		return invalid("activation_epoch: expected at least 1")
	}
	if !lowerHex(r.Instance.Authority, 64) {
		return invalid("instance.authority: expected 64 lower hex")
	}
	if !lowerHex(r.Instance.Incarnation, 32) {
		return invalid("instance.incarnation: expected 32 lower hex")
	}
	if !keyID(r.Home.KeyID) {
		return invalid("home.key_id: expected an OpenSSH SHA256 fingerprint")
	}
	if !lowerHex(r.Home.LedgerID, 32) {
		return invalid("home.ledger_id: expected 32 lower hex")
	}
	if !identifier(r.Home.Store) {
		return invalid("home.store: expected a printable ASCII identifier within the length limit")
	}
	if !lowerHex(r.Home.Incarnation, 32) {
		return invalid("home.incarnation: expected 32 lower hex")
	}
	for _, f := range []struct{ name, value string }{
		{"witness", r.Witness.Slot.Witness}, {"authority", r.Witness.Slot.Authority}, {"store", r.Witness.Slot.Store},
	} {
		if !identifier(f.value) {
			return invalid("witness.slot.%s: expected a printable ASCII identifier within the length limit", f.name)
		}
	}
	if r.Witness.SlotEpoch < 1 {
		return invalid("witness.slot_epoch: expected at least 1")
	}
	if !lowerHex(r.Witness.PublicKeySHA256, 64) {
		return invalid("witness.public_key_sha256: expected 64 lower hex")
	}
	if err := r.validateScope(); err != nil {
		return err
	}
	if err := r.validatePhase(); err != nil {
		return err
	}
	if err := r.validateBuilds(); err != nil {
		return err
	}
	if err := r.validateLists(); err != nil {
		return err
	}
	if !signedAt(r.SignedAt) {
		return invalid("signed_at: expected YYYY-MM-DDTHH:MM:SSZ, a valid UTC time")
	}
	return r.validateWaiver()
}

// The three lists whose rules the profile chooses. A release record has all
// three; a dev waiver leaves out the ones that name a check it lacks.
func (r Record) validateProfileDigests() *Error {
	if n := len(r.ProfileDigests); n < 1 || n > maxProfiles {
		return invalid("profile_digests: expected 1 to %d entries", maxProfiles)
	}
	for i, d := range r.ProfileDigests {
		if !lowerHex(d, 64) {
			return invalid("profile_digests[%d]: expected 64 lower hex", i)
		}
		if i > 0 && r.ProfileDigests[i-1] >= d {
			return invalid("profile_digests[%d]: expected sorted entries without a duplicate", i)
		}
	}
	return nil
}

func (r Record) validateReportDigest() *Error {
	if !lowerHex(r.ReportDigest, 64) {
		return invalid("report_digest: expected 64 lower hex")
	}
	return nil
}

func (r Record) validateProviders() *Error {
	if n := len(r.Providers); n < 1 || n > maxProviders {
		return invalid("providers: expected 1 to %d entries", maxProviders)
	}
	for i, p := range r.Providers {
		if !printable(p.Pack, '!', 1, maxProviderLen) {
			return invalid("providers[%d].pack: expected 1 to %d printable ASCII characters", i, maxProviderLen)
		}
		if !printable(p.Build, '!', 1, maxProviderLen) {
			return invalid("providers[%d].build: expected 1 to %d printable ASCII characters", i, maxProviderLen)
		}
		if i > 0 {
			if q := r.Providers[i-1]; q.Pack > p.Pack || (q.Pack == p.Pack && q.Build >= p.Build) {
				return invalid("providers[%d]: expected entries sorted by pack then build without a duplicate", i)
			}
		}
	}
	return nil
}

func (r Record) validateScope() *Error {
	if n := len(r.Scope); n < 1 || n > MaxScope {
		return invalid("scope: expected 1 to %d entries", MaxScope)
	}
	for i, s := range r.Scope {
		if !lowerHex(s.Home, 64) {
			return invalid("scope[%d].home: expected 64 lower hex", i)
		}
		if !leadrole.ValidProject(s.Project) {
			return invalid("scope[%d].project: expected a valid project name", i)
		}
		if _, reserved := leadrole.ReservedOf(s.Project); reserved {
			return invalid("scope[%d].project: a throwaway or scratch project is not a managed project", i)
		}
		if i > 0 {
			if q := r.Scope[i-1]; q.Home > s.Home || (q.Home == s.Home && q.Project >= s.Project) {
				return invalid("scope[%d]: expected entries sorted by home then project without a duplicate", i)
			}
		}
	}
	return nil
}

func (r Record) validateBuilds() *Error {
	if !release(r.Builds.Release) {
		return invalid("builds.release: expected 1 to %d characters of 0-9, a-z, dot and hyphen", maxRelease)
	}
	for _, e := range executables {
		if !lowerHex(r.Builds.hash(e), 64) {
			return invalid("builds.%s: expected 64 lower hex", e)
		}
	}
	if r.Builds.Render == "" && r.Builds.RenderWitness == "" {
		return nil
	}
	if !renderBuilds {
		return invalid("builds: the render members are a dev waiver's only")
	}
	for _, e := range renderExecutables {
		if !lowerHex(r.Builds.hash(e), 64) {
			return invalid("builds.%s: expected 64 lower hex", e)
		}
	}
	return nil
}

// Executable names one of the executables of the record's builds.
type Executable string

// The six executables every record's builds holds, and the two of the render
// pair a dev waiver's builds may hold, by the member names of builds.
const (
	ExeAtaniqd       Executable = "ataniqd"
	ExeHolder        Executable = "ataniq-holder"
	ExeLauncher      Executable = "ataniq-launcher"
	ExeProbe         Executable = "ataniq-probe"
	ExeHook          Executable = "ataniq-hook"
	ExeHome          Executable = "ataniq-home"
	ExeRender        Executable = "ataniq-render"
	ExeRenderWitness Executable = "ataniq-render-witness"
)

var executables = []Executable{ExeAtaniqd, ExeHolder, ExeLauncher, ExeProbe, ExeHook, ExeHome}

// renderExecutables are the render pair, in the order of builds' members.
var renderExecutables = []Executable{ExeRender, ExeRenderWitness}

// hash returns the build hash of e, or "" for a name that is not an executable.
func (b Builds) hash(e Executable) string {
	switch e {
	case ExeAtaniqd:
		return b.Ataniqd
	case ExeHolder:
		return b.Holder
	case ExeLauncher:
		return b.Launcher
	case ExeProbe:
		return b.Probe
	case ExeHook:
		return b.Hook
	case ExeHome:
		return b.Home
	case ExeRender:
		return b.Render
	case ExeRenderWitness:
		return b.RenderWitness
	}
	return ""
}
