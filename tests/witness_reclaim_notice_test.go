package tests

import (
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"ataniq/internal/authorityhost/noaicheck"
	"ataniq/internal/seatnotice"
)

// The witness pushes its notices through the seat's notifier: the two units,
// the guide and the phone's service worker must agree with each other and
// with the protocol's kinds. Each lives in a package that may not import the
// others, so the check is here.

const (
	wrnNotifyUnit  = "deploy/authority-host/notify/etc/systemd/system/ataniq-seat-notify.service"
	wrnWitnessUnit = "deploy/authority-host/witness/etc/systemd/system/ataniq-witness.service"
	wrnGuide       = "docs/authority-host-witness.md"
	wrnServiceJS   = "internal/seatapp/assets/sw.js"
)

func wrnRead(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// wrnKeys reads a unit's settings, section.key to its values in order;
// comments and blank lines are skipped.
func wrnKeys(text string) map[string][]string {
	keys := map[string][]string{}
	section := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "["):
			section = strings.Trim(line, "[]")
		default:
			if k, v, ok := strings.Cut(line, "="); ok {
				keys[section+"."+strings.TrimSpace(k)] = append(keys[section+"."+strings.TrimSpace(k)], strings.TrimSpace(v))
			}
		}
	}
	return keys
}

// wrnFlag is the value after flag in the words of an ExecStart.
func wrnFlag(words []string, flag string) string {
	for i := 0; i+1 < len(words); i++ {
		if words[i] == flag {
			return words[i+1]
		}
	}
	return ""
}

func TestWitnessReclaimNoticeDeploy(t *testing.T) {
	notifyText, witnessText := wrnRead(t, wrnNotifyUnit), wrnRead(t, wrnWitnessUnit)
	notify, witness := wrnKeys(notifyText), wrnKeys(witnessText)
	exec := notify["Service.ExecStart"]
	if len(exec) != 1 {
		t.Fatalf("the notifier's ExecStart %q", exec)
	}
	words := strings.Fields(exec[0])

	t.Run("NotifierServesWitnessUser", func(t *testing.T) {
		if wrnFlag(words, "--witness-notices") != "on" {
			t.Errorf("the notifier unit does not pass --witness-notices on: %q", words)
		}
		users := witness["Service.User"]
		if len(users) != 1 || users[0] == "" || wrnFlag(words, "--seat-user") == users[0] {
			t.Errorf("the notifier's --seat-user %q and the witness's User= %q", wrnFlag(words, "--seat-user"), users)
		}
		// No unit but the witness's names its account in an Exec line.
		for k, vs := range notify {
			if strings.HasPrefix(k, "Service.Exec") {
				for _, v := range vs {
					if strings.Contains(v, "ataniq-witness") {
						t.Errorf("the notifier's %s names the witness: %q", k, v)
					}
				}
			}
		}
		composed := strings.ReplaceAll(notifyText, "{release}", "/release")
		if !noaicheck.WitnessUnitSafe("etc/systemd/system/ataniq-seat-notify.service", composed, "/release") {
			t.Error("the no-AI check refuses the notifier unit")
		}
	})

	t.Run("WitnessJoinsNotifierGroup", func(t *testing.T) {
		groups := witness["Service.SupplementaryGroups"]
		if len(groups) != 1 || len(strings.Fields(groups[0])) != 1 {
			t.Fatalf("the witness's SupplementaryGroups %q, want one value", groups)
		}
		if g := notify["Service.Group"]; len(g) != 1 || g[0] != groups[0] {
			t.Errorf("the notifier's Group %q, the witness's supplementary group %q", g, groups[0])
		}
		// The socket's folder is the runtime folder, owned by the unit's
		// group, which the witness joins.
		if d := notify["Service.RuntimeDirectory"]; len(d) != 1 || !strings.HasPrefix(wrnFlag(words, "--socket"), "/run/"+d[0]+"/") {
			t.Errorf("the notifier's socket %q is not in its RuntimeDirectory %q", wrnFlag(words, "--socket"), d)
		}
		if m := notify["Service.RuntimeDirectoryMode"]; len(m) != 1 || m[0] != "0750" {
			t.Errorf("the notifier's RuntimeDirectoryMode %q", m)
		}
		composed := strings.ReplaceAll(witnessText, "{release}", "/release")
		if !noaicheck.WitnessUnitSafe(noaicheck.WitnessUnit, composed, "/release") {
			t.Error("the no-AI check refuses the shipped witness unit")
		}
	})

	t.Run("GuideNamesTheSocket", func(t *testing.T) {
		guide := wrnRead(t, wrnGuide)
		m := regexp.MustCompile(`"notice_socket": "([^"]*)"`).FindStringSubmatch(guide)
		if m == nil || m[1] != wrnFlag(words, "--socket") {
			t.Errorf("the guide's notice_socket %q, the notifier's --socket %q", m, wrnFlag(words, "--socket"))
		}
		folded := strings.Join(strings.Fields(guide), " ")
		if strings.Contains(folded, "No notice path ships with this release") {
			t.Error("the guide still says no notice path ships")
		}
		if !strings.Contains(folded, "### The pushed notice") {
			t.Error("the guide has no section on the pushed notice")
		}
	})

	t.Run("KindsMatchServiceWorker", func(t *testing.T) {
		js := wrnRead(t, wrnServiceJS)
		table := regexp.MustCompile(`(?s)var WITNESS_TEXTS = \[(.*?)\];`).FindStringSubmatch(js)
		if table == nil {
			t.Fatal("sw.js has no witness table")
		}
		var kinds, texts []string
		for _, m := range regexp.MustCompile(`\["([^"]*)", "([^"]*)"\]`).FindAllStringSubmatch(table[1], -1) {
			kinds, texts = append(kinds, m[1]), append(texts, m[2])
		}
		if strings.Join(kinds, ",") != strings.Join(seatnotice.WitnessKinds(), ",") {
			t.Errorf("sw.js's kinds %v, seatnotice's %v", kinds, seatnotice.WitnessKinds())
		}
		private := wrnPrivateWords()
		for i, text := range texts {
			if len(text) > 90 || strings.ContainsAny(text, "0123456789/.") {
				t.Errorf("the text of %s: %q", kinds[i], text)
			}
			for _, c := range text {
				if c < ' ' || c > '~' {
					t.Errorf("the text of %s is not printable ASCII: %q", kinds[i], text)
				}
			}
			for _, w := range private {
				if strings.Contains(strings.ToLower(text), strings.ToLower(w)) {
					t.Errorf("the text of %s holds a private name: %q", kinds[i], text)
				}
			}
		}
	})
}

// wrnPrivateWords are the names of this machine and its user, as the
// repository's other checks of private names take them.
func wrnPrivateWords() []string {
	var out []string
	if u, err := user.Current(); err == nil && len(u.Username) >= 3 && u.Username != "root" {
		out = append(out, u.Username)
	}
	if h, err := os.Hostname(); err == nil && len(h) >= 3 && h != "localhost" {
		out = append(out, h, strings.SplitN(h, ".", 2)[0])
	}
	return out
}
