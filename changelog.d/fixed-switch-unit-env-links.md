- `ah-switch`'s unit environment check (step 1) now follows symbolic links as
  systemd does: an absolute link in the path of an environment file or of a
  host drop-in starts again at the root of the switch, and a drop-in linked to
  `/dev/null` is masked (it sets nothing and hides a release drop-in of the
  same name). Before, the check refused such a host as unreadable
  (`unit-env-missing`) although its units start. A link that leaves the root
  of a `--root` test, or a loop of links, is still refused.
