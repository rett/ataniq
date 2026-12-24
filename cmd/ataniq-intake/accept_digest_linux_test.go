//go:build linux

package main

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/intake"
)

// Tests of the digest form of the sign-off of a path: integrate takes
// --accept-path-sha256 HEX, the SHA-256 of the raw bytes of a flagged path,
// looks it up in the review that was signed, and signs off the path.

// hostilePaths are flagged paths (they are under .githooks/) whose names a
// shell or a terminal would take for something else.
var hostilePaths = []string{
	".githooks/settings.json",
	".githooks/has blank",
	".githooks/it's",
	".githooks/line\nbreak",
	".githooks/--accept-change",
	".githooks/$(x)",
	".githooks/esc\x1b[2J",
	".githooks/ends in a blank ",
}

// digestLead makes a lead branch feature that adds the files and one plain
// file, with a pass of a verification, and returns the world and the review of
// the branch against main.
func digestLead(t *testing.T, files ...string) (*world, reviewOut) {
	t.Helper()
	w := newWorld(t)
	w.runner = &fakeRunner{res: boundedexec.Result{Stdout: []byte("ok\n")}}
	w.initMirror()
	w.lead(testRole)
	w.branch(testRole, "feature")
	content := map[string]string{"plain.txt": "plain\n"}
	for _, f := range files {
		content[f] = "x\n"
	}
	w.write(testRole, content)
	w.commit(testRole, "the lead's work")
	w.fetch(testRole)
	w.mustOK(w.sub("verify", w.verifyArgs(testRole, "feature", "true")...))
	return w, w.review(testRole, "feature", "main")
}

// signedPaths are the paths of the one intake record, sorted.
func signedPaths(t *testing.T, w *world) []string {
	t.Helper()
	recs, err := w.store().Intakes()
	if err != nil || len(recs) != 1 {
		t.Fatalf("intake records: %+v %v", recs, err)
	}
	got := slices.Clone(recs[0].SignedPaths)
	slices.Sort(got)
	return got
}

// givenPaths makes the world keep the paths that the command gives to the
// library, in order, for the one call that it makes.
func givenPaths(w *world) *[]string {
	got := new([]string)
	w.integrate = func(ctx context.Context, src intake.Source, req intake.IntegrateRequest) (intake.IntakeRecord, error) {
		*got = slices.Clone(req.SignOff.Paths)
		return intake.Integrate(ctx, src, req)
	}
	return got
}

func sorted(paths ...string) []string {
	out := slices.Clone(paths)
	slices.Sort(out)
	return out
}

