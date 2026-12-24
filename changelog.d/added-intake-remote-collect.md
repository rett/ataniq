- `ataniq-intake` has two more subcommands, the two halves of a fetch from a
  lead whose clone the collecting account cannot see. `connect --socket PATH
  --project NAME --role NAME [--measure]` is the launcher that git starts from
  the sandbox template: it checks the serving side's socket and relays git's
  stream, or prints the size with `--measure`. A socket path that is not
  absolute, not clean or longer than 107 bytes is a usage error. `serve
  --project NAME --role NAME --clone PATH --max-source BYTES` serves one
  connection on the lead's side; only a unit file starts it, and outside its
  view it refuses. A clone path other than `/ataniq/clone/` and the project's
  name is a usage error. Each flag may be given once. Only these two read
  standard input; the other six subcommands never do.
- `ataniq-intake fetch --remote --policy FILE` collects a lead's commits
  through that socket. The policy must be for the project and the role, the
  template must be the one whose SHA-256 it names, its fetch limits hold (a
  limit option may only lower one), and what arrives is screened with its
  numbers, login names and markers before it enters the mirror. A refusal of
  the screen names kinds and counts only, a measure that the serving side
  refuses prints `refused by the serving side: CODE`, and a template that
  serves a local tree is refused. The output ends with the policy's digest.
  The two options go only together.
- `ataniq-intake fetch` without `--remote` refuses (`refused: template`) a
  template whose serve section names the lead's clone nowhere, since it serves
  a remote source, also when the state root holds a lead tree from an earlier
  run. Nothing runs and the mirror is unchanged. Templates that name the
  clone, as every local one does, fetch as before.
