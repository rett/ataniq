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

  Root makes both and owns them. The step that makes them is not built yet.
- **The variables:** `GOMODCACHE` as above, `GOCACHE=/ataniq/scratch/go-cache`
  and `GOTMPDIR=/ataniq/scratch`, so the build cache and Go's work files lie in
  the scratch folder on disk, outside the checked-out tree, and not in the
  memory-backed `/tmp`. `CGO_ENABLED=0`, the setting of the Makefile's release
  builds, so the build runs no C compiler of `/usr`. The view sets no
  `GOFLAGS`: the wrapper clears it and sets `GOTOOLCHAIN=local`,
  `GOPROXY=off` and `GOSUMDB=off` itself.
- **The gates proposed:** `sh scripts/go-tool.sh build ./...` and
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

## Both templates

The verify view gives whatever a gate runs a memory-backed `/tmp` without a
size and two writable folders on the collector's disk (scratch and home),
bounded only by the run's time and output limits (`verify.Limits`). The
socket path is built from project and role
(`/run/ataniq-devlaunch-exchange/PROJECT/ROLE.sock`), so long names can pass
the 107 bytes a socket path may have, and `connect` then refuses at usage.
