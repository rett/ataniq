package noaicheck

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const badEnvFile = "this is not a setting\n"

// envLinkFixture is a host whose unit app.service names the environment file
// /srv/app/env, a link to /etc/app/real.env, whose syntax the check cannot
// parse, with a waiver file of the given lines.
func envLinkFixture(t *testing.T, lines ...string) *fixture {
	t.Helper()
	f := cleanFixture(t)
	f.file("etc/app/real.env", badEnvFile)
	f.link("srv/app/env", "/etc/app/real.env")
	f.file("usr/lib/systemd/system/app.service", "[Service]\nEnvironmentFile=/srv/app/env\n")
	f.link("etc/systemd/system/multi-user.target.wants/app.service", "/usr/lib/systemd/system/app.service")
	f.file(WaiverFolder+"/"+WaiverName, strings.Join(lines, "\n")+"\n")
	return f
}

var (
	envAlias  = Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/srv/app/env"}
	envTarget = Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/app/real.env"}
)

// The hit about an environment file reached through a link names the path a
// unit reached it by, and a waiver for the link's target does not apply to
// it: the folder of the link is one the user controls.
func TestEnvFileWaiverDoesNotFollowAUserLink(t *testing.T) {
	f := envLinkFixture(t, "env-syntax /etc/app/real.env "+sum(badEnvFile))
	if err := os.Chmod(f.abs("srv/app"), 0o777); err != nil {
		t.Fatal(err)
	}
	r := newWaiverChecker(f).RunAll(nil)
	if !slices.Contains(r.Hits, envAlias) || slices.Contains(r.Hits, envTarget) {
		t.Fatalf("the hit names the path the unit reached the file by: %v", r.Hits)
	}
	if got := r.ClassOf(envAlias); got != ClassFinding {
		t.Errorf("class %q, hits %v", got, r.Hits)
	}
}

// A line for the link's own path applies only when every folder and link on
// the way is root's: refused, with the note, for a folder a user controls,
// and applied when only root can change it.
func TestEnvFileWaiverByTheLinkPath(t *testing.T) {
	line := "env-syntax /srv/app/env " + sum(badEnvFile)
	t.Run("a folder the user controls", func(t *testing.T) {
		f := envLinkFixture(t, line)
		if err := os.Chmod(f.abs("srv/app"), 0o777); err != nil {
			t.Fatal(err)
		}
		r := newWaiverChecker(f).RunAll(nil)
		if got := r.ClassOf(envAlias); got != ClassFinding || !contains(r.Notes, NoteWaiverRefused+"/srv/app/env") {
			t.Errorf("class %q, notes %v, hits %v", got, r.Notes, r.Hits)
		}
	})
	t.Run("a link only root can change", func(t *testing.T) {
		f := envLinkFixture(t, line)
		r := newWaiverChecker(f).RunAll(nil)
		if got := r.ClassOf(envAlias); got != ClassNotice {
			t.Errorf("class %q, notes %v, hits %v", got, r.Notes, r.Hits)
		}
	})
	t.Run("a link that moved after the read", func(t *testing.T) {
		f := envLinkFixture(t, line)
		f.file("etc/app/other.env", badEnvFile)
		c := newWaiverChecker(f)
		within(t, c.CheckEnv)
		if err := os.Remove(f.abs("srv/app/env")); err != nil {
			t.Fatal(err)
		}
		f.link("srv/app/env", "/etc/app/other.env")
		r := c.Report()
		if got := r.ClassOf(envAlias); got != ClassFinding || !contains(r.Notes, NoteWaiverRefused+"/srv/app/env") {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
}

// A file that two names reach, the trusted one first (a unit that comes
// before the other in the scan), is judged for each name: the name by the
// user's link is a finding even though the file is in the parse cache.
func TestEnvFileWaiverJudgesASecondNameFromTheCache(t *testing.T) {
	f := envLinkFixture(t, "env-syntax /etc/app/real.env "+sum(badEnvFile))
	f.file("usr/lib/systemd/system/a-first.service", "[Service]\nEnvironmentFile=/etc/app/real.env\n")
	f.link("etc/systemd/system/multi-user.target.wants/a-first.service", "/usr/lib/systemd/system/a-first.service")
	if err := os.Chmod(f.abs("srv/app"), 0o777); err != nil {
		t.Fatal(err)
	}
	r := newWaiverChecker(f).RunAll(nil)
	if got := r.ClassOf(envTarget); got != ClassNotice {
		t.Errorf("the trusted name: class %q, hits %v", got, r.Hits)
	}
	if !slices.Contains(r.Hits, envAlias) {
		t.Fatalf("the second name has no hit: %v", r.Hits)
	}
	if got := r.ClassOf(envAlias); got != ClassFinding {
		t.Errorf("the user's name: class %q, hits %v", got, r.Hits)
	}
}

// An environment file too large to parse is read, and fails, under each name
// a unit reaches it by: the waiver of the trusted name does not cover the
// link in a folder the user controls, whichever name came first.
func TestEnvFileWaiverJudgesASecondNameOfAnUnreadableFile(t *testing.T) {
	big := strings.Repeat("a", maxEnvFile) + "\n"
	aliasBig := Hit{Kind: KindUnreadable, Path: "/srv/app/env", Detail: "file too large"}
	targetBig := Hit{Kind: KindUnreadable, Path: "/etc/app/real.env", Detail: "file too large"}
	for name, lines := range map[string]string{
		"the trusted name first": "EnvironmentFile=/etc/app/real.env\nEnvironmentFile=/srv/app/env\n",
		"the link first":         "EnvironmentFile=/srv/app/env\nEnvironmentFile=/etc/app/real.env\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := envLinkFixture(t, "unreadable /etc/app/real.env "+sum(big))
			f.file("etc/app/real.env", big)
			f.file("usr/lib/systemd/system/app.service", "[Service]\n"+lines)
			if err := os.Chmod(f.abs("srv/app"), 0o777); err != nil {
				t.Fatal(err)
			}
			r := newWaiverChecker(f).RunAll(nil)
			if got := r.ClassOf(targetBig); got != ClassNotice {
				t.Errorf("the trusted name: class %q, hits %v", got, r.Hits)
			}
			if got := r.ClassOf(aliasBig); !slices.Contains(r.Hits, aliasBig) || got != ClassFinding {
				t.Errorf("the user's name: class %q, hits %v", got, r.Hits)
			}
		})
	}
}
