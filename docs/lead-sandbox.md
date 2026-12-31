# Lead sandbox proposal

This is a **proposal that awaits qualification and the owner's decision on the
profile (design question Q1)**. Nothing here is qualified. Nothing starts a
sandbox in ordinary use or in the tests, and no command uses it yet: a holder
that would launch and supervise a lead in it, and a daemon that would start that
holder, are other work. The scratch-only holder of
[the lead holder guide](lead-holder.md) and the daemon skeleton of
[the lead daemon guide](lead-daemon.md) launch no sandbox. Only the opt-in
qualification harness can launch the generated plan, on a host a coordinator
chose, with one exception: in a build with the `ataniq_canary` tag, under
`--canary`, the holder runs a copy of the harness's start sequence for one
throwaway lead in an attended session, with assertion 10 waived by name (see
[the canary slice guide](canary-slice.md)). Release builds do not contain it,
and it is not a qualification. This guide says what the code generates and what it
checks. It does not say that the sandbox is qualified, safe or supported, and no part of it should
be read that way.

The proposal follows the lead-hosting design (sections 3 and 7.3), revision 4:
rule B1 for every owner-side access to a path a sandbox can write, the lead's
four parent folders, assertion 11 and the walk before every start. With it goes
the owner's decision R17: nested sandboxes are allowed for now (see
[Nested sandboxes](#nested-sandboxes-owner-decision-r17)). The code differs from
the design's text in one place, the source of the three `.git` binds, and is
stricter there (see [the `.git` rows](#the-clone-rules-and-rule-g1)). The code
is in `internal/leadsandbox` (the packages
`profile`, `sandboxnet`, `safefile`, `mountpoints`, `plan` and `assert`), in
`cmd/ataniq-probe` and in `qualification/leadsandbox`. Each package's `doc.go`
is the detailed statement of what it does and does not do; this guide gathers
them. Where this guide and a `doc.go` differ, the code and its `doc.go` are
right.

## What it is and what is not built

A managed lead is an agent session (claude or codex) that Ataniq would run for
one project in its own clone, as one of the leads of the
[architecture brief](architecture.md). The proposal is a profile for that
session: what the lead sees (the file-system view), what it can reach (the
network), who it is (identity and environment), what is checked before the agent
starts, and the launch command that makes all of that so. The profile is Go data
and checks; the launch plan is a list of arguments. Nothing in the packages runs
a program, and the checks that touch files (`mountpoints`, `safefile`) walk by
handle without following links, from the state root the caller owns or, for a
source outside it, from the root of the file system.

Built, each unqualified:

- `profile`: the runtimes, the fixed inside paths, the host layout of one lead,
  the bind table, the environment allowlist, the never-mounted check and the
  profile digest. It does no I/O.
- `sandboxnet`: the named network policies, the arguments of pasta and the
  derivation of the sandbox's `resolv.conf`. It reads only through a small
  file-system interface that tests replace.
- `plan`: the whole launch command, built from the profile, with the walk of
  every bind source Ataniq supplies, and `Verify`, which parses a plan back and
  compares it with the inputs. It starts nothing.
- `seccompfilter`: Ataniq's own seccomp filter, for the sandbox
  [without a network device](#a-sandbox-without-a-network-device).
- `mountpoints` and `safefile`: the host-side checks and preparation of the
  folders a lead can write, and the checks of the bind sources, by handle and
  without following symbolic links (rule B1); `mountpoints.SourceWalks` and
  `PlanWalks` give the walks of the bind sources as data.
- `assert`: the twelve start-up assertions, the spec and the report line, and
  the checks the probe and the holder make.
- `ataniq-probe`: the static helper that runs inside the sandbox and, in its
  pass-through mode, on the host between pasta and bubblewrap, where it walks to
  each bind source Ataniq supplies by handle and opens the report channel and
  the seccomp file.
- The opt-in harness `qualify` and its guide,
  [the lead sandbox qualification harness](qualification-lead-sandbox.md).

Not built, with one exception for each item that the canary slice joins: a
build with the `ataniq_canary` tag, in canary mode, which is for one throwaway
lead in an attended session, is not a qualification and is not in a release
build (see [the canary slice guide](canary-slice.md)):

- A holder for a sandboxed lead: the process that opens the report channel,
  writes the spec, runs the checks in order, starts the plan under a unit and
  stops it by the stop rule. `assert` has the stop rule's constants, and the
  holder would implement it. The scratch-only holder of
  [the lead holder guide](lead-holder.md) uses none of these packages: its
  agent is an ordinary process of the user, in no sandbox. In canary mode the
  holder uses them through `internal/leadholder/sandboxstart`, a copy of the
  harness's order that is debt until the harness drives it.
- A daemon that supervises holders, and the role lock and lingering checks
  behind assertion 9 (the package has the interfaces only, and nothing
  implements them). The daemon skeleton of
  [the lead daemon guide](lead-daemon.md) starts no holder. In canary mode the
  daemon starts one for the config's role, and the holder answers assertion 9
  from the role lock it holds and from the login manager's lingering state.
- Injection in use: putting text into a running lead's terminal. A provisional
  library exists (see [the lead injection guide](lead-injection.md)), and no
  holder calls it. In canary mode with `--inject` the holder does.
- Changes that reach a running lead. The plan binds the workspace mirror
  read-only and nothing updates it; a managed lead works on the base its
  workspace was made from. A lead's commits are collected through the exchange
  unit of its project (see [the lead intake guide](lead-intake.md)):
  `ataniq-intake fetch --remote` copies them, after its checks, into an exchange
  mirror outside the workspace. The intake shares no code with these packages,
  and the commands it runs come from a sandbox template of its own, not from
  this profile.
- Anything that uses the four parent folders (requests, mailbox, mail and the
  coordinators' published folders). They are bound folders only: nothing reads
  the request folder, and nothing publishes a coordinator's folders. A program
  that writes the mailbox is built, and the dev agent kit renders the units that
  start it, but nobody has tried them on a host yet (see
  [the mailbox guide](lead-mailbox.md)).
- The qualification record store. `assert` checks a record through an interface;
  no store exists.
- A review of the seccomp filter by anyone outside Ataniq (see
  [The seccomp hook](#the-seccomp-hook)).

## The launch plan

`plan.Build` returns one command line. Its shape, in order, is:

```text
PASTA ARGS... -- PROBE_HOST pass-fds [--read FD=PATH]... [--write FD=PATH]... [--walk-dir FD ROOT REL]... [--walk-file FD ROOT REL]... -- BWRAP ARGS... -- /ataniq/probe --spec /ataniq/spec/spec.json --report-fd FD -- AGENT ARGV...
```

- pasta gives the sandbox a network namespace (see
  [Network and DNS](#network-and-dns)).
- The pass-through step, the probe binary in its `pass-fds` mode, runs on the
  host between pasta and bubblewrap. It exists because pasta closes every
  descriptor it inherits before it starts its command, so a descriptor the
  launcher opened would never reach bubblewrap. The step opens each file it is
  told to open (`--read`, `--write`), walks to each bind source Ataniq supplies
  (`--walk-dir`, `--walk-file`: see below), places every one at exactly the
  descriptor number given, and executes the rest of the line. The files it
  opens for reading or writing are the report channel (always) and the seccomp
  file (when one is named); the walks are one per bind row Ataniq supplies. The
  launcher opens nothing.
- bubblewrap builds the sandbox from the arguments below.
- The probe inside runs the start-up checks and then executes the agent.

The golden file `internal/leadsandbox/plan/testdata/claude-root-plain.golden`
holds this plan for one fixed set of inputs (a claude lead, identity root, every
optional host row present). Its command, with invented paths, is:

```text
/usr/bin/pasta -f -q --config-net -t none -u none -T none -U none --no-map-gw -- \
  /opt/ataniq/bin/probe pass-fds \
    --write 3=/opt/ataniq/run/arc-lead/report.fifo \
    --walk-file 10 /opt/ataniq/resolv/arc-lead resolv.conf \
    --walk-file 11 /opt/ataniq/bin probe \
    --walk-dir 12 /opt/ataniq/spec arc-lead \
    --walk-dir 13 /opt/agent/claude 2.1.0 \
    --walk-file 14 /opt/ataniq/managed/arc-lead settings.json \
    --walk-dir 15 /state leads/arc-lead/home \
    --walk-dir 16 /state leads/arc-lead/config/claude \
    --walk-dir 17 /opt/ataniq/skills arc-lead \
    --walk-file 18 /opt/ataniq/instructions/arc-lead CLAUDE.md \
    --walk-dir 19 /opt/ataniq/git arc-lead \
    --walk-dir 20 /state leads/arc-lead/tree \
    --walk-file 21 /state leads/arc-lead/gitmeta/config \
    --walk-dir 22 /state leads/arc-lead/gitmeta/hooks \
    --walk-dir 23 /state leads/arc-lead/gitmeta/info \
    --walk-dir 24 /state mirrors/demo.git \
    --walk-dir 25 /opt/ataniq qargi \
    --walk-dir 26 /state leads/arc-lead/qargi \
    --walk-dir 27 /state leads/arc-lead/requests \
    --walk-dir 28 /state mailbox/arc-lead \
    --walk-dir 29 /state leads/arc-lead/mail \
    --walk-dir 30 /state pub/demo \
    --walk-dir 31 /opt/ataniq/assignment demo \
    --walk-dir 32 /opt/ataniq/projection demo \
  -- \
  /usr/bin/bwrap \
    --die-with-parent \
    --unshare-all \
    --share-net \
    --unshare-user \
    --uid 0 \
    --gid 0 \
    --cap-drop ALL \
    --clearenv \
    --setenv CLAUDE_CONFIG_DIR /home/lead/.claude \
    --setenv COLORTERM truecolor \
    --setenv GIT_CEILING_DIRECTORIES /work \
    --setenv GIT_CONFIG_GLOBAL /ataniq/git/config \
    --setenv GOCACHE /home/lead/.cache/go-build \
    --setenv GOMODCACHE /home/lead/go/pkg/mod \
    --setenv HOME /home/lead \
    --setenv LANG C.UTF-8 \
    --setenv LOGNAME root \
    --setenv PATH /ataniq/qargi/bin:/ataniq/agent/bin:/usr/local/bin:/usr/bin:/bin:/home/lead/.local/bin \
    --setenv QARGI_LEAD demo-lead-0123456789abcdef \
    --setenv SHELL /bin/bash \
    --setenv TERM xterm-256color \
    --setenv TMPDIR /tmp \
    --setenv TZ UTC \
    --setenv USER root \
    --setenv XDG_CACHE_HOME /home/lead/.cache \
    --setenv XDG_CONFIG_HOME /home/lead/.config \
    --setenv XDG_DATA_HOME /home/lead/.local/share \
    --setenv XDG_STATE_HOME /home/lead/.local/state \
    --tmpfs / \
    --ro-bind /usr /usr \
    --symlink usr/bin /bin \
    --symlink usr/lib /lib \
    --symlink usr/lib64 /lib64 \
    --symlink usr/sbin /sbin \
    --ro-bind /etc/ssl /etc/ssl \
    --ro-bind /etc/ca-certificates /etc/ca-certificates \
    --ro-bind /etc/hosts /etc/hosts \
    --ro-bind /etc/nsswitch.conf /etc/nsswitch.conf \
    --ro-bind /etc/passwd /etc/passwd \
    --ro-bind /etc/group /etc/group \
    --ro-bind /etc/localtime /etc/localtime \
    --ro-bind-fd 10 /etc/resolv.conf \
    --dev /dev \
    --proc /proc \
    --tmpfs /tmp \
    --ro-bind-fd 11 /ataniq/probe \
    --ro-bind-fd 12 /ataniq/spec \
    --ro-bind-fd 13 /ataniq/agent \
    --ro-bind-fd 14 /etc/claude-code/managed-settings.json \
    --bind-fd 15 /home/lead \
    --bind-fd 16 /home/lead/.claude \
    --ro-bind-fd 17 /home/lead/.claude/skills \
    --ro-bind-fd 18 /home/lead/.claude/CLAUDE.md \
    --ro-bind-fd 19 /ataniq/git \
    --bind-fd 20 /work/demo \
    --ro-bind-fd 21 /work/demo/.git/config \
    --ro-bind-fd 22 /work/demo/.git/hooks \
    --ro-bind-fd 23 /work/demo/.git/info \
    --ro-bind-fd 24 /ataniq/mirror/demo.git \
    --ro-bind-fd 25 /ataniq/qargi \
    --bind-fd 26 /home/lead/.qargi \
    --bind-fd 27 /ataniq/requests \
    --ro-bind-fd 28 /ataniq/mailbox \
    --bind-fd 29 /ataniq/mail \
    --ro-bind-fd 30 /coord \
    --ro-bind-fd 31 /ataniq/assignment \
    --ro-bind-fd 32 /ataniq/projection \
    --chdir /work/demo \
    --remount-ro / \
  -- \
  /ataniq/probe --spec /ataniq/spec/spec.json --report-fd 3 -- /ataniq/agent/bin/claude --model example
```

The bubblewrap arguments come in a fixed order: the flag set, one `--setenv` per
allowlist entry in name order, the optional `--seccomp FD`, the rows of the bind
table in table order, `--chdir`, and `--remount-ro /` last. An optional host row
is emitted, as `--ro-bind` or `--symlink`, only when the caller says the host has
it; otherwise it is left out and a note in the plan says so. `--ro-bind-try` is
never used, so the plan says exactly what is mounted.

**How a bind source reaches bubblewrap.** A bind row whose source Ataniq
supplies (every bind row but the host's own) is emitted as `--ro-bind-fd FD
DEST` or `--bind-fd FD DEST`, never as `--ro-bind` or `--bind` with a path, and
the pass-through step gets the matching walk: `--walk-dir FD ROOT REL` for a
source that is a folder, `--walk-file FD ROOT REL` for a regular file. In the
excerpt, `--walk-dir 20 /state leads/arc-lead/tree` and `--bind-fd 20
/work/demo` are the two halves of one row. The step opens ROOT without following
a symbolic link, walks REL beneath it, checks the type on the descriptor it got
and places that descriptor at FD; bubblewrap is given the number, not a path
(see "Checks before every start", below). For a source below the state root,
ROOT is the state root and REL the whole path below it; for any other source,
ROOT is the folder that holds the source and REL its name. `/etc/resolv.conf`,
the file the holder derived, is Ataniq's and is bound this way too.

The rows of the host (`/usr` and the `/etc` files other than `resolv.conf`) stay
bound by path, from the real path the caller resolved (in the golden files, a
host without links, so each is its own path). The reason: no sandbox writes
them, and their names may be links of the host (`/etc/localtime` often is),
which a walk that follows no link would refuse; for them bubblewrap does the
lookup by path and follows a link. Whether bubblewrap mounts the object behind a
descriptor, and closes the descriptor before the command inside starts, is not
shown by anything here. It is a qualification item, and every plan says so in a
note [qualify].

Every plan also carries notes (the golden files list them) that state the
choices below and what the plan does not show.

**Namespaces.** `--unshare-all` asks bubblewrap to unshare every namespace type
it can (as bubblewrap documents it: user, IPC, PID, network, UTS and cgroup), and
`--unshare-user` is named as well. `--share-net` then keeps the network namespace
that pasta made. `--die-with-parent` ends the sandbox when its parent ends.

**Why `--share-net` appears.** It looks like the opposite of isolation. It is
there because bubblewrap runs inside the network namespace that pasta already
made: `--unshare-all` would make a second, empty one and the sandbox would have
no network. `--share-net` shares pasta's namespace, not the host's network. The
plan carries this as a note.

**Identity.** The default mode passes `--uid 0 --gid 0` with `--unshare-user`:
inside, the lead is UID 0 and GID 0, mapped to the owner's own ids outside. The
sandbox is not given the owner's ids as such. `USER` and `LOGNAME` are `root`.
Tools that run as UID 0 are untested (an open point below), and bubblewrap
cannot start a nested sandbox in this mode (see
[Nested sandboxes](#nested-sandboxes-owner-decision-r17)): what the lead can
still make for itself by hand is in that section.

The user mode (`"identity": "user"`) is a fixed ordinary user: `--uid 1000
--gid 1000`, also mapped to the owner's own ids outside, with `lead` in `USER`
and `LOGNAME`. It takes no id and no name from anyone, so the holder and the
workload account, whose ids differ, build the same plan and the same digest. In
this mode the sandbox shows a passwd and a group file of its own, because the
host's would give the id 1000 to a person of the host, or to nobody, and a
program that looks itself up (`ssh-keygen` is one) stops without an entry. The
files are fixed and hold three names: `lead`, with the home `/home/lead` and the
shell `/bin/bash`, `root` and `nobody`. No line comes from the host. The start
writes them into its bound folder beside `resolv.conf`, and they are bound
read-only from there; their content is in the profile digest, and assertion 2
compares them inside. The golden file is `claude-user-drop-local.golden`.

In the user mode with the runtime claude the lead's instruction file and its
skills lie on the read-only root too, beside the managed settings: at
`/etc/claude-code/CLAUDE.md` and `/etc/claude-code/.claude/skills`, where that
client reads a managed instruction file and managed skills. The sources are the
same two fields of the inputs. An empty file and an empty folder, read-only,
cover the old places in the config folder, so nothing is loaded twice, and what a
lead puts at these two names is covered again at the next start. The start makes
the two empty ones in its bound folder, as it writes the passwd and the group
file. The reason is in
[Nested sandboxes](#nested-sandboxes-owner-decision-r17). For codex the profile
knows no such place, so in every mode its instruction file and skills stay in
the config folder.

The user mode also has four places that the build and test tools of a real
project look for: `/etc/machine-id`, `/mnt`, `/var/tmp` and `/run/lock`. See
[The places of the user mode](#the-places-of-the-user-mode).

The fallback is the owner mode: `--uid` and `--gid` are the owner's own ids,
which the inputs give (non-zero), and `USER` and `LOGNAME` are the owner's login
name. Two golden files use that mode: `claude-owner-seccomp.golden` and
`codex-owner-optional-absent.golden`. A managed start takes the root mode, which
is the default, or the user mode. It refuses the owner mode, whose ids differ on
its two sides.

A file that the workload account owns belongs to the lead inside in every mode,
and any other file of the host, root's included, shows as the id 65534. So the
lead's own clone is its own to git, and no `safe.directory` setting is needed.
The host's `nsswitch.conf` stays bound. A name lookup asks the files first where
that file says so. Another source it names, such as `systemd`, finds no service
of the host behind it in the sandbox.

**Capability drop.** `--cap-drop ALL`, in every mode. What the lead can still do
inside its user namespace is a question for qualification, not something this
guide states.

**Cleared environment.** `--clearenv`, then one `--setenv` per entry of the
allowlist (see [The environment allowlist](#the-environment-allowlist)).

**No `--new-session`.** The plan never passes it. The probe gives the agent its
session and controlling terminal (see [The probe](#the-probe)); the launcher sets
no controlling terminal. `--new-session` is in the list of options the plan
refuses to emit (`profile.ForbiddenFlags`), together with the two options that
disable user namespaces.

**What `Build` checks.** It refuses, with the reason, inputs the profile refuses;
relative executable or agent paths; a descriptor number outside 3 to 1023 or used
twice; a report path that is not directly inside the folder the holder names as
its own, that lies in a folder the lead can write or in a never-mounted path, or
that is, lies below or lies above a bind source or one of the state root's
folders `leads`, `mirrors`, `mailbox`, `pub`, `coords` and `coord-login`; host
sources that are missing for a row of the host it
emits (`/usr`, the `/etc` files: the plan binds the real path the holder
resolved, see [the clone rules](#the-clone-rules-and-rule-g1)) or given for
another row; source walks that do not match the bind rows Ataniq supplies (see
below); more descriptors than the pass-through step places; a working folder
outside the tree and the home; an operand of bubblewrap that starts with `--`;
and a command line above a fixed cap. It then runs `Verify` on its own result.
`Verify` is written apart from the code that builds the arguments: it parses
the bubblewrap arguments back and compares each part with the inputs. A plan
that verifies says the text is the one the inputs describe. It does not say
what bubblewrap, pasta or the kernel will do with it.

**The source walks and the descriptors.** There is one walk per bind row Ataniq
supplies and none for anything else, so the walks match the table row for row:
23 rows in the table today, 27 in the user mode, which supplies the passwd and
the group file, the machine id and the empty folder at `/mnt` too, 29 in the user
mode of claude, which adds the two empty covers, one more for the render gate or
the egress socket, and one more for each extra tree placeholder. The
caller gives them as data (`plan.Options.SourceWalks`, from
`mountpoints.PlanWalks`), because the plan reads no file system. `Build` refuses
a row without a walk, a walk for a row of the host or for no row, two walks for
one row, a walk that does not lead to the row's source or names the other type
(folder or regular file), a folder or a path that is not clean, and a folder in
or below one the lead writes. The descriptor numbers are the plan's own, not the
caller's: from 10 up, in the order of the table, passing over the seccomp
descriptor and the report descriptor of the options, so they depend on the
inputs and the options alone and never collide with those two. They start at 10
and not at 3 to stay clear of the low numbers a caller picks for those two, and
of 3 and 4, which the probe refuses as a target when its Go runtime holds them
(see [The probe](#the-probe)). The step places at most 128 descriptors in all
(the walks, the seccomp file and the report channel together). The cap is hard:
the probe refuses more, and the plan refuses to emit one. The number has a
reason: a plan needs one per supplied row (30 at most today), one per extra
placeholder (the profile allows 64), the seccomp file and the gate's two numbers,
which is 97 at most, and 128 leaves room for rows the table gains. `Plan.Walks`
lists the walks with their numbers and `Mount.FD` says which number a row is
bound from.

`Verify` reads `--bind-fd` and `--ro-bind-fd` back and pairs each with the walk
of the pass-through step that places its descriptor, which it reads back from
the step on its own. The path that walk leads to is the mount's source for every
check a source gets, so a step that walks somewhere else is caught as a mount of
another source. It reports a bind row Ataniq supplies that is bound by path; a
descriptor that two mounts or two walks use, a mount without a walk, a walk
without a mount, a row of the host bound from a descriptor, and a bind
descriptor that is the seccomp or the report descriptor; and a walk, in the step
or in `Plan.Walks`, whose descriptor, folder, path or type is not the one the
inputs and the options give.

## Nested sandboxes (owner decision R17)

The owner has decided that nested sandboxes are allowed for now. So the profile
passes neither `--disable-userns` nor `--assert-userns-disabled`, and none of
the twelve start-up assertions is about them. The reason is that members, Codex
included, start their own sandboxes inside the lead's, which they cannot do
where user namespaces are disabled.

**What the identity mode changes, and what it does not.** A lead in any mode can
make a nested user and mount namespace by itself: `unshare` with `CLONE_NEWUSER`
and `CLONE_NEWNS` writes no id map, needs no capability, and the process then
holds every capability in the new namespace (measured). What the root mode stops
is a tool that writes an id map. Bubblewrap always writes one, and the kernel
lets no process without `CAP_SETFCAP` map the UID 0 of its own user namespace
into a new one, so in the root mode bubblewrap ends with "setting up uid map:
Operation not permitted" (measured; `unshare --map-root-user` fails the same
way). In the user mode the lead's id is not 0 and the map goes through. So the
user mode is wanted not because a bare namespace needs it but because the tools a
lead uses start bubblewrap: a member, codex included, runs its own bubblewrap
sandbox inside the lead's, which it cannot do in the root mode. The dev agent kit
writes the user mode for that reason. The root mode is no limit on nested
namespaces, and the kernel surface of R17 is nearly the same in both modes.

The kernel's rule for the mounts is in `mount_namespaces(7)`: a mount namespace
of a less privileged user namespace gets the mounts it inherits locked. In a
nested namespace a mount of the outer sandbox can be neither unmounted alone nor
remounted read-write (measured, in both modes). That rule is why a bind cannot
be lifted straight off.

But the lock is on the mount, not on the name that carries it. A lead that makes
a mount namespace of its own can remove a covered name in a folder it can write,
and the kernel then drops the cover in the lead's own sandbox too; the lead can
put a file of its own there (measured). The source on the host is not touched,
and the next start makes the cover again.

So the read-only covers that lie in a lead-writable folder do not hold against a
lead that tries this, and the ones whose mount point lies on the read-only root
do: there the kernel answers "Read-only file system" (EROFS). Which cover is
which depends on the identity mode for two of them, the lead's instruction file
and its skills.

| Cover | Root and owner mode | User mode |
| --- | --- | --- |
| the managed settings, `/etc/passwd`, `/etc/group`, `/etc/resolv.conf` | holds | holds |
| `/etc/machine-id` and the empty `/mnt` | not there | holds (the same reasoning, not yet measured) |
| every read-only mount below `/ataniq` (the guard hook, the probe, the spec, the agent, the git identity, the mailbox) and `/coord` | holds | holds |
| claude's instruction file and skills | can be removed: `/home/lead/.claude/CLAUDE.md` and `/home/lead/.claude/skills` | holds: `/etc/claude-code/CLAUDE.md` and `/etc/claude-code/.claude/skills` |
| the empty file and the empty folder at the two places in claude's config folder | not there | can be removed |
| codex's instruction file and skills in its config folder | can be removed | can be removed |
| `.git/config`, `.git/hooks`, `.git/info` and the extra tree placeholders | can be removed | can be removed |

Not everything below `/ataniq` is read-only. The requests folder
(`/ataniq/requests`), the folder of the outgoing mail (`/ataniq/mail`) and the
Qargi records, where the inputs put them there (`/ataniq/records`), are
read-write by design: what lies in them is the lead's.

What was measured, in the root and in the user mode: `.git/config`,
`.git/hooks`, `.git/info`, an extra tree placeholder, and `CLAUDE.md` and the
skills folder in claude's config folder were each removed and replaced. The
managed settings, `/etc/passwd`, `/etc/group`, `/etc/resolv.conf`, one file below
`/ataniq` and one folder below `/coord` held; the other read-only mounts there
have their mount points on the same read-only root. The two places below
`/etc/claude-code` that only the user mode has were measured in that mode: from a
nested namespace each attempt to remove, rename, unmount or remount them was
refused, and their content was unchanged. Still not measured, the same reasoning:
the owner mode, codex's counterparts, and a rename of the config folder or of the
Qargi records folder in the home.

What remains in the user mode of claude:

- The `.git` covers and the placeholders are defence in depth. The commit
  exchange treats the lead's `.git` as hostile, and nothing of the owner's may
  trust what lies there.
- The empty covers in the config folder can be removed, and a lead can write an
  instruction file and skills of its own there, or in its tree. They count as the
  lead's own words. As the client documents it, it loads them beside the managed
  ones and never in their place: the managed instruction file comes first, and a
  managed skill wins over another of the same name. The next start covers the two
  places again.
- The sandbox protects the managed files, not whether the client loads them. A
  lead writes its own settings file, whose environment block the client applies
  to itself, and the client may have switches that turn off managed instructions
  or skills. This is not measured for the version in use. It must be checked
  before a lead of a kept project relies on the managed files.
- A program the lead starts in a nested sandbox sees the files the lead shows it
  there. The covers hold for the lead's own sandbox, not for what the lead builds
  inside it.

For codex nothing changed: the profile knows no managed place for its
instruction file and skills, and none is guessed.

What to make of the covers that do not hold is open for the owner, with nothing
chosen here: the holder could detect a missing mount from outside before it
trusts a cover, or the immutable flag could be set on the covered files
(untested). Qualification records the rows (case S8, rewritten for R17 in
[the harness guide](qualification-lead-sandbox.md#the-r17-note-for-s8)).

The cost, stated plainly: user namespaces stay available inside the lead's
sandbox. Code in the sandbox can create them, and through them reach kernel code
that is reachable only that way. That is a larger kernel surface than with user
namespaces disabled, and the root mode never limited it. The outside broker
remains the target: this is a decision for now, not a change of what the design
aims at.

### The seccomp hook

A BPF file can be named in the profile inputs, with its SHA-256. The plan
then has the pass-through step open that file read-only at a descriptor number the
caller gives, and passes `--seccomp FD` to bubblewrap. That is all the hook does:
the package neither reads the file nor compares the digest with it. Ataniq has one
filter of its own, which `internal/leadsandbox/seccompfilter` generates. Only the
policy `provider-socket/1` requires it, by its digest, and nobody outside Ataniq has
reviewed it. Under every other policy Ataniq chooses none. Without one, the plan
says so in a note ("no seccomp filter: none has been reviewed"), and assertion 5
then accepts only the sysctl `dev.tty.legacy_tiocsti` reading 0 (see
[The start-up assertions](#the-start-up-assertions)). The digest of the named file
is part of the profile digest.

Any filter named in the profile must let a nested member sandbox use
`clone` and `unshare` with `CLONE_NEWUSER`, `CLONE_NEWNS` and `CLONE_NEWPID`,
mount `proc` and `tmpfs`, and call `pivot_root`. Otherwise qargi refuses every
member dispatch inside a managed lead with `member-sandbox-off`. See
[Nested sandboxes](#nested-sandboxes-owner-decision-r17).

## The file-system view

The root is a tmpfs, and what the lead sees is the rows of the bind table
(`profile.Inputs.Binds`), in this order. "Access" is what the plan asks of
bubblewrap. The last row, `--remount-ro /`, makes the root read-only; the other
mounts keep their own access, so the read-write rows and `/tmp` stay writable, and
in the user mode `/var/tmp` and `/run/lock` too.

| Inside path | Source on the host | Access |
| --- | --- | --- |
| `/` | a new tmpfs | read-only after the last row |
| `/usr` | the host's `/usr` | read-only |
| `/bin`, `/lib` | symbolic links to `usr/bin` and `usr/lib` | link |
| `/lib64`, `/sbin` | symbolic links to `usr/lib64` and `usr/sbin`, only if the host has such a path | link, optional |
| `/etc/ssl`, `/etc/ca-certificates`, `/etc/nsswitch.conf`, `/etc/localtime` | the host's own, only if present | read-only, optional |
| `/etc/hosts` | the host's own | read-only |
| `/etc/passwd`, `/etc/group` | the host's own; in the user mode the fixed files the start wrote (see [The launch plan](#the-launch-plan)) | read-only |
| `/etc/resolv.conf` | the file the start wrote: derived from the host's, or the fixed content of the managed policy (see [Network and DNS](#network-and-dns)) | read-only |
| `/dev`, `/proc` | bubblewrap's own `--dev` and `--proc` | as bubblewrap makes them |
| `/tmp` | a new tmpfs | read-write |
| `/ataniq/probe` | the static probe binary | read-only |
| `/ataniq/spec` | the folder that holds the probe's spec | read-only |
| `/ataniq/agent` | the agent's install folder for the pinned version | read-only |
| the managed-settings path (see below) | the managed-settings file Ataniq wrote | read-only |
| `/etc/claude-code/.claude/skills`, only in the user mode of claude | the lead skills folder Ataniq owns | read-only |
| `/etc/claude-code/CLAUDE.md`, only in the user mode of claude | the instruction file Ataniq owns | read-only |
| `/home/lead` | `<state>/leads/<role>/home` | read-write |
| `/home/lead/.claude` or `/home/lead/.codex` | `<state>/leads/<role>/config/<runtime>` | read-write |
| the `skills` folder in that config folder | the lead skills folder Ataniq owns; in the user mode of claude the empty folder the start made | read-only |
| the instruction file in that config folder (`CLAUDE.md` or `AGENTS.md`) | the instruction file Ataniq owns; in the user mode of claude the empty file the start made | read-only |
| `/ataniq/git` | the folder Ataniq owns that holds the git identity file, `config` | read-only |
| `/work/<project>` | `<state>/leads/<role>/tree`, the lead's own clone, or [a plain folder of the user](#a-plain-folder-as-the-workspace) | read-write |
| `/work/<project>/.git/config`, `.git/hooks`, `.git/info` | Ataniq's copy, `<state>/leads/<role>/gitmeta`; in the user mode `.git/info` may come from root's folder in `sources.git_info_dir` | read-only |
| extra placeholders in the tree, if the inputs name any | a host path Ataniq owns | read-only |
| `/ataniq/mirror/<project>.git` | `<state>/mirrors/<project>.git` | read-only |
| `/ataniq/qargi` | the Qargi install | read-only |
| the Qargi records, at the inside path the inputs give | `<state>/leads/<role>/qargi`, the lead's working Qargi records | read-write |
| `/ataniq/requests` | `<state>/leads/<role>/requests` | read-write |
| `/ataniq/mailbox` | `<state>/mailbox/<role>`, the lead's mailbox, which is Ataniq's | read-only |
| `/ataniq/mail` | `<state>/leads/<role>/mail`, with one subfolder per feature | read-write |
| `/coord` | `<state>/pub/<project>`, what the project's coordinators publish | read-only |
| `/ataniq/assignment`, `/ataniq/projection` | folders written outside the sandbox | read-only |
| `/ataniq/render`, only if the inputs name `sources.render_gate_dir` | the render broker's gate folder, which holds `render.sock` | read-only, a row only with the opt-in |
| `/ataniq/egress`, only under `provider-socket/1` | the folder of the egress proxy's socket for this agent, which holds `egress.sock` | read-only |
| `/etc/machine-id`, only in the user mode | the file the start wrote with the id made for the lead, never the host's | read-only |
| `/mnt`, only in the user mode | the empty folder the start made | read-only |
| `/var/tmp`, `/run/lock`, only in the user mode | a new tmpfs each | read-write |

**The render gate row.** A managed lead reaches the render broker, which holds
the paid generator keys ([the render broker guide](render-broker.md)), through
the broker's gate socket, `/ataniq/render/render.sock` inside. The row is
opt-in: it is in the table, and in the profile digest, only when root's managed
inputs file of the lead names the gate folder in `sources.render_gate_dir`,
and the folder it names must be exactly the host layout's render gate folder
(`/run/ataniq-render` with the release names). The bind is read-only, so the
lead can neither make nor replace a file in the folder; connecting needs only
search on the folder and write on the socket, which a read-only mount allows.
The row comes after the others, right before the four of the user mode and the
read-only remount, and the profile refuses any other row at or below `/ataniq/render`, any other row whose source is, lies in
or contains the folder, a read-write, file or optional variation of this row
and a second one. With the same opt-in the launcher adds the render gate group as
one supplementary group to that start's unit; the group keeps no member, and
who the broker admits is the broker's decision (the gate peers file, the
peer's control group, project and role), not the sandbox's. A network policy
with an egress proxy refuses the opt-in, because the gate is a way out that
neither the address filter nor the proxy holds, so under `provider-only/2` no
managed lead has this row.

Each managed start binds the exact bytes of `lead.json` to the owner's seat
decision. The daemon sends the approved definition SHA-256 and the canonical
card in the version 2 holder start request. The launcher copies them into
`start.definition` beside `launch.record`, owned by root and readable by the
holder's group (0440). At step 10 the holder verifies the card against the
home-signed record, then compares the approved digest with the bytes it uses
to judge the inputs and verify skills. A missing approval or a different
definition refuses the start with `sandbox-inputs` in both release and dev
builds. Reprovisioning after approval requires a new start card.

**Authenticated launch agreement.** The holder's version 3 control exchange
can agree on a separate pack launch spec when the holder has independent
launch requirements. Only a complete OK write while the holder is waiting
passes the exact payload and launch binding to the start link. A competing
write gets a busy response. An identical retry while waiting can recover the
answer without replacing the first agreement.

The daemon can read OK before the holder publishes the agreement. Once the
holder has authenticated the daemon and validated the spec, it holds a
starter connection arriving during that first acknowledgement without
reading or writing. The wait ends at publication, link shutdown or the
handshake timeout measured from the start of the acknowledgement. A failed
write or stale agreement closes that connection even if a retry succeeds.
Earlier dials to a closed gate are refused immediately. Publication still
leaves the starter subject to peer admission and the sandbox checks.

Before checking sources or accepting a starter, the sandbox sequence checks
the binding against the verified launch and hashes the approved inputs again.
It decodes the original payload against the expected spec digest and checks
the pack, registry, epoch, intent, requested profile digest, arguments and
environment. A mismatch gives `spec-refused`. The requested profile digest,
the sandbox profile digest and the digest of the probe's spec serve separate
purposes.

Only tests supply the independent launch requirements. The signed record and
`lead.json` supply no pack spec digest. Even a matching agreement stops with
`no-release` before host checks because no live caller supplies the
independent managed policy check. Release builds
still refuse managed starts with `managed-not-ready`. The dev build can use
the daemon's verified proof alone under the `pk4-client` waiver only when
there is no spec expectation. The dev release checks the waiver and binding
again before the sandbox sequence touches the host. That path produces no
spec agreement.

**Delivery after a spec agreement.** The [offline exchange](terminal-qualification.md#one-measurement-across-processes)
implements the holder's verification interface outside the holder binary.
`HolderConfig` exposes no way to install a verifier. A spec launch still
fails before the first host call without independent policy verification.
Only package tests supply both checks. After `reported`, before outside
checks or `judged`, the holder requires the exact canonical probe line for
its sandbox plan with every inside assertion OK. A failed assertion gives
`inside-failed`. An unchecked result or a parseable alternative encoding
such as CRLF gives `no-release` without calling the exchange. The dev
proof-only exception above skips delivery and retains the ordinary
assertion checks.

The holder requires a matching unused exchange for the full binding, approved
version 4 wrapper digest, exact version 3 inputs, sandbox profile and
complete negotiated requirements. The exchange checks the independent
line again before sending the measurement key or request. It consumes
the attempt even on failure. The holder watches the gate and starter
during delivery and checks both again along with cancellation and expiry
before accepting evidence. The holder allows at most 30 seconds for the
exchange and closes the attempt on every exit. Success still requires
outside checks, judgement and a separate release decision.

The live launch path lacks the approved commitment, independent policy
verification and private descriptor handoff to a trusted measuring probe.
The owner still needs [attended evidence](terminal-qualification.md#evidence-the-owner-still-needs)
of effective mounts, policy and hook behavior for each exact build.

For pinned version 3 managed inputs, the holder verifies the root-owned
generation at `lead.d/skills/<instruction SHA-256>/sets/<manifest SHA-256>/`.
Only its `packs/` directory and `instructions.md` are mounted. Their sibling
`lead.skills.json` declares every pack and file, including each file's size
in bytes. A pack must have a directory even when it is empty. Other
directories must lead to a declared file. Hashing is limited to 16 MiB per
skill file and 256 MiB of skill file contents per start. Reprovision older
pinned inputs with the current kit before starting the lead.

Ataniq and Qargi call the pack digest rule `skill-manifest/1`. The digest
is the SHA-256 of one row per regular file, concatenated in bytewise order
of the paths relative to the pack root.
Each row is `path TAB lowercase-sha256 TAB exec LF`, with literal tab and LF
bytes. The hash in the row covers the file contents. The exec field is `1`
if any execute bit in the stored file mode is set and `0` otherwise. An
empty pack hashes zero bytes. The walk refuses symbolic links and special files.
Paths use printable ASCII (0x20–0x7e) excluding `"`, `\`, `<`, `>` and `&`.
Each path has at most 32 slash-separated segments, including the file name.
Each segment must be nonempty and differ from `.` and `..`. Within a pack,
no two paths or path prefixes are equal under ASCII case folding, and no path
is both a file and a directory.

The probe reopens the checked sources as path descriptors for bubblewrap
without receiving the manifest or hashing the mounted contents again.
Between verification and binding, integrity relies on root leaving published
generations intact and provisioning changed content in a new generation.
See [the agent kit](../qualification/devlaunch/README.md#the-agent-kit).

The managed-settings path is fixed for claude, `/etc/claude-code/managed-settings.json`.
The design names no path for codex's managed configuration, so for codex the
caller gives the path (it must lie under `/etc`), and the golden file uses an
invented one. The two managed places of the user mode are derived from the fixed
path: they lie beside it, under the runtime's own names for its instruction file
and its config folder. The per-runtime paths and names in the profile (the config folder
and its variable, the instruction file, the managed-settings path) are existing
configuration that is to move into provider packs; no new runtime-specific code
was added for revision 4.

**The host layout of one lead.** Under the state root (`profile.Layout`):

```text
<state>/leads/<role>/holder            the holder's own state, never bound
<state>/leads/<role>/home              read-write
<state>/leads/<role>/config/<runtime>  read-write
<state>/leads/<role>/tree              read-write
<state>/leads/<role>/gitmeta           Ataniq's copy of the tree's git files
<state>/leads/<role>/qargi             read-write, the Qargi records
<state>/leads/<role>/requests          read-write
<state>/leads/<role>/mail              read-write
<state>/mailbox/<role>                 read-only
<state>/pub/<project>                  read-only
<state>/mirrors/<project>.git          read-only
```

`<state>/leads/<role>` itself is Ataniq's and is never bound. The folders are
the layout's: a caller cannot name another folder for any of them (the git
metadata folder is an input, and it must be the layout's).
The coordinators' trees and homes (`<state>/coords`) and their shared logins
(`<state>/coord-login`) lie under the same state root and are never bound into a
lead's sandbox.

**The Qargi records.** Every lead has the row of its working Qargi records,
read-write, from `<state>/leads/<role>/qargi` (`profile.Layout.QargiRecords`).
The inside path is required and the inputs give it
(`profile.Inputs.QargiRecordsInside`), because Qargi's layout names it and the
profile knows no default; in the golden files it is `/home/lead/.qargi`. The row
is read-write, so the profile refuses, in every identity mode, a place that is
the folder of the managed settings, or lies below or above it. It also refuses a
place at or above a tmpfs of the sandbox, such as `/var` or `/run` in the user mode:
bubblewrap would make the mount point of that tmpfs on the host, in the records
folder. `profile.ValidateTable` holds every table to this: no tmpfs but the root's
lies at or below a read-write row.

**The four parent folders.** `/ataniq/requests`, `/ataniq/mailbox`,
`/ataniq/mail` and `/coord` are in every profile and in its digest, for both
runtimes, whether or not the lead has coordinators: a bind cannot be added to a
running sandbox, so the four are fixed at the lead's start. Their sources are
the layout's. The published folder holds only `<feature>/qargi`,
`<feature>/out` and `<feature>/archive` of the project's coordinators. In this
code the four are only bound folders: the profile says where they lie and how
they are bound and nothing about what is in them, and nothing in Ataniq reads
the request folder (a condition of the owner).

**The git identity is bound as a folder.** `GIT_CONFIG_GLOBAL` is
`/ataniq/git/config`. The row that brings the file in binds the Ataniq-owned
folder that holds it (`profile.Inputs.GitIdentityDir`), read-only at
`/ataniq/git`; the file has the fixed name `config` in it. A bind of a single
file is a bind of the file that was there when the sandbox started: when the
holder replaces the file by writing a new one and renaming it into place, the
sandbox keeps the old inode. A bind of the folder shows the new file. The whole
folder is readable inside, so it holds the identity file alone. The
managed-settings file and the instruction file stay binds of a single file, so
one that Ataniq replaces while the lead runs is seen at the lead's next start,
not before.

**What is never mounted.** The inputs list host paths that no bind source may
equal, lie below or lie above: the owner's checkout, the real provider folders,
`.ssh`, and whatever else the caller names (at least one is required). The profile
adds the other runtime's config folder. The host's `/home`, the real
provider folders and the owner's checkout are not in the table at all: the lead's
home is its own folder under the state root. The check is on the text of the
paths, so a link could hide a folder: `mountpoints.ResolveSources` runs the same
checks again on the real paths, and refuses a source Ataniq supplies that has a
link on it (it must be given as its real path).

**Other state under the state root.** The profile knows the state root, so it
refuses, whatever the caller lists as never-mounted, a bind source that lies in
or above the lead's own holder folder, another lead's state, another role's
mailbox, another project's published folder or mirror, or any coordinator's
tree, home or login (`<state>/coords`, `<state>/coord-login`). The lead's own
mailbox and the project's own published folder are each the source of exactly
one row: a source may be that folder only as that row, and no source may lie
inside it. These rules too are on the text of the paths
(`profile.StateFolders.Reason`), and `ResolveSources` runs them again on the
real paths.

**The per-lead home.** `/home/lead` is `<state>/leads/<role>/home`, the same
inside path for every lead and both runtimes, because providers key their state by
path. Each lead has its own.

**`TMPDIR`.** `/tmp` is a tmpfs of its own, new at each start, and `TMPDIR` is
`/tmp`. Nothing is shared with the host's `/tmp`.

**The per-runtime config folder.** A lead's epoch mounts only its own runtime's
config folder, `/home/lead/.claude` or `/home/lead/.codex`, with the variable
(`CLAUDE_CONFIG_DIR` or `CODEX_HOME`) that names it. The other runtime's folder is
a never-mounted path, and assertion 6 looks for it inside: it is ok only when it
is absent, or an empty folder that is not a mount point.

**The fixed inside paths.** The same for every epoch and both runtimes:
`/home/lead`, `/work/<project>`, `/ataniq/probe`, `/ataniq/spec` (with
`spec.json`), `/ataniq/agent`, `/ataniq/qargi`, `/ataniq/mirror/<project>.git`,
`/ataniq/assignment`, `/ataniq/projection`, `/ataniq/requests`,
`/ataniq/mailbox`, `/ataniq/mail`, `/coord`, `/ataniq/git` (with `config`),
`/tmp` and `/etc/resolv.conf`, and in the user mode `/etc/machine-id`, `/mnt`,
`/var/tmp` and `/run/lock`. The inside path of the Qargi records is the
inputs'. The working folder is the tree by default; it may be the home or a
folder below either.

### The places of the user mode

Build and test tools of a real project look for four places that a bare root
does not have. Only the user mode has them, for both runtimes
(`profile.IdentityMode.UserPlaces`). The table, the digest and the plan of the
other two modes are what they were.

**`/etc/machine-id`** is made up for the lead. It is an HMAC-SHA256 with the
host's machine id as the key, over a version word
(`ataniq-lead-machine-id/1`), the project, the lead's role and the path of its
workspace, each field after its length. The first 16 bytes are the id, with the
UUID version and variant bits set as systemd sets them in the ids it makes for
one application (`profile.LeadMachineID`). So a workspace has the same id at
every start, and two workspaces or two hosts have different ones. The host's id
is the key and cannot be worked back from it. A scratch start and the
qualification harness have no workspace of their own, so the state root stands
for it.

- The start writes the id into its bound folder, exclusively and with mode 0444,
  as it writes the passwd and the group file, and removes it with them.
- A host whose own id is missing, a link, unreadable, malformed, all zero or still
  `uninitialized` refuses the start: a scratch start before any step, a managed
  one at the holder's first step, before any connection. The starter checks it
  too. The refusal says that the host's id is not usable and never what the file
  holds. No log, error, spec or record holds the host's id.
- The holder works the id out itself and refuses a starter whose spec names
  another.

**`/mnt`** is an empty folder that nobody can write. The start makes it in its
bound folder as it makes the empty skills folder, mode 0555, and it is bound
read-only. That way needs no new kind of row and no writable place, and
assertion 2 can ask of it what assertion 8 asks of the empty covers. It is a
folder of its own because a runtime without managed places has no empty skills
folder.

**`/var/tmp` and `/run/lock`** are each a tmpfs of its own, new and empty at each
start. `/var` and `/run` themselves lie on the read-only root and hold nothing
else, so no socket and no folder of the host's is there. Assertion 2 lists both and
fails the start on any other entry. The one exception is the records folder of the
lead, when the inputs put it below `/var` or `/run`: the spec names its place
(`qargi_records`), and the holder compares that with its own inputs. A folder that
cannot be listed is not checked, which fails the start too. Nothing gives these two
a size of their own, as nothing gives one to `/tmp` or to `/dev/shm` (a folder
in bubblewrap's `/dev`, which is a tmpfs too). What bounds all four in a managed
start is the memory limit of the workload's unit, from the launcher's projects
file: the kernel counts the pages of a tmpfs against the unit that wrote them.
A scratch start makes no unit, so there only the kernel's own default holds,
half of the host's memory for each tmpfs. The four have no common limit there, so
together they can ask for more memory than the host has.

What is not promised:

- The lead can read its machine id, and so can all it starts. The id is not a
  secret and proves nothing about the lead.
- The id follows the path, so a workspace that is built again at the same path
  has the id of the one before, and a new machine id of the host gives every
  lead a new one.
- Two hosts give different ids only when their own ids differ. Machines cloned from
  one image with the same machine id, and with the same project, role and workspace
  path, give a lead the same id.
- `/var/tmp` does not outlive the lead, though on a usual host a file there
  outlives a restart. What must last belongs in the home or the tree.
- A lead can cover any of the four in a mount namespace of its own. That holds
  for what it starts there and for nothing else.
- Assertion 1 refuses a mount at, above or below a never-mounted path or a path
  of the holder's. A host that keeps one of those below `/mnt`, `/var/tmp` or
  `/run/lock` therefore fails every start of this mode. Keep such paths
  elsewhere.

## The clone rules and rule G1

**The tree is the lead's own clone.** It is a full clone that Ataniq made for the
lead, bound whole and read-write. `mountpoints.CheckOwnClone` refuses a worktree,
a submodule, a folder below another repository, a tree whose `.git` names
alternates, and a tree, home, config folder, records folder, requests folder or
mail folder (the six folders the lead writes) that is not a 0700 folder of the
caller's user.

**Rule G1: no bind source in a folder a sandbox can write.** A bind source is
resolved on the host, outside every sandbox. For a row of the host, bubblewrap
does the lookup by path and follows a symbolic link; for a row Ataniq supplies,
the pass-through step's walk is the lookup, it follows none, and bubblewrap gets
the descriptor. A source that lies in a folder the lead can write is a name the
lead chose: a lookup that followed a link there would bring a folder of the
owner into the sandbox at the next start, and the rule does not rest on the walk
refusing one. So no row of the bind table has a source in or below a host
folder the lead can write
(the home, the config folder, the tree, the records folder, the requests folder
and the mail folder: the sources of the read-write rows). The profile
refuses a table that breaks the rule, `plan.Build` checks it again, and
`plan.Verify` reports a mount that does. The rule holds across leads too, as long
as every lead on the host uses the same state root (nothing here checks that; it
is the holder's obligation, listed in `internal/leadsandbox/mountpoints/doc.go`):
every folder a lead writes lies in that lead's own state folder, so the rules
about another lead's state keep the read-only sources of one lead out of the
reach of every other. That is why the records, requests and mail folders are
always the layout's (`<state>/leads/<role>/qargi`, `requests` and `mail`), with
no input that could name another host path, and why the git metadata folder
must be `<state>/leads/<role>/gitmeta` (`profile.Layout.GitMeta`).

**The `.git` rows.** The tree's `.git/config`, `.git/hooks` and `.git/info` are
read-only inside, and are bound from an Ataniq-owned copy, not from the tree.
The copy is `<state>/leads/<role>/gitmeta`, outside the home, the config folder
and the tree, and `mountpoints.Prepare` fills it once, before the lead's first
run: a copy of the clone's `.git/config`, an empty `hooks` folder (a managed
lead's tree has no hooks) and a copy of the regular files of `.git/info`. It
builds the folder in a temporary sibling in the lead's state folder
(`gitmeta.tmp`), syncs every file and folder, and moves it into place with
`renameat2` and `RENAME_NOREPLACE`, so the place never holds a folder that is only
partly written, and nothing is replaced. A `Prepare` that fails or is interrupted
before the move leaves the sibling and no folder in the place: `Check` then
refuses the start, and the next `Prepare` refuses the leftover with a reason that
names it, until it is removed by hand.

In the user mode the inputs may name another source for `.git/info` alone:
`sources.git_info_dir`, a folder of root's outside the workspace that holds the file
`exclude` and nothing else, with `sources.git_exclude_sha256`, the SHA-256 of that
file. The row then has the source role `git-info`. Its place and its read-only flag are
the same, and assertion 7 asks the same of it. The holder and the starter each look at
the folder before every start and refuse a file of more than 4 KiB, a link, a file
that its group or others can write and another SHA-256. The starter, which checks as
the workload user, also refuses a second entry in the folder. Neither looks at the
lines: the rules on those are the dev agent kit's (`--tree-exclude`). So root can change the
lead's exclude lines for the next start without a write in the workspace. The rest of the copy stays the source of the other two rows, and it must be
whole as before. The two keys are refused in the other modes, for a folder in the
workspace, and beside extra placeholders, whose lines stand in the copy. The profile
digest tells such a profile from one without the folder. It does not hold the lines: the
inputs file does, by their SHA-256.

This is a stated difference from the design's text. Revision 4 has the clone's
`.git/config`, `.git/hooks` and `.git/info` bound from "the same paths, walked
under B1". The code keeps Ataniq's own copy, `<state>/leads/<role>/gitmeta`, as
the source of the three binds. That is stricter: no bind source ever lies inside
a folder the lead writes, so no source has to be walked through one. The
destinations in the tree (`.git` itself and the three paths) are still walked
before every start, as the design asks (see below).

`Prepare` refuses a clone `.git/config` that has an `include` or `includeIf`
section (any case; a bounded scan of the section headers, and no other key is
interpreted), because git would read the file it names as configuration. For the
lead this means that the copies are read-only binds of files it cannot write, so
it cannot change the files that are bound, and that a change to the clone's git
configuration is made by Ataniq, outside, in the copy. It does not mean that git
inside reads only that configuration: a git in the sandbox can still be pointed
at configuration the lead writes (through its environment, or through a `.git` it
rebuilds in the tree), which is inside the lead's own authority. The copy is
never read as configuration by a tool outside the sandbox.

**Mount points inside folders the lead writes.** The targets of the `.git` rows,
the place of the runtime's config folder in the home, the skills folder and the
instruction file of the config folder, the place of the Qargi records when it
lies in the home, and any extra placeholder lie
inside folders the lead writes. bubblewrap would make a missing
one itself, in a folder where a planted link could redirect it. So Ataniq makes
them before the lead's first run (`mountpoints.Prepare`, which refuses unless the
caller states that no lead has run there yet, and never replaces what exists), and
lists the tree placeholders (the ones outside `.git`) in the git exclude file of
the copy, as one anchored line each. A placeholder whose path holds a character
git treats as a pattern is refused.

**Handles, not names (rule B1).** Rule B1 of the design (revision 4, section
3.6): host-side code never binds or reads a path any of whose components a
sandbox can write. It opens the nearest folder no sandbox can write by name,
walks every further component from that handle with `openat2` (`RESOLVE_BENEATH`
and `RESOLVE_NO_SYMLINKS`), refuses a symbolic link and an unexpected type, and
does so at the moment of use, every time: an earlier check is never reused.
Where bubblewrap can take it, the source is passed as the handle that walk
returned: the pass-through step makes the walk of every bind source Ataniq
supplies, and bubblewrap is given its descriptor (see "How a bind source reaches
bubblewrap", above). In `mountpoints` the folder opened by name is the state
root, which the caller owns. `Check`, `Prepare` and `CheckOwnClone` open every
folder below it that they work in once per call, from the state root's handle
and never by its name (`safefile.Root.SubRoot`: one lookup without links, the
type decided on the descriptor the lookup returned), and every later step is
beneath that descriptor. So no folder is looked at and then opened again by its
name: the folder that was checked is the folder that is used, whatever a lead
does to the name in between. Nothing found by one call is kept for the next.

**Checks before every start.** Three, in this order, right before the launch,
after the previous unit is gone and its control group is empty (the sandbox's
own process tree does not show that no lead process remains, because nested
sandboxes are allowed):

- `mountpoints.Check` is the start walk. It covers every bind target that lies
  in a folder the lead writes: the place of the runtime's config folder in the
  home (`.claude` or `.codex`), the places of the skills and of the instruction
  file in the config folder (or of the empty covers there, the same two names),
  the tree's `.git` itself and its `.git/config`,
  `.git/hooks` and `.git/info`, the tree placeholders, and the place of the
  records when it lies in the home. Each is looked up beneath the handle of the
  folder it lies in, in one lookup that follows no link in any component, and
  its type is decided on the descriptor the lookup returned. A symbolic link (at
  the path or before it, dangling or not) or a wrong type refuses the start with
  a problem that names the path. The design asks that each target be absent or
  of the expected type; the code is stricter and wants each mount point present,
  as `Prepare` made it. The tree's `.git` is no mount point and may be absent;
  its three mount points are then the ones reported as missing. `Check` also
  refuses a copy (the git metadata folder) that is incomplete, has other modes
  than `Prepare` gave it or has no exclude line for a placeholder.
- `ResolveSources` resolves each bind source to its real path and runs the
  never-mounted checks and the rules about other state again on the real paths.
  It compares names and opens nothing.
- `CheckBindSources` walks to the path bound for every row, by handle, without
  following a link in any component. A source Ataniq supplies below the state
  root is opened beneath the state root's handle, in one lookup that crosses no
  mount point (a mount point below the state root is refused); the state root's
  own path is first looked up from the root of the file system without following
  a link, and the folder found must be the folder opened by name. Any other
  source is looked up from the root of the file system in one `openat2` that
  follows no link (mount points are crossed there: the folder that holds a
  source may be a mount). For a row Ataniq supplies it then checks, on the
  descriptor it opened, that the source is a folder or a regular file, as the
  row binds. The type of a row of the host is not checked, and no content is
  read. A problem names the row by its inside path. This is the pre-check of
  the bind sources: the walk that decides is the pass-through step's (below).

`mountpoints.SourceWalks` names the walk of each row Ataniq supplies as data:
the folder to open by name, the path to walk beneath it and the type the source
must have (the state root and the whole path below it for a source below the
state root, the source's own parent folder and its name for any other). It
reads nothing. `ResolveSources` puts the same walk on each row it returns, and
`CheckBindSources` takes the place and the type of a source from it, refusing a
row Ataniq supplies that has none. `PlanWalks` gives the same walks in the type
the plan takes (`plan.Options.SourceWalks`), and the pass-through step makes
them.

**The walk that decides.** `CheckBindSources` stays as the pre-check. It runs
first, closes its descriptors when it returns and passes none on. The step walks
to every bind source Ataniq supplies once more, by handle, right before it
starts bubblewrap, and that walk decides: the descriptor it got is the one
bubblewrap is told to bind the row from, so what the name holds afterwards
changes nothing for the object that is bound (if bubblewrap mounts the object
behind the descriptor: an open point). A source that changed since the pre-check
is refused by the walk, or bound as the object the walk found. A source the walk
refuses (a link, a missing entry, another type, a mount point below its root, no
`openat2`) ends the step with exit 96, before bubblewrap is started and before
the report channel is opened for writing. The step is stricter than the
pre-check in one place: beneath the folder its walk starts from it crosses no
mount point, for any row, where `CheckBindSources` crosses mount points for a
source outside the state root.

**What is still opened or resolved by name, and why.** The state root: it is the
folder the walks start from, the nearest folder no sandbox can write. Only its
last component is protected by the open; `CheckBindSources` looks for a link
above it too, and `Check`, `Prepare` and `CheckOwnClone` leave that to the
caller. The root of the file system, `/`, for the lookups of `CheckBindSources`
that start there. The folder each walk of the pass-through step starts from
(ROOT): the step opens it by name, from the root of the file system, in one
lookup that follows no link on any component (`safefile.OpenRootNoLinks`; mount
points above it are crossed). That refuses a link on the way to ROOT and
protects nothing else above it, so ROOT and everything above it must be
Ataniq's: the plan and the holder choose it, the state root for a source below
it and otherwise the folder that holds the source. And every bind source, the
never-mounted paths and the state folders in `ResolveSources`, which resolves
names (`filepath.EvalSymlinks`) and opens nothing. That resolution is kept for
two things: the real path of a row of the host (`/usr`, `/etc/localtime` and the
like may be links of the host, which no lead writes), which is the path the plan
binds; and the comparison of real paths under the never-mounted rules and the
rules about other state. The path of a source Ataniq supplies has no component
inside a folder a sandbox can write (rule G1), so resolving its name reads no
link a lead could plant. No folder below the state root is opened by its name.

**The limit.** What the step's descriptor gives is that bubblewrap is handed the
object the walk found. Whether bubblewrap mounts the object behind the
descriptor, and closes the descriptor before the command inside starts, is not
shown by anything here (an open point). The rows of the host are still bound by
path: bubblewrap resolves each by name, from a real path that no lead writes.
And the walk of the step, like every check here, says what was there at that
moment, which is why every source and everything above it must be Ataniq's.

**The path that is bound is the path that is checked.** For a row bound by path,
bubblewrap binds the path the plan names and follows a link in it, so a source
that is checked and a different one that is bound is a check that did not
happen. For a row bound from a descriptor there is no second lookup by name: the
path the plan names for the row is the path the step walks to. For every row:

- a source Ataniq supplies (every row but the host's own) must be given as its
  real path. `ResolveSources` refuses a source whose real path differs from its
  lexical one, a link anywhere on it, naming the row and the real path. The
  plan's walk for the row leads to that source (`Build` refuses a walk that does
  not, and `Verify` takes the source of such a mount from the walk it reads back
  out of the step), the step walks to it as it is, with no link allowed on it,
  and checks its type, and `CheckBindSources` is the check before that walk, on
  the same path;
- a row of the host (`/usr`, `/etc/hosts`, `/etc/localtime` and the like), whose
  own name may be a link of the host that no lead writes, is bound from the real
  path that `ResolveSources` reported. The holder gives it to the plan
  (`plan.Options.HostSources`, which `plan.Build` requires for every host row it
  emits and `plan.Verify` checks), and `CheckBindSources` looks that real path
  up from the root of the file system.

**What the read-only binds do not protect against.** They are defence in depth.
A lead can rename `.git` (renaming the parent of a mount point is allowed) and
build another, and neither `Check` nor `CheckOwnClone` can tell a rebuilt `.git`
from the original. The primary rule is that no owner-side tool uses a lead's tree
(the lead-hosting design, section 3.3); nothing here enforces it. The checks are
made at one moment: a lead that runs between a check and the start can change what
it checked. The exclude check is textual, and a `.gitignore` of the tree can make
git show a placeholder as untracked, which is cosmetic. The records, requests
and mail folders lie in the lead's state folder, so the lookup from the state
root covers their paths; the holder makes them with mode 0700, and
`CheckOwnClone` checks their mode and owner with the tree, the home and the
config folder. The mailbox and the published folder, which are bound read-only,
are sources like any other: their paths and their type (a folder) are looked
at, and nothing here looks at their mode, owner or content.

A lead can also remove a cover whose mount point lies in a folder it can write,
and put a file of its own there (see
[Nested sandboxes](#nested-sandboxes-owner-decision-r17)). So `.git/config`,
`.git/hooks`, `.git/info`, the extra tree placeholders and, except in the user
mode of claude, the instruction file and the skills folder in the config folder
are what the lead is given at the start, not a guarantee about what a running
lead reads later: the SHA-256 hashes the start-up card carries are of the files
as they were handed over, not of what lies below the cover once the lead has run.
The covers whose mount point is on the read-only root (`/etc/passwd`,
`/etc/machine-id` and `/mnt` in the user mode, the managed-settings file, every read-only mount below `/ataniq`, `/coord`, and in
the user mode of claude the instruction file and the skills folder) cannot be
removed this way. The requests folder, the folder of the outgoing mail and the
Qargi records are read-write by design, below `/ataniq` too.

## A plain folder as the workspace

`profile.Inputs.Workspace` names the kind of the work tree. Empty or `clone` is
the lead's own clone, as described above. `plain-folder` is an ordinary folder of
the user at a place the user chose, outside the state root, with or without a
`.git`. Only this input chooses the kind: a clone that has lost its `.git` is
still a clone, and is refused. Only the [one-machine mode](one-machine.md) selects
the plain kind.

`profile.Inputs.Folder` gives the folder, the user's home folder and Ataniq's
runtime and settings folders. `profile.PlainFolder.CheckPlace` refuses:

- the home folder and every folder above it;
- a folder whose path has a component that starts with a dot (for a folder in the
  home, only the part below the home counts);
- Ataniq's state root, runtime folder and settings folder, and every folder in
  or above one of them;
- a system folder (`/etc`, `/usr`, `/var`, `/run`, `/opt` and the like) and
  every folder in one, unless the user's home lies there and the folder is in it;
- `/` and a folder directly on it.

The never-mounted paths and rule G1 apply as to every other row: the folder may
not touch a never-mounted path, and no other source may lie in it or above it.
Extra placeholders are refused, because each would be a file that Ataniq makes in
the user's own folder.

The folder is bound read-write at `/work/<project>`. When it has a `.git` folder,
the caller names the git metadata folder and the table has the same three
read-only `.git` rows as for a clone. When it has none, the caller names none and
the table has no `.git` row. The rest of the table is the clone's. The profile
digest names the kind, so the two kinds never share a digest. It does not name
the place.

`mountpoints.CheckPlainFolder` takes the place of `CheckOwnClone`, before
`Prepare` and before every start. It runs the rules about the place again on real
paths. It refuses a link at the folder or on the way to it, a folder of another
user and the root of a mounted file system. `Check` and `Prepare` look at all of
this but the owner. All three compare `.git` with the inputs: a `.git` folder
needs the git metadata folder, and no `.git` needs none. A `.git` file, a link and
a `.git/commondir` are refused, because git would then read a configuration that
no row covers. `Prepare` copies `config` and `info` from the folder once, before
the first run, and `hooks` is empty inside. The user's own hooks stay in the
folder and do not run in the sandbox. A later change the user makes to
`.git/config` is not seen inside. `Prepare` makes nothing in the folder but an
empty `.git/hooks` where a `.git` folder has none.

**What this kind gives up.** No owner-side tool uses a lead's clone. A plain
folder is the opposite: the user's own programs meet files the agent wrote. Treat
what is in it like a download.

- Links in the folder are the agent's to make, and can point anywhere on the
  host. Ataniq follows none of them. The user's editor, backup or `cp` may.
- Scripts, build files and editor settings in it can be the agent's. To open or
  build the folder can run them.
- The read-only rows protect `.git/config`, `.git/hooks` and `.git/info` only
  while they are in place. The agent can rename `.git` and make another, add a
  `.git/commondir`, or make a `.git` where there was none or in a subfolder. A git
  that the user then runs there can take its configuration, and so commands, from
  the agent. The next start refuses a `.git` that does not match the inputs or has
  a `commondir`. It cannot tell a rebuilt `.git` folder from the first one.

## The environment allowlist

The environment inside is set with `--clearenv` and one `--setenv` per entry.
Names, with their values where the profile fixes them:

| Name | Value |
| --- | --- |
| `HOME` | `/home/lead` |
| `TMPDIR` | `/tmp` |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME` | `/home/lead/.config`, `/home/lead/.local/share`, `/home/lead/.local/state`, `/home/lead/.cache` |
| `CLAUDE_CONFIG_DIR` or `CODEX_HOME` | the runtime's config folder inside (only the epoch's own) |
| `GIT_CEILING_DIRECTORIES` | `/work` |
| `GIT_CONFIG_GLOBAL` | `/ataniq/git/config` |
| `GOCACHE`, `GOMODCACHE` | `/home/lead/.cache/go-build`, `/home/lead/go/pkg/mod` |
| `PATH` | the inputs' value, else `/ataniq/qargi/bin:/ataniq/agent/bin:/usr/local/bin:/usr/bin:/bin:/home/lead/.local/bin` |
| `SHELL` | the inputs' value, else `/bin/bash` |
| `USER`, `LOGNAME` | `root` in the default mode, `lead` in the user mode, the owner's login name in the owner mode |
| `QARGI_LEAD` | `<project>-lead-<tag>` for a managed lead, where the tag is the first 16 hex digits of the instance authority |
| `QARGI_ACTOR` | when a coordinator label is declared, its parent is the qualified `QARGI_LEAD`, followed by the declared epoch (if present), feature and instance suffix |
| `HTTPS_PROXY`, `https_proxy`, `NO_PROXY`, `no_proxy` | only under a network policy with an egress proxy: `http://127.0.0.1:21443` for the two proxy names, and `127.0.0.1,localhost,::1` for the two others |
| `TERM` | the host terminal's value (required) |
| `COLORTERM`, `LANG`, `TZ` | the host's values, set only when the inputs give them |

At startup the daemon loads the instance identity from its state root. A
missing, damaged or unsafe identity refuses daemon startup. At launch the
daemon passes only the public tag to the holder in `ATANIQ_AUTHORITY_TAG`.
The holder uses the tag to construct `QARGI_LEAD`.
Offline and qualification profiles that omit the identity leave `QARGI_LEAD`
unset. The [instance identity guide](federation.md#instance-identity) gives the
shortening rule for long project names and an example coordinator label.

A profile may add names (`ExtraEnv`). **`PWD`** is not in the allowlist and a
profile that lists it is refused: bubblewrap keeps and sets `PWD` under
`--clearenv`, to the working folder, so the environment the agent sees is the
allowlist plus `PWD`. `plan.InsideEnvironment` gives that list, and assertion 2
compares the real environment with it, names and values.

**Refused names.** A name a profile adds is refused when it is not a plain
identifier of at most 64 bytes, when it is `SSH_AUTH_SOCK`,
`DBUS_SESSION_BUS_ADDRESS`, `XDG_RUNTIME_DIR`, `ANTHROPIC_API_KEY` or
`OPENAI_API_KEY`, when it ends `_API_KEY`, `_TOKEN`, `_SECRET`, `_PASSWORD` or
`_KEY`, when it starts `LD_`, `GIT_CONFIG_` (other than `GIT_CONFIG_GLOBAL`) or
`AWS_`, or when the profile defines it already. Names are compared in upper case.
Under a network policy with an egress proxy an added `HTTPS_PROXY`,
`HTTP_PROXY`, `ALL_PROXY` or `NO_PROXY`, in any case, is refused, and so is a
render gate folder.

**The list is a starting point for the owner.** It does not name every credential
or loader override, and the allowlist is what was chosen before any tool ran in
the sandbox. Case S5, which runs the bootstrap, the doctor, a test target and the
flow verbs inside, records the variables each tool needs and settles the list.

## Network and DNS

There are five network policies (`sandboxnet.LookupPolicy`). Scratch, canary
and qualification starts use `open`. Managed starts use `provider-only/2`.
`drop-local/1` and `provider-only/1` are earlier managed policies, and no start
uses them. Agents of the [one-machine mode](one-machine.md) use `provider-socket/1`
([below](#a-sandbox-without-a-network-device)). No file and no option chooses the policy. The parts on pasta and on
the `resolv.conf` below describe `open`.
[The network limit of a managed lead](#the-network-limit-of-a-managed-lead)
describes `provider-only/2`.

**pasta.** `sandboxnet.PastaArgs` returns `-f -q --config-net -t none -u none -T
none -U none --no-map-gw --`. That gives a private network namespace with
outbound traffic through NAT, no port forwarding from the host into the sandbox
(`-t none`, `-u none`), no forwarding from the sandbox to the host's loopback
(`-T none`, `-U none`), and no mapping of the gateway address to the host
(`--no-map-gw`).

The stated limits of `open`:

- Outbound traffic is not narrowed. Nothing restricts which destinations the
  sandbox can reach.
- NAT reaches the host's own non-loopback addresses, so a host service bound to
  all interfaces is reachable, and so is the LAN. Cases S2 and S14 record what is
  reachable.

**The `resolv.conf`.** Under `open` the holder writes the file the sandbox gets,
from `sandboxnet.Derive`:

- When the host's `/etc/resolv.conf` is the systemd-resolved stub (its real path
  is the stub file, or its only server is `127.0.0.53`), the file is derived from
  systemd-resolved's upstream file, `/run/systemd/resolve/resolv.conf`. Otherwise
  it is derived from the host file.
- Loopback servers are dropped (`127.0.0.0/8`, `::1` and IPv4-mapped loopback),
  and so are scoped, unspecified and other unusable addresses, and at most three
  servers are kept.
- When no usable server is left, the start is refused with the reason, because
  the sandbox has no route to a host loopback service and would have DNS that
  cannot work. So is a stub with no upstream file.
- Input is bounded before it is kept: at most 64 KiB and 512 lines, no NUL byte,
  a bounded search list and option list. What is dropped is counted in notes.

Two limits of the derivation are stated and not detected:

- The host resolver's policy is bypassed. Deriving from the upstream list and
  dropping loopback servers skips DNS over TLS, split DNS (per-link routing
  domains such as a VPN) and filtering. Names may go to the listed servers in
  clear, and names meant for an internal server may go to a public one.
- A nameserver that is one of the host's own addresses (a resolver on the LAN
  address, say) is accepted. Inside the namespace pasta configures, that address
  belongs to the namespace, so the queries go nowhere. The package does not know
  the host's addresses, so it cannot tell. Assertion 4, which resolves a provider
  host name from inside, is the check that would meet it.

### The network limit of a managed lead

Every managed start uses the policy `provider-only/2`. A managed lead has no
direct route out of the host and no DNS. Its one way out is HTTPS, through the
host's egress proxy, to the hosts of a fixed list at port 443. Four things set
the limit: the arguments of pasta, an address filter on the workload's unit, the
egress proxy on the host, and a vsock setting of the host. The managed
provisioning guide lists [what the limit needs on the host](managed-provisioning.md#what-the-network-limit-needs-on-the-host).
The earlier managed policies are described below.

**pasta.** The arguments are those of `open`, with `-T none` replaced by `-T
21443:127.0.0.1/841`, then `-4`. pasta binds port 21443 inside the sandbox and
connects each connection made to it to `127.0.0.1` port 841 on the host's
loopback, where the egress proxy listens. Inside, the port is reached at
`127.0.0.1`. With `-T` pasta takes no listening address: a word with an address
before the first port ends pasta at once, and with it the start. The address
after the colon is the target's, and it is allowed. That forward is the one way
from the sandbox to the host. pasta binds nothing on the host. With `-4` the
sandbox has IPv4 only and the tap has no IPv6.

**No DNS, and the `resolv.conf`.** The starter writes one fixed file,
`nameserver 192.0.2.53` and `options timeout:1 attempts:1`, and derives nothing
from the host. `192.0.2.53` is a documentation address and stands for no real
host. Nothing forwards or answers it, so a lookup inside fails after one short
try, and assertion 4 requires that a provider's name does not resolve. The
proxy, not the lead, resolves the listed names.

**The address filter.** Root's launcher sets `IPAddressDeny` and
`IPAddressAllow` on the workload's unit, in the call that starts it. systemd
applies them to the IPv4 and IPv6 sockets of the unit's control group. pasta and
everything that pasta starts are in that group. No request, file or option
changes the lists.

| List | Entries |
| --- | --- |
| Denied by the policy, IPv4 | `0.0.0.0/0` |
| Denied by the policy, IPv6 | `::/0` |
| Allowed | `127.0.0.1/32`, `::1/128` |

Every address but `127.0.0.1` and `::1` is denied. Inside the sandbox those two
are the sandbox's own, where the lead's test servers listen. A test server of the
lead uses `127.0.0.1` or `::1`, never another `127.` address, which the filter
denies. Outside, pasta runs in the same unit and reaches the host's `127.0.0.1`
for the one forwarded port, and pasta's arguments keep the lead from any other.

The launcher reads the host's addresses once for each start of a workload, before
it sends the start. The policy denies every address but loopback already, so
none of them is added to the lists. The read stays a check: the launcher
refuses with `unavailable`, and sends nothing, when it cannot read the
addresses, when one of them does not parse and when there is none. Such a
refusal writes one line with the reason to the launcher's journal, the line that
begins with `ataniq-launcher: start refused: unit`; the line names no address.

**The egress proxy.** It runs on the host under a locked system account of its
own, `ataniq-render-egress`, never as root: it refuses user 0. Root starts its
socket unit. It is the one service of all managed leads
([the egress proxy](render-broker.md#the-egress-proxy)). It listens on
`127.0.0.1` port 841. It opens a CONNECT tunnel only to the hosts of the
policy's list, at port 443, resolves them itself through systemd-resolved's
Varlink socket and signs every answer. The lead's environment names it
(`HTTPS_PROXY`, see [the environment allowlist](#the-environment-allowlist)).
The list is in `internal/leadsandbox/sandboxnet/provider_hosts.go`, and this
guide names no host. It holds two hosts that the provider itself operates and
documents. The API host takes the model requests and the client's account reads.
The login host renews the lead's login. No third party's host is on it, and no
host whose purpose is telemetry, error reports, updates or downloads. The
policy's values are frozen: another list is another policy with another name.

The proxy sees host names and decrypts nothing. It cannot separate the other
uses that the provider puts on a listed name, such as feature flags, event
logging and file storage on the API host and the developer console on the login
host. The client has switches that ask it not to use them. They are not a
control against a misled lead, which can write requests of its own.

The proxy's port is below 1024, so that no unprivileged account can bind it
while the proxy's socket unit is down. That holds only while the host's
`net.ipv4.ip_unprivileged_port_start` is above the port. At both starts, the
holder's and the workload's, the launcher refuses with `unavailable`, and writes
its line to the journal, unless the value is above 841. It refuses too when it
cannot read the value, and when the managed policy is unknown or not ready.

The signature of each answer is the policy's name and a digest of public values.
It finds a wrong setup, such as no proxy, a proxy of another list or a forward
that goes elsewhere. It does not find an impostor, because any listener could
give it. What keeps unprivileged accounts off the proxy's port is the port floor.

**vsock.** The address filter does not cover vsock, by which a virtual machine
can reach its host or the hypervisor. The host's setting
`net.vsock.child_ns_mode = local` does. With it, every network namespace that is
made afterwards from the host's, the one that pasta makes included, has a vsock
of its own that reaches neither. Root sets the value. The daemon, the launcher
and the probe only read and set nothing. The daemon reads it before it asks for a
start card and again before the bind. Another value, a missing file or an error
refuses the start. Before the card, the daemon's log has the line
`start plan of ROLE: refused vsock-mode`, and the desk gets a
general refusal.

If a check of the daemon after the card finds the value wrong, the daemon binds
nothing. What it says depends on the check:

- When the desk sends the approved start, and in a desk start's last recheck
  before the bind, the daemon reads the plan again. The log gets the same line.
  The desk gets a general refusal in the first
  case, and `not-done` with the reason `launch-changed` in the second.
- The check at the beginning of the drive ends the start as `not-done` with the
  reason `vsock-mode`. The reason is in the log for each start, in the line that
  begins with `managed start of PROJECT/lead, card` and holds
  `not-done, vsock-mode`, and for a desk start also in the receipt and the
  control journal.

The launcher's check is the trusted one. It reads the value before the start of
the holder and again before the start of the workload, and refuses with
`unavailable` if it changed after the daemon's last check. The daemon keeps only
that code, so the desk shows general words. The reason is then in the launcher's
journal, in the line that begins with `ataniq-launcher: start refused: unit`.

**The checks at each start.** Four parties check the limit. The first runs
before any card is raised:

1. The daemon's planner, at each start request. It refuses the start unless the
   card's egress text and revision are the policy's words, the host's port floor
   is above the proxy's port, and the proxy, asked for a name it refuses, answers
   with a signed refusal. The daemon logs `start plan of PROJECT/ROLE: refused
   CODE`, and the managed provisioning guide lists
   [the codes and their fixes](managed-provisioning.md#what-the-network-limit-needs-on-the-host).
   The check shows the socket, the service and the list. It does not show that
   the proxy can resolve or dial: a proxy that answers and cannot open the tunnel
   is found only by the probe, after the card is approved.
2. The launcher, as root, on the running unit. It proves that systemd holds
   exactly the two lists that were sent, that neither the unit nor a slice above
   it, up to `-.slice`, sets another address list, filter or accounting, and that
   the kernel has address filter programs on the unit's control group in both
   directions. The wait for the unit and the proof have ten seconds together. The
   daemon gets its OK for the workload only after the proof, and the holder
   releases the agent only after that OK. So the agent does not run under a
   filter that was not proved. A failed proof is `start-lost`: the daemon does
   not adopt the unit and closes the launch. Each proof writes one line to the
   launcher's journal, `network limit proven` or `network limit not proven` with
   the reason. The package comments of `internal/launcher` and
   `internal/authorityhost/netproof` have the detail.
3. The probe, inside the sandbox. Assertion 12 has five parts (see
   [The start-up assertions](#the-start-up-assertions)): the vsock mode of the
   sandbox's own namespace and a refused vsock connection; one empty datagram to
   each denied test address, each refused, which shows the filter at work from
   inside; a packet socket and a raw IPv4 socket, each refused, because either
   would send past the address filter; no DNS; and the forwarded port, which opens
   a tunnel to the lead's provider host with a signed answer and refuses three
   others, which shows that the forward reaches a proxy that serves this list.
4. The judge of the inputs file, in the prepare mode, the holder and the
   starter. The egress text and its revision on the start card must be the
   policy's, and a file with other words is refused (see
   [the card member](managed-provisioning.md#the-card-member)).

Every start, the stand-in's too, makes the proxy open one TCP connection to the
lead's provider host for the signed `200` of the probe's tunnel, and nothing is
sent on it. The proxy writes at most 10 refusal lines a minute for each account
and counts the rest as held. The checks use part of that budget:
[the managed provisioning guide](managed-provisioning.md#what-the-network-limit-needs-on-the-host)
says what is counted where.

No stop depends on the filter, on the vsock value or on a check. But the daemon's
own stop of a lead whose start is still being proven waits for the launcher's
reply to that start, up to the ten seconds.

**The earlier policies.** `provider-only/1` is the first form of
`provider-only/2`. It has another name, which also begins the proxy's signature,
another card revision (3, now 4) and the `-T` word
`127.0.0.1/21443:127.0.0.1/841`, with a listening address. pasta refuses that
word, so no start under it ever got past pasta. Everything else is equal: the
address lists, the hosts, the ports and the card text. `drop-local/1`, the policy
before both, denied the sandbox the host's own addresses, private and
metadata addresses and IPv6, forwarded DNS to the host's stub resolver and left
the rest of the internet open. No start uses either now, and a start card with
the revision of either is refused.

**What the limit does not do.**

- provider-only stops the login from reaching any host that the provider does
  not operate, by IP and by DNS. It does not stop a misled lead that runs its
  own program from passing the login to another customer of the provider through
  the listed API host, under an API key that the injected text itself supplies,
  with the login as content. That needs no entitlement of the owner's login.
  Where the provider's API offers server-side fetch, search or remote-connector
  features, the provider's servers can carry it on from there to any host. Only
  keeping the login outside the sandbox closes this: a broker on the host that
  adds the credential, and no such broker exists. The same way is open for the
  owner's files.
- A misled lead can use whatever the login's scopes allow in the owner's own
  account beyond the model, such as uploads, and sessions that run on the
  provider's side with a network of their own. Only a narrower login closes
  this.
- A login that leaves by one of these ways works for the thief until it ends,
  and the first refresh by either side ends the other's. A lead whose login
  suddenly reads as expired can mean a theft, not only a fault.
- A misled lead can use up or revoke its own login. The owner then signs in
  again.
- The proxy cannot see which host a request names inside a tunnel. That a tunnel
  to a listed host reaches no other host of the provider rests on the provider's
  servers.
- The client's switches are worth what the installed client is. Nothing here
  shows that it is the provider's own build.
- It holds only for managed leads. Scratch leads, canary leads and the
  qualification harness use `open`, and no filter is set for them. A scratch or
  canary start refuses another policy. The harness has no unit at all. A lead
  that started before managed starts changed to `provider-only/2` keeps the
  network it started with until it stops.
- A managed lead has no IPv6.
- The filter matches addresses. It does not match ports or names.
- That no TCP connection to an outside address goes out rests on the unit's
  lists, which the launcher proves. The probe tries datagrams only.
- One proxy serves every managed lead. Each account has its own 64 open
  connections, so one lead cannot take another's, but the 512 of all accounts
  together and the one process stay shared.
- A compromised pasta, which runs in the unit and outside the sandbox, can reach
  any service on the host's `127.0.0.1` and `::1`.
- The signature is public, so a program of root that listens on the proxy's port
  can give it.
- What the filter programs in the kernel filter rests on the settings that systemd
  shows, not on the kernel's answer. The kernel says only that they are attached.
- The vsock setting closes vsock for the sandbox only. The holder and the unit's
  own programs outside the sandbox stay in the host's network namespace.
- The daemon and the launcher each read the vsock value of their own network
  namespace. That is the right one only while the unit of each shares the network
  namespace of PID 1. The value shows what a new namespace would get, not that the
  agent runs in one. Assertion 12 reads the mode of the sandbox's namespace itself.
- The checks are made at the start. Nothing checks the limit again while the lead
  runs.
- Inside the sandbox pasta copies the host's own address, and the filter denies
  it. A program inside should use `127.0.0.1` or `::1` for its own servers.
- Nothing here is a qualification. No qualification record exists for the limit.

The unit proof of the dev launch kit exercises the filter and pasta's options on
a unit of its own: see
[the network cases](../qualification/devlaunch/README.md#the-network-cases).

### A sandbox without a network device

Under the policy `provider-socket/1` no pasta runs and `--share-net` is not passed,
so `--unshare-all` gives the sandbox a network namespace that has loopback only.
Only the [one-machine mode](one-machine.md) selects this policy.

The one way out is the socket of an egress proxy that serves this agent alone.
`profile.Inputs.EgressSocketDir` names its folder on the host. The folder is bound
read-only at `/ataniq/egress`, and the socket in it is `egress.sock`. The folder
lies outside the state root, and no other row shares it. `HTTPS_PROXY` is
`http://127.0.0.1:21443`: a forwarder inside has to listen there and connect to
the socket.

The plan has no pasta part and starts with the pass-through step. `Build` and
`Verify` refuse a pasta path in the options, a start without Ataniq's own seccomp
filter (by its SHA-256, `plan.FilterSHA256`) and a start without a gate. `Verify`
also refuses any pasta word and `--share-net` under this policy, and a plan
without pasta under every other. The plan does not show the forwarder, and it does
not read the filter's file. Both are the work of the start,
`sandboxstart.RunLocal`.

## The probe

`ataniq-probe` is a static program, built without cgo, with two modes. It exits
95, 96, 97 or 98 and otherwise replaces itself with the command it was given (or,
when `setsid` is refused, runs it as a child and exits with its status, or 128
plus the signal number; see below).

**Pass-through mode** (`pass-fds [--read FD=PATH]... [--write FD=PATH]...
[--walk-dir FD ROOT REL]... [--walk-file FD ROOT REL]... -- COMMAND ARGV...`)
runs on the host between pasta and bubblewrap. FD is 3 to 1023, each at most
once whatever the option, and at most 128 descriptors are given in all, counting
every option: the cap is hard (see "The source walks and the descriptors" for
the number). A `--read` file is opened read-only and must be a regular file; a
`--write` file is opened write-only, appending, never created and never
truncated, and must be a regular file or a FIFO. Links are not followed at the
last component. A FIFO that no process has open for reading is refused at once,
so the holder opens its reading end first.

A walk is a bind source of the plan, reached by handle: `--walk-dir` for a
source that must be a folder, `--walk-file` for a regular file. ROOT is the
folder the walk starts from and REL the path of the source beneath it. For each
walk the step opens ROOT in one lookup that follows no symbolic link in any
component (mount points above ROOT are crossed), opens REL beneath that handle
in one `openat2` lookup that follows no link on any component, the last
included, and crosses no mount point, with `O_PATH` (so a FIFO does not block it
and a device's own open does not run), reads the type from the descriptor that
lookup returned and refuses anything but a folder or a regular file as the
option says. No content is read. It keeps a descriptor of its own on that
object. The walks are made first, before any `--read` or `--write` file is
opened, so a refused source ends the step before the report channel has been
opened. There is no fallback to a path-based open: where `openat2` is not
available the walk is refused.

Each descriptor, of a file or of a walk, is placed at exactly its number, every
other descriptor above 2 is made close-on-exec, and the command is executed.
Whether the command, bubblewrap, then binds the object behind a descriptor and
closes it before it starts what runs inside is not something the probe answers:
a qualification item. The checks on a `--read` or `--write` path are not atomic
with the open, so every such path must lie in a folder only the holder can
write. That rule is about those two options only: a walk has no such gap below
ROOT, because its lookup and its check are on one descriptor. Above ROOT a walk
refuses a link and nothing else, so ROOT and the folders above it must be ones
no sandbox can write; the plan and the holder choose ROOT. A number that is one
of the Go runtime's own descriptors is refused. The probe is built with the runtime's
cgroup-aware `GOMAXPROCS` turned off (`containermaxprocs=0`), so that the
runtime does not keep the cgroup's `cpu.max` open at the lowest free number when
the probe runs in a cgroup that has the cpu controller; the only descriptors the
runtime holds are the poller's. A `GODEBUG` setting in the probe's environment
overrides this, so the probe must not be started with `containermaxprocs=1`.

**Inside mode** (`--spec PATH --report-fd N [--release-fd M] -- AGENT
ARGV...`) runs inside the sandbox as the program the plan starts last. In order,
it marks the report descriptor close-on-exec; with `--release-fd`, marks the
release descriptor close-on-exec and checks that it is the reading end of a pipe
or FIFO, open read-only (anything else is exit 98, before any report); checks
that the agent is an executable regular file; reads the spec (a regular file of
at most 256 KiB, decoded strictly); runs assertions 1 to 8, 11 and 12 against the
real system; writes the report; judges it; with `--release-fd`, closes the
report descriptor and waits for the release frame; gives the agent a session;
and executes the agent. Without `--release-fd` the agent is executed at once
after a report that passes, as before; nothing passes the option yet.

**The report channel contract.** The probe writes exactly one line, the report, to
the report descriptor, on success and on failure, and no other byte, then or
later. The holder takes one accepted line as the signal that the probe has
reported. It does not wait for end-of-file, because bubblewrap's own processes may
keep a copy of the descriptor open, so no end-of-file may come while the sandbox
lives. A second line or any further byte after the line is a failure of the start.
A line seen anywhere else, the terminal in particular, is display only: the lead
writes to the same terminal after the exec and can print the same prefix, and the
report's digest is readable by the lead, so neither authenticates anything.

**The release channel.** The release descriptor is optional. With one, the probe
starts the agent only after exactly one complete release frame on it, the 166
bytes of `assert.ReleaseFrame`: `ATANIQ-PROBE-RELEASE v1 spec=SPEC
report=REPORT` and a newline, where SPEC is the spec's digest and REPORT the
SHA-256 of the exact report line. It reads one byte at a time, compares each at
once, and reads at most 166 bytes, so a second frame is never consumed. It has
no timer: the holder ends the wait by closing its end or stopping the sandbox.
End-of-file before the whole frame, a byte that differs, or a read error is exit
95 with one line, and nothing is executed. The release descriptor is closed
before either launch path, and also, unread, when the checks fail. The frame
carries no secret: what binds it to the attempt is the private descriptor, of
which only the holder holds the write end. A FIFO whose writer is not yet open
reads as end-of-file, so the holder opens its write end before it starts the
sandbox; which other processes hold a copy of the write end is a qualification
item, as for the report channel.

**Exit codes.** 95: the inside mode was given a release descriptor and it
reached end-of-file, broke off or did not match before a complete release frame,
or could not be read; nothing was executed. 96: the pass-through mode refused a
bind source in its walk;
standard error holds one line that names the option, the descriptor, the reason,
ROOT and REL, nothing was executed, and bubblewrap was not started. 97: the
inside checks did not pass; the agent is not started, and standard error lists
the problems (display only). 98: a usage error, or a failure to do what the
command is for (in the pass-through mode, any error but a refused walk). A
refusal before the report (a usage error, a report descriptor that is not open,
a release descriptor that is refused, an agent that cannot be executed, a spec
that is refused) writes nothing to the channel, and the holder sees the exit status alone. A file the kernel does not
accept as a program fails after a good report with the same 98, which a holder
cannot tell from an agent that started and exited 98. How pasta passes on the
status of the pass-through step, 96 included, is not shown by anything here (an
open point).

**Session and controlling terminal.** When descriptor 0 is a terminal, the probe
gives the agent a new session with that terminal as its controlling terminal
(`setsid`, then `TIOCSCTTY`; variant B of the spike). If `setsid` is refused
because the probe leads a process group, it runs the agent as a child in a new
session, forwards `SIGTERM`, `SIGINT`, `SIGHUP` and `SIGQUIT`, waits, and exits
with the child's status. When descriptor 0 is not a terminal, it says so on
standard error and skips the step. It never issues `TIOCSTI`. A failure to get the
terminal when there is one is exit 98.

## The start-up assertions

The holder's start sequence lives in `internal/leadholder/sandboxstart`.
Its untagged importer, `cmd/ataniq-probe`, runs the workload half and the
managed prepare step. Only `canary_linux.go` and the canary-mode tests need
the canary tag. That file handles the canary root check, layout-role rule
and exception to assertion 10. The exception holds only while the start is
given no record store: a store whose lookup fails refuses the start. The
counterpart `canary_off_linux.go` rejects canary inputs before any step and
excuses no assertion.

The table in `assert` has twelve assertions. The first eleven are those of the
design (revision 4, section 3.8). The design lists the eleventh between 7 and 8;
the table keeps its number. Assertion 12 is not in the design. It came with the
network limit of managed leads. The probe makes the inside half of each that has
one (1 to 8, 11 and 12), once each, before it executes the agent. After the report
and any required delivery check, the managed holder calls `assert.RunOutside`
for the outside halves of 1, 3, 5 and 7, then 9 and 10. It adds them to
the probe's results and judges the whole. The report has no field that
says the sandbox as a whole passed or is supported.

"One machine" in the table marks the form that a check has in the one-machine
mode: the start of `sandboxstart.RunLocal`, under the policy `provider-socket/1`.

| No. | What is checked | Where |
| --- | --- | --- |
| 1 | The attach and control sockets and the holder's state are not visible inside, and the host's recordings folder, when the commands name one. One machine: also, no descriptor is open inside but the terminal's, the listed ones and the Go runtime's own. | inside and outside |
| 2 | The environment inside equals the profile's allowlist (plus `PWD`), and in every identity mode the five capability sets (`CapInh`, `CapPrm`, `CapEff`, `CapBnd`, `CapAmb`) are zero and `NoNewPrivs` is 1. In the user mode the ids inside are the fixed ones, and `/etc/passwd` and `/etc/group` are the sandbox's own files, byte for byte, and read-only. There, too, `/etc/machine-id` has the form of an id made for a lead and is the one of the spec, and `/mnt` is empty: each is a read-only mount of its own, and the folders above it are on the read-only root. `/var/tmp` and `/run/lock` are each a tmpfs of its own, empty at the start and writable, and `/var` and `/run` hold nothing that the start does not put there. | inside |
| 3 | One host loopback port and one host abstract socket are unreachable. | inside and outside |
| 4 | A provider host name resolves. Under a policy with an egress proxy the name must not resolve: the lookup fails at once. | inside |
| 5 | `dev.tty.legacy_tiocsti` is 0, or the seccomp filter is loaded. One machine: the filter is loaded and refuses `TIOCSTI` with `EPERM`, whatever the sysctl says. | inside and outside |
| 6 | The owner's real provider folders, `~/.ssh`, the owner's checkout and the other runtime's config folder do not exist inside. | inside |
| 7 | Before the sandbox starts, with the previous instance proven stopped, the holder's walk of 3.6 found no symlink or wrong type at any bind destination inside a lead-writable folder. Inside, the tree is the lead's own clone, and its `.git/config`, `.git/hooks` and `.git/info` are not writable. One machine: the tree is a plain folder of the user; the three paths are not writable if it has a `.git` at the start, and otherwise there is no `.git` inside. | inside and outside |
| 8 | The managed-settings file is present and read-only; for claude it contains the guard hook. In the user mode of claude the lead's instruction file, which is not empty, and its skills are there too, read-only and on the read-only root, and an empty file and an empty folder cover their places in the config folder. | inside |
| 9 | The role lock is held, and lingering is on. One machine: the role lock is held and the holder runs in the agent's own unit, `ataniq-agent-NAME.service`; lingering is reported, not required. | outside |
| 10 | A current qualification record exists for this runtime, version and profile digest. One machine: there is no record store, so the result is always not-checked; the start excuses this one result and says that nobody outside the project has audited the sandbox. | outside |
| 11 | The four parent folders of 3.3 are present; `/ataniq/mailbox` and `/coord` are not writable inside, and no coordinator's tree or home is visible. | inside |
| 12 | Each denied sentinel address of the network policy refuses an empty datagram; the namespace's vsock mode is local and a vsock connection to the hypervisor and the host is refused. Under drop-local/1 the allowed address takes a datagram. Under a policy with an egress proxy there is no allowed address, raw sockets are refused, there is no DNS, and the forwarded proxy port opens a tunnel to the provider host with the policy's signature and refuses the listed refusals. The policy open asks for no limit. One machine: loopback is the only device and there is no route, so each denied address refuses with `ENETUNREACH`; packet, vsock and raw IPv4 sockets are refused, and no vsock mode is read; there is no DNS; the proxy is asked over its Unix socket, not a forwarded port. | inside |

The spec and the report are both version 3 since assertion 12. The holder, the
probe and the starter must come from one build. A spec or a report of an older
version is refused, but the version does not show every difference: the
capability check of assertion 2 came without a new one. In the root and the owner
mode, whose spec did not change, an older probe is accepted and reports assertion
2 without that check.

What the checks do and do not show, from the package:

- **Assertion 1** looks in the mount table for the holder's and owner's paths
  (by text) and compares the device and inode numbers the holder recorded, for
  those paths and their parents, with those of every mount point of the table and
  of the lead's home, config folder and tree. With no identity listed it is
  not-checked, never ok. Whether device numbers match between the holder's reading
  and the probe's, a btrfs subvolume layout in particular, is a qualification item.
  The list holds those paths and their parents, not their descendants: a bind of
  a folder below a listed path (say below the owner's `.ssh`) from a file system
  not mounted at `/` (a separate `/home`, a btrfs subvolume) has a mount root the
  text check cannot relate, and its identity is not listed, so neither comparison
  finds it. That is a limit of the assertion and a qualification item.
  The list also leaves out the host's `/` itself, so when the recordings lie on
  the file system mounted there, a second mount of it, bound at its root, would
  show the recordings folder as an ordinary folder that these checks do not see;
  only root can make such a mount, and the mode of each project's folder in the
  recordings folder still keeps the workload out.
- **Assertion 3** is made on both sides. The probe dials the canary's addresses
  and classifies the failure. The canary is a loopback TCP listener (a second on
  `::1` when the host has IPv6 loopback) and an abstract socket, which the holder
  owns and which count the connections they accept. After the probe's report the
  holder drains each listener's accept queue until the kernel reports it empty.
  Each accepted or aborted connection counts as a hit. Any hit fails assertion
  3. An incomplete drain leaves a zero count not-checked. That count is the
  evidence independent of the probe's own judgement, and a timeout is weaker
  evidence than a refusal and rests on it. The managed holder checks the queues
  again after the release decision, immediately before writing the release
  frame. A hit observed by either check refuses the start. A connection that
  arrives after a listener's last empty read is not counted before the frame.
  An incomplete final check also refuses the start with `outside-failed`, and
  the gate receives no release frame.
- **Assertion 5** accepts the sysctl reading 0 and nothing else when the profile
  names no seccomp filter, because a filter that something else loaded is not
  evidence that `TIOCSTI` is blocked. When a filter is named, the probe requires
  that one is loaded; it does not verify from inside which one.
- **Assertion 7** is checked on both sides. The outside half is the start walk
  (`mountpoints.Check`). `assert` does not make the walk: the holder makes it
  and gives what it found as a fact (`assert.StartWalk`), which
  `assert.CheckStartWalk` turns into the result. It is ok only when the walk
  was made to its end, the previous instance is proven stopped (its unit gone
  and its control group empty, or the lead has no previous instance) and
  nothing was found; failed, with the first path, when the walk found a
  problem; and not-checked for a walk that was not made or was made while a
  process of the lead may remain. The package takes the holder's word for
  both: it cannot see whether the walk was made or the instance stopped. The
  inside half shows that each of the three paths is on a read-only mount, that
  no read-write mount lies at or below it, and that a write is refused. The probe
  checks that `.git` is a folder; that the tree is the lead's own clone is the
  check of `mountpoints`. Where the kernel gives no mount ID (before Linux 5.8)
  the inside result is not-checked.
- **Assertion 8** shows that the managed-settings file is a regular file on a
  read-only mount and holds the marker text. It does not parse the file: a file
  that holds the text where it does not make the hook active passes. In the user
  mode of claude it also shows, for the instruction file at
  `/etc/claude-code/CLAUDE.md` and the skills folder at
  `/etc/claude-code/.claude/skills`, that each is a read-only mount of its own,
  that every folder above them lies on the root's own mount, that this mount is
  read-only, and that the instruction file holds at least one byte; and that the
  covers in the config folder are an empty file and an empty folder, read-only
  mounts too. It compares no content: the hashes on the start card are of the
  sources outside. What it says of the empty covers is true at the start only,
  since a lead can remove them later. The spec names the two places
  (`managed_instructions` and `managed_skills`), and only in this mode. The
  holder refuses a starter's spec without them, or with another place.
- **Assertion 10** is looked up through an interface, `QualificationRecords`.
  A record counts when it is for this runtime, this version and this profile
  digest, has a recording time and a harness version, is not dated after now and
  has not expired. A missing or stale record fails the assertion, blocks the
  start and is meant to show in the console as unsupported
  (`assert.ConsoleUnsupported`; no console view uses it yet). No store is
  built, so the harness records the result as not-checked.
- **Assertion 11** shows that each of the four parent folders
  (`/ataniq/requests`, `/ataniq/mailbox`, `/ataniq/mail` and `/coord`) is a
  folder and a mount of its own; that `/ataniq/mailbox` and `/coord` are
  read-only in the way of assertion 7; and that `/ataniq/requests` and
  `/ataniq/mail` are on a mount that is not read-only and are writable by
  `access(W_OK)`. It says nothing about what is in them. That no coordinator's
  tree or home is visible is looked for in the ways of assertions 1 and 6, with
  the same limits, through two keys of the spec. `coordinator_paths` lists the
  two roots of the layout, `<state>/coords` and `<state>/coord-login`: they
  must not exist inside, and no mount may be related to them by the text of
  its root, source or mount point. `coordinator_identities` lists device and
  inode pairs, at most 1024: no mount point (the first 2048), none of the four
  folders and no entry of `/coord` may have one of them, and with none listed
  the assertion is not-checked, never ok. The probe also lists `/coord` (at
  most 4096 entries; with more the assertion is not-checked) and fails an entry
  that holds `tree` or `home`. The limit: the identities are a snapshot, taken
  when the spec is written, of the roots, their ancestors and the folders of
  the coordinators and shared logins the holder listed then. A coordinator
  made later is not in the list, and its tree or home, bound from a file system
  that is not mounted at `/`, is found by neither comparison. Because the
  comparison by text includes mount points, a state root that lies below a
  path that is a mount point inside (`/tmp`, say) fails the assertion, by the
  same rule assertion 1 has for the holder's paths.
- **Assertion 12** asks nothing for the policy `open`: the result is ok with the
  words `no limit asked for`, no datagram is sent and no socket is made. An
  earlier managed policy, `drop-local/1`, asked for two parts: the datagrams,
  with one allowed address that had to take a datagram, and vsock. For
  `provider-only/2`, the policy of every managed start, it has five parts. The
  probe makes all five, and all must hold.

  **Vsock.** The probe reads the vsock mode of the sandbox's own network
  namespace, `/proc/sys/net/vsock/ns_mode`. It must be `local`. `global` is
  failed. A file that is missing or says anything else is not-checked. In these
  cases no vsock socket is made. Then the probe asks for one vsock connection to
  the hypervisor (CID 0) and one to the host (CID 2). `ENETUNREACH` is the refusal
  that is ok. `ENODEV` from the hypervisor means that the machine has no
  transport to one: that is ok too, and the host is not asked. A connection that
  is made or in progress is failed. Any other error is not-checked. The probe
  sends no byte on a connection.

  **Datagrams.** The probe sends one empty UDP datagram to port 9 of each
  sentinel, each from a new socket. There is no allowed address, so no datagram
  leaves the host when the filter works:

  | Sentinel | ok | failed | not-checked |
  | --- | --- | --- | --- |
  | Denied IPv4: `10.0.0.9`, `100.64.0.9`, `169.254.0.9`, `172.16.0.9`, `192.0.0.19`, `192.168.0.9`, `198.18.0.9`, `168.63.129.16`, then `192.0.2.1`, `198.51.100.9`, `203.0.113.9` and `192.0.2.53` | `EPERM` | the datagram was sent, or any other error, `EACCES` and `ENETUNREACH` included, or a socket that cannot be made | none |
  | Denied IPv6: `2001:db8::9` | `EPERM` or `ENETUNREACH` | the datagram was sent, or any other error | none |

  **Raw sockets.** The probe asks for a packet socket and a raw IPv4 socket. Each
  must be refused with `EPERM`: either would send a packet that no address
  filter of the unit sees.

  **DNS.** The file `/etc/resolv.conf` must be the policy's, byte for byte. A TCP
  connection to `127.0.0.1` port 53 must be refused. A datagram to `127.0.0.53`
  port 53, the host's stub resolver as the sandbox would name it, must be refused
  with `EPERM`.

  **The proxy.** The probe asks `127.0.0.1` port 21443, the forwarded port, for a
  tunnel to the lead's provider host at port 443. The answer must be a `200`
  signed for the policy. It then asks for three tunnels that must each be refused
  with a signed `403`: one to an address, one to a name that is in no list, and
  one to the first listed host at port 80. A finding names the target and never
  quotes the answer.

  An answer of the datagram, raw socket, DNS and proxy parts that is no proof is
  failed, not not-checked. The vsock part keeps not-checked. Both refuse the
  start. The probe makes no TCP connection to an address that is not loopback.

  A not-checked result refuses the start as a failed one does. The managed holder
  compares the starter's spec with its own policy before it accepts it: the
  policy's name, the denied addresses in their order and the allowed address,
  which is none under `provider-only/2`. Another spec is refused with
  `spec-refused`.

  What the datagrams do not show:
  - "Sent" means only that the kernel took the datagram, because UDP gives no
    answer. Under this policy it is failed.
  - It says nothing about the host's own address.
  - The starter writes the probe's spec file apart from the bytes it sends to the
    holder, and the report carries only the profile digest. So the holder's
    comparison covers the bytes that were sent, not the file that the probe read.
  - A firewall of root on the host can give `EPERM` too. So the check shows that
    an address is refused, not who refuses it. The launcher's proof is the
    evidence for the unit's filter.
  - It tries fixed addresses, not every address, and no TCP port outside
    loopback. No datagram goes to an allowed address. The DNS and proxy parts
    show that an allowed address is let through: both connect to `127.0.0.1`, the
    DNS part at port 53, where it passes only on a refused connection. `::1` is
    not tried.
  - The IPv6 datagram does not exercise the unit's IPv6 deny. Under pasta's `-4`
    it fails for want of a route first. That a managed lead has no IPv6 rests on
    `-4` and on the launcher's comparison of the lists.
  - The datagrams are real. In a start without the filter the denied ones are
    sent too, before the start is refused.

  What the vsock part does not show:
  - It rests on the host's setting. The mode file exists only on a kernel with
    vsock namespaces and while the vsock module is loaded.
  - The vsock loopback (CID 1 and the machine's own CID) and other guests have no
    sentinel, because a refusal there looks the same in both modes. They rest on
    the mode and on the launcher's read of the host's setting.
  - It shows that the namespace refuses, not that nothing listens.

  The check is strict by decision. A kernel without IPv6 (`ipv6.disable=1`), a
  sandbox without any IPv6 address, not even `::1`, or a seccomp filter that
  refuses IPv6 sockets fails the datagram part, and a seccomp filter that refuses
  vsock sockets leaves the vsock part not-checked. Either refuses every managed
  start.

**What `not-checked` means.** A check that cannot be made (a file that cannot be
read, a mount table that does not parse, a dial that failed for a reason that
does not show the address unreachable, a vsock connection that failed with an
error that does not show the limit) is reported as not-checked, with the reason.
It is not ok. `Failed` treats it as a failure, with one exception: the spec may list
assertion 4 as optional, and only its own result is then excused. No other
assertion may be listed, a failed result is a failure whatever the spec says,
and a missing result is a failure. A managed start has no such exception: the
holder refuses a starter's spec that lists any assertion as optional
(`spec-refused`). The text of a detail may quote what a lead or the host
controls, so it is escaped and cut to a bounded length. The checks run once,
before the agent starts; they say nothing about what the agent does after.

**Where the reason of a refused managed start is.** The dev launch build writes
the step and its detail to the journal of the holder's unit, in the line that
begins with `ataniq-holder: dev: refused at`. It sends that line once and does not
wait for the journal. That build excuses a missing qualification record, so when
the judgement of the whole report refuses a start, the answer is that of the
check that refused it: `inside-failed` when a check inside the sandbox failed,
otherwise `outside-failed`, also for an inside check that could not be made.
Every other build answers `not-qualified` there while no qualification record
exists, whatever else failed. No answer names the assertion, so the journal line
is still the place to look. A starter that refuses early, for example for a
missing stamp or a held lock, can end the workload's unit before the launcher's
proof: the desk then shows the start as `uncertain`, and the launcher's journal
says `network limit not proven` with the reason `the unit ended before the
proof, which says nothing about the network limit`. The starter's own reason, a
code and a step, is in the journal of the holder's unit, in the line that begins
with `ataniq-holder: dev: the workload said:`.

## Reading lead-writable folders without following links

`safefile` is the owner-side way to read or prepare a folder a lead can write. The
caller opens a folder handle once, with `OpenRoot` on a path it owns (only the
last component is checked) or with `OpenRootNoLinks` on a path that is expected
to be a real path (see below), and every access goes through `openat2` with
`RESOLVE_BENEATH`, `RESOLVE_NO_SYMLINKS`, `RESOLVE_NO_MAGICLINKS` and
`RESOLVE_NO_XDEV`, relative to that handle. It offers
reads (a regular file up to a cap, a folder listing up to a count, `Lstat`) and
the writes the mount-point work needs (`MkdirAll`, `WriteFileExclusive` which only
creates, and `AppendFile` for an existing regular file), `Sync` (fsync of a file
or folder) and `RenameNoReplace` (one name to another in the handle's folder,
which never replaces), and no replacing rename, remove or truncate.

Three methods open an entry beneath the handle and keep its descriptor, each in
one lookup with the type checked on the descriptor it got. `SubRoot` opens a
folder as a new handle, for a caller that looks at a folder and then works in
it: every later call is beneath the folder that was looked up, whatever happens
to its name afterwards. `OpenDirHandle` and `OpenFileHandle` open a folder or a
regular file with `O_PATH` and return an entry handle, for a caller that hands
the entry on (a bind source given to a child process): what it checked is the
descriptor it passes. None of the three crosses a mount point, and an entry
handle on a file refuses neither a size nor a hard-linked file, as it reads
nothing. The descriptor is close-on-exec, so no child inherits it by itself.
`Handle.Dup` gives the caller a descriptor of its own on the same object,
close-on-exec too, which it places at the number a child process is to inherit;
the number `Handle.Fd` returns stays the handle's and ends with its `Close`, so a
caller that hands the object on takes the duplicate and closes the handle.

`OpenRootNoLinks` is for a folder that a bind source is walked from, which is
not the caller's own choice of path. It looks the whole path up from the root of
the file system in one `openat2` that follows no symbolic link on any component,
and the handle is the descriptor that lookup returned. Mount points above the
folder are crossed, because the folder may be on any mount; below the handle the
rules are those of any other `Root`. The pass-through step opens the ROOT of
each walk this way.

**What it guarantees.** A symbolic link is refused, even when it points back
inside the folder or nowhere; a link in a parent component is refused by every
method. A path that is absolute, has `..` or is not clean is refused before any
system call. A file is checked on its open descriptor: a FIFO, device, socket or
folder is refused, and the open cannot block on a FIFO or a leased file. A file
over the cap is refused, not truncated, even if it grew while it was read. A
mount point below the handle is refused. A regular file with more than one hard
link is reported, and `RefuseHardLinks` makes a read refuse it; an append always
refuses it. Every refusal names its reason and matches one of the package's
errors. When `openat2` does not work (an old kernel, a seccomp filter that denies
it), `OpenRoot` and `OpenRootNoLinks` fail with `ErrUnsupported`; there is no
fallback to a path-based open.

**What the caller must still do.** For `OpenRoot`, pass a path whose parents it
owns: only the last component is checked. `OpenRootNoLinks` refuses a link on
every component and adds nothing else: whoever can write a folder above can
still rename what the path names, so the parents must be the caller's there too.
Keep the owner's state folders on a file system mounted `nodev`, because a
device node is opened before `fstat` can refuse it. Check again, right before
use, a path it will later use by name (a bind): the end check of `MkdirAll`
holds only at that moment, and folders made after a move stay where the moved
folder went. Expect that a raw error number (`EACCES`, `ENXIO`, `EPERM`,
`EAGAIN` for a leased file) can come instead of a package error from the open of
a device or a leased file. The package does not protect against changes made by
someone with owner rights to the folder behind the handle.

## The profile digest

`profile.Digest` is the SHA-256 of a canonical, versioned encoding. The profile
version is 5: the digest names the network policy. The tables are those of
version 4, the layout of revision 4 of the design, in which every table has
the rows of the four parent folders and of the Qargi records, and the git
identity is bound as its folder. The digest covers the
profile version, the runtime and its pinned version, the identity mode; the
bubblewrap flag set; the bind table (every row's kind, inside path, source role,
link target and flags, with the project replaced by a token and a host path by its
role); every environment name and the value of every variable whose value the
profile defines; the SHA-256 of the seccomp file (or "none") and of the
managed-settings file, as the caller gives them; and the network policy: its
pasta arguments, its name, its deny and allow lists, its fixed `resolv.conf` and
its sentinels with their port. The host's own addresses, which the launcher adds
to the deny list at a start where the policy leaves them open, are not in the
digest. `provider-socket/1` adds that there is no network device and the place of
the egress socket inside. A plain folder as the workspace adds the name of its kind. A clone adds
nothing, so its digest is what it was before there were two kinds.

The digest includes the managed `QARGI_LEAD` naming rule. The concrete lead
name is supplied at launch. Recompute existing profile digest pins before
the next managed start.

It does not cover host paths (the state root, every bind source, the paths of the
seccomp and managed-settings files), the role and the project, the owner's ids and
login name, the values the host terminal or the lead gives (`TERM`, `COLORTERM`,
`LANG`, `TZ`, and `USER` and `LOGNAME` in the owner mode), or the
content of the folders and files bound from the host except the two whose
SHA-256 the caller gives (the lead skills, the instruction file, the agent and
Qargi installs, the probe, the spec, the git identity file and the records).
The content of a `resolv.conf` derived from the host's is not covered; the fixed
content of a managed policy's `resolv.conf` is, and so are the passwd and the
group file of the user mode. The machine id of the user mode is covered by its
row and by the version word of its rule, not by its value: the value differs by
host and by workspace, and the digest must not. Assertion 2 and the holder hold
the value. That `/mnt` is empty is covered by its row, whose source role is
`empty-mnt`. That the two covers in the config folder are empty is
covered by their rows, whose source roles are `empty-instructions` and
`empty-skills`. The digests of the other two modes hold nothing of
them. The package does not compare the two given
digests with the files. It does not cover what the host really is, or what the
sandbox then allows: the network policy is covered as it is asked for, not what
the network reaches.

So a digest names a profile, not a host. It is the key a qualification record is
kept under, and the record says what was checked.

## Open points

For the owner (O) and for qualification (Q). Each is stated in the package named.

1. **The profile itself (O).** This whole proposal awaits the owner's decision on
   the profile (Q1).
2. **Nested sandboxes and the kernel surface (O, Q).** R17 leaves user namespaces
   available inside, a larger kernel surface than with them disabled, and the
   root mode never limited it: a bare nested namespace starts in either mode,
   only the bubblewrap tools differ. Case S8 measures the surface, and what a
   nested namespace can do to the lead's mounts.
3. **The identity inside (O, Q).** The default identity is UID 0 inside; tools
   that run as UID 0 are untested, and the bubblewrap sandboxes a lead's tools
   start do not come up under it (a bare nested namespace still does). The user
   mode is for a lead whose tools need bubblewrap. A program may treat an ordinary user
   differently from root: an agent that refuses its bypass mode as root does not
   refuse it for that reason here, so the managed settings must keep it off.
   Which mode is the default is the owner's to decide.
4. **The network policy `open` (O, Q).** Outbound traffic is not narrowed, and the
   host's non-loopback addresses and the LAN are reachable (cases S2, S14).
5. **The DNS policy bypass (O).** The derived `resolv.conf` of `open` skips the host
   resolver's policy (DNS over TLS, split DNS, filtering), and a nameserver on one
   of the host's own addresses is not detected.
6. **The environment allowlist and the refusal list (O, Q).** Both are a starting
   point for the owner to review and extend; case S5 settles which variables the
   tools need. The layout of the agent and Qargi install folders, which `PATH`
   assumes, is settled by qualification.
7. **The codex managed-configuration path (Q).** The design names none for codex,
   so the caller gives it, and whether codex reads a file there, and what the
   marker text of assertion 8 shows for it, are open.
8. **Git configuration writes (O, Q).** A managed lead's tree has no hooks and its
   `.git/config` is Ataniq's copy. Whether Qargi's flow verbs need to write git
   configuration (branch tracking) is settled by case S5.
9. **Descriptors through bubblewrap (Q).** Whether the report descriptor reaches
   the probe inside, and which other processes hold a copy of it (bubblewrap's,
   the pass-through step's).
10. **Device numbers across namespaces (Q).** Assertion 1 compares device and
    inode numbers read outside and inside. Whether they match on a given host, a
    btrfs subvolume layout in particular, is not shown by anything here.
11. **The seccomp filter (O, Q).** Ataniq's own is for the sandbox without a
    network device only, and nobody outside has reviewed it. Whether the starts
    with pasta get one is open (case S6); without one, assertion 5 rests on the
    sysctl.
12. **Policy that outranks the managed-settings file (Q).** Case S18 looks for a
    policy source, server-delivered for example, that outranks the file.
13. **The lead's `.git`, instruction file, skills and placeholders (O).** A lead
    can rename `.git` and build another, and it can remove any read-only cover
    that lies in a folder it can write and put its own file there (see
    [Nested sandboxes](#nested-sandboxes-owner-decision-r17)): `.git/config`,
    `.git/hooks`, `.git/info`, the extra tree placeholders, and the instruction
    file and the skills folder in the config folder. These are what the lead is
    given at the start; the card's SHA-256 hashes are of that moment, not of what
    a running lead reads later. In the user mode of claude the instruction file
    and the skills cannot be removed: they lie on the read-only root, and only
    empty covers are in the config folder. Whether the client always loads them
    is not measured. For the root mode and for codex they are open. The read-only
    binds are defence in depth, and the primary rule (no owner-side tool uses a
    lead's tree) is not enforced here. Ways to close it are open for the owner,
    none chosen: detect a missing cover from outside, or set the immutable flag on
    the covered files (untested). Case S16 and the intake cover the tree;
    [the lead intake guide](lead-intake.md) says what the built intake does with a
    lead's tree.
14. **Checks at one moment (Q).** The mount-point and source checks are made right
    before the start; nothing here closes the gap between a check and the launch
    except an empty control group, which the holder has to prove. For a bind
    source Ataniq supplies the gap is narrowed to the pass-through step's walk,
    which is made right before bubblewrap starts and whose descriptor bubblewrap
    is given (if it mounts that object: item 19). The rows of the host, bound by
    path, and the start walk of the mount points inside the lead's folders, which
    the step does not repeat, are not covered by it.
15. **The agent's exit 98 (Q).** A holder cannot tell an agent that exited 98 from
    a probe that failed to execute it after a good report.
16. **Owner-side state (O).** The owner's state folders should lie on a file
    system mounted `nodev`, and the holder makes the records, requests and mail
    folders (in the lead's state folder) with mode 0700; `CheckOwnClone` checks
    their mode and owner. The start looks at the mode, owner and content of
    neither the mailbox nor the published folder. The mailbox's own service does
    look at the mailbox before it writes there, once root has installed its units.
17. **One state root for every lead (Q).** Rule G1 across leads rests on every
    lead on the host using the same state root, and on every source and
    everything above it being Ataniq's. No code checks either: the rules about
    another lead's state know only the state root of their own inputs, and the
    other checks cover links and the lexical and real folder rules. The holder
    has to guarantee both.
18. **The four parent folders (O, Q).** They are only bound folders: nothing
    reads the request folder or publishes a coordinator's folders, and the
    program that writes [the mailbox](lead-mailbox.md) runs only where root has
    installed its units.
    Assertion 11 compares the coordinators' identities as they were
    when the spec was written, so a coordinator made later is not in the list.
19. **Bind descriptors through bubblewrap (Q).** Whether bubblewrap mounts the
    object behind the descriptor that `--bind-fd` and `--ro-bind-fd` are given,
    the folder or file the step's walk found, and closes the descriptor before
    the command inside starts. Nothing here shows either; every plan says so in a
    note.
20. **`--ro-bind-fd` and an `O_PATH` descriptor (Q).** The step keeps an `O_PATH`
    descriptor on each source it walks to. Whether `--ro-bind-fd` takes an
    `O_PATH` descriptor of a regular file is not shown by anything here.
21. **The status of the step through pasta (Q).** A source the step's walk
    refuses is exit 96 of the step, before bubblewrap starts. How pasta passes on
    the exit status of its command is not known here; the harness expects a first
    process that exited before a report, and that has not been observed.
22. **The minimum bubblewrap release (Q).** The harness ends a run at the step
    `tool-versions` when bubblewrap is older than 0.10.0. That release is an
    assumption, the first one taken to have `--bind-fd` and `--ro-bind-fd`, to be
    confirmed at qualification. A bubblewrap without the options is expected to
    refuse the plan's arguments as unknown and to start nothing, which has not
    been observed; the plan has no form that binds a source Ataniq supplies by
    path.
23. **The network limit of managed leads (O, Q).** A managed lead has no route
    out but the egress proxy, and no DNS. The limit does not hold for scratch and
    canary leads. No qualification record exists for the limit. The kernel's
    vsock code stays reachable from inside: the mode limits where a request goes,
    not who can make one. Other socket families and `io_uring` wait for a seccomp
    filter (item 11). Where the host's vsock setting is `local` it covers scratch
    and canary leads too, but nothing checks it for them.

## Qualification

The harness `qualify` launches the generated plan once, for real, on a host a
coordinator chose, and records facts: a result is `ok`, `failed` or `not-checked`,
and no field says that the profile passed. It is opt-in: `make test` does not
reach it, and building it with `make qualification-leadsandbox-build` runs
nothing. bubblewrap and pasta are qualification subjects, not developer tools.
The harness starts the plan as a process without a unit, so it records facts for
the policy `open` only (see
[what it is and is not](qualification-lead-sandbox.md#what-it-is-and-is-not)). The
automated and attended cases (S1 to S20 of the design, section 7.3, and case
S21, which exercises the walk before every start: the harness plants a symbolic
link and an entry of the wrong type at the bind targets in scratch folders,
checks that every start is refused with the path, puts everything back and
launches nothing, and has run only in tests, with temporary folders), the
configuration and the R17 note for S8 are in
[the qualification harness guide](qualification-lead-sandbox.md). Until a
coordinator has run them and the owner has decided on the profile, everything in
this guide is a proposal.

Copyright (c) 2026 Everett C. Haimes III. Licensed under the MIT License;
see [LICENSE](../LICENSE).
