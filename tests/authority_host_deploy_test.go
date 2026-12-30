package tests

// The checks of the authority host's deploy guides, run by
// TestAuthorityHostDeployScripts and the tests below: the manual (DEPLOY.md),
// the README, the outward keys page, the boot unit, and the agreement between
// the manual and the pull helper (share/ah-fetch). A release is pulled by the
// owner on the authority host; no script pushes one, and no test here reaches
// a host.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	// ahSSHOpts are the ssh options the outward keys page gives git for a push:
	// no ssh configuration file, the checked agent's key only, no key file,
	// public-key authentication only, no proxy, no shared connection, no agent
	// forwarded further, only the host key the owner's known-hosts file names.
	ahSSHOpts = "-F /dev/null -o BatchMode=yes -o IdentityFile=none -o IdentitiesOnly=no -o IdentityAgent=SSH_AUTH_SOCK -o PreferredAuthentications=publickey -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -o GSSAPIAuthentication=no -o HostbasedAuthentication=no -o PKCS11Provider=none -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null"

	// ahRetiredScript is the push driver that was removed; its name is built
	// here so that no file but the checks of its removal could name it.
	ahRetiredScript = "deploy" + ".sh"

	// ahFetchScript is the pull helper the manual and the README describe.
	ahFetchScript = "deploy/authority-host/share/ah-fetch"

	// ahTrustSentence is the one sentence that says the bootstrap is trust on
	// first use, word for word wherever it applies; ahSecondBuilderSentence is
	// the one that puts a second builder's archive digest right before the
	// first root run, as a strong recommendation that does not block.
	ahTrustSentence         = "The bootstrap is trust on first use: the files it installs come from the AI host, and nothing independent of the AI host has vouched for them yet."
	ahSecondBuilderSentence = "compare a second builder's digests with the ones your build printed: this is a strong recommendation, and it does not block."
	// ahOutsideSentence follows the trust sentence in step 2, once: the first
	// install is outside what the pull guarantees, and the guarantees start
	// with the helper's first fetch, the baseline's included.
	ahOutsideSentence = "The first install is therefore outside the pull's guarantees: root reads and runs these files before any signature of yours exists, so nothing the pull promises about fetched bytes holds for them, and those promises start with the helper's first fetch (sudo ah-fetch --fetch-only ID for the baseline of step 3, or sudo ah-fetch --second-builder-digest HEX ID), run by the switch and the helper this step installs: after this step nothing is fetched from the AI host but through the helper."
)

// ahFlat joins the lines of a Markdown text into one and drops the code marks.
func ahFlat(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ")
}

