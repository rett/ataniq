# Deploying the authority host by pull

This is the manual sequence for the first deploys of the authority host and for
every later one. A release is not pushed to the host: the owner pulls it, in
his own session on the host. The AI host that builds a release only exports
one archive, `ID.tar`, from a read-only folder. On the authority host the
owner runs `sudo ah-fetch --second-builder-digest HEX ID`, with the archive's
SHA-256 that an independent rebuild of the tag printed, which fetches the
archive, has the installed switch check it, asks for the owner's passphrase, signs the release's sums
with the key that lives on the authority host and switches to it. Set the host
up once (`bootstrap/host-bootstrap.sh`), then pull each release. The layout,
the switch and its policy are described in [the README](README.md); this page
only says what to run, in what order, and what to do when a step fails. Nothing
here is automatic: every step is run by the owner, or with the owner's word,
and the scripts show what they will do first (`--dry`, `--self-test`).

The host is never named in a file. The placeholders below are the ones the
guides use:

- `AI-HOST-ADDR` is the address of the AI host that builds releases, as the
  authority host reaches it, and `AUTH-ADDR` the authority host's address, as
  the AI host sees it. The AI host's address is an address, never a name: the
  fetch unit's network rule is that address.
- `NAME` is the owner's everyday user on the AI host.
- `ID` is a release's id, `COUNTER-COMMIT`, for example `0007-ab12cd3`.

No key of a deploy or release role lives on the owner's laptop or on any AI
host, and no account on the authority host takes a login from an AI host: the
authority host opens the one connection of a pull, to the AI host, with a key
that can only read the export folder, and port 22 of the authority host stays
closed to the AI hosts. See [outward keys](../../docs/outward-keys.md).

**What a pull proves.** The archive and the digest the build prints both come
from the AI host, so if they are equal the transfer was intact and the archive
is what the builder says it built; it does not prove that the release is what
the commit builds. What is independent of the AI host is a second builder's
digest: an independent rebuild of the tag prints the archive's SHA-256, and
every pull gives it to the stage with `--second-builder-digest HEX`. The stage
lists every change against the live release, shows the content of none, and
refuses every change but the fixed ones (the `id`, `counter` and `commit`
lines of `MANIFEST`, a unit that differs only by the release ID) unless the
archive has that very digest (see step 2, "Before the first root run", and
step 4). The signature says that the holder of the signing key and its
passphrase, in a root session on the authority host, approved exactly these
sums; it does not say that the binaries are good, and root on the authority
host can rewrite `allowed_signers`, so it adds nothing against root there.

The first install is the exception to all of this, and the same sentence says
it wherever it applies: The bootstrap is trust on first use: the files it installs come from the AI host, and nothing independent of the AI host has vouched for them yet.

## What you need first

- On the AI host: a way to build (Git, Make, `sh`, the repository's toolchain,
  `make doctor` passes), `ah-release` (see step 3) and `sshd`. Root there, for
  "The export folder on the AI host", once.
- On the authority host: root, your own way in, and `sudo` for your own
  account (it asks for your password). The pull runs in your own session, as
  root, inside `tmux`, so that a lost connection does not end it. systemd 257 or
  newer (`systemctl --version`), `sftp`, `ssh-keygen` and `ssh-keyscan`
  (openssh), `sha256sum`, `flock` and the other tools `ah-fetch --self-test`
  lists. No account is needed to deploy: there is no deploying user and no
  sudo rule for the switch (see "Owner-only items").
- The two hosts reach each other one way only: the authority host connects to
  the AI host's sshd port, and nothing connects to the authority host.

## The export folder on the AI host

Do this once, in your root session on the AI host. The account `ah-releases`
holds the authority host's read-only public key. It has no password and no
shell and cannot run a command: sshd gives it OpenSSH's built-in `internal-sftp
-R` (read-only) in a chroot, so no program of ours is on the login path and it
sees nothing of the host but the export folder.

1. The account and the folders. The chroot's top folder must be root's;
   `releases/` and `bootstrap/` belong to `NAME`, so the builder can export
   and `ah-releases` can only read:

   ```
   useradd --system --no-create-home --home-dir /srv/ah-releases --shell /usr/sbin/nologin ah-releases
   passwd -l ah-releases
   install -d -m 0755 -o root -g root /srv/ah-releases
   install -d -m 0755 -o NAME -g NAME /srv/ah-releases/releases /srv/ah-releases/bootstrap
   ```

2. The sshd block, in `/etc/ssh/sshd_config.d/ah-releases.conf`:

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

   `/etc/ssh/ah-releases.keys` is root:root 0644, so that `NAME`, and an agent
   running as `NAME`, cannot add a key. Make it empty now, then `sshd -t` and
   `systemctl reload sshd`:

   ```
   install -m 0644 -o root -g root /dev/null /etc/ssh/ah-releases.keys
   ```

   Its one line, added in "The fetch key" below, is
   `restrict,from="AUTH-ADDR" ssh-ed25519 AAAA...PUBLIC-KEY ah-fetch`.

3. The firewall: admit TCP to the AI host's sshd port from `AUTH-ADDR`, and
   nothing else for that address. Nothing on the AI host connects to the
   authority host: port 22 of the authority host stays closed to the AI hosts,
   and the authority host's firewall must keep accepting the replies to its own
   connection (`ct state established,related accept` before any rule that
   drops the AI hosts' addresses). Do not change the authority host's
   firewall for this: the release pins the digest of its `nft list ruleset`,
   and the switch's check after the reload and every boot compare it, so a
   rule changed by hand fails the next switch at `postcheck` (collect a new
   baseline and build a release with it first, see step 3).

4. Read the AI host's host key fingerprint, to compare it by eye in "The fetch
   key" below:

   ```
   ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
   ```

What a stolen fetch key can do is read what is in the export folder and
nothing else; the authority host's safety rests on its own checks, never on
the AI host behaving. The archive is placed at `/srv/ah-releases/releases/ID.tar`
(step 3), and a first install's three files in `/srv/ah-releases/bootstrap/`
(step 2).

## The fetch key, the known host and fetch.conf

Do this once on the authority host. Two accounts take part and neither is
mixed up with the other: **root** makes the fetch key, which the pull's
transient unit reads as a credential, and installs files; **your own
unprivileged account** (a login of the owner's, not root) is the only one that
ever runs an `sftp` or `ssh-keyscan` of your own against the AI host, because
that client talks to a host that must not be trusted: no `sftp` client of a
hand step runs as root. Where a step below needs a folder of your own it says
`OWNER-HOME`, the home of that account.

1. **The fetch key**, in your root session (`sudo -i`), with no passphrase (it
   opens the read-only export and nothing else), root-owned and unreadable by
   others:

   ```
   install -d -m 0755 -o root -g root /etc/authority-host/fetch
   ssh-keygen -t ed25519 -N "" -C ah-fetch -f /etc/authority-host/fetch/fetch-key
   cat /etc/authority-host/fetch/fetch-key.pub
   ```

   Put `restrict,from="AUTH-ADDR" ` before the printed public line, as a line of
   the AI host's `/etc/ssh/ah-releases.keys`. A public key may be copied
   through the terminal.

2. **Your own key for the first install and for the proof**, as your own
   account (not root), with no passphrase: it opens the same read-only export,
   from the same address, and nothing else.

   ```
   ssh-keygen -t ed25519 -N "" -C ah-bootstrap -f "$HOME/.ssh/ah-bootstrap"
   cat "$HOME/.ssh/ah-bootstrap.pub"
   ```

   Add `restrict,from="AUTH-ADDR" ` before that public line, as a second line of
   `/etc/ssh/ah-releases.keys` on the AI host. When the first install of step 2
   is done, remove its line there and the two files here.

3. **The known host.** Your own account reads the AI host's key, so nothing
   pasted decides who is trusted and no root process talks to it:

   ```
   ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR | grep -v '^#' > "$HOME/ah-ai-host.key"
   wc -l < "$HOME/ah-ai-host.key"
   grep -cvE '^[][A-Za-z0-9.:,-]+ ssh-ed25519 [A-Za-z0-9+/=]+$' "$HOME/ah-ai-host.key"
   ssh-keygen -lf "$HOME/ah-ai-host.key"
   ```

   Add `-p PORT` to `ssh-keyscan` when the AI host's sshd port is not 22. A
   newer OpenSSH also writes a comment line that starts with `#`; the `grep -v`
   drops it, so the counts are right on a good host. The first command prints
   `1` and the second `0`; compare the fingerprint of the
   third by eye with the one you read on the AI host. Only when they are equal,
   root copies the file into a folder only root can write, reads the
   fingerprint of that copy again (your account could have changed the file
   meanwhile) and installs it:

   ```
   install -d -m 0700 -o root -g root /root/ah-known
   cp OWNER-HOME/ah-ai-host.key /root/ah-known/ai-host.key
   ssh-keygen -lf /root/ah-known/ai-host.key
   install -m 0644 -o root -g root /root/ah-known/ai-host.key /etc/authority-host/fetch/known_hosts
   rm -r /root/ah-known
   ```

   Never accept a host key unchecked, and never paste a fingerprint or a key
   that the AI host produced at run time into this shell.

