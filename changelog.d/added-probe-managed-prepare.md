- `ataniq-probe --managed-prepare --inputs INPUTS` is the one-time
  provisioning step run as the workload user: it refuses root and a one-use
  unit, makes the lead's folders and mount points, checks them, starts no
  process and writes no stamp.
