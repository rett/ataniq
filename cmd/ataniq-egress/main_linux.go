// Command ataniq-egress is the one way out of an agent whose sandbox has no
// network device. It serves internal/agentegress for one agent, with the hosts
// and the signature of the network policy provider-socket/1, until a signal
// ends it. No argument, file or variable adds a host.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

// version is what --version reports. A build that wants the real number sets
// it with -ldflags "-X main.version=N".
var version = "0.0.0-dev"

const usageText = `Usage:
  ataniq-egress NAME
  ataniq-egress --help
  ataniq-egress --version

ataniq-egress lets the agent NAME, whose sandbox has no network device, reach
the hosts of its provider and nothing else. The hosts are built in; no option,
file or variable adds one. The command "ataniq" starts it.

NAME is 1 to 31 characters of a-z, 0-9 and -, starting with a letter.

The socket is $XDG_RUNTIME_DIR/ataniq/egress/NAME/egress.sock, in a folder that
only you can open. SIGTERM or SIGINT ends the command and removes the socket.
It does not run as root.

The log on standard error names each host asked for. A line "tunnel host=HOST"
is a host that was allowed, written when its connection ends. A line "refused"
gives the reason. After 10 refusals in a minute the rest are only counted.

Exit status: 0 ended by a signal, 1 refused or failed, 2 wrong usage.
`

// The $ of this package matches only the end of the text.
var validName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// process is what the command reads of its process, so that a test can give it
// other values.
type process struct {
	getenv      func(string) string
	uid         int
	out, errout io.Writer
}

func main() {
	// Without this a log that nobody reads any more would end the proxy.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	code := run(ctx, os.Args[1:], process{getenv: os.Getenv, uid: os.Geteuid(), out: os.Stdout, errout: os.Stderr})
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, p process) int {
	if len(args) != 1 {
		return usageError(p, "give one argument, the agent's name")
	}
	switch name := args[0]; {
	case name == "--help":
		fmt.Fprint(p.out, usageText)
		return exitOK
	case name == "--version":
		fmt.Fprintf(p.out, "ataniq-egress %s\n", version)
		return exitOK
	case !validName.MatchString(name):
		return usageError(p, "the argument is not an agent's name")
	default:
		if err := serve(ctx, name, p); err != nil {
			fmt.Fprintf(p.errout, "ataniq-egress: %v\n", err)
			return exitFail
		}
		return exitOK
	}
}

// usageError never repeats an argument.
func usageError(p process, text string) int {
	fmt.Fprintf(p.errout, "ataniq-egress: %s\n\n%s", text, usageText)
	return exitUsage
}

func serve(ctx context.Context, name string, p process) error {
	if p.uid == 0 {
		return errors.New("refused: it does not run as root; start it as the user whose agent it serves")
	}
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		return err
	}
	folder, err := makeFolder(p.getenv("XDG_RUNTIME_DIR"), name, p.uid)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	log := func(line string) { fmt.Fprintf(p.errout, "ataniq-egress: %s\n", hostOnly(line)) }
	a, err := agentegress.Listen(agentegress.Config{
		Folder:    folder,
		Hosts:     policy.TunnelHosts(),
		Signature: policy.EgressSignature(),
		Log:       log,
	})
	if errors.Is(err, unix.EWOULDBLOCK) {
		return fmt.Errorf("refused: another ataniq-egress already serves %s", name)
	}
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	log(fmt.Sprintf("serving %s: %d hosts of %s", name, len(policy.TunnelHosts()), policy.Name()))
	if err := a.Serve(ctx); err != nil {
		return err
	}
	log("ended")
	return nil
}

// makeFolder makes the missing folders of runtime/ataniq/egress/name and
// answers that path. It follows no link, and refuses a folder that is not
// uid's or that others can write to. The mode of the last one is for
// agentegress to check.
func makeFolder(runtime, name string, uid int) (string, error) {
	if !filepath.IsAbs(runtime) {
		return "", errors.New("XDG_RUNTIME_DIR does not name your runtime folder; a normal login sets it")
	}
	path := filepath.Clean(runtime)
	dir, err := openFolder(unix.AT_FDCWD, path, path, uid)
	if errors.Is(err, unix.ENOENT) {
		return "", fmt.Errorf("the runtime folder %s (XDG_RUNTIME_DIR) does not exist; a normal login makes it", path)
	}
	if err != nil {
		return "", err
	}
	for _, element := range []string{"ataniq", "egress", name} {
		path = filepath.Join(path, element)
		if err := unix.Mkdirat(dir, element, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			unix.Close(dir)
			return "", fmt.Errorf("the folder %s cannot be made: %w", path, err)
		}
		next, err := openFolder(dir, element, path, uid)
		unix.Close(dir)
		if err != nil {
			return "", err
		}
		dir = next
	}
	unix.Close(dir)
	return path, nil
}

// openFolder opens name below the folder at and checks it. shown is its path
// for messages.
func openFolder(at int, name, shown string, uid int) (int, error) {
	fd, err := unix.Openat2(at, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	switch {
	case errors.Is(err, unix.ELOOP):
		return -1, fmt.Errorf("the path %s has a link in it", shown)
	case errors.Is(err, unix.ENOTDIR):
		return -1, fmt.Errorf("%s is not a folder", shown)
	case err != nil:
		return -1, fmt.Errorf("the folder %s cannot be opened: %w", shown, err)
	}
	var st unix.Stat_t
	err = unix.Fstat(fd, &st)
	switch {
	case err != nil:
		err = fmt.Errorf("the folder %s cannot be read: %w", shown, err)
	case int(st.Uid) != uid:
		err = fmt.Errorf("the folder %s belongs to another user", shown)
	case st.Mode&0o022 != 0:
		err = fmt.Errorf("other users can write to the folder %s", shown)
	}
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// hostOnly takes out of a refusal line what is no host. The agent chose that
// text, and the proxy logs all that stood before the port, even a path.
func hostOnly(line string) string {
	before, host, found := strings.Cut(line, " host=")
	if !found || !strings.HasPrefix(line, "refused ") || !strings.ContainsFunc(host, notInHost) {
		return line
	}
	return before + " host=(not a host name)"
}

func notInHost(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._:[]", r))
}
