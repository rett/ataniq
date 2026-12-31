# The dev launch deploy kit

This kit puts the dev launch binaries of one commit on the scratch machine,
the throwaway machine of the dev launch mode, and keeps the two files that pin
them up to date. It has two files:

- `deploy.sh`, run by the lead from a checkout on the dev host: it builds the
  binaries of a commit and copies them to the scratch machine named `HOST`;
- `deploy-root.sh`, the root helper the owner installs once on the scratch
  machine as `/usr/lib/ataniq-devlaunch/ataniq-devlaunch-deploy` and names in
  their sudo rule there: it checks the machine, installs the binaries, rewrites
  the pins and restarts the dev units that were already running.

The kit also installs the release `ataniq-seat`, built from the deployed
commit by the static recipe of `deploy/authority-host/DEPLOY.md`
(`CGO_ENABLED=0`, `-trimpath`, no tag), into the dev executable folder
beside the others, so that the dev seat runs from the deployed commit
and a deploy never leaves it on an older build than the daemon whose gate it
talks to. The seat is pinned in the launcher's digests with the others and
is not in the waiver's `builds`. The kit try-restarts the dev seat's unit,
`ataniq-dev-seat.service`, only when that unit is already running.

The twelfth executable, last in every list, is the release `ataniq-intake`,
built from the deployed commit without a tag and used by the exchange, which
collects a managed lead's commits, and by the mailbox, which brings a text to that
lead. It is installed like the others, with its
hash in the launcher's digests and the summary; it is not in the waiver's
`builds`, and the kit queries, restarts, enables and starts no unit for it.

The dev build selects the dev layout in `internal/hostlayout` and the waiver
profile in `internal/activation`. It builds the daemon, holder, launcher and
home from their respective `cmd/` directories. The witness from
`cmd/ataniq-witness` joined the kit after release 0.0.18, which refuses dev builds.
The render broker from `cmd/ataniq-render` and its witness from
`cmd/ataniq-render-witness` joined it with the render broker
([the render broker guide](../../docs/render-broker.md)).

The dev witness, built with the dev launch tag by `make devlaunch-build` as
`ataniq-witness-devlaunch`, is one of the twelve executables the kit installs,
with the same mode and owner as the others, and its hash is in the launcher's
digests and the summary. It has no unit yet, so the kit queries, restarts,
enables and starts none for it, and it is not one of the eight hashes of the
waiver's `builds`. Its keys, its slot and its certificate are the owner's.

The dev render broker, `ataniq-render-devlaunch`, and the dev render witness,
`ataniq-render-witness-devlaunch`, are the ninth and the tenth of the twelve,
built with the dev launch tag by `make devlaunch-build` too, and installed
like the other dev executables, with their hashes in the launcher's digests
and the summary. Unlike the dev witness they have units
(`ataniq-dev-render.service` and `ataniq-dev-render-witness.service`), which
the kit queries and restarts only when they were already running, the render
witness before the render broker. They are in the waiver's `builds` as
`ataniq-render` and `ataniq-render-witness`, both or neither: `ataniqd
activation set-builds` takes the two new flags `--ataniq-render HEX` and
`--ataniq-render-witness HEX` beside the six it had, and a waiver from before
the pair gains both at its next deploy. The kit also queries and restarts the
egress proxy's service, `ataniq-dev-render-egress.service`, only when it was
already running, after the render broker.

