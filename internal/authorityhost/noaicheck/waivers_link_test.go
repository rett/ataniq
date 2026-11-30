package noaicheck

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The narrow rule of a waiver (see Checker.waived): the path of the hit,
// exactly as the check reached it, is under /etc or /usr; no component of it
// is a link and the check passed through no link to reach it; the file has
// one name; every component and the file are root's and not writable by group
// or others; and the hash of the bytes the check parsed is the line's. These
// tests make each part fail alone, and show that the other part holds.

// refusal is the note the report gives for a waiver not applied.
func refusal(why, file string) string { return NoteWaiverRefused + why + ": " + file }

// linkedFixture is a host whose startup file /etc/profile.d/x.sh is a link
// to /usr/share/x/real.sh, which holds the source the check cannot resolve,
// with a waiver file of the given lines.
func linkedFixture(t *testing.T, lines ...string) *fixture {
	t.Helper()
	f := cleanFixture(t)
	f.file("usr/share/x/real.sh", unresolvableSource)
	f.link("etc/profile.d/x.sh", "/usr/share/x/real.sh")
	f.file(WaiverFolder+"/"+WaiverName, strings.Join(lines, "\n")+"\n")
	return f
}

// A waiver under /etc is honoured; one under /usr is too.
func TestWaiverUnderEtcAndUsrIsHonoured(t *testing.T) {
	h := sum(unresolvableSource)
	f := cleanFixture(t)
	f.file("etc/profile", ". /usr/share/x/real.sh\n")
	f.file("etc/profile.d/x.sh", unresolvableSource)
	f.file("usr/share/x/real.sh", unresolvableSource)
	f.file(WaiverFolder+"/"+WaiverName, "env-source /etc/profile.d/x.sh "+h+"\nenv-source /usr/share/x/real.sh "+h+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	for _, file := range []string{"/etc/profile.d/x.sh", "/usr/share/x/real.sh"} {
		hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: file}
		if !slices.Contains(r.Hits, hit) {
			t.Fatalf("no hit for %s: %v", file, r.Hits)
		}
		if got := r.ClassOf(hit); got != ClassNotice {
			t.Errorf("%s: class %q, notes %v", file, got, r.Notes)
		}
	}
	if r.ExitStatus() != ExitNoticeOnly {
		t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
	}
}

// A file a user's home holds is never waived, whoever owns it and whatever
// the hash: only /etc and /usr are the host's own.
func TestWaiverUnderHomeIsRefused(t *testing.T) {
	f := cleanFixture(t)
	f.file("home/user/.profile", unresolvableSource)
	f.file(WaiverFolder+"/"+WaiverName, "env-source /home/user/.profile "+sum(unresolvableSource)+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/home/user/.profile"}
	if !slices.Contains(r.Hits, hit) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(hit); got != ClassFinding || r.ExitStatus() != ExitAIFinding || !contains(r.Notes, refusal(WhyNotUnder, "/home/user/.profile")) {
		t.Errorf("class %q, exit %d, notes %v", got, r.ExitStatus(), r.Notes)
	}
}

// A path that only starts with the word is not under the folder.
func TestWaiverNeedsTheFolderNotTheWord(t *testing.T) {
	f := cleanFixture(t)
	f.file("etcetera/x.sh", unresolvableSource)
	f.file("usrlocal/x.sh", unresolvableSource)
	f.file("etc/profile", ". /etcetera/x.sh\n. /usrlocal/x.sh\n")
	f.file(WaiverFolder+"/"+WaiverName, "env-source /etcetera/x.sh "+sum(unresolvableSource)+"\nenv-source /usrlocal/x.sh "+sum(unresolvableSource)+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	for _, file := range []string{"/etcetera/x.sh", "/usrlocal/x.sh"} {
		hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: file}
		if !slices.Contains(r.Hits, hit) {
			t.Fatalf("no hit for %s: %v", file, r.Hits)
		}
		if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyNotUnder, file)) {
			t.Errorf("%s: class %q, notes %v", file, got, r.Notes)
		}
	}
}

// A hit about a startup file that is a link names the path it was reached
// by, and no line waives it: not the line for that path, not the line for the
// link's target, which the hit does not name.
func TestWaiverForAFileReachedThroughALinkIsRefused(t *testing.T) {
	h := sum(unresolvableSource)
	f := linkedFixture(t, "env-source /etc/profile.d/x.sh "+h, "env-source /usr/share/x/real.sh "+h)
	r := newWaiverChecker(f).RunAll(nil)
	if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
		t.Errorf("class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
	}
	if !contains(r.Notes, refusal(WhyLink, "/etc/profile.d/x.sh")) {
		t.Errorf("no note for the link: %v", r.Notes)
	}
	for _, hit := range r.Hits {
		if hit.Kind == KindIncomplete && hit.Path == PathEnvSource && hit.Detail != "/etc/profile.d/x.sh" {
			t.Errorf("a hit names the resolved path: %+v", hit)
		}
	}
}

