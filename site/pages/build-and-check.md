---
title: Build and check
description: Set up a checkout of Ataniq, run make bootstrap and make doctor, run the four test suites and know which build targets are for the owner's trials.
doctype: how-to
---
This page is for a developer who wants to build Ataniq and run its checks. It follows the repository's `AGENTS.md`, which is the specification for setting up a checkout. Nothing here installs or runs a service.

## 1. Prerequisites

You need:

- Git
- Make
- a POSIX shell
- grep
- a Go bootstrap driver that supports toolchain selection, Go 1.21 or newer

The driver selects the developer Go version pinned in the repository's `.go-version` file. Do not copy the exact pin elsewhere. See [Go toolchains](https://go.dev/doc/toolchain).

Some parts need more at run time, and `make doctor` does not check them. The lead daemon, for example, needs Linux and a systemd user manager. pasta, bubblewrap and systemd are inputs of the owner's attended trials. They are not developer prerequisites, and ordinary tests never launch them.

## 2. Bootstrap

Review before you run. Preview the setup with `make -n bootstrap` and read `scripts/go-tool.sh`. Never run the bootstrap on a checkout you have not reviewed. Then run:

```sh
make bootstrap
```

The bootstrap resolves the selected toolchain through Go's verified toolchain mechanism, records its executable in ignored build state, and downloads module dependencies. It uses process-local settings, is idempotent and needs no root. Repeat it if the pin or the resolved executable changes. An already-exact driver works without the record.

## 3. Doctor

```sh
make doctor
```

Doctor verifies the checkout and prints one line per item. A Go diagnostic is printed indented above a `fail` line. It exits non-zero when something is missing.

- A line that starts with `missing`, `fail` or `error` is a problem.
- A line that starts with `expected` is a known failure that is accepted.

It checks the tools and the selected toolchain, and checks offline that every package and test loads from the module cache, with hashes that match `go.sum` and modules unchanged since download. It also checks that `grep` is installed. Run it before the tests and after pulling. A missing module is repaired by `make bootstrap`.

Offline mode disables dependency and toolchain acquisition. It does not confine the trusted Go executable or change the host's Go telemetry policy.

## 4. The test suites

All test targets run doctor first. There are four suites, because some code is behind build tags:

```sh
make test
make test-canary
make test-ownerchannel
make test-devlaunch
```

- `make test` runs the untagged suite offline. It includes the tests of the patched terminal modules and of `./tests/`.
- `make test-canary` runs the tests of code behind the `ataniq_canary` build tag.
- `make test-ownerchannel` runs the tests of code behind the `ataniq_ownerchannel` tag, alone and together with the canary tag.
- `make test-devlaunch` tests the dev launch code with its tag alone.

While tagged code exists, run all four in that order. CI runs them as four jobs. Run the whole suite once after a set of related changes, not after every edit. While you work, run only the check that covers what you changed.

Run `make test-dash` after a shell script or test stub change and before release. It runs the repository tests uncached with dash. It is separate from CI and the four suites.

Two smaller targets exist. `make test-dev` runs the targeted development-tooling checks. `make test-patched` runs only the patched modules' own tests.

## 5. Build targets

Building starts nothing. Every build target runs doctor first and writes into `build/` or a folder under it, which git ignores.

- `make desk-build` builds the static Linux/amd64 desk broker and renderer. The desk is the desk account's login shell. The renderer requires Landlock.
- `make managed-build` builds six untagged executables for root installation on the AI host. Its daemon refuses managed mode.
- `make home-build` builds the Linux `ataniq-home` command into the folder `build/home`. It is part of the checkpoint home identity ceremony.
- `make qualification-host-build` builds the static Linux/amd64 host probe and the explicit host driver.
- `make qualification-leadsandbox-build` builds the static probe `build/ataniq-probe` and the opt-in harness `build/qualification-leadsandbox`.

The two qualification targets only build the probes, the host driver and the lead sandbox harness. A coordinator alone runs the host driver and the harness, on a host the coordinator chose. The host software they exercise (systemd, bubblewrap, pasta, BPF) is a coordinator-only qualification input, not a developer prerequisite. Ordinary tests never launch services or namespaces.

These targets build trial binaries. No release or CI job uses them.

- `make canary-build` builds, with the `ataniq_canary` tag alone, the binaries of the attended canary run into `build/canary/`.
- `make ownerchannel-build` builds only the daemon, with the `ataniq_ownerchannel` tag alone, into `build/owner/`, for the owner's trial of the unqualified owner channel.
- `make scratch-seat-build` builds only the daemon, with both tags, into `build/scratch-seat/`, for the owner's trial of real scratch leads with the seat gate.
- `make devlaunch-build` builds the dev launch executables for the scratch machine alone. Its tag is never combined with either of the other tags.

These four tagged builds are provisional and excluded from releases. Agents must never run the built desk binary or files from `build/managed/` or `build/devlaunch/`.

The console and the daemon can also be built by hand with the repository's Go wrapper, as `docs/terminal-console.md` and `docs/lead-daemon.md` show.

## 6. Script permissions

Some scripts start units or sandboxes, remove state or run sudo. The list below gives the modes agents may run and covers only part of the [repository's run permissions](https://github.com/rett/ataniq/blob/master/AGENTS.md). Check that table for the exact actor, host and mode before using a kit. The lead's dev launch exceptions apply only on the scratch machine.

- `qualification/canary/run/canary-run.sh`: only with `--dry` or `--self-test`. Never without one.
- `qualification/canary/run/canary-prepare.sh`: only with `--dry` or `--self-test`.
- `qualification/canary/run/canary-reset.sh`: only with `--dry` or `--self-test`. It deletes folders after a word the owner types.
- `qualification/scratch-seat/prepare.sh`: only with `--dry` or `--self-test`. Its `--write` and `--status` are the owner's.
- `deploy/ai-host/ap14-level1.sh`: only with `--self-test`. Its `--check` runs sudo as root.

The tests under `./tests/` exercise these scripts on fixtures and temporary trees. They never run sudo.

The repository also holds owner-only runbooks and the records of qualification sittings. They are not covered here.

## 7. Changelog fragments

A user-visible change adds `changelog.d/SECTION-SLUG.md` in the same commit. After the release is dated, fold the fragments with `make changelog-fold ARGS='--into VERSION'` and run `make changelog-check` before the pull request. Neither command needs Go.

Follow the [fragment guide](https://github.com/rett/ataniq/blob/master/changelog.d/README.md). Use plain text for repository paths. The site generator checks link text and destinations again when it builds the releases page.

## See also

- [Home](/)
- [Architecture](/architecture/)
- [Safety](/safety/)
- [Console](/console/)
- [About these docs](/about/)
- [Repository README](https://github.com/rett/ataniq#readme)
