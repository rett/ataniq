// Package exchange holds the checks that go with the intake template for a
// managed lead's exchange, exchange-intake.json. Both serving commands of the
// template are one launcher that connects to a socket, and its verify section
// is the canary template's. The test of this package checks form only: the
// template is accepted by the intake's own loader, its serving lists are the
// launcher's exact words, its verify section equals the canary's, and it never
// names the lead's tree. The test starts no launcher, connects to no socket
// and runs no bubblewrap.
package exchange
