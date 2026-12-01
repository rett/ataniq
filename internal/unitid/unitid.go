package unitid

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrInvalid is wrapped by every refusal of this package.
var ErrInvalid = errors.New("unitid: invalid")

// Purpose says which unit of a launch a name is for. The set is closed.
type Purpose string

const (
	// Holder is the purpose of the unit that runs the lead's holder.
	Holder Purpose = "holder"
	// Workload is the purpose of the unit that runs the lead's workload.
	Workload Purpose = "workload"
)

// Valid reports whether p is one of the closed set of purposes.
func (p Purpose) Valid() bool { return p == Holder || p == Workload }

// Lengths and words of the scheme.
const (
	// AuthorityLen is the length of an authority, in lower-case hex digits.
	AuthorityLen = 64
	// IncarnationLen is the length of an incarnation, in lower-case hex
	// digits.
	IncarnationLen = 32
	// IntentLen is the length of a launch intent, in lower-case hex digits.
	IntentLen = 32
	// StemLen is the length of the digest prefix that a unit name carries,
	// in lower-case hex digits.
	StemLen = 32
	// MaxNameLen is the length of the longest unit name, a workload name.
	// Every name of a purpose has the same length.
	MaxNameLen = len(namePrefix) + StemLen + 1 + len(Workload) + len(nameSuffix)

	// MaxNameElement is the longest project or feature name, in bytes.
	MaxNameElement = 63

	version    = "2"
	domain     = "ataniq.unit.v2\x00"
	namePrefix = "ataniq-m2-"
	nameSuffix = ".service"
)

// Launch names one launch of a role: its epoch, from 1, and its intent, 32
// lower-case hex digits.
type Launch struct {
	Epoch  uint64
	Intent string
}

// Tuple is the U1 unit tuple of a managed launch.
type Tuple struct {
	// Authority is the daemon's instance authority: 64 lower-case hex digits.
	Authority string
	// Incarnation is the daemon's store incarnation: 32 lower-case hex
	// digits.
	Incarnation string
	// Role is the canonical role string: "supervisor", "<project>/lead" or
	// "<project>/coord/<feature>".
	Role string
	// Launch is the launch of Role.
	Launch Launch
	// Parent is the launch of the lead a coordinator lives under. It is
	// present if and only if Role is a coordinator.
	Parent *Launch
}

// RoleKind is the kind of a role string. The zero RoleKind is not a role.
type RoleKind uint8

const (
	// RoleLead is "<project>/lead".
	RoleLead RoleKind = 1
	// RoleSupervisor is "supervisor".
	RoleSupervisor RoleKind = 2
	// RoleCoordinator is "<project>/coord/<feature>".
	RoleCoordinator RoleKind = 3
)

// ClassifyRole checks role against the strict grammar and returns its kind.
// It accepts exactly the canonical strings and nothing else.
func ClassifyRole(role string) (RoleKind, error) {
	if role == "supervisor" {
		return RoleSupervisor, nil
	}
	if parts := strings.Split(role, "/"); len(parts) == 3 && parts[1] == "coord" {
		if err := checkName("role project", parts[0]); err != nil {
			return 0, err
		}
		if err := checkName("role feature", parts[2]); err != nil {
			return 0, err
		}
		return RoleCoordinator, nil
	}
	project, ok := strings.CutSuffix(role, "/lead")
	if !ok {
		return 0, fmt.Errorf("%w: role is not \"supervisor\", \"<project>/lead\" or \"<project>/coord/<feature>\"", ErrInvalid)
	}
	if err := checkName("role project", project); err != nil {
		return 0, err
	}
	return RoleLead, nil
}

// checkName checks a project or feature name: 1 to 63 bytes of a-z, 0-9 and
// hyphen, neither starting nor ending with a hyphen.
func checkName(what, name string) error {
	if name == "" {
		return fmt.Errorf("%w: %s is empty", ErrInvalid, what)
	}
	if len(name) > MaxNameElement {
		return fmt.Errorf("%w: %s is longer than %d bytes", ErrInvalid, what, MaxNameElement)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i != 0 && i != len(name)-1:
		default:
			return fmt.Errorf("%w: %s has a byte outside a-z, 0-9 and an inner hyphen", ErrInvalid, what)
		}
	}
	return nil
}

// lowerHex reports whether s is exactly n lower-case hex digits.
func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func checkHex(what, s string, n int) error {
	if !lowerHex(s, n) {
		return fmt.Errorf("%w: %s must be exactly %d lower-case hex digits", ErrInvalid, what, n)
	}
	return nil
}

func (l Launch) validate(what string) error {
	if l.Epoch < 1 {
		return fmt.Errorf("%w: %s epoch must be at least 1", ErrInvalid, what)
	}
	return checkHex(what+" intent", l.Intent, IntentLen)
}

