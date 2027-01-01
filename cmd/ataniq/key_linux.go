package main

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"

	"ataniq/internal/localagent"
)

// No text here repeats a word of the command line: it could be a key.

// keyChange reads the words after "key NAME".
func keyChange(words []string) (string, error) {
	switch {
	case len(words) == 0:
		return "", nil
	case len(words) > 1:
		return "", usageError(`"key" takes at most one word after the agent's name, and never the key itself: "set" asks for it. A key that was typed there is no longer a secret, so make a new one`)
	case words[0] == "set", words[0] == "remove":
		return words[0], nil
	}
	return "", usageError(`after the agent's name, "key" takes set or remove, and never the key itself: "set" asks for it`)
}

// key shows how the agent signs in, or changes that. A running agent is not stopped.
func (a *app) key(ctx context.Context, name, what string) error {
	if localagent.CheckName(name) != nil {
		return errors.New("the word after \"key\" cannot be the name of an agent. See yours with: ataniq list")
	}
	switch what {
	case "set":
		return a.setKey(ctx, name)
	case "remove":
		return a.removeKey(ctx, name)
	}
	return a.showKey(name)
}

func (a *app) showKey(name string) error {
	h, err := a.store.Helper(name)
	switch {
	case errors.Is(err, localagent.ErrNoAgent):
		return noAgent(err, name)
	case err != nil:
		return fmt.Errorf("how the agent %q signs in cannot be read: %w", name, err)
	case h.SignIn != localagent.APIKey:
		fmt.Fprintf(a.out, "%q signs in with your subscription, on the client's own screen.\n", name)
		return nil
	}
	if _, err := a.store.Load(name); errors.Is(err, localagent.ErrNoKey) {
		fmt.Fprintf(a.out, "%q uses an API key, but that is gone. Give it one with: ataniq key %s set\n", name, name)
		return nil
	}
	fmt.Fprintf(a.out, "%q uses an API key.\n", name)
	return nil
}

func (a *app) setKey(ctx context.Context, name string) error {
	if _, err := a.store.Places(name); err != nil {
		return noAgent(err, name)
	}
	key, err := a.askKey(ctx, name)
	if err != nil {
		return fmt.Errorf("%w, and nothing was changed", err)
	}
	run, err := a.changeSignIn(ctx, name, func() (localagent.Agent, error) { return a.store.SetKey(name, key) })
	if err != nil {
		if kept, kerr := a.store.Key(name); kerr == nil && kept == key {
			return fmt.Errorf("the change did not come to its end, but the key is in its file (%w): run the same command again, or delete the key with: ataniq key %s remove", err, name)
		}
		return err
	}
	fmt.Fprintf(a.out, `The API key of %q is saved. The agent can use it and cannot read it.
Requests with it are paid by use, and not by your subscription.
Best is a key made for this agent alone, with a spending limit at the provider.
`, name)
	switch run {
	case runsNot:
		fmt.Fprintln(a.out, "This counts from its next start.")
	case runsWithKey:
		fmt.Fprintln(a.out, "It is running, and uses this key from its next request on.")
	case runsWithSubscription:
		fmt.Fprintf(a.out, "It is running with your subscription until you restart it:\n%s", restart(name))
	default:
		fmt.Fprintf(a.out, "If it is running with an API key, it uses this one from its next request on. If it is running with your subscription, restart it:\n%s", restart(name))
	}
	return nil
}

func (a *app) removeKey(ctx context.Context, name string) error {
	if _, err := a.store.Places(name); err != nil {
		return noAgent(err, name)
	}
	had := true
	run, err := a.changeSignIn(ctx, name, func() (localagent.Agent, error) {
		_, err := a.store.Key(name)
		had = !errors.Is(err, localagent.ErrNoKey)
		return a.store.RemoveKey(name)
	})
	if err != nil {
		if _, kerr := a.store.Key(name); errors.Is(kerr, localagent.ErrNoKey) {
			return fmt.Errorf("the agent %q has no API key any more, but the change to your subscription did not come to its end: %w", name, err)
		}
		return err
	}
	if had {
		fmt.Fprintf(a.out, "The API key of %q is deleted here. At the provider it stays valid until you delete it there.\n", name)
	} else {
		fmt.Fprintf(a.out, "%q has no API key.\n", name)
	}
	switch run {
	case runsNot:
		fmt.Fprintln(a.out, "From its next start on it signs in with your subscription, on the client's own screen.")
	case runsWithKey:
		fmt.Fprintf(a.out, "It is running without a key now, and its requests to the provider fail. To let it sign in with your subscription, restart it:\n%s", restart(name))
	case runsWithSubscription:
		fmt.Fprintln(a.out, "It is running with your subscription, and goes on.")
	default:
		fmt.Fprintf(a.out, "If it was started with an API key and is running, its requests to the provider fail now. To let it sign in with your subscription, restart it:\n%s", restart(name))
	}
	return nil
}