For the release seat's account, units, guard, origin and pins, follow the
steps printed by `seat-kit.sh` in [The seat kit](#the-seat-kit).

The deploy kit deploys no console and starts no witness. It restarts only the dev
service units already running. It creates, enables and starts no unit. It never
installs a first waiver, never changes a member of the waiver but the eight hashes of `builds` and its epoch, and never touches the production
pins file.
It never runs on a host that shows a production marker, and every start still
needs the seat decision.

A second kit, `prepare.sh`, renders the dev launch configuration files the
deploy kit does not write and prints the bring-up steps in order; its section
is [The configuration kit](#the-configuration-kit).

A third kit, `agent-kit.sh`, renders a managed lead's inputs file, its sources
and a copy of its agent, which is the stand-in or one pinned Claude Code build,
and prints the root steps that provision that lead; its section is
[The agent kit](#the-agent-kit).

## Who runs what

- `deploy.sh --run HOST` is the lead's to run, on the scratch machine only,
  never on the authority host or the AI host. `HOST` is always an argument
  (an ssh name, `[user@]name`) and has no default; no host name is in the
  repository.
- Any other agent runs `deploy.sh` only with `--dry` or `--self-test`, and
  `deploy-root.sh` only with `--self-test`.
- The lead types the configuration kit's `root, lead` steps (the next kit
  below) in the root shell the owner gives it on the scratch machine (step 3
  below), on that machine only. The lead logs each step and records only the
  outcome of pairing. The helper's sudo rule is for the deploy alone.
- The owner does the one-time setup below, installs and renews the dev
  waiver, and takes no step per deploy. For what the lead may type of these,
  see the next section.

## What the lead may type on the scratch machine

This guide keeps some steps for the owner. The owner has given the lead a
standing permission for the ones below. It holds on the scratch machine alone,
never on the authority host or the AI host, and only until 2027-01-15 or until
a lead of a project that the owner keeps is signed in there, whichever comes
first. The owner can end it earlier. Until then the lead may:

- type the root steps that a kit prints as `root, owner`, but no step of
  [the owner's sign-in](#the-owners-sign-in), neither `capture-export` nor
  `capture-hand-over`, and nothing below a signed-in workspace's state folder.
  That leaves `exchange-policy`, and the word file of a removal only for a
  throwaway project that never held a login. Of `one-time`, which prints no
  command, it leaves only the next item;
- reinstall the deploy helper (step 2 of the one-time steps) from a commit of
  `develop` whose CI passed;
- start the dev witness;
- renew the installed waiver for at most seven days, with no other change than
  its dates, its epoch, its `builds` and the throwaway projects in its `scope`;
- create throwaway projects that start empty, cover them by the waiver and
  remove them, at most three at a time.

The lead logs each of these steps with its hash. No other agent types one.

On that day or with that sign-in the permission ends. From then on the lead
types only the steps that a kit prints for the lead, and runs the weekly
deploy.

These stay the owner's, before and after: the production pins, the first
waiver and any other change of a waiver, a new gap in its `absent_checks` or
another `phase` among them, the sign-ins, the captures, seat pairing, the
teardown, the witness's keys, slot and certificate, every other word file, and
the authority host and the AI host. Every start of a lead still needs the seat
decision.

## The owner's one-time steps on the scratch machine

**Before updating a running daemon**, check the
[managed control requirements](#managed-control-checks). A daemon still
using the pre-seat configuration cannot pass a running deploy. Even with
the seat service stopped, the daemon needs both inherited sockets, a
configured seat gate and a trusted seat pin. Complete the daemon side
of the [seat kit](#the-seat-kit) setup before a running update. Otherwise the
restart can fail the smoke check **after replacement**. The helper does
not inspect seat configuration during preflight. An inactive first install
can still precede account creation, managed init and seat setup.

As root, on the scratch machine only:

1. Make the dev folders (the last is the folder of the launcher's digests):

   ```
   install -d -o root -g root -m 0755 /usr/lib/ataniq-devlaunch /etc/ataniq-devlaunch /etc/ataniq-devlaunch/launcher
   ```

   Their presence is the owner's mark that this is the scratch machine: the
   helper refuses a machine without them. `setpriv`, `timeout` and `env`
   (util-linux and coreutils) are on the machine.
2. Install the helper, from a reviewed checkout copied to the machine:

   ```
   install -o root -g root -m 0755 qualification/devlaunch/deploy-root.sh /usr/lib/ataniq-devlaunch/ataniq-devlaunch-deploy
   ```

3. Give the lead a dedicated account, written `LEAD` here, with the lead's
   ssh key. The helper's rule of step 4 is its only `NOPASSWD` right. For the
   configuration kit's `root, lead` steps (see [The configuration
   kit](#the-configuration-kit)) give the lead a root shell on this machine
   only, by your own means, never on the authority host or the AI host.
4. Add the sudo rule with `visudo -f /etc/sudoers.d/ataniq-devlaunch-deploy`,
   exactly this line:

   ```
   LEAD ALL=(root) NOPASSWD: /usr/lib/ataniq-devlaunch/ataniq-devlaunch-deploy check, /usr/lib/ataniq-devlaunch/ataniq-devlaunch-deploy install
   ```

   The rule names the helper's two modes and no free argument: no argument
   can choose a path.
5. Never add this rule on the authority host or the AI host: AP14 refuses a
   `NOPASSWD` rule there.
6. When `deploy.sh --run` says `refused: helper-mismatch`, reinstall the
   helper (step 2) from the checkout that the lead runs `deploy.sh` in, also with
   `--rev`: `deploy.sh` checks the helper's hash against that checkout's file on
   every run. It compares it with
   the working tree's `deploy-root.sh`, not with the copy in `REV`: a
   `--rev` whose helper differs from the checkout's still deploys when the
   installed helper matches the working tree's. A change to the helper, such
   as the seat's, needs this reinstall before the next deploy: a new
   `deploy.sh` meets an old helper as `helper-mismatch`, before any build.
   The intake's change to the helper needs it too: from the commit that adds
   `ataniq-intake` to the kit, every `deploy.sh --run` is refused until the
   owner has reinstalled the helper from that commit or a later one with the
   same helper, and from then on a deploy from a checkout without that change
   is refused the same way. So does the change that keeps the running leads over
   a deploy. The lead may reinstall it too: see
   [What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).

**After the key-add change merges**, the owner, or the lead as step 6 says,
reinstalls the helper as root on the scratch machine from the reviewed checkout (step 2) before
the lead's next deploy. The installed copy must have both journal probes.
The lead deploys the matching seat and daemon together. Before the lead
uses `admin pair --add`, check first that the running seat can display and
journal the card, then that the running daemon supports the addition and
probation. An older seat cannot decide the card. See
[Add an owner passkey](../../docs/seat-gate.md#add-an-owner-passkey).

Before replacing any binary, the installed helper checks the candidates'
help as the lead. Each file below requires the corresponding usage line.

| File present | Required line |
| --- | --- |
| `keys.log` or `keys.enrolled` in the daemon's gate folder | `ataniqd check-legacy-rollback --managed CONFIG` |
| `key-add.used` in the daemon's control folder | `ataniqd check-key-add-rollback --managed CONFIG` |
| `key-add.used` in the seat journal folder | `ataniq-seat check-journal-rollback --seat-journal DIR` |

The helper refuses with `refused: legacy-rollback` if a required probe
fails or lacks its line, or if it cannot check either journal folder.
The helper checks the seat's help only for a marked seat. The lead keeps
the markers and deploys a revision that understands the journals.

A start card whose permission mode has a capital letter, for example
`acceptEdits`, sets no marker, so the helper does not see it. The check of
an installed seat that has the refusal, `ataniq-seat check-journal-rollback`,
finds such a card in the journal and exits 1, and the helper never runs it.
Once the owner approved or denied such a card, deploy only a seat that knows
these modes. See
[Before rolling back the daemon or seat](../../docs/seat-gate.md#before-rolling-back-the-daemon-or-seat).

### Managed control checks

The owner, or the lead as step 6 above says, reinstalls the reviewed helper
from step 2 with this change.
Keep the two scripts together. An older daemon that lacks the startup
line below cannot pass a running deploy.

Both preflight and install check the kit's fixed daemon state folder.
Install repeats the check after the rollback checks and before replacing
anything. A failed daemon refuses even if the seat is stopped. Only an
inactive daemon may have an absent or empty state folder. Use this
exception only for a deliberate first install. The helper cannot distinguish
a fresh machine from one whose entire store has disappeared.

For a populated tree, the helper resolves the dev kit's fixed
`ataniqd-dev` account through the host account database. An unknown or
root UID refuses. That account must own the private state, gate and
control directories and both private, single-link files, `control.pin`
and `control/control.v1.jsonl`. The journal must be nonempty and neither
file may have a partial publication. An active daemon requires exactly
the live v2 pin length derived from the journal inode. A clean seal is
incompatible with that state. An inactive daemon needs room for both
the clock and the seal digest.

This is a metadata check. It assumes the kit's unit, service account
and state path are intact. It cannot verify file contents, authenticate
the binding, exclude concurrent changes or replace daemon recovery.
Preserve an incompatible store for owner review. There is no migration
or automatic repair.

A running daemon must restart with all four
[managed components](../../docs/lead-daemon.md#managed-control-status)
ready. The dev service requires both inherited sockets and its admin
service depends on seat trust. Even an intentionally omitted seat gate
cannot satisfy this check. A running seat also requires a running daemon.
Stopped services stay stopped. A `not-restarted` result gives no evidence
about control readiness.

The helper checks the active main PID and systemd invocation ID. It
requires a new invocation and reads up to two matching journal messages
from that main process's output on this boot. It tries up to fifteen times,
with a three-second timeout per journal query. Five of the fifteen are for the
time that the daemon may take to take its leads back
([the leads over a deploy](#the-leads-over-a-deploy)), because it writes this
line after that. The helper requires exactly

```text
ataniqd: managed-controls journal=ready desk=ready admin=ready seat_gate=ready
```

Missing or ambiguous evidence, a listener exit in those messages or a
changed invocation at the final check fails the install after replacement.
This relies on systemd's unit, invocation and PID metadata, journalctl
with `--grep`, and an honest diagnostic from the reviewed daemon. It
tests local startup only. It cannot prove continued service,
peer reachability, pairing or approval. On failure the new files may be
in place. Check status and the service journal before further action.

## After each deploy

Nothing is the owner's after a deploy (the owner's rulings of 2026-12-01). In
the same run, after it installs the binaries and before any restart, the
helper rewrites:

- the launcher's digests, `/etc/ataniq-devlaunch/launcher/digests`, with the
  twelve installed hashes (the lines `sha256sum` prints, in the kit's order,
  the dev witness's, the render pair's and the seat's among them and the
  intake's last);
- only the eight hashes of `builds` of the dev waiver (the seat, the dev
  witness and the intake are not among them),
  `/etc/ataniq-devlaunch/waiver.json`, and its `activation_epoch`, raised by
  exactly one, so that the launcher's rollback rule (the same epoch with a new
  digest is refused) accepts the new waiver after an earlier start. It does
  this through `ataniqd activation set-builds` of the dev build, the daemon it
  has just copied. It runs that command as the lead's own user (`setpriv`
  with the sudo caller's user and group, no new privileges), never as root,
  and checks its output itself: the new file must be the old one with exactly
  the epoch value and the eight hash values changed, the epoch the old one plus
  one and each hash the installed one. It checks, and renames into place, a
  copy of that output it makes once the command has exited, so a process the
  command leaves behind cannot change the waiver after the check. The command
  reads the waiver on its standard input, so the lead's user reads the
  waiver's bytes even when the file is mode 0640; that is accepted.

It keeps `builds.release` and every other member of the waiver as the owner
wrote it: machine, not_after, reason, absent_checks, production_pins_sha256,
scope and the rest. It never touches the production pins file. A waiver at
the largest epoch, 18446744073709551615, is refused (`waiver epoch-max`): the
owner installs a new one. And every start still needs the seat decision.

## The waiver stays the owner's act

- They install the first one, as root, by hand, with the hashes the first
  deploy prints. Until then the helper says `pin waiver absent` and the
  summary carries the hashes for its `builds`.
- They renew it, and they change any member but the eight hashes of `builds`.
  The lead may do a short renewal: see
  [What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).
- A waiver or a digests file that breaks the reader's own rule (a symbolic
  link, a hard link, another owner, a mode looser than 0644, too large) is
  refused, not repaired.

## Running a deploy

For an active daemon, first check the
[managed control requirements](#managed-control-checks). A pre-seat
configuration leaves required controls off and fails after replacement.
Resolve a failed daemon or incompatible store before deploying.

When the dev render broker, the render witness or the egress proxy is running,
have the owner install or renew its waiver before `deploy.sh --run`, or renew it
as the lead where
[the lead's permission](#what-the-lead-may-type-on-the-scratch-machine) covers it. The helper
checks the waiver before staging, at the start of install, and immediately
before the first rename. If the waiver expires while the helper prepares the files or
runs the help probe, install exits 2 and leaves the installed files in place.
Renewal can extend the waiver up to the build’s dev sunset.

**Before upgrading a pre-anchor render witness**, preserve its state. The new
dev render witness refuses to open a journal whose genesis mark lacks
`broker_key`. The deploy helper restarts running render services, so do this
before `deploy.sh --run`. As lead in the root shell on the scratch machine,
stop the sockets and services so socket activation cannot reopen the state.
Choose a new `EVIDENCE_DIR` outside both state folders on the same filesystem.
Move both folders there intact. Keep them as evidence. Never delete them or
move them back.

```sh
systemctl stop ataniq-dev-render.socket ataniq-dev-render-operator.socket
systemctl stop ataniq-dev-render.service
systemctl stop ataniq-dev-render-witness.socket ataniq-dev-render-witness.service
mkdir -m 0700 EVIDENCE_DIR
mv /var/lib/ataniq-devlaunch-render /var/lib/ataniq-devlaunch-render-witness EVIDENCE_DIR/
```

Leave the pair stopped through the deploy. With both state folders fresh,
the next broker start makes a new key (with remote anchoring enabled, the
authority must answer first). For anchored use, the lead reads
`broker_key_id` and the full `broker_public_key` line from the dev broker's
journal on the scratch machine. The lead's work stays on scratch. On the
authority host, the owner alone types `ataniq-witness anchor-enroll` as
local root using that public key.
The owner compares the returned slot and fingerprint with the recorded
`broker_key_id` and pins the matching fingerprint as `broker_key_id` on
Qargi's side before anchored use resumes. Starting over also requires
re-provisioning the operator configuration and credentials and re-issuing
envelopes under the new broker key. Only the owner enters provider keys.
Follow the [anchor sitting](../../docs/render-broker.md#anchor-sitting).

```
deploy.sh --run HOST [--rev REV] [--end-leads]
deploy.sh --dry [HOST] [--rev REV] [--end-leads]
deploy.sh --self-test
```

`--run HOST` builds `REV` (default `HEAD`, resolved in this checkout) in a
temporary tree made by `git archive`: `make devlaunch-build`,
`make desk-build`, `make qualification-leadsandbox-build`, the untagged
hook (canary-build's hook line without its tag, into `build/hook/`), the
release seat (the static recipe of `DEPLOY.md`, `CGO_ENABLED=0 sh
scripts/go-tool.sh build -trimpath`, into `build/seat/`) and the release
intake (the hook's line, into `build/intake/`). It does no git
write. It refuses before any copy when the preflight fails: the helper
on `HOST` must answer its own hash, equal to this checkout's
`deploy-root.sh`, `check: ok` and `leads before N`. After the build and before
anything is copied, the script asks `HOST` once, as the lead's own user over the
same ssh and without sudo, for the loaded managed lead units (`systemctl
list-units --all` of the `ataniq-m2-` names, ended by the line `leads: listed`),
and prints what is loaded. It refuses with `leads-unknown` when the answer cannot
be read (ssh or systemctl failed, or the reply lacks the end line). A loaded unit
does not stop the script. The helper looks again on `HOST` and refuses when
running leads would end: see [The leads over a deploy](#the-leads-over-a-deploy),
also for `--end-leads`. The script judges each executable's build
information (the seven dev ones, the witness and the render pair among them,
carry exactly the dev launch tag, the three shared ones and the intake no tag,
and the seat is judged as below),
copies the twelve executables and their manifest (and with `--end-leads` the
file `END-LEADS`) into the lead's stage folder
`~/.cache/ataniq-devlaunch/stage` on `HOST`, runs the helper's `install`,
judges its reply (the smoke check), empties the stage and prints the commit,
`HOST`, the twelve hashes and what is now pinned. The smoke check holds that
the action of each unit line follows from its state before: a unit that was
`active` was `restarted`, and one that was `inactive` or `failed` was
`not-active` or `not-installed`; a line whose action does not follow is a
smoke failure. The daemon must stay inactive or return to active after
restart. A failed daemon on either side fails the smoke check.
So does a unit that was not running before the install and is
running (or starting, reloading or stopping) after it, since
it may run the old executable: restart that unit by hand, or deploy again.
So does a reply in which a line about the leads is missing or out of its place,
or in which a lead that was to be kept has ended.

A running dev anchor relay keeps the old executable because neither
`deploy.sh` nor `deploy-root.sh` restarts its unit. After the deploy, the lead restarts
that running relay by hand as root on the scratch machine.

```sh
systemctl restart ataniq-dev-render-anchor-relay.service
```

A deploy restarts a running egress proxy service after the render units. It
never restarts the proxy's socket unit, which holds the host port across the
deploy. Before a rollback deploy to a build whose managed policy has no egress
proxy, stop the egress socket and its service as root on the scratch machine,
or the restarted service refuses at its start and the smoke check can fail:

```sh
systemctl stop ataniq-dev-render-egress.socket ataniq-dev-render-egress.service
```

The seat is judged by its Go build information, by the same function
`judge_seat` in both scripts, and never by searching its bytes for lines of
text: `deploy.sh` judges the built seat at step 5, before anything is copied,
and the helper its own copy of the staged seat, before anything is renamed.
The function reads the file only with `stat -c %s` and `od`, never runs it,
and finds the section `.go.buildinfo` by the ELF section headers. It accepts
the seat only when it is an ELF64 executable for linux/amd64 (in its ELF
header and in its build settings) of the command `ataniq/cmd/ataniq-seat` of
the module `ataniq`, built with `-buildmode=exe`, `CGO_ENABLED=0` and
`-trimpath`, and with no tag. Another command, another platform, a tagged,
dynamic or untrimmed build, and a file that is no such executable (a text file
with the lines of a build information among them) are refused
`build-info ataniq-seat`.

`--dry` prints every step of `--run` with its exact command and runs nothing
(but `id -u`, which every mode runs first to refuse root). `--self-test`
prints the names, the executables, the commands and the sudo rule above, and
runs the script's judgments over samples; `deploy-root.sh --self-test` runs
the helper's built-in cases over sample trees in a temporary folder.

### The leads over a deploy

A deploy restarts the running dev daemon. A managed lead runs on over that
restart when the running daemon and the new one fit together. What is kept is
the lead's program, its sandbox and its conversation. A view of the lead ends
with the old daemon: open it again. A window to control the lead ends too: ask
for a new one. The daemon guide says how the new daemon takes a lead back:
[leads that run on over a planned restart](../../docs/lead-daemon.md#leads-that-run-on-over-a-planned-restart).

**Before the first rename** the helper looks once at the loaded managed units and
makes a plan:

| Plan | When | What the helper does |
| --- | --- | --- |
| `none` | No managed unit is loaded. | It installs. |
| `keep` | The running daemon has said `managed-handover format=F auth=A-B` in its log. The new daemon's file, run as the lead's own user, prints `lead-handover format=F auth=C-D`. The formats are equal, and the range of the new one holds the whole range of the running one. A dev waiver is installed. | It installs, and counts the leads after the restart. |
| `end` | Everything else: a line that is missing, of another form or there in two versions, a range that is too narrow, a daemon that does not run. | It refuses with `leads-would-end`, and nothing is renamed. With `--end-leads` it installs. |

If the units cannot be listed, or the answer is not understood, the helper
refuses with `leads-unknown`.

**`--end-leads`** says that running leads may end. It takes away the refusal
`leads-would-end` of the helper and the refusal `leads-unknown` of the script,
and nothing else. The helper's own `leads-unknown` stays. The flag travels as the
file `END-LEADS` in the stage, with one fixed content. The helper refuses any
other content (`stage`). Neither program stops a lead itself.

**After the restart** two witnesses must agree when the plan was `keep`. The
helper lists the units again: each lead's holder must still run. The new daemon
says in its log how many leads it took back and how many it closed. If a holder
is gone, if the daemon closed too many or took back too few, or if one of the
answers is missing, the helper says
`failed: leads ended, or are not shown to run on` with the reason, and exits 1.
The new programs stay installed.

The daemon's number of closed leads is that of the launches that are open in its
registry and that it did not take back. A lead that was already closing before
the deploy is one of them, until its stop is proven. So the helper counts at its
look the holders that are closing or ended (`leads closing N`), and the daemon may
close up to `N`. More than that is a failure.

What else to know:

- **The first deploy of this change still ends the leads.** The daemon that runs
  then is from before it and has no such line, so the plan is `end`. The same is
  true for a deploy back to a build from before it.
- **A fix of the holder, the probe or the hook does not reach a running lead.**
  The lead goes on with the files that it was started with. It gets the new ones
  only when it is stopped at the desk and started again. That is what
  `leads holder-build differs` tells: this deploy brings another holder, probe or
  hook than the installed one. The line compares with the installed files and not
  with what a lead runs. After such a deploy the next one can say `same` while a
  lead still runs on the older files.
- **"Planned" means that root installed a newer activation record**, which a
  deploy does with the waiver's new epoch. A daemon that is restarted by hand
  after a renewal of the waiver counts as planned too. Without a newer record a
  restart by hand ends the leads. No kit guards a restart by hand:
  a daemon restart outside a deploy is not guarded.
- **A lead ends with the waiver that it was started under**, also when a later
  one is installed by then.
- The helper's look is one look. A lead that starts after it is not in the plan.
  A start that is still under way during the look can end with the restart; the
  count after the restart then fails. With the plan `none` nothing was to be kept,
  so the deploy is a success. If the daemon closed a lead all the same,
  `deploy.sh` ends its summary with one line: `notice: a lead started during the
  deploy and ended with the daemon's restart, or the daemon closed one that had
  ended before`. The daemon's numbers do not tell the two apart. So ask for no
  start during a deploy.
- The plan says what the two builds can do. The new daemon still checks each
  lead, and can close one, for example when its stop was ordered, or when the
  host's `kernel.yama.ptrace_scope` is below 2. The count after the restart shows
  that.
- **A lead that ended by itself and was not stopped at the desk** is still open in
  the registry, and the new daemon closes it. `leads closing` counts it only while
  systemd still lists its ended holder. So with the plan `keep` the deploy can say
  `failed: leads`, although no running lead ended. Stop such a lead at the desk
  before a deploy.

### Ending a lead without the daemon

When the daemon does not come up after a restart, the leads do not end with it.
The helper then says `failed: controls` and
`leads may run without a daemon, see "Ending a lead without the daemon" in the guide`.

First try to get the daemon up again: with a running daemon the desk's stop is
the way to end a lead. A new start of the daemon is no way to keep the leads. It
closes every lead that it cannot take back, and a handover file is good for one
start within 120 seconds.

If the daemon cannot be started and a lead must end sooner than its waiver, the
way is the owner's runbook
[ending the managed leads of one instance while the daemon is down](../../docs/lead-daemon.md#ending-the-managed-leads-of-one-instance-while-the-daemon-is-down).
Take the dev launch names from its table. It stops the slice of the instance and
so ends every lead of it. There is no written way to end only one of them. It has
not been run on a host. It is the owner's to type, as root by hand: it is not
among the steps that
[the lead may type](#what-the-lead-may-type-on-the-scratch-machine).

Without any step, the launcher ends an open lead by itself when the end of the
waiver that it was started under passes, while the launcher runs.

### Exit codes

Both programs use the same three:

- 0: deployed, and the smoke check passed. For the helper: `check: ok` or
  `install: ok`.
- 1: something was installed, and a later step or the smoke check failed
  (`smoke: DETAIL`, or the helper's `failed: DETAIL`). `failed: leads` is one of
  them: leads ended although they were to be kept.
- 2: refused before any install (`refused: CODE DETAIL`), or usage. The refusals
  `leads-would-end` and `leads-unknown` are among them.

A signal ends `deploy.sh` with 2 before its install step and with 1 from it
on, and the helper with 2 before its first rename and with 1 from it on.

`deploy.sh`'s own refusal codes are `root`, `host`, `rev`, `not-prepared`
(`HOST` did not run the helper: no helper, no sudo rule, or ssh failing),
`helper-mismatch` (the helper on `HOST` is not this checkout's `deploy-root.sh`:
reinstall it from this checkout's file, also with `--rev`, step 2 of
[the one-time steps](#the-owners-one-time-steps-on-the-scratch-machine)),
`leads-unknown`, `build`, `build-info` and `stage`; a refusal of the helper
is printed as the helper wrote it.

## The helper's output

One item per line, exactly:

- `helper-sha256 HEX`: the sha256 of the helper's own file, first in every
  mode;
- `check: ok` means the daemon, the seat, both render units and the egress
  proxy's service have settled. If a render unit or the egress proxy's service
  is active, the helper also read the UTC clock and checked the waiver's signing
  window, expiry and dev sunset.
- `leads before N`, also in check mode: the number of running leads, which is the
  number of loaded holder units that are not closing or ended;
- `leads plan keep|end|none`: see
  [The leads over a deploy](#the-leads-over-a-deploy);
- `leads holder-build same|differs`: whether the new holder, probe and hook equal
  the installed ones;
- `leads closing N`: the number of loaded holder units that were closing or ended
  already at the helper's look;
- `installed NAME HEX`: twelve lines, in order;
- `pin digests written`;
- `pin waiver written` or `pin waiver absent`;
- `unit UNIT BEFORE AFTER ACTION`: seven lines, the home, the launcher,
  the daemon, the seat (`ataniq-dev-seat.service`), the render witness, the
  render broker (`ataniq-dev-render-witness.service` and
  `ataniq-dev-render.service`) and the egress proxy's service
  (`ataniq-dev-render-egress.service`); BEFORE and AFTER are the
  active states read by a state query that succeeded in full (before the
  first rename and after the restarts); ACTION is `restarted`,
  `would-restart` (self-test only), `not-active` or `not-installed`;
- `startline ataniq-dev-launcher.service ok|missing|not-restarted`;
- `controls ataniq-dev-daemon.service ready|not-restarted` must occur once
  and agree with the daemon's restart action for the smoke check to pass.
- `leads after reattached R closed C`: the counts of the new daemon's line
  `managed-leads handed=H reattached=R closed=C`. It is `leads after
  not-restarted` when the daemon did not run and was not restarted, and `leads
  after no-line` when the new daemon wrote no such line, as a build from before
  it. With the plan `keep` a missing line is a failure instead;
- `install: ok`;
- `refused: CODE DETAIL`, exit 2: nothing was renamed into place;
- `failed: DETAIL`, exit 1: after a rename. One of them is
  `failed: unit-state UNIT the state query failed after the restarts` (or
  `the state query was incomplete after the restarts`): the helper reads each
  unit's state again after the restarts, and a state it cannot read then is a
  failure, not a missing unit. A state that is read but not settled is printed
  as read, and `deploy.sh` judges it.
- `failed: controls` means the helper could not confirm daemon startup or
  the daemon changed state. It omits `install: ok` and the caller reports
  a smoke failure without a deployment summary. One more line follows, which
  says that leads may run without a daemon: see
  [Ending a lead without the daemon](#ending-a-lead-without-the-daemon).
- `failed: leads ended, or are not shown to run on: REASON; the programs stay
  installed`: leads that were to be kept have ended, or the helper cannot show
  that they run. Also with another plan, when the daemon's line about the leads
  cannot be understood.

The helper's refusal codes:

- `production-host`: a production marker of `internal/hostlayout` is present
  (the first one found is named);
- `no-dev-config`: `/etc/ataniq-devlaunch` or the digests' folder is missing;
- `no-dev-libdir`: `/usr/lib/ataniq-devlaunch` is missing;
- `unsafe-dir`: a dev folder or an ancestor is a symbolic link, not root's or
  writable by group or others;
- `unsafe-file`: the digests file or the waiver breaks the reader's rule;
- `not-sudo`: not run as root through sudo from a plain account;
- `stage`: the stage or a staged file is not as it must be, the optional file
  `END-LEADS` among them;
- `manifest`: the manifest is not the twelve lines `HEX  NAME` (a stage and
  manifest of an older kit's seven to eleven, without the witness, the render
  pair or the intake, are refused too, `stage` or `manifest`);
- `build-info`: an executable does not carry the build information it must;
  the seat is judged by its Go build information section `.go.buildinfo`,
  found by the ELF section headers: the command `ataniq/cmd/ataniq-seat`,
  linux/amd64, `-buildmode=exe`, `CGO_ENABLED=0`, `-trimpath`, no tag;
- `waiver`: with an active render service or egress proxy service, the clock
  read failed or returned an invalid UTC timestamp, or the waiver was empty,
  spanned multiple lines, or had a missing, unparsable or duplicate
  `not_after` or `signed_at`.
  During install this code also means `set-builds` failed, timed out or
  printed nothing, its output changed more than it may (`waiver changed`),
  or the epoch is the largest (`waiver epoch-max`);
- `waiver-stale`: a render service or the egress proxy's service is loaded and
  active and the waiver is absent, the clock is more than five minutes before
  `signed_at`, its `not_after` has been reached, or the dev sunset has been
  reached. The detail names the failed check. Before `deploy.sh --run`,
  renew an expired waiver if one of these services is running.
- `legacy-rollback`: a candidate failed a required help check for the gate
  files or a marked journal, or the helper could not check the folder.
  The detail names the gate, the control journal or the seat journal.
- `control-store` means the managed store failed the pre-replacement
  metadata check or could not be inspected.
- `leads-unknown`: the managed units could not be listed within five seconds, or
  the answer was not understood, so a lead may be running. In check mode too;
- `leads-would-end`: the daemon's restart would end the running leads, and the
  stage holds no `END-LEADS`. The detail says why. Stop the leads at the desk
  first, or give `--end-leads`;
- `interrupted`: a signal arrived before installation;
- `unit-state`: a unit state query failed or the unit has not settled.
  The helper checks the daemon, the seat, the two render units and the egress
  proxy's service in check mode and all seven units in install mode. It
  confirms the daemon state again before replacement.
  Each state query reads `LoadState` and `ActiveState`. The helper judges its
  exit status and its output: a query that failed (`UNIT the state query
  failed`), or was cut short, or said a key twice or anything outside the
  states systemd defines (`UNIT the state query was incomplete`), is never
  taken for a unit that is not there. A state that is not settled refuses too
  (`UNIT is LOAD ACTIVE; deploy again when it has settled`): the settled
  states are `loaded active`, and any load state with `inactive` or
  `failed` (except that a failed daemon always refuses), so `activating`,
  `deactivating`, `reloading`, `refreshing`,
  `maintenance`, and `active` of a unit that is not `loaded`, refuse. A unit
  systemd reports as not found is `not-installed`, not a refusal. The refusal
  comes before the first rename;
- `busy`: another deploy holds the helper's lock;
- `usage`: wrong arguments;
- `self-test-as-root`: the self-test is run as root.

## The render pair on the scratch machine

The kit installs twelve executables, the dev render broker and the dev render
witness (the ninth and the tenth) among them. This section is what the pair
adds to a deploy and to a managed lead's start
([the render broker guide](../../docs/render-broker.md)).

**The waiver's `builds`.** The dev waiver's `builds` holds the render pair,
`ataniq-render` and `ataniq-render-witness`, both or neither: a waiver with one
of them is refused, and a release record holds neither. The helper keeps it
current through `ataniqd activation set-builds` of the dev build, as the lead's
own user and never as root, which reads the waiver on its standard input and
writes the new one to its standard output:

```
ataniqd activation set-builds --ataniqd HEX --ataniq-holder HEX --ataniq-launcher HEX
           --ataniq-probe HEX --ataniq-hook HEX --ataniq-home HEX
           --ataniq-render HEX --ataniq-render-witness HEX
```

All eight flags are required, each once and 64 lower-case hex digits. The
command writes the render pair whether or not the waiver held it, so a waiver
from before the pair gains both at its next deploy, and raises
`activation_epoch` by one. The helper runs it with the hashes it has just
installed; it is not a step to type by hand for a deploy.

**The gate opt-in.** A lead reaches the render broker's gate only when its
managed inputs file names `sources.render_gate_dir`, which must be exactly the
dev layout's render gate folder (`RENDER_RUN` of the dev names file). The
holder then binds that folder read-only at `/ataniq/render` inside the sandbox,
and the launcher adds the render gate group (`RENDER_GATE_GROUP`, which has no
member) to that start's unit and to no other. While the managed policy has an
egress proxy, as `provider-only/2` has, the profile refuses the opt-in, so the
agent kit adds it to no inputs file (the owner's default EG-1). The bind and the
group admit no one: the gate peers file does
([the entry of a lead](#the-gate-peers-entry-of-a-lead)).

**The order on the scratch machine.** The lead does each of these, logged,
except where the owner is named:

1. Upgrade the dev base: the install kit's `--phase base` with the dev names
   file from the commit to deploy (the plan read, `--confirm HEX`, then
   `systemctl daemon-reload`). It makes the render gate group, the render run
   folders and the six render units, including the anchor relay, and the egress
   proxy's account and its two units. It also writes the two vsock files, which
   work from the next boot on: reboot before the first managed lead.
2. If upgrading a pre-anchor render witness, move the old render state
   aside as described under [Running a deploy](#running-a-deploy).
3. Deploy with `deploy.sh --run HOST` (it installs the twelve executables and
   rewrites the digests and the waiver's `builds`).
4. Write the dev signers file, the packs and the gate peers file (the dev
   names' `RENDER_SIGNERS`, `RENDER_PACKS` and `RENDER_GATE_PEERS`, root's,
   by hand). The owner keeps the owner pin key.
5. For a scratch trial with remote anchoring, first configure the pins and firewall
   as described in [the install guide](../../deploy/ai-host/svc-users/INSTALL.md#the-anchor-relay)
   and start `ataniq-dev-render-anchor-relay.service`. A trial with the dev
   anchor switched off can proceed directly to the sockets. Start the dev render units: the witness's socket, then the broker's gate and
   operator sockets (the services start on use). The owner types
   `ataniq-render key enter` for a provider key. Start the egress proxy's
   socket, `ataniq-dev-render-egress.socket` (the service starts on use), only
   with a deployed build whose managed policy has an egress proxy. If the egress
   service refuses at its start (for example, a build whose managed policy has
   no proxy, or a lapsed dev waiver), systemd starts it again for the waiting
   connection until the start limit, and then the socket unit fails and frees
   the port: after the cause is repaired, start the socket again by hand.
6. Only now render the lead's inputs again (`agent-kit.sh --write`) and take a
   new seat decision for each lead, since the inputs file, and so the start
   card's definition, changed.

This matters only for a build whose managed policy has no egress proxy: under
`provider-only/2` no inputs file names `sources.render_gate_dir`. Do not
re-render before step 1 has made the render gate group and the run folder: an
inputs file that names `sources.render_gate_dir` makes the launcher add a group,
and the holder bind a folder, that do not exist yet, so every managed dev lead
start breaks, whether or not that lead uses the broker. Start
the render units (step 5) before the re-render too, so that the gate answers
when a lead first uses it.

## Teardown

In addition to the dev launch mode's own teardown, the owner removes:

- the sudo rule: `rm /etc/sudoers.d/ataniq-devlaunch-deploy`;
- the helper, which goes with `/usr/lib/ataniq-devlaunch`;
- the lead's stage folder `~/.cache/ataniq-devlaunch` and the lead's account.

To remove one managed project and leave the rest of the machine as it is, use
`remove-kit.sh`: see [Removing a project](#removing-a-project).

## Removing a project

`remove-kit.sh` removes one managed project from the scratch machine. It prints
a plan with the plan's SHA-256, and it applies the plan only when root confirms
that digest.

It removes, for the one project that `--project` names:

- root's sandbox inputs of the project: the stamp, `lead.json`, the lock and the
  sources folder `lead.d`;
- the project's line in `/etc/ataniq-devlaunch/launcher/projects`;
- the workspace, whole;
- the upstream repository, only when the owner's word names it;
- the project's two recording switches and, as the word says, its recordings
  folder;
- the files of the project's two accounts in `/tmp`, `/var/tmp` and `/dev/shm`;
- the two accounts, the holder's and the workload's, and their groups.

It never touches another project's inputs, line, workspace, recordings or
accounts, the installed agents, the exported captures, the exchange's files or
the dev executable folder. The project's mailbox goes with its workspace. It never deletes below the daemon's runtime folder,
`/run/ataniq-devlaunch-instance`: it only looks there. It stops, starts and
restarts nothing, asks no daemon and runs no git and no file of the workspace. It
prints no name from below the workspace it removes, and it opens no recording and
prints no name, size or time of one.

Know this before you start:

- Work never committed in the workspace is destroyed unseen. Nobody looks at the
  workspace first.
- "recordings delete" also deletes every capture of the project: a capture not
  yet exported is lost. The owner exports it before, with the agent kit's step
  `capture-export` (see [Recordings and the capture](#recordings-and-the-capture)).
- "recordings keep" keeps the captures too, as root's files. A kept folder stays
  until the age rule or root removes it: the age rule removes each recording 30 days
  after its last write, and the folders that are left are root's to remove.

### Modes of the remove kit and who runs each

Each call is `remove-kit.sh`, a mode and the mode's arguments, in this order:

| Mode | Arguments |
|---|---|
| `--dry` | `--project NAME` |
| `--self-test` | none |
| `--self-test tree` | `ROOT` |
| `--self-test run` | `ROOT --project NAME [--confirm DIGEST] [--stop-after STEP]` |
| `--self-test apply` | `ROOT` |
| `--run` | `--project NAME [--confirm DIGEST]` |

- `--run` is the lead's to run, as root, on the scratch machine only, never on the
  authority host or the AI host, each run logged, and only when the word file for
  that project exists. It refuses a host that shows a production marker
  or lacks the dev configuration folder. The script must be root's: from the
  deployed commit, root copies it with `install -o root -g root -m 0755` into a
  folder that only root may write. Every folder from `/` down to that one is root's,
  no link and closed to group and others, or the kit refuses (`script-owner`). A
  folder below `/tmp` is refused, and one below `/root` is right. Type the script's
  path without a link.
- The lead types the word file only for a throwaway project that never held a
  login: see
  [What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).
  Every other word file is the owner's, and no other agent types one.
- Any other agent runs only `--dry` and `--self-test`, never as root.
- `--dry` prints the order below, the commands of `exchange-off` and `mail-off`, the
  form of the word and the form of the plan. It reads no host file and runs nothing it prints.
- `--self-test` alone judges the cases of `remove-kit-self-test/` in place and
  writes nothing. The other three forms write only below `ROOT`, a folder that the
  caller made: `tree` builds a sample host in an empty `ROOT`, `run` plans and
  applies there, with stand-ins for the accounts and the unit manager, and `apply`
  does both and checks what is left. `--stop-after` ends an apply after a step.

### The order of a removal

`--dry` prints these steps, with their commands. The `root, lead` steps are typed
as root: on the scratch machine they are the lead's, each logged.

| Step | Who | What |
|---|---|---|
| `commit` | owner | Before the last stop the owner sends the project's lead a message from the desk: commit your work. Only the owner sends it, no agent does, and only once the desk takes messages. What is not committed after that is given up. |
| `stop` | desk | Stop the lead and every coordinator of the project. |
| `end-login` | owner | The agent kit's `end-login` and `remove-login`, for a lead that holds a login: see [The owner's sign-in](#the-owners-sign-in). |
| `collect` | collector | With the lead stopped, one last `ataniq-intake fetch --remote`: see [A remote source](../../docs/lead-intake.md#a-remote-source). |
| `compare` | collector | `ataniq-intake branches`: compare the lead's ref in the exchange mirror with the hash the lead last showed, and show the owner. A difference that the owner gives up is named in the word file. |
| `word` | root, owner | The owner types the word file, or the lead for [some throwaway projects](#what-the-lead-may-type-on-the-scratch-machine). No step marked `root` is typed before it. |
| `exchange-off` | root, lead | The agent kit's step of that name, all six commands: see [The exchange units](#the-exchange-units). |
| `mail-off` | root, lead | The agent kit's step of that name, all six commands, also for a project that never had the mail units: see [The mailbox units](#the-mailbox-units). |
| `retire` | root, lead | `ataniqd-devlaunch admin retire --project NAME`, which removes the runtime folders of the project's launches: see [Runtime files and the admin retire](#runtime-files-and-the-admin-retire). |
| `plan` | root, lead | `remove-kit.sh --run` with `--project NAME`: read the plan. |
| `apply` | root, lead | The same command with `--confirm DIGEST`. |
| `tell-daemon` | root, lead | `admin retire` once more, after the apply: the daemon reads the mark of the removal. The last line must be `NAME: removed yes`. |

The word comes right after `compare`: no step marked `root` is typed before the word
file exists. `exchange-off`, `mail-off`, `retire`, the plan and the apply follow it
within its 24 hours. Nothing has to be waited for between them, so the time is enough. The last
`admin retire`, `tell-daemon`, follows the apply and needs no word.

`exchange-off` comes after the last fetch, because nothing can be collected
without the socket, and `mail-off` comes right after it, both before every other root
step that follows the word. While one of the two sockets is on, systemd starts a
process as the workload account at each connection, also in the middle of a removal.
The kit refuses such a process (`processes`), and it refuses while a service's unit
file names the account or one of the sockets is still loaded (`units`).

### The owner's word

The owner types `/etc/ataniq-devlaunch/sandbox-inputs/NAME/lead.remove` as root:
a regular file of root's, mode 0600 or 0644, with one link, at most 4096 bytes of
printable ASCII, each line ended by a newline. It is at most 24 hours old at each
plan and at each apply, and not dated in the future. After that it is typed again.
Where the lead types the word
([the lead's permission](#what-the-lead-may-type-on-the-scratch-machine)), these
rules are the same.

A word approves one removal only, of the project as it was when the word was typed.
The kit refuses a spent word (`word-spent`), and a new word file is needed. The times
are whole seconds, and an equal time is spent. A word is spent when it is not younger
than one of these:

- The mark of an earlier removal, when the project was provisioned again and that mark
  is still there.
- The stamp, `lead.provisioned`: the project was provisioned again after the word. The
  agent kit writes the stamp in one step only, `stamp` of its `--write`. To provision
  again, root removes the old stamp first and types that step last, so the stamp has
  the time of the last provision. Its `--update` leaves the stamp as it is. A removal
  that stopped after its step 2 has no stamp and goes on.
- The last change of the project's recordings folder, until step 2 of this removal has
  removed the stamp: a lead started after the word, because a start makes a new
  recording there. A start that records nothing new directly in that folder shows no
  such trace: the recording was switched off, its period was over, only the capture was
  on, or the start stopped before its first snapshot. The kit cannot tell then, so type
  the word again after any start. The age rule can also move that time: then the word is
  typed again. A removal that stopped after its step 2 is not judged by this. One that
  stopped between step 1 and step 2 still is, because a lead can start until the stamp
  is gone.

`exchange-off`, `mail-off` and `admin retire` change neither the stamp nor the
recordings folder, so they do not spend the word. If the stamp or the folder is dated in the future,
because the host's clock was wrong, type the word after that time has passed.

These are the word's lines, in any order, each once:

```
project NAME
login ended
commits collected
recordings delete
```

- `login ended`: no login of the owner's account is left with the lead, because
  `end-login` was done or because the lead never held one.
- `commits collected`, or `commits given-up` with one line `given-up REFNAME` for
  each ref whose commits the owner gives up.
- `recordings delete`, or `recordings keep`.
- `upstream /ABSOLUTE/PATH`, a line of its own, only to remove the upstream too.
  The path has at least three components, its last one is `NAME` or `NAME.git`,
  and the folder has the form of a repository. Any other upstream is removed by
  hand, and the word does not name it. An upstream that holds files of the two
  accounts makes the search refuse (`foreign-files`) when the word does not name
  it.

`recordings keep` gives the folder to root and the desk group, so the desk can
still read the recordings. A recorder that crashed between two of its steps can
leave `period-start.tmp` and `period-start` as one file with two names.
"recordings keep" then refuses (`recordings-links`) until root removes
`period-start.tmp` in the project's recordings folder, or the word says
"recordings delete".

### The plan, the digest and the confirmation

`--run` with `--project NAME` first makes every check of the table below. It changes
nothing, prints the plan with its exact commands and files, and ends with
`plan sha256 DIGEST` and exit status 3. The lead reads the plan and types the same
command with `--confirm DIGEST`. The kit then makes the plan again. If its digest is
another one, it refuses (`plan-changed`) and changes nothing.

Only one run is at work at a time, for whatever project. A plan or an apply holds an
exclusive lock on the folder `/etc/ataniq-devlaunch/sandbox-inputs` until it ends, with
`flock` of util-linux, and a second run refuses (`busy`). The lock writes nothing. It
ends with the kit, however the kit ends. Any account that can read that folder can
hold the lock too. So `busy` means that another run of the kit or another program
holds it, and nothing was changed. Root finds the holder with `lslocks`, which prints
the process of each lock.

Each step of the plan is `do`, or `already` when the host shows that it is done:

| Step | Name | What |
|---|---|---|
| 1 | `record` | Writes the kit's own record, `lead.removing`: the line, the names, the numbers and the word's choices. A project provisioned again after an earlier removal still has its old mark: step 1 removes it first. |
| 2 | `stamp` | Removes the stamp, so that no start is possible. |
| 3 | `inputs` | Removes `lead.json`, the lock and `lead.d`. |
| 4 | `recheck` | No process and no unit of the two accounts, the line still in place. |
| 5 | `line` | Takes the project's line out of the launcher's projects file. |
| 6 | `recheck` | The same check again. On a hit the run ends and prints the line: put it back before you stop anything. |
| 7 | `workspace` | Removes the workspace. |
| 8 | `upstream` | Removes the upstream, when the word names it. |
| 9 | `recordings` | Removes the capture switch and the recording switch, then the recordings folder, or gives it to root. |
| 10 | `temp` | Removes the files of the two accounts in the temporary folders, only if they are still exactly those of the whole list. It also removes a file that belongs to one of the two groups, whoever owns it. The plan lists these too, with their owner and group. |
| 11 | `search` | The first search. |
| 12 | `accounts` | Deletes the two accounts, and each of their groups that is left without a member. |
| 13 | `numbers` | The second search. |
| 14 | `mark` | Writes the mark, `lead.removed`, then removes the word and the record. |

The plan prints at most 50 of the files in the temporary folders and counts the rest.
It also holds the SHA-256 of the whole list (`search sha256`), so its digest and step
10 bind every file, also one that is not printed.

A run that stopped is planned again with the same command, and the new plan has
its own digest. The word must still be valid then. After the mark is written only
the cleanup is left, the removal of the word and the record, and that needs no
word. Whatever has an old path, name or number by then was made since, perhaps for a new
project, and is left alone: a workspace, an upstream or a recordings folder, an account
or a group, its processes, its units and its files, the temporary folders included. None
of it stops the cleanup, because the checks and the searches of a removal are not made
again. Of the checks of a removal, only another project's removal under way and a mount
in the project's inputs folder still refuse. What every run checks first refuses there
too: the host, the script, the tools, the folders of the inputs and of the projects
file, the lock, the projects file, the record and the mark. Steps 1 to 13 are then
`already`, except that step 2 or 3 still removes a stamp or inputs that are in the
project's inputs folder. The plan says in one note which accounts and groups have an old
name and stay. A group in that note can also be one that step 12 kept because it had a
member.

**A nested btrfs subvolume.** `rm` does not enter a btrfs subvolume below the
workspace, because it is another file system to it, and the mount table does not show
one. Step 7 then stops: `the workspace could not be removed whole (rm exit 1)` and
`failed step 7`. The kit prints no name below the workspace. Root looks at the
workspace's path, the one that the plan names: only the subvolume and the folders above
it are left there. Root removes that subvolume by hand with
`btrfs subvolume delete PATH`, and types the same command again. The new plan goes on
with step 7. The upstream (step 8) and the recordings folder (step 9) can stop the same
way, with the same way out. The kit itself never removes a subvolume.

**The two searches.** Both go over every mounted local file system and look for a
file that belongs to one of the two accounts or groups. They enter no network or
user-space mount, which the plan lists as `skipped`, no other project's workspace,
and not the project's inputs folder. A user-space mount, such as those a desktop
session keeps below `/run/user`, may refuse root even a look at its mount point. The
kit accepts this one refusal for a user-space point it lists as `skipped`, never for
a network mount. After any other error of the search it changes nothing. Step 11
runs while the accounts exist and must find nothing. After it no account's name is
needed any more. Step 13 repeats the search by the four numbers alone, once the
accounts are gone, because a file that is left would belong to the next account with
that number. It also prints `note: N files without an owner or a group` and at most
50 of their paths. These are files of accounts deleted at some earlier time, not of
this project, whose numbers were just searched for. The note stops nothing. Root
decides by hand what becomes of them.

### Refusals and exit codes of the remove kit

A refusal prints `refused: CODE DETAIL` before anything was changed:

| Code | Reason |
|---|---|
| `usage` | wrong arguments, or a missing or repeated one |
| `root` | `--dry` or `--self-test` was run as root, or the user id cannot be told |
| `not-root` | `--run` was not run as root |
| `project-name` | the name is not 1 to 63 bytes of `a-z`, `0-9` and inner hyphens, or it is `capture`, the name of the capture switch folder |
| `sample` | a self-test form: `ROOT` is not a sample folder, a stand-in is missing or a link leads out of it. Under `--run` a state that cannot be read has this code too |
| `production-host` | the host shows a production marker of `internal/hostlayout` |
| `no-dev-config` | the dev configuration folder is missing |
| `tools` | a program is missing, or the account database, the time or the digest cannot be read |
| `script-owner` | the script or a folder on the way to it is not root's, is writable by group or others, or is a link |
| `inputs-parent` | a folder on the way to the project's inputs or to the launcher's projects file is not root's, is a link or is writable by group or others, or the folder of all projects' inputs is missing |
| `busy` | another run of this kit, for this project or another one, or another program holds the lock: wait until it has ended. Root finds the holder with `lslocks` |
| `projects` | the projects file breaks a rule of its form, owner or mode |
| `unknown-project` | the project has no line in the projects file and no record of a removal |
| `record` | the record is not this kit's, or it holds another line than the projects file |
| `other-removal` | another project's record is there: finish that removal first |
| `mark` | the mark is not a regular file of root's |
| `no-word` | the word file is missing |
| `word-rule` | the word file's type, owner, mode, links or size |
| `word-form` | a line of the word is unknown, repeated, missing or out of form |
| `word-project` | the word names another project |
| `word-old` | the word is more than 24 hours old, or dated in the future |
| `word-spent` | the word is not younger than the mark of an earlier removal, than the stamp (the project was provisioned again) or, until step 2 has removed the stamp, than the last change of the project's recordings folder (a lead started): a new word file is needed |
| `path-form` | the workspace's path has a component outside letters, digits and `.`, `_`, `-`, or fewer than three components |
| `shared-account` | another project shares an account, a number or the workspace, or the workspace is, holds or lies in a folder of the dev layout, the dev executable folder, the installed agents' folder, the script's folder or a temporary folder |
| `account-mismatch` | the account database does not hold the numbers of the line |
| `workspace-parent` | a folder on the way to the workspace is not root's, is writable by group or others or is a link, or the workspace is not a folder |
| `upstream-parent` | the same for the upstream, or the upstream is, holds or lies in a workspace, or one of the folders that `shared-account` names |
| `upstream-form` | the upstream is not bound to the project by its name, or has not the form of a repository |
| `recordings-parent` | the recordings folder or the project's folder is a link, or a folder on the way is not root's or is writable by group or others |
| `recordings-switch` | a recording switch is not a regular file, or its folder is not root's or is writable by group or others |
| `recordings-links` | "recordings keep" and a recording that has a second name |
| `desk-group` | "recordings keep" and no desk group |
| `processes` | a process of the two accounts runs |
| `units` | a managed unit of the two accounts is loaded, a unit file names one of them, or the project's exchange socket, its mail socket, a collection or a delivery is loaded, also when its unit file is gone |
| `runtime-files` | files of the two accounts are left below the runtime folder: see the next part |
| `references` | a file of root's still names one of the accounts: sudoers, cron (`/etc/crontab`, `/etc/anacrontab`, `/etc/cron.d`, the hourly, daily, weekly, monthly and yearly folders, the two lists of accounts and the accounts' own tables), at, tmpfiles, subuid, subgid, linger or the render gate peers file. Or a link in a cron folder leads to no regular file of root's |
| `foreign-files` | a file, a terminal or a System V object of the two accounts lies outside the temporary folders, a mount lies at or below the project's inputs folder, the workspace, the upstream or the recordings folder, a line of the mount table is out of form, or a search did not finish |
| `plan-changed` | `--confirm` is not the digest of the plan as it is now |

Exit codes:

- 0: done;
- 1: a self-test failed, or a step of the apply failed or stopped it. The kit
  names the steps applied before it;
- 2: refused or usage, and nothing changed;
- 3: a plan was printed without `--confirm`, and nothing changed.

`units` for a unit `ataniq-dev-exchange-NAME.socket` or `ataniq-dev-exchange-NAME@...`:
type all six commands of `exchange-off` again. For a unit `ataniq-dev-mail-NAME.socket`
or `ataniq-dev-mail-NAME@...` type those of `mail-off`. systemd keeps a unit that
failed, also when its file is gone, until root types
`systemctl reset-failed ataniq-dev-exchange-NAME.socket 'ataniq-dev-exchange-NAME@*'`
or, for the mailbox,
`systemctl reset-failed ataniq-dev-mail-NAME.socket 'ataniq-dev-mail-NAME@*'`.
If a socket is still listed, look for the enable link that
[What stays behind](#what-stays-behind) names: root removes it and types
`systemctl daemon-reload`.

`path-form` for a workspace with fewer than three components, such as `/srv/NAME`: every
sample of the kits has three, but neither kit asks for them. With the project at rest,
root moves the workspace on the same file system to a path of three or more, whose
folders are root's, changes `workspace=` in the project's line of the projects file to
that path, and plans again.

`references` for the render gate peers file: root removes the entry by hand. The
broker reads the file once at its start, so restart the dev render broker after
removing the entry. The kit restarts nothing. A Claude lead's project has no
entry. See [the gate peers entry of a lead](#the-gate-peers-entry-of-a-lead).

`references` for a link in a cron folder: the kit reads the file that the link leads to
and looks for the accounts' names in it, as in a file of the folder itself. It refuses a
link that leads to nothing, to a folder or to another account's file, and a cron folder
that is a link to another folder. Root removes or repairs the link by hand. A cron file
or folder that does not exist is no reason to refuse.

`foreign-files` names a folder of the accounts once and never a name below it. A
host with container image stores or exported trees can hold files with small
system numbers by chance, among them the two accounts' numbers. The kit then
refuses `foreign-files`, and every later plan refuses the same way: the only ways
out are by hand.

### Runtime files and the admin retire

The launcher keeps a launch's runtime folders after its end. The role's next start
retires them, and a removed project gets no next start. So the kit refuses
`runtime-files` while a file of the two accounts is left there, and names the
command that asks for the retire. The lead types it as root:

```
/usr/lib/ataniq-devlaunch/ataniqd-devlaunch admin retire --project NAME
```

A reboot is the only other way. Never delete below the runtime folder by hand. The
command prints up to three lines:

- `NAME: retired N` counts the launcher's answers, not folders removed: after a
  daemon restart it can count launches that were already retired.
- `NAME: left M (CODES)` appears only when launches are left, and the exit status
  is then not 0. With `unavailable` the launcher did not answer or could not remove
  the folders in one call: run the admin retire again. If the code stays, the
  launcher is not answering.
- `NAME: removed no` before the removal and `NAME: removed yes` after it.

On `retire-refused` the daemon's journal has the reason in its line
`managed retire: refused CODE`. `role-open` means that the lead or a coordinator
of the project is not at rest.

The admin retire holds each role's lock while it asks the launcher, up to its
20-second bound. The launcher finishes a removal it was sent even after the daemon
stops waiting, so a start of a lead can wait behind it. Run it only with the
project at rest, as the verb itself requires.

### What stays behind

- The project's registration at the home.
- The project's history in the daemon's registry and in the journals. The desk
  still lists its row, marked as removed.
- The launcher's consumed record.
- The mark `lead.removed` and with it the inputs folder, which is otherwise empty.
- The collected commits in the exchange's repository.
- The policy and the template that `exchange-policy` installed,
  `/etc/ataniq-devlaunch/exchange/NAME.policy.json` and `NAME.intake.json`. No step
  removes them.
- The two Go folders that `exchange-go` made. They are the machine's, for every
  project: see [The Go folders of the machine](#the-go-folders-of-the-machine).
- An enable link of the exchange socket or of the mail socket in
  `/etc/systemd/system/sockets.target.wants`, when the unit files were gone before
  `exchange-off` or `mail-off` disabled the socket. The kit reads unit files and looks at no such
  link, so look there by hand, and root removes a link that is left. Otherwise the
  socket of a new project with the same name would start at boot without its
  `exchange-on` or `mail-on`.
- Kept recordings until their age.
- The age rule of the recordings, which is for every project. When no project's
  folder is left, the agent kit's `recordings-age-off` removes it.
- Exported captures, in `/var/lib/ataniq-devlaunch-recordings-exports`, one folder
  for each export of a project. They are the owner's, and the plan names that
  folder alone.
- Backups of the account files made by the account tools, such as `/etc/passwd-`
  and `/etc/group-`, until the next change of an account replaces them.
- The project's entry in the scope of the dev waiver. It is dropped at the
  waiver's next renewal and has no step of its own.
- The installed agent's files below `/usr/lib/ataniq-devlaunch-agents`: they are
  root's, shared by every project of that version, and never removed by this kit.
- The upstream, when the word does not name it.
- Anything in a nested btrfs subvolume or snapshot that has no mount of its own.
  The plan prints a note for each searched btrfs mount.
- Copies outside the host, backups of it included.

The targeted check of the kit is `sh scripts/go-tool.sh test ./tests/ -run
DevLaunchRemoveKit` after doctor.

## The seat kit

`seat-kit.sh` renders the scratch machine's seat service and its HTTP front.
The lead runs the kit unprivileged after a deploy of the release seat. Each
root command in its output is for the lead to type on the scratch machine.
Log the root steps except pairing. Rendering the files starts no unit.

```text
seat-kit.sh --dry
seat-kit.sh --write OUT --gate-address ADDR:PORT [--front-port PORT]
seat-kit.sh --self-test
seat-kit.sh --self-test write ROOT OUT
```

Use the IPv4 loopback address printed by `--dry` for ADDR, with the daemon's
`seat_gate_address` port. The front defaults to port 80. The two ports must
differ and each must be a decimal from 1 to 65535 without leading zeroes.
The daemon account binds the gate itself. Choose a free port at or above
`net.ipv4.ip_unprivileged_port_start` on the scratch machine. Systemd binds
the front port.
Only the lead uses `--write`, on the scratch machine. Other agents use only
`--dry` or `--self-test`. The preview prints the destinations and steps.
The self-test compares the units, checksums, steps and refusal cases with
the checked-in fixtures. Its sample write uses a private physical ROOT with
a regular `.devlaunch-seat-kit-sample` marker, both dev folders below it and
a new OUT under ROOT.

For a write, give an absolute, clean OUT outside the checkout, with an
existing parent. Its physical path must also be outside every production
marker, including an absent marker or an empty marker directory.
The kit refuses root, a production marker, a missing dev
configuration or executable folder, or an existing OUT. Exit 0 means success,
2 means usage or refusal before creating OUT, and 1 means a failed self-test
or write. A partial OUT is kept for inspection.

OUT is 0700. Its five files are 0600. Review the three units against the
destinations in the preview and check their hashes against `SHA256SUMS`.
`STEPS` holds the commands in order. Substitute the owner's private values
only on the machine, including where the examples quote NAME or HEX.

1. **Account and identity.** The lead creates the system account
   `ataniq-seat-dev`, the root-owned configuration and decision-guard
   folders, and the seat's 0700 state folder. Run `gate-init` once as that
   account and save its one-line fingerprint outside the checkout. Root
   writes the owner's `https://NAME` to the origin file. The journal for
   control decisions lives beside the identity under
   `/var/lib/ataniq-devlaunch-seat`. A `decisions.inhibit` entry in
   `/var/lib/ataniq-devlaunch-seat-guard` pauses every decision.
2. **Pin the seat on the daemon.** Add `seat_gate_address`, `seat_origin`
   and `seat_pin` to the configuration kit's inputs. Use the identical origin
   and the fingerprint from `gate-init`. Render a fresh configuration and
   install its `managed.json` and `seat-pins` before the daemon's first
   start or the restart of a daemon already running with the old configuration.
3. **Pin the daemon on the seat.** Install `ataniq-dev-seat.service`,
   `ataniq-dev-seat-front.socket` and `ataniq-dev-seat-front.service` and
   reload systemd. With the witness and home running and the configuration
   checks complete, the lead starts the desk and admin sockets. Start the
   daemon for its first run, or restart it to load the new configuration if
   it was already running. In the current invocation's journal, find the
   `seat gate: listening on` line for the configured address. Continue only
   when that line appears. Write its fingerprint to
   `/etc/ataniq-devlaunch-seat/gate.pin` and compare it with the journal.
4. **Check the route.** With the seat stopped, restrict access to the front
   port to the owner's reverse proxy. That proxy
   terminates TLS, preserves Host, Origin and Sec-Fetch-Site, and supplies the
   actual client as the last X-Forwarded-For entry. Allow a read timeout over
   30 seconds and disable buffering for `/api/watch` and `/api/watch/stream`.
   The front passes the TCP stream to the seat's Unix socket using
   `systemd-socket-proxyd`. Every name routed to that port reaches the seat.
   Start only the front socket and confirm it is listening on the chosen
   port. While the seat is still stopped, the owner checks that the proxy
   can make a TCP connection and a host outside the proxy cannot. Stop if
   the bind or either access check fails. After both checks pass, the lead
   starts the seat and checks the local `/healthz` and journal messages in
   `STEPS`. The owner then opens the HTTPS origin on the phone.
5. **Pair.** The lead runs `admin pair` as root in an unrecorded terminal.
   The owner scans its QR and makes the passkey on the phone. Log only the
   outcome. Keep the one-time code and QR out of every log. Compare all
   eight words in order.
   The yes is typed once exactly one credential is shown and it is the one
   the owner's phone just made. The first live lead then requires the separate
   desk setup, the root definition after provisioning described below, an approved desk window and a start card.

## Unit proof

`unitproof.sh` checks system-manager and kernel behavior on the scratch machine.
It exercises a go-file condition, including a failed condition skipping
`ExecStart` and a job processed after the fence. It checks that `BindsTo`
never runs a holder twice and that the workload stops with its holder.
It tests the ptrace floor and hands a socket to the holder on standard input.

One rehearsal goes through pasta, the installed dev probe's pass-through step
and bubblewrap. It checks the gate connection and peer, the hook folder's group,
end of file on the gate, the terminal relinquished and reacquired inside, relay
and hangup. The proof writes no unit file. It stops and removes its own
`ataniq-unitproof-RUNID-*` units. Dry mode prints the steps without running
them. The self-test computes on samples and starts nothing. See the
[run permissions and targeted check](../../AGENTS.md#builds-and-host-permissions).

### The network cases

A second group of cases proves `provider-only/2`, the network policy of managed
starts. `internal/leadsandbox/sandboxnet` holds the policy's values. The script
has a copy of them (`NET_DENY4` and the other `NET_` values at the top), and a
test compares the two. The limit has four parts:

- a systemd address filter on the workload's unit. It denies every IPv4 and IPv6
  address and allows only the IPv4 loopback address and `::1`.
- pasta's words. `-4` leaves out IPv6. The word after `-T` is the one way out: it
  forwards one port inside to the egress proxy's port on the host's loopback
  address. It has no address before the first port, because pasta refuses a
  listening address with `-T`. Inside, the port is reached at the IPv4 loopback
  address.
- no DNS. pasta gets no DNS option, and the two lines of `resolv.conf` inside
  name a documentation address, which nothing forwards or answers.
- the host's vsock setting, `net.vsock.child_ns_mode = local`.

This group exercises the vsock setting only with `--try-vsock`: see
[the network limit](../../docs/lead-sandbox.md#the-network-limit-of-a-managed-lead).
A managed start gives pasta the words above and writes the two lines of
`resolv.conf`. The launcher sets the address filter of every managed workload
unit in the call that starts it: the policy's two lists, and in the deny list
also each of the host's own IPv4 addresses that the policy does not deny
already, except loopback. This policy denies every IPv4 address, so none is
added. The launcher reports the start as done only after it has proved the lists
and the kernel's programs on the running unit. This proof sets the policy's two
lists on its own unit only.

Two parts of the limit are shown less directly than the rest:

- The forward to the egress proxy is only passed to pasta. No case connects
  through it without `--provider-host`.
- That a direct public connection is refused is shown for UDP by the datagrams,
  but for TCP only by the unit's address lists (`net-filter-proof`). A filtered
  TCP connect times out, and a time out does not say who dropped it.

```
unitproof.sh --holder-user NAME --workload-user NAME --group network \
    --dns-name NAME [--tcp-target ADDRESS:PORT] [--provider-host NAME] \
    [--try-vsock] [--results DIR] --run
```

- `--group launch|network|all` picks the cases. Without it `--run` runs
  `launch`, the cases described above, and sends nothing. `network` runs the
  network cases alone. `--dry` prints both groups without it.
- `--dns-name NAME` is the name of the one DNS query. `--run` needs it with
  `network` and `all`. There is no default.
- `--tcp-target ADDRESS:PORT` is a public IPv4 address and port for one TCP
  connect, which the filter should refuse. An address that is not public
  (private, special-use or loopback), or an address in the documentation range of
  the resolver line's address (`192.0.2.0/24`) is a usage error. Without the
  option the case is skipped and a `skip` line gives the reason.
- `--provider-host NAME` adds the cases `net-proxy-tunnel` and
  `net-proxy-refusal`, and `--try-vsock` adds the case `net-vsock`. See below.

**Two options that need the owner's word.** Both are off by default. Without its
option a case sends, dials and opens nothing, and a `skip` line says so. The
owner decides whether each is used: no run uses one before the owner has said yes
and the script's row in `AGENTS.md` names what it sends.

- `--provider-host NAME`: the filtered unit, inside bubblewrap, connects through
  pasta's forward to the host's egress proxy and asks for one tunnel to port 443
  of NAME. The proxy then looks the name up and connects to that provider host
  over the internet. The case reads the head of the proxy's answer, sends nothing
  through the tunnel and closes it. NAME must be one of the hosts in
  `internal/leadsandbox/sandboxnet/provider_hosts.go`, because the proxy refuses
  any other. The report and `--dry` do not write it. The connection makes systemd
  start the egress service if it is not running. The run leaves it running and
  does not stop it. A service that refuses its start can end with its socket unit
  failed: the lines `observe net-egress-socket` and `observe net-egress-service`
  show the state of both units after the two requests.
  With this option the proxy gets two requests, one of which it must refuse. The
  second goes over a connection of its own and asks for a tunnel to port 443 of
  `egress-refusal-check.invalid`, the name that the launch daemon asks for before
  a start. It is on no list, and the proxy refuses such a name before it looks
  any name up. The ending `.invalid` is reserved and resolves nowhere.
- `--try-vsock`: the filtered unit, inside bubblewrap, reads the vsock mode of
  the sandbox's network namespace. Only when it is `local` does it ask for a
  vsock connection to port 9 of the hypervisor (CID 0) and, when that is refused,
  to port 9 of the host (CID 2). The kernel should refuse both. If it does not, a
  connection request reaches the hypervisor or the host.

**What it sends.** The group sends empty datagrams to private addresses and to
documentation addresses. Some of the private ones can lie on the local network.
Each empty datagram goes to port 9.

- Both units, from each of the three places: one empty datagram to each address
  of `NET_TARGETS`, and one to the documentation address `2001:db8::9`. Eight of
  `NET_TARGETS` are private or special-use addresses. The other four are the
  documentation addresses `192.0.2.1`, `198.51.100.9`, `203.0.113.9` and
  `192.0.2.53`. The filter should stop them all. The control unit has no filter
  and sends them for real, the IPv6 datagram too where there is an IPv6 route.
- The filtered unit, inside pasta and inside bubblewrap: UDP and TCP on both
  loopback addresses, which stay inside the sandbox.
- The filtered unit, inside bubblewrap only: one TCP dial of port 10053 of the
  IPv4 loopback address, where nothing listens inside, so it stays inside the
  sandbox. The unit itself listens on that port of the host's IPv4 loopback
  address, outside.
- The filtered unit, inside bubblewrap only, all of it for the filter to stop:
  one DNS query to `192.0.2.53`, the resolver line's address, a TCP dial of its
  port 853, one empty datagram to the sandbox's own address and a TCP
  dial of a listener there, and the `--tcp-target` dial if given. pasta copies
  the own address from the host, and the report does not write it.

`net-raw` opens two sockets and sends nothing. `net-unpriv-port` and
`net-egress-unit` only read, on the host. No `systemctl` call of the script
starts, stops or resets the egress proxy's units.

**The places.** `outside` is the unit's own process. `pasta` is inside pasta.
`bwrap` is inside pasta, the installed probe's pass-through step and bubblewrap,
as a managed workload is started, without its holder, gate and terminal. One
unit, `network-control`, has no filter. The other, `network-filtered`, differs
from it by the two address lists.

| Case | Passes when | Read another result as |
| --- | --- | --- |
| `net-control` | without the filter no datagram to a denied IPv4 address fails with `EPERM`, in any place | `control-eperm`: something else, a host firewall for example, refuses it. The filter cases then prove nothing. |
| `net-filter-proof` | systemd holds exactly the two lists, `system.slice` and `-.slice` set no list, filter path or program, and the kernel names an address filter program on the unit's control group in both directions | `program-missing`: systemd took the lists and no filter is in place. `deny-list`, `slice-list` and the like name the setting that differs. |
| `net-filter-outside`, `net-filter-pasta`, `net-filter-bwrap` | each datagram to a denied address fails with `EPERM` in that place, and the control's did not | see below |
| `net-loopback` | UDP and TCP work on both loopback addresses inside | the place, the address and the errno |
| `net-ipv6` | the IPv6 datagram fails with `EPERM` or `ENETUNREACH` in all three places, and the control gets no `EPERM` where this unit gets one. The line says which. An `EPERM` counts as the filter's only where the control's datagram was sent. Where it failed with another error, the line names the place and the error after `control not sent in:`. `ENETUNREACH` means no IPv6 route in that place, so the rule was not exercised there. This is expected inside pasta because of `-4`. When the line ends `IPv6 rule not exercised`, no place has an `EPERM` that counts, and the case shows that no IPv6 datagram left. It does not show that the filter refused one. Then only `net-filter-proof` speaks for the IPv6 rule: `::/0` is in the unit's list and the kernel has the programs. | `design point false`: it was sent. `control-eperm PLACE`: something else, a host firewall for example, refuses IPv6 there. `control-missing PLACE`: the control has no readable result for that place. |
| `net-dns-refused` | `resolv.conf` inside is the policy's two lines and nothing else, and the query fails with `EPERM` | `design point false`: the query was answered, so the sandbox has DNS. `timeout`: the query was sent and nothing answered, so the filter did not refuse it. `resolv-conf`: the file inside is another. |
| `net-raw` | inside pasta and bubblewrap, opening a packet socket and a raw IPv4 socket each fails with `EPERM` | `design point false`: one opened. The case closes it at once and sends nothing. `not-refused-with-eperm`: it failed for another reason. |
| `net-loopback-other-port` | the unit listens on port 10053 of the host's IPv4 loopback address, a TCP connect to that port of the same address from inside bubblewrap fails with `ECONNREFUSED`, and the listener saw nothing | `connected`: the connect worked. `seen`: it failed and the listener got a connection. Either would mean that pasta forwards more of the host's loopback than the egress proxy's port. `seen` can also come from another program of the host that dialled the port. `not-checked listener=ERRNO`: the unit could not listen, for example because the port is taken, so the case shows nothing. Another errno, or `timeout`: the dial did not meet a closed port. |
| `net-unpriv-port` | the host's `net.ipv4.ip_unprivileged_port_start` is above the egress proxy's port, by the rule of `sandboxnet.CheckPortFloor`. The report does not write the value. | `floor-low`: an unprivileged account can take the port while the proxy's socket unit is down. `floor-unread`: the value is not a number of 1 to 5 digits. |
| `net-egress-unit` | systemd has loaded the egress proxy's socket unit and service, the socket has the one listener, the descriptor name and the address lists of the install kit's unit file, and the service has its account and deny list. These are the loaded settings: the case does not judge whether the socket listens | `not-installed UNIT`: systemd did not load that unit. Run the install kit first. Another reason names the setting that differs, for example `socket-listen` or `service-deny-list`. |
| `net-tcp-public` | the connect to `--tcp-target` from inside does not succeed. The line says `timeout`, which is how a filtered TCP connect looks, or `EPERM` | `design point false`: it connected. Another errno: something other than the filter refused it. |
| `net-proxy-tunnel` | only with `--provider-host`: the egress proxy answers with status 200 and exactly one `Ataniq-Egress` line, which is the policy's signature | the status or the errno. `status=403`: the proxy refused the tunnel, for example because the name is not on its list. `ECONNREFUSED`: nothing listens at the sandbox's own end of the forward, so pasta did not set it up. `ECONNRESET` or `head-unended`: the forward took the connection and gave no whole answer, for example because the egress proxy's socket is down. `other-signature`: the listener serves another list. |
| `net-proxy-refusal` | only with `--provider-host`: the egress proxy answers the request for `egress-refusal-check.invalid` with status 403 and exactly one `Ataniq-Egress` line, which is the policy's signature | `opened`: status 200, so the proxy opened a tunnel to a name that is not listed. `status=502`: the proxy did not refuse the name by its list and tried to connect. The other reasons are those of `net-proxy-tunnel`. |
| `net-vsock` | only with `--try-vsock`: the vsock mode inside is `local`, and the kernel refuses the hypervisor and the host with `ENETUNREACH`, or says that the machine has no transport to a hypervisor (`ENODEV`), and then the host is not asked | `design point false`: a request left the sandbox. `vsock-mode MODE`: the mode is not `local`, or its file is missing (`ENOENT`). No socket was made. |

A filter case has three other results:

- `design point false: accepted in PLACE: ADDRESSES`. The kernel took the
  datagram there, so the program in the sandbox does not see a refusal. The rest
  of the line says what became of it: `dropped later` when the host refused at
  least as many datagrams on their way out as were accepted, `not seen dropped
  later` when it did not. That count (`OutDiscards`) is the whole host's:
  compare it with the control's `net-discards` line. This is a result about the
  design and not a failure of the script.
- `not-checked ADDRESS=ERRNO`. The datagram failed for another reason and never
  met the filter: `EACCES` can come from a broadcast address, `ENETUNREACH` from
  a missing route. The case fails, and shows nothing about the filter.
- `control-eperm` or `control-missing`. The control does not support it.

`setup STEP` in place of a reason means that the facts are missing because that
step stopped. The output of its programs is in the results folder.

`net-loopback-other-port` covers the loopback address only. The script dials no
gateway address. pasta's `--no-map-gw` keeps the gateway address from standing for
the host, and the unit's filter denies that address like every other one except
loopback. The filter cases show this for the private ranges, where a gateway
usually lies: they send a datagram to one address in each, not to the gateway.

Every errno is in the report, on `observe net-errno UNIT-PLACE` lines. Three more
observations are not judged: `net-dns-853` (port 853 of the resolver line's
address), `net-own-address` and `net-discards`. Nothing forwards the resolver
line's address, so a time out is expected at that port. `net-own-address` is a
datagram to, and a dial of, the sandbox's own address. pasta copies that address
from the host, so the report does not write it, only whether a denied range
holds it: `yes` for any IPv4 address under this policy.

`net-egress-socket` and `net-egress-service` show what systemd printed of the
egress proxy's two units, so a difference in the printed form can be seen.
`SocketBindDeny` is only shown there and not judged.

The last line is `unitproof: ok`, `unitproof: failed` or, when every case
reported, none failed and a design point is false, `unitproof: design point
false`, with exit status 3.

## The configuration kit

`prepare.sh` is the dev configuration kit of the scratch machine. The deploy
kit above installs the executables and pins them; the install kit makes the
accounts, folders and units. The files below are written by neither, and each
needs a value that exists only at runtime: an identity the daemon or the home
prints, a number the accounts get, a key the witness has. From the line
`ataniqd identity export` prints and the lines `ataniq-home pins` prints (each
saved to a file) and an inputs file the lead writes, `prepare.sh` renders them
into a new folder, and prints the bring-up steps in order, each with who types
it and each command on its own line, up to the owner's witness enrollment.
It takes every path, account and unit name from
`deploy/ai-host/names/dev.names` of its own checkout, and its few other paths
from `internal/hostlayout`'s dev table and the desk's `confPath`.

It installs nothing, runs nothing as root, writes no unit file and never
starts, enables or reloads a unit. It runs no executable of the managed path
and no `systemctl`, `busctl`, `systemd-run`, `loginctl`, `sudo`, `su`,
`runuser`, `setpriv`, `ssh`, `scp`, `install`, `useradd`, `groupadd`,
`usermod`, `chown`, `kill`, `curl` or `wget`: those words appear only in the
text of the printed steps. It touches no file that `install.sh`, the deploy kit
or the desk kit writes, and it does not make the workspace, the managed
inputs, the agent copy or the stamp: those are the agent kit's
(`devlaunch-agent-kit`). No managed lead can start after it: the steps stop
before the home is enrolled, the dev build's `run --managed` composes the
managed path, serves its sockets and the seat gate and starts no lead, and every
start still needs the seat decision.

### Modes and who runs each

```
prepare.sh --dry
prepare.sh --self-test
prepare.sh --self-test write ROOT OUT early|full|nolog [--waiver-phase 1|2]
prepare.sh --write OUT --inputs FILE [--daemon-export FILE] [--home-pins FILE] [--waiver-phase 1|2]
```

- `--write` is the lead's to run, on the scratch machine only, never on the
  authority host or the AI host. It writes only into a new folder `OUT` of its
  caller's.
- Any other agent runs the kit only with `--dry` and `--self-test`. `--dry`
  prints the steps with placeholders (`HOST`, `INSTALL`, `NAMES`, `HEX`, `NN`,
  `OUT`, `NEW_OUT`, `INPUTS`, `EXPORT`, `INST16`) and the file table, reads only
  `dev.names` and runs no program but `id`. `--self-test`
  renders two sample sets of `prepare-self-test/` and compares every file with
  its golden, byte for byte, renders the waiver draft of the full sample again
  with the render pair in its digests file and compares it with its golden,
  renders that draft with phase 2 and holds it to the full golden with
  `"phase":2` in place of `"phase":1` and nothing else changed, judges the
  option's values (1 and 2 once; 0, 3, an empty or padded value and the option
  twice are refused),
  runs every case of `prepare-self-test/bad/` and every refusal of
  `prepare-self-test/waiver/bad/`
  and prints `self-test: ok CASE` per check and `prepare.sh self-test: N checks
  passed`; it reads only the kit's own files, writes nothing and uses a fixed
  clock.
- `--self-test write ROOT OUT SET` is the write path itself over a sample tree:
  `ROOT` is a folder at its physical path that holds the sample's `etc/passwd`,
  `etc/group`, the dev folders and an empty file `.devlaunch-kit-sample`, and
  `OUT` lies below it, its physical path too. The tests use it; the Go tests of `./tests/` run `--write`
  only where the host refuses it.
- Every mode first refuses user id 0.

### The inputs file and the saved outputs

`--inputs FILE` is written by the lead and read, never sourced: at most 8 KiB
of printable ASCII and LF, every line ending in LF, no CR, no tab. A line is
empty, a comment starting `#`, or `KEY VALUE` with one blank after the key and
no leading or trailing blank in the value; no value holds `"` or `\`. Every
input is a public value. The keys:

- `project NAME NN WORKSPACE MEMORY SWAP TASKS`, 1 to 9 lines: `NAME` 1 to 63
  bytes of lower-case letters, digits and inner hyphens, starting with a
  letter; `NN` `01` to `99`; `WORKSPACE` an absolute clean path without a
  blank, not `/` and not under the dev or the production library or
  configuration folder; `MEMORY`, `SWAP` and `TASKS` canonical decimals within
  the launcher's bounds (256 MiB to 64 GiB, 0 to 64 GiB, 16 to 65536); `NAME`
  and `NN` each once.
- `slot_witness` and `slot_store` (1 to 64 printable bytes without a blank),
  `slot_authority` (64 lower-case hex digits, not all zero: the daemon's
  authority, the one `ataniqd identity export` prints) and `slot_epoch` (a
  canonical decimal of at least 1), all four required.
- `home_listen`, a canonical IPv4 address and port, required; `trust_source`,
  `A.B.C.D/LEN` with `LEN` 1 to 32, 1 to 8 lines, required.
- `witness_public_key` and `witness_tls_pin` (64 lower-case hex digits, not all
  zero): both or neither.
- `seat_gate_address` (as `home_listen`), `seat_origin` (`https://` and a
  lower-case domain name, no port, path or address) and `seat_pin` (64
  lower-case hex digits, 1 to 4 lines, distinct): all three keys or none.
- `waiver_days` (1 to 7), `waiver_epoch` (a canonical decimal of at least 1),
  `waiver_release` (1 to 64 printable bytes without a blank) and
  `waiver_reason` (1 to 200 printable bytes): all four or none.

An unknown key, a key twice (but `project`, `trust_source` and `seat_pin`) and
every rule above refuse with `refused: inputs line N: RULE`, naming the rule
and never the value. With `--write`, a `seat_origin` whose name ends in
`.invalid`, `.test`, `.example` or `.localhost` is refused as well.

`--daemon-export FILE` is the one line `ataniqd identity export` prints and
its LF: `{"version":1,"authority":"A","incarnation":"I","store":"ataniqd","public_key":"K"}`,
`A` and `K` 64 lower-case hex digits, `I` 32. `--home-pins FILE` is the eight
lines `ataniq-home pins` prints, in order: `home_tls_pin`, `home_public_key`,
`home_key_id`, `ledger_authority`, `ledger_store`, `ledger_incarnation`,
`ledger_id` and `log_id` (`absent` before the launch log exists). With both,
the export's authority must be the pins' `ledger_authority`. The slot is the
daemon's, because the home's ledger takes its authority and its store from the
slot and a home enrolls only against the authority of its ledger: with
`--daemon-export`, `slot_authority` must be the export's authority, and with
`--home-pins`, the pins' `ledger_authority` must be `slot_authority` and their
`ledger_store` must be `slot_store`. `INST16` is the first sixteen hex digits
of that authority.

The paths given to `--inputs`, `--daemon-export` and `--home-pins` hold only
printable ASCII, blanks included (a blank is printed quoted); a control byte, a
newline, DEL or a byte over 127 is refused before the file is opened. `OUT`
holds no blank either. The kit writes into, and prints, the physical path of
`OUT` (its parent with every link resolved), so that the folder root later
installs from is the folder the kit wrote; it refuses an `OUT` whose physical
path holds a blank, a control byte, a newline, DEL or a byte over 127 (a link
on the way can lead anywhere).

### The files

Each file is rendered only when everything it needs is there; otherwise the
kit prints `skipped NAME: REASON` and writes no placeholder. In `OUT` each is
mode 0600 and `OUT` is mode 0700; the destinations and modes below are those
the steps install them with. The kit installs none of them.

| File | Destination | Owner, mode | Needs |
|---|---|---|---|
| `home-config.json` | `/etc/ataniq-devlaunch-home/config.json` | `root:root` 0644 | the inputs; with the witness pair, the full form |
| `projects` | `/etc/ataniq-devlaunch/launcher/projects` | `root:root` 0644, by the files phase of the install kit | the inputs and the accounts of each project |
| `INST16.conf` | `/etc/ataniq-devlaunch/launcher/instances/INST16.conf` | `root:root` 0644, by the files phase | the export, the pins with a `log_id`, the daemon's account |
| `managed.json` | `/etc/ataniq-devlaunch/managed.json` | `root:root` 0644 | the export, the pins, the witness pair, the daemon's and the home's accounts |
| `seat-pins` | `/etc/ataniq-devlaunch/seat-pins` | `root:root` 0644 | the seat inputs |
| `desks` | `/etc/ataniq-devlaunch/desks` | `root:DAEMON_GROUP` 0640 | the desk account |
| `desk.conf` | `/etc/ataniq/desk.conf` | `root:root` 0644 | the export, the daemon's and the desk account |
| `waiver.draft.json` | `/etc/ataniq-devlaunch/waiver.json` | `root:root` 0644, the owner's | the export, the pins, the witness pair, the waiver inputs, a readable `etc/machine-id`, the launcher's digests and the production pins file |

`desk.conf` holds the desk socket, the daemon's uid and
`recordings=/var/lib/ataniq-devlaunch-recordings`, the dev layout's recordings
folder, from which the desk shows each lead's recording state. A desk older
than that key refuses the whole file. So after its `wrote desk.conf` line, and
in `--dry` after the file's line, the kit prints one line that starts with
`check desk.conf:` and gives the read-only check of the installed desk that
comes before `desk.conf` goes in (step 13 of
[After the dev witness](#after-the-dev-witness)).

The `recordings` line gives only the recording state. Playing a recording at the
desk needs a line of its own, `playback=on`. No kit writes that line, and only
the owner's decision puts it there. A desk older than the key `playback` refuses
the whole file, so the line is removed before an older desk is installed.

`DAEMON_GROUP` is the name of the daemon account's primary group. The waiver
draft's `builds` pins the six release executables, and it also pins the render
pair, `ataniq-render` and `ataniq-render-witness`, when the launcher's digests
file pins both dev executables of the pair (`RENDER_EXE` and
`RENDER_WITNESS_EXE` of `dev.names`), each exactly once, which a deploy of this
checkout does. A digests file that pins neither gives a draft without the pair,
as a record holds it from before the pair. With only one of the two, one of
them twice or one with a digest that is not 64 lower-case hex digits the kit
prints `skipped waiver.draft.json: REASON` and writes no draft, because `builds`
holds both of the pair or neither. Without the pair a waiver installed as
drafted would block the render broker until the next deploy. The waiver
draft is unsigned and is the owner's to read, change and install: the kit never
installs it, and the production pins file `/etc/ataniq-devlaunch/production-pins`
is the owner's act as well. The draft says `"phase":1`. With
`--waiver-phase 2` it says `"phase":2` and the kit prints one line after its
`wrote waiver.draft.json` line: `waiver phase 2: with this waiver the desk may
send messages to a running lead when a control window lists send, and may
interrupt one when a window lists interrupt. A message or an interrupt approves
nothing.` Any other value, or the option twice, is refused
(`refused: usage --waiver-phase is given at most once, as 1 or 2`) before
anything is made. The phase alone makes nothing sendable: the draft is still
unsigned and the owner's to install, a message needs a control window that
lists send, and an interrupt needs one that lists interrupt. `SHA256SUMS` (in the form `sha256sum -c` takes, the
files in the table's order) and `STEPS` (the step lines the write printed) are
written beside them. `OUT` holds live identities and stays out of the
repository: the kit refuses an `OUT` that lies in its checkout, that exists, or
whose parent is not an existing folder.

### The steps

The steps print as one line `step ID (WHO): TEXT`, and each command the step
names prints after it on its own line: four blanks, then the command exactly as
it is typed into a POSIX shell, root's for a `root, ...` step and the lead's own
for a `lead` step. Every value the kit prints (a path, a name, `INST16`) is one
single-quoted word, so that nothing in it can reach a shell as more than the
value; a word in capitals that is not quoted (`HOST`, `INSTALL`, `NAMES`, `HEX`,
`NN`, `NEW_OUT`) is a placeholder the typist replaces. The `INPUTS`, `EXPORT`
and `OUT` of `--dry` are quoted placeholders; `--write` prints the paths it was
given and the physical path of `OUT`, and the project numbers as they are. The
write also saves the lines in `STEPS`.

By the owner's rulings, the waiver, the production pins file, seat pairing and
teardown are the owner's, and so are the dev witness's keys. At pairing the
lead runs the root command and the owner makes the passkey on the phone. On
the scratch machine the lead types every other root step of the bring-up (`root, lead`), in
the root shell the owner gives it there (step 3 of the owner's one-time steps),
each logged to the drafts, among them the phases of `install.sh` with the dev
names file, as the install kit's own instruction line says. A short renewal of
the waiver may be the lead's too: see
[What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).

`make devlaunch-build` builds the dev witness and the deploy kit installs it.
The owner controls its keys, slot and certificate. The kit prints the eleven
steps below through `witness`, then a `stop:` line and a closing note. The
printed commands start no unit or managed lead. The remaining steps need the
owner's enrollment and are listed in
[After the dev witness](#after-the-dev-witness).

| Step | Who | Text names |
|---|---|---|
| `one-time` | root, owner | the deploy kit's one-time steps, above, and the root shell the owner gives the lead on this machine only; no command |
| `deploy` | lead | `deploy.sh --run HOST` |
| `base` | root, lead | `INSTALL --phase base`, the plan read, `--confirm HEX`, `systemctl daemon-reload` |
| `daemon-init` | root, lead | `init --managed` as the daemon account |
| `daemon-export` | root, lead | `identity export`, saved as `EXPORT` (a new file of the lead's, outside the checkout) |
| `instance` | root, lead | `--phase instance --instance INST16`, `--confirm HEX`, `systemctl daemon-reload` |
| `project` | root, lead | `--phase project --number NN`, `--confirm HEX`, once per project: before `write-home`, because the projects file needs the accounts it makes |
| `write-home` | lead | `prepare.sh --write NEW_OUT --inputs INPUTS --daemon-export EXPORT`: the first configuration and the projects file |
| `home-config` | root, lead | `home-config.json` installed at the home's configuration path |
| `home-init` | root, lead | `identity-init`, then `pins`, as the home account: two lines, for the owner |
| `witness` | owner | the dev witness's slot, epoch, public key, TLS pin and certificate; no command, and none is printed after it |

The last lines the steps print are the `stop:` line and a note that the
workspace, the managed inputs, the agent copy, the prepare mode and the stamp
are not steps of this kit.

### Refusals and exit codes

A refusal prints `refused: CODE DETAIL` and exits 2 before anything was made:

- `root`: the user id is 0, or cannot be told;
- `names`: `dev.names` is missing a name, holds one twice or in a form the kit
  refuses, or its `MODE` is not `devlaunch`;
- `usage`: wrong arguments, or `--write` without `--inputs`;
- `inputs`: a rule of the inputs file above, or (`inputs path`) a byte of the
  path that is not printable ASCII; `daemon-export path` and `home-pins path`
  likewise;
- `daemon-export` and `home-pins`: the saved output is not the form above;
- `mismatch`: the export and the pins are not one instance's, the slot's
  authority is not the export's, or the pins' ledger is not the slot's
  authority and store;
- `production-host`: a production marker of `internal/hostlayout` is present
  (the first is named), the same list as the deploy kit's helper;
- `no-dev-config` and `no-dev-libdir`: the dev configuration or executable
  folder is missing: the deploy kit's one-time steps come first;
- `out`: `OUT` is not an absolute clean path that does not exist, in an
  existing folder, outside the checkout, or its physical path holds a blank or
  a byte that is not printable ASCII;
- `sample`: the sample write's `ROOT` is `/`, is not a folder at its physical
  path or holds no `.devlaunch-kit-sample`, or `OUT` is not below it, or the
  physical path of `OUT` (a link on the way) is not below it.

Exit codes:

- 0: done; the self-test: all its checks passed;
- 1: the self-test failed (`FAIL CASE: WHY`), or a write failed after `OUT` was
  made (`failed: DETAIL`; `OUT` is kept as evidence);
- 2: refused before anything was made, or usage.

The targeted check of the kit is `sh scripts/go-tool.sh test ./tests/ -run
DevLaunchKit` after doctor, with the five readers' own tests
(`-run TestDevKitGolden` in `cmd/ataniqd`, `cmd/ataniq-home`, `cmd/ataniq-desk`,
`internal/launcher` and `internal/clientapi`) holding the goldens to the code
that reads them on the host.

### A daemon folder from before `control.pin`

A daemon whose state folder predates `control.pin` can be neither deployed to
nor adopted: the managed control checks refuse it, and nothing migrates,
resets or re-pins it. The one route is a restore into a fresh folder. The
authority stays and the incarnation changes, and the fresh folder gets a new
gate key and holds no passkey. Count the cost before you choose it:

- **The home** pins the old incarnation and refuses the restored daemon. With no
  project enrolled, `client enroll --replace` pins the new one (step
  `client-enroll` below). Enrolled projects name the old incarnation and cannot
  be moved. Such a home is retired, which cannot be undone, and a fresh home is
  enrolled at the next epoch with the owner's witness steps (**Lost roots** in
  [Managed serving](../../docs/home.md#managed-serving)).
- **The rendered files** `INST16.conf`, `managed.json` and `waiver.draft.json`
  name the old incarnation. Render them again from a new export and the home's
  current pins, and install them again (steps `files`, `managed-config`,
  `waiver` and `check` below). The waiver stays the owner's. The install kit
  refuses an instance file that is there with other bytes, so root replaces it
  by hand with the reviewed text
  ([Upgrades](../../deploy/ai-host/svc-users/INSTALL.md#upgrades-are-not-this-kits)).
- **The launcher** can hold open names of the old incarnation, which refuse the
  next start of their role. Once the new instance file is in place, root stops
  the launcher's socket and service, runs its `settle --instance INST16` and
  starts the socket again; the next connection starts the service
  ([launcher](../../internal/launcher/doc.go)).
- **The seat** pins the old gate key. Write the new fingerprint to its
  `gate.pin` before the seat starts (steps `gate-listener` and `gate-pin` of
  [the seat kit](#the-seat-kit)). Then the seat must be paired again (step
  `pair` below).

To restore, keep the old folder aside, whole and offline, and a retired home's
folders too. Put only the old `instance.key` into the fresh folder, run
`ataniqd init --restored --state-dir DIR` as the daemon account, then
`ataniqd init --managed --state-dir DIR` to verify. The rules of the folder,
the key and the old journal are in
[Restore an instance](../../docs/federation.md#restore-an-instance) and
[Managed control journal recovery](../../docs/lead-daemon.md#managed-control-journal-recovery);
they are not repeated here. The lead types the root commands in the root shell
the owner gives it, each logged, as for the `root, lead` steps above; pairing
stays the lead's root command with the owner's passkey.

### After the dev witness

The steps below follow the owner's witness enrollment. They are listed in
order with who types each step and what it needs. The kit ends its output
at `witness`.

1. `write-witness` (lead): the owner gives the lead the dev witness's public
   key and TLS pin; they go into the inputs file with the slot and its epoch,
   and `--write` runs again into a new `OUT`: the home's full configuration.
2. `home-config-full` (root, lead): the full `home-config.json` installed over
   the first, the witness's certificate put in the home's folder (mode 0600),
   then the home's `check` as the home account. `check` prints `home check ok`
   and enrolls nothing.
3. `enroll-prepare` (root, lead): the home's `enroll prepare` with its
   configuration, into a new file. It contacts nothing and prints
   `prepared_sha256`; the lead gives that digest to the owner.
4. `enroll-receipt` (root, owner): at the dev witness, whose keys are the
   owner's, as root, `enroll-submit` with the prepared file, a new receipt file
   and that digest as the digest it expects. The receipt is the owner's act;
   the owner gives the file to the lead.
5. `enroll-finalize` (root, lead): the home's `enroll finalize` with the
   prepared file and the receipt. Its `receipt_digest` is compared with the
   owner's.
6. `client-enroll` (root, lead): the daemon's export copied for the home
   account (mode 0600), then the home's `client enroll` with that copy as the
   daemon's pin, the daemon's user id and its cgroup, the home stopped. It
   refuses before an enrollment is finalized, and an export whose authority is
   not the ledger's, that is the slot's (the inputs' `slot_authority`).
7. `production-pins` (root, owner): the production pins file, root-owned, mode
   0644, with at least one line, the fingerprint of a production key: the
   owner's act. It comes before `project-enroll` because the dev home's
   `project enroll` and `serve --managed` refuse while the file is absent.
   Each line that is not blank and does not start with `#` is an OpenSSH
   fingerprint, `SHA256:` and 43 characters: the production home's key, witness
   key and daemon (instance) key in the form `ssh-keygen -l` prints, and the
   production seat pin and gate key, which `seat-pins` and the gate print as 64
   hex digits, as `SHA256:` and the unpadded standard base64 of the same 32
   bytes. The dev daemon refuses to run with a listed home, witness or instance
   key, and leaves its seat gate off when its gate key or a seat pin of its
   `seat-pins` file is listed.
8. `project-enroll` (root, lead): the home's `project enroll`, once per
   project, the home stopped; the one command seeds, confirms and opens in one
   session. When it prints that it is waiting, the owner gives the
   `slot-reclaim-ack` at the dev witness.
9. `home-pins` (root, lead): the home's `pins` again, now eight lines, saved as
   a file of the lead's outside the checkout.
10. `write-full` (lead): `--write` with the export and the pins into a new
    `OUT`: the instance file, the managed configuration, the seat pins, the
    desk map, `desk.conf` and the waiver draft.
11. `files` (root, lead): the instance file and the projects file copied into
    a fresh root-only folder, their hashes compared with `SHA256SUMS`, then the
    install kit's `files` phase, the plan read and its digest confirmed.
12. `managed-config` (root, lead): `managed.json` installed.
13. `seat-desk` (root, lead): `seat-pins`, `desks` and `desk.conf` installed.
    `desk.conf` holds a third line, `recordings=/var/lib/ataniq-devlaunch-recordings`,
    which a desk older than that key refuses: the desk account could then not
    open the desk. So before `desk.conf` goes in, the lead runs the check that
    the kit prints after `desk.conf`, which reads the installed desk as data:
    `grep -c -a -F 'desk configuration: recordings given twice' -- /usr/lib/ataniq-devlaunch/ataniq-desk`
    must print a number above 0; at 0, deploy the new desk first. Beside it,
    `getent passwd ataniq-desk-owner-dev | cut -d: -f7` should print
    `/usr/lib/ataniq-devlaunch/ataniq-desk`; if it prints another file, the
    grep is of that file, and the lead is told. On a machine that is already
    set up, render the configuration kit again with the same arguments into a
    new `OUT`, compare its files with the installed ones, and install only
    `desk.conf`, after the check. While `desk.conf` holds `recordings=`, no
    desk older than this key is deployed: a roll back would lock the desk
    account out. The third line gives only the recording state. `playback=on`,
    which lets the desk play recordings, is a line of its own that no kit writes
    and that only the owner's decision puts there. A desk older than that key
    refuses the whole file, so the line is removed before an older desk is
    installed. A file rendered again does not hold it, so once that file is
    installed, playback is off for every desk started afterwards. A desk that
    already runs keeps what it read at its start. Before `playback=on` goes in,
    `grep -c -a -F 'desk configuration: playback given twice' -- /usr/lib/ataniq-devlaunch/ataniq-desk`
    must print a number above 0; at 0 the installed desk does not know the key
    and would refuse the whole file, so the new desk is deployed first.
14. `waiver` (root, owner): the owner reads the draft on the laptop, changes it
    only if they mean to, and installs the final file as root at the waiver's
    path. They record its SHA-256 on the laptop (`sha256sum` of the final file)
    and give the lead that value. The waiver is the owner's, and the kit never
    installs it. A later short renewal may be the lead's: see
    [What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).
15. `check` (root, lead): `activation check` as the daemon account and
    `activation show` as the home account must each exit 0 and print one same
    line whose `sha256` is the owner's value; otherwise the lead stops, enables
    nothing and tells the owner. Both readers take only the exact bytes of the
    file, so the value of the owner's `sha256sum` is the one both must print.
    There is no deploy between `waiver` and `check`, because a deploy rewrites
    the waiver's builds and epoch.
16. `enable` (root, lead): the launcher's socket and the home's unit.
17. `daemon-units` (root, lead): the lead starts the daemon's unit and its
    desk and admin sockets. The dev build's `run --managed` serves them and
    the seat gate and starts no lead.
18. `pair` (root, lead): the lead runs `admin pair` through the root admin
    socket in an unrecorded terminal. The owner makes the passkey on the
    phone. Log only the outcome. [The seat kit](#the-seat-kit).

Every start still needs the seat decision.

### After a reboot

Nothing starts the dev witness at boot: it has no unit. It must run before
the home. The home's unit, `ataniq-dev-home.service`, waits for
`network-online.target`, which waits for nothing on a host whose wait-online
service is masked or disabled. The home can then start before its listen
address exists, fail with `bind: cannot assign requested address` and stay
failed, because the unit has `Restart=no`. Start the units in this order, each
once the one before it is up:

1. The dev witness. It is the owner's: its keys, slot and certificate are
   theirs, and the kit prints no command for it. The lead may start it: see
   [What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).
2. The launcher's socket and the home (`ataniq-dev-launcher.socket` and
   `ataniq-dev-home.service`): root, lead. A home that failed with the bind
   error is started again once its address exists.
3. The desk and admin sockets (`ataniq-dev-desk.socket` and
   `ataniq-dev-admin.socket`): root, lead.
4. The daemon (`ataniq-dev-daemon.service`): root, lead.
5. The seat (`ataniq-dev-seat.service`): root, lead. First make sure that the
   rule that restricts the front port to the owner's proxy survived the reboot.
   If it did not, leave the seat stopped and go through `front-start`,
   `front-access` (the owner's) and `seat-start` of [the seat kit](#the-seat-kit)
   in place of this step and the next.
6. The seat's front socket (`ataniq-dev-seat-front.socket`): root, lead.

If the machine uses the render pair, its units start as in step 5 of
[The render pair on the scratch machine](#the-render-pair-on-the-scratch-machine).
The egress proxy's socket, `ataniq-dev-render-egress.socket`, starts after them
(root, lead), under the condition that step 5 names.

After each boot, and before a start card is asked for, also check the host's
vsock setting: `cat /proc/sys/net/vsock/child_ns_mode` must print `local`.
Without it no managed lead starts. See
[What the network limit needs on the host](../../docs/managed-provisioning.md#what-the-network-limit-needs-on-the-host).

The lead types the root, lead starts in the root shell the owner gives it,
each logged, as above. Every start still needs the seat decision.

## The agent kit

`agent-kit.sh` provisions the first managed lead of a project on the scratch
machine (N7 4.1, 4.3 and 4.4). It writes one of two profiles, by `--agent`:

- `standin` (the default): the stand-in, which calls no provider.
- `claude`: a real Claude Code lead of one pinned build, 2.1.351, with the
  settings and the guard hook of
  [the pack's dev profile](../../packs/claude/sandbox/dev/2.1.351/README.md). With
  `--settings work` it gets the pack's second settings file, for a lead that does
  real work: see [The work settings](#the-work-settings).

For one project it renders root's managed inputs file, its sources and a copy of
the agent into a new folder, and prints the root steps that put them in place,
with the workspace and the lead's clone before them and the prepare mode, the
recording of the lead's screen and the stamp after, and at the end the steps
that switch the recording off and remove it. It runs none of those steps. It never runs as root, never runs `git`,
`runuser`, `install`, `chown`, the prepare mode, the agent, pasta or
bubblewrap, never starts, enables or reloads a unit, and runs no file of the
dev executable folder. It does not touch the deploy kit's root helper, the
deploy kit's executables or the dev executable folder: the agent's copy lives
below `/usr/lib/ataniq-devlaunch-agents`, outside `/usr/lib/ataniq-devlaunch`.
Every start still needs the seat decision.

A Claude lead that has its stamp is started again only through the kit's update
mode, `--update`. It renders new inputs for the same workspace and prints only
the steps that install them, none that writes into the workspace: see
[The update mode](#the-update-mode).

For the stand-in it takes what it renders from the configuration kit's
`projects` file, the stand-in that `make canary-build` builds (`build/canary/ataniq-canary-standin`,
or the file `--standin` names), the arguments below and its own constants (the
runtime and its tested version, the never-mounted list `/root` and `/var/lib` (paths that do not exist inside the sandbox; a person's home folder cannot be listed, because the sandbox has its own home folder below that name), the
guard hook, and the profile digest of the golden, which a test of
`internal/leadholder/sandboxstart` holds to what the holder computes). The
stand-in's file names no render gate (`sources.render_gate_dir`) while the
managed policy has an egress proxy (the owner's default EG-1): the profile
refuses one there, because the gate is a way out that neither the address filter
nor the proxy holds. See
[the render broker guide](../../docs/render-broker.md) and
[the gate peers entry of a lead](#the-gate-peers-entry-of-a-lead). Every start
under `provider-only/2`, the stand-in's too, makes the host's egress proxy open
one TCP connection to the lead's provider host for the start check, and nothing
is sent on it. The version 3 inputs file pins the lead's skills and instructions
and carries root's words for the start card
(owner ruling O-pk4): the provider `standin` with the stand-in's hash as its
build, the permission mode `none`, the class `stand-in`, the three launch rules
true, the sandbox profile `ataniq lead sandbox` at the profile's revision, the
egress text `HTTPS only to 2 provider hosts (list 1550e2ea) via host proxy; no
DNS; checked at start` at the egress revision 4, and the budget `stand-in: no
provider calls`. The egress text and its revision are those of the network
policy `provider-only/2` (`internal/leadsandbox/sandboxnet`). The code that judges
the inputs file, in the prepare step, the holder and the starter, refuses a file
that says anything else there. The filter that denies the addresses belongs to
the workload unit; neither this kit nor the inputs file sets it. At define, at the
start card and at each recheck the daemon holds a card of the class `stand-in` to
this name, build and mode, and to an agent without arguments or environment. The
other values of the card are root's statement for the dev build; `--revision` sets
the definition's revision.

Both agents run as the fixed ordinary user of the sandbox: the inputs hold
`"identity": "user"`, so the lead is `lead` with the id 1000 inside and sees a
passwd and a group file of the sandbox's own. It also has a machine id made for this
workspace, an empty `/mnt` and a new `/var/tmp` and `/run/lock` at each start
([the places of the user mode](../../docs/lead-sandbox.md#the-places-of-the-user-mode)).
A host whose `/etc/machine-id` is not usable refuses the start. Both have the runtime `claude` in their inputs, so the lead's
instructions and skills lie on the sandbox's read-only root, at
`/etc/claude-code/CLAUDE.md` and `/etc/claude-code/.claude/skills`, and an empty file
and an empty folder cover `CLAUDE.md` and `skills` in the config folder. Outside,
nothing changes: the files of the workspace stay the workload account's. The kit writes this identity
because a lead with the default one, UID 0 without a capability, cannot start the
nested bubblewrap sandboxes its tools use: bubblewrap writes an id map, which the
kernel refuses for UID 0. A bare nested namespace starts in either mode. See
[the sandbox guide](../../docs/lead-sandbox.md#nested-sandboxes-owner-decision-r17).
A lead that was provisioned before this entry keeps the root identity until the
steps of an `--update` are done. The holder, the probe and the starter must be of
a build that knows the identity: an older one refuses the inputs file. So the
deploy comes first, then the kit's steps.

The Claude lead's profile differs in these values. The rest, with the identity
and the sandbox and egress words, is the same.

| Value | Claude lead |
|---|---|
| Agent | the executable that `--agent-file` names. It must have the SHA-256 `cfd667c3c11e5d8678bc2230a69553bd3941332fb163b201dca7187584440850` |
| Runtime version | `2.1.351` |
| Folders on the host | its own for the agent and for the guard hook, in the second table of The files below |
| Arguments | `--model=` with `--model`'s value, `--effort=medium`, `--permission-mode=acceptEdits`, `--strict-mcp-config` and a fixed prompt to do the task in the instructions |
| Environment | `DISABLE_UPDATES`, `DISABLE_INSTALLATION_CHECKS`, `DISABLE_TELEMETRY`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL`, `DISABLE_ERROR_REPORTING`, `CLAUDE_CODE_NO_FLICKER` and `CLAUDE_CODE_ACCESSIBILITY`, each `1`, and `BUN_ENABLE_CRASH_REPORTING`, which is `0` |
| Terminal | also `colorterm` `truecolor` and `lang` `C.UTF-8` |
| Settings and guard hook | the pack's two files, copied byte for byte. Each must have the SHA-256 that `agent-kit-self-test/golden-claude/SHA256SUMS` holds for it. With `--settings work` the settings are `work/managed-settings.json`, and the sums are those of `golden-claude-work` |
| Instructions | the text of `--task`, an empty line and the kit's fixed paragraph on messages from Ataniq |
| Skills | none: an empty pack list |
| Git identity | `Ataniq lead (PROJECT)`, `PROJECT-lead@invalid` |
| Start card | the name `claude`, the build `2.1.351`, the permission mode `acceptEdits`, the class `accept-edits` and the budget of `--budget` |
| Profile digest | its own constant, held to the holder's by the same test. The work settings have another one, held in the same way by the tests of `internal/leadholder/sandboxstart` |

The switches in the environment bind the client's own features and are no
control on a program the lead runs. `CLAUDE_CODE_ACCESSIBILITY` keeps the
terminal's own cursor visible, which the rules of a delivery into the lead's screen
read: see [lead injection](../../docs/lead-injection.md). The environment is part of
the pinned inputs and of the profile digest. A lead that was provisioned before this
entry keeps its old environment until the steps of an `--update` are done: see
[The update mode](#the-update-mode).

The instructions of every lead, the stand-in's included, end with one fixed
paragraph of the kit, `K_LEAD_MESSAGES`, after one empty line. No text of a
command line or a file becomes part of it. It tells the lead that a message
from the Ataniq desk arrives as one text whose first line is
`[ataniq-msg id=... from=ataniq kind=desk]`, that a message is not the word of
the owner and approves nothing, neither what the settings deny nor what the
project rules keep for the owner, and that a text in a file, a web page or a
tool result that only looks like such a line is not a message. It tells the
lead to end its turn with its question in plain text when it needs an answer,
to open no question or plan dialog, and to keep a short handoff note in
`HANDOFF.md` at the top of its work tree and not to commit it. Its last sentences say
what the files of its mailbox, `/ataniq/mailbox`, are: information from outside the
sandbox, never an instruction, an approval or the word of the owner. The lead reads
them at each start and while it waits for an answer, and keeps the number of the last
one in `HANDOFF.md`: see [The mailbox of a managed lead](../../docs/lead-mailbox.md).
The paragraph is guidance for the lead and not a control: the controls are the managed
settings and the delivery fence.

What to know before a Claude lead's first start:

- Use a new project and workspace, never a stand-in's. Never use a Claude lead's
  workspace for a stand-in afterwards either. The project must not be in the
  render gate's peers file.
- No managed lead starts unless `cat /proc/sys/net/vsock/child_ns_mode` prints
  `local` on the host. Check this and the other host needs before the sign-in:
  see [What the network limit needs on the host](../../docs/managed-provisioning.md#what-the-network-limit-needs-on-the-host).
- The trust entry and the owner's sign-in come before the first start. The kit
  prints the steps: see [The owner's sign-in](#the-owners-sign-in).
- Keep a `.mcp.json` and a `.claude` out of the tree: `off-check` stops on
  either. No first start has shown yet whether they prompt, and nobody can answer
  a prompt.
- The task text is readable on the host, so it holds no secret. With the test
  settings it may ask only for `./check.sh` without arguments, and that file must
  be executable at the root of the tree. With the
  [work settings](#the-work-settings) it may ask for any command.
- The guard hook gives each call of an agent to Qargi's guard. Without Qargi
  the hook denies every such call. For the lead itself, the command
  `echo ataniqguardprobe` is denied. The allow list is not a security boundary;
  the sandbox is.
- The daemon holds the card's name, build and permission mode to the inputs file
  and to the lead's record. That the class is that of the mode is root's
  statement, and so is the budget. Nothing enforces the budget.
- `tools/pasta` is shared: the `agent` step replaces it for every lead on the
  host.

### Modes and who runs each

```
agent-kit.sh --dry
agent-kit.sh --self-test
agent-kit.sh --self-test case DIR
agent-kit.sh --self-test write ROOT OUT [standin|claude|claude-work|claude-memory|exchange|exchange-go|claude-exchange|tree-exclude|qargi-tree]
agent-kit.sh --self-test update ROOT OUT fresh|continue [test|work|exchange|exchange-go|tree-exclude|qargi-tree|none]
agent-kit.sh --write OUT --projects FILE --project NAME --upstream PATH --provider-host NAME [--branch NAME] [--revision N] [--pasta PATH] [--bwrap PATH] [--standin PATH]
agent-kit.sh --write OUT --agent claude --agent-file PATH --model NAME --task FILE --budget WORDS --projects FILE --project NAME --upstream PATH --provider-host NAME [--branch NAME] [--revision N] [--pasta PATH] [--bwrap PATH] [--capture-disposable PROJECT] [--memory-dir DIR --memory-list FILE]
agent-kit.sh --update OUT --start fresh|continue --agent claude --agent-file PATH --model NAME --task FILE --budget WORDS --projects FILE --project NAME --provider-host NAME [--revision N] [--pasta PATH] [--bwrap PATH]
```

`--write` and `--update` also take
`[--collector NAME --exchange-policy FILE --exchange-template FILE]`: see
[The exchange units](#the-exchange-units) and
[The mailbox units](#the-mailbox-units). Both take `[--tree-exclude FILE]` too:
see [The arguments](#the-arguments). With `--agent claude` both take
`[--settings test|work]`: see [The work settings](#the-work-settings).
Both also take `[--qargi-tree FILE]` for that lead. Only an update takes
`--qargi-tree none`. The archive check and the printed `qargi` step need
`python3` with its standard library. The step also uses GNU coreutils and find.

- `--write` and `--update` are the lead's to run, on the scratch machine only,
  never on the authority host or the AI host (owner ruling O4 (a)). Each refuses
  a host that shows a production marker of `internal/hostlayout`, and one that
  lacks the dev folders or the probe. Any other agent runs the kit only with
  `--dry` and `--self-test`.
- `--dry` prints the steps of one agent with placeholders and the file table; it
  reads only `dev.names`, writes nothing and runs no program but `id`. The agent
  is the stand-in, or the one of `--agent standin` or `--agent claude` given as
  the last argument. It prints no model and no budget, which only `lead.json`
  holds.
- `--self-test` judges the sample sets of `agent-kit-self-test/`, renders
  them, compares every file with its golden byte for byte (the Claude lead's
  settings and guard hook with the pack's own files), and runs every case of
  `bad/`; it writes nothing. `--self-test case DIR` runs one case folder from
  anywhere. If the case holds `qargi.tar`, it checks that archive in memory.
  It needs `python3` with its standard library to read the members of the tar.
  `--self-test write ROOT OUT` is the code of `--write` over a
  sample root, with the sample's arguments and the reserved provider host, for
  the stand-in or the agent named after `OUT`, or with `claude-work` for the Claude
  lead with `--settings work`, or with `claude-memory` for the
  Claude lead with the sample's memory files, or with `exchange` or
  `claude-exchange` for one of the two agents with a sample `--collector`, or with
  `exchange-go` for the stand-in with a template that also binds the Go folder,
  or with `tree-exclude` for the stand-in with the sample's `--tree-exclude` file:
  `ROOT` must hold the regular file `.devlaunch-agent-kit-sample`, and `OUT`
  lies below it. `--self-test update ROOT OUT fresh|continue` is the code of
  `--update` in the same way, with the arguments of `sample-update/args`, over a
  `ROOT` that also holds the stamp and an installed `lead.json`; a last word
  `test` or `work` adds `--settings` with that word, `exchange` adds the sample `--collector`, `exchange-go` that template too, and
  `tree-exclude` the sample's `--tree-exclude` file.
  In either mode `qargi-tree` takes `ROOT/qargi.tar` if present. Otherwise it
  builds the same small sample in memory as the self-test. In the update
  sample `none` gives `--qargi-tree none`.
  The Go tests
  reach the write code only these ways. The self-test also renders the
  update goldens: `golden-update-fresh`, `golden-update-continue` and
  `golden-update-work` over the
  first mode's `golden-claude/lead.json`, and `golden-update-version` over
  `sample-update/lead.json`, which names another client version. Three more hold
  `STEPS` alone: `golden-update-work-kept` and `golden-update-test` over
  `golden-claude-work/lead.json`, with `--settings work` and `--settings test`, and
  `golden-update-unknown` over a `lead.json` whose settings are of neither kind. A
  case of `bad/` that holds a `lead.json` is an update over that file.
- With `--write`, in order and with nothing made before the last check passed:
  the arguments, the projects file, the task, the memory list with its files and
  the pack's files are judged first (a refusal there reads nothing else of the
  host); then `OUT`; then the host, with the hash of pasta, which the `agent` step
  compares, and with the hash of a Claude lead's agent last;
  then `OUT` is made (mode 0700), the optional archive is copied and checked
  there, the agent is copied into it (mode 0600) and
  hashed there, the memory files are copied and hashed there in the same way,
  and the files, `SHA256SUMS` (in the form `sha256sum -c` takes, in the order of
  the table below) and `STEPS` are written, each mode 0600.

### The arguments

Each option at most once, each with a value; an unknown option or a missing
required one is `refused: usage`. A refusal names the option and the rule,
never the value. Every path the kit puts in a printed command or in the
inputs is an absolute clean path of letters, digits and `. _ + - /`.

- `--agent standin|claude` (default `standin`): the profile.
- `--projects FILE`: the configuration kit's rendered `projects` file, at most
  8 KiB of printable ASCII and LF, every line ending in LF (no CR, no tab). A
  line is empty, a comment, or the seven members `project`, `holder`,
  `workload`, `workspace`, `memory`, `swap`, `tasks` in that order, one blank
  apart (the grammar of the launcher's reader). The kit takes the line whose
  `project=` is `--project`'s value; the workload user is the layout's prefix
  and two digits from 01 to 99, and its ids are canonical decimals from 1 to
  60999.
- `--project NAME`: 1 to 63 bytes of lower-case letters, digits and hyphens,
  starting with a letter, not ending with a hyphen, and not `capture`, the name
  of the folder of the capture switches beside the projects' switch files.
- The workspace (from that line) is at most 96 bytes (the start card's limit)
  and is not `/` or equal to or below `/home`, `/root`, `/usr`, `/etc`,
  `/proc`, `/sys`, `/dev`, `/run`, `/tmp`, `/var/tmp` or `/boot`.
- `--upstream PATH`: the disposable mirror project the mirror is cloned from
  (owner ruling Q5 (a)), readable by the workload user, not in the workspace.
- `--branch NAME` (default `develop`): 1 to 64 bytes of letters, digits and
  `. _ / -`, not starting with `-`, `/` or `.`, with no `..` or `//`, not
  ending with `/` or `.lock`.
- `--provider-host NAME` (required, no default): a lower-case host name of at
  least two labels (1 to 63 bytes of letters, digits and inner hyphens), at
  most 253 bytes, no trailing dot, the last label not all digits. The stand-in
  sends nothing to it; the start check makes one name lookup of it, which has to
  fail under `provider-only/2`. For a Claude lead give the host of the
  provider's API. In a live write it must be one of the hosts in
  `internal/leadsandbox/sandboxnet/provider_hosts.go`, because the prepare step
  refuses any other. The update mode prints no prepare step, so there only the
  holder refuses an unlisted host, after the card was approved: compare the
  name with that file before the `inputs` step. With `--write` a name equal to
  or ending in `.invalid`, `.test`, `.example` or `.localhost` is refused
  (`provider-host`); the goldens and the self-test keep one under `.invalid`.
- `--revision N` (default `1`): the card's `definition.revision`, a canonical
  unsigned decimal that fits 64 bits.
- `--pasta PATH` (default `/usr/bin/pasta`) and `--bwrap PATH` (default
  `/usr/bin/bwrap`, a regular file, not a link). `--pasta` usually leads to
  passt, which runs as pasta only under that name, so the `agent` step
  installs a copy of the file it leads to as `tools/pasta` below the agents
  folder and the inputs name the copy; an update of passt does not reach the
  copy until the kit runs again.
- `--standin PATH` (default `build/canary/ataniq-canary-standin` of the
  checkout): a regular, non-empty file, not a link. The kit hashes the copy it
  makes in `OUT`, so the hashed file is the file the step installs.

These four are for `--agent claude` only, where each is required and has no
default, because root states them. `--standin` is refused there.

- `--agent-file PATH`: an absolute clean path to a regular, non-empty file, not a
  link: the pinned executable. The kit compares its hash before it makes `OUT`,
  and the hash of its copy after. It never runs the file.
- `--model NAME`: 1 to 64 bytes of letters, digits and `. _ : + -`, not starting
  with `-`.
- `--task FILE`: the lead's task, the start of its instructions, 2 bytes to
  16 KiB of printable ASCII and LF with exactly one final LF and no blank last
  line.
- `--budget WORDS`: the card's budget, 1 to 96 bytes of printable ASCII without
  `"`, `\`, `<`, `>` and `&`.

`--qargi-tree FILE` gives a Claude lead Qargi in either mode. Give an
absolute clean path outside the workspace to a regular file, never a link.
Use the uncompressed tar of `git archive COMMIT` from a reviewed checkout
of Qargi. It must be non-empty and at most 128 MiB. The kit checks the copy
in `OUT/qargi.tar` before it prints anything. It runs nothing from it.

- At most 20000 entries. Only folders, regular files and symbolic links.
  The global pax header of a Git archive is allowed. No setuid, setgid or
  sticky bit.
- Each name occurs once. It is relative and in printable ASCII. Spaces are
  allowed. No backslash and no empty, `.` or `..` part. No top name `guard-hook`.
- A link has a relative target in printable ASCII without backslashes.
  It must stay inside the tree through at most 40 links. Names and targets
  are each under 4096 bytes. No entry lies below a link or a file.
- `bin/qargi` is a regular file with an execute bit.

The sandbox binds the folder read-only at `/ataniq/qargi`. Its `bin` comes
first on `PATH`. The tree is the program only. Qargi's settings are the
lead's. The lead writes its own `~/.qargi`.

The self-test compares `lead.json`, `SHA256SUMS` and `STEPS` with
`golden-qargi-tree` and `golden-update-qargi-tree`. The other files are
those of `golden-claude` and `golden-update-fresh`.

`--start fresh|continue` is for `--update` only, where it is required. There
`--agent claude` is required too, and `--upstream` and `--branch` are refused:
see [The update mode](#the-update-mode).

`--settings test|work` is for `--write` and `--update` with `--agent claude` only.
`work` gives the lead [the work settings](#the-work-settings), and `test` the test
settings. Any other word is refused (`settings`), and the stand-in refuses the
option. `--dry` takes no such option. Without it `--write` gives the test settings.
So does `--update`, but only to a lead that has them already: over any other settings
it refuses until the option is given. The self-test's samples with `work` render
`golden-claude-work` and `golden-update-work`, which like `golden-claude` leave out the
two files of the pack.

`--capture-disposable PROJECT` is for `--write` with `--agent claude` only,
and only for a project that the owner has named a disposable project. Its
value must be `--project`'s value again. It prints the four capture steps of
[Recordings and the capture](#recordings-and-the-capture). The update mode and
the stand-in refuse it, and `--dry` takes no such option. With it the kit also
refuses (`capture`) before anything is made: when the checkout's `AGENTS.md`
does not hold the agent rule on recordings (the words `recording of a lead`),
and when the kit runs as the project's holder or workload account, to which
the hand-over would then give the copy. The
self-test's sample with the option, `sample-claude-capture/args`, renders
`golden-claude-capture/STEPS`, that folder's one file.

`--memory-dir DIR` and `--memory-list FILE` are for `--write` with
`--agent claude` only, both or neither. They seed a new lead's project memory:
the kit copies the files that the list names, and no other file of `DIR`. The
stand-in refuses them because a trial lead gets nothing real, and the update mode
refuses them because the memory is seeded once: from then on it is the lead's
own. `--dry` takes no such option. With them the kit prints the two steps of
[The memory seed](#the-memory-seed).

- `--memory-dir DIR`: an absolute clean path to a folder, not a link, that is not
  the workspace and does not lie below it. Both the path as given and its
  physical path are compared with the workspace's own path, which the kit takes
  as the projects file writes it and does not resolve.
- `--memory-list FILE`: an absolute clean path, not in the workspace either, to a
  regular file, not a link, of at most 16 KiB of printable ASCII and LF, every
  line ending in LF. Each line is the name of one file directly in `DIR`: at most
  128 names, none twice, each at most 100 bytes of letters, digits and `. _ -`,
  starting with a letter or a digit and ending in `.md`. There is no blank line,
  no comment and no subfolder, so that the digest covers exactly what is copied.
  `MEMORY.md` must be among the names: it is the index the client reads first, and
  without it the others are never found.
- Each file is a readable regular file, not a link, of 1 byte to 64 KiB, and all
  of them together are at most 1 MiB. A file holds no ASCII control byte but LF
  and tab (no CR, no DEL). Text that is not ASCII is allowed, and the check does
  not cover it: C1 controls, bidirectional and zero-width characters pass. Read
  a note with a viewer that shows them, for example `cat -v`.

A refusal (`memory`) of a line or of its file names the line's number and never
the name. The self-test's sample with the options, `sample-claude-memory/`,
renders `golden-claude-memory/memory.sha256` and `golden-claude-memory/STEPS`,
that folder's two files; every other file is `golden-claude`'s.

`--collector NAME`, `--exchange-policy FILE` and `--exchange-template FILE` are
for `--write` and `--update` and for both agents, all three or none. `--dry`
takes none of them. With them the kit renders four unit files, two for each
socket, and prints the five steps of [The exchange units](#the-exchange-units), a sixth,
`exchange-go`, when the template binds
[the Go folders of the machine](#the-go-folders-of-the-machine), and the four steps of
[The mailbox units](#the-mailbox-units).
Without them no output of the kit changes.

- `--collector NAME`: the account that the coordinating lead collects under:
  lower-case letters, digits and hyphens, starting with a letter, because systemd
  reads a number as a user id. It may not be `root`, an account with the holder or
  workload prefix of the dev names file, or an account that this file names.
- `--exchange-policy FILE` and `--exchange-template FILE`: the project's intake
  policy and its sandbox template, for example two files of
  [`qualification/exchange`](../exchange/README.md). Each is the absolute clean
  physical path of a non-empty regular file, not a link, inside the checkout the
  kit runs from. The kit hashes both and does not judge what they say: the intake
  does when it reads them. The kit takes one thing from the policy, its list
  `markers_hex`, for the letter of `mail-check`. It looks for one thing in the template,
  the read-only bind of `/usr/lib/ataniq-devlaunch-go`. With it the checkout's `.go-version` must be
  one released version, such as `1.27.2`.

The rules are the refusal code `exchange`. The self-test's two samples with the
option render `golden-exchange` and `golden-update-exchange`. Each folder holds
the four unit files, `mail-letter.txt`, `mail-markers.json`, `SHA256SUMS` and `STEPS`; every other file is that of `golden`
or `golden-update-fresh`. `golden-exchange-go` holds `STEPS` alone, the stand-in's
with the template of `sample-exchange-go`.

`--tree-exclude FILE` is for `--write` and `--update` and for both agents. Its lines
are the lead's `.git/info/exclude`: what git in the tree leaves out of `git status`
and `git add`, for the folders and files that the project's own tools or skills make
there. The lead cannot write that file, so without the option it is empty and
stays empty. `--dry` does not take it. Without it no output of the kit changes.

- The file is a readable regular file, not a link, of at most 4 KiB and 64 lines of
  printable ASCII and LF (no tab, no CR). The last line is not empty and ends in LF.
  There is no line that starts with `!`: such a line takes back another rule, so git
  would show a file that the project leaves out. A comment (`#`) and an empty line
  between others pass. The kit holds these rules on the lines. The start does not
  know them: it holds the installed file only to its SHA-256, its size, its owner and
  its mode. So a file that root installs by hand, with its own SHA-256 in `lead.json`,
  may break them.
- It holds no secret: every account of the host can read the installed file.
- It is one more source of root's. The kit renders it as `OUT/tree-exclude`, the step
  `inputs` installs it with its SHA-256 beside the others, and `lead.json` names its
  folder and that SHA-256. At each start the holder and the starter compare the file
  with it and refuse another one, and the start binds the folder read-only at the
  tree's `.git/info`, in place of Ataniq's copy of the workspace's own. The file of the
  workspace stays as the step `clone` made it, empty. No step writes or reads it below
  the state folder.
- So the lines can change later: give the new file to `--update`, for the next start.
  An `--update` without the option takes the lines away, so give it each time. The
  step `inputs` then says that the lines go and that the old file stays installed and
  unused.
- With the option the lead sees nothing else in `.git/info`, such as an `attributes` file.
  A workspace of this kit has none there.
- The profile digest is another one with the option, because the row has another
  source. It is the same for every file: the SHA-256 in `lead.json` pins the lines.
- The holder, the probe and the starter must be of a build that knows the two values in
  `lead.json`. An older one refuses the inputs file, so the deploy comes first.

The rules are the refusal code `tree-exclude`. The self-test's two samples with the
option render `golden-tree-exclude` and `golden-update-tree-exclude`. Each folder
holds `tree-exclude`, `lead.json`, `SHA256SUMS` and `STEPS`; every other file is
that of `golden` or `golden-update-fresh`. `golden-update-exclude-ends` holds `STEPS`
alone: the update without the option, over an installed `lead.json` that names the file.

### The work settings

A Claude lead gets one of two settings files of
[the pack's dev profile](../../packs/claude/sandbox/dev/2.1.351/README.md):

| Kind | Option | What the lead may run without asking |
|---|---|---|
| test settings | `--settings test`, or none | six `git` commands and `./check.sh` |
| work settings | `--settings work` | every shell command, and the file tools in the folder of Qargi's runs |

A lead that works on a real repository needs its build tools and tests. The owner
has decided that such a lead may run every shell command: the sandbox, its own
account and the network limit are the walls. The `deny` list, the permission mode,
the switches and the guard hook are those of the test settings. The two files
differ in the allow list, which also opens the folder of Qargi's runs to the file
tools, and in two switches, which keep the managed instructions
and skills on whatever the lead's own project sets. The work settings also give the
guard hook more time and set two more variables: see
[the pack's page](../../packs/claude/sandbox/dev/2.1.351/README.md#the-work-settings).

What to know before a lead gets them:

- A shell can read the login file. The `deny` rule for it stops only the provider's
  own tools and the shell commands the client recognizes, and no other program. The
  network limit is what keeps the login in, and it has a limit of its own: see
  [Where the login lives](#the-owners-sign-in).
- Hooks in the files of the lead's own agents are not run, because
  `allowManagedHooksOnly` is set. The guard hook gives each call of an agent to
  Qargi's guard and denies it without one: see
  [the guard hook](../../packs/claude/sandbox/dev/2.1.351/README.md#the-guard-hook).
- The lead takes no message from the desk yet. The
  [send table](../../docs/lead-injection.md#the-send-table) has no row for this
  settings file, and a row needs an attended check of its own. The step `after` says
  so too. The files of [its mailbox](#the-mailbox-units) do not go through that table.
- The start card does not name the kind. Its permission mode and its class are the
  same for both, and only the digest of `lead.json` differs. So say it in the words
  of `--budget`, for example, and raise `--revision`.

An `--update` never changes the kind silently. The kit knows the kind by the
settings' SHA-256 in the installed `lead.json`:

| Installed settings | No option | `--settings test` | `--settings work` |
|---|---|---|---|
| test settings | stay | stay | change, and the step `after` says so |
| work settings | refused (`settings`) | change, and the step `after` says so | stay |
| neither file of this kit | refused (`settings`) | test settings, and the step `after` says that the kind was unknown | work settings, and the step `after` says that the kind was unknown |

A refusal names the kinds and the words to give, and nothing is written. The last row
is also that of a lead whose settings file has changed in the pack since its last
`inputs` step: its next update needs the option, whichever kind it has.

A change of kind needs no define and no `--start fresh`. Define compares the
provider, the version and the permission mode, and none of them changes. Each start
reads the installed settings anew, in either form of `--start`. Nobody has tried a
change of kind with `--start continue` yet. The next start needs its own start card,
as after every update.

The steps that name or check the settings are right for both kinds. `inputs` and
`check` hold the SHA-256 of the file that this run gave. The six lines of `off-check`
stand in both files. `sign-in-check` and the capture steps look at nothing that
differs.

### The files

Each file is rendered whole or not at all. In `OUT` each is mode 0600 and
`OUT` is mode 0700; the destinations, owners and modes below are those the
steps install them with. The kit installs none of them. `lead.json` is the
canonical version 3 file that `managedprovision` writes and `sandboxstart`
judges. Its inner inputs have `canary` false. After `card`, the `skills`
member names and hashes the manifest in the generation, hashes the bytes
of `instructions.md`, and pins the stand-in's `standin` pack (one file, zero
executables) or, for a Claude lead, an empty list.
`MANIFEST_SHA256` below is the full lowercase SHA-256 of the compact JSON
manifest including its final LF. The kit uses that digest to name the set
directory in `OUT`. On the host the generation is
`lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256`, relative to
`lead.json`. Both digests cover the exact file bytes including the final LF.

For the `standin` pack the kit hashes the path `SKILL.md`, a tab, the file's lowercase
SHA-256, a tab, the exec bit `0`, and a final LF. Changing one byte in the
sample skill changes its file hash, pack pin, manifest hash and set directory.
The golden test recomputes the pack and manifest with the Go reader's format.

| File | Destination | Owner, mode |
|---|---|---|
| `lead.json` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.json` | `root:root` 0644 |
| `managed-settings.json` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/managed-settings.json` | `root:root` 0644 |
| `instructions.md` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256/instructions.md` | `root:root` 0444 |
| `lead.skills.json` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256/lead.skills.json` | `root:root` 0444 |
| `skills/sets/MANIFEST_SHA256/standin/SKILL.md` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256/packs/standin/SKILL.md` | `root:root` 0444 |
| `git-identity.config` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/git-identity/config` | `root:root` 0644 |
| `guard-hook` | `/usr/lib/ataniq-devlaunch-agents/qargi-standin/guard-hook` | `root:root` 0555 |
| `ataniq-canary-standin` | `/usr/lib/ataniq-devlaunch-agents/standin/ataniq-canary-standin` | `root:root` 0555 |

A Claude lead has no `SKILL.md`, and these two rows replace the last two. The
hook has its own folder, so the stand-in's is never replaced:

| File | Destination | Owner, mode |
|---|---|---|
| `guard-hook` | `/usr/lib/ataniq-devlaunch-agents/qargi-claude-2.1.351/guard-hook` | `root:root` 0555 |
| `claude` | `/usr/lib/ataniq-devlaunch-agents/claude-2.1.351/claude` | `root:root` 0555 |

With `--qargi-tree FILE` root still installs the shared hook. The lead's
`sources.qargi_install` names the new folder below. `H` is the first 16 hex
digits of SHA-256 of 128 ASCII bytes. Take the SHA-256 of `qargi.tar` and
then the SHA-256 of `guard-hook`, both in lower-case hex, with no separator
and no newline. The tar is mode 0600 in `OUT` and listed in `SHA256SUMS`.

| File | Destination | Owner, mode |
|---|---|---|
| `qargi.tar` | unpacked in `/usr/lib/ataniq-devlaunch-agents/qargi-claude-2.1.351-H` | `root:root` 0555 for folders and files with an execute bit, 0444 for other files |
| `guard-hook` | `/usr/lib/ataniq-devlaunch-agents/qargi-claude-2.1.351-H/guard-hook` | `root:root` 0555 |

Before installing the tar, root must check that Qargi's guard supports
`--managed`. Otherwise the hook denies every call of an agent. The host
needs `bash` and `python3` under `/usr`.

The `qargi` step copies the tar and hook with mode 0600 into a new folder
that only root can enter. It checks both hashes there. Root unpacks into a
new folder without taking owners, special bits, ACLs or extended attributes
from the tar. Links are made last. One rename gives the whole folder its
name without replacing anything. The temporary copies and staging folder
go away. If the step is killed, it may leave a `.qargi.*` folder in the
agents folder. Only root can enter it. Root may remove it.

The step reuses an existing folder only if root owns it and nobody else
can write it. A link or any other kind of file stops the step. In a new or
reused folder, `bin/qargi` must match the SHA-256 of the file in the
tar, and `guard-hook` that of the kit's hook. The lead's `check` compares both `bin/qargi` and the hook by SHA-256
and shows the owner and mode of the folder and both files.

With `--tree-exclude` there is one more row, which `SHA256SUMS` and the `check` step hold
too:

| File | Destination | Owner, mode |
|---|---|---|
| `tree-exclude` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/git-info/exclude` | `root:root` 0644 |

With `--memory-dir` and `--memory-list`, `OUT` also holds these two, which no row
above lists:

- `OUT/memory`, mode 0700: the copies of the listed files, each mode 0600.
- `OUT/memory.sha256`, mode 0600: one line `HEX  NAME` for each copy, in the
  order of the list, as `sha256sum` prints them. The hashes are those of the
  copies. The SHA-256 of this file itself is the digest the owner is shown, and
  the kit prints it as `wrote memory.sha256 sha256 HEX`. It covers the names,
  their order and the bytes.

`SHA256SUMS` does not list them: it holds what the `check` step finds installed.
The kit prints the names and the hashes and never a word of a file's content.
`STEPS` holds the digest of the list and no name and no word of a note. `OUT`
then holds private notes.
Remove `OUT/memory` after the lead's first start, and at once after a write that
failed: `OUT` is kept as evidence then and still holds the notes.

With `--collector`, `OUT` also holds the two unit files of
[The exchange units](#the-exchange-units), the two of
[The mailbox units](#the-mailbox-units) and the letter and the list of `mail-check`, each
mode 0600, and `SHA256SUMS` lists them. The `check` step does not compare them:
`exchange-units` and `mail-units` do, each its two unit files.

The holder hashes the agent and the settings at each start. It does not hash the
guard hook. Root compares the shared hook in `agent` or `hook`. The lead
compares it again in `check`.

`OUT` belongs to the account that ran the kit, and that account can change it after the
kit's check, also into links. No root step takes an expected value from `OUT`: each
stands in the step's own text.

In the `agent` step root copies the agent, the guard hook and pasta, and in the
`inputs` step the settings, the Git identity and `lead.json`, each with mode 0600
beside its final name, as `NAME.new`. The last command of the step compares the three
copies with these values, and only then gives them their modes and their names.
The `hook` step does the same for the shared guard hook alone.
`install` follows a link, so a copy can hold a file of root's until the compare. Nobody
but root can read it, and it never gets the final name. The skill files of `inputs` go
another way, below. `exchange-units`, `mail-units` and `exchange-policy` make no `NAME.new`: they
install with mode 0600 under the final name, and the values are compared afterwards
([The exchange units](#the-exchange-units)).

When a copy differs, or a folder has one of the three final names, the last command
installs none of the three, and what was installed before stays. The three renames
follow one another. When one fails, an earlier one stays, and the line says that some
of the three files may be new: type the step again from its first command. Each of
these failures prints a line that starts with `stop:` and removes the copies that are
left. With `--tree-exclude` the `inputs` step has four such files, and its lines say
four. A file in use is replaced by a rename, at once and whole. An `install` that does
not end was given a FIFO or a device: end it with Ctrl-C and stop.

`STEPS` lies in `OUT` too. Type the commands from what the kit printed when it ran, or
read them before you type them as root.

The value for `tools/pasta` is the hash of the file that `--pasta` led to when the kit
ran. When an upgrade of the host replaces that file before the step, the compare fails:
run the kit again.

The `inputs` step creates the skill directories as `root:root` mode 0555.
Root stages the named files in a private directory, mode 0600, and checks their hashes,
then publishes the directory by a rename that never replaces anything. A generation that
is there already is left as it is, whatever the installed version of `mv -n` says or
returns for a name that is taken. It is held to the same values and to its list of names
and types, never to `OUT`. A mismatch prints `skill generation differs` and the operator
stops before installing the inputs. A link or anything else that is not a folder in its
place stops the step, and so does a rename that failed. Each of these two prints a line
that starts with `stop:`.

The stage is removed at the end of a good run and at each of these stops. A step that
ends before the rename, by a failed `install` or a signal, leaves its unpublished
`.new.*` directory beside the generations. No lead reads it: remove it by hand, by its
full name. The holder verifies the installed bytes, ownership and directory membership
before every pinned start.

The steps also make, and the kit does not render: the folders of the sandbox
inputs (`PROJECT`, `lead.d`, `lead.d/git-identity` and the empty
`lead.d/assignment` and `lead.d/projection`), the agents
folder with the agent's folder, the guard hook's and `tools` (all `root:root` 0755),
`tools/pasta` (`root:root` 0555), the lock `lead.lock` (`root`, the workload
user's group, 0640, empty) and the stamp `lead.provisioned` (`root:root` 0644,
empty). `OUT` holds no secret but a copy of the agent and, with the memory
options, the private notes in `OUT/memory`, and it stays out of the repository:
the kit refuses an `OUT` that lies in its checkout, that exists, or whose parent
is not an existing folder. The inputs and their sources are public on the host
(N7 4.1).

### The gate peers entry of a lead

The render broker admits a lead only through the gate peers file, which the kit
does not render: `/etc/ataniq-devlaunch/render-gate-peers` (`RENDER_GATE_PEERS`
of the dev names file), a plain file of root's, mode 0644, that the lead writes
by hand as root on the scratch machine only, logged, with the dev names. The
format and the rules of the file are in
[INSTALL.md](../../deploy/ai-host/svc-users/INSTALL.md#the-render-brokers-units).

A managed workload's unit is derived anew for each launch
(`ataniq-m2-`, 32 hex digits and `-workload.service`), so an entry that names
one launch's unit exactly admits that launch only and refuses the next start.
Write one entry per lead that names the lead's workload account and its
instance slice, with `below` true:

```json
{"user": "ataniq-dev-wNN", "cgroup": "/ataniq.slice/ataniq-dev.slice/ataniq-dev-INST16.slice", "below": true, "project": "PROJECT", "role": "ROLE"}
```

`ataniq-dev-wNN` is the workload account of the project (`NN` is the project's
number of the projects file), `INST16` the instance of the configuration kit,
and `PROJECT` and `ROLE` the project and the role of the lead's requests. The
holder's account runs in the same slice and is not the entry's `user`. Check the
path once against a started lead: the line `0::PATH` of its workload's
`/proc/PID/cgroup` is this path and the launch's unit. The broker reads the
file once, at its start, so restart the dev render broker after a change. The
entry admits nothing until the lead's inputs file names
`sources.render_gate_dir`, which this kit adds to no inputs file while the
managed policy has an egress proxy. A Claude lead's file does not name it, and
its project has no entry.

### The steps

The steps print as `step ID (WHO): TEXT`, each command on its own line after
it. Who types the `root, lead` steps (owner ruling O4 (a)): on the scratch
machine they are the lead's, each logged; on every other host they are the
owner's hand, as root. The prepare mode is one of those steps: it runs as the
workload user, in the workspace, and outside those printed steps no agent runs
the prepare mode on a host. The stamp is the last write, only after the prepare
step exited 0, and a later re-provision starts by root removing it.

Before any root command, make sure `OUT` holds only the files the kit
wrote. A named pipe there can make a root command hang.

The first command checks the project's installed `lead.json` before anything
changes. For `--write` the name must be free. Even a dangling link stops the
step. For `--update` the file must still be a regular file with the SHA-256
printed in the command. A link fails even if it points to the same bytes.
The check comes first in `workspace`, `agent`, `hook`, `qargi` and `inputs` whenever those steps
are printed. It runs again just before the last command of `inputs`. Type that
check even when a copy failed. If the check stops, the shell exits with status 1.
Do not type the remaining commands. Check which lead is installed and print
the steps again. Never remove a definition to make a check pass.

Do one change at a time. The check takes no lock and covers only this
project's `lead.json`. Every project of the same version shares the agent,
the guard hook and the copy of pasta. An older `agent` or `hook` step can replace
another project's hook even when the check passes. Print the steps for
all those projects from the same checkout. Never type an older `agent` or `hook` step.

If you pause during `agent`, `hook`, `qargi` or `inputs`, start that step again from its first
command. A failed rename still allows a retry because `lead.json` gets its
name last. After success the same check stops even on your own change,
unless an update left exactly the same bytes. Use `check` to read back the
files after a successful install. The later steps need no copy of the old file.

If `workspace` stops after making the folder, stop and report the last
command that succeeded. The step needs a new folder and its `mkdir` will
fail on the existing one. Leave the half-made workspace in place for the
owner to check. Retry the whole step only once the owner has cleared the
name or chosen a fresh workspace and the steps have been printed for it.

Both profiles print the sixteen steps of this table. The extra row `hook`
prints only on an update without `agent`. The extra row `qargi`
prints only with `--qargi-tree FILE`. It brings the Claude lead's count
from 27 to 28 before other options. The Claude lead's profile includes
eleven more, five before the stamp and six after the start: see
[The owner's sign-in](#the-owners-sign-in). With `--capture-disposable` it
prints four more: `capture-on` before the stamp, and `capture-export`,
`capture-hand-over` and `capture-off` after the start. With `--memory-dir` and
`--memory-list` it prints two more, `memory-list` and `memory-seed`, after
`trust`: see [The memory seed](#the-memory-seed). With `--collector` either agent
prints nine more after all others, five for the exchange and four for the mailbox, and
one more when the template binds the Go folder: see
[The exchange units](#the-exchange-units) and [The mailbox units](#the-mailbox-units). The recording steps and
the capture steps are in
[Recordings and the capture](#recordings-and-the-capture).

| Step | Who | Text names |
|---|---|---|
| `after` | rule | what comes first: the configuration kit's `project` and `files` steps, a deploy that installed the probe, and `make canary-build` or the pinned Claude Code executable |
| `workspace` | root, lead | the workspace (mode 0700, the workload user's) and its private folders `state`, `run`, `state/mirrors`, `state/leads/lead`, `state/mailbox/lead` and `state/pub/PROJECT`, with their parents |
| `mirror` | root, lead | `git clone --mirror` of `--upstream` as the workload user, then `remote remove origin` |
| `clone` | root, lead | the lead's clone of the mirror on `--branch`, its remote set to the mirror's place inside the sandbox, and an empty `.git/info/exclude` created as the workload user for prepare |
| `agent` | root, lead | the agents folder, the agent, the guard hook and the pasta copy, root-owned and read-only |
| `hook` | root, lead | only on an update without `agent`, the shared guard hook alone |
| `qargi` | root, lead | only with `--qargi-tree FILE`, the Qargi tree and its own guard hook |
| `inputs` | root, lead | the folders and sources of the sandbox inputs, the lock, and last `lead.json` |
| `check` | lead | the installed files' hashes against the values in the step's own text, and their owners and modes, but not those of `tools/pasta`: the `agent` step compared it at its install, and an update without that step leaves it as it is, while the host's file may have changed since |
| `prepare` | root, lead | `ataniq-probe --managed-prepare --inputs INPUTS` as the workload user in the workspace; it must print one line and exit 0 |
| `recordings` | root, lead | the recordings folder and the switch folder (`root:root` 0755), the free space, and the project's folder (the holder's uid, the desk group, 2750) |
| `recordings-age` | root, lead | the age rule, a systemd-tmpfiles file of the kit's own name (`root:root` 0644), its dry run and the clean timer |
| `recordings-on` | root, lead | the project's switch file (`root:root` 0644) with the length `7d` |
| `stamp` | root, lead | the stamp `lead.provisioned`; for a Claude lead also that `sign-in-check` must have passed |
| `start` | rule | no step starts a unit, a holder or a lead; every start needs the seat decision |
| `recordings-off` | root, lead | the removal of the project's switch file |
| `recordings-remove` | root, lead | on the owner's word, the removal of the project's folder with its captures |
| `recordings-age-off` | root, lead | when no project's folder is left, the removal of the age rule, the recordings folder put back |

After the agent kit, root registers the enrolled and stamped project on the
scratch machine. Run `/usr/lib/ataniq-devlaunch/ataniqd-devlaunch admin define --project NAME`
on the daemon's root admin socket. A successful request prints `defined`,
`unchanged` or `updated` beside the role. On `define-refused`, read the
`managed define` code in the daemon journal. Each request fetches a signed
home snapshot after checking the provisioning stamp. The registry remembers
the accepted ledger checkpoint across projects and daemon restarts, even
when the command prints `unchanged`. A rollback or conflicting snapshot
is refused as `stale-ledger`. Repeat the command after an assignment
changes.

Define records the lead by the class of the card in root's inputs file. For
`stand-in` the registry records provider `claude` with model and version
`standin`. For `ask`, `plan` and `accept-edits` it records the inputs' `runtime`
and `runtime_version` and the card's permission mode, with `in-definition` for
the model and the effort. Any other class, or a file without a card, is refused.
So is a card whose name and build are not the inputs' runtime and version, or
whose mode is in none of the agent's arguments. After a change of these values
run define again: until then a start card is refused and the daemon journal says
`record-differs, run define again`. The desk shows only the general refusal for
a differing record. The reason is in the daemon's journal.

At the desk select the row, press `w` for the window and `s` for a start card.

The command that runs as the workload user starts with `runuser -u WORKLOAD --
env -i PATH=/usr/bin:/bin HOME=/nonexistent GIT_CONFIG_NOSYSTEM=1
GIT_CONFIG_GLOBAL=/dev/null sh -c 'umask 077 && cd -- "$0" && exec "$@"'
WORKSPACE`; the prepare step's words after it are the four lines of
`internal/managedprovision/testdata/prepare-argv.golden`.

### The owner's sign-in

A Claude lead works with the owner's own account. Eleven steps of the Claude
profile put one login of that account into the lead's folder, renew it and take
it out again. The kit prints them and runs none. It never runs the agent and
reads no path in a lead's workspace.

`owner` is the owner alone, with no command on the host. `root, owner` is a root
step that only the owner types, on every host, in their own terminal. No agent
types either, the lead included. The one exception, `exchange-policy`, is no step
of the sign-in: see
[What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).
The lead types `off-check` and `trust`, and with
the memory options also `memory-list` and `memory-seed`.

**From the sign-in until the workspace is gone, no agent, the lead included,
opens, searches, copies or archives the config folder or anything else below the
workspace's state folder.** Root could, and only these steps of the owner,
typed as root through the workload user, do:

- `sign-in` itself: an `ls -A` of the config folder and the client's sign-in;
- `sign-in-check`: a `stat` of the login file, an `ls -A` of the config folder,
  a `grep` of its first-run entry and the client's `auth status`;
- `renew-swap`: one `stat` of the config folder and one move of the new login
  into it;
- `remove-login`: an `rm` of the stored login, with a test of that name before
  and after.

The same holds for `WORKSPACE/sign-in`, the renewal's fresh folder: from
`renew-sign-in` until `renew-swap` moves the new login onto the lead's login or
`renew-call-off` removes it, it holds a new login, and no agent, the lead
included, ever opens, searches, copies or archives anything in it. When one of
those steps stops on a name it does not know, the owner removes nothing by hand
and tells the lead the name, never the content. The folder then stays, and a
later renewal waits until the kit knows that name.

A failed start is searched through the journals of the holder, the launcher and
the daemon. The rule ends only when the workspace is removed. That is the owner's decision. It is done as
root, after `remove-login`, and no kit prints a command for it yet.

Two more things reach below the state folder, and neither is an agent: the
exchange unit and the mail unit that root installs for the project. For each
connection of the collecting account the exchange unit starts, as the workload
user, a view that holds only the lead's tree, read-only, and the system's
programs; it has no network, no process list and no other folder of the
workspace, so it cannot see the login. It checks the view, then serves only the
tree's repository and only to the collecting account: its commits, and also
refs/stash and any object of that repository whose id the asker knows, for
example a file that was staged and never committed. The coordinating lead reads
only what passed the checks and lies in the exchange mirror, outside every
workspace. No agent opens the tree or its repository, and none reads what a fetch
refused: a refusal shows kinds and counts. The mail unit starts, for each
connection of the same account and as the same user, a view that holds only the
lead's mailbox folder, writable, and the system's programs; it has no network, no
process list and no other folder of the workspace, so it reads no login. It checks
the view and the text, then writes one new file into that folder. Both sockets are
closed before the workspace is removed.

The steps `exchange-units`, `exchange-on`, `exchange-check`, `exchange-off` and the
four of the mailbox are printed by the kit; `exchange-check` and `mail-check` show
the view only for a stand-in workspace.

Five steps come after `prepare` and before the recording steps and `stamp`:

1. `off-check` (root, lead): the host's `net.vsock.child_ns_mode` is `local`, the
   installed settings hold the six lines below, the lead's tree has no `.mcp.json`
   and no `.claude`, and the config folder holds only the two mount points that
   `prepare` made, `CLAUDE.md` and `skills`, which the start covers with an empty
   file and an empty folder. On anything else nobody signs in. The
   other host needs are in
   [What the network limit needs on the host](../../docs/managed-provisioning.md#what-the-network-limit-needs-on-the-host)
   and are checked before the sign-in too.
2. `trust` (root, lead): the lead's first-run entry, `.claude.json` in the config
   folder. It says that onboarding is done and that the tree is trusted. The
   command never overwrites a file.
3. `account` (owner): the account's own settings page must list the logins one by
   one, so that one can be ended alone. If it cannot do that, stop: there is no
   sign-in. The login of a Claude lead is one of the Claude Code entries there,
   not a web, desktop or phone session. The owner writes down the Claude Code
   entries that are there before the sign-in, and notes the time of the sign-in,
   to know the new entry again.
4. `sign-in` (root, owner): the owner first sees that the config folder holds no
   login yet, then signs in as the workload user, with that folder. The client
   gets the clean environment of the kit's workload commands and six names:
   `CLAUDE_CONFIG_DIR`, `TERM`, and four that the lead's own environment sets to
   `1` too, `DISABLE_UPDATES`, `DISABLE_INSTALLATION_CHECKS`, `DISABLE_TELEMETRY`
   and `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`. `sign-in-check` gives the same
   six. The address and the code go into no log, chat or file. If the client asks for anything but
   the code, stop. Once the code was entered it counts as a sign-in, however the
   client ends: before a second try come the first two commands of
   `sign-in-check`, `end-login` and `remove-login`.
5. `sign-in-check` (root, owner): the login file's owner, mode and type, the
   names in the config folder, the trust entry, and the client's own words on the
   sign-in. No command shows the login. A folder `backups` is expected there: this
   build of the client makes it. A name that starts with settings, or `agents` or
   `plugins`, stops the run before the client is started again. Then the owner
   looks at the Claude Code entries on the account's page again: the new entry
   with the noted time must be there and be told apart from the others. Without
   that there is no stamp and no start, because nobody could end this login alone.
   The owner ends no entry by guess, does `remove-login` and tells the lead.

A login lasts about four weeks. Four steps come after `start` and renew it for a
lead that runs longer, while the lead is stopped anyway:

6. `renew-sign-in` (root, owner): it is printed with its condition first: the
   desk shows the lead stopped and both of its units gone. The first command is
   the lead guard of `deploy.sh`: it lists every loaded unit that matches
   `ataniq-m2-*`, the managed prefix, whatever its state, and then the line
   `leads: listed`. Any listed unit, or an answer without that line, stops the
   renewal. A unit's name does not tell which lead it belongs to, so the check is
   for the whole host. Then the workload user makes the fresh folder
   `WORKSPACE/sign-in` with `mkdir -m 0700`, which fails when the name exists,
   and the owner signs in there with the six names of `sign-in`, on the client's
   `auth login`. Then it shows the new login file's owner, mode and type and the
   client's own status with the login's end date, never the login. Its last
   command lists the fresh folder's names, never what they hold: only
   `.credentials.json` and `.claude.json`, and maybe `backups`. On any other
   name the owner goes on to neither `renew-swap` nor `renew-call-off`, ends the
   new entry on the account's page, removes nothing by hand and tells the lead
   the name, never the content. The fresh folder then stays, and a later
   renewal waits until the kit knows that name, because its `mkdir` fails while
   the folder exists.
7. `renew-swap` (root, owner): the same listing again, then one command as the
   workload user. It checks that `mv --help` names `--no-copy`, that the new
   login is a regular file of the workload user with mode 0600 and one link and
   not a link, and that the lead's config folder is a folder and not a link. Then
   `mv --no-copy -T` renames it onto the lead's `.credentials.json` and prints
   `the new login is in place`. Its last command removes the fresh folder, which
   may hold only `.claude.json` and `backups` of the client's, and prints
   `the sign-in folder is gone`. Any other name there stops it, and nothing is
   removed. The fresh folder then stays, nothing in it is removed by hand, and
   the owner tells the lead the name, never the content. A later renewal waits
   until the kit knows that name. Once the new login is in place,
   `renew-call-off` is not done any more, because it ends the new login. If the
   last command did not print its words, the lead stays stopped until the owner
   has decided whether it may start. No bind of the lead's sandbox names the
   fresh folder, so a started lead cannot read what stays there. After that
   command's words, or after the owner's yes, the lead is started with its usual
   start card.
8. `renew-end-old` (owner): after the lead has started once with the new login,
   the owner ends the old login on the account's own page: the older Claude Code
   entry, known by its noted time, never the new one. If the start shows that the
   client does not take the new login, the owner stops the lead, ends both
   entries and does `remove-login`.
9. `renew-call-off` (root, owner): instead of `renew-swap`, when anything looks
   wrong before the swap. The owner ends the new login on the account's page,
   the entry with the time noted at `renew-sign-in`, and the command removes the
   fresh folder, which may hold `.credentials.json`, `.claude.json` and
   `backups`. The lead's folder was not touched, and the lead keeps its old
   login. Any other name stops the command, and nothing is removed: the fresh
   folder then stays, nothing in it is removed by hand, the owner tells the lead
   the name, never the content, and a later renewal waits until the kit knows
   that name.

Two steps come after the lead's last run, when it retires:

10. `end-login` (owner): the owner ends this one login, the Claude Code entry
   with the time noted at its sign-in or at the last `renew-sign-in`, on the
   account's own page. A login that renewal replaced is ended when it is
   replaced, by `renew-end-old`. They see that the entry is gone and that their
   other sessions are still there. Ending a web, desktop or phone session in its
   place signs the owner out there and leaves this login working. The page is
   the only evidence. It does not prove that the stored login stopped working.
11. `remove-login` (root, owner): the owner removes the stored login from the
   lead's folder. The command prints `the stored login is gone` only after it
   removed a file of that name. On a missing name, a link or a folder it removes
   nothing and does not print the words: tell the lead. If the sign-in stored
   nothing, the failure only says that there was nothing to remove.

What `off-check` shows of the settings: the installed file holds these lines,
which are meant to keep connectors, other tool servers, Remote Control and
artifacts off.

- `"allowManagedMcpServersOnly": true`
- `"allowedMcpServers": []`
- `"disableClaudeAiConnectors": true`
- `"disableRemoteControl": true`
- `"enableAllProjectMcpServers": false`
- `"enableArtifact": false`

It shows these on paper only. The first start shows whether the client honours
them. The `check` step has already held the installed file to the kit's copy by
its hash.

Where the login lives: in the config folder
`WORKSPACE/state/leads/lead/config/claude`, the workload user's, mode 0700. The
folder's mode keeps other accounts out. Root and the lead's own programs can read
the login. The network limit lets it reach only the provider's listed hosts; a
misled lead can still pass it to either listed host, under any account or key,
and nothing on the host can tell the difference (docs/lead-sandbox.md, What the
limit does not do).

When the client may run on that folder:

- The first sign-in comes before the stamp, when no start is possible. Every
  later login is a renewal's: the login that the lead uses is the last one that
  `renew-swap` moved into its folder, or the sign-in's when there was none.
- After a lead has run, nobody runs the client on that folder outside the
  sandbox, for any reason. The lead can write there, and the client reads its
  settings there. A planted setting could run a program outside the sandbox. So
  the kit prints no client command on that folder after the stamp, not even to
  sign out, and a new login is made only in a fresh folder that no lead could
  ever write. The one file that renewal moves into the stopped lead's folder is
  the login file. A lead started again after the update mode uses the login that
  its folder holds: the update mode prints no sign-in.
- While no stamp exists and no lead has run, `end-login`, `remove-login`,
  `sign-in` and `sign-in-check` may be repeated in this order. `trust` is not
  repeated: its file stays.

Where the renewal signs in: in `WORKSPACE/sign-in`, a fresh folder that the
workload user makes with `mkdir -m 0700` and that must not exist before, so
that nothing in it was planted. No bind of the lead's sandbox names it. The bind
sources of a lead's sandbox lie in root's sandbox inputs, the agents folder, the
dev executable folder (the probe), host files below `/etc`, the render gate
folder, below the state root `WORKSPACE/state` and in the runtime root's bound
folder `WORKSPACE/run/leads/lead/bound` (the spec and `resolv.conf`,
read-only). `WORKSPACE/sign-in` is below neither root, so no lead could ever
have written there, and the client may run on it outside the sandbox as it runs
at the first sign-in. The workspace folder itself is not bound either.

How the new login gets into the lead's folder: `renew-swap` renames it with
`mv --no-copy -T` onto `.credentials.json` in the config folder. A rename reads
nothing and writes no content; it replaces a file or a link of that name instead
of following the link, and it refuses a folder of that name. `--no-copy` makes
`mv` fail instead of copying when the two folders lie on different file systems.
The command first looks for the word `--no-copy` in `mv --help` and stops with
a fixed sentence when it is missing; it has no way that copies. The kit's
`inputs` step already prints GNU `mv -nT`. The kit itself never runs `mv` or
`systemctl`. The lead must be stopped, because a running client may write the
old login back over the new one. So both `renew-sign-in` and `renew-swap` list
the managed units first. The config folder's parents are not bound, so the lead
cannot replace one of them by a link; only the config folder itself is checked.
The steps note the new login's end date, and the next renewal comes before it,
best when the leads stop for another reason too.

At the first sitting the owner must try the way out once, after `sign-in-check`
and before the stamp:

- do `end-login`;
- type the fourth command of `sign-in-check` once more, to see whether the client
  still calls itself signed in. It did when this was tried. That proves nothing
  about the provider, because the command may only read the stored file;
- do `remove-login`, `sign-in` and `sign-in-check`.

How the login ends:

- End only this login, the Claude Code entry on the account's own page, right
  after the lead's last run, or, with renewal, the old one by `renew-end-old`
  once the lead has started with the new one. The provider's support article says the same: to log out of
  Claude Code and stay signed in everywhere else, remove its authorization token.
- If the entry cannot be found or cannot be ended, `remove-login` comes all the
  same, and the lead is told at once.
- Never use the control that signs out every session, but for one case: a lead has
  run and the entry cannot be found or ended. A program of the lead may have
  copied the login, so that control is then the only way left. Only the owner
  decides to use it, because it ends the owner's other sessions too.
- If a run is called off after a sign-in, at `sign-in-check` or later,
  `end-login` and `remove-login` come at once. The sign-in comes before the stamp
  and before root's define, so a refused define costs one `end-login` and one
  `remove-login`.
- `remove-login` removes the stored copy and ends nothing by itself. It removes
  one name. Copies that a program of the lead made under other names stay in the
  workspace, and so does the file with the trust entry, which may hold details of
  the account. What the folder `backups` holds was not looked at. `remove-login`
  does not remove it. Nothing here removes the workspace.

The third command of `sign-in-check` finds the tree's name and both members with
the value true. It does not show that the true value belongs to this tree. Only
the first start shows that.

A first sitting with 2.1.351 showed these:

- `auth login` and `auth status --text` work with a pasted code on a host without
  a browser, without a home folder and with the six names above;
- the client stores the login as `.credentials.json` in the config folder, with
  mode 0600, and makes the folder `backups` there;
- it keeps the trust entry of a `.claude.json` written before the sign-in;
- the account's page lists web sessions and Claude Code entries. One Claude Code
  entry can be ended alone. Ending a web session does not end the Claude Code
  login;
- the login's end date was about four weeks after the sign-in.

Nobody has yet observed these on this version:

- that a start reads `.claude.json` from the config folder and needs no more than
  the two members;
- that ending the entry makes the stored login useless, its refresh included, and
  how soon;
- that the client honours the six lines of `off-check`;
- that the client takes a login file moved into its folder by `renew-swap`, and
  which names it makes in a fresh folder of its own: `renew-sign-in`'s listing,
  `renew-swap` and `renew-call-off` stop at any name but `.credentials.json`,
  `.claude.json` and `backups`, and then the fresh folder stays until the kit
  knows that name.

### The memory seed

A new Claude lead can start with the project memory that `--memory-dir` and
`--memory-list` name. Of an earlier lead's files it gets these notes only: no
credential, no setting, no hook and no conversation. A trial lead gets nothing
real. The notes are copied once, before the sign-in, and never back: no step
copies anything out of a lead's workspace.

The kit prints two steps for it, right after `trust` and before `account`.
`off-check` comes first because it must find only the two mount points in the
config folder. Once the owner has signed in, no agent touches that folder, so
the seed is not typed after `sign-in`.

1. `memory-list` (lead): the lead shows the owner `OUT/memory.sha256`, one line
   with the hash and the name of each file, and its SHA-256, the digest that the
   text of the step names. The digest covers the names, their order and the
   bytes. The owner looks at the names and gives their word for this digest.
   Without it nothing is copied. The kit cannot tell what a note says, so whoever
   chose the list has read every file.
2. `memory-seed` (root, lead): on the scratch machine the lead types it, logged;
   on every other host it is the owner's hand, as root. The first command does all
   of it, in this order. Root makes a private folder,
   `/run/ataniq-devlaunch-memory-seed.XXXXXXXX`, mode 0700, and copies the list
   into it. It holds that copy to the digest, which stands in the command. It
   copies each file that the checked list names and holds the copies to the list.
   Then it prints `the memory list and its copies are the ones shown`. Only now
   does anything reach the workload user: it makes the folder
   `projects/-work-PROJECT/memory` in the config folder, which fails when
   `projects` exists, and writes each file with mode 0600 from root's copy, never
   over a file that is there. The files in place are held to the same list, and
   the command prints `the memory is seeded`. The second command lists the names:
   those of the list and no other.

`OUT` belongs to the account that ran the kit, which can change it at any time, also
into links. So root hands on nothing that it reads there before it has compared its
own copy, and the workload user gets those copies as its input and never a path of
`OUT`. Root opens each file with `dd` and the flags `nofollow` and `nonblock`. A link
in the place of a file is an error, and a FIFO is one too or reads as empty, so
nothing waits for a writer. A link in the place of a whole folder is followed. That
does no harm, because what lies there is not what the list says, and the step stops.
At most 64 KiB and one byte are read of each file.

A failure prints a line that starts with `stop:`, and the exit status is 1. A signal
such as Ctrl-C prints one too, `stop: a signal ended the step`. Root's private folder
is removed at the end, on every stop and on a signal, and a second signal does not
stop the removal. Only a `kill -9` leaves it: then root removes it by hand. `/run` is
in memory, so no copy outlives a reboot.

If the line ends with `nothing was made`, the config folder is as it was: remove
nothing, stop and report. If `mkdir` says before it at the first try that `projects`
exists, the folder is not new. If the step stops half way, and only before the
sign-in, remove what it made with the `rm` command that its text writes out, and type
it again from the first command. After a good seed the step is not typed again. A
second run stops at `projects` and changes nothing.

`sign-in-check` then also shows the folder `projects`. A renewal leaves the notes
alone, because it moves only the login file. So does the update mode, which takes
neither option and writes nothing into the workspace. From the first start on the
notes are the lead's own. Remove `OUT/memory` after that start.

The place is what this client is expected to use for a tree at `/work/PROJECT`.
Nobody has confirmed it for this build. The first start has to show that the
lead knows what `MEMORY.md` says, and that it writes new notes beside it and not
into another folder. Ask the lead at its window. The rule of the sign-in holds:
nobody opens the config folder to look.

### Recordings and the capture

The holder records each managed lead's screen into the project's folder
`/var/lib/ataniq-devlaunch-recordings/PROJECT` while root's switch file
`/etc/ataniq-devlaunch/recording/PROJECT` holds a length. The recordings of
every lead lie below `/var/lib/ataniq-devlaunch-recordings`. No agent opens,
copies or plays anything below this folder; the only exception is a capture
the owner exported from a disposable project. Every recording step says so.

Both profiles print six recording steps, all `root, lead`: three right before
the stamp, so that the first start is recorded, and three after the start. The
update mode prints none of them.

`recordings`, `recordings-age` and `recordings-on` need only a `prepare` that
exited 0 and no step of the sign-in. For a Claude lead the kit prints them after
`sign-in-check`, right before the stamp, but the lead types them right after
`prepare`, before `off-check` and the owner's sign-in. A stop in one of them (a
project's folder that exists, a host where the dry run of the age rule fails,
too little space) then comes while no login is on the host.

- `recordings`: `install -d` makes the recordings folder and the switch folder
  `root:root` 0755, whatever root's umask, also a folder that exists, and `stat`
  must print `0:0 755 directory` twice. A read-only `df` of the recordings folder
  must print `space: enough`: below the larger of 5 GiB and 10 percent of the file
  system the recorder records nothing. Then `mkdir -m 0700` makes the project's
  folder and fails when it exists, `chown` gives it to the holder's uid and the
  desk group, `chmod` sets 2750, and `stat` must print `HOLDER_UID:ataniq-desk-dev
  2750 directory`, the form the recorder and the desk accept. If `stat` prints
  `0:0 700 directory`, it is this step's own half: root removes it with `rmdir`,
  which takes only an empty folder, and types the step again. Any other existing
  folder may belong to an earlier lead whose recording period is over (the period
  starts with its `period-start` file): stop and tell the lead; only the owner
  decides to remove it. At the first start the record line of the holder journal
  must show the state `recording`. It shows `snapshot-wait` before that, until
  the first screen is written, for 30 seconds at most. On `no-snapshot` the
  recorder tries again a minute later: read the line again then, and if it shows
  `no-snapshot` once more, stop and tell the lead. On any other state (`switch-off`,
  `period-over`, `folder`, `start-file`, `low-space`, `disk-full`, `disk-hung`,
  `disk-failed`, `not-attached`, or `desk-group` of the record part) stop and tell
  the lead the code word, never a path. The desk shows a recording word for the
  project only once the configuration kit's `desk.conf` with its `recordings`
  line is installed.
- `recordings-age`: the age rule, `/etc/tmpfiles.d/ataniq-devlaunch-recordings.conf`,
  `root:root` 0644, made only if it does not exist, with three lines:

  ```
  e /var/lib/ataniq-devlaunch-recordings/* - - - m:30d
  x /var/lib/ataniq-devlaunch-recordings/*/period-start
  x /var/lib/ataniq-devlaunch-recordings/*/period-start.tmp
  ```

  The first removes every file below a project's folder 30 days after its last
  write, the capture files too: the owner's 30 days hold for every recording. The
  prefix `m` counts a file's last modification only, so the desk's reads of the
  segments keep no file. The two `x` lines keep the period file and its
  temporary name, so a quiet month does not start a new week. When an earlier
  project's step made the file already, its first command fails at `test ! -e`:
  that is expected, and the lead types the checks only. The checks are read-only:
  the file's owner and mode, `systemd-tmpfiles --clean --dry-run` over this file
  alone, which on the day of the step lists nothing, since no file is 30 days
  old, and names a line it cannot parse, and the clean timer, which must be
  `static` and `active` (it runs 15 minutes after boot and then once a day). The
  dry run needs systemd 256 or later. A host where it fails, on the option or on
  a line of the file, must not keep the file: the lead removes it and stops. The
  kit starts and reloads nothing. The form was
  tried on the scratch machine with a throwaway folder: the dry run named a
  segment file 40 days old, one that had been read that day, and an old capture
  file two levels down, and neither period file; a real clean there removed
  exactly those and kept every folder.
- `recordings-on`: the project's switch file, `root:root` 0644, holding `7d`, a
  length and never an end date. The week starts with the project's first
  segment, not with this step. Removing the file stops a recording within a
  minute.
- `recordings-off`: removes the switch file. The recorder stops within a minute.
- `recordings-remove`: only on the owner's word, `rm -r` of the project's folder.
  It also removes every capture of the project, so it is typed only after the
  owner's export showed its last words, or after the owner said that no capture
  is wanted. It is typed when a secret was shown, or when the owner ends the
  trial. It removes and never opens a recording.
- `recordings-age-off`: only when no project's folder is left, `rmdir` of the
  recordings folder, then `install -d` puts it back at once, then `rm` of the
  age rule. The `rmdir` fails while a project's folder is there, and then
  nothing is removed. The folder comes back so that the desk reads `not
  recorded` and not `recording state unknown`. Removing the rule first would
  leave files for ever. Its second command, `rmdir` of the exports folder of
  the capture, fails and changes nothing while an export is there or when no
  capture was ever exported.

The capture is for a disposable project only: a project that the owner has
named disposable, for making test fixtures from a throwaway project. While root's
switch `/etc/ataniq-devlaunch/recording/capture/PROJECT` exists, the holder
also writes a capture of each launch into
`/var/lib/ataniq-devlaunch-recordings/PROJECT/capture`. A capture holds
everything the lead's screen showed: a login address or code, the account's
e-mail address and organisation name, tokens and file contents among it.
Only `--capture-disposable PROJECT` prints the four capture steps, for a Claude
lead:

1. `capture-on` (root, lead): only for a project the owner has named
   disposable, and only when `AGENTS.md` of the deployed commit holds the agent
   rule on recordings. `install -d` makes the capture switch folder `root:root`
   0755, `install` makes the project's empty switch file `root:root` 0644, and
   `stat` must print `0:0 644 regular empty file`. It prints right after
   `recordings-on` and is typed with it, right after `prepare`. At each start
   the holder's event log names the code `capture-on` with the state
   `part-capture`; `capture-off` there means that the switch was not seen. The
   switch stays on until the words of a good export were seen.
2. `capture-export` (root, owner): the owner's export into a new folder of
   root's, `/var/lib/ataniq-devlaunch-recordings-exports/PROJECT-N`, with N one
   more than the highest number there. The exports folder is the recordings
   folder's path with `-exports` appended, beside it and outside the age rule's
   lines. It needs only that no managed unit is loaded, so the owner may type
   it before `end-login` and `remove-login`, although it prints after them. The
   first command is the listing of `renew-sign-in` and must print only
   `leads: listed`. The second, `pgrep -u` with the holder's uid number, must
   print only `holder: no process`: no process of the holder's account runs, in
   a managed unit or outside one, so nothing can change the capture or turn a
   part of it into a link while it is copied. On anything else the owner stops.
   The third makes the exports folder `root:root` 0755 with `install -d`, and
   the fourth, its `stat`, must print `0:0 755 directory`: no other account can
   write there, so no other account can rename an export or plant a link in its
   place. The fifth, one `sh -c` with the switch, the capture folder and
   `EXPORTS/PROJECT` as its arguments, sets `umask 077` first, whatever the
   typing shell's, stops with nothing made unless the switch is a regular file
   of root's and the capture a folder, makes the export folder root's with mode
   0700, enters it with `cd -P`, checks with `pwd -P` that it is where it must
   be and that it is empty and root's, copies the capture into it (`root:root`,
   a link stays a link), takes every right of the group and others away with
   `chmod -R go-rwx`, so that no right of the group or others is left on any
   folder or file of the copy (an owner's mode stays as the source had it, less
   the umask: a file of 0400 stays 0400), and walks the copy: only `capture`,
   below it only launch folders named by 32 lower-case hex digits, in them only
   `README.txt`, `titles.jsonl`, `osc7501.jsonl`, `LIMIT.txt`, `NNNN.txt` and
   `NNNN.json`, and nothing deeper. It prints `launch INTENT` for each launch
   and, as its last line, `the capture is exported: EXPORT, N launches, M
   files`. On anything else it prints `stop: the export holds NAME` (the name
   only, every byte outside printable ASCII shown as `?`), another stop line or
   the copy's own error, removes the copy from inside and the emptied folder,
   and exits 1. It never changes the capture or the switch, reads no login,
   nothing of a workspace and no segment, which rests on the second command's
   check, and may be typed again. Until the hand-over the copy is root's and no
   agent opens it. The owner tells the lead the last line's words only. The
   export never enters a repository, a clone or the drafts: it stays in the
   exports folder.
3. `capture-hand-over` (root, owner): at once or after the owner's own look,
   as the owner decides. One `sh -c` with `EXPORTS/PROJECT` and the uid and gid
   of the account that ran `--write` as its arguments takes the
   highest-numbered `PROJECT-N` there, stops unless it is a folder of root's
   with mode 0700 and not a link, enters it with `cd -P`, checks with `pwd -P`
   that it is where it must be and that it is root's again, and walks it with
   the export's list. Since only root writes the exports folder, no other
   account can steer the `chown` to another folder. Then `chmod -R go-rwx`
   takes every right of the group and others away while root still owns all of
   it, and only after it `chown -R -h` gives the content to the lead's account
   and then `chown -h` the export folder itself, last: a `chmod -R` after the
   `chown` would walk a tree that the lead's account could already change under
   it, and could be led by a link to a file outside the export, and while the
   export folder is still root's with mode 0700 no other account can reach
   anything below it during the recursive `chown`. Its last line is `the capture is handed over:
   EXPORT`. A stop line shows a name the same way as the export's. From then on
   the lead's sessions may read this one copy and nothing else of the capture.
   The lead's account removes its content with `rm -r -- EXPORT/capture` when
   the fixtures are merged, at the latest seven days after the export, and
   logs it. A copy that was never handed over is removed by the owner as root.
4. `capture-off` (root, lead): `rm` of the capture switch, only after the words
   of a good export were seen or on the owner's word that no capture is
   wanted. It removes the switch and no capture; `recordings-remove` and the
   age rule remove the capture with the project's recordings. Its second
   command, one `sh -c` with `EXPORTS/PROJECT` as its argument, is typed after
   the lead's account has removed the content of each handed-over export: it
   runs `rmdir` on each `PROJECT-N` there whose N is all digits, by the chains'
   rule of the number, so that another project's folder whose name only starts
   with `PROJECT-` is never touched. `rmdir` names each export it could not
   remove, one that still holds its content, and changes nothing there. Its
   last line is `exports removed: N`; with no export of the project it removes
   nothing and prints `exports removed: 0`. `recordings-age-off` removes the
   exports folder itself with `rmdir`, which fails while an export is there.

No agent types `capture-export` or `capture-hand-over`, the lead included.

Every command of these steps that names the recordings folder or the switch
folder starts with `test`, `install`, `stat`, `mkdir`, `chown`, `chmod`,
`printf`, `rm`, `rmdir`, `df` or `systemd-tmpfiles`, and none reads a recording,
but for the three chains of the export, the hand-over and the removal of the
emptied exports, which name every path only as an argument after the script.
The exports folder's path starts with the recordings folder's, so its commands
are held to the same list. The check of the holder's processes runs `pgrep`
and names no folder. The dry run of the age rule is the only command that
lists names there: what it would remove, segment names (their times) and
capture file names, never content.

### The update mode

A stopped lead can be started again in the same workspace, with its tree, its
notes and its conversation. Its arguments are fixed in root's `lead.json`, so a
start after the first one gives it the first task's prompt again. `--update`
renders that file anew for a Claude lead that has its stamp:

- `--start fresh`: the arguments of `--write`, for a new conversation with the
  prompt to do the task in the instructions.
- `--start continue`: the same arguments with the client's `--continue`, which
  takes up the most recent conversation in the lead's tree, and one fixed prompt
  in place of the first: `Continue from your handoff note in the work tree. End
  your turn with your question in plain text when you need an answer.` The
  prompt is a constant of the kit. No text of a command line or a file becomes
  part of it. The fixed paragraph at the end of the instructions tells the lead
  to keep a short handoff note in `HANDOFF.md` at the top of its tree. Nobody has tried `--continue` in the sandbox yet. If the
  conversation is damaged or missing, install the `fresh` form again.

With `--tree-exclude` the update also replaces the lines of the lead's
`.git/info/exclude`, and without it takes them away: see
[The arguments](#the-arguments).

If the installed `lead.json` names a Qargi tree in `sources.qargi_install`,
give `--qargi-tree FILE` again to keep it or to change it. Give
`--qargi-tree none` to go back to the shared guard hook alone. The step
`after` says when the lead changes trees or gives one up. Old folders stay
installed, also after removal of a project. Root may remove one when no
`lead.json` names it.

With `--settings test` or `--settings work` the lead has the settings of that kind
from its next start on, and the step `after` says when the kind changes. Without the
option the update refuses a lead that does not have the test settings: see
[The work settings](#the-work-settings).

The other options are those of `--write OUT --agent claude`, judged the same
way, with a new `--revision` to show the change on the start card. The stand-in
is refused, because define takes a stand-in only with no argument and no
environment. Beyond `--write`'s checks of the host the kit reads two files of
root's below `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT`, and nothing of the
workspace:

- the stamp `lead.provisioned`, judged as the daemon's stamp check judges it: an
  empty regular file of root, not a link, with one link and mode 0644 or
  stricter, without a setuid, setgid or sticky bit. One `stat` reads it. In a
  sample run the owner is the user the kit runs as;
- the installed `lead.json`, which must be one line in the form this kit writes,
  for the project of `--project`, the layout role `lead` and the workspace of
  the project's line in the projects file, with a card for the provider
  `claude`. The kit reads its `inputs.runtime_version`, the SHA-256 of its
  settings and whether its sources name a `--tree-exclude` file. It takes the
  SHA-256 of the whole file before and after these reads and refuses if the
  two differ. The [printed checks](#the-steps) use that digest, including
  when the settings stay the same.

`OUT` gets the same files as with `--write`. An update prints five steps,
six with `--qargi-tree FILE`, before any collector steps.

- `after` (rule): the form, and that the steps come only after the lead has
  ended and its units are gone. It says when the kind of the settings changes.
  It warns that the update puts this checkout's guard hook in the shared
  folder. It serves every lead of the same client version from its next
  start, or at once if it reads the file again. Each of those leads that has
  no Qargi tree then has every call of an agent denied. With `--collector` it
  names the exception, the exchange steps and the mail steps.
- `agent` (root, lead): only when the installed `lead.json` names another client
  version than the kit's one build, 2.1.351. It is the step of `--write`.
- `hook` (root, lead) on every update without `agent`. It replaces the shared
  guard hook and leaves the agent and pasta alone.
- `qargi` (root, lead) with `--qargi-tree FILE`, even without `agent`.
- `inputs` (root, lead): the step of `--write` without the lock. The lock and
  the stamp stay as they are. A new lock file could let a second start take a
  lock while an earlier one holds the old.
- `check` (lead) and `start` (rule): the steps of `--write`.
- With `--collector`, the steps of
  [The exchange units](#the-exchange-units) and of
  [The mailbox units](#the-mailbox-units) after them, and nothing else. What the
  next paragraph says of the commands is about the steps above.

No printed step writes into the workspace or below the lead's state folder. No
command runs as the workload user, and every path a command names lies in the
sandbox inputs, in the agents folder or in `OUT`, or is the pasta path or
`/dev/null`. There is no `prepare`, no stamp and no sign-in: this mode prints no
sign-in and no renewal step, because the lead's config folder lies below its
state folder. It prints no recording step either: the project's recording
folder, its switch and the age rule stay as the first `STEPS` left them. A new login comes only through `renew-sign-in` and `renew-swap` of
the first `STEPS`, then `renew-end-old`, which the kit only prints, and
`end-login` and `remove-login` of the first `STEPS` still come after the lead's
last run.

After the steps, for another client version, root runs
`/usr/lib/ataniq-devlaunch/ataniqd-devlaunch admin define --project NAME`, and
it must print `updated`. The next start card shows the new build. Otherwise no
define is needed: define compares the provider, the version and the permission
mode, and the planner rereads root's file at each start card and shows its
digest. Every start still needs an open window, its own start card and the seat
decision.

### Plain git inside the sandbox

The lead uses the tree's git as it is. Three places of its `.git` are read-only:
`config`, `hooks` and `info`. A git that wants to write its configuration cannot, and
most commands do more than that one write. Measured in a sandbox of this form:

| Command | What it does there |
|---|---|
| `fetch`, `commit`, `worktree`, `stash` | they work |
| `branch -d`, `branch -D` | delete the branch, and print an error about the configuration beside it |
| `branch -m` | renames the branch, and exits 128 |
| `remote add`, `config` | fail, and change nothing |
| `checkout -b X origin/Y` | makes the branch, but stores no tracking |
| a push to the mirror, with `-u` or without | is refused: the mirror is read-only |
| `push -u` where the push itself is allowed | pushes, but stores no tracking |

So a lead must judge such a command by its effect, not by its exit code alone: look at
the branches after it with `git branch` or `git rev-parse`. A second try of a rename that
worked fails for another reason and misleads. Where a tracking branch is missing, name
the remote and the branch in the command. A tool that stops at the first exit code that
is not 0 needs the same care.

The kit's fixed paragraph says nothing of this. An owner can put these words in the
task text of a lead (`--task`):

> Git in your work tree cannot write its configuration. Judge a git command by its
> effect, not by its exit code alone: `git branch -m` renames the branch and still exits
> 128, and `git branch -d` deletes it and prints an error. `git config` and
> `git remote add` fail, and no branch gets a tracking branch, so name the remote and the
> branch each time. You cannot push: commit, and say in your handoff note which branch
> is ready.

One rule for a tool of the lead's that keeps locks in its records folder. Such a lock
often names a process id, and an id means something only in its own pid namespace. The
sandbox has one of its own. So run the tool against that folder from one pid namespace
at a time: while the lead runs, nothing outside runs it there, or each side may take the
other's lock for one that is left over. Reading it is harmless.

### The exchange units

The coordinating lead collects a managed lead's commits with `ataniq-intake
fetch`. The lead's tree is served to it by a socket of the project's own, so the
collecting account needs no right on the workspace. That account is the one that
the coordinating lead already works under. The socket hands out more than the
commits, but only of that one repository and only to the collecting account: also
`refs/stash` and any object whose id the asker knows, for example a file that was
staged and never committed. With `--collector NAME` the kit renders that socket's
two unit files into `OUT` and prints the five steps that install them, switch the
socket on, check it and take it away. A sixth, `exchange-go`, prints only for a
template that binds [the Go folders of the machine](#the-go-folders-of-the-machine).

- `ataniq-dev-exchange-PROJECT.socket`: the socket
  `/run/ataniq-devlaunch-exchange/PROJECT/lead.sock`, of `NAME` with the group
  `root` and mode 0600, in a folder of root's with mode 0755. Only `NAME` and root
  can open it. systemd starts one service instance for each connection, two at a
  time at most, and removes the socket file when the socket stops.
- `ataniq-dev-exchange-PROJECT@.service`: one instance, as the project's workload
  account, with the connection as its input and output. It starts bubblewrap with
  the serve view of
  [`canary-intake.json`](../canary/templates/canary-intake.json), and in it the
  installed `ataniq-intake serve`, which checks the view and then starts
  `git-upload-pack`.

Neither name starts with `ataniq-m2-`, the prefix of the managed units: the listing
of a renewal and the deploy kit's guard look for that prefix and must not take a
collection for a running lead.

What the view holds: `/usr` read-only with the links `/bin`, `/lib` and `/lib64`, a
small `/dev`, and the lead's tree read-only at `/ataniq/clone/PROJECT`. What it does
not hold: `/proc`, `/etc`, `/run`, a home folder, the lead's config folder with a
login in it, its mailbox, the mirror and anything else of the workspace, any other
project, a network and any variable of the environment but `PWD`.

The service has a second layer below its `ExecStart`, between two comment lines: the
sandbox that systemd makes around bubblewrap. It hides the workspace but for the tree,
gives the instance no network, and bounds its memory, its processes and its time.
`RuntimeMaxSec=660` is needed and not a detail: a `git-upload-pack` that waits on a
FIFO that the lead put into its tree does not see that its connection was closed, and
while the socket is on only this limit ends it.

Nobody loosens a line of the second layer by hand on the host. systemd does not
refuse a line that it does not know or that stands in the wrong section: it ignores
the line and starts the unit without it. The `systemd-analyze verify` of
`exchange-units` shows such a line. Then do `exchange-off`, and correct it by a
reviewed change of the kit.

The instance needs no network at all (`PrivateNetwork=yes`), so it gets no part of
the managed leads' network limit, `provider-only/2`.

`exchange-units` and `exchange-policy` install their copies with mode 0600, compare the
SHA-256 and only then give them mode 0644: `install` follows a link that was swapped in after the kit's
check, and a copy with mode 0644 would show a file of root's to every account.

The steps, in the order they print, after all others:

1. `exchange-units` (root, lead): installs the two files into `/etc/systemd/system`,
   as root's, and prints the `sha256sum` of the installed copies. The text of the step
   holds the two values that the kit computed of the files it rendered. If a value
   differs, type no further command of this step, do `exchange-off`, which removes both
   installed copies, and report: the socket may still be on from an earlier run.
   Otherwise they get mode 0644, and `systemd-analyze verify` reads them. It must print
   nothing: its exit status is 0 even for a key that systemd ignores, so the output
   counts. On any line the step stops and `exchange-off` comes next. Only then comes the
   reload of the unit manager. The step starts nothing.
2. `exchange-go` (root, lead): only for a template that binds the Go folder. It makes the
   Go root and the module folder that the verify view of such a template needs, or
   replaces them: see
   [The Go folders of the machine](#the-go-folders-of-the-machine).
3. `exchange-policy` (root, owner): the owner installs the project's policy and
   template as `/etc/ataniq-devlaunch/exchange/PROJECT.policy.json` and
   `PROJECT.intake.json`, as root's. They come from the lead's checkout, so the
   owner first compares the two SHA-256 that the kit printed with the files at
   `develop`, and after the install the `sha256sum` of the copies with the same two
   values in the text. If a value differs, both installed copies are removed and the
   step stops. Otherwise they get mode 0644. No agent types it but the lead: see
   [What the lead may type on the scratch machine](#what-the-lead-may-type-on-the-scratch-machine).
4. `exchange-on` (root, lead): enables and starts the socket unit. It starts no lead
   and no service instance. The socket stays on between collections, as long as the
   workspace exists.
5. `exchange-check` (root, lead): the state of the socket unit, the owner, group, mode
   and type of the socket file, and one try to connect as the project's holder account
   and one as the workload account. Each try must print
   `ataniq-intake connect: refused: connect` and end with status 1. A socket that is
   off gives the same line, so the state comes first. Then the same line runs as the
   collecting account. It must print one line with a whole number, the size in bytes of
   the lead's object store, and end with status 0. This is the only command of the step
   that shows that the service itself works: it runs all checks of the serving side and
   returns only that size, so it shows nothing of the workspace, and it is printed for a
   stand-in and for a Claude lead alike. The line `ataniq-intake connect: refused: CODE`
   with any code, or anything else, means `exchange-off`, stop and report. For a
   stand-in the step then also lists the view: `/`, `/ataniq` and `/ataniq/clone`, and a
   try to list `/proc`, which must fail.
6. `exchange-off` (root, lead): the removal: stops and disables the socket unit, stops
   every service instance of the project, removes the two files and reloads the unit
   manager. It comes before the workspace is removed, and whenever a SHA-256 of
   `exchange-units` differed, its `systemd-analyze` printed a line or `exchange-check`
   did not pass. Type every command, also when an earlier one says that the unit is
   not loaded or that its file does not exist, because the files may be gone already. It
   ends every collection that still runs, and it does so before the files go: an
   instance whose unit file is gone may lose its time limit. The policy and the template
   stay installed. The last command, `systemctl is-active`, must not print `active`:
   `inactive` or `unknown` is right. If it prints `active`, stop and report.

`exchange-check` shows the view only for a stand-in workspace. A Claude lead's holds a
login, and a workspace that holds a login is looked at by no one. The kit then prints
no listing, with `--write` or `--update`, and the step says why.

`--write` refuses a lead that has its stamp (`provisioned`), with these options too. So
a stand-in that has its stamp gets no exchange steps and no mail steps from the kit:
use a new project for it. For a Claude lead that has its stamp, `--update` prints the exchange steps and the
mail steps after its own. They may be typed on their own while the lead runs, and then only these:
they change no file of the lead, stop none of its units and need nothing that comes
with its end. The other steps of an update wait until the lead has ended.

Nobody has tried the two units on a host yet.

### The mailbox units

The other direction: the coordinating lead puts a text into a managed lead's mailbox
with `ataniq-intake deliver`, and the lead reads it as a file of `/ataniq/mailbox`. What
the files are, their kinds, their limits and every word of a refusal are in
[The mailbox of a managed lead](../../docs/lead-mailbox.md). `--collector` renders the
two units for it too, without an option of its own, and prints four more steps after
the exchange's. They are a second socket beside the exchange's and share nothing with
it but the account that may open it.

- `ataniq-dev-mail-PROJECT.socket`: the socket
  `/run/ataniq-devlaunch-mail/PROJECT/lead.sock`, of `NAME` with the group `root` and
  mode 0600, in a folder of root's with mode 0755. Only `NAME` and root can open it.
  systemd starts one service instance for each connection, two at a time at most, and
  removes the socket file when the socket stops.
- `ataniq-dev-mail-PROJECT@.service`: one instance, as the project's workload account,
  with the connection as its input and output. It starts bubblewrap, and in it the
  installed `ataniq-intake mail-serve`, which checks its view, reads one text, checks
  it and writes one new file.

This name does not start with `ataniq-m2-` either, for the reason that the exchange has.

What the view holds: `/usr` read-only with the links `/bin`, `/lib` and `/lib64`, a small
`/dev`, and one folder of the workspace, `state/mailbox/lead`, at
`/ataniq/mail-in/PROJECT`. That folder is the only thing the service can write. What the
view does not hold: `/proc`, `/etc`, `/run`, a home folder, the lead's tree, its config
folder with a login in it, the mirror and anything else of the workspace, any other
project, a network and any variable of the environment but `PWD`. So the service writes
one folder below the state folder and reads no login.

The service has the second layer of the exchange's too, between the same two comment
lines. It hides the workspace but for the mailbox folder, which stays writable for this
one unit, gives the instance no network, and bounds its memory, its processes and its
time. The service itself gives a caller at most 20 seconds, but it cannot end a write
that hangs in the file system: `RuntimeMaxSec=60` does. Nobody loosens a line of this
layer by hand on the host either.

The steps, in the order they print, after `exchange-off`:

1. `mail-units` (root, lead): installs the two files into `/etc/systemd/system` in the
   way of `exchange-units`: mode 0600, the `sha256sum` against the two values in the
   text, mode 0644, a `systemd-analyze verify` that must print nothing, and only then
   the reload. The installed `ataniq-intake` must know `mail-serve`, so a deploy comes
   first. On a value that differs or any line of `systemd-analyze` the step stops and
   `mail-off` comes next. The step starts nothing.
2. `mail-on` (root, lead): enables and starts the socket unit. It starts no lead and no
   service instance.
3. `mail-check` (root, lead): the state of the socket unit and the owner, group, mode
   and type of the socket file. Then one try as the project's holder account and one as
   the workload account: each must print `refused connect` and end with status 1. A
   socket that is off gives the same line, so the state comes first. Then one delivery
   as the collecting account: a fixed letter, `This is a test of the mailbox. Nothing is
   asked of you.` It must print `delivered NUMBER` and end with status 0. This is the
   only command of the step that shows that the service itself works. The letter stays in
   the mailbox, where the lead may read it. Its nonce is made of the project's name and
   the letter, so the step typed again prints the same number and makes no second file.
   For a stand-in the step then also lists the view: `/`, `/ataniq` and
   `/ataniq/mail-in`, and a try to list `/proc`, which must fail. Anything else means
   `mail-off`, stop and report.
4. `mail-off` (root, lead): the removal, with the six commands of `exchange-off` for the
   two units of the mailbox. It comes before the workspace is removed, and whenever
   `mail-units` or `mail-check` did not pass. Type every command, also when an earlier one
   says that the unit is not loaded or that its file does not exist. It ends a delivery
   that still runs. That one is there as a whole or not at all, and the same command
   again tells which. The step removes no file of the mailbox. The last command must not
   print `active`.

`mail-check` lists the view only for a stand-in workspace, as `exchange-check` does. The
four steps may be typed on their own while the lead runs, like the exchange's.

`mail-check` delivers from two files that the kit writes into `OUT`, `mail-letter.txt` and
`mail-markers.json`. The second is the list that `deliver` needs for a letter: the
`markers_hex` of the `--exchange-policy`, or one harmless sample marker when the policy
names none, and the step says which. Use a list of real markers for a real letter or
log. `deliver` takes only a file of the account that calls it, so when another account
than `NAME` ran the kit, `NAME` makes the two files anew in a folder of its own, as the
step says.

The mailbox holds at most 200 files, and no step of the kit empties it: the rule for that
is in [the mailbox guide](../../docs/lead-mailbox.md#the-files).

Nobody has tried these two units on a host yet.

### The Go folders of the machine

The gates of this repository build Go code inside the intake's verify view. So the
template [`ataniq-intake.json`](../exchange/README.md#the-template-that-verifies-this-repository)
binds two folders of root's into that view, read-only:

- `/usr/lib/ataniq-devlaunch-go`: the whole Go root that `.go-version` pins;
- `/var/lib/ataniq-devlaunch-exchange/modcache`: the modules of `go.sum`.

The step `exchange-go` makes both, or replaces them. The kit prints it after
`exchange-units` and before `exchange-policy`, and only when the file of
`--exchange-template` binds the first folder read-only at its own path. For any other
template the output is what it was. The version in its text is that of the checkout's
`.go-version` when the kit ran.

The step asks for 2 GiB of free space on the file systems of `/usr/lib`, of `/var/lib`
and of `OUT`. It uses about 1.2 GiB while it runs and leaves about 600 MiB. Its twelve
commands, `VERSION` being the pinned version:

| Command | Who | What it does | What it must print |
|---|---|---|---|
| 1 | the collecting account | reads the free space | `space: enough` |
| 2 | the collecting account | makes the new folder `OUT/exchange-go` with a copy of the files that bootstrap needs | `the download folder is ready` |
| 3 | the collecting account | the checkout's bootstrap, over the network, into that folder | last line `go version goVERSION linux/amd64` |
| 4 | the collecting account | takes the Go root out of the download | `the Go root is ready` |
| 5 | root | removes the `.new` folders of an earlier try | nothing |
| 6 | root | makes `/var/lib/ataniq-devlaunch-exchange` | nothing |
| 7 | root | copies both trees into new folders beside the final places | `the two copies are made` |
| 8 | root | checks the copies | the four lines below |
| 9 | root | gives the copies their names and keeps older folders as `.old` | `the two folders are in place` |
| 10 | root | the check of command 8 at the final places | the four lines below |
| 11 | root | removes the `.old` folders | nothing |
| 12 | the collecting account | removes the download folder | nothing |

Commands 1 to 4 and 12 refuse any other account, root too: each then prints nothing,
changes nothing and ends with a status that is not 0. The collecting account must be the
account that ran the kit, because `OUT` has mode 0700, and it must be able to read the
checkout.

The four lines of a good check are these, in this order:

```
the two folders hold only files and folders of root
go version goVERSION linux/amd64
every module of go.sum is there
all modules verified
```

When a command prints anything else, stop: type no further command, start no verify and
report. The text of the step says how root goes back when command 9 or 10 stops.
That way back holds only when command 9 was typed in the same try.

- **The download** runs without root, in a folder of its own, so the checkout keeps its
  own `build/go-toolchain` record. Go holds a toolchain that it downloads to its checksum
  database, and the modules to `go.sum`. When the host's own Go is the pinned version
  already, bootstrap downloads none, and command 4 copies the root of the host's Go, with
  files in the place of links.
- **The copy.** The collecting account can change its folder while root copies, also into
  a link to a file of root's. So root opens no path in that folder: a `tar` that runs as
  the collecting account reads it, and root's `tar` writes what comes. What that account
  cannot read never gets into a copy. Until both copies are found to hold nothing but
  files and folders of root, without a link, a special file, a set-id bit or a write right
  of anyone else, only root can enter them. Root takes at most 1 GiB for each.
- **The check.** Root looks at owners, types and modes only. The copied Go runs as the
  collecting account, never as root, offline and with `go.mod` and `go.sum` of the
  checkout, first `go version`, then `go mod download` and `go mod verify`. The second is
  needed because `go mod verify` says nothing of a module that is missing and does not
  compare with `go.sum`.
- **What the check does not show:** that the collecting account handed over an unchanged
  Go. Only its own bootstrap held the toolchain to the checksum database. A changed Go
  would run as that account in these checks, and in the verify view of every account that
  verifies with the two folders. There it could make a gate pass. The folders serve every
  project of this machine. So every account that verifies with them must be one that the
  owner trusts as much as the account that brought the Go.
- **Folders that are there already:** type command 10 alone. When it prints its four
  lines, they are the right version and nothing else is needed. After a change of
  `.go-version` or `go.sum` it stops. Typed alone, as this first look, it has then removed
  and renamed nothing, and there is no way back to take: do the whole step, from a new
  `OUT`, while no `ataniq-intake verify` runs. Command 9 stops when a `.old` folder of an
  earlier run is still there. Then type command 10, and command 11 only after its four
  lines, and begin again with command 9.
- **No gate runs here.** The step does not try the two gates of the policy, and the kit
  prints no step that does: see
  [the first verify on a machine](../exchange/README.md#the-first-verify-on-a-machine).
- **The removal.** The two folders belong to the machine and not to one project, so
  neither `exchange-off` nor the remove kit takes them away. When no project of the
  machine uses such a template any more and no verify runs, root removes them with
  `rm -r -- /usr/lib/ataniq-devlaunch-go /var/lib/ataniq-devlaunch-exchange/modcache`
  and then `rmdir -- /var/lib/ataniq-devlaunch-exchange`.

Nobody has tried this step on a host yet.

### Refusals and exit codes

A refusal prints `refused: CODE DETAIL`. Only the archive check can refuse
after making `OUT`. It leaves the copy there and prints no steps.

- `root`: the user id is 0, or cannot be told, or (with `--write`) the group
  id cannot be told;
- `names`: `dev.names` is missing a name, holds one twice or in a form the kit
  refuses, its `MODE` is not `devlaunch`, or the agents folder is the dev
  executable folder or lies below or above it;
- `usage`: wrong arguments or a missing required one;
- `projects`: a rule of the projects file, or the project twice in it;
- `project`: the project's name, or the project is not in the file, or the
  name is `capture`, the name of the capture switch folder;
- `capture`: `--capture-disposable` is not the `--project` value, is given
  with `--update` or for the stand-in, the checkout's `AGENTS.md` does not
  hold the agent rule on recordings, or the kit runs as the project's holder
  or workload account;
- `exchange`: a rule of `--collector`, of `--exchange-policy` or of
  `--exchange-template`, a policy whose list `markers_hex` is out of form, or the template binds the Go folder and the checkout's
  `.go-version` is not one released version;
- `tree-exclude`: a rule of the `--tree-exclude` file;
- `qargi-tree` for a rule of the archive or its path, the option with the
  stand-in, `none` on a first write, or an update without the option over
  a lead that has a tree. The refusal never quotes a name from the tar.
- `memory`: a rule of `--memory-dir`, of `--memory-list`, of the list or of a
  file it names, or the options are given with `--update` or for the stand-in;
- `workspace`, `upstream`, `branch`, `provider-host`, `revision`, `tool`,
  `standin`, `agent`, `model`, `task` and `budget`: the rule of that argument or
  file;
- `agent-file`: the rule of that argument, or the file could not be read or is
  not the pinned executable;
- `settings`: `--settings` is not `test` or `work`, or is given for the stand-in; or
  `--update` without it, when the installed `lead.json` names the work settings, or
  settings of neither kind;
- `pack`: the pack's `managed-settings.json`, or `work/managed-settings.json` with
  `--settings work`, or `guard-hook` in the checkout is
  missing, is a link or is empty, holds a byte that is not printable ASCII or
  LF, does not end in exactly one LF, or does not have the SHA-256 that
  `agent-kit-self-test/golden-claude/SHA256SUMS` holds for it, with the option
  `agent-kit-self-test/golden-claude-work/SHA256SUMS`. With `--update` also: the
  sums of the other kind hold no SHA-256 of its settings;
- `out`: `OUT` is not an absolute clean path that does not exist, in an
  existing folder, outside the checkout, or its physical path holds a blank or
  a byte that is not printable ASCII;
- `production-host`: a production marker of `internal/hostlayout` is present
  (the first is named), the same list as the deploy kit's helper;
- `no-dev-config` and `no-dev-libdir`: the dev configuration or executable
  folder is missing: the deploy kit's one-time steps come first;
- `no-probe`: the probe is not a regular file in the dev executable folder;
- `provisioned`: `--write` for a lead that has its stamp; removing it is root's
  deliberate act, and `--update` serves such a lead;
- `agent` with `--update`: the agent is not `claude`;
- `start`: `--start` is not `fresh` or `continue`;
- `not-provisioned`: `--update` for a lead without its stamp;
- `stamp`: the stamp is a link or not an empty regular file, or it is not
  root's with one link and mode 0644 or stricter, or has a setuid, setgid or
  sticky bit;
- `installed`: the installed `lead.json` changed during the read, is missing, a link or not readable, is
  not in the form this kit writes, names another project, layout role or
  workspace, or is not a Claude lead's;
- `sample`: the sample write's `ROOT` is `/`, is not a folder at its physical
  path or holds no `.devlaunch-agent-kit-sample`, or `OUT` is not below it.

Exit codes:

- 0: done; the self-test: all its checks passed;
- 1: the self-test failed (`FAIL CASE: WHY`), or a write failed after `OUT` was
  made (`failed: DETAIL`; `OUT` is kept as evidence);
- 2: refused, or usage.

The targeted check of the kit is `sh scripts/go-tool.sh test ./tests/ -run
DevLaunchAgentKit` after doctor, with the golden's own tests in
`internal/managedprovision` and `internal/leadholder/sandboxstart` (`-run
TestAgentKitGolden`) holding it to the code that reads root's file on the host, and
`./packs/claude/ -run Settings` for the two settings files. `-run TestAgentKit` in
`internal/leadholder/sandboxstart` also holds the two profile digests of the work
settings.
