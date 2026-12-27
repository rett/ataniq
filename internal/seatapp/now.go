package seatapp

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// nowSource is one of the two lists of the Now page as its own read came back:
// the desk's control requests, or the project cards. Each stands for itself.
// One that failed, did not answer in time or cannot be known is unavailable,
// and never reads as empty.
type nowSource struct {
	// Answered says the machine gave the list, and NotOffered that this
	// machine has none for the phone. With neither, the list is unavailable.
	Answered, NotOffered bool
	// Count is how many wait, the ones not listed included.
	Count int64
	// Why is the seat's fixed words for a list that is not there.
	Why string
	// problem is what a page about this read alone would say.
	problem problem
}

// nowSourceOf is the source of a read that came back with count waiting, or err.
func nowSourceOf(count int64, err error) nowSource {
	if err == nil {
		return nowSource{Answered: true, Count: count}
	}
	p := readProblem(err)
	return nowSource{NotOffered: errors.Is(err, ErrNotOffered), Why: p.message, problem: p}
}

// Unavailable says the list is offered, or may be, and was not read.
func (s nowSource) Unavailable() bool { return !s.Answered && !s.NotOffered }

// cardRow is one project card that waits, as a list draws it: with the time of
// the page, from which "in 3 h" counts.
type cardRow struct {
	Item
	Now time.Time
}

// recentUnknown is the state of a record whose outcome the host does not know.
const recentUnknown = "unknown"

// cardsData is the data of the Now page, GET /cards/.
type cardsData struct {
	Title string
	Now   time.Time
	// Desk is the source of the control requests and Asks its rows; More is
	// how many of them the page does not list.
	Desk nowSource
	Asks []askRow
	More int
	// Project is the source of the project cards, Waiting the rows of those
	// that wait and Held of those that wait with the mark "decided past the
	// limit". NotListed is the listing's own count.
	Project       nowSource
	Waiting, Held []cardRow
	NotListed     int64
	// Unknown are the recent records whose outcome is not known, and Recent
	// the others.
	Unknown, Recent []Recent
	// Retry says a source that is unavailable may answer when asked again.
	Retry bool
	// Watch is the watcher's version taken before the page's read.
	Watch watchPage
	// Push says the app has a PushPort: the page then offers the notices'
	// controls and links the web app manifest.
	Push bool
	// Projects is the part of the new projects, and Genesis says the page
	// shows it: the daemon runs the interview.
	Projects projectsPart
	Genesis  bool
	Nav      *navView
}

// Attention reports whether the page has something for "Needs attention".
func (d cardsData) Attention() bool { return len(d.Held) != 0 || len(d.Unknown) != 0 }

// Nothing reports whether nothing waited on the whole page when it was made: both
// sources said so, and nothing needs attention. The page says it with its time,
// since a desk request that comes later does not reload it.
func (d cardsData) Nothing() bool {
	return d.Desk.Answered && d.Project.Answered && d.Desk.Count == 0 && d.Project.Count == 0 && !d.Attention()
}

// status is the page's HTTP status: that of any page as soon as one source
// answered. When none did, it is the one a page about the failed read has, so
// that whoever watches the seat from outside still sees the failure.
func (d cardsData) status() int {
	switch {
	case d.Desk.Answered || d.Project.Answered:
		return http.StatusOK
	case d.Project.NotOffered:
		return d.Desk.problem.status
	}
	return d.Project.problem.status
}

// bounded starts one read of a page apart from the page's others, and returns
// the wait for its answer. Each read has a time of its own, that of any read
// of the daemon; one that gave no answer by then has failed, whatever it still
// does.
func bounded[T any](ctx context.Context, read func(context.Context) (T, error)) func() (T, error) {
	type answer struct {
		v   T
		err error
	}
	ctx, cancel := context.WithTimeout(ctx, daemonTimeout)
	done := make(chan answer, 1)
	go func() {
		v, err := read(ctx)
		done <- answer{v, err}
	}()
	return func() (T, error) {
		defer cancel()
		select {
		case a := <-done:
			return a.v, a.err
		case <-ctx.Done():
		}
		// The time is over. An answer that came while the page waited for
		// another read is still an answer.
		select {
		case a := <-done:
			return a.v, a.err
		default:
			var none T
			return none, ErrDaemonUnavailable
		}
	}
}

