# Exchange intake template

`exchange-intake.json` is the sandbox template that `ataniq-intake fetch` uses
to collect a managed lead's commits on the dev server. The format is
[the sandbox template](../../docs/lead-intake.md#the-sandbox-template), version 1.

- **Serve:** both serving commands are one launcher,
  `/usr/lib/ataniq-devlaunch/ataniq-intake connect`. It connects to the
  socket `/run/ataniq-devlaunch-exchange/{project}/{role}.sock` and names the
  project and the role. `serve.upload_pack` runs the fetch through it (git
  appends the repository path as one more argument). `serve.measure` is the
  same list with `--measure` added, and its environment, `serve.measure_env`,
  is `PATH=/usr/bin:/bin` alone. The serving half of the fetch is on the other
  side of the socket: the template has no `{tree}`, because the collecting side
  never names the lead's tree.
- **Repository:** `serve.repository` is `/ataniq/clone/{project}`, a path
  that must not exist on the host. The fetch refuses a path that exists.
- **Verify:** the `verify` section is the canary template's
  ([`canary-intake.json`](../canary/templates/canary-intake.json)), unchanged.
  It must stay equal to it: the test of this folder compares the two.
- **The socket's unit:** the agent kit
  ([`agent-kit.sh`](../devlaunch/agent-kit.sh)) renders the unit that owns the
  socket. The template only names the socket's path.
- **The installed copy:** on the dev server the copy that the intake reads is
  root's. A policy names it by its SHA-256, so an installed copy that differs
  from the one the policy names is a different file.
- **A change:** this file says what the coordinating lead may run. A change of
  it is a change of that, and comes to the owner. It also changes the file's
  SHA-256, which the policy names.
- **The test:** `go test ./qualification/exchange/` checks form only: that
  the intake's own loader accepts the file and makes a valid plan, the exact
  words of both serving lists, that the `verify` section equals the canary's
  and that nothing in the file names the lead's tree. It starts no launcher,
  connects to no socket and runs no bubblewrap.

## The template that verifies this repository

The canary's verify view holds no Go toolchain and no module cache, so no gate
of this repository can build in it. `ataniq-intake.json` is a second template
for that: its `serve` section is `exchange-intake.json`'s, unchanged, and its
`verify` section is the canary's with these additions and nothing else.

- **Two read-only folders on the dev server**, each shown at its own path:
  - `/usr/lib/ataniq-devlaunch-go` holds the Go toolchain that
    [`.go-version`](../../.go-version) pins, a whole Go root, so that
    `bin/go version` prints exactly that version. Its `bin` comes first on the
    view's `PATH`, which is how `scripts/go-tool.sh` finds it: a scratch clone
    has no `build/go-toolchain` record.
  - `/var/lib/ataniq-devlaunch-exchange/modcache` holds the modules of
    [`go.sum`](../../go.sum), as `make bootstrap` downloads them. It is the
    view's `GOMODCACHE`, and the build only reads it.

  Root makes both and owns them, with the step `exchange-go` of the agent kit,
  which the kit prints for this template: see
  [the Go folders of the machine](../devlaunch/README.md#the-go-folders-of-the-machine).
  They belong to the machine and not to one project.
- **The variables:** `GOMODCACHE` as above, `GOCACHE=/ataniq/scratch/go-cache`
  and `GOTMPDIR=/ataniq/scratch`, so the build cache and Go's work files lie in
  the scratch folder on disk, outside the checked-out tree, and not in the
  memory-backed `/tmp`. `CGO_ENABLED=0`, the setting of the Makefile's release
  builds, so the build runs no C compiler of `/usr`. The view sets no
  `GOFLAGS`: the wrapper clears it and sets `GOTOOLCHAIN=local`,
  `GOPROXY=off` and `GOSUMDB=off` itself.
- **The gates:** [`ataniq.policy.json`](#the-policies) holds two gates
  and nothing else: `build`, which runs `sh scripts/go-tool.sh build ./...`,
  and `test-binaries`, which runs
  `sh scripts/go-tool.sh test -run '^$' ./...`. The second builds every test
  binary and starts each with no test selected, so every package initialiser
  and every `TestMain` runs. Both run the branch's own code, and
  `scripts/go-tool.sh` is the branch's own copy of the wrapper. The verify view
  is the only fence around them.
- **The test:** `go test ./qualification/exchange/` also checks this file for
  form: the intake's loader accepts it and makes valid plans, its `serve`
  section equals `exchange-intake.json`'s, and its verify view differs from
  the canary's only by the additions above, binds no home folder, `/etc`,
  `/run` or lead state, writes only the scratch and the home folder and keeps
  the network off. Whether the gates pass in the view is shown only on the dev
  server.

## The first verify on a machine

A gate that fails because of the machine is final for the files it ran on, like any
other failure ([verify](../../docs/lead-intake.md#verify)). So it would be good to run
both gates on a commit of `develop` that is known to pass before any lead's branch is
verified. The intake has no form for that which the coordinating lead may run without a
lead's exchange:

- `verify` checks only a branch below `refs/leads/ROLE/heads/` of the mirror. Only the
  intake's own `fetch` writes there, and the coordinating lead may run it only with a
  policy. That form is `fetch --remote`, from a lead's exchange.
- A commit of `develop` that the coordinating lead puts into the mirror is an upstream
  branch, and `verify` takes none.

This holds in a throwaway state root too, so the agent kit prints no such step. The step
`exchange-go` checks the two folders and their modules, and neither the view nor the
gates. The first verify of a lead's branch is also the first run of the gates on that
machine. When a gate fails there because of the machine, the ways on are those of
[policy mode](../../docs/lead-intake.md#policy-mode-and-the-merge-listing): a change to
the files or a new policy file.

## Both templates

The verify view gives whatever a gate runs a memory-backed `/tmp` without a
size and two writable folders on the collector's disk (scratch and home),
bounded only by the run's time and output limits (`verify.Limits`). The
socket path is built from project and role
(`/run/ataniq-devlaunch-exchange/PROJECT/ROLE.sock`), so long names can pass
the 107 bytes a socket path may have, and `connect` then refuses at usage.

## The policies

A policy says, for one project and one lead role, which changed paths the
coordinating lead may integrate by itself and which come to the owner first.
Its format is package `internal/intake/policy`'s. This folder holds four.

- **`proof.policy.json`** is the proof project's (`exchange-proof`). It binds
  `exchange-intake.json` by its SHA-256. Its ordinary list holds the files
  whose names end in `.md` or `.txt`, at depths one to eight: the list matches
  whole paths, so each depth is a pattern of its own, and a deeper file is the
  owner's. It adds no owner-first rule. Its one gate, `tree`, runs
  `test -f README.md`, a test of the shell alone: the canary's verify view
  has no Go toolchain.
- **`ataniq.policy.json`** is this repository's. It binds
  `ataniq-intake.json` by its SHA-256 and holds the two gates above. Its
  ordinary list is the changelog fragments (`/changelog.d/*.md`), the guides
  (`/docs/*.md`) and the Go files of the packages named under
  [ordinary Go code](#ordinary-go-code), and nothing else.
- **`qargi.policy.json`** is the Qargi repository's: see
  [the policy of the Qargi repository](#the-policy-of-the-qargi-repository).
- **`qargi-trial.policy.json`** is for a throwaway project (`qargi-trial`) that
  works on a copy of the Qargi repository. It is `qargi.policy.json` but for the
  project name, and a test holds the two together.
- **All four** are for the role `lead`, take the same numbers for the fetch, the
  arrival screen and a small change, and allow only targets below `accepted/`.
- **Login names and markers:** `proof.policy.json` names none.
  `ataniq.policy.json` holds the list the owner approved, the two Qargi policies
  hold the same one, and
  [the arrival screen](../../docs/lead-intake.md#a-remote-source)
  refuses a fetch that holds one. It finds a file or folder named exactly
  `.credentials.json` or `active_config`, and a marker in a file, a path, a
  commit (message, author or committer) or a ref name. The markers are written
  as hex. They are the beginnings of API keys, of admin API keys, of OAuth
  access and refresh tokens and of session keys, and the name of the field
  that holds the OAuth login in a login file. It is a plain search for those
  bytes: a login that was re-encoded, split or renamed passes. So the list
  does not replace the lead's network limit. No file of this repository may
  hold a marker in plain text, or a path one of the names: the screen would
  refuse a change of it. Before the policy is installed, the owner checks the
  list against the field names of a real login file. That check prints
  beginnings only, never a value.
- **An allow list:** the ordinary list names what is ordinary, and every
  changed path that is not on it comes to the owner. A pattern of the list is
  anchored at the repository root and matches a whole path, element by
  element. The owner-first patterns are added to the built-in set of
  execution-config rules, and a path they match comes to the owner whatever
  the ordinary list says. So a later widening of the ordinary list cannot
  reach them.
- **The installed copy:** on the dev server the copy that the intake reads is
  root's. The intake names it by its SHA-256, and the tracked file here is the
  source: the two are compared by digest, so an installed copy that differs is
  a different policy.
- **A change:** a change of a policy is the owner's. The files lie below
  `/qualification/`, which `ataniq.policy.json` makes owner-first, so no
  change of one can be ordinary.
- **A wider list:** to propose one, change the ordinary list of
  `ataniq.policy.json` and the golden
  [`testdata/ordinary-border.golden`](testdata/ordinary-border.golden) in the
  same change (`go test ./qualification/exchange/ -run
  TestRepoPolicyBorderGolden -update` rewrites it). Both are owner-first. The
  golden holds the top-level folders that hold an ordinary file and, in each,
  the entries that are not ordinary, or hold a file that is not. A new
  changelog fragment, a new guide on the list and a new file of a package that
  is there do not change it. A change of the border does, and so shows in
  review, and so does a new folder directly in `internal`: it is not ordinary,
  so the change that makes it adds its line. A folder with tests is always in
  the golden, on the list or not, so a new Go pattern shows in the policy
  file's own diff and not in the golden.
- **The confinement and authority code:** a managed lead that works on this
  repository edits the code that confines it or holds authority over it, so
  no path of that code may be on the ordinary list, now or after a later
  widening. `TestRepoPolicyConfinementIsNeverOrdinary` reads the raw
  `ordinary` list of `ataniq.policy.json` and holds that no pattern can match
  a path below one of the folders in `confinementFolders` (`policy_test.go`):
  the folders of the limits, the approval, the keys, the gates, the witnesses,
  the host layout, a lead's environment and records, the intake, the program
  that pushes to GitHub, the commands that run them, the proxy of the network
  limit, and the console with its client and its views of approvals, leads and
  pairing, plus the folders planned for the request channel. The list errs on the side of the owner's
  sign-off. An `owner_first` rule does not excuse a pattern, since it could be
  taken back. Each folder must exist, and a new package of this kind is added
  to the list in the change that makes it. `TestConfinementReach` tests the function
  that decides a pattern's reach against the intake's own matcher.
- **Guides that are rules:** an agent reads a guide that
  [`AGENTS.md`](../../AGENTS.md) links as a rule of what it may run, and
  [`docs/lead-intake.md`](../../docs/lead-intake.md) is the manual of the
  commands the coordinating lead runs. So these guides are the owner's, each
  named in `owner_first` by its whole path, and so is every guide that names a
  root command (`sudo`, `systemctl`, `runuser`, `systemd-run`, `pkexec`,
  `doas`, `run0` or `su -c`), and so is a guide that tells an agent which
  commands to run (`docs/qualification-codex.md`,
  `docs/qualification-lead-mirror.md` and `docs/terminal-qualification.md`),
  which is named by hand: no test finds a new one. A new link in `AGENTS.md`
  to a guide of `docs/` needs the guide on that list, and a new guide with a
  root command too: the tests fail until it is there. `docs/design/` and
  `changelog.d/README.md` are owner-first as well.
- **What no widening may reach:** four kinds change what a test or a build
  runs: the files below a `testdata` folder, goldens, `*_test.go` files and the
  inputs of `go:embed`. The first three are owner-first patterns. The inputs
  of `go:embed` have no pattern: the test reads every embed line of the
  tree's Go files and holds that no file they name is ordinary. Scripts, make
  files, the toolchain and module files, unit, names and template files, the
  instruction files, the folders `deploy`, `qualification`, `packs`,
  `third_party`, `scripts`, `tests` and `.github`, the import guards and the
  packages and commands of the intake and of the program that pushes to GitHub
  are owner-first patterns too.
- **The gates:** with `ataniq-intake.json` the gates of
  `ataniq.policy.json` build the branch's code. Whether they pass in the
  verify view is shown only on the dev server.
- **The tests:** `go test ./qualification/exchange/` reads the policies
  with the intake's parser and checks their values and template digests. For
  `ataniq.policy.json` it walks the working tree from the repository root,
  skipping only `.git`, `build` and `.claude/worktrees`, and judges each file
  as the review would, with its mode from the tree: no file of a mechanical
  kind (above, and any file that starts with `#!` or has an executable bit) is
  ordinary, and the ordinary files among the Go files and below `cmd` and
  `internal` are exactly the Go files of the listed packages, without their
  test files. It also holds the golden, the guides by name, and that no path
  of the tree holds a login name and no file a marker of the policy. It gives
  the screen made from `ataniq.policy.json` samples of each name and marker in
  a repository of its own, and expects each refused. Run it on a clean tree:
  an untracked file is judged like any other.

## Ordinary Go code

The Go files directly in these folders are ordinary. Their test files, their
`testdata` and what they embed are not.

| Folder | What it holds |
| --- | --- |
| `internal/appmodel` | the values and the wire form of an application command |
| `internal/genesis` | the package comment of the interview's packages; each package below it is the owner's |
| `internal/marshaljson` | the reader of Qargi's JSON documents |
| `internal/operatorcli` | a provisional command-line adapter over `appmodel` |
| `internal/terminalconsole/sessionreplay` | the format and the player of the console's sample recordings |

- **What gets on the list:** a package whose code does not run as root and
  does not run in a service that confines, starts, stops, approves for,
  journals for or sends to a lead, or that holds or checks a key, a login, a
  grant or a peer. No such service links one of these packages today:
  `sessionreplay` is linked by the console, for its samples, and by the tool
  that makes them, and the others by no program. A package in doubt stays off.
- **One pattern per folder:** each folder is named in full
  (`/internal/NAME/*.go`), and a folder below it needs a pattern of its own. A
  wildcard in place of a folder's name (`/internal/*/*.go`) would also reach
  the confinement code and every package made later, so
  `TestRepoPolicyOrdinaryGoFiles` refuses one.
- **A new package is the owner's** until the list names it, and so is a new
  folder below a listed one. A new Go file in a listed folder is ordinary.
- **When a program starts to use a listed package:** Go code runs in every
  program that links it, so a package that the daemon or another program of the
  confinement code starts to import comes off the list in the same change. That
  change edits the importing code and so is the owner's; no test finds the
  import.

## The policy of the Qargi repository

`qargi.policy.json` is for a managed lead that works on the Qargi repository.
It binds `exchange-intake.json` by its SHA-256.

- **The three groups:** an owner-first path comes to the owner whatever the
  ordinary list says, an ordinary path needs no sign-off in a small change that
  passed the gate, and a path in neither group is not ordinary either, so the
  reviewer names it one by one. `review` flags the first and the last group
  alike. The difference is that a wider ordinary list can never reach an
  owner-first path.
- **Owner-first, for GitHub:** everything below `.github/`, and what the
  release workflow runs outside it. Its job `publish`, the only one with a token
  that writes, runs `lib/changelog_section.sh` and `lib/release_notes.py`. Its
  job `verify` decides whether `publish` runs, and loads `lib/owner_sig.py`.
  `tests/conformance/check-record/verify-record.py` checks the owner's signature
  on the trust set in a job that only reads.
- **Owner-first, for the installed tool:** what installs or upgrades it
  (`lib/install_record.py`, `lib/checkout_exclude.py`, `lib/provider.py`,
  `lib/upgrade.sh`, `lib/upgrade_auto.py`), what signs for it
  (`lib/release_sign.py`, `lib/marshal_sign.py`) and `tests/run.sh`, which runs
  the tests. The lists of tests, such as `tests/suite.txt`, are in neither group:
  the reviewer checks that no test is dropped there.
- **Owner-first, for the rest:** the instruction files; the folders whose text
  an agent gets as its rules (`agents`, `canon`, `contract`, `packs`,
  `provision`, `roles`, `skills`); the documents that instruct an agent, that an
  owner-first file links or that say what a lead may reach; the installer, the
  commands in `bin`, the make files and `VERSION`; unit files; and git's
  attribute and ignore files.
- **Ordinary:** ten documents, each by its whole path. There is no wildcard,
  because no test here sees that repository: a new document could be a rule for
  an agent, so it is in neither group until someone has read it and the list
  names it. The repository has no changelog fragments. Its `CHANGELOG.md` is in
  neither group, since the release job publishes a section of it.
- **What no pattern catches:** a file whose path no pattern names can still change
  what a release check loads. The reviewer looks at new files beside programs.
- **The gate:** one, `tree`, which runs `test -f README.md`. It says nothing
  about the code. The repository's own suite starts sandboxes, and the intake's
  view allows none inside it. The full run on GitHub is the outside verdict: read
  it for the exact commit before a merge.
- **The numbers** are those of the other policies. The limit on commits
  counts only new ones, so the mirror must hold the commit that the lead's clone
  was made from.
- **Markers in that repository:** a few of its files (the rules of its secret
  scan and some tests) hold the beginning of a key as plain text. The screen
  refuses a fetch that changes such a file, until the file writes the text in
  another form.
- **The tests** need no checkout of that repository. They hold the policy
  against paths written down in `qargi_policy_test.go`, so they do not see a
  file that is renamed there or a document that a rule starts to link. Whoever
  changes this policy, or a workflow there, compares the two by hand.
