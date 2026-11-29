# Deploying the authority host by hand

This is the manual sequence for the first deploys of the authority host and for
every later one: set the host up once (`bootstrap/host-bootstrap.sh`), then
pull each release onto it (`ah-fetch`). The layout, the switch and its policy
are described in [the README](README.md); this page only says what to run, in
what order, and what to do when a step fails. Nothing here is automatic: every
step is run by the owner, in his own session on the authority host, or with the
owner's word, and every script shows what it will do first.

## How a release reaches the host

A release is pulled, never pushed. The owner logs in to the authority host with
his own account (the console, or ssh typed from his keyboard device straight to
the authority host: never a shell on an AI host), starts `tmux` so that a lost
connection does not end the run, and runs `sudo ah-fetch ID`. The helper
fetches the release `ID` from the AI host's export folder with a read-only key,
checks it, shows what changed and the SHA-256 of its `SHA256SUMS`, and the
owner signs it with the signing key that lives on the authority host. Then it
runs the switch. The fetch itself runs in systemd's own service sandbox, as a
transient unit with a dynamic user that exists only while it runs: the host has
no standing account for it. The laptop is only a keyboard: no key of a deploy or release
role lives there. No AI host can log in to the authority host: port 22 from the
AI hosts to the authority host stays closed. There is no deploying account, no
`NOPASSWD` rule and no key to forward.

Placeholders: `AI-HOST-ADDR` is the address of the AI host that builds
releases, as the authority host reaches it, and `AUTH-ADDR` the authority
host's address, as the AI host sees it. `NAME` is the owner's everyday user on
the AI host. `RELEASE-FOLDER` is the folder a release was built in and `ID` its
id (`COUNTER-COMMIT`, for example `0007-ab12cd3`). `OLD-DEPLOY-USER` is the
deploying account of a host that was set up under an older version of this
page. The host itself is never named in a file.

## What you need first

- On the AI host: Git, Make, `sh`, the repository's toolchain (`make doctor`
  passes), a way to run `ah-release` (see step 2), its `sshd`, and the owner's
  own root session there, once, for the export folder.
- On the authority host: the owner's own account with `sudo` (it asks for his
  password), `tmux`, OpenSSH's `sftp`, `ssh-keygen` and `ssh-keyscan`, and the
  other programs `ah-fetch --self-test` lists (the fetch runs as a transient
  unit, so `systemd-run` and `systemctl` are among them; the hand pull uses the
  same two, and also `findmnt` and `awk`, which the helper does not need). The
  fetch unit needs systemd 256 or newer (`systemctl --version`): the helper
  refuses an older one before it starts anything, and so does the hand pull.
  Root in the owner's own session, for the bootstrap and for anything the
  switch asks the owner to do.

## The export folder on the AI host

The AI host serves its built releases to the authority host from one folder,
read-only, through a login that has no shell. The AI host signs nothing and
holds no signature: `SHA256SUMS.sig` is never exported, and the helper refuses
a release that arrives with one.

The options for the login were `internal-sftp -R` in a chroot, `rrsync -ro`, a
forced `tar` command and a restricted key with a shell. The first is the one
used: it is OpenSSH's own server, read-only, with no shell and no program of
ours on the login path, and the authority host's client is the plain `sftp`.
The others put an rsync client that talks to a possibly hostile server, a
program that parses `SSH_ORIGINAL_COMMAND`, or a shell on that path.

Do this once, from the owner's own root session on the AI host:

1. Make the account, with no password and no shell:

   ```
   useradd --system --home-dir /srv/ah-releases --shell /usr/sbin/nologin ah-releases
   passwd -l ah-releases
   ```

2. Make the folders. `/srv/ah-releases` is root's, as a chroot must be;
   `releases` belongs to `NAME`, so that the builder can export and
   `ah-releases` can only read:

   ```
   install -d -m 0755 -o root -g root /srv/ah-releases
   install -d -m 0755 -o NAME -g NAME /srv/ah-releases/releases
   ```

3. Write `/etc/ssh/sshd_config.d/ah-releases.conf`:

   ```
   Match User ah-releases
       AuthenticationMethods publickey
       AuthorizedKeysFile /etc/ssh/ah-releases.keys
       ChrootDirectory /srv/ah-releases
       ForceCommand internal-sftp -R
       AllowTcpForwarding no
       AllowStreamLocalForwarding no
       AllowAgentForwarding no
       X11Forwarding no
       PermitTTY no
       PermitTunnel no
       PermitUserRC no
   ```

   Create `/etc/ssh/ah-releases.keys` empty, `root:root` mode 0644: it is
   root's so that the AI host's everyday user, and an agent running as that
   user, cannot add a key. Its one line, added when the fetch key exists (see
   "The fetch key"), is
   `restrict,from="AUTH-ADDR" ssh-ed25519 AAAA...PUBLIC-KEY ah-fetch`. Then
   `sshd -t`, and `systemctl reload sshd`.

