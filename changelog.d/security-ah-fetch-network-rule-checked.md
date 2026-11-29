- `ah-fetch` proves more of the fetch unit's network rule before the client
  starts. The unit's own probe now also connects to `::1` over IPv6 (outside the
  allow rule) and needs the same blocked-connect line as the IPv4 one, and a
  privileged step before it reads `systemctl show` and stops the unit unless it
  is in `system.slice`, its `IPAddressDeny` is `any`, its `IPAddressAllow` is the
  AI host's address and nothing else, and neither `system.slice` nor `-.slice`
  sets an `IPAddressAllow` (a parent slice's allow list is added to the unit's,
  so an allow there would widen the unit while the probe still failed). An IPv6
  AI host has to be written in `fetch.conf` as `systemctl show` prints it, and an
  AI host at `::1` is refused (the probe connects there). The header says what
  stays unproved: a host firewall that gives the probe the same result without
  the unit's own rule, and that the eBPF program is attached (inferred, not read
  from the kernel).