func TestIntegrateAcceptPathByDigest(t *testing.T) {
	t.Run("every path by its digest", func(t *testing.T) {
		w, rev := digestLead(t, hostilePaths...)
		args := append(w.integrateArgs(testRole, "feature", "main", rev), byDigest(hostilePaths...)...)
		out := w.mustOK(w.sub("integrate", args...))
		checkOwnLines(t, "integrate", out)
		if got := refLines(w.refs())["refs/heads/main"]; got != rev.tip {
			t.Fatalf("main is at %s, want %s", got, rev.tip)
		}
		// The record holds the raw paths, not their digests.
		if got, want := signedPaths(t, w), sorted(hostilePaths...); !slices.Equal(got, want) {
			t.Fatalf("signed paths %q, want %q", got, want)
		}
	})

	t.Run("both flags, each path once", func(t *testing.T) {
		w, rev := digestLead(t, hostilePaths...)
		given := givenPaths(w)
		// Three paths by hand and six by digest: one of them by both.
		hand := []string{hostilePaths[0], hostilePaths[1], hostilePaths[4]}
		args := w.integrateArgs(testRole, "feature", "main", rev, hand...)
		args = append(args, byDigest(hostilePaths[2:]...)...)
		w.mustOK(w.sub("integrate", args...))
		// What the library gets holds each path once, and the path that
		// both flags name too.
		if got, want := sorted(*given...), sorted(hostilePaths...); !slices.Equal(got, want) {
			t.Fatalf("the library got %q, want each path once: %q", got, want)
		}
		if got, want := signedPaths(t, w), sorted(hostilePaths...); !slices.Equal(got, want) {
			t.Fatalf("signed paths %q, want %q", got, want)
		}
	})

	t.Run("the same digest twice", func(t *testing.T) {
		w, rev := digestLead(t, ".githooks/a.json")
		given := givenPaths(w)
		// Twice by digest and once by hand: the library gets it once.
		args := append(w.integrateArgs(testRole, "feature", "main", rev, ".githooks/a.json"), byDigest(".githooks/a.json", ".githooks/a.json")...)
		w.mustOK(w.sub("integrate", args...))
		if got := signedPaths(t, w); !slices.Equal(got, []string{".githooks/a.json"}) || !slices.Equal(*given, []string{".githooks/a.json"}) {
			t.Fatalf("signed paths %q, the library got %q", got, *given)
		}
	})

	t.Run("a missing path is still refused", func(t *testing.T) {
		w, rev := digestLead(t, ".githooks/a.json", ".githooks/b.json")
		before := w.refs()
		args := append(w.integrateArgs(testRole, "feature", "main", rev), byDigest(".githooks/a.json")...)
		code, out, errb := w.sub("integrate", args...)
		if code != exitRefused || out != "" || !strings.Contains(errb, "a flagged path is not accepted (exec-config)") || !strings.Contains(errb, ".githooks/b.json") {
			t.Fatalf("exit %d\n%s\n%s", code, out, errb)
		}
		if w.refs() != before {
			t.Fatal("a refusal changed refs")
		}
	})

	t.Run("under a policy, the owner's form", func(t *testing.T) {
		s := newPolicyScene(t)
		tip := s.change(map[string]string{"src/a.go": "package a\n", "src/b.go": "package b\n", "docs/a.md": "a\n"})
		s.mustOK(s.verifyPolicy())
		r := s.reviewPolicy()
		code, out, errb := s.sub("integrate", s.signedArgs(r, byDigest("src/a.go")...)...)
		if code != exitRefused || out != "" || !strings.Contains(errb, "src/b.go") {
			t.Fatalf("one path of two: exit %d\n%s\n%s", code, out, errb)
		}
		s.unmoved("one path of two")
		out = s.mustOK(s.sub("integrate", s.signedArgs(r, append(byDigest("src/a.go"), "--accept-path", "src/b.go")...)...))
		checkOwnLines(t, "integrate --policy", out)
		recs := s.intakes()
		if s.target() != tip || len(recs) != 1 || recs[0].Form != "owner" {
			t.Fatalf("the target is at %s, records %+v", s.target(), recs)
		}
		got := slices.Clone(recs[0].SignedPaths)
		slices.Sort(got)
		if !slices.Equal(got, []string{"src/a.go", "src/b.go"}) {
			t.Fatalf("signed paths %q", got)
		}
	})
}

