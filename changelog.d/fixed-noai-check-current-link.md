- The authority host's no-AI check now refuses a `--release` that is a link,
  such as `releases/current`, for the check and for `ports`, with exit status 2
  and one line, `--release ... is a link`. It took the last component of the
  path for the release's ID, so a link gave false decision-exec and
  witness-isolation findings for sound units. Give the release folder itself,
  `releases/ID`: `readlink -f` prints it.