// signedIn says how an agent that runs was started to sign in.
type signedIn int

const (
	runsUnknown signedIn = iota // also when it is not known that it runs
	runsNot
	runsWithKey
	runsWithSubscription
)

// changeSignIn calls change while no start can fall between, and says how the agent
// signs in that runs at that time.
func (a *app) changeSignIn(ctx context.Context, name string, change func() (localagent.Agent, error)) (signedIn, error) {
	ag, err := a.store.Places(name)
	if err != nil {
		return runsUnknown, noAgent(err, name)
	}
	lock, err := a.lock(ctx, ag)
	if err != nil {
		return runsUnknown, err
	}
	defer lock.Close()
	before, _ := a.store.Load(name) // without one, runsWith is not sure
	started := a.runsWith(before)
	after, err := change()
	if err != nil {
		return runsUnknown, err
	}
	running, err := a.units.Running(agentUnit(name))
	switch {
	case err != nil:
		return runsUnknown, nil
	case !running:
		return runsNot, nil
	case started == hasThis:
		return signedInWith(before), nil
	case a.runsWith(after) == hasThis:
		return signedInWith(after), nil
	}
	return runsUnknown, nil
}

func signedInWith(ag localagent.Agent) signedIn {
	if ag.SignIn == localagent.APIKey {
		return runsWithKey
	}
	return runsWithSubscription
}

// askKey reads the key from the terminal, which does not show it, or as one line of
// an input that is no terminal.
func (a *app) askKey(ctx context.Context, name string) (key string, err error) {
	restore, terminal, err := a.host.HideTyping()
	if err != nil {
		return "", fmt.Errorf("the terminal cannot be kept from showing the key (%w)", err)
	}
	defer func() {
		if err := restore(); err != nil {
			fmt.Fprintf(a.errout, "The terminal may not show what you type now (%v). To mend it, type: stty sane\n", err)
		}
	}()
	if terminal {
		// Not to the output, which can go to a file.
		fmt.Fprintf(a.errout, "The API key for %q, which is not shown as you type or paste it: ", name)
	}
	key, err = a.line(ctx)
	switch {
	case err != nil:
		return "", err
	case ctx.Err() != nil:
		return "", errInterrupted
	case key == "":
		return "", errors.New("no key was given")
	}
	return key, nil
}

func (realHost) HideTyping() (restore func() error, terminal bool, err error) {
	return hideTyping(unix.Stdin)
}

// hideTyping keeps the terminal at fd from showing what is typed, until restore. Both
// drop what was typed and not read: before, it was shown, and after, the shell would
// get it, such as the second line of a key that was pasted. Ctrl-C goes on to work.
// Ctrl-Z does not, because the shell would show the key again while this waits.
func hideTyping(fd int) (restore func() error, terminal bool, err error) {
	was, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if errors.Is(err, unix.ENOTTY) {
		return func() error { return nil }, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	set := func(to *unix.Termios) error {
		// Not TCSETSF, which waits for as long as the user holds the output with Ctrl-S.
		return errors.Join(unix.IoctlSetTermios(fd, unix.TCSETS, to), unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH))
	}
	hidden := *was
	hidden.Lflag &^= unix.ECHO
	hidden.Lflag |= unix.ICANON | unix.ISIG | unix.ECHONL
	hidden.Iflag |= unix.ICRNL
	hidden.Cc[unix.VSUSP] = 0 // which no key sends
	if err := set(&hidden); err != nil {
		return nil, false, errors.Join(err, set(was))
	}
	return func() error { return set(was) }, true, nil
}
