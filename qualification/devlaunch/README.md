# The dev launch deploy kit

This kit puts the dev launch binaries of one commit on the scratch machine,
the throwaway machine of the dev launch mode, and keeps the two files that pin
them up to date. It has two files:

- `deploy.sh`, run by the lead from a checkout on the dev host: it builds the
  binaries of a commit and copies them to the scratch machine named `HOST`;
- `deploy-root.sh`, the root helper the owner installs once on the scratch
  machine as `/usr/lib/ataniq-devlaunch/ataniq-devlaunch-deploy` and names in
  his sudo rule there: it checks the machine, installs the binaries, rewrites
  the pins and restarts the dev units that were already running.

The kit also installs the release `ataniq-seat`, built from the deployed
commit by the static recipe of `deploy/authority-host/DEPLOY.md`
(`CGO_ENABLED=0`, `-trimpath`, no tag), into the dev executable folder
beside the other seven, so that the dev seat runs from the deployed commit
and a deploy never leaves it on an older build than the daemon whose gate it
talks to. The seat is pinned in the launcher's digests with the others and
is not in the waiver's `builds`. The kit try-restarts the dev seat's unit,
`ataniq-dev-seat.service`, only when that unit is already running.

What the kit does not do: it deploys no witness (the dev witness waits for
its own row) and no console. It configures nothing of the seat: no unit
file, account, origin, gate entry, pin, decision-guard folder or TLS front;
that is the dev seat's own setup. It runs no executable it installs. It
creates, enables or starts no unit: a stopped unit stays stopped. It never
installs a first waiver, never changes a member of the waiver but the six
hashes of `builds` and its epoch, and never touches the production pins file.
It never runs on a host that shows a production marker, and every start still
needs the seat decision.

A second kit, `prepare.sh`, renders the dev launch configuration files the
deploy kit does not write and prints the bring-up steps in order; its section
is [The configuration kit](#the-configuration-kit).

A third kit, `agent-kit.sh`, renders a managed lead's inputs file, its sources
and a copy of the stand-in agent and prints the root steps that provision that
lead; its section is [The agent kit](#the-agent-kit).

## Who runs what

- `deploy.sh --run HOST` is the lead's to run, on the scratch machine only,
  never on the authority host or the AI host. `HOST` is always an argument
  (an ssh name, `[user@]name`) and has no default; no host name is in the
  repository.
- Any other agent runs `deploy.sh` only with `--dry` or `--self-test`, and
  `deploy-root.sh` only with `--self-test`.
- The owner does the one-time setup below, installs and renews the dev
  waiver, and takes no step per deploy.

## The owner's one-time steps on the scratch machine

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
   ssh key and no other sudo right.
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
   helper (step 2) from the commit the lead deploys: `deploy.sh` checks the
   helper's hash against its own checkout's on every run. It compares it with
   the working tree's `deploy-root.sh`, not with the copy in `REV`: a
   `--rev` whose helper differs from the checkout's still deploys when the
   installed helper matches the working tree's. A change to the helper, such
   as the seat's, needs this reinstall before the next deploy: a new
   `deploy.sh` meets an old helper as `helper-mismatch`, before any build.

## After each deploy

Nothing is the owner's after a deploy (the owner's rulings of 2026-12-01). In
the same run, after it installs the binaries and before any restart, the
helper rewrites:

- the launcher's digests, `/etc/ataniq-devlaunch/launcher/digests`, with the
  eight installed hashes (the lines `sha256sum` prints, in the kit's order,
  the seat's last);
- only the six hashes of `builds` of the dev waiver (the seat is not one),
  `/etc/ataniq-devlaunch/waiver.json`, and its `activation_epoch`, raised by
  exactly one, so that the launcher's rollback rule (the same epoch with a new
  digest is refused) accepts the new waiver after an earlier start. It does
  this through `ataniqd activation set-builds` of the dev build, the daemon it
  has just copied. It runs that command as the lead's own user (`setpriv`
  with the sudo caller's user and group, no new privileges), never as root,
  and checks its output itself: the new file must be the old one with exactly
  the epoch value and the six hash values changed, the epoch the old one plus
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

- He installs the first one, as root, by hand, with the hashes the first
  deploy prints. Until then the helper says `pin waiver absent` and the
  summary carries the hashes for its `builds`.
- He renews it, and he changes any member but the six hashes of `builds`.
- A waiver or a digests file that breaks the reader's own rule (a symbolic
  link, a hard link, another owner, a mode looser than 0644, too large) is
  refused, not repaired.

