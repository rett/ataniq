//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/controljournal"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/pidfd"
	"ataniq/internal/unitid"
)

// This file holds the lead handover: one file, used once, that carries the
// launch secrets of the running managed leads from a daemon that ends in a
// planned restart to the daemon that starts next. The daemon writes it when it
// stops (handOver), and the next one takes it at its start (takeHandover) and
// takes back the leads that pass its checks (devlaunch_reattach_linux.go). A
// daemon that refuses to start, or that is ended before it takes the file,
// removes it (RemoveHandover).
//
// It is the only file of the package that may take secrets out of the table
// to write them. The rules that keep them safe:
//   - the file is made in the daemon's own 0700 folder, and only in memory
//     storage (tmpfs or ramfs), so that no disk ever holds a secret. All of
//     this is checked on the open file before a secret is written;
//   - its final name appears only by a rename that replaces nothing, so a file
//     of that name is always a whole one;
//   - the reader removes the name, and sees that the file has no name left,
//     before it reads a byte. A file is used once or not at all;
//   - every refusal is a code with a fixed text, never a value of the file.
//
// Buffers are zeroed after use. Go may still keep copies that this code cannot
// reach, inside encoding/json for one, which therefore never gets a secret to
// encode.

const (
	handoverName    = "lead-handover.v1"
	handoverTmpName = handoverName + ".tmp"

	// handoverFormat names the format of the file. Its number, which a daemon
	// also says of itself (handoverLine), is raised with any change of the file
	// that the build before does not read.
	handoverFormat       = "ataniq.lead-handover/" + handoverFormatNumber
	handoverFormatNumber = "2"

	// handoverMaxLine bounds the first line, without its LF, and
	// handoverMaxLeads the leads in it.
	handoverMaxLine  = 64 << 10
	handoverMaxLeads = 64
	// handoverTail is what follows the first line: its LF, its SHA-256 in lower
	// hex and an LF.
	handoverTail    = 1 + 2*sha256.Size + 1
	handoverMaxFile = handoverMaxLine + handoverTail

	// handoverMaxAge is how old a file may be when it is taken.
	handoverMaxAge = 120 * time.Second
)

// LeadHandoverLine is what the command lead-handover prints: which leads a
// daemon of this build can take back over a planned restart.
func LeadHandoverLine() string { return handoverLine("lead-handover") }

// ManagedHandoverLine is what a running daemon logs of itself, in the same
// words. All leads that it has are in its own range. So the daemon that starts
// next can take them back if its format is the same and its range holds the
// whole range of this one. A plan of a restart compares the two lines, and the
// holders themselves need not be asked.
func ManagedHandoverLine() string { return handoverLine("managed-handover") }

// handoverLine makes both lines. Scripts compare them, so the words and their
// order are fixed.
func handoverLine(name string) string {
	return fmt.Sprintf("%s format=%s auth=%d-%d", name, handoverFormatNumber, ReattachAuth.Min, ReattachAuth.Max)
}

// logHandoverLine writes the daemon's line to its log.
func (m *managedDaemon) logHandoverLine() { m.logf("%s", ManagedHandoverLine()) }

// The codes of a file that is not used. In every case no secret is used.
const (
	// handoverNone: there is no file, or it does not name the lead.
	handoverNone = "no-handover"
	// handoverBad: the file is not a whole, well-formed handover of this
	// instance.
	handoverBad = "handover-bad"
	// handoverStale: the file is of another boot, too old, or from the future.
	handoverStale = "handover-stale"
	// handoverWaiver: the file is for a daemon with another waiver.
	handoverWaiver = "handover-waiver"
	// handoverBuild: the file is for another daemon executable.
	handoverBuild = "handover-build"
	// handoverUnsafe: the folder or the file is not private to the daemon, is
	// not in memory storage, or could not be taken for this one use.
	handoverUnsafe = "handover-unsafe"
)

// handoverError is a refusal: a code and a fixed text, and the kernel's error
// if there was one. It never holds a value that was read from the file.
type handoverError struct {
	code, why string
	errno     error
}

func (e *handoverError) Error() string {
	if e.errno != nil {
		return e.code + ": " + e.why + ": " + e.errno.Error()
	}
	return e.code + ": " + e.why
}

func (e *handoverError) Unwrap() error { return e.errno }

func refuseHandover(code, why string, errno error) error {
	return &handoverError{code: code, why: why, errno: errno}
}

// handoverSecret is one launch's secret. A copy of a record is no second copy
// of a secret. The bytes are behind two pointers because fmt does not call
// Format on what it finds in an unexported field: it prints the field, and for
// a verb that does not fit a pointer it follows one pointer, but never a
// second. The zero handoverSecret holds none.
type handoverSecret struct {
	held *struct {
		b *[wire.LaunchAuthSecretSize]byte
	}
}

// newHandoverSecret makes a secret of zeros, for the caller to fill.
func newHandoverSecret() handoverSecret {
	return handoverSecret{held: &struct {
		b *[wire.LaunchAuthSecretSize]byte
	}{b: new([wire.LaunchAuthSecretSize]byte)}}
}

