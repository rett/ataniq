- `ataniq-push-request` checks a push that a managed lead asked for and sends
  the collected commit to GitHub. The lead puts one request file on its branch
  `ataniq/requests`. A merge into `develop` is taken from the lead's branch
  `ataniq/develop-next`, so its own `develop` moves only after the push. No
  branch `ataniq/...` goes to GitHub. The program compares the request with the
  mirror and with GitHub, runs a secret scan and a private-name scan over
  everything new, holds `.github/` and the files that its settings choose from
  the owner-first patterns of the project's intake policy to GitHub's `develop`
  or to contents that the owner accepted, and wants a passed test run and a
  review record that accepts exactly that merge commit before a merge goes to
  `develop`. The other owner-first files
  that a change touches are named for the reviewer and stop nothing. A commit
  whose test run failed is refused under every branch name. It pushes one commit id with git's lease, reads GitHub back,
  starts the test workflow once, also when a new request asks for the same
  commit again, and gives each outcome as one line of JSON with a fixed word. When its settings say so, it deletes a feature branch on GitHub once the
  merge is in `develop` there and nothing more was asked for or pushed to it.
  The commands are `check`, `push`, `push NONCE` for one request only,
  `push again COMMIT`, `verdict` and `status`.
  With `--results DIR`, for all but `check` and `status`, it also writes each
  outcome of a request as a file that `ataniq-intake deliver --kind result`
  takes, with the nonce of the request in it, and delivers nothing itself. A file
  with a final word that could not be written is written by the next start of
  `push` or `verdict` with that option, and one that was written never comes back.
  A full journal stops new pushes and is kept: what is open can still be settled.
  Nothing starts it yet and it is in no release: the coordinating lead or the
  owner builds and runs it by hand.
