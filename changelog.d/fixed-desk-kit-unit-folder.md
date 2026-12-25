- The AI host desk kit's check now refuses the desk socket's unit when a folder
  above it is a link, is not root's or can be written by others. It does not
  read the unit through such a link, nor when the unit, `/etc/systemd` or
  `/etc/systemd/system` is not root's or can be written by others.
