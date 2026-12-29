- The dev guard hook refuses `BASH_ENV`, `ENV`, `CDPATH` and changed Qargi, home
  and project folders on agent calls. It also refuses seven more names that only
  planted settings could bring. It starts Qargi's guard with a clean environment.
  Its shell ignores planted options, functions and time limits. The pack's README
  names the limits that remain.
