# Ataniq

Ataniq is a planned orchestration service for managing projects, agents, tools,
and local or remote sessions through extensible feature packs. The owner's
ruling of 2026-12-05 directs Ataniq to manage persistent supervisors. Each is
bound to a Qargi project and its skillset and dispatches Qargi's short-lived
members. Qargi keeps tasks, skills, review and gates. Ataniq may define and change other agents
and host fenced short-lived task agents with signed Qargi skillsets and
owner-approved profile envelopes. This direction is not built yet.
[The maturity table](docs/maturity.md) says what works today.

## Maturity

Ataniq is so far a developer foundation with offline development checks and
internal libraries. It has a finite synthetic controller-handoff model and
independent evidence verifier. The model's 32 lawful rows and four
mutated-evidence controls matched the frozen expectations. Five supplemental
verifier checks also passed. These results cover bounded model consistency and
detection of the four frozen mutated-evidence controls only. Real controller
authority, exclusive receiving routes and native attachment remain unqualified.

It also provides private application contracts, an encrypted cursor
codec with a bounded per-codec epoch reservation allocator, and Linux/amd64
SQLite default-VFS qualification. SQLite qualification requires the strict gate
on a capable host. Production storage lifecycle remains unqualified. Pooling
and authenticated live admission remain pending implementation. See the
[settlement qualification guide](qualification/sqlitesettlement/README.md).

| Area | Current status |
| --- | --- |
| Dispatch | Shipped internal deterministic coordinator exercised with fake boundaries. |
| Journal | Shipped guarded persistent Linux SQLite journal and trusted read-only preflight for existing stores. Production durability remains unqualified. See the [journal design](docs/design/journal.md) and [settlement limits](qualification/sqlitesettlement/README.md). |
| Commands | Shipped public typed command contracts, strict JSON codecs and canonical binary bindings. Private internal administration, resource, status and conflict contracts add bounded canonical arithmetic. Public v1 contracts and vectors are retained. See the [application contracts](docs/design/application-contracts.md) and [private contract source](internal/appcontract/admin.go). |
| Cursors | Internal v2 encrypted cursor codec with strict canonical decoding and a bounded epoch reservation allocator per codec. Tests cover rotation, concurrent reservations, failed-mint consumption and fresh construction without received-epoch adoption. See the [cursor source](internal/appcontract/cursor.go). |
| Controller qualification | Finite synthetic ledger, proof and generation checks with an independent verifier. Broader model behavior and real authority, gate and provider composition remain unqualified. See the [controller qualification scope](qualification/controllerhandoff/README.md). |
| Service and clients | Production service, runner, provider conversations, authenticated durable admission, execution adapters, provisioning, and released CLI and console remain pending. A provisional terminal console has three modes: `ataniq-console --demo` shows sample cards, and a decision on one changes nothing, `ataniq-console --attach` shows a live scratch session from a holder (one writer, one read-only viewer, for a scratch agent only, not managed by the daemon), and `ataniq-console --daemon DIR` shows the daemon's leads, read-only. It has no provider integration and controls no lead, and no mode is a qualification. See [the console guide](docs/terminal-console.md). The CLI prototype remains on a separate development branch. |

Cursor service composition must provide caller authentication and authorization,
key provisioning and nonzero key/identity validation, one codec per composition,
service error mapping, durable receipt integration and live delivery. These remain
pending. Cryptographic assurance and conformance remain unqualified. Memory, VM
or RNG-state cloning requires fresh-entropy restart before minting.

