# Outward keys

Outward keys are the keys that act outside the AI host: the git remote's push
key, and the key that signs commits and tags. The owner's rule for them:

- They live on the owner's laptop, in its ssh-agent, until hardware security
  keys (FIDO2, `ed25519-sk`) replace them; then the private part stays on the
  security key.
- Each is loaded with a confirmation for each use (`ssh-add -c`), a lifetime
  (`-t`) and, for a login key, the hosts it may reach (`-h`). With a FIDO2 key
  the confirmation is the key's touch.
- The agent is forwarded to the AI host only for a push or release session,
  never for an everyday one, on a connection of its own (`ControlMaster=no`,
  `ControlPath=none`), and torn down when the step is done: `ssh-add -D` on the
  outward agent, then close the forwarded login.
- A confirmation is accepted only right after the owner started the step
  that causes it; any other prompt is refused and treated as an incident
  (see [forwarding the agent](#forwarding-the-agent-for-a-push)).
- No private key for the git remote or for signing lives on the AI host.
  Nothing in this repository sets any of it up: these are the owner's steps.

The authority host is not served by these keys. Releases reach it by pull: the
owner runs `ah-fetch` in his own session on the authority host, which fetches
the release from the AI host with a read-only key of its own, in a systemd
sandbox that has no account, and has the owner sign it there. So there is no deploy key, and the laptop holds no key of a
deploy or release role: the release signing key lives on the authority host, in
a root-only folder, behind a passphrase (see [the deploy
manual](../deploy/authority-host/DEPLOY.md#the-signing-key)), and the pull's
read-only key never leaves the authority host. This page covers git, the
forwarding of the agent for a push, and the cutover from keys kept anywhere
else.

The placeholders: `AI-HOST` is the AI host and `git@GIT-HOST` the git host's
ssh login, each named as the laptop's `known_hosts` names it; `OWNER/REPO` is
the repository on the git host; `PUSH-KEY` and `SIGNING-KEY` are key files on
the laptop, and `OLD-KEY` an exposed one; `PRINCIPAL` is the switch policy's
`principal`, and `AUTH-ADDR` the authority host's address as the AI host sees
it; `/KNOWN-HOSTS-FILE` is a known-hosts file you keep on the AI host
with the git host's key, checked against the fingerprint the git host
publishes.

## Git: fetch and push

The repository on the AI host fetches through a read-only route and pushes
through the laptop's key. A pushurl splits the two on one remote:

```
git remote set-url origin https://GIT-HOST/OWNER/REPO.git
git remote set-url --push origin ssh://git@GIT-HOST/OWNER/REPO.git
git remote -v
```

- **Fetch** is read-only: anonymous https when the repository is public, or else
  a credential that the git host itself limits to reading this repository
  (a read-only token), so that what the AI host holds cannot push. It
  is not an ssh key: no private key for the git remote lives there.
- **Push** uses the push key, loaded on the laptop for the git host only and
  forwarded for the session:

  ```
  ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY
  ```

  To keep ssh from using anything of the AI host but the forwarded agent, push
  with these options, in the repository's own configuration (one line):

  ```
  git config core.sshCommand 'ssh -F /dev/null -o BatchMode=yes -o IdentityFile=none -o IdentitiesOnly=no -o IdentityAgent=SSH_AUTH_SOCK -o PreferredAuthentications=publickey -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -o GSSAPIAuthentication=no -o HostbasedAuthentication=no -o PKCS11Provider=none -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=/KNOWN-HOSTS-FILE'
  ```

  No ssh configuration file is read (`-F /dev/null`), so no `IdentityFile`,
  `IdentityAgent` or `ProxyJump` of yours applies; only the agent of
  `SSH_AUTH_SOCK` signs, only with a public key, never asking on the
  AI host's terminal (`BatchMode=yes`), over a new connection each
  time, to the host key of your known-hosts file alone. `git push` then fails
  without the forwarded agent, and asks on the laptop (or for a touch) with
  it.

## Forwarding the agent for a push

A destination constraint (`-h`) needs OpenSSH 8.9 or newer at both ends of every
hop, client and server: the laptop's `ssh` and `ssh-agent`, the AI host's `sshd`
(which receives the forwarded agent) and its `ssh` (which tells the agent which
host it logs in to), and the git host's `sshd` (which proves to the agent which
host it is). Check each with `ssh -V`, and on the hosts with `sshd -V` (or the
package version); with an older one anywhere the agent refuses the key, or the
constraint is not enforced there, so do not push until all of them are 8.9 or
newer. `-c` needs an askpass program on the laptop (`SSH_ASKPASS`); without one
every use is refused. `-h` looks both hosts up in the laptop's `known_hosts`, so
both must be there.

Forward only an agent whose keys all carry `-h` (the signing key aside, see
below): a key added without it is usable from the AI host to anywhere. A second
agent on the laptop for these sessions keeps the everyday keys out of it:

```
ssh-agent -a ~/.ssh/outward-agent.sock
SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY
```

Forward it for the push session only, never for an everyday one, on a
connection of its own:

```
ssh -o ControlMaster=no -o ControlPath=none -o ForwardAgent=~/.ssh/outward-agent.sock AI-HOST
```

`ControlMaster=no` and `ControlPath=none` keep this login off any shared
connection of your ssh configuration: a login that reuses an existing master
connection gets that master's forwarded agent (often none, or the everyday one),
not the one named here. With a single agent that holds nothing but such keys,
`ssh -o ControlMaster=no -o ControlPath=none -A AI-HOST` does the same. For an
alias, set these on an alias of its own that you use only for push and release
sessions, never on the everyday one:

```
Host ai-outward
    HostName AI-HOST
    ForwardAgent ~/.ssh/outward-agent.sock
    ControlMaster no
    ControlPath none
```

In that session `ssh-add -l` lists the key.

**Which confirmations to accept.** While the agent is forwarded, any process of
your account on the AI host can ask it to sign, every agent session included;
within the `-h` limits that is a login, and the signing key, which has no `-h`,
signs anything. So accept a confirmation only right after you started the step
that causes it, one for each login it makes: a `git push`, or a signature you
asked for. Refuse any other prompt, and any prompt beyond that count, and treat
it as an incident: something on the AI host is using the forwarded agent; stop,
close the session and find out what asked before the next one. When the step is
done, tear the forwarding down at once instead of waiting for `-t`: on the laptop
remove every key from the outward agent,

```
SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -D
```

and close the forwarded login (`exit`).

A FIDO2 key (`ed25519-sk`) changes only the confirmation, which becomes a touch.
The file on the laptop is then a handle; the private key stays on the security
key, which signs only when touched, so `-c` is no longer needed. It follows its
own minimum: OpenSSH 8.2 or newer on the laptop (with its FIDO library) and on
the git host's `sshd`; with `-h`, every hop still needs OpenSSH 8.9 or newer,
client and server.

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

This key does not sign authority-host releases. A release is signed on the
authority host, by the owner, with the key that lives there (see [the deploy
manual](../deploy/authority-host/DEPLOY.md#the-signing-key)); the signers file
there names that key, restricted to the namespace `authority-host-release`, and
no key of the laptop is in it.

A FIDO2 hardware key is the stronger option for a later upgrade. Its public
key literal uses `sk-ssh-ed25519@openssh.com` and each signature requires a touch.

## The cutover: from old keys to the laptop's

Loading the laptop's keys does not make an older copy useless: a push key or a
signing key that lived on the AI host (or anywhere else an agent session could
read it) still works wherever it is trusted, until that trust is withdrawn. Such
a key is exposed: it is replaced, never moved to the laptop. A host set up under
an older version of the deploy manual also trusts a deploy key and, in its
release signers file, a signing key that was kept off the host. Make the cutover
once, for both keys, before the first session that uses the laptop's, and
remove the old deploy path of the host (see [removing the deploying
account](../deploy/authority-host/DEPLOY.md#removing-the-deploying-account-of-an-older-host)):

1. **Make new, distinct keypairs on the laptop.** One for each role, made
   fresh there: `ssh-keygen -t ed25519 -f PUSH-KEY` and `ssh-keygen -t ed25519
   -f SIGNING-KEY` (or the `ed25519-sk` forms). Never copy an exposed key to the
   laptop, and never use one keypair for two roles.
2. **List what is trusted now, in every key store.** There are three:
   - the git host: its list of login keys (and the repository's deploy keys, if
     any) for the account and the repository, and its list of signing keys;
   - the authority host's release signers: the file the switch policy names
     (`allowed_signers` in `/etc/authority-host/switch-policy.json`, for
     example `/etc/authority-host/allowed_signers`), which `ah-switch`
     verifies every signed release against, for the policy's `principal`
     (see [the switch policy](../deploy/authority-host/README.md#the-switch-policy)):
     `awk '$1 == "release-signer" {print $3, $4}' /etc/authority-host/allowed_signers | ssh-keygen -lf -`
     (`ssh-keygen -lf` cannot read the file itself: its lines carry a principal
     and `namespaces=`; the awk hands it only the type and the key). It holds one key
     for the principal, the authority host's own release key;
   - the AI host's pin of the key that signs managed activation records, where
     the AI host has one: it holds the same public key, restricted by
     `namespaces=` to that record's own namespace, so a release signature can
     never pass as an activation, or the other way round.

   Beside them, the repository's allowed-signers file
   (`gpg.ssh.allowedSignersFile`), if there is one, decides what
   `git verify-commit` and `git verify-tag` accept.
3. **Check the fingerprints.** On the laptop, `ssh-keygen -lf PUSH-KEY` and
   `ssh-keygen -lf SIGNING-KEY` (or the `.pub` files): two different
   fingerprints. Each store of step 2 must end up holding the right one where it
   belongs (the push key as a login key on the git host; the signing key as a
   signing key only on the git host and in the repository's allowed-signers
   file; in the release signers file, only the key made on the authority host,
   never one of the laptop's) and no other outward key.
4. **Withdraw the old trust.** Remove every old key from those stores: the
   old push key from the git host's login and deploy keys, the old signing key
   from the git host's signing keys, and, in the release signers file, every
   line but the authority host's own key. A signing key the host trusted
   earlier leaves only when `previous` does not need it (see "A host that
   trusts an older signing key" in the deploy manual). The release signers
   file is written as root, as a new file renamed over the old one; it stays
   root's and not writable by group or others, with every folder above it, or
   `ah-switch` refuses it. For git:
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

   Then delete the old private keys where they lived: on the AI host no file of
   `~/.ssh` (or elsewhere) holds a private key for the git host or for signing,
   and none for the authority host.
5. **Check what remains usable once the laptop's keys are loaded.** In a
   forwarded session, `ssh-add -l` lists only the laptop's keys, each with its
   laptop fingerprint. Without the agent (`env -u SSH_AUTH_SOCK`), a push
   fails with `Permission denied (publickey)`; an old key, tried by name
   (`ssh -o IdentitiesOnly=yes -o IdentityAgent=none -i OLD-KEY git@GIT-HOST`
   from wherever a copy may remain), is refused by the git host. The authority
   host takes no login from an AI host at all: from the AI host,
   `ssh -o ConnectTimeout=5 -o BatchMode=yes AUTH-ADDR true` must end with a
   timeout or `Connection refused`, never `Permission denied`. For
   signatures, check the old key's rejection and the new key's acceptance in
   each verifier:
   - **The release verifier**, from your root session on the authority host,
     with the command `ah-switch` runs:

     ```
     ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I PRINCIPAL -n authority-host-release -s SHA256SUMS.sig < SHA256SUMS
     ```

     The sums and signature of the last release the old key signed must now
     fail (`Could not verify signature`); the signature `ah-fetch` made with
     the authority host's own key on the release that is live (the files of
     `/opt/authority-host/current`) must pass with `Good
     "authority-host-release" signature for PRINCIPAL`.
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
