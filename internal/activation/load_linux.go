package activation

import (
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
)

// Status is the state of the installed record, as the daemon keeps it: absent,
// valid with a digest, or invalid with a reason. None of the three is a
// startup refusal.
type Status int

// The statuses. Anything but Valid means that nothing managed may start.
const (
	// Off: no record is installed (the owner has not activated, or root
	// removed the record: deactivation). The reason is ReasonAbsent.
	Off Status = iota
	// Valid: the record, its signature and the pin are present, trusted and
	// agree.
	Valid
	// Invalid: a file is untrusted, damaged, oversized, partial or not signed
	// by the pinned signer.
	Invalid
)

// String returns "off", "valid" or "invalid".
func (s Status) String() string {
	switch s {
	case Off:
		return "off"
	case Valid:
		return "valid"
	case Invalid:
		return "invalid"
	}
	return "unknown"
}

// State is what Load found. Verified is set only when Status is Valid, and
// Reason only when it is not.
type State struct {
	Status   Status
	Reason   *Error
	Verified *Verified
}

// maxSignatureBytes is the longest signature file: the limit the wire package
// enforces on an armor.
const maxSignatureBytes = 4 << 10

var errUntrusted = errors.New("owner or mode not trusted")

// Load reads the build's record and verifies it. It never returns an error and
// never panics: a fault is an Invalid state with a reason. An absent record,
// however the rest looks, is Off.
//
// A release build reads the three files of the managed activation record and
// verifies its signature against the root-owned pin. A dev launch build reads
// the waiver, which has no signature, and the production pins file. The paths
// are the build's layout (hostlayout.Current), whichever the profile.
//
// Every directory on the way (the root and each folder of the record's path)
// and every file must be owned by UID 0 and GID 0 and not writable by group or
// others; no component may be a symlink; each file is regular with one link.
// The files are opened component by component from descriptors, so a path
// swapped after the open changes nothing, and are read through the descriptor
// with a size limit. Load starts nothing and reads nothing else.
func Load() State { return loadAt("/", rootOnly, time.Now) }

// rootOnly is the trust rule of the real files.
func rootOnly(st unix.Stat_t) error {
	if st.Uid != 0 || st.Gid != 0 || st.Mode&0o022 != 0 {
		return errUntrusted
	}
	return nil
}

// layoutAgrees is the profile's check that the build's layout names the files
// the profile reads. The release profile's is releaseLayout; a profile file may
// replace it before the first Load.
var layoutAgrees = releaseLayout

// releaseLayout requires the signature and the signer pin to be named and to lie
// in the record's folder, as the reader opens all three from one descriptor.
func releaseLayout(l hostlayout.Layout) *Error {
	dir := path.Dir(l.RecordPath)
	if l.RecordPath == "" || l.RecordSigPath == "" || l.RecordSignersPath == "" ||
		path.Dir(l.RecordSigPath) != dir || path.Dir(l.RecordSignersPath) != dir {
		return invalid("layout: expected the record, its signature and its signer pin in one folder")
	}
	return nil
}

func invalidState(e *Error) State { return State{Status: Invalid, Reason: e} }

func off() State {
	return State{Status: Off, Reason: refuse(ReasonAbsent, "no managed activation record is installed")}
}

// load is Load below base, with the trust rule given and the real clock.
func load(base string, trust func(unix.Stat_t) error) State {
	return loadAt(base, trust, time.Now)
}

// loadAt is Load below base, with the trust rule and the clock given. The tests
// call it with a temporary tree, their own rule and a fixed clock; nothing
// outside the package can. Only the dev profile reads the clock.
func loadAt(base string, trust func(unix.Stat_t) error, now func() time.Time) (state State) {
	defer func() {
		if recover() != nil {
			state = invalidState(invalid("reader: internal fault"))
		}
	}()
	l := hostlayout.Current()
	if bad := layoutAgrees(l); bad != nil {
		return invalidState(bad)
	}
	fd, err := unix.Open(base, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return invalidState(invalid("directory root: not openable"))
	}
	if bad := checkDir(fd, "root", trust); bad != nil {
		unix.Close(fd)
		return invalidState(bad)
	}
	for _, name := range strings.Split(strings.Trim(path.Dir(l.RecordPath), "/"), "/") {
		next, err := unix.Openat(fd, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err == unix.ENOENT {
			return off()
		}
		if err != nil {
			return invalidState(invalid("directory %s: not a directory, or a symlink", name))
		}
		fd = next
		if bad := checkDir(fd, name, trust); bad != nil {
			unix.Close(fd)
			return invalidState(bad)
		}
	}
	defer unix.Close(fd)

	return readRecord(fd, l, base, trust, now)
}

// readRecord is the profile's reading of the record's folder, once the walk to
// it is done: dir is the folder's descriptor. The release profile's is
// readSigned; a profile file may replace it before the first Load.
var readRecord = readSigned

// readSigned reads the release record, its signature and the signer pin, and
// verifies them. It reads no clock.
func readSigned(dir int, l hostlayout.Layout, _ string, trust func(unix.Stat_t) error, _ func() time.Time) State {
	record, bad := readFile(dir, path.Base(l.RecordPath), "record file", MaxRecordBytes, trust)
	if bad == errMissing {
		return off()
	}
	if bad != nil {
		return invalidState(bad)
	}
	sig, bad := readFile(dir, path.Base(l.RecordSigPath), "signature file", maxSignatureBytes, trust)
	if bad == errMissing {
		return invalidState(invalid("signature file: missing"))
	}
	if bad != nil {
		return invalidState(bad)
	}
	pin, bad := readFile(dir, path.Base(l.RecordSignersPath), "signer pin file", maxPinBytes, trust)
	if bad == errMissing {
		return invalidState(invalid("signer pin file: missing"))
	}
	if bad != nil {
		return invalidState(bad)
	}
	v, err := Verify(record, string(sig), pin)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = invalid("verification failed")
		}
		return invalidState(e)
	}
	return State{Status: Valid, Verified: &v}
}

// errMissing marks a file that is not there; the callers decide what that
// means.
var errMissing = &Error{Reason: ReasonAbsent, Detail: "missing"}

func checkDir(fd int, name string, trust func(unix.Stat_t) error) *Error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return invalid("directory %s: not readable", name)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return invalid("directory %s: not a directory", name)
	}
	if trust(st) != nil {
		return invalid("directory %s: owner or mode not trusted", name)
	}
	return nil
}

// readFile opens name below dir without following a link, checks the opened
// descriptor and reads at most limit bytes of it. A file that is not there is
// errMissing.
func readFile(dir int, name, what string, limit int, trust func(unix.Stat_t) error) ([]byte, *Error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == unix.ENOENT {
		return nil, errMissing
	}
	if err != nil {
		return nil, invalid("%s: not openable, or a symlink", what)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, invalid("%s: not readable", what)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return nil, invalid("%s: not a regular file with one link", what)
	}
	if trust(st) != nil {
		return nil, invalid("%s: owner or mode not trusted", what)
	}
	if st.Size > int64(limit) {
		return nil, invalid("%s: over %d bytes", what, limit)
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, invalid("%s: not readable", what)
	}
	if len(b) > limit {
		return nil, invalid("%s: over %d bytes", what, limit)
	}
	return b, nil
}
