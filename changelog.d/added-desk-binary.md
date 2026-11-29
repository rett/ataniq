- `ataniq-desk`, the desk account's login shell, is added with `make desk-build`:
  a broker that takes the terminal, checks the daemon's user on the desk socket
  before it sends anything, and one Landlock- and seccomp-confined renderer
  process per viewed lead, joined by a checked cell-grid format. It has no
  control or view screen yet. See `docs/desk-control.md`.
