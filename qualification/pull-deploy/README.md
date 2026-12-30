# The pull qualification

`qualify.sh` is the owner's qualification of the authority host's pull. It runs
once, on a throwaway scratch machine with the authority host's kernel and
systemd, and proves on a real kernel what the tests can only feed fakes: the
kernel query of `ah-switch netproof`, the gate and the address filters of the
fetch unit that `ah-fetch` starts, and one whole pull through `ah-fetch` to a
healthy switch. The pull is done only when this run has passed.

**`--run` is the owner's alone.** It needs root, a terminal and a throwaway
machine with systemd 257 or newer, and refuses otherwise. It makes transient
units, a slice, a user, a network link with two addresses, an sshd, folders
and, with the authority host's bootstrap, the authority host's layout, and
switches that machine to a test release. On exit the script removes what it
made and keeps the results folder (see [Cleanup](#cleanup)). Never run it on
the authority host: it refuses when the authority host's layout is there. An
agent runs `qualify.sh` only with `--dry` or `--self-test`, never with `--run`.
No test, no Makefile target and no CI job runs `--run`.

```
qualify.sh --run --bins DIR --src DIR [--results DIR]
qualify.sh --dry [--bins DIR] [--src DIR] [--results DIR]
qualify.sh --self-test
```

- `--dry` prints every step of `--run` with its exact command and its check,
  and starts nothing: it runs no program and reads and writes no file. What
  only a run knows (the run's time stamp, a key) is printed as a name in
  capitals: `RUNID`, `KEY-OF-FILE`.
- `--self-test` computes and prints the units, commands and files the steps
  use, among them the helper's own unit line, and the run's tally and verdict
  of 5a on sample results, and runs nothing.
- `--bins DIR` holds the static `ah-switch`, `ah-noaicheck` and `ah-release`
  of the commit under test. `--src DIR` is a copy of `deploy/authority-host`
  of the same commit: its `share/ah-fetch` is the helper the run installs and
  runs, its `bootstrap/host-bootstrap.sh` makes the authority host's layout,
  and its `share/` lists go into the test release. `--results DIR` is a new
  folder for the evidence, `/root/pull-qualification/RUNID` by default; it is
  kept.

## What it proves

Each check prints `PASS` or `FAIL` and writes its evidence into the results
folder. `summary.txt` holds every line, `commands.log` every command with its
exit status. A check whose setup fails before its judge runs (a unit that does
not start, a slice that is not made, a step that stops early, a setup that
fails) is a `FAIL` with its reason, `not judged: ...`, never a skip. The run
ends with a tally: it counts the checks that reported against the 16 planned
ones (1a to 5c) and fails, `FAIL tally: ...` naming each check not reported,
reported twice or not planned, unless each reported `PASS` or `FAIL` exactly
once. ssh, sftp and sshd end each line they log with a carriage return and a
line feed: every check strips the carriage returns before it matches their
output. The helper's own check of its sandbox does not strip them: its
whole-line match allows one control byte at the end of the line, so only ssh's
own line is a refusal.

Before a check uses the helper's unit, the script waits, as the helper does,
until systemd's own record of the unit (`systemctl show -p ActiveState -p
SubState -p ExecStartPre`) gives `ActiveState=active`, `SubState=running` and
one `ExecStartPre=` record, the unit's own check, ending `code=exited ;
status=0 }`: systemd starts the gate only after that check exited 0. The unit
has no privileged step to write a marker: a step with `+` runs in the unit's
own mount namespace, where `/var` and `/run` are read-only and empty. The
record is kept as `unit-NAME.show` beside the unit's output `unit-NAME.out`.

| Check | What | PASS when |
| --- | --- | --- |
| 1a | The bpf query layout | systemd records the unit's own check as exited with status 0 and the unit as active and running, and `ah-switch netproof UNIT --allow 192.0.2.10` on that unit, made with the helper's own properties (its own check and its gate included), exits 0 and names at least one program per direction; netproof accepts only cgroup_skb programs |
| 1b | Not as another user | the same, run as the nobody user with `setpriv`, exits 2: `netproof runs only as root` |
| 1c | The kernel refuses without a capability | the same, as root with every capability dropped (`setpriv --inh-caps=-all --bounding-set=-all`), exits 1 with `EPERM`: the query reached the kernel, which refused it |
| 2a | No filter | a unit without `IPAddress` lines is refused (`IPAddressDeny is ...`) |
| 2b | Accounting is not a filter | a unit with `IPAccounting=yes` only is refused (`IPAccounting is yes`) |
| 2c | A parent slice's list | a unit under a slice with its own `IPAddressAllow` is refused (`the parent slice ... sets IPAddressAllow`) |
| 2d | An interface filter | a unit with `RestrictNetworkInterfaces=lo` is refused |
| 3a | The gate waits | systemd records the helper's unit's own check as exited with status 0 and the unit as active and running; 5 seconds later no `sftp` or `ssh` runs in its cgroup, before the byte, and sshd logs no connection; a record that came with a failure of `systemctl show` is not yet, and an `sshd.log` that cannot be read fails the check (its evidence then says `sshd.log (could not be read)`) |
| 3b | A gate that times out | after the gate's 60 seconds without a byte, systemd-run returns, the unit is collected (`not-found`), and its output says `ah-fetch gate: closed, sftp not started`, and sshd logs no connection; an `sshd.log` that cannot be read fails the check (its evidence then says `sshd.log (could not be read)`) |
| 4a, 4b, 4c | Only the allowed address | from inside the helper's unit, a connect to sshd's port on 127.0.0.1, on ::1 and on the second address 192.0.2.20 fails with `Operation not permitted` (or times out), while sshd listens on each and logs no connection from them; an `sshd.log` that cannot be read fails each of the three (the evidence then says `sshd.log (could not be read)`) |
| 4d | The allowed address | the helper's unit, its gate opened only after netproof passed, lists the export over sftp, and sshd logs `Accepted publickey for ah-releases from 192.0.2.10` |
| 5a | The machine is clean | the unfilled test release's own no-AI check exits 0 (clean) or 1 (findings), never with an error, a crash or a signal, and finds nothing but its empty allowlists (`HIT` of kind unit, policy, port or nft); after any other exit status its output is not judged |
| 5b | The test release | `ah-release check --require-policy` of the filled release prints `ok` |
| 5c | One full pull | `ah-fetch --second-builder-digest HEX 0001-0123456` exits 0 (a first pull, with no `current`, needs a matching second build: the run builds the same inputs a second time and gives that archive's digest, which shows the build repeats, not that another machine agrees), `current` is `releases/0001-0123456`, and the helper's log ends with that ID, the archive's SHA-256 and `switched` |

Step 6 records `bpftool cgroup show` of the unit of 1a beside the Go result,
once, when bpftool is installed: recorded, not checked.

What it cannot prove: netproof reads the programs attached to the unit's own
cgroup, their types, ids, tags and names; that they are systemd's and let
through only the allowed address rests on the settings check, which 2a to 2d
exercise. In 2a the settings check refuses (`IPAddressDeny is ""`) before any
kernel query is made, so 2a shows only that the settings check refuses a unit
without `IPAddress` lines; 1a is the proof that the query layout returns real
programs. Step 4 shows the
filters at work for the addresses it tries, not for every address.

## The test network and export

The run makes a dummy link, `ahq0`, with two documentation addresses: 192.0.2.10
(the AI host of the pull, the one allowed address) and 192.0.2.20 (a second
local address). It starts its own sshd, as a transient unit, on port 22022 of
both addresses and of 127.0.0.1 and ::1, with the AI-host side of the pull
design: the account `ah-releases` (made for the run), publickey only, a
chroot of `/var/lib/ah-qualify/export` and `ForceCommand internal-sftp -R`.
Its log is `sshd.log` in the results folder. The fetch key, the sshd's host key
and the throwaway signing key are made for the run and removed with it.

The test release is static, counter 1 (the first counter of the fresh layout
the bootstrap makes), commit `0123456789abcdef0123456789abcdef01234567`, ID
`0001-0123456`. Its command lists do nothing but `health.cmd`, which runs
`true`. Its allowlists are filled from the machine's own baseline with
`ah-release baseline`, as [Filling the
allowlists](../../deploy/authority-host/README.md#filling-the-allowlists) says,
while the test sshd runs, so its port is allowed. The switch policy is signed,
with the throwaway key's line in `/etc/authority-host/allowed_signers`.

## The scratch machine

A fresh machine (a virtual machine is fine) with the authority host's
distribution, kernel and systemd (257 or newer), cgroup2 at `/sys/fs/cgroup`,
systemd's defaults (no `DefaultIPAccounting=yes`), and these installed:
openssh (`sshd`, `sftp`, `ssh-keygen`), nftables, iproute2 (`ip`, `ss`),
util-linux (`setpriv`, `mountpoint`), shadow (`useradd`), and bpftool if you
want step 6. It must not be the authority host and must hold nothing the run
makes: `/opt/authority-host`, `/etc/authority-host`, `/var/lib/authority-host`,
`/usr/local/sbin/ah-switch`, `/usr/local/sbin/ah-fetch`, `/var/lib/ah-fetch`,
`/run/ah-fetch`, `/var/lib/ah-qualify`, the user `ah-releases`, the link
`ahq0`, the two addresses, or a listener on port 22022. The script refuses
otherwise, before it makes anything.

The machine must also have an nftables ruleset loaded, as an authority host
does: the release pins the ruleset's digest, and `ah-release baseline` takes
the listing of `nft list ruleset` as an input. A fresh machine has none, and an
empty ruleset stops step 5 at the baseline with `FAIL: input-empty an input
file holds no entry: nft`; the script's preflight refuses, before it makes
anything, when `nft list ruleset` prints nothing or fails. Load a minimal default-deny
ruleset first, for example, as root (`nft -f FILE`):

```
table inet filter {
  chain input {
    type filter hook input priority 0; policy drop;
    iif "lo" accept
    ct state established,related accept
  }
  chain forward {
    type filter hook forward priority 0; policy drop;
  }
  chain output {
    type filter hook output priority 0; policy accept;
  }
}
```

Load it before step 4 of the steps below, and leave it as it is while the run
goes: step 5 reads it into the release's allowlists.

### A container on a development host

The development host is itself an AI host, so step 5a rightly finds AI tools
there and step 5 cannot pass on it. A development host can still run all 16
checks, with the unchanged `qualify.sh --run`, inside a throwaway
systemd-nspawn container on it, the container being the scratch machine. In
this sketch ROOT is a new folder for the container's root and NAME its machine
name; run it as root.

1. Make the root with pacman from a configuration file CONF that holds
   `[options]` and only `[core]` and `[extra]`, with the system's mirrorlist
   (make `ROOT/var/lib/pacman` first):

   ```
   mkdir -p ROOT/var/lib/pacman
   pacman --config CONF --disable-sandbox -r ROOT -Sy --needed base openssh nftables iproute2
   ```

2. Boot it, under a transient unit of your own, with the three capabilities.
   Without `CAP_BPF`, `CAP_NET_ADMIN` and `CAP_PERFMON` the netproof inside
   gets `EPERM` from the kernel and fails closed, so the checks that need the
   query cannot pass:

   ```
   systemd-run --unit=UNIT systemd-nspawn -bD ROOT -M NAME --network-veth --capability=CAP_BPF,CAP_NET_ADMIN,CAP_PERFMON
   ```

3. Enter it with `machinectl shell NAME`, copy in the files of step 2 of the
   steps below under `ROOT` (for example into `ROOT/root/pull-qualify/`),
   load the ruleset above, and run steps 3 to 5 of the steps below inside. The
   evidence lands at `ROOT/root/pull-qualification/RUNID` on the host.

4. Afterwards, `machinectl poweroff NAME` and remove ROOT.

## Steps

1. On the development host, build the three static programs of the commit
   under test:

   ```
   mkdir -p build/pull-qualification
   CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/pull-qualification/ah-switch ./cmd/ah-switch
   CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/pull-qualification/ah-noaicheck ./cmd/ah-noaicheck
   CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/pull-qualification/ah-release ./cmd/ah-release
   ```

2. Copy to the scratch machine, as root, into a new folder only root can
   write: `qualify.sh`, the folder `deploy/authority-host` and the three
   programs. For example `/root/pull-qualify/qualify.sh`,
   `/root/pull-qualify/authority-host/` and `/root/pull-qualify/bin/`. Copy
   only these, not the whole checkout.

3. Read the plan, in a terminal inside tmux:

   ```
   sh /root/pull-qualify/qualify.sh --dry --bins /root/pull-qualify/bin --src /root/pull-qualify/authority-host
   ```

4. Run it, as root, in the same terminal:

   ```
   sh /root/pull-qualify/qualify.sh --run --bins /root/pull-qualify/bin --src /root/pull-qualify/authority-host
   ```

   It checks the machine, prints what it will make and remove, and asks you to
   type `scratch`. Before step 5 it says what to type when:

   - ssh-keygen asks for a new passphrase twice: type one you choose for this
     run only (the throwaway signing key);
   - ah-fetch asks `Enter passphrase`: type that passphrase again;
   - ah-fetch asks `switch to 0001-0123456 now? type yes`: type `yes`;
   - ah-fetch ends by asking for the ack of `ah-switch status`: do not type
     it; the qualification ends there.

5. Read `summary.txt` in the results folder. The run exits 0 only when each
   of the 16 planned checks reported and passed. Step 5 runs only when steps 1
   to 4 passed; otherwise 5a to 5c are `FAIL` with `not judged: step 5 is not
   run`.

## Cleanup

On exit, and on a hangup, interrupt or terminate, the script stops its units
(and any `ah-fetch-*` unit left), removes the slice file, unmounts the fetch
folder if it is still mounted, deletes the user `ah-releases` and the link
`ahq0`, and removes `/var/lib/ah-qualify` and the authority host's layout it
made. It then checks each and prints `cleanup: could not remove:` with what is
left, also in `summary.txt`; remove that by hand, or throw the machine away.
The results folder stays. An interrupt while ah-fetch runs reaches ah-fetch
first (which ignores it while it switches); the script cleans up once ah-fetch
has ended.

## Reading a FAIL

- 1a: read `1a-netproof.txt`, `unit-layout.out` and `unit-layout.show`. An
  `ExecStartPre=` line in the `.show` that does not end `code=exited ;
  status=0 }` is a check of the unit's sandbox that failed (`status=1`) or had
  not ended (`code=(null)`), and the `.out` holds its words. `EINVAL` names a
  query layout the kernel does not accept; a count of 0 with the filters set
  names a query that does not see systemd's programs. Compare with
  `6-bpftool.txt`.
- 1c without `EPERM`: the kernel did not refuse the query without a
  capability, or netproof failed earlier (its line says where).
- 2a to 2d with another reason: the machine's systemd defaults differ (an
  accounting or address default of its own), or the proof accepts what it
  must refuse.
- 3a, 3b: `3a-processes.txt` lists what ran in the unit and `unit-gate.show`
  is systemd's record of it, read as for 1a; `3b-unit.out` and
  `3b-unit-after.txt` what was left.
- 4a to 4d: `4-reach.out` holds the line of each connect; `Connection refused`
  means the packet left the unit, which the filter must stop.
- 5a: a `HIT` of another kind is a finding of the no-AI check on this machine
  (an agent tool, a credential): fix the machine or use another, then run
  again. An exit status other than 0 or 1 (`exit:` after its line in
  `commands.log`) is a failure of the check itself: read its output.
- `not judged`: the check's setup failed before its judge ran; the reason
  names what, and `commands.log` holds the command that failed.
- `FAIL tally`: a planned check did not report (or reported twice): the
  script stopped early or has a defect; the run does not count as passed.
- 5b, 5c: `5d-build.txt`, `5d-build-second.txt`, `5e-check.txt`,
  `5-status.txt` and `5-ah-fetch.log`, and the output ah-fetch printed.

## Tests

`sh scripts/go-tool.sh test ./tests/ -run PullQualif` (after `make doctor`)
runs `--self-test` and `--dry` with recording stubs on `PATH` and requires that
none of them was called, runs `--run` only where it is refused (not root),
holds the helper unit this script copies to the line `ah-fetch --self-test`
prints, holds its netproof and ah-fetch commands to the shipped verb and
helper, holds the planned checks to the checks `--dry` prints, checks the
tally and the verdict of 5a on the sample results `--self-test` runs them on,
and checks the permission row in `AGENTS.md` and its import from `CLAUDE.md`.
