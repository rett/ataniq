package switcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The bounds of what a comparison shows. A diff that would pass one of
// them cannot be shown whole, and the comparison fails (compare-failed,
// naming the path and the bound) before anything is signed: nothing is cut
// or left out of what the owner reads.
const (
	// maxShownFile: a text file larger than this is not shown as a diff.
	maxShownFile = 256 << 10
	// maxDiffCells bounds the table of one diff (the lines of the two
	// files that differ, multiplied).
	maxDiffCells = 1 << 20
	// maxDiffLines and maxDiffBytes bound the diff of one file.
	maxDiffLines = 200
	maxDiffBytes = 32 << 10
	// maxShownDiffLines bounds the diff lines of one comparison.
	maxShownDiffLines = 2000
	// diffContext is the unchanged lines shown around a change.
	diffContext = 3
)

// The kinds of a change.
const (
	changeAdded   = "added"
	changeRemoved = "removed"
	changeChanged = "changed"
	changeMode    = "mode changed" // the bytes are the same, the execute bits are not
)

// change is one path that differs between the live release and a stage.
type change struct {
	path     string
	kind     string // changeAdded, changeRemoved, changeChanged or changeMode
	folder   bool   // a folder, not a file
	expected bool
	// why says why an expected change is expected, or what of an
	// unexpected one is not shown.
	why string
	// mode is "not executable -> executable" (or the other way) when the
	// execute bits of a file both releases hold differ.
	mode string
	// diff is the unified diff of an unexpected file outside bin/
	// against the live copy, each line escaped by EscapeLine, whole:
	// within maxDiffLines and maxDiffBytes, or the comparison fails.
	diff []string
}

// comparison is the complete list of the changes of a stage against the
// live release, in path order.
type comparison struct {
	newID   string
	liveID  string // "" when there is no live release (no current)
	changes []change
	// explained: the stage's archive has the second builder's SHA-256, so
	// every change is expected (see comparer.explain).
	explained bool
}

// explainedWhy is the reason of a change that only the second builder's
// matching digest makes expected.
const explainedWhy = "the archive's sha256 is the second builder's"

// counts is the comparison in one line of numbers, for the summary.
func (c *comparison) counts() string {
	n := len(c.changes)
	if c.explained {
		return fmt.Sprintf("every change is explained by a matching second build (%d changes, none shown as a diff)", n)
	}
	return fmt.Sprintf("%d expected, %d unexpected against the live release %s", n-c.unexpected(), c.unexpected(), c.liveID)
}

// unexpected is the number of unexpected changes.
func (c *comparison) unexpected() int {
	n := 0
	for _, ch := range c.changes {
		if !ch.expected {
			n++
		}
	}
	return n
}

// lines is the comparison as the owner reads it, every path quoted whole by
// qWhole, never cut, and every diff line escaped: a head line, one line for each
// change (expected ones first), the diffs of the unexpected ones, and one
// summary line.
func (c *comparison) lines() []string {
	var out []string
	// A comparison with no live release is made only with a matching second
	// build (see compareWithCurrent).
	if c.liveID == "" {
		out = append(out, fmt.Sprintf("stage: no live release (there is no current): every path of %s is new, and explained by a matching second build", c.newID))
	} else {
		out = append(out, fmt.Sprintf("stage: changes of %s against the live release %s: %d expected, %d unexpected", c.newID, c.liveID, len(c.changes)-c.unexpected(), c.unexpected()))
	}
	for _, expected := range []bool{true, false} {
		for _, ch := range c.changes {
			if ch.expected != expected {
				continue
			}
			class := "unexpected"
			if expected {
				class = "expected"
			}
			out = append(out, fmt.Sprintf("  %-10s  %s", class, ch.describe()))
			for _, l := range ch.diff {
				out = append(out, "      "+l)
			}
		}
	}
	if n := c.unexpected(); c.explained && n == 0 {
		out = append(out, "stage: every change is explained by a matching second build")
	} else if n == 0 {
		out = append(out, "stage: no unexpected change")
	} else {
		out = append(out, fmt.Sprintf("stage: %d unexpected changes: read each one before signing", n))
	}
	return out
}

