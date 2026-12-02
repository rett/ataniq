- `ataniqd devlaunch request-start PROJECT ROLE [--config CONFIG]` (the dev launch
  build only, never a release build) is run as root on the scratch machine. It
  asks the dev daemon, over the root admin socket, to raise the seat's start card
  for one lead: the card names the account `root` and the principal
  `devlaunch-root`, and the seat decides with a fresh passkey assertion. The
  command prints the card and its short code and starts nothing itself. It is
  refused past the waiver's end or the sunset, outside the waiver's projects, on
  a host that shows a production marker, while the seat is away and while
  another start card waits. No build serves the request yet.
