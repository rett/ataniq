package noaicheck

import (
	"slices"
	"testing"
)

// A file the startup scan reads once is named once: the second name in the
// same place (no home, or the same home) does not add a startup entry (its
// hits are the first name's).
func TestStartupKeepsOneEntryForAFile(t *testing.T) {
	f := cleanFixture(t)
	f.file("usr/share/x/real.sh", unresolvableSource)
	f.link("etc/profile.d/x.sh", "/usr/share/x/real.sh")
	f.link("etc/profile.d/y.sh", "/usr/share/x/real.sh")
	c := newChecker(f)
	within(t, c.CheckEnv)
	var names []string
	for _, sf := range c.startup() {
		if sf.at == "/etc/profile.d/x.sh" || sf.at == "/etc/profile.d/y.sh" {
			names = append(names, sf.at)
		}
	}
	if len(names) != 1 || names[0] != "/etc/profile.d/x.sh" {
		t.Errorf("one entry for a file read once: %v", names)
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
	c := f.checker(testLists())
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
