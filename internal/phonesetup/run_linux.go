package phonesetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"ataniq/internal/localjobs"
	"ataniq/internal/phonectl"
)

// Usage is the lines on "ataniq phone" for a usage text.
const Usage = `  ataniq phone               show whether your phone can answer your agents
  ataniq phone setup [ADDRESS]   set that up, or go on with it
  ataniq phone pair          pair another phone
  ataniq phone test          send a test notice to your phones
  ataniq phone notices on|off    send notices, or none
  ataniq phone remove PHONE  forget a phone: its number is in "ataniq phone"
  ataniq phone off           stop the phone service; your phones stay paired
`

// UsageError is a command line that means nothing. It never repeats an argument.
type UsageError string

func (e UsageError) Error() string { return string(e) }

const errUsage = UsageError(`after "phone" comes nothing, or one of: setup [ADDRESS], pair, test, notices on|off, remove PHONE, off`)

// World is what the command takes from outside.
type World struct {
	In  io.Reader
	Out io.Writer
	// Terminal is the size of the window, and whether In and Out both are one.
	Terminal func() (cols, rows int, ok bool)
	Getenv   func(string) string
	// Run runs a program of the PATH and waits for its end. [RunProgram] is the
	// real one.
	Run   func(ctx context.Context, argv ...string) (Result, error)
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time

	listen func(network, address string) (net.Listener, error) // nil for the real one
}

const (
	// startTime is how long the service may take until it answers.
	startTime = 10 * time.Second
	// answerTime is for the yes to a phone's words, as long as a code lives.
	answerTime = 5 * time.Minute
	rejectTime = 5 * time.Second
	poll       = 300 * time.Millisecond
)

type command struct {
	World
	places phonectl.Places
	link   *phonectl.Client

	asked atomic.Int64 // how many questions the user got
	lines chan line
}

// Run does what the words after "ataniq phone" say. The caller has refused root,
// and prints the error on one line. A Ctrl-C must end ctx and not the process.
// After a question, one read of w.In can outlive the call.
func Run(ctx context.Context, args []string, w World) error {
	c := &command{World: w}
	word, rest := "", []string(nil)
	if len(args) > 0 {
		word, rest = args[0], args[1:]
	}
	var do func(context.Context) error
	dialog := false
	switch {
	case len(args) == 0:
		do = c.state
	case word == "setup" && len(rest) == 0:
		do, dialog = func(ctx context.Context) error { return c.setup(ctx, "") }, true
	// An empty word is most often an unset variable.
	case word == "setup" && len(rest) == 1 && rest[0] != "":
		do, dialog = func(ctx context.Context) error { return c.setup(ctx, rest[0]) }, true
	case word == "pair" && len(rest) == 0:
		do, dialog = c.pairAnother, true
	case word == "remove" && len(rest) == 1:
		do, dialog = func(ctx context.Context) error { return c.remove(ctx, rest[0]) }, true
	case word == "test" && len(rest) == 0:
		do = c.test
	case word == "off" && len(rest) == 0:
		do = c.off
	case word == "notices" && len(rest) == 1 && (rest[0] == "on" || rest[0] == "off"):
		do = func(ctx context.Context) error { return c.notices(ctx, rest[0] == "on") }
	default:
		return errUsage
	}
	if _, _, ok := w.Terminal(); dialog && !ok {
		return fmt.Errorf(`"ataniq phone %s" asks you questions, so it needs a terminal for its input and output`, word)
	}
	var err error
	if c.places, err = phonectl.FindPlaces(w.Getenv); err != nil {
		return err
	}
	c.link = phonectl.NewClient(c.places.Control)
	if dialog {
		end := c.listenToUser()
		defer end()
	}
	err = do(ctx)
	switch {
	case err == nil || ctx.Err() == nil:
		return err
	case word == "setup":
		return errors.New("stopped. Go on with: ataniq phone setup")
	}
	return errors.New("stopped")
}

func (c *command) say(format string, a ...any) { fmt.Fprintf(c.Out, format+"\n", a...) }