// Validate returns an error wrapping [ErrInvalid] and naming the first member
// that is not valid, or nil. The parent must be present if and only if the
// role is a coordinator.
func (t Tuple) Validate() error {
	if err := checkHex("authority", t.Authority, AuthorityLen); err != nil {
		return err
	}
	if err := checkHex("incarnation", t.Incarnation, IncarnationLen); err != nil {
		return err
	}
	kind, err := ClassifyRole(t.Role)
	if err != nil {
		return err
	}
	if err := t.Launch.validate("role"); err != nil {
		return err
	}
	switch {
	case kind == RoleCoordinator && t.Parent == nil:
		return fmt.Errorf("%w: a coordinator needs a parent launch", ErrInvalid)
	case kind != RoleCoordinator && t.Parent != nil:
		return fmt.Errorf("%w: only a coordinator has a parent launch", ErrInvalid)
	case t.Parent != nil:
		return t.Parent.validate("parent")
	}
	return nil
}

// CanonicalBytes returns the bytes the digest covers: the domain string
// "ataniq.unit.v2\x00", then these members, each as a 4-byte big-endian
// length and its bytes: the version "2", the authority, the incarnation, the
// role, the role epoch in decimal, the intent, the parent epoch in decimal
// and the parent intent. An absent parent is two zero lengths. An invalid
// tuple is refused, never encoded.
func (t Tuple) CanonicalBytes() ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	members := [8]string{
		version, t.Authority, t.Incarnation, t.Role,
		strconv.FormatUint(t.Launch.Epoch, 10), t.Launch.Intent,
	}
	if t.Parent != nil {
		members[6] = strconv.FormatUint(t.Parent.Epoch, 10)
		members[7] = t.Parent.Intent
	}
	size := len(domain)
	for _, m := range members {
		size += 4 + len(m)
	}
	out := make([]byte, 0, size)
	out = append(out, domain...)
	for _, m := range members {
		out = binary.BigEndian.AppendUint32(out, uint32(len(m)))
		out = append(out, m...)
	}
	return out, nil
}

// Digest is the SHA-256 of the canonical bytes of a valid tuple. The zero
// Digest is invalid and gives no name; only [Tuple.Digest] yields a usable
// one.
type Digest struct {
	sum   [sha256.Size]byte
	valid bool
}

// Digest derives the digest of t. It refuses an invalid tuple.
func (t Tuple) Digest() (Digest, error) {
	b, err := t.CanonicalBytes()
	if err != nil {
		return Digest{}, err
	}
	return Digest{sum: sha256.Sum256(b), valid: true}, nil
}

// Valid reports whether d came from a successful derivation.
func (d Digest) Valid() bool { return d.valid }

// String returns the 64 lower-case hex digits of the digest, the
// "tuple_digest" of the launch record, or "" for the zero Digest.
func (d Digest) String() string {
	if !d.valid {
		return ""
	}
	return hex.EncodeToString(d.sum[:])
}

// UnitName returns "ataniq-m2-" + the first 32 hex digits of the digest + "-"
// + purpose + ".service". The purpose is not part of the digest: the names of
// one launch share one stem. The zero Digest and a purpose outside the closed
// set are refused, with no name.
func (d Digest) UnitName(p Purpose) (string, error) {
	if !d.valid {
		return "", fmt.Errorf("%w: digest is the zero digest", ErrInvalid)
	}
	if !p.Valid() {
		return "", fmt.Errorf("%w: purpose %q is not holder or workload", ErrInvalid, string(p))
	}
	return namePrefix + hex.EncodeToString(d.sum[:StemLen/2]) + "-" + string(p) + nameSuffix, nil
}

// UnitName derives the digest of t and returns its unit name for p.
func (t Tuple) UnitName(p Purpose) (string, error) {
	d, err := t.Digest()
	if err != nil {
		return "", err
	}
	return d.UnitName(p)
}

// ParseName reads the syntax of a one-use unit name and returns its 32-hex
// stem and its purpose. It refuses everything that is not exactly
// "ataniq-m2-<32 lower-case hex>-<holder|workload>.service": legacy names, an
// unknown purpose, a missing or repeated suffix, an instance mark, any extra
// byte.
//
// A parse proves only syntax. It does not say that any launch has this name,
// that any tuple derives it or that a unit of this name is ours: a well-formed
// name of random hex parses. Only recomputing the name from a signed launch
// record binds it. ParseName never returns a [Tuple], and the package has no
// function that maps a name back to one.
func ParseName(name string) (stem string, p Purpose, err error) {
	rest, ok := strings.CutPrefix(name, namePrefix)
	if !ok {
		return "", "", fmt.Errorf("%w: unit name does not start with %q", ErrInvalid, namePrefix)
	}
	rest, ok = strings.CutSuffix(rest, nameSuffix)
	if !ok {
		return "", "", fmt.Errorf("%w: unit name does not end with %q", ErrInvalid, nameSuffix)
	}
	stem, purpose, ok := strings.Cut(rest, "-")
	if !ok || !lowerHex(stem, StemLen) {
		return "", "", fmt.Errorf("%w: unit name stem is not %d lower-case hex digits and a hyphen", ErrInvalid, StemLen)
	}
	p = Purpose(purpose)
	if !p.Valid() {
		return "", "", fmt.Errorf("%w: unit name purpose %q is not holder or workload", ErrInvalid, purpose)
	}
	return stem, p, nil
}
