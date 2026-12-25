package screen

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/intake"
)

const (
	// bytesPerRecord is the output that diff-tree may write for each record
	// on average: a record has about 150 bytes of modes, ids and status, and
	// a path. More is the kind limit.
	bytesPerRecord = 1024
	// maxMetaField is the longest field before a path: the modes, the ids
	// and the status.
	maxMetaField = 256
)

// Git file modes, as numbers.
const (
	modeFile       = 0o100644
	modeExecutable = 0o100755
	modeLink       = 0o120000
	modeSubmodule  = 0o160000
)

// record is one entry of the raw output of diff-tree.
type record struct {
	oldMode, newMode uint32
	oldID, newID     string
	status           byte
	// path is the path, or its first maxPath+1 bytes when long is set.
	path string
	long bool
}

// recordReader reads the output of "diff-tree --stdin -z --raw" as it
// arrives. A field that is a full object id is the header of the commit
// whose records follow; then each record is one field with the modes, the
// ids and the status and one with the path. It holds one field at a time,
// and of a path no more than maxPath+1 bytes.
type recordReader struct {
	header func(id string) error
	record func(rec record) error

	field []byte
	long  bool
	meta  *record
}

func (r *recordReader) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		j := bytes.IndexByte(p, 0)
		part := p
		if j >= 0 {
			part = p[:j]
		}
		if err := r.add(part); err != nil {
			return 0, err
		}
		if j < 0 {
			return n, nil
		}
		p = p[j+1:]
		if err := r.end(); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// add appends to the field being read, within its cap.
func (r *recordReader) add(part []byte) error {
	limit := maxMetaField
	if r.meta != nil {
		limit = maxPath + 1
	}
	if room := limit - len(r.field); len(part) > room {
		if r.meta == nil {
			return errBadOutput
		}
		part = part[:room]
		r.long = true
	}
	r.field = append(r.field, part...)
	if len(r.field) > maxPath {
		r.long = true
	}
	return nil
}

// end takes the field that a NUL ended.
func (r *recordReader) end() error {
	f := r.field
	r.field = r.field[:0]
	if r.meta != nil {
		rec := *r.meta
		rec.path, rec.long = string(f), r.long
		r.meta, r.long = nil, false
		if rec.path == "" {
			return errBadOutput
		}
		return r.record(rec)
	}
	if gitenv.IsObjectID(string(f)) {
		return r.header(string(f))
	}
	rec, ok := parseMeta(f)
	if !ok {
		return errBadOutput
	}
	r.meta = &rec
	return nil
}

// finish reports an error unless the output ended after a whole record.
func (r *recordReader) finish() error {
	if len(r.field) > 0 || r.meta != nil {
		return errBadOutput
	}
	return nil
}

// parseMeta reads ":<old mode> <new mode> <old id> <new id> <status>".
func parseMeta(f []byte) (record, bool) {
	var rec record
	if len(f) == 0 || f[0] != ':' {
		return rec, false
	}
	parts := strings.Split(string(f[1:]), " ")
	if len(parts) != 5 || len(parts[4]) != 1 {
		return rec, false
	}
	var ok1, ok2 bool
	rec.oldMode, ok1 = parseMode(parts[0])
	rec.newMode, ok2 = parseMode(parts[1])
	rec.oldID, rec.newID, rec.status = parts[2], parts[3], parts[4][0]
	if !ok1 || !ok2 || !gitenv.IsObjectID(rec.oldID) || !gitenv.IsObjectID(rec.newID) {
		return rec, false
	}
	switch rec.status {
	case 'A', 'M', 'T', 'D':
	default:
		return rec, false
	}
	if (rec.status == 'A') != (rec.oldMode == 0) || (rec.status == 'D') != (rec.newMode == 0) {
		return rec, false
	}
	return rec, true
}

// parseMode reads a git mode: six octal digits.
func parseMode(s string) (uint32, bool) {
	if len(s) != 6 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '7' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 8, 32)
	return uint32(n), err == nil
}

// changes lists the change of every new commit against each of its parents,
// and of a root commit against the empty tree, with one diff-tree run, and
// judges each record as it arrives. It returns the file objects of the judged
// records, each once, in the order they were met.
func (r *run) changes(ctx context.Context, commits []string, par map[string]parents) ([]fileUse, error) {
	var in strings.Builder
	headers := 0
	for _, id := range commits {
		in.WriteString(id + "\n")
		headers += max(par[id].all, 1)
	}
	j := &judge{r: r, par: par, index: map[string]int{}}
	rr := &recordReader{header: j.header, record: j.record}
	maxOut := int64(r.s.cfg.MaxRecords+1)*bytesPerRecord + int64(headers)*(idLine+1)
	err := r.git(ctx, []string{
		"diff-tree", "--stdin", "-m", "-r", "-z", "--raw", "--no-renames", "--root", "--full-index",
	}, strings.NewReader(in.String()), maxOut, rr)
	if err != nil {
		return nil, err
	}
	if err := rr.finish(); err != nil {
		return nil, &gitError{sub: "diff-tree", how: "wrote output the screen cannot read", cause: err}
	}
	j.flush()
	return j.files, nil
}

