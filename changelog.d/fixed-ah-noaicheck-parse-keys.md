- `ah-noaicheck` parses a file once for each syntax and each shell dialect that
  reaches it. A file that one scan reads as a shell profile and another as an
  environment file (a unit's EnvironmentFile= naming a user's profile, a
  profile folder's link to a file a unit names) is parsed in each syntax, so
  a key in it is found whichever scan reads it first. The invoking shell's
  dialect (fish, or the POSIX family) is carried from the startup entry
  through every file it sources and is part of the parse and of the files the
  scan has done: a fish config that links to or sources a file without the
  `.fish` suffix, which sets `OPENAI_API_KEY` with `set -x`, is a finding, and
  a file only bash reaches is not read as fish.
