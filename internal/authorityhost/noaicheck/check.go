package noaicheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// The kinds of a hit.
const (
	KindBinary     = "binary"     // a file named like an agent tool
	KindTool       = "tool"       // an installer or runtime the host never needs
	KindCredential = "credential" // an agent tool's credential or config path
	KindEnv        = "env"        // a provider-key variable set in a file
	KindProcess    = "process"    // a running process named like an agent tool
	KindUnit       = "unit"       // an enabled unit not in units.allow
	KindPort       = "port"       // a listening TCP port not in ports.allow
	KindPackage    = "package"    // a package forbidden or not in packages.allow
	KindNFT        = "nft"        // the firewall rules differ from the release's
	KindUnreadable = "unreadable" // a place the check must look into but cannot
	KindPolicy     = "policy"     // a release policy list is empty or missing (--require-policy)
	KindIncomplete = "incomplete" // a check could not cover all it must: the run proves nothing there
	KindUnitLink   = "unit-link"  // a unit link that loops or climbs above the root
)

// Incomplete hit names and details: a walk cut short by its depth limit
// ("HIT incomplete <folder> depth"), an entry whose type cannot be found
// ("HIT incomplete <path> type"), and the run's budget spent
// ("HIT incomplete budget <limit>", the limit one of entries, bytes, time,
// memory or nesting).
const (
	DetailDepth = "depth"
	DetailType  = "type"
	PathBudget  = "budget"
)

// kindIsFinding is the one table of what every kind of a hit says: true for
// something the check found (the direct AI tests, binary, tool, credential,
// env, process and the forbidden packages, and the findings of the host's
// allowlists and firewall, unit, port, nft, proxy), false for a kind that
// says the check could not cover a place (policy, incomplete, unreadable,
// unit-link), which makes the run incomplete. Both are findings, unless the
// owner waived the incomplete one (see Hit.Class and Checker.Report); the
// table says which of the two a hit is, for Report.Complete. A kind in no
// entry (a later one) is a finding all the same, never a quiet pass, and
// the run is incomplete.
var kindIsFinding = map[string]bool{
	KindBinary: true, KindTool: true, KindCredential: true, KindEnv: true,
	KindProcess: true, KindUnit: true, KindPort: true, KindPackage: true,
	KindNFT: true, KindProxy: true,
	KindPolicy: false, KindIncomplete: false, KindUnreadable: false, KindUnitLink: false,
}

// DetailEmpty is the detail of a policy hit for an empty allowlist; a
// release without share/nft.digest has the detail "missing" (DetailMissing).
const DetailEmpty = "empty"

// Hit is one finding: a kind, the path or name it is about and, for some
// kinds, a detail (the variable's name, the matched tool, a reason). None of
// them is ever a file's content or a variable's value.
type Hit struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Detail string `json:"detail,omitempty"`
}

// Report is the result of a run: the hits, the notes, which are not hits,
// and whether the run was complete: every check ran over all it covers and
// every policy of the release was enforced. A run with a NOTE about a policy
// not enforced is not complete, and neither is one with any hit that is not
// a finding (kind "policy", "incomplete", "unreadable" or "unit-link").
type Report struct {
	Hits     []Hit    `json:"hits"`
	Notes    []string `json:"notes"`
	Complete bool     `json:"complete"`
	Phase    string   `json:"phase,omitempty"` // the phase RunPhase ran

	// classes says what each hit is, once the owner's waivers were read:
	// a finding, a notice (waived) or a note (see Class and ClassOf).
	classes map[Hit]Class
}

// NotePackagesNotEnforced is the note of an empty package allowlist. The
// allowlist stays empty by rule, so the note neither makes the run
// incomplete nor, with RequirePolicy, becomes a hit.
const NotePackagesNotEnforced = "packages not enforced"