// bytes returns the secret itself and not a copy, or nil if there is none.
func (s handoverSecret) bytes() []byte {
	if s.held == nil {
		return nil
	}
	return s.held.b[:]
}

// Format prints that there is a secret, never a byte of it.
func (handoverSecret) Format(f fmt.State, _ rune) { io.WriteString(f, "launch secret (redacted)") }

func (s handoverSecret) wipe() { clear(s.bytes()) }

// clone returns a second copy of the secret, which has to be wiped too.
func (s handoverSecret) clone() handoverSecret {
	c := newHandoverSecret()
	copy(c.bytes(), s.bytes())
	return c
}

// UnmarshalJSON reads the lower hex of a secret straight from the input.
func (s *handoverSecret) UnmarshalJSON(raw []byte) error {
	s.wipe()
	*s = newHandoverSecret()
	b := s.bytes()
	if len(raw) != 2*len(b)+2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return errors.New("not a secret")
	}
	if _, err := hex.Decode(b, raw[1:len(raw)-1]); err != nil {
		return errors.New("not a secret")
	}
	return nil
}

// handoverRecordID names an activation record: the digest of its file and its
// epoch.
type handoverRecordID struct {
	Digest string `json:"digest"`
	Epoch  uint64 `json:"epoch,string"`
}

// handoverNext is the activation record that the next daemon starts with, and
// the SHA-256 of the daemon executable that it names.
type handoverNext struct {
	handoverRecordID
	Ataniqd string `json:"ataniqd"`
}

// handoverUnit is one of a launch's two units, as it was observed.
type handoverUnit struct {
	Unit         string `json:"unit"`
	Invocation   string `json:"invocation"`
	ControlGroup string `json:"control_group"`
}

// handoverOwnWaiver is the waiver that a launch was started under.
type handoverOwnWaiver struct {
	Digest      string    `json:"digest"`
	NotAfter    time.Time `json:"not_after"`
	BootLimitNS uint64    `json:"boot_limit_ns,string"`
}

// handoverHead is the public part of a record.
type handoverHead struct {
	Form             string           `json:"format"`
	BootID           string           `json:"boot_id"`
	WrittenNS        uint64           `json:"written_ns,string"` // CLOCK_BOOTTIME
	Authority        string           `json:"authority"`
	Incarnation      string           `json:"incarnation"`
	ControlPinSHA256 string           `json:"control_pin_sha256"`
	From             handoverRecordID `json:"from"`
	To               handoverNext     `json:"to"`
}

// handoverLeadHead is the public part of a lead.
type handoverLeadHead struct {
	Role         leadrole.Role     `json:"role"`
	LaunchEpoch  uint64            `json:"launch_epoch,string"`
	LaunchIntent string            `json:"launch_intent"`
	Holder       handoverUnit      `json:"holder"`
	Workload     handoverUnit      `json:"workload"`
	Waiver       handoverOwnWaiver `json:"waiver"`
	Auth         int               `json:"auth"` // the holder's launch-auth version, in ReattachAuth
}

// handoverLead is one running lead.
type handoverLead struct {
	handoverLeadHead
	Secret handoverSecret `json:"secret"`
}

// leadHandover is what one daemon hands to the next.
type leadHandover struct {
	handoverHead
	Leads []handoverLead `json:"leads"`
}

const handoverRedacted = "lead handover (redacted)"

// Format prints that there is a handover and nothing of it.
func (leadHandover) Format(f fmt.State, _ rune) { io.WriteString(f, handoverRedacted) }
func (handoverLead) Format(f fmt.State, _ rune) { io.WriteString(f, handoverRedacted) }

// wipe zeroes every secret of the record. The record is of no use afterwards.
func (h *leadHandover) wipe() {
	for _, l := range h.Leads {
		l.Secret.wipe()
	}
}

// errSecretBad is a secret to restore that no launch can have.
var errSecretBad = errors.New("leaddaemon: the launch secret to restore is not a whole secret")

// released returns a fresh copy of every entry of the table that is marked
// released, keyed by the holder. A launch whose drive did not get that far is
// left out. The caller zeroes the copies.
func (s *launchSecrets) released() map[string]*heldSecret {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]*heldSecret{}
	for holder, h := range s.entries {
		if h.released {
			c := *h
			out[holder] = &c
		}
	}
	return out
}

// restore stores a copy of a secret that released gave out before a restart,
// and marks it released, as it was then. A name that is not a holder's, a
// holder that has a secret already and a secret that is not
// wire.LaunchAuthSecretSize bytes or is all zero store nothing. The caller
// zeroes its own copy.
func (s *launchSecrets) restore(holder string, secret []byte) error {
	if err := holderKey(holder); err != nil {
		return err
	}
	if err := wire.CheckLaunchAuthSecret(secret); err != nil {
		return errSecretBad
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[holder] != nil {
		return errSecretHeld
	}
	h := &heldSecret{released: true}
	copy(h.b[:], secret)
	s.entries[holder] = h
	return nil
}

// fillSecrets puts a copy of each lead's secret into the record, found by the
// name of its holder. If the table has no released secret for one of them, it
// fails and the record holds none.
func (h *leadHandover) fillSecrets(s *launchSecrets) error {
	h.wipe()
	copies := s.released()
	defer func() {
		for _, c := range copies {
			clear(c.b[:])
		}
	}()
	for i := range h.Leads {
		c := copies[h.Leads[i].Holder.Unit]
		if c == nil {
			h.wipe()
			return errors.New("lead handover: a lead has no released secret")
		}
		h.Leads[i].Secret = newHandoverSecret()
		copy(h.Leads[i].Secret.bytes(), c.b[:])
	}
	return nil
}

// restoreSecret puts the lead's secret into the table, by the table's rules,
// and zeroes it here whether or not the table took it.
func (l handoverLead) restoreSecret(s *launchSecrets) error {
	defer l.Secret.wipe()
	return s.restore(l.Holder.Unit, l.Secret.bytes())
}

func handoverHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}

