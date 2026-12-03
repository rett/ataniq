# Outward keys

Outward keys are the keys that act outside the development host (the AI host):
the git remote's push key and the key that signs commits and tags. The owner's
rule for them:

- They live on the owner's laptop, in its ssh-agent, until hardware security
  keys (FIDO2, `ed25519-sk`) replace them; then the private part stays on the
  security key.
- Each is loaded with a confirmation for each use (`ssh-add -c`), a lifetime
  (`-t`) and, for a login key, the hosts it may reach (`-h`). With a FIDO2 key
  the confirmation is the key's touch.
- The agent is forwarded to the development host only for a push or release
  session, never for an everyday one, on a connection of its own
  (`ControlMaster=no`, `ControlPath=none`), and torn down when the step is
  done: `ssh-add -D` on the outward agent, then close the forwarded login.
- A confirmation is accepted only right after the owner started the step
  that causes it; any other prompt is refused and treated as an incident
  (see [which confirmations to accept](#forwarding-the-agent)).
- No private key for the authority host, the git remote or signing lives on the
  development host. Nothing in this repository sets any of it up: these are the
  owner's steps.

There is no deploy key. A release is not pushed to the authority host: the
owner pulls it, in his own session on the authority host, with `ah-fetch`, and
signs it there. **The release signing key lives on the authority host**, in a
root-only folder, behind its passphrase, and nowhere else: not on the laptop,
not in an agent, not on an AI host. The deploy manual says how it is made and
used, and how the authority host fetches (with a read-only key of its own, which
can only read the AI host's export folder; see [the deploy
manual](../deploy/authority-host/DEPLOY.md#the-signing-key)). This page adds
git, the forwarded agent for the push and signing keys, and the cutover from
keys kept anywhere else.

The placeholders: `AI-HOST` is the development host and `git@GIT-HOST` the git
host's ssh login, each named as the laptop's `known_hosts` names it; `OWNER/REPO`
is the repository on the git host; `PUSH-KEY` and `SIGNING-KEY` are key files on
the laptop, and `OLD-KEY` an exposed one; `PRINCIPAL` is the switch policy's
`principal`; `/KNOWN-HOSTS-FILE` is a known-hosts file you keep on the
development host with the git host's key, checked against the fingerprint the
git host publishes.

## The managed desk login

Give the desk its own non-resident SSH credential on each of the owner's
two hardware keys. Keep each handle on the laptop's encrypted disk. Reserve
key 3 for its own account. Use distinct credentials for shell access, git
and signing. For an Ed25519-capable key, run this on the laptop once per
owner key, choosing a different handle file for each:

```sh
ssh-keygen -t ed25519-sk -O verify-required -O application=ssh:ataniq-desk -f DESK-HANDLE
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

Type the hardware-key PIN only at the local SSH prompt for a desk login
you just started. Refuse any unexpected prompt, including one drawn in a
lead pane. The host enforces user verification and touch, accepts only the
configured security-key algorithm and forces the desk program. The desk
account's authorized keys and effective sshd settings are checked by the
owner. See the [desk account kit](../deploy/ai-host/desk/README.md).

## Forwarding the agent

The push and signing keys are used on the development host through the
laptop's agent alone, forwarded for the one session that needs them.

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
   For an alias, set these on an alias of its own that you use only for push
   and release sessions, never on the everyday one:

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
   key, which has no `-h`, signs anything. So accept a confirmation only right
   after you started the step that causes it, one for each login or signature it
   makes: a `git push`, or a signature you asked for. Refuse any other prompt,
   and any prompt beyond that count, and treat it as an incident: something on
   the development host is using the forwarded agent; stop, close the session
   and find out what asked before the next one.

4. **Tear it down** at once when the step is done, instead of waiting for `-t`:
   on the laptop remove every key from the outward agent,

   ```
   SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -D
   ```

   and close the forwarded login (`exit`).

A FIDO2 key (`ed25519-sk`) changes only the confirmation: the file on the laptop
is a handle, the private key stays on the security key, which signs only when
touched, so `-c` is no longer needed. It follows its own minimum: OpenSSH 8.2 or
newer on the laptop (with its FIDO library) and on the server's `sshd`; with
`-h`, every hop still needs 8.9 or newer.

## Git: fetch and push

The repository on the development host fetches through a read-only route and
pushes through the laptop's key. A pushurl splits the two on one remote:

```
git remote set-url origin https://GIT-HOST/OWNER/REPO.git
git remote set-url --push origin ssh://git@GIT-HOST/OWNER/REPO.git
git remote -v
```

- **Fetch** is read-only: anonymous https when the repository is public, or else
  a credential that the git host itself limits to reading this repository
  (a read-only token), so that what the development host holds cannot push. It
  is not an ssh key: no private key for the git remote lives there.
- **Push** uses the push key, loaded on the laptop for the git host only and
  forwarded for the session:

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
  time, to the host key of your known-hosts file alone. `git push` then fails
  without the forwarded agent, and asks on the laptop (or for a touch) with
  it.

## Signing commits and tags

Git signs with ssh keys (`gpg.format ssh`). With the public key given as a
literal, `user.signingkey` names no file: git asks the agent to sign, and the
private part stays in the agent on the laptop.

```
git config gpg.format ssh
git config user.signingkey 'key::ssh-ed25519 AAAA...PUBLIC-KEY signing-key'
git config tag.gpgSign true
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

The key that signs authority-host releases is a different key. It is made on the
authority host, kept there in a root-only folder with its passphrase, and used
there by `ah-fetch` in the owner's own root session, in the namespace
`authority-host-release`; the laptop and its agent never hold it, and it is not
the signing key above. A hardware key may replace it later. A FIDO2 key's public
key literal uses `sk-ssh-ed25519@openssh.com`, and each signature requires a
touch.

## The cutover: from old keys to the laptop's

Loading the laptop's keys does not make an older copy useless: a push key or a
signing key that lived on the development host (or anywhere else an agent
session could read it) still works wherever it is trusted, until that trust is
withdrawn. Such a key is exposed: it is replaced, never moved to the laptop.
Make the cutover once, for both keys, before the first session that uses the
laptop's:

1. **Make new, distinct keypairs on the laptop.** One for each role, made
   fresh there: `ssh-keygen -t ed25519 -f PUSH-KEY` and `ssh-keygen -t ed25519
   -f SIGNING-KEY` (or the `ed25519-sk` forms). Never copy an exposed key to the
   laptop, and never use one keypair for two roles.
2. **List what is trusted now, in every key store.** There are two:
   - the git host: its list of login keys (and deploy keys) for the account
     and the repository, and its list of signing keys;
   - the authority host's release signers: the file the switch policy names
     (`allowed_signers` in `/etc/authority-host/switch-policy.json`, for
     example `/etc/authority-host/allowed_signers`), which `ah-switch`
     verifies every signed release against, for the policy's `principal`
     (see [the switch policy](../deploy/authority-host/README.md#the-switch-policy)):
     `ssh-keygen -lf /etc/authority-host/allowed_signers`. It must hold the
     authority host's own signing key and, until a release the new key signed
     makes it unneeded, an older release key (see [the signing
     key](../deploy/authority-host/DEPLOY.md#the-signing-key), step 6).

   Beside them, the repository's allowed-signers file
   (`gpg.ssh.allowedSignersFile`), if there is one, decides what
   `git verify-commit` and `git verify-tag` accept. An older host may still
   have a deploying account whose `authorized_keys` holds a deploy key: remove
   the account (see [the deploy
   manual](../deploy/authority-host/DEPLOY.md#removing-the-deploying-account-of-an-older-host)).
3. **Check the fingerprints of both keys.** On the laptop,
   `ssh-keygen -lf PUSH-KEY` and `ssh-keygen -lf SIGNING-KEY` (or the `.pub`
   files): two different fingerprints. Each store of step 2 must end up holding
   the new fingerprint where it belongs (the push key as a login key on the git
   host; the signing key as a signing key only on the git host and in the
   repository's allowed-signers file) and no other outward key. The release
   signers file holds the authority host's key, never one of these.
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

   Then delete the old private keys where they lived: on the development
   host no file of `~/.ssh` (or elsewhere) holds a private key for the git
   host, the authority host or signing.
5. **Check what remains usable once the laptop's keys are loaded.** In a
   forwarded session, `ssh-add -l` lists only the laptop's keys, each with its
   laptop fingerprint. Without the agent (`env -u SSH_AUTH_SOCK`), a push
   fails with `Permission denied (publickey)`; an old key, tried by name
   (`ssh -o IdentitiesOnly=yes -o IdentityAgent=none -i OLD-KEY git@GIT-HOST`
   from wherever a copy may remain), is refused by the git host. For
   signatures, check the old key's rejection and the new key's acceptance in
   each verifier:
   - **The release verifier**, from your root session on the authority host,
     with the command `ah-switch` runs:

     ```
     ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I PRINCIPAL -n authority-host-release -s SHA256SUMS.sig < SHA256SUMS
     ```

     The sums and signature of the last release an old key signed must now
     fail (`Could not verify signature`); a file you signed on the authority
     host with its own key
     (`ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release FILE`,
     then the same command with `-s FILE.sig < FILE`) must pass with
     `Good "authority-host-release" signature for PRINCIPAL`.
   - **Git:** a commit or tag signed with the old key does not verify
     (`git verify-commit`, `git verify-tag`), whatever its recorded date, and
     a new tag signed with the new key does.

   What remains usable is the laptop's keys, through the forwarded agent,
   within their `-h` limits, one confirmation at a time.

## Branch and tag protection

Branch and tag protection on the git host is the owner's setting, not this
repository's: no force push and no deletion of `master` and `develop`, and no
moving or deleting a release tag. It bounds what a confirmed push can change.
Nothing here sets it or checks it.