// fileUse is a file object of the judged records: how many records name it,
// and whether its content is to be judged (see [Screen.judge]).
type fileUse struct {
	id      string
	uses    int
	content bool
}

// judge takes the records of diff-tree in order. The records of a commit
// with more than one parent are held until its last one, so that only the
// paths that differ from every parent are judged.
type judge struct {
	r   *run
	par map[string]parents
	cur string
	n   int
	// held, count: the records of the current merge, the first of each path
	// in order, and how many each path has.
	held  []record
	count map[string]int
	files []fileUse
	index map[string]int
}

func (j *judge) header(id string) error {
	if _, ok := j.par[id]; !ok {
		return errBadOutput
	}
	if id != j.cur {
		j.flush()
		j.cur = id
	}
	return nil
}

func (j *judge) record(rec record) error {
	if j.cur == "" {
		return errBadOutput
	}
	j.n++
	if j.n > j.r.s.cfg.MaxRecords {
		return j.r.limit()
	}
	if j.par[j.cur].all > 1 {
		if j.count == nil {
			j.count = map[string]int{}
		}
		if j.count[rec.path] == 0 {
			j.held = append(j.held, rec)
		}
		j.count[rec.path]++
		return nil
	}
	j.take(rec)
	return nil
}

// flush judges the held records of the current merge: those of a path with a
// record for every distinct parent, which differs from each of them.
func (j *judge) flush() {
	need := j.par[j.cur].distinct
	for _, rec := range j.held {
		if j.count[rec.path] >= need {
			j.take(rec)
		}
	}
	j.held, j.count = j.held[:0], nil
}

func (j *judge) take(rec record) {
	file, content := j.r.s.judge(rec, j.r.found)
	if !file {
		return
	}
	i, ok := j.index[rec.newID]
	if !ok {
		i = len(j.files)
		j.index[rec.newID] = i
		j.files = append(j.files, fileUse{id: rec.newID})
	}
	j.files[i].uses++
	j.files[i].content = j.files[i].content || content
}

// judge counts the findings of one record in f: the marker search of its
// path for every record, the other kinds for its new side only (a deleted
// entry has none). It reports whether the record names a file object
// (file), and whether that object's content is to be judged (content): its
// id differs from the old side's, or the old side was no file. An object is
// judged once however many records name it; every record counts towards the
// size of the entries.
func (s *Screen) judge(rec record, f findings) (file, content bool) {
	// A deleted path is a changed path too, and a review lists it.
	if s.hasMarker([]byte(rec.path)) {
		f[KindLoginMarker]++
	}
	if rec.newMode == 0 {
		return false, false
	}
	switch rec.newMode {
	case modeFile, modeExecutable:
		file = true
	case modeLink:
		f[KindLink]++
	case modeSubmodule:
		f[KindSubmodule]++
	default:
		f[KindMode]++
	}
	if rec.long || badName(rec.path) {
		f[KindName]++
	}
	if !rec.long && s.loginName(rec.path) {
		f[KindLoginName]++
	}
	wasFile := rec.oldMode == modeFile || rec.oldMode == modeExecutable
	return file, file && (rec.newID != rec.oldID || !wasFile)
}

// badName reports whether a path is one the kind "name" refuses.
func badName(path string) bool {
	if len(path) > maxPath || intake.OddPath(path) != "" {
		return true
	}
	for _, el := range strings.Split(path, "/") {
		if el == "" || el == "." || el == ".." || len(el) > maxElement || isDotGit(el) {
			return true
		}
	}
	return false
}

// isDotGit reports whether an element reads ".git" after ASCII lower-casing
// and after its trailing dots and blanks are removed.
func isDotGit(el string) bool {
	t := strings.TrimRight(el, ". ")
	if len(t) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := t[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != ".git"[i] {
			return false
		}
	}
	return true
}

// loginName reports whether an element of path is one of the login names.
func (s *Screen) loginName(path string) bool {
	if len(s.names) == 0 {
		return false
	}
	for _, el := range strings.Split(path, "/") {
		if s.names[el] {
			return true
		}
	}
	return false
}
