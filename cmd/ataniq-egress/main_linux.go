// Command ataniq-egress is the one way out of an agent whose sandbox has no
// network device. It serves internal/agentegress for one agent until a signal
// ends it: the hosts of the network policy provider-socket/1, and what the
// agent's record says that it may reach besides. For an agent that signs in with an
// API key it also serves the provider route, and reads the key for each request.
//
// It hands the questions of the agent's client to the service that shows them on the
// user's phone, under the agent's name of its own command line. Without that service
// the client gets no decision at once, and asks on its own screen.
//
// It lets no agent reach the address of the phone's pages by its name, whatever the
// access says: a stranger there can keep the user from signing in.
//
// The digest on the command line adds nothing. It says which access and which
// sign-in were meant when the agent was started. A running agent's client keeps the
// settings of its start, so a helper that is started again after one of them was
// changed refuses, and the agent has no network until it is stopped and opened
// again.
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
	"slices"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress"
	"ataniq/internal/asklink"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
	"ataniq/internal/phonectl"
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
  ataniq-egress NAME ACCESS
  ataniq-egress --help
  ataniq-egress --version

ataniq-egress lets the agent NAME, whose sandbox has no network device, reach
the hosts of its provider, which are built in, and what the agent's record says
besides: nothing, some websites by name, or every public website. No option or
variable adds a host. The command "ataniq" starts it. The address of your phone's
pages is refused whatever the record says (reason=denied).

When the record says that the agent signs in with an API key, the command adds the
key to the agent's requests to the provider's API, and to nothing else. The agent
never gets the key. It is read from its file for each request, so a new one needs
no restart, and it is in no message and no log line.

NAME is 1 to 31 characters of a-z, 0-9 and -, starting with a letter and not
ending with -. ACCESS is the SHA-256, in hex, that stands for what the agent was
started to reach and how it signs in. When the record says something else by now,
the command refuses: stop the agent and open it again. It finds the record as
"ataniq" does, by HOME and XDG_STATE_HOME.

When the agent's client wants to ask you something, the command passes the
question on to the service for your phone, through a socket in the folder
$XDG_RUNTIME_DIR/ataniq/phone, which no agent can see. Without that service there
is no decision, and the client asks on its own screen. How long questions have been
open is kept in $XDG_RUNTIME_DIR/ataniq/helper/NAME/waited.

The socket is $XDG_RUNTIME_DIR/ataniq/egress/NAME/egress.sock, in a folder that
only you can open. SIGTERM or SIGINT ends the command and removes the socket.
It does not run as root.

The log on standard error names each host asked for. A line "tunnel host=HOST"
is a host that was allowed, written when its connection ends. A line "refused"
gives the reason. A line "provider" is a request with the API key, without its
path or content. A line "ask end=END seconds=N" is a question that was open for N
seconds, without its content. END is allowed, refused, no-decision or gone, which
means that the client did not wait for the answer. After 10 refusals in a minute
the rest are only counted, and so are questions without an answer of yours.