// handoverText reports whether s is 1 to limit bytes of printable ASCII.
func handoverText(s string, limit int) bool {
	return len(s) >= 1 && len(s) <= limit && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

func (r handoverRecordID) valid() bool { return handoverHex(r.Digest, 64) && r.Epoch >= 1 }

func (u handoverUnit) valid(p unitid.Purpose) (stem string, ok bool) {
	stem, purpose, err := unitid.ParseName(u.Unit)
	return stem, err == nil && purpose == p &&
		handoverText(u.Invocation, leadregistry.MaxInvocationIDBytes) &&
		handoverText(u.ControlGroup, leadregistry.MaxControlGroupPathBytes) && u.ControlGroup[0] == '/'
}

// problem names the first member that breaks its rule, or is "".
func (h *leadHandover) problem() string {
	switch {
	case h.Form != handoverFormat:
		return "format"
	case !pidfd.ValidBoot(h.BootID):
		return "boot_id"
	case h.WrittenNS == 0:
		return "written_ns"
	case !handoverHex(h.Authority, unitid.AuthorityLen):
		return "authority"
	case !handoverHex(h.Incarnation, unitid.IncarnationLen):
		return "incarnation"
	case !handoverHex(h.ControlPinSHA256, 64):
		return "control_pin_sha256"
	case !h.From.valid():
		return "from"
	case !h.To.valid() || !handoverHex(h.To.Ataniqd, 64):
		return "to"
	case len(h.Leads) == 0 || len(h.Leads) > handoverMaxLeads:
		return "leads"
	}
	roles, stems := map[leadrole.Role]bool{}, map[string]bool{}
	for _, l := range h.Leads {
		holder, holderOK := l.Holder.valid(unitid.Holder)
		workload, workloadOK := l.Workload.valid(unitid.Workload)
		end := l.Waiver.NotAfter
		switch {
		case l.Role.IsZero() || roles[l.Role]:
			return "role"
		case l.LaunchEpoch == 0:
			return "launch_epoch"
		case !handoverHex(l.LaunchIntent, unitid.IntentLen):
			return "launch_intent"
		case !holderOK || stems[holder]:
			return "holder"
		case !workloadOK || workload != holder:
			return "workload"
		case !handoverHex(l.Waiver.Digest, 64) || end.IsZero() || end.Location() != time.UTC || end.Nanosecond() != 0:
			return "waiver"
		case l.Waiver.BootLimitNS <= h.WrittenNS || l.Waiver.BootLimitNS-h.WrittenNS > uint64(reattachMaxLife):
			return "boot_limit_ns"
		case !reattachesAuth(l.Auth):
			return "auth"
		case wire.CheckLaunchAuthSecret(l.Secret.bytes()) != nil:
			return "secret"
		}
		roles[l.Role], stems[holder] = true, true
	}
	return ""
}

// encode returns the bytes of the record's file: the record as one line of
// JSON, and a line with the SHA-256 of the first. The caller zeroes them.
// Only the public parts go through encoding/json. The secrets are put directly
// into the one buffer that is returned, which never grows.
func (h *leadHandover) encode() ([]byte, error) {
	if member := h.problem(); member != "" {
		return nil, refuseHandover(handoverBad, "bad member "+member, nil)
	}
	head, err := json.Marshal(h.handoverHead)
	if err != nil {
		return nil, refuseHandover(handoverBad, "the record does not encode", nil)
	}
	out := make([]byte, 0, handoverMaxFile)
	out = append(out, head[:len(head)-1]...)
	out = append(out, `,"leads":[`...)
	for i, l := range h.Leads {
		lead, err := json.Marshal(l.handoverLeadHead)
		if err != nil {
			clear(out)
			return nil, refuseHandover(handoverBad, "the record does not encode", nil)
		}
		if i > 0 {
			lead = append([]byte{','}, lead...)
		}
		lead = append(lead[:len(lead)-1], `,"secret":"`...)
		if len(out)+len(lead)+2*wire.LaunchAuthSecretSize+len(`"}]}`) > handoverMaxLine {
			clear(out)
			return nil, refuseHandover(handoverBad, "the record is too long", nil)
		}
		out = append(out, lead...)
		out = hex.AppendEncode(out, l.Secret.bytes())
		out = append(out, `"}`...)
	}
	out = append(out, `]}`...)
	sum := sha256.Sum256(out)
	out = append(out, '\n')
	out = hex.AppendEncode(out, sum[:])
	return append(out, '\n'), nil
}

// decodeHandover reads the bytes of a file. It takes exactly what encode
// makes: the record is encoded again and must give the same bytes. That
// refuses a member that is unknown, missing, repeated, out of order or spelled
// another way, which json.Unmarshal alone lets pass. No text of the file, and
// so no error of encoding/json, gets into a refusal.
func decodeHandover(file []byte) (_ *leadHandover, err error) {
	if len(file) > handoverMaxFile {
		return nil, refuseHandover(handoverBad, "the file is too long", nil)
	}
	end := len(file) - handoverTail
	if end < 1 || file[end] != '\n' || file[len(file)-1] != '\n' {
		return nil, refuseHandover(handoverBad, "the file is not two lines", nil)
	}
	line := file[:end]
	sum := sha256.Sum256(line)
	if hex.EncodeToString(sum[:]) != string(file[end+1:len(file)-1]) {
		return nil, refuseHandover(handoverBad, "the hash differs", nil)
	}
	h := &leadHandover{}
	defer func() {
		if err != nil {
			h.wipe()
		}
	}()
	if json.Unmarshal(line, h) != nil {
		return nil, refuseHandover(handoverBad, "the record does not decode", nil)
	}
	again, err := h.encode()
	if err != nil {
		return nil, err
	}
	defer clear(again)
	if !bytes.Equal(again, file) {
		return nil, refuseHandover(handoverBad, "the record is not in its one form", nil)
	}
	return h, nil
}

// handoverFile is the place of the file, a daemon's runtime folder, with what
// the code asks of the host. Make one with newHandoverFile.
type handoverFile struct {
	dir string
	// boot reads the boot identity, and now CLOCK_BOOTTIME in nanoseconds (0 if
	// it cannot be read).
	boot func() (string, error)
	now  func() uint64
	// memory reports whether an open file or folder is in memory storage.
	memory func(fd int) (bool, error)
	// self is the SHA-256 of the running executable, in lower hex.
	self func() (string, error)
	// at is called before each step on a file that has passed its checks; an
	// error stands for a failure of the step. Tests only.
	at func(step string) error
}

// The steps that handoverFile.at is called before.
const (
	handoverStepWrite  = "write"
	handoverStepRename = "rename"
	handoverStepUnlink = "unlink"
	handoverStepRead   = "read"
)

func newHandoverFile(dir string) *handoverFile {
	return &handoverFile{dir: dir, boot: pidfd.BootID, now: homeclient.SystemClock{}.BoottimeNS,
		memory: inMemoryStorage, self: runningExecutableSHA256}
}

func inMemoryStorage(fd int) (bool, error) {
	var st unix.Statfs_t
	if err := unix.Fstatfs(fd, &st); err != nil {
		return false, err
	}
	kind := uint32(st.Type)
	return kind == unix.TMPFS_MAGIC || kind == unix.RAMFS_MAGIC, nil
}

func runningExecutableSHA256() (string, error) {
	f, err := os.Open("/proc/self/exe")
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (f *handoverFile) step(name string) error {
	if f.at == nil {
		return nil
	}
	return f.at(name)
}

func (f *handoverFile) openDir() (*os.File, error) {
	fd, err := unix.Open(f.dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.dir), nil
}

// checkHandoverDir wants a folder of the daemon's own user with mode 0700.
func checkHandoverDir(dir *os.File) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		return refuseHandover(handoverUnsafe, "the folder cannot be checked", err)
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0o7777 != 0o700 {
		return refuseHandover(handoverUnsafe, "the folder is not the daemon's own with mode 0700", nil)
	}
	return nil
}

func (f *handoverFile) checkMemory(fd int) error {
	ok, err := f.memory(fd)
	if err != nil {
		return refuseHandover(handoverUnsafe, "the file system cannot be checked", err)
	}
	if !ok {
		return refuseHandover(handoverUnsafe, "the file system is not memory storage", nil)
	}
	return nil
}

// checkFile wants a regular file of the daemon's own user, with mode 0600 and
// one name, in memory storage. It returns the file's size.
func (f *handoverFile) checkFile(file *os.File) (int64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return 0, refuseHandover(handoverUnsafe, "the file cannot be checked", err)
	}
	if st.Mode != unix.S_IFREG|0o600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return 0, refuseHandover(handoverUnsafe, "the file is not a regular file of the daemon's own with mode 0600 and one name", nil)
	}
	return st.Size, f.checkMemory(int(file.Fd()))
}

