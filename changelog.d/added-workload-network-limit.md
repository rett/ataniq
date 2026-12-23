- The launcher sets a network limit on the workload unit of every managed lead,
  in the call that starts the unit. systemd denies the unit the private,
  link-local, metadata and other special IPv4 ranges of the policy
  `drop-local/1`, all of IPv6 but `::1`, and the host's own IPv4 addresses. A
  workload without the limit cannot start, and a start is refused while the
  host's addresses cannot be read. After the start the launcher proves as root
  that systemd holds exactly these lists and that the kernel's filter programs
  are attached. The daemon takes the lead as started only after that proof. A
  start that is not proven does not go on: the daemon closes the launch. The
  launcher's journal keeps one line of each proof. The internet stays open:
  every IPv4 address outside the deny list is still reachable, on every port.
  Only managed leads have the filter; scratch and canary leads keep the open
  network. A managed lead has no IPv6. Loopback stays open. Holders are
  unchanged, and no stop depends on the limit or the proof.
