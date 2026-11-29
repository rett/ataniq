package noaicheck

import (
	"os"
	"strings"
	"testing"
)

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

// A hit about a startup file reached through a link names the path it was
// reached by, and a waiver for the target of the link does not apply to it:
// the owner approved a file, not whatever the link names (the reverse of the
// waiver that names the alias).
func TestWaiverForTheTargetOfALinkDoesNotApply(t *testing.T) {
	h := sum(unresolvableSource)
	f := linkedFixture(t, "env-source /usr/share/x/real.sh "+h)
	r := newWaiverChecker(f).RunAll(nil)
	if got := classOfSource(t, r); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
		t.Errorf("the target's waiver applied to the alias: class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
	}
	for _, hit := range r.Hits {
		if hit.Kind == KindIncomplete && hit.Path == PathEnvSource && hit.Detail != "/etc/profile.d/x.sh" {
			t.Errorf("a hit names the resolved path: %+v", hit)
		}
	}
}

// A startup file reached through links that only root can change is waived
// by the path it was reached by.
func TestWaiverNamesTheLinkThatRootOwns(t *testing.T) {
	f := linkedFixture(t, "env-source /etc/profile.d/x.sh "+sum(unresolvableSource))
	r := newWaiverChecker(f).RunAll(nil)
	if got := classOfSource(t, r); got != ClassNotice || r.ExitStatus() != ExitNoticeOnly {
		t.Errorf("class %q, exit %d, hits %v, notes %v", got, r.ExitStatus(), r.Hits, r.Notes)
	}
}

// A link that a user can replace anywhere on the way to the file refuses the
// waiver and says why.
func TestWaiverRefusedForAUserControlledLink(t *testing.T) {
	h := sum(unresolvableSource)
	refused := NoteWaiverRefused + "/etc/profile.d/x.sh"
	for name, plant := range map[string]func(t *testing.T, f *fixture){
		"the link's folder is writable by the group": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("etc/profile.d"), 0o775); err != nil {
				t.Fatal(err)
			}
		},
		"the target's folder is writable by others": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("usr/share/x"), 0o757); err != nil {
				t.Fatal(err)
			}
		},
		"a link of the chain is in a writable folder": func(t *testing.T, f *fixture) {
			f.link("srv/a/hop.sh", "/usr/share/x/real.sh")
			if err := os.Remove(f.abs("etc/profile.d/x.sh")); err != nil {
				t.Fatal(err)
			}
			f.link("etc/profile.d/x.sh", "/srv/a/hop.sh")
			if err := os.Chmod(f.abs("srv/a"), 0o777); err != nil {
				t.Fatal(err)
			}
		},
		"the target is writable by the group": func(t *testing.T, f *fixture) {
			if err := os.Chmod(f.abs("usr/share/x/real.sh"), 0o664); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := linkedFixture(t, "env-source /etc/profile.d/x.sh "+h)
			plant(t, f)
			r := newWaiverChecker(f).RunAll(nil)
			if got := classOfSource(t, r); got != ClassFinding || !contains(r.Notes, refused) {
				t.Errorf("class %q, notes %v", got, r.Notes)
			}
		})
	}
}

// A link that leads somewhere else by the report than where the run read
// the file waives nothing.
func TestWaiverRefusedWhenTheLinkMovedAfterTheRead(t *testing.T) {
	f := linkedFixture(t, "env-source /etc/profile.d/x.sh "+sum(unresolvableSource))
	f.file("usr/share/x/other.sh", unresolvableSource)
	c := newWaiverChecker(f)
	startupOnly(t, c)
	if err := os.Remove(f.abs("etc/profile.d/x.sh")); err != nil {
		t.Fatal(err)
	}
	f.link("etc/profile.d/x.sh", "/usr/share/x/other.sh")
	r := c.Report()
	if got := classOfSource(t, r); got != ClassFinding || !contains(r.Notes, NoteWaiverRefused+"/etc/profile.d/x.sh") {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// A startup path served from the parse cache is an alias of the file as well
// as the read that filled it.
func TestStartupAliasIsKeptForCachedReads(t *testing.T) {
	f := linkedFixture(t)
	f.link("etc/profile.d/y.sh", "/usr/share/x/real.sh")
	c := newWaiverChecker(f)
	within(t, func() {
		for _, rel := range []string{"etc/profile.d/x.sh", "etc/profile.d/y.sh"} {
			if _, r, err := c.loadStartup(rel, syntaxShell); err != nil || r == nil {
				t.Fatalf("%s: %v", rel, err)
			}
		}
	})
	for _, name := range []string{"/etc/profile.d/x.sh", "/etc/profile.d/y.sh"} {
		if got, ok := c.t.reads.target(name); !ok || got != "/usr/share/x/real.sh" {
			t.Errorf("%s: target %q, usable %v", name, got, ok)
		}
	}
}
