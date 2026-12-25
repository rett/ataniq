- Phase base of the service-user install kit writes two more files, which load
  the vsock module and set `net.vsock.child_ns_mode = local` at boot. Managed
  starts need both. The kit applies neither: reboot before the first managed
  lead. A host where root wrote a file of the same name with other bytes
  refuses the phase until that file is removed.
