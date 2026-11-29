package noaicheck

import (
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"
)

// What a waiver pins is what the check read, never what a file holds when
// the report is made: the hash is of the bytes each read returned (the
// readLog), so a file that is swapped back to the waived content after the
// check parsed another one stays a finding.

const evilSource = ". \"$(cat /tmp/evil)\"\n"

// startupOnly runs the stage that parses the environment files, and nothing
// else, so that a test can change a file between the parse and the report.
func startupOnly(t *testing.T, c *Checker) {
	t.Helper()
	within(t, c.CheckEnv)
}

func newWaiverChecker(f *fixture) *Checker {
	c := f.checker(waiverLists())
	c.TrustedUID = uint32(os.Getuid())
	return c
}

func TestWaiverSwapBeforeReport(t *testing.T) {
	t.Run("the parse saw another content", func(t *testing.T) {
		f := waiverFixture(t)
		f.file("etc/profile.d/x.sh", unresolvableSource+evilSource)
		c := newWaiverChecker(f)
		startupOnly(t, c)
		// The file is the waived one again when the report is made.
		f.file("etc/profile.d/x.sh", unresolvableSource)
		r := c.Report()
		if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
			t.Errorf("the swapped-back file waived the hit: class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
		}
	})
	t.Run("the parse saw the waived content", func(t *testing.T) {
		f := waiverFixture(t)
		c := newWaiverChecker(f)
		startupOnly(t, c)
		// A file that is another one by the report was parsed as waived.
		f.file("etc/profile.d/x.sh", unresolvableSource+evilSource)
		r := c.Report()
		if got := classOfSource(t, r); got != ClassNotice {
			t.Errorf("what the check parsed was waived, class %q, hits %v", got, r.Hits)
		}
	})
	t.Run("the report makes no read", func(t *testing.T) {
		f := waiverFixture(t)
		c := newWaiverChecker(f)
		startupOnly(t, c)
		if err := os.Remove(f.abs("etc/profile.d/x.sh")); err != nil {
			t.Fatal(err)
		}
		if got := classOfSource(t, c.Report()); got != ClassNotice {
			t.Errorf("a file gone by the report: class %q", got)
		}
	})
}

// A path read more than once with different bytes, or once and then not at
// all, waives nothing; read again with the same bytes it still does.
func TestWaiverPathReadTwice(t *testing.T) {
	const file = "etc/profile.d/x.sh"
	for name, tc := range map[string]struct {
		second func(f *fixture)
		want   Class
	}{
		"the same bytes":         {func(f *fixture) {}, ClassNotice},
		"other bytes":            {func(f *fixture) { f.file(file, unresolvableSource+"# other\n") }, ClassFinding},
		"other bytes, then back": {func(f *fixture) { f.file(file, "# other\n") }, ClassFinding},
		"a folder in its place": {func(f *fixture) {
			mustRemoveAll(f, file)
			f.dir(file)
		}, ClassFinding},
	} {
		t.Run(name, func(t *testing.T) {
			f := waiverFixture(t)
			c := newWaiverChecker(f)
			startupOnly(t, c)
			tc.second(f)
			within(t, func() { c.t.readFile(file, maxEnvFile) })
			if name == "other bytes, then back" {
				f.file(file, unresolvableSource)
				within(t, func() { c.t.readFile(file, maxEnvFile) })
			}
			if got := classOfSource(t, c.Report()); got != tc.want {
				t.Errorf("class %q, want %q", got, tc.want)
			}
		})
	}
}

// The read behind an unreadable hit: a file larger than a read allows is
// hashed whole from the descriptor that was read, and a waiver names it.
func TestWaiverLargeFileIsHashedFromItsRead(t *testing.T) {
	big := strings.Repeat("a", maxEnvFile) + "\n"
	f := cleanFixture(t)
	f.file("etc/profile.d/big.sh", big)
	f.file(WaiverFolder+"/"+WaiverName, "unreadable /etc/profile.d/big.sh "+sum(big)+"\n")
	c := newWaiverChecker(f)
	var r Report
	within(t, func() { r = c.RunAll(nil) })
	hit := Hit{Kind: KindUnreadable, Path: "/etc/profile.d/big.sh", Detail: "file too large"}
	found := false
	for _, h := range r.Hits {
		if h == hit {
			found = true
			if r.ClassOf(h) != ClassNotice {
				t.Errorf("%+v is %q", h, r.ClassOf(h))
			}
		}
	}
	if !found {
		t.Fatalf("no %+v in %v", hit, r.Hits)
	}
	// Another content, same size: a finding.
	f.file(WaiverFolder+"/"+WaiverName, "unreadable /etc/profile.d/big.sh "+sum(strings.Repeat("b", maxEnvFile)+"\n")+"\n")
	c = newWaiverChecker(f)
	within(t, func() { r = c.RunAll(nil) })
	if r.ClassOf(hit) != ClassFinding {
		t.Errorf("another content: %q", r.ClassOf(hit))
	}
}

