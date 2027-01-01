# Status in detail

A persistent agent for any kind of work, on your own machine, locked in by
default, that asks you on your own phone.

That is the aim. Today a release runs an agent on [one Linux
computer](one-machine.md), under the user's own account. The rest is still being
built.

## Today

Works: [an agent on one computer](one-machine.md), locked into one folder by a
sandbox that every start checks and nobody outside the project has audited; the
provisional [console](terminal-console.md) with sample cards
(`--demo`), built from source; a release's provisional [daemon](lead-daemon.md),
which serves read-only `hello` and `status` requests by default; and, only in
the development build on a machine set aside for it, unqualified managed leads
in a sandbox, approved on the phone.

In `develop`, and with the next release, for [an agent that works on its
own](working-alone.md) on one computer: its questions come to the user's phone, it
works on a schedule, and it can use an API key that stays outside the sandbox. An
answer on the phone changes nothing that the agent can reach. None of this is
audited. The phone's pages were tried with Chromium, not yet with every phone.

Does not: the release build refuses `run --managed` and has no scratch owner
channel. Production orchestration, authenticated durable admission, provider
execution and a released console for real projects remain pending. Qargi, a Git
repository and code checks belong to software projects. The agent on one computer
needs none of them; managed leads still do.

Read on in the [front page](../README.md), [the maturity table](maturity.md) and
the detail below.

## Direction

The owner's ruling of 2026-12-05 directs Ataniq to manage persistent
supervisors. Each is bound to a Qargi project and its skillset and dispatches
Qargi's short-lived members. Qargi keeps tasks, skills, review and gates. Ataniq
may define and change other agents and host fenced short-lived task agents with
signed Qargi skillsets and owner-approved profile envelopes. This direction is
not built yet.

The owner's ruling of 2026-12-29 widens it: the agents that Ataniq runs are
general purpose and persistent, and software is one kind of work among others.

## Lead management

The [desk](desk-control.md) and [seat](seat-gate.md) have untagged builds, but
only the dev launch daemon serves the managed desk and seat gate.

- The [attended canary](canary-slice.md) joins the daemon,
  [holder](lead-holder.md), [sandbox](lead-sandbox.md) and
  [message injection](lead-injection.md) on a throwaway repository.
  The same `ataniq_canary` build also supports [scratch leads](scratch-leads.md).
- `make ownerchannel-build` builds the scratch owner channel with a stand-in
  door. `make scratch-seat-build` combines it with the canary tag for the
  owner's scratch trial with the seat gate.
- On the scratch machine, the [dev launch build](../qualification/devlaunch/README.md)
  lets root list an enrolled, provisioned lead at the desk with `admin define`.
  Starting that lead requires a desk window, a valid waiver, seat approval
  and successful preflight and home binding.

The owner runs [intake](lead-intake.md) by hand. These trials do not
qualify managed launch. See the [sandbox harness](qualification-lead-sandbox.md)
and [mirror harness](qualification-lead-mirror.md) for the separate checks.

The render broker, `ataniq-render`, holds the paid generator keys and enforces
the owner's signed budget envelopes for the managed leads' gates. It and its
witness are provisional and unqualified, and only the dev launch build contains
them. The service-user install kit provisions accounts and units without
starting them. See [the render broker guide](render-broker.md).

## Maturity

The first weeks built offline development checks and internal libraries, with a
finite synthetic controller-handoff model and independent evidence verifier.
The model's 32 lawful rows and four mutated-evidence controls matched the frozen
expectations. Five supplemental verifier checks also passed. These results cover
bounded model consistency and detection of the four frozen mutated-evidence
controls only. Real controller authority, exclusive receiving routes, native
attachment, broader model behavior and real gate and provider composition remain
unqualified ([scope](../qualification/controllerhandoff/README.md)).

| Area | Current status |
| --- | --- |
| Dispatch | Shipped internal deterministic coordinator exercised with fake boundaries. |
| Journal | Shipped guarded persistent Linux SQLite journal and trusted read-only preflight for existing stores. Production durability and storage lifecycle remain unqualified. Linux/amd64 SQLite default-VFS qualification requires the strict gate on a capable host. Pooling and authenticated live admission remain pending implementation. See the [journal design](design/journal.md) and [settlement limits](../qualification/sqlitesettlement/README.md). |
| Commands | Shipped public typed command contracts, strict JSON codecs and canonical binary bindings. Private internal administration, resource, status and conflict contracts add bounded canonical arithmetic. Public v1 contracts and vectors are retained. See the [application contracts](design/application-contracts.md) and [private contract source](../internal/appcontract/admin.go). |
| Cursors | Internal v2 encrypted cursor codec with strict canonical decoding and a bounded epoch reservation allocator per codec. Tests cover rotation, concurrent reservations, failed-mint consumption and fresh construction without received-epoch adoption. Service composition must provide caller authentication and authorization, key provisioning and nonzero key/identity validation, one codec per composition, service error mapping, durable receipt integration and live delivery, all pending. Cryptographic assurance and conformance remain unqualified. Memory, VM or RNG-state cloning requires fresh-entropy restart before minting. See the [cursor source](../internal/appcontract/cursor.go). |
| Clients | The console also attaches to a scratch holder with `--attach` and displays daemon status with `--daemon DIR`. The status view is read-only. A separate leads view controls scratch leads when the daemon offers lead control. |

The design intent is provider and platform neutral. Provider attachment
tests include Codex mocks. Live Claude and Codex attachment remain unqualified.
See [the Codex qualification guide](qualification-codex.md) and
[the host manual](qualification-host.md) for their scope and limits.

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
- Session hosting follows the amendments in [runtime](design/runtime.md#lifecycle)
  and the [client protocol](design/client-protocol.md#terminal-data-plane);
  the holder and attach path built so far are provisional, scratch-only and
  described in [the lead holder guide](lead-holder.md). Sandbox
  qualification comes before production managed launch.
- qargi for governed project development and development evidence.
- Permissions-based bidirectional federation for project coordination, task
  exchange, communications, and permission-aware task load balancing between
  independent Ataniq instances.
- Project-specific improvement policies, experiments, and outcome history;
  promotion into shared packs is a separate reviewed decision.

See [the design contract baseline](design/README.md) and
[architecture brief](architecture.md) for the planned boundaries.

## Toolchain

Install Git, Make, a POSIX shell, grep, `flock`, Python 3 and a Go bootstrap
driver with toolchain selection support (Go 1.21 or newer). The driver selects
the developer Go version pinned in `.go-version`; see [Go toolchains](https://go.dev/doc/toolchain).
Review `make -n bootstrap` and `scripts/go-tool.sh` before running `make bootstrap`.
The helper selects the exact pinned toolchain and downloads it and module dependencies
using Go's verified mechanism. It records the resolved executable in ignored local
build state. If the pin changes or that executable disappears, run bootstrap again.
An already-exact Go driver works without this state. `make doctor` and the tests
disable toolchain and dependency acquisition; they do not confine the trusted Go
executable or change the host's Go telemetry policy. Test targets run
`make doctor` first. Use `make test-dev` for development tooling.
