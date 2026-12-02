- The dev configuration kit, `qualification/devlaunch/prepare.sh`, renders the
  dev launch configuration files of the scratch machine from the daemon's
  printed identity, the home's printed pins and an inputs file: the daemon's
  managed configuration, the home's configuration, the launcher's instance and
  projects files, the seat pins, the desk map, `desk.conf` and an unsigned
  waiver draft. It prints the bring-up steps in order, with who types each and
  each command quoted for the shell, up to the dev witness, where it stops
  until one exists; and it refuses a slot whose authority is not the daemon's.
  It installs nothing and starts nothing; agents run only `--dry` and
  `--self-test`, and the lead runs `--write` on the scratch machine only.
