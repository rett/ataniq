- `ah-switch`'s unit environment check (step 1) now reads the drop-in folders
  systemd reads for a unit, not only `/etc/systemd/system/UNIT.d`: also
  `/run/systemd/system` and `/usr/lib/systemd/system` (and the other
  system unit folders), the prefix folders (`ataniq-.service.d`) and the
  type's `service.d`. Before, a variable set by a drop-in of one of them was
  refused as set by nothing. The check still does not read the manager's own
  environment (`DefaultEnvironment=`, `systemctl set-environment`); a
  refusal now says so and the README lists it among the limits.
