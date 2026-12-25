- A mirror whose config has a setting of the section `hook` (git runs the
  command of a hook for the events it names, whatever `core.hooksPath` says) or
  the driver of a merge driver, `merge.NAME.driver`, also with an empty name,
  is refused, as one with a diff command or textconv was before. The other
  `merge` settings stay allowed.
