package main

import (
	"context"
	"errors"
	"net"
	"syscall"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"
)

func publish(ctx context.Context, updates chan<- *deskScreen, s *deskScreen) bool {
	select {
	case updates <- s:
		return true
	case <-ctx.Done():
		return false
	}
}

// manageDesk discards all state (including pending keyboard input) before
// trying the configured socket again. Every dial repeats the greeting check.
func manageDesk(ctx context.Context, conn net.Conn, dial func() (net.Conn, error), views *Views, updates chan<- *deskScreen, keys <-chan deskKey) error {
	defer views.Close()
	var outcome string
	for {
		current := conn
		stop := context.AfterFunc(ctx, func() { current.Close() })
		c, err := clientapi.OpenDesk(conn)
		stop()
		if err != nil {
			return err
		}
		err = connectedDesk(ctx, c, dial, views, updates, keys, &outcome)
		c.Close()
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, errDeskDropped) {
			return err
		}
		if !publish(ctx, updates, &deskScreen{deskState: deskState{note: outcome}, waiting: "disconnected; reconnecting as viewer"}) {
			return nil
		}
		conn, err = reconnectDesk(ctx, dial)
		if err != nil {
			return err
		}
	}
}

// During a daemon restart its socket can be briefly absent or have no
// listener. Other dial errors, including a failed peer check, end the run.
func reconnectDesk(ctx context.Context, dial func() (net.Conn, error)) (net.Conn, error) {
	for delay := 250 * time.Millisecond; ; delay = min(delay*2, 2*time.Second) {
		conn, err := dial()
		if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
			return conn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

var errDeskDropped = errors.New("desk connection ended")

func connectedDesk(ctx context.Context, c *clientapi.DeskClient, dial func() (net.Conn, error), views *Views, updates chan<- *deskScreen, keys <-chan deskKey, outcome *string) error {
	s := deskScreen{deskState: deskState{note: *outcome}}
	var closeView func()
	endView := func() {
		if closeView != nil {
			closeView()
			closeView = nil
		}
		s.view = nil
	}
	defer endView()
	refresh := func() error {
		old := s.selection()
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err := s.refresh(read, c)
		now := s.selection()
		if old.Target != now.Target || old.Launch != now.Launch || !s.can(viewwire.OpViewOpen) {
			endView()
		}
		return err
	}
	recoverCall := func(err error) error {
		var refusal *clientapi.Error
		switch {
		case err == nil:
			return nil
		case errors.As(err, &refusal):
			s.note = refusal.Error()
			s.confirm = desk.Confirmation{}
			return nil
		case errors.Is(err, clientapi.ErrBadResponse):
			return err
		default:
			return errDeskDropped
		}
	}
	if err := refresh(); err != nil {
		return refreshError(err)
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		shown := s
		if !publish(ctx, updates, &shown) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-c.Done():
			return errDeskDropped
		case <-tick.C:
			if err := refresh(); err != nil {
				return refreshError(err)
			}
		case k := <-keys:
			if k.screen != &shown {
				continue
			}
			if s.confirm.Op != "" {
				prompt := s.confirm
				s.confirm = desk.Confirmation{}
				if k.key == 'y' && shown.fits(k.rows, k.cols) {
					call, cancel := context.WithTimeout(ctx, 50*time.Second)
					err := s.submit(call, c, prompt, outcome)
					cancel()

					if e := recoverCall(err); e != nil {
						return e
					}
				}
				continue
			}
			if k.key == 'j' || k.key == 'k' {
				if len(s.rows) < 2 || s.card.ID != "" || s.startCard != "" {
					continue
				}
				endView()
				s.forgetSelection()
				if k.key == 'j' {
					s.index = (s.index + 1) % len(s.rows)
				} else {
					s.index = (s.index - 1 + len(s.rows)) % len(s.rows)
				}
				s.note = ""
				if err := refresh(); err != nil {
					return refreshError(err)
				}
				continue
			}
			for _, b := range bindings {
				if b.key != k.key || !s.can(b.op) {
					continue
				}
				var err error
				call, cancel := context.WithTimeout(ctx, 5*time.Second)
				switch b.op {
				case viewwire.OpViewOpen:
					if s.view != nil {
						endView()
					} else {
						s.view, closeView, err = openOutput(call, c, dial, s.row(), views, min(k.rows-6, deskgrid.MaxRows), min(k.cols, deskgrid.MaxCols))
						if err != nil {
							s.note = "View unavailable"
							err = nil
						}
					}
				case clientapi.OpWindowRequest, clientapi.OpStartRequest:
					err = s.request(call, c, b.op)
				default:
					if confirmable(s.selection()) {
						s.confirm = desk.Confirmation{Selection: s.selection(), Op: b.op}
					}
				}
				cancel()
				if e := recoverCall(err); e != nil {
					return e
				}
				break
			}
		}
	}
}

func refreshError(err error) error {
	var refusal *clientapi.Error
	if errors.As(err, &refusal) || errors.Is(err, clientapi.ErrBadResponse) {
		return err
	}
	return errDeskDropped
}
