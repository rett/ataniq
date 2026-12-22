package tests

import (
	"regexp"
	"strings"
	"testing"
)

// The parts of the configuration kit's README for a daemon folder from before
// control.pin and for the start after a reboot: what they name must be what the
// repository has (the units of dev.names and of the seat kit, the headings the
// links point to), and what they say about the actors must keep the guide's own.

// devLaunchKitReadmePart returns the text of a level-3 part of the README, up
// to the next heading, with its white space folded.
func devLaunchKitReadmePart(t *testing.T, heading string) string {
	t.Helper()
	readme := string(devLaunchKitRead(t, devLaunchKitReadme))
	_, rest, ok := strings.Cut(readme, "\n### "+heading+"\n")
	if !ok {
		t.Fatalf("the README has no part ### %s", heading)
	}
	if i := strings.Index(rest, "\n#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.Join(strings.Fields(rest), " ")
}

// devLaunchKitHeadingAnchor is the anchor a heading of a page gets.
func devLaunchKitHeadingAnchor(heading string) string {
	a := strings.ToLower(strings.TrimLeft(heading, "# "))
	a = regexp.MustCompile("[^a-z0-9 -]").ReplaceAllString(a, "")
	return strings.ReplaceAll(a, " ", "-")
}

func devLaunchKitReadmeRestoreAndReboot(t *testing.T) {
	names := devLaunchKitNameMap(t)
	seatKit := string(devLaunchKitRead(t, "qualification/devlaunch/seat-kit.sh"))

	restore := devLaunchKitReadmePart(t, "A daemon folder from before `control.pin`")
	for _, want := range []string{"can be neither deployed to nor adopted", "keep the old folder aside", "only the old `instance.key`",
		"`ataniqd init --restored --state-dir DIR`", "`ataniqd init --managed --state-dir DIR` to verify",
		"The authority stays and the incarnation changes", "the seat must be paired again", "step `pair`",
		"the lead types the root commands in the root shell the owner gives it", "each logged"} {
		if !strings.Contains(strings.ToLower(restore), strings.ToLower(want)) {
			t.Errorf("the restore part does not say: %s", want)
		}
	}
	// The links point at headings that exist, and the part does not repeat the
	// rules of the pages it points to.
	links := regexp.MustCompile(`\]\(\.\./\.\./(docs/[a-z-]+\.md)#([a-z0-9-]+)\)`).FindAllStringSubmatch(restore, -1)
	if len(links) != 2 {
		t.Fatalf("the restore part has %d links to the docs, want 2: %q", len(links), restore)
	}
	for _, l := range links {
		found := false
		for _, line := range strings.Split(string(devLaunchKitRead(t, l[1])), "\n") {
			if strings.HasPrefix(line, "#") && devLaunchKitHeadingAnchor(line) == l[2] {
				found = true
			}
		}
		if !found {
			t.Errorf("%s has no heading with the anchor #%s", l[1], l[2])
		}
	}
	for _, repeated := range []string{"0700", "leave-old-journal", "openat2", "symbolic link"} {
		if strings.Contains(restore, repeated) {
			t.Errorf("the restore part repeats %q from the pages it links", repeated)
		}
	}

	reboot := devLaunchKitReadmePart(t, "After a reboot")
	for _, want := range []string{"it has no unit", "It must run before the home", "network-online.target",
		"wait-online service is masked or disabled", "bind: cannot assign requested address", "Restart=no",
		"It is the owner's", "the kit prints no command for it", "root, lead", "the root shell the owner gives it", "each logged",
		"Every start still needs the seat decision"} {
		if !strings.Contains(reboot, want) {
			t.Errorf("the reboot part does not say: %s", want)
		}
	}
	units := []string{names["LAUNCHER_SOCKET"], names["HOME_UNIT"], names["DESK_SOCKET_UNIT"], names["ADMIN_SOCKET_UNIT"], names["DAEMON_UNIT"],
		"ataniq-dev-seat.service", "ataniq-dev-seat-front.socket"}
	for _, u := range units[5:] {
		if !strings.Contains(seatKit, "="+u+" # kit") {
			t.Errorf("the seat kit has no unit %s", u)
		}
	}
	at := 0
	for _, u := range units {
		i := strings.Index(reboot[at:], "`"+u+"`")
		if u == "" || i < 0 {
			t.Errorf("the reboot part does not name %q after the units before it", u)
			continue
		}
		at += i + len(u)
	}
	if i, j := strings.Index(reboot, "dev witness"), strings.Index(reboot, "launcher's socket"); i < 0 || j < 0 || i > j {
		t.Error("the reboot part does not put the dev witness before the launcher's socket and the home")
	}
}
