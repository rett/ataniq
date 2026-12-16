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

These roles describe the planned service. Managed starts are limited to the dev launch trial on the scratch machine.

Each project is to have exactly one assigned lead, and one supervisory lead is to span projects.

- Ataniq is to own processes, sessions, lifecycle, attach, messaging, scheduling and escalation routing.
- qargi is to own development tasks, the dependency graph, member dispatch, evidence, review, merge and release gates, and campaigns.

Each record is to have one authoritative system. Ataniq must preserve qargi's verification, review and release authority. It must not read terminal output as approval.

## 4. The lead daemon

The default `ataniqd run` answers `hello` and `status` on a local socket. It opens no network listener and starts or stops no lead. Its registry records roles and its lifecycle logic can reconcile them with the unit manager.

The build determines which other modes are available.

- The canary build supports one throwaway role under `--canary` and up to eight scratch leads under `--scratch`.
- The owner-channel build can serve an unqualified seat gate for scratch approvals. The scratch-seat build combines this with canary support.
- On the scratch machine only, the dev launch build can serve a managed desk, a root admin socket and a configured seat gate under `run --managed CONFIG`. The desk can list leads, request a control window and show live output read-only.
- Release builds refuse managed mode and omit the canary and scratch owner-channel modes.

See the [lead daemon guide](https://github.com/rett/ataniq/blob/master/docs/lead-daemon.md) and [desk controls](https://github.com/rett/ataniq/blob/master/docs/desk-control.md) for the exact limits.

## 5. The lead holder

A holder is one process for one hosted agent. It owns the agent's pseudo-terminal and a terminal emulator that mirrors the screen. It also owns two unix sockets, an event log and a final record. A console attaches to the holder, gets a snapshot of the screen and then follows the output. The console can go away and come back while the agent keeps running.

For a standalone scratch agent with no project or lead role, three commands take part.

- `ataniq-holder --scratch` keeps the session.
- `ataniq-scratch`, a development launcher that stands in for the daemon.
- `ataniq-console --attach`, the console's attach client.

In the holder's own scratch mode (`ataniq-holder --scratch`, started by `ataniq-scratch`), the agent is an ordinary process of your user and is not confined. This is unrelated to the daemon's scratch leads of section 6, which share only the word. Everything runs as one OS user, so the tickets and the peer check cannot tell the console from another unsandboxed process of that user. The holder's guide says never to run a real lead this way.

Nothing about real agents on the holder has been qualified. The guide names what needs a check first, among them real agents on the emulator, key encodings, a 72-hour run, unit hardening, the cgroup proof on a real unit and the console in real terminals. See [the lead holder guide](https://github.com/rett/ataniq/blob/master/docs/lead-holder.md).

## 6. How the parts fit

In the canary build the daemon can start a holder for a sandboxed trial on a throwaway repository. The canary and scratch modes waive assertion 10. Neither qualifies the sandbox.

The dev launch build has a separate managed path on the scratch machine. A start requires a desk control window, confirmation and a fresh seat decision for that start. The daemon checks the role, accounts and waiver before the home binds the start. Only then can it start the holder and request the workload. See the [dev launch guide](https://github.com/rett/ataniq/blob/master/qualification/devlaunch/README.md) for the remaining checks and limitations.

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
