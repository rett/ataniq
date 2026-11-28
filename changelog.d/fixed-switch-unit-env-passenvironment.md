- `ah-switch`'s unit environment check (step 1) now keeps the
  `PassEnvironment=` names in a list of their own, as systemd does: an empty
  `Environment=` line of a drop-in no longer drops them, and an empty
  `PassEnvironment=` line drops them and nothing else. Before, a host whose
  drop-in reset `Environment=` was refused for a variable that
  `PassEnvironment=` still gave.
