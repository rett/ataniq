//go:build linux && ataniq_devlaunch

package activation

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
)

// The dev waiver profile is the record of a dev launch build: a root-owned
// file with no signature (owner ruling Q2 (b)) that names the machine it is for
// and the time it ends, and lists the checks of the managed path that this
// build does not have yet. It shares the decoder, the digest, the epoch, the
// scope, the phase and the build-hash checks with the release profile; it
// differs in its namespace, its format, its five members and its rules.

const (
	// Namespace is the prefix of the waiver's digest. It is a digest domain
	// only: no SSHSIG is made or checked in this profile.
	Namespace = "ataniq.devlaunch.waiver.v1"
	// Format is the waiver's format member.
	Format = "ataniq-devlaunch-waiver"
)

// The limits of the waiver's own members.
const (
	maxReason   = 200
	maxLifetime = 7 * 24 * time.Hour
)

// Waiver holds the five members of a dev waiver, the wire names in the tags.
type Waiver struct {
	// Machine is the hash of the machine's identity (hostlayout.MachineHash):
	// 64 lower hex.
	Machine string `json:"machine"`
	// NotAfter ends the waiver: the form of signed_at, after it and at most 7
	// days after it.
	NotAfter string `json:"not_after"`
	// Reason is 1 to 200 bytes of printable ASCII.
	Reason string `json:"reason"`
	// AbsentChecks lists the checks of the managed path that this build does
	// not have, sorted, with no duplicate.
	AbsentChecks []string `json:"absent_checks"`
	// ProductionPinsSHA256 is the SHA-256 of the production pins file (64 lower
	// hex).
	ProductionPinsSHA256 string `json:"production_pins_sha256"`
}

// The checks a waiver may list. The list is sorted. The record's own check of
// the launch authorization (cf01-4a) is not on it: its row is merged.
const (
	checkAssertion10 = "assertion-10"
	checkG12Go       = "g12-go"
	checkPK4Client   = "pk4-client"
	checkS3Facts     = "s3-provider-facts"
	checkS6Qualify   = "s6-qualification"
	checkSB2Holder   = "sb2-holder"
)

var knownChecks = []string{checkAssertion10, checkG12Go, checkPK4Client, checkS3Facts, checkS6Qualify, checkSB2Holder}

// encoded is the waiver as the encoder writes it: an empty absent_checks is a
// list, never null, which is the only form the decoder reads.
func (w Waiver) encoded() Waiver {
	w.AbsentChecks = nonNil(w.AbsentChecks)
	return w
}

// signedProfile refuses Verify and ParseSigners: the waiver has no signature
// (owner ruling Q2 (b)), so this build never accepts an SSHSIG, in the dev
// namespace or in any other, through this package.
func signedProfile() *Error {
	return invalid("signature: a dev launch build verifies no signed record")
}

// compiledMissing is the set of checks this build does not have. A waiver must
// list every one of them. Each later row removes its own entry.
var compiledMissing = slices.Clone(knownChecks)

func (w Waiver) lists(check string) bool { return slices.Contains(w.AbsentChecks, check) }

// renderBuilds is true: a waiver's builds may also hold the render pair,
// ataniq-render and ataniq-render-witness, both or neither. The deploy kit's
// set-builds writes the pair; a waiver from before it has none, and Check
// refuses a render executable then as one the record does not hold.
const renderBuilds = true

// memberSet returns the member names the record's top level must have: the
// release set and the five dev members, with report_digest only when the file
// has one. Whether it must have one is a rule of the lists (validateLists): none
// while s6-qualification is listed, one otherwise.
func memberSet(v any) []string {
	keys := append(slices.Clone(baseKeys), "machine", "not_after", "reason", "absent_checks", "production_pins_sha256")
	if m, ok := v.(map[string]any); ok {
		if _, has := m["report_digest"]; !has {
			keys = slices.DeleteFunc(keys, func(k string) bool { return k == "report_digest" })
		}
	}
	return keys
}

// waiver reads the five members.
func (d *dec) waiver(top object) Waiver {
	w := Waiver{
		Machine:              d.str(top, "machine"),
		NotAfter:             d.str(top, "not_after"),
		Reason:               d.str(top, "reason"),
		ProductionPinsSHA256: d.str(top, "production_pins_sha256"),
	}
	for i, e := range d.list(top, "absent_checks") {
		s, ok := e.(string)
		if !ok {
			d.fail("absent_checks[%d]: expected a string", i)
		}
		w.AbsentChecks = append(w.AbsentChecks, s)
	}
	return w
}

// validatePhase holds the rule of phase: a waiver allows phase 1 only.
func (r Record) validatePhase() *Error {
	if r.Phase != 1 {
		return invalid("phase: expected 1")
	}
	return nil
}

// validateChecks holds the rules of absent_checks.
func (w Waiver) validateChecks() *Error {
	for i, c := range w.AbsentChecks {
		if !slices.Contains(knownChecks, c) {
			return invalid("absent_checks[%d]: not a check a waiver may list", i)
		}
		if i > 0 && w.AbsentChecks[i-1] >= c {
			return invalid("absent_checks[%d]: expected sorted entries without a duplicate", i)
		}
	}
	for _, c := range compiledMissing {
		if !w.lists(c) {
			return invalid("absent_checks: expected every check this build lacks")
		}
	}
	return nil
}

