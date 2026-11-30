package noaicheck

import (
	"slices"
	"strings"
	"testing"
)

// badSite is a site file whose release syntax the check cannot read: a
// placeholder with a default that is never closed.
const badSite = "example.invalid {\n\theader X {$APP_PRIVATE_FRAGMENT:tail"

var siteTarget = Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/caddy/real.caddy"}

// importLinkFixture is a host whose release Caddyfile imports
// /srv/app/site.caddy, a link to /etc/caddy/real.caddy (badSite), with a
// waiver file of the given lines. A test that imports the real file alone
// sets the Caddyfile.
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

// A file a Caddyfile imports by its own path under /etc is waived.
func TestImportWaiverUnderEtcIsHonoured(t *testing.T) {
	f := importLinkFixture(t, "release-syntax /etc/caddy/real.caddy "+sum(badSite))
	f.file(importer, "import /etc/caddy/real.caddy\n")
	r := releaseReport(t, f)
	if !slices.Contains(r.Hits, siteTarget) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(siteTarget); got != ClassNotice {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// The hit about an imported file reached through a link names the path the
// Caddyfile imported it by, and no line waives it: not a line for the link's
// path, whatever folder the link is in, not a line for its target.
func TestImportWaiverIsRefusedThroughALink(t *testing.T) {
	h := sum(badSite)
	other := badSite + " "
	f := importLinkFixture(t, "release-syntax /srv/app/site.caddy "+h, "release-syntax /etc/caddy/real.caddy "+h, "release-syntax /etc/caddy/link.caddy "+sum(other))
	f.file("etc/caddy/other.caddy", other)
	f.link("etc/caddy/link.caddy", "other.caddy")
	f.file(importer, "import /srv/app/site.caddy\nimport /etc/caddy/link.caddy\n")
	r := releaseReport(t, f)
	if slices.Contains(r.Hits, siteTarget) {
		t.Fatalf("the hit names the resolved path: %v", r.Hits)
	}
	for _, name := range []string{"/srv/app/site.caddy", "/etc/caddy/link.caddy"} {
		hit := Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: name}
		if !slices.Contains(r.Hits, hit) {
			t.Fatalf("no hit for %s: %v", name, r.Hits)
		}
		if got := r.ClassOf(hit); got != ClassFinding {
			t.Errorf("%s: class %q, notes %v", name, got, r.Notes)
		}
	}
	if r.ExitStatus() != ExitAIFinding {
		t.Errorf("exit %d", r.ExitStatus())
	}
	if !contains(r.Notes, refusal(WhyLink, "/etc/caddy/link.caddy")) || !contains(r.Notes, refusal(WhyNotUnder, "/srv/app/site.caddy")) {
		t.Errorf("notes %v", r.Notes)
	}
}

// An import through a folder link is refused too: the hit names the path the
// glob was asked for, whichever of the two paths a line names.
func TestImportWaiverIsRefusedThroughAFolderLink(t *testing.T) {
	f := cleanFixture(t)
	f.file(importer, "import /etc/sites/*.caddy\n")
	f.file("usr/share/sites/a.caddy", badSite)
	f.link("etc/sites", "/usr/share/sites")
	f.file(WaiverFolder+"/"+WaiverName, "release-syntax /usr/share/sites/a.caddy "+sum(badSite)+"\nrelease-syntax /etc/sites/a.caddy "+sum(badSite)+"\n")
	r := releaseReport(t, f)
	hit := Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/sites/a.caddy"}
	if !slices.Contains(r.Hits, hit) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/sites/a.caddy")) {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// A file that two names import, the trusted one first or last, is waived
// under neither: it has two names, and the user's is through a link.
func TestImportWaiverRefusesAFileWithTwoNames(t *testing.T) {
	for name, caddyfile := range map[string]string{
		"the trusted name first": "import /etc/caddy/real.caddy\nimport /srv/app/site.caddy\n",
		"the link first":         "import /srv/app/site.caddy\nimport /etc/caddy/real.caddy\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := importLinkFixture(t, "release-syntax /etc/caddy/real.caddy "+sum(badSite))
			f.file(importer, caddyfile)
			r := releaseReport(t, f)
			var hit Hit
			for _, h := range r.Hits {
				if h.Kind == KindIncomplete && h.Path == PathReleaseSyntax {
					hit = h
				}
			}
			if hit == (Hit{}) {
				t.Fatalf("no hit: %v", r.Hits)
			}
			if got := r.ClassOf(hit); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
				t.Errorf("%+v: class %q, exit %d, notes %v", hit, got, r.ExitStatus(), r.Notes)
			}
		})
	}
}

var siteTargetBig = Hit{Kind: KindUnreadable, Path: "/etc/caddy/real.caddy", Detail: "file too large"}

// A file too large to parse is waived by its own path under /etc, by the
// hash of the whole of it, and not when a second name reaches it.
func TestImportWaiverOfAnUnreadableFile(t *testing.T) {
	big := strings.Repeat("a", maxEnvFile) + "\n"
	t.Run("one name", func(t *testing.T) {
		f := importLinkFixture(t, "unreadable /etc/caddy/real.caddy "+sum(big))
		f.file("etc/caddy/real.caddy", big)
		f.file(importer, "import /etc/caddy/real.caddy\n")
		r := releaseReport(t, f)
		if got := r.ClassOf(siteTargetBig); !slices.Contains(r.Hits, siteTargetBig) || got != ClassNotice {
			t.Errorf("class %q, hits %v, notes %v", got, r.Hits, r.Notes)
		}
	})
	for name, caddyfile := range map[string]string{
		"the trusted name first": "import /etc/caddy/real.caddy\nimport /srv/app/site.caddy\n",
		"the link first":         "import /srv/app/site.caddy\nimport /etc/caddy/real.caddy\n",
	} {
		t.Run("two names, "+name, func(t *testing.T) {
			f := importLinkFixture(t, "unreadable /etc/caddy/real.caddy "+sum(big))
			f.file("etc/caddy/real.caddy", big)
			f.file(importer, caddyfile)
			r := releaseReport(t, f)
			var hit Hit
			for _, h := range r.Hits {
				if h.Kind == KindUnreadable {
					hit = h
				}
			}
			if hit == (Hit{}) {
				t.Fatalf("no hit: %v", r.Hits)
			}
			if got := r.ClassOf(hit); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
				t.Errorf("%+v: class %q, exit %d, notes %v", hit, got, r.ExitStatus(), r.Notes)
			}
		})
	}
}