// state shows how everything stands.
func (c *command) state(ctx context.Context) error {
	s, err := phonectl.ReadSettings(c.places.State)
	if errors.Is(err, phonectl.ErrNotSetUp) {
		c.say("No phone is set up. Begin with: ataniq phone setup")
		return nil
	}
	if err != nil {
		return err
	}
	c.say("Address    %s", s.Origin)
	st, err := c.link.State(ctx)
	switch {
	case ctx.Err() != nil:
		return err
	case errors.Is(err, phonectl.ErrNotRunning):
		c.say("Service    does not run. Start it with: ataniq phone setup")
	case err != nil:
		c.say("Service    runs, but: %s", localjobs.Printable(err.Error()))
	case !serves(st, s):
		c.say("Service    runs with older settings. Start it again with: ataniq phone setup")
	default:
		c.say("Service    runs")
	}
	c.say("Notices    %s", onOff(s.Notices))
	if err != nil {
		return nil
	}
	c.say("Questions  %d waiting", st.Open)
	if len(st.Phones) == 0 {
		c.say("Phones     none. Pair one with: ataniq phone pair")
	}
	for i, p := range st.Phones {
		c.say("Phone %-4d paired %s", i+1, c.when(p))
	}
	return nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (c *command) when(p phonectl.Phone) string {
	return p.Paired.In(c.Now().Location()).Format("2006-01-02 15:04")
}

// running adds the next step to the error of a service that does not run.
func running(err error) error {
	if errors.Is(err, phonectl.ErrNotRunning) {
		return fmt.Errorf("%w: start it with: ataniq phone setup", err)
	}
	return err
}

func (c *command) pairAnother(ctx context.Context) error {
	st, err := c.link.State(ctx)
	if err != nil {
		return running(err)
	}
	return c.pair(ctx, st.Origin)
}

func (c *command) test(ctx context.Context) error {
	t, err := c.link.TestNotice(ctx)
	switch {
	case err != nil:
		return running(err)
	case t.Phones == 0:
		return errors.New("no phone has notices on: open the app on your phone and turn them on there")
	case t.Taken < t.Phones:
		return fmt.Errorf("the test notice went out for %d of %d phones: see whether this computer is online, or turn notices off and on again on the phone", t.Taken, t.Phones)
	}
	c.say("A test notice is on its way. Phones with notices on: %d", t.Phones)
	return nil
}

func (c *command) remove(ctx context.Context, number string) error {
	st, err := c.link.State(ctx)
	if err != nil {
		return running(err)
	}
	n, err := strconv.Atoi(number)
	if err != nil || n < 1 || n > len(st.Phones) {
		return errors.New("there is no phone with this number. See the numbers with: ataniq phone")
	}
	p := st.Phones[n-1]
	yes, err := c.agree(ctx, fmt.Sprintf("Phone %d was paired %s. Forget it? It can then do nothing here until you pair it again.\n", n, c.when(p)))
	if err != nil {
		return err
	}
	if !yes {
		return errors.New("the phone stays paired")
	}
	if err := c.link.Forget(ctx, p.ID); err != nil {
		return running(err)
	}
	c.say("The phone is forgotten.")
	return nil
}

func (c *command) notices(ctx context.Context, on bool) error {
	s, err := phonectl.ReadSettings(c.places.State)
	if errors.Is(err, phonectl.ErrNotSetUp) {
		return fmt.Errorf("%w: begin with: ataniq phone setup", err)
	}
	if err != nil {
		return err
	}
	if s.Notices != on {
		s.Notices = on
		if err := phonectl.WriteSettings(c.places.State, s); err != nil {
			return err
		}
	}
	if _, err := c.link.State(ctx); errors.Is(err, phonectl.ErrNotRunning) {
		c.say("Notices are %s from the next start of the phone service, which does not run now.", onOff(on))
		return nil
	}
	if _, err := c.start(ctx, s); err != nil {
		return err
	}
	c.say("Notices are %s.", onOff(on))
	return nil
}

// off does not need settings that can be read, so that it always works.
func (c *command) off(ctx context.Context) error {
	if err := c.systemctl(ctx, "disable", "--now", unit); err != nil {
		return err
	}
	c.say("The phone service is stopped and stays off. Your phones stay paired.")
	c.say("Start it again with: ataniq phone setup")
	if s, err := phonectl.ReadSettings(c.places.State); err == nil {
		how := "in your front server"
		if onTailscale(s) {
			how = "with: tailscale serve --https=443 off"
		}
		c.say("%s still leads to port %d of this computer. You can end that %s", s.Origin, s.Port, how)
	}
	return nil
}
