- The dev agent kit can provision a real Claude Code lead of one pinned build,
  2.1.351, with `--agent claude`, `--agent-file`, `--model`, `--task` and
  `--budget`. It refuses any other executable, copies the settings and the guard
  hook of the pack's dev profile, gives the lead no skill and no render gate, and
  prints the root steps. The stand-in stays the default and its files are
  unchanged. The dev settings now also turn artifacts off, because publishing one
  is a way out of the sandbox through the account.