// describe is the line of one change, without its diff; its path is shown
// whole (qWhole), never cut.
func (ch change) describe() string {
	what := ch.kind + " " + qWhole(ch.path)
	if ch.folder {
		what = ch.kind + " folder " + qWhole(ch.path)
	}
	var notes []string
	if ch.mode != "" && ch.kind != changeMode {
		notes = append(notes, "and its mode, "+ch.mode)
	} else if ch.mode != "" {
		notes = append(notes, ch.mode)
	}
	if ch.why != "" {
		notes = append(notes, ch.why)
	}
	if len(notes) == 0 {
		return what
	}
	return what + ": " + strings.Join(notes, "; ")
}

// showComparison prints the lines of c, each written and flushed (see
// emit): a line that cannot be written is an incomplete comparison.
func (s *Switcher) showComparison(c *comparison) error {
	for _, l := range c.lines() {
		if err := s.emit("%s", l); err != nil {
			return compareFailed(failf(CodeIOError, "a line of the comparison could not be written: %s", q(err.Error())))
		}
	}
	return nil
}

// compareFailed is the error of a comparison that could not be made whole.
// An error that already is one (see notShownWhole) is returned as it is.
func compareFailed(err error) error {
	if code, _ := codeOf(err); code == CodeCompareFailed {
		return err
	}
	return failf(CodeCompareFailed, "the comparison with the live release is incomplete, so nothing may be signed: %s", describe(err))
}

// notShownWhole is the error of a diff of the file p that would pass one of
// the comparison's bounds, which bound names: the comparison cannot be
// shown whole, so it fails.
func notShownWhole(p, bound string) error {
	return failf(CodeCompareFailed, "the comparison with the live release cannot be shown whole, so nothing may be signed: the diff of %s %s", qWhole(p), bound)
}

// firstReleaseNeedsBuilder is the failure of a stage of the release id on a
// host with no live release and no matching second build.
func firstReleaseNeedsBuilder(id string) error {
	return failf(CodeFirstReleaseNeedsBuilder, "there is no live release (no current) to compare %s with, so no change of it can be shown: a first release is only checked by a matching second build; give --second-builder-digest HEX, the SHA-256 a second builder printed for the release archive", q(id))
}

// compareWithCurrent compares the stage staged (as Stage holds it after its
// checks: its verified sums and its root, the copy) with the release current
// points at, which it opens to read only, as the switch opens a stored
// release (openRelease below releases/, every entry trusted by entryTrusted,
// every file hashed against its own SHA256SUMS), and closes again. No
// current is a first release: every path of the stage is new, and there is
// nothing to show a diff against, so it is compared only with a matching
// second build (secondBuilder), which makes every path expected; without one
// it fails with CodeFirstReleaseNeedsBuilder. A current link that cannot be
// read, or whose release cannot be opened or verified, is an error, never a
// first release.
//
// secondBuilder says that the SHA-256 of the stage's archive is the one the
// second builder gave (Stage compares them); then every change is expected
// (see compareReleases).
//
// releases/ must be open (openReleases). The work counts against the
// switch's budget, s.budget, or a new one of the configured limits.
func (s *Switcher) compareWithCurrent(staged *release, secondBuilder bool) (*comparison, error) {
	if s.baseRoot == nil || s.relRoot == nil {
		return nil, compareFailed(failf(CodeStateInvalid, "%s is not open", BaseDir))
	}
	b := s.budget
	if b == nil {
		b = &budget{lim: s.cfg.Limits, deadline: s.cfg.Now().Add(s.cfg.Limits.Time), now: s.cfg.Now}
	}
	target, exists, err := readLink(s.baseRoot, "current")
	if err != nil {
		return nil, compareFailed(err)
	}
	if !exists {
		if !secondBuilder {
			return nil, firstReleaseNeedsBuilder(staged.id.Name)
		}
		return compareReleases(staged, nil, secondBuilder, b)
	}
	id, err := s.targetID(target)
	if err != nil {
		return nil, compareFailed(fmt.Errorf("current: %w", err))
	}
	live, err := openRelease(id, s.relRoot, id.Name, filepath.Join(s.base(), "releases", id.Name), s.entryTrusted, b)
	if err != nil {
		return nil, compareFailed(fmt.Errorf("the live release %s: %w", id.Name, err))
	}
	defer live.Close()
	return compareReleases(staged, live, secondBuilder, b)
}

