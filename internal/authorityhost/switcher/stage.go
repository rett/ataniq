package switcher

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// StageDir is the folder of the state folder that ah-switch stage copies a
// release into, var/lib/authority-host/stage: root-owned, mode 0700, outside
// releases/ and outside any folder a release is fetched into. Each stage is
// a new folder in it, <id>.<16 hex digits>, that stays once the stage passes
// (for the owner to sign, then to switch from); nothing but the owner's own
// cleaning removes one that passed. Status names the releases that have one.
const StageDir = "stage"

// maxSummaryUnits bounds the services the summary of a stage names.
const maxSummaryUnits = 8

// Stage copies the release named id from cfg.From into a new folder of
// StageDir and checks only that copy. cfg.From is an incoming folder,
// copied with the switch's own import (new root-owned inodes, folders and
// regular files only, read-only once checked), or a release archive, a
// regular file in the canonical form ah-release build writes, which is
// read in Go and extracted with the same rules for new files
// (extractArchive refuses anything but that form, and the archive's
// SHA-256 is its digest). The copy is then checked the same way for both: the names and sums (SHA256SUMS lists every file,
// and every file matches), no SHA256SUMS.sig brought with it (the owner
// signs on this host, after the stage), MANIFEST and SHA256SUMS in
// printable ASCII, MANIFEST describing id, the command lists and their
// programs, the units' environment, and the counter rule of a forward switch
// (counterAllowed: above the highest and every counter this host shows, a
// jump only as cfg.CounterJump names it; a missing highest-counter is 0 only
// when there is no current). It then prints a one-screen summary, every
// value of the release quoted by q, the SHA-256 of the copy's SHA256SUMS,
// the bytes a signature covers, and for an archive the archive's SHA-256,
// the digest a second build is compared with.
//
// Before the summary it compares the checked copy with the live release
// (compareWithCurrent) and prints every change with its class, expected or
// unexpected, and never the content of a file (showComparison). A change is
// expected only by the fixed rules (the id, counter and commit lines of
// MANIFEST naming the two releases, a plain service unit
// etc/systemd/system/NAME.service that differs only by the release id; no
// other file of etc/systemd/: no drop-in, template, instance or unit of
// another type, nor the manager's configuration) or when
// cfg.SecondBuilderDigest (--second-builder-digest HEX), which a stage from
// an archive alone takes, is the SHA-256 of the
// archive the stage read: the stage compares the two itself, as soon as the
// archive is read, and fails with CodeBuilderDigestMismatch when they
// differ; a --from that is no regular file any more when it is opened fails
// it with CodeFileChanged, so a digest that was given is never dropped.
// With a match every change is expected (the archive is what the
// tagged source builds); the summary says which applied. Any other added,
// changed or removed path, in any folder, fails the stage with
// CodeCompareFailed, naming the path: it needs a matching second build. A
// comparison that cannot be made whole fails the stage the same way, before
// anything is signed. With no live release (no current) no fixed rule
// explains any path, so a first release is staged only with a digest, which
// must match; without one the stage fails with CodeFirstReleaseNeedsBuilder
// before it copies anything.
//
// It takes the switch lock shared and opens releases/ to read it only. It
// never creates the state folder, a lock file, a journal, deploy.json or an
// import record, never writes in releases/, and never runs a file of the
// release: what it writes is its own folder of StageDir (and StageDir
// itself, the first time). Any step that fails or cannot be finished exits
// ExitFailed, and the copy it made is removed.
func (s *Switcher) Stage(arg string) int {
	s.staging = true
	switch {
	case !filepath.IsAbs(s.cfg.Root):
		s.errorf("--root %s is not an absolute path", q(s.cfg.Root))
		return ExitUsage
	case s.cfg.From == "":
		s.errorf("stage needs --from DIR or --from FILE.tar: the folder or release archive to copy the release from")
		return ExitUsage
	case !filepath.IsAbs(s.cfg.From):
		s.errorf("--from %s is not an absolute path", q(s.cfg.From))
		return ExitUsage
	case s.cfg.Dry || s.cfg.Mode != "" || s.cfg.NoAICheck != "" || s.cfg.AllowExec:
		s.errorf("stage takes only --root, --from DIR or FILE.tar, --counter-jump N and --second-builder-digest HEX")
		return ExitUsage
	}
	if d := s.cfg.SecondBuilderDigest; d != "" {
		if !digestPattern.MatchString(d) {
			s.errorf("--second-builder-digest %s is not a SHA-256: 64 lowercase hex digits, as the second builder printed it", q(d))
			return ExitUsage
		}
		// Only an archive has the digest a second builder's is compared
		// with; the archive is found again below, where anything else
		// fails the stage, and its digest is compared once it is read.
		if seen, err := os.Lstat(s.cfg.From); err != nil || !seen.Mode().IsRegular() {
			s.errorf("--second-builder-digest is only for a stage from a release archive: --from %s is not a regular file", q(s.cfg.From))
			return ExitUsage
		}
	}
	id, err := ParseID(arg)
	if err != nil {
		s.errorf("%v", err)
		return ExitUsage
	}
	if msg := checkCounterJump(s.cfg.CounterJump, id); msg != "" {
		s.errorf("%s", msg)
		return ExitUsage
	}
	// The policy is not needed to check the copy, but a stage is the
	// first step of a switch, which needs it: one that cannot be used
	// stops here.
	if _, _, blocked := s.applyPolicy(); blocked != nil {
		s.errorf("%s; nothing staged", describe(blocked))
		return ExitFailed
	}
	s.printf("ah-switch: stage %s from %s (root %s): a copy is made and checked; nothing is run, signed or switched", id.Name, q(s.cfg.From), q(s.cfg.Root))

	lk, code := s.lockWith(true, false)
	if lk == nil {
		return code
	}
	defer lk.release()
	defer s.closeRoots()
	if s.stateRoot == nil {
		return s.stageFailed(failf(CodeStateInvalid, "the state folder %s is missing: stage never makes it; the bootstrap makes it", q(s.stateDir())))
	}
	if err := s.openReleases(); err != nil {
		return s.stageFailed(err)
	}
	if _, err := s.relRoot.Lstat(id.Name); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = failf(CodeReleaseExists, "releases/%s exists; stage takes only a new release", id.Name)
		}
		return s.stageFailed(err)
	}

	// The counter, first: it reads the state and writes nothing.
	line, highest, err := s.stageCounter(id)
	if err != nil {
		return s.stageFailed(err)
	}
	s.printf("stage: %s", line)
	// A first release (no current) has no live release to show a change
	// against: it is staged only with a second builder's digest, which
	// must then match (see compareWithCurrent). Refused here, before
	// anything is copied.
	if s.cfg.SecondBuilderDigest == "" {
		_, current, err := readLink(s.baseRoot, "current")
		if err == nil && !current {
			err = firstReleaseNeedsBuilder(id.Name)
		}
		if err != nil {
			return s.stageFailed(err)
		}
	}

	parent, err := s.openStageParent()
	if err != nil {
		return s.stageFailed(err)
	}
	defer parent.Close()
	parentPath := filepath.Join(s.stateDir(), StageDir)
	// An archive is a regular file; anything else is opened as a folder,
	// which refuses what is neither. With a second builder's digest there
	// must be an archive to compare it with: a --from that was swapped
	// since the first look, above, fails here, before it is opened.
	var src *os.Root
	var archive *os.File
	if seen, err := os.Lstat(s.cfg.From); err == nil && seen.Mode().IsRegular() {
		if archive, err = openArchive(s.cfg.From, seen); err != nil {
			return s.stageFailed(err)
		}
		defer archive.Close()
		for _, d := range []struct {
			path string
			root *os.Root
		}{{filepath.Join(s.base(), "releases"), s.relRoot}, {parentPath, parent}} {
			if err := archiveApart(s.cfg.From, d.path, d.root); err != nil {
				return s.stageFailed(err)
			}
		}
	} else if s.cfg.SecondBuilderDigest != "" {
		return s.stageFailed(failf(CodeFileChanged, "--from %s is no longer the regular file it was when the stage began, so there is no archive to compare the second builder's digest with", q(s.cfg.From)))
	} else {
		if src, err = openIncoming(s.cfg.From); err != nil {
			return s.stageFailed(err)
		}
		defer src.Close()
		if err := s.incomingApart(s.cfg.From, src); err != nil {
			return s.stageFailed(err)
		}
		if err := incomingApartFrom(s.cfg.From, src, parentPath, parent); err != nil {
			return s.stageFailed(err)
		}
	}

	// The copy: a new folder of the stage folder, the only one this stage
	// ever removes.
	name, err := newStageName(id)
	if err == nil {
		err = parent.Mkdir(name, 0o700)
	}
	if err != nil {
		return s.stageFailed(err)
	}
	stagePath := filepath.Join(parentPath, name)
	kept := false
	defer func() {
		if !kept {
			s.dropImport(parent, name)
		}
	}()
	s.budget = &budget{lim: s.cfg.Limits, deadline: s.cfg.Now().Add(s.cfg.Limits.Time), now: s.cfg.Now}
	dst, err := parent.OpenRoot(name)
	if err != nil {
		return s.stageFailed(err)
	}
	defer dst.Close()
	var read *archiveRead
	if archive != nil {
		got, err := s.extractArchive(archive, dst)
		if err != nil {
			return s.stageFailed(err)
		}
		read = &got
		s.printf("stage: %d files of the archive %s extracted into %s; the archive is canonical, %d bytes of sha256 %s", got.files, q(s.cfg.From), q(stagePath), got.bytes, got.sum)
		if d := s.cfg.SecondBuilderDigest; d != "" {
			if got.sum != d {
				return s.stageFailed(failf(CodeBuilderDigestMismatch, "the archive's sha256 %s is not the second builder's %s: this is not the archive the second builder made", got.sum, d))
			}
			s.printf("stage: the archive's sha256 is the second builder's, as --second-builder-digest gives it")
		}
	} else {
		files, err := s.importTree(src, dst)
		if err != nil {
			return s.stageFailed(err)
		}
		s.printf("stage: %d files of %s copied into %s", files, q(s.cfg.From), q(stagePath))
	}

	// The checks, on the copy only.
	relDir := filepath.Join(s.base(), "releases", id.Name)
	rel, err := openRelease(id, parent, name, relDir, s.entryTrusted, s.budget)
	if err != nil {
		return s.stageFailed(err)
	}
	defer rel.Close()
	rel.path = stagePath
	if err := s.stageContent(rel); err != nil {
		return s.stageFailed(err)
	}
	err = s.sealTree(dst)
	if err == nil {
		err = syncRoot(parent)
	}
	if err != nil {
		return s.stageFailed(err)
	}
	// The comparison with the live release, on the sealed copy: every
	// change listed, and the stage fails unless each one is expected.
	// The digest was compared when the archive was read: a stage that is
	// here with one has a match.
	matched := read != nil && s.cfg.SecondBuilderDigest != "" && read.sum == s.cfg.SecondBuilderDigest
	cmp, err := s.compareWithCurrent(rel, matched)
	if err == nil {
		err = s.showComparison(cmp)
	}
	if err != nil {
		return s.stageFailed(err)
	}
	if err := s.stageSummary(rel, stagePath, highest, read, cmp); err != nil {
		return s.stageFailed(failf(CodeIOError, "the summary could not be shown: %s", q(err.Error())))
	}
	kept = true
	return ExitOK
}

