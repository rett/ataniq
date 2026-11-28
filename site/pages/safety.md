---
title: Safety
description: The safety model of Ataniq (sandbox proposal, seat gate, outward keys, approvals) and a plain list of what is not yet enforced or qualified.
doctype: explanation
---
This page describes the safety model Ataniq is built toward and says, for each part, how much of it exists. Read the last section first if you want the short answer: none of it is qualified.

## 1. The model in one paragraph

A managed lead is meant to run in a sandbox that limits what it sees and reaches. Approvals are meant to come only from the owner: today the owner's direct words, at the desk or on a phone with a paired passkey, and later delegation grants signed back to the owner's root key. Keys that act outside the development host are meant to stay on the owner's laptop. Each part has a proposal or a provisional implementation. None has been qualified.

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
- Only an opt-in qualification harness can launch the generated plan, on a host a coordinator chose. No ordinary test and no ordinary command launches it.
- Nothing starts a sandbox in ordinary use. In a build with the `ataniq_canary` tag, under `--canary`, the holder runs a copy of the harness's start sequence for one throwaway lead in an attended session. One assertion is waived by name there. Release builds do not contain it.
- Outside that canary run there is no holder that supervises a sandboxed lead. There is also no qualification record store and no shipped or reviewed seccomp filter.

The guide lists open points that the owner or a qualification run must settle. Among them:

- Outbound network traffic is not narrowed. The sandbox can reach the host's own non-loopback addresses and the local network.
- The derived DNS configuration skips the host resolver's policy.
- Nested sandboxes are allowed for now, which leaves a larger kernel surface.
- A lead can rename its `.git` folder and build another. The read-only binds are defence in depth, and the rule that no owner-side tool uses a lead's tree is not enforced there.

## 3. The same-user limit

The scratch holder and the scratch daemon run as one OS user. A scratch agent is not confined and can read and write whatever your user can. A process of the same user, outside a sandbox, can ask for a ticket, read the console's memory or talk to the control socket. The design accepts this limit for version 1. It stands until the sandbox that keeps leads off the daemon's user is qualified.

Do not run a real lead this way. Give a provider agent nothing you would not give any other program that runs as you.

## 4. The seat gate

The seat gate is the phone approval path. It exists only in a build with the `ataniq_ownerchannel` tag, under `ataniqd run --owner-channel --seat-gate ADDR`. Without that flag nothing in the daemon listens on the network.

The parts:

- The gate is a TCP listener of the daemon, on one address of the lead host.
- The seat is a web app on a separate authority host, which links to the gate. The owner's phone talks to the seat origin only, never to the gate.
- Each link uses TLS 1.3 and pins both keys. The gate holds a list of seat key fingerprints and the seat holds one per gate. The owner carries each fingerprint by hand from one host to the other. A seat whose key is not pinned is refused in the handshake.
- The phone logs in with a passkey. A login decides nothing.
- A decision is made only on a card's own page, with a fresh passkey assertion for each decision. One assertion decides one card once.
- If the answer to a decision is not clear, the page says "Decision sent. Outcome unknown." and the seat never sends the decision twice by itself.

The guide is [the seat gate guide](https://github.com/rett/ataniq/blob/master/docs/seat-gate.md). Its first rule is that the path is scratch only:

- The door behind the owner channel is a stand-in. A decision from the phone approves nothing real. The phone shows a STAND-IN banner, and the daemon prints one at start.
- The owner channel is unqualified.
- A process of the daemon's user outside a sandbox can read the gate key, add a pin, rewrite the origin file and edit the key list and the journal.

The limits the guide names for an operator include:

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

Outward keys act outside the development host: the authority host's deploy key, the git remote's push key and the key that signs commits, tags and releases. The owner's rule for them:

- They live on the owner's laptop, in its ssh-agent, until hardware security keys replace them.
- Each is loaded with a confirmation for each use and a lifetime.
- The agent is forwarded to the development host only for a deploy, push or release session, never for an everyday one, and is torn down when the step is done.
- A confirmation is accepted only right after the owner started the step that causes it. Any other prompt is refused and treated as an incident.
- No private key for the authority host, the git remote or signing lives on the development host.

Nothing in the repository sets any of this up. These are the owner's steps, written in [the outward keys guide](https://github.com/rett/ataniq/blob/master/docs/outward-keys.md). The guide also covers replacing an exposed key and the git host's branch and tag protection, which is the owner's setting.

## 7. What is not yet enforced

- No sandbox is qualified, and no managed lead runs in one. The only sandboxed lead is the throwaway one of an attended canary run in a tagged build.
- The seat gate decides nothing real. It is for scratch state.
- The owner channel exists only in a tagged build and is unqualified.
- Delegation grants are specified only. No grant format, signer or verification exists.
- The same-user limit stands.
- Outbound network access from a sandbox is not narrowed.
- Outward key handling is a rule the owner follows by hand. Nothing in the repository sets it up. The deploy driver only refuses to run without a forwarded agent that holds a key, and uses no key file.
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