// compareReleases returns every path that differs between the live release
// live (nil: there is none, which only a matching second build may compare)
// and the stage staged, each classed:
//
//   - Expected: MANIFEST when only its id, counter and commit lines differ
//     (the old ones naming the live release, the new ones the stage: a
//     commit line that starts with the short commit of the release id); a
//     file of
//     etc/systemd/ that is byte-equal to the live one once every live
//     release id in it is replaced by the stage's id; and, when
//     secondBuilder says that the archive's SHA-256 is the second
//     builder's, every change: the archive is then byte for byte what
//     the tagged source builds, so its programs, scripts, units and
//     MANIFEST are explained by the source. An expected change needs no
//     diff and is shown none, so no bound of a diff can fail such a
//     comparison.
//   - Unexpected, without a matching second build: every other file or
//     folder that is added, removed or
//     changed, a change of the execute bits alone (the only mode the import
//     keeps), and any other change of MANIFEST. A file of bin/ is never
//     shown, only said to be changed. Every other unexpected file
//     (MANIFEST, etc/, share/ or any other path) gets a unified diff
//     against the live copy, whole, or the comparison fails (see
//     attachDiff): an added or changed file that is not text (printable
//     ASCII, tab and newline only) in either copy fails it; a removed one
//     is said to hold bytes that are not shown.
//
// SHA256SUMS and SHA256SUMS.sig are the release's metadata, not compared.
// The sums of each release are its verified ones; each tree is walked again
// and must hold exactly the files its sums list, and every file read is
// hashed and must match its sum, so what is classed and shown is what is
// signed. Every read, bound (b) or write failure is an error (see
// compareFailed), never a partial list.
func compareReleases(staged, live *release, secondBuilder bool, b *budget) (*comparison, error) {
	c := &comparer{staged: staged, live: live, secondBuilder: secondBuilder, b: b, read: tally{b: b}}
	cmp, err := c.run()
	if err != nil {
		return nil, compareFailed(err)
	}
	return cmp, nil
}

// comparer holds one comparison as it is made.
type comparer struct {
	staged, live  *release
	secondBuilder bool
	b             *budget
	read          tally // the bytes the comparison read
	shown         int   // the diff lines given so far
}

// node is a file or folder of a release, as a comparison sees it.
type node struct {
	folder bool
	exec   bool
}

func (c *comparer) run() (*comparison, error) {
	cmp := &comparison{newID: c.staged.id.Name, explained: c.secondBuilder}
	newSums, newTree, err := c.scan(c.staged)
	if err != nil {
		return nil, fmt.Errorf("the stage: %w", err)
	}
	if c.live == nil {
		if !c.secondBuilder {
			return nil, firstReleaseNeedsBuilder(c.staged.id.Name)
		}
		for _, p := range sortedKeys(newTree) {
			ch := change{path: p, kind: changeAdded, folder: newTree[p].folder, why: "no live release to compare with"}
			c.explain(&ch)
			cmp.changes = append(cmp.changes, ch)
		}
		return cmp, nil
	}
	cmp.liveID = c.live.id.Name
	liveSums, liveTree, err := c.scan(c.live)
	if err != nil {
		return nil, fmt.Errorf("the live release %s: %w", c.live.id.Name, err)
	}
	all := map[string]bool{}
	for p := range newTree {
		all[p] = true
	}
	for p := range liveTree {
		all[p] = true
	}
	for _, p := range sortedKeys(all) {
		if err := c.b.check(); err != nil {
			return nil, err
		}
		ln, inLive := liveTree[p]
		nn, inNew := newTree[p]
		var ch change
		var differs bool
		switch {
		case inLive && inNew && ln.folder != nn.folder:
			// A folder in one and a file in the other: the one is
			// removed, the other added.
			gone := change{path: p, kind: changeRemoved, folder: ln.folder}
			c.explain(&gone)
			if !gone.folder && !gone.expected {
				if err := c.attachDiff(&gone, liveSums[p], ""); err != nil {
					return nil, err
				}
			}
			cmp.changes = append(cmp.changes, gone)
			ch, differs = change{path: p, kind: changeAdded, folder: nn.folder}, true
			if !nn.folder && nn.exec {
				ch.why = "executable"
			}
		case inLive && inNew && ln.folder:
			// The import seals every folder 0555: a folder in both is no
			// change.
		case inLive && inNew:
			ch, differs, err = c.both(p, ln, nn, liveSums[p], newSums[p])
		case inLive:
			ch, differs, err = change{path: p, kind: changeRemoved, folder: ln.folder}, true, nil
		default:
			ch, differs, err = change{path: p, kind: changeAdded, folder: nn.folder}, true, nil
			if nn.exec {
				ch.why = "executable"
			}
		}
		if err != nil {
			return nil, err
		}
		if !differs {
			continue
		}
		c.explain(&ch)
		if !ch.expected && !ch.folder && ch.kind != changeMode {
			if err := c.attachDiff(&ch, liveSums[p], newSums[p]); err != nil {
				return nil, err
			}
		}
		cmp.changes = append(cmp.changes, ch)
	}
	return cmp, nil
}

