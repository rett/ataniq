package main

import (
	"fmt"
	"os"
	"path/filepath"

	"ataniq/internal/exchange/mailboxconnect"
	"ataniq/internal/exchange/mailboxserve"
	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/intake/policy"
)

// cmdDeliver puts one file into the mailbox of a managed lead: it parses its
// flags and calls mailboxconnect.Run, which prints the one line of the
// outcome. The coordinating lead's account runs it. It reads no standard
// input and needs no state root, no git and no template.
func (e *env) cmdDeliver(args []string) int {
	fs := flagSet("deliver")
	var socket, project, role, kind, nonce, markers string
	fs.StringVar(&socket, "socket", "", "")
	fs.StringVar(&project, "project", "", "")
	fs.StringVar(&role, "role", "", "")
	fs.StringVar(&kind, "kind", "", "")
	fs.StringVar(&nonce, "nonce", "", "")
	fs.StringVar(&markers, "markers", "", "")
	once(fs)
	words, code, done := e.parseWords("deliver", fs, args, 1)
	if done {
		return code
	}
	if err := need("socket", socket, "project", project, "role", role, "kind", kind, "nonce", nonce); err != nil {
		return e.fail("deliver", err)
	}
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || len(socket) > maxSocketPath {
		return e.fail("deliver", usagef("--socket: not an absolute, clean path of at most %d bytes", maxSocketPath))
	}
	if err := checkNames(project, role); err != nil {
		return e.fail("deliver", err)
	}
	switch {
	case !mailboxwire.ValidKind(mailboxwire.Kind(kind)):
		return e.fail("deliver", usagef("--kind: not result, log or letter"))
	case !mailboxwire.ValidNonce(nonce):
		return e.fail("deliver", usagef("--nonce: not %d lower-case hex digits", mailboxwire.NonceLen))
	case (markers != "") == (mailboxwire.Kind(kind) == mailboxwire.KindResult):
		return e.fail("deliver", usagef("--markers is required with --kind log or letter, and goes with these only"))
	case len(words) == 0 || words[0] == "":
		return e.fail("deliver", usagef("the FILE to deliver is missing"))
	}
	var list [][]byte
	if markers != "" {
		var err error
		if list, err = readMarkers(markers); err != nil {
			return e.fail("deliver", usagef("--markers: %v", err))
		}
	}
	cfg := mailboxconnect.Config{Socket: socket, Project: project, Role: role, Kind: mailboxwire.Kind(kind), Nonce: nonce, File: words[0], Markers: list}
	if e.deps.DeliverTestFields != nil {
		e.deps.DeliverTestFields(&cfg)
	}
	return mailboxconnect.Run(cfg, e.stdout, e.stderr)
}

// readMarkers reads the list of markers that no log and no letter may hold.
func readMarkers(path string) ([][]byte, error) {
	data, err := readSmallFile("the list", path, policy.MaxFileBytes)
	if err != nil {
		return nil, err
	}
	return policy.ParseMarkers(data)
}

// cmdMailServe serves one connection of a mailbox delivery on the lead's side:
// a unit starts it, as the lead's workload account and inside its view, with
// the connection as standard input and output. It parses its flags and calls
// mailboxserve.Run. Streams that are not files cannot be the connection: that
// is the refusal listener.
func (e *env) cmdMailServe(args []string) int {
	fs := flagSet("mail-serve")
	var project, role string
	fs.StringVar(&project, "project", "", "")
	fs.StringVar(&role, "role", "", "")
	once(fs)
	if _, code, done := e.parseWords("mail-serve", fs, args, 0); done {
		return code
	}
	if err := need("project", project, "role", role); err != nil {
		return e.fail("mail-serve", err)
	}
	if err := checkNames(project, role); err != nil {
		return e.fail("mail-serve", err)
	}
	in, inOK := e.stdin.(*os.File)
	out, outOK := e.stdout.(*os.File)
	if !inOK || !outOK || in == nil || out == nil {
		fmt.Fprintf(e.stderr, "refused %s\n", mailboxwire.CodeListener)
		return exitRefused
	}
	return mailboxserve.Run(mailboxserve.Config{Project: project, Role: role}, in, out, e.stderr)
}
