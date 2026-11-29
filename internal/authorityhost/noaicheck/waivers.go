package noaicheck

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"syscall"
)

// The owner's waiver file, below the root: root's, never part of a release.
// A line of it waives one incomplete result of the check (a hit that says
// the check could not see a place) for one file, by the reason the hit gives
// and the file's content as the check read it; the hit is then reported as a
// notice instead of a finding (see Hit.Class). It is the owner's only way to
// accept what the check cannot read or parse in a profile or a unit he has
// looked at himself.
const (
	WaiverFolder = "etc/authority-host"
	WaiverName   = "noaicheck-waivers"
	// WaiverHostPath is the file as the owner finds it on the host.
	WaiverHostPath = "/" + WaiverFolder + "/" + WaiverName
)

// PathWaivers is the name of the incomplete hit for a waiver file that
// cannot be used, "HIT incomplete waivers <reason>". It is itself a finding
// and is never waived. The reasons (its detail) are DetailUntrusted,
// DetailMalformed and DetailUnreadable.
const PathWaivers = "waivers"

const (
	// DetailUntrusted: the waiver file, or a folder above it, is not a
	// plain file or folder owned by root (the trusted user) and not
	// writable by group or others, or is a link.
	DetailUntrusted = "untrusted"
	// DetailMalformed: the file does not follow the grammar (see
	// ParseWaivers) or is larger than MaxWaiverFile.
	DetailMalformed = "malformed"
	// DetailUnreadable: the file could not be read.
	DetailUnreadable = "unreadable"
)

// MaxWaiverFile bounds the waiver file.
const MaxWaiverFile = 64 << 10

// Waiver is one line of the waiver file.
type Waiver struct {
	Reason string // the reason word of the hit (see Hit.Waivable)
	Path   string // the exact path of the file the hit is about
	SHA256 string // lower-case hex of that file's content
}

// WaivableReasons are the reason words a waiver line can name, in the order
// of the table that decides them: "unreadable" and the name of each
// incomplete hit that is about one file (see incompleteByName).
func WaivableReasons() []string {
	out := []string{KindUnreadable}
	for name, s := range incompleteByName {
		if s == pinsDetail {
			out = append(out, name)
		}
	}
	slices.Sort(out[1:])
	return out
}

// isWaivableReason reports whether r is a reason word a line can name.
func isWaivableReason(r string) bool {
	return r == KindUnreadable || incompleteByName[r] == pinsDetail
}

// ErrWaivers is wrapped by every refusal of the waiver file's content.
var ErrWaivers = errors.New("invalid waiver file")