// stageFailed reports why a stage stopped; the caller removes its copy.
func (s *Switcher) stageFailed(err error) int {
	s.printf("stage: FAILED: %s", describe(err))
	s.printf("result: not staged; nothing is kept, and nothing was run, signed or switched")
	return ExitFailed
}

// stageCounter is the counter rule of a stage of id, as a forward switch
// applies it (see counterState and counterAllowed): the line that says why
// the counter is allowed, and the highest counter ever attempted.
func (s *Switcher) stageCounter(id ReleaseID) (string, uint64, error) {
	target, current, err := readLink(s.baseRoot, "current")
	if err != nil {
		return "", 0, err
	}
	if current {
		if _, err := s.targetID(target); err != nil {
			return "", 0, fmt.Errorf("current: %w", err)
		}
	}
	// A highest-counter that is missing is 0 only on a host with no
	// current and no counter used.
	if err := s.counterState(&attempt{oldExists: current}); err != nil {
		return "", 0, err
	}
	highest, _, err := s.readHighest()
	if err != nil {
		return "", 0, err
	}
	ev, err := s.counterEvidence(id.Name, true)
	if err != nil {
		return "", 0, evidenceError(err)
	}
	line, err := counterAllowed(id, highest, ev, s.cfg.CounterJump)
	return line, highest, err
}

