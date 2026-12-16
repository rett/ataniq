---
title: Ataniq documentation
description: Ataniq is a developer foundation for projects, agents and sessions. Read what ships, what is checked, what stays unqualified, and where to start.
doctype: explanation
---
Ataniq is a planned orchestration service for managing projects, agents, tools, and local or remote sessions through extensible feature packs. Today it is a developer foundation, not a finished product.

This site is the hand-written overview. It says what exists, what has been checked and what has not. Most of Ataniq's function is unqualified. Read the maturity section before you rely on anything here.

## 1. What Ataniq is

The design intent is provider and platform neutral. The plan is:

- A service and CLI written in Go.
- A terminal-first console as the main operator client. A web console with the same information architecture comes later.
- One typed command and event contract under both consoles and the CLI. MCP is the agent-facing integration and federation surface.
- Versioned feature packs for providers, services, tools, authentication, session backends and project-management integrations.
- Permissions-based federation between independent Ataniq instances.
- qargi for governed project development and development evidence.

These are planned decisions. The [architecture](/architecture/) page says which parts exist in code and which do not.

## 2. Maturity

Ataniq is so far a developer foundation with offline development checks and internal libraries. Nothing described here is a released, qualified product.

A short form of the README's status table:

- Dispatch: a shipped internal deterministic coordinator, exercised with fake boundaries.
- Journal: a shipped, guarded, persistent Linux SQLite journal and a read-only preflight for existing stores. Production durability is unqualified.
- Commands: shipped public typed command contracts, strict JSON codecs and canonical binary bindings.
- Cursors: an internal encrypted cursor codec with strict decoding and a bounded epoch reservation allocator. Cryptographic assurance and conformance are unqualified.
- Controller qualification: a finite, synthetic model of controller handoff with an independent verifier. Its 32 lawful rows and four mutated-evidence controls matched the frozen expectations. This covers bounded model consistency only. Real controller authority, exclusive receiving routes and native attachment remain unqualified.
- Service and clients: the production service, runner, provider conversations, authenticated durable admission, execution adapters, provisioning, and a released CLI and console remain pending.

## 3. What is provisional and unqualified

- By default, `ataniqd run` serves read-only queries. The canary build adds attended canary and scratch lead modes. On the scratch machine only, the separate dev launch build can start a managed lead after a confirmed desk request, a seat decision for that start and checks including a valid waiver. Release builds refuse managed mode.
- The terminal console is provisional and has three modes: a demo with sample cards, an attach view of a scratch agent's session from a holder (not managed by the daemon), and a read-only view of the daemon's leads. Only against a tagged daemon under `--scratch` does it also show a leads view that drives scratch leads. It has no provider integration. No mode is a qualification.
- The lead sandbox remains unqualified. The [architecture](/architecture/) page explains which builds can start a holder and how those trials differ from the standalone scratch holder.
- Live Claude and Codex attachment are unqualified. Current provider-specific coverage is Codex mock tests, alongside Linux/amd64 host and SQLite qualification fixtures.
- Release builds of the daemon contain no owner channel and no canary mode.
- Federation is planned. No live peers are enrolled.

The [safety](/safety/) page lists what is not yet enforced.

## 4. Where to start

- To understand the parts and how they fit: [architecture](/architecture/).
- To see what protects what, and what does not yet: [safety](/safety/).
- To build the project and run its checks: [build and check](/build-and-check/).
- To see the terminal console: [console](/console/).
- To read how instances are meant to work together: [federation](/federation/).
- To learn how these pages are made and checked: [about](/about/).

The repository holds more than these pages. It also has owner-only runbooks and the records of qualification sittings. They are for the owner of an installation and are not summarized here.

The [releases](/releases/) page is generated from the changelog.
