# Outward keys

Of the three FIDO2 security keys, key 1 is the owner's daily key and key 2
is their backup. Both carry the same roles, each with its own key pairs.
Key 3 is for tests only. It is never trusted as the owner and never listed
in any owner store.

| Role | Key 1 | Key 2 | Key 3 | Where trusted |
| --- | --- | --- | --- | --- |
| Git push | Touch | Touch | No | Git host's login keys |
| qargi signs release tags, release files and the owner-trust bootstrap commit | PIN + touch | PIN + touch | No | `/etc/qargi/owner_signers` |
| Signing commits by hand (optional) | PIN + touch | PIN + touch | No | Git host's signing keys and repository's allowed-signers file with `namespaces="git"` |
| Managed desk login | PIN + touch | PIN + touch | test account only | Desk account's authorized keys on the AI host |

Give each SSH role a separate resident credential (`-O resident`) with its
own `-O application=ssh:NAME`. Use `-O verify-required` for qargi's owner
credential, optional commit signing and the desk login. Other SSH uses, including
push, require touch only. Never use `no-touch-required`.

The private part stays on the security key. On a new laptop, `ssh-keygen -K`
reads back the resident handles and requires the PIN. Anyone holding a key
and its handle file can use a touch-only credential. Guard the keys and
their handle files wherever they live.

The phone passkey stays paired at the seat as the recovery factor. If both
owner keys are lost, the owner follows a written drill to re-enrol their
replacements. There is no standing recovery key.

For the owner's own pushes and commit signatures on the development host
(the AI host), use the laptop's ssh-agent. Below, 'the laptop's keys' means
the push and signing handle files on the laptop.

- Load each with a confirmation for each use (`ssh-add -c`), a lifetime
  (`-t`) and, for a login key, the hosts it may reach (`-h`).
- The agent is forwarded to the development host only for a push session,
  or one that signs commits, never for an everyday one, on a connection of its own
  (`ControlMaster=no`, `ControlPath=none`), and torn down when the step is
  done: `ssh-add -D` on the outward agent, then close the forwarded login.