// openStageParent opens StageDir for a stage (see openStageDir), making it
// with mode 0700 when it is missing; never the state folder itself.
func (s *Switcher) openStageParent() (*os.Root, error) {
	if _, err := s.stateRoot.Lstat(StageDir); errors.Is(err, fs.ErrNotExist) {
		if err = s.stateRoot.Mkdir(StageDir, 0o700); err == nil {
			// The umask cannot widen 0700, but may narrow it.
			err = s.stateRoot.Chmod(StageDir, 0o700)
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	return s.openStageDir()
}

// openStageDir opens StageDir in the state folder, which lockWith opened and
// checked from the root down (see openTrusted), and makes nothing: a missing
// StageDir is fs.ErrNotExist. It must be a real folder, trusted as the state
// folder is, and of mode 0700.
func (s *Switcher) openStageDir() (*os.Root, error) {
	full := filepath.Join(s.stateDir(), StageDir)
	info, err := s.stateRoot.Lstat(StageDir)
	if err == nil {
		err = s.trusted(full, info, true)
	}
	if err == nil && info.Mode().Perm() != 0o700 {
		err = failf(CodeUntrusted, "%s must be mode 0700, as ah-switch stage makes it", q(full))
	}
	if err != nil {
		return nil, err
	}
	r, err := s.stateRoot.OpenRoot(StageDir)
	if err != nil {
		return nil, err
	}
	if opened, err := r.Stat("."); err != nil || !opened.IsDir() || !os.SameFile(info, opened) {
		r.Close()
		return nil, failf(CodeUntrusted, "%s changed while it was opened", q(full))
	}
	return r, nil
}

// newStageName is the name of a new stage of id: the id, a dot and 16
// random hex digits.
func newStageName(id ReleaseID) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return id.Name + "." + hex.EncodeToString(b[:]), nil
}

// stagePattern is the form of a name newStageName makes; its first group is
// still to be parsed as a release id.
var stagePattern = regexp.MustCompile(`^(.+)\.[0-9a-f]{16}$`)

// keptStages is the releases that have a stage in StageDir, each once and
// sorted: the ids of the names newStageName makes. A name of another form is
// no stage and is passed over. It reads the names only, opens no stage and
// makes nothing; without StageDir there is none.
func (s *Switcher) keptStages() ([]string, error) {
	parent, err := s.openStageDir()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	d, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, name := range names {
		m := stagePattern.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if id, err := ParseID(m[1]); err == nil {
			ids = append(ids, id.Name)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// stageContent checks a stage's copy as the switch checks a release before
// its signature (checkContent and the unit environment), and what only a
// stage refuses: a SHA256SUMS.sig brought with the release, a MANIFEST or
// SHA256SUMS that holds anything but printable ASCII and newlines, the two
// files whose words the owner reads, and a unit environment that could not
// be checked whole (see checkUnitEnv).
func (s *Switcher) stageContent(rel *release) error {
	s.printf("stage: %d files match %s", rel.files, SumsFile)
	sig, err := rel.exists(SignatureFile)
	if err != nil {
		return err
	}
	if sig {
		return failf(CodeSignatureBrought, "the incoming folder holds a %s: a release is signed on this host, after its stage, so a signature brought with it is refused", SignatureFile)
	}
	data, err := rel.readSmall(ManifestFile)
	if err != nil {
		return err
	}
	if err := printable(ManifestFile, data); err != nil {
		return err
	}
	if err := printable(SumsFile, rel.sums); err != nil {
		return err
	}
	if err := s.checkContent(rel); err != nil {
		return err
	}
	return s.checkUnitEnv(&attempt{}, rel)
}

// printable refuses data, the file name, when it holds a byte other than
// printable ASCII and the newline: a control byte (a carriage return or a
// terminal's escape included) or any byte above 0x7e.
func printable(name string, data []byte) error {
	line := 1
	for _, b := range data {
		switch {
		case b == '\n':
			line++
		case b < ' ' || b > '~':
			return failf(CodeNotPrintable, "%s line %d holds the byte 0x%02x, which is not printable ASCII; a stage shows the release's words to the owner and refuses control bytes", name, line, b)
		}
	}
	return nil
}

// stageSummary prints the summary of a stage that passed, one screen: what
// MANIFEST says, the counter, the files, services and commands, and the
// digests: of SHA256SUMS, which the owner signs, and for a stage from an
// archive (read not nil) of the archive, which the owner compares with a
// second build. Each line is written and flushed; one that cannot be is an
// incomplete stage.
func (s *Switcher) stageSummary(rel *release, stagePath string, highest uint64, read *archiveRead, cmp *comparison) error {
	m := rel.manifest
	counter := fmt.Sprintf("%d, above the highest ever attempted, %d", rel.id.Counter, highest)
	if rel.id.Counter-highest > MaxCounterStep {
		counter += fmt.Sprintf("; a jump of more than %d, named by --counter-jump %d", MaxCounterStep, rel.id.Counter)
	}
	components := "decision services"
	if m.Components == ComponentsStatic {
		components = ComponentsStatic + " (no decision services)"
	}
	units := "none"
	if n := len(rel.units); n > 0 {
		shown := rel.units
		more := ""
		if n > maxSummaryUnits {
			shown, more = shown[:maxSummaryUnits], fmt.Sprintf(" and %d more", n-maxSummaryUnits)
		}
		quoted := make([]string, len(shown))
		for i, u := range shown {
			quoted[i] = qWhole(u)
		}
		units = strings.Join(quoted, ", ") + more
	}
	lines := []string{
		fmt.Sprintf("stage: summary of %s, as copied into %s", rel.id.Name, q(stagePath)),
		fmt.Sprintf("  id:               %s", q(m.ID)),
		fmt.Sprintf("  counter:          %s", counter),
		fmt.Sprintf("  commit:           %s", q(m.Commit)),
		fmt.Sprintf("  built on:         %s", q(m.BuiltOn)),
		fmt.Sprintf("  go version:       %s", q(m.GoVersion)),
		fmt.Sprintf("  package snapshot: %s", q(m.PackageSnapshot)),
		fmt.Sprintf("  components:       %s", components),
		fmt.Sprintf("  files:            %d, each listed in %s with its SHA-256", rel.files, SumsFile),
		fmt.Sprintf("  services:         %s", units),
		fmt.Sprintf("  commands:         %d validators, %d reloads, %d health checks, %d stops", len(rel.validators), len(rel.reloads), len(rel.health), len(rel.stops)),
		fmt.Sprintf("  changes:          %s", cmp.counts()),
	}
	if read != nil {
		second := "the one a second build is compared with"
		if s.cfg.SecondBuilderDigest != "" {
			second = "the second builder's, as --second-builder-digest gives it"
		}
		lines = append(lines,
			fmt.Sprintf("  digest:           sha256 %s of the archive, %d bytes, %s", read.sum, read.bytes, second),
			fmt.Sprintf("  sums digest:      sha256 %s of %s, the bytes a signature covers", sumOf(rel.sums), SumsFile))
	} else {
		lines = append(lines, fmt.Sprintf("  digest:           sha256 %s of %s, the bytes a signature covers", sumOf(rel.sums), SumsFile))
	}
	lines = append(lines, fmt.Sprintf("result: staged in %s; nothing was run, signed or switched", q(stagePath)))
	for _, l := range lines {
		if err := s.emit("%s", l); err != nil {
			return err
		}
	}
	return nil
}
