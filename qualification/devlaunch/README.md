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
shared ones no tag, the seat no tag, `CGO_ENABLED=0` and `-trimpath`), copies
the eight executables and their manifest into the lead's stage folder
`~/.cache/ataniq-devlaunch/stage` on `HOST`, runs the helper's `install`,
judges its reply (the smoke check), empties the stage and prints the commit,
`HOST`, the eight hashes and what is now pinned. A seat that is tagged,
dynamic or built without `-trimpath` is refused `build-info ataniq-seat`.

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
  daemon and the seat (`ataniq-dev-seat.service`); ACTION is `restarted`,
  `would-restart` (self-test only), `not-active` or `not-installed`;
- `startline ataniq-dev-launcher.service ok|missing|not-restarted`;
- `install: ok`;
- `refused: CODE DETAIL`, exit 2: nothing was renamed into place;
- `failed: DETAIL`, exit 1: after a rename.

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
- `waiver`: `set-builds` failed, timed out or printed nothing, its output
  changed more than it may (`waiver changed`), or the epoch is the largest
  (`waiver epoch-max`);
- `busy`: another deploy holds the helper's lock;
- `usage`: wrong arguments;
- `self-test-as-root`: the self-test is run as root.

## Teardown

In addition to the dev launch mode's own teardown, the owner removes:

- the sudo rule: `rm /etc/sudoers.d/ataniq-devlaunch-deploy`;
- the helper, which goes with `/usr/lib/ataniq-devlaunch`;
- the lead's stage folder `~/.cache/ataniq-devlaunch` and the lead's account.