// testAuthorityHostDeployDoc checks the manual: its links resolve and it names
// the steps, the scripts' flags and the owner-only items.
func testAuthorityHostDeployDoc(t *testing.T) {
	path := filepath.Join(root(t), "deploy/authority-host/DEPLOY.md")
	if err := checkDoc(root(t), path); err != nil {
		t.Error(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CGO_ENABLED=0", "ah-release build", "host-bootstrap.sh --dry", "host-bootstrap.sh --apply",
		"--switch-sha256", "--link-caddy", "sudo ah-fetch ID", "ah-fetch --self-test",
		"ah-switch status", "/healthz", "--rollback-to previous", "Owner-only items", "signers file",
		"When a step fails", "The export folder on the AI host", "The fetch key, the known host and fetch.conf",
		"The signing key", "Removing the deploying account of an older host", "OLD-DEPLOY-USER",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("DEPLOY.md does not mention %q", want)
		}
	}
	flat := ahFlat(string(data))
	// The push path is gone: nothing of it may stay in the manual.
	for _, gone := range []string{
		ahRetiredScript, "DEPLOYUSER", "AUTHORITY_HOST_SSH", "AUTHORITY_HOST_KNOWN_HOSTS", "AUTHORITY_HOST_PORT",
		"ForwardAgent", "ssh-add", "rsync", "~/incoming", "NOPASSWD", "Who may switch", "The deploy key", "--incoming-base",
		"--confirm", "--skip-check",
	} {
		if strings.Contains(flat, gone) {
			t.Errorf("DEPLOY.md still says %q, which belongs to the retired push", gone)
		}
	}
	// No hand pull path: the helper is installed by hand once and then
	// always used, so none of the steps it runs is written out for hand use.
	for _, gone := range []string{
		"mount -t tmpfs", "runuser", "ah-pull", "get -R -p", "ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR > /root/ai-host.key 2>/dev/null",
		"ah-switch --dry --from \"$S\"", "ah-switch --from \"$S\"", "cp -R -P --preserve=mode",
	} {
		if strings.Contains(flat, gone) {
			t.Errorf("DEPLOY.md writes out a hand pull step: %q", gone)
		}
	}
	// The manual says that nobody but the owner switches.
	for _, want := range []string{
		"A release is not pushed to the host: the owner pulls it, in his own session on the host.",
		"there is no deploying user and no sudo rule for the switch",
		"every ah-switch verb runs in the owner's own session",
		"The signature says that the holder of the signing key and its passphrase, in a root session on the authority host, approved exactly these sums",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	// The baseline's default-deny warning is for a missing active base chain
	// of type filter with policy drop, and only the first rule of a chain is
	// read.
	for _, want := range []string{
		"no active base chain of type filter with policy drop",
		"It reads only the first rule of such a chain: a first rule that is an unconditional accept makes the chain not count, while later accepts and jumps are not read",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	if strings.Contains(flat, "runs no command there") {
		t.Error("DEPLOY.md says --dry runs no command on the host, right after the remote rsync it starts")
	}
	if strings.Contains(flat, "never call ssh") || strings.Contains(flat, "never calls ssh") {
		t.Error("DEPLOY.md says that a dry run never calls ssh")
	}
	for _, want := range []string{
		"Removing the deploying account of an older host",
		"getent passwd OLD-DEPLOY-USER",
		"grep -rl ah-switch /etc/sudoers /etc/sudoers.d",
		"visudo -c",
		"userdel OLD-DEPLOY-USER",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	// The first deploy: the shipped release restarts caddy in the switch and
	// needs /healthz from it, so the Caddyfile link comes before the first
	// switch (step 2, not after step 4), and the reported outcome is
	// acknowledged from the owner's session before a later different switch
	// or rollback, which the switch refuses while an outcome is owed.
	section := func(from, to string) string {
		i := strings.Index(flat, from)
		j := strings.Index(flat, to)
		if i < 0 || j < i {
			t.Fatalf("DEPLOY.md lacks the sections %q to %q in order", from, to)
		}
		return flat[i:j]
	}
	if !strings.Contains(section("### 2.", "### 3."), "Link the Caddyfile before the first switch") {
		t.Error("DEPLOY.md step 2 does not put the Caddyfile link before the first switch")
	}
	if strings.Contains(flat, "Do not use it before the first switch") || strings.Contains(flat, "link it now") {
		t.Error("DEPLOY.md still has the Caddyfile linked after the first switch")
	}
	if !strings.Contains(section("### 5.", "### 6."), "ah-switch ack --txn TXN --asked") {
		t.Error("DEPLOY.md step 5 does not acknowledge the outcome from the owner's session")
	}
	if !strings.Contains(flat, "copies the --txn value from ah-switch status after reading the outcome, never from a script") {
		t.Error("DEPLOY.md does not say that the owner copies the ack's --txn from status, never from a script")
	}
	rollback := section("### 6.", "## Owner-only items")
	if ack, back := strings.Index(rollback, "ah-switch ack --txn TXN --asked"), strings.Index(rollback, "--rollback-to previous"); ack < 0 || back < 0 || ack > back {
		t.Error("DEPLOY.md step 6 does not acknowledge the outcome before the rollback")
	}
	t.Run("bootstrap copies are root's own", func(t *testing.T) { testAuthorityHostRootCopies(t, section) })
	t.Run("pull", func(t *testing.T) { testAuthorityHostPull(t, flat, section) })
	t.Run("first deploy", func(t *testing.T) { testAuthorityHostFirstDeploy(t, string(data), section) })
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasSuffix(strings.TrimSpace(line), "NOPASSWD: /usr/local/sbin/ah-switch") {
			t.Errorf("DEPLOY.md grants the whole switch program: %s", line)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ahFlat(string(readme)), "inhibit-clear, ack and recover run only from the owner's own root session") {
		t.Error("README.md does not say that inhibit-clear, ack and recover are the owner's own")
	}
	if strings.Contains(ahFlat(string(readme)), "Run the request once more to do it again") {
		t.Error("README.md still says a retry does the request again, though it only reports the owed outcome until the owner's ack")
	}
	if !strings.Contains(ahFlat(string(readme)), "until then a retry only reports") {
		t.Error("README.md does not say that a retry only reports the owed outcome until the ack")
	}
	// The no-AI check's package allowlist, exit statuses, the boot rule and the
	// owner's waiver, as the README says them.
	rf := ahFlat(string(readme))
	for _, want := range []string{
		"share/packages.allow ships empty and stays so: it is not a policy the check needs filled.",
		"packages.allow: empty on purpose, and never filled from a baseline: the owner's rule is that the authority host has no package allowlist, so an unlisted package is a note, and forbidden-packages.list is the package control. An empty list never makes a check fail, --require-policy included.",
		"An empty packages.allow is the rule: it is only NOTE packages not enforced, in every phase and also with --require-policy.",
		"(an empty packages.allow is not one: it stays empty by rule)",
		"An empty packages.allow is a NOTE in every case and does not make the run incomplete.",
		"An empty packages.allow is not an unenforced policy.",
		"--packages is optional: the package allowlist is empty by rule",
		"**Packages.** Not collected: the list stays empty.",
		"The allowlist packages.allow stays empty by rule, so the check prints NOTE packages not enforced and any other package is only that note.",
		"The prevention is that nobody logs in and the egress filter; the package allowlist is empty by rule and is no control.",
		"What remains for it is forbidden-packages.list (a package that installs it) and the egress filter.",
	} {
		if !strings.Contains(rf, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	// No statement says that the package allowlist is a control, is filled from
	// the baseline, or that an empty one is a hit.
	for _, gone := range []string{
		"the package allowlist cover", "left to the package allowlist", "with --require-policy any of the three empty is a hit",
		"an empty packages.allow is a hit", "units.allow, packages.allow or ports.allow", "from the four files", "with the four files replaced",
		// The location rule is withdrawn: a deferred source and a root-only place
		// are findings like any other incomplete result.
		"stops a boot's decisions only when a non-root actor could have caused it",
		"a place whose every file and folder is owned by root",
		"which a non-root actor could have caused", "the line NOTE deferred-source <file>, which is not a hit",
		// There are no waivers and no notices: the owner's ruling of 2026-11-29.
		"Waiving an incomplete result", "noaicheck-waivers", "NOTICE incomplete", "NOTICE kind",
		"3 hits, and none of them a finding", "a status of 3 is a notice", "Exit status 3 (notices and notes only)",
		"ok with n notice(s)", "reported only notices", "incomplete: true", "unless the owner waived", "the owner's waiver",
		"waivable", "waiver of a root-owned", "NOTE waiver not applied",
	} {
		if strings.Contains(rf, gone) {
			t.Errorf("README.md still says %q", gone)
		}
	}
	// The no-AI check's exit statuses and the boot rule: any finding stops
	// decisions at boot and fails a switch, every incomplete result is a
	// finding, and nothing waives one.
	for _, want := range []string{
		"Exit status: 0 clean (notes allowed); 1 any finding, every incomplete result included",
		"There is no other status.",
		"fail on anything but 0",
		"#### Boot requalification",
		"Any finding stops decisions at boot.",
		"every incomplete result",
		"There are no waivers**: the owner fixes the cause of a finding",
		"The one thing that is no finding is an installed package that is not in a filled packages.allow",
		"A forward switch, a rollback and a settling fail on a finding exactly as boot does, and pass a note.",
		"There is nothing else: no waiver, no notice, no other exit status.",
		"Every hit is a finding, and the exit status is 1, unless it is a **note**",
		"A source in a function body in a startup file that the check cannot resolve is HIT incomplete env-source FILE too.",
		"Where a file lies, and who owns it, makes no incomplete result a lesser one",
		"The order is part of the check. The direct AI tests run first, each to completion and on a budget of its own, before any open-ended walk",
		"The test for a binary is a lookup: in each of those folders the check asks for each name by name and never lists the folder",
		"it adds HIT incomplete budget LIMIT to the hits, and the report still lists what the direct tests found.",
		"HIT incomplete caddy-import-depth <file>",
		"HIT incomplete env-xdg <file> for the file that gives it",
		"a value with *, ?, [, a space, a tab or a newline in it is one the check cannot resolve a source below, and the file that gives it gets the hit, never a root file that sources below it",
		"An incomplete result is a finding wherever it is, and nothing accepts one.",
		"The check is a **tripwire** for the owner's own mistakes and for drift. It does not stop a local account that wants to hide a tool.",
		"### After a package update, before a reboot",
		"run the boot check dry after the update and before the reboot",
		"--phase post --root / --release \"$rel\" --require-policy --nft-listing \"$d/nft-ruleset\"",
		"0: reboot.",
		"Fix the cause of every finding",
		"do not reboot until the check exits 0",
	} {
		if !strings.Contains(rf, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	for _, want := range []string{
		"ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub",
		"Host key verification failed.",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	// No home folder of anyone is named.
	for _, home := range []string{"/home/", "/Users/"} {
		if strings.Contains(string(data), home) {
			t.Errorf("DEPLOY.md names a home folder: %s", home)
		}
	}
}

// testAuthorityHostRootCopies checks that the manual never has root read,
// judge or run a file where the AI host could change it: the three files of the
// first install are fetched into a new root-only folder, their hashes are
// compared with the ones typed from the build host, and only the copies run,
// even for --dry. The baseline procedure does the same for the release's
// checker.
func testAuthorityHostRootCopies(t *testing.T, section func(from, to string) string) {
	step1 := section("### 1.", "### 2.")
	if !strings.Contains(step1, "sha256sum build/authority-host/ah-switch deploy/authority-host/bootstrap/host-bootstrap.sh deploy/authority-host/share/ah-fetch") {
		t.Error("DEPLOY.md step 1 does not record a hash of the bootstrap script and the pull helper as well as of the switch")
	}
	step2 := section("### 2.", "### 3.")
	mk := strings.Index(step2, "mkdir -m 0700 /root/ah-bootstrap")
	cp := strings.Index(step2, "cp OWNER-HOME/ah-bootstrap-in/host-bootstrap.sh")
	sum := strings.Index(step2, "sha256sum /root/ah-bootstrap/host-bootstrap.sh /root/ah-bootstrap/ah-switch /root/ah-bootstrap/ah-fetch")
	dry := strings.Index(step2, "sh /root/ah-bootstrap/host-bootstrap.sh --dry")
	if mk < 0 || cp < mk || sum < cp || dry < sum {
		t.Errorf("DEPLOY.md step 2 does not fetch into a new root-only folder, hash the copies, then run them (positions %d %d %d %d)", mk, cp, sum, dry)
	}
	for _, bad := range []string{"read the script, copy both files", "sh /root/host-bootstrap.sh", "--switch-bin /root/ah-switch", "/incoming/"} {
		if strings.Contains(step2, bad) {
			t.Errorf("DEPLOY.md step 2 still has %q", bad)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	rf := ahFlat(string(readme))
	i := strings.Index(rf, "### Filling the allowlists")
	j := strings.Index(rf, "### The source tree of the first release")
	if i < 0 || j < i {
		t.Fatal("README.md lacks the section Filling the allowlists")
	}
	fill := rf[i:j]
	// The unfilled release comes through the helper's gated fetch, which
	// keeps a root-owned archive, and that archive is staged: never the
	// owner's own sftp (claim C3 holds for the baseline too).
	fetchOnly := strings.Index(fill, "sudo ah-fetch --fetch-only ID")
	stage := strings.Index(fill, "ah-switch stage ID --from /var/lib/ah-fetch/ID.tar")
	hash := strings.Index(fill, "sha256sum RELEASE/SHA256SUMS")
	verify := strings.Index(fill, "sha256sum -c SHA256SUMS")
	run := strings.Index(fill, "sudo RELEASE/bin/ah-noaicheck")
	if fetchOnly < 0 || stage < fetchOnly || hash < stage || verify < hash || run < verify {
		t.Errorf("README.md baseline does not fetch with ah-fetch --fetch-only, stage that archive and verify the stage before running its checker (positions %d %d %d %d %d)", fetchOnly, stage, hash, verify, run)
	}
	for _, bad := range []string{"as your own unprivileged account", "/root/ah-baseline", "own unprivileged account, never as root, then, as root, copy it"} {
		if strings.Contains(fill, bad) {
			t.Errorf("README.md baseline still has %q: the archive comes through ah-fetch --fetch-only", bad)
		}
	}
	for _, want := range []string{"never with your own sftp", "it keeps root's copy as /var/lib/ah-fetch/ID.tar, root's alone"} {
		if !strings.Contains(fill, want) {
			t.Errorf("README.md baseline does not say %q", want)
		}
	}
	// The signed stage of the baseline is dropped once its checker ran.
	if drop := strings.LastIndex(fill, "Once units.txt is written, drop the signed stage and its archive, sudo ah-fetch --drop ID"); drop < run {
		t.Errorf("README.md baseline does not drop the signed stage after its checker ran (positions %d %d)", run, drop)
	}
	if !strings.Contains(section("### 3.", "### 4."), "fetch that release with sudo ah-fetch --fetch-only ID, the gated fetch of a pull that stops at a root-owned archive") {
		t.Error("DEPLOY.md step 3 does not fetch the baseline's release with ah-fetch --fetch-only")
	}
	if !strings.Contains(section("## When a step fails", "A release that was imported stays"), "its unfilled release comes through sudo ah-fetch --fetch-only ID, never through your own sftp") {
		t.Error("DEPLOY.md's firewall row does not fetch the new baseline's release with ah-fetch --fetch-only")
	}
	// The checker runs as root, so the owner's signature on the stage's sums
	// verifies first (claim C1 of the pull): sign with the owner's key,
	// verify against allowed_signers as release-signer in the release
	// namespace, stop on failure, and only then run the checker of that same
	// stage, once.
	sign := strings.Index(fill, "ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release RELEASE/SHA256SUMS")
	sigOK := strings.Index(fill, "ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s RELEASE/SHA256SUMS.sig < RELEASE/SHA256SUMS")
	good := strings.Index(fill, `The verify must say Good "authority-host-release" signature for release-signer. If it does not, stop: run nothing of RELEASE`)
	same := strings.Index(fill, "Only then run the checker from that same root-owned stage, RELEASE")
	if sign < verify || sigOK < sign || good < sigOK || same < good || run < same {
		t.Errorf("README.md baseline does not sign and verify the stage's sums, stop on failure, then run the checker of that stage (positions %d %d %d %d %d %d)", verify, sign, sigOK, good, same, run)
	}
	if n := strings.Count(fill, "RELEASE/bin/"); n != 1 {
		t.Errorf("README.md baseline names a program of RELEASE %d times, want only the one checker run after the signature", n)
	}
}

// testAuthorityHostFirstDeploy checks the first-deploy procedure against what
// the shipped release does: caddy listens on port 80 and is restarted by the
// switch, whose check after the reload refuses a listener ports.allow does
// not name; the baseline is taken with caddy stopped; and a failure of that
// check happens after the activation, not before anything changed.
func testAuthorityHostFirstDeploy(t *testing.T, data string, section func(from, to string) string) {
	caddyfile, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/etc/caddy/Caddyfile"))
	if err != nil || !strings.Contains(string(caddyfile), "\n:80 {") {
		t.Fatalf("the shipped Caddyfile no longer serves :80 (%v): revisit the first-deploy ports", err)
	}
	if !strings.Contains(section("### 3.", "### 4."), "add the line 80 to ports.txt") {
		t.Error("DEPLOY.md step 3 does not add port 80 to the collected ports before the baseline")
	}
	for _, flag := range []string{"--dry", "--apply"} {
		found := false
		for _, line := range strings.Split(data, "\n") {
			if strings.Contains(line, "host-bootstrap.sh "+flag+" ") && strings.Contains(line, "--switch-bin") {
				found = true
				if !strings.Contains(line, "--link-caddy") {
					t.Errorf("DEPLOY.md's bootstrap command %q lacks --link-caddy: %s", flag, line)
				}
			}
		}
		if !found {
			t.Errorf("DEPLOY.md has no bootstrap command with %s", flag)
		}
	}
	var post, hit string
	for _, line := range strings.Split(data, "\n") {
		switch {
		case strings.HasPrefix(line, "| Switch |") && strings.Contains(line, "postcheck"):
			post = line
		case strings.HasPrefix(line, "| Switch |") && strings.Contains(line, "(`HIT` lines"):
			hit = line
		}
	}
	if post == "" {
		t.Fatal("DEPLOY.md has no troubleshooting row for a failed post-activation check")
	}
	flatPost := ahFlat(post)
	if strings.Contains(flatPost, "Nothing was changed") {
		t.Error("DEPLOY.md says nothing was changed after a post-activation check failed")
	}
	for _, want := range []string{"already activated", "ah-switch status", "sha256sum -c SHA256SUMS", "ah-noaicheck --phase post", "--nft-listing", "higher counter"} {
		if !strings.Contains(flatPost, want) {
			t.Errorf("the post-check troubleshooting row does not say %q", want)
		}
	}
	if !strings.Contains(hit, "before activation") {
		t.Error("the HIT troubleshooting row does not say it is about the check before activation")
	}
}

var (
	// ahUserAtHost finds a USER@HOST word; ahDottedQuad an IPv4 address.
	ahUserAtHost = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
	ahDottedQuad = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)
	// ahPlaceholderHost is a host written as a placeholder: capitals,
	// digits and hyphens, such as AUTHORITY-HOST or GIT-HOST.
	ahPlaceholderHost = regexp.MustCompile(`^[A-Z][A-Z0-9-]*$`)
)

// ahPlaceholdersOnly checks that a text about keys names no real login, host,
// address or home folder: every USER@HOST has a placeholder host (or is the
// name of the FIDO2 key type), every address is in a documentation range, and
// no home folder is named.
func ahPlaceholdersOnly(t *testing.T, name, text string) {
	t.Helper()
	for _, m := range ahUserAtHost.FindAllString(text, -1) {
		host := m[strings.LastIndex(m, "@")+1:]
		if m != "sk-ssh-ed25519@openssh.com" && !ahPlaceholderHost.MatchString(host) {
			t.Errorf("%s names a login that is not a placeholder: %q", name, m)
		}
	}
	for _, m := range ahDottedQuad.FindAllString(text, -1) {
		if !strings.HasPrefix(m, "192.0.2.") && !strings.HasPrefix(m, "198.51.100.") && !strings.HasPrefix(m, "203.0.113.") {
			t.Errorf("%s names an address outside the documentation ranges: %s", name, m)
		}
	}
	for _, home := range []string{"/home/", "/Users/"} {
		for rest := text; ; {
			i := strings.Index(rest, home)
			if i < 0 {
				break
			}
			rest = rest[i+len(home):]
			t.Errorf("%s names a home folder: %s%.20s", name, home, rest)
		}
	}
}

// TestAuthorityHostDeployOutwardKeys checks the outward keys page: the
// owner's rule for the push and commit signing keys, qargi's separate
// owner credential for release tags and files, the release signing key that
// lives on the authority host and not on the laptop, the split of a
// read-only fetch from a push with the laptop's key, signing with a public-key
// literal so the private part stays on the security key, a signing key without a
// destination constraint (which the agent would refuse for a signature), and
// protection left to the owner. It names only placeholders.
func TestAuthorityHostDeployOutwardKeys(t *testing.T) {
	path := filepath.Join(root(t), "docs/outward-keys.md")
	if err := checkDoc(root(t), path); err != nil {
		t.Error(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	flat := ahFlat(string(data))
	for _, want := range []string{
		"The private part stays on the security key.",
		"On a new laptop, ssh-keygen -K reads back the resident handles and requires the PIN.",
		"ssh-add -c",
		"The agent is forwarded to the development host only for a push session, or one that signs commits",
		"No private key for the authority host or for signing lives on the AI host. The only git-remote keys there are the per-repository deploy keys.",
		"qargi signs release tags, release files and the owner-trust bootstrap commit | PIN + touch | PIN + touch | No | /etc/qargi/owner_signers",
		"qargi verifies release tags against /etc/qargi/owner_signers in the git namespace.",
		"through ssh-keygen -Y sign and never through an agent.",
		"qargi's owner-keys guide says where the signature is made and how the signed file reaches qargi; this page does not repeat it.",
		`namespaces="git,qargi-release-file/1" in /etc/qargi/owner_signers`,
		"give each repository one deploy key with write access to that repository alone.",
		"Keep the deploy key in the pushing account's ~/.ssh, owned by PUSH-ACCOUNT with mode 0600.",
		"Use its own ssh alias or remote, never the owner's hardened checkout, whose core.sshCommand sets IdentityFile=none.",
		"Managed leads hold no push credential at all.",
		"**The release signing key lives on the authority host**, in a root-only folder, behind its passphrase, and nowhere else: not on the laptop, not in an agent, not on an AI host.",
		"## Forwarding the agent",
		"Managed desk login | PIN + touch | PIN + touch | test account only |",
		"For a desk login you just started, type the hardware-key PIN only at the local SSH prompt.",
		"Which confirmations to accept.",
		"In a forwarded session, the laptop's askpass program may also prompt for the PIN of the commit- and tag-signing credential (verify-required).",
		"The key that signs authority-host releases is a different key. It is made on the authority host, kept there in a root-only folder with its passphrase",
		"## Git: fetch and push",
		"git remote set-url origin https://GIT-HOST/OWNER/REPO.git",
		"git remote set-url --push origin ssh://git@GIT-HOST/OWNER/REPO.git",
		"is read-only: anonymous https when the repository is public",
		"ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY",
		"git config core.sshCommand 'ssh " + ahSSHOpts + " -o UserKnownHostsFile=/KNOWN-HOSTS-FILE'",
		"No ssh configuration file is read (-F /dev/null), so no IdentityFile, IdentityAgent or ProxyJump of yours applies",
		`Signing commits by hand (optional) | PIN + touch | PIN + touch | No | Git host's signing keys and repository's allowed-signers file with namespaces="git"`,
		"Git's verifier does not check the PIN flag. The credential's verify-required setting enforces it.",
		"git config gpg.format ssh",
		"git config user.signingkey 'key::sk-ssh-ed25519@openssh.com AAAA...PUBLIC-KEY signing-key'",
		"Git asks the forwarded agent to sign and the private part stays on the security key.",
		"ssh-add -c -t 30m SIGNING-KEY",
		"refuses it for any other signature",
		"Branch and tag protection on the git host is the owner's setting",
		"on a connection of its own (ControlMaster=no, ControlPath=none), and torn down when the step is done: ssh-add -D on the outward agent, then close the forwarded login",
		"A confirmation is accepted only right after the owner started the step that causes it; any other prompt is refused and treated as an incident",
		"## The cutover for both roles on each owner key",
		"Check the fingerprints for both roles on each owner key.",
		"ssh-keygen -lf PUSH-KEY and, for commit signing, ssh-keygen -lf SIGNING-KEY",
		// An exposed key is replaced by a distinct new keypair, never moved.
		"Such a key is exposed: it is replaced, never moved to the laptop.",
		"Make new, distinct keypairs on each owner key.",
		"ssh-keygen -t ed25519-sk -O resident -O application=ssh:ataniq-push -f PUSH-KEY",
		"ssh-keygen -t ed25519-sk -O resident -O verify-required -O application=ssh:ataniq-sign -f SIGNING-KEY",
		"never use one keypair for two roles", "two different fingerprints",
		// qargi and the authority host have separate trust stores.
		"List what is trusted now, in every key store.",
		"qargi's /etc/qargi/owner_signers for release tags, release files and the owner-trust bootstrap commit",
		"the authority host's release signers: the file the switch policy names (allowed_signers in /etc/authority-host/switch-policy.json",
		"ssh-keygen -lf /etc/authority-host/allowed_signers",
		"in the release signers file, the line of an older release key, once a release signed by the authority host's key is live and neither current nor previous needs it",
		"Withdraw the old trust.",
		// Git: revocation for current trust, recorded object ids for history.
		"Current trust:", "revoke the old signing key.", "git config gpg.ssh.revocationFile FILE",
		"git then refuses every signature it made, whatever date the signature claims",
		"Archival verification:", "before you revoke it, record the object ids of the commits and tags it signed",
		"git rev-parse TAG TAG^{commit}", "on a machine agents do not use",
		"Do not rely on valid-before in the allowed-signers file: git compares it with the signing time recorded in the object",
		"Check that no file in ~/.ssh or elsewhere on the AI host holds a private key for the git host, the authority host or signing, except the per-repository deploy keys.",
		"Check what remains usable once the laptop's keys are loaded.",
		"In the owner's checkout, a push without the agent (env -u SSH_AUTH_SOCK) fails with Permission denied (publickey)",
		// The old key's rejection and the new key's acceptance in each verifier.
		"check the old key's rejection and the new key's acceptance in each verifier",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I PRINCIPAL -n authority-host-release -s SHA256SUMS.sig < SHA256SUMS",
		"The sums and signature of the last release an old key signed must now fail (Could not verify signature)",
		"ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release FILE",
		`must pass with Good "authority-host-release" signature for PRINCIPAL`,
		"rejects a commit or tag signed with the old key (git verify-commit, git verify-tag), whatever its recorded date.",
		"git verify-commit accepts a new commit signed with the new key.",
		"**For release tags and release files**, use qargi's own release verifier with /etc/qargi/owner_signers.",
		"only the laptop's keys remain usable through the forwarded agent, one confirmation at a time. The push key stays within its -h limits.",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("docs/outward-keys.md does not say %q", want)
		}
	}
	// Keep retired push instructions and Git release signing out of the guide.
	for _, gone := range []string{
		"DEPLOY-KEY", "DEPLOYUSER", "deploy key's procedure",
		"Authority-host releases accept a passphrase-protected Ed25519 signing key. Keep the encrypted private key file only on the owner's laptop",
		"git config tag.gpgSign", "## Signing commits and tags", "push or release session",
	} {
		if strings.Contains(flat, gone) {
			t.Errorf("docs/outward-keys.md still says %q", gone)
		}
	}
	// valid-before is never offered as what keeps later signatures out.
	for _, bad := range []string{`keep an old signing key only with valid-before`, "none it makes after does", "for new operations"} {
		if strings.Contains(flat, bad) {
			t.Errorf("docs/outward-keys.md still says %q", bad)
		}
	}
	// The verifier the page checks is the one ah-switch runs: the same
	// namespace, and the principal given, never discovered.
	verify, err := os.ReadFile(filepath.Join(root(t), "internal/authorityhost/switcher/verify.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(verify), `const SignatureNamespace = "authority-host-release"`) ||
		!strings.Contains(string(verify), `"-Y", "verify", "-f", allowedSigners, "-I", principal, "-n", SignatureNamespace, "-s", signaturePath`) {
		t.Error("the switcher's verifier is not the ssh-keygen -Y verify -f FILE -I PRINCIPAL -n authority-host-release the page checks")
	}
	// The signing key is a literal, never a key file.
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "user.signingkey") && strings.Contains(line, "git config") && !strings.Contains(line, "key::") {
			t.Errorf("docs/outward-keys.md names a signing key file: %s", line)
		}
	}
	ahPlaceholdersOnly(t, "docs/outward-keys.md", string(data))
}

// ahBootUnit is the unit that runs ah-switch boot at every boot. It is in
// share/, so every release carries it, listed in SHA256SUMS and covered by
// the owner's signature.
const ahBootUnit = "deploy/authority-host/share/ah-switch-boot.service"

// ahUnitKeys reads a systemd unit file into its sections' keys, each with
// its values in order. Comments and blank lines are skipped.
func ahUnitKeys(t *testing.T, text string) map[string][]string {
	t.Helper()
	keys := map[string][]string{}
	section := ""
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = strings.Trim(line, "[]")
		default:
			k, v, ok := strings.Cut(line, "=")
			if !ok || section == "" {
				t.Fatalf("%s line %d is neither a section nor KEY=VALUE: %q", ahBootUnit, i+1, line)
			}
			k = section + "." + strings.TrimSpace(k)
			keys[k] = append(keys[k], strings.TrimSpace(v))
		}
	}
	return keys
}

// TestAuthorityHostBootUnit checks the unit of ah-switch boot: a oneshot
// that stays active, runs the installed switch's boot verb as root, and
// fails closed (no condition skips it, no exit status but 0 is success,
// nothing restarts it, its failure is the switch's, which leaves the
// inhibit); it runs after what the health check and the no-AI check need
// (the front end, the firewall, the network), and no service is ordered
// after it, since the reload list it runs starts the decision services
// (an ordering would deadlock that reload). The manual says how the owner
// installs and enables it: from the verified live release, its line in
// SHA256SUMS checked and the copy read through cat -v first, never fetched
// from the AI host by hand. No script installs or enables it.
func TestAuthorityHostBootUnit(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ahBootUnit))
	if err != nil {
		t.Fatal(err)
	}
	keys := ahUnitKeys(t, string(data))
	one := func(key, want string) {
		t.Helper()
		if got := keys[key]; len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want exactly %q", key, got, want)
		}
	}
	one("Service.Type", "oneshot")
	one("Service.RemainAfterExit", "yes")
	one("Service.ExecStart", "/usr/local/sbin/ah-switch boot")
	one("Install.WantedBy", "multi-user.target")
	after := map[string]bool{}
	for _, v := range keys["Unit.After"] {
		for _, u := range strings.Fields(v) {
			after[u] = true
		}
	}
	for _, u := range []string{"local-fs.target", "network.target", "nftables.service", "caddy.service"} {
		if !after[u] {
			t.Errorf("Unit.After lacks %s, which the health check or the no-AI check needs", u)
		}
	}
	if got := keys["Service.TimeoutStartSec"]; len(got) != 1 || got[0] != "15min" {
		t.Errorf("Service.TimeoutStartSec = %q, want 15min: the no-AI check alone may take 5 minutes and the health window 1", got)
	}
	for key := range keys {
		name := key[strings.Index(key, ".")+1:]
		switch {
		case strings.HasPrefix(name, "Condition"), strings.HasPrefix(name, "Assert"):
			t.Errorf("%s: a condition would skip the unit, which then counts as started", key)
		case name == "SuccessExitStatus", name == "Restart", name == "RestartSec":
			t.Errorf("%s: a failed boot must stay a failure", key)
		case name == "User", name == "Group", name == "DynamicUser":
			t.Errorf("%s: ah-switch boot runs as root", key)
		case name == "Before", name == "Requires", name == "Wants", name == "BindsTo", name == "Requisite", name == "PartOf":
			t.Errorf("%s: no unit is ordered after this one or pulled in by it; the reload list starts the decision services", key)
		case strings.HasPrefix(name, "ExecStart") && name != "ExecStart", strings.HasPrefix(name, "ExecStop"):
			t.Errorf("%s: the unit runs ah-switch boot and nothing else", key)
		case name == "DefaultDependencies":
			t.Errorf("%s: the default dependencies stay", key)
		}
	}
	for _, private := range []string{"/home/", "/root/", "@", ".invalid"} {
		if strings.Contains(string(data), private) {
			t.Errorf("%s holds %q", ahBootUnit, private)
		}
	}
	for _, script := range []string{ahBootstrapScript, ahFetchScript} {
		text, err := os.ReadFile(filepath.Join(root(t), script))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), "ah-switch-boot") {
			t.Errorf("%s names the boot unit: only the owner installs and enables it", script)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	flat := ahFlat(string(readme))
	i := strings.Index(flat, "#### Boot requalification")
	j := strings.Index(flat, "### The journal and recover")
	if i < 0 || j < i {
		t.Fatal("README.md lacks the Boot requalification subsection under The decision inhibit")
	}
	boot := flat[i:j]
	for _, want := range []string{
		ahBootUnit,
		"every release carries it as share/ah-switch-boot.service, listed in its SHA256SUMS and covered by the owner's signature",
		"install -o root -g root -m 0644 share/ah-switch-boot.service /etc/systemd/system/ah-switch-boot.service",
		"systemctl enable ah-switch-boot.service",
		"ah-switch-boot.service to units.allow",
		"no decision-capable service is enabled to start on its own",
		"would deadlock",
	} {
		if !strings.Contains(boot, want) {
			t.Errorf("README.md, Boot requalification, does not say %q", want)
		}
	}
	// The unit comes from the verified live release: the signature of
	// current, the unit's line in its SHA256SUMS and its hash, a read through
	// cat -v, then the install and the enable, in that order.
	order := []string{
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS",
		"cd /opt/authority-host/current",
		"grep -F ' share/ah-switch-boot.service' SHA256SUMS",
		"sha256sum share/ah-switch-boot.service",
		"cat -v share/ah-switch-boot.service | less",
		"install -o root -g root -m 0644 share/ah-switch-boot.service",
		"systemctl enable ah-switch-boot.service",
	}
	last := -1
	for _, step := range order {
		i := strings.Index(boot, step)
		if i < 0 || i < last {
			t.Errorf("README.md, Boot requalification, does not have %q in its place: verify current, check the line, read through cat -v, install, enable", step)
		}
		last = i
	}
	// No step fetches the unit from the AI host by hand, or installs a copy
	// that did not come from the verified live release.
	guide, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/DEPLOY.md"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"README.md": string(readme), "DEPLOY.md": string(guide)} {
		flatText := ahFlat(text)
		for _, bad := range []string{
			"ah-bootstrap-in/ah-switch-boot.service", "/root/ah-bootstrap/ah-switch-boot.service", "bootstrap/ah-switch-boot.service",
			"sha256sum deploy/authority-host/share/ah-switch-boot.service",
		} {
			if strings.Contains(flatText, bad) {
				t.Errorf("%s still has %q: the boot unit is installed only from the verified live release", name, bad)
			}
		}
	}
	if !strings.Contains(ahFlat(string(guide)), "The boot unit is not one of them: every release carries it as share/ah-switch-boot.service, listed in SHA256SUMS and covered by your signature, and it is installed from the verified live release") {
		t.Error("DEPLOY.md step 2 does not say that the boot unit comes with every release and is installed from the verified live release")
	}
}

// testAuthorityHostPull checks the pull sections of the manual: the export
// folder on the AI host, the fetch key and known-hosts file, the signing key,
// the one-time hand install of the helper and its later install from a verified
// release, what the owner types, the options of the helper, the sentence that
// says the bootstrap is trust on first use, and the second builder's archive
// digest right before the first root run.
func testAuthorityHostPull(t *testing.T, flat string, section func(from, to string) string) {
	export := section("## The export folder on the AI host", "## The fetch key, the known host and fetch.conf")
	for _, want := range []string{
		"internal-sftp -R",
		"Match User ah-releases",
		"ChrootDirectory /srv/ah-releases",
		"ForceCommand internal-sftp -R",
		"AuthorizedKeysFile /etc/ssh/ah-releases.keys",
		"AllowTcpForwarding no", "AllowAgentForwarding no", "PermitTTY no",
		`restrict,from="AUTH-ADDR" ssh-ed25519 AAAA...PUBLIC-KEY ah-fetch`,
		"/srv/ah-releases/releases/ID.tar",
		"port 22 of the authority host stays closed to the AI hosts",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	if !strings.Contains(export, "ct state established,related accept") {
		t.Error("DEPLOY.md, the export folder, does not say the authority host must keep accepting the replies to its own connection")
	}
	fetchKey := section("## The fetch key, the known host and fetch.conf", "## The signing key")
	for _, want := range []string{
		"/etc/authority-host/fetch/fetch-key",
		"/etc/authority-host/fetch/known_hosts",
		"/etc/authority-host/fetch.conf",
		"ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR | grep -v '^#' > \"$HOME/ah-ai-host.key\"",
		"ssh-keygen -lf \"$HOME/ah-ai-host.key\"",
		"no sftp client of a hand step runs as root",
		"cp OWNER-HOME/ah-ai-host.key /root/ah-known/ai-host.key",
		"compare the fingerprint of the third by eye",
		"never paste a fingerprint or a key that the AI host produced at run time into this shell",
	} {
		if !strings.Contains(fetchKey, want) {
			t.Errorf("DEPLOY.md, the fetch key, does not say %q", want)
		}
	}
	signing := section("## The signing key", "## The first deploy")
	for _, want := range []string{
		"/root/ataniq-signing/owner_ed25519",
		"chmod 0400 /root/ataniq-signing/owner_ed25519",
		`release-signer namespaces="authority-host-release" ssh-ed25519 AAAA...PUBLIC-KEY release-signer`,
		"ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release SCRATCH",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s SCRATCH.sig < SCRATCH",
		`Good "authority-host-release" signature for release-signer`,
		"A signed switch policy with an unsigned live release fails at the next boot",
		"a failure of the first signed switch ends failed",
		"Keep no copy anywhere",
	} {
		if !strings.Contains(signing, want) {
			t.Errorf("DEPLOY.md, the signing key, does not say %q", want)
		}
	}
	step2 := section("### 2.", "### 3.")
	step4 := section("### 4.", "### 5.")
	// Trust on first use is said in one fixed sentence, wherever it applies.
	if n, m := strings.Count(flat, "trust on first use"), strings.Count(flat, ahTrustSentence); n != m || m < 2 {
		t.Errorf("DEPLOY.md says \"trust on first use\" %d times and the fixed sentence %d times: every mention is the one sentence %q, at least in the introduction and in step 3", n, m, ahTrustSentence)
	}
	if !strings.Contains(step2, ahTrustSentence) {
		t.Error("DEPLOY.md step 2 does not say that the bootstrap is trust on first use, in the fixed sentence")
	}
	// Once, right after that sentence in step 2: the first install is outside
	// the pull's guarantees.
	if n := strings.Count(flat, "outside the pull's guarantees"); n != 1 || !strings.Contains(step2, ahTrustSentence+" "+ahOutsideSentence) {
		t.Errorf("DEPLOY.md says the first install is outside the pull's guarantees %d times, or not right after the trust sentence in step 2: want once, %q", n, ahOutsideSentence)
	}
	// Root reads the fetched copies only made visible, after their hashes and
	// before it runs them: no raw byte of them reaches the root terminal.
	hashed := strings.Index(step2, "sha256sum /root/ah-bootstrap/host-bootstrap.sh /root/ah-bootstrap/ah-switch /root/ah-bootstrap/ah-fetch")
	readBoot := strings.Index(step2, "cat -v /root/ah-bootstrap/host-bootstrap.sh | less")
	readFetch := strings.Index(step2, "cat -v /root/ah-bootstrap/ah-fetch | less")
	firstRun := strings.Index(step2, "sh /root/ah-bootstrap/host-bootstrap.sh --dry")
	if hashed < 0 || readBoot < hashed || readFetch < readBoot || firstRun < readFetch {
		t.Errorf("DEPLOY.md step 2 does not read the hashed copies through cat -v before it runs them (positions %d %d %d %d)", hashed, readBoot, readFetch, firstRun)
	}
	if !strings.Contains(step2, "so that no raw byte of them reaches your root terminal") {
		t.Error("DEPLOY.md step 2 does not say why the copies are read through cat -v")
	}
	// The second builder's archive digest stands right before the first root
	// run, as a strong recommendation, and it does not block.
	if n := strings.Count(flat, ahSecondBuilderSentence); n != 1 {
		t.Errorf("DEPLOY.md has the second builder's sentence %d times, want once: %q", n, ahSecondBuilderSentence)
	}
	second := strings.Index(step2, ahSecondBuilderSentence)
	fetchRoot := strings.Index(step2, "mkdir -m 0700 /root/ah-bootstrap")
	runCopy := strings.Index(step2, "sh /root/ah-bootstrap/host-bootstrap.sh --dry")
	if second < 0 || fetchRoot < second || runCopy < fetchRoot {
		t.Errorf("DEPLOY.md step 2 does not put the second builder's comparison before the first root run (positions %d %d %d)", second, fetchRoot, runCopy)
	}
	// The sftp client of the first install is the owner's own, never root's:
	// the files are fetched into his folder, then root copies, hashes and runs.
	fetchOwn := strings.Index(step2, "sftp $SFTP_OPTS -b - ah-releases@AI-HOST-ADDR")
	rootCopy := strings.Index(step2, "cp OWNER-HOME/ah-bootstrap-in/host-bootstrap.sh")
	if fetchOwn < 0 || second > fetchOwn || fetchOwn > rootCopy || rootCopy > runCopy {
		t.Errorf("DEPLOY.md step 2 does not fetch as the owner, then copy as root, before it runs a copy (positions %d %d %d %d)", second, fetchOwn, rootCopy, runCopy)
	}
	if !strings.Contains(step2, "Fetch the three files as your own unprivileged account, never as root") || strings.Contains(step2, "/etc/authority-host/fetch/fetch-key") {
		t.Error("DEPLOY.md step 2 lets root's fetch key or root's sftp fetch the first install")
	}
	// The order a first deploy needs: the bootstrap and the switch's state
	// folder before any step that runs ah-switch stage.
	order := []string{"### 1. Build the binaries", "### 2. Set the host up, once", "### 3. Build the release", "### 4. Pull:"}
	last := -1
	for _, h := range order {
		i := strings.Index(flat, h)
		if i < 0 || i < last {
			t.Errorf("DEPLOY.md's steps are not in the order a first deploy needs: %q is missing or out of order", h)
		}
		last = i
	}
	// The bootstrap's comparison does not block; every pull needs a matching
	// second build, because the stage refuses a first release without one
	// (first-release-needs-builder) and any change but the fixed ones
	// (compare-failed), and step 4 says so plainly.
	for _, bad := range []string{"must compare a second builder", "required: a second builder", "refuses without a second builder"} {
		if strings.Contains(flat, bad) {
			t.Errorf("DEPLOY.md makes the second builder a gate of the bootstrap: %q", bad)
		}
	}
	if !strings.Contains(step2, "A host without a second builder goes on with the bootstrap, on the trust above; every pull, though, needs one (step 4).") {
		t.Error("DEPLOY.md step 2 does not say that every pull needs a second builder")
	}
	for _, want := range []string{
		"Every pull needs a second build.",
		"is refused (compare-failed, or first-release-needs-builder) unless you give --second-builder-digest HEX and the archive has that very digest",
		"rebuilds the tag with the same inputs and prints the line archive ID.tar (N bytes) sha256 HEX",
		"sudo ah-fetch --second-builder-digest HEX ID",
		"such a release runs the live programs unchanged under a new ID",
	} {
		if !strings.Contains(step4, want) {
			t.Errorf("DEPLOY.md step 4 does not say %q", want)
		}
	}
	if !strings.Contains(flat, "### 4. Pull: sudo ah-fetch --second-builder-digest HEX ID") {
		t.Error("DEPLOY.md step 4's heading does not show the pull with --second-builder-digest HEX")
	}
	// The one-time hand install of the helper, and its later install from a
	// verified release; the pull never replaces itself.
	for _, want := range []string{
		"install -m 0755 -o root -g root /root/ah-bootstrap/ah-fetch /usr/local/sbin/ah-fetch",
		"sh /usr/local/sbin/ah-fetch --self-test",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS",
		"install -m 0755 -o root -g root share/ah-fetch /usr/local/sbin/ah-fetch",
		"install -m 0755 -o root -g root bin/ah-switch /usr/local/sbin/ah-switch",
		"The helper is never replaced by a pull",
	} {
		if !strings.Contains(step2, want) {
			t.Errorf("DEPLOY.md step 2 does not say %q", want)
		}
	}
	// What the owner types, in the order the helper asks for it.
	for _, want := range []string{
		"tmux",
		"sudo ah-fetch ID",
		"type the ID by hand, never pasted from a message",
		"the passphrase of the signing key when ssh-keygen asks for it, which is your consent to this release",
		"yes when it asks switch to ID now?",
		"the ack, yourself, in your own words",
		"never prints, types or logs the ack",
		"A change the fixed rules do not explain, with no matching second build, has already failed the stage (compare-failed, naming it), before any passphrase prompt",
		"every change is explained by the fixed rules",
		"the content of no file is shown",
		// The digest is compared with the second builder's, never with a
		// message from the AI host.
		"Compare the digest with the second builder's HEX, from the second builder's own output, never with a digest a message from the AI host gives",
		"a digest that differs from the second builder's means stop",
	} {
		if !strings.Contains(step4, want) {
			t.Errorf("DEPLOY.md step 4 does not say %q", want)
		}
	}
	// Ctrl-C at the passphrase prompt ends the run and removes the stage, as
	// the helper does (TestAuthorityHostFetch, InterruptAtPassphraseRemovesStage):
	// the manual says so once and nowhere says that Ctrl-C keeps it.
	if n := strings.Count(flat, "Ctrl-C at the passphrase prompt ends the run and removes the stage: nothing is signed, and the stage folder, the fetched archive and the work folder are removed, so nothing is kept for --resume"); n != 1 {
		t.Errorf("DEPLOY.md says %d times that Ctrl-C at the passphrase prompt ends the run and removes the stage, want once", n)
	}
	for _, bad := range []string{"Ctrl-C: nothing is signed and the stage is kept", "(Ctrl-C), then ah-fetch --drop ID"} {
		if strings.Contains(flat, bad) {
			t.Errorf("DEPLOY.md still says %q: Ctrl-C removes the stage", bad)
		}
	}
	// The failure rows of the helper's own messages.
	for _, want := range []string{
		"ah-fetch --resume ID", "ah-fetch --drop ID", "ah-fetch --clean", "ah-fetch --second-builder-digest HEX --local FILE.tar ID",
		"nothing was signed", "stage: FAILED: CODE", "counter-jump", "signature-brought", "not-printable", "compare-failed",
		"archive-invalid", "bad-mode", "empty-folder", "netproof",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md's failure rows do not say %q", want)
		}
	}
}

var (
	// ahFlagRe finds a long option; ahFetchFlagCases the labels of the
	// helper's option loop; ahFetchConfigKeys the keys of its config loop.
	ahFlagRe         = regexp.MustCompile(`--[a-z][a-z-]*`)
	ahFetchFlagCases = regexp.MustCompile(`(?m)^\s+(--[a-z][a-z-]*(?:\s*\|\s*--[a-z][a-z-]*)*)\)`)
	ahFetchConfigKey = regexp.MustCompile(`(?m)^\s+([A-Z][A-Z_]*)=\*\)`)
	ahCodeSpan       = regexp.MustCompile("`([^`]+)`")
)

// ahFlags returns the long options in text, as a set.
func ahFlags(text string) map[string]bool {
	set := map[string]bool{}
	for _, f := range ahFlagRe.FindAllString(text, -1) {
		set[f] = true
	}
	return set
}

// ahSortedKeys returns the keys of a set in order.
func ahSortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// TestAuthorityHostGuideAgreesWithFetch checks that DEPLOY.md and the pull
// helper say the same about the helper's options and the keys of its config
// file: every option its usage or --self-test names, and every key it reads
// from fetch.conf, is in the manual, and the manual names no option or key the
// helper does not take. It fails, never skips: a helper that cannot be run, a
// usage or self-test with nothing in it, or a manual without the config block
// is a failure.
func TestAuthorityHostGuideAgreesWithFetch(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(root(t), ahFetchScript))
	if err != nil {
		t.Fatalf("the pull helper cannot be read: %v", err)
	}
	// What the helper takes: the labels of its option loop and of its
	// fetch.conf loop.
	takenFlags := map[string]bool{}
	for _, m := range ahFetchFlagCases.FindAllStringSubmatch(string(src), -1) {
		for f := range ahFlags(m[1]) {
			takenFlags[f] = true
		}
	}
	takenKeys := map[string]bool{}
	for _, m := range ahFetchConfigKey.FindAllStringSubmatch(string(src), -1) {
		takenKeys[m[1]] = true
	}
	for _, want := range []string{"--self-test", "--local", "--fetch-only", "--resume", "--drop", "--clean", "--counter-jump", "--second-builder-digest"} {
		if !takenFlags[want] {
			t.Errorf("the helper's option loop does not take %s: the test no longer reads it (%v)", want, ahSortedKeys(takenFlags))
		}
	}
	for _, want := range []string{"AI_HOST", "AI_PORT", "EXPORT", "SIGN_KEY", "SIGNERS"} {
		if !takenKeys[want] {
			t.Errorf("the helper's config loop does not take %s: the test no longer reads it (%v)", want, ahSortedKeys(takenKeys))
		}
	}
	// What the helper names: its usage (an unknown option) and --self-test.
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir()}
	usage, code := ahRun(t, ahFetchScript, t.TempDir(), env, "--no-such-option")
	if code != 2 || !strings.Contains(usage, "usage: ah-fetch ") {
		t.Fatalf("ah-fetch --no-such-option: exit %d, want 2 and its usage\n%s", code, usage)
	}
	self, code := ahRun(t, ahFetchScript, t.TempDir(), env, "--self-test")
	if code != 0 || !strings.Contains(self, "ah-fetch --self-test: nothing was run, read or written") {
		t.Fatalf("ah-fetch --self-test: exit %d, want 0 and its pinned text\n%s", code, self)
	}
	named := ahFlags(usage)
	for _, line := range strings.Split(self, "\n") {
		// The self-test also prints the options of the programs the helper runs;
		// of those only the helper's own are the manual's business.
		for f := range ahFlags(line) {
			if takenFlags[f] {
				named[f] = true
			}
		}
	}
	if len(named) < 7 {
		t.Fatalf("the helper's usage and self-test name only %v: the test cannot see its options", ahSortedKeys(named))
	}
	for f := range named {
		if !takenFlags[f] {
			t.Errorf("the helper's usage or self-test names %s, which its option loop does not take", f)
		}
	}

	data, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/DEPLOY.md"))
	if err != nil {
		t.Fatal(err)
	}
	manual := string(data)
	// Every option the helper names is in the manual.
	manualFlags := ahFlags(manual)
	for f := range named {
		if !manualFlags[f] {
			t.Errorf("DEPLOY.md does not name %s, which ah-fetch's usage or --self-test names", f)
		}
	}
	// The manual names no option the helper does not take: in every code span
	// and every line of a code block that names ah-fetch, and in the first
	// column of the table of its options.
	var texts []string
	inFence := false
	for _, line := range strings.Split(manual, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			texts = append(texts, line)
			continue
		}
		for _, m := range ahCodeSpan.FindAllStringSubmatch(line, -1) {
			texts = append(texts, m[1])
		}
		if cells := strings.Split(line, "|"); len(cells) > 2 && strings.HasPrefix(strings.TrimSpace(cells[1]), "`--") {
			texts = append(texts, strings.Trim(strings.TrimSpace(cells[1]), "`"))
			if m := ahCodeSpan.FindStringSubmatch(cells[1]); m != nil {
				texts = append(texts, "ah-fetch "+m[1])
			}
		}
	}
	for _, text := range texts {
		if !regexp.MustCompile(`(^|[ /])ah-fetch( |$)`).MatchString(text) {
			continue
		}
		for f := range ahFlags(text) {
			if !takenFlags[f] {
				t.Errorf("DEPLOY.md names %s in %q, which ah-fetch does not take", f, text)
			}
		}
	}
	if manualFlags["--root"] && strings.Contains(manual, "ah-fetch --root") {
		t.Error("DEPLOY.md names ah-fetch --root, a test mode that is refused as root")
	}
	// The keys of fetch.conf: the manual's block of it holds each key the
	// helper reads and no other.
	blocks := map[string]bool{}
	var block []string
	inFence = false
	for _, line := range strings.Split(manual, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			if inFence && slices.ContainsFunc(block, func(l string) bool { return strings.HasPrefix(l, "AI_HOST=") }) {
				for _, l := range block {
					k, _, ok := strings.Cut(l, "=")
					if !ok || strings.HasPrefix(l, "#") {
						t.Errorf("DEPLOY.md's fetch.conf block has a line that is not KEY=VALUE: %q", l)
						continue
					}
					blocks[k] = true
				}
			}
			inFence, block = !inFence, nil
			continue
		}
		if inFence && trim != "" {
			block = append(block, trim)
		}
	}
	if len(blocks) == 0 {
		t.Fatal("DEPLOY.md has no fetch.conf block (a code block with the line AI_HOST=...)")
	}
	for k := range takenKeys {
		if !blocks[k] {
			t.Errorf("DEPLOY.md's fetch.conf block lacks %s, which ah-fetch reads", k)
		}
		if !strings.Contains(manual, "`"+k+"`") {
			t.Errorf("DEPLOY.md does not explain %s, which ah-fetch reads", k)
		}
	}
	for k := range blocks {
		if !takenKeys[k] {
			t.Errorf("DEPLOY.md's fetch.conf block names %s, which ah-fetch does not read", k)
		}
	}
}

