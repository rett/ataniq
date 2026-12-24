- In the dev launch build, the holder of a managed lead records the lead's raw
  screen stream, once the start is released, into segment files in the
  project's folder of the recordings folder, as one more client of its own
  service that takes no viewer slot. Recording is off unless root's switch
  file for the project, in the recording switch folder, grants a length such
  as `7d`. The recorder's state goes to the holder's journal as lines such as
  `ataniq-holder: part-record: recording attaches=1 ...`, one for each new
  state that is still the newest when the line is written, and a last one
  with `final=1`, the bytes written and the bytes of the last hour, and never
  with a path or a recorded byte. A recorder that the holder never started,
  because its start step was late, writes the one line `not-started`. A
  recording that fails never refuses or delays a start or changes the
  holder's exit status. The release and canary builds are unchanged.
