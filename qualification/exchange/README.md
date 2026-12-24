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