func TestAcceptDigestRefusals(t *testing.T) {
	flagged := ".githooks/line\nbreak"
	w, rev := digestLead(t, ".githooks/a.json", flagged)
	before := w.refs()
	refused := func(name, digest string) {
		t.Helper()
		args := append(w.integrateArgs(testRole, "feature", "main", rev, ".githooks/a.json", flagged), "--accept-path-sha256", digest)
		code, out, errb := w.sub("integrate", args...)
		want := "refused: no flagged path of this review has the digest " + digest
		if code != exitRefused || out != "" || !strings.Contains(errb, want) {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
		if strings.Contains(errb, "a.json") || strings.Contains(errb, "plain.txt") {
			t.Errorf("%s: the refusal names a path:\n%s", name, errb)
		}
		if w.refs() != before {
			t.Errorf("%s: refs changed", name)
		}
		if recs, err := w.store().Intakes(); err != nil || len(recs) != 0 {
			t.Errorf("%s: intake records %+v %v", name, recs, err)
		}
	}
	refused("a path that is not flagged", sha256Hex("plain.txt"))
	refused("a path that is not in the change", sha256Hex(".githooks/none.json"))
	refused("the escaped text and not the raw bytes", sha256Hex(leadtext.Escape(flagged)))
	refused("the digest of a digest", sha256Hex(sha256Hex(".githooks/a.json")))
	refused("the digest of nothing", sha256Hex(""))

	usage := func(name, value string) {
		t.Helper()
		args := append(w.integrateArgs(testRole, "feature", "main", rev, ".githooks/a.json", flagged), "--accept-path-sha256", value)
		code, out, errb := w.sub("integrate", args...)
		if code != exitUsage || out != "" || !strings.Contains(errb, "--accept-path-sha256") {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
		if value != "" && strings.Contains(errb, value) {
			t.Errorf("%s: the usage error repeats the value:\n%s", name, errb)
		}
		if w.refs() != before {
			t.Errorf("%s: refs changed", name)
		}
	}
	good := sha256Hex(".githooks/a.json")
	usage("a short value", good[:63])
	usage("a long value", good+"0")
	usage("an upper-case value", strings.ToUpper(good))
	usage("an empty value", "")
	usage("a value with a prefix", "sha256:"+good)
	usage("a value that is not hex", strings.Repeat("g", 64))

	// A value of --accept-path that does not unescape is not repeated either.
	code, out, errb := w.sub("integrate", append(w.integrateArgs(testRole, "feature", "main", rev), "--accept-path", `a\qsecret`)...)
	if code != exitUsage || out != "" || !strings.Contains(errb, "--accept-path") || strings.Contains(errb, "secret") {
		t.Errorf("a bad escape: exit %d\n%s\n%s", code, out, errb)
	}

	// With --ordinary there is no path to accept: a usage error, before the
	// review is made.
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/a.md": "a\n"})
	s.mustOK(s.verifyPolicy())
	r := s.reviewPolicy()
	calls := s.countIntegrate()
	for name, extra := range map[string][]string{
		"a digest":                       {"--accept-path-sha256", sha256Hex("docs/a.md")},
		"a digest that is not one":       {"--accept-path-sha256", "x"},
		"a digest and a path of its own": {"--accept-path-sha256", sha256Hex("docs/a.md"), "--accept-path", "docs/a.md"},
	} {
		code, out, errb := s.sub("integrate", s.signedArgs(r, append([]string{"--ordinary"}, extra...)...)...)
		if code != exitUsage || out != "" || !strings.Contains(errb, "--accept-path") {
			t.Errorf("--ordinary with %s: exit %d\n%s\n%s", name, code, out, errb)
		}
		s.unmoved(name)
	}
	if *calls != 0 {
		t.Errorf("integrate was called %d times", *calls)
	}
}

// TestAcceptDigestNeedsTheSignedReview: a digest is looked up in the review
// that was signed. When the lead branch is not at the signed tip, or the
// review is not the signed one, the command refuses as a moved review, and the
// integration is not called: the digests would name the paths of another
// review.
func TestAcceptDigestNeedsTheSignedReview(t *testing.T) {
	w, rev := digestLead(t, ".githooks/a.json")
	calls := 0
	w.integrate = func(ctx context.Context, src intake.Source, req intake.IntegrateRequest) (intake.IntakeRecord, error) {
		calls++
		return intake.Integrate(ctx, src, req)
	}
	before := w.refs()
	refusedAsMoved := func(name, words string, r reviewOut, extra ...string) {
		t.Helper()
		args := append(w.integrateArgs(testRole, "feature", "main", r), byDigest(".githooks/a.json")...)
		code, out, errb := w.sub("integrate", append(args, extra...)...)
		if code != exitRefused || out != "" || !strings.Contains(errb, "a branch moved after the sign-off") || !strings.Contains(errb, words) ||
			!strings.Contains(errb, "; nothing was moved\n") ||
			!strings.Contains(errb, "Run 'ataniq-intake review' again and sign off the new review.") {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
		if calls != 0 || w.refs() != before {
			t.Errorf("%s: %d calls of the integration, refs changed: %v", name, calls, w.refs() != before)
		}
	}
	wrongDigest := rev
	wrongDigest.digest = strings.Repeat("0", 64)
	const sameTip = "the review differs although the tip is the same"
	refusedAsMoved("another digest", sameTip, wrongDigest)
	refusedAsMoved("another path rule", sameTip, rev, "--path-rule", "plain.txt")

	// The lead's branch moves after the review.
	w.write(testRole, map[string]string{".githooks/b.json": "x\n"})
	w.commit(testRole, "one more")
	w.fetch(testRole)
	before = w.refs()
	refusedAsMoved("the lead branch moved", "the lead branch is now at", rev)

	// The digest of the path that is flagged in the new review does not help:
	// the sign-off is for the old tip.
	args := append(w.integrateArgs(testRole, "feature", "main", rev), byDigest(".githooks/b.json")...)
	if code, _, errb := w.sub("integrate", args...); code != exitRefused || calls != 0 {
		t.Errorf("a path of the new review: exit %d, %d calls\n%s", code, calls, errb)
	}

	// The new review signs and goes through, by the new digest.
	rev2 := w.review(testRole, "feature", "main")
	w.mustOK(w.sub("verify", w.verifyArgs(testRole, "feature", "true")...))
	w.mustOK(w.sub("integrate", append(w.integrateArgs(testRole, "feature", "main", rev2), byDigest(".githooks/a.json", ".githooks/b.json")...)...))
	if calls != 1 {
		t.Errorf("the integration was called %d times", calls)
	}
}

// TestAcceptDigestWithTheBranchAtTheTarget: a lead branch that is at the
// target has nothing to sign. The command goes on, and the integration says
// so.
func TestAcceptDigestWithTheBranchAtTheTarget(t *testing.T) {
	w, rev := digestLead(t, ".githooks/a.json")
	w.mustOK(w.sub("integrate", append(w.integrateArgs(testRole, "feature", "main", rev), byDigest(".githooks/a.json")...)...))
	before := w.refs()
	code, out, errb := w.sub("integrate", append(w.integrateArgs(testRole, "feature", "main", rev), byDigest(".githooks/a.json")...)...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "nothing to integrate") || w.refs() != before {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
}

// TestReviewPrintsOnlyDigestsToPaste: of the lines that hold "--accept-path",
// the ones of review and of a refused integrate are fixed words and 64 hex
// digits, for paths that a shell or a terminal would take for something else.
// The escaped path is on a line of its own, above the line to paste.
func TestReviewPrintsOnlyDigestsToPaste(t *testing.T) {
	w, rev := digestLead(t, hostilePaths...)
	checkOwnLines(t, "review", rev.text)
	onlyFixed := func(what, text string, fixed *regexp.Regexp) {
		t.Helper()
		n := 0
		for _, line := range strings.Split(text, "\n") {
			if !strings.Contains(line, "--accept-path") {
				continue
			}
			n++
			if !fixed.MatchString(line) {
				t.Errorf("%s: a line with --accept-path is not the fixed words and a digest: %q", what, line)
			}
		}
		if n != len(hostilePaths) {
			t.Errorf("%s: %d lines with --accept-path, want %d", what, n, len(hostilePaths))
		}
	}

	onlyFixed("review", rev.text, regexp.MustCompile(`^    to accept it, add: --accept-path-sha256 [0-9a-f]{64}$`))
	for _, p := range hostilePaths {
		want := "\n  path: " + leadtext.EscapeName(p) + "\n" + "    exec-config: "
		i := strings.Index(rev.text, want)
		if i < 0 {
			t.Errorf("review does not show %q escaped on a line of its own", p)
			continue
		}
		// The line to paste is the third line of the entry: the path, its
		// reason, the digest.
		entry := strings.SplitN(rev.text[i+1:], "\n", 4)
		if len(entry) < 3 || entry[2] != "    to accept it, add: --accept-path-sha256 "+sha256Hex(p) {
			t.Errorf("the entry of %q: %q", p, entry)
		}
	}

	// A refusal of integrate names each path escaped at the end of its own
	// line, and the argument to add on the next.
	code, out, errb := w.sub("integrate", w.integrateArgs(testRole, "feature", "main", rev)...)
	if code != exitRefused || out != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	noControl(t, "integrate refusal", errb)
	onlyFixed("integrate", errb, regexp.MustCompile(`^      add --accept-path-sha256 [0-9a-f]{64}$`))
	for _, p := range hostilePaths {
		want := "(exec-config): " + leadtext.EscapeName(p) + "\n      add --accept-path-sha256 " + sha256Hex(p) + "\n"
		if !strings.Contains(errb, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, errb)
		}
	}

	// An accepted path that is not flagged is named, and no line of it holds
	// an argument.
	args := append(w.integrateArgs(testRole, "feature", "main", rev, hostilePaths...), "--accept-path", `plain.txt`)
	code, out, errb = w.sub("integrate", args...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "a path that was accepted is not flagged in this review: plain.txt\n") ||
		strings.Contains(errb, "--accept-path") {
		t.Errorf("exit %d\n%s\n%s", code, out, errb)
	}
}

// wrapped cuts text into the rows of a terminal that is width bytes wide. The
// text is ASCII, as the command's output of a path is.
func wrapped(line string, width int) []string {
	var rows []string
	for len(line) > width {
		rows = append(rows, line[:width])
		line = line[width:]
	}
	return append(rows, line)
}

// TestBlanksOfPathsAreShownEscaped: every blank of a flagged path is \x20 in
// the line of the path, in the refusal that names it and in the reasons. A
// trailing blank is seen, and a path padded with blanks and ended in a copy of
// the line to paste cannot make a wrapped row look like a line of the command,
// at any width of the terminal.
func TestBlanksOfPathsAreShownEscaped(t *testing.T) {
	const paste = "to accept it, add: --accept-path-sha256 "
	trailing, bare := ".githooks/trail ", ".githooks/trail"
	padded := ".githooks/" + strings.Repeat(" ", 80) + "path: x" + strings.Repeat(" ", 20) + paste + strings.Repeat("a", 64)
	if len(padded) < 200 || len(padded) > 240 {
		t.Fatalf("the padded path is %d bytes", len(padded))
	}
	w, rev := digestLead(t, trailing, bare, padded)

	// The two lines of the paths differ, and each has its own digest below.
	for _, p := range []string{trailing, bare} {
		want := "\n  path: " + leadtext.EscapeName(p) + "\n    exec-config: "
		i := strings.Index(rev.text, want)
		if i < 0 {
			t.Fatalf("review does not show %q on a line of its own:\n%s", p, rev.text)
		}
		if entry := strings.SplitN(rev.text[i+1:], "\n", 4); entry[2] != "    "+paste+sha256Hex(p) {
			t.Errorf("the entry of %q: %q", p, entry)
		}
	}
	if !strings.Contains(rev.text, "\n  path: .githooks/trail\\x20\n") || !strings.Contains(rev.text, "\n  path: .githooks/trail\n") {
		t.Errorf("the trailing blank is not shown:\n%s", rev.text)
	}

	// The refusal of a sign-off with nothing in it.
	code, out, errb := w.sub("integrate", w.integrateArgs(testRole, "feature", "main", rev)...)
	if code != exitRefused || out != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	for _, p := range []string{trailing, bare, padded} {
		want := "(exec-config): " + leadtext.EscapeName(p) + "\n      add --accept-path-sha256 " + sha256Hex(p) + "\n"
		if !strings.Contains(errb, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, errb)
		}
	}

	// No row of a lead's line starts, after its indent, with words of the
	// command ("path: " with its blank, or the words of the line to paste),
	// whatever the width of the terminal. The lines of a lead are the
	// path lines of the section and the lines of the refusal that name a path.
	section := rev.text[strings.Index(rev.text, "\nNeeds your sign-off (unverified lead data):\n"):]
	section = section[:strings.Index(section, "\nTo sign off the change as a whole")]
	checked := 0
	for _, text := range []string{section, errb} {
		for _, line := range strings.Split(text, "\n") {
			if !strings.HasPrefix(line, "  path: ") && !strings.HasPrefix(line, "  - a flagged path is not accepted") {
				continue
			}
			for width := 60; width <= 200; width++ {
				rows := wrapped(line, width)
				for _, row := range rows[1:] {
					checked++
					if rest := strings.TrimLeft(row, " "); strings.HasPrefix(rest, "to accept it, add:") || strings.HasPrefix(rest, "path: ") {
						t.Fatalf("at width %d a row of a lead's line looks like the command's: %q\nline: %q", width, row, line)
					}
				}
			}
		}
	}
	if checked < 1000 {
		t.Fatalf("only %d rows were checked", checked)
	}

	// --accept-path reads the text as printed, with its \x20.
	w.mustOK(w.sub("integrate", append(w.integrateArgs(testRole, "feature", "main", rev),
		"--accept-path", leadtext.EscapeName(trailing), "--accept-path", leadtext.EscapeName(padded),
		"--accept-path-sha256", sha256Hex(bare))...))
	if got, want := signedPaths(t, w), sorted(trailing, bare, padded); !slices.Equal(got, want) {
		t.Fatalf("signed paths %q, want %q", got, want)
	}
}
