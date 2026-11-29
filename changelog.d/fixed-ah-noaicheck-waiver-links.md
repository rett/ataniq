- `ah-noaicheck` waives a startup file reached through a link only by the path
  it was reached by: the hit names that path (not the link's target), a line
  for the target no longer waives it, and a line for the path applies only
  when the file, every folder and every link on its way (and each link they
  lead to) are owned by root and not writable by group or others and the path
  still leads to the file the check read, also for a read served from its
  parse cache. A link a user controls anywhere on the way leaves the hit a
  finding and the report adds the note that the waiver was not applied.
