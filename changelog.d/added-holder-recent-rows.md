- In the dev launch build, the holder of a managed lead keeps the last 2,000
  rows that scrolled off the lead's main screen, at most 16 MiB of them, and
  sends them to a view with each snapshot. The rows are in the holder's memory
  only, never in a file or a log line, and they end with the lead. A lead that
  draws on the terminal's alternate screen, as a provider's client may, has no
  such rows. The release and canary builds are unchanged.
