package tests

// The manual's checks, run by TestAuthorityHostDeployScripts: the deploy
// manual, the README's account of the pull, the outward keys page and the boot
// unit. The pull's helper is checked in its own file.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/authorityhost/noaicheck"
)

// ahSSHOpts are the ssh options of a push from the AI host: no ssh
// configuration file, the checked agent's key only, no key file, public-key
// authentication only, no proxy, no shared connection, no agent forwarded
// further, only the host key the owner's known-hosts file names. The outward
// keys page shows them with the known-hosts file.
const ahSSHOpts = "-F /dev/null -o BatchMode=yes -o IdentityFile=none -o IdentitiesOnly=no -o IdentityAgent=SSH_AUTH_SOCK -o PreferredAuthentications=publickey -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -o GSSAPIAuthentication=no -o HostbasedAuthentication=no -o PKCS11Provider=none -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null"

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
		"--switch-sha256", "--link-caddy", "sudo ah-fetch ID", "ah-fetch --local DIR ID",
		"ah-switch status", "/healthz", "--rollback-to previous", "Owner-only items", "signers file",
		"When a step fails",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("DEPLOY.md does not mention %q", want)
		}
	}
	// Nothing of the push deploy is left: no deploying account, no forwarded
	// agent, no deploy driver's variables, no sudo rule for the switch.
	for _, gone := range []string{
		"DEPLOYUSER", "ssh-add -c -t 30m -h", "AUTHORITY_HOST_SSH", "AUTHORITY_HOST_KNOWN_HOSTS",
		"AUTHORITY_HOST_PORT", "--confirm", "--incoming-base", "rsync -n", "The deploy key",
		// The fetch has no account: no ah-pull, no drop to it by setpriv inside
		// unshare, no cron or at deny files, and never runuser.
		"ah-pull", "ahdrop", "setpriv", "unshare", "cron.deny", "at.deny", "runuser",
	} {
		if strings.Contains(string(data), gone) {
			t.Errorf("DEPLOY.md still mentions %q", gone)
		}
	}
	// No agent is forwarded: the word appears only as the option that turns it
	// off (the hand pull's sftp line carries it, as the helper's own option line
	// does), and the manual never gives an ssh-add command.
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Count(line, "ForwardAgent") != strings.Count(line, "-o ForwardAgent=no") {
			t.Errorf("DEPLOY.md mentions ForwardAgent as something but =no: %.80s", line)
		}
		if strings.Contains(line, "ssh-add") {
			t.Errorf("DEPLOY.md gives an ssh-add command: %.80s", line)
		}
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "NOPASSWD: /usr/local/sbin/ah-switch") {
			t.Errorf("DEPLOY.md gives a sudo rule for the switch: %s", line)
		}
	}
	// "Who may switch": no account but the owner's has a rule, and the
	// owner-only verbs stay with the owner's own root session. Wrapped text is
	// compared as one line, without code marks.
	flat := ahFlat(string(data))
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
	for _, want := range []string{
		"The fetch unit needs systemd 256 or newer (systemctl --version): the helper refuses an older one before it starts anything, and so does the hand pull.",
		"the hand pull uses the same two, and also findmnt and awk, which the helper does not need",
		"There is no deploying account and no NOPASSWD rule for the switch",
		"inhibit-clear, ack and recover run only from the owner's own root session",
		"NOPASSWD: ALL",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	// The package allowlist is empty on purpose (the owner's ruling): the
	// manual never has the baseline fill it, and an unlisted package is a note.
	for _, want := range []string{
		"The package allowlist, share/packages.allow, is empty on purpose and stays empty: it is not filled from the baseline, and an installed package it does not name is only a note, never a hit",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	if strings.Contains(flat, "pacman -Qq") || strings.Contains(flat, "collect four files") {
		t.Error("DEPLOY.md still has the baseline fill the package allowlist")
	}
	// The first deploy: the shipped release restarts caddy in the switch and
	// needs /healthz from it, so the Caddyfile link comes before the first
	// switch (step 3, not after step 4), and the reported outcome is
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
	if !strings.Contains(section("### 3.", "### 4."), "Link the Caddyfile before the first switch") {
		t.Error("DEPLOY.md step 3 does not put the Caddyfile link before the first switch")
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
	t.Run("pull", func(t *testing.T) { testAuthorityHostPull(t, string(data), section) })
	t.Run("first deploy", func(t *testing.T) { testAuthorityHostFirstDeploy(t, string(data), section) })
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
	// The README puts a release on the host by pull, never by a push to a
	// deploying account, and keeps the package allowlist empty.
	rf := ahFlat(string(readme))
	for _, want := range []string{
		"A release is pulled, never pushed.",
		"The owner runs sudo ah-fetch <id> in his own session on the host.",
		"There is no deploying account and no sudo rule for it",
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
		"an access control list or a capability that lets another user write them is not seen",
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
		"/home/DEPLOYUSER", "incoming folder with the bootstrap files",
		// The location rule is withdrawn: a deferred source and a root-only place
		// are findings like any other incomplete result.
		"stops a boot's decisions only when a non-root actor could have caused it",
		"a place whose every file and folder is owned by root",
		"which a non-root actor could have caused", "the line NOTE deferred-source <file>, which is not a hit",
		"as an unprivileged account that has no terminal", "The helper, its account, its checks",
		// A waiver is by the path a file was reached by, and a line is replaced, never appended.
		"NOTE waiver not applied, the file and the folders above it", ">> /etc/authority-host/noaicheck-waivers", "owed.json then holds one incomplete outcome per boot",
	} {
		if strings.Contains(rf, gone) {
			t.Errorf("README.md still says %q", gone)
		}
	}
	// The no-AI check's exit statuses and the boot rule: only an AI finding
	// stops decisions at boot, and the other hits are owed.
	for _, want := range []string{
		"Exit status: 0 clean; 1 a hit that is a finding; 3 hits, and none of them a finding (notices and notes only",
		"A switch, a rollback, ah-switch boot and ah-release check fail on 1; a status of 3 is a notice: they pass it, and boot owes it",
		"#### Boot requalification",
		"Only a real AI finding stops decisions at boot.",
		"incomplete: true",
		"There is no seat notice path in the switch today",
		"a no-AI check that exits with a finding or with any status but 0 and 3",
		"Exit status 3 (notices and notes only) passes, and the step line says passed (phase pre) with notices",
		"the run says RUN incomplete, and exits 1: that hit is a finding unless the owner waived it (then NOTICE, RUN incomplete, and exit 3 when nothing else is a finding)",
		"Every hit is a finding, and the exit status is 1, unless it is",
		"Where a file lies decides nothing.",
		"The order is part of the check. The direct AI tests run first, each to completion and on a budget of its own, before any open-ended walk",
		"The test for a binary is a lookup: in each of those folders the check asks for each name by name and never lists the folder",
		"it adds HIT incomplete budget LIMIT (a finding that no waiver covers) to the hits, and the report still lists what the direct tests found.",
		"also when its no-AI check reported only notices, which are owed",
		"needs systemd 256 or newer and checks its own sandbox before it starts the transfer",
		"a no-AI check at boot that reported only notices included (its result is owed, see \"Boot requalification\")",
		"also records the outcome as it was decided, owes it with incomplete: true, and lets decisions run",
		// The owner's waiver of an incomplete result: its file, its line, its modes,
		// and what can never be waived.
		"### Waiving an incomplete result",
		"The owner can waive an incomplete result that is about **one file**, in /etc/authority-host/noaicheck-waivers.",
		"The file and every folder above it must be owned by root and not writable by group or others, and no link",
		"REASON PATH SHA256",
		"REASON is the word of the hit that says why the check is not complete, and no other: unreadable for HIT unreadable /path ..., and for HIT incomplete NAME /path the NAME, one of path, env-syntax, env-source and release-syntax (not the word incomplete: a line names the reason, so a waiver for one reason covers no other reason for the same file; env-file, env-xdg and caddy-import are never waivable, see below);",
		"A line waives only the hit that logged read gave: the log keeps, with each read, the hit it gave (the reason and the detail), and a hit at the same path from anything else (a walk, a folder's open, the release tree's failure) is never waived and marks the path as conflicting, so that no line waives anything at it. A hit about a required file that is not there (env-file, caddy-import) has no file to hash and is never waivable.",
		"HIT incomplete caddy-import <path> | a file a Caddyfile of the candidate release imports (pre, post) that is not there (no waiver covers it: no file was read)",
		"a required file that is not there, an XDG_CONFIG_HOME the check could not use or an input that is not a regular file can never be waived",
		"A file that is not root's, or that lies in a folder that is not root's, or is reached through a link that is not root's, is never waived.",
		"HIT incomplete env-xdg <file> | a startup file sets XDG_CONFIG_HOME to a value the check cannot use: one it cannot resolve, or one given by a file reached only by sourcing, after the sources were resolved (no waiver covers it: whether the folders below it were scanned depends on other files, not on the bytes of this one)",
		"is HIT incomplete env-xdg <file> for the file that gives it, which no waiver covers",
		"SHA256 is the 64 lower-case hexadecimal digits of the bytes of that file, the first field of sha256sum's output",
		"What a line pins is the bytes the check **itself read** from the file in the run",
		"A file that is **not owned by root**, or is writable by group or others, is never waived. **A hit names the path its file was reached by**, not the path of its target: a startup file reached through a link is named by the path it was reached by, and a line for the link's target does not waive it.",
		"A line for that path waives it only when the file, every folder on its way, every link on its way and each link they lead to are owned by root and not writable by group or others (a link's own mode is not asked; the waiver file's own folders must be as plain), and the path still leads to the file the check read, also for a read served from its parse cache",
		"A link a user controls anywhere on the way leaves the hit a finding.",
		"The same holds for a file that two names reach, whichever the check reads first (a user's startup link to a file a trusted path names), and for an environment file a unit names through a link, or a file a release's Caddyfile imports through a link: each name is judged on its own.",
		"The hit stays a finding and the report says so in a NOTE waiver not applied, the file, the folders above it and any link on its way must be owned by root and not writable by group or others to be waived: PATH line.",
		"NOTE waiver not applied",
		"Waive such a file only when its owner (root) has read it and knows what the source resolves to.",
		"One bad line makes the whole file malformed, and nothing it names is waived.",
		"The owner writes a line **after he read the file himself**, as root, from a copy that nobody else can change (the hash and the reading are of the same bytes).",
		"d=$(mktemp -d /root/waive.XXXXXX)",
		"cp -p \"$f\" \"$d/copy\"",
		"less \"$d/copy\"",
		"sha=$(sha256sum \"$d/copy\" | cut -d' ' -f1)",
		// The recipe replaces the line for the same reason and path, and never appends one.
		"The recipe **replaces** the line for the same reason and path and never appends a second one",
		"w=/etc/authority-host/noaicheck-waivers",
		"{ test ! -e \"$w\" || grep -v -F -e \"env-source $f \" \"$w\"; } > \"$d/new\"",
		"printf 'env-source %s %s\\n' \"$f\" \"$sha\" >> \"$d/new\"",
		"install -m 0644 -o root -g root \"$d/new\" \"$w\"",
		"Without the ack the next boot does the same; a boot whose check reports only the same notices for the same release replaces the earlier boot's outcome that is still owed, so owed.json holds one outcome for them, not one per boot",
		"rm -r \"$d\"",
		"The next check prints NOTICE incomplete env-source /etc/profile.d/x.sh in place of the HIT.",
		"HIT incomplete waivers untrusted, malformed or unreadable",
		"Never waivable, because no file pins them: the budget (entries, bytes, time, memory, nesting), a walk's depth, an import chain stopped at its depth bound (caddy-import-depth), a required file that is not there (env-file, caddy-import), an XDG_CONFIG_HOME the check could not use (env-xdg: whether the folders below it were scanned depends on other files, not on the bytes of the one that sets it), an input that is not a regular file, the process list, the package database, the firewall listing, a unit link, a policy of the release and the waiver file itself.",
		"HIT incomplete caddy-import-depth <file>",
		"A source in a function body in a startup file that the check cannot resolve is HIT incomplete env-source FILE too, no longer a NOTE deferred-source.",
		"An incomplete result is a finding wherever it is: only the owner's waiver, by file and sha256, accepts one",
		"decisions stay inhibited until the next boot qualifies current",
	} {
		if !strings.Contains(rf, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	// The boot unit comes by the pull, beside the other bootstrap files.
	i := strings.Index(rf, "#### Boot requalification")
	j := strings.Index(rf, "### The journal and recover")
	if i < 0 || j < i {
		t.Fatal("README.md lacks the section Boot requalification")
	}
	boot := rf[i:j]
	for _, want := range []string{
		"/srv/ah-releases/releases/bootstrap, beside the other bootstrap files",
		`find "$IN/bootstrap/ah-switch-boot.service" -maxdepth 0 \( ! -type f -o -links +1 \) -printf 'not a plain file\n'`,
		`cp -P "$IN/bootstrap/ah-switch-boot.service" /root/ah-bootstrap/`,
		"umount /run/ah-fetch-in",
		"is **not independent evidence**",
		"the independent check is a second builder's sha256sum of the same file",
	} {
		if !strings.Contains(boot, want) {
			t.Errorf("README.md, Boot requalification, does not say %q", want)
		}
	}
	for _, gone := range []string{"as the deploying user", "A sudo rule for the deploying user", "HOST:INCOMING"} {
		if strings.Contains(rf, gone) {
			t.Errorf("README.md still says %q", gone)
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
}

// testAuthorityHostPull checks the owner's procedure for the pull: the export
// folder on the AI host (a chrooted, read-only sftp account with no shell,
// reachable from the authority host's address only), the fetch account and
// the signing key on the authority host, the helper's steps, its fallback,
// the rules for pasting, the hand pull, the removal of the deploying account
// of an older host, and the failure rows. It names only placeholders.
func testAuthorityHostPull(t *testing.T, data string, section func(from, to string) string) {
	export := section("## The export folder on the AI host", "## The signing key and the fetch key on the authority host")
	for _, want := range []string{
		"useradd --system --home-dir /srv/ah-releases --shell /usr/sbin/nologin ah-releases",
		"passwd -l ah-releases",
		"install -d -m 0755 -o NAME -g NAME /srv/ah-releases/releases",
		"Match User ah-releases", "AuthenticationMethods publickey", "AuthorizedKeysFile /etc/ssh/ah-releases.keys",
		"ChrootDirectory /srv/ah-releases", "ForceCommand internal-sftp -R", "AllowTcpForwarding no",
		"AllowAgentForwarding no", "PermitTTY no", "PermitTunnel no",
		`restrict,from="AUTH-ADDR" ssh-ed25519 AAAA...PUBLIC-KEY ah-fetch`,
		"root's so that the AI host's everyday user, and an agent running as that user, cannot add a key",
		"Port 22 from the AI hosts to the authority host stays closed.",
		"Do not change the authority host's firewall for this",
		"SHA256SUMS.sig is never exported, and the helper refuses a release that arrives with one",
		"IPAddressDeny=any", "IPAddressAllow= the AI host's address",
		"outbound TCP from the authority host to AI-HOST-ADDR on the sshd port, and nothing else for the fetch",
		"The fetch has no standing user to name (its dynamic user has no fixed name), so the rule is by destination.",
		"ah-fetch --local DIR ID",
	} {
		if !strings.Contains(export, want) {
			t.Errorf("DEPLOY.md, The export folder, does not say %q", want)
		}
	}
	account := section("## The signing key and the fetch key on the authority host", "## Pull: ah-fetch ID")
	for _, want := range []string{
		// The key: where it lives, how it is made, what it signs for.
		"install -d -m 0700 -o root -g root /root/ataniq-signing",
		"ssh-keygen -t ed25519 -a 100 -C release-signer -f /root/ataniq-signing/owner_ed25519",
		"chmod 0400 /root/ataniq-signing/owner_ed25519",
		`release-signer namespaces="authority-host-release" ssh-ed25519 AAAA...NEW-PUBLIC-KEY release-signer`,
		"ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release /root/sign-test",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /root/sign-test.sig < /root/sign-test",
		`must say Good "authority-host-release" signature for release-signer`,
		"It is written nowhere, never on an AI host and never in a message to the lead",
		"the helper never reads, stores or passes it",
		"Re-pin the AI host's activation signers",
		`namespaces="ataniq.managed.activation.v1"`,
		"Sign the activation record again with the new key",
		"ah-fetch activation is not built yet",
		"Recommended: no copy anywhere. A loss is a rotation",
		"Remove the old line only when neither current nor previous needs it",
		// The rotation points the helper at the new key before the next pull
		// is signed, and the exposed-key case does so before its pull.
		"Point the helper's config at the new key file (SIGN_KEY of /etc/authority-host/fetch.conf), before the next pull",
		"repoint SIGN_KEY at the new key (step 3) before the pull",
		// A fresh host has no /etc/authority-host: it is made first.
		"A fresh host has no /etc/authority-host yet",
		"install -d -m 0755 -o root -g root /etc/authority-host",
		"A signed policy with an unsigned live release is a reboot hazard.",
		"do not reboot the host until a release signed by this key is live",
		"ends failed (decisions inhibited, stop list run), not rolled-back",
		"That key's line leaves only when previous does not need it",
		// The fetch key: no account, a root-only key, the unit's credentials.
		"The fetch has no account",
		"install -d -m 0755 -o root -g root /etc/authority-host/fetch",
		`ssh-keygen -t ed25519 -N "" -C ah-fetch -f /etc/authority-host/fetch/fetch-key`,
		"chmod 0600 /etc/authority-host/fetch/fetch-key",
		"install -m 0644 -o root -g root /dev/null /etc/authority-host/fetch/known_hosts",
		"they reach the unit by LoadCredential=, which reads them as root",
		"/etc/authority-host/fetch/fetch-key.pub",
		// The sandbox of the hand steps is the helper's own systemd-run line.
		"the same systemd-run line that sh ah-fetch --self-test prints as fetch:",
		ahHandUnit,
		ahHandSftp,
		ahHandIn,
		ahHandAfter,
		ahHandSee,
		"Put AI-HOST-ADDR in each of the four places of ahunit that name it (the IPAddressAllow=, the two grep -Fxq checks of the allow list and the message after them; an address, never a name; an IPv6 address without brackets, lowercase and compressed as systemctl show prints it, with /128 in place of /32; the brackets belong only to the destination ah-releases@[ADDRESS] of sftp).",
		"ahafter is the second line the helper runs after every unit that started",
		"After every ahunit or ahsftp below, run ahafter: is-active must say inactive, probe: must say passed, uid: must name a number from 61184 to 65519, and nothing else may print: not a path (a file of the unit's dynamic user outside the fetch folder means a fetch client wrote where it should not), not incomplete look at, not a message of find",
		"it stops the unit (silently: the unit is already gone after a normal run), requires is-active to say inactive, takes the fetch folder back to root (chown root:root, chmod 0700) before anything reads it, says whether the unit's own check of its sandbox passed (probe:, from the marker the unit leaves, see below), lists every file of the unit's dynamic user outside that folder, and prints a line that says to stop when an entry of the fetch folder is not the unit's uid's.",
		// The fetch folder is the unit's user's alone: chown and 0700, never 0777.
		"The fetch folder is the unit's user's alone, never open to anyone else**: it is root's and 0700, a privileged ExecStartPre= gives it to the unit's dynamic user (chown ah-fetch-hand, then chmod 0700) just before the command starts, and ahafter takes it back (chown root:root, chmod 0700) before anything reads it, and prints an entry of the fetch folder is not the fetch's, or it could not be looked at: another account wrote there: do not go on when any entry of it belongs to another uid than the unit's",
		"The unit has no terminal and its input is /dev/null",
		"with its input from /dev/null (the line ends </dev/null: no terminal, pipe or other descriptor of your root shell reaches the unit, whatever it runs, the key scan included)",
		"sftp's batch is a credential of the unit, LoadCredential=batch:, read with -b, never its input: you write the batch into /var/lib/ah-fetch/hand.batch before each run",
		"A privileged step before the unit's own check reads systemctl show and stops the unit, with a line that begins ah-fetch probe:, unless the unit is in system.slice, its IPAddressDeny is any, its IPAddressAllow is exactly AI-HOST-ADDR, and neither system.slice nor -.slice sets any IPAddressAllow: the allow lists of a parent slice are added to the unit's, so an allow there would widen the unit while the probe's connect still failed.",
		"that a host firewall does not give the probe the same result without the unit's own rule (a firewall that drops loopback port 9 gives Connection timed out whether or not the unit's rule is in force, and the property check reads what systemd was told, not what the kernel enforces), and that the eBPF filter is attached to the unit's cgroup (it is inferred from the properties and the two failed connects, never read from the kernel)",
		"The parent slices the helper checks are system.slice and -.slice, and the unit must be in system.slice.",
		"a text that differs stops the run with its own line, never with a pass",
		"A host with no ::1 on its loopback (IPv6 switched off) fails the IPv6 connect with another line and is refused: enable ::1 on lo. An AI host at ::1 is refused",
		"every find ended without an error: a mount root cannot read, a FUSE mount included, makes it incomplete",
		"and its marker /var/lib/ah-fetch/hand.probe.ok",
		"A privileged step right after it writes the marker hand.probe.ok, which only a unit that passed the check leaves, and which the unit's user cannot write.",
		"A line ah-fetch probe: in the output of the command with probe: passed is not the unit's: the AI host's client printed it, so treat the AI host as hostile; with probe: not passed it is the unit's own, and the command never ran.",
		"ahafter removes the uid file, the marker and the hand.net.* files, so that the next run never reads an old one.",
		"a FUSE mount included, and prints what it finds through cat -v, so that a name made of control bytes shows as text.",
		"Its last ExecStartPre= without a + is the unit's own check of its sandbox: it stops the unit before the command starts, with a line that begins ah-fetch probe:, unless the unit has a seccomp filter, no new privileges and no capability, /proc/1 and /proc/sys are not there, the name service knows the unit's user (id -un), the unit's cgroup holds the memory and task limits, and a connect to 127.0.0.1 and a connect to ::1 (addresses outside the allow rule) each fail with Operation not permitted or Connection timed out.",
		"sees a /run that is empty but for the fetch folder, the credentials and the one socket /run/systemd/userdb/io.systemd.DynamicUser",
		"The helper signs only with a key that is a regular file (a link is refused), owned by root and with no access for group or others",
		"a regular file owned by root with no access for group or others",
		"ahunit ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR </dev/null > /root/ai-host.key 2> /var/lib/ah-fetch/keyscan.err",
		"Read the AI host's host key with the authority host's own ssh-keyscan, run in the sandbox, never by pasting it",
		"install -m 0644 -o root -g root /root/ai-host.key /etc/authority-host/fetch/known_hosts",
		// The config: an address, never a name.
		"/etc/authority-host/fetch.conf, root:root, not writable by group or others",
		"read line by line as KEY=VALUE, never sourced",
		"AI_HOST=AI-HOST-ADDR", "AI_PORT=22", "SIGN_KEY=/root/ataniq-signing/owner_ed25519",
		"AI_HOST is required for a pull and must be an address: an IPv4 address, or an IPv6 address (in brackets or not). A name is refused",
		"the unit's network rule is an address, and a name could answer with another",
		"A line of another key is refused (fetch.conf line N: unknown key)",
		"--local and --resume read the file when it is there and need no AI_HOST",
		// "Prove it": the two batches, in the sandbox.
		`printf 'ls /\n' > /var/lib/ah-fetch/hand.batch ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/probe.out 2>&1; echo "sftp exit: $?"`,
		"The batch of each run is the file /var/lib/ah-fetch/hand.batch, which you write first: the unit's input is /dev/null, so no batch can be piped in.",
		"rm /var/lib/ah-fetch/probe.out /var/lib/ah-fetch/hand.batch umount /run/ah-fetch-in",
		"ahunit ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR </dev/null > /root/ai-host.key 2> /var/lib/ah-fetch/keyscan.err ahafter cat -v /var/lib/ah-fetch/keyscan.err rm -f /var/lib/ah-fetch/keyscan.err wc -l < /root/ai-host.key",
		"The unit's error output goes to that root file, not away: when the unit's own check of its sandbox stops the run, ahafter says probe: not passed and the file holds the line ah-fetch probe: ... that names the setting that is not in force, so read it before anything else, and stop there",
		"ahafter after each must print inactive, probe: passed, a uid: line and nothing more",
		"ahafter prints inactive, probe: passed and a uid: line, and nothing more (stop at anything else), and the cat -v after it prints nothing or only what ssh-keyscan itself says.",
		`printf 'put /etc/hostname /releases/probe\n' > /var/lib/ah-fetch/hand.batch ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/probe.out 2>&1; echo "sftp exit: $?"`,
		"must print releases and no other name",
		"sftp exit: is not 0",
		"must end with a timeout or Connection refused; Permission denied means port 22 is open and fails this proof",
		"sshd -T -C user=ah-releases,host=AUTH-ADDR,addr=AUTH-ADDR",
	} {
		if !strings.Contains(account, want) {
			t.Errorf("DEPLOY.md, The signing key and the fetch key, does not say %q", want)
		}
	}
	// The folder of the host's files is made before the signers file is written.
	if mk, w := strings.Index(account, "install -d -m 0755 -o root -g root /etc/authority-host"), strings.Index(account, "The signers file."); mk < 0 || w < 0 || mk > w {
		t.Errorf("DEPLOY.md makes /etc/authority-host after it writes the signers file (positions %d %d)", mk, w)
	}
	pull := section("## Pull: ah-fetch ID", "## The first deploy")
	for _, want := range []string{
		"share/ah-fetch, listed in SHA256SUMS and covered by the owner's signature",
		"install -m 0755 -o root -g root /opt/authority-host/current/share/ah-fetch /usr/local/sbin/ah-fetch",
		"diff -u /usr/local/sbin/ah-fetch /opt/authority-host/current/share/ah-fetch | cat -v",
		"never replacing itself",
		"sudo ah-fetch ID",
		"in tmux, in the owner's own session, with an id typed by hand, never pasted from a message",
		"/run/ah-fetch-in", "no terminal", "never raw",
		"in systemd's own service sandbox, not in one the helper built",
		"setsid -w systemd-run --wait --pipe --collect --quiet",
		"fetch: (the whole command line of the fetch, setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no --unit=ah-fetch-SUFFIX -p DynamicUser=yes ...: the hand steps below use the same line, which ends </dev/null, with the batch as a credential), second line:, systemd: (the systemd floor, the unit's network rule and its own check of its sandbox, and the marker it leaves), hidden: (the host's /dev/shm, /dev/mqueue and /dev/hugepages, /run and /var, which the unit does not see, and the socket paths that stay reachable), timeout: (a fetch took longer than 600 seconds only by the measured time, never by an exit code), tools: (the list above), id grammar:, tree digest: (the command a second builder runs for the tree digest, see \"What the owner compares, and against what\"), fetch folder:, fetch key and known_hosts:, limits:, manifest values:, sign:, verify: and switch:",
		"DynamicUser=yes", "a private keyring and IPC, a /dev of its own with the host's /dev/shm, /dev/mqueue and /dev/hugepages hidden (PrivateDevices=yes alone binds them into it; InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages: sftp needs none, and a hijacked client then makes no file or queue there for another process of the authority host to see), and a /tmp and /var/tmp of its own in memory, not on the host's disk (PrivateTmp=disconnected: a tmpfs that MemoryMax= bounds)",
		"setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no (so that the line --self-test prints is exactly what sh gets)",
		"ProtectSystem=strict, ProtectHome=yes, ReadWritePaths= and BindPaths= that folder only",
		"a /run that is an empty read-only tmpfs but for the one socket /run/systemd/userdb/io.systemd.DynamicUser (read-only: ssh looks up the dynamic user through nss-systemd there; the other sockets of userdb, the multiplexer, the name-service one that runs the host's NSS modules, systemd-homed and systemd-machined, are not there), the fetch folder and the credentials (TemporaryFileSystem=/run:ro), a /var that is an empty read-only tmpfs (TemporaryFileSystem=/run:ro /var:ro: only the helper's own privileged ExecStartPre= steps use /var/lib/ah-fetch, and they run outside the unit's namespace; /var/tmp is the unit's own tmpfs)",
		"a denied call fails with EPERM (SystemCallErrorNumber=EPERM) instead of killing the process, so that a hijacked client that makes denied calls in children, up to TasksMax= for the whole run, makes no stream of kills for the kernel to log and no log to rotate older entries out",
		"What stays reachable besides: the one userdb socket above, and every socket of the abstract namespace",
		"less the keyring calls (@keyring: the unit's uid keeps no key after it ends) and io_uring (RestrictAddressFamilies= does not cover a socket made through it)",
		"A socket file of the authority host is out of reach only where its folder is hidden: everything under /run but the one socket above",
		"everything under /var, the homes and /run/user (ProtectHome=yes), and /tmp, /var/tmp and /dev, which are the unit's own. Linux lets a process connect to a socket file on a read-only mount, so a socket file in any other folder (/etc, /usr, /srv, /opt, /mnt, /media), which the unit sees read-only, stays reachable when its mode lets the unit's user connect: the authority host should keep none there that others may write to.",
		"every socket of the abstract namespace of the host's network namespace, which no file hides",
		"its last ExecStartPre= without a + (so under the same sandbox) stops the unit, and so the run before sftp starts, unless /proc/self/status shows Seccomp: 2, NoNewPrivs: 1 and an all-zero CapBnd and CapEff, /proc/1 and /proc/sys are not there (ProtectProc=invisible and ProcSubset=pid, which need a kernel with hidepid and subset= per mount), id -un names the unit's own user (the name service knows the dynamic user), the unit's cgroup holds memory.max 1073741824 and pids.max 32 (MemoryMax= and TasksMax=, which do nothing when the controllers are not on for the unit; they bound the tmpfs of /tmp and /var/tmp and the forks), and a TCP connect to an address outside the allow rule, over IPv4 (127.0.0.1, or 127.0.0.2 when the AI host is 127.0.0.1) and over IPv6 (::1), fails with the whole line ssh: connect to host ADDRESS port 9: Operation not permitted or ssh: connect to host ADDRESS port 9: Connection timed out, and no other (a refusal, a working connect, or timed out during banner exchange, which a connect that works to a silent listener gives, does not count; a host firewall that drops loopback port 9 gives the second line without the address rule, and the message of the probe says that the rule is not in force or that this ssh words its connect line differently)",
		"Before it, a privileged step (ExecStartPre=+, outside the sandbox, so it can ask systemd) reads the unit's properties with systemctl show and stops the unit unless the unit is in system.slice, its IPAddressDeny is any (0.0.0.0/0 ::/0), its IPAddressAllow is the AI host's address and nothing else (the address, or the address with its full prefix, /32 or /128: an IPv6 address has to be written in fetch.conf as systemctl show prints it, lowercase and compressed, and the message shows what systemctl said), and neither system.slice nor -.slice sets any IPAddressAllow (the allow lists of a parent slice are added to the unit's, so an allow there would widen the unit while the probe's connect still failed)",
		"that a host firewall does not give the probe the same result without the unit's own rule (the probe cannot tell a rule of the unit from a firewall that drops loopback port 9, and the property check reads what systemd was told, not what the kernel enforces), and that the eBPF program is attached to the unit's cgroup (it is inferred from the properties and the failed connects, never read from the kernel)",
		"The parent slices it checks are system.slice and -.slice.",
		"The exact text that systemctl show prints for these properties is taken from systemd's documentation and has not been tried on a host: the first pull is the first run, and a text that differs stops the run with its own line, never with a pass.",
		"A host with no ::1 on its loopback (IPv6 switched off) fails the IPv6 connect with another line and is refused: enable ::1 on lo. An AI host at ::1 is refused (the IPv6 connect goes there; the message is fetch.conf line N: AI_HOST is ::1, the address the unit's own check connects to over IPv6 to see its address rule hold: the AI host is another machine).",
		"A privileged step right after the probe (ExecStartPre=+) writes the marker probe.ok in the root-only work folder: only a unit that passed the check leaves it, and the dynamic user cannot write there. The helper says that the check failed only when the marker is absent; with the marker there, a line like the check's in the output is the AI host's (the client prints what the server sends), and the helper says so and treats the host as hostile, and it looks for such a line whatever the client's exit status, a fetch that ended well included. The same marker decides whether No such file and No space left in the output are read at all, and both are worded as the AI host's claim, never as the helper's finding",
		"No space left becomes too large or too many entries only from the helper's own measure of the fetch folder (its blocks and entries against the size and inodes of its tmpfs) and otherwise is quoted as the AI host's words about a folder that is not full.",
		"started with its input from /dev/null: the batch is a credential of the unit (LoadCredential=batch:, read with sftp -b), not its input, and systemd-run --pipe would pass its own input to the unit, so no terminal, pipe or other descriptor of the owner's session reaches the unit or the client.",
		// The fetch folder is the unit's dynamic user's alone, never 0777.
		"The fetch folder is never open to anyone but the unit's dynamic user: it is root's and 0700, a privileged ExecStartPre= of the unit gives it to the unit's user (chown to the unit's user, chmod 0700, never 0777) just before sftp starts, and another writes the dynamic uid into a file of the helper's own work folder.",
		"As soon as the unit is gone, and before anything reads the folder, the helper gives it back (chown root:root, chmod 0700), and after the scan for stray files it refuses any entry of it that the dynamic uid does not own (an entry of the fetch folder is not the fetch's (PATH): another account wrote there; treat the accounts of this host as hostile and do not go on",
		"a writable FUSE mount is looked at too, by a find of its own, and one that cannot be looked at stops the run with a message that names it",
		"A look is clean only when every find recorded a status of 0 and wrote nothing on its standard error: any other status, a status that was not recorded, or any line on standard error is an incomplete look, which stops the run, keeping and naming any file it did find",
		"the look was incomplete too (WHY), so there can be more",
		"It takes the tree digest of the stage",
		"tree sha256:, the digest of the release folder's files with their executable bits and of its folders, and the exact command a second builder runs for it",
		"The comparison with the live release is a set of sorted lists, each merged in one pass",
		"every producer and every write of a comparison file is checked: when one fails, the helper stops before the digests and the signing prompt with the comparison with the live release is incomplete (WHY): nothing was signed; look at the state folder and the disk (full or read-only?) and run again (the log's result is compare-failed)",
		"(switched, kept, refused, fetch-failed, compare-failed, switch-failed, interrupted or dropped)",
		"It repeats the SHA-256 of SHA256SUMS, the tree digest and that summary just above the prompt",
		// A hash printed on the AI host is not independent evidence; the second builder is.
		"A compromised AI host prints the digest of whatever it serves. **A hash printed on the AI host is not independent evidence**: it controls both the file it serves and the hash it prints for it, so typing that hash by hand on the authority host protects the transfer and nothing more.",
		"That holds for the first root executable of a fresh host (the switch binary and host-bootstrap.sh of step 3 of \"The first deploy\", which root runs on the strength of such a hash), for the boot unit and the baseline's checker (the same kind of hash), and for every release: both digests the helper shows are of the bytes the AI host served.",
		"**The second builder's rebuild is the independent check, and it is recommended, not optional, for a fresh host's bootstrap and for any release whose summary shows a program change**",
		"A second builder is a machine that is not the AI host that built the release and does not take its source from it: a clean checkout of the tag from the code host, the toolchain pinned in .go-version",
		"**For a release, two digests**, both of which the helper prints, repeats just above the signing prompt and logs, and both of which must match:",
		`sha256sum RELEASE-FOLDER/SHA256SUMS | cut -d' ' -f1`,
		"the tree digest (the line tree sha256:), which also covers every file's executable bit and every folder, and so an executable bit changed or an empty folder added, which SHA256SUMS does not show",
		ahTreeCmd("RELEASE-FOLDER"),
		"**For the bootstrap files** (host-bootstrap.sh, the switch binary, and the boot unit), the digests are of the copies in /root/ah-bootstrap (step 3 of \"The first deploy\")",
		"must equal what sha256sum prints for the copies on the authority host, **and** the hash you pass to --switch-sha256. The hash printed on the AI host in step 1 is only the transfer's check.",
		"Not checked: LimitFSIZE= (a limit that cannot be off). The properties were tried in a user manager's unit, which has no dynamic user and no /run/systemd/userdb, so the dynamic user's lookup (id -un above), the mounts over the read-only /run and /var and the cgroup path have never run as a system unit before your host runs them. On a host that follows this guide the first system-unit runs are the key scan of \"The fetch key\" (step 4) and the proof of step 6, each before any pull, so a fault of one of them shows there first, as a line ah-fetch probe:; any of them that fails stops the run before sftp.",
		"That the fetch took longer than 600 seconds is told by the measured time alone, never by an exit code: the client's exit code is the AI host's to choose, so systemd-run exit 124, 137 or 143 after a shorter time is a failed fetch whose exit code the AI host can choose, and the helper says so.",
		"prints one line, files owned by uid N outside the fetch folder: COUNT[ (K of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid N finds them)]; the list (names of letters, digits and ._@+-/ only) is in /var/lib/ah-fetch/owned.list; the first ones: (the part in square brackets only when there are such files; COUNT is at least COUNT when the list was cut at 100000 lines), and then the first ten, cut to 80 bytes.",
		"a file whose name has any other byte is counted but not listed, and the first line of the list, not listed: (K of them ...), says how many.",
		"The uid must be one of systemd's range for dynamic users, 61184 to 65519, or the run stops",
		"A dynamic uid is handed out again, so a file of a stopped DynamicUser= service from before keeps it: a hit can be such a stale file, and each file is to be judged",
		"refuses a systemd older than 256 (systemctl --version), the oldest whose properties the unit needs (PrivateTmp=disconnected is 256, systemd-run's --expand-environment 254, PrivateIPC 248, ProtectProc, ProcSubset and LoadCredential 247), before it starts anything",
		"and the signing key (SIGN_KEY: a regular file, not a link, root-owned, with no access for group or others)",
		"Read systemctl --version first: the unit needs systemd 256 or newer, as the helper does.",
		"no new privileges, no capability (empty bounding and ambient sets), no namespaces, no SUID or SGID file",
		"the system calls of @system-service on the native architecture",
		"limits for memory (1G), tasks (32), file size (512 MiB) and run time (600 s)",
		"IPAddressDeny=any, IPAddressAllow= that address",
		"reach it by LoadCredential= and nothing else",
		"Afterwards the helper stops the unit (that ends every process of the fetch",
		"if a unit of the fetch is left (systemctl is-active)",
		"if any file owned by the unit's dynamic uid exists outside the fetch folder",
		"/var/lib/ah-fetch/owned.list",
		"strips the setuid, setgid and sticky bits and the write bits of group and others (chown -R root:root, chmod -R go-w,u-s,g-s,a-t)",
		"It removes the stage on every exit, whatever the outcome, also a refusal before any import, unless it is kept on purpose",
		"AI_HOST, which must be an address",
		"/etc/authority-host/fetch/fetch-key is a regular file, root-owned, with no access for group or others",
		"/etc/authority-host/fetch/known_hosts is a regular file, root-owned and not group- or other-writable",
		"a path that came from the AI host is printed cut to 80 bytes",
		"ah-fetch --self-test: nothing was run, read or written",
		"fetch key and known_hosts:",
		"the counter is above /var/lib/authority-host/highest-counter and at most 8 above it",
		"--counter-jump N", "no unexpected change",
		"changes are MANIFEST (when only its id, counter and commit differ, key by key) and a unit file that is byte-equal to the live one once the live release's id is replaced by the new id",
		"N unexpected changes: read each one, or compare a second builder's digests (both: SHA256SUMS and tree), before signing",
		"(a program: not shown)",
		// The helper's usage, its tool list and its exit statuses, as it prints them.
		"usage: ah-fetch [--counter-jump N] ID", "ah-fetch [--counter-jump N] --local DIR ID", "ah-fetch --resume ID", "ah-fetch --drop ID", "ah-fetch --self-test",
		"systemd-run systemctl sftp ssh-keygen setsid flock sh timeout mount umount mktemp mkdir rm cp chown chmod find sort comm cut grep sed sha256sum cat diff cmp env id sleep wc du date head",
		"Exit status: 0 done; 1 refused or failed after it started (the stage is removed unless it was kept on purpose); 2 refused before it made anything.",
		"manifest values:",
		"from the mount point of every local filesystem of /proc/self/mounts that is not read-only",
		"it requires that the fetch made exactly releases/ID",
		"At the start of a run the helper prints a notice when current/share/ah-fetch differs from the installed copy",
		"at most 128 bytes to a name, 16 folders deep and 512 bytes to a path",
		"go_version, built_on and package_snapshot are each 1 to 128 bytes of letters, digits and ._:+-",
		"mode changed PATH: OLD -> NEW",
		"/var/lib/ah-fetch/fetch.out",
		"typed-twice=yes or typed-twice=no",
		// The install: the signature of current is verified first.
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS",
		"nothing is installed from an unsigned release",
		"changed, holds control bytes: not shown",
		"The id he types is never printed, logged or passed on by the helper (the terminal itself does echo it, as he types it)",
		"with a cleared environment",
		"ah-switch --dry --from STAGE ID",
		"the helper ignores hangup, interrupt and terminate",
		"The owner types the ack himself, in his own words; the helper never types it for him",
		"ah-fetch --local DIR ID",
		"every check, the signature and the switch are the same",
		"ah-fetch --resume ID", "ah-fetch --drop ID", "ah-fetch --self-test",
		"A stage without a marker is never used",
		"prove that the release is what its commit would build",
		"A compromised AI host prints the digest of whatever it serves",
		"compare all 40 hex digits",
		// The rules for pasting.
		"Paste one line at a time. Read it on the authority host's screen before Enter.",
		"Never paste into the authority host's root shell a text the AI host produced at run time: a host key, a digest, an id.",
		"type ids by hand",
		// The pull by hand: the helper's own sandbox, the same second line, the
		// same stage and the same checks of the MANIFEST.
		"the fetch runs in the same sandbox",
		"as the unit ah-fetch-hand",
		"ahin; IN=/run/ah-fetch-in/in",
		`printf 'get -R -p /releases/EXPORT %s/EXPORT\n' "$IN" > /var/lib/ah-fetch/hand.batch ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/fetch.out 2>&1; echo "sftp exit: $?"`,
		`ahafter ls -A "$IN" | ahsee`,
		"it has taken the fetch folder back (chown root:root, chmod 0700) before you read anything",
		"an entry in it that the unit's uid does not own, means a fetch client or another account wrote where it should not: do not go on, and treat the AI host as hostile",
		"is-active must say inactive",
		`ls -A "$IN" | ahsee must print EXPORT and nothing else`,
		"Check it the way the helper does, **before any copy**",
		"a hard-linked file that a recursive copy turns into independent files would pass the same check afterwards",
		`D="$IN/EXPORT"`,
		`find "$D" -mindepth 1 | wc -l`,
		`find "$D" -type f -size +524288k -printf '%P\n' | ahsee`,
		`du -sk --apparent-size "$D"`,
		`find "$D" -mindepth 1 -name '*[!A-Za-z0-9._@+-]*' -printf '%P\n' | ahsee`,
		`find "$D" -mindepth 1 -printf '%f\n' | LC_ALL=C awk 'length > 128' | ahsee`,
		`find "$D" -mindepth 1 -printf '%P\n' | LC_ALL=C awk 'length > 512' | ahsee`,
		`find "$D" -mindepth 17 -type d -printf '%P\n' | ahsee`,
		`find "$D" ! -type f ! -type d -printf '%P\n' | ahsee`,
		`find "$D" -type f -links +1 -printf '%P\n' | ahsee`,
		"Run the checks of step 2 again, with D=\"$S\" as their first line",
		"**The counter rule**, as a command",
		`HF=/var/lib/authority-host/highest-counter`,
		`N=$(sed -n 's/^[[:space:]]*counter[[:space:]]*:[[:space:]]*//p' "$S/MANIFEST" | sed 's/[[:space:]]*$//')`,
		`[ "${N:-0}" -gt "${H:-0}" ] && [ "${N:-0}" -le $((${H:-0} + 8)) ] && echo counter-ok`,
		`[ "${N:-0}" = "$(printf '%s' ID | sed 's/-.*//; s/^0*//')" ] && echo counter-of-id`,
		ahTreeCmd(`"$S"`),
		"sha256sum \"$S/SHA256SUMS\" | cut -d' ' -f1",
		"Against a second builder's rebuild of the same commit they are the independent check",
		`test -d "$D" -a ! -L "$D" && echo real-folder`,
		"The first line of the check must print real-folder",
		"(cd /opt/authority-host/current && find . -type f -perm /111 | LC_ALL=C sort) > /root/exec-live.txt",
		"(cd \"$S\" && find . -type f -perm /111 | LC_ALL=C sort) > /root/exec-new.txt",
		"diff /root/exec-live.txt /root/exec-new.txt | cat -v",
		"(cd /opt/authority-host/current && find . -type d | LC_ALL=C sort) > /root/dirs-live.txt",
		"(cd \"$S\" && find . -type d | LC_ALL=C sort) > /root/dirs-new.txt",
		"diff /root/dirs-live.txt /root/dirs-new.txt | cat -v",
		"rm -r \"$S\" /root/have.txt /root/listed.txt /root/exec-live.txt /root/exec-new.txt /root/dirs-live.txt /root/dirs-new.txt",
		"cp -R -P --preserve=mode \"$IN/EXPORT/.\" \"$S/\"",
		"chown -R root:root \"$S\"; chmod -R go-w,u-s,g-s,a-t \"$S\"",
		"setuid, setgid and sticky bits stripped as the helper does",
		`for k in id counter commit built_on go_version package_snapshot; do printf '%s ' "$k"; grep -cE "^[[:space:]]*$k[[:space:]]*:" "$S/MANIFEST"; done`,
		`grep -E '^[[:space:]]*(go_version|built_on|package_snapshot)[[:space:]]*:' "$S/MANIFEST" | sed 's/^[^:]*:[[:space:]]*//; s/[[:space:]]*$//' | grep -cvE '^[A-Za-z0-9._:+-]{1,128}$'`,
		"a commit of lowercase hex (7 to 64 digits) that starts with the id's short commit",
		"go_version, built_on and package_snapshot of 1 to 128 bytes of letters, digits and ._:+-",
		"when a current release exists that file must be there, a regular file, and hold a number",
		"sha256sum -c --strict --quiet SHA256SUMS",
		`cut -c67- "$S/SHA256SUMS" | grep -cE '(^|/)\.\.?(/|$)|^/|//|/$'`,
		`ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release "$S/SHA256SUMS"`,
		`ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s "$S/SHA256SUMS.sig" < "$S/SHA256SUMS"`,
		`ah-switch --dry --from "$S" ID`, `ah-switch --from "$S" ID`,
		"only-the-id",
	} {
		if !strings.Contains(pull, want) {
			t.Errorf("DEPLOY.md, Pull: ah-fetch ID, does not say %q", want)
		}
	}
	// The fetch never runs as root on the AI host's bytes with a terminal: every
	// sftp the manual shows runs in the fetch's sandbox, through ahsftp, with no
	// terminal, from the one key and the one known-hosts file as credentials, and
	// no agent.
	for _, line := range strings.Split(data, "\n") {
		if strings.Contains(line, " sftp ") && strings.Contains(line, "exec sftp") {
			for _, want := range []string{
				"exec sftp -F /dev/null -b \"$CREDENTIALS_DIRECTORY/batch\" -i \"$CREDENTIALS_DIRECTORY/fetch-key\"",
				"-o IdentitiesOnly=yes", "-o IdentityAgent=none", "-o BatchMode=yes", "-o StrictHostKeyChecking=yes",
				"-o GlobalKnownHostsFile=/dev/null", "-o UserKnownHostsFile=\"$CREDENTIALS_DIRECTORY/known_hosts\"",
				"-o ProxyCommand=none", "-o ClearAllForwardings=yes", "-o ForwardAgent=no",
			} {
				if !strings.Contains(line, want) {
					t.Errorf("DEPLOY.md shows an sftp command without %q: %s", want, line)
				}
			}
		} else if strings.Contains(line, " sftp ") && !strings.Contains(line, "systemctl sftp ssh-keygen") {
			t.Errorf("DEPLOY.md runs sftp outside the sandbox: %.100s", line)
		}
		// The unit's input is /dev/null: a batch is a file, never a pipe.
		if strings.Contains(line, "| ahsftp") || strings.Contains(line, "-b -") {
			t.Errorf("DEPLOY.md pipes a batch into the unit, whose input is /dev/null: %.100s", line)
		}
		if strings.HasPrefix(strings.TrimSpace(line), "ahsftp ") && !strings.Contains(line, "ah-releases@AI-HOST-ADDR") {
			t.Errorf("DEPLOY.md runs ahsftp without the destination ah-releases@AI-HOST-ADDR: %.100s", line)
		}
	}
	// The same sandbox as the helper's: every property the helper's line names
	// is in the manual's ahunit, once.
	if n := strings.Count(data, "ahunit() {"); n != 1 {
		t.Fatalf("DEPLOY.md defines ahunit %d times", n)
	}
	def := data[strings.Index(data, "ahunit() {"):]
	def = def[:strings.Index(def, "\n")]
	for _, prop := range []string{
		"DynamicUser=yes", "KeyringMode=private", "PrivateTmp=disconnected", "PrivateIPC=yes", "PrivateDevices=yes",
		"ProtectSystem=strict", "ProtectHome=yes", "NoNewPrivileges=yes", "CapabilityBoundingSet=", "AmbientCapabilities=",
		"RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "LockPersonality=yes", "MemoryDenyWriteExecute=yes",
		"RestrictRealtime=yes", "SystemCallFilter=@system-service", "SystemCallArchitectures=native",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes", "ProtectControlGroups=yes",
		"ProtectClock=yes", "ProtectHostname=yes", "ProtectProc=invisible", "ProcSubset=pid", "MemoryMax=1G",
		"TasksMax=32", "LimitFSIZE=536870912", "RuntimeMaxSec=600", "TimeoutStopSec=10", "IPAddressDeny=any",
		"IPAddressAllow=AI-HOST-ADDR", "ReadWritePaths=/run/ah-fetch-in",
		"BindReadOnlyPaths=/run/systemd/userdb/io.systemd.DynamicUser", "BindPaths=/run/ah-fetch-in", "SystemCallErrorNumber=EPERM",
		"LoadCredential=fetch-key:/etc/authority-host/fetch/fetch-key", "LoadCredential=known_hosts:/etc/authority-host/fetch/known_hosts",
		"LoadCredential=batch:/var/lib/ah-fetch/hand.batch",
	} {
		if strings.Count(def, " -p "+prop+" ") != 1 {
			t.Errorf("DEPLOY.md's ahunit lacks the property %q of the helper's systemd-run line", prop)
		}
	}
	if !strings.Contains(def, " -p 'RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX' ") {
		t.Error("DEPLOY.md's ahunit lacks RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX")
	}
	// The syscall deny list, the expansion switch and the unit's own probe
	// (its last ExecStartPre=, without the + that would lift the sandbox) are
	// the helper's, word for word.
	for _, want := range []string{
		" --quiet --expand-environment=no --unit=ah-fetch-hand ",
		" -p 'SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register' ",
		" -p 'InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages' ",
		" -p 'TemporaryFileSystem=/run:ro /var:ro' ",
		// The folder is given to the unit's user and closed, never opened to everyone.
		" -p 'ExecStartPre=+/usr/bin/chown ah-fetch-hand /run/ah-fetch-in/in' -p 'ExecStartPre=+/usr/bin/chmod 0700 /run/ah-fetch-in/in' ",
		" -p 'ExecStartPre=+/usr/bin/sh -c \"/usr/bin/id -u ah-fetch-hand >/var/lib/ah-fetch/hand.uid\"' ",
		// The privileged check of the unit's network rule, before the probe.
		"/usr/bin/systemctl show -p Slice --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.slice && /usr/bin/grep -Fxq system.slice /var/lib/ah-fetch/hand.net.slice || { echo \\\"ah-fetch probe: the unit is not in system.slice (its parent slices are not the ones this helper checked)\\\" >&2; ",
		"/usr/bin/systemctl show -p IPAddressDeny --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.deny && { /usr/bin/grep -Fxq \\\"0.0.0.0/0 ::/0\\\" /var/lib/ah-fetch/hand.net.deny || /usr/bin/grep -Fxq \\\"::/0 0.0.0.0/0\\\" /var/lib/ah-fetch/hand.net.deny; } || { echo \\\"ah-fetch probe: the IPAddressDeny of the unit is not any (0.0.0.0/0 ::/0): the address rule is not what was asked for (systemctl show says the lines below)\\\" >&2; ",
		"{ /usr/bin/grep -Fxq AI-HOST-ADDR /var/lib/ah-fetch/hand.net.allow || /usr/bin/grep -Fxq AI-HOST-ADDR/32 /var/lib/ah-fetch/hand.net.allow; } || { echo \\\"ah-fetch probe: the IPAddressAllow of the unit is not exactly the address of the AI host, AI-HOST-ADDR (systemctl show says the lines below: an IPv6 address has to be written in fetch.conf as systemctl shows it)\\\" >&2; ",
		"/usr/bin/systemctl show -p IPAddressAllow --value -- system.slice >/var/lib/ah-fetch/hand.net.sallow && /usr/bin/grep -Eqx \\\"\\\" /var/lib/ah-fetch/hand.net.sallow && ! /usr/bin/grep -Eq . /var/lib/ah-fetch/hand.net.sallow || { echo \\\"ah-fetch probe: system.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)\\\" >&2; ",
		"/usr/bin/systemctl show -p IPAddressAllow --value -- -.slice >/var/lib/ah-fetch/hand.net.rallow && /usr/bin/grep -Eqx \\\"\\\" /var/lib/ah-fetch/hand.net.rallow && ! /usr/bin/grep -Eq . /var/lib/ah-fetch/hand.net.rallow || { echo \\\"ah-fetch probe: -.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)\\\" >&2; ",
		" -p 'ExecStartPre=/usr/bin/sh -c \"/usr/bin/grep -Eqx \\\"Seccomp:[[:space:]]+2\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Eqx \\\"NoNewPrivs:[[:space:]]+1\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit can gain privileges (NoNewPrivs is not 1)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Eqx \\\"CapBnd:[[:space:]]+0+\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has a capability bounding set (CapBnd is not zero)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Eqx \\\"CapEff:[[:space:]]+0+\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has an effective capability (CapEff is not zero)\\\" >&2; exit 1; }; ",
		"[ ! -e /proc/1 ] || { echo \\\"ah-fetch probe: the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)\\\" >&2; exit 1; }; ",
		"[ ! -e /proc/sys ] || { echo \\\"ah-fetch probe: the unit sees /proc/sys (ProcSubset=pid is not in force)\\\" >&2; exit 1; }; ",
		"/usr/bin/id -un >/dev/null 2>&1 || { echo \\\"ah-fetch probe: the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Fxq 1073741824 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/memory.max || { echo \\\"ah-fetch probe: the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Fxq 32 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/pids.max || { echo \\\"ah-fetch probe: the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)\\\" >&2; exit 1; }; ",
		"/usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 127.0.0.1 2>&1 </dev/null | /usr/bin/grep -Eqx \\\"ssh: connect to host 127.0.0.1 port 9: (Operation not permitted|Connection timed out)\\\" || { echo \\\"ah-fetch probe: a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)\\\" >&2; exit 1; }; ",
		"/usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 \\\"[::1]\\\" 2>&1 </dev/null | /usr/bin/grep -Eqx \\\"ssh: connect to host ::1 port 9: (Operation not permitted|Connection timed out)\\\" || { echo \\\"ah-fetch probe: an IPv6 connect to ::1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force for IPv6, this host has no ::1 on its loopback, or this ssh words its connect line differently)\\\" >&2; exit 1; }; ",
		"\"' -p 'ExecStartPre=+/usr/bin/sh -c \"echo ok >/var/lib/ah-fetch/hand.probe.ok\"' -- \"$@\" </dev/null; }",
	} {
		if !strings.Contains(def, want) {
			t.Errorf("DEPLOY.md's ahunit lacks %q of the helper's systemd-run line", want)
		}
	}
	// The hand unit is the helper's line and never opens the fetch folder to everyone;
	// its input is /dev/null.
	if !strings.Contains(data, "\n   "+ahHandUnit+"\n") {
		t.Error("DEPLOY.md's ahunit is not the helper's own line of --self-test (unit ah-fetch-hand, folder /run/ah-fetch-in/in, files hand.*)")
	}
	for _, bad := range []string{"chmod 0777", "ExecStartPre=+/usr/bin/chmod 0777"} {
		if strings.Contains(data, bad) {
			t.Errorf("DEPLOY.md still opens the fetch folder to everyone: %q", bad)
		}
	}
	if !strings.HasSuffix(def, " </dev/null; }") {
		t.Error("DEPLOY.md's ahunit does not end with the input from /dev/null")
	}
	// The helper's own checks of a unit that started run after each unit of the
	// hand steps: ssh-keyscan, the two batches and the fetch.
	if n := strings.Count(data, "\n   ahafter\n"); n < 4 {
		t.Errorf("DEPLOY.md runs ahafter %d times after a unit of the hand steps, want at least 4 (ssh-keyscan, two batches, the fetch)", n)
	}
	// The deploying account of an older host is removed by steps, not only
	// looked for.
	removal := section("## Removing the deploying account of an older host", "## When a step fails")
	for _, want := range []string{
		"OLD-DEPLOY-USER", "visudo -c", "userdel OLD-DEPLOY-USER",
		"getent passwd OLD-DEPLOY-USER prints nothing",
		"grep -rl ah-switch /etc/sudoers /etc/sudoers.d prints nothing",
		"no key of a deploy or release role lives there any more",
	} {
		if !strings.Contains(removal, want) {
			t.Errorf("DEPLOY.md, Removing the deploying account, does not say %q", want)
		}
	}
	// The failure rows of the pull.
	table := section("## When a step fails", "A release that was imported stays in")
	for _, want := range []string{
		"ah-fetch: run as root (sudo ah-fetch ID)", "bad release id", "releases/ID exists",
		"fetch.conf must be a root-owned file that is not group- or other-writable",
		"fetch.conf line N: ", "no signing key at PATH (SIGN_KEY of fetch.conf)", "another ah-fetch is running",
		"the fetch failed (systemd-run exit N): nothing was staged",
		"Host key verification failed.", "Permission denied (publickey)",
		"the fetch failed (systemd-run exit N): the AI host's output says release ID is not in its export folder (its words, not a check of this helper: ask for it to be exported, or look at the output above)",
		"These are the AI host's words: the helper read them only because the unit's own check passed, and it does not check them.",
		"fetch took longer than 600 s",
		"systemd N is older than 256, the oldest the fetch unit's properties need (PrivateTmp=disconnected 256, systemd-run --expand-environment 254, PrivateIPC 248, ProtectProc, ProcSubset and LoadCredential 247): update systemd; nothing was started",
		"cannot tell the version of systemd (systemctl --version): the fetch unit needs systemd 256 or newer; nothing was started",
		"the unit's own check of its sandbox failed (the line that starts '\\| ah-fetch probe:' above says which): the unit is not what it should be on this host, so nothing was fetched; do not run the fetch until it is",
		"the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)",
		"the unit sees /proc/sys (ProcSubset=pid is not in force)",
		"the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)",
		"the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)",
		"the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)",
		"the unit has a capability bounding set (CapBnd is not zero)", "the unit has an effective capability (CapEff is not zero)",
		"the unit can gain privileges (NoNewPrivs is not 1)",
		"the output of the fetch has a line that imitates the unit's own check of its sandbox, though that check passed (its marker is there): the AI host's output is made to mislead; treat the AI host as hostile and do not go on",
		"the unit of the fetch ended well but left no marker of its own check of its sandbox: do not go on; look at it",
		"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)", "a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)",
		"or gave one outside 61184-65519, systemd's range for dynamic users: does the name service know dynamic users?",
		"but the uid is one that systemd hands out again, so a file of a stopped DynamicUser service from before keeps it and can be a false alarm: judge each file",
		"no signing key at PATH (SIGN_KEY of fetch.conf): it must be a regular file, not a link, root-owned, with no access for group or others",
		// The refusals and notices of the final helper, each with a row.
		"usage: ah-fetch [--counter-jump N] ID", "ah-fetch activation is not built (TODO, note Q9a: it belongs to the N6 build)",
		"ah-fetch: it needs a terminal: run it in your own session, inside tmux", "ah-fetch: missing tool: NAME",
		"--counter-jump takes the exact counter, a number", "--local DIR: DIR must be an absolute path",
		"--local DIR must be a real folder, not a link: PATH",
		"no /etc/authority-host/fetch.conf: write AI_HOST=ADDRESS there", "fetch.conf line N: not KEY=VALUE",
		"fetch.conf line N: unknown key",
		"fetch.conf line N: AI_HOST must be an IPv4 address or an IPv6 address (a name is refused: the unit may reach the AI host's address only)",
		"fetch.conf line N: AI_PORT must be a port number (1 to 65535)",
		"fetch.conf line N: SIGN_KEY must be an absolute path of letters, digits and . _ / -",
		"fetch.conf line N: SIGN_KEY has an empty, . or .. part", "fetch.conf has no AI_HOST",
		"/var/lib/ah-fetch must be a root-owned folder of mode 0700", "cannot make /var/lib/ah-fetch", "cannot open /var/lib/ah-fetch",
		"cannot make a work folder in /var/lib/ah-fetch",
		"another ah-fetch is running (it holds the lock on /var/lib/ah-fetch): wait until it has ended",
		"no fetch key at /etc/authority-host/fetch/fetch-key: it must be a regular file, root-owned, with no access for group or others",
		"no known_hosts file at /etc/authority-host/fetch/known_hosts: it must be a regular file, root-owned and not group- or other-writable, naming the AI host by its address",
		"missing tool: /usr/bin/chmod (the unit's first steps run it)",
		"no allowed_signers file at /etc/authority-host/allowed_signers", "no installed switch at /usr/local/sbin/ah-switch",
		"no kept stage for ID: /var/lib/ah-fetch does not exist",
		"a unit of the fetch is still active: do not go on; look at it (systemctl status UNIT.service) and treat the AI host as hostile",
		"the unit UNIT of the fetch is still there: /run/ah-fetch-in is left mounted",
		"could not unmount /run/ah-fetch-in: check that no ah-fetch runs, then umount it",
		"files owned by uid N outside the fetch folder: COUNT[ (K of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid N finds them)]; the list (names of letters, digits and ._@+-/ only) is in /var/lib/ah-fetch/owned.list; the first ones:",
		"when the look was incomplete too, the words ; the look was incomplete too (WHY), so there can be more come before ; the list",
		"The bracketed part counts the files whose name has a byte outside A-Za-z0-9._/@+-: they are never printed or listed (the list's first line, not listed:, repeats the count), so find them with the find the message gives",
		"the fetch failed (systemd-run exit 124, 137 or 143, after S s, less than 600 s: not a timeout; the AI host can choose that exit code, so treat it as a failed fetch of a host that may be hostile): nothing was staged",
		"A fetch took longer than its time only by the measured time (fetch took longer than 600 s), never by an exit code",
		"On a host that follows this guide the key scan of \"The fetch key\" (step 4) and the proof of step 6 are the first system-unit runs, each before any pull",
		"as the line ah-fetch probe: in the file that step 4 reads with cat -v (ahafter says probe: not passed)",
		"a file of the fetch's dynamic user exists outside the fetch folder: a fetch client wrote where it should not; do not go on, look at the files, remove them as root, and treat the AI host as hostile",
		"a file of the fetch's dynamic user exists outside the fetch folder: a fetch client wrote where it should not; look at the files above, remove them as root, and treat the AI host as hostile",
		"could not look for files of the fetch's dynamic user outside the fetch folder (WHY): do not go on",
		"look for them by hand (find / -xdev -uid UID)",
		"the unit's dynamic uid is not known", "cannot read /proc/self/mounts", "cannot write in the work folder",
		"a writable mount point has a name that cannot be listed safely: PATH",
		"no writable local filesystem in /proc/self/mounts", "the scan did not end within 300 s",
		"the unit of the fetch ended well but wrote no uid: do not go on; look at it and treat the AI host as hostile",
		"the unit of the fetch wrote no usable uid (id -u of its dynamic user failed, or gave one outside 61184-65519, systemd's range for dynamic users: does the name service know dynamic users?)",
		"the unit left no usable uid (none, or one outside 61184-65519): look for files of the fetch's dynamic user by hand",
		"cannot make /run/ah-fetch-in", "/run/ah-fetch-in is already mounted", "cannot make a fetch folder in /run/ah-fetch-in",
		"the fetch folder has an unsafe name", "the work folder has an unsafe name",
		"the fetch did not end within 630 s: its unit was stopped and the partial fetch was removed",
		// The helper's own measure of the fetch folder, and the AI host's words.
		"the fetch is too large: the fetch folder holds K KiB of the T KiB it may have (this helper's own measure of it): the partial fetch was removed",
		"the fetch has too many entries: the fetch folder holds N (this helper's own count; it has room for 20100 inodes and a release may have 20000): the partial fetch was removed",
		"the AI host's output says 'No space left', but the fetch folder holds K KiB of T and E entries, so it is not full (its words, not a finding of this helper)",
		"ah-fetch: cannot write the batch of the fetch in the work folder", "ah-fetch: cannot give the fetch folder back to root: do not go on", "ah-fetch: cannot close the fetch folder (chmod 0700): do not go on",
		"ah-fetch: could not look at who owns what the fetch left in the fetch folder: do not go on",
		"ah-fetch: an entry of the fetch folder is not the fetch's (PATH): another account wrote there; treat the accounts of this host as hostile and do not go on",
		"The fetch folder was the unit's dynamic user's alone while the unit ran (chown, 0700, never 0777), so an entry of another uid was put there by another account",
		"the scan did not end within 300 s (LABEL)", "LABEL was not looked at: the 300 s of the scan were used up", "LABEL: its result could not be written in the work folder",
		"LABEL: find ended with status N", "LABEL: no status of find was recorded", "LABEL: find wrote on its standard error (TEXT)",
		"the writable FSTYPE mount PATH cannot be looked at (root has no access to its mount point)", "cannot sort the mount points",
		"A look is clean only when every find recorded a status of 0 and wrote nothing on its standard error, so a traversal that failed, a status that was not recorded or any message of find is an incomplete look and stops the run",
		"fetch.conf line N: AI_HOST is ::1, the address the unit's own check connects to over IPv6 to see its address rule hold: the AI host is another machine",
		"also /usr/bin/chown, id, sh, grep, cat, systemctl and sftp",
		"an IPv6 connect to ::1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force for IPv6, this host has no ::1 on its loopback, or this ssh words its connect line differently)",
		"the unit is not in system.slice (its parent slices are not the ones this helper checked)",
		"the IPAddressDeny of the unit is not any (0.0.0.0/0 ::/0): the address rule is not what was asked for (systemctl show says the lines below)",
		"the IPAddressAllow of the unit is not exactly the address of the AI host, ADDRESS (systemctl show says the lines below: an IPv6 address has to be written in fetch.conf as systemctl shows it)",
		"system.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)",
		"-.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)",
		"a host firewall that drops loopback port 9 gives the same Connection timed out without the unit's rule, and the eBPF program's attachment is inferred, never read",
		"the helper looks for it whatever the client's exit status, a fetch that ended well included",
		"ah-fetch: the comparison with the live release is incomplete (WHY): nothing was signed; look at the state folder and the disk (full or read-only?) and run again",
		// Every step that can make the comparison incomplete has its words in the row.
		"a file of a release could not be looked at",
		"a file of the release could not be read for the check of its bytes",
		"a file of the stage could not be looked at",
		"a write of the list of expected changes failed",
		"a write of the list of unexpected changes failed",
		"MANIFEST could not be listed",
		"the added folders could not be compared",
		"the changed paths could not be cut",
		"the changed paths could not be sorted",
		"the difference of PATH could not be made",
		"the executable bits could not be merged",
		"the executable bits could not be put together",
		"the executable bits of the live release could not be listed",
		"the executable bits of the stage could not be listed",
		"the folders of the live release could not be listed",
		"the folders of the live release could not be sorted",
		"the folders of the stage could not be listed",
		"the folders of the stage could not be sorted",
		"the list of expected changes could not be written",
		"the list of unexpected changes could not be written",
		"the live MANIFEST could not be listed",
		"the paths could not be merged",
		"the paths could not be put together",
		"the paths of the live release could not be cut",
		"the paths of the live release could not be sorted",
		"the paths of the stage could not be cut",
		"the paths of the stage could not be sorted",
		"the removed folders could not be compared",
		"the sums could not be compared",
		"the sums of the live release could not be sorted",
		"the sums of the live release could not be written",
		"the sums of the stage could not be sorted",
		"the two MANIFESTs could not be merged",
		"the two MANIFESTs could not be put together",
		"LABEL: find ended with status 141",
		"the log's result is compare-failed",
		"ah-fetch: cannot list the stage for its tree digest: nothing was signed", "cannot sort the list of the stage for its tree digest: nothing was signed", "cannot take the tree digest of the stage: nothing was signed", "the tree digest of the stage is not a digest: nothing was signed",
		"N unexpected changes: read each one, or compare a second builder's digests (both: SHA256SUMS and tree), before signing",
		"NOTE waiver not applied, the file, the folders above it and any link on its way must be owned by root and not writable by group or others to be waived: PATH",
		"A hit names the path its file was reached by: a startup file reached through a link is waived only by the link's own path, and only when every link and folder on its way is root's",
		"HIT incomplete waivers malformed",
		"A line appended for a reason and path that already had one makes the file malformed (the reason and path are named twice)",
		"a file that changes later needs its line **replaced** (the recipe of that item removes the old line for the same reason and path before it adds the new one: a second line for the same reason and path makes the whole waiver file malformed)",
		"A host that boots again with the same notices for the same release, before you acknowledged the earlier outcome, owes **one** outcome: the later boot replaces the earlier one, so owed.json does not fill (16 outcomes) and a later healthy boot does not fail on it",
		"too many entries: N (at most 20000)", "too large: a file is over 512 MiB", "too large: the release is over 2 GiB",
		"the fetch wrote more than 1 MiB of output: treat the AI host as hostile",
		"output of the fetch (control bytes made visible, every line starts with '\\| '):",
		"cannot make a stage in /var/lib/ah-fetch", "cannot copy the release into the stage", "cannot give the stage to root",
		"cannot make the stage read-only for others",
		"highest-counter is missing but a current release exists", "highest-counter is not a regular file", "highest-counter does not hold a counter",
		"changed MANIFEST: same keys and values, different bytes", "an added file marked (executable) can run",
		"not signed: the stage was removed", "SHA256SUMS.sig is not a regular file", "cannot write the marker of the kept stage",
		"the signature of the kept stage does not verify: the .sig was removed; run ah-fetch --resume ID to sign again",
		"notice: kept stage /var/lib/ah-fetch/ID.XXXXXXXX: ah-fetch --resume ID goes on with it, ah-fetch --drop ID removes it",
		"--root must be an absolute path of letters, digits and . _ / -", "--root has an empty, . or .. part",
		"--root is a test mode and is refused as root", "--fetch-timeout is a test option and needs --root",
		"--fetch-timeout takes a number of seconds", "--scan-timeout is a test option and needs --root",
		"--scan-timeout takes a number of seconds",
		"refused: an outcome is owed", "the dry run failed (ah-switch exit N)", "notice: stage left by an earlier run",
		"The hangup did not stop the switch", "the switch failed (ah-switch exit N)",
		"notice: current/share/ah-fetch differs from the installed ah-fetch", "At the start of a run, ah-fetch: notice",
		"the fetch did not make exactly releases/ID", "the kept stage changed since it was kept",
		"SHA256SUMS lists no file", "no MANIFEST in the release", "MANIFEST is over 4 MiB",
		"a name of more than 128 bytes in the release", "a path of more than 512 bytes in the release",
		"a folder more than 16 deep in the release",
		"link or special file in the release: PATH", "the AI host sent a SHA256SUMS.sig", "control byte in MANIFEST",
		"counter jumps from H to N", "changed, holds control bytes: not shown",
		"N unexpected changes", "incorrect passphrase supplied to decrypt private key",
		"signature does not verify against allowed_signers for release-signer",
		"MANIFEST: counter is not a number", "MANIFEST: commit is not lowercase hex",
		"MANIFEST: KEY is not 1 to 128 bytes of letters, digits and ._:+-",
		"MANIFEST KEY: OLD -> NEW", "mode changed PATH: OLD -> NEW", "removed folder PATH",
		"ah-fetch: interrupted",
		"no kept stage for ID", "more than one kept stage for ID",
		"ah-switch boot fails and decisions stay inhibited", "ah-fetch --local DIR ID",
		// The no-AI check's exit statuses, the waivers and the boot rule, in the rows.
		"HIT policy units.allow empty", "packages.allow is empty on purpose and never a cause",
		"exit status 1 with a HIT incomplete ... or HIT unreadable line means the check could not see a place",
		"waive it in /etc/authority-host/noaicheck-waivers", "HIT incomplete budget, depth, caddy-import-depth, env-file, env-xdg and caddy-import can never be waived (a file that is not there is made, not waived)",
		"HIT incomplete budget, depth, caddy-import-depth, env-file, env-xdg and caddy-import can never be waived; exit status 3",
		"exit status 3 is not a failure: the check found no AI and only waived results or notes",
		"passed (phase pre) with notices",
		"ah-switch boot ends result: ok ... its no-AI check reported only notices",
		"ah-switch boot ends failed at boot and the check printed HIT incomplete env-source FILE",
		"the switch has no seat notice path",
		"decisions stay inhibited until the next boot qualifies current",
	} {
		if !strings.Contains(table, want) {
			t.Errorf("DEPLOY.md, When a step fails, has no row for %q", want)
		}
	}
	// The owner-only item of the waiver file: its line, its modes and what can
	// never be waived.
	owner := section("## Owner-only items", "## Removing the deploying account of an older host")
	for _, want := range []string{
		"/etc/authority-host/noaicheck-waivers is the owner's, written by hand as root after he read the file a line names",
		"a line is REASON PATH SHA256, with single spaces, where REASON is the word of the hit that says why the check is not complete (unreadable for HIT unreadable PATH, and for HIT incomplete NAME PATH the NAME: path, env-syntax, env-source or release-syntax, not the word incomplete)",
		"and it waives only the hit that the check's own read of that file gave: a hit at the same path from a walk, a folder's open or the release tree is never waived and marks the path, so no line waives anything at it",
		"SHA256 is the first field of sha256sum of the file as it is now",
		"A line names one reason, so it covers no other reason for the same file",
		"The hit of any other path stays a finding and the report says why (NOTE waiver not applied, the file, the folders above it and any link on its way must be owned by root and not writable by group or others to be waived: PATH), so a profile in a home that is not root's cannot be waived",
		"from a copy that nobody else can change, so that what he read and what he hashes are the same bytes",
		"d=$(mktemp -d /root/waive.XXXXXX)",
		"sha=$(sha256sum \"$d/copy\" | cut -d' ' -f1)",
		"Waiving env-source or path accepts whatever the unresolved source or PATH folder reaches when the file runs, which nothing pins",
		"The waiver file is root:root, mode 0644, with no link and with every folder above it root-owned and not writable by group or others",
		"HIT incomplete waivers untrusted",
		"install -m 0644 -o root -g root \"$d/new\" \"$w\"",
		"A hit names the path its file was reached by, not the path of its target: a startup file reached through a link is named by the path it was reached by, and a line for the link's target does not waive it.",
		"A line for that path waives it only when the file, every folder on its way, every link on its way and each link they lead to are owned by root and not writable by group or others (a link's own mode is not asked), and the path still leads to the file the check read, a read served from its parse cache included",
		"A link that a user controls anywhere on the way leaves the hit a finding.",
		"The same holds for a file that two names reach, whichever the check reads first (a user's startup link to a file a trusted path names), and for an environment file a unit names through a link or a file a release's Caddyfile imports through a link: each name is judged on its own.",
		"The recipe **replaces** the line for the same reason and path and never appends a second one: two lines with one reason and path make the whole file malformed (the reason and path are named twice), nothing it names is waived, and the check says HIT incomplete waivers malformed.",
		"so a line is replaced, with the recipe, when its file changes.",
		"A waived hit is printed as NOTICE and the check exits 3",
		"The budget (entries, bytes, time, memory, nesting), a walk's depth, an import chain stopped at its depth bound (caddy-import-depth), a required file that is not there (env-file, caddy-import: no file was read, so no hash pins it), an XDG_CONFIG_HOME the check could not use (env-xdg: whether the folders below it were scanned depends on other files, not on the bytes of the one that sets it) and an input that is not a regular file can never be waived",
		"cp -p \"$f\" \"$d/copy\"",
		"less \"$d/copy\"",
		"rm -r \"$d\"",
	} {
		if !strings.Contains(owner, want) {
			t.Errorf("DEPLOY.md, Owner-only items, does not say %q", want)
		}
	}
	// The printf of the waiver line is one line, indented as the code block
	// is, with its newline written as an escape: a real newline there ends the
	// list item and drops the line from the command.
	const waivePrintf = "\n  printf 'env-source %s %s\\n' \"$f\" \"$sha\" >> \"$d/new\"\n"
	if strings.Count(string(data), waivePrintf) != 1 {
		t.Errorf("DEPLOY.md, Owner-only items, lacks the waiver printf as one indented line with its newline escape: %q", waivePrintf)
	}
	// Every pull row names a step the table has.
	for _, line := range strings.Split(data, "\n") {
		if strings.HasPrefix(line, "| `deploy") {
			t.Errorf("DEPLOY.md has a row for the retired deploy driver: %.80s", line)
		}
	}
	// The pull sections name no real login, host, address or home folder.
	ahPlaceholdersOnly(t, "DEPLOY.md, the pull", section("## How a release reaches the host", "## The first deploy"))
}

// testAuthorityHostRootCopies checks that the manual never has root read,
// judge or run a file of the fetch account's folder in place: the copies go
// into a new root-only folder first, their hashes are compared with the ones
// typed from the build host, and only the copies run, even for --dry. The
// baseline procedure does the same for the release's checker.
func testAuthorityHostRootCopies(t *testing.T, section func(from, to string) string) {
	step1 := section("### 1.", "### 2.")
	if !strings.Contains(step1, "sha256sum build/authority-host/ah-switch deploy/authority-host/bootstrap/host-bootstrap.sh") {
		t.Error("DEPLOY.md step 1 does not record a hash of the bootstrap script as well as of the switch")
	}
	step3 := section("### 3.", "### 4.")
	mk := strings.Index(step3, "mkdir -m 0700 /root/ah-bootstrap")
	cp := strings.Index(step3, `cp -P "$IN/bootstrap/host-bootstrap.sh" "$IN/bootstrap/ah-switch" /root/ah-bootstrap/`)
	sum := strings.Index(step3, "sha256sum /root/ah-bootstrap/host-bootstrap.sh /root/ah-bootstrap/ah-switch")
	dry := strings.Index(step3, "sh /root/ah-bootstrap/host-bootstrap.sh --dry")
	if mk < 0 || cp < mk || sum < cp || dry < sum {
		t.Errorf("DEPLOY.md step 3 does not copy into a new root-only folder, hash the copies, then run them (positions %d %d %d %d)", mk, cp, sum, dry)
	}
	// Each input is checked to be a regular file with one link before it is
	// copied, and the hash typed from the AI host is said to be no independent
	// evidence: the second builder's rebuild is.
	chk := strings.Index(step3, `for f in host-bootstrap.sh ah-switch; do test -f "$IN/bootstrap/$f" -a ! -L "$IN/bootstrap/$f" || echo "not a regular file: $f"; done`)
	if chk < 0 || chk > cp {
		t.Errorf("DEPLOY.md step 3 does not check each bootstrap input to be a regular file before the cp (positions %d %d)", chk, cp)
	}
	for _, want := range []string{
		"ls -A \"$IN/bootstrap\" | ahsee",
		`find "$IN/bootstrap" -mindepth 1 \( ! -type f -o -links +1 -o -size +524288k \) -printf '%P\n' | ahsee`,
		"is **not independent evidence**",
		"The independent check is a second builder's rebuild",
		"the value you give --switch-sha256 should be his",
	} {
		if !strings.Contains(step3, want) {
			t.Errorf("DEPLOY.md step 3 does not say %q", want)
		}
	}
	if !strings.Contains(step1, "These hashes are not independent evidence.") || !strings.Contains(step1, "a compromised AI host controls both the binary and the hash it prints") {
		t.Error("DEPLOY.md step 1 does not say that the hashes printed on the AI host are not independent evidence")
	}
	for _, bad := range []string{"read the script, copy both files", "sh /root/host-bootstrap.sh", "--switch-bin /root/ah-switch", "incoming", "DEPLOYUSER"} {
		if strings.Contains(step3, bad) {
			t.Errorf("DEPLOY.md step 3 still has %q", bad)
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
	hash := strings.Index(fill, "sha256sum RELEASE/SHA256SUMS")
	verify := strings.Index(fill, "sha256sum -c SHA256SUMS")
	run := strings.Index(fill, "sudo RELEASE/bin/ah-noaicheck")
	if !strings.Contains(fill, "mkdir -m 0700 /root/ah-baseline") || hash < 0 || verify < hash || run < verify {
		t.Errorf("README.md baseline does not verify a root-owned copy of the release before running its checker (positions %d %d %d)", hash, verify, run)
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
	if !strings.Contains(section("### 2.", "### 3."), "add the line 80 to ports.txt") {
		t.Error("DEPLOY.md step 2 does not add port 80 to the collected ports before the baseline")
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
		// 127.0.0.1 is the address the unit's own probe connects to, outside its allow rule
		// (127.0.0.2 when the AI host itself is 127.0.0.1); 0.0.0.0 is the head of the
		// 0.0.0.0/0 that IPAddressDeny=any reads as (an address range, no host).
		if m != "127.0.0.1" && m != "127.0.0.2" && m != "0.0.0.0" && !strings.HasPrefix(m, "192.0.2.") && !strings.HasPrefix(m, "198.51.100.") && !strings.HasPrefix(m, "203.0.113.") {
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
// owner's rule for the push and signing keys, the split of a read-only fetch
// from a push with the laptop's key, the forwarding of the agent for a push,
// signing with a public-key literal so the private part stays in the agent, a
// signing key without a destination constraint (which the agent would refuse
// for a signature), the authority host's release key that lives on the host,
// and protection left to the owner. It names only placeholders.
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
		"They live on the owner's laptop, in its ssh-agent",
		"ssh-add -c",
		"The agent is forwarded to the AI host only for a push or release session",
		"No private key for the git remote or for signing lives on the AI host",
		// The pull: no deploy key, no key of a deploy or release role on the
		// laptop, the release key on the authority host.
		"Releases reach it by pull",
		"the owner runs ah-fetch in his own session on the authority host",
		"So there is no deploy key, and the laptop holds no key of a deploy or release role",
		"the release signing key lives on the authority host, in a root-only folder, behind a passphrase",
		"This key does not sign authority-host releases. A release is signed on the authority host",
		"no key of the laptop is in it",
		"## Git: fetch and push",
		"git remote set-url origin https://GIT-HOST/OWNER/REPO.git",
		"git remote set-url --push origin ssh://git@GIT-HOST/OWNER/REPO.git",
		"is read-only: anonymous https when the repository is public",
		"ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY",
		"git config core.sshCommand 'ssh " + ahSSHOpts + " -o UserKnownHostsFile=/KNOWN-HOSTS-FILE'",
		"No ssh configuration file is read (-F /dev/null), so no IdentityFile, IdentityAgent or ProxyJump of yours applies",
		// The forwarding procedure of a push.
		"## Forwarding the agent for a push",
		"needs OpenSSH 8.9 or newer at both ends of every hop, client and server",
		"the AI host's sshd (which receives the forwarded agent) and its ssh",
		"the git host's sshd (which proves to the agent which host it is)",
		"ssh -o ControlMaster=no -o ControlPath=none -o ForwardAgent=~/.ssh/outward-agent.sock AI-HOST",
		"ssh -o ControlMaster=no -o ControlPath=none -A AI-HOST",
		"ForwardAgent ~/.ssh/outward-agent.sock ControlMaster no ControlPath none",
		"a login that reuses an existing master connection gets that master's forwarded agent",
		"accept a confirmation only right after you started the step that causes it",
		"Refuse any other prompt, and any prompt beyond that count, and treat it as an incident",
		"tear the forwarding down at once instead of waiting for -t",
		"SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -D",
		"and close the forwarded login (exit)",
		"with -h, every hop still needs OpenSSH 8.9 or newer, client and server",
		"## Signing commits and tags",
		"git config gpg.format ssh",
		"git config user.signingkey 'key::ssh-ed25519 AAAA...PUBLIC-KEY signing-key'",
		"the private part stays in the agent on the laptop",
		"ssh-add -c -t 30m SIGNING-KEY",
		"refuses it for any other signature",
		"Branch and tag protection on the git host is the owner's setting",
		"on a connection of its own (ControlMaster=no, ControlPath=none), and torn down when the step is done: ssh-add -D on the outward agent, then close the forwarded login",
		"A confirmation is accepted only right after the owner started the step that causes it; any other prompt is refused and treated as an incident",
		"## The cutover: from old keys to the laptop's",
		"Make the cutover once, for both keys",
		"Check the fingerprints.",
		"ssh-keygen -lf PUSH-KEY and ssh-keygen -lf SIGNING-KEY",
		// An exposed key is replaced by a distinct new keypair, never moved.
		"Such a key is exposed: it is replaced, never moved to the laptop.",
		"Make new, distinct keypairs on the laptop.",
		"ssh-keygen -t ed25519 -f PUSH-KEY and ssh-keygen -t ed25519 -f SIGNING-KEY",
		"never use one keypair for two roles", "two different fingerprints",
		// The release signers file is a key store of its own, and so is the AI
		// host's pin of the activation signer.
		"List what is trusted now, in every key store.", "There are three:",
		"the authority host's release signers: the file the switch policy names (allowed_signers in /etc/authority-host/switch-policy.json",
		`awk '$1 == "release-signer" {print $3, $4}' /etc/authority-host/allowed_signers | ssh-keygen -lf -`,
		"ssh-keygen -lf cannot read the file itself: its lines carry a principal and namespaces=; the awk hands it only the type and the key",
		"It holds one key for the principal, the authority host's own release key",
		"the AI host's pin of the key that signs managed activation records, where the AI host has one",
		"restricted by namespaces= to that record's own namespace",
		"in the release signers file, only the key made on the authority host, never one of the laptop's",
		"remove the old deploy path of the host",
		"Withdraw the old trust.",
		"every line but the authority host's own key",
		// Git: revocation for current trust, recorded object ids for history.
		"Current trust:", "revoke the old signing key.", "git config gpg.ssh.revocationFile FILE",
		"git then refuses every signature it made, whatever date the signature claims",
		"Archival verification:", "before you revoke it, record the object ids of the commits and tags it signed",
		"git rev-parse TAG TAG^{commit}", "on a machine agents do not use",
		"Do not rely on valid-before in the allowed-signers file: git compares it with the signing time recorded in the object",
		"Check what remains usable once the laptop's keys are loaded.",
		"The authority host takes no login from an AI host at all",
		"must end with a timeout or Connection refused, never Permission denied",
		// The old key's rejection and the new key's acceptance in each verifier.
		"check the old key's rejection and the new key's acceptance in each verifier",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I PRINCIPAL -n authority-host-release -s SHA256SUMS.sig < SHA256SUMS",
		"The sums and signature of the last release the old key signed must now fail (Could not verify signature)",
		`must pass with Good "authority-host-release" signature for PRINCIPAL`,
		"a commit or tag signed with the old key does not verify (git verify-commit, git verify-tag), whatever its recorded date, and a new tag signed with the new key does",
		"What remains usable is the laptop's keys, through the forwarded agent, within their -h limits, one confirmation at a time.",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("docs/outward-keys.md does not say %q", want)
		}
	}
	// No deploy key is left in the page's rule, and the authority host's own
	// release key is never a laptop key.
	for _, gone := range []string{"DEPLOY-KEY", "DEPLOYUSER", "Check the fingerprints of all three keys", "the deploy driver", "deploy session",
		// ssh-keygen -lf cannot read a line with a principal and namespaces=.
		"ssh-keygen -lf /etc/authority-host/allowed_signers"} {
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
	// Every ssh-add of a key the page loads asks for each use and expires.
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "ssh-add "); i >= 0 && strings.Contains(line, "-KEY") {
			load := line[i:]
			if !strings.Contains(load, " -t ") || (!strings.Contains(load, " -c ") && !strings.Contains(load, "-SK")) {
				t.Errorf("docs/outward-keys.md loads a key without -c or -t: %s", line)
			}
			if strings.Contains(load, "PUSH-KEY") && !strings.Contains(load, " -h ") {
				t.Errorf("docs/outward-keys.md loads the push key without -h: %s", line)
			}
		}
	}
	// Every connection of a login the page shows is a connection of its own.
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ssh ") && strings.HasSuffix(line, " AI-HOST") && !strings.Contains(line, "-o ControlMaster=no -o ControlPath=none") {
			t.Errorf("docs/outward-keys.md makes a login that may reuse a shared connection: %s", line)
		}
	}
	ahPlaceholdersOnly(t, "docs/outward-keys.md", string(data))
}

// ahBootUnit is the unit that runs ah-switch boot at every boot.
const ahBootUnit = "deploy/authority-host/bootstrap/ah-switch-boot.service"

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
// installs and enables it, and no script installs or enables it.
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
	for _, script := range []string{ahBootstrapScript} {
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
		"install -o root -g root -m 0644 /root/ah-bootstrap/ah-switch-boot.service /etc/systemd/system/ah-switch-boot.service",
		"systemctl enable ah-switch-boot.service",
		"ah-switch-boot.service to units.allow",
		"no decision-capable service is enabled to start on its own",
		"would deadlock",
	} {
		if !strings.Contains(boot, want) {
			t.Errorf("README.md, Boot requalification, does not say %q", want)
		}
	}
	sum := strings.Index(boot, "sha256sum /root/ah-bootstrap/ah-switch-boot.service")
	inst := strings.Index(boot, "install -o root")
	enable := strings.Index(boot, "systemctl enable")
	if sum < 0 || inst < sum || enable < inst {
		t.Errorf("README.md does not hash the root-owned copy of the unit before it is installed and enabled (positions %d %d %d)", sum, inst, enable)
	}
}

// The hand steps' functions of DEPLOY.md, "The fetch key" step 3. ahHandUnit is the
// round-8 helper's own `fetch:` line of --self-test, with the unit named
// ah-fetch-hand, its fetch folder /run/ah-fetch-in/in and its files in
// /var/lib/ah-fetch (hand.uid, hand.probe.ok, hand.batch, hand.net.*), the
// command replaced by "$@" and the input from /dev/null.
const (
	ahHandUnit  = `ahunit() { setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no --unit=ah-fetch-hand -p DynamicUser=yes -p KeyringMode=private -p PrivateTmp=disconnected -p PrivateIPC=yes -p PrivateDevices=yes -p 'InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages' -p ProtectSystem=strict -p ProtectHome=yes -p ReadWritePaths=/run/ah-fetch-in -p 'TemporaryFileSystem=/run:ro /var:ro' -p BindReadOnlyPaths=/run/systemd/userdb/io.systemd.DynamicUser -p BindPaths=/run/ah-fetch-in -p NoNewPrivileges=yes -p CapabilityBoundingSet= -p AmbientCapabilities= -p RestrictNamespaces=yes -p RestrictSUIDSGID=yes -p LockPersonality=yes -p MemoryDenyWriteExecute=yes -p RestrictRealtime=yes -p SystemCallFilter=@system-service -p 'SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register' -p SystemCallArchitectures=native -p SystemCallErrorNumber=EPERM -p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectKernelLogs=yes -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes -p ProtectProc=invisible -p ProcSubset=pid -p MemoryMax=1G -p TasksMax=32 -p LimitFSIZE=536870912 -p RuntimeMaxSec=600 -p TimeoutStopSec=10 -p IPAddressDeny=any -p IPAddressAllow=AI-HOST-ADDR -p 'RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX' -p LoadCredential=fetch-key:/etc/authority-host/fetch/fetch-key -p LoadCredential=known_hosts:/etc/authority-host/fetch/known_hosts -p LoadCredential=batch:/var/lib/ah-fetch/hand.batch -p 'ExecStartPre=+/usr/bin/chown ah-fetch-hand /run/ah-fetch-in/in' -p 'ExecStartPre=+/usr/bin/chmod 0700 /run/ah-fetch-in/in' -p 'ExecStartPre=+/usr/bin/sh -c "/usr/bin/id -u ah-fetch-hand >/var/lib/ah-fetch/hand.uid"' -p 'ExecStartPre=+/usr/bin/sh -c "/usr/bin/systemctl show -p Slice --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.slice && /usr/bin/grep -Fxq system.slice /var/lib/ah-fetch/hand.net.slice || { echo \"ah-fetch probe: the unit is not in system.slice (its parent slices are not the ones this helper checked)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.slice >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressDeny --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.deny && { /usr/bin/grep -Fxq \"0.0.0.0/0 ::/0\" /var/lib/ah-fetch/hand.net.deny || /usr/bin/grep -Fxq \"::/0 0.0.0.0/0\" /var/lib/ah-fetch/hand.net.deny; } || { echo \"ah-fetch probe: the IPAddressDeny of the unit is not any (0.0.0.0/0 ::/0): the address rule is not what was asked for (systemctl show says the lines below)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.deny >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressAllow --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.allow && { /usr/bin/grep -Fxq AI-HOST-ADDR /var/lib/ah-fetch/hand.net.allow || /usr/bin/grep -Fxq AI-HOST-ADDR/32 /var/lib/ah-fetch/hand.net.allow; } || { echo \"ah-fetch probe: the IPAddressAllow of the unit is not exactly the address of the AI host, AI-HOST-ADDR (systemctl show says the lines below: an IPv6 address has to be written in fetch.conf as systemctl shows it)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.allow >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressAllow --value -- system.slice >/var/lib/ah-fetch/hand.net.sallow && /usr/bin/grep -Eqx \"\" /var/lib/ah-fetch/hand.net.sallow && ! /usr/bin/grep -Eq . /var/lib/ah-fetch/hand.net.sallow || { echo \"ah-fetch probe: system.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.sallow >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressAllow --value -- -.slice >/var/lib/ah-fetch/hand.net.rallow && /usr/bin/grep -Eqx \"\" /var/lib/ah-fetch/hand.net.rallow && ! /usr/bin/grep -Eq . /var/lib/ah-fetch/hand.net.rallow || { echo \"ah-fetch probe: -.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.rallow >&2; exit 1; }; "' -p 'ExecStartPre=/usr/bin/sh -c "/usr/bin/grep -Eqx \"Seccomp:[[:space:]]+2\" /proc/self/status || { echo \"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)\" >&2; exit 1; }; /usr/bin/grep -Eqx \"NoNewPrivs:[[:space:]]+1\" /proc/self/status || { echo \"ah-fetch probe: the unit can gain privileges (NoNewPrivs is not 1)\" >&2; exit 1; }; /usr/bin/grep -Eqx \"CapBnd:[[:space:]]+0+\" /proc/self/status || { echo \"ah-fetch probe: the unit has a capability bounding set (CapBnd is not zero)\" >&2; exit 1; }; /usr/bin/grep -Eqx \"CapEff:[[:space:]]+0+\" /proc/self/status || { echo \"ah-fetch probe: the unit has an effective capability (CapEff is not zero)\" >&2; exit 1; }; [ ! -e /proc/1 ] || { echo \"ah-fetch probe: the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)\" >&2; exit 1; }; [ ! -e /proc/sys ] || { echo \"ah-fetch probe: the unit sees /proc/sys (ProcSubset=pid is not in force)\" >&2; exit 1; }; /usr/bin/id -un >/dev/null 2>&1 || { echo \"ah-fetch probe: the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)\" >&2; exit 1; }; /usr/bin/grep -Fxq 1073741824 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/memory.max || { echo \"ah-fetch probe: the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)\" >&2; exit 1; }; /usr/bin/grep -Fxq 32 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/pids.max || { echo \"ah-fetch probe: the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)\" >&2; exit 1; }; /usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 127.0.0.1 2>&1 </dev/null | /usr/bin/grep -Eqx \"ssh: connect to host 127.0.0.1 port 9: (Operation not permitted|Connection timed out)\" || { echo \"ah-fetch probe: a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)\" >&2; exit 1; }; /usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 \"[::1]\" 2>&1 </dev/null | /usr/bin/grep -Eqx \"ssh: connect to host ::1 port 9: (Operation not permitted|Connection timed out)\" || { echo \"ah-fetch probe: an IPv6 connect to ::1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force for IPv6, this host has no ::1 on its loopback, or this ssh words its connect line differently)\" >&2; exit 1; }; "' -p 'ExecStartPre=+/usr/bin/sh -c "echo ok >/var/lib/ah-fetch/hand.probe.ok"' -- "$@" </dev/null; }`
	ahHandSftp  = `ahsftp() { ahunit sh -c 'exec sftp -F /dev/null -b "$CREDENTIALS_DIRECTORY/batch" -i "$CREDENTIALS_DIRECTORY/fetch-key" -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="$CREDENTIALS_DIRECTORY/known_hosts" -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no "$@" </dev/null' ah-fetch-sh "$@"; }`
	ahHandIn    = `ahin() { install -d -m 0755 -o root -g root /run/ah-fetch-in && mount -t tmpfs -o size=512m,nr_inodes=20100,nosuid,nodev,noexec,mode=0711 tmpfs /run/ah-fetch-in && install -d -m 0700 -o root -g root /run/ah-fetch-in/in /var/lib/ah-fetch && install -m 0600 -o root -g root /dev/null /var/lib/ah-fetch/hand.batch; }`
	ahHandAfter = `ahafter() { systemctl stop ah-fetch-hand.service >/dev/null 2>&1; systemctl is-active ah-fetch-hand.service; chown root:root /run/ah-fetch-in/in && chmod 0700 /run/ah-fetch-in/in || echo "the fetch folder is not closed to root: do not go on"; U=$(cat /var/lib/ah-fetch/hand.uid); if [ -f /var/lib/ah-fetch/hand.probe.ok ]; then echo "probe: passed"; else echo "probe: not passed"; fi; rm -f /var/lib/ah-fetch/hand.uid /var/lib/ah-fetch/hand.probe.ok /var/lib/ah-fetch/hand.net.slice /var/lib/ah-fetch/hand.net.deny /var/lib/ah-fetch/hand.net.allow /var/lib/ah-fetch/hand.net.sallow /var/lib/ah-fetch/hand.net.rallow; echo "uid: $U"; findmnt -rn -o TARGET -O rw -t noproc,sysfs,devtmpfs,devpts,cgroup,cgroup2,mqueue,securityfs,debugfs,tracefs,configfs,fusectl,pstore,bpf,binfmt_misc,autofs,efivarfs,hugetlbfs,selinuxfs,rpc_pipefs,nsfs,nfs,nfs4,cifs,smb3,smbfs,afs,ceph,glusterfs,lustre,9p,ncpfs,coda | while read -r m; do find "$m" -xdev \( -path /run/ah-fetch-in/in -o -path "/run/ah-fetch-in/in/*" \) -prune -o -uid "$U" -print 2>&1 || echo "incomplete look at $m"; done | cat -v; [ -z "$(find /run/ah-fetch-in/in -mindepth 1 ! -uid "$U" -print -quit 2>&1)" ] || echo "an entry of the fetch folder is not the fetch's, or it could not be looked at: another account wrote there: do not go on"; }`
	ahHandSee   = `ahsee() { head -n 3 | cut -b1-80 | cat -v; }`
)

// ahTreeCmd is the command a second builder runs for the tree digest, as the
// helper prints it (TREE_CMD of ah-fetch and the `tree digest:` line of
// --self-test), with dir for the release folder, and flattened as the pins
// are.
func ahTreeCmd(dir string) string {
	return ahFlat(`(cd ` + dir + ` && { find . -mindepth 1 -type d -printf "d %P\n"; find . -type f ! -path ./SHA256SUMS.sig -perm /111 -printf "x %P\n"; find . -type f ! -path ./SHA256SUMS.sig ! -perm /111 -printf "f %P\n"; } | LC_ALL=C sort | sha256sum | cut -d " " -f1)`)
}

// ahCodeBlock returns the text of the first fenced block of text that holds
// start, from the line of start to the line of end (inclusive), with the
// indent of the block taken off.
func ahCodeBlock(t *testing.T, text, start, end string) string {
	t.Helper()
	i := strings.Index(text, start)
	if i < 0 {
		t.Fatalf("no %q in the text", start)
	}
	i = strings.LastIndex(text[:i], "\n") + 1
	j := strings.Index(text[i:], end)
	if j < 0 {
		t.Fatalf("no %q after %q", end, start)
	}
	j += i + len(end)
	var out []string
	for _, l := range strings.Split(text[i:j], "\n") {
		out = append(out, strings.TrimLeft(l, " "))
	}
	return strings.Join(out, "\n")
}

// TestAuthorityHostDeploySignerFingerprint runs the manual's command for the
// fingerprint of the signers file. ssh-keygen -lf cannot read a line that
// carries a principal and namespaces= (it says "is not a public key file",
// exit 255); the awk of the manual hands it the key fields only, and the
// fingerprint it prints is the key's own.
func TestAuthorityHostDeploySignerFingerprint(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("no ssh-keygen: the fingerprint of the signers file is not tried")
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "k")
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-C", "release-signer", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(pub))
	signers := filepath.Join(dir, "allowed_signers")
	line := `release-signer namespaces="authority-host-release" ` + fields[0] + " " + fields[1] + " release-signer\n"
	if err := os.WriteFile(signers, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	// The command the first deploy used before: it fails on the namespaced line.
	if out, err := exec.Command(keygen, "-lf", signers).CombinedOutput(); err == nil {
		t.Fatalf("ssh-keygen -lf reads the namespaced line now (%s): the manual's awk is no longer needed", out)
	}
	want, err := exec.Command(keygen, "-lf", key+".pub").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"deploy/authority-host/DEPLOY.md", "docs/outward-keys.md"} {
		data, err := os.ReadFile(filepath.Join(root(t), name))
		if err != nil {
			t.Fatal(err)
		}
		const cmd = `awk '$1 == "release-signer" {print $3, $4}' /etc/authority-host/allowed_signers | ssh-keygen -lf -`
		if !strings.Contains(string(data), cmd) {
			t.Errorf("%s does not give the fingerprint command %q", name, cmd)
		}
	}
	got, err := exec.Command("/bin/sh", "-c", `awk '$1 == "release-signer" {print $3, $4}' `+signers+` | ssh-keygen -lf -`).Output()
	if err != nil {
		t.Fatalf("the manual's command failed on the namespaced line: %v", err)
	}
	if f := strings.Fields(string(got)); len(f) < 2 || f[1] != strings.Fields(string(want))[1] {
		t.Errorf("the fingerprint of the signers file is %q, the key's own is %q", got, want)
	}
}

// ahWaiverRecipe returns the recipe of a manual (the lines from f= to rm -r),
// made to run in dir on a made-up file: the paths of the host are replaced by
// ones in dir, the reading with less is left out, and the owner and group of the
// install are the caller's.
func ahWaiverRecipe(t *testing.T, text, dir, file string) string {
	t.Helper()
	r := ahCodeBlock(t, text, "f=/etc/profile.d/x.sh", `rm -r "$d"`)
	r = strings.ReplaceAll(r, "f=/etc/profile.d/x.sh", "f="+file)
	r = strings.ReplaceAll(r, "/etc/authority-host/noaicheck-waivers", filepath.Join(dir, "waivers"))
	r = strings.ReplaceAll(r, "/root/waive.XXXXXX", filepath.Join(dir, "waive.XXXXXX"))
	r = strings.ReplaceAll(r, "less \"$d/copy\"\n", "")
	r = strings.ReplaceAll(r, " -o root -g root", "")
	return r
}

// TestAuthorityHostDeployWaiverRecipeReplaces runs the manuals' recipe for a
// waiver line twice for one reason and path, after the file changed: the old
// line must be gone (a second line for the reason and path makes the whole file
// malformed, which the checker's own parser refuses), the lines of other
// reasons and other paths must stay, and the file must be what the checker reads.
func TestAuthorityHostDeployWaiverRecipeReplaces(t *testing.T) {
	for _, name := range []string{"deploy/authority-host/DEPLOY.md", "deploy/authority-host/README.md"} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root(t), name))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			file := filepath.Join(dir, "x.sh")
			waivers := filepath.Join(dir, "waivers")
			other := "unreadable " + file + " " + strings.Repeat("a", 64) + "\n"
			sibling := "env-source " + file + ".other " + strings.Repeat("b", 64) + "\n"
			if err := os.WriteFile(waivers, []byte("# kept\n"+other+sibling), 0o644); err != nil {
				t.Fatal(err)
			}
			recipe := ahWaiverRecipe(t, string(data), dir, file)
			for _, content := range []string{"first\n", "second\n"} {
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command("/bin/sh", "-c", "set -e\n"+recipe)
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("the recipe failed: %v\n%s\n%s", err, out, recipe)
				}
			}
			got, err := os.ReadFile(waivers)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256([]byte("second\n"))
			want := "# kept\n" + other + sibling + "env-source " + file + " " + hex.EncodeToString(sum[:]) + "\n"
			if string(got) != want {
				t.Errorf("the waiver file after two runs of the recipe is\n%s\nwant\n%s", got, want)
			}
			if _, err := noaicheck.ParseWaivers(got); err != nil {
				t.Errorf("the checker does not read the file the recipe made: %v", err)
			}
			if _, err := noaicheck.ParseWaivers([]byte(string(got) + "env-source " + file + " " + strings.Repeat("c", 64) + "\n")); err == nil {
				t.Error("the checker accepts a second line for one reason and path: the recipe's point is gone")
			}
			if strings.Contains(recipe, ">> "+waivers) {
				t.Error("the recipe appends to the waiver file itself")
			}
		})
	}
}