4. **`/etc/authority-host/fetch.conf`**, root-owned and not writable by group
   or others, a regular file and not a link. `ah-fetch` reads it line by line
   as `KEY=VALUE`, never sources it, and checks each value; a blank line and a
   line that starts with `#` are skipped, and any other line refuses the run.

   ```
   AI_HOST=AI-HOST-ADDR
   AI_PORT=22
   EXPORT=/releases
   SIGN_KEY=/root/ataniq-signing/owner_ed25519
   SIGNERS=/etc/authority-host/allowed_signers
   ```

   - `AI_HOST` is required: the AI host's IPv4 or IPv6 address, never a name.
     The fetch unit's network rule lets through only this address.
   - `AI_PORT` is the AI host's sshd port, 1 to 65535 (default 22).
   - `EXPORT` is the folder of the archives in the chroot (default
     `/releases`); `ah-fetch` gets `EXPORT/ID.tar`.
   - `SIGN_KEY` is the signing key (default
     `/root/ataniq-signing/owner_ed25519`), `SIGNERS` the allowed signers
     file (default `/etc/authority-host/allowed_signers`).

   A path value is a plain absolute path of letters, digits, `.`, `_` and `-`.
   Only `AI_HOST` has no default, so a file with that one line is enough.

5. **Prove it.** The account must see only the export folder, must not
   write, and must be refused from any other address. As your own account, with
   the options of the helper's own connection (`ah-fetch --self-test` prints
   them) and your key, each line in a run of its own; add `-P PORT` after the
   program name when the port is not 22:

   ```
   SFTP_OPTS="-F /dev/null -i $HOME/.ssh/ah-bootstrap -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=$HOME/ah-ai-host.key"
   echo 'ls /' | sftp $SFTP_OPTS -b - ah-releases@AI-HOST-ADDR
   echo 'ls /etc' | sftp $SFTP_OPTS -b - ah-releases@AI-HOST-ADDR
   echo 'put /etc/hostname /releases/probe' | sftp $SFTP_OPTS -b - ah-releases@AI-HOST-ADDR
   ```

   The first lists `bootstrap` and `releases` and nothing else, the second
   and the third must fail, and no file `probe` may appear in the export
   folder. From any other host the same key must be refused (`Permission
   denied (publickey)`). Run these before the first pull and after any change
   to the AI host's sshd block. The fetch key itself is first used by the first
   pull.

## The signing key

