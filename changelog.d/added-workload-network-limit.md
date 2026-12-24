- The launcher sets a network limit on the workload unit of every managed lead,
  in the call that starts the unit. systemd denies the unit every IPv4 and IPv6
  address but `127.0.0.1` and `::1`, the lists of the policy `provider-only/1`.
  A workload without the limit cannot start, and a start is refused while the
  host's addresses cannot be read. After the start the launcher proves as root
  that systemd holds exactly these lists and that the kernel's filter programs
  are attached. The daemon takes the lead as started only after that proof. A
  start that is not proven does not go on: the daemon closes the launch. The
  launcher's journal keeps one line of each proof. The one way out is the
  host's egress proxy. Only managed leads have the filter; scratch and canary
  leads keep the open network. A managed lead has no IPv6. Holders are
  unchanged, and no stop depends on the limit or the proof.
