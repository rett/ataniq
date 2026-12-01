- `qualification/pull-deploy/qualify.sh`, the owner's qualification of the
  authority host's pull on a throwaway scratch machine with systemd 257 or
  newer. `--run` (the owner's alone, as root) proves on a real kernel that
  `ah-switch netproof` finds cgroup_skb programs in both directions on a unit
  made with the helper's own properties and is refused without root or
  without a capability (EPERM); that it refuses a unit without address
  lines, with accounting only, under a slice with its own allow list, or
  with `RestrictNetworkInterfaces`; that the fetch unit's gate holds sftp
  until its byte and a gate that times out leaves no unit; that from inside
  the unit loopback and a second local address are refused while the
  allowed address reaches a local read-only sftp export; and that one whole
  pull of a test release through `ah-fetch` ends in a healthy switch. Each
  check prints PASS or FAIL with its evidence in a results folder, bpftool's
  view is recorded once, and everything the run made is removed on exit or
  on a signal. `--dry` prints every step with its exact command and
  `--self-test` prints the units and commands; neither runs anything, and
  they are the only modes an agent runs. The scratch machine must have an nftables ruleset loaded,
  as an authority host does, and `--run` refuses before it makes anything
  when `nft list ruleset` prints nothing; the guide gives a minimal
  default-deny ruleset and a systemd-nspawn container route for a
  development host that has AI tools.
