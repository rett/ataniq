# Maturity

This table describes [release 0.0.24](../CHANGELOG.md#0024---2027-01-01).

| Capability | Status | Source |
| --- | --- | --- |
| Deterministic dispatch coordinator with fake boundaries | Library | [Status in detail](status.md#maturity) |
| Guarded SQLite journal; production durability unqualified | Library | [Status in detail](status.md#maturity) |
| Linux/amd64 SQLite default-VFS settlement harness; qualification needs the strict host gate | Scratch only | [Settlement guide](../qualification/sqlitesettlement/README.md) |
| Static Linux/amd64 host observations and opt-in lead-mirror template checks | Scratch only | [Host observations](qualification-host.md), [mirror harness](qualification-lead-mirror.md) |
| Typed command contracts and codecs | Library | [Application contracts](design/application-contracts.md) |
| Encrypted cursor codec | Library | [Status in detail](status.md#maturity) |
| Controller-handoff model and independent verifier; bounded synthetic results only | Library | [Controller qualification](../qualification/controllerhandoff/README.md) |
| Codex mock tests; live attachment unqualified | Library | [Codex qualification](qualification-codex.md) |
| Production orchestration service, runner, authenticated durable admission and provider execution | Proposed | [Status in detail](status.md#today) |
| An agent on one computer under the user's own account: `ataniq` and its Debian package; the sandbox is checked at every start and not audited | Release | [Guide](one-machine.md) |
| Answers to that agent's questions on the user's phone: `ataniq phone`; not audited, tried with Chromium, not yet with every phone | Next release | [Guide](working-alone.md#answer-on-your-phone) |
| Work on a schedule for that agent: `ataniq schedule`; not audited | Next release | [Guide](working-alone.md#give-it-work-on-a-schedule) |
| An API key for that agent, kept outside the sandbox: `ataniq key`; not audited | Next release | [Guide](working-alone.md#use-an-api-key) |
| Released console | Proposed | [Console guide](terminal-console.md) |
| Console `--demo`, `--attach` live scratch holder, and `--daemon DIR` read-only daemon view | Scratch only, untagged, provisional | [Console guide](terminal-console.md) |
| Scratch lead control in the console with an `ataniq_canary` daemon | Scratch only | [Console guide](terminal-console.md#lead-control-scratch-daemon-only) |
| Provisional daemon with read-only status by default, managed launch refused | Release | [Daemon guide](lead-daemon.md) |
| Attended canary daemon and scratch leads, `ataniq_canary`, unqualified | Scratch only | [Scratch leads](scratch-leads.md) |
| Managed dev launch with waiver and seat approval, `ataniq_devlaunch`, unqualified | Scratch only | [Daemon guide](lead-daemon.md) |
| Owner channel and seat gate with stand-in door, `ataniq_ownerchannel`, unqualified | Scratch only | [Seat gate](seat-gate.md) |
| Seat pairing, approval of additional passkeys and managed desk cards on the dev launch gate, `ataniq_devlaunch`, provisional | Scratch only | [Seat gate](seat-gate.md) |
| Daemon and seat rollback checks for journals that have used key additions | Release | [Seat gate](seat-gate.md) |
| Phone view of desk-enabled scratch lead replies, `ataniq_ownerchannel` and `ataniq_canary` | Scratch only | [Seat gate](seat-gate.md#leads) |
| Desk broker binary (`ataniq-desk`), untagged | Release | [Desk guide](desk-control.md) |
| Managed desk directory, control windows and live view, served only by the `ataniq_devlaunch` daemon | Scratch only | [Desk guide](desk-control.md) |
| Exact-launch desk stop and rate-limited brake, `ataniq_devlaunch` daemon | Scratch only | [Managed lead stops](desk-control.md#managed-lead-stops) |
| Untagged release seat and optional notifier; managed gate needs the dev daemon | Release | [Seat gate](seat-gate.md) |
| Seat decision journal and verifier; journal configured for control cards | Release | [Release 0.0.18](../CHANGELOG.md#0018---2026-12-01) |
| Witness phone notices through configured notifier; auto-reclaim requires a ready notice path | Release | [Release 0.0.19](../CHANGELOG.md#0019---2026-12-04) |
| Draft and check a managed activation record and compare the home's reading | Release | [Release 0.0.18](../CHANGELOG.md#0018---2026-12-01) |
| Managed home gate for an enrolled daemon; launch records require a fresh witness view and valid activation | Release | [Release 0.0.18](../CHANGELOG.md#0018---2026-12-01) |
| Project enrollment at the home for an enrolled daemon; witness session and owner acknowledgement as needed | Release | [Release 0.0.19](../CHANGELOG.md#0019---2026-12-04) |
| Authority host release pull and switch, with owner steps | Release | [Pull guide](../deploy/authority-host/DEPLOY.md) |
| Checkpoint home identity and attended pilot | Release | [Home guide](home.md) |
| Managed executables built without tags; managed launch remains unqualified | Release | [Managed build](../AGENTS.md) |
| AI host service-user and desk account checks, read-only | Release | [Service-user checks](../deploy/ai-host/svc-users/README.md), [desk check](../deploy/ai-host/desk/README.md) |
| AI host service-user install kit, applied by the owner | Release | [Install guide](../deploy/ai-host/svc-users/INSTALL.md) |
| Provisional scratch lead holder and attach client | Scratch only, untagged, provisional | [Holder guide](lead-holder.md) |
| Qualified managed lead holder and attach path | Proposed | [Holder guide](lead-holder.md) |
| Lead sandbox profile, launch-plan generator and assertions, unqualified | Library | [Sandbox guide](lead-sandbox.md) |
| Opt-in lead sandbox qualification harness, unqualified | Scratch only, untagged | [Sandbox guide](lead-sandbox.md) |
| Managed probe preparation of a lead's folders and mount points, a root step typed by the owner | Release | [Managed provisioning](managed-provisioning.md#who-makes-the-files-and-in-what-order) |
| Qualified lead sandbox | Proposed | [Sandbox guide](lead-sandbox.md) |
| Fenced message injection library, tested with recorded screens | Library | [Injection guide](lead-injection.md) |
| Fenced message delivery by a scratch holder, `ataniq_canary`, unqualified | Scratch only | [Injection guide](lead-injection.md) |
| Owner's manual intake, provisional and unqualified | Scratch only, untagged | [Intake guide](lead-intake.md) |
| Render service accounts, folders and units installed without starting services | Release | [Install guide](../deploy/ai-host/svc-users/INSTALL.md) |
| Authority-host witness polling a pinned render anchor peer and signing receipts, challenged reads and refusals | Release | [Render broker](render-broker.md) |
| Render broker, local witness and anchor relay, provisional and unqualified | Scratch only | [Render broker](render-broker.md) |
| Version 3 managed inputs pin the skill manifest and instruction file. Older inputs report unpinned skills. | Library | [Release 0.0.20](../CHANGELOG.md#0020---2026-12-15) |
| Root lists an enrolled, provisioned lead at the desk with `admin define`, `ataniq_devlaunch` | Scratch only | [Dev launch guide](../qualification/devlaunch/README.md) |
| Root retires the closed launches of a project at rest with `admin retire`, `ataniq_devlaunch` | Scratch only | [Dev launch guide](../qualification/devlaunch/README.md#runtime-files-and-the-admin-retire) |
| Dev agent, seat and configuration kits | Scratch only | [Dev launch guide](../qualification/devlaunch/README.md) |
| Dev remove kit: root removes one managed project by a confirmed plan and the owner's word file | Scratch only | [Dev launch guide](../qualification/devlaunch/README.md#removing-a-project) |
| Deploy dev binaries to the scratch machine and update their pins | Scratch only | [Dev launch guide](../qualification/devlaunch/README.md) |
| Dev unit-proof harness; host proof is separate | Scratch only | [Release 0.0.19](../CHANGELOG.md#0019---2026-12-04) |
| Waiver-use audit, `ataniq_devlaunch`, root only | Scratch only | [Release 0.0.19](../CHANGELOG.md#0019---2026-12-04) |
| Dev witness build, `ataniq_devlaunch`; keys, slot and certificate are the owner's | Scratch only | [Dev launch guide](../qualification/devlaunch/README.md) |
| Phone approval of authority-host releases (WebAuthn over NFC) | Proposed | [Outward keys](outward-keys.md) |
| Peer federation | Proposed | [Federation](federation.md) |
| Provider feature packs | Proposed | [Architecture decisions](status.md#architecture-decisions) |
| Persistent general-purpose supervisors, bound to a Qargi project and skillset for software; other custom agents | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Requested agent creation from sealed skills and pinned hashes, with seat cards | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Host-side request channel to Qargi gates for a managed lead | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Creation proof before lead migration, with tamper refusal and retirement | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |
| Fenced short-lived task agents with signed skillsets and profile envelopes | Proposed | [Qargi and Ataniq](architecture.md#qargi-and-ataniq) |

## How to read this

Release means available to an owner through release binaries or documented
release steps, subject to the conditions in the row and source. Next release means
built and in `develop`, but in no release yet. Scratch only
means available only for scratch or development use, in a build or with a
program that no release ships as a supported capability; each row names its
build tag, if any. Library means shipped code exercised through tests as a
foundation, not an owner capability. Proposed means planned or ruled but not
yet available as the capability named. A row moves only when its source changes.

The open question is whether Qargi freezes its guard. The answered ones are in
[Qargi and Ataniq](architecture.md#qargi-and-ataniq).
