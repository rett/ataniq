- `ah-noaicheck` waives a startup file reached through a link only by the path
  it was reached by: the hit names that path (not the link's target), a line
  for the target no longer waives it, and a line for the path applies only
  when the file, every folder and every link on its way (and each link they
  lead to) are owned by root and not writable by group or others and the path
  still leads to the file the check read, also for a read served from its
  parse cache. A link a user controls anywhere on the way leaves the hit a
  finding and the report adds the note that the waiver was not applied.
  The same holds for a file that two names reach, whichever the check reads
  first (a user's startup link to a file a trusted path names), and for an
  environment file a unit names through a link, or a file a release's
  Caddyfile imports through a link: each name is judged on its own.
  A file that could not be read (too large to parse, say) is reported under
  each name that reaches it as well, so a waiver for one name never covers
  another.
  A file that one scan reads as a shell profile and another as an
  environment file (a unit's EnvironmentFile= naming a user's profile, a
  profile folder's link to a file a unit names) is parsed in each syntax, so
  a key in it is found whichever scan reads it first and the check no longer
  passes it.
