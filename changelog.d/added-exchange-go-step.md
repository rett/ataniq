- The dev agent kit prints a step `exchange-go` when the file of
  `--exchange-template` binds `/usr/lib/ataniq-devlaunch-go`. The step makes the
  two folders that the checks of this repository need in the intake's sandbox: the
  Go root that `.go-version` pins and the modules of `go.sum`. The collecting
  account downloads them without root, root copies them without opening a path of
  that account, and the copied Go runs only as that account. Each command says what
  it must print, and an older folder is kept until the new one was checked. For any
  other template the output of the kit is what it was. The step runs no gate: the
  first check of a lead's branch is still the first run of the gates on a machine.
