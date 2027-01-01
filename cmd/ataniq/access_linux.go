package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"ataniq/internal/holderctl"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/localagent"
)

// change is one change of what an agent may reach. The zero value is none.
type change struct {
	what string // "web", "add" or "remove"
	word string // a level of localagent.Access.Web, or a website
}

// webLevel is the level of the web that the user's word names.
func webLevel(word string) (level string, ok bool) {
	switch word {
	case "off":
		return localagent.WebOff, true
	case localagent.WebSearch, localagent.WebOn:
		return word, true
	}
	return "", false
}

// accessChange reads the words after "access NAME".
func accessChange(words []string) (change, error) {
	if len(words) == 0 {
		return change{}, nil
	}
	what, rest := words[0], words[1:]
	switch what {
	case "web":
		if len(rest) == 1 {
			if level, ok := webLevel(rest[0]); ok {
				return change{what, level}, nil
			}
		}
		return change{}, usageError(`"web" needs one of the words off, search and on`)
	case "add", "remove":
		if len(rest) == 1 {
			return change{what, tidy(rest[0])}, nil
		}
		return change{}, usageError(`"` + what + `" needs one website, such as example.org`)
	}
	return change{}, usageError(`after the agent's name, "access" takes web, add or remove`)
}

// tidy takes away what does not change which website a name means: capitals and the
// dot at the end. Access.Check refuses the rest.
func tidy(site string) string {
	lower := func(c rune) rune { // not strings.ToLower, which makes a letter k of another sign
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		return c
	}
	return strings.TrimSuffix(strings.Map(lower, site), ".")
}

// of is the access that c makes of now. It is the same when there is nothing to
// change.
func (c change) of(name string, now localagent.Access) (want localagent.Access, same bool, err error) {
	want = localagent.Access{Web: now.Web, Sites: slices.Clone(now.Sites)}
	at, there := slices.BinarySearch(want.Sites, c.word)
	switch {
	case c.what == "web":
		want.Web = c.word
		return want, now.Web == c.word, nil
	case c.what == "add" && !there:
		want.Sites = slices.Insert(want.Sites, at, c.word)
	case c.what == "remove" && there:
		want.Sites = slices.Delete(want.Sites, at, at+1)
	case c.what == "remove":
		return now, true, fmt.Errorf("%s is not among the websites that you have given %q, so nothing was changed. See them with: ataniq access %s", c.word, name, name)
	}
	return want, there && c.what == "add", nil
}

// access shows what the agent may reach, or changes it. A running agent keeps what
// it was started with, and is not stopped.
func (a *app) access(ctx context.Context, name string, c change) error {
	if err := localagent.CheckName(name); err != nil {
		return err
	}
	if c == (change{}) {
		return a.showAccess(name)
	}
	if c.what != "web" {
		if err := (localagent.Access{Sites: []string{c.word}}).Check(); err != nil {
			return err
		}
	}
	ag, same, err := a.changeAccess(ctx, name, c)
	if err != nil {
		var no *localagent.Refusal
		if errors.As(err, &no) || ag.Name == "" {
			return err
		}
		return fmt.Errorf("the change did not come to its end (%w): run the same command again", err)
	}
	switch {
	case same && c.what == "add":
		fmt.Fprintf(a.out, "%s was among its websites already.\n", c.word)
	case same:
		fmt.Fprintln(a.out, "That was so already.")
	}
	a.sayChange(ag, c)
	running, err := a.units.Running(agentUnit(name))
	has := a.runsWith(ag)
	switch {
	case err != nil:
		fmt.Fprintf(a.out, "This counts from its next start. If it is running now, restart it:\n%s", restart(name))
	case running && has == hasThis:
		fmt.Fprintln(a.out, "It is running, and has this already.")
	case running:
		fmt.Fprintf(a.out, "This counts from its next start. %s:\n%s", has.of(ag), restart(name))
	default:
		fmt.Fprintln(a.out, "This counts from its next start.")
	}
	return nil
}

func (a *app) showAccess(name string) error {
	access, err := a.readAccess(name)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%q %s\n", name, reach(access))
	running, err := a.units.Running(agentUnit(name))
	// An agent that cannot be loaded has no digest, and runsWith is then not sure.
	ag, _ := a.store.Load(name)
	has := a.runsWith(ag)
	switch {
	case err != nil:
		fmt.Fprintf(a.out, "If it is running now, that can be different until you restart it:\n%s", restart(name))
	case running && has != hasThis:
		fmt.Fprintf(a.out, "%s:\n%s", has.of(ag), restart(name))
	}
	fmt.Fprintf(a.out, "To change it:  ataniq access %[1]s web off|search|on   or   ataniq access %[1]s add SITE\n", name)
	return nil
}