// Checker runs the checks over one tree with one release's lists.
type Checker struct {
	// RequirePolicy turns each policy a release leaves unset into a hit of
	// kind "policy" instead of a note or a silent default: an empty
	// units.allow or ports.allow, and no share/nft.digest. An empty
	// packages.allow is not one: it stays empty by rule and is only the
	// note "packages not enforced". The switch always sets RequirePolicy;
	// a person checking by hand may not.
	RequirePolicy bool

	t       *tree
	rootAbs string // the root folder, absolute
	euid    int    // the effective user the check runs as
	lists   *Lists
	hits    []Hit
	seen    map[Hit]bool
	notes   []string
	partial bool              // a policy was not enforced
	homes   []string          // each home as configured (see homeFolders)
	uids    map[string]string // the user id of each home
	udirs   map[string]*udir  // the unit folders listed so far
	parsed  map[string]*envParse
	su      *startupScan    // the startup files, once read (see startup)
	funcs   map[string]bool // the shell functions that add their argument to PATH

	// TrustedUID is the user whose files are the host's own: 0, root. The
	// waiver file and the folders above it must be this user's (see
	// waivers). A test sets it to the user that owns its fixture.
	TrustedUID uint32

	waiver         *waiverSet // the waiver file, once read (see waivers)
	witnessRelease bool       // candidate carries the outbound-only witness
	forks          []*budget  // the budgets of the stages RunPhase gave their own (see stage)
	binScanned     bool       // the direct places of scanBinaries are done
	binWalked      bool       // so are its open-ended walks
	binHits        []string   // paths named like an agent tool
	toolHits       []string   // paths named like an installer or runtime
}

// Open opens the tree beneath rootDir for the checks; close it with Close.
func Open(rootDir string, lists *Lists) (*Checker, error) {
	if lists == nil {
		return nil, errors.New("no lists")
	}
	t, err := openTree(rootDir)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		t.close()
		return nil, err
	}
	return &Checker{t: t, rootAbs: filepath.Clean(abs), euid: os.Geteuid(), lists: lists, seen: map[Hit]bool{},
		udirs: map[string]*udir{}, parsed: map[string]*envParse{}}, nil
}

// LimitEntries sets how many folder entries the run may list and queue
// before its budget is spent, instead of the default (far above any host).
// A budget is the run's and each of its stages' (see stage), so the limit
// holds for each. Call it before the first check; a caller that must show
// the report of a run whose budget is spent (a test) does.
func (c *Checker) LimitEntries(n int64) {
	l := c.t.b.lim
	l.entries = n
	c.t.b = newBudget(l)
}

// Close releases the tree.
func (c *Checker) Close() error { return c.t.close() }

// Report returns the hits and notes gathered so far. When a budget of the
// run is spent its last hit is "incomplete budget <limit>", once for each
// limit spent (see stage).
func (c *Checker) Report() Report {
	r := Report{Hits: slices.Clone(c.hits), Notes: slices.Clone(c.notes), Complete: !c.partial}
	for _, b := range append(slices.Clone(c.forks), c.t.b) {
		if b.spent == "" {
			continue
		}
		if h := (Hit{Kind: KindIncomplete, Path: PathBudget, Detail: b.spent}); !slices.Contains(r.Hits, h) {
			r.Hits = append(r.Hits, h)
		}
	}
	// A waiver file that cannot be used is a finding of its own, and
	// nothing is waived by it.
	if p := c.waivers().problem; p != "" {
		if h := (Hit{Kind: KindIncomplete, Path: PathWaivers, Detail: p}); !slices.Contains(r.Hits, h) {
			r.Hits = append(r.Hits, h)
		}
	}
	r.classes = make(map[Hit]Class, len(r.Hits))
	for _, h := range r.Hits {
		if !kindIsFinding[h.Kind] {
			r.Complete = false
		}
		cls := h.Class()
		if cls == ClassFinding {
			ok, why := c.waived(h)
			if ok {
				cls = ClassNotice
			}
			if _, file, _ := h.Waivable(); why != "" {
				if n := NoteWaiverRefused + why + ": " + file; !slices.Contains(r.Notes, n) {
					r.Notes = append(r.Notes, n)
				}
			}
		}
		r.classes[h] = cls
	}
	return r
}

// stage runs f on a budget of its own: the limits of the run's budget, its
// deadline, and counters that start at zero. The direct tests of an AI
// agent (see RunPhase) each run so, so that the entries, bytes or memory a
// walk or an oversized folder spends cannot be taken from a test that runs
// after it. What a stage spends is reported like the run's own budget (see
// Report), as "incomplete budget <limit>".
func (c *Checker) stage(f func()) {
	base := c.t.b
	b := base.fork()
	c.forks = append(c.forks, b)
	c.t.b = b
	defer func() { c.t.b = base }()
	f()
}

// hit records a hit once. Each counts against the run's memory budget; once
// that is spent no more is kept, and the report ends with the budget hit.
func (c *Checker) hit(kind, rel, detail string) {
	c.emit(kind, rel, detail, false)
}

