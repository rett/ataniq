# Offline terminal qualification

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
with screen evidence, 2.1.325 and 0.169 (banner alias 0.169.0).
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
digest-checked recordings. The desk displays live output after the snapshot
and discards the snapshot text. Detach clears the pane. Stale epoch,
wrong lead and writer greetings each fail closed. Reopening the same
selection shows the later marker, banner and answer once each. Changing
only the directory intent closes the stream. The peer sees five view
opens and no control action. The greeting matches viewer role, lead and
epoch. The intent comes from the directory and the provider stays unverified.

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

## Candidate delivery for the newer builds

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

The [managed producer](../internal/leaddaemon/pk4_managed_linux.go) supports
individual policy and config files and empty tree overlays. The
[version 1 launch spec](../internal/leadholder/wire/launch_spec.go) has
no config folder inventory for Claude's `agents` and `plugins` or Codex's
`rules`. A list of child files cannot establish a whole folder or its
emptiness. The producer also requires a trust file and Codex renders
trust inside `config.toml`. Store destinations and the helper binary pin
stay outside the wire spec. Neither provider inventory represents an
encoded spec, authenticated manifest or launch approval. Even an agreed
spec still encounters the [holder release gate](lead-sandbox.md#the-file-system-view)
and stops with `no-release`.

### Reading the candidate files on Linux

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

## Offline agreement and measurement on Linux

Run the synthetic holder checks without sockets, mounts or a provider.

```sh
make doctor && sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ \
  -run '^Test(Candidate|DeliveryMatches|DeliveryInvalidLineConsumes|DeliveryVerification|DeliveryPreparation|DeliveryForHolder)'
sh scripts/go-tool.sh test ./internal/leadholder/sandboxstart/ \
  -run '^Test(HolderDelivery|DeliveryProtocol|DeliveryRequiresSpecPolicy|DeliveryDevProof)$'
```

### In the holder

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

The coordinator can exercise the adapters with test children and private
Unix sockets on Linux with pidfs and pidfds for both messages and peers.

```sh
make doctor && sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/ ./internal/leadsandbox/deliverywire/ -count=1 -run '^TestStrict'
```

Both ends select V2 before the attempt. A V1 receipt can identify a
writer while another reader still holds a copy of the delivered socket.
In V2 the [holder](../internal/leadholder/launchcommit/gate_linux.go)
reserves a rendezvous with `ReserveStrictGateV2`. After the exact all-OK
report, it sends only a marker and a rendezvous descriptor on the inherited
gate. The confined [probe](../internal/leadsandbox/deliverywire/serve_linux.go)
calls `ServeStrictGateV2`, creates a fresh private socket pair and returns
one end over the rendezvous. A reader peeking the gate can copy the
probe side of the rendezvous and disrupt the attempt. The returned
descriptor travels in the opposite direction, to the holder alone.

The [transport](../internal/leadsandbox/evidencelink/private_linux.go)
checks the return sender's kernel credentials and pidfd and the socket
creator's peer credentials and pidfd against the same live probe pin.
The holder closes the rendezvous and rechecks liveness before writing.
Only the private pair carries the bootstrap with its fresh measurement
key, request and reply. Neither the inherited gate nor the rendezvous
ever carries that secret. The launch secret stays in the holder.
The handoff, measurement and verification share the caller's time limit
of at most 30 seconds. Failure spends the attempt without retry, downgrade
or release. The borrowed gate remains separate for a bound release frame.

These adapters have no live caller. All of the following remain unqualified.

- Authenticate the trusted holder and private connected gate for this
  launch. Keep the holder's gate and rendezvous ends exclusive. Require
  the approved candidate, independent managed policy check and a fresh
  `LaunchGate.Evidence` snapshot from the authenticated service's completed
  ACK write. Bind the exact launch, requirements and payload. A candidate
  transcript or proof-only waiver cannot supply this evidence.
- Require an independent authenticated launcher pin for the actual live
  final inside probe before provider exec. Check its PID, process pidfd
  and workload UID in the holder's view. Verify the executable, systemd
  unit and final namespaces against the intended launch. Neither the
  connector's identity nor a self-claimed PID establishes this pin.
  Exclude credential forgery, ptrace, forwarding,
  copying and inheritance of the private endpoints. Kernel identity checks
  alone cannot establish those conditions.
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

Neither build can be qualified by recording a hash alone. Managed tests
on a host require support for the complete inventory and independent
holder verification first. The following checks are for the owner alone
during attended qualification of each exact build.

1. Verify the installed executable and exact version, capture and hash its
   help (both main and exec for Codex), and resolve the pending vectors
   with evidence. Demonstrate a lead-usable permission mode, enforced
   remote-control and workspace-hook restrictions, and rules covering
   every rendered file. Verify Claude's exact version constraint and any
   selected reviewer definition. Check Codex's isolated `--no-daemon`
   launch, requirements and separate hooks. Both shipped policies still
   refuse with `policy-unrecorded` and classify every current mode as `bypass`.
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
