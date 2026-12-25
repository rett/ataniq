package tests

// The agent rule of deploy/ai-host/ap14-level1.sh in the instruction files.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAiHostAP14AgentRule(t *testing.T) {
	requireInstructionImport(t, instructionEntry)
	row := instructionRow(t, "deploy/ai-host/ap14-level1.sh")
	requireAgentModeDeclaration(t, row, "`--self-test` only, unprivileged")
	requirePhrases(t, row, "Go tests", "run `--check` only where its arguments are refused",
		"The self-test reads fixtures in place and writes nothing. Go tests use temporary fixtures", "where its arguments are refused. Neither runs sudo.",
		"Owner by hand as root", "read-only check",
		"--fixtures DIR --user NAME", "--register-tree DIR", "AI host sitting A", "runs `sudo -n -l -U NAME` as root and judges only the listing sudo prints",
		"It checks the root-owned standing-grants register `/etc/ataniq/grants` by stat rules alone",
		"makes every change by hand", "`./tests/ -run AiHost`", "(deploy/ai-host/README.md)")
	forbidPhrases(t, row, "--apply", "--verify", "--dry", "writes a sudoers drop-in")
	readme, err := os.ReadFile(filepath.Join(root(t), ap14Dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	flat := ahFlat(string(readme))
	for _, want := range []string{
		"/bin/sh /root/ap14-new/ap14-level1.sh --check --user NAME", "sh deploy/ai-host/ap14-level1.sh --self-test",
		"It changes nothing.", "never an edit command",
		"mkdir -m 0700 /root/ap14-new", "install -m 0500 /PATH/TO/CHECKOUT/deploy/ai-host/ap14-level1.sh /root/ap14-new/ap14-level1.sh",
		"never copy the checkout's tree", "/usr/sbin:/usr/bin:/sbin:/bin",
		// The owner's own changes, with their exact steps.
		"visudo -f /etc/sudoers.d/zz-ap14-level1-NAME", "Defaults:NAME timestamp_timeout=0", "visudo -c",
		"remove the NOPASSWD: tag (or change it to PASSWD:), and keep one password-asked grant for you",
		"never delete a rule because of this check",
		"mkdir -m 0755 /etc/ataniq/grants",
		"install -m 0644 -o root -g root /root/GRANT.txt /etc/ataniq/grants/.GRANT.new",
		"Never change the owner or the mode of an entry",
		"rename the new file over the old name, which retires the old file",
		// The check's verdicts.
		"a run with a stop is never clean (exit 3)", "--other-root-login", "Exit status",
		// Verification: the check again, and the owner's test with its limit.
		"sudo -k; sudo -n true", "sudo: a password is required",
		"the test shows only that sudo asks for a password", "Under targetpw, rootpw or runaspw it is another account's",
		// The known limit, and what closes it.
		"This is a known limit of level 1; only a separate account, AP14 level 2, closes it.",
		"## Other routes to root (by hand)",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("the README does not say %q", want)
		}
	}
	for _, bad := range []string{"--apply", "--dry", "--verify", "--confirm", "MOVED", "backup-", "cp -R", "/run/ap14-level1.lock", "ln "} {
		if strings.Contains(string(readme), bad) {
			t.Errorf("the README still says %q", bad)
		}
	}
}

