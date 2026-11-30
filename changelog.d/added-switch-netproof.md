- `ah-switch netproof UNIT --allow ADDR` proves, before the fetch client
  of a pull starts, that the transient fetch unit may reach only `ADDR`.
  From `systemctl show`, each output parsed as a whole: `IPAddressDeny` is
  any, `IPAddressAllow` is exactly `ADDR`, `IPAccounting` is no, the
  unit's filter paths and `BPFProgram` are empty (systemd prints no
  `BPFProgram` line for an empty one, which reads as empty), and
  `RestrictNetworkInterfaces` is unset (no line, an empty value or `~`, as
  systemd prints an unset one), and no parent slice, from the unit's
  `Slice` up to `-.slice`, sets `IPAddressAllow`, `IPAddressDeny`,
  `IPIngressFilterPath`, `IPEgressFilterPath` or `BPFProgram` or has
  `IPAccounting=yes`; the slices must be the folders of the unit's
  `ControlGroup`. A repeated or unknown property is refused. From the
  kernel: cgroup_skb
  programs are attached to the unit's own cgroup for ingress and for
  egress, and the unit, its main process, its cgroup and its slices are
  the same after the query. It prints the escaped report and exits 0 only
  on a full proof, 1 on any refusal (`netproof: REFUSED:`), and 2 on a
  usage error, which includes not running as root and any `--root`.
