---
title: Safety
description: The safety model of Ataniq (sandbox proposal, seat gate, outward keys, approvals) and a plain list of what is not yet enforced or qualified.
doctype: explanation
---
This page describes the safety model Ataniq is built toward and says, for each part, how much of it exists. Read the last section first if you want the short answer: none of it is qualified.

## 1. The model in one paragraph

A managed lead is meant to run in a sandbox that limits what it sees and reaches. Approvals are meant to come only from the owner: today the owner's direct words, at the desk or on a phone with a paired passkey, and later delegation grants signed back to the owner's root key. Different credentials cover Git access, release signing and desk login. Each part has a proposal or a provisional implementation. None has been qualified.

## 2. The lead sandbox

The [lead sandbox guide](https://github.com/rett/ataniq/blob/master/docs/lead-sandbox.md) is a proposal that awaits qualification and the owner's decision on the profile. It says that it does not describe a sandbox that is qualified, safe or supported.

A managed lead is an agent session that Ataniq would run for one project in its own clone. The profile says:

- what the lead sees, the file-system view;
- what it can reach, the network;
- who it is, its identity and environment, with an allowlist of environment variables;
- what is checked before the agent starts, eleven start-up assertions;
- the launch command that makes all of that so.

The code builds one launch command from pasta, a pass-through step and bubblewrap, and parses it back to verify it. The profile is Go data and checks. The generating packages run no program.

What exists and what does not:

- The profile, the plan builder, the host-side folder checks and the start-up assertions are built, and each is unqualified.
- Ordinary tests start no sandbox. A coordinator can run an opt-in qualification harness on a chosen host.
- The canary build can run sandboxed trials under `--canary` and `--scratch` with assertion 10 waived. The separate dev launch build has a managed start path with its own waiver on the scratch machine. Neither path establishes qualification.

The guide lists open points that the owner or a qualification run must settle. Among them:

- Outbound network traffic is not narrowed. The sandbox can reach the host's own non-loopback addresses and the local network.
- The derived DNS configuration skips the host resolver's policy.
- Nested sandboxes are allowed for now, which leaves a larger kernel surface.
- A lead can rename its `.git` folder and build another. The read-only binds are defence in depth, and the rule that no owner-side tool uses a lead's tree is not enforced there.

## 3. The same-user limit

The standalone scratch holder runs as your user. Its unconfined agent can read and write whatever your user can. Another unsandboxed process of that user can ask for a ticket, read the console's memory or talk to the control socket. This limit applies to `ataniq-holder --scratch`, a different path from the daemon's scratch leads.

Do not run a real lead this way. Give a provider agent nothing you would not give any other program that runs as you.

## 4. The seat gate

The [seat gate guide](https://github.com/rett/ataniq/blob/master/docs/seat-gate.md) describes two provisional phone approval paths. The phone talks to the seat web app. The seat connects to the gate using mutual TLS with pinned keys. Signing in with a passkey decides nothing. Each decision needs a fresh assertion for that card.

- The scratch owner channel serves the gate with `--owner-channel --seat-gate ADDR`. A STAND-IN banner identifies the scratch approval door. Its decisions affect scratch state.
- The managed gate in the dev launch build handles desk control cards on the scratch machine. Root initiates pairing through the admin socket and the owner makes the passkey on the phone. A control window alone cannot authorize a start. Each start needs its own seat decision and must pass the daemon's preflight.

Limits of the scratch owner-channel trial include the following.

- A passkey assertion binds the card's digest, not what the phone showed. A taken-over seat host or proxy can show one card and ask for another, and can turn a login into a decision.
- Strangers who reach the seat can use up its limits and keep the owner from pairing or logging in on the phone for a while. The desk is never affected.
- The lead's sandbox must not reach the gate's port, and no qualification case shows that yet.
- Nothing is queued while the phone or the gate is offline.
- Push notices are not tried on a phone. They have no quiet hours and no fallback.

There is no production mode of the daemon for the gate yet.

## 5. Approvals

Only the owner's direct words, or, once it is built, a delegation-chain grant whose signatures verify back to the owner's root key, are meant to approve anything. Grants exist only as a specification: no grant format, signer or verification is implemented, so today approvals are the owner's direct words. Terminal output is never approval. Session launch, cancellation, pack installation, project adoption and release are separate permissions. Release and deployment authority stay separate from execution in federation too.

The terminal console has an approvals view. With `--demo` its cards are samples and a decision changes nothing. A release daemon has no owner channel, so no approval is possible with it. See [console](/console/).

## 6. Outward keys

The [outward keys guide](https://github.com/rett/ataniq/blob/master/docs/outward-keys.md) separates the daily and backup security keys from a test key that never represents the owner. Git push requires touch. The qargi owner credential and managed desk login require PIN and touch.

For the owner's own Git pushes and commit signatures, the laptop forwards an agent only for the operation, with a lifetime and confirmation for each use. qargi release signatures use the resident owner credential directly. The separate authority-host release signing key stays on the authority host. The owner pulls and signs that release there.

## 7. What is not yet enforced

- No sandbox is qualified. A waiver for a trial does not qualify it.
- Managed seat decisions can authorize actions on the scratch machine only.
- The owner channel exists only in a tagged build and is unqualified.
- Delegation grants are specified only. No grant format, signer or verification exists.
- The same-user limit stands.
- Outbound network access from a sandbox is not narrowed.
- The owner manages the outward keys and confirms their use.
- Real controller authority, exclusive receiving routes and native attachment are unqualified.
- Cryptographic assurance of the cursor codec is unqualified.
- Live Claude and Codex attachment are unqualified.

The repository also holds owner-only runbooks and the records of qualification sittings. They are not summarized here.

## See also

- [Architecture](/architecture/)
- [Console](/console/)
- [Build and check](/build-and-check/)
- [Federation](/federation/)
- [Home](/)
