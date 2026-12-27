# Managed provisioning: the root-written files of a managed lead

This guide describes the files root writes on a host for one managed lead, and
the package that holds their format and the rule by which they are read,
`internal/managedprovision`. The dev launch build composes `run --managed` on
the scratch machine only; its daemon reads these files to plan a start card
(below), besides the canary
provisioning's folder code. The files are written by an operator (the
steps below), and the later work that reads them (the holder, the starter and
the prepare mode of `ataniq-probe`) is separate.

For a refused dev launch, look in the holder unit's journal for
`ataniq-holder: dev: the workload said: `. When the first terminal line is a
managed-start refusal, the holder reports the probe's recognized code, step
or reason from its first 240 bytes and omits private paths and unknown text.
The holder sends this extra line once. If the journal cannot accept it
immediately, the holder exits with its usual refusal status. When the holder
releases a start, it clears the captured line before sending the release frame on the gate.

## The files

Two folders are fields of the host layout (`internal/hostlayout`), in both
tables. Every code path takes them from the layout; none is fixed in the
package.

| Layout field | Release | Dev launch build |
|---|---|---|
| `SandboxInputs` | `/etc/ataniq/sandbox-inputs` | `/etc/ataniq-devlaunch/sandbox-inputs` |
| `AgentsDir` | `/usr/lib/ataniq-agents` | `/usr/lib/ataniq-devlaunch-agents` |

`SandboxInputs` lies under the configuration folder. `AgentsDir` is outside the
trust root: it is never the library folder or below it, in either table, and the
dev value is not the dev library folder whose names the dev launch mode pins.

For a project `P` (a valid project name, one per host in stage 1), root writes:

| Path | Owner and mode | Holds | Read by |
|---|---|---|---|
| `SandboxInputs/P/lead.json` | root, 0644 | the managed inputs file, below | the holder and the starter, each by itself, and the dev launch build's daemon |
| `SandboxInputs/P/lead.lock` | root, the project's workload group, 0640, empty | nothing: it is the object of the workspace lock | the starter and the prepare mode open it read-only and lock it |
| `SandboxInputs/P/lead.provisioned` | root, 0644, empty | nothing: the stamp, written when the workspace is prepared | the starter requires it; the prepare mode refuses when it exists |
| `SandboxInputs/P/lead.d/` | root, folders 0755, files 0644 | the role's root-written sources: managed settings, skills, instruction file, git identity folder, git info folder (optional), assignment and projection folders, seccomp file | both; bound read-only |
| `AgentsDir/NAME/...` | root, folders 0755, files 0555 or 0444 | agent installs and the Qargi install | the workload user (bound read-only) and the holder (hash) |

Every folder on the way to these files is owned by root and not writable by
group or others.

The dev remove kit leaves one more file there as its last write, the empty mark
`SandboxInputs/P/lead.removed` (root, 0644): the daemon takes the project as
removed while the mark is there and `lead.json` is not, so a project provisioned
again under the same name is not removed although its old mark may still be there.

**These files are public on the host**, except that only the project's workload
group can open the lock. Every local account can read the others, another
project's workload user included. So they hold nothing confidential: no token,
no key, no private instruction.

**Stage 1 is lead roles only.** There is one file per `P/lead`, and the layout
role in the file is `lead`. A coordinator has no inputs file yet. Project names
are unique on a host: the inputs, the lock, the stamp and the sources are per
host, not per instance.

## The managed inputs file

One JSON object in a canonical form, at most 64 KiB (65536 bytes) with its final
line feed. The form is compact, the members are in this order, and exactly one
LF follows the object:

