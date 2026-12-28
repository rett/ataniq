- `ataniq-push-request` checks a push that a managed lead asked for and sends
  the collected commit to GitHub. It signs in as a GitHub App installed on
  that repository alone. Pushes and workflow runs use separate tokens.
  The lead puts one request file on its branch
  `ataniq/requests`. A merge into `develop` is taken from the lead's branch
  `ataniq/develop-next`, so its own `develop` moves only after the push. No
  branch `ataniq/...` goes to GitHub. The program compares the request with the
  mirror and with GitHub, runs a secret scan and a private-name scan over
  everything new, holds `.github/` and the files that its settings choose from
  the owner-first patterns of the project's intake policy to GitHub's `develop`
  or to contents that the owner accepted, and wants a passed test run and a
  review record that accepts exactly that merge commit before a merge goes to
  `develop`. The other owner-first files
  that a change touches are named for the reviewer and stop nothing. A failed
  step in any job of any attempt rules out the commit under every branch name.
  The program reads runs anew after the scans. It counts late runs even
  after another commit starts on the branch and withdraws ambiguous passes.
  It asks for every run of the commit in the test workflow. One that is
  known to belong to none of its starts can hold or fail the commit, but
  never pass it.
  Incomplete histories and repeated job ids stop a merge or restart.
  Every run of the commit must finish before a pass counts.
  The program pushes one commit id with git's lease, reads GitHub back and
  starts the test workflow once. A new request for the same branch and
  commit settles any unfinished push first. Each outcome is one line of JSON
  with a fixed word. When its settings say so, it deletes a feature branch once the
  merge is in `develop` there and nothing more was asked for or pushed to it.
  The commands are `check`, `push`, `push NONCE` for one request only,
  `push again COMMIT`, `verdict [COMMIT]` and `status`. A repeat reports a
  changed run verdict. Bare `verdict` skips a pushed merge and its head
  once both have final verdicts.
  With `--results DIR`, for all but `check` and `status`, it also writes each
  outcome of a request as a file that `ataniq-intake deliver --kind result`
  takes, with the nonce of the request in it, and delivers nothing itself.
  This includes final results found while checking other requests. A file
  with a final word can be recovered by `push` or `verdict` with that option.
  While a result of a request is missing, no newer one of it is written.
  Keep it until the journal records its delivery nonce. The journal belongs to
  one project, role and remote. A writable command can remove a cut-off
  first line that matches that journal. The program checks names against the mailbox
  rules. A full journal stops new pushes and can limit recovery.
  Nothing starts it yet and it is in no release: the coordinating lead or the
  owner builds and runs it by hand.
