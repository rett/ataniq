# Offline terminal qualification

Evidence belongs to the exact build tested. None of these checks qualifies
a live managed launch.

| Evidence in this repository | Claude Code | Codex |
| --- | --- | --- |
| Recorded screens for continuity tests | 2.1.325 | 0.169 (alias 0.169.0) |
| Historical file previews and unrecorded launch policies | 2.1.332 | 0.172.0 |
| Recorded screens and status reports for the [injection library](lead-injection.md#claude-21351) only, and managed settings for dev launch builds only, with no build declaration and no release policy | 2.1.351 | none |
| Candidates with no build declaration, managed policy or recordings | none | 0.178.0 |

## Scratch terminal continuity

On Linux the coordinator can run the scratch regression with a local PTY
and private Unix sockets.

```sh
make doctor
sh scripts/go-tool.sh test ./cmd/ataniq-console/ -count=1 -run '^TestTerminalContinuity$'
```

`TestTerminalContinuity` uses the [scratch attach](terminal-console.md#attaching-to-a-holder)
console model and a real holder session. The test holds the daemon lock
and registers tickets itself. No daemon runs.
The PTY child is the test binary in fake-agent mode. It prints the recorded
`idle-after-turn.txt` screen for each of the two [terminal builds](../packs/README.md)
with screen evidence, 2.1.325 and 0.169 (banner alias 0.169.0). Claude Code
2.1.351 has recorded screens but no build declaration, so it is not one of them.
`TestTerminalFixtures` checks the same file digests, declaration sources,
build spellings and pane snapshot restore without a PTY or socket.
It also checks that the prompt alone, which quotes `ACK N`, fails the
answer check for each recording.

On attach and reattach, the viewer and scratch writer must see the build
banner, footer and exactly one copy of the recorded answer fragment
(`gets ACK N as the whole` for 2.1.325 and `• ACK N` for 0.169).
The viewer tries keys and paste, then detaches. The writer advances a
screen marker while the viewer is away, then detaches too. The test
checks clean detach events, empty client slots, the same live child, lead
and epoch, and refusal of each spent ticket. Fresh tickets restore the
updated screen. Both consoles must show exactly the writer's `abc` echoes
in order, with no old marker or duplicate banner. The holder must count
zero refused viewer inputs because the console should send none.

## Separate managed checks and limits

The coordinator can run the [desk viewer regression](../cmd/ataniq-desk/continuity_linux_test.go)
on Linux with private sockets and the static test renderer after `make doctor`.

```sh
sh scripts/go-tool.sh test ./cmd/ataniq-desk/ -count=1 -run '^TestDeskTerminalContinuity$'
```

`TestDeskTerminalContinuity` uses a fake control peer and the same two
digest-checked recordings. Each open sends the first half of the recording
in a snapshot, under a private window title, and the rest as later output.
The snapshot comes from the terminal pane code that the holder uses. The
desk restores the first half from the snapshot and draws the rest from the
output. It never draws the title. Detach clears the pane. Stale epoch,
wrong lead and writer greetings each fail closed. Reopening the same
selection shows the later marker, banner and answer once each. Changing
only the directory intent closes the stream. The peer sees five view
opens and no control action. The greeting matches viewer role, lead and
epoch. The intent comes from the directory and the provider stays unverified.

The desk's restore tests are in the same package. Run them with
`-run '^(TestDeskQuietReattach|TestDeskPipeResync|TestSnapshotStreamInterruption|TestManagedSnapshotOrder|TestSnapshotDeadlines)$'`.
They use a simulated control peer and the confined test renderer, as above.
No real holder, daemon or provider takes part. The snapshots come from the
same pane code, not from a live lead.

- `TestDeskQuietReattach` opens the view four times on a quiet lead. The
  stream carries a snapshot only, or a snapshot and some output. The pane shows
  the holder's own text each time, with the full pane height. Output that
  follows a snapshot lands where the holder's cursor was.
- `TestDeskPipeResync` uses a screen larger than the pane, whose snapshot
  takes several frames. After a resync notice the old picture goes and the row
  says `waiting for screen`. The replacement then matches the holder's text.
  A fresh view shows the same screen. Pane widths of 80, 96 and the test width
  cut the picture and do not change it. Rows hidden above are counted, and the
  window title is not drawn.
- `TestSnapshotStreamInterruption` ends a live view in eight ways: a lost
  connection, also inside a snapshot, an end line inside a snapshot, a line
  left out, a line that is not a frame, an end line, an exit frame and a
  killed renderer. It checks the end state of each, and that the selection row
  shows its text. An exit frame ends the view as `lead ended`, also before the
  first snapshot, and also when its content does not decode, because the desk
  does not read it. The test sends an end line with each reason the daemon can
  give, also before the first snapshot. Only `closing` ends the view without a
  reason on the desk. `holder-ended` ends it as `view ended by the holder`, unless the
  holder had sent a notice with the reason `too-slow` or `stalled` first: the
  test sends each of those before the end line, also before the first snapshot,
  and the view then ends as `view connection lost`. In these cases the desk
  always reads the notice. A desk that reads nothing for longer than the holder
  waits gets no notice, and its view ends as `view ended by the holder`, although
  the holder dropped it as too slow. See
  [the screen of a view](desk-control.md#the-screen-of-a-view) for the holder's
  waits. Every other reason ends it as `view connection lost`. The next open of
  the same lead shows the screen again.
- `TestManagedSnapshotOrder` sends the frames of a holder in order, with a
  second snapshot at the same position after a resync, and checks the second
  screen at its new width. It then breaks one rule at a time, such as a
  snapshot or output that nobody asked for, a position that goes back, a check
  or size out of place, a second greeting or a writer role. The same stream
  stays open without the bad frame. With it the view ends as
  `view connection lost`.
- `TestSnapshotDeadlines` checks the time limit of a snapshot, from the start
  of the view and from a resync. A snapshot that does not arrive, or does not
  finish, ends the view as `screen not received`, and not before the limit.
  Notices that keep coming do not extend the limit. The test uses a limit of
  300 milliseconds, not the shipped 30 seconds.

`TestDeskAgainstHolderService`, in the same package, joins the desk's view to
the real holder service through the daemon's own view relay. The service makes
every frame from a real terminal, in which a scripted program stands for the
lead. The cases are a quiet lead, output with split sequences, the service's
checks, size changes, a resync, a desk that is too slow, a detach with a new
view, the exit of the lead and a holder that stops. After the exit of the lead
the view must end as `lead ended` with no picture left, and the service's last
frame must be its exit frame. For the desk that is too slow, the test holds its
reads back until the service has counted a resync and then a disconnect. The
view must end as `view connection lost` with no picture left, because the
service sent its notice that the desk was too slow before it closed the
connection. The test lets the desk read again at once, inside the service's wait
for that notice. No case here keeps the desk silent past that wait, so the end
`view ended by the holder` for a desk that was too slow is not exercised in this
package. For the holder that stops, the test closes the service while the
lead still runs, which stands for a holder that is signalled before its lead
has ended, or killed. The view must end as `view ended by the holder` with no
picture left, and the service must not have sent an exit frame or a notice that
dropped the desk.

The holder is a scratch one, which refuses the binding in the relay's greeting,
so the test takes that out. The holder's binding checks are therefore not
covered here. The view tokens and the directory are the test's own, and no
provider takes part.

Two sets of tests in `./cmd/ataniq-holder/` check that a managed holder lets its
service send the exit frame before it closes, both over a real terminal.
`TestManagedTerminalEnd` has a service of the test's own that returns when the
test lets it. The `TestManagedViewer` tests attach a viewer to the real service,
one that reads and one that never does. The test plays the launcher and the
starter in both.

- `TestN4ViewRelay` in the holder service, daemon and attach client checks
  viewer-only behavior and fresh snapshots in separate harnesses.
  `TestManagedViewHolders` checks the bound viewer ticket for a released launch.
- At the [desk](desk-control.md), `TestDeskStatusEvidence` checks window
  status against the selection. The `TestDeskIdentity` cases distinguish
  directory epoch and intent from the viewer greeting, which checks role,
  lead and epoch. The desk still says `Provider unverified`.

The scratch holder reports `fake 1.2.3`. The fixture banner is screen text
only. This regression neither runs nor qualifies a native provider.
It leaves live provider identity, launch, real terminal interaction,
managed end-to-end continuity and recovery across a holder restart
untested. There is no managed writer.

## Delivery of the historical previews

This Linux check needs no sockets, provider or host mount.

```sh
make doctor && sh scripts/go-tool.sh test -tags ataniq_canary ./packs/all/ -run Delivery
```

The [pack inventories](../packs/README.md#offline-candidate-delivery) pass
`VerifyBindDelivery` for Claude 2.1.332 with and without `reviewer` (10
and 9 immutable rows) and Codex 0.172.0 (6 rows). The separate mutable
destination is `.claude/projects` or `.codex/sessions` under the sandbox
home. Neither declaration has optional binds. The comparison rejects
missing, extra, changed, writable and overlapping artifacts and checks
store destinations without measuring their contents or permissions.

Both scratch profiles fall short. Claude supplies only the managed file
when granted its candidate digest. Codex fails at `managed-settings path`
as shipped. Supplying the requirements path and digest on a copy gives
only that file. Neither table supplies the remaining overlays, helpers or
a distinct store bind. These are in-memory profile results.

### Limits of the version 1 launch spec

The [managed producer](../internal/leaddaemon/pk4_managed_linux.go) and
[holder commitment](../internal/leadholder/launchcommit/delivery.go) still
support only individual policy and config files and empty tree overlays
for these binds. The [v1 wire spec](../internal/leadholder/wire/launch_spec.go)
has no config folder inventory for Claude's `agents` and `plugins` or Codex's
`rules`. A list of child files cannot establish a whole folder or its
emptiness. The producer requires a separate `trust-entry` with the whole
file in `TrustFile`. Codex embeds trust in `config.toml` instead.
Store destinations and the helper binary pin stay outside the wire spec.
Neither preview represents an encoded v1 spec, authenticated manifest
or launch approval. Even after agreement, the
[holder release gate](lead-sandbox.md#the-file-system-view) stops the
launch with `no-release`.

### Reading the historical files on Linux

```sh
make doctor && sh scripts/go-tool.sh test ./internal/leadsandbox/delivery/ -run '^TestInventoryDelivery$'
```

[TestInventoryDelivery](../internal/leadsandbox/delivery/inventory_linux_test.go)
checks the SHA-256 pins for each `files.golden` and its pack declaration.
It writes the policy, overlays, helper table and an inert executable into
a temporary directory. The delivery verifier opens real descriptors, walks
the folders, hashes the files and checks execute access to the helper and
write and search access to the separate session store. Store contents stay
outside the counts.

| Build | Files | Immutable folders | Stores | File bytes |
| --- | ---: | ---: | ---: | ---: |
| 2.1.332 with reviewer | 7 | 3 | 1 | 9,198 |
| 0.172.0 | 5 | 1 | 1 | 6,799 |

Removing any file or folder, changing one byte in any file, adding an
overlay entry, removing helper execute permission or replacing the store
with a file returns `ErrDelivery` and zero evidence. The test uses synthetic
launch labels and simulated mount metadata. It runs neither helper nor
provider and does not qualify a mount namespace or a managed launch.

## Offline managed inventory v2 on Linux

These tests need no socket, mount or provider. Only the preview test
needs the canary tag.

```sh
make doctor
sh scripts/go-tool.sh test ./internal/managedinventory/ -count=1 -run '^TestProjection'
sh scripts/go-tool.sh test -tags ataniq_canary ./packs/all/ -count=1 -run '^TestManagedInventoryPreview$'
```

[`managedinventory`](../internal/managedinventory/projection_linux.go) uses
a separate canonical JSON format, `ataniq.managed-inventory/2`. The v1
wire decoder rejects it. The caller must authenticate the independent
`Approval`, including the declaration and complete bind selection, and
keep inputs stable during each comparison.

1. `managedinventory.Project` compares the rendered launch and source bytes
   with the approval. The payload includes the full launch binding, exact
   build and pack identity, original requested profile bytes, argv, sorted
   environment, layout reservations, declared binds and optional decisions.
   It records source and destination mappings, roles, read-only flags,
   `HookSettings` markers and hashes in destination order. Each config
   folder has a root digest covering every regular file by relative path
   and hash. Each file also has its own row. Empty roots remain explicit.
   The inventory includes the helper table and independently pinned binary.
   Mutable stores contribute only their ordered destinations.
2. `managedinventory.Verify` reconstructs the expected bytes from approval
   alone. It checks the independently pinned delivery identity, exact payload,
   fresh measurements and store destinations. Even a rehashed alternate encoding
   fails. Both paths check declaration coverage with `VerifyBindDelivery`.
   On success, `Identity.SpecDigest` hashes the exact payload and
   `PinsSHA256` covers identity, binds and immutable evidence through
   `deliverywire.PinsDigest`. A mismatch returns `ErrInvalid` and a zero result.

The trust selector names the inside workspace and exactly one artifact
by destination and role. In both cases `Approval.TrustFile` supplies the
entire reviewed file. `Project` checks its exact bytes. The payload uses
the artifact's digest without parsing the setting or duplicating the file.

- Claude Code uses a standalone `trust-entry` for `.claude.json`.
- Codex embeds the setting in the mandatory `config.toml` config overlay
  with role `config`. Even a selected optional file cannot carry trust.

The canary [`TestManagedInventoryPreview`](../packs/all/policy_delivery_linux_test.go)
builds expectations from the holder's declaration pin and historical
`files.golden` before calling `Source.Preview`. It checks Claude Code
2.1.332 with and without `reviewer` and Codex 0.172.0 against independently
constructed v2 bytes and pins, then checks a `deliverywire.NewRequest`
frame in memory. Changing trust or dropping the reviewer fails even with
updated file or folder hashes.
The launch inputs, staging paths, read-only observations and helper are
synthetic. Neither function measures a live filesystem or judges policy.
There is no production caller or change to the v1 launch path.

## Offline agreement and measurement on Linux

Run the synthetic holder checks without sockets, mounts or a provider.

```sh
make doctor && sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ \
  -run '^Test(Candidate|DeliveryMatches|DeliveryInvalidLineConsumes|DeliveryVerification|DeliveryPreparation|DeliveryForHolder)'
sh scripts/go-tool.sh test ./internal/leadholder/sandboxstart/ \
  -run '^Test(HolderDelivery|DeliveryProtocol|DeliveryRequiresSpecPolicy|DeliveryDevProof)$'
```

### In the holder

The following agreement and gate checks use the v1 launch spec. They
do not deliver the offline v2 inventory.

[VerifyCandidate](../internal/leadholder/launchcommit/candidate_linux.go)
checks a version 4 definition, a separate static launch commitment and
the control version 3 offer, hello, daemon proof and original launch spec
bytes. Keep the per-launch secret in the holder. Independently verify the
launch record, select the owner's approval for that launch and retain the
fresh nonces. When sending the actual holder hello, retain the lowercase
hex SHA-256 of the complete `wire.EncodeLaunchAuthHello` output as
`Facts.ActualHelloSHA256`. Computing this pin from the candidate would
allow substitutions. A transcript alone cannot establish freshness.

1. `DecodeCommitted` checks the externally approved SHA-256 of the entire
   wrapper. It extracts the exact version 3 managed definition, including
   its final LF, and the commitment digest. The commitment pins the version
   3 bytes, avoiding a circular hash. Ordinary `managedprovision.Decode`
   still refuses version 4.
2. Check the directory role, epoch and intent against the verified binding.
   `Derive` checks the commitment against the extracted digest and projection,
   the original requested profile digest, the separate sandbox profile
   digest, local pack declaration and policy, and the actual helper digest.
   It fills in the verified epoch and intent and encodes the expected
   version 1 launch spec. Compare the actual stamped holder build, including
   the modified bit, and the profile's inside directories and reservations
   with the pins.
3. Match the offer's full binding and both retained nonces. Verify the
   holder and daemon MACs. These MACs omit the holder build, pack list,
   hook frames and session capability. Compare the canonical candidate
   hello's digest with the independently retained pin, including when
   the advertised capabilities would satisfy negotiation.
4. `NegotiateLaunchAuth` checks version 3, build, pack, hook frame, session
   support and spec digest against independent requirements. Compare every
   received spec byte with the derived encoding. No peer value supplies
   an expectation. Success does not attest a completed ACK exchange.

Failure returns no pins. Success retains the derived launch requirements
privately. `DeliveryInputs` supplies only the delivery identity, bind
selection and immutable inventory. The holder performs no filesystem
measurement here.

### One measurement across processes

[`NewDeliveryExchange`](../internal/leadholder/launchcommit/exchange_linux.go)
verifies the candidate and creates a private socket pair for one trusted
pre-exec child. The holder keeps a separate snapshot of the requirements
and seven digests covering the binding, approved wrapper, commitment,
sandbox profile, launch spec, helper and delivery pins.
[`Matches`](../internal/leadholder/launchcommit/match_linux.go) checks
the binding, wrapper approval, exact version 3 projection including LF,
sandbox profile and every launch requirement, including build, pack,
hook frame, session and spec digest. It neither reads the bootstrap key
nor reserves the attempt. All copies share closure and consumption.

The [offline adapter](../internal/leadholder/launchcommit/holder_linux.go)
snapshots the attempt in `ForHolder` and returns only the verification
verdict from `Exchange`. The compiler checks the adapter against the
holder's interface. The [holder import guard](../cmd/ataniq-holder/imports_test.go)
keeps the adapter and measurement packages out of the command. Only the
holder package's tests can supply a verifier to `RunHolder`. They use a
fake exchange over the simulated start sequence and compare the report
rules and deadline with the offline protocol.

The child writes its report on the independent report channel first.
For a spec launch, the [holder](../internal/leadholder/sandboxstart/delivery_linux.go)
checks the original bytes before matching. `Exchange` repeats the check
before sending anything. Both require a canonical LF-terminated probe line
for the sandbox profile with every inside result OK. An invalid line
consumes the exchange and closes the link without sending the bootstrap.

The private link provisions the context and a fresh measurement key.
Keep the launch secret and transcript in the holder. The authenticated
request binds a fresh challenge, context and pins.
[`ServeDelivery`](../internal/leadsandbox/deliverywire/serve_linux.go)
checks the request and the child's original report before calling
[`delivery.Verify`](../internal/leadsandbox/delivery/delivery_linux.go).
Measurement requires the final mount namespace, workload credentials
and stable inputs. It checks effective mounts, file and folder hashes,
absent optional paths and writable store destinations. The reply binds
the request and exact report line to the counts. The holder compares the
returned line byte for byte with the independent copy and verifies the
reply. Failure or late cancellation yields no evidence and no retry.

`TestCandidateMeasurement` uses a synthetic pack and a fake measurement
with matching and changed file hashes. `TestCandidateRequiresActualHello`
exercises edits that pass both MACs and negotiation, including invented
session and hook support. `TestCandidateRefusesBeforeMeasurement` checks
other substitutions, including valid MACs for another exchange or payload.
The separate `TestDeliveryProcess` and `TestDeliveryWireProcess` checks
use inherited sockets and test children with synthetic replies or
measurements. These checks do not exercise a live sandbox.

The [probe import guard](../cmd/ataniq-probe/imports_test.go) excludes
direct imports of the verifier and delivery package. Only the managed
file may import `sandboxstart`. The managed commands do not provision
the approved candidate and independent policy check, pass the private
endpoint through the sandbox or run the responder in the inside probe.
The ordinary [report](../internal/leadsandbox/assert/report.go) alone
cannot establish delivery. The exchange grants no start permission,
release frame, proof-only fallback or provider qualification.

### Strict V2 gate handoff (offline only)

V2 refers to the descriptor handoff. These Linux checks need no sockets.

```sh
make doctor
sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ -count=1 -run '^Test(StrictDeliveryACK|FinalProbeIdentity|FinalProbeOwnership)$'
sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ -count=1 -run '^TestDeferredProbe(Unresolved|Resolved|LateReturn|Deadline|Ownership)$'
sh scripts/go-tool.sh test ./internal/leadsandbox/evidencelink/ -count=1 -run '^TestFinalProbeConfirmation$'
```

After doctor, the Linux coordinator runs the socket checks unprivileged.
The adapters use test children, private Unix sockets, pidfs and pidfds for
both messages and peers. `TestDeferredProbeProcess` registers before the
child exists and checks that a substitute gate peer fails.
`TestSupervisedRelease` uses fake delivery and supervision but opens real
loopback TCP and abstract Unix canary listeners.

```sh
sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ ./internal/leadsandbox/evidencelink/ ./internal/leadsandbox/deliverywire/ \
  -count=1 -run '^Test(Strict|FinalProbe|PrivateReturn)'
sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ -count=1 -run '^TestDeferredProbeProcess$'
sh scripts/go-tool.sh test ./internal/leadholder/sandboxstart/ -count=1 -run '^TestSupervisedRelease$'
```

#### One probe per attempt

Both ends select V2 before the attempt. A V1 receipt can identify a
writer while another reader still holds a copy of the delivered socket.
In V2 the [holder](../internal/leadholder/launchcommit/gate_linux.go)
reserves a rendezvous with `ReserveStrictGateV2` before the holder filter
blocks `socketpair`. The [adapter](../internal/leadholder/launchcommit/holder_linux.go)
accepts one of two inputs.

- `ForHolder` takes a preissued [`FinalProbePin`](../internal/leadholder/launchcommit/probe_linux.go),
  as does direct `Bind`. The pin owns a close-on-exec duplicate of the
  process pidfd.
- `ForHolderDeferred` registers a [`DeferredProbe`](../internal/leadholder/launchcommit/deferred_linux.go)
  before the workload exists. `BindDelivery` calls its resolver at most
  once. It passes only a context. Independent supervision alone names
  the final child.

Both paths verify the candidate against independent facts and compare
`LaunchGate.Evidence` from the authenticated service's completed ACK
write with the exact binding, requirements and payload. Any mismatch
or a missing, stale or proof-only ACK stops the bind before resolution.
A resolver error, missing or spent pin, or identity mismatch ends the
attempt. Neither path permits a retry, fallback or downgrade.

Copies share one bind or close. Refusal spends the reservation and its
pin or resolver. Closing an unused resolver never calls it. Cancellation
stops the wait even if the resolver keeps running. The adapter closes
pins returned late or with an error. The issuer owns anything it never
returns.

The [test launcher](../internal/leadholder/launchcommit/probe_linux_test.go)
is the only pin issuer. It models a pinned plan and a separate authenticated
observation of exactly one supervised child at its final inside exec.
The plan binds the launch, approved wrapper digest, both nonces and actual
hello digest. The observation must match the probe PID (distinct from
starter, connector and holder), start ticks, exec generation, workload UID
and GID in the holder's view, executable path, device, inode and digest,
boot, active systemd workload unit and invocation, cgroup identity and
membership, and final namespaces including pasta's network namespace.
These supervision facts are synthetic even when the child and sockets
are real.

Both paths require the first observation at binding. Resolution, both
observations and the exchange share a deadline of at most 30 seconds
from binding, shorter if the caller requires it. After the exact all-OK report,
the holder sends only a marker and a rendezvous descriptor on the inherited
gate. The [probe](../internal/leadsandbox/deliverywire/serve_linux.go)
calls `ServeStrictGateV2`, creates a fresh private socket pair and returns
one end over the rendezvous. A reader peeking the gate can copy the
probe side of the rendezvous and disrupt the attempt. The returned
descriptor travels in the opposite direction, to the holder alone.

The [transport](../internal/leadsandbox/evidencelink/private_linux.go)
checks the return sender and socket creator against the same live process
using kernel PID, UID, GID and pidfd evidence. After these checks and
before the first bootstrap byte, it requires a second fresh observation.
It checks liveness before and after each observation. A pidfd survives
exec. `TestFinalProbeRecheck` shows that a changed image or lost supervision
can still stop the exchange with zero evidence and no bootstrap bytes.
Only the private pair carries the bootstrap with its fresh measurement
key, request and reply. Neither the inherited gate nor the rendezvous
ever carries that secret. The launch secret stays in the holder.
The adapter borrows the report gate. Measurement alone grants no release
authority.

#### Supervision through release in tests

Only tests can give the [holder](../internal/leadholder/sandboxstart/managed_holder.go)
separate [release supervision](../internal/leadholder/sandboxstart/supervision_linux.go).
Without it, measurement can succeed but strict release fails with `no-release`.
The holder reads and checks the canonical all-OK report before claiming
supervision once. A failed claim stops the attempt before `BindDelivery`.
One deadline of at most 30 seconds from the claim covers delivery,
outside checks, judgement, the release decision, writing the frame,
gate EOF and confirmation.

Once the judged answer has been served and `start.sock` is gone, the
holder rechecks supervision before asking the separate `Releaser` once.
It checks the canary, gate, starter and supervision again before writing.
If the holder detects loss, expiry or cancellation before writing, it
sends no frame. Outside checks run to completion. The holder waits for
supervision and decision callbacks that ignore cancellation. The starter
watch ends at the write.

**A partial release frame can reach the probe.** The last check and the
write are separate. Loss, expiry or cancellation closes the gate during
a blocked write but cannot recall bytes. The holder must write one whole
bound frame, shut its sending side and see clean EOF after the release
mark. It then asks once for confirmation that supervision held throughout
and must set the `released` phase. Supervision can still lapse between
confirmation and that status update.

From the write attempt onward, any refusal (`gate-unclosed` or `gate-noise`)
leaves release uncertain, even on a short write or failed confirmation.
Never ask or write again. Reconcile the outcome and leave any unresolved
decision to the operator.

No build has a live issuer for pins, resolvers or release supervision.
These tests launch no managed workload on a host and grant no activation
or qualification. Independent proof of managed provider policy and
delivery remains pending. Even with a valid spec ACK and a dev waiver,
[startup](../internal/leadholder/sandboxstart/launch_linux.go) still
refuses with `no-release` before the first host call.

### Missing live proof

There is no production caller or live pin issuer. The tests construct
agreement evidence and simulate launcher observations. They cannot
establish their origin or freshness on a host.

- Authenticate the trusted holder and private connected gate for this
  launch. Keep the holder's gate and rendezvous ends exclusive. Require
  the approved candidate, independent managed policy check and a fresh
  `LaunchGate.Evidence` snapshot from the authenticated service's completed
  ACK write. Bind the exact launch, requirements and payload. A candidate
  transcript or proof-only waiver cannot supply this evidence.
- A trusted launcher must pin the expected launch and image in advance,
  supervise the lineage through every exec and supply fresh authenticated
  observations independently of the connector, candidate, gate and probe
  report. Never fill missing observations from expectations. Confinement
  remains unproven. Through measurement and release it must prevent another
  exec, migration, credential or namespace changes, credential forgery,
  ptrace, forwarding, copying and inheritance of the private endpoints.
  Even the second observation cannot rule out later changes.
- Reserve before the holder filter denies `socketpair`. Verify that the
  confined probe can still create an `AF_UNIX` stream socket pair and
  that both sides' filters permit `sendmsg` and `recvmsg` with `SCM_RIGHTS`.
  Check pidfs, `SO_PASSCRED`, `SO_PASSPIDFD`, `SO_PEERCRED` and `SO_PEERPIDFD`
  under the actual filters and namespace mappings.
- Demonstrate live descriptor cleanup through confinement, failure,
  cancellation and exec. Keep the reverse gate noise watch active, avoid
  buffered reads and concurrent release, enforce a separate process deadline
  and reap the child. Verify that no measurement descriptor reaches the
  provider. Success still requires outside checks, judgement, a separate
  release decision and the owner's attended qualification below.

## Evidence the owner still needs

No offline result grants activation, policy approval or release. Codex
0.178.0 needs its own declaration, managed policy and recordings. Claude
Code 2.1.351 needs its own declaration and release policy. Its
[recordings](lead-injection.md#claude-21351) come from managed leads, with a
hidden and with a visible cursor, and from offline sessions with no login. The
idle screen of a managed lead with the visible cursor is recorded. They still
lack a permission dialog, a survey and the notices of a signed-in session. The
historical previews cannot establish any of these. Managed tests on a host
require support for the complete inventory and independent holder verification
first. The following checks are for the owner alone during attended
qualification of each exact build.

1. Verify the installed executable and exact version, capture and hash its
   help (both main and exec for Codex), and resolve the pending vectors
   with evidence. Demonstrate a lead-usable permission mode, enforced
   remote-control and workspace-hook restrictions, and rules covering
   every rendered file. Verify Claude's exact version constraint and any
   selected reviewer definition. Check Codex's isolated `--no-daemon`
   launch, requirements and separate hooks. The historical 2.1.332 and
   0.172.0 policies still refuse with `policy-unrecorded` and classify
   their modes as `bypass`.
2. Independently pin the release, actual holder build, sent hello,
   declaration, approved definition and commitment, both profile digests,
   original spec bytes, epoch, registry and intent, selected binds,
   complete inventory, hook settings and real helper binary. Check these
   against the approved launch and the holder's independent measurements.
3. On the qualified sandbox, read back every effective file and folder,
   including empty overlays and helpers. Check hashes, read-only mounts,
   absence of shadowing and the separate writable session store. Observe
   the native provider applying policy and invoking the intended hooks.
4. Record fresh screens for that build and verify live identity, readiness,
   a completed turn, viewer detach and reopen on the same launch, input
   isolation, and recovery after a holder restart. Keep the launch and
   session evidence with the observations. The older recordings cannot
   establish these results.
