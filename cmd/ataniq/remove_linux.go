package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"ataniq/internal/agentegress"
	"ataniq/internal/localagent"
)

// remove deletes an agent with all that Ataniq keeps for it, once the user has
// typed its name. It stops nothing, and works on a damaged agent too.
func (a *app) remove(ctx context.Context, name string) error {
	ag, err := a.store.Places(name)
	if errors.Is(err, localagent.ErrNoAgent) {
		return fmt.Errorf("%w. See yours with: ataniq list", err)
	}
	if err != nil {
		return err
	}
	if err := a.ended(name); err != nil {
		return err
	}
	if _, _, ok := a.host.Terminal(); !ok {
		return errors.New("a removal has to be confirmed, and there is no terminal to ask in: run this command in a terminal window, without a pipe")
	}
	folder := "."
	if ag.Folder != "" {
		folder = ":\n  " + printable(ag.Folder)
	}
	what, provider := "sign-in", fmt.Sprintf(`Did you sign out on the client's own screen? Only that ends the sign-in at the
provider too. If not, press Enter now, and sign out with: ataniq open %s`, name)
	if ag.SignIn == localagent.APIKey {
		what, provider = "API key", fmt.Sprintf(`The API key stays valid at the provider until you delete it there too. Did the
agent also sign in with your subscription, before it had the key? Then press Enter
now, go back to that with: ataniq key %s remove, and sign out on the client's own
screen first.`, name)
	}
	fmt.Fprintf(a.out, `This deletes what Ataniq keeps for the agent %q: its %s, its
conversations and its settings. Nothing brings them back.
It does not touch the folder that the agent works in%s

%s

To remove the agent, type its name: `, name, what, folder, provider)
	typed, err := a.line(ctx)
	if err != nil {
		return fmt.Errorf("%w, and nothing was removed", err)
	}
	if typed != name {
		return errors.New("that is not the name of the agent, and nothing was removed")
	}

	// An agent whose lock cannot be used cannot be started either.
	if st, err := os.Lstat(ag.State); err == nil && st.IsDir() {
		lock, err := a.lock(ctx, ag)
		if err != nil && !errors.Is(err, errNoLock) {
			return err
		}
		if err == nil {
			defer lock.Close()
		}
	}
	// It can have been started since the question.
	if err := a.ended(name); err != nil {
		return err
	}
	runtime := path.Dir(path.Dir(path.Dir(ag.Egress)))
	helper := agentegress.HelperFolder(runtime, name)
	left := os.RemoveAll(helper)
	if err := a.store.Remove(name); err != nil {
		return fmt.Errorf("the agent %q is not removed as a whole (%w): run the same command again", name, err)
	}
	if left != nil {
		return fmt.Errorf("the agent %q is removed, but not the folder %s of its network helper (%w): delete that yourself", name, helper, left)
	}
	fmt.Fprintf(a.out, "%q is removed. The folder that it worked in is as it was%s\n", name, folder)
	return nil
}

// ended refuses an agent that has not ended, or whose network helper or job has not.
func (a *app) ended(name string) error {
	for _, u := range []string{agentUnit(name), egressUnit(name), jobUnit(name)} {
		running, err := a.units.Running(u)
		if err != nil {
			return noSystemd(err)
		}
		if running {
			return fmt.Errorf("the agent %q is running: stop it with: ataniq stop %s, and then remove it", name, name)
		}
	}
	return nil
}

// line reads what the user types up to Enter.
func (a *app) line(ctx context.Context) (string, error) {
	type result struct {
		text string
		err  error
	}
	read := make(chan result, 1)
	go func() {
		text, err := bufio.NewReader(io.LimitReader(a.in, 1<<10)).ReadString('\n')
		read <- result{strings.TrimSpace(text), err}
	}()
	select {
	case <-ctx.Done():
		fmt.Fprintln(a.out)
		return "", errInterrupted
	case r := <-read:
		if r.err != nil && r.err != io.EOF {
			return "", fmt.Errorf("your answer cannot be read (%w)", r.err)
		}
		return r.text, nil
	}
}
