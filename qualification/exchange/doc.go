// Package exchange holds the checks that go with the intake template for a
// managed lead's exchange, exchange-intake.json. Both serving commands of the
// template are one launcher that connects to a socket, and its verify section
// is the canary template's. The test of this package checks form only: the
// template is accepted by the intake's own loader, its serving lists are the
// launcher's exact words, its verify section equals the canary's, and it never
// names the lead's tree. A second template, ataniq-intake.json, has the serve
// section of exchange-intake.json and the canary's verify view plus the Go
// toolchain and the module cache, and its tests check form only as well. The
// tests start no launcher, connect to no socket and run no bubblewrap.
package exchange
