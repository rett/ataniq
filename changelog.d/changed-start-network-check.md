- A managed start now checks the network limit from inside the sandbox before
  the agent runs. The probe sends one empty datagram to each denied address and
  one to an allowed address, and the start is refused unless every denied
  address is refused and the allowed one is sent. It is also refused unless the
  sandbox's vsock namespace mode is `local` and vsock reaches neither the
  hypervisor nor the host. A machine without a transport to a hypervisor passes
  that part. This check needs three things of the host, and without any one of
  them no managed lead can start: a kernel with vsock namespaces (one that has
  the setting `net.vsock.ns_mode`); the kernel's vsock module loaded at boot,
  before `net.vsock.child_ns_mode = local` is applied; and IPv6 not disabled in
  the kernel. The holder refuses a starter whose spec holds other addresses than
  the policy's or marks a check optional. The holder, the probe and the starter
  must come from one build: the formats of the probe's spec and report changed.
  Scratch, canary and qualification starts ask for no limit and send nothing.
