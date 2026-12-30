# Installing the managed layout on an AI host

The managed path runs the home, the daemon, the launcher, the render broker with
its witness, and each project's holder and workload under accounts of their own,
behind root-owned files, folders, units and sockets (N2 sections 3 and 4). `install.sh` writes that
layout for you, one phase at a time, from a names file. Each phase prints its
plan first: every step with its exact command and the whole text of every file
it would write. It changes the host only when you run it again as root with
the digest of the plan you read.

What it makes: the access groups (the render gate group included) and the
service accounts (the render broker's, its witness's, its anchor relay's and the
egress proxy's included), the persistent folders (the render broker's and its
witness's state folders too, and the render
broker's packs folder, empty and root's), a `tmpfiles.d`
file for the run folders (the three render socket folders too) and a `sysctl.d`
file for Yama, a `modules-load.d` file and a `sysctl.d` file for the vsock mode
(see "vsock"), the unit files of the home, the daemon and the launcher (with the
launcher's broker socket, the desk socket and the root admin socket), the six
units of the render broker, witness and anchor relay (see "The render broker's units"),
the egress proxy's socket and service units (see "The egress proxy"),
the two slices, the launcher's instance and projects files, and, with the release
names only, the trust root's seven executables and their digest file, from a
release manifest.

The install host supplies `useradd`, `groupadd`, `install`, `systemd-tmpfiles`
and `sysctl` for these phases. The fixture tests need none of them.

What it never does: it never starts, stops, restarts, enables, disables, masks
or reloads a unit, and never runs `systemctl`, `busctl`, `systemd-run`,
`loginctl`, `sudo`, `su`, `runuser`, `ssh`, `kill`, `userdel`, `groupdel`,
`usermod`, `passwd` or any executable of the managed path, not even with
`--version`. It never edits sshd, polkit, sudoers, logind, PAM, cron or
`/etc/ataniq/desk.conf`, never repairs, moves or deletes what it finds (it
deletes only its own temporary folder), and never starts a managed lead. Every
start is yours, by hand, as the steps below say, once the managed run of the
daemon exists.

## The two names files

The kit takes every path, account, group and unit name from a names file, never
from its own code:

- `deploy/ai-host/names/release.names` holds N2's names, the release layout.
  Use it at sitting S5 on an AI host. Set `AUTHORITY_IP` in the verified
  host copy before any phase, including a `--dry` plan. With the shipped
  `SET_AUTHORITY_IP` placeholder the kit reports
  `install.sh: refused: names file: line N: AUTHORITY_IP requires a unicast IP literal`.
- `deploy/ai-host/names/dev.names` holds the dev names: no path, account, group,
  unit or slice of it is a release one. Use it on the scratch machine only, after
  the dev deploy kit (`qualification/devlaunch/`) has made its one-time folders
  there. With the dev names the kit refuses a host that shows a production
  marker, and phase trust is not the kit's: the dev deploy kit installs the dev
  executables and their digests.

Each file is data, one `NAME VALUE # SOURCE` line per name; a test holds every
`hostlayout` entry equal to the Go table, so the two never drift.

## Before you start

- **Install the script and the names file as root's own files.** Your checkout
  is writable by the everyday user, so an agent session could change either file
  between the plan you read and the apply. `--run` refuses a script or a names
  file that is not a regular file of root's with one link and no group or other
  write, in a folder of root's with no group or other write. As root, make a
  fresh folder only root can use (`mkdir` fails when it is already there: then
  choose another name), and install the two files:

  ```sh
  mkdir -m 0700 /root/svc-install-new
  install -m 0500 /PATH/TO/CHECKOUT/deploy/ai-host/svc-users/install.sh /root/svc-install-new/install.sh
  install -m 0400 /PATH/TO/CHECKOUT/deploy/ai-host/names/release.names /root/svc-install-new/release.names
  sha256sum /root/svc-install-new/install.sh /root/svc-install-new/release.names
  ```

  Compare both hashes with the ones you took of the reviewed commit on a machine
  agents do not use (for example `git show
  COMMIT:deploy/ai-host/svc-users/install.sh | sha256sum` on the laptop, and the
  same for the names file), typed by hand: they must be equal. On the scratch
  machine install `dev.names` instead. On the scratch machine the lead types
  these steps: it takes the two hashes of the reviewed commit it deployed from
  its own checkout (`git show COMMIT:PATH | sha256sum`) and logs both. Run only
  that copy, with `/bin/sh`. Every other input of `--run` (the instance file,
  the projects file, the release folder and its files) must be root's own in
  the same way. Every folder from `/` down to each input must be root's, not a
  link, and not writable by its group or others: a folder under `/tmp` or under
  a home folder is refused.
- **Set the polling peer.** After verifying the shipped names file, edit the
  root-owned host copy. Replace `SET_AUTHORITY_IP` in `AUTHORITY_IP` with the
  authority host's literal IPv4 or IPv6 source address. Select the local
  `ANCHOR_LISTEN_PORT` for the relay (use an unprivileged TCP port).
  Review the two values and record the configured file's hash. Both plan and
  apply use this same copy. The dev file ships a documentation address for
  previews. Set the actual polling peer before using the relay on scratch.
- **List accounts and groups from local files and systemd only.** The kit
  judges accounts and groups only from what `getent` can list, so on an AI host
  (and on the scratch machine) the `passwd`, `group` and any `initgroups` line
  of `/etc/nsswitch.conf` name only `files` and `systemd` (an action in square
  brackets, such as `[SUCCESS=merge]`, is skipped). A directory source (sssd,
  LDAP, winbind, NIS through `compat`) may hide an account that shares a number
  with one of the layout's, so `--run` refuses such a host.
- **Read a plan before you apply it.** Every phase works in two runs:

  ```sh
  /bin/sh /root/svc-install-new/install.sh --run --names /root/svc-install-new/release.names --phase base
  ```

  prints the plan with the state of each step (`do` or `already`) and its
  digest, `plan sha256 HEX`, changes nothing and ends `nothing changed: to apply
  this plan, run again with --confirm HEX` (exit 3). Read it. Then run the same
  command with `--confirm HEX`: the kit builds the plan again, and applies it
  only when its digest is the one you confirmed; else it says "the plan changed
  since you read it" and changes nothing. It prints `done STEP` for each step it
  applies, and then your next steps under `== by hand, for the owner`.
- **Know `--dry`.** `--dry` prints the same plan, without the states, as any
  user, and reads nothing of the host. Use it with the configured names copy to read a phase
  ahead of time.

## The phases, in order

Do each as root, from your installed copy, with the names file of the host.
`FILE` below is that names file.

1. **Base.** `install.sh --run --names FILE --phase base`, then again with
   `--confirm HEX`. It checks the host first: with the release names it refuses
   a host that holds `/etc/ataniq-devlaunch` (a host set up for a dev launch) or
   a marker of the authority host, where the managed layout never goes; with the
   dev names it refuses a production marker, a missing dev deploy kit folder, and
   a folder on the way to a marker that others cannot search. It makes the four
   groups (the gate, launch, desk and render gate groups; the render gate
   group with no member), the home and daemon accounts (locked system accounts with a nologin
   shell, the daemon in the gate and launch groups only), the render broker, witness,
   anchor relay and egress proxy accounts (locked system accounts of their own, each
   with its own group only, the home `/`, no home folder and a nologin shell),
   the folders (the broker and witness state folders, under `/var/lib`, owned
   by their respective accounts and groups with mode 0700; the render packs folder
   `RENDER_PACKS`, root's with mode 0755 and left empty), the
   `tmpfiles.d` file and its run folders (the render broker's gate and operator
   socket folders and the render witness's socket folder among them), the Yama
   file (`sysctl -p`), the two vsock files (nothing applies them), the top
   slice, the units of the home and the launcher,
   and the render broker's two socket units and service unit and the render
   witness's socket and service units, the relay service, and the egress
   proxy's socket and service units. An account or group that
   is already there counts as `already` only when its numbers are its own: its
   user number is not 0, is outside systemd's dynamic range (61184 to 65519) and
   is no other account's, its group number is not 0 and is no other group's, no
   other account has its group as a primary group, and its group, like the gate
   and launch groups, has no member but the accounts that belong to it. Then run
   `systemctl daemon-reload` yourself.
2. **Trust (release names only).** Copy the reviewed release's seven executables
   and its `MANIFEST` into a fresh folder only root can use (`mkdir -m 0700`, and
   `install -m 0400` for each file), compare the hash of `MANIFEST` by hand with
   the reviewed release's, then
   `install.sh --run --names FILE --phase trust --release DIR` and `--confirm`.
   The kit checks that `DIR` holds exactly the seven files and `MANIFEST`, in the
   manifest's order, each with its line's SHA-256; it checks again that every
   folder from `/` down to the trust root is root's, not a link, not writable by
   its group or others and searchable by others, and that so is every folder
   above each file it writes; it installs each into the trust root, checks its
   hash there, and writes the digest file with the exact text of `MANIFEST`.
3. **The daemon's state.** As the daemon account, run the installed daemon's
   `init --managed --state-dir` with the daemon's state folder from the names
   file, then its `identity export --state-dir` with the same folder. The first
   16 hex digits of the authority it prints are the instance, `INST16`.
4. **Instance.** `install.sh --run --names FILE --phase instance --instance INST16`
   and `--confirm`. It checks that the accounts and groups of phase base are
   there, then writes the instance's `tmpfiles.d` file and its run folders, the
   instance slice, the desk and root admin socket units and the daemon's unit.
   Its next steps print `daemon_cgroup`, the daemon's control group
   (`/system.slice/` and the daemon unit), which the home's enrollment and the
   instance file take. Run `systemctl daemon-reload`.
5. **The home.** Follow [Managed serving](../../../docs/home.md#managed-serving)
   with `--config` the home config path of the names file; the state root is
   `state` under the home folder of the names file, the binding folder its
   records folder. The home's config file and the managed config of the daemon
   are yours to write; the kit writes neither.
6. **Project, once per project.**
   `install.sh --run --names FILE --phase project --number NN` and `--confirm`
   make the holder and the workload accounts of project `NN` (01 to 99).
7. **Files.** Write the launcher's instance file and projects file as root, in a
   folder only root can use, then
   `install.sh --run --names FILE --phase files --instance INST16 --instance-file PATH --projects-file PATH`
   and `--confirm` (either file alone is fine). The kit checks the instance file
   as far as it can: printable ASCII only; the seven keys once each, one blank
   and a value with no blank at either end; the authority starting with
   `INST16`; the incarnation and the log id 32 lower-case hex digits each;
   `home-key` an `ssh-ed25519` public key in the form of one line, with no
   comment; `daemon-uid` and `daemon-gid` canonical ids outside systemd's dynamic
   range; `daemon-cgroup`; and the daemon account's ids. The kit checks the form
   of the key, not the key: that it is the home's public key is yours to check
   before you write the file. It checks each project line (the seven members in
   order, the holder and workload of one `NN` with the host's ids), installs both
   0644, and checks that every folder on the way can be searched by others: the
   holder reads the instance file as its own account.
8. **Enable.** Enable and start the launcher's socket and the home once the home
   is configured: `systemctl enable --now` with the launcher socket unit and the
   home unit. Leave the desk socket, the admin socket and the daemon's unit
   disabled until the daemon's managed run exists: today `run --managed` ends in
   `managed-not-ready`, and a connection to either socket starts the daemon.
   Leave the six render units disabled and stopped too: no release installs
   their executables yet (see "The render broker's units"). Leave the egress
   proxy's two units disabled and stopped too (see "The egress proxy").
9. **Check.** With the release names, run the read-only checks
   `svc-users.sh --check` and `desk-kit.sh --check` as their READMEs say. The
   kit does not check the password field of an account, the `/etc/subuid` and
   `/etc/subgid` ranges, the system range of `login.defs` or lingering:
   `svc-users.sh --check` does, not this kit.

The desk account, its sshd block, its key, `desk.conf` and its line in the desk
map are not this kit's: follow the desk kit's README,
`deploy/ai-host/desk/README.md`. The kit makes the desk group only.

**After a boot.** The home's unit waits for `network-online.target`. That target
waits for nothing when the wait-online service of the host's network manager
(`systemd-networkd-wait-online.service` or `NetworkManager-wait-online.service`)
is masked or disabled. The home can then start before its listen address exists,
fail with `bind: cannot assign requested address` and stay failed, because the
unit has `Restart=no`. So enable the wait-online service of the manager the host
uses, and unmask it first if it is masked. That is no proof that the one address
the home listens on is there, for example the address of a tunnel. So after each
boot look at the home's unit as root, and start it again once the address
exists. The kit checks none of this: it runs no `systemctl`.

**Bounds for the leads.** The slices carry no CPU or memory bound, which depends
on the host. Add them yourself in a drop-in of the instance slice, for example
`/etc/systemd/system/ataniq-INST16.slice.d/10-bounds.conf` with a `[Slice]`
section and `CPUQuota=` and `MemoryMax=` lines, then `systemctl daemon-reload`.

**Yama.** Phase base sets `kernel.yama.ptrace_scope` to 2 in a file of
`sysctl.d`. With the dev names that holds for the whole scratch machine too: a
debugger there then needs root.

**vsock.** Phase base also writes two files that a managed start needs: one in
`modules-load.d` with the line `vsock`, which makes the kernel load the vsock
module at boot, and one in `sysctl.d` with the line
`net.vsock.child_ns_mode = local`. Both work from the next boot on, where
systemd loads the modules before it applies `sysctl.d`. The kit applies neither:
it runs no `modprobe` and no `sysctl` for them. The kernel keeps the first value
written until a reboot, and a sandbox started before that keeps the vsock of its
time, so the moment is yours. Reboot before the first managed lead. After the
boot, as root, `cat /proc/sys/net/vsock/child_ns_mode` must print `local`. A
managed start is refused otherwise, before a start card is asked for.

What a managed start needs from the host:

- the vsock module loaded at boot (the kit's file);
- `net.vsock.child_ns_mode` set to `local` (the kit's file);
- IPv6 not disabled in the kernel (yours to check);
- systemd-resolved with its Varlink socket (yours to check).

For the reasons, the other needs and where each refusal is logged, see
[What the network limit needs on the host](../../../docs/managed-provisioning.md#what-the-network-limit-needs-on-the-host).

## The render broker's units

The render broker holds the generator keys and serves the gates of the managed
leads through one socket per host; its witness holds the broker's generation
counter and serves the broker alone. Phase base writes six units for them,
each named in the names file:

- the broker's socket (`RENDER_SOCKET_UNIT`, `ataniq-render.socket` with the
  release names): `render.sock` in the broker's run folder (`RENDER_RUN`),
  owned by root with the render gate group and mode 0660;
- the broker's operator socket (`RENDER_OPERATOR_SOCKET_UNIT`,
  `ataniq-render-operator.socket`): `operator.sock` in its own run folder
  (`RENDER_OPERATOR_RUN`), owned by root with group root and mode 0600, with
  the descriptor name `ataniq-render-operator` and the broker as its service;
- the broker (`RENDER_UNIT`, `ataniq-render.service`): its own account, started
  by its socket, requiring and inheriting its gate and operator sockets
  (`Sockets=`) and requiring the witness's socket; it may reach the internet
  but no local, link-local, multicast or private address, and writes only its
  state folder;
- the witness's socket (`RENDER_WITNESS_SOCKET_UNIT`,
  `ataniq-render-witness.socket`): `witness.sock` in the witness's run folder
  (`RENDER_WITNESS_RUN`), owned by the witness account with the broker
  account's own group and mode 0660;
- the witness (`RENDER_WITNESS_UNIT`, `ataniq-render-witness.service`): its own
  account, started by its socket, with no network at all, writing only its
  state folder;
- the anchor relay (`RENDER_ANCHOR_RELAY_UNIT`) runs `ataniq-render anchor-relay`
  under its own account. The release broker wants it and starts after it.
  A dev broker can start with the remote anchor switched off.

The kit installs these units and never starts or enables them. Leave all six
disabled and stopped until a reviewed release installs the broker's and the
witness's executables (`RENDER_EXE` and `RENDER_WITNESS_EXE` in the trust
root): until then a start fails on a missing executable. The next steps of
phase base say so too.

**The render gate group** (`RENDER_GATE_GROUP`, `ataniq-render-gate` with the
release names) is the group that may connect to the broker's socket. Phase base
makes it with no member, and a group of that name that already has a member is
`different`. Add no one to it: a managed lead's workload reaches the gate
through a supplementary group that the launcher adds to that start's unit only
when root's managed inputs file of the lead names the gate folder
(`sources.render_gate_dir`), so the group keeps no member and the gate peers
file still decides who the broker admits.

**The three run folders** come from the base `tmpfiles.d` file, like the other
run folders, so each exists with its owner, group and mode before its socket can
start:

- the broker's (`RENDER_RUN`, `/run/ataniq-render` with the release names):
  root, the render gate group, 0750. Only root and the gate group's members can
  reach `render.sock`.
- the operator socket's (`RENDER_OPERATOR_RUN`, `/run/ataniq-render-operator`):
  root, group root, 0711. The broker, which never runs as root, takes the
  socket from the system manager and checks it by its path, so it must be able
  to search the folder; no one but root can list or write it, and only root can
  connect to `operator.sock` (0600).
- the witness's (`RENDER_WITNESS_RUN`, `/run/ataniq-render-witness`): root, the
  render broker account's own group, 0750. Only root and the broker's account
  can reach `witness.sock`.

No render socket unit sets `DirectoryMode=`, like every other socket unit of
the kit: the folder is the `tmpfiles.d` line's. A folder systemd made for the
socket would be `root:root` 0755, which would shut the broker out of the
witness's folder and the gate group out of the broker's. `svc-users.sh --check`
judges the render gate group (it must exist and have no member) and these three
run folders; it does not judge the render units yet.

**Entering a provider key.** The broker holds the paid generator keys in its
credential store, in its state folder, and takes a key only from root, through
the operator socket: an `enter_key` request (members `label`, the credential's
label, and `key`, the provider key) on `operator.sock`. Root runs
`systemd-ask-password 'Key:' | ataniq-render key enter LABEL` or
`ataniq-render key enter LABEL < FILE`. Use `ataniq-render-devlaunch` for
the dev build. The command reads one line from a pipe or a regular file.
It refuses a terminal before reading. The key never goes in an argument,
and the kit never writes or asks for it. Restart the broker after the first
key enters. It chooses its transport at startup and sends no provider
request if it started without a key.

**The render packs folder** (`RENDER_PACKS`, `/etc/ataniq/render-packs` with
the release names) holds the packs the broker loads: the hosts a job may reach
and the pricing rules. It is root's configuration, never in the broker's state
folder, so the broker's account can read it but not change it. Phase base
makes it `root:root` 0755 and empty; the kit never installs a pack. Install
each pack yourself, by hand as root: one folder per pack in `RENDER_PACKS`,
every folder and file in it owned by root, none writable by its group or
others and none setuid, setgid or sticky, no link, and no file with a second
(hard) link. The broker refuses the whole folder when any entry breaks one of
these rules.

**The render gate peers file** (`RENDER_GATE_PEERS`, `/etc/ataniq/render-gate-peers`
with the release names) names the peers the broker's gate socket admits: for
each, the account it runs as, the control group of its unit (exactly, or with
`"below": true` that group and every group below it), and the project and role
its requests must carry. It is root's configuration, and the kit never makes or
writes it: write it yourself, by hand as root, before the broker first starts
(with the dev names, the lead writes it on the scratch machine).
It must be a regular file of root's with one link, not a link, with no group or
other write bit and no setuid, setgid or sticky bit (mode 0644: the broker's
account reads it), in a folder of root's that group and others cannot write. It
is one JSON object of exactly two members:

```json
{
  "format": "ataniq-render-gate-peers/1",
  "peers": [
    {"user": "ACCOUNT", "cgroup": "/system.slice/UNIT.service", "below": false, "project": "PROJECT", "role": "ROLE"}
  ]
}
```

Every member of a peer is required; a duplicate, unknown or missing member
refuses the whole file. An empty `peers` list is allowed: the gate then admits
no one. The broker reads the file once, at its start, and refuses to start
when it is missing or refused; after a change, restart the broker.

**The entry of a managed lead.** The example names one fixed unit, which fits
a gate that runs as a service. A managed workload's unit has no fixed name: the
launcher derives a new one for each launch (`ataniq-m2-`, 32 hex digits and
`-workload.service`), so an entry that names one launch's unit exactly admits
that launch only and refuses the next start. Name the lead's workload account
and its instance slice, with `below` true:

```json
{"user": "ataniq-wNN", "cgroup": "/ataniq.slice/ataniq-INST16.slice", "below": true, "project": "PROJECT", "role": "ROLE"}
```

- `user` is the workload account of the lead, `WORKLOAD_PREFIX` and the
  project's two-digit number (`ataniq-w01`). It is not the holder's account,
  which runs in the same slice. The account is what separates the leads that
  share the slice, so each lead has its own entry.
- `cgroup` is the control group of the instance slice, the slice that phase
  instance prints (`INST_SLICE`, `SLICE_PREFIX`, `INST16` and `.slice`). systemd
  puts a slice named with dashes below the slice of the name before its last
  dash, so with the release names the path is
  `/ataniq.slice/ataniq-INST16.slice`. With the dev names (`SLICE_PREFIX`
  `ataniq-dev-`, `user` `ataniq-dev-wNN`) it is
  `/ataniq.slice/ataniq-dev.slice/ataniq-dev-INST16.slice`. Check it once
  against a started lead: the workload's `/proc/PID/cgroup` line starts with
  `0::`, then this path and the launch's unit.
- `below` is true. The gate then admits a process of that account whose leader
  and every thread are in that group or below it, which is what `internal/peeradmit`
  accepts for any launch's unit; a thread in any other group refuses the
  process.
- `project` and `role` are the lead's, as its requests carry them.

The entry admits nothing until the lead's managed inputs file names
`sources.render_gate_dir`, which binds the gate folder and adds the gate group
to that start.

### The anchor relay

Before the first relay start, complete these steps by hand as root.

1. Allow inbound TCP in the AI host firewall on `ANCHOR_LISTEN_PORT` from
   `AUTHORITY_IP` only. The relay unit also denies IP traffic by default and
   allows that one peer. Its bind rules admit the selected TCP port on IPv4
   and IPv6.
2. Provision `cert.pem` and `key.pem` for the relay in its state directory,
   `/var/lib/` followed by the basename of `RENDER_ANCHOR_RELAY_RUN`. Make
   the directory mode 0700 and the key mode 0600, owned by the relay account
   and its group. Keep the certificate readable by the relay. Pin the relay's TLS identity at the authority witness.
3. Write `RENDER_ANCHOR_PINS` in the root-owned configuration directory.
   Set the file's owner and group to root and its mode to 0644. Use a regular
   file with one link in a directory writable only by root. The JSON object
   has these six fields.

   | Field | Value |
   | --- | --- |
   | `authority_key` | The witness's OpenSSH Ed25519 public key line |
   | `epoch` | The witness epoch as a positive decimal **string** |
   | `witness_tls_pin` | The witness TLS public key's SHA-256 fingerprint in lowercase hex |
   | `listen` | The AI host's local IP literal and the configured TCP port, with brackets around an IPv6 address |
   | `socket` | An absolute socket path directly inside `RENDER_ANCHOR_RELAY_RUN` |
   | `identity_dir` | The absolute state directory from step 2 |

The unit gives the relay its own primary group. During startup, its
`setpriv` post-start command runs with the relay UID and broker GID to set
the runtime directory's group and mode 2750. New sockets inherit the broker
group. A socket already bound during startup receives the same group.
The relay uses mode 0660 and checks the connecting UID.

### The egress proxy

The managed leads' [egress proxy](../../../docs/render-broker.md#the-egress-proxy)
runs as an account of its own (`RENDER_EGRESS_USER`, `ataniq-render-egress` with
the release names), a locked system account like the other render accounts. It
refuses to run as root or as any other account. Phase base makes the account
and writes two units:

- the socket (`RENDER_EGRESS_SOCKET_UNIT`, `ataniq-render-egress.socket`): one
  TCP port on 127.0.0.1, fixed in the kit. It is no socket file, so it has no
  owner, group or mode;
- the service (`RENDER_EGRESS_UNIT`, `ataniq-render-egress.service`):
  `ataniq-render egress`, started by its socket, with no capability, no state
  folder and no run folder, and binding no port itself.

**The IP lists are split between the two.** systemd applies the socket unit's
list to the socket it passes in, and the service's list only to the sockets the
service opens itself (`systemd.resource-control(5)`). So the socket unit admits
127.0.0.1 alone, and the service, which dials outward, denies the local,
link-local, multicast and private addresses, as the render broker's unit does.

The kit installs the two units and never starts or enables them. On the AI host
the owner starts the socket at a sitting, by hand as root, and only with a
release whose managed network policy has an egress proxy; the service starts on
use. Until then leave both disabled and stopped.

If the service refuses at its start (for example, because the release's managed
policy has no proxy), systemd starts it again for the waiting connection until
the start limit, and then the socket unit fails and frees the port. After the
cause is repaired, start the socket again by hand.

## Upgrades are not this kit's

Before any upgrade below, make sure that the host's own copy of the names
file holds every key of the current `release.names`, the three `RENDER_EGRESS_`
lines included. The kit refuses a copy without them, with `--dry` too.

If phase base ran before the anchor relay existed, `svc-users.sh --check`
reports `ServiceAccountMissing` for `ataniq-render-anchor-relay`. The new
release render unit adds `Wants=` and `After=` for the relay. Phase base
finds different bytes at `base.unit.render` and exits 2 before creating
the account. As owner, upgrade by hand as root on the AI host.

1. Review the plan from `sh install.sh --dry --names FILE --phase base`
   using the configured release names file. Create the relay account with
   the exact `run:` command under `base.account.render-anchor-relay`.
   Its form is shown below. Use the shell path printed in your plan for
   `SHELL_PATH`.

   ```sh
   useradd --system --user-group --no-create-home --home-dir / --shell SHELL_PATH ataniq-render-anchor-relay
   ```

2. Install the text rendered by `base.unit.render-anchor-relay` at
   `/etc/systemd/system/ataniq-render-anchor-relay.service`. Replace
   `/etc/systemd/system/ataniq-render.service` with the exact bytes rendered
   by `base.unit.render`. Both files must be root:root, mode 0644.
   Run `systemctl daemon-reload`.
3. Verify the host with `sh install.sh --run --names FILE --phase base`
   without `--confirm`. Every step must read `already`, except the egress
   proxy's three and the two vsock files, which read `do` until the upgrades
   below. Then repeat
   `svc-users.sh --check`.

If phase base ran before the egress proxy existed, `svc-users.sh --check`
reports `ServiceAccountMissing` for `ataniq-render-egress`. As owner, on the AI
host, once the names file is complete as said above, run phase base again as
root. No existing file changes, so it makes only the account and the
two unit files (and, on a host that has no vsock files yet, those two below).
Then run `systemctl daemon-reload`.

If phase base ran before the vsock files existed, run it again as root: it adds
the two files, and applies neither. A file of one of these two
names that root wrote before, with other bytes, is `different` and refuses the
run. Compare it with the text that `sh install.sh --dry --names FILE --phase base`
prints, using the configured names file, then remove it as root and run phase
base again. The files work from the next boot on, as "vsock" above says: reboot
before the first managed lead. Whoever sets the value by hand without a reboot
must first stop every lead that was started before, because such a lead keeps
the vsock of its time.

The kit installs a layout once. A step whose target is already there in another
form (an account with other groups, a folder with another mode, a unit file
with other bytes, an executable with another hash, a changed projects file) is
`different`: the whole run is refused and nothing changes. Upgrade a release,
change a unit or add a project to the projects file by hand, with the reviewed
text, as root.

## Before installing an older daemon or seat

The owner checks each journal by hand on its own host, using the current
installed binary. The kit runs neither check. Keep the service stopped
through the replacement and proceed only if its check exits 0. There is one
exception, in step 2: the seat's check that refuses only for the permission mode
of a start card.

1. **Daemon on the AI host.** The owner stops the daemon and prevents
   socket activation. As the configured daemon user, the owner runs
   `ataniqd check-key-add-rollback --managed CONFIG` with the service's
   absolute configuration path. Never roll back to a daemon that predates
   `key-add` once the control folder in the state directory holds
   `key-add.used` or the control journal holds any `key-add` record.
   Even a card that never won approval can make the journal unreadable
   to that daemon, disabling the desk, gate and admin socket, including
   break-glass. For a daemon predating enrollment the owner also runs
   `ataniqd check-legacy-rollback --managed CONFIG` as the same user.
2. **Seat on the authority host.** The owner stops the seat and runs
   `ataniq-seat check-journal-rollback --seat-journal DIR` with its
   configured absolute journal folder. Never roll back to a seat that
   predates these records once that folder holds `key-add.used` or the
   journal holds a `key-add` decision or a `key-probation` or `clock-back`
   refusal. An older seat would refuse every control decision. Even a
   request to remove a key can leave the marker.

   The check also refuses for a decision on a start card whose permission
   mode has a capital letter, for example `acceptEdits`. It prints
   `refused: legacy-rollback the seat journal holds a start card with a permission mode an older seat cannot read`
   and exits 1. This leaves no marker, so the markers above do not show it, and
   a card that was only raised or shown is not in the journal. A seat built
   before this refusal says nothing of such a card and can exit 0 for such a
   journal, so its exit 0 does not rule these modes out. If this is the only
   refusal the check prints, the owner may install an older seat that knows
   these modes. If it also prints
   `refused: legacy-rollback the seat journal holds key-add words`, the rule
   above holds.

If a check is missing, cannot read the journal or marker status, or
otherwise fails, the owner keeps or reinstalls a compatible binary. A seat
check that exits 1 with only the refusal for a start card's permission mode
is not such a failure; step 2 says what the owner may do then.
Preserve both markers and both journals. See the
[seat gate guide](../../../docs/seat-gate.md#before-rolling-back-the-daemon-or-seat).

## Exit status

- 0: a plan printed (`--dry`), a plan applied, nothing to do, or a self-test
  that passed.
- 1: a step failed during the apply; the line `failed STEP` names it and the
  steps applied before it. A new run sees those as `already`.
- 2: refused, nothing changed: bad arguments, the wrong user, an untrusted input,
  a host rule, a `different` step, or a plan that changed since you read it.
- 3: `--run` without `--confirm`: the plan was printed and nothing changed.

## What a refusal means

- `--run runs as root`: run it as root, from your installed copy.
- `the script's own file ... is not root's own file` (or the names file, an
  input file, the release folder): install it as root's own file, as above.
- A `names file` refusal identifies the offending key or line. Check the two
  network settings in the configured host copy against the instructions above
  and the remaining entries against the reviewed commit.
- `the instance file: ...`: the file breaks the launcher's grammar. The kit names
  the line and the key (or the rule), never the value, so the refusal does not
  print what you wrote: open the file and fix that line.
- `host: ...`: the host rule of the layout. With the release names: this is the
  authority host or a dev host, and the layout does not go there. With the dev
  names: a production marker, or the dev deploy kit has not run yet.
- `host: nsswitch.conf ...`: `/etc/nsswitch.conf` names a source for `passwd`,
  `group` or `initgroups` other than `files` and `systemd` (the line names the
  source), has a word that is not a source, names none, or lacks a `passwd` or
  `group` line. Make those lines name `files` and `systemd` only, by hand: the
  kit never edits the file.
- `step ID is different: ...`: something is already there in another form. Look
  at it as root and decide by hand; the kit never changes it.
- `step ID is different: ...` with `another account or group has the same
  number` (or `lists ... as a member`): an account or group of the layout that
  is already there shares its number with another, or has a member it must not
  have. Fix it by hand: the kit never changes an account or group.
- `step ID: ... is not root's, can be written by its group or others, or cannot
  be searched by others`: a folder on the way to the trust root or the
  launcher's files. Set it right in place, by hand. The same goes for a folder
  on the way to any file the kit writes (`step ID is different: ... is owned by
  ..., not by root`, or `... can be written by its group or others`) and for one
  on the way to an input it reads (`... can be written by its group or others`,
  `... is a link`, `... is missing`): install the input in a folder whose whole
  chain is root's, as above.
- `the plan changed since you read it`: read the new plan and confirm its
  digest.

## For agents

`--run` with the release names file is the owner's alone, by hand, as root.

On the scratch machine, `--run` with the dev names file is the lead's to run, as
root, on the scratch machine only, never on the authority host or the AI host
and never with the release names file, each run logged, by the owner's rulings
of 2026-12-01. This covers the phases base, instance, project and files (phase
trust is refused under the dev names), in the order and with the who of the
steps of the dev configuration kit (`qualification/devlaunch/README.md`, "The
steps"). Under the dev names the kit refuses a host with a production marker,
and under the release names a host that holds the dev folder. On the scratch
machine the steps under `== by hand, for the owner` are typed as that kit's
steps say; the waiver, the production pins file, seat pairing, teardown and the
dev witness's keys stay the owner's. Every other `--run` is the owner's.

Any other agent never runs `--run`. It runs only `--dry`, which reads the names
file and the files named on its command line and changes nothing, and
`--self-test` (`sh deploy/ai-host/svc-users/install.sh --self-test`), which runs
unprivileged, compares every file the kit renders, for both names files and the
sample instance, with the goldens in `install-self-test/golden/`, runs the
names parser on each case of `install-self-test/names-bad/`, judges the
account cases of `install-self-test/accounts/` and the folder-chain cases of
`install-self-test/chains/`, reads only the kit's own files in place and writes
nothing. To regenerate unit goldens, render the base plan with `--dry` for
each mode and take the bytes after the `  | ` prefix in each unit's file
block, including its final newline. The `modules-load.d` and `sysctl.d` goldens
of the vsock files come from the same output in the same way. For the release sample, replace
`SET_AUTHORITY_IP` in a temporary names copy with `2001:2::1` (the IPv6
benchmarking range used by the self-test). Regenerate the render-plan goldens
from the same output by retaining the `base.group.render`, `base.account.render`,
`base.folder.render` and `base.unit.render` steps and replacing the login
shell argument with `@nologin@`. Run the read-only self-test to check both trees.
The targeted check is
`sh scripts/go-tool.sh test ./tests/ -run AiHostSvcInstall` after doctor.
