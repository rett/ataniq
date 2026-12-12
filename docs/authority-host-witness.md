# Authority-host checkpoint witness

On Linux, use `ataniq-witness COMMAND --config FILE`. Give a clean absolute
path to one JSON object. Unknown, duplicate and wrong-case field names are
errors. Store independent public pins in this file. Keep private keys in
separate files under protected directories.

| Command | Account | Result |
| --- | --- | --- |
| `init` | Witness service | Creates signed genesis in a pre-provisioned, service-owned 0700 directory. Prints `witness store initialized` on success. Refuses an existing or interrupted store. |
| `check` | Witness service | Checks local configuration, signing and TLS identity, and published file modes without opening the journal for replay. Prints one line and exits. |
| `run` | Witness service | Opens and re-proves the store, grants the configured home access to one slot, polls outbound and serves the owner socket. |
| `status` | Local root | Verifies a fresh signed status and prints the epoch, directory sequence, predecessor digest, counts and inhibition reason. |
| `acknowledge` | Local root | Sends a pinned, epoch-bound acknowledgement over the owner socket. |
| `enroll-submit --config FILE --prepared FILE --receipt-out FILE [--expect-digest HEX]` | Local root | Checks the signed home request and its pairing, submits it over the owner socket, writes the signed receipt and prints both digests and verified witness status. |
| `slot-read --config FILE [--archive-out FILE]` | Local root | Verifies a freshly challenged read of the configured slot and prints `sequence=N head=HEX`. The optional archive is a new 0600 file containing that line. |
| `slot-status --config FILE` | Local root | Verifies a freshly challenged, signed read of the slot's reclaim bookkeeping and prints one line: see [Yield, reclaim and the advance hold](#yield-reclaim-and-the-advance-hold). |
| `slot-policy --config FILE --auto-reclaim on\|off --asked WORDS` | Local root | Turns automatic reclaim of a lapsed session on or off for the configured slot, against the control position of a challenged status. Prints the verified receipt digest, the setting and the owner's quoted words. When the setting already has that value it commits nothing and prints `policy_set_committed=no reason=unchanged`. `on` is refused until the witness has a ready notice path. |
| `slot-reclaim-ack --config FILE --asked WORDS [--seen-count N --seen-digest HEX\|none]` | Local root | Acknowledges the reclaims and claims after a yield, against a challenged status read the command makes itself. The acknowledgement names the reclaims it covers, the count since the last acknowledgement and the digest of the latest reclaim or claim after a yield, and the witness refuses it if either changed: see [Yield, reclaim and the advance hold](#yield-reclaim-and-the-advance-hold). Lifts the advance hold and restarts the reclaim cap. It acknowledges only with `--seen-count` and `--seen-digest`, the `seen_count` and `seen_digest` of a `slot-status` the owner read: when they differ from the command's own fresh read it is refused and commits nothing. Without them it commits nothing either: it prints `reclaim_ack_committed=no reason=seen-values-required` with the `seen_count=N seen_digest=HEX` (`none` before any) it would cover and the exact command to run with them, says `nothing was acknowledged` and exits non-zero. With both and a match it prints the verified receipt digest, the same `seen_` fields and the owner's quoted words. When there is nothing to acknowledge (no hold and no reclaim since the last acknowledgement) it commits nothing and prints `reclaim_ack_committed=no reason=nothing-to-acknowledge` with the same `seen_` fields, and exits zero. |
| `slot-release --config FILE --asked WORDS` | Local root | After fencing the writer, releases its claimed session against the challenged state. Prints the verified release receipt digest and the owner's quoted words. |
| `slot-retire --config FILE --asked WORDS` | Local root | Permanently retires the challenged slot. The disposition digest is SHA-256 of the exact words. Prints the verified retirement receipt digest and quoted words. |
| `recover` | Witness service, under owner control | Re-proves storage and serves only the owner socket with decisions inhibited. |
| `complete-publication` | Witness service, offline | Finishes publication of one unambiguous staged signed genesis pair and prints `witness publication completed`. |

Exit 0 indicates success, 1 refusal and 2 incorrect usage. A verified status
reporting storage failure, an unclean end or interrupted publication also exits
1. The switch's ordinary decision inhibit allows status to succeed. Local
root needs its own pinned TLS key to administer the witness. The socket's
parent must be a service-owned 0700 directory. Keep that directory, state,
seed and both TLS directories separate from each other and from the fixed switch
guard directory, `/var/lib/authority-host`. Remove the former `guard` key
from existing configurations. Preflight requires a readable guard directory
even when the switch has inhibited decisions. Before startup,
`check` verifies the socket path fits in 107 bytes, its private parent is
writable and the name is free. It leaves the socket untouched. A bind can
still fail at startup. Both cases report `owner socket already present or unusable`.

Build the witness for Linux with the release toolchain. On the development
host, compose the base, seat and notifier release trees as described in
the authority-host README, then copy `deploy/authority-host/witness/.` over the
result before filling the baseline. Add `--bin build/authority-host/ataniq-witness`
to the release build and check the resulting release. The switch uses the
witness's read-only preflight at startup and a challenged local status after
restart. The main process performs preflight before opening the store. A refusal
(exit 1), including a bad configuration, unsafe files, a pin mismatch or a
poisoned store, leaves the service failed. Other failures eligible for restart
are limited to five starts in 300 seconds. After repairing the cause, perform
any required storage recovery, then run `systemctl reset-failed ataniq-witness.service`
and `systemctl restart ataniq-witness.service` by hand. The witness needs no additional enabled unit, port or package.

## Firewall and home listener

The owner installs these two rules, in order, in the host's existing nftables
`inet` output filter. Place them **before** any general accept, including
established traffic and loopback. Substitute the dedicated account's numeric
UID, one home IP address and one TCP port. For IPv6 change `ip daddr` to
`ip6 daddr`. Install only the rule for the chosen family. The final drop
covers both families and all protocols for that UID.

```nft
meta skuid WITNESS_UID ip daddr HOME_ADDRESS tcp dport HOME_PORT accept
meta skuid WITNESS_UID drop
```

In the owner's `ataniq-witness.service.d/egress.conf`, add the corresponding
single address (`/32` for IPv4 or `/128` for IPv6).

```ini
[Service]
IPAddressAllow=HOME_ADDRESS
```

Configure `home_endpoint` as that literal address and decimal port, bracketing
IPv6. Use the canonical address spelling and decimal port without leading
zeros. Use a unicast destination outside loopback and link-local space.
IPv4-mapped IPv6 addresses and zones are refused. Only the firewall restricts
the TCP port. The host no-AI check and witness `check` read the owner’s unit
drop-ins across the system manager’s unit search path, including
`ataniq-witness.service.d`, `ataniq-.service.d` and `service.d`. Together
these files may set one `IPAddressAllow` matching the home address. On a
running systemd host both checks query the loaded unit with
`systemctl show -p IPAddressAllow,IPAddressDeny ataniq-witness.service`.
Its deny list must cover all IPv4 and IPv6 addresses, and its allow list must
match the files on disk. After changing a drop-in, run
`systemctl daemon-reload` before checking it. The owner verifies the live
rules, their order and counters, then records the reviewed ruleset digest
with the release baseline. No DNS allowance is needed.

On the home firewall allow inbound TCP to that listener **only from the
witness's observed source address** and drop other sources for the port.
Set the home link's `TrustSources` to that same host prefix. The home checks
the witness's pinned TLS identity on every connection.

## Provision once, by hand

**Installation is the owner's step.** Keep managed admission closed throughout
setup. Prepare the signed release on the development host, including the
binary built with the following command.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-witness ./cmd/ataniq-witness
```

1. On the authority host create a system account and group named
   `ataniq-witness`, with a locked password, no login shell and no
   supplementary groups. Give neither the seat nor the deploy account group
   membership, write access to unit/configuration files, or access to a
   signing socket. Use a local filesystem supporting flock, keep-size
   fallocate, and durable file and directory fsync.
2. Pre-create `/var/lib/ataniq-witness` and its `store` subdirectory as
   `ataniq-witness:ataniq-witness`, mode 0700. Sync the new directories and
   their parents before provisioning genesis. Keep the signing seed and TLS
   identities outside `store`. Create `/etc/authority-host/witness` under
   root control, traversable by the service. Give the service read access to
   `config.json` (root-owned 0640, group `ataniq-witness`). All ancestor
   directories must be real, protected directories.
3. Create a new Ed25519 witness signing identity using the owner's trusted
   key provisioner. Store the **raw 32-byte seed** in `seed`, owned by the
   service with mode 0600 and one hard link. Record the raw 32-byte public
   key in lowercase hex independently. On the home, provision a different
   Ed25519 ledger signing key under its protected signer account. Transfer
   only its public key to the witness.
4. Create three distinct P-256 TLS identities for the witness, the local
   owner and the home. The verified seat binary's `gate-init --identity DIR`
   produces the supported `cert.pem` and `key.pem` format. Run it under the
   account that will use each key. Direct its fingerprint output to the
   owner's protected pairing record. Use new 0700 folders and 0600 keys. Both TLS directories must deny
   writes by group and others, including when the sticky bit is set.
   The local owner's key and directory belong to root. Use separate keys
   from the seat, gate, notifier and deploy tools.
5. Exchange pins over an independent authenticated channel. At the witness
   record the home's TLS SPKI SHA-256 fingerprint and Ed25519 public key.
   At the home provision the witness TLS certificate as one raw DER certificate
   or the single CERTIFICATE block in `cert.pem` from `gate-init --identity`.
   Set `witness_cert` to the protected copy, verify its SPKI fingerprint, and pin the witness
   Ed25519 public key, exact slot and activation epoch. The witness pins the
   local owner's TLS fingerprint. The local owner pins the witness's TLS
   fingerprint, Ed25519 key and epoch. Verify the values at both devices
   before proceeding. Private keys stay with their principals.
6. On a device outside the witness backup, retain the owner's signed activation
   record with witness identity, signing key, monotonically increasing epoch
   and directory commitment. Record the home key, slot, TLS pins and the
   exact genesis head after initialization. Prepare the host and home
   firewall rules above. Allow the witness to read the switch state
   directory `/var/lib/authority-host` and reserve writes there for the switch.

### Configuration file

Replace the uppercase values locally. The five public-key and fingerprint
values each use 64 lowercase hex digits. The witness directory identity
and the home ledger slot have separate store identifiers. The witness name
is shared. Use nonempty printable ASCII (space through tilde) for witness,
store, incarnation and authority identifiers. Encode the nonzero activation epoch as a decimal string.

```json
{
  "identity": {
    "witness": "WITNESS_ID",
    "store": "DIRECTORY_ID",
    "incarnation": "DIRECTORY_INCARNATION",
    "epoch": "1"
  },
  "slot": {
    "witness": "WITNESS_ID",
    "authority": "LEDGER_AUTHORITY",
    "store": "LEDGER_STORE"
  },
  "state": "/var/lib/ataniq-witness/store",
  "seed": "/var/lib/ataniq-witness/seed",
  "socket": "/run/ataniq-witness/owner.sock",
  "service_tls": "/var/lib/ataniq-witness/tls",
  "owner_tls": "/etc/authority-host/witness/owner-tls",
  "service_tls_pin": "WITNESS_SPKI_SHA256",
  "owner_tls_pin": "OWNER_SPKI_SHA256",
  "home_tls_pin": "HOME_SPKI_SHA256",
  "home_endpoint": "192.0.2.20:7444",
  "signing_public_key": "WITNESS_ED25519_PUBLIC_HEX",
  "home_public_key": "HOME_ED25519_PUBLIC_HEX",
  "notice_socket": "/run/seat-notify/notify.sock"
}
```

`notice_socket`, optional, is the socket of the seat's notifier
(`ataniq-seat-notify`), through which the witness pushes its notices to the
owner's phone: see [The pushed notice](#the-pushed-notice). The witness unit
joins the notifier's group `seat-notify` to reach it, as the seat does; the
notifier's peer check, not the group, decides what the witness may send. The
witness checks the other side too: it counts an answer only from a socket
served by the user `seat-notify`, as the kernel reports it, and on a host
without that user it logs one line and has no notice path. The
value is a clean absolute path shorter than a socket address, and may not
equal or sit inside or above `state`, `seed`, the guard folder, the owner
socket's folder or either TLS folder. `check` validates it and never dials or
looks at the socket. Without it the witness has no notice path: it sends no
notice and automatic reclaim cannot be turned on.

### First activation

Use a verified copy of the candidate release's executable for these first
two calls, before switching `current`. In the examples, `WITNESS` stands for
its absolute path, and `CONFIG` for `/etc/authority-host/witness/config.json`.
Before running `check` by hand, create `/run/ataniq-witness` owned by the
witness account with mode 0700. Systemd creates it on subsequent unit starts.

```sh
runuser -u ataniq-witness -- WITNESS init --config CONFIG
runuser -u ataniq-witness -- WITNESS check --config CONFIG
```

Link the release-managed unit and create the firewall drop-in as local root.
Use ASCII spaces or tabs around directives. The release and host checks report
`unit-syntax` for non-ASCII whitespace, U+200B–U+200F, U+2060 or U+FEFF
anywhere in a unit or drop-in.

```sh
ln -s /opt/authority-host/current/etc/systemd/system/ataniq-witness.service /etc/systemd/system/ataniq-witness.service
```

Before activation, add this exact line to the host emergency stop list
`/etc/authority-host/stop.list`, retaining the other service stops. The
witness validator requires the line even on the first switch.

```text
systemctl stop ataniq-witness.service
```

If a departing unit is `failed`, use the
[reset and retry procedure](#backup-restore-and-rollback).
On first witness activation over an existing seat or notifier deployment,
a missing service inventory holds the decision inhibit. Stop the decision
services by hand, make the original imported release available, run
`ah-switch recover --services-stopped` and retry activation.
[Inventory recovery](../deploy/authority-host/README.md#the-journal-and-recover)

Activate the signed release with the existing switch procedure. Leave the
unit disabled in systemd. The switch's validator checks the unit and its
exact link target under `/opt/authority-host/current`, even on the first
switch while the link dangles. Its reload list starts the unit under the decision inhibit.
The unit's `run` process checks the egress files on disk. The health command
verifies signed local status over the owner socket even if the home is offline.
Neither operation calls `systemctl`. The post-switch host no-AI check queries
systemd for the loaded unit's effective grants before decisions resume. Without the egress drop-in the service can pass this local health
check while the unit denies all IP traffic. The host no-AI check reports
`NOTE witness egress drop-in missing: home unreachable`.
Verify the effective account and restrictions, the output filter and the
absence of a witness IP listener. Run `WITNESS status --config CONFIG` as
local root. Fresh genesis reports sequence 1, zero slots, receipts and fences.

### Enroll the home

Use protected transfer directories on both devices, outside witness state
and separate from the private keys. Keep the home ledger and signing key on
the home throughout the ceremony. Keep managed admission closed. A new
enrollment and a fresh home observation require the decision inhibit to be
clear. Check `ah-switch status` for `decisions: not inhibited`. If the inhibit
is held, follow the switch recovery procedure below. An exact retry of the
latest committed enrollment can still return its original receipt during
inhibition.

1. As the home account, run
   `ataniq-home enroll prepare --config HOME_CONFIG --out prepared.json`.
   Read the printed `prepared_sha256` on the home device. Keep the original
   and transfer the exact file to the authority host over an authenticated channel.
2. As local root on the authority host, substitute the hex value read on the
   home device for `HOME_DIGEST` and run

   ```sh
   WITNESS enroll-submit --config CONFIG --prepared prepared.json --receipt-out receipt.bin --expect-digest HOME_DIGEST
   ```

   The command prints `prepared_digest` and checks the comparison before it
   contacts the witness. A mismatch stops enrollment. Check the transfer and
   the digest on the home device. On success the command publishes the raw
   signed receipt in a new 0600 file, prints `receipt_digest`, then prints
   the signed directory status summary. For the first enrollment, expect one
   slot. Archive the receipt, digests and status line with the off-host record.
   After an interrupted submission, replay the identical Prepared with the
   same home digest and a fresh receipt filename to recover the same receipt.
   If the slot has advanced since enrollment, the receipt records the original
   enrollment and the status line reports the current directory position.
3. Return the exact receipt to the home. As the home account, run
   `ataniq-home enroll finalize --config HOME_CONFIG --prepared prepared.json --receipt receipt.bin`.
   Finalize verifies the receipt and ledger identity and publishes the binding.
   Compare its `receipt_digest` with the owner's archived value. Verify that
   a fresh signed read agrees with home replay before opening managed admission.
   [Home enrollment and recovery](home.md)

## Yield, reclaim and the advance hold

These witness operations let a home hand its session back after a clean stop
(`yield`) or take a silent one back after a crash (`reclaim`), so that a reboot
of the AI host does not wait for the owner. Nothing here changes how an older
home works: the read, claim and advance records and their receipts keep their
exact bytes, and the new kinds are additive. A witness built before this
refuses the new kinds, so switch the witness first and the home second. The
owner decides when to rely on them. Until the owner turns the policy on, the
witness behaves as it did.

**What the witness checks for a reclaim**, in one transaction: the slot policy
is on; the witness's notice path is ready in this run (it is not saved, so a
witness that restarts with the path broken refuses with `notice-not-ready` even
though the policy is on, and keeps replaying its journal); the state in the
statement equals the current state and a session is present; the session has
been silent for at least L, **7 minutes** on the witness's own clock (a
restart of the witness, and every claim, reclaim, advance and session-signed
read, restart the lease); the reclaim counter is exactly the slot's recorded
count plus one; the stated class (`reboot` or `restart`) matches the
comparison of the boot identifier with the one recorded at the last claim or
reclaim (when none is recorded the class is accepted and recorded as
`unverified`); fewer than 3 reclaims since the owner's last
acknowledgement; the new session key was never used on the slot; the witness
is not inhibited; and the launch-log head is not below the highest sequence
the witness saw for that log. A yield, a reclaim and the new claim form all
carry that head. The home chooses the identifiers they carry (the boot
identifier, the launch log's identifier and the supervisor's invocation
identifier) and the owner reads them on a terminal, so the witness accepts
1 to 128 bytes of printable ASCII without a space and refuses anything else
as an invalid request. The head of the assignment ledger never changes on a
reclaim or a yield. An honest home that comes back renews the lease with a
session-read and loses nothing.

**The advance hold.** A reclaim, and an ordinary claim that follows a yield
rather than the owner's release, put the slot under a hold. The session may
read, and launches resume, but the witness refuses an `advance` with
`hold-unacknowledged` until the owner acknowledges. The hold belongs to the
slot, so a yield and a new claim do not clear it. A copy of the home's files
therefore cannot change ownership without the owner, however the session was
obtained.

**The owner's steps.**

1. Run `WITNESS slot-status --config CONFIG` as local root. The line reports,
   in order, `auto_reclaim` (`on`/`off`), `notice` (`ready`/`not-ready`),
   `hold` and `hold_next_claim` (`yes`/`no`), `reclaims` (all on the slot),
   `reclaims_since_ack` and `cap`, `last_class` (`reboot`, `restart`,
   `unverified` or `none`), `boot_id` and `previous_boot_id`,
   `last_reclaim_receipt` (the digest of the latest reclaim or claim after a
   yield), `launch_logs` (how many launch logs the witness has seen),
   `last_launch` (`"LOG"@SEQUENCE`; `boot_id`, `previous_boot_id` and the log
   identifier are printed in double quotes, so a name can never end the line),
   `lease_remaining_seconds`, and `control_revision` and `control_receipt`
   (the owner's control chain, below), and last `seen_count` and
   `seen_digest`: the same values as `reclaims_since_ack` and
   `last_reclaim_receipt` (`none` before any), in the spelling of the options
   of step 3, to copy across as they are.
2. Check the pushed notice (the phone shows one for each reclaim, each claim
   after a yield and the first advance held for you; see
   [The pushed notice](#the-pushed-notice)) and the home's own record of what
   happened. A reclaim you cannot explain is a reason to turn the policy off and to look
   for a copy of the home's files.
3. Run `WITNESS slot-reclaim-ack --config CONFIG --asked "WORDS"
   --seen-count N --seen-digest HEX`, with the `seen_count` and `seen_digest`
   you read in step 1 (`none` when the digest says `none`) after checking the
   reclaims they stand for. The acknowledgement covers exactly those reclaims:
   a reclaim or a claim after a yield that landed since you read does not move
   the control position, so the witness compares the count and the digest as
   well and refuses with `reclaims changed since you read slot-status; read it
   again and repeat the command with the new --seen-count and --seen-digest`.
   Run without the two options, the command acknowledges nothing: it reads the
   slot afresh, prints `reclaim_ack_committed=no reason=seen-values-required`,
   the `seen_count` and `seen_digest` it would cover and the exact command to
   run with them, says `nothing was acknowledged` and exits non-zero. That
   printout is a convenience, not the check: read it as you read step 1 before
   you run what it prints. A successful acknowledgement lifts the hold and
   restarts the cap of 3, and both values are signed into its receipt as what
   it covered. The count carries on: the next reclaim states the recorded count
   plus one.
4. Turn the policy on or off with `WITNESS slot-policy --config CONFIG
   --auto-reclaim on --asked "WORDS"` (or `off`). The witness refuses `on`
   until its notice path is configured and a test notice was delivered. The
   order: set `notice_socket` in the configuration, restart the witness, see
   the test notice "Witness notices reach this phone" on the phone and
   `notice=ready` in `slot-status`, then run `slot-policy --auto-reclaim on`.
   Before that the command answers `automatic reclaim stays off: the witness
   has no ready notice path; check notice_socket and that the phone showed the
   test notice`; `off` always works.

**The owner's controls have their own chain.** `slot-policy` and
`slot-reclaim-ack` do not touch the slot's state. A running home proves its
place with the state's revision and last receipt digest, and any difference
there is a lost fence, so an owner command that moved them would stop the
home's next advance. The controls keep a control revision and a chain of
control receipts of their own, and each command compares against the
`control_revision` and `control_receipt` of a challenged status read that the
command makes itself, not against anything the owner read earlier. A policy
change or an acknowledgement therefore never stops the running home's next
advance, nor an older home's. The advance hold itself stays enforced at the
witness. If the controls changed between that read and the command, the command
answers `reclaim controls changed since they were read; read them again and
repeat the command`; `slot-release` and `slot-retire` keep their own refusals,
against the slot's state. A reclaim does not move the control position, so a
`slot-reclaim-ack` is also bound to the reclaims the owner saw, as step 3
says: the control position cannot tell it that a reclaim landed after the
owner read status, the count and digest can.

**What stays with the owner.** The home stays down and prints the action when
the policy is off or the cap is reached; when the lease stays live for more
than 15 minutes (another process is renewing, so suspect a copy); when the
launch-log head is behind; or when L does not cover the home's freshness
bound. A durable witness that ended uncleanly is inhibited until the owner has
checked its storage and run `acknowledge`, so a power loss on both hosts at
once still needs the owner. Reclaim does not change the rule that only the
owner's `slot-release` ends a session the holder did not yield.

### The pushed notice

The witness tells the owner's phone, through the seat's notifier, about every
change of ownership the owner has to acknowledge. It sends one of five kinds,
and the phone shows a fixed text for each:

| Kind | When | The phone shows |
| --- | --- | --- |
| `test` | At every start of `run`, until a notice is delivered | Witness notices reach this phone |
| `reclaim` | Every reclaim | Home session reclaimed: acknowledge at the authority host |
| `reclaim-resumed` | A reclaim whose home resumed a staged change | Home session reclaimed with a resumed change: acknowledge at the authority host |
| `claim-after-yield` | Every claim that follows a yield | Home restarted after a clean stop: acknowledge at the authority host |
| `hold` | The first advance refused under a hold, once per hold | An ownership change waits for your acknowledgement at the authority host |

The notice carries the kind and nothing else: no slot, home, boot or launch
identifier, digest or count. The details are in `slot-status`. A tap opens the
seat's card list. An exact retry of an operation sends nothing again, and
neither does a claim after the owner's `slot-release`, which needs no
acknowledgement. A reclaim whose answer to the home was lost, or that a later
settle resolved, is still noticed. A restarted witness does not repeat the
notices of what was already there when it started; the first advance refused
under a hold still unacknowledged sends one `hold`, which also covers a notice
that was still pending when the last run stopped.

**Readiness.** A notice is delivered when the notifier answers that the push
service accepted it for at least one of the phone's subscriptions. The phone
cannot confirm a notice silently, so the push service's acceptance is the
proof. The test notice at each start makes the path ready when it is
delivered; any delivered notice keeps it ready. A notice that is not delivered
(the notifier down, refusing the witness, answering an error, having no
subscription or a socket not served by `seat-notify`) makes the path not ready
and stays pending; the witness tries the pending notices again every 5
minutes, and a later delivery makes the path ready again. While it is not ready, `slot-status` says `notice=not-ready`,
`slot-policy --auto-reclaim on` is refused and, with the policy on, a reclaim
is refused with `notice-not-ready`: a reclaim the owner cannot be told of is
not made. Sending is never on the home's turn: a slow or absent notifier never
delays or fails a witness operation. The witness's notices have their own
bound at the notifier, 12 pushes an hour, apart from the cards'.

A witness without a notifier, such as the dev witness of the scratch machine,
has no `notice_socket`: its notice path stays not ready and its policy stays
off. A claim after a yield needs no policy.

## Outage or uncertain delivery

If the witness, home endpoint or private link is down, suspend new managed
admission and publication that require a fresh witnessed head. The seat and
notifier continue their own functions. An existing route may still be active.
An offline writer or a lost reply gives no authority to replace it.

Retain the exact staged intent, mutation ID, digest and expected state. On
reconnect, use a new challenged read for that ID and match any returned
receipt to the saved intent. A historical receipt records a past commit.
Check the current fence and head before publication. If a read cannot
establish the outcome, use the authorized link's `Settle` for that ID and
epoch, or preserve the ambiguity for an owner decision. Never invent a new
request ID to bypass an unresolved mutation.

## Storage error and interrupted publication

1. Close home admission, fence any active routes and preserve an evidence
   copy including hidden files, `journal.v1`, `witness.lock`, and both marker
   files if present. With an unclean stop, normal startup can re-prove the
   store and sign status with reason `unclean process end`. A live write
   error can stop the signer itself. A poisoned store refuses normal startup.
2. Stop `ataniq-witness.service` and check the storage device, filesystem,
   space and durability before attempting repair. Keep the original evidence
   and all external receipts. Leave markers and partial data intact.
   To inspect a provable store, start the following command under the witness
   UID, attended, with the regular unit stopped. If systemd removed its runtime
   directory, recreate `/run/ataniq-witness` owned by the service, mode 0700.
   Confirm any stale Unix socket has no live owner before removing **only**
   that socket. The recovery process holds the store and key locks and serves
   only local owner requests.

   ```sh
   runuser -u ataniq-witness -- WITNESS recover --config CONFIG
   ```

3. From a second local root terminal, run `WITNESS status --config CONFIG`.
   Compare its verified head, reason and counts with the independent record.
   If signed status reports `interrupted publication`, preserve the staged
   files and keep home admission closed. `acknowledge` always refuses staged publication.
   Stop the attended recovery process and keep the regular unit stopped.
   After identifying exactly one staged journal and its staged or
   already-published index, run `WITNESS complete-publication --config CONFIG`
   offline as the witness account. It verifies the pinned signed genesis and
   exact index, publishes the pair, then reopens and verifies the published
   names. Run `check`, start the verified unit and compare fresh signed status
   with the independent record before resuming admission. This completes the
   interrupted-publication procedure. An ambiguous pair, torn frame, corrupt
   receipt, missing partner or legacy format needs preservation and owner
   reconciliation before fresh provisioning. A second `init` cannot repair
   an existing store.

4. For a storage error or unclean process end, repair storage and reconcile
   the evidence. Keep home admission independently suspended. In the owner's
   root session run `ah-switch status`.
   If a transaction is open, including a journal held in the inhibit, end the
   attended witness process before running `ah-switch recover`. Recovery can
   reload services. Follow the switch's recovery procedure until the transaction
   settles, inspect the outcome, then re-establish attended witness recovery
   with the regular unit stopped.

   A healthy switched release normally has its guard cleared by the switch.
   If a plain inhibit remains, first verify the active release and that it is
   safe for **all** decision services to resume. With no open transaction, the
   owner can run `ah-switch inhibit-clear --asked "WORDS"`, recording what was
   checked. Never remove `decisions.inhibit` by hand. Confirm `ah-switch status`
   reports `decisions: not inhibited` before running
   `WITNESS acknowledge --config CONFIG`, then request fresh signed status.
   A lost acknowledgement reply requires a fresh status read before deciding
   to retry. Recovery mode remains service-inhibited after acknowledgement.
   End the recovery process cleanly, start the verified unit and check status
   again before restoring home admission.

## Backup, restore and rollback

Stop the service and back up the complete store, including hidden files.
Back up the signing seed separately, encrypted and in the owner's offline custody.
Keep private TLS keys out of the store backup as well. Retain verification keys and
owner-signed activation records outside that backup. Keep signed receipts
and challenged sequence/digest observations outside the witness after each
accepted pilot transition. A status line is a verified summary. Retain the
actual signed receipts when independently verifiable evidence is needed.

After a known restore, isolate all copies of the signer and store, keep
managed admission closed, and fence the old identity before using any key
to inspect the evidence through attended `recover`. Never reactivate the old
seed beside a live instance. Returning a restored store to service requires
a fresh identity and a higher externally recorded epoch. A directory lock
and key-file lock protect only those particular filesystem objects. A copied
directory and copied key can sign conflicting histories. Replay detects a
journal suffix missing from just one file. Matching truncation of **both**
files at a commit boundary, or a whole-directory restore, can hide later
mutations, releases, retirements and settlement fences. A forgotten fence
may allow the same mutation ID to commit later.

A lower signed sequence or a different digest at the same observed position
exposes a conflict with the outside record. A larger sequence alone does
not establish continuity. If all surviving evidence ends at the same older
prefix, later activity is undetectable. Reconcile the home journal, exact
receipts, tombstones, fences and owner record. Preserve the evidence, fence
the old identity and provision a fresh identity at a higher externally
recorded epoch. A new epoch fences future requests. It cannot reconstruct
the missing interval. [Durable storage contract](../internal/checkpoint/durable/doc.go)

Before rolling back across the change that pinned the guard directory, edit
`/etc/authority-host/witness/config.json` for the target binary. The older
`ataniq-witness` requires `"guard": "/var/lib/authority-host"`. Restore that
key before switching to the older witness. Remove it before switching back
to the binary with the pinned guard.

For an upgrade or downgrade, keep the seat, notifier and witness stops
in the host list. This includes `systemctl stop ataniq-seat-notify.service`
when departing an older release whose own list omitted the notifier.
Use the updated host switch helper throughout rollback and recovery. Older
helpers use a strict JSON reader and cannot read the new inventory fields.

For a software rollback use the signed switch procedure
`ah-switch --rollback-to previous`. The switch runs the host stop list before reloading the target.
It also runs the departing release’s stop list when that release still verifies. If a stop fails, decisions
stay inhibited. Correct the cause and retry the rollback. A target that carries the witness restarts its own
binary against the existing store. Verify storage-format compatibility,
pins, epoch and signed status before resuming admission. When returning to a
release without the witness, confirm it is stopped. Keep its single-unit
stop command in the host list. A stop reporting exit 5 still requires
the manager to confirm that the canonical unit is inactive or absent.
If the departure check reports `failed` for the witness, run
`systemctl reset-failed ataniq-witness.service` and retry the same switch or
rollback. For a failed seat or notifier, use the reported unit name
(`ataniq-seat.service` or `ataniq-seat-notify.service`) in that command.

Departure checks query the system manager. Release checks and switch import
refuse services, templates and service drop-ins under `etc/systemd/user/`
with `user-service`.
The switch records the verified service names in the transaction journal
and the current release’s names in `deploy.json`. A shipped service drop-in
such as `worker.service.d/10-start.conf` records `worker.service`, even if
the host provides the unit file. If rollback stalls on a missing inventory,
follow the same recovery procedure as for [first activation](#first-activation),
then retry the rollback.
Preserve witness state and keep dependent homes
suspended until an appropriate release is active again. The no-AI listener
check continues to check the witness account after its unit link is removed.

## Retire and enroll a replacement

Drain the old home, fence every former writer and route, and record the
disposition of outstanding work. As local root, run
`WITNESS slot-read --config CONFIG --archive-out ARCHIVE` to capture the final
assignment head. If the writer still holds a session, run
`WITNESS slot-release --config CONFIG --asked "WORDS"`, describing the fence.
Then run `WITNESS slot-retire --config CONFIG --asked "WORDS"` with the owner's
disposition. Keep the printed receipt digest and exact words in the off-host
record. Each mutation uses a fresh ID and the exact challenged state. The owner can retire after losing the home's key.

Stop the old instance cleanly and preserve its store and verification keys.
For the replacement prepare a fresh home key, store, incarnation and ledger
ID. Use a fresh witness directory and identity with a higher activation epoch
for the new home pin. Repeat both directions of the pin exchange and the
create-only enrollment above. Check the new genesis and receipt against the
owner's outside record before reopening admission.

## Render-broker anchor

The anchor lives inside the existing authority-host witness service. The
witness polls the relay on the AI host using its existing service certificate,
Ed25519 signing key and activation epoch.

1. As the owner on the authority host, add one accept line before the
   witness UID's final drop in the existing nftables output filter, in the
   persistent ruleset. Use the numeric witness UID. For IPv6 substitute
   `ip6 daddr`. The service's existing address allowance covers the relay.

   ```nft
   meta skuid WITNESS_UID ip daddr HOME_ADDRESS tcp dport ANCHOR_PORT accept
   ```

   As for the home rule, verify the live rules, their order and counters.
   Capture the reviewed ruleset with `sudo nft list ruleset > nft.txt`.
   [Release baseline procedure](../deploy/authority-host/README.md#filling-the-allowlists)

2. Fill the release tree with `ah-release baseline` (`--nft nft.txt`) and the
   approved unit and port lists, from a source whose witness knows the anchor
   kinds. Build it and switch to that one signed release, which carries both
   the anchor-aware witness and the new `share/nft.digest`. Keep the existing
   home configuration through the switch. Do this in the same sitting as step
   1 and do not reboot in between: until the switch, a post or full no-AI
   check (one runs at every boot) reports `HIT nft ruleset digest-differs`
   and inhibits the witness's decisions, broker reads and advances included.
   Use the active release's `bin/ataniq-witness` for the commands below.
   `CONFIG` is the absolute path to the witness configuration.
   [Release switch procedure](../deploy/authority-host/README.md#putting-a-release-on-the-host)

   ```sh
   sudo ah-fetch --second-builder-digest DIGEST RELEASE_ID
   ```

3. Add this top-level member to `CONFIG`. Use the canonical literal IP from
   `home_endpoint` and the relay's separate decimal TCP port. Bracket an IPv6
   address. Replace `RELAY_TLS_PIN` with the independently verified lowercase
   hex SHA-256 of the relay's TLS public key (SPKI). It must be distinct from
   the home, witness service and owner TLS pins. The poll interval is in
   milliseconds, with a minimum of 25.

   ```json
   "anchor": {
     "endpoint": "HOME_ADDRESS:ANCHOR_PORT",
     "tls_pin": "RELAY_TLS_PIN",
     "store": "/var/lib/ataniq-witness/anchor",
     "poll_interval_ms": 1000
   }
   ```

4. As root, stop the witness. Create the dedicated, empty anchor directory
   owned by the witness account, mode 0700. Sync it and its parent. Initialize
   it once as the service account, then start the existing unit.

   ```sh
   systemctl stop ataniq-witness.service
   install -d -m 0700 -o ataniq-witness -g ataniq-witness /var/lib/ataniq-witness/anchor
   sync -f /var/lib/ataniq-witness
   runuser -u ataniq-witness -- /opt/authority-host/current/bin/ataniq-witness init --anchor --config CONFIG
   ```

   Initialization prints `anchor store initialized`. With the witness
   still stopped, provide its private runtime directory for the check.

   ```sh
   install -d -m 0700 -o ataniq-witness -g ataniq-witness /run/ataniq-witness
   runuser -u ataniq-witness -- /opt/authority-host/current/bin/ataniq-witness check --config CONFIG
   ```

   After `witness check ok`, start the witness.

   ```sh
   systemctl start ataniq-witness.service
   ```

5. With the witness running, enroll the broker as local root. Take the whole
   OpenSSH key line following `broker_public_key` in the broker's journal.
   If the broker has yet to make its key, do the relay start and first broker
   start in the [AI-host sitting](render-broker.md#anchor-sitting) now.

   ```sh
   ataniq-witness anchor-enroll --config CONFIG --broker-key 'ssh-ed25519 BASE64'
   ```

   The reply is `slot=FINGERPRINT fingerprint=FINGERPRINT`. Compare both
   values with the independently recorded `broker_key_id` from the AI host.
   Continue only on an exact match. Keep the slot fingerprint for status and
   retirement.

6. As local root, read the slot using the fingerprint you kept.

   ```sh
   ataniq-witness anchor-status --config CONFIG --slot FINGERPRINT
   ```

   Before its first advance the slot reads
   `slot=FINGERPRINT sequence=0 head=none generation=0 count=0 retired=false`.
   Later reads show the held sequence and head, broker generation, number of
   accepted advances for this slot and retirement flag. If enrollment or
   retirement loses its reply, check status before acting again. A key can
   be enrolled only once in this store. During a release switch the decision
   guard inhibits broker reads and advances as well as enrollment and
   retirement. The owner can still inspect slot status.

   If an anchor write fails, `anchor-status` exits with
   `anchor store broken: storage failure, reopen required`. The witness
   stops answering broker reads and advances until the store is reopened.

**Before rolling back to a release whose witness predates the anchor**, the
owner must remove the top-level `anchor` member from `CONFIG`. Keep the anchor
store directory intact. The older witness rejects unknown configuration
members and would refuse to start, stopping home checkpoints. With the member
removed, brokers that require the anchor refuse to start. Running brokers
stop accepting new paid calls within 24 hours of their last verified contact.

**If the configured anchor store fails to open**, the witness exits with
status 1 before it can serve home checkpoints. The unit's
`RestartPreventExitStatus=1` keeps the witness down. As owner, check
`systemctl status ataniq-witness.service` and identify the cause.

- If the store was never initialized, follow step 4 above to run
  `init --anchor` as the witness account with the witness stopped.
- If the store belongs to a different signing key or epoch, follow
  “When re-provisioning the authority witness” below.
- If the store is damaged, check the storage and preserve the damaged store
  as evidence. Never delete it. With the witness stopped, restore the
  authority's own anchor store from a clean backup of its `journal` and
  `tip` taken together, or initialize a replacement store. A replacement
  store requires every broker to start over with fresh state and a fresh
  key. Never enroll an existing broker key in the replacement store.

To resume home checkpoints during repair, remove the `anchor` member from
`CONFIG`, preserve the store and start `ataniq-witness.service` again.
While `anchor` is removed, anchored brokers refuse to start. Running anchored
brokers halt new paid calls within 24 hours of their last verified contact.

**If the AI host's broker state was restored behind the anchor**, the only
way forward is to start over. Fence the broker and retire its old slot as
local root on the authority host.

```sh
ataniq-witness anchor-retire --config CONFIG --slot FINGERPRINT
```

The reply is `slot=FINGERPRINT retired=true`. On the AI host, as root, move
the old broker and local witness state aside. Never delete evidence. Start
with empty state so the broker makes a new key. Enroll the new key, compare
the fingerprint, re-pin it on Qargi's side and re-issue envelopes. There is
no command that accepts restored state. [AI-host recovery](render-broker.md#anchor-sitting)

**When re-provisioning the authority witness**, the old anchor store will
not open under a new signing key or epoch. As at capacity, fence every
broker and retire its slot before replacing the witness. Preserve the old
store and initialize a new one. Update `render-anchor-pins` on each AI host,
make fresh broker keys from fresh state, enroll them in the new store,
re-pin them on Qargi's side and re-issue envelopes for every broker.
[Broker start-over procedure](render-broker.md#anchor-sitting)

**If the authority host's own anchor store was restored from backup**, its
held mark can be older than the broker's real state. If the broker's journal
contains that mark, its anchor checks pass. The anchor protects less until it
advances again. For a clean backup, stop the witness and keep the anchor
`journal` and `tip` together from that same stop.
