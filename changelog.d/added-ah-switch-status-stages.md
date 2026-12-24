- `ah-switch status` names each release that has a stage in
  `/var/lib/authority-host/stage`, with the `ah-fetch` commands that go on with
  it or remove it, so that a forgotten stage is seen. A stage folder that cannot
  be read costs one line that says why, and the rest of the status is printed.