Exit status: 0 ended by a signal, 1 refused or failed, 2 wrong usage.
`

// The $ of this package matches only the end of the text.
var digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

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
	switch {
	case slices.Equal(args, []string{"--help"}):
		fmt.Fprint(p.out, usageText)
		return exitOK
	case slices.Equal(args, []string{"--version"}):
		fmt.Fprintf(p.out, "ataniq-egress %s\n", version)
		return exitOK
	case len(args) != 2:
		return usageError(p, "give two arguments, the agent's name and the digest of its access")
	case localagent.CheckName(args[0]) != nil:
		return usageError(p, "the first argument is not an agent's name")
	case !digestForm.MatchString(args[1]):
		return usageError(p, "the second argument is not the digest of an access")
	default:
		if err := serve(ctx, args[0], args[1], p); err != nil {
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

func serve(ctx context.Context, name, digest string, p process) error {
	if p.uid == 0 {
		return errors.New("refused: it does not run as root; start it as the user whose agent it serves")
	}
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		return err
	}
	store, helper, err := helperOf(name, digest, p.getenv)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	access := helper.Access
	hosts, anyName := reach(policy, access)
	apiHost, apiKey := route(store, name, helper)
	runtime := p.getenv("XDG_RUNTIME_DIR")
	folder, err := makeFolder(runtime, p.uid, "ataniq", "egress", name)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	own, err := makeFolder(runtime, p.uid, "ataniq", "helper", name)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	var logging sync.Mutex // the clock's lines come beside those of the agent
	log := func(line string) {
		logging.Lock()
		defer logging.Unlock()
		fmt.Fprintf(p.errout, "ataniq-egress: %s\n", line)
	}
	clock := agentegress.NewWaitClock(own, log)
	isPhone := phoneHost(p.getenv, log)
	a, err := agentegress.Listen(agentegress.Config{
		Folder:  folder,
		Hosts:   hosts,
		AnyName: anyName,
		Refuse:  isPhone,
		// The checks inside the sandbox compare this with the policy. It tells them
		// that a helper for this policy answers. It does not tell what else the
		// helper lets pass, so "ataniq" asks for that before it starts the agent.
		Signature: policy.EgressSignature(),
		APIHost:   apiHost,
		APIKey:    apiKey,
		Ask:       clock.Around(asker(runtime, name)),
		Log:       log,
	})
	if errors.Is(err, unix.EWOULDBLOCK) {
		return fmt.Errorf("refused: another ataniq-egress already serves %s", name)
	}
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	// Not before: another helper that still serves the agent needs its file.
	if err := clock.Reset(); err != nil {
		return errors.Join(err, a.Close())
	}
	level := access.Web
	if level == localagent.WebOff {
		level = "off"
	}
	with := ""
	if apiKey != nil {
		with = ", with an API key"
	}
	log(fmt.Sprintf("serving %s: %d hosts of %s, web %s, websites by name: %d%s",
		name, len(policy.TunnelHosts()), policy.Name(), level, len(access.Sites), with))
	isPhone("") // so that the log has a damaged file from the start
	if err := a.Serve(ctx); err != nil {
		return err
	}
	log("ended")
	return nil
}

// helperOf reads what the agent may reach and how it signs in, and refuses when that
// is not what has this digest.
func helperOf(name, digest string, getenv func(string) string) (*localagent.Store, localagent.Helper, error) {
	s, err := localagent.Open(getenv)
	if err != nil {
		return nil, localagent.Helper{}, err
	}
	h, err := s.Helper(name)
	if err != nil {
		return nil, localagent.Helper{}, err
	}
	if h.Digest() != digest {
		return nil, localagent.Helper{}, fmt.Errorf("what the agent %q may reach, or how it signs in, is not what it was started with: stop it with: ataniq stop %s, and open it again", name, name)
	}
	return s, h, nil
}

// route is the provider route of an agent with an API key, and nothing for another
// one.
func route(s *localagent.Store, name string, h localagent.Helper) (host string, key func() (string, error)) {
	if h.SignIn != localagent.APIKey {
		return "", nil
	}
	return s.APIHost(), func() (string, error) { return s.Key(name) }
}

// phoneHost tells whether a host is the address of the phone's pages. The address can
// change while an agent runs, so each call reads the small file with the settings
// anew. Without settings there is no such host. While they cannot be read, it is the
// one that was read last. The log has one line about that, and another one when that
// line is no longer so, which takes a change of the settings.
func phoneHost(getenv func(string) string, log func(string)) func(host string) bool {
	places, noPlaces := phonectl.FindPlaces(getenv)
	var mu sync.Mutex    // held while reading too, so that no older host comes last
	last, said := "", "" // said is what the log has about settings that cannot be read
	return func(host string) bool {
		mu.Lock()
		defer mu.Unlock()
		s, err := phonectl.Settings{}, noPlaces
		if err == nil {
			s, err = phonectl.ReadSettings(places.State)
		}
		line := ""
		switch {
		case err == nil:
			last = s.Host()
		case errors.Is(err, phonectl.ErrNotSetUp):
			last = ""
		case last != "":
			line = fmt.Sprintf("the address of your phone's pages can be another one now, and the one from before is still refused: %v", err)
		default:
			line = fmt.Sprintf("the address of your phone's pages is not known, so it is not refused: %v", err)
		}
		if line != said {
			said = line
			if line == "" {
				line = "the settings of your phone are in order again: the address in them is refused, if there is one"
			}
			log(line)
		}
		return last != "" && host == last
	}
}

// asker puts the questions of the agent name to the service for the user's phone.
func asker(runtime, name string) func(context.Context, []byte) ([]byte, error) {
	folder := agentegress.PhoneFolder(runtime)
	return func(ctx context.Context, body []byte) ([]byte, error) { return asklink.Ask(ctx, folder, name, body) }
}

// reach is what the proxy lets pass for the access. It takes no host twice, and a
// website can be one of the provider's hosts too.
func reach(policy sandboxnet.Policy, access localagent.Access) (hosts []string, anyName bool) {
	hosts = policy.TunnelHosts()
	for _, site := range access.Sites {
		if !slices.Contains(hosts, site) {
			hosts = append(hosts, site)
		}
	}
	return hosts, access.Web == localagent.WebOn
}

// makeFolder makes the missing ones of the folders below runtime, each in the one
// before, and answers the path of the last. It follows no link, and refuses a folder
// that is not uid's or that others can write to. The mode of the socket's folder is
// for agentegress to check.
func makeFolder(runtime string, uid int, folders ...string) (string, error) {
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
	for _, element := range folders {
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