// TestAuthorityHostDeployCounterRule runs the hand verify step's command for
// the counter rule against made-up highest-counter files.
func TestAuthorityHostDeployCounterRule(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/DEPLOY.md"))
	if err != nil {
		t.Fatal(err)
	}
	block := ahCodeBlock(t, string(data), "HF=/var/lib/authority-host/highest-counter", `echo counter-of-id`)
	for _, c := range []struct {
		name      string
		highest   *string // nil: no file
		link      bool
		current   bool
		counter   string
		idCounter string
		want      []string
	}{
		{"one above", ptr("0006\n"), false, true, "0007", "0007", []string{"0", "counter-ok", "counter-of-id"}},
		{"eight above", ptr("0001\n"), false, true, "0009", "0009", []string{"0", "counter-ok", "counter-of-id"}},
		{"nine above", ptr("0001\n"), false, true, "0010", "0010", []string{"0", "counter-of-id"}},
		{"not above", ptr("0007\n"), false, true, "0007", "0007", []string{"0", "counter-of-id"}},
		{"first release, no file", nil, false, false, "0007", "0007", []string{"0", "counter-ok", "counter-of-id"}},
		{"file missing, current exists", nil, false, true, "0007", "0007", []string{"1", "counter-of-id"}},
		{"not a number", ptr("x\n"), false, true, "0007", "0007", []string{"1", "counter-of-id"}},
		{"a link", ptr("0001\n"), true, true, "0007", "0007", []string{"1", "counter-of-id"}},
		{"not the id's counter", ptr("0001\n"), false, true, "0008", "0007", []string{"0", "counter-ok"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			stage := filepath.Join(dir, "S")
			if err := os.MkdirAll(stage, 0o755); err != nil {
				t.Fatal(err)
			}
			id := c.idCounter + "-ab12cd3"
			manifest := "id: " + id + "\ncounter: " + c.counter + "\ncommit: ab12cd3ffff\n"
			if err := os.WriteFile(filepath.Join(stage, "MANIFEST"), []byte(manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			hf := filepath.Join(dir, "highest-counter")
			current := filepath.Join(dir, "current")
			if c.highest != nil {
				target := hf
				if c.link {
					target = filepath.Join(dir, "target")
				}
				if err := os.WriteFile(target, []byte(*c.highest), 0o644); err != nil {
					t.Fatal(err)
				}
				if c.link {
					if err := os.Symlink(target, hf); err != nil {
						t.Fatal(err)
					}
				}
			}
			if c.current {
				if err := os.Mkdir(current, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(block, "printf '%s' ID", "printf '%s' "+id)
			script = strings.ReplaceAll(script, "/var/lib/authority-host/highest-counter", hf)
			script = strings.ReplaceAll(script, "/opt/authority-host/current", current)
			cmd := exec.Command("/bin/sh", "-c", script)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "S=" + stage}
			out, _ := cmd.Output() // a failed test ([ ... ] && echo) ends with a status, not an error of the recipe
			var got []string
			for _, l := range strings.Fields(string(out)) {
				got = append(got, l)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("the counter rule printed %v, want %v\n%s", got, c.want, script)
			}
		})
	}
}

func ptr(s string) *string { return &s }

// TestAuthorityHostDeployHandUnitIsTheHelpers compares the manual's hand unit
// with what the helper prints, when the helper is the one that gives the unit
// its batch as a credential and its folder to the unit's user (the round-8
// helper): the line of `fetch:` of --self-test, with the unit named
// ah-fetch-hand, its folder /run/ah-fetch-in/in and its files hand.*, is
// ahunit's text, and the tree digest command is the one it prints.
func TestAuthorityHostDeployHandUnitIsTheHelpers(t *testing.T) {
	out, err := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--self-test").CombinedOutput()
	if err != nil {
		t.Fatalf("--self-test: %v\n%s", err, out)
	}
	var fetch, tree string
	for _, l := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(l, "fetch: "):
			fetch = strings.TrimPrefix(l, "fetch: ")
		case strings.HasPrefix(l, "tree digest: "):
			tree = l
		}
	}
	if fetch == "" || !strings.Contains(fetch, "LoadCredential=batch:") {
		t.Skip("the helper of this tree is not the one that reads its batch from a credential: the hand unit is pinned by ahHandUnit only")
	}
	cmd, _, _ := strings.Cut(fetch, ", batch (a credential")
	cmd = strings.ReplaceAll(cmd, "ah-fetch-SUFFIX", "ah-fetch-hand")
	cmd = strings.ReplaceAll(cmd, "FETCH-FOLDER", "/run/ah-fetch-in/in")
	cmd = strings.ReplaceAll(cmd, "WORK-FOLDER/fetch.uid", "/var/lib/ah-fetch/hand.uid")
	cmd = strings.ReplaceAll(cmd, "WORK-FOLDER/probe.ok", "/var/lib/ah-fetch/hand.probe.ok")
	cmd = strings.ReplaceAll(cmd, "WORK-FOLDER/", "/var/lib/ah-fetch/hand.")
	i := strings.Index(cmd, " -- sh -c ")
	if i < 0 {
		t.Fatalf("no main command in the helper's line: %.200s", cmd)
	}
	want := "ahunit() { " + cmd[:i] + ` -- "$@" </dev/null; }`
	if want != ahHandUnit {
		t.Errorf("ahunit of the manual is not the helper's line of --self-test\nhelper: %s\nmanual: %s", want, ahHandUnit)
	}
	if !strings.Contains(tree, ahTreeCmd("RELEASE-FOLDER")) && !strings.Contains(ahFlat(tree), ahTreeCmd("RELEASE-FOLDER")) {
		t.Errorf("the tree digest command of the manual is not the helper's: %s", tree)
	}
	// The helper's sftp batch is the credential, and the hand sftp has the same option line.
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "sftp: ") {
			opts := strings.TrimSuffix(strings.TrimPrefix(l, "sftp: sftp "), " [-o Port=PORT] ah-releases@AI-HOST-ADDR")
			if !strings.Contains(ahHandSftp, "exec sftp "+opts+` "$@" </dev/null'`) {
				t.Errorf("ahsftp of the manual lacks the helper's option line:\n%s", opts)
			}
		}
	}
}