// changeAccess changes the access of an agent while no start can fall between. It
// returns no agent when it has written nothing.
func (a *app) changeAccess(ctx context.Context, name string, c change) (ag localagent.Agent, same bool, err error) {
	ag, err = a.store.Places(name)
	if err != nil {
		return localagent.Agent{}, false, noAgent(err, name)
	}
	lock, err := a.lock(ctx, ag)
	if err != nil {
		return localagent.Agent{}, false, err
	}
	defer lock.Close()
	now, err := a.readAccess(name)
	if err != nil {
		return localagent.Agent{}, false, err
	}
	want, same, err := c.of(name, now)
	if err != nil {
		return localagent.Agent{}, false, err
	}
	// Also when it is the same: an earlier change can have ended too soon.
	done, err := a.store.SetAccess(name, want)
	if err != nil {
		return ag, same, err
	}
	return done, same, nil
}

// readAccess is what the agent's record says, and never nothing for a record that
// cannot be used.
func (a *app) readAccess(name string) (localagent.Access, error) {
	access, err := a.store.Access(name)
	switch {
	case errors.Is(err, localagent.ErrNoAgent):
		err = noAgent(err, name)
	case err != nil:
		err = fmt.Errorf("what the agent %q may reach cannot be read: %w", name, err)
	}
	return access, err
}

// sayChange says what the agent may reach after the change, and what that risks.
func (a *app) sayChange(ag localagent.Agent, c change) {
	fmt.Fprintf(a.out, "%q %s\n", ag.Name, reach(ag.Access))
	if c.what == "add" || c.what == "web" && c.word != localagent.WebOff {
		fmt.Fprintln(a.out, "Web pages can mislead an agent, and it can send out what is in its folder.")
	}
}

// reach goes on after the agent's name with all that it may reach.
func reach(access localagent.Access) string {
	sites := strings.Join(access.Sites, ", ")
	switch {
	case access.Web == localagent.WebOn && sites != "":
		return "may search the web and open every public website. With the web off it may still open: " + sites + "."
	case access.Web == localagent.WebOn:
		return "may search the web and open every public website."
	case access.Web == localagent.WebSearch && sites != "":
		return "may search the web: its provider does the search. It may open these websites, by exactly these names: " + sites + "."
	case access.Web == localagent.WebSearch:
		return "may search the web: its provider does the search. It cannot open a website itself."
	case sites != "":
		return "may open these websites, by exactly these names: " + sites + ". It cannot search the web."
	}
	return "reaches its provider and nothing else. It cannot search the web or open a website."
}

// more is reach in a few words, or "" for an agent that reaches its provider only.
func more(access localagent.Access) string {
	const most = 3
	sites := access.Sites
	named := strings.Join(sites, ", ")
	if n := len(sites) - most; n > 0 {
		named = fmt.Sprintf("%s and %d more", strings.Join(sites[:most], ", "), n)
	}
	switch {
	case access.Web == localagent.WebOn:
		return "may search the web and open every public website"
	case access.Web == localagent.WebSearch && named != "":
		return "may search the web and open " + named
	case access.Web == localagent.WebSearch:
		return "may search the web"
	case named != "":
		return "may open " + named
	}
	return ""
}

// holding says whether a running agent has the access of its record.
type holding int

const (
	notSure holding = iota
	hasThis
	hasOther
)

// of says it of the running agent ag.
func (h holding) of(ag localagent.Agent) string {
	is := "can be"
	if h == hasOther {
		is = "is"
	}
	return "It is running, and " + changed(ag) + " " + is + " different until you restart it"
}

// changed is what can have changed for ag since it was started. The two cannot be told
// apart. Without a key it is the access: an agent that lost its key reaches nothing.
func changed(ag localagent.Agent) string {
	if ag.SignIn == localagent.APIKey {
		return "what it reaches now or how it signs in"
	}
	return "what it reaches now"
}

func restart(name string) string {
	return fmt.Sprintf("  ataniq stop %[1]s\n  ataniq open %[1]s\n", name)
}

// runsWith compares the agent, which runs, with what its holder was started with.
// The two also differ after an update of Ataniq, so only a holder of this build is
// known to have another access.
func (a *app) runsWith(ag localagent.Agent) holding {
	if ag.ProfileDigest == "" {
		return notSure
	}
	epoch, err := client(ag).Epoch()
	if err != nil {
		return notSure
	}
	f, err := holderctl.OpenPrivate(path.Join(ag.HolderState, buildid.RecordFileName), os.O_RDONLY, false)
	if err != nil {
		return notSure
	}
	defer f.Close()
	var is struct {
		Epoch         uint64 `json:"epoch"`
		ProfileDigest string `json:"profile_digest"`
	}
	if json.NewDecoder(io.LimitReader(f, buildid.MaxRecordBytes)).Decode(&is) != nil || is.Epoch != epoch || is.ProfileDigest == "" {
		return notSure
	}
	if is.ProfileDigest == ag.ProfileDigest {
		return hasThis
	}
	if ch, err := a.build(); err != nil || ch.BeforeAttach(ag.HolderState, epoch) != nil {
		return notSure
	}
	return hasOther
}
