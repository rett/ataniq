package noaicheck

import (
	"slices"
	"strings"
	"testing"
)

// A waiver applies only to a hit whose path is the exact spelling the check
// followed to read the file. Every path the check builds from another (a
// source name, a home's startup files, a relative Caddy import, a glob or a
// walk below a folder) is built from the spelling of its parent, so a link
// or an unclean part of the parent stays in the child's name, and the lstat
// walk of the hit's path finds it. These tests are the cases in which a path
// cleaned or taken from a resolved folder named a trusted file instead of the
// one the shell or the manager opens.

// hasHit reports whether the report holds h, and says what the report holds
// when it does not.
func hasHit(t *testing.T, r Report, h Hit) {
	t.Helper()
	if !slices.Contains(r.Hits, h) {
		t.Fatalf("no hit %+v in %v", h, r.Hits)
	}
}

// A source name with a link before a '..' is read as the kernel reads it (the
// '..' leaves the folder the link names), and the hit names that spelling:
// the file the check reads is the file the login shell reads, and a line for
// the cleaned path, which is another file, does not apply to it.
func TestSourceNameWithALinkBeforeDotDotIsReadAsTheShellReadsIt(t *testing.T) {
	const spelled = "/usr/local/lnk/../../share/x.sh"
	plant := func(f *fixture, kernelFile string) {
		f.file("usr/share/x.sh", unresolvableSource) // the trusted file the cleaned path names
		f.file("srv/share/x.sh", kernelFile)         // what the shell reads
		f.link("usr/local/lnk", "/srv/a/b")
		f.dir("srv/a/b")
		f.file("home/user/.profile", ". "+spelled+"\n")
		f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/x.sh "+sum(unresolvableSource)+"\n")
	}
	t.Run("the file read holds a provider key", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, unresolvableSource+"export SEAT_API_KEY=x\n")
		r := newWaiverChecker(f).RunAll(nil)
		hasHit(t, r, Hit{Kind: KindEnv, Path: spelled, Detail: "SEAT_API_KEY"})
		if r.ExitStatus() != ExitAIFinding {
			t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
		}
	})
	t.Run("the file read is incomplete and its bytes are the waived ones", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, unresolvableSource)
		r := newWaiverChecker(f).RunAll(nil)
		hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: spelled}
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
			t.Errorf("class %q, exit %d, notes %v", got, r.ExitStatus(), r.Notes)
		}
		if slices.Contains(r.Hits, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/usr/share/x.sh"}) {
			t.Errorf("the check read the cleaned path: %v", r.Hits)
		}
	})
	t.Run("the same name with no link is waived", func(t *testing.T) {
		f := cleanFixture(t)
		f.file("usr/share/x.sh", unresolvableSource)
		f.file("home/user/.profile", ". /usr/share/x.sh\n")
		f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/x.sh "+sum(unresolvableSource)+"\n")
		r := newWaiverChecker(f).RunAll(nil)
		hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/usr/share/x.sh"}
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassNotice {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
}

// A name with an unclean part is read as spelled and is never waived, even
// where the cleaned path is a trusted file with a line of its own.
func TestUncleanSpellingIsNeverWaived(t *testing.T) {
	for _, spelled := range []string{"/usr/share//x.sh", "/usr/share/./x.sh", "/usr/share/y/../x.sh", "//usr/share/x.sh"} {
		t.Run(spelled, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("usr/share/x.sh", unresolvableSource)
			f.dir("usr/share/y")
			f.file("home/user/.profile", ". "+spelled+"\n")
			f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/x.sh "+sum(unresolvableSource)+"\n")
			r := newWaiverChecker(f).RunAll(nil)
			hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: spelled}
			hasHit(t, r, hit)
			if got := r.ClassOf(hit); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
				t.Errorf("class %q, exit %d", got, r.ExitStatus())
			}
		})
	}
}

