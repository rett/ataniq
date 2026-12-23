- A managed start now checks the network limit from inside the sandbox before
  the agent runs. The probe sends one empty datagram to each denied address and
  one to an allowed address, and the start is refused unless every denied
  address is refused and the allowed one is sent. It is also refused unless the
  sandbox's vsock namespace mode is `local` and a vsock connection to the
  hypervisor and the host is refused. This needs
  `net.vsock.child_ns_mode = local` on the host, with the kernel's vsock module
  loaded. The holder, the probe and the starter must come from one build: the
  formats of the probe's spec and report changed. Scratch, canary and
  qualification starts ask for no limit and send nothing.
