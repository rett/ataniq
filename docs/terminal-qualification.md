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
