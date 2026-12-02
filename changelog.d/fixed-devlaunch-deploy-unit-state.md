- The dev launch deploy kit's root helper no longer takes a dev service unit
  whose state it could not read for one that is not running: it refuses the
  install before it puts anything in place when the state query fails or is
  incomplete or the unit is changing state, and `deploy.sh` refuses an
  install reply whose unit actions do not follow from the units' states, and
  a unit that was not running before the install and runs after it fails the
  smoke check, since it may run the old executable.