// both classes the file p that both releases hold: whether it differs, and
// how.
func (c *comparer) both(p string, ln, nn node, liveSum, newSum string) (change, bool, error) {
	ch := change{path: p, kind: changeChanged}
	if ln.exec != nn.exec {
		ch.mode = execWord(ln.exec) + " -> " + execWord(nn.exec)
	}
	if liveSum == newSum {
		if ch.mode == "" {
			return change{}, false, nil
		}
		ch.kind = changeMode
		return ch, true, nil
	}
	var expected bool
	var why string
	var err error
	switch {
	case p == ManifestFile:
		expected, why, err = c.manifestExpected(liveSum, newSum)
	case strings.HasPrefix(p, "etc/systemd/"):
		expected, why, err = c.unitExpected(p, liveSum, newSum)
	case strings.HasPrefix(p, "bin/"):
		if c.secondBuilder {
			expected, why = true, explainedWhy
		} else {
			why = "a program: not shown"
		}
	}
	if err != nil {
		return change{}, false, err
	}
	// A change of mode is never expected.
	ch.expected = expected && ch.mode == ""
	if expected && !ch.expected {
		why = ""
	}
	ch.why = why
	return ch, true, nil
}

// explain makes the change ch expected when the stage's archive has the
// second builder's SHA-256 (secondBuilder), saying why; it changes nothing
// otherwise, or of a change that is expected already.
func (c *comparer) explain(ch *change) {
	if !c.secondBuilder || ch.expected {
		return
	}
	ch.expected = true
	if ch.why == "" {
		ch.why = explainedWhy
	} else {
		ch.why += "; " + explainedWhy
	}
}

func execWord(exec bool) string {
	if exec {
		return "executable"
	}
	return "not executable"
}

// manifestExpected reports whether the two MANIFESTs differ only in their
// id, counter and commit lines, the live one naming the live release and the
// new one the stage, line for line: a commit line names a release when its
// value starts with the short commit of the release's id. Any other line that
// differs makes the change unexpected.
func (c *comparer) manifestExpected(liveSum, newSum string) (bool, string, error) {
	old, oldBig, err := c.readFile(c.live, ManifestFile, liveSum, maxSmallFile)
	if err != nil {
		return false, "", err
	}
	cur, newBig, err := c.readFile(c.staged, ManifestFile, newSum, maxSmallFile)
	if err != nil {
		return false, "", err
	}
	if oldBig || newBig {
		return false, "", nil
	}
	oldLines := strings.Split(string(old), "\n")
	newLines := strings.Split(string(cur), "\n")
	if len(oldLines) != len(newLines) {
		return false, "", nil
	}
	for i := range oldLines {
		if oldLines[i] == newLines[i] {
			continue
		}
		oldKey, oldValue := manifestLine(oldLines[i])
		key, newValue := manifestLine(newLines[i])
		if oldKey != key {
			return false, "", nil
		}
		switch key {
		case "id":
			if oldValue != c.live.id.Name || newValue != c.staged.id.Name {
				return false, "", nil
			}
		case "counter":
			o, err1 := strconv.ParseUint(oldValue, 10, 64)
			n, err2 := strconv.ParseUint(newValue, 10, 64)
			if err1 != nil || err2 != nil || o != c.live.id.Counter || n != c.staged.id.Counter {
				return false, "", nil
			}
		case "commit":
			if !strings.HasPrefix(oldValue, c.live.id.Commit) || !strings.HasPrefix(newValue, c.staged.id.Commit) {
				return false, "", nil
			}
		default:
			return false, "", nil
		}
	}
	return true, "only its id, counter and commit lines differ", nil
}

