- The unit environment check of `ah-switch` now reads `/opt/authority-host` as
  the switch will leave it. A drop-in, a drop-in folder or an environment file
  that the host links through `current` or `previous` was read in the wrong
  release, so the check could pass a release that starts a service without a
  variable, or refuse a good one. A refusal now names the place such a link
  leads to after the switch, the file whose empty line dropped a variable, and
  what to correct: a file or link of the host, or the release.
