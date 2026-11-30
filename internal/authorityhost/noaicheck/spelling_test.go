package noaicheck

import (
	"slices"
	"strings"
	"testing"
)

// Every path the check builds from another (a source name, a home's startup
// files, a relative Caddy import, a glob or a walk below a folder) is built
// from the spelling of its parent, and a name is read as the kernel reads it:
// a '..' after a link leaves the folder the link names, so a cleaned path
// would be another file than the one the shell or the manager opens. These
// tests are the cases in which a path cleaned or taken from a resolved folder
// named, and read, a file other than the one the login shell opens.

// badSite is a site file whose release syntax the check cannot read: a
// placeholder with a default that is never closed.
const badSite = "example.invalid {\n\theader X {$APP_PRIVATE_FRAGMENT:tail"

// hasHit reports whether the report holds h, and says what the report holds
// when it does not.
func hasHit(t *testing.T, r Report, h Hit) {
	t.Helper()
	if !slices.Contains(r.Hits, h) {
		t.Fatalf("no hit %+v in %v", h, r.Hits)
	}
}

func releaseReport(t *testing.T, f *fixture) Report {
	t.Helper()
	c := newChecker(f)
	within(t, func() {
		if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
			t.Fatal(err)
		}
	})
	return c.Report()
}

// A source name with a link before a '..' is read as the kernel reads it (the
// '..' leaves the folder the link names), and the hit names that spelling:
// the file the check reads is the file the login shell reads, never the file
// the cleaned path names.
func TestSourceNameWithALinkBeforeDotDotIsReadAsTheShellReadsIt(t *testing.T) {
	const spelled = "/usr/local/lnk/../../share/x.sh"
	plant := func(f *fixture, kernelFile string) {
		f.file("usr/share/x.sh", unresolvableSource) // the file the cleaned path names
		f.file("srv/share/x.sh", kernelFile)         // what the shell reads
		f.link("usr/local/lnk", "/srv/a/b")
		f.dir("srv/a/b")
		f.file("home/user/.profile", ". "+spelled+"\n")
	}
	t.Run("the file read holds a provider key", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, unresolvableSource+"export SEAT_API_KEY=x\n")
		r := newChecker(f).RunAll(nil)
		hasHit(t, r, Hit{Kind: KindEnv, Path: spelled, Detail: "SEAT_API_KEY"})
		if r.ExitStatus() != ExitAIFinding {
			t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
		}
	})
	t.Run("the file read is incomplete", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, unresolvableSource)
		r := newChecker(f).RunAll(nil)
		hasHit(t, r, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: spelled})
		if r.ExitStatus() != ExitAIFinding {
			t.Errorf("exit %d", r.ExitStatus())
		}
		if slices.Contains(r.Hits, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/usr/share/x.sh"}) {
			t.Errorf("the check read the cleaned path: %v", r.Hits)
		}
	})
}

// A name with an unclean part is read as spelled, and the hit names it so.
func TestUncleanSpellingIsReadAsSpelled(t *testing.T) {
	for _, spelled := range []string{"/usr/share//x.sh", "/usr/share/./x.sh", "/usr/share/y/../x.sh", "//usr/share/x.sh"} {
		t.Run(spelled, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("usr/share/x.sh", unresolvableSource)
			f.dir("usr/share/y")
			f.file("home/user/.profile", ". "+spelled+"\n")
			r := newChecker(f).RunAll(nil)
			hasHit(t, r, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: spelled})
			if r.ExitStatus() != ExitAIFinding {
				t.Errorf("exit %d", r.ExitStatus())
			}
		})
	}
}

