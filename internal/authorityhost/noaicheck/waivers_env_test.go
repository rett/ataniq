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

// An environment file a unit names by its own path under /etc is waived.
func TestEnvFileWaiverUnderEtcIsHonoured(t *testing.T) {
	f := envLinkFixture(t, "env-syntax /etc/app/real.env "+sum(badEnvFile))
	f.file("usr/lib/systemd/system/app.service", "[Service]\nEnvironmentFile=/etc/app/real.env\n")
	r := newWaiverChecker(f).RunAll(nil)
	if !slices.Contains(r.Hits, envTarget) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(envTarget); got != ClassNotice {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// The hit about an environment file reached through a link names the path a
// unit reached it by, and no line waives it: not the line for that path (it is
// not under /etc or /usr, and a link is on its way), not the line for the
// link's target, which the hit does not name.
func TestEnvFileWaiverIsRefusedThroughALink(t *testing.T) {
	h := sum(badEnvFile)
	for name, line := range map[string]string{
		"a line for the target": "env-syntax /etc/app/real.env " + h,
		"a line for the link":   "env-syntax /srv/app/env " + h,
	} {
		t.Run(name, func(t *testing.T) {
			f := envLinkFixture(t, line)
			r := newWaiverChecker(f).RunAll(nil)
			if !slices.Contains(r.Hits, envAlias) || slices.Contains(r.Hits, envTarget) {
				t.Fatalf("the hit names the path the unit reached the file by: %v", r.Hits)
			}
			if got := r.ClassOf(envAlias); got != ClassFinding {
				t.Errorf("class %q, hits %v", got, r.Hits)
			}
		})
	}
	// A link under /etc is refused for the link alone.
	f := envLinkFixture(t, "env-syntax /etc/app/link.env "+sum(badEnvFile))
	f.link("etc/app/link.env", "real.env")
	f.file("usr/lib/systemd/system/app.service", "[Service]\nEnvironmentFile=/etc/app/link.env\n")
	r := newWaiverChecker(f).RunAll(nil)
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/app/link.env"}
	if got := r.ClassOf(hit); !slices.Contains(r.Hits, hit) || got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/app/link.env")) {
		t.Errorf("class %q, notes %v, hits %v", got, r.Notes, r.Hits)
	}
}

// A link that moved after the read waives nothing: the path is looked at
// when the report is made.
func TestEnvFileWaiverRefusedForALinkPlantedAfterTheRead(t *testing.T) {
	f := envLinkFixture(t, "env-syntax /etc/app/real.env "+sum(badEnvFile))
	f.file("usr/lib/systemd/system/app.service", "[Service]\nEnvironmentFile=/etc/app/real.env\n")
	f.file("etc/app/other.env", badEnvFile)
	c := newWaiverChecker(f)
	within(t, c.CheckEnv)
	if err := os.Remove(f.abs("etc/app/real.env")); err != nil {
		t.Fatal(err)
	}
	f.link("etc/app/real.env", "/etc/app/other.env")
	r := c.Report()
	if got := r.ClassOf(envTarget); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/app/real.env")) {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// A file two units name, by its own path and by a link, is waived under
// neither name, though it is in the parse cache when the second comes.
func TestEnvFileWaiverRefusesAFileWithTwoNames(t *testing.T) {
	f := envLinkFixture(t, "env-syntax /etc/app/real.env "+sum(badEnvFile))
	f.file("usr/lib/systemd/system/a-first.service", "[Service]\nEnvironmentFile=/etc/app/real.env\n")
	f.link("etc/systemd/system/multi-user.target.wants/a-first.service", "/usr/lib/systemd/system/a-first.service")
	r := newWaiverChecker(f).RunAll(nil)
	if got := r.ClassOf(envTarget); !slices.Contains(r.Hits, envTarget) || got != ClassFinding || r.ExitStatus() != ExitAIFinding {
		t.Errorf("class %q, hits %v", got, r.Hits)
	}
	if !contains(r.Notes, refusal(WhyTwoNames, "/etc/app/real.env")) {
		t.Errorf("notes %v", r.Notes)
	}
}

// An environment file too large to parse is waived by its own path and the
// hash of the whole of it, and not when a second name reaches it.
func TestEnvFileWaiverOfAnUnreadableFile(t *testing.T) {
	big := strings.Repeat("a", maxEnvFile) + "\n"
	targetBig := Hit{Kind: KindUnreadable, Path: "/etc/app/real.env", Detail: "file too large"}
	for name, tc := range map[string]struct {
		lines string
		class Class
	}{
		"one name":                          {"EnvironmentFile=/etc/app/real.env\n", ClassNotice},
		"two names, the trusted name first": {"EnvironmentFile=/etc/app/real.env\nEnvironmentFile=/srv/app/env\n", ClassFinding},
		"two names, the link first":         {"EnvironmentFile=/srv/app/env\nEnvironmentFile=/etc/app/real.env\n", ClassFinding},
	} {
		t.Run(name, func(t *testing.T) {
			f := envLinkFixture(t, "unreadable /etc/app/real.env "+sum(big))
			f.file("etc/app/real.env", big)
			f.file("usr/lib/systemd/system/app.service", "[Service]\n"+tc.lines)
			r := newWaiverChecker(f).RunAll(nil)
			if got := r.ClassOf(targetBig); !slices.Contains(r.Hits, targetBig) || got != tc.class {
				t.Errorf("class %q, want %q; hits %v, notes %v", got, tc.class, r.Hits, r.Notes)
			}
		})
	}
}
