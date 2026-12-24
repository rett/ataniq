- `ataniq-intake` has two more subcommands, the two halves of a fetch from a
  lead whose clone the collecting account cannot see. `connect --socket PATH
  --project NAME --role NAME [--measure]` is the launcher that git starts from
  the sandbox template: it checks the serving side's socket and relays git's
  stream, or prints the size with `--measure`. A socket path that is not
  absolute, not clean or longer than 107 bytes is a usage error. `serve
  --project NAME --role NAME --clone PATH --max-source BYTES` serves one
  connection on the lead's side; only a unit file starts it, and outside its
  view it refuses. Each flag may be given once. Only these two read standard
  input; the other six subcommands never do.
