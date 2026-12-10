- `ataniq-render key enter` reads the key only from a terminal whose echo it
  turned off or from an input that is clearly not a terminal (a pipe, a
  socket or a regular file); when the terminal settings cannot be read
  otherwise, or the input is another device, it refuses with `refused:
  standard input may be a terminal` and reads nothing. The broker's service
  now asks its transport whether a key is on file, so with no key file a
  launch is refused at admission with `CREDENTIAL_POLICY` instead of being
  admitted and refused at send.