// unlinkHandover removes a name in the folder. A name that is not there is no
// error.
func unlinkHandover(dir *os.File, name string) error {
	if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil && err != unix.ENOENT {
		return err
	}
	return nil
}

// remove removes a file that was left behind, whole or not, and uses nothing
// of it. A folder that is not there holds none.
func (f *handoverFile) remove() error {
	dir, err := f.openDir()
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return refuseHandover(handoverUnsafe, "the folder cannot be opened", err)
	}
	defer dir.Close()
	if err := errors.Join(unlinkHandover(dir, handoverTmpName), unlinkHandover(dir, handoverName)); err != nil {
		return refuseHandover(handoverUnsafe, "the file cannot be removed", err)
	}
	return nil
}

// write makes the file for the next daemon. It sets the record's format, boot
// identity and time itself, and zeroes the record's secrets, whether or not
// it succeeds. A file that is there already, under either name, is left as it
// is and refuses the write. After any other failure there is no file.
func (f *handoverFile) write(h *leadHandover) (err error) {
	defer h.wipe()
	dir, err := f.openDir()
	if err != nil {
		return refuseHandover(handoverUnsafe, "the folder cannot be opened", err)
	}
	defer dir.Close()
	if err := checkHandoverDir(dir); err != nil {
		return err
	}
	if err := f.checkMemory(int(dir.Fd())); err != nil {
		return err
	}
	boot, err := f.boot()
	if err != nil {
		return refuseHandover(handoverStale, "the boot identity cannot be read", nil)
	}
	h.Form, h.BootID, h.WrittenNS = handoverFormat, boot, f.now()
	// A lead that came due since it was chosen must not cost the others theirs.
	h.Leads = slices.DeleteFunc(h.Leads, func(l handoverLead) bool {
		due := l.Waiver.BootLimitNS != 0 && l.Waiver.BootLimitNS <= h.WrittenNS
		if due {
			l.Secret.wipe()
		}
		return due
	})
	data, err := h.encode()
	if err != nil {
		return err
	}
	defer clear(data)

	fd, err := unix.Openat(int(dir.Fd()), handoverTmpName,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return refuseHandover(handoverUnsafe, "the new file cannot be made", err)
	}
	file := os.NewFile(uintptr(fd), handoverTmpName)
	defer func() {
		if err != nil {
			// Empty it first: then no secret is left even if the name stays.
			cut := file.Truncate(0)
			if gone := unlinkHandover(dir, handoverTmpName); gone != nil {
				err = errors.Join(err, refuseHandover(handoverUnsafe, "the new file cannot be removed", errors.Join(cut, gone)))
			}
		}
		file.Close()
	}()
	if _, err := f.checkFile(file); err != nil {
		return err
	}
	if err := f.step(handoverStepWrite); err != nil {
		return refuseHandover(handoverUnsafe, "the new file cannot be written", err)
	}
	if _, err := file.Write(data); err != nil {
		return refuseHandover(handoverUnsafe, "the new file cannot be written", err)
	}
	// Nothing is synced: memory storage has no disk to sync to.
	if err := f.step(handoverStepRename); err != nil {
		return refuseHandover(handoverUnsafe, "the new file cannot be named", err)
	}
	if err := unix.Renameat2(int(dir.Fd()), handoverTmpName, int(dir.Fd()), handoverName, unix.RENAME_NOREPLACE); err != nil {
		return refuseHandover(handoverUnsafe, "the new file cannot be named", err)
	}
	return nil
}

