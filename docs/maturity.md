# Maturity

As of 2026-12-05, reflecting release 0.0.19.

| Capability | Status | Source |
| --- | --- | --- |
| Released console; its provisional development demo shows fictional cards and decisions change nothing | Proposed | [Console guide](terminal-console.md) |
| Released console attach and daemon views; provisional development modes show a live scratch holder or a read-only daemon view | Proposed | [Console guide](terminal-console.md) |
| Scratch lead control in the console with an `ataniq_canary` daemon | Scratch only | [Console guide](terminal-console.md#lead-control-scratch-daemon-only) |
| Provisional, unqualified, read-only daemon skeleton | Release | [Daemon guide](lead-daemon.md) |
| Attended canary daemon and scratch leads, `ataniq_canary`, unqualified | Scratch only | [Scratch leads](scratch-leads.md) |
| Managed dev launch with waiver and seat approval, `ataniq_devlaunch`, unqualified | Scratch only | [Daemon guide](lead-daemon.md) |
| Owner channel and seat gate with stand-in door, `ataniq_ownerchannel`, unqualified | Scratch only | [Seat gate](seat-gate.md) |
| Seat pairing and managed desk cards on the dev launch gate, `ataniq_devlaunch`, provisional | Scratch only | [Seat gate](seat-gate.md) |
| Desk broker and provisional managed view; release daemon cannot host managed starts | Release | [Desk guide](desk-control.md) |
| Authority host release pull and switch, with owner steps | Release | [Pull guide](../deploy/authority-host/DEPLOY.md) |
| Checkpoint home identity and attended pilot | Release | [Home guide](home.md) |
| Managed executables built without tags; managed launch remains unqualified | Release | [Managed build](../AGENTS.md) |
| AI host service-user and desk layout checks, read-only | Release | [Service-user checks](../deploy/ai-host/svc-users/README.md) |
| AI host service-user install kit, applied by the owner | Release | [Install guide](../deploy/ai-host/svc-users/INSTALL.md) |
| Qualified managed lead holder and attach path; a provisional scratch holder exists | Proposed | [Holder guide](lead-holder.md) |
| Lead sandbox profile and qualification | Proposed | [Sandbox guide](lead-sandbox.md) |
| Hardware replacement of the authority host release signing key | Proposed | [Outward keys](outward-keys.md) |
| Peer federation | Proposed | [Federation](federation.md) |
| Provider feature packs | Proposed | [Architecture decisions](../README.md#architecture-decisions) |
| Persistent supervisors bound to Qargi projects and skillsets; other custom agents | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Requested agent creation from sealed skills and pinned hashes, with seat cards | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Host-side request channel to Qargi gates for managed supervisors | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Creation proof before lead migration, with tamper refusal and retirement | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Fenced short-lived task agents with signed skillsets and profile envelopes | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |

## How to read this

Release means an owner can use a tagged release's own binaries and documented
steps today. Scratch only means a tagged development build, excluded from
releases, is exercised on a scratch or development machine. Proposed means
designed, ruled or planned, not built. A row moves only when its source changes.

Open questions: the audience, the scope line, memory, scheduling, and a Qargi guard freeze.
