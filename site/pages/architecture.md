---
title: Architecture
description: The planned boundaries of Ataniq and which parts exist today: core, clients, packs, the lead daemon, the holder and the roles split with qargi.
doctype: explanation
---
This page is an overview of the planned design and of the provisional code built toward it. The architecture brief says its own status plainly: planned direction, pending implementation and interoperability tests. The brief lists persistence and the internal adapter wire protocol as design decisions still open.

## 1. The core and its clients

This is the planned design, not shipped behavior. Only parts that a later section says exist, in a provisional form, are code today.

Ataniq owns job identities, durable state, project-scoped permissions, idempotency, admission limits, event cursors, and restart reconciliation.

A session, an agent conversation and a job attempt are distinct identities. A live terminal session is not evidence that an agent completed its task.

The clients are:

- The terminal console, a Bubble Tea program. It is planned as the primary operator client; a provisional version exists (see the [console](/console/) page). Dark is the default theme, and an unavailable or unqualified control is shown with its reason.
- A web console with the same information architecture, which comes later.
- The CLI, planned. A prototype is on a separate development branch.

All three are meant to use the same typed command and event contract and the same authorization rules. Agents may use MCP tools and resources. Provider APIs use adapters. An MCP transport session must not become a durable job identity or an authorization credential.

## 2. Packs

This is the planned design, not shipped behavior. Feature packs are listed among the README's planned design decisions.

Packs declare a versioned manifest, typed capabilities, a configuration schema, credential references, permissions, compatibility and health checks. Local executables and remote endpoints run across explicit process or network boundaries. The core must not load arbitrary executable packs in-process.

Provider-specific capabilities use namespaced, validated extensions. Declared support and independently observed support are recorded separately.

## 3. Roles and authority

This is the planned design, not shipped behavior. No Ataniq-managed lead exists yet.

Each project is to have exactly one assigned lead, and one supervisory lead is to span projects.

- Ataniq is to own processes, sessions, lifecycle, attach, messaging, scheduling and escalation routing.
- qargi is to own development tasks, the dependency graph, member dispatch, evidence, review, merge and release gates, and campaigns.

Each record is to have one authoritative system. Ataniq must preserve qargi's verification, review and release authority. It must not read terminal output as approval.

## 4. The lead daemon

`ataniqd` is a provisional, unqualified, read-only daemon skeleton. It comes with the packages a later managed-lead daemon will use: a durable registry of lead roles, role names, locks, a unit manager for systemd, and the lifecycle logic that starts, stops and reconciles roles.

What it does today:

- It answers two read-only questions on a local socket, `hello` and `status`.
- It opens no network listener by default.
- It starts, signals and stops no unit. No flag and no protocol operation can make it.
- Against a fresh state folder it knows no role at all.
- At start-up it opens the registry and runs one reconcile, which records what it finds about a role.

It runs on Linux only and refuses to run as root. Its unit manager expects a systemd user manager and a unified cgroup v2 hierarchy. Without the systemd tools it still serves, and shows the reconcile as not completed.

There are two exceptions, both in a build with the `ataniq_canary` tag. Under `--canary` the daemon serves more operations for one throwaway role. Under `--scratch` it serves lead control for up to eight scratch leads. Release builds contain neither mode. A build with the `ataniq_ownerchannel` tag has an unqualified owner channel and a seat gate. The [safety](/safety/) page covers them.

The full guide is [the lead daemon guide](https://github.com/rett/ataniq/blob/master/docs/lead-daemon.md). It ends with a list of what is not built. Among the items are a holder that the daemon starts, a sandbox for a lead, readiness, delivery of instructions, start at boot, and any mutating command outside the tagged modes.

## 5. The lead holder

A holder is one process for one hosted agent. It owns the agent's pseudo-terminal and a terminal emulator that mirrors the screen. It also owns two unix sockets, an event log and a final record. A console attaches to the holder, gets a snapshot of the screen and then follows the output. The console can go away and come back while the agent keeps running.

The holder that exists is provisional and for a scratch agent only. A scratch agent has no project, no lead role and a disposable configuration.

Three commands take part:

- `ataniq-holder`, the holder. It refuses to run without `--scratch`; a build with the `ataniq_canary` tag has a second mode, `--canary`, which the daemon uses for canary and scratch leads.
- `ataniq-scratch`, a development launcher that stands in for the daemon.
- `ataniq-console --attach`, the console's attach client.

In the holder's own scratch mode (`ataniq-holder --scratch`, started by `ataniq-scratch`), the agent is an ordinary process of your user and is not confined. This is unrelated to the daemon's scratch leads of section 6, which share only the word. Everything runs as one OS user, so the tickets and the peer check cannot tell the console from another unsandboxed process of that user. The holder's guide says never to run a real lead this way.

Nothing about real agents on the holder has been qualified. The guide names what needs a check first, among them real agents on the emulator, key encodings, a 72-hour run, unit hardening, the cgroup proof on a real unit and the console in real terminals. See [the lead holder guide](https://github.com/rett/ataniq/blob/master/docs/lead-holder.md).

## 6. How the parts fit

The daemon, the holder, the sandbox proposal, the injection library and the intake are built side by side. None calls another:

- The daemon starts no holder.
- The holder launches no sandbox and injects nothing.
- The intake is run by hand.

There are two exceptions, both in a build with the `ataniq_canary` tag. Under `--canary`, one attended session on a throwaway repository joins them. Under `--scratch`, the daemon starts, stops and messages up to eight scratch leads, each in the unqualified sandbox proposal, with one of its assertions waived, under the holder, on throwaway repositories. Neither is a qualification, neither is the week-long canary lead, and release builds contain neither.

Sandbox qualification comes before any Ataniq-managed lead. A Codex lead is an interactive `codex` in its own session. Codex is the first live provider target, subject to version-specific capability and security evidence.

## 7. Authentication and authority

This is the plan, not shipped behavior:

- Remote MCP access uses OAuth protected-resource discovery and scoped token validation.
- User sign-in can use OpenID Connect through an identity provider.
- mTLS authenticates selected service or worker connections.
- Every operation checks the principal, project, resource and requested action.
- Tool annotations and pack descriptions are not permission grants.
- An Ataniq access token is never passed through to an upstream provider.
- Session launch, cancellation, pack installation, project adoption and release are separate permissions.

Only the owner's direct words, or, once it is built, a delegation-chain grant whose signatures verify back to the owner's root key, are meant to approve anything. Grants exist only as a specification, and today approvals are the owner's direct words.

## 8. Milestones

The brief lists first milestones, and it says this list predates the terminal-first direction. In short: toolchain and gates, MCP and OAuth tests with fake backends, durable jobs and crash recovery, a qualified runner boundary, Codex and qargi adapters, federation in slices, then the web console. The brief states that no benchmark or SDK interoperability result is claimed yet.

## See also

- [Home](/)
- [Safety](/safety/)
- [Console](/console/)
- [Federation](/federation/)
- [Architecture brief in the repository](https://github.com/rett/ataniq/blob/master/docs/architecture.md)