// manifestLine is the key and the value of a MANIFEST line, as
// ParseManifest reads them; the key is "" for a line that is not key: value.
func manifestLine(line string) (string, string) {
	key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(key), strings.TrimSpace(value)
}

// unitExpected reports whether the file p of etc/systemd/ of the stage is the
// live one with every live release id in it replaced by the stage's id.
func (c *comparer) unitExpected(p, liveSum, newSum string) (bool, string, error) {
	old, oldBig, err := c.readFile(c.live, p, liveSum, maxSmallFile)
	if err != nil {
		return false, "", err
	}
	cur, newBig, err := c.readFile(c.staged, p, newSum, maxSmallFile)
	if err != nil {
		return false, "", err
	}
	if oldBig || newBig {
		return false, fmt.Sprintf("larger than %d bytes: not compared", maxSmallFile), nil
	}
	if bytes.Equal(bytes.ReplaceAll(old, []byte(c.live.id.Name), []byte(c.staged.id.Name)), cur) {
		return true, "only the release id differs", nil
	}
	return false, "", nil
}

// attachDiff gives the unexpected change ch of a file its diff against the
// live copy: every file but a program of bin/, which is only said to be
// changed (MANIFEST, etc/, share/ and any other path alike). The diff is
// shown whole or not at all: a copy larger than maxShownFile, an added or
// changed file whose old or new copy holds a byte other than printable
// ASCII, tab and newline (so it cannot be shown as text), a diff over
// maxDiffCells, a line of it longer than maxLine once escaped, a diff over
// maxDiffLines or maxDiffBytes, or one that would take the comparison past
// maxShownDiffLines fails the comparison (notShownWhole). Only a removed
// file with such a byte is listed without a diff, said to hold bytes that
// are not shown: what it held leaves the host, and nothing of it is run.
func (c *comparer) attachDiff(ch *change, liveSum, newSum string) error {
	p := ch.path
	if strings.HasPrefix(p, "bin/") {
		return nil
	}
	var old, cur []byte
	var big bool
	if ch.kind != changeAdded {
		data, tooBig, err := c.readFile(c.live, p, liveSum, maxShownFile)
		if err != nil {
			return err
		}
		old, big = data, tooBig
	}
	if ch.kind != changeRemoved && !big {
		data, tooBig, err := c.readFile(c.staged, p, newSum, maxShownFile)
		if err != nil {
			return err
		}
		cur, big = data, tooBig
	}
	note := func(s string) {
		if ch.why == "" {
			ch.why = s
		} else {
			ch.why += "; " + s
		}
	}
	switch {
	case big:
		return notShownWhole(p, fmt.Sprintf("is not made: a copy is larger than %d bytes, the most a comparison shows of a file", maxShownFile))
	case ch.kind == changeRemoved && !textOnly(old):
		note("holds bytes that are not shown")
		return nil
	case !textOnly(old):
		return notShownWhole(p, "cannot be made: the file cannot be shown as text, "+notText("live", old))
	case !textOnly(cur):
		return notShownWhole(p, "cannot be made: the file cannot be shown as text, "+notText("new", cur))
	}
	diff, long, ok := unifiedDiff(p, splitLines(old), splitLines(cur))
	if !ok {
		return notShownWhole(p, fmt.Sprintf("is not made: the lines that differ need more than %d cells to compare", maxDiffCells))
	}
	if long > 0 {
		return notShownWhole(p, fmt.Sprintf("holds %d lines longer than the %d bytes a diff line shows", long, maxLine))
	}
	size := 0
	for _, l := range diff {
		size += len(l)
	}
	switch {
	case len(diff) > maxDiffLines:
		return notShownWhole(p, fmt.Sprintf("is %d lines, more than the %d of one file's diff", len(diff), maxDiffLines))
	case size > maxDiffBytes:
		return notShownWhole(p, fmt.Sprintf("is %d bytes, more than the %d of one file's diff", size, maxDiffBytes))
	case c.shown+len(diff) > maxShownDiffLines:
		return notShownWhole(p, fmt.Sprintf("is %d lines, past the %d diff lines of one comparison (%d shown before it)", len(diff), maxShownDiffLines, c.shown))
	}
	ch.diff = diff
	c.shown += len(diff)
	return nil
}