// emit is hit with fromRead: the hit is the one a logged read of the file
// gave, which is known by the error that came from that read (errTooLarge,
// which only readFileInfo returns), never by the hit's text: another error
// can have the same words (EFBIG is "file too large"). Only an unreadable
// hit made from a read can be the hit that a read gave.
func (c *Checker) emit(kind, rel, detail string, fromRead bool) {
	h := Hit{Kind: kind, Path: rel, Detail: detail}
	// A hit a waiver can pin is checked against the read log (see
	// readLog.attest): the read that gave it, or none.
	if reason, file, ok := h.Waivable(); ok {
		c.t.reads.attest(file, reason, h.Detail, kind == KindUnreadable, fromRead)
	}
	if c.seen[h] {
		return
	}
	if !c.t.b.hold(int64(len(kind)+len(rel)+len(detail)) + 96) {
		return
	}
	c.seen[h] = true
	c.hits = append(c.hits, h)
}

func (c *Checker) note(n string) {
	if !slices.Contains(c.notes, n) {
		c.notes = append(c.notes, n)
	}
}

// notEnforced records a policy of the release that is left unset: with
// RequirePolicy a hit of kind "policy" naming the list, without it the note
// n. Either way the run is not complete.
func (c *Checker) notEnforced(list, detail, n string) {
	c.partial = true
	if c.RequirePolicy {
		c.hit(KindPolicy, list, detail)
		return
	}
	if n != "" {
		c.note(n)
	}
}

// unreadable records a place the check could not look into. A place that is
// not there is not a hit, and neither is a read refused because the budget
// is spent (the report says that once). An entry whose type cannot be
// found is "incomplete <path> type".
func (c *Checker) unreadable(rel string, err error) {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errBudget) {
		return
	}
	if errors.Is(err, errUntyped) {
		c.hit(KindIncomplete, show(rel), DetailType)
		return
	}
	c.emit(KindUnreadable, show(rel), describe(err), errors.Is(err, errTooLarge))
}

// walk walks the tree from start (see tree.walk) and reports what keeps it
// from covering the folder: a folder it cannot read is a hit of kind
// "unreadable" (a start that is not there is nothing), and a walk that
// stopped at maxDepth above a folder visit wanted entered is the hit
// "incomplete <start> depth". It returns the resolved start, and the
// start's error.
func (c *Checker) walk(start string, maxDepth int, visit func(e *wentry) bool) (string, error) {
	p, deep, err := c.t.walk(start, maxDepth, visit, c.unreadable)
	if err != nil {
		if p == "" {
			p = start
		}
		c.unreadable(p, err)
		return p, err
	}
	if deep {
		c.hit(KindIncomplete, show(p), DetailDepth)
	}
	return p, nil
}

// RunAll runs every check of the full phase in order: the binaries, the
// tools, the credentials, the environment files, the processes, the enabled
// units, the listening ports, the packages and the firewall digest (against
// listing, nil when the caller passed none). See RunPhase.
func (c *Checker) RunAll(listing []byte) Report {
	r, _ := c.RunPhase(PhaseFull, "", listing)
	return r
}