## Running a deploy

```
deploy.sh --run HOST [--rev REV]
deploy.sh --dry [HOST] [--rev REV]
deploy.sh --self-test
```

`--run HOST` builds `REV` (default `HEAD`, resolved in this checkout) in a
temporary tree made by `git archive`: `make devlaunch-build`,
`make desk-build`, `make qualification-leadsandbox-build`, the untagged
hook (canary-build's hook line without its tag, into `build/hook/`) and the
release seat (the static recipe of `DEPLOY.md`, `CGO_ENABLED=0 sh
scripts/go-tool.sh build -trimpath`, into `build/seat/`). It does no git
write. It refuses before any copy when the preflight fails: the helper
on `HOST` must answer its own hash, equal to this checkout's
`deploy-root.sh`, and `check: ok`. It judges each executable's build
information (the four dev ones carry exactly the dev launch tag, the three
shared ones no tag, and the seat is judged as below), copies
the eight executables and their manifest into the lead's stage folder
`~/.cache/ataniq-devlaunch/stage` on `HOST`, runs the helper's `install`,
judges its reply (the smoke check), empties the stage and prints the commit,
`HOST`, the eight hashes and what is now pinned. The smoke check holds that
the action of each unit line follows from its state before: a unit that was
`active` was `restarted`, and one that was `inactive` or `failed` was
`not-active` or `not-installed`; a line whose action does not follow is a
smoke failure.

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

### Exit codes

- 0: deployed, and the smoke check passed.
- 1: something was installed, and a later step or the smoke check failed
  (`smoke: DETAIL`, or the helper's `failed: DETAIL`).
- 2: refused before any install (`refused: CODE DETAIL`), or usage.

A signal ends `deploy.sh` with 2 before its install step and with 1 from it
on, and the helper with 2 before its first rename and with 1 from it on.

`deploy.sh`'s own refusal codes are `root`, `host`, `rev`, `not-prepared`
(`HOST` did not run the helper: no helper, no sudo rule, or ssh failing),
`helper-mismatch`, `build`, `build-info` and `stage`; a refusal of the helper
is printed as the helper wrote it.

## The helper's output

One item per line, exactly:

- `helper-sha256 HEX`: the sha256 of the helper's own file, first in every
  mode;
- `check: ok`;
- `installed NAME HEX`: eight lines, in order;
- `pin digests written`;
- `pin waiver written` or `pin waiver absent`;
- `unit UNIT BEFORE AFTER ACTION`: four lines, the home, the launcher, the
  daemon and the seat (`ataniq-dev-seat.service`); BEFORE and AFTER are the
  active states read by a state query that succeeded in full (before the
  first rename and after the restarts); ACTION is `restarted`,
  `would-restart` (self-test only), `not-active` or `not-installed`;
- `startline ataniq-dev-launcher.service ok|missing|not-restarted`;
- `install: ok`;
- `refused: CODE DETAIL`, exit 2: nothing was renamed into place;
- `failed: DETAIL`, exit 1: after a rename. One of them is
  `failed: unit-state UNIT the state query failed after the restarts` (or
  `the state query was incomplete after the restarts`): the helper reads each
  unit's state again after the restarts, and a state it cannot read then is a
  failure, not a missing unit. A state that is read but not settled is printed
  as read, and `deploy.sh` judges it.

The helper's refusal codes:

- `production-host`: a production marker of `internal/hostlayout` is present
  (the first one found is named);
- `no-dev-config`: `/etc/ataniq-devlaunch` or the digests' folder is missing;
- `no-dev-libdir`: `/usr/lib/ataniq-devlaunch` is missing;
- `unsafe-dir`: a dev folder or an ancestor is a symbolic link, not root's or
  writable by group or others;
- `unsafe-file`: the digests file or the waiver breaks the reader's rule;
- `not-sudo`: not run as root through sudo from a plain account;
- `stage`: the stage or a staged file is not as it must be;
- `manifest`: the manifest is not the eight lines `HEX  NAME` (a stage and
  manifest of an older kit's seven are refused too, `stage` or `manifest`);
- `build-info`: an executable does not carry the build information it must;
  the seat is judged by its Go build information section `.go.buildinfo`,
  found by the ELF section headers: the command `ataniq/cmd/ataniq-seat`,
  linux/amd64, `-buildmode=exe`, `CGO_ENABLED=0`, `-trimpath`, no tag;
- `waiver`: `set-builds` failed, timed out or printed nothing, its output
  changed more than it may (`waiver changed`), or the epoch is the largest
  (`waiver epoch-max`);
- `unit-state`: the state of one of the four units could not be read as
  systemd gives it, or the unit is changing state. The helper reads each
  unit's state with one query of `LoadState` and `ActiveState`, and judges its
  exit status and its output: a query that failed (`UNIT the state query
  failed`), or was cut short, or said a key twice or anything outside the
  states systemd defines (`UNIT the state query was incomplete`), is never
  taken for a unit that is not there. A state that is not settled refuses too
  (`UNIT is LOAD ACTIVE; deploy again when it has settled`): the settled
  states are `loaded active`, and any load state with `inactive` or
  `failed`, so `activating`, `deactivating`, `reloading`, `refreshing`,
  `maintenance`, and `active` of a unit that is not `loaded`, refuse. A unit
  systemd reports as not found is `not-installed`, not a refusal. The refusal
  comes before the first rename;
- `busy`: another deploy holds the helper's lock;
- `usage`: wrong arguments;
- `self-test-as-root`: the self-test is run as root.

## Teardown

In addition to the dev launch mode's own teardown, the owner removes:

- the sudo rule: `rm /etc/sudoers.d/ataniq-devlaunch-deploy`;
- the helper, which goes with `/usr/lib/ataniq-devlaunch`;
- the lead's stage folder `~/.cache/ataniq-devlaunch` and the lead's account.

## The configuration kit

`prepare.sh` is the dev configuration kit of the scratch machine. The deploy
kit above installs the executables and pins them; the install kit makes the
accounts, folders and units. The files below are written by neither, and each
needs a value that exists only at runtime: an identity the daemon or the home
prints, a number the accounts get, a key the witness has. From the line
`ataniqd identity export` prints and the lines `ataniq-home pins` prints (each
saved to a file) and an inputs file the lead writes, `prepare.sh` renders them
into a new folder, and prints the bring-up steps in order, each with who types
it. It takes every path, account and unit name from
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
(`devlaunch-agent-kit`). No managed lead can start after it: `run --managed`
still ends in `managed-not-ready`, the steps say to leave the daemon's unit and
its two sockets disabled until the managed run exists, and every start still
needs the seat decision.

### Modes and who runs each

```
prepare.sh --dry
prepare.sh --self-test
prepare.sh --self-test write ROOT OUT early|full|nolog
prepare.sh --write OUT --inputs FILE [--daemon-export FILE] [--home-pins FILE]
```

- `--write` is the lead's to run, on the scratch machine only, never on the
  authority host or the AI host. It writes only into a new folder `OUT` of its
  caller's.
- Any other agent runs the kit only with `--dry` and `--self-test`. `--dry`
  prints the steps with placeholders (`HOST`, `INST16`, `NN`, `NAME`, `OUT`,
  `INPUTS`, `EXPORT`, `PINS`, `HEX`, `DAEMON_UID`, `DAEMON_GROUP`) and the file
  table, reads only `dev.names` and runs no program but `id`. `--self-test`
  renders two sample sets of `prepare-self-test/` and compares every file with
  its golden, byte for byte, runs every case of `prepare-self-test/bad/`
  and prints `self-test: ok CASE` per check and `prepare.sh self-test: N checks
  passed`; it reads only the kit's own files, writes nothing and uses a fixed
  clock.
- `--self-test write ROOT OUT SET` is the write path itself over a sample tree:
  `ROOT` is a folder at its physical path that holds the sample's `etc/passwd`,
  `etc/group`, the dev folders and an empty file `.devlaunch-kit-sample`, and
  `OUT` lies below it. The tests use it; the Go tests of `./tests/` run `--write`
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
- `slot_witness`, `slot_authority`, `slot_store` (1 to 64 printable bytes
  without a blank) and `slot_epoch` (a canonical decimal of at least 1), all
  four required.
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
the export's authority must be the pins' `ledger_authority`. `INST16` is the
first sixteen hex digits of that authority.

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

`DAEMON_GROUP` is the name of the daemon account's primary group. The waiver
draft is unsigned and is the owner's to read, change and install: the kit never
installs it, and the production pins file `/etc/ataniq-devlaunch/production-pins`
is the owner's act as well. `SHA256SUMS` (in the form `sha256sum -c` takes, the
files in the table's order) and `STEPS` (the step lines the write printed) are
written beside them. `OUT` holds live identities and stays out of the
repository: the kit refuses an `OUT` that lies in its checkout, that exists, or
whose parent is not an existing folder.

### The steps

The steps print as `step ID (WHO): TEXT`. By the owner's rulings, the waiver,
the production pins file, seat pairing and teardown are the owner's, and so are
the dev witness's keys. On the scratch machine the lead types every other root
step of the bring-up (`root, lead`), each logged to the drafts, among them the
phases of `install.sh` with the dev names file, as the install kit's own
instruction line says.

| Step | Who | Text names |
|---|---|---|
| `one-time` | root, owner | the deploy kit's one-time steps, above |
| `deploy` | lead | `deploy.sh --run HOST` |
| `base` | root, lead | the install kit's `--phase base`, the plan read, `--confirm HEX`, `systemctl daemon-reload` |
| `daemon-init` | root, lead | `init` as the daemon account |
| `daemon-export` | root, lead | `identity export`, saved as `EXPORT` and as the home's copy |
| `instance` | root, lead | `--phase instance --instance INST16`, `--confirm`, `systemctl daemon-reload` |
| `write-home` | lead | `prepare.sh --write OUT --inputs INPUTS` |
| `home-config` | root, lead | `home-config.json` installed at the home's configuration path |
| `home-init` | root, lead | `identity-init`, then `pins`, as the home account |
| `witness` | owner | the dev witness's slot, epoch, public key, TLS pin and certificate |
| `write-witness` | lead | `--write` again with the witness inputs |
| `home-config-full` | root, lead | the full configuration installed, then `check` |
| `client-enroll` | root, lead | `client enroll` with the daemon's pin, uid and cgroup |
| `project` | root, lead | `--phase project --number NN`, once per project |
| `project-enroll` | root, lead | `project enroll` (seed, confirm and open in one session), once per project, and the slot-reclaim acknowledgement when it waits |
| `home-pins` | root, lead | `pins`, saved as `PINS` |
| `production-pins` | root, owner | the production pins file, at least one line: the owner's act |
| `write-full` | lead | `--write` with the export and the pins |
| `files` | root, lead | the instance and projects files into a root-only folder, their hashes compared, `--phase files` |
| `managed-config` | root, lead | `managed.json` installed |
| `seat-desk` | root, lead | `seat-pins`, `desks` and `desk.conf` installed |
| `waiver` | root, owner | the draft read, changed only by the owner, installed by him |
| `enable` | root, lead | the launcher's socket and the home's unit |
| `check` | root, lead | `activation check` and `activation show`, the two lines compared |
| `not-yet` | rule | the daemon's unit and its two sockets stay disabled until the managed run exists |
| `pair` | root, owner | seat pairing through the root admin socket: the owner's act |

The last line the steps print says that the workspace, the managed inputs, the
agent copy, the prepare mode and the stamp are not steps of this kit.

### Refusals and exit codes

A refusal prints `refused: CODE DETAIL` and exits 2 before anything was made:

- `root`: the user id is 0, or cannot be told;
- `names`: `dev.names` is missing a name, holds one twice or in a form the kit
  refuses, or its `MODE` is not `devlaunch`;
- `usage`: wrong arguments, or `--write` without `--inputs`;
- `inputs`: a rule of the inputs file above;
- `daemon-export` and `home-pins`: the saved output is not the form above;
- `mismatch`: the export and the pins are not one instance's;
- `production-host`: a production marker of `internal/hostlayout` is present
  (the first is named), the same list as the deploy kit's helper;
- `no-dev-config` and `no-dev-libdir`: the dev configuration or executable
  folder is missing: the deploy kit's one-time steps come first;
- `out`: `OUT` is not an absolute clean path that does not exist, in an
  existing folder, outside the checkout;
- `sample`: the sample write's `ROOT` is `/`, is not a folder at its physical
  path or holds no `.devlaunch-kit-sample`, or `OUT` is not below it.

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

## The agent kit

`agent-kit.sh` provisions the first managed lead of a project on the scratch
machine with the stand-in as its agent (N7 4.1, 4.3 and 4.4). For one project
it renders root's managed inputs file, its sources and a copy of the stand-in
into a new folder, and prints the root steps that put them in place, with the
workspace and the lead's clone before them and the prepare mode and the stamp
after. It runs none of those steps. It never runs as root, never runs `git`,
`runuser`, `install`, `chown`, the prepare mode, the stand-in, pasta or
bubblewrap, never starts, enables or reloads a unit, and runs no file of the
dev executable folder. It does not touch the deploy kit's root helper, the
deploy kit's executables or the dev executable folder: the agent's copy lives
below `/usr/lib/ataniq-devlaunch-agents`, outside `/usr/lib/ataniq-devlaunch`.
Every start still needs the seat decision.

It takes what it renders from the configuration kit's `projects` file, the
stand-in that `make canary-build` builds (`build/canary/ataniq-canary-standin`,
or the file `--standin` names), the arguments below and its own constants (the
runtime and its tested version, the never-mounted list `/home` and `/root`, the
guard hook, and the profile digest of the golden, which a test of
`internal/leadholder/sandboxstart` holds to what the holder computes). The
inputs file is a version 2 file that carries root's words for the start card
(owner ruling O-pk4): the provider `standin` with the stand-in's hash as its
build, the permission mode `none`, the class `stand-in`, the three launch rules
true, the sandbox profile `ataniq lead sandbox` at the profile's revision, the
egress label `pasta, stated by root, not checked` and the budget `stand-in: no
provider calls`. They are root's statement for the dev build, not checked
values; `--revision` sets the definition's revision.

### Modes and who runs each

```
agent-kit.sh --dry
agent-kit.sh --self-test
agent-kit.sh --self-test case DIR
agent-kit.sh --self-test write ROOT OUT
agent-kit.sh --write OUT --projects FILE --project NAME --upstream PATH --provider-host NAME [--branch NAME] [--revision N] [--pasta PATH] [--bwrap PATH] [--standin PATH]
```

- `--write` is the lead's to run, on the scratch machine only, never on the
  authority host or the AI host (owner ruling O4 (a)). It refuses a host that
  shows a production marker of `internal/hostlayout`, and one that lacks the
  dev folders or the probe. Any other agent runs the kit only with `--dry` and
  `--self-test`.
- `--dry` prints the steps with placeholders and the file table; it reads only
  `dev.names`, writes nothing and runs no program but `id`.
- `--self-test` judges the sample set of `agent-kit-self-test/`, renders it,
  compares every file with its golden byte for byte, and runs every case of
  `bad/`; it writes nothing. `--self-test case DIR` runs one case folder from
  anywhere. `--self-test write ROOT OUT` is the code of `--write` over a
  sample root, with the sample's arguments and the reserved provider host:
  `ROOT` must hold the regular file `.devlaunch-agent-kit-sample`, and `OUT`
  lies below it. The Go tests reach the write code only this way.
- With `--write`, in order and with nothing made before the last check passed:
  the arguments and the projects file are judged first (a refusal there reads
  nothing of the host); then `OUT`; then the host; then `OUT` is made (mode
  0700), the stand-in is copied into it (mode 0600) and hashed there, and the
  files, `SHA256SUMS` (in the form `sha256sum -c` takes, in the order of the
  table below) and `STEPS` are written, each mode 0600.

### The arguments

Each option at most once, each with a value; an unknown option or a missing
required one is `refused: usage`. A refusal names the option and the rule,
never the value. Every path the kit puts in a printed command or in the
inputs is an absolute clean path of letters, digits and `. _ + - /`.

- `--projects FILE`: the configuration kit's rendered `projects` file, at most
  8 KiB of printable ASCII and LF, every line ending in LF (no CR, no tab). A
  line is empty, a comment, or the seven members `project`, `holder`,
  `workload`, `workspace`, `memory`, `swap`, `tasks` in that order, one blank
  apart (the grammar of the launcher's reader). The kit takes the line whose
  `project=` is `--project`'s value; the workload user is the layout's prefix
  and two digits from 01 to 99, and its ids are canonical decimals from 1 to
  60999.
- `--project NAME`: 1 to 63 bytes of lower-case letters, digits and hyphens,
  starting with a letter, not ending with a hyphen.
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
  sends nothing to it; the start makes one name lookup of it. With `--write` a
  name equal to or ending in `.invalid`, `.test`, `.example` or `.localhost` is
  refused (`provider-host`); the goldens and the self-test keep one under
  `.invalid`.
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

### The files

Each file is rendered whole or not at all. In `OUT` each is mode 0600 and
`OUT` is mode 0700; the destinations, owners and modes below are those the
steps install them with. The kit installs none of them. `lead.json` is the
canonical form `managedprovision` writes and `sandboxstart` judges: one line,
version 2, the inner inputs with `canary` false, and the `card` member last.

| File | Destination | Owner, mode |
|---|---|---|
| `lead.json` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.json` | `root:root` 0644 |
| `managed-settings.json` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/managed-settings.json` | `root:root` 0644 |
| `instructions.md` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/instructions.md` | `root:root` 0644 |
| `git-identity.config` | `/etc/ataniq-devlaunch/sandbox-inputs/PROJECT/lead.d/git-identity/config` | `root:root` 0644 |
| `guard-hook` | `/usr/lib/ataniq-devlaunch-agents/qargi-standin/guard-hook` | `root:root` 0555 |
| `ataniq-canary-standin` | `/usr/lib/ataniq-devlaunch-agents/standin/ataniq-canary-standin` | `root:root` 0555 |

The steps also make, and the kit does not render: the folders of the sandbox
inputs (`PROJECT`, `lead.d`, `lead.d/git-identity` and the empty
`lead.d/skills`, `lead.d/assignment` and `lead.d/projection`), the agents
folder with `standin`, `qargi-standin` and `tools` (all `root:root` 0755),
`tools/pasta` (`root:root` 0555), the lock `lead.lock` (`root`, the workload
user's group, 0640, empty) and the stamp `lead.provisioned` (`root:root` 0644,
empty). `OUT` holds no secret but a copy of the stand-in, and it stays out of
the repository: the kit refuses an `OUT` that lies in its checkout, that
exists, or whose parent is not an existing folder. The inputs and their
sources are public on the host (N7 4.1).

### The steps

The steps print as `step ID (WHO): TEXT`, each command on its own line after
it. Who types the `root, lead` steps (owner ruling O4 (a)): on the scratch
machine they are the lead's, each logged; on every other host they are the
owner's hand, as root. The prepare mode is one of those steps: it runs as the
workload user, in the workspace, and outside those printed steps no agent runs
the prepare mode on a host. The stamp is the last write, only after the prepare
step exited 0, and a later re-provision starts by root removing it.

| Step | Who | Text names |
|---|---|---|
| `after` | rule | what comes first: the configuration kit's `project` and `files` steps, a deploy that installed the probe, `make canary-build` |
| `workspace` | root, lead | the workspace (mode 0700, the workload user's) and `state`, `run`, `state/mirrors`, `state/leads`, `state/leads/lead` |
| `mirror` | root, lead | `git clone --mirror` of `--upstream` as the workload user, then `remote remove origin` |
| `clone` | root, lead | the lead's clone of the mirror on `--branch`, its remote set to the mirror's place inside the sandbox |
| `agent` | root, lead | the agents folder, the stand-in, the guard hook and the pasta copy, root-owned and read-only |
| `inputs` | root, lead | the folders and sources of the sandbox inputs, the lock, and last `lead.json` |
| `check` | lead | the installed files' hashes against `OUT/SHA256SUMS`, and their owners and modes |
| `prepare` | root, lead | `ataniq-probe --managed-prepare --inputs INPUTS` as the workload user in the workspace; it must print one line and exit 0 |
| `stamp` | root, lead | the stamp `lead.provisioned` |
| `start` | rule | no step starts a unit, a holder or a lead; every start needs the seat decision |

The command that runs as the workload user starts with `runuser -u WORKLOAD --
env -i PATH=/usr/bin:/bin HOME=/nonexistent GIT_CONFIG_NOSYSTEM=1
GIT_CONFIG_GLOBAL=/dev/null sh -c 'umask 077 && cd -- "$0" && exec "$@"'
WORKSPACE`; the prepare step's words after it are the four lines of
`internal/managedprovision/testdata/prepare-argv.golden`.

### Refusals and exit codes

A refusal prints `refused: CODE DETAIL` before anything was made:

- `root`: the user id is 0, or cannot be told;
- `names`: `dev.names` is missing a name, holds one twice or in a form the kit
  refuses, its `MODE` is not `devlaunch`, or the agents folder is the dev
  executable folder or lies below or above it;
- `usage`: wrong arguments or a missing required one;
- `projects`: a rule of the projects file, or the project twice in it;
- `project`: the project's name, or the project is not in the file;
- `workspace`, `upstream`, `branch`, `provider-host`, `revision`, `tool` and
  `standin`: the rule of that argument or file;
- `out`: `OUT` is not an absolute clean path that does not exist, in an
  existing folder, outside the checkout;
- `production-host`: a production marker of `internal/hostlayout` is present
  (the first is named), the same list as the deploy kit's helper;
- `no-dev-config` and `no-dev-libdir`: the dev configuration or executable
  folder is missing: the deploy kit's one-time steps come first;
- `no-probe`: the probe is not a regular file in the dev executable folder;
- `provisioned`: the lead has its stamp; removing it is root's deliberate act;
- `sample`: the sample write's `ROOT` is `/`, is not a folder at its physical
  path or holds no `.devlaunch-agent-kit-sample`, or `OUT` is not below it.

Exit codes:

- 0: done; the self-test: all its checks passed;
- 1: the self-test failed (`FAIL CASE: WHY`), or a write failed after `OUT` was
  made (`failed: DETAIL`; `OUT` is kept as evidence);
- 2: refused before anything was made, or usage.

The targeted check of the kit is `sh scripts/go-tool.sh test ./tests/ -run
DevLaunchAgentKit` after doctor, with the golden's own tests in
`internal/managedprovision` and `internal/leadholder/sandboxstart` (`-run
TestAgentKitGolden`) holding it to the code that reads root's file on the host.
