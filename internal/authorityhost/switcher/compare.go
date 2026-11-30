package switcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
	// why says why an expected change is expected, or adds a note to an
	// unexpected one ("executable", a unit too large to compare).
	why string
	// mode is "not executable -> executable" (or the other way) when the
	// execute bits of a file both releases hold differ.
	mode string
}

// comparison is the complete list of the changes of a stage against the
// live release, in path order. No content of a file is ever shown: a change
// is expected by the fixed rules or by a matching second build, or the
// stage fails (see verdict).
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

// counts is the comparison in one line, for the summary of a stage that
// passed (every change expected).
func (c *comparison) counts() string {
	n := len(c.changes)
	if c.explained {
		return fmt.Sprintf("every change is explained by a matching second build (%d changes)", n)
	}
	return fmt.Sprintf("every change is explained by the fixed rules (%d changes against the live release %s)", n, c.liveID)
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

// firstUnexpected is the first unexpected change in path order, or nil.
func (c *comparison) firstUnexpected() *change {
	for i := range c.changes {
		if !c.changes[i].expected {
			return &c.changes[i]
		}
	}
	return nil
}

// lines is the comparison as the owner reads it, every path quoted whole by
// qWhole, never cut: a head line, one line for each change with its class
// (expected ones first), and a last line that says either that every change
// is explained (by the fixed rules or a matching second build) or which
// change needs a matching second build.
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
		}
	}
	switch n := c.unexpected(); {
	case n == 0 && c.explained:
		out = append(out, "stage: every change is explained by a matching second build")
	case n == 0:
		out = append(out, "stage: every change is explained by the fixed rules")
	case n == 1:
		out = append(out, fmt.Sprintf("stage: %s is not explained by the fixed rules: it needs a matching second build", c.firstUnexpected().what()))
	default:
		out = append(out, fmt.Sprintf("stage: %d changes are not explained by the fixed rules, the first %s: they need a matching second build", n, c.firstUnexpected().what()))
	}
	return out
}

// what is the kind and the path of a change, the path whole (qWhole).
func (ch change) what() string {
	if ch.folder {
		return ch.kind + " folder " + qWhole(ch.path)
	}
	return ch.kind + " " + qWhole(ch.path)
}

// describe is the line of one change; its path is shown whole (qWhole),
// never cut.
func (ch change) describe() string {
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
		return ch.what()
	}
	return ch.what() + ": " + strings.Join(notes, "; ")
}

// verdict is nil when every change of c is expected, and otherwise the
// compare-failed that names the first unexpected change: only a matching
// second build explains it, so nothing may be signed without one.
func (c *comparison) verdict() error {
	n := c.unexpected()
	if n == 0 {
		return nil
	}
	more := ""
	if n > 1 {
		more = fmt.Sprintf(" (%d unexpected changes in all, each listed above)", n)
	}
	return failf(CodeCompareFailed, "%s is not one of the fixed changes (the id, counter and commit lines of MANIFEST, a plain service unit etc/systemd/system/NAME.service that differs only by the release id), so nothing may be signed without a matching second build%s: stage the release archive with --second-builder-digest HEX, the SHA-256 an independent rebuild of the tag printed for it", c.firstUnexpected().what(), more)
}

// showComparison prints the lines of c, each written and flushed (see
// emit): a line that cannot be written is an incomplete comparison. It then
// returns c's verdict: an unexpected change fails the stage.
func (s *Switcher) showComparison(c *comparison) error {
	for _, l := range c.lines() {
		if err := s.emit("%s", l); err != nil {
			return compareFailed(failf(CodeIOError, "a line of the comparison could not be written: %s", q(err.Error())))
		}
	}
	return c.verdict()
}

// sumsNotCanonical is the failure of a stage, with no matching second
// build, whose SHA256SUMS is not byte for byte the canonical form of its
// own lines (CanonicalSums): the bytes the owner signs would differ from
// what the release builder writes, which no fixed rule explains.
func sumsNotCanonical() error {
	return failf(CodeCompareFailed, "%s is not byte for byte the form the release builder writes (one line \"<sha256>  <path>\" per file, sorted by path, and nothing else), and no fixed rule explains its bytes, so nothing may be signed without a matching second build: stage the release archive with --second-builder-digest HEX, the SHA-256 an independent rebuild of the tag printed for it", SumsFile)
}

// compareFailed is the error of a comparison that could not be made whole.
// An error that already is one is returned as it is.
func compareFailed(err error) error {
	if code, _ := codeOf(err); code == CodeCompareFailed {
		return err
	}
	return failf(CodeCompareFailed, "the comparison with the live release is incomplete, so nothing may be signed: %s", describe(err))
}