// WriteText writes the report as lines, each hit marked by its class: "HIT
// kind path [detail]" for a finding, "NOTICE kind path [detail]" for an
// incomplete result the owner waived, "NOTE kind path [detail]" for a note
// (an unlisted package); then one "NOTE text" per note that is not a hit,
// "RUN complete" or "RUN incomplete", and a final line: "ok" with no hit,
// "FAILED n hit(s)" with n findings, otherwise "ok with" the notices and
// notes counted. A field that holds anything but printable ASCII (a space, a
// control byte, any other Unicode), a quote or a backslash is written quoted
// with Go's ASCII escapes, so that a planted name cannot forge a line or
// the terminal.
func (r Report) WriteText(w io.Writer) error {
	var b strings.Builder
	var findings, notices, notes int
	for _, h := range r.Hits {
		switch r.ClassOf(h) {
		case ClassNotice:
			b.WriteString("NOTICE ")
			notices++
		case ClassNote:
			b.WriteString("NOTE ")
			notes++
		default:
			b.WriteString("HIT ")
			findings++
		}
		b.WriteString(field(h.Kind) + " " + field(h.Path))
		if h.Detail != "" {
			b.WriteString(" " + field(h.Detail))
		}
		b.WriteByte('\n')
	}
	for _, n := range r.Notes {
		b.WriteString("NOTE " + n + "\n")
	}
	if r.Complete {
		b.WriteString("RUN complete\n")
	} else {
		b.WriteString("RUN incomplete\n")
	}
	switch {
	case len(r.Hits) == 0:
		b.WriteString("ok\n")
	case findings > 0:
		fmt.Fprintf(&b, "FAILED %d hit(s)\n", findings)
	default:
		var parts []string
		if notices > 0 {
			parts = append(parts, fmt.Sprintf("%d notice(s)", notices))
		}
		if notes > 0 {
			parts = append(parts, fmt.Sprintf("%d note(s)", notes))
		}
		b.WriteString("ok with " + strings.Join(parts, " and ") + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteJSON writes the report as one JSON object with "result" ("ok" with
// no hit, "failed" with a finding, "notice" when every hit is a notice or a
// note), "complete", the phase (when one ran), the count of hits, the hits,
// each with its "class" ("finding", "notice" for a waived hit or "note"),
// and the notes.
func (r Report) WriteJSON(w io.Writer) error {
	type jsonHit struct {
		Hit
		Class Class `json:"class"`
	}
	out := struct {
		Result   string    `json:"result"`
		Complete bool      `json:"complete"`
		Phase    string    `json:"phase,omitempty"`
		Count    int       `json:"count"`
		Hits     []jsonHit `json:"hits"`
		Notes    []string  `json:"notes"`
	}{"ok", r.Complete, r.Phase, len(r.Hits), []jsonHit{}, r.Notes}
	for _, h := range r.Hits {
		out.Hits = append(out.Hits, jsonHit{h, r.ClassOf(h)})
	}
	if out.Notes == nil {
		out.Notes = []string{}
	}
	if len(r.Hits) > 0 {
		out.Result = "notice"
		if len(r.AIFindings()) > 0 {
			out.Result = "failed"
		}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(out)
}

// MaxField bounds a field Field writes.
const MaxField = 512

// Field writes s as one field of a line, as WriteText does (quoted with
// Go's ASCII escapes when it holds anything but printable ASCII, a quote
// or a backslash), cut to MaxField bytes with "..." after it when it is
// longer. A diagnostic that carries a path or a word from outside the
// program writes it through Field.
func Field(s string) string {
	if len(s) <= MaxField {
		return field(s)
	}
	return field(s[:MaxField]) + "..."
}

func field(s string) string {
	if s == "" {
		return `""`
	}
	for i := 0; i < len(s); i++ {
		if b := s[i]; b <= ' ' || b >= 0x7f || b == '"' || b == '\\' {
			return strconv.QuoteToASCII(s)
		}
	}
	return s
}

// homes are the home folders to look into: every home in etc/passwd except
// "/", root, and every folder in home/, each listed once per spelling,
// as it is configured, never as it resolves: every path built from a home is
// built from that spelling (see join), so a link or an unclean part of it
// stays in the names of what is read below it. Two spellings that reach one
// folder are two homes and the files below it have two names (see
// readLog.reached), as the login shells of the two users reach them: no order
// of etc/passwd decides which of the two a waiver applies to.
// Each has its user id (that of etc/passwd, 0 for root, the folder's owner
// for a folder of home/ that etc/passwd does not name). A home inside the
// kernel's own trees (proc/, sys/, dev/), such as a service user's
// "/proc", is not a place files are put and is not walked.
func (c *Checker) homeFolders() []string {
	if c.homes != nil {
		return c.homes
	}
	type cand struct{ home, uid string }
	var cands []cand
	if _, data, err := c.t.readFile("etc/passwd", 16<<20); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Split(line, ":")
			if len(f) < 7 || !strings.HasPrefix(f[5], "/") {
				continue
			}
			uid := f[2]
			if _, err := strconv.ParseUint(uid, 10, 32); err != nil {
				uid = ""
			}
			cands = append(cands, cand{f[5], uid})
		}
	} else {
		c.unreadable("etc/passwd", err)
	}
	cands = append(cands, cand{"/root", "0"})
	c.walk("home", 1, func(e *wentry) bool {
		cands = append(cands, cand{e.rel, ""})
		return false
	})
	seen := map[string]bool{}
	c.homes = []string{}
	c.uids = map[string]string{}
	for _, h := range cands {
		rel := rooted(h.home)
		r, err := c.t.resolve(rel)
		if err != nil {
			c.unreadable(rel, err)
			continue
		}
		if r == "." || seen[rel] || kernelTree(r) {
			continue
		}
		_, fi, err := c.t.lstat(r)
		if err != nil || !fi.IsDir() {
			continue
		}
		uid := h.uid
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && uid == "" {
			uid = strconv.FormatUint(uint64(st.Uid), 10)
		}
		seen[rel] = true
		c.homes = append(c.homes, rel)
		c.uids[rel] = uid
	}
	return c.homes
}

// kernelTree reports whether rel is in proc/, sys/ or dev/.
func kernelTree(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	return first == "proc" || first == "sys" || first == "dev"
}
