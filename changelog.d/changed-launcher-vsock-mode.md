- Managed starts now need `net.vsock.child_ns_mode = local` on the host. The
  launcher reads the value at the start of the holder and again at the start of
  the workload, and refuses both without it, so that a lead's sandbox on a
  virtual machine cannot reach the host or the hypervisor over vsock. A host
  whose kernel has no such setting, or whose vsock module is not loaded, starts
  no managed lead. The launcher only reads the value; root sets it. The kernel
  keeps the first value written until a reboot, so set it at boot, after the
  vsock module is loaded, and reboot if another value was already written. Until
  it reads `local`, the daemon refuses a start before it asks for a card, and the
  reason is in the daemon's log. If the value changes after the daemon's last
  check, the desk shows only the general words that the start failed, after the
  approval is spent. The reason is then in the launcher's journal, in the line
  that begins with `ataniq-launcher: start refused: unit`. No stop depends on the
  value.