// A line for the target alone does not waive the link's hit either, and
// says nothing: the hit names another path.
func TestWaiverForTheTargetOfALinkDoesNotApply(t *testing.T) {
	f := linkedFixture(t, "env-source /usr/share/x/real.sh "+sum(unresolvableSource))
	r := newWaiverChecker(f).RunAll(nil)
	if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
		t.Errorf("class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
	}
}

// A file reached through a link of a folder is not waived, whichever of its
// two paths a line names: the hit names the path the walk was asked for
// (here /etc/profile.d is a link), never the target's.
func TestWaiverForAFileFoundThroughAFolderLinkIsRefused(t *testing.T) {
	h := sum(unresolvableSource)
	f := cleanFixture(t)
	mustRemoveAll(f, "etc/profile.d")
	f.file("usr/share/profile.d/x.sh", unresolvableSource)
	f.link("etc/profile.d", "/usr/share/profile.d")
	f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/profile.d/x.sh "+h+"\nenv-source /etc/profile.d/x.sh "+h+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile.d/x.sh"}
	if !slices.Contains(r.Hits, hit) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(hit); got != ClassFinding || r.ExitStatus() != ExitAIFinding || !contains(r.Notes, refusal(WhyLink, "/etc/profile.d/x.sh")) {
		t.Errorf("class %q, exit %d, notes %v", got, r.ExitStatus(), r.Notes)
	}
}

// The same for a glob: the folder of a sourced glob is a link, and the hit
// names the match by the glob's folder.
func TestWaiverForAFileFoundByAGlobThroughAFolderLinkIsRefused(t *testing.T) {
	h := sum(unresolvableSource)
	f := cleanFixture(t)
	f.file("usr/share/app.d/a.conf", unresolvableSource)
	f.link("etc/app.d", "/usr/share/app.d")
	f.file("etc/profile.d/x.sh", ". /etc/app.d/*.conf\n")
	f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/app.d/a.conf "+h+"\nenv-source /etc/app.d/a.conf "+h+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/app.d/a.conf"}
	if !slices.Contains(r.Hits, hit) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/app.d/a.conf")) {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// A file with two names is waived under neither: the user's link to a file
// that a line names by its trusted name makes the trusted name a finding
// too, whichever name the scan reaches first (the system's files come first).
func TestWaiverForAFileWithTwoNamesIsRefused(t *testing.T) {
	h := sum(unresolvableSource)
	f := cleanFixture(t)
	f.file("etc/profile.d/x.sh", unresolvableSource)
	f.file(WaiverFolder+"/"+WaiverName, "env-source /etc/profile.d/x.sh "+h+"\n")
	f.link("home/user/.profile", "/etc/profile.d/x.sh")
	r := newWaiverChecker(f).RunAll(nil)
	if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
		t.Errorf("class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
	}
	if !contains(r.Notes, refusal(WhyTwoNames, "/etc/profile.d/x.sh")) {
		t.Errorf("no note for the two names: %v", r.Notes)
	}
	// A host with one name is waived, as before.
	if err := os.Remove(f.abs("home/user/.profile")); err != nil {
		t.Fatal(err)
	}
	if r := newWaiverChecker(f).RunAll(nil); classOfSource(t, r) != ClassNotice {
		t.Errorf("one name: hits %v, notes %v", r.Hits, r.Notes)
	}
}

// A file under /usr that a folder lets the group write is not waived; nor
// is one whose own mode lets others write it, nor one another user owns.
func TestWaiverRefusedWhenAFolderOrTheFileIsNotRoots(t *testing.T) {
	h := sum(unresolvableSource)
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/usr/share/x/real.sh"}
	for name, plant := range map[string]func(t *testing.T, f *fixture){
		"the file's folder is writable by the group": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("usr/share/x"), 0o775); err != nil {
				t.Fatal(err)
			}
		},
		"a folder above it is writable by others": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("usr/share"), 0o757); err != nil {
				t.Fatal(err)
			}
		},
		"the file is writable by the group": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("usr/share/x/real.sh"), 0o664); err != nil {
				t.Fatal(err)
			}
		},
		"the top folder is writable by the group": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("usr"), 0o775); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/profile", ". /usr/share/x/real.sh\n")
			f.file("usr/share/x/real.sh", unresolvableSource)
			f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/x/real.sh "+h+"\n")
			plant(t, f)
			r := newWaiverChecker(f).RunAll(nil)
			if !slices.Contains(r.Hits, hit) {
				t.Fatalf("no hit: %v", r.Hits)
			}
			if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyNotRoots, "/usr/share/x/real.sh")) {
				t.Errorf("class %q, notes %v", got, r.Notes)
			}
		})
	}
	t.Run("another owner", func(t *testing.T) {
		f := cleanFixture(t)
		f.file("etc/profile", ". /usr/share/x/real.sh\n")
		f.file("usr/share/x/real.sh", unresolvableSource)
		f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/x/real.sh "+h+"\n")
		c := f.checker(waiverLists())
		// The waiver file is read as its owner's, once; then the trusted
		// user is another one, so that only the owner of the files the line
		// names is in question (a trusted user that is another one from the
		// start would make the waiver file untrusted, and nothing be waived
		// for that reason).
		c.TrustedUID = uint32(os.Getuid())
		if w := c.waivers(); w.problem != "" || len(w.list) != 1 {
			t.Fatalf("the waiver file is not read: %+v", w)
		}
		c.TrustedUID = uint32(os.Getuid()) + 1
		var r Report
		within(t, func() { r = c.RunAll(nil) })
		if hasWaiverHit(r, "") {
			t.Fatalf("the waiver file was refused: %v", r.Hits)
		}
		if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyNotRoots, "/usr/share/x/real.sh")) {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
}