The release signing key lives on the authority host, in a root-only folder,
and nowhere else: no copy on the laptop or on an AI host. It is the
`release-signer` of the switch policy (`min_mode` signed, signers file
`/etc/authority-host/allowed_signers`, namespace `authority-host-release`, see
[the switch policy](README.md#the-switch-policy)). The planned replacement
is release approval on the owner's phone. The authority host would serve
a page where the owner uses WebAuthn with the security key over NFC. This
requires an NFC trial and its own design. Until then the passphrase-protected
key stays in use. There is no planned switch to an SSH security key.

1. **Generate it**, in your root session. `ssh-keygen` asks for the passphrase
   twice: you choose it and type it, and it is written nowhere, never on an
   AI host and never in a message:

   ```
   install -d -m 0700 -o root -g root /root/ataniq-signing
   ssh-keygen -t ed25519 -a 100 -C release-signer -f /root/ataniq-signing/owner_ed25519
   chmod 0400 /root/ataniq-signing/owner_ed25519
   ```

   Only root reads the private key. No sudo rule names `ssh-keygen` or the
   key. The helper refuses a key that is not a regular file of root's with no
   access for group or others.

2. **The signers file.** Write a new file and rename it over the old one. It
   stays root:root 0644 with no group or other write anywhere above it, or the
   switch refuses it. The line restricts the key to its namespace:

   ```
   release-signer namespaces="authority-host-release" ssh-ed25519 AAAA...PUBLIC-KEY release-signer
   ```

   Take the key type and the key (the first two words) from
   `/root/ataniq-signing/owner_ed25519.pub`, write the file as
   `/etc/authority-host/allowed_signers.new` (`install -m 0644 -o root -g root`),
   then `mv` it over `allowed_signers` and list it with
   `ssh-keygen -lf /etc/authority-host/allowed_signers`.

3. **Test it** before the first pull: sign a scratch file of a few known bytes
   and verify it with the switch's own command:

   ```
   ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release SCRATCH
   ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s SCRATCH.sig < SCRATCH
   ```

   The second must say `Good "authority-host-release" signature for release-signer`.
   Then delete the scratch file and its `.sig`.

4. **Two facts about the first signed switch.** A signed switch policy with
   an unsigned live release fails at the next boot: `ah-switch boot`
   qualifies `current` with the policy's trust, an unsigned release fails it
   (`signature-missing`), the host's stop list runs and decisions stay
   inhibited, and a signature cannot be added to an imported release
   afterwards. So write the signed switch policy only when the live release is
   signed (the first pull of a release signed by this key makes it so), and do
   not reboot before then. And the policy also governs the return to the old
   release and `--rollback-to previous`: an unsigned `previous` cannot be gone
   back to, so a failure of the first signed switch ends `failed` (decisions
   inhibited, stop lists run), not `rolled-back`. From the second signed
   switch on, the fallback works again.

5. **Backup, rotation and loss.** Keep no copy anywhere: a loss is a
   rotation, and a rotation is cheap, because the verifier is on the same
   host and root can re-pin it. If `/etc` is in the host's snapshots, old
   snapshots hold the encrypted key until they expire. To rotate after
   losing the key or forgetting the passphrase, make the new key under a new name,
   add its line to `allowed_signers` beside the old one for the same
   principal; pull and switch the next release, signed with the new key; and
   remove the old line only when neither `current` nor `previous` needs it
   (boot requalifies `current` and a rollback verifies `previous`; removing a
   line that `current` needs makes the next boot inhibit decisions). If a key
   was exposed rather than lost, remove its line at once, pull a newly signed
   release before the host reboots, and accept that rollback is gone until two
   releases carry the new key.

6. **A signing key kept elsewhere before.** If `ssh-keygen -lf
   /etc/authority-host/allowed_signers` lists a key that was made on another
   machine, its line leaves only when `previous` does not need it (rotation
   above): when `/opt/authority-host/previous/SHA256SUMS.sig` does not exist,
   or when a second release signed by the new key is live. Then write
   `allowed_signers` with only the new line, run the verify command of step 3
   on `/opt/authority-host/current/SHA256SUMS` (it must say `Good`), and check
   that a file the old key signed now fails with `Could not verify signature`.
   Keep the old key's **public** half with any record it signed, so the record
   stays checkable.

The planned phone approval over NFC is separate from key rotation.

## The first deploy

### 1. Build the binaries, static

Both programs that run on the host are built without cgo, so they depend on
nothing installed there. From the repository root on the AI host:

```
mkdir -p build/authority-host
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ah-switch ./cmd/ah-switch
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ah-noaicheck ./cmd/ah-noaicheck
ldd build/authority-host/ah-switch      # "not a dynamic executable"
sha256sum build/authority-host/ah-switch deploy/authority-host/bootstrap/host-bootstrap.sh deploy/authority-host/share/ah-fetch
```

Keep the three `sha256sum` lines (the switch binary, the bootstrap script and
the pull helper): you type those hashes on the host in step 2. Do not copy them
from the host. The helper is a script you can read before you install it.

### 2. Set the host up, once: bootstrap, dry then apply

The bootstrap is trust on first use: the files it installs come from the AI host, and nothing independent of the AI host has vouched for them yet. The first install is therefore outside the pull's guarantees: root reads and runs these files before any signature of yours exists, so nothing the pull promises about fetched bytes holds for them, and those promises start with the helper's first fetch (`sudo ah-fetch --fetch-only ID` for the baseline of step 3, or `sudo ah-fetch --second-builder-digest HEX ID`), run by the switch and the helper this step installs: after this step nothing is fetched from the AI host but through the helper.

Three files reach the authority host by hand, once: the bootstrap script, the switch binary and the pull helper `ah-fetch`. They come before any release: the switch's state folder, which the bootstrap makes, and the installed `ah-switch` with its `stage` verb must exist before anything runs `ah-switch stage` (the baseline of step 3 and every pull). The boot unit is not one of them: every release carries it as `share/ah-switch-boot.service`, listed in `SHA256SUMS` and covered by your signature, and it is installed from the verified live release after a first healthy switch (see [Boot requalification](README.md#boot-requalification)), never fetched by hand. On the AI host, copy them into the export's `bootstrap` folder, from the repository root, and keep the three `sha256sum` lines of step 1:

```
cp build/authority-host/ah-switch deploy/authority-host/bootstrap/host-bootstrap.sh deploy/authority-host/share/ah-fetch /srv/ah-releases/bootstrap/
```

**Before the first root run**, compare a second builder's digests with the ones your build printed: this is a strong recommendation, and it does not block. A host without a second builder goes on with the bootstrap, on the trust above; every pull, though, needs one (step 4). The second builder is the other AI host, or a throwaway machine that runs no agent (the authority host cannot be one: `go` is a forbidden package there). It takes a clean checkout of the tag, the pinned toolchain of `.go-version` and the build flags of step 1, builds the same two programs, and prints `sha256sum` of `ah-switch`, `host-bootstrap.sh` and `ah-fetch`: each must equal the value you kept. The same comparison, with the `archive ID.tar (N bytes) sha256 HEX` line of `ah-release build` (the same arguments: counter, commit, Go version, built-on class, package snapshot and the same filled source), stands before every pull in step 4, where the stage requires it: a first release, and any change but the fixed ones, is checked only by a matching second build; the archive holds no clock, owner or time, so equal inputs should write equal bytes. Equal digests protect against a compromise of the one AI host. They do not protect against a fault in the source, or one the two builders share (the same agent, toolchain proxy or module cache). Different digests: do not run anything yet, and find out why.

Fetch the three files as your own unprivileged account, never as root, with your key and the known-hosts file of "The fetch key, the known host and fetch.conf" (add `-P PORT` when the port is not 22), into a folder of yours. Nothing the AI host produced at run time is pasted into any shell:

```
mkdir -m 0700 "$HOME/ah-bootstrap-in"
SFTP_OPTS="-F /dev/null -i $HOME/.ssh/ah-bootstrap -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=$HOME/ah-ai-host.key"
printf 'get /bootstrap/host-bootstrap.sh %s/ah-bootstrap-in/host-bootstrap.sh\nget /bootstrap/ah-switch %s/ah-bootstrap-in/ah-switch\nget /bootstrap/ah-fetch %s/ah-bootstrap-in/ah-fetch\n' "$HOME" "$HOME" "$HOME" | sftp $SFTP_OPTS -b - ah-releases@AI-HOST-ADDR
```

Then, as root, copy the three files into a new folder only root can write, hash the copies, and judge and run only those copies. The folder you fetched into belongs to your account, which can change a file in it at any moment, so nothing in it is read, hashed or run in place:

```
mkdir -m 0700 /root/ah-bootstrap
cp OWNER-HOME/ah-bootstrap-in/host-bootstrap.sh OWNER-HOME/ah-bootstrap-in/ah-switch OWNER-HOME/ah-bootstrap-in/ah-fetch /root/ah-bootstrap/
sha256sum /root/ah-bootstrap/host-bootstrap.sh /root/ah-bootstrap/ah-switch /root/ah-bootstrap/ah-fetch
```

Compare each of the three hashes with the lines you kept in step 1 and with the second builder's value, typed by hand: they must be equal, and then the copies are the files you built. Then read the two scripts, the copies, through `cat -v`, so that no raw byte of them reaches your root terminal (`cat -v` shows a control byte as a caret and a character, `^[` for escape, and a byte above ASCII as `M-` and a character, and never sends either; never read them with a bare `cat`, `less -R` or an editor first):

```
cat -v /root/ah-bootstrap/host-bootstrap.sh | less
cat -v /root/ah-bootstrap/ah-fetch | less
```

The hashes already say that the copies are the files you built; `cat -v` keeps a byte you did not expect from acting on the terminal all the same. From here on run only the copies, even for `--dry`:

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

Install the pull helper by hand, as root, from the copy you compared, and read
what it will do without running anything:

```
install -m 0755 -o root -g root /root/ah-bootstrap/ah-fetch /usr/local/sbin/ah-fetch
sh /usr/local/sbin/ah-fetch --self-test
```

`--self-test` prints the fetch unit's exact line, the commands it will run and
the tool list, and runs, reads and writes nothing. The helper is never replaced by a pull: it,
like the switch, changes only by hand. After a healthy switch it prints a
`notice:` line when the installed helper differs from the live release's
`share/ah-fetch` (or the release has none), naming this step; the install
below is then yours to do.

**Later: the helper and the switch from a verified release.** Every release
carries the helper as `share/ah-fetch` and the switch as `bin/ah-switch`, both
listed in `SHA256SUMS`, so once a release is live and signed they are
installed from `current`, never from the AI host again. In your root session,
verify `current`, compare each file with its line, read what changed, and
install:

```
ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS
cd /opt/authority-host/current
grep -F -e '  share/ah-fetch' -e '  bin/ah-switch' SHA256SUMS
sha256sum share/ah-fetch bin/ah-switch
diff -u /usr/local/sbin/ah-fetch share/ah-fetch | cat -v
install -m 0755 -o root -g root share/ah-fetch /usr/local/sbin/ah-fetch
install -m 0755 -o root -g root bin/ah-switch /usr/local/sbin/ah-switch
```

The verify must say `Good "authority-host-release" signature for
release-signer`, and each hash must equal its line. That proves it is the file
you signed for, not that it is harmless: read the diff, and install the switch
only when a change of it is expected.

### 3. Build the release

`ah-release build` makes the release folder, named for its id
(`COUNTER-COMMIT`, for example `0007-ab12cd3`): the `MANIFEST`, `SHA256SUMS`,
the `bin/`, `etc/` and `share/` of [the layout](README.md#layout) (never a
signature: the owner signs on the authority host, in step 4), and beside it
the release archive `ID.tar`, one canonical file of that folder (see [the
release archive](README.md#the-release-archive)). It prints
`archive ID.tar (N bytes) sha256 HEX`: that digest is the one value a second
builder of the same inputs must reproduce (see step 2, "Before the first root
run"). Run `ah-release build --help` for its inputs (the binaries from step 1,
the counter, where to write). The counter must be above every counter the host
has seen. Then check it:

```
ah-release check --no-noaicheck DIR/ID
```

`--no-noaicheck` is how the AI host checks a release: it reads the folder back
(sums, manifest, shape, the coverage of the lists) without running the
release's own no-AI check, which would look at this machine, not at the
authority host, and report its agent tools. Run the no-AI check where it is
meant to pass: on the authority host, where the switch runs it itself on the
verified copy of the release before anything changes (see step 4), or here
with `--root` pointing at a copy of the host's tree.

Then export the archive, and only the archive: copy `DIR/ID.tar` to
`/srv/ah-releases/releases/ID.tar` (the folder of "The export folder on the AI
host") and print what you will compare:

```
cp DIR/ID.tar /srv/ah-releases/releases/ID.tar
sha256sum /srv/ah-releases/releases/ID.tar
```

Send the owner the ID, the full commit and the tag it was built from, and that
archive digest. The AI host signs nothing and holds no signature, and
`SHA256SUMS.sig` is never exported: the stage refuses a release that arrives
with one (`signature-brought`).

If the release is to pass the no-AI check under `--require-policy`, fill the
allowlists of the source tree from the host's baseline first, with
`ah-release baseline` (see [Filling the
allowlists](README.md#filling-the-allowlists)): collect four files on the host
(`HIT unit` names, `ss -H -ltn` ports, `pacman -Qq`, `nft list ruleset`; the
unit names come from running the unfilled release's own checker as root, so
fetch that release with `sudo ah-fetch --fetch-only ID`, the gated fetch of a
pull that stops at a root-owned archive, stage it with
`--second-builder-digest HEX` from a second builder, and sign it and verify
your signature before it runs, as the README says there; never fetch it with your
own `sftp`), run
`ah-release baseline --src deploy/authority-host ... --out DIR` and build with
`--src DIR`. `baseline` enrolls any firewall listing, but it prints a `WARNING:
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

The baseline records what listens while you collect it, and step 2 leaves
caddy stopped, so on a fresh host `ports.txt` holds the ssh port and not the
front end's. The switch restarts caddy and then runs the no-AI check of phase
`post`, which reports every listening port that `ports.allow` does not name:
the first switch would end `failed` on its own service. So read `ports.txt`
and add the line 80 to ports.txt (the port of the shipped Caddyfile's `:80`
site; use the ports your own Caddyfile serves) before you run `ah-release
baseline`, and check that it is in `share/ports.allow` of the release you
build.

### 4. Pull: `sudo ah-fetch --second-builder-digest HEX ID`

Before the first pull read the release's `share/reload.list` and
`share/health.cmd` (in the release folder on the AI host): they say whether the
switch reloads caddy and whether its health check needs caddy to be serving the
release's own Caddyfile. The shipped ones need the Caddyfile link of step 2 to
be in place before this step; if your release's lists differ, make the order
satisfy them. Read its `share/ports.allow` too: it must name every port the
release's services listen on (the shipped front end: 80), because the switch's
check after the reload refuses a listener it does not name.

**Every pull needs a second build.** The stage expects only the fixed changes
between the live release and the new one: the `id`, `counter` and `commit`
lines of `MANIFEST`, and a plain service unit
`etc/systemd/system/NAME.service` (no drop-in, template or instance, and no
other unit type) that is byte for byte the live one once the live release ID
is replaced by the new one. Any other change, in any folder (a program of
`bin/`, a script or command list of `share/`, a unit that differs beyond the
ID, any other file of `etc/systemd/`, a file added or removed: in
practice every release), and every release on a host with no live release
(no `current`: the first pull, and the stage of the baseline in step 3) is
refused (`compare-failed`, or `first-release-needs-builder`) unless you give
`--second-builder-digest HEX` and the archive has that very digest. So get
one before every pull: a second builder (see step 2, "Before the first root
run") rebuilds the tag with the same inputs and prints the line `archive
ID.tar (N bytes) sha256 HEX`; type its `HEX` by hand, from the second
builder's own output:

```
sudo ah-fetch --second-builder-digest HEX ID
```

Only a release whose changes are all fixed ones stages without it, with
`sudo ah-fetch ID`: such a release runs the live programs unchanged under a
new ID, so it fixes nothing that a program, script or list holds.

Log in to the authority host with your own account, as always (the console, or
ssh typed from your keyboard device straight to the authority host, never from
a shell on an AI host), start `tmux`, and type the ID by hand, never pasted from
a message:

```
tmux
sudo ah-fetch --second-builder-digest HEX ID
```

`sudo` asks for your password. Everything below runs as root, in that one
terminal, and shows the AI host's words and the switch's output made visible
(control bytes are shown, never sent to the terminal). The helper:

1. refuses unless it runs as root with a terminal, checks `ID` against the
   switch's own grammar, takes a single-run lock, reads `fetch.conf`, needs
   systemd 257 or newer, and refuses when `releases/ID` exists or a stage of
   `ID` is kept or left;
2. fetches `EXPORT/ID.tar` with `sftp` in a transient systemd unit (a dynamic
   user with no capability and no terminal, a read-only system, address filters
   that let through only `AI_HOST`, limits of memory, tasks, file size and 600
   seconds), into a bounded tmpfs at `/run/ah-fetch/in`. The unit checks its
   own sandbox first, unprivileged (its one `ExecStartPre=`), then waits at a
   gate. systemd starts the gate only after that check exited 0, and the
   helper reads that from systemd's own record of the unit: it waits until
   `systemctl show` gives `ActiveState=active`, `SubState=running` and the
   check's `ExecStartPre=` record with `code=exited ; status=0`. It then opens
   the gate only when `ah-switch netproof UNIT --allow AI_HOST` exits 0, the
   kernel's proof that the address filters are attached; otherwise it stops
   the unit and the run and `sftp` never starts;
3. copies the archive into its own work folder, once the unit is gone, and runs
   `ah-switch stage ID --from ARCHIVE --second-builder-digest HEX` (the
   digest only when you gave it): the switch's own code reads the archive,
   compares its SHA-256 with `HEX`, extracts it into a new root-owned folder of
   `/var/lib/authority-host/stage`, checks only that copy and prints its
   summary and the comparison with the live release (see [the stage
   verb](README.md#the-stage-verb)). Any failure stops the run here, before
   anything is signed, and so does a summary that could not be written to
   your terminal whole (the stage is removed): you are never asked to sign
   what you were not shown;
4. signs `STAGE/SHA256SUMS` with `ssh-keygen -Y sign` in a cleared environment
   and verifies the signature against `SIGNERS` for `release-signer`;
5. shows `ah-switch --dry --from STAGE ID` (a dry run that could not be shown
   whole stops the run before the question and keeps the signed stage), asks
   for a yes, runs `ah-switch --from STAGE ID` with hangup, interrupt and terminate ignored until it ends
   (a lost connection cannot stop a transaction half way), then prints
   `ah-switch status` (the result of the switch is the switch's own, whatever
   the terminal does); with `--counter-jump N` both carry it, `--dry --from
   STAGE --counter-jump N ID` and `--from STAGE --counter-jump N ID`, because
   the switch applies the stage's counter rule again;
6. after a healthy switch, compares the installed `/usr/local/sbin/ah-fetch`
   with the live release's copy, `/opt/authority-host/current/share/ah-fetch`,
   and, when they differ or the release has no copy, prints one line that
   starts `notice: the installed helper /usr/local/sbin/ah-fetch differs from
   the live release's copy` (or `cannot be compared: the live release has no
   copy`) and names the step that installs it, "2. Set the host up, once:
   bootstrap, dry then apply". It is a notice, not a failure: the switch is
   done. The helper never copies, replaces or runs the release's copy; install
   it yourself as "Later: the helper and the switch from a verified release"
   in step 2 says, after reading the diff.

**What you type**: the command with the ID; the passphrase of the signing key
when `ssh-keygen` asks for it, which is your consent to this release, so type it
only after you read the stage's output; `yes` when it asks `switch to ID now?`
(anything else keeps the signed stage); and, after the switch, the `ack`,
yourself, in your own words (see step 5). The helper never prints, types or
logs the `ack`, and never echoes or writes to its log what you typed.

**What you read before the passphrase.** In the stage's output:

- the summary: `id`, `counter` (above the highest ever attempted), `commit`,
  `built on`, `go version`, `package snapshot`, the services and the number of
  commands, and `digest:`, the SHA-256 of the archive, `the one a second build
  is compared with` (`sums digest:` is that of `SHA256SUMS`, the bytes the
  signature covers). Compare the digest with the second builder's `HEX`, from
  the second builder's own output, never with a digest a message from the AI
  host gives (a stage given `--second-builder-digest HEX` has compared the two
  already, and its `digest:` line says `the second builder's`), and the
  `commit` with the tag on the code host, on any device that is not an AI
  host (all 40 hex digits); a digest that differs from the second builder's
  means stop: type nothing at the passphrase, press Ctrl-C instead, which
  ends the run and removes the stage;
- the changes against the live release, each classed as expected or
  unexpected (see [the stage verb](README.md#the-stage-verb)), and the
  comparison's last line, `every change is explained by a matching second
  build` or `every change is explained by the fixed rules`. Each path is
  printed whole, escaped, never cut; the content of no file is shown. A
  change the fixed rules do not explain, with no matching second build, has
  already failed the stage (`compare-failed`, naming it), before any
  passphrase prompt. A change you were not told of is a reason to stop;
- what a matching second-builder digest does: with `--second-builder-digest
  HEX` and an archive whose digest is `HEX`, the archive is byte for byte what
  the tagged source builds, so every change (a program, a script, a unit,
  `MANIFEST`, a path added or removed) is expected, and the comparison's last
  line and the summary's `changes:` line say
  `every change is explained by a matching second build`. A digest that is not the archive's
  fails the stage with `builder-digest-mismatch` before anything is signed.
  A matching digest proves that the release is what the tagged source builds,
  not what that source does: the source is written on AI hosts, so read what
  the tag changed (on the code host, from a device that is not an AI host)
  before you sign.

Ctrl-C at the passphrase prompt ends the run and removes the stage: nothing is signed, and the stage folder, the fetched archive and the work folder are removed, so nothing is kept for `--resume` (the log line ends `interrupted`). To go on later, pull again with `sudo ah-fetch --second-builder-digest HEX ID`, `HEX` typed from the second builder's own output. Ctrl-C at the question `switch to ID now?` does the same, though the stage is signed by then: the run ends (the log line ends `interrupted`) and the signed stage, the fetched archive and the work folder are removed, and nothing is switched; an answer other than `yes` keeps the signed stage, and so does a dry run whose output could not be shown whole (the run stops before the question). On `sudo ah-fetch --resume ID`, Ctrl-C at either prompt removes the kept stage, its archive `/var/lib/ah-fetch/ID.tar` and its marker `ID.kept` as well, so the new `sudo ah-fetch --second-builder-digest HEX ID` is not refused as `kept or left`. A stage is kept only when `ssh-keygen` itself fails (a wrong passphrase), the signature or the dry run fails, the dry run's output could not be shown whole, or you answer the question with anything but `yes`, Ctrl-C not being an answer (see "A kept stage" below).

#### The options of `ah-fetch`

```
sudo ah-fetch [--counter-jump N] [--second-builder-digest HEX] ID
sudo ah-fetch [--counter-jump N] [--second-builder-digest HEX] --local FILE.tar ID
sudo ah-fetch --fetch-only ID
sudo ah-fetch --resume ID
sudo ah-fetch --drop ID
sudo ah-fetch --clean
sh ah-fetch --self-test
```

| Option | What it does |
| --- | --- |
| `--local FILE.tar` | Skips the fetch only. `FILE.tar` is an absolute path of a regular file, not a link: the archive you brought yourself (removable media, or copied with your own login from your keyboard device) when the pull cannot connect (the AI host's sshd is down, a firewall change is needed first, you are on another network). The stage, the signature and the switch are the same, and every check runs |
| `--fetch-only` | For a baseline (see [Filling the allowlists](README.md#filling-the-allowlists)). The same fetch as a pull, in the fetch unit, its gate opened only after `ah-switch netproof` exits 0, then root's copy is kept as `/var/lib/ah-fetch/ID.tar` (root's alone) and the helper prints `fetched: /var/lib/ah-fetch/ID.tar (root's alone) sha256 FETCHED_HEX` and stops: it stages, signs and switches nothing. You stage that path yourself with `ah-switch stage ID --from /var/lib/ah-fetch/ID.tar --second-builder-digest HEX`, as the helper's hint says: `HEX` typed from the second builder's own output, never copied from `FETCHED_HEX`, the digest of the archive the AI host sent. The two are compared (by the stage), never copied one into the other. An archive of `ID` already in `/var/lib/ah-fetch` with no marker (from an earlier `--fetch-only` or an interrupted run) is never replaced: this and every other run of `ID` but `--resume` is refused (`... is there already, with no marker ...: nothing replaces it`) until `ah-fetch --drop ID` removes it. `--drop ID` removes the archive. It takes no `--local`, `--counter-jump` or `--second-builder-digest` |
| `--resume` | Goes on with the stage kept for `ID` (see below). It refuses unless the kept archive still has the SHA-256 of its marker, stages it again with every check against the live release of now, and reuses the kept signature only when it verifies on the new stage. It takes `--counter-jump` and `--second-builder-digest` from the marker; it takes none of its own. Ctrl-C at its passphrase prompt or its question removes the kept stage, archive and marker, so that a new pull of `ID` starts clean |
| `--drop` | Removes what is kept or left for `ID`: its stage folders, `/var/lib/ah-fetch/ID.tar`, `ID.kept` and every left work folder of the helper |
| `--clean` | Takes no ID. Removes every kept or left stage, with its archive and marker, and every left work folder. Nothing but `--drop` and `--clean` removes a kept stage |
| `--counter-jump N` | `N` is the release's own counter. A counter is used for good, and one more than 8 above the highest ever attempted is refused (`counter-jump`) unless you name that exact counter here (an empty value is refused, exit 2): a huge counter chosen by a compromised builder would lock out every later release. A release's counter is normally one above the last. The switch refuses the same jump without the flag, so the helper passes `--counter-jump N` to the stage, the dry run and the switch alike, and `--resume` passes the one its marker keeps |
| `--second-builder-digest HEX` | `HEX` is the archive's SHA-256 as a second builder printed it, typed by hand from the second builder's own output: 64 lowercase hex digits (the helper refuses any other shape, an empty value included, exit 2). The helper passes it to the stage, which compares it with the archive it read: when the archive's digest is not `HEX` the stage refuses (`builder-digest-mismatch`) and nothing is signed; when it is, every change is expected (see "What you read before the passphrase" for what that proves). Without it the stage refuses every change but the fixed ones (`compare-failed`, see "Every pull needs a second build" in step 4), and on a host with no live release it refuses the release (`first-release-needs-builder`). Only for a pull or `--local`, and only for an archive. The marker of a kept stage keeps it for `--resume` |
| `--self-test` | Prints the fetch unit's exact line (with the options of `sftp`), the batch, the gate, the stage, sign, verify and switch commands, what `--fetch-only` keeps, the helper's notice after a switch, the id grammar and the tool list, and runs, reads and writes nothing. It runs unprivileged |

**A kept stage.** A stage that was not switched to (you did not type `yes`,
the passphrase failed, the signature or the dry run failed, or the dry run's output could not be shown whole) is kept on purpose:
its folder under `/var/lib/authority-host/stage`, the archive
`/var/lib/ah-fetch/ID.tar` and a root-only marker `ID.kept`, which holds the
archive's SHA-256, the stage's name and the flags. A new run for that `ID` is
refused until you `--resume` it or `--drop` it. A stage with no marker (a run
that was killed) is left, never used again, and is removed by `--drop ID` or
`--clean`. Every run appends one line to `/var/lib/ah-fetch/log` (root only):
the time, the ID, the archive's SHA-256, your sudo user and the result.

**The switch itself.** The helper never runs a file of the archive: the
switch copies the stage, which only root can write, into its own fresh
`releases/.import-ID-RANDOM`, as new root-owned files, verifies that copy (the
signature included), seals it read-only, writes the import record and renames
the copy to `releases/ID` (see [the stage
verb](README.md#the-stage-verb) and [the import](README.md#putting-a-release-on-the-host)).
So what you signed is what is imported, the same bytes, on every boot and
rollback. The switch runs the release's no-AI check, phase `pre`, with
`--require-policy`, on that verified copy before anything changes, and refuses
the switch when it finds anything (see [the switch's steps](README.md#steps)).
`--require-policy` turns an empty allowlist into a hit, so fill the allowlists
first (see [Filling the allowlists](README.md#filling-the-allowlists)). The
switch never prints the check's `HIT` lines, in either phase: a refusal shows
only `step 4/9 noaicheck: FAILED: noaicheck-failed: exit status N (run it by
hand to see its hits)`. The hits are read by running the checker yourself (see
"When a step fails").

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

Then acknowledge the outcome, from your own root session on the host: `ah-fetch`
prints the status and never types the `ack`. Every switch owes its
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
install by hand, from the verified live release's
`share/ah-switch-boot.service`. Install and enable it with the steps of [Boot
requalification](README.md#boot-requalification) in the README (the
signature of `current`, the unit's line in its `SHA256SUMS`, the read
through `cat -v`, the install, `systemctl enable`), then
confirm it with `systemctl status ah-switch-boot.service` and `ah-switch
status` after a reboot. `share/units.allow` of the release must name
`ah-switch-boot.service` before the unit is enabled: the no-AI check
finds every enabled unit its list does not name, so enabling it first
makes that check fail, at the next switch and at the boot itself. Add
the line to `share/units.allow` in the release source and deploy a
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

It accepts that release's id too and refuses any other. A rollback needs no pull.
A rollback skips the rule that a counter must be higher,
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
   fill the allowlists as in step 3 (`ah-release baseline --src SRC ... --out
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
   (`https://seat.example`; a regular file, not a link, that group and others
   cannot write and the user `seat` can read, whose first line is the origin),
   `site.caddy` (the site `http://seat.example`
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

4. **Pull**, as in step 4. The switch runs the release's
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

Then pull as in step 4. The switch's unit environment check reads the files the
units name, on the host: the stage runs it on its copy, and when a variable of
the unit's `ExecStart=` line is not set, the stage fails with
`unit-env-missing` and nothing is signed or stopped (the switch's own `step 1/9
verify` repeats it; see "When a step fails"). The switch installed on the host
(`/usr/local/sbin/ah-switch`, step 2) is the one that runs: if it is older than
the change that added the check it does not look, so make the edit first
whatever its version.

The seat now takes its origin file by the rules of `internal/ownerlocal`, which
an older seat did not apply in full. Check
`/etc/authority-host/seat/origin` for them **before** you switch: it is a regular
file, not a link, that group and others cannot write, the user `seat` can read
it, and its first line is the origin. The switch does not look at the file. When
it breaks a rule, the switch stops the services and the new seat exits 2 at its
start, so the health check fails. Keep the file to one line while a rollback to
an older seat is possible: an older seat takes the whole file as the origin and
refuses to start on a second line.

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

4. **Pull**, as in step 4. The switch runs the release's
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
  signers file (`/etc/authority-host/allowed_signers`) and
  `/etc/authority-host/switch-policy.json` with `min_mode`, `allowed_signers` and
  `principal`, both root-owned and not writable by group or others, with every
  folder above them. See [the switch policy](README.md#the-switch-policy). The
  release is signed on the authority host, by `ah-fetch`, with the key that
  lives there (see "The signing key"): `ssh-keygen -Y sign -f
  /root/ataniq-signing/owner_ed25519 -n authority-host-release SHA256SUMS`.
  No release key lives on the laptop or on an AI host. Without the policy every
  switch is in manual mode and accepts an unsigned release; write it only when
  the live release is signed ("The signing key", step 4).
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
- **The switch's verbs.** They are the owner's alone: there is no deploying
  user and no sudo rule for the switch, and every `ah-switch` verb runs
  in the owner's own session on the host, either through `sudo ah-fetch` (the
  stage, the dry run and the switch) or from his root session (`status`,
  `ack`, `inhibit-clear`, `recover`, `--rollback-to`). A caller-chosen checker
  (`--noaicheck`) is refused by the switch when `SUDO_UID` or `SUDO_USER` is
  set, so that verb needs a real root login, not a root shell started with
  `sudo`. A `--root` other than `/` is for tests. The switch runs what a release
  contains as root, so in manual mode whoever can put a folder where the switch
  reads it holds root on the host: move to signed mode before the host is relied
  on.

## Removing the deploying account of an older host

A host that was deployed by push has a deploying account, a sudo rule for it and
an incoming folder; none is used any more, and the account's key is a way in
that nothing needs. Remove them once, from your own root session, with the
account's real name in place of `OLD-DEPLOY-USER` (`getent passwd OLD-DEPLOY-USER`
says whether it exists). Look inside its home and incoming folder before you
remove them.

1. Note what the account has: `getent passwd OLD-DEPLOY-USER`, its
   `~/.ssh/authorized_keys` (`ssh-keygen -lf` lists the fingerprints) and the
   files in `/etc/sudoers.d` that name it or `ah-switch`.
2. Remove its sudo rule: delete the file of `/etc/sudoers.d` that holds it (a
   file made with `visudo -f`), then check the whole configuration with
   `visudo -c`.
3. Remove the account and its home, with its `authorized_keys` and incoming
   folder: `userdel OLD-DEPLOY-USER`, then the home folder, after the look you
   took.
4. Prove it: `getent passwd OLD-DEPLOY-USER` prints nothing, and
   `grep -rl ah-switch /etc/sudoers /etc/sudoers.d` prints nothing.
5. On the AI host, remove the old deploy key's private file wherever a copy may
   remain, and the old forwarded-agent setup of the laptop (the outward agent's
   deploy key). Nothing there deploys any more.

## When a step fails

Nothing in this sequence runs on its own, so a failed step leaves a known
state; read the message, fix the cause, run the step again.

| Step | What happened | What to do |
| --- | --- | --- |
| Build | The binary is not static, or `ldd` lists libraries | Build with `CGO_ENABLED=0`; do not export it |
| `ah-release check` | The release does not check | Nothing was exported. Rebuild the release; there is no way to skip the check |
| Bootstrap | `refused: ... writable by its group or by others`, `is a symbolic link` or `not owned by root` | Nothing was changed. Fix that folder (it must be a real folder, root-owned, mode without group or other write) and run the dry run again |
| Bootstrap | `refused: sha256 of the switch binary is ... not ...` | Nothing was changed. The file on the host is not the one you built; copy it again and compare, do not paste the host's hash |
| Bootstrap | `Caddyfile.pre-authority-host exists and is never overwritten`, or the Caddyfile is a link to elsewhere | Nothing was changed. Move the old backup (or link) away by hand, then run again |
| `ah-fetch`, before anything | `run it as root, with a terminal`, `bad release id: it must match ^[0-9]{4,18}-[0-9a-f]{7,40}$, the switch's own grammar`, `missing tool: NAME`, `/etc/authority-host/fetch.conf must be a root-owned file, not a link, not writable by group or others`, `fetch.conf line N: not AI_HOST, AI_PORT, EXPORT, SIGN_KEY or SIGNERS with a valid value`, `no AI_HOST in ...`, `the fetch unit needs systemd 257 or newer` | Nothing was fetched or made. Fix what it names and run again (`AI_HOST` is an address, never a name) |
| `ah-fetch`, before anything | `another ah-fetch is running: wait until it has ended` | Wait for it. Nothing was done |
| `ah-fetch`, before anything | `releases/ID exists: nothing to pull` | The release is already imported. `ah-switch status` says what is live and what is owed; never pull the same ID twice (see the switch rows below) |
| `ah-fetch`, before anything | `a stage of ID is kept or left: ah-fetch --resume ID goes on with a kept one, ah-fetch --drop ID removes it` | An earlier run kept this stage on purpose, or was killed. `--resume ID` goes on, `--drop ID` removes it, `--clean` removes every one |
| `ah-fetch`, before anything | `the signing key SIGN_KEY must be a regular file, root-owned, with no access for group or others`, `the signers file SIGNERS must be a regular file, root-owned, not writable by group or others`, `no installed switch at /usr/local/sbin/ah-switch`, `the fetch key ... and ... must be root's regular files` | Nothing was started. Fix the file it names (see "The fetch key, the known host and fetch.conf" and "The signing key") |
| `ah-fetch`, fetch | `cannot mount the fetch folder /run/ah-fetch/in`, or `could not unmount` | An earlier run did not end cleanly. Check that no `ah-fetch` runs, `umount /run/ah-fetch/in`, run again |
| `ah-fetch`, fetch | `the fetch unit failed its own check of its sandbox, ended, or did not start its gate in time: sftp never started`, with systemd's record of the unit under `systemd's last record of the unit` and the unit's own words under `the unit's own check of its sandbox said` | Nothing was fetched and the unit is gone. The unit checks seccomp, no new privileges, no capability, its own `/proc` and that a connect outside the allow rule is refused, before the gate. The record shows the unit's state and its check's `ExecStartPre=` line: `code=exited ; status=1` is a failed check (its words say why), `code=(null)` a check that had not ended in time, and no line at all a unit systemd had already removed. Do not go on until the words say why; if it persists, bring the archive with `--local` |
| `ah-fetch`, fetch | `ah-switch netproof gave no proof that the fetch unit reaches only ADDR: the gate's byte was not sent, sftp never started`, after a `netproof: REFUSED:` report | Nothing was fetched. The kernel did not show the address filters attached as the helper set them, so the helper stopped the unit. Read the report; if it persists, use `--local` |
| `ah-fetch`, fetch | `the fetch failed (exit N): nothing was staged`, after `the fetch's output, the AI host's words, made visible` | Read the words: they are the AI host's and `sftp`'s, not the helper's, and the helper guesses nothing. `Connection refused` or a timeout: the AI host's sshd is down, its firewall does not admit `AUTH-ADDR`, or the authority host drops the replies. `Host key verification failed.`: the known-hosts file lacks the AI host's key or it changed; read the fingerprint on the AI host in a root session there, compare, and only then fix the file, never accept a key unchecked. `Permission denied (publickey)`: the key line is missing from `/etc/ssh/ah-releases.keys`, or `from=` does not match `AUTH-ADDR`. No such file: the archive is not in the export folder, ask the builder to export it |
| `ah-fetch`, fetch | `the fetch left no regular file ID.tar`, `the archive is larger than N bytes`, `cannot copy the archive` | Nothing was staged. The export is wrong or too large: tell the builder |
| `ah-fetch`, stage | `ah-switch stage refused the release (exit N): nothing was signed`, above it `stage: FAILED: CODE: ...` and `result: not staged; nothing is kept` | The stage removed its copy and nothing was signed. The code says why, as in [the stage verb](README.md#the-stage-verb): `archive-invalid`, `bad-entry`, `bad-name`, `empty-folder` or `bad-mode` (the archive is not what `ah-release build` writes: compare its digest, rebuild and export again); `sums-mismatch`, `file-not-listed`, `file-missing`, `sums-malformed`, `manifest-mismatch` or `manifest-invalid` (the release's own content is wrong); `signature-brought` (a `SHA256SUMS.sig` came with it: a signature is never exported); `not-printable` (a control byte in `MANIFEST` or `SHA256SUMS`: treat the AI host as hostile); `counter-not-above` (a higher counter needs a new build); `counter-jump` (a counter more than 8 above the highest ever attempted: if the jump is meant, run again with `--counter-jump N` naming that counter); `compare-failed` (a change that needs a second build: see its row below; or the comparison with the live release is incomplete, or the live release no longer verifies: fix the host's cause); `first-release-needs-builder` (the host has no live release: see its row below); `unit-env-missing` (a variable a unit needs is not set in a file on the host, see the rows below). Tell the builder; do not sign anything |
| `ah-fetch`, stage | `stage: FAILED: builder-digest-mismatch: ...`, naming the archive's digest and the one given with `--second-builder-digest` | The archive is not the second builder's: stop and do not sign. Nothing was signed and nothing is kept. Find out why the two builds differ (a different input, or an archive that was changed on its way) before you pull again; tell the builder |
| `ah-fetch`, stage | `stage: FAILED: first-release-needs-builder: ...` | The host has no live release (`current`), so no fixed rule explains any path of the release, and a first release is checked only by a matching second build. Nothing was signed and nothing is kept. Get a second build of the same inputs (step 2, "Before the first root run") and pull again with `sudo ah-fetch --second-builder-digest HEX ID`, `HEX` typed from the second builder's own output; for the baseline of step 3, give `--second-builder-digest HEX` to `ah-switch stage` |
| `ah-fetch`, stage | `stage: FAILED: compare-failed: CHANGE is not one of the fixed changes ..., so nothing may be signed without a matching second build`, after the comparison's last line `... needs a matching second build` | The release changes more than the fixed rules explain (a program, a script, a unit beyond its ID, a file added or removed), and no matching second build was given. Nothing was signed and nothing is kept. Have a second builder rebuild the tag with the same inputs (step 2, "Before the first root run") and print `archive ID.tar (N bytes) sha256 HEX`, then pull again with `sudo ah-fetch --second-builder-digest HEX ID`, `HEX` typed from the second builder's own output (for the baseline of step 3, give it to `ah-switch stage`). Without a second builder, do not sign: there is no other way to stage such a release |
| `ah-fetch`, stage | `stage: FAILED: compare-failed: SHA256SUMS is not byte for byte the form the release builder writes ...` | The release's `SHA256SUMS` lists its files but is not the exact text `ah-release build` writes (a blank line, a line out of order, a binary marker), and no matching second build was given: the bytes you would sign say more than the fixed rules explain. Nothing was signed and nothing is kept. Tell the builder; with a second builder's matching digest (`sudo ah-fetch --second-builder-digest HEX ID`, `HEX` typed from the second builder's own output) the archive is what the tagged source builds and stages |
| `ah-fetch`, stage | `stage: FAILED: compare-failed: the comparison with the live release is incomplete, so nothing may be signed: ...` | A read, a bound or a line of the comparison failed, or the live release no longer matches its sums. Nothing was signed. Fix the host's cause the message names (`ah-switch status`, and `sha256sum -c SHA256SUMS` in the live release) before you pull again |
| `ah-fetch`, stage | `stage: FAILED: unit-env-missing: ...` | A unit's environment could not be checked whole: a variable it needs is set by no `Environment=` or `EnvironmentFile=` line, an `EnvironmentFile=` path holds a specifier the switch does not resolve (any but `%%`, such as `%h`: the message says `uses a specifier the switch does not resolve`), or the file is not readable. Nothing was signed. Fix what the message names: the release (a unit of the release names its environment file by a plain absolute path, such as `/etc/authority-host/seat/seat.env`; ask for a new build) or the host's file it names, then pull again |
| `ah-fetch`, stage | `the stage's output could not be written to the terminal whole: nothing was signed` | The terminal went away or refused the summary, so you were not shown what you would sign. The stage was removed and nothing was signed. Pull the release again from a working terminal. After `ah-fetch --resume ID` the kept archive and its marker stay (a new pull is refused) and the signature kept before is gone, so run `ah-fetch --resume ID` again from a working terminal: it asks for the passphrase again |
| `ah-fetch`, stage | `ah-switch stage did not leave exactly one stage of ID` | Nothing was signed. Look in `/var/lib/authority-host/stage` and remove what is there with `ah-fetch --drop ID` |
| `ah-fetch`, stage | The digest differs from the second builder's `HEX` (from its own output, never from a message of the AI host); a change the builder did not announce; the tag changed what you did not expect | Stop: type nothing at the passphrase prompt, press Ctrl-C: the run ends and removes the stage, the archive and its work folder, so nothing is kept. Ask the builder for the reason before signing |
| `ah-fetch`, sign | `Enter passphrase`, then `incorrect passphrase`, and `nothing was signed; the stage is kept: ah-fetch --resume ID signs it, ah-fetch --drop ID removes it` | Nothing was signed. `ah-fetch --resume ID` asks again. A forgotten passphrase is a rotation of the key (see "The signing key", step 5) |
| `ah-fetch`, sign | `the signature does not verify against SIGNERS for release-signer: it was removed and the stage is kept` | The signers file lacks the key's line, the line has no `namespaces="authority-host-release"`, or its principal is not `release-signer`. Fix the file as root, then `ah-fetch --resume ID` |
| `ah-fetch`, dry run | `the dry run failed (ah-switch exit N): nothing changed; the signed stage is kept for ah-fetch --resume ID`: `refused: an outcome is owed` | Run `ah-switch status`, type the `ack` it prints (see step 5), then `ah-fetch --resume ID` |
| `ah-fetch`, dry run | The same, with `step 1/9 verify: FAILED: unit-env-missing ...` or another dry failure | Nothing changed. If the fault is in a file of the host that the message names, fix it and `ah-fetch --resume ID`. If it is in the release, `ah-fetch --drop ID` and ask for a new build |
| `ah-fetch`, dry run | `the dry run's output could not be shown whole: nothing changed; the signed stage is kept for ah-fetch --resume ID` | The terminal went away or refused the dry run's output, so no question was asked. Nothing changed. `ah-fetch --resume ID` from a working terminal shows it again and asks |
| `ah-fetch`, yes | `not switched: the signed stage is kept for ah-fetch --resume ID` | You typed something other than `yes`. `--resume ID` asks again, `--drop ID` removes the stage |
| `ah-fetch --resume` | `no kept stage of ID: its marker and archive ... are missing or not root's alone`, `the kept archive changed since it was kept: its SHA-256 is not the one in its marker`, `... is not a marker this helper wrote` | The kept archive is not to be trusted. `ah-fetch --drop ID` and pull again |
| `ah-fetch`, switch | `the switch failed (ah-switch exit N): read its output and the status above` | The switch's own rows below. The first signed switch cannot roll back when `previous` is unsigned (see "The signing key", step 4), so a failure there ends `failed`, not `rolled-back` |
| `ah-fetch`, a lost connection during the switch | The terminal is gone; `tmux attach` shows the run, or nothing | The switch was not stopped by the hangup. Run `ah-switch status` first. Never pull the same ID again: if the import was done, `releases/ID exists`. Then follow the rows below |
| `ah-fetch`, a killed run | A work folder, a stage with no marker, or the mount `/run/ah-fetch/in` left behind | Check that no `ah-fetch` runs, `umount /run/ah-fetch/in` if it is mounted, and run `ah-fetch --clean` |
| Pull not possible | `Connection refused` or a timeout that will last (a firewall change is needed, the AI host is down) | Bring the archive yourself and run `sudo ah-fetch --second-builder-digest HEX --local FILE.tar ID`, `HEX` typed from the second builder's own output |
| Switch | `step 4/9 noaicheck: FAILED: noaicheck-failed: exit status N (run it by hand to see its hits)`: the no-AI check found something before activation (`HIT` lines that only the checker prints, step `noaicheck`, phase `pre`) | The switch prints no `HIT` line, here or in phase `post`, and `ah-release check` prints only codes: when the checker finds a hit it exits 1, so the builder prints both `noaicheck-exit` and `noaicheck-hit` (and `noaicheck-hit` alone only for a checker that prints a hit and exits 0); the `HIT` lines themselves exist only when you run the checker. The release is imported by now (`releases/ID`), so, from a real root login, run `/opt/authority-host/releases/ID/bin/ah-noaicheck --phase pre --root / --release /opt/authority-host/releases/ID --require-policy` (the switch's own arguments) and read its `HIT` lines (`HIT policy ... empty` means an allowlist was not filled; the README's [no-AI check](README.md#the-no-ai-check) lists the kinds). If the result line says `result: failed at noaicheck; current unchanged (...)` and does not say the decision services are stopped, nothing was changed: fix the host or the release and pull again (a release that must change is a new build with a higher counter, see the `release-exists` row). If it says they are stopped, the release's package step ran before the check: take the failed rows below |
| Switch | the same release again: `ah-fetch` says `releases/ID exists: nothing to pull`, and a switch run by hand with `--from` says `step 0/9 import: FAILED: release-exists: releases/ID exists; --from imports only a new release (switch to it without --from)` | An earlier pull imported that release and stopped later, and the import is kept; nothing was imported or moved now. A switch run by hand rewrites the record: `ah-switch status` then shows its refusal as the last switch (`failed step: import`, `error: release-exists`) in place of how the earlier attempt ended, so read that from the output of the earlier pull; the `decisions:` line and any owed outcome in `status` still describe the host. If the earlier attempt's outcome is still owed (not acknowledged), the same request prints `settled: this switch to ID has been settled already; it is not done again` instead, and the outcome stays owed until you acknowledge it. Never pull the same id a second time. If the earlier attempt was refused before anything began (`result: failed at ... current unchanged`, such as the no-AI check of phase `pre`, a validator or a static release refused at packages) and the cause was on the host and is fixed, switch to the imported release from your own root session, without `--from` (`ah-switch ID`). Otherwise (the cause is in the release, or the switch step ran and used its counter, as after a `rolled-back` result, or the host was changed and the decision services stopped, as after a `failed` or `failed-recovery` one: take those rows below first) build a new release with a higher counter and pull that. The exception is `step 3/9 packages: FAILED: unit-env-missing`: correct the host, acknowledge the owed outcome and switch to the imported release again, without `--from` (see its row below) |
| Switch | `phase post: ... (run it by hand to see its hits)`, `failed_step: postcheck` | The release was already activated and caddy restarted: this is not "nothing was changed", and the switch does not print the hits. The result depends on what there was to go back to. On the first switch there is no old release, so the result is `failed`: `current` is still the new release, the stop lists ran and decisions stay inhibited. On a later switch the old release is put back and qualified again (reload, health check and its own no-AI check of phase `post`): if that passes, the result is `rolled-back` (`health after going back: ok`, decisions not inhibited); if the fallback also fails, the result is `failed-recovery`, no release is known healthy, the decision services are stopped and decisions stay inhibited, and you acknowledge the owed outcome before any other switch (take the `failed-recovery` row below). Read which one `status` shows before you act. Do not pull the same id again: its counter is used and a new import of an existing id is refused. From your root session: `ah-switch status` (result, failed step, inhibit); verify the installed copy (`cd /opt/authority-host/releases/ID && sha256sum -c SHA256SUMS`); save the firewall with `nft list ruleset` into a file only root can read (`/root/nft-now.txt`), then, from a real root login, run `/opt/authority-host/releases/ID/bin/ah-noaicheck --phase post --root / --release /opt/authority-host/releases/ID --require-policy --nft-listing /root/nft-now.txt` to read the `HIT` lines (a `HIT port` means `ports.allow` lacks a listener the host now has). Fix the lists, acknowledge the owed outcome as in step 5 (a switch to another release is refused until you do), then build a release with a higher counter and pull it: a healthy switch removes the inhibit (see [the decision inhibit](README.md#the-decision-inhibit) and [the failure cases](README.md#failure-cases)) |
| Switch | `result: rolled-back at STEP; current -> OLD; health after going back: ok`: a reload, the health check or the check of phase `post` failed, and the old release was put back and qualified again | The old release is live and was qualified again (reload, health check and no-AI check of phase `post`), and decisions are no longer inhibited. `status` shows the last switch as `rolled-back`, `health after going back: ok` and `decisions: not inhibited`. Read why (`failed step`, `error`, `detail`), acknowledge the outcome as in step 5, fix the release and pull a new one with a higher counter: the counter of the failed one is used |
| Switch | `result: failed-recovery at STEP; current -> ID; health after going back: failed; the decision services are stopped`: going back did not work either (or the old release could not be used, then the `health after going back` part may be missing) | Not rolled back: no release is known healthy. The host's stop list and the releases' ran, the decision services are stopped and decisions stay inhibited (across a reboot). `status` shows the last switch as `failed-recovery`, with `decision services: stopped`, `health after going back: failed` and `decisions: inhibited`. The console is needed: from your own root session read the `back:` and `stop:` lines of the output and `detail` in `status`, look at what `current` points at and at the services by hand, and repair the host. Then acknowledge the owed outcome first (`ack`, as in step 5): a switch to any other release, one with a higher counter included, is refused while it is owed. After that the host is qualified again by a healthy switch (a new release with a higher counter, which removes the inhibit), or by your word, `inhibit-clear --asked WORDS` after you looked at the host. See [the failure cases](README.md#failure-cases), [the decision inhibit](README.md#the-decision-inhibit) and [the journal and recover](README.md#the-journal-and-recover) |
| Switch | `result: failed at STEP; current -> ID; the decision services are stopped`, with no `health after going back` part: a first switch (no old release to go back to), or a failure after the package step changed the host | As `failed-recovery`: the decision services are stopped and decisions stay inhibited, and on a first switch `current` stays the new release. Repair the host, acknowledge the owed outcome first (`ack`, as in step 5: a switch to another release is refused while it is owed), then a healthy switch of a higher counter, or `inhibit-clear` (after `step 3/9 packages: FAILED: unit-env-missing` a switch to the same release: see its row below); `status` shows `failed` and `decision services: stopped` |
| Switch | `refused: an outcome is owed` | Nothing was done. Read the outcomes it printed and `status`, then run the `ah-switch ack --txn ID[,ID...] --asked WORDS` that `status` prints (the `--txn` copied from it, exactly the ids owed) from your own root session, and run the request again |
| Switch (release with a unit that reads an environment file) | `step 1/9 verify: FAILED: unit-env-missing: unit UNIT: ExecStart refers to $NAME, which nothing sets: ...` | Nothing was changed, stopped, imported (with `--from`) or recorded as a used counter: the check read the new release's units and the files they name, on the host, before step 3. The message names the unit, the variable and the file. Add the line `NAME=...` to that file (or create the file; the seat's `seat.env` and the notifier's `seat-notify.env` are the owner's, see "Deploying the seat app" and "Deploying the notifier"), then run the same command again; a variable that is set but empty is refused too. The message can also name a drop-in or a link of the host to change or remove, or say that it takes a release that sets the variable: never edit a file below `/opt/authority-host`, ask for a new build. For the seat's `SEAT_GATE_ARGS` on a host that still has `SEAT_GATE`, see "Upgrading a seat that has `SEAT_GATE`". The rules are in [the README](README.md#steps), step 1 |
| Switch (release with a package step) | `step 3/9 packages: FAILED: unit-env-missing: ...`, after `package step done`: the packages changed what a unit reads, such as a new drop-in | `current` did not move and no counter was used, but the new packages are installed, the decision services are stopped and decisions stay inhibited. Correct what the message names, acknowledge the owed outcome (`ack`, as in step 5), then run `ah-switch ID` from your own root session, without `--from`: the release is imported. The package step does not run again, and a healthy switch removes the inhibit. If the release must change, pull a new build with a higher counter after the `ack` |
| Switch (seat release) | `step 4/9 noaicheck: FAILED` and, run by hand, `HIT incomplete env-file /etc/authority-host/seat/seat.env` | Nothing was changed. The seat's environment file is missing: write it (see "Deploying the seat app", step 3) and switch to the imported release again from your root session, without `--from` |
| Switch (seat release) | `step 4/9 noaicheck: FAILED` and, run by hand, `HIT incomplete caddy-import /etc/authority-host/seat/site.caddy`, or `HIT env` or `HIT proxy ... outbound-target` naming that file | Nothing was changed. The owner's site file is missing (write it, see "Deploying the seat app", step 3), names a variable like a provider key, or proxies to something that is not this host: the file is to hold the site address and `import seat` only. Fix it and switch to the imported release again from your root session, without `--from` |
| Switch (seat release) | `step 5/9 validate: FAILED: validator-failed: validator 1 of 3, ...` (`caddy validate`) | Nothing was changed. Usually `/etc/authority-host/seat/site.caddy` is wrong (the no-AI check reads it first and says when it is missing); fix it and switch to the imported release again without `--from` |
| Switch (seat release) | `step 5/9 validate: FAILED: validator-failed: validator 3 of 3, ...` (`test -L /etc/systemd/system/ataniq-seat.service`) | Nothing was changed. The unit's link (step 3 of "Deploying the seat app") is missing or is not a link: make it with `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat.service /etc/systemd/system/ataniq-seat.service` and switch to the imported release again without `--from`. Without the check, the reload's `systemctl restart ataniq-seat.service` would fail with `Unit not found` after `current` moved |
| Switch (seat release) | the health check fails on the seat's socket (`curl ... --unix-socket /run/seat/http.sock ...`) | The release was activated: the result is `rolled-back` or `failed`, as in the rows above. Read `journalctl -u ataniq-seat.service`: a missing key (`--identity`), origin or pin file, or a gate address the drop-in does not allow, stops the seat at its start. Fix it, acknowledge, and pull a release with a higher counter |
| Switch (release with the notifier) | `step 4/9 noaicheck: FAILED` and, run by hand, `HIT incomplete env-file /etc/authority-host/seat-notify/seat-notify.env` | Nothing was changed. The notifier's environment file is missing: write it (see "Deploying the notifier", step 3) and switch to the imported release again from your root session, without `--from` |
| Switch (release with the notifier) | `step 5/9 validate: FAILED: validator-failed: validator 5 of 5, ...` (`test -L /etc/systemd/system/ataniq-seat-notify.service`) | Nothing was changed. The notifier's unit link is missing or is not a link: make it with `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat-notify.service /etc/systemd/system/ataniq-seat-notify.service` and switch to the imported release again without `--from`. The seat's own link is validator 4 of 5 |
| After a switch (release with the notifier) | The switch ended `ok`, but `systemctl status ataniq-seat-notify.service` says `activating (auto-restart)`, there is no `/run/seat-notify/notify.sock`, or `send-test` says the notifier is not reachable | The switch did not see it and did not go back: with `Type=simple` the restart in the reload list succeeds once the process is forked, the health check is the seat's, and `Restart=on-failure` restarts the notifier every 5 seconds without end. Read `journalctl -u ataniq-seat-notify.service`: a missing or unsafe key (`--vapid-key`), a subscriptions file that is not as the command writes it (`--subscriptions`; also one that holds a host `--push-hosts` no longer allows), a user `--seat-user` the host does not know, or a subject that is not a `mailto:` or `https:` value stops it at its start. Fix the file and `systemctl restart ataniq-seat-notify.service`; no new release is needed unless the fix is in the release. Until then there are no notices and nothing else is affected |
| Switch | exit 3 | Another switch holds the lock; wait for it, then run again. Nothing was done |
| Switch | exit 2 | Bad arguments or a root other than `/` without `--allow-exec`; nothing was done |
| Reboot | `ah-switch boot` fails and decisions stay inhibited | The live release is unsigned, or its signer's line was removed from `allowed_signers` (see "The signing key", steps 4 and 5). Pull a newly signed release, or put the line back |
| Firewall | The switch fails at `postcheck` with a `HIT nft` when run by hand | The authority host's ruleset changed. Build a release from a new baseline (see [Filling the allowlists](README.md#filling-the-allowlists)): its unfilled release comes through `sudo ah-fetch --fetch-only ID`, never through your own `sftp` |
| Any | You are not sure what the host holds | `sudo /usr/local/sbin/ah-switch status` changes nothing and says what is live, what is owed and what is to resume |

A release that was imported stays in `releases/` when a later step fails: switch
to it again without `--from` (`ah-switch ID`), or go back with `--rollback-to
previous`. Never copy a folder into `releases/` by hand: the switch refuses it
as `provenance-missing` and it is not a release.