// A relative import beside a file that was imported through a folder link is
// named from the importing file's own spelling, and the file is read.
func TestRelativeImportBelowALinkedFolderKeepsTheLink(t *testing.T) {
	f := cleanFixture(t)
	f.file(importer, "import /etc/sites/main.caddy\n")
	f.link("etc/sites", "/usr/share/sites")
	f.file("usr/share/sites/main.caddy", "import side.caddy\n")
	f.file("usr/share/sites/side.caddy", badSite)
	hasHit(t, releaseReport(t, f), Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/sites/side.caddy"})
}

// A relative import is named from the importing file's spelling, an unclean
// one included.
func TestRelativeImportKeepsAnUncleanSpellingOfItsFolder(t *testing.T) {
	f := cleanFixture(t)
	f.file(importer, "import /etc/sites/../sites/main.caddy\n")
	f.file("etc/sites/main.caddy", "import side.caddy\n")
	f.file("etc/sites/side.caddy", badSite)
	hasHit(t, releaseReport(t, f), Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/sites/../sites/side.caddy"})
}

// A home that is configured through a link keeps the link in the name of
// every startup file below it.
func TestConfiguredHomeThroughALinkKeepsTheLink(t *testing.T) {
	f := cleanFixture(t)
	f.file("etc/passwd", "root:x:0:0::/root:/bin/bash\nx:x:2000:2000::/etc/h:/bin/sh\n")
	f.link("etc/h", "/usr/share/hm")
	f.file("usr/share/hm/.profile", unresolvableSource)
	r := newChecker(f).RunAll(nil)
	hasHit(t, r, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/h/.profile"})
	if slices.Contains(r.Hits, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/usr/share/hm/.profile"}) {
		t.Errorf("a hit names the resolved home: %v", r.Hits)
	}
}

// The unit files of a home reached through a link, and the folders below it,
// are named from the home's spelling too.
func TestHomeFoldersAreKeptAsConfigured(t *testing.T) {
	f := cleanFixture(t)
	f.file("etc/passwd", "x:x:2000:2000::/etc/h/:/bin/sh\n")
	f.file("etc/h/.profile", "")
	c := f.checker(testLists())
	if got := c.homeFolders(); !slices.Contains(got, "etc/h/") {
		t.Errorf("homes %v: the configured spelling is kept, trailing slash and all", got)
	}
	var names []string
	for _, sf := range c.startup() {
		if strings.HasPrefix(sf.at, "/etc/h") {
			names = append(names, sf.at)
		}
	}
	if !slices.Contains(names, "/etc/h//.profile") {
		t.Errorf("startup names %v: an empty part of the home's spelling stays in the name", names)
	}
}

// Two homes that reach one folder, one of them through a link, are two
// names of its startup files whichever line of etc/passwd comes first: the
// profile is read by the login shell of each user, and the check reads it
// under each name.
func TestTwoHomesReachingOneFolderAreTwoNames(t *testing.T) {
	const direct, linked = "a:x:2000:2000::/etc/h:/bin/sh\n", "b:x:2001:2001::/var/l/h:/bin/sh\n"
	for name, passwd := range map[string]string{"direct first": direct + linked, "linked first": linked + direct} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/passwd", "root:x:0:0::/root:/bin/bash\n"+passwd)
			f.file("etc/h/.profile", unresolvableSource)
			f.link("var/l", "/etc")
			r := newChecker(f).RunAll(nil)
			for _, at := range []string{"/etc/h/.profile", "/var/l/h/.profile"} {
				hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: at}
				hasHit(t, r, hit)
			}
			if r.ExitStatus() != ExitAIFinding {
				t.Errorf("exit %d", r.ExitStatus())
			}
		})
	}
}

// A file a second home's profile sources by its home is named by that home's
// spelling too.
func TestTwoHomesSourceTheirOwnSpelling(t *testing.T) {
	f := cleanFixture(t)
	f.file("etc/passwd", "root:x:0:0::/root:/bin/bash\na:x:2000:2000::/etc/h:/bin/sh\nb:x:2001:2001::/var/l/h:/bin/sh\n")
	f.file("etc/h/.profile", ". ~/x.sh\n")
	f.file("etc/h/x.sh", unresolvableSource)
	f.link("var/l", "/etc")
	r := newChecker(f).RunAll(nil)
	for _, at := range []string{"/etc/h/x.sh", "/var/l/h/x.sh"} {
		hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: at}
		hasHit(t, r, hit)
	}
}

// An environment file a unit names through a link, and a file a Caddyfile
// imports through one, are read, and their hits name the path the unit or the
// Caddyfile reached them by.
func TestHitsOfAFileReachedThroughALinkNameThePathItWasReachedBy(t *testing.T) {
	t.Run("an environment file", func(t *testing.T) {
		f := cleanFixture(t)
		f.file("etc/app/real.env", "this is not a setting\n")
		f.link("srv/app/env", "/etc/app/real.env")
		f.file("usr/lib/systemd/system/app.service", "[Service]\nEnvironmentFile=/srv/app/env\n")
		f.link("etc/systemd/system/multi-user.target.wants/app.service", "/usr/lib/systemd/system/app.service")
		r := newChecker(f).RunAll(nil)
		hasHit(t, r, Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/srv/app/env"})
		if slices.Contains(r.Hits, Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/app/real.env"}) {
			t.Errorf("a hit names the link's target: %v", r.Hits)
		}
	})
	t.Run("an imported Caddyfile", func(t *testing.T) {
		f := cleanFixture(t)
		f.file(importer, "import /srv/app/site.caddy\n")
		f.file("etc/caddy/real.caddy", badSite)
		f.link("srv/app/site.caddy", "/etc/caddy/real.caddy")
		r := releaseReport(t, f)
		hasHit(t, r, Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/srv/app/site.caddy"})
	})
}
