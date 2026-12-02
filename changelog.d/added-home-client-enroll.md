- `ataniq-home client enroll --config FILE --daemon-pin FILE --uid N
  --cgroup PATH [--replace]` pins the one daemon a managed home serves: it
  reads the line `ataniqd identity export` printed, checks that its authority
  is the public key's and the ledger's, and writes the 0600 `daemon.pin` with
  the daemon's user ID and unit control group in the binding directory. The
  same pin again is `daemon pin unchanged`; another needs `--replace`, which
  takes the exclusive installation lock. It refuses root and never opens the
  daemon's state folder.