// handoverWant is what the daemon that takes a file knows of itself: its
// instance and the activation record that it started with.
type handoverWant struct {
	Authority, Incarnation string
	Record                 handoverRecordID
}

// take takes the file for its one use and returns the record, whose secrets
// the caller zeroes with wipe. Every error is a *handoverError and comes with
// no record. Whatever take returns, no file is left behind unless its name
// cannot be removed, and then nothing of it is used.
//
// take does not judge the control pin and the leads: the journal and the
// registry are not open yet when a daemon takes the file.
func (f *handoverFile) take(want handoverWant) (*leadHandover, error) {
	data, err := f.takeBytes()
	defer clear(data)
	if err != nil {
		return nil, err
	}
	h, err := decodeHandover(data)
	if err != nil {
		return nil, err
	}
	if err := f.checkTaken(h, want); err != nil {
		h.wipe()
		return nil, err
	}
	return h, nil
}

// takeBytes checks the file, removes its name and only then reads it.
func (f *handoverFile) takeBytes() (_ []byte, err error) {
	dir, err := f.openDir()
	if err != nil {
		return nil, refuseHandover(handoverUnsafe, "the folder cannot be opened", err)
	}
	defer dir.Close()
	dirErr := checkHandoverDir(dir)
	if err := unlinkHandover(dir, handoverTmpName); err != nil && dirErr == nil {
		dirErr = refuseHandover(handoverUnsafe, "an unfinished file cannot be removed", err)
	}

	// O_NONBLOCK: a FIFO must not hold up the start.
	fd, err := unix.Openat(int(dir.Fd()), handoverName,
		unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err == unix.ENOENT {
		if dirErr != nil {
			return nil, dirErr
		}
		return nil, refuseHandover(handoverNone, "there is no file", nil)
	}
	// From here on the name is removed, whatever is wrong with the file.
	refuse := func(err error) ([]byte, error) {
		if gone := unlinkHandover(dir, handoverName); gone != nil {
			return nil, refuseHandover(handoverUnsafe, "the file is refused and cannot be removed", gone)
		}
		return nil, err
	}
	if err != nil {
		return refuse(refuseHandover(handoverUnsafe, "the file cannot be opened", err))
	}
	file := os.NewFile(uintptr(fd), handoverName)
	defer file.Close()
	if dirErr != nil {
		return refuse(dirErr)
	}
	size, err := f.checkFile(file)
	if err != nil {
		return refuse(err)
	}
	if size > handoverMaxFile {
		return refuse(refuseHandover(handoverBad, "the file is too long", nil))
	}

	if err := f.step(handoverStepUnlink); err != nil {
		return nil, refuseHandover(handoverUnsafe, "the file cannot be removed", err)
	}
	if err := unix.Unlinkat(int(dir.Fd()), handoverName, 0); err != nil {
		return nil, refuseHandover(handoverUnsafe, "the file cannot be removed", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return nil, refuseHandover(handoverUnsafe, "the file cannot be checked", err)
	}
	if st.Nlink != 0 {
		return nil, refuseHandover(handoverUnsafe, "the file still has a name after it was removed", nil)
	}

	if err := f.step(handoverStepRead); err != nil {
		return nil, refuseHandover(handoverBad, "the file cannot be read", err)
	}
	// One byte more than a file may have, so that one that grew is refused.
	buf := make([]byte, handoverMaxFile+1)
	n, err := io.ReadFull(file, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		clear(buf)
		return nil, refuseHandover(handoverBad, "the file cannot be read", err)
	}
	return buf[:n], nil
}

// checkTaken holds a record against this boot, the time, the instance, the
// activation record and the running executable.
func (f *handoverFile) checkTaken(h *leadHandover, want handoverWant) error {
	if boot, err := f.boot(); err != nil || boot != h.BootID {
		return refuseHandover(handoverStale, "the file is of another boot", nil)
	}
	now := f.now()
	if now < h.WrittenNS {
		return refuseHandover(handoverStale, "the file was written after now", nil)
	}
	if now-h.WrittenNS > uint64(handoverMaxAge) {
		return refuseHandover(handoverStale, "the file is too old", nil)
	}
	if h.Authority != want.Authority || h.Incarnation != want.Incarnation {
		return refuseHandover(handoverBad, "the file is of another instance", nil)
	}
	if h.To.handoverRecordID != want.Record {
		return refuseHandover(handoverWaiver, "the file is for another waiver", nil)
	}
	if self, err := f.self(); err != nil || self != h.To.Ataniqd {
		return refuseHandover(handoverBuild, "the file is for another daemon executable", nil)
	}
	return nil
}

// takenHandover is what a daemon's start got from the file: the record, or the
// code of the reason why there is none.
type takenHandover struct {
	h    *leadHandover
	code string
}

// wipe zeroes the secrets of the record, if there is one.
func (t takenHandover) wipe() {
	if t.h != nil {
		t.h.wipe()
	}
}

// takeHandover takes the file that the daemon before may have left. The caller
// holds both locks. After it no file is left, whole or not, unless its name
// cannot be removed, and then nothing of it is used. A file that is not used is
// no error of the start: every lead is then closed.
func (m *managedDaemon) takeHandover() takenHandover {
	file := newHandoverFile(m.RuntimeDir)
	want := handoverWant{Authority: m.cfg.Instance.Authority, Incarnation: m.cfg.Instance.Incarnation}
	// A daemon that does not know its own record names none, which no file is
	// for.
	if d := m.cfg.Handover; d != nil {
		want.Record = handoverRecordID{Digest: d.started.Digest, Epoch: d.started.Record.ActivationEpoch}
		if d.place != nil {
			d.place(file)
		}
	}
	h, err := file.take(want)
	if err == nil {
		return takenHandover{h: h}
	}
	code := handoverUnsafe
	if he := (*handoverError)(nil); errors.As(err, &he) {
		code = he.code
	}
	if code != handoverNone {
		m.logf("lead handover: not used: %s", SafeText(err.Error()))
	}
	return takenHandover{code: code}
}

// dropHandover removes the file for a start that was ended before takeHandover,
// as RemoveHandover does for one that is refused. The start has given back the
// locks that it had, because the removal takes the daemon lock itself.
func (m *managedDaemon) dropHandover() {
	if err := RemoveHandover(m.StateDir, m.RuntimeDir, uint32(m.EUID())); err != nil {
		m.logf("lead handover: not removed: %s", SafeText(err.Error()))
	}
}

// The reasons for which a daemon that stops writes no file. The first five
// say that the restart is not a planned one.
const (
	// handoverRecordInvalid: there is no activation record that is valid now.
	handoverRecordInvalid = "record-invalid"
	// handoverRecordSame: the record is the one the daemon started with.
	handoverRecordSame = "record-same"
	// handoverRecordNotNewer: another record, whose epoch is not higher.
	handoverRecordNotNewer = "record-not-newer"
	// handoverRecordNoBuild: the record names no daemon executable.
	handoverRecordNoBuild = "record-no-build"
	// handoverRecordDiffers: the record permits something else than the one
	// the daemon started with.
	handoverRecordDiffers = "record-differs"

	// handoverNotSealed: the control journal was not sealed.
	handoverNotSealed = "control-not-sealed"
	// handoverUnreadable: the control journal or the registry cannot be read.
	handoverUnreadable = "state-unreadable"
	// handoverNoLead: no lead qualifies.
	handoverNoLead = "no-lead"
)

// devHandoverConfig is the handover's part of ManagedConfig.
type devHandoverConfig struct {
	// Handover tells a planned restart from any other stop. Without one the
	// daemon writes no file.
	Handover *DevHandover
}

// DevHandover is the activation record that this daemon started with, and the
// way to read the record that is installed when it stops.
//
// The daemon cannot tell one stop signal from another. A planned restart is one
// where root has already installed the next record: a deploy and a renewal of
// the waiver both do that before they restart the daemon.
type DevHandover struct {
	started activation.Verified
	read    func() activation.State
	// place changes the file's place before it is used. Tests only.
	place func(*handoverFile)
}

// NewDevHandover takes the record that the daemon started with and the reader
// that read it.
func NewDevHandover(started activation.Verified, read func() activation.State) *DevHandover {
	return &DevHandover{started: started, read: read}
}

// next reads the installed record again. It returns the record if the stop is
// part of a planned restart, and otherwise the reason why it is not.
func (d *DevHandover) next() (activation.Verified, string) {
	st := d.read()
	if st.Status != activation.Valid || st.Verified == nil {
		return activation.Verified{}, handoverRecordInvalid
	}
	v := *st.Verified
	switch {
	case v.Digest == d.started.Digest:
		return activation.Verified{}, handoverRecordSame
	case v.Record.ActivationEpoch <= d.started.Record.ActivationEpoch:
		return activation.Verified{}, handoverRecordNotNewer
	case !handoverHex(v.Record.Builds.Ataniqd, 2*sha256.Size):
		return activation.Verified{}, handoverRecordNoBuild
	case !onlyRenewed(d.started.Record, v.Record):
		return activation.Verified{}, handoverRecordDiffers
	}
	return v, ""
}

// onlyRenewed reports whether next is old but for the members that a deploy or
// a renewal changes: the epoch, the builds and the two times. The whole records
// are compared, so a member that is added to the record later counts as a
// difference until it is listed here.
func onlyRenewed(old, next activation.Record) bool {
	old.ActivationEpoch = next.ActivationEpoch
	old.Builds = next.Builds
	old.SignedAt = next.SignedAt
	old.Waiver.NotAfter = next.Waiver.NotAfter
	return reflect.DeepEqual(old, next)
}

// waiver is the waiver of the leads that this daemon started.
func (d *DevHandover) waiver() (handoverOwnWaiver, error) {
	end, err := time.Parse(time.RFC3339, d.started.Record.Waiver.NotAfter)
	if err != nil {
		return handoverOwnWaiver{}, errors.New("lead handover: the waiver's end cannot be read")
	}
	return handoverOwnWaiver{Digest: d.started.Digest, NotAfter: end.UTC()}, nil
}

// handOver writes the file for the next daemon if this stop is part of a
// planned restart and a lead qualifies. It is the last thing a daemon does
// before it gives its locks back: nothing runs any more that could change a
// lead or the control journal. pin is the digest of the sealed control pin.
//
// It cannot fail the stop. Without a file the next daemon closes every lead,
// as it does after any other stop.
func (m *managedDaemon) handOver(pin string, sealed bool) {
	d := m.cfg.Handover
	if d == nil || m.drive == nil {
		return
	}
	table, ok := m.drive.secrets.(*launchSecrets)
	if !ok {
		return
	}
	none := func(why string) { m.logf("lead handover: none: %s", why) }
	if !sealed {
		none(handoverNotSealed)
		return
	}
	next, why := d.next()
	if why != "" {
		none(why)
		return
	}
	leads, err := m.handoverLeads(d, table, next.Record)
	if err != nil {
		none(handoverUnreadable)
		return
	}
	if len(leads) == 0 {
		none(handoverNoLead)
		return
	}
	h := &leadHandover{Leads: leads, handoverHead: handoverHead{
		Authority: m.cfg.Instance.Authority, Incarnation: m.cfg.Instance.Incarnation, ControlPinSHA256: pin,
		From: handoverRecordID{Digest: d.started.Digest, Epoch: d.started.Record.ActivationEpoch},
		To: handoverNext{handoverRecordID: handoverRecordID{Digest: next.Digest, Epoch: next.Record.ActivationEpoch},
			Ataniqd: next.Record.Builds.Ataniqd},
	}}
	file := newHandoverFile(m.RuntimeDir)
	if d.place != nil {
		d.place(file)
	}
	if err := h.fillSecrets(table); err != nil {
		none(handoverNoLead)
		return
	}
	if err := file.write(h); err != nil {
		m.logf("lead handover: not written: %s", SafeText(err.Error()))
		return
	}
	m.logf("lead handover: written for %d lead(s) and the record of epoch %d", len(h.Leads), next.Record.ActivationEpoch)
}

// handoverLeads returns the leads that the next daemon may keep, without their
// secrets. Each is the newest launch of its role, wanted running and released
// by its drive, with both units observed. It is not closing, no stop of it is
// in doubt, its own waiver has not ended and next covers its project. A lead
// that this daemon took back keeps the waiver that it came with, so that no
// number of restarts moves its end, and the launch-auth version of its holder.
func (m *managedDaemon) handoverLeads(d *DevHandover, table *launchSecrets, next activation.Record) ([]handoverLead, error) {
	own, err := d.waiver()
	if err != nil {
		return nil, err
	}
	if m.cfg.Expiry == nil || m.cfg.Expiry.expired() || !m.cfg.Expiry.end.Equal(own.NotAfter) || !m.Clock.Now().Before(own.NotAfter) {
		return nil, nil
	}
	own.BootLimitNS = m.cfg.Expiry.limit
	stops, err := m.stopsInDoubt()
	if err != nil {
		return nil, err
	}
	entries, err := m.reg.List()
	if err != nil {
		return nil, err
	}
	released := table.releasedHolders()
	var leads []handoverLead
	for _, e := range entries {
		if e.Intent == nil || e.Assignment == nil || e.Desired != leadregistry.DesiredRunning || m.drive.closer.holds(e.Role) {
			continue
		}
		launch := assignment.LaunchID{Epoch: e.Intent.Epoch, Intent: e.Intent.ID}
		key := e.Assignment.Head.Key
		if stops[string(deskLaunchOf(launch.Epoch, launch.Intent))] || next.CheckScope(key.Home, key.Project) != nil {
			continue
		}
		waiver, auth := own, wire.LaunchAuthVersion
		if k, ok := m.kept.find(e.Role, launch); ok {
			if k.end.expired() {
				continue
			}
			waiver, auth = k.waiver, k.auth
		}
		dispatches, err := m.reg.Dispatches(e.Role)
		if err != nil {
			return nil, err
		}
		units := map[unitid.Purpose]handoverUnit{}
		for _, u := range dispatches {
			if u.Launch == launch && u.Stage == leadregistry.StageObserved && u.InvocationID != "" && u.ControlGroupPath != "" {
				units[u.Purpose] = handoverUnit{Unit: u.Name, Invocation: u.InvocationID, ControlGroup: u.ControlGroupPath}
			}
		}
		holder, workload := units[unitid.Holder], units[unitid.Workload]
		if workload.Unit == "" || !released[holder.Unit] {
			continue
		}
		leads = append(leads, handoverLead{handoverLeadHead: handoverLeadHead{
			Role: e.Role, LaunchEpoch: launch.Epoch, LaunchIntent: launch.Intent,
			Holder: holder, Workload: workload, Waiver: waiver, Auth: auth,
		}})
	}
	return leads, nil
}

// releasedHolders names the holders whose secret is marked released.
func (s *launchSecrets) releasedHolders() map[string]bool {
	out := map[string]bool{}
	for holder, c := range s.released() {
		clear(c.b[:])
		out[holder] = true
	}
	return out
}

// stopsInDoubt names the launches, in the form of the control journal, with a
// stop or brake-stop that was admitted and has no outcome that settles it: none
// at all, or an uncertain one. Such a stop may not have reached the registry,
// which then still shows the lead as wanted. It reads the closed journal and
// takes only the bytes that the seal covers.
func (m *managedDaemon) stopsInDoubt() (map[string]bool, error) {
	j := m.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	f, err := controlFile(filepath.Join(m.cfg.ControlDir, controljournal.FileName), unix.O_RDONLY, j.uid)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	type command struct {
		p  controljournal.Principal
		id string
	}
	open := map[command]string{}
	sum := sha256.New()
	err = controljournal.Replay(io.TeeReader(f, sum), func(r controljournal.Record) error {
		c := command{controljournal.Principal{Issuer: r.Issuer, ClientID: r.ClientID}, r.CommandID}
		switch {
		case r.Kind == controljournal.KindAdmitted && (r.Op == controljournal.OpStop || r.Op == controljournal.OpBrakeStop):
			open[c] = r.LaunchID
		case r.Kind == controljournal.KindOutcome && r.Result != controljournal.ResultUncertain:
			delete(open, c)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(sum.Sum(nil), j.digest.Sum(nil)) {
		return nil, errors.New("lead handover: the control journal is not the sealed one")
	}
	launches := map[string]bool{}
	for _, launch := range open {
		launches[launch] = true
	}
	return launches, nil
}

// RemoveHandover removes a file that was left behind in the runtime folder,
// for a daemon that refuses to start, or whose start was ended before it took
// the file: nobody may use the secrets in it any more. state is the daemon's state folder and uid its user, which the caller
// must be.
//
// It holds the daemon lock while it does so. If the lock is held, another
// daemon runs, which owns the file, and nothing is done. It takes the lock on
// the file that is there and never makes or changes one, because the refusal
// may be that this is the wrong state folder. Without a lock file no daemon has
// run on this state.
func RemoveHandover(state, runtime string, uid uint32) error {
	lock, err := controlFile(leadlock.DaemonPath(state), unix.O_RDONLY, uid)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return refuseHandover(handoverUnsafe, "the daemon lock cannot be opened", err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == unix.EWOULDBLOCK {
		return nil
	} else if err != nil {
		return refuseHandover(handoverUnsafe, "the daemon lock cannot be taken", err)
	}
	// A lock on a file that was replaced meanwhile keeps nobody out.
	if _, err := checkControlFile(lock, uid); err != nil {
		return refuseHandover(handoverUnsafe, "the daemon lock was replaced", err)
	}
	return newHandoverFile(runtime).remove()
}
