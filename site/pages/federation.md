---
title: Federation
description: How independent Ataniq instances are planned to coordinate with permissions in each direction, and the instance identity and project home that exist today.
doctype: explanation
---
Federation is planned to let independent Ataniq instances coordinate projects, exchange tasks and communicate in both directions over authenticated MCP connections. In the plan, each instance remains an independent authority for its projects, workers, credentials and resources, and needs no central instance and no shared provider.

Status: daemon state roots have local instance identities and enforce project lead assignments. Peer federation is planned. No live federation peers are enrolled by the design. The contract is [the federation contract](https://github.com/rett/ataniq/blob/master/docs/federation.md).

## 1. What exists today

Two pieces exist in the daemon:

- An instance identity in the daemon's state root.
- A recorded home for each project.

For a managed root, `ataniqd init --managed --state-dir DIR` prepares the identity. The first managed start creates the version 3 journal bound to the home pins. Release builds refuse managed starts.

The following enrollment and recovery instructions apply to ordinary and scratch roots. Run these commands as the daemon user while the daemon is stopped.

```sh
ataniqd init --state-dir DIR
ataniqd project-home --state-dir DIR --home self PROJECT
```

`init` creates `instance.key`, a private file in the state root that holds an Ed25519 seed. The instance's authority ID is 64 lowercase hexadecimal digits derived from the public key. It also creates `store.incarnation`, an independent random value, and binds the registry journal to both. Supply `--label` only on the first init. The label is for display.

A backup of `instance.key` holds a private seed, so protect it as a credential. A copied root is the same instance and must never run beside the original. The daemon refuses to start with a missing, damaged or unsafe identity, or with a journal that belongs to another instance or incarnation.

To restore an instance, stop the daemon, keep the old root and journal offline, restore the original key and run `ataniqd init --restored --state-dir DIR` once. It keeps the authority and draws a new incarnation. The command refuses while a journal is still in place, unless you pass `--leave-old-journal` to say the old journal will stay and fail its binding check. Afterwards run an ordinary `ataniqd init --state-dir DIR` to bind a new, empty registry, then reconcile the old lead history and enroll each project again before resuming work. See [the federation contract](https://github.com/rett/ataniq/blob/master/docs/federation.md) for the details.

## 2. Project homes

For ordinary and scratch roots, choose one home instance for each project and its long-lived branches. Its lead owns coordination and integration. The other instance runs offered work, such as member runs and suites, and returns results and patches to the home lead.

- On the home, run `ataniqd project-home --state-dir DIR --home self PROJECT`.
- On an executor, use the home's full authority ID in place of `self`.
- Repeating the same enrollment confirms it. A conflict exits with status 11.
- Version 1 does not detect two instances that claim the same project. The owner keeps one home per project and compares the printed `home_authority` on every instance.
- Define, start and coordinator admission are refused when the project has no home, when another instance is home or when no holder is assigned.
- Correcting a wrong designation is possible with `--replace` while the daemon is stopped and no lead or coordinator is defined. Moving a working home to another instance needs a future re-homing protocol.

## 3. Peers and directional grants

This section describes the plan.

A peer relationship binds an instance identity to configured endpoints and trusted authentication issuers or certificates. Authentication identifies a peer. Local policy decides what that peer may do.

- Each direction has its own explicit grants. A may submit tasks to B while B can only return status and results to A.
- Grants bind the peer, the originating principal, the local project mapping, the resource, the action, limits, expiry and the policy version.
- Permissions are separate for discovery, observation, coordination updates, task proposals, acceptance, execution, status reading, artifact transfer, cancellation requests and communications.
- Trust is not transitive. The initial implementation refuses onward delegation.
- Project identifiers are namespaced by instance identity. Sharing one project never reveals another's inventory, messages, logs or artifacts.
- Release and deployment authority stay separate.

## 4. Task exchange and coordination

This section describes the plan.

Peers are to exchange versioned proposals and acknowledged events rather than overwrite local project state. Concurrent edits use expected revisions, and conflicts are reported, never silently resolved by last arrival.

In the plan, a task offer carries origin identities, a content digest, requirements, inputs, resource limits, expiry and an idempotency key. Receiving an offer would only record a proposal, and acceptance would bind a local job and attempt to the exact offer.

Remote success would be execution evidence. It would not be local qargi verification, review acceptance, merge or release approval.

## 5. Load balancing

This section describes the plan.

The first operational target is two hosts, one independent instance on each. Scheduling is planned to be capability- and permission-aware. In the plan, the receiving instance independently admits the work and reserves capacity, and a sender's placement decision is not an execution grant.

The first version balances queued tasks. It does not move running sessions between hosts. If fencing or liveness cannot be established, the ambiguity is preserved and unsafe reassignment is blocked.

## 6. Messages, recovery and revocation

This section describes the plan.

Federation is planned as a versioned feature pack with typed MCP tools for offers, acknowledgements, updates, messages and cancellation requests. Terminal output and remote messages are untrusted content. They cannot grant authority.

The design uses durable outbox and inbox records, deduplication and bounded retries. It does not claim exactly-once execution across crashes and network partitions. Revocation blocks new admissions and further disclosure. A disconnected peer cannot prove that remote work stopped, so a cancellation is reported as pending or unknown until it is confirmed.

Both sides are planned to keep correlated audit receipts.

## 7. Implementation slices

The contract plans six slices: peer identities, grants and schemas; two-instance observation with fake credentials; durable task offers and result receipts; permission-aware placement; partition recovery, cancellation and revocation; and operator controls for peers and audit history. The plan is to test with two independent instances and a fake backend before any remote integration, and single-host success does not complete the milestone.

The contract names none of these slices as built. Peer federation is planned.

## See also

- [Home](/)
- [Architecture](/architecture/)
- [Safety](/safety/)
- [Build and check](/build-and-check/)