The design intent is provider and platform neutral. Current provider-specific
coverage consists of Codex mock tests, alongside Linux/amd64 host and SQLite
qualification fixtures. Live Claude and Codex attachment remain unqualified.
See [the Codex qualification guide](docs/qualification-codex.md) and
[the host manual](docs/qualification-host.md) for their scope and limits.
`ataniqd` is a provisional, unqualified, read-only daemon skeleton with the
packages a later managed-lead daemon will use; it starts, stops and manages no
lead, except in a build with the `ataniq_canary` tag, under `--canary` or
`--scratch`, and in the dev launch build (the `ataniq_devlaunch` tag, for the
scratch machine only), where `run --managed` starts a lead only for a desk start that has its waiver
and the seat's approval. See [the lead daemon guide](docs/lead-daemon.md).
Release builds of the daemon contain no owner channel; a build with the `ataniq_ownerchannel` tag has an unqualified scratch one, behind a stand-in door (`make test-ownerchannel` runs its tests, and `make ownerchannel-build` is the one target that builds that daemon with that tag alone, into `build/owner/`, never a release's; `make scratch-seat-build` is the one target that builds the daemon with both tags, `ataniq_ownerchannel` and `ataniq_canary`, into `build/scratch-seat/`, for the owner's own trial of real scratch leads with the seat gate, never a release's either; see the same guide).
The operator guide for the phone approval path, the seat gate of that build, is
[the seat gate guide](docs/seat-gate.md).
A provisional scratch-only lead holder and its attach path are described in
[the lead holder guide](docs/lead-holder.md).
The [lead sandbox guide](docs/lead-sandbox.md) describes a proposal, unqualified,
for the sandbox of a managed lead; nothing uses it yet, except in a build with
the `ataniq_canary` tag, under `--canary` or `--scratch`. Its opt-in harness is in
[the lead sandbox qualification guide](docs/qualification-lead-sandbox.md).
The [lead injection guide](docs/lead-injection.md) describes a provisional,
unqualified library for fenced message injection into a terminal-hosted lead;
nothing uses it yet, except in a build with the `ataniq_canary` tag, under
`--canary` or `--scratch`.
The reviewed intake of a managed lead's work through the exchange mirror, with
the provisional command `ataniq-intake`, is described in
[the lead intake guide](docs/lead-intake.md); the opt-in harness for a real
sandbox template is in
[the lead mirror qualification manual](docs/qualification-lead-mirror.md).
These parts are built side by side and none calls another (the daemon starts no
holder, the holder launches no sandbox and injects nothing, and the intake is
run by hand), except in two builds: one with the `ataniq_canary` tag, under
`--canary` or `--scratch`, and the dev launch build (the `ataniq_devlaunch`
tag, for the scratch machine only), where `run --managed` starts a holder and
requests its workload only for a desk start that has its waiver and the seat's
approval. The intake stays the owner's, run by hand.
Under `--canary`, one attended session on a throwaway repository joins them: the daemon
starts a holder, the holder starts the sandbox with the waiver of one assertion,
a scratch agent receives one injected message and one commit comes back through
the intake, which the owner still runs by hand. It is not a qualification, it
passes no case, and release builds do not contain it. See
[the canary slice guide](docs/canary-slice.md).
The render broker, `ataniq-render`, holds the paid generator keys and enforces
the owner's signed budget envelopes for the managed leads' gates. It and its
witness are provisional and unqualified, and only the dev launch build contains
them. See [the render broker guide](docs/render-broker.md).

## Architecture decisions

These decisions describe the planned design.

- Go for the service and CLI. A terminal-first Bubble Tea console is the
  primary operator client. A web console with the same information architecture
  comes later.
- A shared typed command and event contract sits under both consoles and the
  CLI; MCP is the agent-facing integration and federation surface.
- Dark is the default theme. A control that is unavailable or unqualified is
  shown with its reason.
- OAuth authorization for remote MCP access and mTLS support for trusted
  service and worker connections. Authorization is planned to be project-scoped.
- Versioned feature packs for providers, services, tools, authentication,
  session backends, and project-management integrations.
- Session hosting follows the amendments in [runtime](docs/design/runtime.md#lifecycle)
  and the [client protocol](docs/design/client-protocol.md#terminal-data-plane);
  the holder and attach path built so far are provisional, scratch-only and
  described in [the lead holder guide](docs/lead-holder.md). Sandbox
  qualification comes before any Ataniq-managed lead.
- qargi for governed project development and development evidence.
- Permissions-based bidirectional federation for project coordination, task
  exchange, communications, and permission-aware task load balancing between
  independent Ataniq instances.
- Project-specific improvement policies, experiments, and outcome history;
  promotion into shared packs is a separate reviewed decision.

See [the design contract baseline](docs/design/README.md) and
[architecture brief](docs/architecture.md) for the planned boundaries.

## Development

Development follows qargi's feature, review, and verification workflow.
See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md).
Install Git, Make, a POSIX shell, grep and a Go bootstrap driver with toolchain
selection support (Go 1.21 or newer). The driver selects the developer Go
version pinned in `.go-version`; see [Go toolchains](https://go.dev/doc/toolchain).
Review `make -n bootstrap` and `scripts/go-tool.sh` before running `make bootstrap`.
The helper selects the exact pinned toolchain and downloads it and module dependencies
using Go's verified mechanism. It records the resolved executable in ignored local
build state. If the pin changes or that executable disappears, run bootstrap again.
An already-exact Go driver works without this state. `make doctor` and the tests
disable toolchain and dependency acquisition; they do not confine the trusted Go
executable or change the host's Go telemetry policy. `make doctor` checks prerequisites offline; both
`make test-dev` (development tooling) and `make test` (the complete offline suite)
run doctor first. `make test` is built without the `ataniq_canary` tag; while
tagged code exists, the whole suite is `make test` and then `make test-canary`,
which runs the tests of the tagged code.

## License

MIT. Copyright (c) 2026 Everett C. Haimes III.
See [LICENSE](LICENSE).
