package noaicheck

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// sum is the sha256 of s, as sha256sum prints it.
func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// TestWaivers is the grammar of the waiver file: blank lines and comment
// lines, and REASON PATH SHA256 with single spaces, nothing else.
func TestWaivers(t *testing.T) {
	h1, h2 := sum("one"), sum("two")
	good := "# the owner's waivers\n" +
		"\n" +
		"env-source /etc/profile.d/x.sh " + h1 + "\n" +
		"unreadable /usr/share/x/y " + h2 + "\n"
	got, err := ParseWaivers([]byte(good))
	want := []Waiver{
		{Reason: "env-source", Path: "/etc/profile.d/x.sh", SHA256: h1},
		{Reason: "unreadable", Path: "/usr/share/x/y", SHA256: h2},
	}
	if err != nil || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("a good file: %+v, %v", got, err)
	}
	for _, empty := range []string{"", "\n", "# only a comment\n", "\n\n# x\n\n"} {
		if got, err := ParseWaivers([]byte(empty)); err != nil || len(got) != 0 {
			t.Errorf("%q: %+v, %v", empty, got, err)
		}
	}
	line := "env-source /etc/profile.d/x.sh " + h1
	for name, bad := range map[string]string{
		"no final newline":              line,
		"a CRLF line end":               line + "\r\n",
		"a tab for a space":             "env-source\t/etc/profile.d/x.sh " + h1 + "\n",
		"two spaces (sha256sum's)":      "env-source /etc/profile.d/x.sh  " + h1 + "\n",
		"a leading space":               " " + line + "\n",
		"a trailing space":              line + " \n",
		"a comment after the fields":    line + " # why\n",
		"a comment not in column 1":     " # a comment\n",
		"the hash first (sha256sum)":    h1 + "  /etc/profile.d/x.sh\n",
		"a missing hash":                "env-source /etc/profile.d/x.sh\n",
		"a reason of a finding":         "binary /usr/bin/agentx " + h1 + "\n",
		"a reason in capitals":          "Env-source /etc/profile.d/x.sh " + h1 + "\n",
		"the kind word, not the reason": "incomplete /etc/profile.d/x.sh " + h1 + "\n",
		"the budget":                    "budget time " + h1 + "\n",
		"the depth of an import chain":  "caddy-import-depth /etc/c/7.caddy " + h1 + "\n",
		"a missing environment file":    "env-file /etc/app/env " + h1 + "\n",
		"a missing import":              "caddy-import /etc/caddy/x.caddy " + h1 + "\n",
		"an XDG folder not scanned":     "env-xdg /home/user/.bashrc " + h1 + "\n",
		"the waiver file's own hit":     "waivers untrusted " + h1 + "\n",
		"an input":                      "input /etc/x " + h1 + "\n",
		"a unit-link":                   "unit-link /etc/systemd/system/x " + h1 + "\n",
		"a relative path":               "env-source etc/profile.d/x.sh " + h1 + "\n",
		"a path with ..":                "env-source /etc/../etc/profile " + h1 + "\n",
		"a path with a double slash":    "env-source /etc//profile " + h1 + "\n",
		"a path with a dot part":        "env-source /etc/./profile " + h1 + "\n",
		"a trailing slash":              "env-source /etc/profile.d/ " + h1 + "\n",
		"the root":                      "env-source / " + h1 + "\n",
		"a quote in the path":           "env-source /etc/\"x\" " + h1 + "\n",
		"a backslash in the path":       "env-source /etc/a\\b " + h1 + "\n",
		"a short hash":                  "env-source /etc/profile " + h1[:63] + "\n",
		"a long hash":                   "env-source /etc/profile " + h1 + "0\n",
		"a hash in capitals":            "env-source /etc/profile " + strings.ToUpper(h1) + "\n",
		"a hash that is not hex":        "env-source /etc/profile " + strings.Repeat("g", 64) + "\n",
		"a sha1 and a prefix":           "env-source /etc/profile sha256:" + h1[:57] + "\n",
		"the same reason and path":      line + "\n" + line + "\n",
		"the same with another hash":    line + "\nenv-source /etc/profile.d/x.sh " + h2 + "\n",
		"a non-ASCII byte":              "# caf\xc3\xa9\n",
		"a NUL":                         "\x00\n",
		"a bell":                        "# \a\n",
		"one bad line in good ones":     good + "oops\n",
		"too large":                     "# " + strings.Repeat("x", MaxWaiverFile) + "\n",
	} {
		got, err := ParseWaivers([]byte(bad))
		if !errors.Is(err, ErrWaivers) || got != nil {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	// An error names a line, never its text.
	_, err = ParseWaivers([]byte("# ok\nenv-source /etc/SECRET-NAME nothex\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "SECRET-NAME") {
		t.Errorf("the error: %v", err)
	}
	// The same path with another reason is another line.
	if _, err := ParseWaivers([]byte("env-source /etc/p " + h1 + "\nunreadable /etc/p " + h1 + "\n")); err != nil {
		t.Errorf("the same path of two reasons: %v", err)
	}
}

const unresolvableSource = ". \"$(cmd)/x.sh\"\n"

// waiverFixture is a host with one profile whose source the check cannot
// resolve, and a waiver file that waives it.
func waiverFixture(t *testing.T, lines ...string) *fixture {
	t.Helper()
	f := cleanFixture(t)
	f.file("etc/profile.d/x.sh", unresolvableSource)
	if len(lines) == 0 {
		lines = []string{"env-source /etc/profile.d/x.sh " + sum(unresolvableSource)}
	}
	f.file(WaiverFolder+"/"+WaiverName, strings.Join(lines, "\n")+"\n")
	return f
}

// run runs the check on f as its owner and returns the report.
func runWaiver(t *testing.T, f *fixture) Report {
	t.Helper()
	c := f.checker(waiverLists())
	c.TrustedUID = uint32(os.Getuid())
	var r Report
	within(t, func() { r = c.RunAll(nil) })
	return r
}

// waiverLists are testLists with one neutral agent name.
func waiverLists() *Lists {
	l := testLists()
	l.AINames = []string{"agentx"}
	return l
}

var sourceHit = Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile.d/x.sh"}

// classOfSource is the class the report gives the unresolvable source,
// whatever else it holds.
func classOfSource(t *testing.T, r Report) Class {
	t.Helper()
	for _, h := range r.Hits {
		if h == sourceHit {
			return r.ClassOf(h)
		}
	}
	t.Fatalf("the report has no %+v: %v", sourceHit, r.Hits)
	return ""
}

// wantWaiverHit says whether the report holds the hit of an unusable waiver
// file, with that reason.
func hasWaiverHit(r Report, reason string) bool {
	for _, h := range r.Hits {
		if h.Kind == KindIncomplete && h.Path == PathWaivers && (reason == "" || h.Detail == reason) {
			return true
		}
	}
	return false
}

// A waiver line that names the hit's reason, the exact path and the file's
// current sha256 turns the incomplete result into a notice, in the text, the
// JSON and the exit status; the run stays incomplete, which is true.
func TestWaiverClassification(t *testing.T) {
	f := waiverFixture(t)
	r := runWaiver(t, f)
	if got := classOfSource(t, r); got != ClassNotice {
		t.Errorf("waived: class %q, hits %v", got, r.Hits)
	}
	if len(r.Hits) != 1 || r.ExitStatus() != ExitNoticeOnly || r.Complete {
		t.Errorf("hits %v, exit %d, complete %v", r.Hits, r.ExitStatus(), r.Complete)
	}
	var text bytes.Buffer
	r.WriteText(&text)
	if want := "NOTICE incomplete env-source /etc/profile.d/x.sh\nNOTE packages not enforced\nNOTE nft not pinned\nRUN incomplete\nok with 1 notice(s)\n"; text.String() != want {
		t.Errorf("text %q, want %q", text.String(), want)
	}
	var js bytes.Buffer
	r.WriteJSON(&js)
	var doc struct {
		Result string
		Count  int
		Hits   []struct{ Kind, Path, Detail, Class string }
	}
	if err := json.Unmarshal(js.Bytes(), &doc); err != nil || doc.Result != "notice" || doc.Count != 1 || len(doc.Hits) != 1 ||
		doc.Hits[0].Class != "notice" || doc.Hits[0].Kind != "incomplete" || doc.Hits[0].Path != "env-source" || doc.Hits[0].Detail != "/etc/profile.d/x.sh" {
		t.Errorf("json %s, %v", js.String(), err)
	}

	// The same host with no waiver file: a finding, in the text and the JSON.
	if err := os.Remove(f.abs(WaiverFolder + "/" + WaiverName)); err != nil {
		t.Fatal(err)
	}
	r = runWaiver(t, f)
	if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding || hasWaiverHit(r, "") {
		t.Errorf("no waiver file: class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
	}
	text.Reset()
	r.WriteText(&text)
	if want := "HIT incomplete env-source /etc/profile.d/x.sh\nNOTE packages not enforced\nNOTE nft not pinned\nRUN incomplete\nFAILED 1 hit(s)\n"; text.String() != want {
		t.Errorf("text %q, want %q", text.String(), want)
	}
	js.Reset()
	r.WriteJSON(&js)
	if !strings.Contains(js.String(), `"class":"finding"`) || !strings.Contains(js.String(), `"result":"failed"`) {
		t.Errorf("json %s", js.String())
	}
}

// What a line does not cover stays a finding: another content of the same
// file, another path, another reason, a file that is not there.
func TestWaiverMustMatchExactly(t *testing.T) {
	h := sum(unresolvableSource)
	for name, tc := range map[string]struct {
		lines []string
		plant func(f *fixture)
	}{
		"a changed file": {nil, func(f *fixture) {
			f.file("etc/profile.d/x.sh", unresolvableSource+"# changed\n")
		}},
		"another hash":                   {[]string{"env-source /etc/profile.d/x.sh " + sum("something else")}, nil},
		"another path":                   {[]string{"env-source /etc/profile.d/y.sh " + h}, nil},
		"another reason":                 {[]string{"unreadable /etc/profile.d/x.sh " + h}, nil},
		"a reason that fits another hit": {[]string{"env-syntax /etc/profile.d/x.sh " + h}, nil},
		"the file's folder":              {[]string{"env-source /etc/profile.d " + h}, nil},
		"a path through a link": {[]string{"env-source /etc/links/x.sh " + h}, func(f *fixture) {
			f.link("etc/links", "profile.d")
		}},
		"a file that is not there": {[]string{"env-source /etc/app/missing.env " + h}, func(f *fixture) {
			f.file("usr/lib/systemd/system/app.service", "[Service]\nEnvironmentFile=/etc/app/missing.env\n")
			f.link("etc/systemd/system/multi-user.target.wants/app.service", "/usr/lib/systemd/system/app.service")
		}},
		"a waiver for a finding of another kind": {[]string{"env-source /usr/bin/agentx " + h}, func(f *fixture) {
			f.exe("usr/bin/agentx")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := waiverFixture(t, tc.lines...)
			if tc.plant != nil {
				tc.plant(f)
			}
			r := runWaiver(t, f)
			if r.ExitStatus() != ExitAIFinding {
				t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
			}
			for _, hit := range r.Hits {
				if hit.Kind == KindIncomplete && hit.Path != PathWaivers && r.ClassOf(hit) != ClassFinding {
					t.Errorf("%+v is %q", hit, r.ClassOf(hit))
				}
				if hit.Kind == KindBinary && r.ClassOf(hit) != ClassFinding {
					t.Errorf("%+v is %q", hit, r.ClassOf(hit))
				}
			}
			if hasWaiverHit(r, "") {
				t.Errorf("a good waiver file is a hit: %v", r.Hits)
			}
		})
	}

	// An unreadable file cannot be pinned: its content cannot be hashed.
	t.Run("an unreadable file", func(t *testing.T) {
		skipIfRoot(t)
		f := waiverFixture(t, "unreadable /etc/environment "+sum("LANG=C.UTF-8\n"))
		if err := os.Chmod(f.abs("etc/environment"), 0); err != nil {
			t.Fatal(err)
		}
		r := runWaiver(t, f)
		if r.ExitStatus() != ExitAIFinding {
			t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
		}
		for _, hit := range r.Hits {
			if hit.Kind == KindUnreadable && r.ClassOf(hit) != ClassFinding {
				t.Errorf("%+v is %q", hit, r.ClassOf(hit))
			}
		}
	})
}

// A waiver file that cannot be trusted waives nothing, and is a finding of
// its own: not root's (the trusted user's), writable by group or others, a
// link, in a folder that is, or not a regular file.
func TestWaiverFileMustBeTrusted(t *testing.T) {
	name := WaiverFolder + "/" + WaiverName
	for tcName, tc := range map[string]struct {
		plant  func(t *testing.T, f *fixture)
		reason string
	}{
		"a file writable by others": {func(t *testing.T, f *fixture) { os.Chmod(f.abs(name), 0o646) }, DetailUntrusted},
		"a file writable by group":  {func(t *testing.T, f *fixture) { os.Chmod(f.abs(name), 0o664) }, DetailUntrusted},
		"a folder writable by group": {func(t *testing.T, f *fixture) {
			os.Chmod(f.abs(WaiverFolder), 0o775)
		}, DetailUntrusted},
		"etc writable by others": {func(t *testing.T, f *fixture) { os.Chmod(f.abs("etc"), 0o757) }, DetailUntrusted},
		"the root writable by group": {func(t *testing.T, f *fixture) {
			os.Chmod(f.root, 0o775)
		}, DetailUntrusted},
		"a sticky world-writable folder": {func(t *testing.T, f *fixture) { os.Chmod(f.abs("etc"), 0o1777) }, DetailUntrusted},
		"a folder that is a link": {func(t *testing.T, f *fixture) {
			if err := os.Rename(f.abs(WaiverFolder), f.abs("etc/aside")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("aside", f.abs(WaiverFolder)); err != nil {
				t.Fatal(err)
			}
		}, DetailUntrusted},
		"a file that is a link": {func(t *testing.T, f *fixture) {
			if err := os.Rename(f.abs(name), f.abs(WaiverFolder+"/real")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real", f.abs(name)); err != nil {
				t.Fatal(err)
			}
		}, DetailUntrusted},
		"a folder instead of a file": {func(t *testing.T, f *fixture) {
			os.Remove(f.abs(name))
			f.dir(name)
		}, DetailUntrusted},
		"a file that cannot be read": {func(t *testing.T, f *fixture) {
			skipIfRoot(t)
			os.Chmod(f.abs(name), 0)
		}, DetailUnreadable},
	} {
		t.Run(tcName, func(t *testing.T) {
			f := waiverFixture(t)
			tc.plant(t, f)
			r := runWaiver(t, f)
			if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
				t.Errorf("class %q, exit %d", got, r.ExitStatus())
			}
			if !hasWaiverHit(r, tc.reason) {
				t.Errorf("hits %v, want incomplete waivers %s", r.Hits, tc.reason)
			}
		})
	}

	// The trusted user is the owner of the tree the check runs on: a tree
	// of another user is not root's.
	t.Run("another owner", func(t *testing.T) {
		f := waiverFixture(t)
		c := f.checker(waiverLists())
		c.TrustedUID = uint32(os.Getuid()) + 1
		var r Report
		within(t, func() { r = c.RunAll(nil) })
		if got := classOfSource(t, r); got != ClassFinding || !hasWaiverHit(r, DetailUntrusted) {
			t.Errorf("class %q, hits %v", got, r.Hits)
		}
	})

	// A folder anyone can write is no problem while no waiver file is there:
	// nothing is waived, and nothing is said.
	t.Run("no waiver file", func(t *testing.T) {
		f := cleanFixture(t)
		os.Chmod(f.abs("etc"), 0o777)
		r := runWaiver(t, f)
		if len(r.Hits) != 0 || r.ExitStatus() != ExitClean {
			t.Errorf("hits %v", r.Hits)
		}
	})
}

// A waiver file that does not follow the grammar waives nothing and is a
// finding, however much of it is good.
func TestMalformedWaiverFile(t *testing.T) {
	good := "env-source /etc/profile.d/x.sh " + sum(unresolvableSource)
	for name, content := range map[string]string{
		"a line that is no waiver": good + "\nthis is not a waiver\n",
		"no final newline":         good,
		"a CRLF line end":          good + "\r\n",
		"a kind of a finding":      good + "\nbinary /usr/bin/agentx " + sum("x") + "\n",
		"too large":                good + "\n# " + strings.Repeat("x", MaxWaiverFile) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/profile.d/x.sh", unresolvableSource)
			f.file(WaiverFolder+"/"+WaiverName, content)
			r := runWaiver(t, f)
			if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
				t.Errorf("class %q, exit %d", got, r.ExitStatus())
			}
			if !hasWaiverHit(r, DetailMalformed) {
				t.Errorf("hits %v", r.Hits)
			}
		})
	}
}

// A budget spent cannot be waived: no line names it, and a line for any file
// does not make it a notice.
func TestBudgetIsNeverWaived(t *testing.T) {
	f := waiverFixture(t)
	for i := 0; i < 100; i++ {
		f.file("opt/wide/entry-"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+string(rune('a'+i/26))+"/file", "")
	}
	c := f.checker(waiverLists())
	c.TrustedUID = uint32(os.Getuid())
	c.t.b = newBudget(limits{entries: 40, bytes: 1 << 30, time: time.Minute, memory: 256 << 20})
	var r Report
	within(t, func() { r = c.RunAll(nil) })
	budget := Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries}
	if !slices.Contains(r.Hits, budget) {
		t.Fatalf("the budget was not spent: %v", r.Hits)
	}
	if got := r.ClassOf(budget); got != ClassFinding {
		t.Errorf("the budget spent is %q; hits %v", got, r.Hits)
	}
	if got := classOfSource(t, r); got != ClassNotice {
		t.Errorf("the waived source next to it is %q", got)
	}
	if r.ExitStatus() != ExitAIFinding {
		t.Errorf("exit %d", r.ExitStatus())
	}
}
