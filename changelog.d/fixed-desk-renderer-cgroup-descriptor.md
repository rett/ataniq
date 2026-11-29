- `ataniq-desk` no longer fails every view on a host whose cgroup exposes the
  CPU-limit files: the Go runtime's cgroup-aware `GOMAXPROCS` is turned off in
  the binary, so a renderer holds only its three pipes.
