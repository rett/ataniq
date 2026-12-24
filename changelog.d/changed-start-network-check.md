- A managed start now checks the network limit from inside the sandbox before
  the agent runs. The probe sends one empty datagram to each of the policy's
  denied test addresses, and the start is refused unless every one is refused.
  It is also refused unless raw sockets are refused, there is no DNS, and the
  host's egress proxy opens a tunnel to the provider's host, refuses three
  others and signs each answer. It is also refused unless the sandbox's vsock
  namespace mode is `local` and vsock reaches neither the hypervisor nor the
  host. A machine without a transport to a hypervisor passes that part. This
  check needs three things of the host, and without any one of them no managed
  lead can start: a kernel with vsock namespaces (one that has the setting
  `net.vsock.ns_mode`); the kernel's vsock module loaded at boot, before
  `net.vsock.child_ns_mode = local` is applied; and IPv6 not disabled in the
  kernel. It also needs the egress proxy's socket up and the unprivileged port
  start above the proxy's port. The holder refuses a starter whose spec holds
  other addresses than the policy's or marks a check optional. The holder, the
  probe and the starter must come from one build: the formats of the probe's
  spec and report changed. Scratch, canary and qualification starts ask for no
  limit and send nothing.
