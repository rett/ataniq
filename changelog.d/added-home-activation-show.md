- `ataniq-home activation show --config FILE` reads the installed managed
  activation record once and prints the line `ataniqd activation check`
  prints, `activation ok epoch N sha256 HEX digest WORDS` (exit 0), or the
  record's `off` (exit 3) or `invalid` (exit 4) reason, so the owner compares
  the two lines and the hash noted when signing. It writes nothing.
