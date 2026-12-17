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

## Offline agreement and measurement on Linux

Run the synthetic check without sockets, mounts or a provider.

```sh
make doctor && sh scripts/go-tool.sh test ./internal/leadholder/launchcommit/
```

The [candidate verifier](../internal/leadholder/launchcommit/candidate_linux.go)
accepts a version 4 definition, a separate static launch commitment and
one control version 3 exchange with the original launch spec bytes.
The caller must independently verify the launch record, select the owner's
approval for that launch and retain the per-launch secret and fresh nonces.
Replaying a transcript alone cannot establish freshness.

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
   holder and daemon MACs. `NegotiateLaunchAuth` checks version 3, the
   holder build, pack, hook frame, session support and spec digest against
   independent requirements. Compare every received spec byte with the
   derived encoding. No peer value supplies an expectation.
4. Only after agreement, pass the derived identity, bind selection and
   immutable inventory to [delivery.Verify](../internal/leadsandbox/delivery/delivery_linux.go).
   This requires the final mount namespace, workload credentials and stable
   inputs before execution. It checks effective mounts, file and folder
   hashes, absent optional paths and writable store destinations. Success
   returns counts. Any failure returns zero evidence.

`TestCandidateMeasurement` uses a synthetic pack and a fake measurement
that checks the exact arguments and exercises both success and failure.
`TestCandidateRefusesBeforeMeasurement` checks substitutions, including
valid MACs for another exchange or payload. Neither test measures a host.

The [probe import guard](../cmd/ataniq-probe/imports_test.go) excludes
direct imports of the verifier and delivery package. Only the managed
file may import `sandboxstart`. The inside probe receives no authenticated
delivery pins and its [report](../internal/leadsandbox/assert/report.go)
has no delivery result bound to this launch and commitment. A missing
report or delivery result cannot establish delivery. Keep the launch
secret out of the workload. This offline check supplies no start permission,
release frame, proof-only fallback or provider qualification.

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
2. Independently pin the release, actual holder build and declaration,
   approved definition and commitment, requested and sandbox profiles,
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