// validateLists holds the rules of the three lists. The checks come first,
// because they decide which of the lists are empty.
func (r Record) validateLists() *Error {
	if err := r.Waiver.validateChecks(); err != nil {
		return err
	}
	if r.Waiver.lists(checkS6Qualify) {
		if len(r.ProfileDigests) != 0 {
			return invalid("profile_digests: expected an empty list while s6-qualification is listed")
		}
		if r.ReportDigest != "" {
			return invalid("report_digest: expected no member while s6-qualification is listed")
		}
	} else {
		if err := r.validateProfileDigests(); err != nil {
			return err
		}
		if err := r.validateReportDigest(); err != nil {
			return err
		}
	}
	if r.Waiver.lists(checkS3Facts) {
		if len(r.Providers) != 0 {
			return invalid("providers: expected an empty list while s3-provider-facts is listed")
		}
		return nil
	}
	return r.validateProviders()
}

// validateWaiver holds the rules of machine, not_after, reason and
// production_pins_sha256. signed_at is already valid.
func (r Record) validateWaiver() *Error {
	w := r.Waiver
	if !lowerHex(w.Machine, 64) {
		return invalid("machine: expected 64 lower hex")
	}
	if !signedAt(w.NotAfter) {
		return invalid("not_after: expected YYYY-MM-DDTHH:MM:SSZ, a valid UTC time")
	}
	signed, _ := time.Parse(signedAtLayout, r.SignedAt)
	end, _ := time.Parse(signedAtLayout, w.NotAfter)
	if !end.After(signed) || end.Sub(signed) > maxLifetime {
		return invalid("not_after: expected after signed_at and at most 7 days after it")
	}
	if !printable(w.Reason, ' ', 1, maxReason) {
		return invalid("reason: expected 1 to %d bytes of printable ASCII", maxReason)
	}
	if !lowerHex(w.ProductionPinsSHA256, 64) {
		return invalid("production_pins_sha256: expected 64 lower hex")
	}
	return nil
}

// The reasons only the dev profile has. Each has one sentinel; the status is
// Invalid for all of them, so a launcher shows the word in its detail.
const (
	// ReasonProductionPinsMissing: the production pins file is absent, holds no
	// pin or a malformed line, or is not the file the waiver names.
	ReasonProductionPinsMissing Reason = "production-pins-missing"
	// ReasonMachineMismatch: the machine is not the waiver's, or cannot be told.
	ReasonMachineMismatch Reason = "machine-mismatch"
	// ReasonWaiverNotYetValid: the clock is before the waiver's signing window.
	ReasonWaiverNotYetValid Reason = "waiver-not-yet-valid"
	// ReasonWaiverExpired: the clock is at or after not_after.
	ReasonWaiverExpired Reason = "waiver-expired"
	// ReasonSunset: the clock is at or after the compiled sunset date.
	ReasonSunset Reason = "devlaunch-sunset"
)

// The sentinels of those reasons.
var (
	ErrProductionPinsMissing error = &Error{Reason: ReasonProductionPinsMissing}
	ErrMachineMismatch       error = &Error{Reason: ReasonMachineMismatch}
	ErrWaiverNotYetValid     error = &Error{Reason: ReasonWaiverNotYetValid}
	ErrWaiverExpired         error = &Error{Reason: ReasonWaiverExpired}
	ErrSunset                error = &Error{Reason: ReasonSunset}
)

const (
	// maxPinsBytes is the longest production pins file.
	maxPinsBytes = 4 << 10
	// clockSkew is how far before signed_at a clock may read and still be inside
	// the window: the signing host's clock may run a little ahead.
	clockSkew = 5 * time.Minute
	// devFileBits are the mode bits a dev file may not have: no execute bit, no
	// setuid, setgid or sticky bit, and no group or other write.
	devFileBits = 0o7133
)

func init() {
	// A dev build reads the waiver and the production pins file, and nothing
	// else: no signature, no signer pin.
	layoutAgrees = devLayout
	readRecord = readWaiver
}

// devLayout requires the dev layout's shape: no signature or signers file, and
// the production pins file in the waiver's folder.
func devLayout(l hostlayout.Layout) *Error {
	if l.RecordPath == "" || l.RecordSigPath != "" || l.RecordSignersPath != "" ||
		l.ProductionPinsPath == "" || path.Dir(l.ProductionPinsPath) != path.Dir(l.RecordPath) {
		return invalid("layout: expected a waiver with no signature and the production pins file in its folder")
	}
	return nil
}

// devFileTrust is the rule of a file of a dev tree: the reader's own rule, and
// root-owned 0644 or stricter, with no execute, setuid, setgid or sticky bit. A
// folder is judged by the reader's own rule alone.
func devFileTrust(trust func(unix.Stat_t) error) func(unix.Stat_t) error {
	return func(st unix.Stat_t) error {
		if err := trust(st); err != nil {
			return err
		}
		if st.Mode&devFileBits != 0 {
			return errUntrusted
		}
		return nil
	}
}