// notText says where data, the copy which (live or new), first holds a
// byte other than printable ASCII, tab and newline, and that only a
// program of bin/ may change without a diff.
func notText(which string, data []byte) string {
	line := 1
	for _, b := range data {
		switch {
		case b == '\n':
			line++
		case (b < ' ' || b > '~') && b != '\t':
			return fmt.Sprintf("its %s copy holds the byte 0x%02x on line %d (only printable ASCII, tab and newline are shown, and only a program of bin/ may change without a diff)", which, b, line)
		}
	}
	return "its " + which + " copy holds only text"
}

// textOnly reports whether data holds only printable ASCII, tabs and
// newlines.
func textOnly(data []byte) bool {
	for _, b := range data {
		if (b < ' ' || b > '~') && b != '\t' && b != '\n' {
			return false
		}
	}
	return true
}

// scan walks the release r again: every entry must be a folder or a regular
// file with one link, counted against the budget, and the files must be
// exactly those its verified sums list (SHA256SUMS and SHA256SUMS.sig
// aside). It returns the sums and every entry but the folder itself.
func (c *comparer) scan(r *release) (map[string]string, map[string]node, error) {
	sums, err := ParseSums(r.sums)
	if err != nil {
		return nil, nil, err
	}
	tree := map[string]node{}
	t := tally{b: c.b}
	err = walkTree(r.root, func(rel string, info fs.FileInfo) error {
		if err := entryKind(rel, info); err != nil {
			return err
		}
		if err := t.entry(rel, 0); err != nil {
			return err
		}
		if rel == SumsFile || rel == SignatureFile {
			return nil
		}
		if info.IsDir() {
			tree[rel] = node{folder: true}
			return nil
		}
		if _, ok := sums[rel]; !ok {
			return failf(CodeFileChanged, "%s is not listed in the sums that were verified", qWhole(rel))
		}
		tree[rel] = node{exec: info.Mode()&0o111 != 0}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	for p := range sums {
		if n, ok := tree[p]; !ok || n.folder {
			return nil, nil, failf(CodeFileChanged, "%s is listed in the sums that were verified but is no longer a file", qWhole(p))
		}
	}
	return sums, tree, nil
}

// readFile reads the file p of r, which its sums list with sum, whole: a
// file larger than max is not read (big). The bytes count against the
// budget, and what was read must hash to sum: a file that changed since it
// was verified is an error.
func (c *comparer) readFile(r *release, p, sum string, max int64) (data []byte, big bool, err error) {
	f, info, err := openFileIn(r.root, p)
	if err != nil {
		return nil, false, failf(CodeReadFailed, "%s could not be opened: %s", qWhole(p), q(err.Error()))
	}
	defer f.Close()
	if info.Size() > max {
		return nil, true, nil
	}
	if err := c.read.charge(info.Size()); err != nil {
		return nil, false, err
	}
	data, err = io.ReadAll(budgetReader{io.LimitReader(f, info.Size()+1), c.b})
	if err != nil {
		if code, _ := codeOf(err); code == CodeTimeBudget {
			return nil, false, err
		}
		return nil, false, failf(CodeReadFailed, "%s: %s", qWhole(p), q(err.Error()))
	}
	after, err := f.Stat()
	if err != nil || int64(len(data)) != info.Size() || !sameContent(info, after) {
		return nil, false, failf(CodeFileChanged, "%s changed while it was read", qWhole(p))
	}
	h := sha256.Sum256(data)
	if hex.EncodeToString(h[:]) != sum {
		return nil, false, failf(CodeFileChanged, "%s is not the file its sums list", qWhole(p))
	}
	return data, false, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// splitLines splits data into lines, each with its newline; the last one
// has none when data does not end with one.
func splitLines(data []byte) []string {
	var lines []string
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			lines = append(lines, string(data))
			break
		}
		lines = append(lines, string(data[:i+1]))
		data = data[i+1:]
	}
	return lines
}

// diffOp is one line of a diff: ' ' kept, '-' only in the old file, '+'
// only in the new one.
type diffOp struct {
	op   byte
	line string
}

// diffOps is a shortest edit of a into b (the longest common subsequence of
// the lines between their common head and tail); false when the lines that
// differ are too many for maxDiffCells.
func diffOps(a, b []string) ([]diffOp, bool) {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	ma, mb := a[head:len(a)-tail], b[head:len(b)-tail]
	n, m := len(ma), len(mb)
	if n > 0 && m > 0 && (n+1)*(m+1) > maxDiffCells {
		return nil, false
	}
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, l := range a[:head] {
		ops = append(ops, diffOp{' ', l})
	}
	// lcs[i*(m+1)+j] is the length of the longest common subsequence of
	// ma[i:] and mb[j:].
	lcs := make([]int32, (n+1)*(m+1))
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if ma[i] == mb[j] {
				lcs[i*(m+1)+j] = lcs[(i+1)*(m+1)+j+1] + 1
			} else {
				lcs[i*(m+1)+j] = max(lcs[(i+1)*(m+1)+j], lcs[i*(m+1)+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && ma[i] == mb[j]:
			ops = append(ops, diffOp{' ', ma[i]})
			i++
			j++
		case i < n && (j == m || lcs[(i+1)*(m+1)+j] >= lcs[i*(m+1)+j+1]):
			ops = append(ops, diffOp{'-', ma[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', mb[j]})
			j++
		}
	}
	for _, l := range a[len(a)-tail:] {
		ops = append(ops, diffOp{' ', l})
	}
	return ops, true
}

// unifiedDiff is the unified diff of a and b, the lines of the live and the
// new copy of path, with diffContext lines around each change: headers
// naming live/PATH and new/PATH, the path whole (qWhole), hunks, and each
// line escaped by EscapeLine (a tab, a backslash and any byte that is not
// printable ASCII is written as \xNN), and the number of those lines that
// EscapeLine cut at maxLine.
// false when the files are too large to compare (see diffOps).
func unifiedDiff(path string, a, b []string) ([]string, int, bool) {
	ops, ok := diffOps(a, b)
	if !ok {
		return nil, 0, false
	}
	cut := 0
	out := []string{"--- live/" + qWhole(path), "+++ new/" + qWhole(path)}
	// aLine and bLine are the lines of a and b before ops[k].
	aLine := make([]int, len(ops)+1)
	bLine := make([]int, len(ops)+1)
	for k, o := range ops {
		aLine[k+1], bLine[k+1] = aLine[k], bLine[k]
		if o.op != '+' {
			aLine[k+1]++
		}
		if o.op != '-' {
			bLine[k+1]++
		}
	}
	for k := 0; k < len(ops); {
		if ops[k].op == ' ' {
			k++
			continue
		}
		// A hunk: from diffContext lines before this change to
		// diffContext lines after the last change that is no more than
		// twice that apart from the one before it.
		start := max(0, k-diffContext)
		end := k
		for e := k; e < len(ops); e++ {
			if ops[e].op != ' ' {
				end = e
			} else if e-end > 2*diffContext {
				break
			}
		}
		end = min(len(ops), end+1+diffContext)
		aLen, bLen := aLine[end]-aLine[start], bLine[end]-bLine[start]
		aStart, bStart := aLine[start], bLine[start]
		if aLen > 0 {
			aStart++
		}
		if bLen > 0 {
			bStart++
		}
		out = append(out, fmt.Sprintf("@@ -%d,%d +%d,%d @@", aStart, aLen, bStart, bLen))
		for _, o := range ops[start:end] {
			text, nl := strings.CutSuffix(o.line, "\n")
			line, long := escapeLine(string(o.op) + text)
			if long {
				cut++
			}
			out = append(out, line)
			if !nl {
				out = append(out, `\ No newline at end of file`)
			}
		}
		k = end
	}
	return out, cut, true
}
