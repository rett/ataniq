- `ah-switch`'s unit environment check (step 1) now reads quotes in an
  environment file as systemd does: a quote opens only at the start of a value
  or right after a closing quote. Before, a line such as `NOTE=owner's host`
  opened a quote that hid the lines below it, and the refusal said the file had
  no line for a variable that it had.
