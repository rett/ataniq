- The launcher sets a network limit on the workload unit of every managed lead,
  in the call that starts the unit. systemd denies the unit the private,
  link-local and other special IPv4 ranges of the policy `drop-local/1`, all of
  IPv6 but `::1`, and the host's own IPv4 addresses. A workload without the
  limit cannot start, and a start is refused while the host's addresses cannot
  be read. Loopback stays open. Holders, scratch leads and canary leads are
  unchanged, and no stop depends on the limit.
