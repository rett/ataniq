- In the dev launch build only, never a release build, `ataniqd run --managed
  CONFIG` now runs the managed daemon on the scratch machine: after its host,
  sunset and waiver checks it serves the daemon socket (hello and status), the
  inherited desk socket, the inherited root admin socket and the seat gate,
  checks the home and catches the registry up, and settles the launches a
  previous run left unsent. Starting the daemon alone starts no lead: a dev
  trial start needs its waiver and the seat's approval of its card, and a
  config without `home.log_id` is refused before the registry is opened. It
  refuses to run from outside its dev folder or with a home, witness or
  instance key listed in the production pins file, and leaves the seat gate off
  when the gate's key or a seat pin is listed there. Every release build still
  refuses `run --managed` with `managed-not-ready` before it reads a file.
