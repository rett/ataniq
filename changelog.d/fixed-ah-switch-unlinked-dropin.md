- The unit environment check of `ah-switch` now counts a drop-in that a release
  ships only when a link of the host leads to it, because systemd reads no
  other. It applied every drop-in of the release before, so it could pass a
  release that starts a service without a variable, or refuse a good one. When
  such a drop-in would set a missing variable, the message names it and, when
  that link alone would set the variable, the link to make. The link can be made
  before the switch.
