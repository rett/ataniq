package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"ataniq/internal/exchange/exchangeconnect"
	"ataniq/internal/exchange/exchangeserve"
	"ataniq/internal/exchange/exchangewire"
	"ataniq/internal/exchange/sandboxplan"
)

// maxSocketPath is the longest socket path that connect and deliver accept: a
// Unix socket address holds 108 bytes with the closing NUL. The packages that
// they call keep the same limit; a test of this command holds the two
// together.
const maxSocketPath = 107

// viewClones is the folder that holds the clone inside the lead's view, under
// the project's name. exchangeserve serves only that path and exports no name
// for it.
const viewClones = "/ataniq/clone/"

// onceValue is a flag that may be given once: a second value is a usage
// error, where the flag package would keep the last one.
type onceValue struct {
	flag.Value
	given bool
}

func (o *onceValue) Set(s string) error {
	if o.given {
		return errors.New("given more than once")
	}
	o.given = true
	return o.Value.Set(s)
}

// IsBoolFlag keeps a bool flag one that takes no value.
func (o *onceValue) IsBoolFlag() bool {
	b, ok := o.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// once makes every flag of fs one that may be given once.
func once(fs *flag.FlagSet) {
	fs.VisitAll(func(f *flag.Flag) { f.Value = &onceValue{Value: f.Value} })
}

// parseWords parses the arguments of a subcommand that takes at most max
// positional words, and returns them. When done is true the caller returns
// code at once, as for parse.
func (e *env) parseWords(name string, fs *flag.FlagSet, args []string, max int) (words []string, code int, done bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(e.stdout, subUsage[name])
			return nil, exitOK, true
		}
		return nil, e.fail(name, usagef("%s", err.Error())), true
	}
	if fs.NArg() > max {
		return nil, e.fail(name, usagef("unexpected argument %s", quote(fs.Arg(max)))), true
	}
	return fs.Args(), 0, false
}

// checkNames checks the project and the role of a subcommand that is a half of
// a connection.
func checkNames(project, role string) error {
	if !sandboxplan.ValidName(project) {
		return usagef("--project: not a valid name (a lower-case letter or digit, then up to 62 lower-case letters, digits or dashes)")
	}
	if !sandboxplan.ValidName(role) {
		return usagef("--role: not a valid name (a lower-case letter or digit, then up to 62 lower-case letters, digits or dashes)")
	}
	return nil
}

// cmdConnect is the launcher of the collecting side of a remote fetch: git
// starts it in place of git-upload-pack, and the fetch's measure starts it
// with --measure. It parses its flags and calls exchangeconnect.Run with the
// standard streams, which carry git's stream. It needs no state root, no git
// and no template. The positional word is the repository path that git
// appends; it is accepted and not used.
func (e *env) cmdConnect(args []string) int {
	fs := flagSet("connect")
	var socket, project, role string
	var measure bool
	fs.StringVar(&socket, "socket", "", "")
	fs.StringVar(&project, "project", "", "")
	fs.StringVar(&role, "role", "", "")
	fs.BoolVar(&measure, "measure", false, "")
	once(fs)
	if _, code, done := e.parseWords("connect", fs, args, 1); done {
		return code
	}
	if err := need("socket", socket, "project", project, "role", role); err != nil {
		return e.fail("connect", err)
	}
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || len(socket) > maxSocketPath {
		return e.fail("connect", usagef("--socket: not an absolute, clean path of at most %d bytes", maxSocketPath))
	}
	if err := checkNames(project, role); err != nil {
		return e.fail("connect", err)
	}
	cfg := exchangeconnect.Config{Socket: socket, Project: project, Role: role, Measure: measure}
	if e.deps.ConnectTestFields != nil {
		e.deps.ConnectTestFields(&cfg)
	}
	return exchangeconnect.Run(cfg, e.stdin, e.stdout, e.stderr)
}

// cmdServe serves one connection of the exchange on the lead's side: a unit
// starts it, as the lead's account and inside its view, with the connection
// as standard input and output. It parses its flags and calls
// exchangeserve.Run. It needs no state root and no template. Streams that are
// not files cannot be the connection: that is the refusal listener.
func (e *env) cmdServe(args []string) int {
	fs := flagSet("serve")
	var project, role, clone, maxSource string
	fs.StringVar(&project, "project", "", "")
	fs.StringVar(&role, "role", "", "")
	fs.StringVar(&clone, "clone", "", "")
	fs.StringVar(&maxSource, "max-source", "", "")
	once(fs)
	if _, code, done := e.parseWords("serve", fs, args, 0); done {
		return code
	}
	if err := need("project", project, "role", role, "clone", clone, "max-source", maxSource); err != nil {
		return e.fail("serve", err)
	}
	if err := checkNames(project, role); err != nil {
		return e.fail("serve", err)
	}
	if clone != viewClones+project {
		return e.fail("serve", usagef("--clone: not %s, the project's clone inside the view", viewClones+project))
	}
	n, err := strconv.ParseInt(maxSource, 10, 64)
	if err != nil || n <= 0 {
		return e.fail("serve", usagef("--max-source: not a positive number of bytes"))
	}
	in, inOK := e.stdin.(*os.File)
	out, outOK := e.stdout.(*os.File)
	if !inOK || !outOK || in == nil || out == nil {
		fmt.Fprintf(e.stderr, "refused %s\n", exchangewire.CodeListener)
		return exitRefused
	}
	cfg := exchangeserve.Config{Project: project, Role: role, Clone: clone, MaxSource: n}
	return exchangeserve.Run(cfg, in, out, e.stderr)
}