// A register folder is repaired in place, never moved or replaced: / and
// /etc hold the whole system, and write access to a folder is checked at
// each operation. Only a link or a non-folder in place of /etc/ataniq or
// /etc/ataniq/grants is removed and created again. The one chown and chmod
// of the README are in that paragraph, on a folder; an entry is still
// written fresh and renamed into place.
func TestAiHostAP14RegisterFolderInPlace(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ap14Dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	step5 := ap14ReadmeSection(t, readme, "### 5. Create the register by hand", "### 6. Check again, and test by hand")
	_, folder, ok := strings.Cut(step5, "Repairing a folder.")
	if !ok {
		t.Fatalf("step 5 has no paragraph on repairing a folder:\n%s", step5)
	}
	for _, want := range []string{
		"Never move or replace a folder",
		"write access to a folder is checked at each operation",
		"The rule of a fresh file renamed into place is for entries, regular files, which can have an open writer.",
		"For / and /etc, as root, set the owner and the mode in place",
		"chown root:root /etc chmod go-w /etc",
		"/etc/ataniq and /etc/ataniq/grants are set the same way, in place, when they are folders.",
		"Only when one of them is a link or not a folder: remove that link or file",
		"read every entry of the register again",
	} {
		if !strings.Contains(folder, want) {
			t.Errorf("the folder repair does not say %q", want)
		}
	}
	flat := ahFlat(readme)
	if strings.Count(flat, "chown ") != 1 || strings.Count(flat, "chmod go-w") != 1 || !strings.Contains(folder, "chown root:root") {
		t.Error("the README changes an owner or a mode outside the folder repair")
	}
	for _, bad := range []string{"replaced the same way", "make a new folder as root beside it", "move the old folder", "rename the new one into its place"} {
		if strings.Contains(flat, bad) {
			t.Errorf("the README still says %q of a folder", bad)
		}
	}
	// The owner's step the check prints says the same.
	ap14Unprivileged(t)
	out, code := ap14Report(t, ap14Case(t, map[string]string{"register.txt": "d 0 755 /\nd 0 775 /etc\nd 0 755 /etc/ataniq\nd 0 755 /etc/ataniq/grants\n"}))
	if code != 1 {
		t.Errorf("exit %d, want 1\n%s", code, out)
	}
	ap14Has(t, out, "finding: register-folder: /etc is writable by its group or by others (mode 775)\n",
		"Never move or replace a folder, / and /etc above all", "write access to a folder is checked at each operation",
		"take write access away from group and others, in place",
		"Only when /etc/ataniq or /etc/ataniq/grants is a link or not a folder, remove that link or file and create the folder as root, mode 0755.")
	ap14Lacks(t, out, "put it in place of the old one", "make a new folder")
}

// ap14ReadmeSection returns the README's text from the heading start to the
// next heading next, flattened as ahFlat does.
func ap14ReadmeSection(t *testing.T, readme, start, next string) string {
	t.Helper()
	i := strings.Index(readme, "\n"+start+"\n")
	if i < 0 {
		t.Fatalf("the README has no heading %q", start)
	}
	rest := readme[i+1:]
	j := strings.Index(rest, "\n"+next+"\n")
	if j < 0 {
		t.Fatalf("the README has no heading %q after %q", next, start)
	}
	return ahFlat(rest[:j])
}

// The guard against a lockout: before NOPASSWD goes, the owner reads the
// user's password state in the root shell, sets a password or keeps
// NOPASSWD when there is none, and keeps the root shell open until sudo has
// asked for that password once in a session agents cannot reach. The README
// says it in "Before you start" and again in step 3, before the tag is
// removed; the script cannot see it, so the README is the guard.
func TestAiHostAP14PasswordGuard(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ap14Dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	guard := []string{
		"In the root shell, passwd -S NAME must show P in its second field.",
		"L, LK or NP there mean the user has no usable password: set one first with passwd NAME, or do not remove NOPASSWD until root can log in another way.",
		"Keep the root shell open until sudo has been used once with that password, in a session agents cannot reach.",
	}
	before := ap14ReadmeSection(t, readme, "## Before you start", "## Steps")
	step3 := ap14ReadmeSection(t, readme, "### 3. Make the edits by hand", "### 4. Write the drop-in by hand")
	for _, want := range guard {
		if !strings.Contains(before, want) {
			t.Errorf("Before you start does not say %q", want)
		}
	}
	step3Guard := append([]string{"Before you remove a NOPASSWD: tag, read the user's password state in the root shell: passwd -S NAME must show P in its second field."}, guard[1:]...)
	for _, want := range step3Guard {
		if !strings.Contains(step3, want) {
			t.Errorf("step 3 does not say %q", want)
		}
	}
	// In step 3 the guard comes before the edit that removes the tag.
	if g, e := strings.Index(step3, "passwd -S NAME"), strings.Index(step3, "remove the NOPASSWD: tag"); g < 0 || e < 0 || g > e {
		t.Errorf("step 3 does not read the password state before it removes the tag:\n%s", step3)
	}
}