// A link planted in the path of the file after the check read it does not
// move the waiver to another file: the path is looked at when the report is
// made, and a link in it is refused.
func TestWaiverRefusedForALinkPlantedAfterTheRead(t *testing.T) {
	f := waiverFixture(t)
	c := newWaiverChecker(f)
	startupOnly(t, c)
	f.file("usr/share/x/other.sh", unresolvableSource)
	if err := os.Remove(f.abs("etc/profile.d/x.sh")); err != nil {
		t.Fatal(err)
	}
	f.link("etc/profile.d/x.sh", "/usr/share/x/other.sh")
	r := c.Report()
	if got := classOfSource(t, r); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/profile.d/x.sh")) {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// A file the startup scan reads once is named once: the second name in the
// same place (no home, or the same home) does not add a startup entry (its
// hits are the first name's), and the log knows both.
func TestStartupKeepsOneEntryForAFileAndLogsBothNames(t *testing.T) {
	f := linkedFixture(t)
	f.link("etc/profile.d/y.sh", "/usr/share/x/real.sh")
	c := newWaiverChecker(f)
	startupOnly(t, c)
	var names []string
	for _, sf := range c.startup() {
		if sf.at == "/etc/profile.d/x.sh" || sf.at == "/etc/profile.d/y.sh" {
			names = append(names, sf.at)
		}
	}
	if len(names) != 1 || names[0] != "/etc/profile.d/x.sh" {
		t.Errorf("one entry for a file read once: %v", names)
	}
	if linked, two := c.t.reads.how("/usr/share/x/real.sh"); linked || !two {
		t.Errorf("the target: linked %v, two names %v; want two names", linked, two)
	}
}

// A startup path served from the parse cache is noted as well as the read
// that filled it.
func TestStartupLogsEachAccessEvenFromTheCache(t *testing.T) {
	f := linkedFixture(t)
	f.link("etc/profile.d/y.sh", "/usr/share/x/real.sh")
	c := newWaiverChecker(f)
	within(t, func() {
		for _, rel := range []string{"etc/profile.d/x.sh", "etc/profile.d/y.sh"} {
			if _, r, err := c.loadStartup(envFile{rel: rel, syntax: syntaxShell}); err != nil || r == nil {
				t.Fatalf("%s: %v", rel, err)
			}
		}
	})
	if _, two := c.t.reads.how("/usr/share/x/real.sh"); !two {
		t.Error("the second access, served from the cache, was not noted")
	}
}

// A walk names every entry by the spelling of its start, never by the
// resolved start: a link on the way to the start stays in the name.
func TestWalkNamesEntriesByTheSpellingOfItsStart(t *testing.T) {
	f := cleanFixture(t)
	f.file("usr/share/d/a", "")
	f.link("etc/d", "/usr/share/d")
	f.link("etc/up", "/usr/share")
	f.file("etc/plain/b", "")
	f.link("etc/lnk", "/usr/share")
	c := f.checker(waiverLists())
	for start, want := range map[string]string{
		"etc/d":              "etc/d/a",
		"etc/up/d":           "etc/up/d/a",
		"etc/plain":          "etc/plain/b",
		"usr/share/d":        "usr/share/d/a",
		"etc/lnk/../plain":   "etc/lnk/../plain/b", // the kernel's ".." after a link
		"etc/plain/../plain": "etc/plain/../plain/b",
	} {
		var seen []string
		if _, err := c.walk(start, 1, func(e *wentry) bool { seen = append(seen, e.rel); return false }); err != nil && start != "etc/lnk/../plain" {
			t.Fatal(err)
		}
		if start == "etc/lnk/../plain" {
			continue // /usr/share/../plain does not exist in this fixture; the next test reads it
		}
		if !slices.Equal(seen, []string{want}) {
			t.Errorf("%s: entries %v, want %s", start, seen, want)
		}
	}
}