// A file that is not root's (the trusted user's), or that group or others
// can write, is not waived: the hit stays a finding and the report says why.
func TestWaiverNeedsATrustedOwner(t *testing.T) {
	refused := NoteWaiverRefused + "/etc/profile.d/x.sh"
	t.Run("writable by the group", func(t *testing.T) {
		f := waiverFixture(t)
		if err := os.Chmod(f.abs("etc/profile.d/x.sh"), 0o664); err != nil {
			t.Fatal(err)
		}
		r := newWaiverChecker(f).RunAll(nil)
		if got := classOfSource(t, r); got != ClassFinding || !contains(r.Notes, refused) {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
	t.Run("the owner the log holds", func(t *testing.T) {
		f := waiverFixture(t)
		c := newWaiverChecker(f)
		startupOnly(t, c)
		c.t.reads.m["/etc/profile.d/x.sh"].uid++
		r := c.Report()
		if got := classOfSource(t, r); got != ClassFinding || !contains(r.Notes, refused) {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
		var text strings.Builder
		r.WriteText(&text)
		if !strings.Contains(text.String(), "NOTE "+refused+"\n") {
			t.Errorf("the text lacks the note:\n%s", text.String())
		}
	})
	t.Run("the owner's own file", func(t *testing.T) {
		f := waiverFixture(t)
		r := newWaiverChecker(f).RunAll(nil)
		if got := classOfSource(t, r); got != ClassNotice || contains(r.Notes, refused) {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// A file of the candidate release is read through the release's own tree
// and logged under the path its hit shows.
func TestWaiverOfAReleaseFile(t *testing.T) {
	const caddy = "example.invalid {\n\theader X {$APP_PRIVATE_FRAGMENT:tail"
	f := waiverFixture(t)
	f.file(releaseDir+"/etc/caddy/Caddyfile", caddy)
	file := "/" + releaseDir + "/etc/caddy/Caddyfile"
	f.file(WaiverFolder+"/"+WaiverName, "release-syntax "+file+" "+sum(caddy)+"\n")
	c := newWaiverChecker(f)
	within(t, func() {
		if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
			t.Fatal(err)
		}
	})
	r := c.Report()
	hit := Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: file}
	if got := r.ClassOf(hit); got != ClassNotice {
		t.Errorf("%+v is %q; hits %v", hit, got, r.Hits)
	}
}

// An import chain stopped at its depth bound is a finding whatever the
// waiver file says: the files beyond are never read. The same chain's
// last file is not pinned by a line for it either.
func TestWaiverCaddyImportDepthIsNeverWaived(t *testing.T) {
	f := waiverFixture(t)
	f.file(importer, "import /etc/c/0.caddy\n")
	for i := 0; i < maxImportDepth+2; i++ {
		f.file("etc/c/"+string(rune('0'+i))+".caddy", "import /etc/c/"+string(rune('0'+i+1))+".caddy\n")
	}
	// The file that carries the depth hit, and the hash of its own bytes.
	const atBound = "/etc/c/7.caddy"
	depthHit := Hit{Kind: KindIncomplete, Path: PathCaddyImportDepth, Detail: atBound}
	pin := sum("import /etc/c/8.caddy\n")
	for _, reason := range []string{"caddy-import-depth", "caddy-import", "env-source", "release-syntax"} {
		f.file(WaiverFolder+"/"+WaiverName, reason+" "+atBound+" "+pin+"\n")
		c := newWaiverChecker(f)
		within(t, func() {
			if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
				t.Fatal(err)
			}
		})
		r := c.Report()
		if got := r.ClassOf(depthHit); got != ClassFinding {
			t.Errorf("%s: %+v is %q; hits %v", reason, depthHit, got, r.Hits)
		}
		if r.ExitStatus() != ExitAIFinding {
			t.Errorf("%s: exit %d", reason, r.ExitStatus())
		}
	}
}

// What a hit records is the hit the read gave: a hit of another detail, a
// walk's or release tree's failure, an incomplete hit about a file never
// read and one that comes first each leave nothing waived at the path.
func TestWaiverHitMustBeTheOneTheReadGave(t *testing.T) {
	const file = "/etc/profile.d/x.sh"
	for name, tc := range map[string]struct {
		hit  Hit
		want Class
	}{
		"the hit the read gave":      {Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: file}, ClassNotice},
		"an unreadable walk":         {Hit{Kind: KindUnreadable, Path: file, Detail: "permission denied"}, ClassFinding},
		"a walk, with the same text": {Hit{Kind: KindUnreadable, Path: file, Detail: "file too large"}, ClassFinding},
	} {
		t.Run(name, func(t *testing.T) {
			f := waiverFixture(t)
			c := newWaiverChecker(f)
			startupOnly(t, c)
			c.hit(tc.hit.Kind, tc.hit.Path, tc.hit.Detail)
			r := c.Report()
			if got := classOfSource(t, r); got != tc.want {
				t.Errorf("class %q, want %q; hits %v", got, tc.want, r.Hits)
			}
		})
	}
	t.Run("a too-large file, then another failure at its path", func(t *testing.T) {
		const bashrc = "/home/user/.bashrc"
		big := strings.Repeat("a", maxEnvFile) + "\n"
		f := cleanFixture(t)
		f.file("home/user/.bashrc", big)
		f.file(WaiverFolder+"/"+WaiverName, "unreadable "+bashrc+" "+sum(big)+"\n")
		c := newWaiverChecker(f)
		tooLarge := Hit{Kind: KindUnreadable, Path: bashrc, Detail: "file too large"}
		within(t, func() { c.t.readFile("home/user/.bashrc", maxEnvFile) })
		c.unreadable("home/user/.bashrc", &fs.PathError{Op: "read", Path: bashrc, Err: errTooLarge})
		if got := c.Report().ClassOf(tooLarge); got != ClassNotice {
			t.Fatalf("the hit the read gave: class %q", got)
		}
		// A walk that finds a folder it cannot open at the path.
		c.hit(KindUnreadable, bashrc, "permission denied")
		r := c.Report()
		for _, h := range []Hit{tooLarge, {Kind: KindUnreadable, Path: bashrc, Detail: "permission denied"}} {
			if got := r.ClassOf(h); got != ClassFinding {
				t.Errorf("%+v is %q after another hit at the path", h, got)
			}
		}
	})
	t.Run("a hit about a file that was not read", func(t *testing.T) {
		const never = "/etc/profile.d/never.sh"
		sumNever := sum("x\n")
		f := cleanFixture(t)
		f.file(WaiverFolder+"/"+WaiverName, "env-source "+never+" "+sumNever+"\n")
		c := newWaiverChecker(f)
		c.hit(KindIncomplete, PathEnvSource, never)
		r := c.Report()
		if got := r.ClassOf(Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: never}); got != ClassFinding {
			t.Errorf("a file the run never read: class %q", got)
		}
	})
	t.Run("a hit first, the read after", func(t *testing.T) {
		f := waiverFixture(t)
		c := newWaiverChecker(f)
		c.hit(KindUnreadable, file, "permission denied")
		startupOnly(t, c)
		if got := classOfSource(t, c.Report()); got != ClassFinding {
			t.Errorf("class %q, want a finding", got)
		}
	})
}

// A waived file's folders must be root's (the trusted user's) and not
// writable by group or others, like the waiver file's own: whoever can write
// one of them can swap the file after the check. A folder that is not
// trusted refuses the waiver with a note, wherever the file lies.
func TestWaiverNeedsTrustedFolders(t *testing.T) {
	const rc = "/home/user/.bashrc"
	plant := func(t *testing.T) *fixture {
		f := cleanFixture(t)
		f.file("home/user/.bashrc", unresolvableSource)
		f.file(WaiverFolder+"/"+WaiverName, "env-source "+rc+" "+sum(unresolvableSource)+"\n")
		return f
	}
	refused := NoteWaiverRefused + rc
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: rc}
	for name, tc := range map[string]struct {
		prep func(f *fixture)
		want Class
	}{
		"folders only the owner writes":           {func(f *fixture) {}, ClassNotice},
		"the file's folder writable by the group": {func(f *fixture) { os.Chmod(f.abs("home/user"), 0o775) }, ClassFinding},
		"a folder above it writable by others":    {func(f *fixture) { os.Chmod(f.abs("home"), 0o757) }, ClassFinding},
		"a sticky world-writable folder above":    {func(f *fixture) { os.Chmod(f.abs("home"), 0o1777) }, ClassFinding},
	} {
		t.Run(name, func(t *testing.T) {
			f := plant(t)
			tc.prep(f)
			c := newWaiverChecker(f)
			var r Report
			within(t, func() { r = c.RunAll(nil) })
			if got := r.ClassOf(hit); got != tc.want {
				t.Errorf("%+v is %q, want %q; hits %v", hit, got, tc.want, r.Hits)
			}
			if got := contains(r.Notes, refused); got != (tc.want == ClassFinding) {
				t.Errorf("note %v; notes %v", got, r.Notes)
			}
		})
	}
}

// A line waives the hit that the logged read of its file gave and no other
// hit at the same path: a too-large file waived at its hash, then replaced
// by a folder the open walks cannot enter (swapped in between the direct
// tests and the walks), leaves the walk's "unreadable" hit a finding.
func TestWaiverUnreadableIsNotReusable(t *testing.T) {
	const bashrc = "home/user/.bashrc"
	big := strings.Repeat("a", maxEnvFile) + "\n"
	f := cleanFixture(t)
	f.file(bashrc, big)
	f.file(WaiverFolder+"/"+WaiverName, "unreadable /"+bashrc+" "+sum(big)+"\n")
	c := newWaiverChecker(f)
	testHookOpenWalks = func(c *Checker) {
		os.Remove(f.abs(bashrc))
		f.exe(bashrc + "/bin/agentx")
		os.Chmod(f.abs(bashrc), 0)
	}
	defer func() {
		testHookOpenWalks = nil
		os.Chmod(f.abs(bashrc), 0o755)
	}()
	var r Report
	within(t, func() { r = c.RunAll(nil) })
	if r.ExitStatus() != ExitAIFinding {
		t.Fatalf("exit %d, want a finding; hits %v", r.ExitStatus(), r.Hits)
	}
	var seen bool
	for _, h := range r.Hits {
		if h.Kind == KindUnreadable && h.Path == "/"+bashrc {
			seen = true
			if r.ClassOf(h) != ClassFinding {
				t.Errorf("%+v is %q", h, r.ClassOf(h))
			}
		}
	}
	if !seen {
		t.Errorf("no unreadable hit at the path: %v", r.Hits)
	}
}

// The hit of a too-large read is told from another hit by its error, not by
// its words: EFBIG is "file too large" too, and a folder that a user swapped
// in (a FUSE folder can return any errno from its open) gives it from a walk.
// The planted file under it is never seen, so the waiver must not turn the
// hit into a notice.
func TestWaiverEFBIGWalkIsNotTheRead(t *testing.T) {
	const bashrc = "home/user/.bashrc"
	if describe(&fs.PathError{Err: syscall.EFBIG}) != describe(errTooLarge) {
		t.Fatal("the two errors no longer have the same words: the test pins nothing")
	}
	big := strings.Repeat("a", maxEnvFile) + "\n"
	f := cleanFixture(t)
	f.file(bashrc, big)
	f.file(WaiverFolder+"/"+WaiverName, "unreadable /"+bashrc+" "+sum(big)+"\n")
	c := newWaiverChecker(f)
	testHookOpenWalks = func(c *Checker) {
		os.Remove(f.abs(bashrc))
		c.unreadable(bashrc, &fs.PathError{Op: "open", Path: "/" + bashrc, Err: syscall.EFBIG})
	}
	defer func() { testHookOpenWalks = nil }()
	var r Report
	within(t, func() { r = c.RunAll(nil) })
	if r.ExitStatus() != ExitAIFinding {
		t.Errorf("exit %d, want a finding; hits %v", r.ExitStatus(), r.Hits)
	}
	h := Hit{Kind: KindUnreadable, Path: "/" + bashrc, Detail: "file too large"}
	if got := r.ClassOf(h); got != ClassFinding {
		t.Errorf("%+v is %q", h, got)
	}
}