// A relative import beside a file that was imported through a folder link is
// named from the importing file's own spelling: the link stays in its name,
// so no line waives it, whatever the resolved folder's file is called.
func TestRelativeImportBelowALinkedFolderKeepsTheLink(t *testing.T) {
	h := sum(badSite)
	plant := func(f *fixture, link bool) {
		f.file(importer, "import /etc/sites/main.caddy\n")
		if link {
			f.link("etc/sites", "/usr/share/sites")
		}
		dir := "usr/share/sites"
		if !link {
			dir = "etc/sites"
		}
		f.file(dir+"/main.caddy", "import side.caddy\n")
		f.file(dir+"/side.caddy", badSite)
		f.file(WaiverFolder+"/"+WaiverName, "release-syntax /usr/share/sites/side.caddy "+h+"\nrelease-syntax /etc/sites/side.caddy "+h+"\n")
	}
	t.Run("through a link", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, true)
		r := releaseReport(t, f)
		hit := Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/sites/side.caddy"}
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/sites/side.caddy")) {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
	t.Run("with no link it is waived", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, false)
		r := releaseReport(t, f)
		hit := Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/sites/side.caddy"}
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassNotice {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
}

// A relative import is named from the importing file's spelling, an unclean
// one included: nothing is waived at it.
func TestRelativeImportKeepsAnUncleanSpellingOfItsFolder(t *testing.T) {
	f := cleanFixture(t)
	f.file(importer, "import /etc/sites/../sites/main.caddy\n")
	f.file("etc/sites/main.caddy", "import side.caddy\n")
	f.file("etc/sites/side.caddy", badSite)
	f.file(WaiverFolder+"/"+WaiverName, "release-syntax /etc/sites/side.caddy "+sum(badSite)+"\n")
	r := releaseReport(t, f)
	hit := Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/etc/sites/../sites/side.caddy"}
	hasHit(t, r, hit)
	if got := r.ClassOf(hit); got != ClassFinding {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}

// A home that is configured through a link keeps the link in the name of
// every startup file below it: the profile of /etc/h is found through the
// link and is never waived, the same profile in a folder with no link is.
func TestConfiguredHomeThroughALinkKeepsTheLink(t *testing.T) {
	plant := func(f *fixture, link bool) {
		passwd := "x:x:2000:2000::/etc/h:/bin/sh\n"
		f.file("etc/passwd", "root:x:0:0::/root:/bin/bash\n"+passwd)
		dir := "etc/h"
		if link {
			dir = "usr/share/hm"
			f.link("etc/h", "/usr/share/hm")
		}
		f.file(dir+"/.profile", unresolvableSource)
		f.file(WaiverFolder+"/"+WaiverName, "env-source /usr/share/hm/.profile "+sum(unresolvableSource)+"\nenv-source /etc/h/.profile "+sum(unresolvableSource)+"\n")
	}
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/h/.profile"}
	t.Run("through a link", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, true)
		r := newWaiverChecker(f).RunAll(nil)
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/etc/h/.profile")) {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
		if slices.Contains(r.Hits, Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/usr/share/hm/.profile"}) {
			t.Errorf("a hit names the resolved home: %v", r.Hits)
		}
	})
	t.Run("with no link it is waived", func(t *testing.T) {
		f := cleanFixture(t)
		plant(f, false)
		r := newWaiverChecker(f).RunAll(nil)
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassNotice {
			t.Errorf("class %q, notes %v", got, r.Notes)
		}
	})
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
// profile is read by the login shell of each user, so the link of the
// second is on the way to it, and no waiver applies to either name.
func TestTwoHomesReachingOneFolderAreTwoNames(t *testing.T) {
	const direct, linked = "a:x:2000:2000::/etc/h:/bin/sh\n", "b:x:2001:2001::/var/l/h:/bin/sh\n"
	for name, passwd := range map[string]string{"direct first": direct + linked, "linked first": linked + direct} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/passwd", "root:x:0:0::/root:/bin/bash\n"+passwd)
			f.file("etc/h/.profile", unresolvableSource)
			f.link("var/l", "/etc")
			f.file(WaiverFolder+"/"+WaiverName, "env-source /etc/h/.profile "+sum(unresolvableSource)+"\n")
			r := newWaiverChecker(f).RunAll(nil)
			for _, at := range []string{"/etc/h/.profile", "/var/l/h/.profile"} {
				hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: at}
				hasHit(t, r, hit)
				if got := r.ClassOf(hit); got != ClassFinding {
					t.Errorf("%s: class %q, notes %v", at, got, r.Notes)
				}
			}
			if r.ExitStatus() != ExitAIFinding || !contains(r.Notes, refusal(WhyTwoNames, "/etc/h/.profile")) {
				t.Errorf("exit %d, notes %v", r.ExitStatus(), r.Notes)
			}
		})
	}
}

// A file a second home's profile sources by its home is named by that home's
// spelling too: the link of the second home is on the way to it.
func TestTwoHomesSourceTheirOwnSpelling(t *testing.T) {
	f := cleanFixture(t)
	f.file("etc/passwd", "root:x:0:0::/root:/bin/bash\na:x:2000:2000::/etc/h:/bin/sh\nb:x:2001:2001::/var/l/h:/bin/sh\n")
	f.file("etc/h/.profile", ". ~/x.sh\n")
	f.file("etc/h/x.sh", unresolvableSource)
	f.link("var/l", "/etc")
	f.file(WaiverFolder+"/"+WaiverName, "env-source /etc/h/x.sh "+sum(unresolvableSource)+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	for _, at := range []string{"/etc/h/x.sh", "/var/l/h/x.sh"} {
		hit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: at}
		hasHit(t, r, hit)
		if got := r.ClassOf(hit); got != ClassFinding {
			t.Errorf("%s: class %q, notes %v", at, got, r.Notes)
		}
	}
}
