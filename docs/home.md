# Checkpoint home

On Linux, `make home-build` builds `build/home/ataniq-home`. The home accepts
authenticated witness polls and keeps the ledger at its enrolled path. Run the
attended pilot under a dedicated, unprivileged home account.

## Home configuration

Pass a clean absolute path to `--config FILE`. JSON field names are case
sensitive and each occurs once. Pre-create the empty, home-owned 0700 state
directory. Keep the seed, TLS identity, transfer files and binding outside it.
Keep the binding in a separately protected restore domain with a directory the
home account can write. Use absolute paths through real directories owned by
root or the home account. The config and witness certificate must each be a
regular file with one hard link and write access restricted to its owner.

Put the state directory on ext4 or btrfs. The binding pins the directory and
the ledger by filesystem identifier (`f_fsid`, which `stat -f -c %i DIR` prints
in hexadecimal) and inode. Neither changes at a reboot. On btrfs the identifier
belongs to the subvolume, so a snapshot is another store and is refused. On some
filesystems, for example xfs, vfat and f2fs, the identifier follows the block
device number: use a device whose number does not change between boots, or
another filesystem. `enroll prepare` refuses a filesystem without an
identifier before it writes anything.

A home enrolled by an earlier version has a
[version 1 binding](#homes-with-a-version-1-binding), which pins the device
number instead.

```json
{
  "state": "/var/lib/ataniq-home/state",
  "home_key": "/var/lib/ataniq-home/seed",
  "tls_dir": "/var/lib/ataniq-home/tls",
  "binding": "/var/lib/ataniq-home-records/binding.json",
  "listen": "192.0.2.20:7444",
  "epoch": "1",
  "slot": {"witness": "aw-01", "authority": "home-ledger-1", "store": "home-slot-1"},
  "trust_sources": ["192.0.2.10/32"]
}
```

Replace the example addresses and slot locally. Use a canonical address
literal, brackets around IPv6, a nonzero decimal port and a nonzero decimal
activation epoch. Slot identifiers use printable ASCII from space through
tilde. The optional `pending_journal` path is reserved. The endpoint restores
an outstanding advance from the existing signed intent in `state/advance.pending`.
If a crash tears the first stage write at the confirmed enrollment head, the
endpoint can restart. Observe clears the unsent stage after confirming its
fresh session claim. Preserve a torn stage with a moved head or an advance
receipt for owner reconciliation.

## Owner ceremony

Follow these steps after establishing the authority-host installation baseline.
Keep managed admission closed throughout the pilot. On the authority host,
verify that `ah-switch status` reports `decisions: not inhibited` before a
new enrollment or observation. If the decision inhibit is held, follow the
[authority-host recovery procedure](authority-host-witness.md#storage-error-and-interrupted-publication).
Managed serving, which opens that admission, needs the owner's signed
activation record; see [Managed serving](#managed-serving).

2. **Create the home identity.** Give the seed a home-owned 0700 parent and the
   TLS directory a parent protected against group and other writes. Both
   destination names must be free. As the dedicated home account, run

   ```sh
   ataniq-home identity-init --config /etc/ataniq-home/config.json
   ataniq-home pins --config /etc/ataniq-home/config.json
   ```

   Verify the raw 32-byte Ed25519 seed is 0600 and the TLS fingerprint is
   64 lowercase hex digits. The new 0700 TLS directory contains 0600
   `cert.pem` and `key.pem`. Record `home_tls_pin` and `home_public_key`.

3. **Create the witness keys.** Generate the witness Ed25519 seed and witness
   TLS identity under the witness account. Generate the owner's TLS identity
   as root in `/etc/authority-host/witness/owner-tls`. Record all three TLS
   fingerprints and both signing public keys in the owner's pairing record.

4. **Exchange pins in both directions.** Over an independently authenticated
   channel, provision the witness with `home_tls_pin`, `home_public_key`,
   `home_endpoint` and the owner TLS pin. Add the witness certificate (one raw DER certificate or
   the single `cert.pem` CERTIFICATE block from identity creation) and its two 64-digit lowercase hex public values to the home config.

   ```json
   "witness_cert": "/etc/ataniq-home/witness.pem",
   "witness_tls_pin": "WITNESS_SPKI_SHA256",
   "witness_public_key": "WITNESS_ED25519_PUBLIC_HEX"
   ```

   Compare each value on both devices, including the slot, epoch and expected
   source prefix. Run `ataniq-home check --config /etc/ataniq-home/config.json`
   or `ataniq-home serve --check --config /etc/ataniq-home/config.json`.
   Both check retirement and the protected installation directory, construct
   the endpoint and print `home check ok` without binding a port. They also
   judge the binding when there is one, as `status` does, and read the whole
   ledger that a valid binding names. A binding that `status` calls `invalid`
   or `unknown` gives no `home check ok`: the refusal comes with the owner's
   step. They pass when no binding is configured or none is written yet, so
   this check still belongs before the enrollment. They write nothing and ask
   no witness. Because of that they cannot find a state that was restored in
   place with its older ledger and the same inodes. Only the comparison with the
   witness at a start or at `observe` finds it. The witness's local check also requires its initialized store in step 6.

5. **Sign the activation record.** Record the witness identity, signing key,
   activation epoch and directory commitment. Keep the owner's signed copy
   outside the witness backup.

6. **Install and activate the witness.** As the owner, run
   `runuser -u ataniq-witness -- WITNESS init --config CONFIG`, then
   `runuser -u ataniq-witness -- WITNESS check --config CONFIG`, using the
   verified executable and witness config. Install nftables rules allowing the
   witness UID to reach only the home address and TCP port (here
   `192.0.2.20:7444`), the matching `IPAddressAllow` drop-in and the unit link.
   Activate through `ah-switch`. As root, verify `WITNESS status --config CONFIG`
   reports sequence 1 and zero slots, receipts and fences. Record the genesis
   head off-host. [Authority-host witness guide](authority-host-witness.md)

7. **Start the home by hand.** Run the listener in the foreground under the
   home account, leaving the unit disabled.

   ```sh
   ataniq-home serve --config /etc/ataniq-home/config.json
   ```

   The witness can poll before enrollment and receives Idle when the queue is
   empty. Confirm the poll at the home firewall, record the observed source
   address and set the inbound rule and `trust_sources` to that host prefix.
   If the config changes, stop with SIGINT or SIGTERM, check and restart.
   The command prints one line on startup and one on shutdown. For the
   partition drill, stop `serve`, confirm that the witness loses the poll
   path, then restart it with the same config and confirm that polls resume.
   Keep the ledger and pairing in place throughout the interruption.

8. **Enroll the disposable mirror.** In a protected transfer directory on the
   home, prepare the ledger at its final path.

   ```sh
   ataniq-home enroll prepare --config /etc/ataniq-home/config.json --out prepared.json
   ```

   Carry the exact JSON bytes over an authenticated channel. As local root on
   the authority host, use the `prepared_sha256` read on the home device for
   `HOME_DIGEST` and run

   ```sh
   ataniq-witness enroll-submit --config /etc/authority-host/witness/config.json --prepared prepared.json --receipt-out receipt.bin --expect-digest HOME_DIGEST
   ```

   Archive the printed digests, witness status line and raw signed receipt
   off-host. Return the exact receipt to the home. As the home account, run

   ```sh
   ataniq-home enroll finalize --config /etc/ataniq-home/config.json --prepared prepared.json --receipt receipt.bin
   ataniq-home status --config /etc/ataniq-home/config.json
   ```

   Finalization verifies the request, witness receipt and original ledger
   identity, publishes the 0600 binding, and prints `ledger_id`,
   `enrollment_id` and `receipt_digest`. Compare this digest with the owner's.
   Check that witness status reports one slot, the receipt matches the request,
   signing key and epoch, and local replay agrees with a fresh signed read.

   A second prepare refuses an occupied root. After interruption or a failed
   export, recover the same signed request to a new file with
   `ataniq-home enroll resume --config /etc/ataniq-home/config.json --out resumed.json`.
   Compare the digest before replaying an uncertain submission. Repeating
   finalize at genesis recovers the same binding. Prepared exports and binding
   files use exclusive, atomic publication with Linux `O_TMPFILE` and
   `/proc/self/fd`. On ext4 and btrfs a reboot between prepare and finalize
   does not matter. On a filesystem whose identifier follows the block device
   number (xfs, vfat or f2fs, for example) a reboot that changes that number
   makes resume and finalize refuse with `store identity mismatch`.

   Resume and finalize refuse a ceremony that an earlier version prepared, and
   change nothing. Keep that root and start the ceremony again in a new empty
   root. If the witness already registered the request, retire that
   registration first and enroll at the next epoch.

   A home that an earlier version finished enrolling is another case. If
   finalize says that its binding file is not at the configured path, check that
   `binding` in the configuration is right and that the file was not moved.
   Restore that one file from its backup. Finalize does not write it again.
   Retire the home and enroll again only if the file is truly lost or was never
   written.

9. **Observe, interrupt and replace the mirror.** Stop the foreground
   `serve` process to free its listener. Under the home account, run

   ```sh
   ataniq-home observe --config FILE --events 3
   ```

   Save the output. Verify that the replayed home head, the witness
   receipt and the challenged read have the same sequence and digest,
   followed by `observation: agree` and `managed_starts=0 launches=0`.

   After the observer exits, fence its writer. As local root on the authority
   host, record witness status, archive the challenged slot head, and release
   the claimed session. Substitute the witness configuration for CONFIG and
   describe the fencing evidence in WORDS.

   ```sh
   ataniq-witness status --config CONFIG
   ataniq-witness slot-read --config CONFIG --archive-out ARCHIVE
   ataniq-witness slot-release --config CONFIG --asked "WORDS"
   ```

   Save the result lines off-host, transfer the archive to the home, and run

   ```sh
   ataniq-home observe --config FILE --events 0 --archive ARCHIVE
   ataniq-home status --config FILE
   ```

   Save all three records, the verdict, the guarded constant and the exit status.
   A three-way comparison requires an archive from the same assignment head.
   A stale or conflicting archive gives `observation: DISAGREE` and exit 1.

   **Partition during observation.** Interrupt witness polling on the
   disposable pair. An unavailable witness gives a refusal and an owner
   action. Restore polling. A stopped append closes the store and exits
   with the original failure and its owner action. A committed advance
   can recover its receipt once the old writer is fenced and the owner
   releases its session. An occupied session or a local suffix without a
   verified witness commit needs owner reconciliation. Preserve the pending
   intent and both journals. Compare the recovered head with the owner
   record before appending another sample.

   **Restore drill.** Take snapshots of the disposable pair at two witnessed
   heads and keep the binding and latest owner archive outside both backups.
   With the writer fenced, restore one side at a time at its enrolled path.
   Preserve the pinned root and ledger inodes when testing rollback. Run
   `observe --config FILE --events 0 --archive ARCHIVE` and retain the refusal.
   An older home prefix gives `home behind`, an older witness head gives
   `home ahead`, and different digests at the same sequence give `fork`.
   A plain copy, a btrfs snapshot or another filesystem at the enrolled path
   gives `store identity mismatch` before head comparison. A reboot does
   not on ext4 or btrfs. There a block-level copy of the whole filesystem (an
   LVM snapshot or a `dd` image) keeps the identifier and the inodes, so this
   check accepts it, also on another device. Only the head comparison can
   detect such a copy, and only when it is outdated. Nothing detects a copy at
   the same head. Only the witness session keeps two from running at once.
   Restoring both sides to the same earlier advance can leave their heads
   equal. The newer independent archive then detects the rollback. Stop on
   unexplained evidence and retain the original files.

   **Reboot check.** This check is the owner's, by hand on the home host. The
   automated tests only imitate a changed device number. With the writer
   fenced, note `stat -c %d DIR` and `stat -f -c %i DIR` for the state
   directory, reboot, and read both again. On btrfs the first number can
   change. The second must not. Then `ataniq-home status --config FILE` must
   report `binding=valid`, and the home must start.

   **Retire and enroll at epoch 2.** Stop and fence the disposable writer.
   Run `ataniq-home retire --config FILE` and check `retired=true` in local
   status. As local root on the authority host, run
   `ataniq-witness slot-retire --config CONFIG --asked "WORDS"`. Describe
   the disposition of the fenced writer in WORDS. Retain the printed
   retirement receipt digest and exact disposition off-host.

   Preserve the old state and installation records. Prepare an empty home
   root, new seed and TLS paths, and a fresh binding directory. Configure
   the replacement witness in its own fresh directory at **epoch 2**
   (previous epoch plus one). Repeat `identity-init`, pin exchange, the
   outside activation record and prepare/submit/finalize for the replacement.
   Check the new genesis and enrollment receipt, observe the fresh mirror
   and retain its guarded constant as separate evidence.
   [Witness retirement and replacement](authority-host-witness.md#retire-and-enroll-a-replacement)

`status` works offline, including before identity creation. It reports the
presence of the signing key and TLS files, prepared record, binding validation
and ledger head sequence from local replay. A fresh header has sequence 0.
Exit 0 indicates success, 1 indicates refusal, and 2 indicates incorrect usage.

## Observe the mirror

Stop the foreground listener before running
`ataniq-home observe --config FILE [--events N] [--archive FILE]`. Observe
serves witness polls on the configured address, claims a fresh session and
appends synthetic signed assignment events for project `mirror-1`. The default
is three events and the maximum is sixteen. Use `--events 0` after a previous
advance to compare an already archived head. Each invocation claims a session.
Before the next invocation, fence the previous writer and release the claim
through the witness owner channel.

A completed comparison prints the replayed head, retained advance receipt
head, freshly challenged witness head and optional owner archive. It records
the result in the private state file `observation.json`. Differences give
`observation: DISAGREE` and exit 1. After the comparison verdict, observe prints the guarded
constant `managed_starts=0 launches=0`. Both values are zero by construction.
Guard tests check the home command’s transitive imports and scan the home and
enrollment source for direct process starts.

Supply a protected regular archive file with exactly one ASCII line,
`sequence=N head=HEX`, terminated by LF. Use the slot's unsigned decimal
assignment sequence (no leading zeroes) and its 64 lowercase digest digits.
Keep the original signed evidence off-host. The witness CLI in this checkout
prints directory journal position and digest in its status summary. Obtain
the slot head with `ataniq-witness slot-read --config CONFIG --archive-out ARCHIVE`. Copying the
directory position or an enrollment receipt digest will give a disagreement.

## Retire the local home

Stop the active foreground commands. Under the home account, run
`ataniq-home retire --config FILE`. It writes and syncs the empty 0600
`retired` marker in the protected directory containing `binding`. Dedicate
that directory to this installation and keep it outside the restore domain.
The same operation creates `retired` in the old state root and
`HOME_KEY.retired` beside the old signing seed. These two empty 0600 files guard the old root and key path if
the binding configuration changes. Repeat an interrupted retirement to sync
all three markers. Retirement blocks serve (including its preflight),
observe and all three enrollment steps for this installation. Keep the ledger,
receipt, binding, keys and marker together as evidence of the old pairing.

`ataniq-home status --config FILE` still replays the ledger offline. It prints
`retired=true` or `retired=false` and `last_observation=none` until there is
a recorded result. A completed comparison shows `last_observation=agree` or
`last_observation=DISAGREE` with the differences. The suffix
`(stale: ledger head moved)` means the recorded home head differs from local
replay. If observe refuses a home behind, home ahead, fork or retirement, it
records the reason in `observation.json`. Status then shows
`last_observation=refused:` followed by that reason.

### Homes with a version 1 binding

A binding that starts with `{"version":1,` pins the device number (`st_dev`)
in place of the filesystem identifier. It is read as before and never
rewritten, and the home keeps running for as long as that number stays the
same. If it changes, every command that reads the binding gives
`store identity mismatch`. On btrfs a reboot can change it. On other
filesystems a new disk order or volume activation order can.

There is no command that accepts the new number or converts the binding. The
old number can no longer tell the enrolled root from a snapshot. Retire a
version 1 home on btrfs and enroll at the next epoch, before the next reboot if
you can.

**Before you retire a refused home,** confirm that only the device number
changed. Retirement cannot be undone, and `store identity mismatch` also covers
a changed ledger header, wrong keys, the launch log and a replaced path
component. Compare `stat -c %d DIR` and `stat -c %i DIR` for the state root with
`RootDevice` and `RootInode` under `Identity` in the binding. Make the same
comparison for the ledger file, `events.v1.jsonl` in the state root, with
`LedgerDevice` and `LedgerInode`:

- If either inode differs, do not retire. Keep the root as evidence and
  reconcile.
- If a device is the same as in the binding, do not retire either. The number
  did not change, so something else is wrong.
- If both inodes match and only the devices differ, the number changed, or a
  btrfs snapshot or a block-level copy of the whole filesystem (an LVM snapshot
  or a `dd` image) is at the path. Each has the same inodes, so make sure that
  the path holds the original before you retire. `findmnt -T DIR` names the
  mounted device. It must be the original volume: a block-level copy has the
  same UUID. On btrfs, run `btrfs subvolume show` as root on the subvolume that
  holds DIR. It prints a `Parent UUID` line for every subvolume. A snapshot's
  line holds a UUID. A `-` means that the subvolume has none.

A home whose `status` still reports `binding=valid` does not need this check.

To retire the home and enroll again:

1. Stop the home and run `ataniq-home retire --config FILE`. It works although
   the binding is refused.
2. Follow **Retire and enroll at epoch 2** in the
   [owner ceremony](#owner-ceremony) with a new empty state root, new keys and
   a fresh binding directory.
3. Keep the old state root, binding directory, keys and markers unchanged as the
   record of the old pairing.

A reclaim record names the digest of the pinned identity. Version 1 and version
2 bindings use different digest labels, so their digests always differ.

### Version 2 homes on xfs

A version 2 binding has `RootFilesystem`, `RootInode`, `LedgerFilesystem` and
`LedgerInode` under `Identity`. On some filesystems the filesystem identifier
follows the block device number, for example xfs, vfat and f2fs. There a reboot
that changes that number gives `store identity mismatch`. No command accepts the
new identifier. This section holds for every such filesystem, not only for xfs.
On ext4 and btrfs a reboot changes no number, so do not retire a version 2 home
there for this refusal. When you are not sure which filesystem holds the state
root, do not retire either: keep the root as evidence and reconcile.

**Before you retire a refused home,** confirm that only the identifier
changed. Retirement cannot be undone, and `store identity mismatch` also covers
a changed ledger header, wrong keys, the launch log and a replaced path
component. Run `printf '%u\n' "0x$(stat -f -c %i DIR)"` for the state root. It
converts the hexadecimal identifier to the decimal number that the binding
holds. Run `stat -c %i DIR` too, then make the same two checks for the ledger
file, `events.v1.jsonl` in the state root. Compare the results with
`RootFilesystem`, `RootInode`, `LedgerFilesystem` and `LedgerInode`:

- If either inode differs, do not retire. Keep the root as evidence and
  reconcile.
- If an identifier is the same as in the binding, do not retire either. The
  identifier did not change, so something else is wrong.
- If both inodes match and only the identifiers differ, the block device number
  changed, or a block-level copy on another device or another filesystem is at
  the path. Make sure with `findmnt -T DIR` that the path holds the original
  volume before you retire. Then enroll at the next epoch on a device whose
  number does not change between boots, or on another filesystem, as described
  under the configuration.

To retire the home and enroll again, follow the steps in
[Homes with a version 1 binding](#homes-with-a-version-1-binding).

## Managed serving

A managed home serves one enrolled daemon on the home gate socket: it records
the daemon as the holder of each managed project in the ledger, and it issues
signed launch records into its launch log. It issues a record only while a
valid, signed activation record is installed on the host, and starts no unit
and no process itself. The managed commands refuse to run as root.

**Accounts and folders.** The home runs as the home service user, the daemon
as the daemon service user. Keep the state root home-owned and 0700. The
binding directory, outside the state root and outside its restore domain,
holds `binding.json` (the `binding` of the configuration), `launches.head`,
`daemon.pin`, `activation.seen` and, after a retirement, `retired`. Do not
copy these files back from a backup of the state root, or the reverse: the
home compares them with the state root at each start. The gate folder is
created by `tmpfiles.d`, never by the home: owned by the home account and the
gate group, mode 2750, and the daemon account is the only member of the gate
group. In a release build the socket is `/run/ataniq-home/gate.sock`, mode
0660. The home checks the folder before it listens and the gate admits only
a peer with the enrolled daemon's user ID and control group.

1. **Enroll the daemon.** As the daemon account, run
   `ataniqd identity export` and copy the line it prints to a file the home
   account can read: a regular file with one link that only its owner can
   write. Read the daemon unit's control group, for example with
   `systemctl show -p ControlGroup --value UNIT` for the daemon's unit (it is
   a path such as `/system.slice/NAME.service`). With the home stopped, as
   the home account, run

   ```sh
   ataniq-home client enroll --config /etc/ataniq-home/config.json \
     --daemon-pin /var/lib/ataniq-home-records/daemon-export.json \
     --uid DAEMON_UID --cgroup /system.slice/NAME.service
   ```

   The home checks that the authority is the authority of the public key and
   the ledger's (the slot's) authority, that the store is `ataniqd`, that the
   user ID is neither root nor the home account and that the control group is
   a clean absolute path. It writes the 0600 `daemon.pin` in the binding
   directory and prints `daemon_pin authority=A incarnation=I uid=N`. It never
   opens the daemon's state folder. The same pin again prints `daemon pin
   unchanged`. A home serves one daemon: another pin is refused unless you
   pass `--replace`, which replaces it atomically under the exclusive
   installation lock, so it is refused while any home command runs.

2. **Enroll each project.** With the home stopped, as the home account, run
   one command for each project:

   ```sh
   ataniq-home project enroll --config FILE --project NAME --actor WORD --authorization WORD
   ```

   NAME is a lead's project name (lowercase letters, digits and hyphens, at
   most 63 bytes); WORD is one word of printable ASCII: the owner and the
   reference of the approval. The command serves the witness link, claims one
   session, records the enrolled daemon as the managed holder of the project's
   lead row (binding `ataniqd-` and the first 16 characters of its
   incarnation, conversation `managed/NAME`), runs seed, confirm and open in
   that order, advances the witness after each, yields the session once at the
   end and prints one line per step: `project NAME STEP done generation G
   revision R`, or `project NAME STEP already applied` for a step the ledger
   already holds, which changes nothing. A refused step stops the command: the
   steps after it are not tried, and running the command again finishes the
   enrollment. The command holds the exclusive installation lock, so it is
   refused while the home serves, and it is refused before any witness call
   without `daemon.pin`. The first managed command of a home creates its launch
   log.

   A claim that follows a yield (an earlier project command or a
   `serve --managed` run) takes the witness's advance hold, so the command
   prints `project NAME STEP waiting` once, before its first change, and
   retries every 10 s until you acknowledge: on the authority host, read
   `slot-status` and run `slot-reclaim-ack` with its `seen_count` and
   `seen_digest` (see
   [Yield, reclaim and the advance hold](authority-host-witness.md#yield-reclaim-and-the-advance-hold)).
   The first managed command after `client enroll` normally does not wait. A
   command asks for one acknowledgement at most.
   Interrupt the command to stop waiting; it yields all the same.

3. **Give the daemon the home's pins.** After the first managed command, run
   `ataniq-home pins --config FILE`. With a valid binding it prints, after
   `home_tls_pin` and `home_public_key`, the lines `home_key_id`,
   `ledger_authority`, `ledger_store`, `ledger_incarnation`, `ledger_id` and
   `log_id` for the daemon's managed configuration. `log_id=absent` means the
   launch log does not exist yet. A binding that does not match the
   configuration, or a damaged `launches.head`, is refused.

4. **Serve.** Run `ataniq-home serve --managed --config FILE` under the home's
   unit. It takes the shared installation lock as `serve` does, refuses root,
   an internal or mismatched binding and a missing `daemon.pin` before it
   listens, then serves the witness link, claims a session, opens the store,
   starts the witness refresh and only then opens the gate. It prints `home
   serve managed started log_id=L sequence=N` and the activation line of
   `activation show`, which refuses nothing: each `bind-launch` checks the
   record. The gate serves `bind-launch`, `lookup-launch` and `snapshot` to the
   enrolled daemon only, and closes any other peer before reading a byte. A
   bind needs a fresh witness view and a valid record whose epoch is not below
   the one in `activation.seen`; otherwise the home refuses it with
   `witness-stale` or `activation-off` and writes no record. Lookups and
   snapshots are answered whatever the view. Plain `serve` stays the witness
   poll server of the pilot and never opens the store.

**Install assumptions.** The home measures the age of its witness view on
`CLOCK_BOOTTIME` and compares it with `CLOCK_REALTIME`; a disagreement above 5
s makes the view stale. Neither clock reliably counts a hypervisor pause, a
live migration or a snapshot resume, so do not pause, migrate or snapshot and
resume the AI host while managed mode runs, and run the home and the daemon in
one time namespace. A view is fresh for F = 5 minutes from the instant its
challenge was sent; the home refreshes it every 60 s.

**Stop.** On SIGTERM or an interrupt the home stops the gate and waits for
every connection, stops the refresh, then yields its witness session (a bind
in flight finishes its sync first) while the link is still served, waiting at
most 20 s for the witness's receipt, and closes the link. It prints `home serve
managed stopped yielded=true` and exits 0; the next start makes an ordinary
claim. A failed yield prints its reason and the owner's step and still exits
0: the store is closed, and the next start reclaims the session once the
witness's lease ran out. Give the unit `TimeoutStopSec=30`. A pending staged
advance is retried and never yielded.

**When the home stays down.** It prints the owner's step and exits non-zero:
- `witness-fenced`: the witness shows another session or a higher fence. The
  home issues nothing more, closes its store without a yield and exits 1. Read
  `slot-status`, stop and fence any other process or copy of the home's files
  that holds the slot, then start the home again.
- The reclaim policy is off, or the reclaims since the last acknowledgement
  reach the cap: read `slot-status`, explain each reclaim, then acknowledge
  with `slot-reclaim-ack` or release the session with `slot-release`.
- A live lease for more than 15 minutes: another process is renewing it;
  suspect a copy of the home.
- A stage of another session, `HomeBehind`, `HomeAhead`, `Fork`,
  `ClaimUncertain`, any refusal of the launch log or `launches.head`, an
  identity mismatch or a retirement: keep the state root and the binding
  directory as evidence and reconcile; never edit the files by hand. An
  identity mismatch means a plain copy, a btrfs snapshot or another filesystem
  at the path, or a key, ledger header, launch log or witness slot that does not
  match the binding. A version 1 binding, and a version 2 binding on a file
  system whose identifier follows the block device number (xfs, vfat or f2fs,
  for example), also give it for a block-level copy on another device and when a
  reboot changed the device number. Retirement cannot be undone, so make the
  check in the section for your binding first:
  [version 1](#homes-with-a-version-1-binding) or
  [version 2 on xfs](#version-2-homes-on-xfs), which holds for every such file
  system. A version 2 binding on ext4 or btrfs holds no number that a reboot
  changes, and does not detect a block-level copy. On those, and whenever you
  are not sure which filesystem holds the root, do not retire a version 2 home
  for this refusal: keep the root as evidence and reconcile.
- A witness inhibited after an unclean stop: follow the
  [authority-host recovery procedure](authority-host-witness.md#storage-error-and-interrupted-publication).

Before the next ownership change, acknowledge each reclaim and each claim after
a yield with `slot-reclaim-ack`, which lifts the advance hold; turn the policy
off after a reclaim you cannot explain.

**Lost roots.** An older `ataniq-home` opens a managed root's ledger, ignores
the launch log and issues nothing. A lost or rolled-back home root cannot be
repaired in place: retire it and enroll a fresh root, as in
[Retire the local home](#retire-the-local-home) and the epoch 2 step above.
The new root has a new launch log and `log_id`, so run `ataniq-home pins`,
put the new pins in the daemon's managed configuration and start a fresh
registry, keeping the old one read-only. A lost or restored daemon root has a
new incarnation, so its hello is refused and every row names the old holder:
re-pin the daemon with `client enroll --replace`, and enroll its projects
again. There is no command yet that retires one project at the home; until
then, retire the home and enroll a fresh one for the new incarnation.

**Check the activation record.** The home issues nothing until root installs
the owner's signed activation record, its signature and, the first time, the
signer pin, at the fixed paths of the build (no configuration member or flag
names them). After the installation, run `ataniqd activation check` as the
daemon account and `ataniq-home activation show --config FILE` as the home
account. Each reads the record once and prints `activation ok epoch N sha256
HEX digest WORDS`, exit 0. Compare the `sha256` with the one you noted when
you signed, and the two lines with each other. `activation off reason absent`
(exit 3) means no record is installed; `activation invalid reason DETAIL`
(exit 4) names what is damaged or untrusted. `activation show` checks no
member against the home and writes nothing: the home checks the record's
instance, home, witness, phase, scope and epoch at each `bind-launch`.

**Deactivation.** Root removes the record and its signature. The home answers
`activation-off` at the next `bind-launch` and issues nothing more; lookups
and snapshots go on, and running leads keep running and can be stopped.

### In a dev launch build

The dev launch build of the home (`ataniq-home-devlaunch`, from `make
devlaunch-build`) is for the scratch machine only. At every invocation it writes
the dev mark line on standard error, so that standard output keeps what `pins`,
`status` and `activation show` print, and then checks its host and its own
place before it reads its configuration. It exits 1 with one more line, a fixed
code and marker, when:
- its executable is not `ataniq-home-devlaunch` in
  `/usr/lib/ataniq-devlaunch/`, or its path cannot be read: `help` and
  `--help` are refused outside that folder too; or
- the host shows a production marker: the authority host's three folders, the
  production activation record, its signature or its signers file, any entry of
  the production launcher's instances folder, any entry of the production
  executables folder, the production roster anchor, or the executable itself
  under that folder. A marker folder it cannot read counts as present.

`serve --managed` and `project enroll` also refuse, before either opens any
listener or calls the witness, when the production pins file, `/etc/ataniq-devlaunch/production-pins`,
is absent, holds no pin or holds a malformed line, or when it lists the home's
key, the witness key the binding pins or the daemon's key. The file lists one
OpenSSH fingerprint per line (`SHA256:` and 43 characters, the form `ssh-keygen
-l` prints, and the form `pins` prints as `home_key_id=`); blank lines and lines
that start with `#` are skipped. The dev daemon reads the same file for its
seat: a seat pin or the seat gate's key, which `seat-pins` and the gate hold as
64 hex digits, is listed as `SHA256:` and the unpadded standard base64 of the
same 32 bytes. `client enroll`, which opens no witness session, does not run
this check. The home reads the file
as it is: its owner, its mode and its hash against the waiver's
`production_pins_sha256` are checked by the activation reader at each
`bind-launch`.

A release build of the home has none of these checks and starts as before.

The activation record of this build is the dev waiver,
`/etc/ataniq-devlaunch/waiver.json`, read through the same reader as the
release record, and every launch record the home writes names the waiver's
digest in `activation_digest`. The digest is in the waiver's own namespace, so
it can never equal a production record's. `activation show` prints exactly the
line `ataniqd activation check` prints in the same build, so the owner compares
two identical lines.

After the build's compiled sunset the home keeps answering lookups and
snapshots, so that stops can settle, but every `bind-launch` is refused with
`activation-off` and nothing is written. Its gate socket is
`/run/ataniq-devlaunch-home/gate.sock`.
