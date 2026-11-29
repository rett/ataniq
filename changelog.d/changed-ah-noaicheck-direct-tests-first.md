- `ah-noaicheck` runs its direct AI tests first, each to completion and on a
  budget of its own, before any open-ended walk: the release's own units,
  the running processes, the installed packages (the forbidden ones), the
  startup files and the credential paths of each home, the agent and
  installer names in every folder of the PATH inventory and in each home's bin
  folders, the environment files and the enabled units. The names are asked
  for one by one in each folder, so the check never lists a folder to look
  for a binary there. Only then does it walk `/usr/local`, `/opt`, the
  `node_modules` folders, the system's bin subfolders and every home (its
  tool manager folders included), and read the ports and the firewall. A
  nested or oversized tree that spends the run's budget can no longer make
  the check skip a running agent, a forbidden package or a planted binary: the
  report lists them and ends with `HIT incomplete budget`, a finding that no
  waiver covers.