// ParseWaivers reads the waiver file. The grammar is strict; any other
// content is refused as a whole, so that a half-read file never waives
// anything:
//
//	# a comment line: '#' in the first column
//	env-source /etc/profile.d/x.sh 0123...cdef
//	unreadable /usr/share/x/y 0123...cdef
//
// A line is blank, a comment ('#' in its first column), or exactly
// REASON SP PATH SP SHA256 with single spaces and nothing before or after.
// REASON is the word of the hit that says why the check is not complete,
// and no other: "unreadable" for "HIT unreadable ...", and for "HIT
// incomplete NAME PATH" the NAME, one of path, env-syntax, env-source and
// release-syntax (Hit.Waivable, WaivableReasons). PATH is a clean absolute
// path of printable ASCII without a space, a quote or a backslash, and is
// not "/". SHA256 is 64 lower-case
// hexadecimal digits: the first field of sha256sum's output. The whole file
// is printable ASCII and newlines (no tab, carriage return, NUL or other
// byte), is at most MaxWaiverFile bytes, ends with a newline when it is not
// empty, and names no reason and path twice. An error names the line, never
// its text.
func ParseWaivers(data []byte) ([]Waiver, error) {
	if len(data) > MaxWaiverFile {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrWaivers, MaxWaiverFile)
	}
	if len(data) == 0 {
		return nil, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("%w: the last line has no newline", ErrWaivers)
	}
	var out []Waiver
	seen := map[[2]string]bool{}
	for i, line := range strings.Split(string(data[:len(data)-1]), "\n") {
		n := i + 1
		for j := 0; j < len(line); j++ {
			if b := line[j]; b < ' ' || b >= 0x7f {
				return nil, fmt.Errorf("%w: line %d: a byte that is not printable ASCII", ErrWaivers, n)
			}
		}
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Split(line, " ")
		if len(f) != 3 {
			return nil, fmt.Errorf("%w: line %d: not REASON PATH SHA256 with single spaces", ErrWaivers, n)
		}
		w := Waiver{Reason: f[0], Path: f[1], SHA256: f[2]}
		if !isWaivableReason(w.Reason) {
			return nil, fmt.Errorf("%w: line %d: the reason is not one a waiver can name (%s)", ErrWaivers, n, strings.Join(WaivableReasons(), ", "))
		}
		if !path.IsAbs(w.Path) || path.Clean(w.Path) != w.Path || w.Path == "/" || strings.ContainsAny(w.Path, "\"\\") {
			return nil, fmt.Errorf("%w: line %d: the path is not a clean absolute path", ErrWaivers, n)
		}
		if len(w.SHA256) != sha256.Size*2 || strings.Trim(w.SHA256, "0123456789abcdef") != "" {
			return nil, fmt.Errorf("%w: line %d: the hash is not 64 lower-case hexadecimal digits", ErrWaivers, n)
		}
		key := [2]string{w.Reason, w.Path}
		if seen[key] {
			return nil, fmt.Errorf("%w: line %d: the reason and path are named twice", ErrWaivers, n)
		}
		seen[key] = true
		out = append(out, w)
	}
	return out, nil
}

// waiverSet is the waiver file as the run read it, once.
type waiverSet struct {
	list    []Waiver
	problem string // the detail of the hit PathWaivers; "" when the file is absent or good
}

// trustedNode reports whether fi is owned by the trusted user and cannot be
// written by group or others.
func (c *Checker) trustedNode(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == c.TrustedUID && fi.Mode().Perm()&0o022 == 0
}

// waivers reads the waiver file once per run: the file and every folder
// above it, from the root down, must be plain (no link) and owned by the
// trusted user (TrustedUID, root on the host) and not writable by group or
// others, and the file is read from the descriptor whose owner and mode are
// checked, as the switch policy is. A file that is not there is no waivers
// and no problem; one that is there and fails any of that is a problem (a
// finding of its own, and nothing is waived).
func (c *Checker) waivers() *waiverSet {
	if c.waiver != nil {
		return c.waiver
	}
	w := &waiverSet{}
	c.waiver = w
	// Reading is not charged to the run: a budget spent by the walks must
	// not make a waiver unreadable, and what it reads is a few kilobytes.
	base := c.t.b
	c.t.b = base.fork()
	defer func() { c.t.b = base }()

	chain := []string{".", "etc", WaiverFolder, WaiverFolder + "/" + WaiverName}
	untrusted := false
	for i, rel := range chain {
		fi, err := c.t.r.Lstat(rel)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return w
		case err != nil:
			w.problem = DetailUnreadable
			return w
		}
		last := i == len(chain)-1
		if !c.trustedNode(fi) || (!last && !fi.IsDir()) || (last && !fi.Mode().IsRegular()) {
			untrusted = true
		}
	}
	if untrusted {
		w.problem = DetailUntrusted
		return w
	}
	_, data, fi, err := c.t.readFileInfo(chain[len(chain)-1], MaxWaiverFile)
	switch {
	case errors.Is(err, errTooLarge):
		w.problem = DetailMalformed
		return w
	case err != nil:
		w.problem = DetailUnreadable
		return w
	case !c.trustedNode(fi):
		w.problem = DetailUntrusted
		return w
	}
	list, err := ParseWaivers(data)
	if err != nil {
		w.problem = DetailMalformed
		return w
	}
	w.list = list
	return w
}