// readWaiver reads the waiver and the production pins file, in this order,
// and checks the waiver against the pins, the machine and the clock. The first
// failure wins. It opens no signature file and no signers file, whatever the
// folder holds.
func readWaiver(dir int, l hostlayout.Layout, base string, trust func(unix.Stat_t) error, now func() time.Time) State {
	fileTrust := devFileTrust(trust)
	file, bad := readFile(dir, path.Base(l.RecordPath), "waiver file", MaxRecordBytes, fileTrust)
	if bad == errMissing {
		return off()
	}
	if bad != nil {
		return invalidState(bad)
	}
	pins, bad := readFile(dir, path.Base(l.ProductionPinsPath), "production pins file", maxPinsBytes, fileTrust)
	if bad == errMissing {
		return invalidState(refuse(ReasonProductionPinsMissing, "the file is absent"))
	}
	if bad != nil {
		return invalidState(bad)
	}
	rec, err := Decode(file)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = invalid("waiver file: not readable")
		}
		return invalidState(e)
	}
	// The pins that were read, and no other read of the file: they hold a pin,
	// and they are the file the waiver names.
	if err := hostlayout.CheckPins(pinsFS{name: strings.TrimPrefix(l.ProductionPinsPath, "/"), data: pins}, nil); err != nil {
		return invalidState(refuse(ReasonProductionPinsMissing, "%s", refusalText(err)))
	}
	if sum := sha256.Sum256(pins); hex.EncodeToString(sum[:]) != rec.Waiver.ProductionPinsSHA256 {
		return invalidState(refuse(ReasonProductionPinsMissing, "production_pins_sha256: differs from the pins file"))
	}
	if err := checkTrustedMachineID(base, trust, fileTrust, rec.Waiver.Machine); err != nil {
		return invalidState(refuse(ReasonMachineMismatch, "%s", refusalText(err)))
	}
	at := now().UTC()
	signed, _ := time.Parse(signedAtLayout, rec.SignedAt)
	end, _ := time.Parse(signedAtLayout, rec.Waiver.NotAfter)
	switch {
	case at.Before(signed.Add(-clockSkew)):
		return invalidState(refuse(ReasonWaiverNotYetValid, "the clock is before signed_at"))
	case !at.Before(end):
		return invalidState(refuse(ReasonWaiverExpired, "the clock is at or after not_after"))
	}
	if err := hostlayout.CheckSunset(at); err != nil {
		return invalidState(refuse(ReasonSunset, "%s", refusalText(err)))
	}
	return State{Status: Valid, Verified: &Verified{Record: rec, Digest: Digest(file)}}
}

// checkTrustedMachineID reads the machine identity the way the waiver is read,
// and not through a path: the root, then etc, then the file, each opened from
// the descriptor before it without following a link; the folders are judged by
// the reader's rule, and the file, a regular file with one link, by the file
// rule and is read through its descriptor, at most 33 bytes. The hash is of
// those bytes. Whatever fails, the machine cannot be told: the detail names the
// rule and never the file's content.
func checkTrustedMachineID(base string, trust, fileTrust func(unix.Stat_t) error, want string) error {
	data, bad := readTrustedMachineID(base, trust, fileTrust)
	if bad != nil {
		return &hostlayout.Refusal{Code: hostlayout.CodeMachineMismatch, Marker: "etc/machine-id", Detail: bad.Detail}
	}
	return hostlayout.CheckMachineBytes(data, want)
}

func readTrustedMachineID(base string, trust, fileTrust func(unix.Stat_t) error) ([]byte, *Error) {
	fd, err := unix.Open(base, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, invalid("directory root: not openable")
	}
	if bad := checkDir(fd, "root", trust); bad != nil {
		unix.Close(fd)
		return nil, bad
	}
	next, err := unix.Openat(fd, "etc", unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	unix.Close(fd)
	if err != nil {
		return nil, invalid("directory etc: absent, not a directory, or a symlink")
	}
	defer unix.Close(next)
	if bad := checkDir(next, "etc", trust); bad != nil {
		return nil, bad
	}
	data, bad := readFile(next, "machine-id", "machine identity file", hostlayout.MachineIDMaxBytes, fileTrust)
	if bad == errMissing {
		return nil, invalid("machine identity file: missing")
	}
	return data, bad
}

// refusalText is a layout refusal without its code: the marker and the
// detail, which never hold a machine identity or a file's content.
func refusalText(err error) string {
	var r *hostlayout.Refusal
	if !errors.As(err, &r) {
		return "refused"
	}
	if r.Detail == "" {
		return r.Marker
	}
	return r.Marker + ": " + r.Detail
}

// pinsFS is a file system of one file: the bytes of the production pins file as
// the reader read them, so the pins are checked without a second open.
type pinsFS struct {
	name string
	data []byte
}

// Open is never used: ReadFile answers for the one name.
func (pinsFS) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
}

// ReadFile returns the bytes of the one file.
func (p pinsFS) ReadFile(name string) ([]byte, error) {
	if name != p.name {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return slices.Clone(p.data), nil
}