- A confirmation is accepted only right after the owner started the step
  that causes it; any other prompt is refused and treated as an incident
  (see [which confirmations to accept](#forwarding-the-agent)).
- No private key for the authority host or for signing lives on the AI host.
  The only git-remote keys there are the per-repository deploy keys. The private
  key of a [GitHub App](push-request.md#the-github-app) may lie there too. It
  makes tokens for the repositories on which the App is installed, here one.

The owner pulls each authority-host release with `ah-fetch` in their own
session on the authority host and signs it there. **The release signing key
lives on the authority host**, in a root-only folder, behind its passphrase,
and nowhere else: not on the laptop, not in an agent, not on an AI host. The
[deploy manual](../deploy/authority-host/DEPLOY.md#the-signing-key) covers
this key and the authority host's separate fetch key, which can only read
the AI host's export folder.

## How qargi signs releases

qargi signs release tags, release files and the owner-trust bootstrap commit
with the owner's resident `ssh:qargi-owner` credential, through
`ssh-keygen -Y sign` and never through an agent. Each signature requires
PIN plus touch. qargi verifies release tags against `/etc/qargi/owner_signers`
in the `git` namespace.

qargi's owner-keys guide says where the signature is made and how
the signed file reaches qargi; this page does not repeat it.

## Placeholders

- `AI-HOST` is the development host and `git@GIT-HOST` the git host's ssh
  login. Use the names in the laptop's `known_hosts`.
- `OWNER/REPO` is the repository on the git host.
- `PUSH-ACCOUNT` is the account that uses the [deploy key](#git-fetch-and-push).
- `PUSH-KEY` and `SIGNING-KEY` are handle files on the laptop.
- `OLD-KEY` is an exposed key.
- `PRINCIPAL` is the switch policy's `principal`.
- `/KNOWN-HOSTS-FILE` is a known-hosts file on the development host with the
  git host's key, checked against the fingerprint the git host publishes.

## The managed desk login

Give the desk its own resident SSH credential on each owner key, separate
from shell access, Git push and signing. Run this on the laptop once per
Ed25519-capable owner key, choosing a different handle file for each on
the laptop's encrypted disk.

```sh
ssh-keygen -t ed25519-sk -O resident -O verify-required -O application=ssh:ataniq-desk -f DESK-HANDLE
```

Use a dedicated SSH alias with a fresh connection for every desk login.
Replace the host, account and handle paths below with the values you
verified for the desk. Verify the host key before the first login.

```sshconfig
Host managed-desk
    HostName AI-HOST
    User DESK-ACCOUNT
    IdentityFile /PATH/TO/DESK-HANDLE-1
    IdentityFile /PATH/TO/DESK-HANDLE-2
    IdentitiesOnly yes
    IdentityAgent none
    ControlMaster no
    ControlPath none
    ForwardAgent no
    ForwardX11 no
    ClearAllForwardings yes
    StrictHostKeyChecking yes
    RequestTTY yes
```

For a desk login you just started, type the hardware-key PIN only at the
local SSH prompt. Refuse any unexpected prompt, including one drawn in a
lead pane. The host enforces user verification and touch, accepts only the
configured security-key algorithm and forces the desk program. The owner
uses the [desk account kit](../deploy/ai-host/desk/README.md) to check
`verify-required` on the desk keys and in the effective sshd settings.
Key 3's test desk account is covered by the desk kit.

## Forwarding the agent

The owner's push and commit signing keys are used on the development host
through the laptop's agent alone, forwarded for the one session that needs them.

1. **Load the keys into an agent of their own** on the laptop, with a
   confirmation for each use (`-c`) and a lifetime (`-t`). A second agent for
   these sessions keeps the everyday keys out of the forwarded one:

   ```
   ssh-agent -a ~/.ssh/outward-agent.sock
   SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY
   ```

   `-c` needs an askpass program on the laptop (`SSH_ASKPASS`); without one every
   use is refused. `-h` looks both hosts up in the laptop's `known_hosts`, so
   both must be there. A destination constraint (`-h`) needs OpenSSH 8.9 or
   newer at both ends of every hop, client and server: the laptop's `ssh` and
   `ssh-agent`, the development host's `sshd` (which receives the forwarded
   agent) and its `ssh` (which tells the agent which host it logs in to), and the
   git host's `sshd` (which proves to the agent which host it is). Check each
   with `ssh -V`; with an older one anywhere the agent refuses the key, or the
   constraint is not enforced there, so do not push until all of them are 8.9 or
   newer. Forward only an agent whose login keys all carry `-h` (the signing key
   aside, see below): a key added without it is usable from the development host
   to anywhere.

2. **Forward it for that session only**, on a connection of its own:

   ```
   ssh -o ControlMaster=no -o ControlPath=none -o ForwardAgent=~/.ssh/outward-agent.sock AI-HOST
   ```

   `ControlMaster=no` and `ControlPath=none` keep this login off any shared
   connection of your ssh configuration: a login that reuses an existing master
   connection gets that master's forwarded agent (often none, or the everyday
   one), not the one named here. With a single agent that holds nothing but such
   keys, `ssh -o ControlMaster=no -o ControlPath=none -A AI-HOST` does the same.
   Reserve this alias for pushing or signing commits. Keep these settings
   off the everyday alias.

   ```
   Host ai-outward
       HostName AI-HOST
       ForwardAgent ~/.ssh/outward-agent.sock
       ControlMaster no
       ControlPath none
   ```

   In that session `ssh-add -l` lists the keys.

3. **Which confirmations to accept.** While the agent is forwarded, any process
   of your account on the development host can ask it to sign, every agent
   session included; within the `-h` limits that is a login, and the signing
   key, which has no `-h`, signs anything. Accept prompts only immediately
   after you start the corresponding step.

   - Accept one agent confirmation per login for a `git push` or per
     signature you requested.
   - In a forwarded session, the laptop's askpass program may also prompt
     for the PIN of the commit- and tag-signing credential (`verify-required`).
     Enter it only for the signature you just requested. qargi's release
     signatures never go through the forwarded agent.

   Refuse any extra or unexpected prompt and treat it as an incident. Stop,
   close the session and find out what asked before the next one.

4. **Tear it down** at once when the step is done, instead of waiting for `-t`:
   on the laptop remove every key from the outward agent,

   ```
   SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -D
   ```

   and close the forwarded login (`exit`).

The agent's `-c` confirmation is separate from the security key's touch and
any required PIN. Use OpenSSH 8.2 or newer for security keys, and 8.4 or newer
for `verify-required` (on the laptop and on the desk's sshd). The laptop
needs its FIDO library. With `-h`, every hop still needs 8.9 or newer.

## Git: fetch and push

For pushes from the AI host to GitHub, prefer a
[GitHub App](push-request.md#the-github-app) installed on that repository
alone. It is an actor of its own, so the [rulesets](#branch-and-tag-protection)
on `master` and on tags hold it even when the owner may bypass them. The push
program uses only an App. Keep the hosting CLI's login on the AI host limited
to read-only scopes.

Where there is no App, give each repository one deploy key with write access to
that repository alone. GitHub counts a deploy key as the person who added it: a
ruleset which that person may bypass does not hold the key.

Keep the deploy key in the pushing account's `~/.ssh`, owned by `PUSH-ACCOUNT`
with mode `0600`. Managed lead accounts and every other service account
must be unable to read it. Use its own ssh alias or remote, never the owner's
hardened checkout, whose `core.sshCommand` sets `IdentityFile=none`.

Managed leads hold no push credential at all. An authority-side relay is
planned for publishing their work.

For the owner's own checkout on the AI host, a pushurl separates read-only
fetches from pushes through the forwarded agent.

```
git remote set-url origin https://GIT-HOST/OWNER/REPO.git
git remote set-url --push origin ssh://git@GIT-HOST/OWNER/REPO.git
git remote -v
```

- **Fetch** is read-only: anonymous https when the repository is public, or else
  a credential that the git host itself limits to reading this repository
  (a read-only token).
- **Push** uses the owner's push key, loaded on the laptop for the git host
  only and forwarded for the session.

  ```
  ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY
  ```

  To keep ssh from using anything of the development host but the forwarded
  agent, push with these options, in the repository's own configuration (one
  line):

  ```
  git config core.sshCommand 'ssh -F /dev/null -o BatchMode=yes -o IdentityFile=none -o IdentitiesOnly=no -o IdentityAgent=SSH_AUTH_SOCK -o PreferredAuthentications=publickey -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -o GSSAPIAuthentication=no -o HostbasedAuthentication=no -o PKCS11Provider=none -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=/KNOWN-HOSTS-FILE'
  ```

  No ssh configuration file is read (`-F /dev/null`), so no `IdentityFile`,
  `IdentityAgent` or `ProxyJump` of yours applies; only the agent of
  `SSH_AUTH_SOCK` signs, only with a public key, never asking on the
  development host's terminal (`BatchMode=yes`), over a new connection each
  time, to the host key of your known-hosts file alone. In this checkout
  `git push` fails without the forwarded agent. With it, confirm on the
  laptop and touch the key. Push needs no PIN.

## Signing commits

Signing commits by hand is optional. If you do, use a separate
`ssh:ataniq-sign` credential with PIN plus touch. Git's verifier does not
check the PIN flag. The credential's `verify-required` setting enforces it.
[qargi signs release tags](#how-qargi-signs-releases), not Git.

Give Git the signing credential's public key as a literal so
`user.signingkey` names no file. Git asks the forwarded agent to sign and
the private part stays on the security key.

```
git config gpg.format ssh
git config user.signingkey 'key::sk-ssh-ed25519@openssh.com AAAA...PUBLIC-KEY signing-key'
```

Load the signing key with a confirmation and a lifetime, but without `-h`: the
agent uses a key with `-h` only to log in, and refuses it for any other
signature.

```
ssh-add -c -t 30m SIGNING-KEY
```

So it is the one key in the forwarded agent without `-h`, and no host takes it
as a login key: keep it out of every `authorized_keys` and off the git host's
list of login keys (register it there as a signing key only).

Every allowed-signers line must carry a namespace option. Use
`namespaces="git"` in a repository's allowed-signers file,
`namespaces="git,qargi-release-file/1"` in `/etc/qargi/owner_signers` and
`namespaces="authority-host-release"` in the authority host's release signers file.

The key that signs authority-host releases is a different key. It is made on the
authority host, kept there in a root-only folder with its passphrase, and used
there by `ah-fetch` in the owner's own root session, in the namespace
`authority-host-release`. The planned replacement is release approval on
the owner's phone. On a page served by the authority host, the owner would
use WebAuthn with the security key over NFC. This needs an NFC trial and
its own design. Until then the passphrase-protected key stays in use.
There is no planned switch to an SSH security key for authority-host releases.

For now the owner signs the five render-broker owner records with a software
`ssh-ed25519` key, the only type `/etc/ataniq/render-signers` accepts.
See the [render-broker guide](render-broker.md) for the five namespaces.

## The cutover for both roles on each owner key

Loading the laptop's keys does not revoke the owner's old keys. A personal
push or signing key that lived on the development host (or anywhere an agent
session could read it) still works wherever it is trusted, until that trust is
withdrawn. Such a key is exposed: it is replaced, never moved to the laptop.
Make the cutover once for both roles on each owner key before the first
session that uses the laptop's keys. Replace the push key and, if you sign
commits by hand, the commit signing key. Revoke exposed keys even if you
stop signing commits.

1. **Make new, distinct keypairs on each owner key.** Run these commands on
   the laptop for key 1 and again for key 2, choosing fresh handle files
   each time. Never copy an exposed key to the laptop, and never use one
   keypair for two roles. Run the second command only for commit signing.

   ```sh
   ssh-keygen -t ed25519-sk -O resident -O application=ssh:ataniq-push -f PUSH-KEY
   ssh-keygen -t ed25519-sk -O resident -O verify-required -O application=ssh:ataniq-sign -f SIGNING-KEY
   ```
2. **List what is trusted now, in every key store.**
   - the git host: its list of login keys (and deploy keys) for the account
     and the repository, and its list of signing keys
   - the repository's allowed-signers file (`gpg.ssh.allowedSignersFile`),
     if there is one, for `git verify-commit` and `git verify-tag`
   - qargi's `/etc/qargi/owner_signers` for release tags, release files and
     the owner-trust bootstrap commit
   - the authority host's release signers: the file the switch policy names
     (`allowed_signers` in `/etc/authority-host/switch-policy.json`, for
     example `/etc/authority-host/allowed_signers`), which `ah-switch`
     verifies every signed release against, for the policy's `principal`
     (see [the switch policy](../deploy/authority-host/README.md#the-switch-policy)):
     `ssh-keygen -lf /etc/authority-host/allowed_signers`. It must hold the
     authority host's own signing key and, until a release the new key signed
     makes it unneeded, an older release key (see [the signing
     key](../deploy/authority-host/DEPLOY.md#the-signing-key), step 6).

   On an older authority host, remove the old deploying account and its
   key (see [the deploy manual](../deploy/authority-host/DEPLOY.md#removing-the-deploying-account-of-an-older-host)).
   On the git host, add a new [deploy key](#git-fetch-and-push) for each
   repository the AI host pushes to. Never reuse the old account's key.
3. **Check the fingerprints for both roles on each owner key.** Run
   `ssh-keygen -lf PUSH-KEY` and, for commit signing, `ssh-keygen -lf SIGNING-KEY`
   (or use the `.pub` files). With both roles, expect two different
   fingerprints. Register each push key as a login key on the git host
   and each commit signing key only as a signing key on the git host and
   in the repository's allowed-signers file. The authority host's release
   signers file holds the authority host's key, never one of these.
   Check qargi's owner credentials separately with its owner-keys guide.
4. **Withdraw the old trust.** Remove every old key from those stores: the
   old push key from the git host's login and deploy keys, the old signing key
   from the git host's signing keys, and, in the release signers file, the line
   of an older release key, once a release signed by the authority host's key is
   live and neither `current` nor `previous` needs it (written as a new file
   and renamed over the old one, as root; it stays root's and not writable by
   group or others, with every folder above it, or `ah-switch` refuses it). For
   git:
   - **Current trust:** revoke the old signing key. List its public key in a
     revocation file (`git config gpg.ssh.revocationFile FILE`, a file of
     public keys or an `ssh-keygen -k` key revocation list) and take it out
     of the allowed-signers file: git then refuses every signature it made,
     whatever date the signature claims.
   - **Archival verification:** before you revoke it, record the object ids
     of the commits and tags it signed that you keep (at least each release
     tag and its commit, `git rev-parse TAG TAG^{commit}`), on a machine
     agents do not use. Later, history is checked against that record: an
     object id fixes the content and all the history below it.
   - Do not rely on `valid-before` in the allowed-signers file: git compares
     it with the signing time recorded in the object, which whoever holds the
     key writes, so it cannot tell when a signature was really made.

   Then delete the old private keys where they lived. Check that no file in
   `~/.ssh` or elsewhere on the AI host holds a private key for the git host,
   the authority host or signing, except the per-repository deploy keys.
   The key of a GitHub App may stay in the one file that the push program's
   settings name.
5. **Check what remains usable once the laptop's keys are loaded.**
   `ssh-add -l` lists only the forwarded keys, each with its laptop fingerprint.
   In the owner's checkout, a push without the agent (`env -u SSH_AUTH_SOCK`)
   fails with `Permission denied (publickey)`. An old key, tried by name
   (`ssh -o IdentitiesOnly=yes -o IdentityAgent=none -i OLD-KEY git@GIT-HOST`
   from wherever a copy may remain), is refused by the git host. For
   signatures, check the old key's rejection and the new key's acceptance in
   each verifier:
   - **The authority-host release verifier** runs in your root session on
     the authority host. Use the same command as `ah-switch`.

     ```
     ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I PRINCIPAL -n authority-host-release -s SHA256SUMS.sig < SHA256SUMS
     ```

     The sums and signature of the last release an old key signed must now
     fail (`Could not verify signature`); a file you signed on the authority
     host with its own key
     (`ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release FILE`,
     then the same command with `-s FILE.sig < FILE`) must pass with
     `Good "authority-host-release" signature for PRINCIPAL`.
   - **Git** rejects a commit or tag signed with the old key
     (`git verify-commit`, `git verify-tag`), whatever its recorded date.
     If you sign commits by hand, check that `git verify-commit` accepts a
     new commit signed with the new key.
   - **For release tags and release files**, use qargi's own release verifier
     with `/etc/qargi/owner_signers`.

   For the owner's pushes and commit signatures, only the laptop's keys
   remain usable through the forwarded agent, one confirmation at a time.
   The push key stays within its `-h` limits.

## Branch and tag protection

Branch and tag protection on the git host is the owner's setting. Apply
rulesets to `master` and to tags. Only the owner may bypass them. A GitHub App
gets no bypass, so with it the AI host can push only to other branches, and
cannot create or move tags. A write-enabled deploy key that the owner added gets
past every ruleset that the owner may bypass. The rulesets hold such a key only
when nobody may bypass them, the owner included. Forbid force pushes
and deletion on `master` and `develop`, and moving or deleting release tags.
Push `develop` only after merging a finished feature, release or applicable
hotfix into it, as the [contributing guide](../CONTRIBUTING.md#branches)
describes. If a release branch is open, merge the hotfix into that branch
instead. Never use a ruleset bypass for `develop`. Nothing here sets or
checks these protections.
