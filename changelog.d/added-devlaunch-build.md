- `make devlaunch-build` builds the managed commands with the dev launch build
  tag (`ataniq_devlaunch`) into `build/devlaunch/`, each named with a
  `-devlaunch` suffix (`ataniqd-devlaunch`, `ataniq-holder-devlaunch`,
  `ataniq-launcher-devlaunch`, `ataniq-home-devlaunch`), for the scratch
  machine only. It runs doctor and starts nothing, and no release and no CI job
  uses it. `make test-devlaunch` runs the tests of the code behind that tag; CI
  runs it as a fourth job, which builds and uploads nothing.
