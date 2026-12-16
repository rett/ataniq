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
| Service and clients | Production orchestration, authenticated durable admission, provider execution and a released CLI and console remain pending. The provisional [console](docs/terminal-console.md) shows sample cards with `--demo`, attaches to a scratch holder with `--attach` and displays daemon status with `--daemon DIR`. The status view is read-only. A separate leads view controls scratch leads when the daemon offers lead control. |

Cursor service composition must provide caller authentication and authorization,
key provisioning and nonzero key/identity validation, one codec per composition,
service error mapping, durable receipt integration and live delivery. These remain
pending. Cryptographic assurance and conformance remain unqualified. Memory, VM
or RNG-state cloning requires fresh-entropy restart before minting.

The design intent is provider and platform neutral. Provider attachment
tests include Codex mocks. Live Claude and Codex attachment remain unqualified.
See [the Codex qualification guide](docs/qualification-codex.md) and
[the host manual](docs/qualification-host.md) for their scope and limits.

### Lead management

The provisional [daemon](docs/lead-daemon.md) serves read-only `hello` and
`status` requests by default. The release build refuses `run --managed` and
has no scratch owner channel. The [desk](docs/desk-control.md) and
[seat](docs/seat-gate.md) have untagged builds, but only the dev launch
daemon serves the managed desk and seat gate.

- The [attended canary](docs/canary-slice.md) joins the daemon,
  [holder](docs/lead-holder.md), [sandbox](docs/lead-sandbox.md) and
  [message injection](docs/lead-injection.md) on a throwaway repository.
  The same `ataniq_canary` build also supports [scratch leads](docs/scratch-leads.md).
- `make ownerchannel-build` builds the scratch owner channel with a stand-in
  door. `make scratch-seat-build` combines it with the canary tag for the
  owner's scratch trial with the seat gate.
- On the scratch machine, the [dev launch build](qualification/devlaunch/README.md)
  lets root list an enrolled, provisioned lead at the desk with `admin define`.
  Starting that lead requires a desk window, a valid waiver, seat approval
  and successful preflight and home binding.

The owner runs [intake](docs/lead-intake.md) by hand. These trials do not
qualify managed launch. See the [sandbox harness](docs/qualification-lead-sandbox.md)
and [mirror harness](docs/qualification-lead-mirror.md) for the separate checks.

The render broker, `ataniq-render`, holds the paid generator keys and enforces
the owner's signed budget envelopes for the managed leads' gates. It and its
witness are provisional and unqualified, and only the dev launch build contains
them. The service-user install kit provisions accounts and units without
starting them. See [the render broker guide](docs/render-broker.md).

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
  qualification comes before production managed launch.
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
executable or change the host's Go telemetry policy. Test targets run
`make doctor` first. Use `make test-dev` for development tooling.
Run the full offline suite in order, starting with the untagged tests.

1. `make test`
2. `make test-canary`
3. `make test-ownerchannel`
4. `make test-devlaunch`

Run `make test-dash` separately after shell script or test stub changes and
before release.

## License

MIT. Copyright (c) 2026 Everett C. Haimes III.
See [LICENSE](LICENSE).
