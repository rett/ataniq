package noaicheck

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// badSite is a site file whose release syntax the check cannot read: a
// placeholder with a default that is never closed.
const badSite = "example.invalid {\n\theader X {$APP_PRIVATE_FRAGMENT:tail"

var (
	siteAlias  = Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/srv/app/site.caddy"}
	siteTarget = Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/caddy/real.caddy"}
)

// importLinkFixture is a host whose release Caddyfile imports
// /srv/app/site.caddy, a link to /etc/caddy/real.caddy (badSite), with a
// waiver file of the given lines.
func importLinkFixture(t *testing.T, lines ...string) *fixture {
	t.Helper()
	f := cleanFixture(t)
	f.file(importer, "import /srv/app/site.caddy\n")
	f.file("etc/caddy/real.caddy", badSite)
	f.link("srv/app/site.caddy", "/etc/caddy/real.caddy")
	f.file(WaiverFolder+"/"+WaiverName, strings.Join(lines, "\n")+"\n")
	return f
}

func releaseReport(t *testing.T, f *fixture) Report {
	t.Helper()
	c := newWaiverChecker(f)
	within(t, func() {
		if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
			t.Fatal(err)
		}
	})
	return c.Report()
}

func chmodApp(t *testing.T, f *fixture) {
	t.Helper()
	if err := os.Chmod(f.abs("srv/app"), 0o777); err != nil {
		t.Fatal(err)
	}
}

// The hit about an imported file reached through a link names the path the
// Caddyfile imported it by, and a waiver for the link's target does not
// apply to it: the folder of the link is one the user controls.
func TestImportWaiverDoesNotFollowAUserLink(t *testing.T) {
	f := importLinkFixture(t, "release-syntax /etc/caddy/real.caddy "+sum(badSite))
	chmodApp(t, f)
	r := releaseReport(t, f)
	if !slices.Contains(r.Hits, siteAlias) || slices.Contains(r.Hits, siteTarget) {
		t.Fatalf("the hit names the path the Caddyfile imported the file by: %v", r.Hits)
	}
	if got := r.ClassOf(siteAlias); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
		t.Errorf("class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
	}
}

// A line for the link's own path applies only when every folder and link on
// the way is root's: refused, with the note, for a folder a user controls.
func TestImportWaiverByTheLinkPath(t *testing.T) {
	line := "release-syntax /srv/app/site.caddy " + sum(badSite)
	t.Run("a folder the user controls", func(t *testing.T) {
		f := importLinkFixture(t, line)
		chmodApp(t, f)
		r := releaseReport(t, f)
		if got := r.ClassOf(siteAlias); got != ClassFinding || !contains(r.Notes, NoteWaiverRefused+"/srv/app/site.caddy") {
			t.Errorf("class %q, notes %v, hits %v", got, r.Notes, r.Hits)
		}
	})
	t.Run("a link only root can change", func(t *testing.T) {
		f := importLinkFixture(t, line)
		r := releaseReport(t, f)
		if got := r.ClassOf(siteAlias); got != ClassNotice {
			t.Errorf("class %q, notes %v, hits %v", got, r.Notes, r.Hits)
		}
	})
}

// A file that two names import, the trusted one first, is judged for each
// name though it is read once: the name by the user's link is a finding.
func TestImportWaiverJudgesASecondNameOfTheFile(t *testing.T) {
	for name, caddyfile := range map[string]string{
		"the trusted name first": "import /etc/caddy/real.caddy\nimport /srv/app/site.caddy\n",
		"the link first":         "import /srv/app/site.caddy\nimport /etc/caddy/real.caddy\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := importLinkFixture(t, "release-syntax /etc/caddy/real.caddy "+sum(badSite))
			f.file(importer, caddyfile)
			chmodApp(t, f)
			r := releaseReport(t, f)
			if got := r.ClassOf(siteTarget); got != ClassNotice {
				t.Errorf("the trusted name: class %q, hits %v", got, r.Hits)
			}
			if !slices.Contains(r.Hits, siteAlias) {
				t.Fatalf("the second name has no hit: %v", r.Hits)
			}
			if got := r.ClassOf(siteAlias); got != ClassFinding {
				t.Errorf("the user's name: class %q, hits %v", got, r.Hits)
			}
		})
	}
}

var (
	siteAliasBig  = Hit{Kind: KindUnreadable, Path: "/srv/app/site.caddy", Detail: "file too large"}
	siteTargetBig = Hit{Kind: KindUnreadable, Path: "/etc/caddy/real.caddy", Detail: "file too large"}
)

// A file whose first read fails (too large to parse) is reported under each
// name it is imported by: the waiver of the trusted name does not cover the
// name in a folder the user controls, whichever name came first.
func TestImportWaiverJudgesASecondNameOfAnUnreadableFile(t *testing.T) {
	big := strings.Repeat("a", maxEnvFile) + "\n"
	for name, caddyfile := range map[string]string{
		"the trusted name first": "import /etc/caddy/real.caddy\nimport /srv/app/site.caddy\n",
		"the link first":         "import /srv/app/site.caddy\nimport /etc/caddy/real.caddy\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := importLinkFixture(t, "unreadable /etc/caddy/real.caddy "+sum(big))
			f.file("etc/caddy/real.caddy", big)
			f.file(importer, caddyfile)
			chmodApp(t, f)
			r := releaseReport(t, f)
			if got := r.ClassOf(siteTargetBig); got != ClassNotice {
				t.Errorf("the trusted name: class %q, hits %v", got, r.Hits)
			}
			if !slices.Contains(r.Hits, siteAliasBig) {
				t.Fatalf("the second name has no hit: %v", r.Hits)
			}
			if got := r.ClassOf(siteAliasBig); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
				t.Errorf("the user's name: class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
			}
		})
	}
}