// firstReleaseNeedsBuilder is the failure of a stage of the release id on a
// host with no live release and no matching second build.
func firstReleaseNeedsBuilder(id string) error {
	return failf(CodeFirstReleaseNeedsBuilder, "there is no live release (no current) to compare %s with, so no change of it is explained by the fixed rules: a first release is only checked by a matching second build; give --second-builder-digest HEX, the SHA-256 a second builder printed for the release archive", q(id))
}

// compareWithCurrent compares the stage staged (as Stage holds it after its
// checks: its verified sums and its root, the copy) with the release current
// points at, which it opens to read only, as the switch opens a stored
// release (openRelease below releases/, every entry trusted by entryTrusted,
// every file hashed against its own SHA256SUMS), and closes again. No
// current is a first release: every path of the stage is new, and no fixed
// rule explains any of it, so it is compared only with a matching second
// build (secondBuilder), which makes every path expected; without one it
// fails with CodeFirstReleaseNeedsBuilder. A current link that cannot be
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
//   - Expected by the fixed rules: MANIFEST when only its id, counter and
//     commit lines differ (the old ones naming the live release, the new
//     ones the stage: a commit line that starts with the short commit of
//     the release id); and a plain service unit
//     etc/systemd/system/NAME.service (see unitRulePath) that is byte-equal
//     to the live one once every live release id in it is replaced by the
//     stage's id. Any other file of etc/systemd/ (a drop-in, a template or
//     an instance, a unit of another type, the manager's configuration) has
//     no fixed rule.
//   - Expected by a matching second build: when secondBuilder says that the
//     archive's SHA-256 is the second builder's, every change: the archive
//     is then byte for byte what the tagged source builds, so its programs,
//     scripts, units and MANIFEST are explained by the source.
//   - Unexpected otherwise: every other file or folder that is added,
//     removed or changed, in any folder (bin/, etc/, share/ or any other), a
//     change of the execute bits alone (the only mode the import keeps), and
//     any other change of MANIFEST or of a unit. No content of a file is
//     shown; an unexpected change fails the stage (see verdict).
//
// SHA256SUMS and SHA256SUMS.sig are the release's metadata, not compared
// with the live ones; but without a matching second build the stage's
// SHA256SUMS must be byte for byte the canonical form of its own lines
// (CanonicalSums, the form the release builder writes), or the comparison
// fails with compare-failed naming it: a blank line, a line out of order or
// a trailing space would change the bytes the owner signs beyond what the
// sums they list say.
// The sums of each release are its verified ones; each tree is walked again
// and must hold exactly the files its sums list, and every file read (the
// MANIFESTs and units the fixed rules compare, each bounded by
// maxSmallFile) is hashed and must match its sum, so what is classed is what
// is signed. Every read, bound (b) or write failure is an error (see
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
	if !c.secondBuilder && !bytes.Equal(c.staged.sums, CanonicalSums(newSums)) {
		return nil, sumsNotCanonical()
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
	case unitRulePath(p):
		expected, why, err = c.unitExpected(p, liveSum, newSum)
	}
	if err != nil {
		return change{}, false, err
	}
	// A change of mode is never expected by the fixed rules.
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

// unitDir is the folder of the only files the unit rule (unitExpected)
// classes: plain service units, etc/systemd/system/NAME.service.
const unitDir = "etc/systemd/system/"

// maxUnitName bounds a unit's whole name, NAME.service, in bytes: systemd's
// own limit on a unit name.
const maxUnitName = 255

// plainUnitName is the NAME of a plain unit name NAME.service: letters,
// digits and :_.- only, and not starting with . or -. It has no @, so it is
// never a template (NAME@.service) or an instance (NAME@INSTANCE.service),
// and no + or any other byte systemd refuses in a unit name.
var plainUnitName = regexp.MustCompile(`^[A-Za-z0-9:_][A-Za-z0-9:_.-]*$`)

// unitRulePath reports whether p is a path the unit rule (unitExpected) may
// class: a plain service unit etc/systemd/system/NAME.service, NAME a valid
// plain systemd unit name (plainUnitName) and NAME.service at most
// maxUnitName bytes. Nothing else under etc/systemd/ is: no drop-in (a
// unit's NAME.service.d/, a prefix drop-in a-.service.d/, a type-wide
// service.d/), no template or instance, no unit of another type (socket,
// timer, target, slice and the rest), no unit outside system/ and none of
// the manager's own configuration (etc/systemd/system.conf.d/, say): each
// is a change like any other, which only a matching second build explains.
func unitRulePath(p string) bool {
	name, ok := strings.CutPrefix(p, unitDir)
	if !ok || len(name) > maxUnitName {
		return false
	}
	stem, ok := strings.CutSuffix(name, ".service")
	return ok && plainUnitName.MatchString(stem)
}

// unitExpected reports whether the plain service unit p (see unitRulePath)
// of the stage is the live one with every live release id in it replaced by
// the stage's id.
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
