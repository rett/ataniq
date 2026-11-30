- `ah-switch netproof UNIT --allow ADDR` proves, before the fetch client
  of a pull starts, that the transient fetch unit may reach only `ADDR`.
  From `systemctl show`, each output parsed as a whole: `IPAddressDeny` is
  any, `IPAddressAllow` is exactly `ADDR`, `IPAccounting` is no, the
  unit's filter paths, `BPFProgram` and `RestrictNetworkInterfaces` are
  empty, and no parent slice, from the unit's `Slice` up to `-.slice`,
  sets `IPAddressAllow`, `IPAddressDeny`, `IPIngressFilterPath`,
  `IPEgressFilterPath` or `BPFProgram` or has `IPAccounting=yes`; the
  slices must be the
  folders of the unit's `ControlGroup`. From the kernel: cgroup_skb
  programs are attached to the unit's own cgroup for ingress and for
  egress, and the unit, its main process, its cgroup and its slices are
  the same after the query. It prints the escaped report and exits 0 only
  on a full proof, 1 on any refusal (`netproof: REFUSED:`), and 2 on a
  usage error, which includes not running as root and any `--root`.
