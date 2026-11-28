- `ah-switch`'s unit environment check (step 1) now treats an optional
  `EnvironmentFile=-` file as systemd does: whatever goes wrong with it (it is
  a folder, a relative path, a link that leaves the root, not readable) it sets
  nothing and the switch goes on, where it was refused as unreadable before. A
  glob in a folder of the path, not only in the last component
  (`/etc/app*/x.env`), is matched on the host instead of being reported as a
  missing file.