// waived reports whether the owner waived h: a line of the waiver file
// names the reason of the hit (Hit.Waivable) and the exact path of its file,
// and the sha256 the line pins is that of the bytes this run read from that
// file, once or several times alike (the readLog: the bytes the check
// parsed, never a second read made to report). It is not when the path was
// read with different bytes, or failed once, or when the file was not read
// at all. The path is the one the hit names, which for a startup file
// reached through a link is the path it was reached by, never the target's.
// A line for a file that is not owned by the trusted user (root) or is
// writable by group or others, or whose path, from the root down, has a
// folder, a link or a file that is not owned by the trusted user and not
// writable by group or others (a link's mode is not asked: it has none), or
// leads to another file than the one the run read (see pathTrusted), is
// refused: whoever can write the file, one of its folders or a link on its
// way can change the file after the check; refused is true for it.
func (c *Checker) waived(h Hit) (ok, refused bool) {
	reason, file, can := h.Waivable()
	if !can {
		return false, false
	}
	w := c.waivers()
	for _, wv := range w.list {
		if wv.Reason != reason || wv.Path != file {
			continue
		}
		rec, read := c.t.reads.get(file)
		if !read || rec.sum != wv.SHA256 || !rec.hits[hitKey{reason, h.Detail}] {
			return false, false
		}
		target, _ := c.t.reads.target(file)
		if rec.uid != c.TrustedUID || rec.perm&0o022 != 0 || !c.pathTrusted(file, target) {
			return false, true
		}
		return true, false
	}
	return false, false
}

// pathTrusted reports whether the path file (a clean absolute path, as a
// hit names it), followed from the root down as a process follows it, holds
// only nodes owned by the trusted user: every folder and the file not
// writable by group or others, every link it passes (a link in a folder
// that is trusted, and so itself the trusted user's to change), and the
// links they lead to in turn; and whether it ends at target, the name the
// read of the file is logged under (see readLog.aliasOf). It looks at them
// when the hit is classified, with no budget (a few lstats of a path the run
// already read); a node it cannot look at, a loop, or an end that is not the
// file the run read, is not trusted. A file that is no longer there at its
// end is not a change of it, and the run's own record of the read decides.
func (c *Checker) pathTrusted(file, target string) bool {
	trusted := func(fi fs.FileInfo) bool {
		st, ok := fi.Sys().(*syscall.Stat_t)
		return ok && st.Uid == c.TrustedUID
	}
	fi, err := c.t.r.Lstat(".")
	if err != nil || !fi.IsDir() || !c.trustedNode(fi) {
		return false
	}
	parts := strings.Split(clean(file), "/")
	done := "."
	links := 0
	for len(parts) > 0 {
		p := parts[0]
		parts = parts[1:]
		switch p {
		case "", ".":
			continue
		case "..":
			done = clean(path.Dir(done))
			continue
		}
		next := path.Join(done, p)
		fi, err := c.t.r.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) && len(parts) == 0 {
			// The file itself is gone, as it may be once the run has read
			// it (the report reads nothing again): its owner and mode are
			// those of the descriptor the run read.
			done = next
			break
		}
		if err != nil || !trusted(fi) {
			return false
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			if !c.trustedNode(fi) || (len(parts) > 0 && !fi.IsDir()) {
				return false
			}
			done = next
			continue
		}
		links++
		if links > maxLinks {
			return false
		}
		dest, err := c.t.r.Readlink(next)
		if err != nil {
			return false
		}
		if strings.HasPrefix(dest, "/") {
			done = "."
		}
		parts = append(strings.Split(dest, "/"), parts...)
	}
	return c.t.key(done) == target
}

// NoteWaiverRefused is the text of the note that says a waiver was refused
// because of who owns the file or one of the folders above it; the file's
// path follows it.
const NoteWaiverRefused = "waiver not applied, the file, the folders above it and any link on its way " +
	"must be owned by root and not writable by group or others to be waived: "
