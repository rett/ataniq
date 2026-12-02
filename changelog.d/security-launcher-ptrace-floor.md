- The root launcher refuses a managed start, at `start-holder` and at
  `start-workload`, with the new refusal `ptrace-scope` when
  `kernel.yama.ptrace_scope` is below 2 or cannot be read, the level the
  service-user install already sets; at `start-holder` no name is consumed,
  at `start-workload` no start is sent. The managed holder's standard input
  is now a socket on which the launcher hands it the per-launch secret and
  its terminal, only after the holder said it is ready, never through a file.
