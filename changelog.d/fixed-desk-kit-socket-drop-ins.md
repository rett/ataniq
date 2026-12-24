- The AI host desk kit's check now also reports drop-ins that reach the desk
  socket's unit by a prefix folder or by the folder for all socket units, and a
  unit that names another service or accepts connections one by one. It reads the
  login manager's main configuration file from the first of `/etc/systemd`,
  `/run/systemd` and the two vendor folders that has one, not only from
  `/etc/systemd`.