// TestAuthorityHostDeployScriptIsRetired checks that the push is gone: the
// driver's file, and every mention of it in the deploy folder and the docs.
func TestAuthorityHostDeployScriptIsRetired(t *testing.T) {
	if _, err := os.Lstat(filepath.Join(root(t), "deploy/authority-host", ahRetiredScript)); err == nil {
		t.Errorf("deploy/authority-host/%s still exists", ahRetiredScript)
	}
	var seen int
	for _, dir := range []string{"deploy", "docs"} {
		err := filepath.WalkDir(filepath.Join(root(t), dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() > 4<<20 {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			seen++
			if strings.Contains(string(data), ahRetiredScript) {
				rel, _ := filepath.Rel(root(t), path)
				t.Errorf("%s still mentions the retired %s", rel, ahRetiredScript)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 20 {
		t.Fatalf("the scan saw only %d files: it no longer reads the deploy folder and the docs", seen)
	}
}

// TestAuthorityHostGuidePinsStageAndInterrupt pins the sentences of the guide
// and the README on what a matching second-builder digest does, the failure
// rows of the stage, and the two Ctrl-C sentences of the pull helper.
func TestAuthorityHostGuidePinsStageAndInterrupt(t *testing.T) {
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(root(t), rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	guide := read("deploy/authority-host/DEPLOY.md")
	readme := read("deploy/authority-host/README.md")
	for _, want := range []string{
		"Ctrl-C at the passphrase prompt ends the run and removes the stage",
		"Ctrl-C at the question `switch to ID now?` does the same, though the stage is signed by then",
		// On --resume a Ctrl-C keeps nothing either (TestAuthorityHostFetch,
		// InterruptOnResumeKeepsNothing), so the new pull is not refused.
		"On `sudo ah-fetch --resume ID`, Ctrl-C at either prompt removes the kept stage, its archive `/var/lib/ah-fetch/ID.tar` and its marker `ID.kept` as well",
		// An empty value of a flag is refused, and the digest's row says
		// what a match does now: every change expected (not only a program
		// of bin/); without one only the fixed changes, and a first release
		// needs one.
		"the helper refuses any other shape, an empty value included, exit 2",
		"when it is, every change is expected (see",
		"Without it the stage refuses every change but the fixed ones (`compare-failed`",
		"on a host with no live release it refuses the release (`first-release-needs-builder`)",
		// The row of unit-env-missing names the specifier case.
		"an `EnvironmentFile=` path holds a specifier the switch does not resolve",
		"the signed stage, the fetched archive and the work folder are removed, and nothing is switched",
		"every change is explained by a matching second build",
		"`stage: FAILED: builder-digest-mismatch: ...`",
		"`stage: FAILED: compare-failed: the comparison with the live release is incomplete, so nothing may be signed: ...`",
		"`stage: FAILED: unit-env-missing: ...`",
		"do not sign",
		"--second-builder-digest HEX",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("DEPLOY.md lacks %q", want)
		}
	}
	for _, want := range []string{"every change is explained by a matching second build", "builder-digest-mismatch", "compare-failed"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md lacks %q", want)
		}
	}
	// A first release needs a matching second build; any change but the
	// fixed ones fails the comparison without one, and its row says what to
	// do; a path is never cut.
	for _, want := range []string{
		"| `ah-fetch`, stage | `stage: FAILED: first-release-needs-builder: ...` |",
		"| `ah-fetch`, stage | `stage: FAILED: compare-failed: CHANGE is not one of the fixed changes ..., so nothing may be signed without a matching second build`",
		"then pull again with `sudo ah-fetch --second-builder-digest HEX ID`, `HEX` typed from the second builder's own output (for the baseline of step 3, give it to `ah-switch stage`)",
		"`first-release-needs-builder` (the host has no live release: see its row below)",
		"You stage that path yourself with `ah-switch stage ID --from /var/lib/ah-fetch/ID.tar --second-builder-digest HEX`",
		// The fetched archive's digest and the second builder's are two
		// values, each with its own name: compared, never copied.
		"the helper prints `fetched: /var/lib/ah-fetch/ID.tar (root's alone) sha256 FETCHED_HEX`",
		"`HEX` typed from the second builder's own output, never copied from `FETCHED_HEX`",
		"The two are compared (by the stage), never copied one into the other.",
		"is never replaced: this and every other run of `ID` but `--resume` is refused",
		// The pull again after a Ctrl-C and the local fallback carry the
		// digest, and the digest is compared with the second builder's.
		"To go on later, pull again with `sudo ah-fetch --second-builder-digest HEX ID`, `HEX` typed from the second builder's own output.",
		"Bring the archive yourself and run `sudo ah-fetch --second-builder-digest HEX --local FILE.tar ID`, `HEX` typed from the second builder's own output",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("DEPLOY.md lacks %q", want)
		}
	}
	flatReadme := ahFlat(readme)
	for _, want := range []string{
		"the stage refuses the release with first-release-needs-builder unless a matching --second-builder-digest HEX is given, so a first release is checked only by a matching second build",
		"An unexpected change fails the stage with compare-failed, naming it",
		"is printed whole, escaped, never cut",
		"| first-release-needs-builder |",
		"ah-switch stage ID --from /var/lib/ah-fetch/ID.tar --second-builder-digest HEX, HEX typed from the second builder's own output: the archive's SHA-256 that an independent rebuild of the tag printed, never a digest the AI host sent",
		"prints fetched: /var/lib/ah-fetch/ID.tar (root's alone) sha256 FETCHED_HEX",
		"never copied from FETCHED_HEX, the digest of the archive the helper fetched. The two are compared, never copied one into the other",
	} {
		if !strings.Contains(flatReadme, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	// The stage shows no diff, and nothing asks the owner to read one before
	// signing; the baseline's stage is never staged without the digest.
	for name, text := range map[string]string{"DEPLOY.md": ahFlat(guide), "README.md": flatReadme} {
		for _, bad := range []string{"read each one before signing", "no unexpected change", "shows no diff", "escaped diff", "cannot be shown as text", "you may leave it out", "Later pulls do not need one", "the archive digest the builder sent you", "the one the builder sent you", "the builder's message", "(root's alone) sha256 HEX"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s still says %q", name, bad)
			}
		}
	}
	// A pull is shown with the second builder's digest, which in practice
	// every pull needs; only DEPLOY.md's sentence on a release of fixed
	// changes alone shows it without.
	const fixedOnly = "Only a release whose changes are all fixed ones stages without it, with sudo "
	for name, text := range map[string]string{"DEPLOY.md": ahFlat(guide), "README.md": flatReadme} {
		for _, m := range regexp.MustCompile(`ah-fetch ID\b`).FindAllStringIndex(text, -1) {
			if name != "DEPLOY.md" || !strings.HasSuffix(text[:m[0]], fixedOnly) {
				t.Errorf("%s shows a pull as a bare ah-fetch ID: %q", name, text[max(0, m[0]-60):m[1]])
			}
		}
	}
	if n := strings.Count(flatReadme, "(a pull, ah-fetch --second-builder-digest HEX ID, as in [DEPLOY.md](DEPLOY.md))"); n != 2 {
		t.Errorf("README.md shows the pull to the seat's and the notifier's release with the digest %d times, want 2", n)
	}
	if strings.Contains(guide, "when it is, a changed program of `bin/` is expected") {
		t.Error("DEPLOY.md's row of --second-builder-digest still says a match makes only a changed program expected")
	}
	// What a matching digest proves is said once: the build, not the source.
	const proves = "A matching digest proves that the release is what the tagged source builds, not what that source does"
	if n := strings.Count(ahFlat(guide), proves); n != 1 {
		t.Errorf("DEPLOY.md says %d times %q, want once", n, proves)
	}
}
