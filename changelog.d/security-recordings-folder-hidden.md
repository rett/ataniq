- A managed start hides the host's recordings folder from the lead. The
  launcher names it to the starter (`ataniq-probe --managed-start` takes
  `--recordings DIR`), the holder names the same folder from its layout, and a
  start in which only one of them names it is refused. A bind of the folder,
  of a path below it or of its parent is refused. A missing folder changes
  nothing, and nothing records yet.
