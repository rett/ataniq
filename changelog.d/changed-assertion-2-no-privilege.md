- The sandbox start-up assertion on the environment (assertion 2) now also
  checks, in every identity mode, that the five capability sets (`CapInh`,
  `CapPrm`, `CapEff`, `CapBnd`, `CapAmb`) read from `/proc/self/status` are zero
  and that `NoNewPrivs` is 1. A non-zero set, or a no-new-privs flag that is not
  1, fails the assertion; a line that cannot be read is not-checked, as the ids
  are. The probe needs no new spec field for it.
