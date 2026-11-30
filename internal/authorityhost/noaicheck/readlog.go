package noaicheck

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"strings"
	"syscall"
)

const (
	// maxWaivedFile bounds the file whose hash is taken when a read finds
	// it larger than the reader allows (see tree.readFileInfo): the hit
	// "unreadable <file> file too large" can be waived for a file up to it.
	maxWaivedFile = 8 << 20
	// maxReadLog bounds the files the log keeps a hash of. A file that
	// comes after the bound has no hash, so nothing waives a hit about it.
	maxReadLog = 1 << 18
)

// noOwner is the owner the log keeps for a read that has no descriptor to
// ask; no user is it.
const noOwner = ^uint32(0)

// readRec is what the log keeps of one file.
type readRec struct {
	sum      string // sha256 of the bytes the read returned, lower-case hex; "" when none
	uid      uint32 // owner of the descriptor the bytes came from
	perm     fs.FileMode
	conflict bool // read more than once, and not the same each time
	// hits are the hits (see hitKey) that a read of this file gave, or that
	// the check made of its bytes: a waiver applies to one of them and to no
	// other hit at the same path.
	hits map[hitKey]bool
}

// hitKey is a hit as the log knows it: its reason word (see Hit.Waivable)
// and its detail.
type hitKey struct{ reason, detail string }

// readLog holds, for each file the run read, the sha256 of the bytes that
// read returned to the check, which are the bytes it parsed. A waiver is
// compared to it and to nothing read again later (see Checker.waived): a
// file changed after the check parsed it, or between two of its reads,
// cannot make a hit a notice. A file read more than once with different
// bytes, owner or mode, or once with none (a failed read), is a conflict
// and waives nothing. Each record also holds the hits that read gave
// (hitKey): "unreadable <file> file too large" is noted by the read that
// found the file too large, and an incomplete hit about a file is noted when
// the check emits it about a file it has read. A hit about a path that the
// log does not hold such a hit for, an unreadable hit that no logged read
// gave (a walk, a folder's open, the release tree's failure at the path) or
// a hit about a file not read at all, marks the path as conflicting: nothing
// is waived at it. A file under proc/ is never kept.
//
// The log also keeps how each file was reached, for the waiver's narrow rule
// (see Checker.waived): a file is waived only when it was reached by one name.
// The read is logged under the resolved path of the file; reached notes each
// name it was reached by (the spelling the check followed, see rooted and
// join). A link on that spelling is seen by the lstat walk of the hit's path
// when the report is made; markLinked is for the one name the check builds
// from a link's target (a unit file's), which the walk cannot see. A file
// reached by two names, and a name marked, are never waived.
type readLog struct {
	m      map[string]*readRec
	named  map[string]*reach // the names each resolved path was reached by
	linked map[string]bool   // the names marked as reached through a link
	// lost says the log could not keep every name (it holds no more): a
	// waiver can then no longer be shown safe, and none is given.
	lost bool
}

// reach is the first name a file was reached by, and whether another came.
type reach struct {
	first    string
	twoNames bool
}

func newReadLog() *readLog {
	return &readLog{m: map[string]*readRec{}, named: map[string]*reach{}, linked: map[string]bool{}}
}

// reached records that the file logged under target (its resolved path) was
// reached by the name, as a hit shows it. It is called on every access, those
// served from the parse cache too.
func (l *readLog) reached(name, target string) {
	if l == nil || strings.HasPrefix(target, "/proc/") {
		return
	}
	r, ok := l.named[target]
	switch {
	case !ok && len(l.named) >= maxReadLog:
		l.lost = true
	case !ok:
		l.named[target] = &reach{first: name}
	case r.first != name:
		r.twoNames = true
	}
}

// markLinked records that the name was built from the target of a link.
func (l *readLog) markLinked(name string) {
	if l == nil || strings.HasPrefix(name, "/proc/") || l.linked[name] {
		return
	}
	if len(l.linked) >= maxReadLog {
		l.lost = true
		return
	}
	l.linked[name] = true
}

// how says what the log knows of how the file named key was reached: a link
// was on the way to the name, or the file was reached by two names.
func (l *readLog) how(key string) (linked, twoNames bool) {
	if l == nil {
		return false, false
	}
	if r := l.named[key]; r != nil {
		twoNames = r.twoNames
	}
	return l.linked[key], twoNames
}

