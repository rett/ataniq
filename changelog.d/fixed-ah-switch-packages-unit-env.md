- `ah-switch` now checks the unit environment again after the package step. The
  packages can install a drop-in, an environment file or the target of a
  dangling link, and the switch went on without reading them. A refusal there
  leaves `current` where it was, stops the decision services and keeps
  decisions inhibited, as every failure after a package step does: correct what
  it names, acknowledge the outcome and switch to the same release again
  without `--from`. A dry run says that it cannot see what the packages change.