// deskSource returns the port to read the control requests from, or why there
// is nothing to read: [ErrNotOffered] when this machine has none, and
// [ErrDaemonUnavailable] when the link is down or the seat cannot tell. While
// the port offers nothing, only a gate's hello tells the two apart.
func (a *app) deskSource() (Control, error) {
	c, has := a.cfg.Daemon.(Control)
	if !has {
		return nil, ErrNotOffered
	}
	if a.cfg.GateOffers != nil {
		switch o := a.cfg.GateOffers(); {
		case !o.Known:
			return nil, ErrDaemonUnavailable
		case !o.Control:
			return nil, ErrNotOffered
		}
	}
	if !c.ControlOffered() {
		return nil, ErrDaemonUnavailable
	}
	return c, nil
}

// interviewKnown says the new projects are offered by what the seat already
// learned: the pinned gate's last hello, or the last answer of the Now page.
func (a *app) interviewKnown() bool {
	if a.cfg.GateOffers != nil {
		return a.cfg.GateOffers().Projects
	}
	return a.projectsOffered.Load()
}

// cardList answers GET /cards/, the Now page: the control requests of the desk
// and the project cards that wait, each list with its own result; what needs
// attention; and the recent records. It reads and links, and decides nothing:
// a card is decided on its own page.
func (a *app) cardList(w http.ResponseWriter, r *http.Request, s Session) {
	ctx, cancel, ok := a.read(w, r, s)
	if !ok {
		return
	}
	defer cancel()
	// The watcher's version first: a change after it, before the read, is
	// then a page whose first poll says "changed".
	d := cardsData{Title: pageTitles["cards"], Watch: a.watchVersion(), Push: a.push != nil}

	// The reads run side by side, so that one that hangs takes no time of
	// another's and the page waits no longer than for one.
	cards := bounded(ctx, a.cfg.Daemon.List)
	projects := bounded(ctx, func(ctx context.Context) (projectsPart, error) {
		part, shown := a.listProjects(ctx)
		if !shown {
			return part, ErrNotOffered
		}
		return part, nil
	})
	port, deskErr := a.deskSource()
	var desk ControlState
	if deskErr == nil {
		// The state behind the strip of every page: one read for both.
		desk, deskErr = bounded(ctx, func(context.Context) (ControlState, error) { return a.controlStateNow(port) })()
	}
	l, listErr := cards()
	part, projectsErr := projects()

	d.Now = a.cfg.Now()
	reached := listErr == nil || errors.Is(listErr, ErrNotOffered)
	if port == nil && a.cfg.GateOffers == nil && reached {
		// Without a hello, the answer about the other list says the link is
		// up: the port offers no control because this machine has none.
		deskErr = ErrNotOffered
	}
	d.Desk = nowSourceOf(int64(len(desk.Pending)), deskErr)
	d.Asks = askRows(desk.Pending, d.Now)
	d.More = len(desk.Pending) - len(d.Asks)
	d.Project = nowSourceOf(int64(len(l.Pending))+l.NotListed, listErr)
	if listErr == nil {
		d.NotListed = l.NotListed
		for _, c := range l.Pending {
			if c.Held {
				d.Held = append(d.Held, cardRow{c, d.Now})
			} else {
				d.Waiting = append(d.Waiting, cardRow{c, d.Now})
			}
		}
		for _, c := range l.Recent {
			if c.State == recentUnknown {
				d.Unknown = append(d.Unknown, c)
			} else {
				d.Recent = append(d.Recent, c)
			}
		}
	}
	d.Retry = d.Desk.Unavailable() && d.Desk.problem.retryable() || d.Project.Unavailable() && d.Project.problem.retryable()

	// The new projects, when the daemon runs the interview: a list that
	// cannot be read leaves the start offered and says so. When the cards
	// were not reached either, only what the seat learned before says that
	// there is an interview.
	d.Projects, d.Genesis = part, !errors.Is(projectsErr, ErrNotOffered)
	if projectsErr != nil {
		d.Projects = projectsPart{CanStart: true}
	}
	if d.Genesis && !d.Projects.Listed && !reached {
		d.Genesis = a.interviewKnown()
	}
	a.projectsOffered.Store(d.Genesis)
	d.Nav = a.navWith(navCards, d.Genesis, func() *controlBanner {
		if deskErr != nil {
			return nil
		}
		return bannerOf(desk)
	})
	a.render(w, "cards", d.status(), d)
}