| Member | Content |
|---|---|
| `version` | the number `1`, `2` (the file has `card`) or `3` (it has `card` and `skills`) |
| `project`, `layout_role`, `workspace` | the file's key (`layout_role` is `lead`), and the project's absolute, clean workspace folder, not `/` |
| `inputs` | the sandbox inputs object, version 1, with `"canary":false`, kept as the exact bytes: the package checks only that it is a compact JSON object, and the start sequence decodes and judges it |
| `agent` | `argv` (1 to 64 entries, the first an absolute clean path: the agent's image inside the sandbox), `host_path` (the agent file on the host, an absolute clean path), `sha256` (64 lower-case hex digits) and `env` (at most 64 entries of `NAME=VALUE`, each at most 128 bytes, a name of upper-case letters, digits and underscores that does not start with a digit, once only) |
| `profile_digest` | 64 lower-case hex digits: the pinned profile digest |
| `card` | versions 2 and 3, after `profile_digest`: root's words for a lead's start card, below; a `card` (even `null`) in a version 1 file is refused, and a version 2 or 3 file needs every member of it |
| `skills` | version 3 only, last: the pins of the lead's skills and instruction file. It holds `manifest_path`, `manifest_sha256`, `instruction_sha256` and `packs`, a list sorted by name in which each pack has `name`, `sha256`, `files`, `exec` and, if given, `qargi_approval`. A `skills` in a version 1 or 2 file is refused |

Every string outside `inputs` is printable ASCII without `"`, `\`, `<`, `>` or
`&`, so the canonical form needs no escape. The decoder is strict: an unknown,
repeated, mis-cased or missing member, a `null`, a wrong type, another version,
trailing data and any byte form other than the canonical one is refused. So one
content has one byte form, and one digest: the SHA-256 of the file's bytes is
what the holder sends and the starter compares. The golden
`internal/managedprovision/testdata/inputs.golden` is the file of a sample
project, and its digest is pinned in a test; the kits build their files with
`Draft` from the same parameters.

### The card member

`card` holds, in this order, root's words for the four groups of a lead's start
card. The grammars are the card's own, except that text is the file's stricter
printable ASCII (no quote, backslash, angle bracket or ampersand):

| Member | Content |
|---|---|
| `definition` | `revision`: an unsigned decimal that fits 64 bits, without a leading zero |
| `provider` | `name`, `class`: 1 to 32 bytes of `[a-z0-9-]`; `permission_mode`: 1 to 32 bytes of `[A-Za-z0-9-]`, the provider's own name with its capitals; `build`: 1 to 96 bytes of text; `remote_control_off`, `workspace_hooks_off`, `hook_settings_read_only`: each `true` |
| `sandbox` | `profile`, `egress`: 1 to 96 bytes of text; `revision`, `egress_revision`: unsigned decimals |
| `budget` | 1 to 96 bytes of text |

The three rules must be `true`: a file cannot state a start the card refuses. A
refusal names the member and never its value.

Two words of `sandbox` are held to the network policy of a managed start,
`provider-only/2` (`internal/leadsandbox/sandboxnet`): `egress` is
`HTTPS only to 2 provider hosts (list 1550e2ea) via host proxy; no DNS; checked at start`
and `egress_revision` is `4`. The code that judges the inputs file, in the prepare
mode, the holder and the starter, refuses a file that says anything else there.
The daemon's planner refuses other words too, before any card is raised
(`egress-words`), so the owner is not asked about a start that the holder would
refuse. Every `lead.json` is written again after the policy changes, before a
start card is asked for (see
[who makes the files](#who-makes-the-files-and-in-what-order)).
The text says what the start enforces and no more: there is no direct route out,
only the provider's listed hosts through the host's proxy, there is no DNS, and
the limit is for managed leads only (see
[the network limit](lead-sandbox.md#the-network-limit-of-a-managed-lead)).

For a provider lead the four words of `provider` are those of the launch policy:

| Word | Value for a provider lead |
|---|---|
| `name` | the `runtime` of `inputs`, exactly |
| `build` | the `runtime_version` of `inputs`, exactly |
| `permission_mode` | the provider's own name of the mode, for example `acceptEdits`; an argument of `agent.argv` is this word or ends in `=` and this word |
| `class` | the policy's class of that mode: `ask`, `plan` or `accept-edits` |

The dev launch build's `admin define` refuses a `name` or a `build` that is not
the one in `inputs` (`card-provider` in the daemon's journal) and a mode that no
argument carries (`card-mode`). It refuses the policy's classes `no-prompt` and
`bypass` and every unknown class (`card-class`), because a dev lead without
prompts is not offered. The start card and each recheck of a start apply the
same rules, so a file changed after define is refused there too.

These rules hold root's file to itself and no more:

- `name` and `build` are held to two other words of the file, not to the
  executable.
- The mode's word is found in the arguments, whichever option it belongs to. The
  other arguments are not judged, and one of them can contradict the card.
- The executable's hash (`agent.sha256`) is in the definition that the owner's
  approval binds. The card of a provider lead does not show it.

The rest, with the class, is root's statement until the launch policy judges the
arguments.

The class words are the launch policy's vocabulary, but no shipped policy gives a
mode the class `ask`, `plan` or `accept-edits` yet: each gives every mode
`bypass`. Define also records the model and the effort as the placeholder
`in-definition`, which the launch commitment (`internal/leadholder/launchcommit`)
will refuse. So a lead that define accepts here does not pass that check yet.

The class `stand-in` is the one class that is not the policy's. It is accepted
only in the shape the agent kit writes: `name` is `standin`, `permission_mode` is
`none`, `agent.argv` is one word, `agent.env` is empty, and `build` is the file
name in `agent.argv`, a space and `sha256:` with `agent.sha256`. Any other shape
is refused with `card-provider`, by define, the start card and each recheck. The
card so shows the file name and the hash of what starts. Nothing checks that the
file is the project's stand-in.

## Root's words on the start card

The daemon of the dev launch build reads the file by the same rule to plan a
lead's start card. The card and the home-signed launch record carry the digest
of the registry's requested provider profile in `profile_digest`. The card
shows the file's `card` and `workspace`. Its `definition.sha256` covers the
exact file bytes, including the sandbox profile digest. A changed file
changes the plan and voids the grant. The card's role is the canonical role
text, `P/lead`. Define records the profile of the lead's next start. A lead that
runs keeps the profile of its own launch, which its launch record holds. Apart
from the rules above, the words of `card` are root's statement, not checked
values. Those rules compare the provider's words with the file itself, and the
egress text and its revision with the network policy. A release build
refuses to plan a start from them (`start-facts-unchecked`, before it reads
anything) until the provider, sandbox, definition and budget have their own
design. A version 1 file raises no card.

## The read rule

The reader opens the file component by component from the root with no symbolic
link followed anywhere. The root and every folder on the way must be owned by
root and not writable by group or others. Then it judges the descriptor it
opened, not the name:

- the inputs file: a regular file owned by root, one link, mode 0644 or
  stricter with no setuid, setgid or sticky bit, at most 64 KiB; it reads at
  most that and one byte more through the descriptor, decodes it strictly and
  requires the file's `project` to be the project of its path;
- the lock: a regular, empty file owned by root, in the project's workload group,
  mode exactly 0640, one link;
- the stamp: a regular, empty file owned by root, one link, mode 0644 or
  stricter. A stamp that does not exist, with every folder on the way passing,
  is absent; anything else at that name, or any fault on the way, is a refusal,
  so a damaged stamp is neither present nor absent.

The errors name a member or a rule and never a value or a path of the file.

## The lock

The starter and the prepare mode open `lead.lock` read-only through the rule
above and take an exclusive, non-blocking `flock` on it. They hold it until they
exit, so for the whole life of the lead. A lock that is held is `workspace-busy`.
Only root and the project's workload group can open it, so another project's
account cannot hold it.

## The stamp

Root writes `lead.provisioned` last, after everything else is in place. A managed
start requires it and makes nothing: it never makes a folder or a mount point.
The prepare mode (`ataniq-probe --managed-prepare --inputs INPUTS`, run as the
workload user in the workspace) refuses when the stamp exists. A workspace that
lost its folders is refused, and making them again is root's deliberate act,
after root removed the stamp.

The prepare mode's argument vector is four arguments, pinned by
`internal/managedprovision/testdata/prepare-argv.golden`, one per line:

```
@PROBE@
--managed-prepare
--inputs
@INPUTS@
```

A kit fills `@PROBE@` with the inputs file's `executables.probe` and `@INPUTS@`
with the path of the inputs file.

## What the network limit needs on the host

[The network limit](lead-sandbox.md#the-network-limit-of-a-managed-lead) needs
seven things of the host. Without any one of them no managed lead starts:

- A kernel with vsock namespaces, that is, one that has `net.vsock.ns_mode` and
  `net.vsock.child_ns_mode`. Without them a start is refused before a start card
  is asked for. The reason is in the daemon's log, in the line with
  `start plan of ROLE: refused vsock-mode`. The launcher's journal has it only if the
  value changed after the daemon's last check, in the line that begins with
  `ataniq-launcher: start refused: unit`.
- The kernel's vsock module loaded at boot, before
  `net.vsock.child_ns_mode = local` is applied. The kernel keeps the first value
  written until a reboot, so reboot if another value was written. Any value but
  `local` is refused in the same way, with the reason in the same line of the
  daemon's log.
- systemd accounts no IP traffic for the workload's unit, which is the default
  (`DefaultIPAccounting=no`). No slice above the unit sets IP accounting, an
  address list, a filter path or a BPF program. Otherwise the launcher's proof
  refuses and the start is lost. The reason is in the launcher's journal, in the
  line that begins with `ataniq-launcher: network limit not proven`.
- IPv6 not disabled in the kernel. `ipv6.disable=1` refuses every managed start,
  although a managed lead has no IPv6. This is by decision: the check is strict.
  The reason is in the journal of the holder's unit.
- `net.ipv4.ip_unprivileged_port_start` above the egress proxy's port, 841. The
  kernel's default is 1024. The reason of a refusal is in the launcher's journal,
  in the line that begins with `ataniq-launcher: start refused: unit`.
- The egress socket unit active before a start card is asked for
  (`ataniq-render-egress.socket`, with the dev names
  `ataniq-dev-render-egress.socket` and `ataniq-dev-render-egress.service`).
  Without it the planner refuses the request with `egress-unanswered` and no card
  is raised. The install kit does not enable the socket, so it is started by hand
  again after each boot.
- systemd-resolved with its Varlink socket, `/run/systemd/resolve/io.systemd.Resolve`,
  through which the proxy resolves the listed names. The stub at `127.0.0.53` is
  no longer needed. Without the Varlink socket the planner's check passes, and
  the start probe refuses the start after the owner has approved it. The proxy's
  journal has `refused reason=dial`.

The dev launch build writes the reasons in the holder's journal, in the line that
begins with `ataniq-holder: dev: refused at`.

Root sets the vsock value. The daemon, the launcher and the probe only read. Two
files do it. The [service-user install kit](../deploy/ai-host/svc-users/INSTALL.md)
writes both in phase base, and they work from the next boot on. For a host
without the kit, for example:

| A file in | Its one line |
|---|---|
| `/etc/modules-load.d` | `vsock` |
| `/etc/sysctl.d` | `net.vsock.child_ns_mode = local` |

Check these before a start card is asked for, and after each boot:
`cat /proc/sys/net/vsock/child_ns_mode` prints `local`,
`cat /proc/sys/net/ipv4/ip_unprivileged_port_start` prints a number above 841,
and `systemctl is-active ataniq-render-egress.socket` (the dev name:
`ataniq-dev-render-egress.socket`) prints `active`. A start that is refused for
the vsock value uses up the owner's approval only if the value changed after the
card was asked for.

A lead that was started before the value was first written keeps the host's
vsock. Stop every such lead first, then write the value, then start them again.

An AI host needs a kernel that lets sockets of the family `AF_QIPCRTR` be made
only in the host's own network namespace: 7.2 or later, or 7.1.6 or a later 7.1
release. On an older kernel a lead's network namespace does not separate that
family, and the vsock value does not either. The starter reads the kernel's
release at each start, but nothing compares it with these versions, so no start is
refused because the release is too old. A seccomp filter for older kernels is
planned and not built.

A proxy that refuses at its start is started again by systemd for the waiting
connection, until the start limit. Then the socket unit fails and frees the port.
After the cause is repaired the socket is started again by hand.

**Refusals before a card.** The daemon's planner checks the egress words and the
proxy at each start request, before any card is raised, and logs
`start plan of PROJECT/ROLE: refused CODE`. The code `vsock-mode` of the first two
points above stands in the same line. The other codes, and what to do:

| Code | What it says and what to do |
|---|---|
| `egress-words` (logged as `egress-words, render the inputs again`) | The card's egress text or revision in the inputs file is not the policy's. Render the inputs file again and install it. |
| `egress-not-ready` | The installed build's managed network policy is unknown or not ready. Install a build whose policy is ready. |
| `egress-port-floor` | The host's unprivileged port start is not above the proxy's port, or cannot be read. Raise it above 841, or find why it cannot be read. |
| `egress-unanswered` | The proxy did not answer a request for a name it refuses with a signed refusal. Start the egress socket unit, and read the journal of the egress service. `refused reason=caller` in its journal for every connection means that the kernel's `tcp_diag` cannot be loaded, for example after a kernel update without a reboot; a reboot into the installed kernel repairs it ([the egress proxy](render-broker.md#the-egress-proxy)). A proxy whose build has another policy or another list signs differently and is refused. A passed check does not show that the proxy is of the installed build. |

The proxy writes at most 10 refusal lines a minute for each account and counts
the rest in one `refused-held` line. The daemon's check before a card connects as
the daemon's account and makes one refusal line. The start probe connects through
pasta, which runs as the lead's own workload account, and makes three refusal
lines and one line of a tunnel that ended without a first record (`no-hello`). So
the `refused-held` count of a lead's account can hold its start probe's lines as
well as its refused requests.

## Who makes the files, and in what order

Root makes everything once per project and role. The steps are, in order:

1. The workspace folder (workload user, 0700) with `state/` and `run/` in it, the
   exchange mirror and the lead's own clone.
2. The managed inputs file, the role's sources folder, the agent install and the
   lock file.
3. The prepare mode, as the workload user in the workspace: it takes the lock,
   makes the lead's folders and the mount points, and runs the check step.
4. The stamp, written last by root.

Who types them is one rule on every host: the owner's hand, as root. On the
scratch machine only, the lead's hand instead, each step logged, by the owner's
ruling. A kit prints these steps and runs none of them.

## The package

`internal/managedprovision` is an untagged package that imports the standard
library, `golang.org/x/sys/unix` and the two leaf packages
`internal/leadsandbox/safefile` and `internal/leadrole`, whose own imports are
the standard library and `golang.org/x/sys/unix`. It never imports the start
sequence, which imports it. It starts no process and makes no socket. Its files
are `format.go` (the format, `Decode`, `Encode`, `Draft`, `Digest` and the paths
of the key), `read_linux.go` (the read rule, the lock and the stamp) and
`folders_linux.go` (making a lead's folders by handle, extracted from the canary
provisioning, which calls it unchanged).