4. Firewall: admit inbound TCP to the AI host's sshd port from `AUTH-ADDR`, so
   that the authority host can reach the AI host, and nothing else for that
   address. Port 22 from the AI hosts to the authority host stays closed. The
   authority host's firewall must still accept the replies to its own
   connection (`ct state established,related accept` before any rule that
   drops the AI hosts' addresses). **Do not change the authority host's
   firewall for this**: a release pins the digest of the host's `nft list
   ruleset` (see [the no-AI check](README.md#the-no-ai-check)), and the
   switch's check after the reload and every boot requalification compare it.
   A change is made by collecting a new baseline and building a release with it
   first (see step 2 of "The first deploy"); otherwise the switch fails at
   `postcheck` and the next boot keeps decisions inhibited.

5. Read the AI host's host key fingerprint and note it, to compare it by eye
   later: `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`.

What this protects, in honesty: mostly the AI host. A stolen fetch key can
read the exported releases and nothing else. The authority host's safety rests
on its own checks (see "Pull: `ah-fetch ID`"), never on the AI host behaving.

**Exporting a release.** Build the binaries and the release as in steps 1 and 2
of "The first deploy", then put the release folder into the export folder as
`/srv/ah-releases/releases/ID`: either `ah-release build --out
/srv/ah-releases/releases ...` writes it there, or copy a checked build folder
in and run `ah-release check --no-noaicheck /srv/ah-releases/releases/ID` on
the copy. Then print, for the owner, the id, the full commit, the tag it was
built from and `sha256sum /srv/ah-releases/releases/ID/SHA256SUMS`. That value
comes from the AI host, so what it is worth is said in "What the owner compares,
and against what".

**What the pull adds, under the no-AI rule.** The rule's prevention is that
nobody logs in, the egress filter and the list of forbidden packages (there is
no package allowlist: it is empty by rule). The pull adds one
outbound path from the authority host to an AI host. It works today only
because the host's pinned ruleset has no output policy of drop (the baseline
says so in a `WARNING: no-default-deny output` line). The fetch's own unit
already allows that one address and no other (`IPAddressDeny=any`,
`IPAddressAllow=` the AI host's address). When the egress filter is added, its
rule for this path is exactly: outbound TCP from the authority host to
`AI-HOST-ADDR` on the sshd port, and nothing else for the fetch. The fetch has
no standing user to name (its dynamic user has no fixed name), so the rule is
by destination. It goes into a new baseline and a new release first. A release
that cannot be pulled because the path is closed arrives with `ah-fetch --local
DIR ID` (see "Pull: `ah-fetch ID`").

## The signing key and the fetch key on the authority host

Do these once, from the owner's own root session on the authority host
(`sudo -i`). A fresh host has no `/etc/authority-host` yet (the bootstrap of "The
first deploy" makes it too, and leaves it as it finds it): make it first, before
the signers file or the fetch key goes into it:

```
install -d -m 0755 -o root -g root /etc/authority-host
```

### The signing key

The release signing key lives on the authority host, in a root-only folder, and
is protected by a passphrase. It is the `release-signer` of the switch policy
(see [the switch policy](README.md#the-switch-policy)); the same key may sign
other records in a namespace of their own. A hardware key replaces it later.
The helper's config names its file; the default is
`/root/ataniq-signing/owner_ed25519`. The helper signs only with a key that is a
regular file (a link is refused), owned by root and with no access for group or
others (mode 0400 or 0600), whatever `SIGN_KEY` names: it says `no signing key at
PATH (SIGN_KEY of fetch.conf)` and signs nothing otherwise.

```
install -d -m 0700 -o root -g root /root/ataniq-signing
ssh-keygen -t ed25519 -a 100 -C release-signer -f /root/ataniq-signing/owner_ed25519
chmod 0400 /root/ataniq-signing/owner_ed25519
```

`ssh-keygen` asks for the passphrase twice. The owner chooses it and types it.
It is written nowhere, never on an AI host and never in a message to the lead,
and the helper never reads, stores or passes it. The folder is `root:root` mode
0700, the private key 0400 and its `.pub` file 0644. Only root reads the
private key; the owner reaches it through his own account with `sudo`, which
asks for his password, and no `sudo` rule names `ssh-keygen` or the key. The
no-AI check does not mind the folder: its credential check looks only for the
paths of the agent tools in `ai-names.list`.

**The signers file.** Write `/etc/authority-host/allowed_signers` (in the folder
made above) as a new file and rename it over the old one (`install -m 0644 -o root -g root NEW
/etc/authority-host/allowed_signers.new`, then `mv` it over). It stays
`root:root` mode 0644, with no group or other write anywhere above it, or the
switch refuses it (see [the switch policy](README.md#the-switch-policy)). The
line restricts the key to its namespace:

```
release-signer namespaces="authority-host-release" ssh-ed25519 AAAA...NEW-PUBLIC-KEY release-signer
```

The principal is the policy's `principal`. `ssh-keygen -lf` cannot read this
file directly (a line that carries a principal and `namespaces=` is not a public
key file to it: `is not a public key file`, exit 255), so give it only the key
fields of the line, the type and the key, and compare the fingerprint with
`ssh-keygen -lf /root/ataniq-signing/owner_ed25519.pub`:

```
awk '$1 == "release-signer" {print $3, $4}' /etc/authority-host/allowed_signers | ssh-keygen -lf -
ssh-keygen -lf /root/ataniq-signing/owner_ed25519.pub
```

The two fingerprints (the `SHA256:...` field) must be equal; the first prints `no
comment`, the second the key's comment. Then test the pair:
sign a scratch file of a few known bytes and verify it with the switch's own
command, then delete the file and its `.sig` (a scratch signature is a valid
signature in the release namespace):

```
printf 'test\n' > /root/sign-test
ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release /root/sign-test
ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /root/sign-test.sig < /root/sign-test
rm /root/sign-test /root/sign-test.sig
```

The verify must say `Good "authority-host-release" signature for
release-signer`.

**What the signature is worth.** It says that the holder of the key and its
passphrase, in a root session on the authority host, approved exactly these
sums for release `ID`, after the checks of the pull and the comparisons the
owner made. It binds the content: the switch then takes only these bytes, now
and on every boot and rollback, and refuses any later change, including a
re-export by the AI host. It does **not** say that the binaries are good. The
key is on the same host as its verifier, so root on the authority host can
rewrite the signers file and the signature adds nothing against root there; it
guards every path that is not root: a mistaken folder, a re-exported release.

**Backup and loss.** Recommended: no copy anywhere. A loss is a rotation, which
is cheap because the verifier is on the same host and root can re-pin it. If
`/etc` is in the host's btrfs snapshots, old snapshots hold the encrypted key
until they expire: that is a same-disk copy.

**Rotation** (a lost key, a forgotten passphrase, or a hardware key arriving):

1. Make the new key as above, under a new file name.
2. Add its line to `allowed_signers` beside the old one, for the same
   principal.
3. Point the helper's config at the new key file (`SIGN_KEY` of
   `/etc/authority-host/fetch.conf`), before the next pull: the pull signs with
   the key `SIGN_KEY` names, so it must be repointed before the next release is
   signed.
4. Pull and switch the next release, signed with the new key.
5. Remove the old line only when neither `current` nor `previous` needs it.
   Boot requalifies `current`, and a rollback verifies `previous`. Removing a
   line that `current` needs makes the next boot keep decisions inhibited.
6. Re-pin the AI host's activation signers: the AI host's own pin of the key
   that signs managed activation records, `/etc/ataniq/activation-signers`,
   gets the new public key in the same way, with
   `namespaces="ataniq.managed.activation.v1"`, and the old line leaves it when
   no record needs it. Each verifier accepts the key only in its own namespace,
   so a release signature can never pass as an activation record, or the other
   way round. It is a public key, so copying it through the terminal is fine.
7. Sign the activation record again with the new key, in that namespace, in
   the owner's own session on the authority host (`ssh-keygen -Y sign -f
   NEW-KEY -n ataniq.managed.activation.v1 RECORD`). The record's path and
   format belong to the managed-activation build: `ah-fetch activation` is not
   built yet (the helper refuses the word), so until it is the record is
   carried by hand, and the owner pastes only the short armored signature back
   in his own root session on the AI host.

If the key was **exposed** rather than lost, remove its line at once, and
repoint `SIGN_KEY` at the new key (step 3) before the pull: a pull signs with
the key `SIGN_KEY` names, and the old key's line is gone. Then pull a newly
signed release before the host reboots, and accept that rollback is gone until
two releases carry the new key.

**A host that trusts an older signing key.** A host set up under an older
version of this page may trust a signing key kept off the host. List what is
trusted: `awk '$1 == "release-signer" {print $3, $4}' /etc/authority-host/allowed_signers | ssh-keygen -lf -`
(one fingerprint for each line of that principal). That key's line
leaves only when `previous` does not need it: when
`/opt/authority-host/previous/SHA256SUMS.sig` does not exist (an unsigned
`previous` cannot be gone back to anyway), or when a second release signed by
the new key is live. Removing it earlier takes away the rollback to a
`previous` that key signed. Then write `allowed_signers` with only the new
line, run the verify of "The signing key" on
`/opt/authority-host/current/SHA256SUMS` (it must say `Good ...`), and check
that a file the old key signed now fails with `Could not verify signature`.
Keep the old key's **public** key with any record it signed so the record stays
checkable; deleting its private file is the owner's choice.

**A signed policy with an unsigned live release is a reboot hazard.**
`ah-switch boot` requalifies `current` with the policy's trust; under
`min_mode` signed, a release without `SHA256SUMS.sig` fails that, the host's
stop list runs and decisions stay inhibited. A signature cannot be added to an
imported release afterwards: its import record covers every path. So when
`ls /opt/authority-host/current/SHA256SUMS.sig` finds no file, do not reboot
the host until a release signed by this key is live. Also, the policy governs
the automatic return to the old release and `--rollback-to previous`: with an
unsigned `previous`, a failure of the first signed switch ends `failed`
(decisions inhibited, stop list run), not `rolled-back`. From the second signed
switch on, the fallback works again.

### The fetch key

The fetch has no account: the host has no password, no shell, no home and no
`sudo` rule to make for it, and no uid to delete. `ah-fetch` runs `sftp` as a
transient systemd unit with a dynamic user that exists only while the unit runs
(see "Pull: `ah-fetch ID`"). What it needs is a key and a known-hosts file,
both root's: they reach the unit by `LoadCredential=`, which reads them as root
and hands the unit a private copy, so the dynamic user never has a path to
either.

1. Make the fetch key, and an empty known-hosts file for now (the unit loads
   both files, so the file must exist before the host key is read in step 4).
   The key has no passphrase, because nothing is there to type it, and it is
   `root:root` mode 0600, a regular file with no access for group or others,
   which is what the helper requires:

   ```
   install -d -m 0755 -o root -g root /etc/authority-host/fetch
   ssh-keygen -t ed25519 -N "" -C ah-fetch -f /etc/authority-host/fetch/fetch-key
   chmod 0600 /etc/authority-host/fetch/fetch-key
   install -m 0644 -o root -g root /dev/null /etc/authority-host/fetch/known_hosts
   ```

   The helper stops a pull when a file owned by the unit's dynamic user exists
   outside the fetch folder, so nothing here is made over to any user.

2. Put `restrict,from="AUTH-ADDR" ` plus the content of
   `/etc/authority-host/fetch/fetch-key.pub` into the AI host's
   `/etc/ssh/ah-releases.keys`. It is a public key, so copying it through the
   terminal is fine.

3. Define, once in the root shell, how a command runs in the fetch's own
   sandbox: the same `systemd-run` line that `sh ah-fetch --self-test` prints
   as `fetch:` (the unit's name is `ah-fetch-hand` here, its fetch folder
   `/run/ah-fetch-in/in`, and the files the unit's privileged steps and the
   batch use are `/var/lib/ah-fetch/hand.uid`, `hand.probe.ok`, `hand.batch` and
   `hand.net.slice`, `hand.net.deny`, `hand.net.allow`, `hand.net.sallow` and
   `hand.net.rallow`). `ahunit` runs the command it is given in that sandbox
   with its input from `/dev/null` (the line ends `</dev/null`: no terminal,
   pipe or other descriptor of your root shell reaches the unit, whatever it
   runs, the key scan included), `ahsftp` runs `sftp` in it with the helper's own
   option line (the `sftp:` line of `--self-test`; `sftp`'s batch is a
   credential of the unit, `LoadCredential=batch:`, read with `-b`, never its
   input: you write the batch into `/var/lib/ah-fetch/hand.batch` before each
   run), and `ahin` makes the small tmpfs the unit may write in and an empty
   batch file. Put `AI-HOST-ADDR` in each of the four places of `ahunit` that
   name it (the `IPAddressAllow=`, the two `grep -Fxq` checks of the allow list
   and the message after them; an address, never a name; an IPv6 address
   without brackets, lowercase and compressed as `systemctl show` prints it,
   with `/128` in place of `/32`; the brackets belong only to the destination
   `ah-releases@[ADDRESS]` of `sftp`). `ahafter` is the second line the helper
   runs after every unit that started: it stops the unit (silently: the unit is
   already gone after a normal run), requires `is-active` to say `inactive`,
   takes the fetch folder back to root (`chown root:root`, `chmod 0700`) before
   anything reads it, says whether the unit's own check of its sandbox passed
   (`probe:`, from the marker the unit leaves, see below), lists every file of
   the unit's dynamic user outside that folder, and prints a line that says to
   stop when an entry of the fetch folder is not the unit's uid's. They are
   shell functions, one line each, so that they work in any shell; `ahsee` prints
   at most three lines of what it is given, each cut to 80 bytes and with the
   control bytes made visible, and every name of a fetched folder goes through it
   (the helper cuts a path of the AI host to 80 bytes too). Define them
   again in every new root shell that needs them, and read each against `ah-fetch
   --self-test` as you paste it (the unit there is `ah-fetch-hand`, its fetch
   folder `/run/ah-fetch-in/in`, its uid file `/var/lib/ah-fetch/hand.uid` and
   its marker `/var/lib/ah-fetch/hand.probe.ok`):

   ```
   ahunit() { setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no --unit=ah-fetch-hand -p DynamicUser=yes -p KeyringMode=private -p PrivateTmp=disconnected -p PrivateIPC=yes -p PrivateDevices=yes -p 'InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages' -p ProtectSystem=strict -p ProtectHome=yes -p ReadWritePaths=/run/ah-fetch-in -p 'TemporaryFileSystem=/run:ro /var:ro' -p BindReadOnlyPaths=/run/systemd/userdb/io.systemd.DynamicUser -p BindPaths=/run/ah-fetch-in -p NoNewPrivileges=yes -p CapabilityBoundingSet= -p AmbientCapabilities= -p RestrictNamespaces=yes -p RestrictSUIDSGID=yes -p LockPersonality=yes -p MemoryDenyWriteExecute=yes -p RestrictRealtime=yes -p SystemCallFilter=@system-service -p 'SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register' -p SystemCallArchitectures=native -p SystemCallErrorNumber=EPERM -p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectKernelLogs=yes -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes -p ProtectProc=invisible -p ProcSubset=pid -p MemoryMax=1G -p TasksMax=32 -p LimitFSIZE=536870912 -p RuntimeMaxSec=600 -p TimeoutStopSec=10 -p IPAddressDeny=any -p IPAddressAllow=AI-HOST-ADDR -p 'RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX' -p LoadCredential=fetch-key:/etc/authority-host/fetch/fetch-key -p LoadCredential=known_hosts:/etc/authority-host/fetch/known_hosts -p LoadCredential=batch:/var/lib/ah-fetch/hand.batch -p 'ExecStartPre=+/usr/bin/chown ah-fetch-hand /run/ah-fetch-in/in' -p 'ExecStartPre=+/usr/bin/chmod 0700 /run/ah-fetch-in/in' -p 'ExecStartPre=+/usr/bin/sh -c "/usr/bin/id -u ah-fetch-hand >/var/lib/ah-fetch/hand.uid"' -p 'ExecStartPre=+/usr/bin/sh -c "/usr/bin/systemctl show -p Slice --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.slice && /usr/bin/grep -Fxq system.slice /var/lib/ah-fetch/hand.net.slice || { echo \"ah-fetch probe: the unit is not in system.slice (its parent slices are not the ones this helper checked)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.slice >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressDeny --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.deny && { /usr/bin/grep -Fxq \"0.0.0.0/0 ::/0\" /var/lib/ah-fetch/hand.net.deny || /usr/bin/grep -Fxq \"::/0 0.0.0.0/0\" /var/lib/ah-fetch/hand.net.deny; } || { echo \"ah-fetch probe: the IPAddressDeny of the unit is not any (0.0.0.0/0 ::/0): the address rule is not what was asked for (systemctl show says the lines below)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.deny >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressAllow --value ah-fetch-hand.service >/var/lib/ah-fetch/hand.net.allow && { /usr/bin/grep -Fxq AI-HOST-ADDR /var/lib/ah-fetch/hand.net.allow || /usr/bin/grep -Fxq AI-HOST-ADDR/32 /var/lib/ah-fetch/hand.net.allow; } || { echo \"ah-fetch probe: the IPAddressAllow of the unit is not exactly the address of the AI host, AI-HOST-ADDR (systemctl show says the lines below: an IPv6 address has to be written in fetch.conf as systemctl shows it)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.allow >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressAllow --value -- system.slice >/var/lib/ah-fetch/hand.net.sallow && /usr/bin/grep -Eqx \"\" /var/lib/ah-fetch/hand.net.sallow && ! /usr/bin/grep -Eq . /var/lib/ah-fetch/hand.net.sallow || { echo \"ah-fetch probe: system.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.sallow >&2; exit 1; }; /usr/bin/systemctl show -p IPAddressAllow --value -- -.slice >/var/lib/ah-fetch/hand.net.rallow && /usr/bin/grep -Eqx \"\" /var/lib/ah-fetch/hand.net.rallow && ! /usr/bin/grep -Eq . /var/lib/ah-fetch/hand.net.rallow || { echo \"ah-fetch probe: -.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)\" >&2; /usr/bin/cat /var/lib/ah-fetch/hand.net.rallow >&2; exit 1; }; "' -p 'ExecStartPre=/usr/bin/sh -c "/usr/bin/grep -Eqx \"Seccomp:[[:space:]]+2\" /proc/self/status || { echo \"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)\" >&2; exit 1; }; /usr/bin/grep -Eqx \"NoNewPrivs:[[:space:]]+1\" /proc/self/status || { echo \"ah-fetch probe: the unit can gain privileges (NoNewPrivs is not 1)\" >&2; exit 1; }; /usr/bin/grep -Eqx \"CapBnd:[[:space:]]+0+\" /proc/self/status || { echo \"ah-fetch probe: the unit has a capability bounding set (CapBnd is not zero)\" >&2; exit 1; }; /usr/bin/grep -Eqx \"CapEff:[[:space:]]+0+\" /proc/self/status || { echo \"ah-fetch probe: the unit has an effective capability (CapEff is not zero)\" >&2; exit 1; }; [ ! -e /proc/1 ] || { echo \"ah-fetch probe: the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)\" >&2; exit 1; }; [ ! -e /proc/sys ] || { echo \"ah-fetch probe: the unit sees /proc/sys (ProcSubset=pid is not in force)\" >&2; exit 1; }; /usr/bin/id -un >/dev/null 2>&1 || { echo \"ah-fetch probe: the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)\" >&2; exit 1; }; /usr/bin/grep -Fxq 1073741824 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/memory.max || { echo \"ah-fetch probe: the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)\" >&2; exit 1; }; /usr/bin/grep -Fxq 32 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/pids.max || { echo \"ah-fetch probe: the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)\" >&2; exit 1; }; /usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 127.0.0.1 2>&1 </dev/null | /usr/bin/grep -Eqx \"ssh: connect to host 127.0.0.1 port 9: (Operation not permitted|Connection timed out)\" || { echo \"ah-fetch probe: a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)\" >&2; exit 1; }; /usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 \"[::1]\" 2>&1 </dev/null | /usr/bin/grep -Eqx \"ssh: connect to host ::1 port 9: (Operation not permitted|Connection timed out)\" || { echo \"ah-fetch probe: an IPv6 connect to ::1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force for IPv6, this host has no ::1 on its loopback, or this ssh words its connect line differently)\" >&2; exit 1; }; "' -p 'ExecStartPre=+/usr/bin/sh -c "echo ok >/var/lib/ah-fetch/hand.probe.ok"' -- "$@" </dev/null; }
   ahsftp() { ahunit sh -c 'exec sftp -F /dev/null -b "$CREDENTIALS_DIRECTORY/batch" -i "$CREDENTIALS_DIRECTORY/fetch-key" -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="$CREDENTIALS_DIRECTORY/known_hosts" -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no "$@" </dev/null' ah-fetch-sh "$@"; }
   ahin() { install -d -m 0755 -o root -g root /run/ah-fetch-in && mount -t tmpfs -o size=512m,nr_inodes=20100,nosuid,nodev,noexec,mode=0711 tmpfs /run/ah-fetch-in && install -d -m 0700 -o root -g root /run/ah-fetch-in/in /var/lib/ah-fetch && install -m 0600 -o root -g root /dev/null /var/lib/ah-fetch/hand.batch; }
   ahafter() { systemctl stop ah-fetch-hand.service >/dev/null 2>&1; systemctl is-active ah-fetch-hand.service; chown root:root /run/ah-fetch-in/in && chmod 0700 /run/ah-fetch-in/in || echo "the fetch folder is not closed to root: do not go on"; U=$(cat /var/lib/ah-fetch/hand.uid); if [ -f /var/lib/ah-fetch/hand.probe.ok ]; then echo "probe: passed"; else echo "probe: not passed"; fi; rm -f /var/lib/ah-fetch/hand.uid /var/lib/ah-fetch/hand.probe.ok /var/lib/ah-fetch/hand.net.slice /var/lib/ah-fetch/hand.net.deny /var/lib/ah-fetch/hand.net.allow /var/lib/ah-fetch/hand.net.sallow /var/lib/ah-fetch/hand.net.rallow; echo "uid: $U"; findmnt -rn -o TARGET -O rw -t noproc,sysfs,devtmpfs,devpts,cgroup,cgroup2,mqueue,securityfs,debugfs,tracefs,configfs,fusectl,pstore,bpf,binfmt_misc,autofs,efivarfs,hugetlbfs,selinuxfs,rpc_pipefs,nsfs,nfs,nfs4,cifs,smb3,smbfs,afs,ceph,glusterfs,lustre,9p,ncpfs,coda | while read -r m; do find "$m" -xdev \( -path /run/ah-fetch-in/in -o -path "/run/ah-fetch-in/in/*" \) -prune -o -uid "$U" -print 2>&1 || echo "incomplete look at $m"; done | cat -v; [ -z "$(find /run/ah-fetch-in/in -mindepth 1 ! -uid "$U" -print -quit 2>&1)" ] || echo "an entry of the fetch folder is not the fetch's, or it could not be looked at: another account wrote there: do not go on"; }
   ahsee() { head -n 3 | cut -b1-80 | cat -v; }
   ```

   Nothing here runs the unit yet. The unit has no terminal and its input is
   `/dev/null`, runs the command with a `/tmp` of its own in memory, sees a
   `/run` that is empty but for the fetch folder, the credentials and the one
   socket `/run/systemd/userdb/io.systemd.DynamicUser`, and can write only into
   `/run/ah-fetch-in`. **The fetch folder is the unit's user's alone, never
   open to anyone else**: it is root's and `0700`, a privileged `ExecStartPre=`
   gives it to the unit's dynamic user (`chown ah-fetch-hand`, then `chmod 0700`)
   just before the command starts, and `ahafter` takes it back (`chown
   root:root`, `chmod 0700`) before anything reads it, and prints `an entry of the
   fetch folder is not the fetch's, or it could not be looked at: another account
   wrote there: do not go on` when any entry of it belongs to another uid than
   the unit's (a local account that got into the folder while the unit ran
   cannot leave an entry that is the unit's). A privileged step before the unit's
   own check reads `systemctl show` and stops the unit, with a line that begins
   `ah-fetch probe:`, unless the unit is in `system.slice`, its `IPAddressDeny` is
   `any`, its `IPAddressAllow` is exactly `AI-HOST-ADDR`, and neither
   `system.slice` nor `-.slice` sets any `IPAddressAllow`: the allow lists of a
   parent slice are added to the unit's, so an allow there would widen the unit
   while the probe's connect still failed. Its last `ExecStartPre=` without a `+`
   is the unit's own check of its sandbox: it stops the unit before the command
   starts, with a line that begins `ah-fetch probe:`, unless the unit has a
   seccomp filter, no new privileges and no capability, `/proc/1` and `/proc/sys`
   are not there, the name service knows the unit's user (`id -un`), the unit's
   cgroup holds the memory and task limits, and a connect to `127.0.0.1` and a
   connect to `::1` (addresses outside the allow rule) each fail with `Operation
   not permitted` or `Connection timed out`. A privileged step right after it
   writes the marker `hand.probe.ok`, which only a unit that passed the check
   leaves, and which the unit's user cannot write. **What the network checks do
   not prove**, and say so: that a host firewall does not give the probe the same
   result without the unit's own rule (a firewall that drops loopback port 9
   gives `Connection timed out` whether or not the unit's rule is in force, and
   the property check reads what systemd was told, not what the kernel enforces),
   and that the eBPF filter is attached to the unit's cgroup (it is inferred from
   the properties and the two failed connects, never read from the kernel). The
   parent slices the helper checks are `system.slice` and `-.slice`, and the
   unit must be in `system.slice`. The text that `systemctl show` prints for
   these properties is taken from systemd's documentation and has not been tried
   on a host: a text that differs stops the run with its own line, never with a
   pass. A host with no `::1` on its loopback (IPv6 switched off) fails the IPv6
   connect with another line and is refused: enable `::1` on `lo`. An AI host at
   `::1` is refused (the IPv6 connect goes there), and one at `127.0.0.1` needs
   `127.0.0.2` in place of `127.0.0.1` in the probe's IPv4 connect.
   After every `ahunit` or `ahsftp` below, run `ahafter`: `is-active` must say
   `inactive`, `probe:` must say `passed`, `uid:` must name a number from 61184
   to 65519, and nothing else may print: not a path (a file of the unit's dynamic
   user outside the fetch folder means a fetch client wrote where it should not),
   not `incomplete look at`, not a message of `find` (the look is clean only when
   every `find` ended without an error: a mount root cannot read, a FUSE mount
   included, makes it incomplete), and not the line about an entry of the fetch
   folder; any of them means do not go on, and treat the AI host as hostile. A
   line `ah-fetch probe:` in the output of the command with `probe: passed` is
   not the unit's: the AI host's client printed it, so treat the AI host as
   hostile; with `probe: not passed` it is the unit's own, and the command never
   ran. `ahafter` removes the uid file, the marker and the `hand.net.*` files, so
   that the next run never reads an old one. Its `find` starts from every
   writable mount whose type is not in the helper's list of kernel and network
   file systems (the `noproc,sysfs,...` list of the definition: `findmnt -t`
   takes the leading `no` for the whole list), a FUSE mount included, and prints
   what it finds through `cat -v`, so that a name made of control bytes shows as
   text.

4. Read the AI host's host key with the authority host's own `ssh-keyscan`,
   run in the sandbox, never by pasting it, and compare its fingerprint with
   the one you noted on the AI host. Add `-p N` when the AI host's sshd port is
   not 22:

   ```
   ahin
   ahunit ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR </dev/null > /root/ai-host.key 2> /var/lib/ah-fetch/keyscan.err
   ahafter
   cat -v /var/lib/ah-fetch/keyscan.err
   rm -f /var/lib/ah-fetch/keyscan.err
   wc -l < /root/ai-host.key
   grep -cvE '^[][A-Za-z0-9.:,-]+ ssh-ed25519 [A-Za-z0-9+/=]+$' /root/ai-host.key
   ssh-keygen -lf /root/ai-host.key
   ```

   The `</dev/null` is on the line although `ahunit` supplies it too: the first
   command of the host that reaches a network gets no descriptor of your terminal.
   `ahafter` prints `inactive`, `probe: passed` and a `uid:` line, and nothing
   more (stop at anything else), and the `cat -v` after it prints nothing or only
   what `ssh-keyscan` itself says. The unit's error output goes to that root
   file, not away: when the unit's own check of its sandbox stops the run,
   `ahafter` says `probe: not passed` and the file holds the line `ah-fetch
   probe: ...` that names the setting that is not in force, so read it before
   anything else, and stop there (see the failure rows under "When a step
   fails"). The first of the three commands after it prints
   1, the second 0, and the fingerprint of the third must equal the one you
   noted. Only then install it, naming the AI host by its
   address as the line does:

   ```
   install -m 0644 -o root -g root /root/ai-host.key /etc/authority-host/fetch/known_hosts
   rm /root/ai-host.key
   ```

5. Write the helper's config, `/etc/authority-host/fetch.conf`, `root:root`,
   not writable by group or others. It is read line by line as `KEY=VALUE`,
   never sourced, and each value is checked against a strict pattern before it
   is used:

   ```
   AI_HOST=AI-HOST-ADDR
   AI_PORT=22
   SIGN_KEY=/root/ataniq-signing/owner_ed25519
   ```

   `AI_HOST` is required for a pull and must be an address: an IPv4 address, or
   an IPv6 address (in brackets or not). A name is refused (`fetch.conf line N:
   AI_HOST must be an IPv4 address or an IPv6 address`), because the unit's
   network rule is an address, and a name could answer with another. It must be
   the address `ahunit` allows and the `known_hosts` line names. `AI_PORT` is the
   AI host's sshd port, a number from 1 to 65535; leave it out for 22. `SIGN_KEY`
   is the signing key's absolute path, of letters, digits and `. _ / -`, a
   regular file owned by root with no access for group or others (see "The
   signing key"); leave it out for the default shown, which is also the default
   of the helper. A line of
   another key is refused (`fetch.conf line N: unknown key`), and so is one that
   is not `KEY=VALUE`. `--local` and `--resume` read the file when it is there
   and need no `AI_HOST`.

6. **Prove it.** From the authority host, the export folder is read-only and
   shows nothing but `releases`. Run the two batches as the hand fetch below
   does, in the same sandbox through `ahsftp`, with the same options, one line
   at a time (the first lists the export folder, and must print `releases` and
   no other name; the second tries to write into it, and must fail: `sftp exit:`
   is not 0, and on the AI host `ls /srv/ah-releases/releases/probe` finds
   nothing). `ahafter` after each must print `inactive`, `probe: passed`, a
   `uid:` line and nothing more. Run `ahin` first when `/run/ah-fetch-in` is not mounted (step 4 made
   it). The batch of each run is the file `/var/lib/ah-fetch/hand.batch`, which
   you write first: the unit's input is `/dev/null`, so no batch can be piped
   in. Add `-o Port=N` before the destination when the AI host's sshd port
   is not 22, and put an IPv6 address in brackets there:

   ```
   printf 'ls /\n' > /var/lib/ah-fetch/hand.batch
   ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/probe.out 2>&1; echo "sftp exit: $?"; cat -v /var/lib/ah-fetch/probe.out
   ahafter
   printf 'put /etc/hostname /releases/probe\n' > /var/lib/ah-fetch/hand.batch
   ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/probe.out 2>&1; echo "sftp exit: $?"; cat -v /var/lib/ah-fetch/probe.out
   ahafter
   rm /var/lib/ah-fetch/probe.out /var/lib/ah-fetch/hand.batch
   umount /run/ah-fetch-in
   ```

   On the AI host, `sshd -T -C user=ah-releases,host=AUTH-ADDR,addr=AUTH-ADDR |
   grep -iE '^(forcecommand|chrootdirectory|permittty|allowtcpforwarding) '`
   shows `internal-sftp -R`, the chroot, and `no` twice: the account has no
   shell. A login from any other address is refused (`Permission denied
   (publickey)`), because the key line carries `from="AUTH-ADDR"`. And from the
   AI host, `ssh -o ConnectTimeout=5 -o BatchMode=yes AUTH-ADDR true` must end
   with a timeout or `Connection refused`; `Permission denied` means port 22 is
   open and fails this proof.

## Pull: `ah-fetch ID`

`ah-fetch` is a POSIX `sh` script that ships in every release as
`share/ah-fetch`, listed in `SHA256SUMS` and covered by the owner's signature.
The owner can read it on the host before he installs it, as he reads
`host-bootstrap.sh`. It only orchestrates programs the host has, the ones its
`--self-test` lists (`systemd-run systemctl sftp ssh-keygen setsid flock sh
timeout mount umount mktemp mkdir rm cp chown chmod find sort comm cut grep sed
sha256sum cat diff cmp env id sleep wc du date head`); the strict parsing stays
in `ah-switch`. Its usage is:

```
usage: ah-fetch [--counter-jump N] ID
       ah-fetch [--counter-jump N] --local DIR ID
       ah-fetch --resume ID
       ah-fetch --drop ID
       ah-fetch --self-test
```

The first four run as root, with `sudo`, in the owner's own session on the
authority host, inside `tmux`. Exit status: 0 done; 1 refused or failed after it
started (the stage is removed unless it was kept on purpose); 2 refused before it
made anything. Only one `ah-fetch` runs at a time: it takes an exclusive lock on
`/var/lib/ah-fetch`, and a second run is refused until the first has ended.

**Install it, by hand.** Root installs it after a signed switch to a release
that carries it, never replacing itself. First verify the signature of
`current`, the release the file comes from, with the switch's own command, and
stop if it does not say `Good`. Then compare the file with its line in the sums
that signature covers, read the difference, and install:

```
ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS
sha256sum /opt/authority-host/current/share/ah-fetch
grep ' share/ah-fetch$' /opt/authority-host/current/SHA256SUMS
diff -u /usr/local/sbin/ah-fetch /opt/authority-host/current/share/ah-fetch | cat -v
install -m 0755 -o root -g root /opt/authority-host/current/share/ah-fetch /usr/local/sbin/ah-fetch
```

The verify must say `Good "authority-host-release" signature for
release-signer`; when `current` has no `SHA256SUMS.sig` it fails, and nothing is
installed from an unsigned release. The two hashes must be equal (the file is
the one the owner signed for; that does not prove it harmless, so read the diff
too; the first install has no installed copy to diff against: read the file).
`install` sets the mode 0755; the release ships it 0644, as every file outside
`bin/`. At the start of a run the helper prints a notice when
`current/share/ah-fetch` differs from the installed copy (`notice:
current/share/ah-fetch differs from the installed ah-fetch: read the difference
and install it by hand`), and never replaces itself. Until a release that carries it is live, a pull is done by hand (see
"Pulling by hand").

`sh ah-fetch --self-test` runs nothing, reads nothing and writes nothing, asks
for no root and no terminal, and prints, after `ah-fetch --self-test: nothing
was run, read or written`, one line each for `sftp:` (the exact option line),
`fetch:` (the whole command line of the fetch, `setsid -w systemd-run --wait
--pipe --collect --quiet --expand-environment=no --unit=ah-fetch-SUFFIX -p
DynamicUser=yes ...`: the hand steps below use the same line, which ends
`</dev/null`, with the batch as a credential), `second line:`,
`systemd:` (the systemd floor, the unit's network rule and its own check of its
sandbox, and the marker it leaves), `hidden:` (the host's `/dev/shm`,
`/dev/mqueue` and `/dev/hugepages`, `/run` and `/var`, which the unit does not
see, and the socket paths that stay reachable), `timeout:` (a fetch took longer
than 600 seconds only by the measured time, never by an exit code), `tools:`
(the list above),
`id grammar:`, `tree digest:` (the command a second builder runs for the tree
digest, see "What the owner compares, and against what"), `fetch folder:`,
`fetch key and known_hosts:`, `limits:`,
`manifest values:`, `sign:`, `verify:` and `switch:`.

**Run it**, in `tmux`, in the owner's own session, with an id typed by hand,
never pasted from a message:

```
sudo ah-fetch ID
```

It runs as root with a terminal, with a fixed `PATH`, `umask 077`, `LC_ALL=C`
and no core files, and in this order:

1. **Refuse early.** It refuses unless it runs as root with a terminal (`ah-fetch:
   run as root (sudo ah-fetch ID)`, `ah-fetch: it needs a terminal: run it in your
   own session, inside tmux`), the id matches the switch's own grammar
   (`COUNTER-COMMIT`, a counter of 4 to 18 digits and a commit of 7 to 40 hex
   digits), `releases/ID` does not exist yet, no stage is kept for the id,
   `/etc/authority-host/fetch.conf` is a root-owned file that is not group- or
   other-writable and holds only the keys of "The fetch key" (`AI_HOST`, which
   must be an address, `AI_PORT` and `SIGN_KEY`), the fetch key
   `/etc/authority-host/fetch/fetch-key` is a regular file, root-owned, with no
   access for group or others, the known-hosts file
   `/etc/authority-host/fetch/known_hosts` is a regular file, root-owned and not
   group- or other-writable, and the signing key (`SIGN_KEY`: a regular file, not a link, root-owned,
   with no access for group or others),
   `/etc/authority-host/allowed_signers` and the installed
   `/usr/local/sbin/ah-switch` exist. A pull (not `--local` or `--resume`) also
   refuses a systemd older than 256 (`systemctl --version`), the oldest whose
   properties the unit needs (`PrivateTmp=disconnected` is 256, `systemd-run`'s
   `--expand-environment` 254, `PrivateIPC` 248, `ProtectProc`, `ProcSubset` and
   `LoadCredential` 247), before it starts anything. `/var/lib/ah-fetch` must be a root-owned
   folder of mode 0700; the helper makes it when it is missing. Still at the
   start, it prints notices: a stage left by an earlier run (never used again), a
   kept stage (see `--resume` and `--drop`), and a `share/ah-fetch` of `current`
   that differs from the installed copy (see "Install it, by hand").
2. **Fetch**, in systemd's own service sandbox, not in one the helper built: with
   no terminal, no standing account and a time limit of 600 seconds. The helper
   mounts a small tmpfs for the run at `/run/ah-fetch-in` (512 MiB and 20100
   entries at most, outside every home), makes a fetch folder in it, and runs one
   `sftp` batch (`get -R -p /releases/ID FETCH-FOLDER/ID`) as a transient unit,
   `setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no`
   (so that the line `--self-test` prints is exactly what `sh` gets), started with
   its input from `/dev/null`: the batch is a credential of the unit
   (`LoadCredential=batch:`, read with `sftp -b`), not its input, and
   `systemd-run --pipe` would pass its own input to the unit, so no terminal, pipe
   or other descriptor of the owner's session reaches the unit or the client. The unit has
   a dynamic user (`DynamicUser=yes`: one that exists only while the unit runs), a
   private keyring and IPC, a `/dev` of its own with the host's `/dev/shm`,
   `/dev/mqueue` and `/dev/hugepages` hidden (`PrivateDevices=yes` alone binds
   them into it; `InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages`:
   `sftp` needs none, and a hijacked client then makes no file or queue there
   for another process of the authority host to see), and a `/tmp` and `/var/tmp`
   of its own in memory, not on the host's disk (`PrivateTmp=disconnected`: a tmpfs that
   `MemoryMax=` bounds), a read-only file system but the fetch folder
   (`ProtectSystem=strict`, `ProtectHome=yes`, `ReadWritePaths=` and `BindPaths=`
   that folder only), a `/run` that is an empty read-only tmpfs but for the one
   socket `/run/systemd/userdb/io.systemd.DynamicUser` (read-only: `ssh` looks up
   the dynamic user through `nss-systemd` there; the other sockets of `userdb`,
   the multiplexer, the name-service one that runs the host's NSS modules,
   `systemd-homed` and `systemd-machined`, are not there), the fetch folder and
   the credentials (`TemporaryFileSystem=/run:ro`), a `/var` that is an empty
   read-only tmpfs (`TemporaryFileSystem=/run:ro /var:ro`: only the helper's own
   privileged `ExecStartPre=` steps use `/var/lib/ah-fetch`, and they run outside
   the unit's namespace; `/var/tmp` is the unit's own tmpfs), no new
   privileges, no capability (empty bounding and ambient sets), no
   namespaces, no SUID or SGID file, no personality change, no writable and
   executable memory, no realtime, the system calls of `@system-service` on the native architecture less the keyring
   calls (`@keyring`: the unit's uid keeps no key after it ends) and `io_uring`
   (`RestrictAddressFamilies=` does not cover a socket made through it); a denied
   call fails with `EPERM` (`SystemCallErrorNumber=EPERM`) instead of killing the
   process, so that a hijacked client that makes denied calls in children, up to
   `TasksMax=` for the whole run, makes no stream of kills for the kernel to log
   and no log to rotate older entries out, no
   access to kernel tunables, modules, logs, control
   groups, the clock or the host name, a `/proc` of its own processes only, and
   limits for memory (1G), tasks (32), file size (512 MiB) and run time (600 s).
   Its network is the AI host's address only (`IPAddressDeny=any`,
   `IPAddressAllow=` that address, an IPv6 address without brackets there) over
   IPv4, IPv6 or a local socket. A socket file of the authority host is out of
   reach only where its folder is hidden: everything under `/run` but the one
   socket above (the D-Bus system bus, journald's, systemd-resolved's and
   nscd's sockets, the other sockets of `userdb`), everything under `/var`, the
   homes and `/run/user` (`ProtectHome=yes`), and `/tmp`, `/var/tmp` and `/dev`,
   which are the unit's own. Linux lets a process connect to a socket file on a
   read-only mount, so a socket file in any other folder (`/etc`, `/usr`, `/srv`,
   `/opt`, `/mnt`, `/media`), which the unit sees read-only, stays reachable
   when its mode lets the unit's user connect: the authority host should keep
   none there that others may write to. What stays reachable besides: the one
   `userdb` socket above, and every socket of the abstract namespace of the
   host's network namespace, which no file hides and the unit's network (the AI
   host's address, so not a network namespace of its own) leaves open: a
   hijacked client could still connect to one that a service of the authority
   host listens on. The fetch key
   and the known-hosts file of `/etc/authority-host/fetch` reach it by
   `LoadCredential=` and nothing else: only the one key file, only that
   known-hosts file, no agent, no proxy, no shared connection and no forwarding
   (the `sftp` options are the `sftp:` line of `--self-test`). Some of these
   settings do nothing, with no word, when the kernel lacks what is behind them
   (the seccomp filter without seccomp, `IPAddressDeny=` without eBPF cgroup
   support, a mount namespace, `ProtectProc=` without `hidepid`), so the unit
   checks itself: its last `ExecStartPre=` without a `+` (so under the same
   sandbox) stops the unit, and so the run before `sftp` starts, unless
   `/proc/self/status` shows `Seccomp: 2`, `NoNewPrivs: 1` and an all-zero
   `CapBnd` and `CapEff`, `/proc/1` and `/proc/sys` are not there
   (`ProtectProc=invisible` and `ProcSubset=pid`, which need a kernel with
   `hidepid` and `subset=` per mount), `id -un` names the unit's own user (the
   name service knows the dynamic user), the unit's cgroup holds `memory.max`
   1073741824 and `pids.max` 32 (`MemoryMax=` and `TasksMax=`, which do nothing
   when the controllers are not on for the unit; they bound the tmpfs of `/tmp`
   and `/var/tmp` and the forks), and a TCP connect to an address outside the
   allow rule, over IPv4 (`127.0.0.1`, or `127.0.0.2` when the AI host is
   `127.0.0.1`) and over IPv6 (`::1`), fails with the whole line `ssh: connect to
   host ADDRESS port 9: Operation not permitted` or `ssh: connect to host ADDRESS
   port 9: Connection timed out`, and no other (a refusal, a working connect, or
   `timed out during banner exchange`, which a connect that works to a silent
   listener gives, does not count; a host firewall that drops loopback port 9
   gives the second line without the address rule, and the message of the probe
   says that the rule is not in force or that this `ssh` words its connect line
   differently). Before it, a privileged step (`ExecStartPre=+`, outside the
   sandbox, so it can ask systemd) reads the unit's properties with `systemctl
   show` and stops the unit unless the unit is in `system.slice`, its
   `IPAddressDeny` is `any` (`0.0.0.0/0 ::/0`), its `IPAddressAllow` is the AI
   host's address and nothing else (the address, or the address with its full
   prefix, `/32` or `/128`: an IPv6 address has to be written in `fetch.conf` as
   `systemctl show` prints it, lowercase and compressed, and the message shows what
   `systemctl` said), and neither `system.slice` nor `-.slice` sets any
   `IPAddressAllow` (the allow lists of a parent slice are added to the unit's,
   so an allow there would widen the unit while the probe's connect still
   failed). **What these network checks do not prove:** that a host firewall does
   not give the probe the same result without the unit's own rule (the probe
   cannot tell a rule of the unit from a firewall that drops loopback port 9, and
   the property check reads what systemd was told, not what the kernel
   enforces), and that the eBPF program is attached to the unit's cgroup (it is
   inferred from the properties and the failed connects, never read from the
   kernel). The parent slices it checks are `system.slice` and `-.slice`. The
   exact text that `systemctl show` prints for these properties is taken from
   systemd's documentation and has not been tried on a host: the first pull is
   the first run, and a text that differs stops the run with its own line, never
   with a pass. A host with no `::1` on its loopback (IPv6 switched off) fails the
   IPv6 connect with another line and is refused: enable `::1` on `lo`. An AI host
   at `::1` is refused (the IPv6 connect goes there; the message is `fetch.conf line
   N: AI_HOST is ::1, the address the unit's own check connects to over IPv6 to see
   its address rule hold: the AI host is another machine`). A privileged step
   right after the probe (`ExecStartPre=+`) writes the marker
   `probe.ok` in the root-only work folder: only a unit that passed the check
   leaves it, and the dynamic user cannot write there. The helper says that the
   check failed only when the marker is absent; with the marker there, a line
   like the check's in the output is the AI host's (the client prints what the
   server sends), and the helper says so and treats the host as hostile, and it
   looks for such a line whatever the client's exit status, a fetch that ended
   well included. The same marker decides whether `No such file` and `No space
   left` in the output are read at all, and both are worded as the AI host's
   claim, never as the helper's finding: `No such file` says what the AI host's
   output says (`the fetch failed (systemd-run exit N): the AI host's output says
   release ID is not in its export folder (its words, not a check of this
   helper...)`), and `No space left` becomes `too large` or `too many entries`
   only from the helper's own measure of the fetch folder (its blocks and entries
   against the size and inodes of its tmpfs) and otherwise is quoted as the AI
   host's words about a folder that is not full. Not checked: `LimitFSIZE=` (a limit that cannot
   be off). The properties were tried in a user manager's unit, which has no
   dynamic user and no `/run/systemd/userdb`, so the dynamic user's lookup
   (`id -un` above), the mounts over the read-only `/run` and `/var` and the
   cgroup path have never run as a system unit before your host runs them. On a
   host that follows this guide the first system-unit runs are the key scan of
   "The fetch key" (step 4) and the proof of step 6, each before any pull, so a
   fault of one of them shows there first, as a line `ah-fetch probe:`; any of
   them that fails stops the run before `sftp`. The
   fetch folder is never open to anyone but the unit's dynamic user: it is
   root's and 0700, a privileged `ExecStartPre=` of the unit gives it to the
   unit's user (`chown` to the unit's user, `chmod 0700`, never 0777) just before
   `sftp` starts, and another writes the dynamic uid into a file of the helper's
   own work folder. As soon as the unit is gone, and before anything reads the
   folder, the helper gives it back (`chown root:root`, `chmod 0700`), and after
   the scan for stray files it refuses any entry of it that the dynamic uid does
   not own (`an entry of the fetch folder is not the fetch's (PATH): another
   account wrote there; treat the accounts of this host as hostile and do not go
   on`: a local account that got into the folder while the unit ran has no way to
   leave an entry that is the unit's). The unit's output goes to the root-only log
   `/var/lib/ah-fetch/fetch.out`, at most 1 MiB of it, and is shown only when the
   fetch fails, each line after `| ` and through `cat -v`, never raw. Every wait is
   bounded. That the fetch took longer than 600 seconds is told by the measured
   time alone, never by an exit code: the client's exit code is the AI host's to
   choose, so `systemd-run` exit 124, 137 or 143 after a shorter time is a failed
   fetch whose exit code the AI host can choose, and the helper says so.
   Afterwards the helper stops the unit (that ends every process of the
   fetch, a child that holds the log pipe included), and as a second line it stops
   if a unit of the fetch is left (`systemctl is-active`) or if any file owned by
   the unit's dynamic uid exists outside the fetch folder: `find -xdev` from the
   mount point of every local filesystem of `/proc/self/mounts` that is not
   read-only (not `proc`, `sysfs`, `devtmpfs` and the other kernel or network
   filesystems; a writable FUSE mount is looked at too, by a `find` of its own,
   and one that cannot be looked at stops the run with a message that names it),
   at most 300 seconds in all (Ctrl-C does not stop that last scan). A look is
   clean only when every `find` recorded a status of 0 and wrote nothing on its
   standard error: any other status, a status that was not recorded, or any line
   on standard error is an incomplete look, which stops the run, keeping and naming
   any file it did find (`...; the look was incomplete too (WHY), so there can be
   more`). It
   prints one line, `files owned by uid N outside the fetch folder: COUNT[ (K of
   them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev
   -uid N finds them)]; the list (names of letters, digits and ._@+-/ only) is in
   /var/lib/ah-fetch/owned.list; the first ones:` (the part in square brackets
   only when there are such files; `COUNT` is `at least COUNT` when the list was
   cut at 100000 lines), and then the first ten, cut to 80 bytes. The list is
   the root-only file `/var/lib/ah-fetch/owned.list`. Each file is one line
   however its name is made (a name with a newline is one file), and only a name
   of letters, digits and `._@+-/` is printed and listed: a file whose name has
   any other byte is counted but not listed, and the first line of the list,
   `not listed: (K of them ...)`, says how many. The uid must be one of systemd's
   range for dynamic users, 61184 to 65519, or the run stops (a small uid would
   make the scan look for a real account's files). A dynamic uid is handed out
   again, so a file of a stopped `DynamicUser=` service from before keeps it: a
   hit can be such a stale file, and each file is to be judged.
   That scan runs after every fetch that started, also when the fetch is refused
   for its log, fails to end, or the helper gets a signal, so that a stray file is
   always named. It says what it is doing: `fetching releases/ID from the AI host,
   in the unit ah-fetch-SUFFIX.service, with no terminal (up to 600 s)`, and
   `looking for files of the fetch's dynamic user (uid N) on every writable local
   filesystem (at most 300 s)` (on the way out after a signal or a refusal:
   `... on every writable local filesystem: it ends within 300 s, and Ctrl-C does
   not stop it`). Last it requires that the fetch made exactly `releases/ID` in the
   fetch folder, a real folder, and nothing else.
3. **Stage.** Root checks the shape of the fetched tree and counts it (entries
   and bytes) before it copies anything: more than 20000 entries, a file over 512
   MiB or a tree over 2 GiB is refused. It then copies the tree into a fresh
   root-owned folder `/var/lib/ah-fetch/ID.XXXXXXXX` with links copied as links,
   never followed (`cp -R -P`), makes everything in it root's and strips the
   setuid, setgid and sticky bits and the write bits of group and others
   (`chown -R root:root`, `chmod -R go-w,u-s,g-s,a-t`), and removes the fetch
   folder and unmounts the tmpfs. From here on only the stage is read: nothing in
   it can change between what the owner is shown, what he signs and what the
   switch imports.
4. **Verify**, before showing anything. The tree holds only folders and regular
   files with one link, and only names of letters, digits and `._@+-` (the
   switch's own name set), at most 128 bytes to a name, 16 folders deep and 512
   bytes to a path (the switch's own limits, so that nothing is shown that the
   switch would refuse); it is within the bounds of step 3; `MANIFEST` and
   `SHA256SUMS` are there, hold only printable ASCII and newlines, and are at most
   4 MiB each; `SHA256SUMS` lists at least one file, has only well-formed lines
   (64 hex digits, two blanks, a path) and clean relative paths, each listed once;
   the files listed are exactly the files present, apart from `SHA256SUMS`, and
   there is no `SHA256SUMS.sig`; `sha256sum -c --strict` passes; `MANIFEST` holds
   `id`, `counter`, `commit`, `built_on`, `go_version` and `package_snapshot`,
   each once and not empty, says `id: ID` and the id's counter (a number), and its
   commit is lowercase hex and starts with the id's short commit; `go_version`,
   `built_on` and `package_snapshot` are each 1 to 128 bytes of letters, digits
   and `._:+-` (the builder's own set); the counter is above
   `/var/lib/authority-host/highest-counter` and at most 8 above it (a larger jump
   is refused unless the owner passes `--counter-jump N` with that exact counter,
   because a switch that runs uses its counter for good). A missing
   `highest-counter` is refused when a current release exists, as the switch does.
   It takes the tree digest of the stage (see "What the owner compares, and
   against what"). Each failure removes the stage and exits non-zero, and a path
   that came from the AI host is printed cut to 80 bytes, with control bytes made
   visible.
5. **Show.** Nothing fetched reaches the terminal raw: every value and every diff
   line goes through a filter that makes control bytes visible, a file with
   control bytes is not shown, and no pager is used. It prints `release:`,
   `counter: H -> N`, `commit:`, `go_version:`, `built_on:` and
   `package_snapshot:` of `MANIFEST`; `SHA256SUMS sha256:`, the one value the AI
   host also printed; `tree sha256:`, the digest of the release folder's files
   with their executable bits and of its folders, and the exact command a second
   builder runs for it (the next line; `--self-test` prints it as `tree digest:`);
   the live release (`live release: ID (signed: yes)` or `no`,
   or `live release: none found`) and `highest counter:`; and `changes against
   the live release:` with ` expected:` and ` unexpected:` under it, in two
   classes. **Expected** changes are `MANIFEST` (when only its `id`, `counter` and
   `commit` differ, key by key) and a unit file that is byte-equal to the live one
   once the live release's id is replaced by the new id: the helper computes this
   itself. **Unexpected** changes are everything else: any other `MANIFEST` key
   (`MANIFEST KEY: OLD -> NEW`, also for a key added or removed, which shows as
   `(absent)`), an added or removed folder, a file whose mode differs from the live
   one even when its bytes are the same (`mode changed PATH: OLD -> NEW`: a `share/`
   file made executable changes no sum), and every other path. The command lists in `share/` (`reload.list`,
   `stop.list`, `validators.list`, `health.cmd`), the units and `share/ah-fetch`
   run as root, so a changed text file weighs as much as a changed binary: for
   each it prints `diff -u` against the live copy, except a file with a byte
   outside printable ASCII, tab and newline (`changed, holds control bytes: not
   shown`) or over 64 KiB (`too large to show`). A path under `bin/` is `(a
   program: not shown)`. The comparison with the live release is a set of sorted
   lists, each merged in one pass (not a scan of a whole table for each key, so a
   manifest of 4 MiB or a tree of 20000 entries is no quadratic loop), and every
   producer and every write of a comparison file is checked: when one fails, the
   helper stops before the digests and the signing prompt with `the comparison
   with the live release is incomplete (WHY): nothing was signed; look at the
   state folder and the disk (full or read-only?) and run again` (the log's result
   is `compare-failed`), never a summary that is missing a change. One line sums
   up: `no unexpected change`, or `N unexpected changes: read each one, or compare
   a second builder's digests (both: SHA256SUMS and tree), before signing`.
6. **Sign.** It repeats the SHA-256 of `SHA256SUMS`, the tree digest and that
   summary just above the prompt, and asks the owner to type the id (`type the release ID to sign it
   (anything else removes the stage and signs nothing): `). Anything else removes
   the stage and signs nothing. The id he types is never printed, logged or passed
   on by the helper (the terminal itself does echo it, as he types it). Then it says `signing SHA256SUMS: ssh-keygen asks for the passphrase of the key; type it there`
   and runs `ssh-keygen -Y sign -n authority-host-release` with the signing
   key (`SIGN_KEY`), with a cleared environment (`env -i`, so that no
   `SSH_ASKPASS`, `DISPLAY` or agent socket can move the prompt off the
   terminal). `ssh-keygen` asks for the passphrase on the terminal. Then it checks
   the signature with the switch's own command and the policy's signers file and
   principal, and prints `signature verified: Good "authority-host-release"
   signature for release-signer`.
7. **Switch.** It runs the installed `/usr/local/sbin/ah-switch`, never a program
   from the stage. First `ah-switch --dry --from STAGE ID`: in signed mode the
   dry run needs the signature file but does not verify it, and it checks the
   sums, the manifest, the lists, the programs, the unit environment and the
   counter in place. It says `dry run: ah-switch --dry --from STAGE ID`, shows that
   output and asks the owner to type the id again
   (`type the release ID again to switch (anything else keeps the signed stage
   for ah-fetch --resume ID): `): this second prompt is the helper's, not the
   switch's. Anything else keeps the signed stage for `--resume ID` and stops.
   Then it says `switching: ah-switch --from STAGE ID (hangup, interrupt and
   terminate are ignored until it ends)` and runs `ah-switch --from STAGE ID`;
   from here until the switch has ended the helper ignores hangup, interrupt and
   terminate. What `ah-switch` does with a
   signal is its own: it keeps an ignored hangup and interrupt, but a terminate
   sent to `ah-switch` itself (a `kill`, not the terminal) ends it, which is why
   the run is in `tmux`: the terminal then cannot go away and no hangup reaches
   the switch. The switch copies the stage into its own fresh
   `releases/.import-ID-RANDOM` as new root-owned files, verifies that copy (the
   signature included), seals it read-only and renames it to `releases/ID` (see
   [putting a release on the host](README.md#putting-a-release-on-the-host));
   then it runs its no-AI check, validators, reloads and health check. Last the
   helper prints `ah-switch status:` with the switch's status and says `type the
   ack that status prints, in your own words: this helper never types it`. The
   owner types the ack himself, in his own words; the helper never types it for
   him.
8. **Clean up and record.** It removes the stage on every exit, whatever the
   outcome, also a refusal before any import, unless it is kept on purpose (a
   wrong passphrase, a dry run that failed, a second id that did not match: see
   `--resume` below), and appends
   one line to the root-only `/var/lib/ah-fetch/log`: the time, the id, the sums
   digest, the `sudo` user, the result (`switched`, `kept`, `refused`,
   `fetch-failed`, `compare-failed`, `switch-failed`, `interrupted` or
   `dropped`), and
   `typed-twice=yes` or `typed-twice=no` (never the typed text).

**Options.**

- `ah-fetch --local DIR ID` is the fallback when the pull cannot connect (the
  AI host's sshd is down, a firewall change is needed first, the owner is on
  another network). `DIR` is an absolute path to a real folder, not a link. The
  owner brings the release folder himself, on removable media or copied with his
  own login from his keyboard device. It skips the fetch only: root counts and
  copies `DIR` into the stage exactly as above, and every check, the signature
  and the switch are the same.
- `ah-fetch --resume ID` continues a stage the helper kept on purpose (a wrong
  passphrase, a dry run that failed, a second id that did not match). A kept
  stage has a root-only marker beside it (`ID.XXXXXXXX.kept`, holding the sums
  digest, and `counter-jump=N` when the owner accepted a jump, so that `--resume`
  does not ask for the flag again); there is at most one per id. `--resume` runs
  every check of step 4 again and shows the digest and the change summary again.
  It refuses a stage whose `SHA256SUMS` is not the one in its marker (`the kept
  stage changed since it was kept`). A stage that holds a signature has it
  verified and goes on to the dry run; a stage kept after a wrong passphrase has
  none, and asks for the id to sign. A stage without a marker is never used.
- `ah-fetch --drop ID` removes a kept stage and its marker (`dropped the kept
  stage of ID`).
- `--counter-jump N` allows a counter more than 8 above the highest, with that
  exact counter.
- `--self-test` runs nothing; it prints the lines listed above, among them the
  exact option line, the fetch's own command line and the tool list.
- `ah-fetch activation` is refused (`ah-fetch activation is not built (TODO, note
  Q9a: it belongs to the N6 build)`): the managed activation record has no path,
  format or replay guard yet.

### What the owner compares, and against what

The `SHA256SUMS` digest the lead prints comes from the AI host, and so does the
release. If they are equal, that proves two things: the transfer was intact,
and what arrived is what the lead says it built. It does **not** prove that the
release is what its commit would build, or that it is free of a fault made by
an AI.

A compromised AI host prints the digest of whatever it serves. **A hash printed
on the AI host is not independent evidence**: it controls both the file it serves
and the hash it prints for it, so typing
that hash by hand on the authority host protects the transfer and nothing more.
That holds for the first root executable of a fresh host (the switch binary and
`host-bootstrap.sh` of step 3 of "The first deploy", which root runs on the
strength of such a hash), for the boot unit and the baseline's checker (the same
kind of hash), and for every release: both digests the helper shows are of the
bytes the AI host served. What is independent of the AI host:

| Check | What it ties | Independent of the AI host? |
| --- | --- | --- |
| The change summary of the helper (a diff against the live release) | Which files differ from what already runs. Text files under `etc/` and `share/` are read on the host itself | Yes, for what it shows, because the helper never prints fetched bytes raw. It says nothing about a changed binary. A changed command list or unit is root code too: read it as such |
| The commit and its tag on the code host | `MANIFEST`'s commit is a commit the owner published as a tag | Partly: the tag was pushed from the AI host. It does not tie the binaries to that commit. Read the tag's commit on the code host's page, on any device that is not an AI host (his phone, for example), and compare all 40 hex digits with the `commit:` line |
| A reproducible rebuild on a second builder | The binaries and the whole folder match what the commit builds | Yes, against a compromise of the one AI host; not against a fault in the source, or one the two builders share |
| Code review of the diff since the last release | What changed in the source | Only as far as the reviewer is independent |

**The second builder's rebuild is the independent check, and it is recommended,
not optional, for a fresh host's bootstrap and for any release whose summary
shows a program change** (a line `... (a program: not shown)` under `bin/`; a
changed command list, unit or `share/ah-fetch` runs as root too, so read it, and
rebuild when you cannot explain it). The standing check on every other pull is
the change summary and the code-host tag. A second builder is a machine that is
not the AI host that built the release and does not take its source from it: a
clean checkout of the tag from the code host, the toolchain pinned in
`.go-version`, the same build flags, the same filled source and the same
`ah-release build` flags; `ah-release build` uses no clock, so it should reach
the same digests. The authority host cannot be that builder: `go` is a forbidden
package there. What he compares, by hand, with what the authority host shows:

- **For a release, two digests**, both of which the helper prints, repeats just
  above the signing prompt and logs, and both of which must match:
  - the digest of `SHA256SUMS` (the line `SHA256SUMS sha256:`), which covers the
    contents of every file: on the second builder,
    `sha256sum RELEASE-FOLDER/SHA256SUMS | cut -d' ' -f1`;
  - the tree digest (the line `tree sha256:`), which also covers every file's
    executable bit and every folder, and so an executable bit changed or an empty
    folder added, which `SHA256SUMS` does not show (the helper lists both as
    unexpected changes, and a matching `SHA256SUMS` digest alone leaves them
    unchecked). It is the SHA-256 of the sorted lines `d PATH` (a folder), `x PATH`
    (a file with an execute bit) and `f PATH` (any other file) of the release
    folder. On the second builder, in the folder of his own build of the
    release (`RELEASE-FOLDER`; the signature, when there is one, is left out):

    ```
    (cd RELEASE-FOLDER && { find . -mindepth 1 -type d -printf "d %P\n"; find . -type f ! -path ./SHA256SUMS.sig -perm /111 -printf "x %P\n"; find . -type f ! -path ./SHA256SUMS.sig ! -perm /111 -printf "f %P\n"; } | LC_ALL=C sort | sha256sum | cut -d " " -f1)
    ```

    The helper prints this command after the tree digest, and `sh ah-fetch
    --self-test` prints it as `tree digest:`. Both digests have to equal the
    values on the authority host's screen, typed by hand where you compare them.
- **For the bootstrap files** (`host-bootstrap.sh`, the switch binary, and the
  boot unit), the digests are of the copies in `/root/ah-bootstrap` (step 3 of
  "The first deploy"): on the second builder, build `ah-switch` with the command of
  step 1 from the same clean checkout and run `sha256sum` on it and on
  `deploy/authority-host/bootstrap/host-bootstrap.sh` (and on
  `deploy/authority-host/bootstrap/ah-switch-boot.service`); the values must
  equal what `sha256sum` prints for the copies on the authority host, **and**
  the hash you pass to `--switch-sha256`. The hash printed on the AI host in
  step 1 is only the transfer's check.

### Rules for pasting

Anything typed into the authority host's root shell is root code there, and a
text the AI host wrote may have been changed on the way:

- Work inside `tmux` on the authority host.
- Paste one line at a time. Read it on the authority host's screen before
  Enter. Stop at anything that does not match this page as first reviewed.
- Never paste into the authority host's root shell a text the AI host produced
  at run time: a host key, a digest, an id. Compare those by eye, and type ids
  by hand.
- Text copied from the authority host to the AI host (the fetch key's public
  line) is fine.

### Pulling by hand

Until a release that carries `share/ah-fetch` is live and the helper is
installed, the pull is done by hand, from the owner's own root session in
`tmux`. It is the same sequence the helper runs, and the fetch runs in the same
sandbox: the `ahunit`, `ahsftp` and `ahin` functions of "The fetch key" (step 3)
run the `systemd-run` line that `ah-fetch --self-test` prints, as the unit
`ah-fetch-hand`; define them again in a new root shell. The checks the helper
makes in code are lines you read. `EXPORT` is the folder name under `/releases`
on the AI host: the release's `ID`, or `bootstrap` for the files of step 3 of
"The first deploy" (and the boot unit of the README's "Boot requalification");
`IN` is the fetch folder. Read `systemctl --version` first: the unit needs systemd
256 or newer, as the helper does.

1. **Fetch**, in the sandbox, with no terminal, into the capped tmpfs that `ahin`
   makes outside every home. Add `-o Port=N` before the destination when the AI
   host's sshd port is not 22, and put an IPv6 address in brackets there:

   ```
   ahin; IN=/run/ah-fetch-in/in
   printf 'get -R -p /releases/EXPORT %s/EXPORT\n' "$IN" > /var/lib/ah-fetch/hand.batch
   ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/fetch.out 2>&1; echo "sftp exit: $?"
   cat -v /var/lib/ah-fetch/fetch.out
   ahafter
   ls -A "$IN" | ahsee
   ```

   `sftp exit: 0` is required. `ahafter` (step 3 of "The fetch key") is the
   helper's second line: `is-active` must say `inactive` (the unit is gone, with
   everything in it), `probe:` must say `passed`, `uid:` a number from 61184 to
   65519, it has taken the fetch folder back (`chown root:root`, `chmod 0700`)
   before you read anything, and its `find` over every writable mount that is not
   a kernel or network file system (the helper's own list, in the definition) must
   print nothing, and so must the line about an entry of the fetch folder that is
   not the unit's (a file of the unit's dynamic uid outside the fetch folder, or
   an entry in it that the unit's uid does not own, means a fetch client or
   another account wrote where it should not: do not go on, and treat the AI host
   as hostile). `ls -A "$IN" | ahsee`
   must print `EXPORT` and nothing else (the helper's `the fetch did not make
   exactly releases/ID`). The fetch has no terminal and its
   output is read only through `cat -v`. `-F /dev/null` leaves every forwarding
   off, and `-o ForwardAgent=no` says so again; `ah-fetch --self-test` prints the
   helper's own exact option line.

2. **Check the fetched folder, then stage it**, as root. The unit is gone and
   `ahafter` has given the folder back to root (`0700`), so nothing changes under
   these lines. Check it the way the helper does, **before any copy** (a hard-linked
   file that a recursive copy turns into independent files would pass the same check
   afterwards): a real folder; at most 20000 entries; no file over 512 MiB and
   at most 2 GiB in all (apparent size, in KiB); only names of letters, digits and
   `._@+-`, of at most 128 bytes, and paths of at most 512 bytes; no folder more
   than 16 deep; only folders and regular files, each file with one link. Each line
   must print what it says; any other output means stop (do not copy, run `umount
   /run/ah-fetch-in`, and treat the AI host as hostile). `D` is the fetched
   folder, and the names go through `ahsee` (at most three, cut to 80 bytes, the
   control bytes visible):

   ```
   D="$IN/EXPORT"
   test -d "$D" -a ! -L "$D" && echo real-folder                                # real-folder
   find "$D" -mindepth 1 | wc -l                                                # at most 20000
   find "$D" -type f -size +524288k -printf '%P\n' | ahsee                      # nothing
   du -sk --apparent-size "$D"                                                  # at most 2097152, then the folder
   find "$D" -mindepth 1 -name '*[!A-Za-z0-9._@+-]*' -printf '%P\n' | ahsee     # nothing
   find "$D" -mindepth 1 -printf '%f\n' | LC_ALL=C awk 'length > 128' | ahsee   # nothing
   find "$D" -mindepth 1 -printf '%P\n' | LC_ALL=C awk 'length > 512' | ahsee   # nothing
   find "$D" -mindepth 17 -type d -printf '%P\n' | ahsee                        # nothing
   find "$D" ! -type f ! -type d -printf '%P\n' | ahsee                         # nothing
   find "$D" -type f -links +1 -printf '%P\n' | ahsee                           # nothing
   ```

   Only then copy it into a fresh folder that is no home, with the setuid,
   setgid and sticky bits stripped as the helper does:

   ```
   S=$(mktemp -d /var/lib/ah-fetch/EXPORT.XXXXXXXX)
   cp -R -P --preserve=mode "$IN/EXPORT/." "$S/"
   chown -R root:root "$S"; chmod -R go-w,u-s,g-s,a-t "$S"
   umount /run/ah-fetch-in
   rm -f /var/lib/ah-fetch/hand.batch
   ```

   The first line of the check must print `real-folder`: the fetch folder's
   `EXPORT` is a real folder and not a link.

3. **Verify** the stage. Run the checks of step 2 again, with `D="$S"` as their
   first line (the stage is root's copy; they must say the same), then each line
   below must print what is said, or remove `$S` and stop. For a release (not for
   `bootstrap`):

   ```
   test ! -e "$S/SHA256SUMS.sig" && echo no-sig       # no-sig
   grep -vcE '^[0-9a-f]{64}  [A-Za-z0-9._/@+-]+$' "$S/SHA256SUMS"    # 0
   cut -c67- "$S/SHA256SUMS" | grep -cE '(^|/)\.\.?(/|$)|^/|//|/$'   # 0
   LC_ALL=C grep -c '[^ -~]' "$S/MANIFEST" "$S/SHA256SUMS"    # 0 for both
   (cd "$S" && find . -type f ! -path ./SHA256SUMS -printf '%P\n' | LC_ALL=C sort) > /root/have.txt
   cut -c67- "$S/SHA256SUMS" | LC_ALL=C sort > /root/listed.txt
   diff /root/have.txt /root/listed.txt && echo same-files     # same-files
   (cd "$S" && sha256sum -c --strict --quiet SHA256SUMS) && echo sums-ok   # sums-ok
   for k in id counter commit built_on go_version package_snapshot; do printf '%s ' "$k"; grep -cE "^[[:space:]]*$k[[:space:]]*:" "$S/MANIFEST"; done   # each key 1
   grep -E '^[[:space:]]*(go_version|built_on|package_snapshot)[[:space:]]*:' "$S/MANIFEST" | sed 's/^[^:]*:[[:space:]]*//; s/[[:space:]]*$//' | grep -cvE '^[A-Za-z0-9._:+-]{1,128}$'   # 0
   cat -v "$S/MANIFEST"                               # id: ID, counter, commit
   ```

   The `MANIFEST` must hold each of `id`, `counter`, `commit`, `built_on`,
   `go_version` and `package_snapshot` once and not empty, as the helper
   checks it: it says `id: ID` and the id's counter (a number), a commit of
   lowercase hex (7 to 64 digits) that starts with the id's short commit, and
   `go_version`, `built_on` and `package_snapshot` of 1 to 128 bytes of letters,
   digits and `._:+-` (the two lines above print the keys' counts and the count of
   values that fail the pattern). **The counter rule**, as a command (the
   helper's own: the counter is a number, it is the id's counter, it is above
   `/var/lib/authority-host/highest-counter` and not more than 8 above it, and
   when a current release exists that file must be there, a regular file, and
   hold a number). Put the id you pulled in place of `ID`:

   ```
   HF=/var/lib/authority-host/highest-counter
   if [ -f "$HF" -a ! -L "$HF" ]; then H=$(sed 's/[[:space:]]//g' "$HF"); elif [ -e "$HF" -o -L "$HF" -o -e /opt/authority-host/current -o -L /opt/authority-host/current ]; then H=bad; else H=0; fi
   N=$(sed -n 's/^[[:space:]]*counter[[:space:]]*:[[:space:]]*//p' "$S/MANIFEST" | sed 's/[[:space:]]*$//')
   printf '%s\n%s\n' "$H" "$N" | grep -cvE '^[0-9]{1,18}$'       # 0: both are numbers
   H=$(printf '%s' "$H" | sed 's/^0*//'); N=$(printf '%s' "$N" | sed 's/^0*//')
   [ "${N:-0}" -gt "${H:-0}" ] && [ "${N:-0}" -le $((${H:-0} + 8)) ] && echo counter-ok          # counter-ok
   [ "${N:-0}" = "$(printf '%s' ID | sed 's/-.*//; s/^0*//')" ] && echo counter-of-id            # counter-of-id
   ```

   The first prints `0`, the second `counter-ok` and the third `counter-of-id`;
   anything else is a stop (a `highest-counter` that is missing while `current`
   exists, a link, or not a number gives `bad` and a count above 0; a counter
   that is not above the highest is a release that needs a new build; a jump of
   more than 8 is the owner's own decision, which the helper takes only with
   `--counter-jump N` naming that exact counter, and a stop here until you made
   it).

4. **Compare**, as in "What the owner compares, and against what". The two
   digests the helper prints are these (the second is the command the helper and
   `--self-test` print, with `"$S"` for `RELEASE-FOLDER`):

   ```
   sha256sum "$S/SHA256SUMS" | cut -d' ' -f1
   (cd "$S" && { find . -mindepth 1 -type d -printf "d %P\n"; find . -type f ! -path ./SHA256SUMS.sig -perm /111 -printf "x %P\n"; find . -type f ! -path ./SHA256SUMS.sig ! -perm /111 -printf "f %P\n"; } | LC_ALL=C sort | sha256sum | cut -d " " -f1)
   ```

   Against the lead's values they prove the transfer only. Against a second
   builder's rebuild of the same commit they are the independent check, and a
   fresh host's bootstrap and any release with a program change get it (see
   above). When a release is live, also `diff /opt/authority-host/current/SHA256SUMS
   "$S/SHA256SUMS"`, which must show only the lines you expect. For each unit
   file, let the host do the comparison, with `OLD` the id that `current`
   points at (`ah-switch status` shows it):

   ```
   sed "s/OLD/ID/g" /opt/authority-host/current/etc/systemd/system/UNIT | cmp - "$S/etc/systemd/system/UNIT" && echo only-the-id
   ```

   It must print `only-the-id`. `SHA256SUMS` does not show two changes of the
   helper's own comparison (the tree digest does), so make them too, when a
   release is live: a file
   whose bytes are the same but whose executable bit changed, and a folder added
   or removed. Each `diff` must print nothing, or only what you expect (the
   helper lists them as `mode changed PATH: OLD -> NEW`, `added folder PATH` and
   `removed folder PATH`; a `share/` file that became executable can now run):

   ```
   (cd /opt/authority-host/current && find . -type f -perm /111 | LC_ALL=C sort) > /root/exec-live.txt
   (cd "$S" && find . -type f -perm /111 | LC_ALL=C sort) > /root/exec-new.txt
   diff /root/exec-live.txt /root/exec-new.txt | cat -v
   (cd /opt/authority-host/current && find . -type d | LC_ALL=C sort) > /root/dirs-live.txt
   (cd "$S" && find . -type d | LC_ALL=C sort) > /root/dirs-new.txt
   diff /root/dirs-live.txt /root/dirs-new.txt | cat -v
   ```

   To read a diff, pipe it through `cat -v`:
   `diff -u LIVE NEW | cat -v`. Check the tag's commit on the code host as
   above.

5. **Sign**, and check the signature with the switch's own command:

   ```
   ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release "$S/SHA256SUMS"
   ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s "$S/SHA256SUMS.sig" < "$S/SHA256SUMS"
   ```

   The first asks for the passphrase; the second must say `Good
   "authority-host-release" signature for release-signer`.

6. **Switch.** Run `ah-switch --dry --from "$S" ID` and read it, then
   `ah-switch --from "$S" ID`. A failure of the first signed switch cannot roll
   back when `previous` is unsigned (see "A signed policy with an unsigned live
   release"): read "When a step fails". Then `ah-switch status`, and type the
   `ack` it prints, in your own words (see step 5 of "The first deploy"). Last
   remove the stage: `rm -r "$S" /root/have.txt /root/listed.txt /root/exec-live.txt /root/exec-new.txt /root/dirs-live.txt /root/dirs-new.txt`.

7. **Prove it.** `ls /opt/authority-host/current/SHA256SUMS.sig` shows the
   file; verify it with the second command of step 5 on `current`'s own
   `SHA256SUMS`; the services the release runs are active; and the port-22 proof
   of "The fetch key" ends with a timeout or `Connection refused`.

## The first deploy

### 1. Build the binaries, static

Both programs that run on the host are built without cgo, so they depend on
nothing installed there. From the repository root on the AI host:

```
mkdir -p build/authority-host
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ah-switch ./cmd/ah-switch
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ah-noaicheck ./cmd/ah-noaicheck
ldd build/authority-host/ah-switch      # "not a dynamic executable"
sha256sum build/authority-host/ah-switch deploy/authority-host/bootstrap/host-bootstrap.sh
```

Keep the two `sha256sum` lines (the switch binary and the bootstrap script): you
type those hashes on the authority host in step 3. Do not copy them from the
authority host, and do not paste them from a message (see "Rules for pasting").
**These hashes are not independent evidence.** They are made on the AI host, and a
compromised AI host controls both the binary and the hash it prints; comparing
them on the authority host shows only that the transfer was intact. The first
root executable of a fresh host, the switch binary, runs on this hash alone unless
a second builder rebuilds it: build the same commit on a machine that is not the
AI host, from a clean checkout of the tag from the code host, with the command
above and the pinned toolchain, and compare its `sha256sum` of `ah-switch`
and of `host-bootstrap.sh` with the hashes of the copies in step 3 (see "What
the owner compares, and against what"). Do this for a fresh host's bootstrap.

### 2. Build the release

`ah-release build` makes the release folder, named for its id
(`COUNTER-COMMIT`, for example `0007-ab12cd3`): the `MANIFEST`, `SHA256SUMS`,
the `bin/`, `etc/` and `share/` of [the layout](README.md#layout), and no
`SHA256SUMS.sig`: the AI host signs nothing, and the owner signs on the
authority host when he pulls the release. Run `ah-release build --help` for its inputs (the
binaries from step 1, the counter, where to write). The counter must be above
every counter the host has seen. Then check it, and export it (see "Exporting a
release" under "The export folder on the AI host"):

```
ah-release check --no-noaicheck DIR/ID
```

`--no-noaicheck` is how the AI host checks a release: it reads the
folder back (sums, manifest, shape, the coverage of the lists) without running
the release's own no-AI check, which would look at this machine, not at the
authority host, and report its agent tools. Run the no-AI check where it is
meant to pass: on the authority host, where the switch runs it itself on the
verified copy of the release before anything changes (see step 4), or here
with `--root` pointing at a copy of the host's tree. The export folder's copy is
checked the same way once it is there.

If the release is to pass the no-AI check under `--require-policy`, fill the
unit, port and firewall allowlists of the source tree from the host's baseline
first, with `ah-release baseline` (see [Filling the
allowlists](README.md#filling-the-allowlists)): collect the files on the host
(`HIT unit` names, `ss -H -ltn` ports, `nft list ruleset`; the unit names come
from running the unfilled release's own checker as root, so verify a
root-owned copy of that release first, as the README says there), run
`ah-release baseline --src deploy/authority-host ... --out DIR` and build with
`--src DIR`. The package allowlist, `share/packages.allow`, is empty on
purpose and stays empty: it is not filled from the baseline, and an installed
package it does not name is only a note, never a hit (the owner's ruling; the
packages in `forbidden-packages.list` stay a hard finding). `baseline` enrolls any firewall listing, but it prints a `WARNING:
no-default-deny HOOK` line (and writes the same words into the header of
`share/nft.digest`) for each of the hooks `input`, `output` and `forward` that has
no active base chain of type `filter` with `policy drop` (a chain in a table that
is not dormant, covering IPv4 and IPv6); read them before you build.
`--require-default-deny` makes it refuse such a listing instead. It reads only
the first rule of such a chain: a first rule that is an unconditional `accept`
makes the chain not count, while later accepts and jumps are not read, so a
chain with a drop policy whose rules accept everything in another way still
counts. The warning therefore says that a base chain drops by policy, never
that its rules drop anything: read the rules yourself. The host's firewall is
the owner's: the baseline pins the rules as they are and does not judge them.

The baseline records what listens while you collect it, and step 3 leaves
caddy stopped, so on a fresh host `ports.txt` holds the ssh port and not the
front end's. The switch restarts caddy and then runs the no-AI check of phase
`post`, which reports every listening port that `ports.allow` does not name:
the first switch would end `failed` on its own service. So read `ports.txt`
and add the line 80 to ports.txt (the port of the shipped Caddyfile's `:80`
site; use the ports your own Caddyfile serves) before you run `ah-release
baseline`, and check that it is in `share/ports.allow` of the release you
build.

### 3. Set the host up, once: bootstrap, dry then apply

Put the script and the switch binary into the export folder on the AI host
(`releases` belongs to `NAME`, see "The export folder on the AI host"), and
pull them by hand: a fresh host has no helper yet, but it has the fetch key and
the sandbox's functions (see "The fetch key"). On the AI host:

```
install -d -m 0755 /srv/ah-releases/releases/bootstrap
cp deploy/authority-host/bootstrap/host-bootstrap.sh build/authority-host/ah-switch /srv/ah-releases/releases/bootstrap/
```

Then, on the authority host, run step 1 of "Pulling by hand" with `EXPORT` set
to `bootstrap` (`/releases/bootstrap`, fetched into `"$IN"/bootstrap`). The
fetch folder holds what the unit fetched until the tmpfs is gone, so as root
check each file to be a plain one **before** it is copied (a file that is not
regular, such as a pipe, could block the copy before you saw any message), copy
both files into a new folder only root can write, and judge and run only those
copies. Nothing in the fetch folder is read, hashed or run in place. The names
go through `ahsee`, and a name is only a fixed one here:

```
mkdir -m 0700 /root/ah-bootstrap
test -d "$IN/bootstrap" -a ! -L "$IN/bootstrap" && echo real-folder
ls -A "$IN/bootstrap" | ahsee
find "$IN/bootstrap" -mindepth 1 \( ! -type f -o -links +1 -o -size +524288k \) -printf '%P\n' | ahsee
for f in host-bootstrap.sh ah-switch; do test -f "$IN/bootstrap/$f" -a ! -L "$IN/bootstrap/$f" || echo "not a regular file: $f"; done
cp -P "$IN/bootstrap/host-bootstrap.sh" "$IN/bootstrap/ah-switch" /root/ah-bootstrap/
find /root/ah-bootstrap -mindepth 1 ! -type f
umount /run/ah-fetch-in
rm -f /var/lib/ah-fetch/hand.batch
sha256sum /root/ah-bootstrap/host-bootstrap.sh /root/ah-bootstrap/ah-switch
```

The first line must print `real-folder`, the `ls` the two names (and the boot
unit's, when you pulled it, see the README's "Boot requalification") and nothing
else, and the `find`, the `for` and the second `find` nothing: any other output
is a stop before the copy (`umount /run/ah-fetch-in`, and treat the AI host as
hostile).

**What the hashes are worth.** Compare the two hashes with the lines you kept in
step 1, typed by hand: if they are equal, the copies are the files that the AI
host printed hashes for, and the transfer was intact. That is **not independent
evidence**: a compromised AI host controls the binary and the hash it prints for
it, and root runs these files next. The independent check is a second builder's
rebuild (see "What the owner compares, and against what"): his `sha256sum` of
`ah-switch` and of `host-bootstrap.sh`, from a clean checkout of the tag built
on a machine that is not the AI host, must equal the two hashes above, and the
value you give `--switch-sha256` should be his. It is recommended for every fresh
host. Read
`/root/ah-bootstrap/host-bootstrap.sh` (the copy, not the fetched file). From
here on run only the copies, even for `--dry`:

```
sh /root/ah-bootstrap/host-bootstrap.sh --dry   --switch-bin /root/ah-bootstrap/ah-switch --switch-sha256 HASH_FROM_STEP_1 --link-caddy
sh /root/ah-bootstrap/host-bootstrap.sh --apply --switch-bin /root/ah-bootstrap/ah-switch --switch-sha256 HASH_FROM_STEP_1 --link-caddy
```

`--dry` is the default and changes nothing; it prints every step and checks the
hash and every folder above what the script touches. `--apply` then:

- creates `/opt/authority-host`, `/opt/authority-host/releases`,
  `/etc/authority-host` and `/var/lib/authority-host` (0755, root:root) and
  leaves `/srv/authority/public` alone;
- installs `/etc/authority-host/stop.list` with one command, `/usr/bin/true`
  (the static host has no decision service yet; replace the line when one exists;
  a list that is already there is kept);
- installs the switch as `/usr/local/sbin/ah-switch` (0755, root:root), only when
  its SHA-256 is the one you gave;
- writes no `switch-policy.json`: without it the switch is in manual mode, which
  the first scratch deploys may use (see "Owner-only items").

`--link-caddy`, which the two commands above carry, also makes `/etc/caddy/Caddyfile` a link to
`/opt/authority-host/current/etc/caddy/Caddyfile`, keeping a regular Caddyfile
once as `/etc/caddy/Caddyfile.pre-authority-host`. Link the Caddyfile before the
first switch, in this step. The shipped release's `share/reload.list` restarts
caddy inside the switch (its Caddyfile has `admin off`, so there is nothing to
reload) and `share/health.cmd` then requires `/healthz` from it, so caddy has to
read the release's own Caddyfile when the switch restarts it. With the old
Caddyfile still in place the restart brings up the old configuration: the health
check fails, and the first switch has no previous release to go back to, so the
host is left in the failed state (or, if the old configuration happens to answer
`/healthz`, the switch qualifies it, which is no proof of the release). Until the
first switch the link dangles, because `current` does not exist yet, and caddy
cannot read its configuration: leave caddy stopped (do not start, restart or
enable it) until the first switch creates `current` and restarts it itself. If
it is already serving the old configuration, leave it alone: it keeps what it
loaded until that restart, and a reboot before the first switch would leave it
without a readable configuration. The script never starts, restarts, reloads or
enables a service. It is safe to run again: what is already right is left as it
is.

### 4. Pull and switch

Before the first deploy read the release's `share/reload.list` and
`share/health.cmd`: they say whether the switch reloads caddy and whether its
health check needs caddy to be serving the release's own Caddyfile. The shipped
ones need the Caddyfile link of step 3 to be in place before this step; if your
release's lists differ, make the order satisfy them. Read its `share/ports.allow`
too: it must name every port the release's services listen on (the shipped
front end: 80), because the switch's check after the reload refuses a listener
it does not name.

Export the release (see "Exporting a release" under "The export folder on the
AI host"). Then, on the authority host, in the owner's own session, in `tmux`,
pull and switch it, with the id typed by hand:

```
sudo ah-fetch ID
```

Until a release that carries the helper is live and installed (see "Pull:
`ah-fetch ID`"), do it by hand, as "Pulling by hand" says. When the pull cannot
connect, bring the release folder yourself and run `ah-fetch --local DIR ID`.
The helper fetches, stages, verifies, shows the digest and the change summary,
asks for the id to sign, signs, runs `ah-switch --dry --from STAGE ID`, asks for
the id again, and runs `ah-switch --from STAGE ID`. The `ah-switch` line, shown
here only so you can see what runs, is the helper's step, not the owner's: with
the helper the owner types `sudo ah-fetch ID`, the id at each of its two prompts
and the passphrase, and nothing else until the `ack`:

```
ah-switch --from /var/lib/ah-fetch/ID.XXXXXXXX ID
```

Only a pull by hand has the owner type the `ah-switch` lines himself (step 6 of
"Pulling by hand"). In both, the stage is a root-owned copy outside
`/opt/authority-host`, as the switch requires, so what the owner signed is what
the switch imports.

The helper never runs a file of the stage, and neither does the hand pull: a
program in a release would run as root before anyone had verified it. The no-AI
check is run by the switch itself: after it has
imported and verified the release (sums, and the signature in signed mode) into
the root-owned `releases/ID`, and before anything changes, it runs that copy's
no-AI check, phase `pre`, with `--require-policy`, and refuses the switch when
it finds anything (see [the switch's steps](README.md#steps)). `--require-policy`
turns an empty `units.allow` or `ports.allow`, and a missing firewall digest
(`share/nft.digest`), into a hit, so fill those first (see [Filling the
allowlists](README.md#filling-the-allowlists)); the package allowlist is empty
on purpose, never makes a check fail, and an unlisted package is only a note. The switch never prints the
check's `HIT` lines, in either phase: a refusal shows only `step 4/9 noaicheck:
FAILED: noaicheck-failed: exit status N (run it by hand to see its hits)`. The
hits are read by running the checker yourself (see "When a step fails").

The switch imports the release into `/opt/authority-host/releases/ID` as new,
read-only, root-owned files, runs its checks, no-AI check, validators and reloads
as [the README](README.md#steps) describes, and exits 0 only when the release is
healthy.

If a departing unit is `failed`, use the [reset and retry procedure](#6-roll-back).
When activating over an existing seat or notifier deployment, a missing service
inventory keeps decisions inhibited. Stop the decision services by hand, make
the original imported release available, run `ah-switch recover --services-stopped`
and retry the switch. [Inventory recovery](README.md#the-journal-and-recover)

### 5. Verify

On the host:

```
sudo /usr/local/sbin/ah-switch status
curl -fsS http://127.0.0.1/healthz      # the address and port your Caddyfile serves it on
```

`status` shows `current` as `releases/ID`, the highest counter, the trust mode
(`manual` or signed), no transaction to resume, decisions not inhibited and the
last outcome from `deploy.json` as `ok`. The release's `share/health.cmd`
checks the same things the switch checked; read it to see what "healthy" means.

Then acknowledge the outcome, from your own root session on the host (no
other account runs it, see "Who may switch"). Every switch owes its
outcome until you do, and while an outcome is owed the switch refuses a switch
to another release or a rollback (it prints the outcomes owed and does nothing
else). Running the same request again only reports the outcome and leaves it
owed; only your `ack` takes it back, so after every switch you acknowledge
before the next different switch or a rollback. `ack` names the transactions
it acknowledges: `status` prints the whole command, with the ids filled in
(`ah-switch ack --txn ID[,ID...] --asked WORDS`), and so do the switch's
result lines. Read the outcome in `status`, then copy the `--txn` value from
that output, never from a script or from an earlier session:

```
sudo /usr/local/sbin/ah-switch ack --txn TXN --asked "WHAT YOU ASKED OR SAW"
```

`ack` prints every outcome owed, records the time, your words and the
transactions in `deploy.json`, and removes `owed.json`. An `ack` whose `--txn`
is not exactly the transactions owed now is refused and changes nothing, so
words given before an outcome was seen never acknowledge it. Repeating an `ack`
for transactions already recorded keeps the first receipt (your first words and
time) and exits 0. Run `status` first and read what it says: the words are
yours, and nobody types them for you (see [the journal and
recover](README.md#the-journal-and-recover)).

Verification of the first deploy is not finished until the boot unit is
installed. Neither script installs it, and without it nothing requalifies
the host after a reboot: `ah-switch boot` runs from
`ah-switch-boot.service` at every boot, and the unit is the owner's to
install by hand. Install and enable it with the steps of [Boot
requalification](README.md#boot-requalification) in the README (the
unit's installation, the hash comparison, `systemctl enable`), then
confirm it with `systemctl status ah-switch-boot.service` and `ah-switch
status` after a reboot. `share/units.allow` of the release must name
`ah-switch-boot.service` before the unit is enabled: the no-AI check
finds every enabled unit its list does not name, so enabling it first
makes that check fail, at the next switch and at the boot itself. Add
the line to `share/units.allow` in the release source and pull a
release built with it first.

### 6. Roll back

To go back to the release `previous` points at (it is there after the second
switch; the first switch has nothing to go back to). First acknowledge the last
outcome, if `status` shows one owed, as at the end of step 5 (the `--txn` value
is the one `status` prints): a rollback while an outcome is owed is refused.

```
sudo /usr/local/sbin/ah-switch ack --txn TXN --asked "WHAT YOU ASKED OR SAW"
sudo /usr/local/sbin/ah-switch --dry --rollback-to previous
sudo /usr/local/sbin/ah-switch --rollback-to previous
```

It accepts that release's id too and refuses any other. A rollback does not need
a pull or a stage. A rollback skips the rule that a counter must be higher,
but the release it goes back to is checked and qualified again like any other.

The departure check keeps decisions inhibited until systemd confirms the old
services are inactive or absent. If it reports `failed`, run the command for
the named unit (`systemctl reset-failed ataniq-seat.service`,
`systemctl reset-failed ataniq-seat-notify.service` or
`systemctl reset-failed ataniq-witness.service`) and retry the same request.
This applies to forward switches as well.

## Deploying the seat app

The seat app, `ataniq-seat`, the phone's page, is deployed as a release that
is not static: this folder with `seat/` laid over it. What it installs and
why is in [the README](README.md#the-seat-app); this is the order. Nothing
of it is automatic either, and no value of the host is in a file of this
repository: the placeholders below are `seat.example` for the seat's name and
`203.0.113.20` for the gate's address.

1. **Build the seat's binary, static**, beside the other two (step 1), and
   keep its hash:

   ```
   CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat ./cmd/ataniq-seat
   ldd build/authority-host/ataniq-seat      # "not a dynamic executable"
   sha256sum build/authority-host/ataniq-seat
   ```

2. **Make the release.** Lay the seat's part over a copy of this folder,
   fill the allowlists as in step 2 (`ah-release baseline --src SRC ... --out
   FILLED`), and build without `--components static`, with the binary and
   the package snapshot the host records (`ah-switch status` shows it; the
   release then needs no package step):

   ```
   mkdir SRC
   cp -R deploy/authority-host/etc deploy/authority-host/share SRC/
   cp -R deploy/authority-host/seat/. SRC/
   ah-release build --out DIR --counter N --commit SHA --go-version V --built-on CLASS --package-snapshot S \
     --bin build/authority-host/ah-switch --bin build/authority-host/ah-noaicheck --bin build/authority-host/ataniq-seat \
     --src FILLED
   ah-release check --no-noaicheck DIR/ID
   ```

3. **Set the host up for the seat, once, by hand**, from your own root
   session, as [the README](README.md#setting-the-host-up-for-it-once-by-hand)
   says: the user `seat` and Caddy in its group, and the group `seat-notify`
   (`groupadd --system seat-notify`, which the seat's unit names as a
   supplementary group, so it must exist before the first switch even
   without the notifier). In `/etc/authority-host/seat`, write `origin`
   (`https://seat.example`), `site.caddy` (the site `http://seat.example`
   that imports `seat`), and one pin file per gate. Start `seat.env` (mode
   0600) from [seat.env.example](seat.env.example). For one named gate use

   ```ini
   SEAT_GATE_ARGS="--gate-entry first,203.0.113.20:GATEPORT,/etc/authority-host/seat/gate.pin"
   ```

   For each additional gate append a space and another
   `--gate-entry NAME,ADDR:PORT,PIN_FILE` inside the same quotes. Use a
   unique name, a literal IP address and an absolute pin file path for each
   gate. Leave `SEAT_NOTIFY_ARGS` empty or absent with any named entry.
   In `/etc/systemd/system/ataniq-seat.service.d/gate.conf`, add one
   `IPAddressAllow=` line per gate address (for example,
   `IPAddressAllow=203.0.113.20`). Configure the firewall to allow the
   user `seat` to reach only the gate port on each address. Make the seat's
   key with `gate-init` from a root-owned copy of the release you verified,
   carry its fingerprint to each gate's pin list, and create the unit's link,
   `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat.service /etc/systemd/system/ataniq-seat.service`.
   The proxy in front of the host must pass `Host`, `Origin` and
   `Sec-Fetch-Site` unchanged and name the client in `X-Forwarded-For`.
   Your firewall must admit TCP port 80 of the authority host from the
   front proxy's address only. The Caddyfile trusts every private address
   as a proxy (`trusted_proxies static private_ranges`), so any client that
   reaches port 80 directly from a private range sends its own
   `X-Forwarded-For` and chooses the address the seat counts its
   per-source limits by (5 pairing tries and 10 login challenges in 15
   minutes). The limits for all sources together still hold, but the
   per-source ones do not without that rule. Check it from a host other
   than the front proxy: `curl --max-time 5 http://AUTHORITY_HOST/healthz`
   must fail.
   The phone's pages hold a request to `/api/watch` open for up to 25
   seconds, so the front proxy's read timeout must be longer than 30 seconds
   and its buffering must be off for that path (for nginx, `proxy_read_timeout
   60s;` and `proxy_buffering off;` in the location of `/api/watch`; a CDN or
   cloud proxy in front has a limit of its own, which must also be above 30
   seconds). Otherwise every poll fails and the pages say "Not live". This
   host's Caddy needs nothing (see [the README](README.md#setting-the-host-up-for-it-once-by-hand),
   step 7).

4. **Pull and switch**, as in step 4. The switch runs the release's
   no-AI check (it reads `seat.env`, and `site.caddy`, which the
   Caddyfile imports), its validators (`caddy validate`, which
   reads `site.caddy`, `systemd-analyze verify` of the unit and `test -L` of
   the unit's link), moves
   `current`, and its reload list restarts systemd's view of the unit, the
   seat and Caddy while decisions are inhibited. Its health check needs both
   the front end and the seat on its socket.

5. **Verify**, as in step 5, and also:

   ```
   systemctl status ataniq-seat.service
   curl -fsS --unix-socket /run/seat/http.sock http://localhost/healthz
   ```

   Then acknowledge the outcome as in step 5.

6. **The host's stop list.** Once that switch ended `ok`, replace the line
   `/usr/bin/true` of `/etc/authority-host/stop.list` with
   `systemctl stop ataniq-seat.service`, so that the host's own list stops
   the seat whatever release is live.

To roll back, take step 6 of the first deploy (`ack`, then `--rollback-to
previous`): the seat release's own stop list stops the seat first. Going
back to the first, static, release leaves the seat stopped and its unit's
link dangling. Keep the host's seat stop command in place. The switch accepts
exit 5 when the seat is unloaded. [Rollback](README.md#rollback)

### Upgrading a seat that has `SEAT_GATE` (releases built from 0.0.14 on)

Before 0.0.14 the seat's unit took its gate from `$SEAT_GATE`; since then it
takes the whole gate argument list from `$SEAT_GATE_ARGS`. A host set up
earlier has only the old line in `/etc/authority-host/seat/seat.env`, and
systemd expands a variable nothing sets to nothing: the seat of the new release
starts without a gate, exits with a usage error, and the switch fails its health
check after it stopped the services. Add the new line **before** you switch,
from your own root session. Keep the old `SEAT_GATE` line (an older release
that you roll back to still reads it), and put the address and port of your old
`SEAT_GATE` where `ADDR:PORT` is and the pin file you already have where the
pin file is:

```ini
SEAT_GATE_ARGS="--gate ADDR:PORT --gate-pin-file /etc/authority-host/seat/gate.pin"
```

That is the single-gate form and keeps what the old line did: with it the seat
sends notices through the notifier when the host has one, so leave an existing
`SEAT_NOTIFY_ARGS` line as it is. To name the gate and serve more than one (the
seat's notices are then off, and `SEAT_NOTIFY_ARGS` must be empty or absent),
use one `--gate-entry` per gate instead:

```ini
SEAT_GATE_ARGS="--gate-entry first,ADDR:PORT,/etc/authority-host/seat/gate.pin"
```

Then run the switch dry (`ah-switch --dry ...`) before the real one. A switch
built from the change that added the unit environment check (README, step 1 of
"Steps") reads the file for you and, when a variable of the unit's `ExecStart=`
line is not set, ends at `step 1/9 verify: FAILED: unit-env-missing` with
nothing stopped (see "When a step fails"). The switch installed on the host
(`/usr/local/sbin/ah-switch`, step 3) is the one that runs: if it is older than
that change it does not look, so make the edit first whatever its version.

## Deploying the notifier

The notifier, `ataniq-seat-notify`, which sends the phone the notice that
cards wait, is part of the seat's release when the owner wants notices: this
folder with `seat/` and then `notify/` laid over it. What it installs and why
is in [the README](README.md#the-notifier); this is the order. It follows
"Deploying the seat app" (the seat is set up and deployed first), and nothing
of it is automatic. The placeholders are `203.0.113.53` for the resolver,
`198.51.100.0/24` for the push service's range and `owner@example.org` for
the contact. It needs the owner's words on one thing: outbound access to
Apple's push service for this unit, and nothing else.

Seat notices are off while the seat serves more than one gate. To enable
notices for a single gate, use the `--gate` form in step 3. Even one
`--gate-entry` makes the seat refuse `--notify-socket`.

1. **Build both binaries, static**, and keep their hashes:

   ```
   CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat ./cmd/ataniq-seat
   CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat-notify ./cmd/ataniq-seat-notify
   ldd build/authority-host/ataniq-seat-notify      # "not a dynamic executable"
   sha256sum build/authority-host/ataniq-seat build/authority-host/ataniq-seat-notify
   ```

2. **Make the release.** Lay both parts over a copy of this folder, in this
   order, fill the allowlists and build as in step 2 of the seat's, with the
   notifier's binary added:

   ```
   mkdir SRC
   cp -R deploy/authority-host/etc deploy/authority-host/share SRC/
   cp -R deploy/authority-host/seat/. SRC/
   cp -R deploy/authority-host/notify/. SRC/
   ah-release build --out DIR --counter N --commit SHA --go-version V --built-on CLASS --package-snapshot S \
     --bin build/authority-host/ah-switch --bin build/authority-host/ah-noaicheck \
     --bin build/authority-host/ataniq-seat --bin build/authority-host/ataniq-seat-notify \
     --src FILLED
   ah-release check --no-noaicheck DIR/ID
   ```

3. **Set the host up for the notifier, once, by hand**, from your own root
   session, as [the README](README.md#setting-the-host-up-for-it-once-by-hand-1)
   says, in this order: the group and the user `seat-notify` and the seat's
   user in the group (the group is made in the seat's step 3, which the
   seat's unit needs, so make it before that first switch); the folder
   `/var/lib/seat-notify` and the VAPID key, made with `vapid-init` from a
   root-owned copy of the release you verified (it prints the public key
   only); the folder `/etc/authority-host/seat-notify` with
   `seat-notify.env` (`NOTIFY_SUBJECT=mailto:owner@example.org`, the
   contact of your own); the drop-in
   `/etc/systemd/system/ataniq-seat-notify.service.d/egress.conf` with the
   resolver and the push range (`IPAddressAllow=203.0.113.53` and
   `IPAddressAllow=198.51.100.0/24` in place of the real values); the unit's
   link, `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat-notify.service /etc/systemd/system/ataniq-seat-notify.service`;
   add `systemctl stop ataniq-seat-notify.service` to the host
   `/etc/authority-host/stop.list`, retaining the seat stop. For single-gate
   notices, set both lines below in `/etc/authority-host/seat/seat.env`,
   replacing the named entry and using your gate's address, port and pin file.

   ```ini
   SEAT_GATE_ARGS="--gate 203.0.113.20:GATEPORT --gate-pin-file /etc/authority-host/seat/gate.pin"
   SEAT_NOTIFY_ARGS="--notify-socket /run/seat-notify/notify.sock"
   ```

   Configure the firewall to allow the user `seat-notify` outbound access
   only to the resolver and to TCP port 443 of the push range.

4. **Pull and switch**, as in step 4. The switch runs the release's
   no-AI check (it reads `seat.env` and `seat-notify.env`), its validators
   (`systemd-analyze verify` and `test -L` of both units), moves `current`,
   and its reload list restarts the notifier, then the seat and Caddy while
   decisions are inhibited. The health check is the seat's: the notifier
   decides nothing, and is not part of it, so a notifier that cannot start
   (the unit is `Type=simple`) does not fail the switch: it is restarted every
   5 seconds while the switch ends `ok`. Step 5 is how you see it.

5. **Verify**, as in step 5, and also:

   ```
   systemctl status ataniq-seat-notify.service
   ls -l /run/seat-notify
   sudo -u seat RELEASE/bin/ataniq-seat-notify send-test --socket /run/seat-notify/notify.sock 3
   ```

   The socket is `seat-notify:seat-notify`, mode 0660; the test prints `sent K`
   (0 until a phone has subscribed). `systemctl status` must say
   `active (running)`; `activating (auto-restart)`, no socket in
   `/run/seat-notify` or a `send-test` that says the notifier is not reachable
   means the notifier is exiting at its start and being restarted every 5
   seconds, whatever the switch said (see the table below, and
   [the README](README.md#a-notifier-that-cannot-start)). Then acknowledge the outcome as in
   step 5.

To roll back, take step 6 of the first deploy (`ack`, then `--rollback-to
previous`). A target without the notifier can resume decisions only after
the switch confirms its departure with systemd. See
[the README](README.md#rollback-1). If the notifier is down, nothing breaks but
the notices.

## Owner-only items

These are written by the owner, on the host, never by a script of this folder
and never in this repository:

- **The signers file and the switch policy.** Signed mode needs an allowed
  signers file (for example `/etc/authority-host/allowed_signers`) and
  `/etc/authority-host/switch-policy.json` with `min_mode`, `allowed_signers` and
  `principal`, both root-owned and not writable by group or others, with every
  folder above them. See [the switch policy](README.md#the-switch-policy). The
  release is then signed with the owner's key, which lives on the authority
  host in a root-only folder and stays off every AI host and the laptop (see
  "The signing key"): the helper runs `ssh-keygen -Y sign -n
  authority-host-release` for it, and the signers file names that key's
  public line, restricted to the namespace `authority-host-release`. Without
  the policy every switch is in manual mode and accepts an unsigned release.
- **The fetch key and the export folder.** The fetch key and
  `/etc/authority-host/fetch/known_hosts`, `/etc/authority-host/fetch.conf` on
  the authority host (no account: the fetch has none), and the account
  `ah-releases`, its sshd block and its key file on the AI host are the
  owner's, made by hand (see "The export folder on the AI host" and "The fetch
  key").
- **The no-AI waiver file.** `/etc/authority-host/noaicheck-waivers` is the
  owner's, written by hand as root after he read the file a line names, and never
  by a script, a release or an AI host. It lets him accept one incomplete result
  of the no-AI check (a file the check could not read or resolve), and nothing
  else: a line is `REASON PATH SHA256`, with single spaces, where `REASON` is the
  word of the hit that says why the check is not complete (`unreadable` for `HIT
  unreadable PATH`, and for `HIT incomplete NAME PATH` the NAME: `path`,
  `env-syntax`, `env-source` or `release-syntax`, not the word `incomplete`),
  `PATH` is the exact path of that file, and `SHA256` is the first field of
  `sha256sum` of the file as it is now. A line names one reason, so it covers no
  other reason for the same file, and it waives only the hit that the check's own
  read of that file gave: a hit at the same path from a walk, a folder's open or
  the release tree is never waived and marks the path, so no line waives anything
  at it. A hit names the path its file was
  reached by, not the path of its target: a startup file reached through a link
  is named by the path it was reached by, and a line for the link's target does
  not waive it. A line for that path waives it only when the file, every folder
  on its way, every link on its way and each link they lead to are owned by root
  and not writable by group or others (a link's own mode is not asked), and the
  path still leads to the file the check read, a read served from its parse
  cache included: whoever can write the file, one of its folders or a link on
  its way can change what the path leads to after the check. A link that a user
  controls anywhere on the way leaves the hit a finding. The same holds for a
  file that two names reach, whichever the check reads first (a user's startup
  link to a file a trusted path names), and for an environment file a unit names
  through a link or a file a release's Caddyfile imports through a link: each
  name is judged on its own. The hit of any other path stays a finding and the
  report says why (`NOTE waiver not applied, the file, the folders above it and
  any link on its way must be owned by root and not writable by group or others to
  be waived: PATH`), so a profile in a home that is not root's cannot be waived,
  and the owner fixes or removes it.
  The waiver file is
  `root:root`, mode 0644, with no link and with every folder above it root-owned
  and not writable by group or others, or the check ignores it and says `HIT
  incomplete waivers untrusted`. Write a line from the root session, from a copy
  that nobody else can change, so that what he read and what he hashes are the
  same bytes. The recipe **replaces** the line for the same reason and path and
  never appends a second one: two lines with one reason and path make the whole
  file malformed (`the reason and path are named twice`), nothing it names is
  waived, and the check says `HIT incomplete waivers malformed`. It filters out
  the old line for the reason and path (`grep -v -F`, which keeps every other
  line, other reasons for the same file included), adds the new one, and installs
  the result as the root-owned file at its mode:

  ```
  f=/etc/profile.d/x.sh
  w=/etc/authority-host/noaicheck-waivers
  d=$(mktemp -d /root/waive.XXXXXX)
  cp -p "$f" "$d/copy"
  less "$d/copy"
  sha=$(sha256sum "$d/copy" | cut -d' ' -f1)
  { test ! -e "$w" || grep -v -F -e "env-source $f " "$w"; } > "$d/new"
  printf 'env-source %s %s\n' "$f" "$sha" >> "$d/new"
  install -m 0644 -o root -g root "$d/new" "$w"
  rm -r "$d"
  ```

  Use the reason word of the hit. Read the new file before the next boot
  (`cat -v "$w"`): one line for each reason and path. A waived hit is printed as `NOTICE` and the
  check exits 3 (a notice is no finding). A file that changes after the owner read
  it, a missing file, and a waiver file that does not parse make the hit a
  finding again, so a line is replaced, with the recipe, when its file changes. Waiving
  `env-source` or `path` accepts whatever the unresolved source or PATH folder
  reaches when the file runs, which nothing pins: waive such a file only when
  root has read it and knows what it resolves to. The budget (entries, bytes,
  time, memory, nesting), a walk's depth, an import chain stopped at its depth
  bound (`caddy-import-depth`), a required file that is not there (`env-file`,
  `caddy-import`: no file was read, so no hash pins it), an `XDG_CONFIG_HOME` the
  check could not use (`env-xdg`: whether the folders below it were scanned
  depends on other files, not on the bytes of the one that sets it) and an input
  that is not a regular file can never be waived, and neither can the process list, the package database, the firewall
  listing, a unit link or a policy of the release: no file pins them. The rules
  are in [the README](README.md#waiving-an-incomplete-result).
- **The host's stop list.** `/etc/authority-host/stop.list` is the owner's own;
  the bootstrap installs the single line `/usr/bin/true` only when the file is
  missing, and never changes a list that exists. Put the real stop commands in it
  when a decision service exists: for the seat app,
  `systemctl stop ataniq-seat.service`, once a switch to its release ended `ok`
  (see "Deploying the seat app").
- **The seat app's files.** `/etc/authority-host/seat/` (`origin`, one pin file
  per gate, `seat.env`, `site.caddy`), the drop-in that allows each gate address, the
  user `seat`, the seat's key in `/var/lib/seat/identity` and the unit's link
  are the owner's, made by hand (see [the README](README.md#setting-the-host-up-for-it-once-by-hand)).
- **The notifier's files.** `/etc/authority-host/seat-notify/seat-notify.env`
  (the contact the push service may reach you by), the drop-in that allows the
  resolver and the push service's range, the user `seat-notify`, the VAPID key
  and the subscriptions in `/var/lib/seat-notify`, the unit's link, the
  `SEAT_NOTIFY_ARGS` line of `seat.env` and the firewall's rule for the
  user's outbound port 443 are the owner's, made by hand (see [the
  README](README.md#setting-the-host-up-for-it-once-by-hand-1)). No release
  holds the contact or a key.
- **The word for the switch's owner commands.** `ah-switch inhibit-clear --asked WORDS`
  and `ah-switch ack --txn ID[,ID...] --asked WORDS` act on the owner's word;
  nobody types it for the owner, and the owner copies the `--txn` value from
  `ah-switch status` after reading the outcome, never from a script. See [the decision inhibit](README.md#the-decision-inhibit) and
  [the journal and recover](README.md#the-journal-and-recover).
- **Who may switch.** Only the owner, in his own session. There is no deploying
  account and no `NOPASSWD` rule for the switch: `ah-fetch` runs under `sudo`,
  which asks the owner's password, and the switch runs as root for him. The
  switch does not check who calls it, and it has the owner's verbs:
  `inhibit-clear`, `ack`, `recover` with its options, `--rollback-to`, and a
  caller-chosen checker (`--noaicheck`, which the switch refuses when
  `SUDO_UID` or `SUDO_USER` is set, so the owner needs a real root login for
  it, not a root shell started with `sudo`) or alternate root (`--root`). So
  `inhibit-clear`, `ack` and `recover` run only from the owner's own root
  session, and no other account may have a rule for the switch: a blanket
  `NOPASSWD: ALL`, which some desktop distributions install for the first
  user, defeats the separation for that user. The switch runs what a release
  contains as root, so in manual mode whoever can put a folder where the
  switch imports from holds root on the host. Move to signed mode before the
  host is relied on.

## Removing the deploying account of an older host

A host set up under an older version of this page has a deploying account,
`OLD-DEPLOY-USER` (use its real name), with an incoming folder, an
`authorized_keys` line for the deploy key, and a `sudo` rule that lets it run
`ah-switch --from`. Nothing pushes to the host any more, so that path goes. Do
it once, from the owner's own root session, after the first pull has worked.

1. Look first, and note what is there: `getent passwd OLD-DEPLOY-USER`,
   `grep -rl ah-switch /etc/sudoers /etc/sudoers.d` and a look inside the
   account's home folder (its `authorized_keys`, its incoming folder).
2. Remove its file in `/etc/sudoers.d`, then run `visudo -c`.
3. Remove the account: `userdel OLD-DEPLOY-USER`, then its home folder, with its
   `authorized_keys` and incoming folder, after you have looked inside.
4. On the laptop, delete the deploy key and the agent that held it for deploy
   sessions: no key of a deploy or release role lives there any more.
5. Prove it: `getent passwd OLD-DEPLOY-USER` prints nothing, and `grep -rl
   ah-switch /etc/sudoers /etc/sudoers.d` prints nothing.

## When a step fails

Nothing in this sequence runs on its own, so a failed step leaves a known
state; read the message, fix the cause, run the step again.

| Step | What happened | What to do |
| --- | --- | --- |
| Build | The binary is not static, or `ldd` lists libraries | Build with `CGO_ENABLED=0`; do not deploy it |
| `ah-release check` | The release does not check | Nothing was exported. Rebuild the release; do not export one that does not check |
| Bootstrap | `refused: ... writable by its group or by others`, `is a symbolic link` or `not owned by root` | Nothing was changed. Fix that folder (it must be a real folder, root-owned, mode without group or other write) and run the dry run again |
| Bootstrap | `refused: sha256 of the switch binary is ... not ...` | Nothing was changed. The file on the host is not the one you built; copy it again and compare, do not paste the host's hash |
| Bootstrap | `Caddyfile.pre-authority-host exists and is never overwritten`, or the Caddyfile is a link to elsewhere | Nothing was changed. Move the old backup (or link) away by hand, then run again |
| Pull, usage | `usage: ah-fetch [--counter-jump N] ID` and the other usage lines, for an unknown option, a missing or a second id, or an option without its value (exit 2); or `ah-fetch: ah-fetch activation is not built (TODO, note Q9a: it belongs to the N6 build)` | Nothing was done. Run it as the usage says. `activation` is refused because the managed activation record has no path, format or replay guard yet |
| Pull, refused at once | `ah-fetch: run as root (sudo ah-fetch ID)`, `ah-fetch: it needs a terminal: run it in your own session, inside tmux`, `ah-fetch: missing tool: NAME`, `ah-fetch: bad release id (it must be like 0017-ab12cd3, the switch's own grammar ^[0-9]{4,18}-[0-9a-f]{7,40}$): ...`, `ah-fetch: --counter-jump takes the exact counter, a number`, `ah-fetch: --local DIR: DIR must be an absolute path`, or `ah-fetch: --local DIR must be a real folder, not a link: PATH` | Nothing was fetched (exit 2). Fix the cause and run it again. The id must be the switch's own, a counter of 4 to 18 digits, a hyphen and 7 to 40 lowercase hex digits. `NAME` is a program that `ah-fetch --self-test` lists and the host lacks |
| Pull, config | `ah-fetch: no /etc/authority-host/fetch.conf: write AI_HOST=ADDRESS there (root-owned, not writable by others)`, `ah-fetch: fetch.conf must be a root-owned file that is not group- or other-writable: /etc/authority-host/fetch.conf`, `ah-fetch: fetch.conf line N: not KEY=VALUE`, `fetch.conf line N: unknown key`, `fetch.conf line N: AI_HOST must be an IPv4 address or an IPv6 address (a name is refused: the unit may reach the AI host's address only)`, `fetch.conf line N: AI_HOST is ::1, the address the unit's own check connects to over IPv6 to see its address rule hold: the AI host is another machine`, `fetch.conf line N: AI_PORT must be a port number (1 to 65535)`, `fetch.conf line N: SIGN_KEY must be an absolute path of letters, digits and . _ / -`, `fetch.conf line N: SIGN_KEY has an empty, . or .. part`, or `ah-fetch: fetch.conf has no AI_HOST` | Nothing was fetched. Write the file as "The fetch key", step 5, says: root-owned, not group- or other-writable, only the three keys, and `AI_HOST` an address (a name is refused: the unit's network rule is an address; `::1` is refused too, because the unit's IPv6 check connects there and the allow rule would let it through). `--local` and `--resume` need no `AI_HOST` |
| Pull, state | `ah-fetch: /var/lib/ah-fetch must be a root-owned folder of mode 0700`, `ah-fetch: cannot make /var/lib/ah-fetch`, `ah-fetch: cannot open /var/lib/ah-fetch`, `ah-fetch: cannot make a work folder in /var/lib/ah-fetch`, or `ah-fetch: another ah-fetch is running (it holds the lock on /var/lib/ah-fetch): wait until it has ended` | Nothing was fetched. Fix the folder's owner and mode, or wait for the other run. Only one `ah-fetch` runs at a time |
| Pull, host files | `ah-fetch: releases/ID exists: nothing to pull (ah-switch status says what is live)`, `ah-fetch: no fetch key at /etc/authority-host/fetch/fetch-key: it must be a regular file, root-owned, with no access for group or others`, `ah-fetch: no known_hosts file at /etc/authority-host/fetch/known_hosts: it must be a regular file, root-owned and not group- or other-writable, naming the AI host by its address`, `ah-fetch: missing tool: /usr/bin/chmod (the unit's first steps run it)` (also `/usr/bin/chown`, `id`, `sh`, `grep`, `cat`, `systemctl` and `sftp`: the unit's privileged steps and its check run them), `ah-fetch: no signing key at PATH (SIGN_KEY of fetch.conf): it must be a regular file, not a link, root-owned, with no access for group or others`, `ah-fetch: no allowed_signers file at /etc/authority-host/allowed_signers`, or `ah-fetch: no installed switch at /usr/local/sbin/ah-switch` | Nothing was fetched. Make or repair the file as "The fetch key" and "The signing key" say. A release that exists already is never pulled again: `ah-switch status` says what is live |
| Pull, systemd | `ah-fetch: systemd N is older than 256, the oldest the fetch unit's properties need (PrivateTmp=disconnected 256, systemd-run --expand-environment 254, PrivateIPC 248, ProtectProc, ProcSubset and LoadCredential 247): update systemd; nothing was started`, or `ah-fetch: cannot tell the version of systemd (systemctl --version): the fetch unit needs systemd 256 or newer; nothing was started` | Nothing was started. Update systemd, or bring the folder yourself and run `ah-fetch --local DIR ID`, which has no unit. An older systemd would refuse a property it does not know |
| Pull | `ah-fetch: a stage is kept for ID: ah-fetch --resume ID goes on with it, ah-fetch --drop ID removes it` | Nothing was fetched. Go on with `--resume ID`, or remove it with `--drop ID` |
| Resume, drop | `ah-fetch: no kept stage for ID`, `ah-fetch: no kept stage for ID: /var/lib/ah-fetch does not exist`, `more than one kept stage for ID: remove all but one by hand`, or `the kept stage for ID is missing` | Nothing was done. A stage is kept only on purpose, with its marker `ID.XXXXXXXX.kept` in `/var/lib/ah-fetch`; with none, pull the release again, and with more than one remove the extra ones and their markers by hand |
| Resume | `ah-fetch: the kept stage changed since it was kept: SHA256SUMS is not the one in its marker` | The stage was removed with its marker, and nothing was signed or switched. Something changed a root-owned stage after the helper kept it. Pull the release again, and look at who can write in `/var/lib/ah-fetch` |
| Pull | `ssh: connect to host ... timed out` or `Connection refused`, shown under `output of the fetch (control bytes made visible, every line starts with '\| '):`, then `ah-fetch: the fetch failed (systemd-run exit N): nothing was staged` | Nothing was fetched. The AI host is down, its firewall does not admit `AUTH-ADDR`, the address in `fetch.conf` is not the one the unit may reach (`AI_HOST` is also its `IPAddressAllow=`), or the authority host drops the replies to its own connection (see "The export folder on the AI host"). If it will last, bring the folder yourself and run `ah-fetch --local DIR ID` |
| Pull | `Host key verification failed.`, then `the fetch failed (systemd-run exit N)` | Nothing was fetched. The known-hosts file lacks the AI host's key (by its address), or the key changed. Read the fingerprint on the AI host in a root session there, compare, and only then add it again (see "The fetch key", step 4). Never accept a key unchecked |
| Pull | `Permission denied (publickey)`, then `the fetch failed (systemd-run exit N)` | Nothing was fetched. The key line is missing from `/etc/ssh/ah-releases.keys`, or `from=` does not match `AUTH-ADDR`. Read the AI host's sshd log in a root session there: it also says when the account is refused as locked, or by `AllowUsers` or `AllowGroups` |
| Pull | `ah-fetch: the unit's own check of its sandbox failed (the line that starts '\| ah-fetch probe:' above says which): the unit is not what it should be on this host, so nothing was fetched; do not run the fetch until it is`, after a line `ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)`, `the unit can gain privileges (NoNewPrivs is not 1)`, `the unit has a capability bounding set (CapBnd is not zero)`, `the unit has an effective capability (CapEff is not zero)`, `the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)`, `the unit sees /proc/sys (ProcSubset=pid is not in force)`, `the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)`, `the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)`, `the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)`, `a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)`, `an IPv6 connect to ::1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force for IPv6, this host has no ::1 on its loopback, or this ssh words its connect line differently)`, `the unit is not in system.slice (its parent slices are not the ones this helper checked)`, `the IPAddressDeny of the unit is not any (0.0.0.0/0 ::/0): the address rule is not what was asked for (systemctl show says the lines below)`, `the IPAddressAllow of the unit is not exactly the address of the AI host, ADDRESS (systemctl show says the lines below: an IPv6 address has to be written in fetch.conf as systemctl shows it)`, `system.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)` or `-.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)` | Nothing was fetched: the transfer program never started, and the marker `probe.ok` is not there. The kernel or systemd of this host does not enforce one of the unit's settings (a kernel without seccomp, without eBPF cgroup support or without `hidepid` and `subset=`, a cgroup without the memory or pids controller for the unit), or the name service cannot look up the dynamic user (is `nss-systemd` in `nsswitch.conf`, and is `/run/systemd/userdb/io.systemd.DynamicUser` there?), and the unit would have run without it. On a host that follows this guide the key scan of "The fetch key" (step 4) and the proof of step 6 are the first system-unit runs, each before any pull, so a message about the dynamic user, the read-only `/run` or `/var` or the cgroup path shows there first, as the line `ah-fetch probe:` in the file that step 4 reads with `cat -v` (`ahafter` says `probe: not passed`). The last message does not by itself prove that the address rule is off: it also comes when the client words its connect line differently, or when a firewall drops loopback port 9 and the rule is not what dropped it. The five lines of `systemctl show` that follow a network message are what systemd said, so read them: a unit in another slice, a deny that is not `any`, an allow that is not exactly the AI host's address (an IPv6 address must be written in `fetch.conf` as `systemctl show` prints it: lowercase and compressed), or an `IPAddressAllow` on `system.slice` or `-.slice` (the allow lists of a parent slice are added to the unit's, so the unit could reach more than the AI host while the probe's connect still failed: remove it, or pull with `--local`). Neither the probe nor the property check proves what the kernel enforces: a host firewall that drops loopback port 9 gives the same `Connection timed out` without the unit's rule, and the eBPF program's attachment is inferred, never read. The IPv6 line is also what a host with no `::1` on `lo` gives: enable `::1` on `lo`. Do not pull until it is fixed; use `ah-fetch --local DIR ID` in the meantime |
| Pull | `ah-fetch: the output of the fetch has a line that imitates the unit's own check of its sandbox, though that check passed (its marker is there): the AI host's output is made to mislead; treat the AI host as hostile and do not go on` | The unit's own check passed (its marker `probe.ok` is there, which only a privileged step of the unit writes after it), so a line that begins `ah-fetch probe:` in the output came from the AI host's server through the client; the helper looks for it whatever the client's exit status, a fetch that ended well included. Nothing was staged. Do not pull again until the AI host is explained |
| Pull | `ah-fetch: the unit of the fetch ended well but left no marker of its own check of its sandbox: do not go on; look at it` | Nothing was staged. The unit ended with success and the marker its check leaves is not there: the unit is not the one the helper started. Do not go on: look at `systemctl status` of the unit and the host, and treat it as a fault of the host until it is explained |
| Pull | `ah-fetch: the fetch failed (systemd-run exit N): the AI host's output says release ID is not in its export folder (its words, not a check of this helper: ask for it to be exported, or look at the output above)` (sftp: `No such file or directory`) | Nothing was staged. These are the AI host's words: the helper read them only because the unit's own check passed, and it does not check them. They may be true (ask the lead to export the release) or chosen by a host that is hostile: read the output shown above the message |
| Pull | `ah-fetch: fetch took longer than 600 s: the partial fetch was removed`, `the fetch did not end within 630 s: its unit was stopped and the partial fetch was removed`, `too many entries: N (at most 20000)`, `too large: a file is over 512 MiB`, `too large: the release is over 2 GiB`, or `the fetch wrote more than 1 MiB of output: treat the AI host as hostile` | The partial fetch was removed and the tmpfs unmounted. Nothing reached the stage. Look at the network, or at what the AI host serves; the last one is a hostile sign |
| Pull | `ah-fetch: the fetch failed (systemd-run exit 124, 137 or 143, after S s, less than 600 s: not a timeout; the AI host can choose that exit code, so treat it as a failed fetch of a host that may be hostile): nothing was staged` | Nothing was staged. A fetch took longer than its time only by the measured time (`fetch took longer than 600 s`), never by an exit code: the client's exit code is the AI host's to choose, and a hijacked client can end with 124, 137 or 143 at once. Look at the output shown above it, and treat the AI host as suspect until it is explained |
| Pull | `ah-fetch: the fetch is too large: the fetch folder holds K KiB of the T KiB it may have (this helper's own measure of it): the partial fetch was removed`, `the fetch has too many entries: the fetch folder holds N (this helper's own count; it has room for 20100 inodes and a release may have 20000): the partial fetch was removed`, or `the fetch failed (systemd-run exit N): the AI host's output says 'No space left', but the fetch folder holds K KiB of T and E entries, so it is not full (its words, not a finding of this helper)` | The first two are the helper's own measure of the fetch folder (its blocks against the size of its tmpfs, 95 percent or more, and its entries against 20000): the release is larger than the folder allows, or the AI host serves more than it should; the partial fetch was removed. The third is the AI host's claim that the folder is full, which the measure does not bear out: treat the AI host as suspect and look at the output shown above it |
| Pull | `ah-fetch: cannot write the batch of the fetch in the work folder`, `ah-fetch: cannot give the fetch folder back to root: do not go on`, or `ah-fetch: cannot close the fetch folder (chmod 0700): do not go on` | Nothing was copied. The batch of the fetch is a file of the helper's own work folder (the unit reads it as a credential, so that its input is `/dev/null`), and the folder is root's again (`chown root:root`, `chmod 0700`) before anything reads it: a full or read-only `/var/lib/ah-fetch`, or a folder that cannot be given back. Do not go on until it can: look at the disk and the folder, then run it again |
| Pull | `ah-fetch: could not look at who owns what the fetch left in the fetch folder: do not go on`, or `ah-fetch: an entry of the fetch folder is not the fetch's (PATH): another account wrote there; treat the accounts of this host as hostile and do not go on` | Nothing was copied. The fetch folder was the unit's dynamic user's alone while the unit ran (`chown`, `0700`, never `0777`), so an entry of another uid was put there by another account: a local account that tried to swap in a release that the owner would then sign. Treat the accounts of this host as hostile, look at who is logged in and what runs, and do not pull again until it is explained. The first message is a `find` that could not look: nothing says the folder is clean |
| Pull | `ah-fetch: the fetch did not make exactly releases/ID` | Nothing was copied. The export folder served something other than the one folder asked for, or the fetch folder holds more than it. Tell the lead, and treat the AI host as hostile until it is explained |
| Pull | `ah-fetch: a unit of the fetch is still active: do not go on; look at it (systemctl status UNIT.service) and treat the AI host as hostile`, or `the unit UNIT of the fetch is still there: /run/ah-fetch-in is left mounted; look at it (systemctl status UNIT.service), stop it (systemctl kill UNIT.service), then umount /run/ah-fetch-in`, or `could not unmount /run/ah-fetch-in: check that no ah-fetch runs, then umount it` | Nothing was copied. The unit would not go, which it should never do: stopping it ends everything in it. Do not go on: look at it as the message says, and treat the AI host as hostile. The tmpfs stays mounted until the unit is gone, and a later run refuses while it is |
| Pull | `files owned by uid N outside the fetch folder: COUNT[ (K of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid N finds them)]; the list (names of letters, digits and ._@+-/ only) is in /var/lib/ah-fetch/owned.list; the first ones:` (when the look was incomplete too, the words `; the look was incomplete too (WHY), so there can be more` come before `; the list`) and the paths, then `ah-fetch: a file of the fetch's dynamic user exists outside the fetch folder: a fetch client wrote where it should not; do not go on, look at the files, remove them as root, and treat the AI host as hostile (but the uid is one that systemd hands out again, so a file of a stopped DynamicUser service from before keeps it and can be a false alarm: judge each file)` (on the way out, after a signal or a refusal for the log: `ah-fetch: a file of the fetch's dynamic user exists outside the fetch folder: a fetch client wrote where it should not; look at the files above, remove them as root, and treat the AI host as hostile (but the uid is one that systemd hands out again, so a file of a stopped DynamicUser service from before keeps it and can be a false alarm: judge each file)`) | Nothing was copied. The sandbox did not stop a write, or the file is a stale one: a dynamic uid is handed out again, so a file of a stopped `DynamicUser=` service from before keeps it. Judge each file: read the list, remove the files as root, and do not pull again until the AI host is explained. The scan also runs when the fetch failed or was interrupted, so a stray file is named then too. `at least COUNT` means the list was cut at 100000 lines. The bracketed part counts the files whose name has a byte outside `A-Za-z0-9._/@+-`: they are never printed or listed (the list's first line, `not listed:`, repeats the count), so find them with the `find` the message gives |
| Pull | `ah-fetch: could not look for files of the fetch's dynamic user outside the fetch folder (WHY): do not go on` (on the way out: `...(WHY): look for them by hand (find / -xdev -uid UID)`), with WHY one of `the unit's dynamic uid is not known`, `cannot read /proc/self/mounts`, `cannot write in the work folder`, `a writable mount point has a name that cannot be listed safely: PATH`, `no writable local filesystem in /proc/self/mounts` or `the scan did not end within 300 s (LABEL)`, `LABEL was not looked at: the 300 s of the scan were used up`, `LABEL: its result could not be written in the work folder`, `LABEL: find ended with status N` (and `LABEL: find ended with status 141`, a `find` ended by a closed pipe before the list's cap was reached), `LABEL: no status of find was recorded`, `LABEL: find wrote on its standard error (TEXT)`, `the writable FSTYPE mount PATH cannot be looked at (root has no access to its mount point)` or `cannot sort the mount points` (`LABEL` is `the scan of the local filesystems`, or `the FSTYPE mount PATH` for a writable FUSE mount, which has a `find` of its own) | Nothing was copied. The scan could not be made, so nothing says the fetch left no file: do as the message says (look by hand with the uid, as root) before you run it again. A mount point whose name holds a blank or a mark must be renamed or unmounted first. A look is clean only when every `find` recorded a status of 0 and wrote nothing on its standard error, so a traversal that failed, a status that was not recorded or any message of `find` is an incomplete look and stops the run; a FUSE mount root cannot read is named and stops it too (the file that was found, if any, is kept and named in the first message) |
| Pull | `ah-fetch: the unit of the fetch ended well but wrote no uid: do not go on; look at it and treat the AI host as hostile`, `the unit of the fetch wrote no usable uid (id -u of its dynamic user failed, or gave one outside 61184-65519, systemd's range for dynamic users: does the name service know dynamic users?): do not go on; look for files of the fetch's dynamic user by hand`, or on the way out `the unit left no usable uid (none, or one outside 61184-65519): look for files of the fetch's dynamic user by hand` | Nothing was copied. The unit's first step did not leave the dynamic uid, so the scan for stray files could not run. Look at `systemctl status` of the host's dynamic-user support and at the files by hand before you run it again |
| Pull | `ah-fetch: cannot make /run/ah-fetch-in`, `ah-fetch: /run/ah-fetch-in is already mounted: check that no ah-fetch runs, umount /run/ah-fetch-in, run again`, `ah-fetch: cannot mount /run/ah-fetch-in`, `ah-fetch: cannot make a fetch folder in /run/ah-fetch-in`, `ah-fetch: the fetch folder has an unsafe name`, or `ah-fetch: the work folder has an unsafe name` | Nothing was fetched. An earlier run (or a hand pull) did not end cleanly, or a folder is missing: check that no `ah-fetch` runs, `umount /run/ah-fetch-in`, and run again |
| Pull | `ah-fetch: cannot make a stage in /var/lib/ah-fetch`, `ah-fetch: cannot copy the release into the stage`, `ah-fetch: cannot give the stage to root`, or `ah-fetch: cannot make the stage read-only for others` | The stage was removed and nothing was signed. The disk is full or the folder is not root's to write: look at `/var/lib/ah-fetch`, then run it again |
| Pull | `ah-fetch: link or special file in the release: PATH`, `hard-linked file in the release: PATH`, `a name with a character outside A-Za-z0-9._@+- in the release: PATH`, `a name of more than 128 bytes in the release: PATH`, `a path of more than 512 bytes in the release: PATH`, `a folder more than 16 deep in the release: PATH`, `no MANIFEST in the release` (or `no SHA256SUMS in the release`), `MANIFEST is over 4 MiB` (or `SHA256SUMS is over 4 MiB`), `SHA256SUMS lists no file`, `file not listed: PATH`, `listed file missing: PATH`, `bad line N in SHA256SUMS`, `bad line N in SHA256SUMS: a path with a . or .. part, or a leading, doubled or trailing slash`, `a path is listed twice in SHA256SUMS`, or `sha256sum -c failed: the export is wrong or tampered with; do not sign` (after the `PATH: FAILED` lines it prints) | The stage was removed and nothing was signed. The export is wrong or tampered with. Tell the lead. Do not sign |
| Pull | `ah-fetch: the AI host sent a SHA256SUMS.sig: a signature never comes from the AI host` | As above |
| Pull | `ah-fetch: MANIFEST does not say id: ID`, `MANIFEST counter C is not the counter of ID`, `MANIFEST commit does not start with SHORT`, `MANIFEST: counter is not a number`, `MANIFEST: commit is not lowercase hex`, `MANIFEST: KEY is missing or given twice`, `MANIFEST: KEY is empty`, `MANIFEST: KEY is not 1 to 128 bytes of letters, digits and ._:+-` (for `go_version`, `built_on` or `package_snapshot`), or `counter N is not above the highest, H: a higher counter needs a new build` | As above. A higher counter needs a new build |
| Pull | `ah-fetch: control byte in MANIFEST: someone tried to change what the screen shows; treat the AI host as hostile` (or `in SHA256SUMS`) | As above. Treat the AI host as hostile |
| Pull | `ah-fetch: counter jumps from H to N: a counter is used for good, and a release's counter is normally one above the last; if the jump is meant, run again with --counter-jump N` | As above. If the jump is meant, run again with `--counter-jump N`. A release's counter is normally one above the last |
| Pull | `ah-fetch: highest-counter is missing but a current release exists: ah-switch status says what to do (it is not 0)`, or `highest-counter is not a regular file: ah-switch status says what to do` or `highest-counter does not hold a counter: ah-switch status says what to do` | As above. The switch's own state is wrong: run `ah-switch status` and read what it says before any pull |
| Pull, show | `changed, holds control bytes: not shown` for a text file | Stop. Do not sign. A text file of a release never needs such bytes |
| Pull, show | `MANIFEST KEY: OLD -> NEW` for any key but `id`, `counter` and `commit` (`(absent)` for a key added or removed), `changed MANIFEST: same keys and values, different bytes`, `mode changed PATH: OLD -> NEW`, `added folder PATH`, `removed folder PATH`, or `changed MANIFEST: the live MANIFEST cannot be read, so it is not compared` | Each is one unexpected change. A changed `package_snapshot`, `go_version` or `built_on` says the release was built another way; a `share/` file whose mode changed may now be executed, or no longer, and an added file marked `(executable)` can run. Ask the lead for the reason of each before signing |
| Pull, show | `N unexpected changes: read each one, or compare a second builder's digests (both: SHA256SUMS and tree), before signing` | Read each diff, or wait for the digests of a second builder: both must match, `SHA256SUMS sha256:` and `tree sha256:` (the tree digest is the one that covers an executable bit and an added folder; the command is the one printed under it). Sign only when every one is explained |
| Pull, show | `ah-fetch: the comparison with the live release is incomplete (WHY): nothing was signed; look at the state folder and the disk (full or read-only?) and run again`, with WHY one of `a file of a release could not be looked at`, `a file of the release could not be read for the check of its bytes`, `a file of the stage could not be looked at`, `a write of the list of expected changes failed`, `a write of the list of unexpected changes failed`, `MANIFEST could not be listed`, `the added folders could not be compared`, `the changed paths could not be cut`, `the changed paths could not be sorted`, `the difference of PATH could not be made`, `the executable bits could not be merged`, `the executable bits could not be put together`, `the executable bits of the live release could not be listed`, `the executable bits of the stage could not be listed`, `the folders of the live release could not be listed`, `the folders of the live release could not be sorted`, `the folders of the stage could not be listed`, `the folders of the stage could not be sorted`, `the list of expected changes could not be written`, `the list of unexpected changes could not be written`, `the live MANIFEST could not be listed`, `the paths could not be merged`, `the paths could not be put together`, `the paths of the live release could not be cut`, `the paths of the live release could not be sorted`, `the paths of the stage could not be cut`, `the paths of the stage could not be sorted`, `the removed folders could not be compared`, `the sums could not be compared`, `the sums of the live release could not be sorted`, `the sums of the live release could not be written`, `the sums of the stage could not be sorted`, `the two MANIFESTs could not be merged` or `the two MANIFESTs could not be put together` (each names what could not be listed, sorted, merged, cut or written; the log's result is `compare-failed`) | Nothing was signed and no digest or prompt was shown: a comparison that could not be made is never shown as a summary with a change missing. The state folder is full or read-only, or a tool failed: look at `/var/lib/ah-fetch` and the disk, then run it again |
| Pull | `ah-fetch: cannot list the stage for its tree digest: nothing was signed`, `cannot sort the list of the stage for its tree digest: nothing was signed`, `cannot take the tree digest of the stage: nothing was signed`, or `the tree digest of the stage is not a digest: nothing was signed` | The stage was removed and nothing was signed. The tree digest is made in steps that are each checked, so a list that cannot be made or written is no digest of a partial list: look at `/var/lib/ah-fetch` and the disk, then run it again |
| Pull, show | The digest differs from the lead's message, or you type anything but the id at a prompt (`ah-fetch: not signed: the stage was removed`) | Stop: type nothing more. Nothing was signed and the stage is removed. The id you type is never printed, logged or passed on; the terminal itself echoes it |
| Pull, show | The diff shows changes the lead did not announce, or `changed bin/... (a program: not shown)` when the lead said `bin/` was unchanged | Stop. Ask for the reason before signing |
| Pull, sign | `Enter passphrase:`, then `incorrect passphrase supplied to decrypt private key`, then `ah-fetch: nothing was signed; the stage is kept: run ah-fetch --resume ID and type the passphrase again` | Nothing was signed; the stage is kept. Run `ah-fetch --resume ID` and type it again. A forgotten passphrase is a rotation (see "The signing key") |
| Pull, sign | `ah-fetch: SHA256SUMS.sig is not a regular file`, or `ah-fetch: cannot write the marker of the kept stage` | Nothing was signed or switched. A kept stage's signature is a file the helper wrote: if it is not one, something changed the stage; drop it (`--drop ID`) and pull again. A marker that cannot be written is a full disk or a folder that is not root's |
| Pull, sign | `ah-fetch: signature does not verify against allowed_signers for release-signer: the .sig was removed; fix the signers file as root, then run ah-fetch --resume ID` (or `the signature of the kept stage does not verify: the .sig was removed; run ah-fetch --resume ID to sign again`) | The signers file lacks the key's line, it has no `namespaces=` match, or the principal differs. Fix the file as root, then run `--resume ID` |
| Pull, dry run | `refused: an outcome is owed` in the dry run's output, then `ah-fetch: the dry run failed (ah-switch exit N); nothing changed and the signed stage is kept: fix the host file it names, then ah-fetch --resume ID, or ah-fetch --drop ID if the fault is in the release` | Nothing was done, and the signed stage is kept. Run `ah-switch status`, type the `ack` it prints, then `ah-fetch --resume ID` |
| Pull, dry run | `step 1/9 verify: FAILED: unit-env-missing ...` or another dry failure, then the same `the dry run failed` | Nothing changed, and the signed stage is kept. Fix the host file it names, then `--resume ID`. If the fault is in the release, remove the stage (`ah-fetch --drop ID`) and ask for a new build |
| Pull | `ah-fetch: not switched: the signed stage is kept for ah-fetch --resume ID (or ah-fetch --drop ID)` | The id typed at the second prompt was not the release id. Nothing was imported. Run `--resume ID` |
| Pull | `ah-fetch: notice: stage left by an earlier run: /var/lib/ah-fetch/ID.XXXXXXXX: it is never used again; look at it and remove it by hand` | A stage without a `.kept` marker is never used again. Look at it and remove it by hand |
| Pull | `ah-fetch: notice: kept stage /var/lib/ah-fetch/ID.XXXXXXXX: ah-fetch --resume ID goes on with it, ah-fetch --drop ID removes it` | A notice only. A stage kept on purpose (a wrong passphrase, a dry run that failed, a second id that did not match) waits for `--resume ID`, which runs every check again, or `--drop ID` |
| Pull | `ah-fetch: interrupted` (exit status 129, 130 or 143) | A hangup, interrupt or terminate ended the helper before the switch began. The unit of the fetch was stopped, the stray-file scan ran if a fetch had started, the fetch tmpfs was unmounted and the stage removed; the log line says `interrupted`. Run it again. Once the switch has begun the helper ignores these signals until it ends |
| Pull (the helper's own tests) | `ah-fetch: --root must be an absolute path of letters, digits and . _ / -`, `--root has an empty, . or .. part`, `--root is a test mode and is refused as root`, `--fetch-timeout is a test option and needs --root`, `--fetch-timeout takes a number of seconds`, `--scan-timeout is a test option and needs --root`, or `--scan-timeout takes a number of seconds` | The test options exist for the helper's own tests, which run it as an ordinary user on a made-up tree. The owner never gives them: run it as root with `sudo ah-fetch ID` |
| Pull | `ah-fetch: the switch failed (ah-switch exit N): see DEPLOY.md, "When a step fails"; the stage was removed` | The switch's own rows below say what happened. Run `ah-switch status` first. Never pull the same id again: if the import was done, `releases/ID exists` |
| Pull | The terminal is gone in the middle of the switch (`tmux attach` shows the run, or nothing) | The hangup did not stop the switch. Run `ah-switch status` first. Never pull the same id again: if the import was done, `releases/ID exists`. Then follow the switch rows below |
| Pull | At the start of a run, `ah-fetch: notice: current/share/ah-fetch differs from the installed ah-fetch: read the difference and install it by hand` | A notice only; the run goes on. Install the new copy by hand as in "Pull: `ah-fetch ID`" |
| Reboot | `ah-switch boot` fails and decisions stay inhibited | The live release is unsigned under a signed policy, or its signer's line was removed (see "The signing key"), or the no-AI check found a finding (exit status 1: an AI tool, or an incomplete result nobody waived). Pull a newly signed release, or put the line back; for a finding, run the check by hand as the next rows say |
| Reboot | After a reboot, `ah-switch boot` ends `result: ok ... its no-AI check reported only notices` and `status` shows `outcome owed (boot requalification of ...)` | Decisions run: only an AI finding stops them at boot. Run `ah-noaicheck --phase post --require-policy --nft-listing FILE` by hand as root to see the notices (nothing is recorded; `owed.json`, `status` and boot's output are the notice, the switch has no seat notice path), then `ah-switch ack --txn RUN --asked WORDS`; switches and rollbacks are refused until then. If the boot was killed before it lifted its inhibit, `status` says `decisions stay inhibited until the next boot qualifies current`: acknowledge or not, the next boot takes the inhibit over and lifts it when `current` qualifies. A host that boots again with the same notices for the same release, before you acknowledged the earlier outcome, owes **one** outcome: the later boot replaces the earlier one, so `owed.json` does not fill (16 outcomes) and a later healthy boot does not fail on it; a finding, a failed requalification and the outcome of a switch or rollback each owe their own |
| Reboot | After a reboot, `ah-switch boot` ends `failed at boot` and the check printed `HIT incomplete env-source FILE` (or `env-syntax`, `unreadable`, ...) | The check could not see a place and no waiver covers it, so decisions stay inhibited. Read FILE as root. If it is the owner's and safe, add its waiver line (`REASON FILE SHA256`, the reason word of the hit, for a file that root owns: see "The no-AI waiver file" under "Owner-only items" and [the README](README.md#waiving-an-incomplete-result)), acknowledge the outcome as `status` says, and let the next boot qualify `current` again; a file that changes later needs its line **replaced** (the recipe of that item removes the old line for the same reason and path before it adds the new one: a second line for the same reason and path makes the whole waiver file malformed). `HIT incomplete budget`, `depth`, `caddy-import-depth`, `env-file`, `env-xdg` and `caddy-import` can never be waived (a file that is not there is made, not waived) |
| Reboot, or the check run by hand | `NOTE waiver not applied, the file, the folders above it and any link on its way must be owned by root and not writable by group or others to be waived: PATH` beside a `HIT` of that PATH | The waiver line names PATH, but the file, a folder above it or a link on its way is not root's or can be written by group or others, or the path no longer leads to the file the check read. A hit names the path its file was reached by: a startup file reached through a link is waived only by the link's own path, and only when every link and folder on its way is root's, so a line for the link's target does not waive it and a link a user controls leaves the hit a finding. Fix the path (a profile in a home that is not root's cannot be waived: remove it or fix it) |
| Reboot, or the check run by hand | `HIT incomplete waivers malformed` (or `untrusted`, `unreadable`) after the owner added a waiver line | The whole file is ignored, so every waiver stops applying. A line appended for a reason and path that already had one makes the file malformed (`the reason and path are named twice`). Replace the line with the recipe of "The no-AI waiver file" under "Owner-only items" (it removes the old line for the same reason and path), then read the file with `cat -v` |
| Pull or switch | `HIT nft` when the switch's check after the reload is run by hand, or `postcheck` fails | The authority host's ruleset changed. Build a release from a new baseline (see "The export folder on the AI host") |
| Switch | `step 4/9 noaicheck: FAILED: noaicheck-failed: exit status N (run it by hand to see its hits)`: the no-AI check found something before activation (`HIT` lines that only the checker prints, step `noaicheck`, phase `pre`) | The switch prints no `HIT` line, here or in phase `post`, and `ah-release check` prints only codes: when the checker finds a hit it exits 1 for a finding (3 when no hit is one), so the builder prints both `noaicheck-exit` and `noaicheck-hit` (and `noaicheck-hit` alone only for a checker that prints a hit and exits 0); the `HIT` lines themselves exist only when you run the checker. The release is imported by now (`releases/ID`), so, from a real root login, run `/opt/authority-host/releases/ID/bin/ah-noaicheck --phase pre --root / --release /opt/authority-host/releases/ID --require-policy` (the switch's own arguments) and read its `HIT` lines (`HIT policy units.allow empty`, `ports.allow empty` or `nft.digest missing` means that list was not filled; `packages.allow` is empty on purpose and never a cause; `exit status 1` with a `HIT incomplete ...` or `HIT unreadable` line means the check could not see a place (a profile whose source it cannot resolve, an unreadable file) and the owner did not waive it: read the file, then waive it in `/etc/authority-host/noaicheck-waivers` (see "The no-AI waiver file" under "Owner-only items") or fix it; `HIT incomplete budget`, `depth`, `caddy-import-depth`, `env-file`, `env-xdg` and `caddy-import` can never be waived; `exit status 3` is not a failure: the check found no AI and only waived results or notes, and the switch passes it with the notices in its step line (`passed (phase pre) with notices`); the README's [no-AI check](README.md#the-no-ai-check) lists the kinds). If the result line says `result: failed at noaicheck; current unchanged (...)` and does not say the decision services are stopped, nothing was changed: fix the host or the release and deploy again (a release that must change is a new build with a higher counter, see the `release-exists` row). If it says they are stopped, the release's package step ran before the check: take the failed rows below |
| Pull (by hand), or the switch's own refusal | the same release again: `step 0/9 import: FAILED: release-exists: releases/ID exists; --from imports only a new release (switch to it without --from)` | An earlier pull imported that release and stopped later, and the import is kept; this run imported nothing and moved nothing (the helper itself stops earlier, with `releases/ID exists`). It does rewrite the record: `ah-switch status` now shows this refusal as the last switch (`failed step: import`, `error: release-exists`) in place of how the earlier attempt ended, so read that from the output of the earlier pull; the `decisions:` line and any owed outcome in `status` still describe the host. If the earlier attempt's outcome is still owed (not acknowledged), the same request prints `settled: this switch to ID has been settled already; it is not done again` instead, and the outcome stays owed until you acknowledge it. Never pull the same id a second time. If the earlier attempt was refused before anything began (`result: failed at ... current unchanged`, such as the no-AI check of phase `pre`, a validator or a static release refused at packages) and the cause was on the host and is fixed, switch to the imported release from your own root session, without `--from` (`ah-switch ID`). Otherwise (the cause is in the release, or the switch step ran and used its counter, as after a `rolled-back` result, or the host was changed and the decision services stopped, as after a `failed` or `failed-recovery` one: take those rows below first) build a new release with a higher counter and pull that |
| Switch | `phase post: ... (run it by hand to see its hits)`, `failed_step: postcheck` | The release was already activated and caddy restarted: this is not "nothing was changed", and the switch does not print the hits. The result depends on what there was to go back to. On the first switch there is no old release, so the result is `failed`: `current` is still the new release, the stop lists ran and decisions stay inhibited. On a later switch the old release is put back and qualified again (reload, health check and its own no-AI check of phase `post`): if that passes, the result is `rolled-back` (`health after going back: ok`, decisions not inhibited); if the fallback also fails, the result is `failed-recovery`, no release is known healthy, the decision services are stopped and decisions stay inhibited, and you acknowledge the owed outcome before any other switch (take the `failed-recovery` row below). Read which one `status` shows before you act. Do not pull the same id again: its counter is used and a new import of an existing id is refused. From your root session: `ah-switch status` (result, failed step, inhibit); verify the installed copy (`cd /opt/authority-host/releases/ID && sha256sum -c SHA256SUMS`); save the firewall with `nft list ruleset` into a file only root can read (`/root/nft-now.txt`), then, from a real root login, run `/opt/authority-host/releases/ID/bin/ah-noaicheck --phase post --root / --release /opt/authority-host/releases/ID --require-policy --nft-listing /root/nft-now.txt` to read the `HIT` lines (a `HIT port` means `ports.allow` lacks a listener the host now has). Fix the lists, acknowledge the owed outcome as in step 5 (a switch to another release is refused until you do), then build a release with a higher counter and pull it: a healthy switch removes the inhibit (see [the decision inhibit](README.md#the-decision-inhibit) and [the failure cases](README.md#failure-cases)) |
| Switch | `result: rolled-back at STEP; current -> OLD; health after going back: ok`: a reload, the health check or the check of phase `post` failed, and the old release was put back and qualified again | The old release is live and was qualified again (reload, health check and no-AI check of phase `post`), and decisions are no longer inhibited. `status` shows the last switch as `rolled-back`, `health after going back: ok` and `decisions: not inhibited`. Read why (`failed step`, `error`, `detail`), acknowledge the outcome as in step 5, fix the release and deploy a new one with a higher counter: the counter of the failed one is used |
| Switch | `result: failed-recovery at STEP; current -> ID; health after going back: failed; the decision services are stopped`: going back did not work either (or the old release could not be used, then the `health after going back` part may be missing) | Not rolled back: no release is known healthy. The host's stop list and the releases' ran, the decision services are stopped and decisions stay inhibited (across a reboot). `status` shows the last switch as `failed-recovery`, with `decision services: stopped`, `health after going back: failed` and `decisions: inhibited`. The console is needed: from your own root session read the `back:` and `stop:` lines of the output and `detail` in `status`, look at what `current` points at and at the services by hand, and repair the host. Then acknowledge the owed outcome first (`ack`, as in step 5): a switch to any other release, one with a higher counter included, is refused while it is owed. After that the host is qualified again by a healthy switch (a new release with a higher counter, which removes the inhibit), or by your word, `inhibit-clear --asked WORDS` after you looked at the host. See [the failure cases](README.md#failure-cases), [the decision inhibit](README.md#the-decision-inhibit) and [the journal and recover](README.md#the-journal-and-recover) |
| Switch | `result: failed at STEP; current -> ID; the decision services are stopped`, with no `health after going back` part: a first switch (no old release to go back to), or a failure after the package step changed the host | As `failed-recovery`: the decision services are stopped and decisions stay inhibited, and on a first switch `current` stays the new release. Repair the host, acknowledge the owed outcome first (`ack`, as in step 5: a switch to another release is refused while it is owed), then a healthy switch of a higher counter, or `inhibit-clear`; `status` shows `failed` and `decision services: stopped` |
| Switch | `refused: an outcome is owed` | Nothing was done. Read the outcomes it printed and `status`, then run the `ah-switch ack --txn ID[,ID...] --asked WORDS` that `status` prints (the `--txn` copied from it, exactly the ids owed) from your own root session, and run the request again |
| Switch (release with a unit that reads an environment file) | `step 1/9 verify: FAILED: unit-env-missing: unit UNIT: ExecStart refers to $NAME, which nothing sets: ...` | Nothing was changed, stopped, imported (with `--from`) or recorded as a used counter: the check read the new release's units and the files they name, on the host, before step 3. The message names the unit, the variable and the file. Add the line `NAME=...` to that file (or create the file; the seat's `seat.env` and the notifier's `seat-notify.env` are the owner's, see "Deploying the seat app" and "Deploying the notifier"), then run the same command again; a variable that is set but empty is refused too. For the seat's `SEAT_GATE_ARGS` on a host that still has `SEAT_GATE`, see "Upgrading a seat that has `SEAT_GATE`". The rules are in [the README](README.md#steps), step 1 |
| Switch (seat release) | `step 4/9 noaicheck: FAILED` and, run by hand, `HIT incomplete env-file /etc/authority-host/seat/seat.env` | Nothing was changed. The seat's environment file is missing: write it (see "Deploying the seat app", step 3) and switch to the imported release again from your root session, without `--from` |
| Switch (seat release) | `step 4/9 noaicheck: FAILED` and, run by hand, `HIT incomplete caddy-import /etc/authority-host/seat/site.caddy`, or `HIT env` or `HIT proxy ... outbound-target` naming that file | Nothing was changed. The owner's site file is missing (write it, see "Deploying the seat app", step 3), names a variable like a provider key, or proxies to something that is not this host: the file is to hold the site address and `import seat` only. Fix it and switch to the imported release again from your root session, without `--from` |
| Switch (seat release) | `step 5/9 validate: FAILED: validator-failed: validator 1 of 3, ...` (`caddy validate`) | Nothing was changed. Usually `/etc/authority-host/seat/site.caddy` is wrong (the no-AI check reads it first and says when it is missing); fix it and switch to the imported release again without `--from` |
| Switch (seat release) | `step 5/9 validate: FAILED: validator-failed: validator 3 of 3, ...` (`test -L /etc/systemd/system/ataniq-seat.service`) | Nothing was changed. The unit's link (step 3 of "Deploying the seat app") is missing or is not a link: make it with `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat.service /etc/systemd/system/ataniq-seat.service` and switch to the imported release again without `--from`. Without the check, the reload's `systemctl restart ataniq-seat.service` would fail with `Unit not found` after `current` moved |
| Switch (seat release) | the health check fails on the seat's socket (`curl ... --unix-socket /run/seat/http.sock ...`) | The release was activated: the result is `rolled-back` or `failed`, as in the rows above. Read `journalctl -u ataniq-seat.service`: a missing key (`--identity`), origin or pin file, or a gate address the drop-in does not allow, stops the seat at its start. Fix it, acknowledge, and deploy a release with a higher counter |
| Switch (release with the notifier) | `step 4/9 noaicheck: FAILED` and, run by hand, `HIT incomplete env-file /etc/authority-host/seat-notify/seat-notify.env` | Nothing was changed. The notifier's environment file is missing: write it (see "Deploying the notifier", step 3) and switch to the imported release again from your root session, without `--from` |
| Switch (release with the notifier) | `step 5/9 validate: FAILED: validator-failed: validator 5 of 5, ...` (`test -L /etc/systemd/system/ataniq-seat-notify.service`) | Nothing was changed. The notifier's unit link is missing or is not a link: make it with `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat-notify.service /etc/systemd/system/ataniq-seat-notify.service` and switch to the imported release again without `--from`. The seat's own link is validator 4 of 5 |
| After a switch (release with the notifier) | The switch ended `ok`, but `systemctl status ataniq-seat-notify.service` says `activating (auto-restart)`, there is no `/run/seat-notify/notify.sock`, or `send-test` says the notifier is not reachable | The switch did not see it and did not go back: with `Type=simple` the restart in the reload list succeeds once the process is forked, the health check is the seat's, and `Restart=on-failure` restarts the notifier every 5 seconds without end. Read `journalctl -u ataniq-seat-notify.service`: a missing or unsafe key (`--vapid-key`), a subscriptions file that is not as the command writes it (`--subscriptions`; also one that holds a host `--push-hosts` no longer allows), a user `--seat-user` the host does not know, or a subject that is not a `mailto:` or `https:` value stops it at its start. Fix the file and `systemctl restart ataniq-seat-notify.service`; no new release is needed unless the fix is in the release. Until then there are no notices and nothing else is affected |
| Switch | exit 3 | Another switch holds the lock; wait for it, then run again. Nothing was done |
| Switch | exit 2 | Bad arguments or a root other than `/` without `--allow-exec`; nothing was done |
| Any | You are not sure what the host holds | `sudo /usr/local/sbin/ah-switch status` changes nothing and says what is live, what is owed and what is to resume |

A release that was imported stays in `releases/` when a later step fails: switch
to it again without `--from` (`ah-switch ID`), or go back with `--rollback-to
previous`. Never copy a folder into `releases/` by hand: the switch refuses it
as `provenance-missing` and it is not a release.