// add records one read of key (the file's path as a hit shows it). sum is
// "" for a read that gave no bytes; fi is the opened descriptor's stat, or
// nil when there is none; gave is the hit that read gives (an unreadable
// one), or nil.
func (l *readLog) add(key, sum string, fi fs.FileInfo, gave *hitKey) {
	if l == nil || strings.HasPrefix(key, "/proc/") {
		return
	}
	rec := readRec{sum: sum, uid: noOwner, perm: 0o777}
	if fi != nil {
		rec.perm = fi.Mode().Perm()
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			rec.uid = st.Uid
		}
	}
	if gave != nil {
		rec.hits = map[hitKey]bool{*gave: true}
	}
	old, ok := l.m[key]
	switch {
	case !ok:
		if len(l.m) >= maxReadLog {
			return
		}
		l.m[key] = &rec
	case old.sum != rec.sum || old.uid != rec.uid || old.perm != rec.perm:
		old.conflict = true
	case gave != nil:
		if old.hits == nil {
			old.hits = map[hitKey]bool{}
		}
		old.hits[*gave] = true
	}
}

// conflicted marks key as conflicting: nothing waives a hit at it. It makes
// the record when the log holds none, so that a read made later does not
// clear it.
func (l *readLog) conflicted(key string) {
	if l == nil || strings.HasPrefix(key, "/proc/") {
		return
	}
	if old, ok := l.m[key]; ok {
		old.conflict = true
	} else if len(l.m) < maxReadLog {
		l.m[key] = &readRec{conflict: true}
	}
}

// attest is called with each hit the check emits that a waiver can pin (see
// Hit.Waivable), about file: reason is the word a waiver names for it and
// detail the hit's detail. An unreadable hit is attested only when it comes
// from a read (fromRead, decided by the error and not by its text) and a
// logged read of file gave that same hit; an incomplete hit, when the log
// holds a read of file, and then the hit is noted in its record. Any other
// is a hit about a path the check did not read, or one a read did not give,
// and marks the path as conflicting.
func (l *readLog) attest(file, reason, detail string, unreadable, fromRead bool) {
	if l == nil {
		return
	}
	rec, ok := l.m[file]
	if !ok || rec.conflict {
		l.conflicted(file)
		return
	}
	k := hitKey{reason, detail}
	switch {
	case unreadable && !fromRead:
		// Not from a read (a walk, a folder's open, the release tree), even
		// when its words are those of the read's hit.
		l.conflicted(file)
	case rec.hits[k]:
	case unreadable:
		l.conflicted(file)
	default:
		if rec.hits == nil {
			rec.hits = map[hitKey]bool{}
		}
		rec.hits[k] = true
	}
}

// get returns what the log holds of key: ok is false for a file the run did
// not read, one read more than once with different results or that a hit
// marked as conflicting, or one whose read gave no bytes.
func (l *readLog) get(key string) (readRec, bool) {
	if l == nil {
		return readRec{}, false
	}
	if l.lost {
		return readRec{}, false
	}
	rec, ok := l.m[key]
	if !ok || rec.conflict || rec.sum == "" {
		return readRec{}, false
	}
	return *rec, true
}

// key is the name a hit gives the file at the resolved path p of t.
func (t *tree) key(p string) string {
	if t.prefix == "" {
		return show(p)
	}
	return t.prefix + "/" + p
}

// sumOf is the sha256 of data in lower-case hex.
func sumOf(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// sumLarge is the sha256 of a file the reader found larger than it allows:
// head, the bytes already read, and the rest of the descriptor, up to
// maxWaivedFile in all, charged to the run's budget. It is "" for a file
// larger than that, a read error, or a spent budget (ok false).
func (t *tree) sumLarge(f io.Reader, head []byte) (sum string, ok bool) {
	h := sha256.New()
	h.Write(head)
	n, err := io.Copy(h, io.LimitReader(f, maxWaivedFile-int64(len(head))+1))
	if !t.b.read(n) {
		return "", false
	}
	if err != nil || int64(len(head))+n > maxWaivedFile {
		return "", true
	}
	return hex.EncodeToString(h.Sum(nil)), true
}
