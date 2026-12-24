- In the dev launch build only, `ataniqd-devlaunch admin retire --project NAME`
  retires the closed launches of a resting project, the lead's and its
  coordinators', and reads the project's removal mark again. A removed project
  gets no next start, which would otherwise retire them. The command refuses
  while any of these roles is open. It prints how many launches were retired,
  how many are left with their codes, and whether the project is removed. It
  exits with 0 only when none is left. It starts and stops nothing. The release
  build has no such operation.
