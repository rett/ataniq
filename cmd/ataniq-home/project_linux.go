package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/enrollment"
	"ataniq/internal/homeproject"
	"ataniq/internal/leadrole"
)

// The managed holder's binding: its ID is the daemon store word and the
// first 16 characters of the pin's incarnation, its conversation "managed/"
// and the project (lead question 5).
const (
	holderIDPrefix      = homeproject.DaemonStore + "-"
	holderIDIncarnation = 16
	conversationPrefix  = "managed/"
)

// projectArguments checks the project name and the owner's words before any
// file is read. The name is one a lead role accepts.
func projectArguments(cmd command) error {
	role, err := leadrole.Parse(cmd.project + "/lead")
	if err != nil || role.Kind() != leadrole.KindLead || role.Project() != cmd.project {
		return fmt.Errorf("project: %q is not a project name: lowercase letters, digits and hyphens, at most %d bytes", cmd.project, leadrole.MaxProjectLen)
	}
	if !gateToken(cmd.actor) {
		return errors.New("actor: expected one word of printable ASCII, at most 128 bytes")
	}
	if !gateToken(cmd.authorization) {
		return errors.New("authorization: expected one word of printable ASCII, at most 128 bytes")
	}
	return nil
}

// managedProject is the managed row of a project for the enrolled daemon.
func managedProject(cmd command, b enrollment.Binding, pin daemonPin) homeproject.Project {
	id := pin.Incarnation[:min(holderIDIncarnation, len(pin.Incarnation))]
	return homeproject.Project{
		Header: b.Header,
		Key:    assignment.Key{Home: b.Header.Authority, Project: cmd.project, Role: "lead"},
		Holder: assignment.Binding{Kind: "managed", ID: holderIDPrefix + id, Authority: pin.Authority,
			Store: homeproject.DaemonStore, Incarnation: pin.Incarnation, Conversation: conversationPrefix + cmd.project},
		Actor: cmd.actor, Authorization: cmd.authorization,
	}
}

// projectCommand runs one step of a managed project's enrollment: seed,
// confirm or open. It holds the exclusive installation lock, so it is refused
// while any serve runs, appends the step's event, advances the witness and
// yields the session at the end.
func projectCommand(env *managedEnv, cmd command, c config, out, diag io.Writer) (err error) {
	s, err := managedPreflight(c, "project", true)
	if err != nil {
		return err
	}
	defer s.close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	m, err := openManaged(ctx, env, c, s)
	if err != nil {
		return err
	}
	stepErr := projectStep(ctx, env, cmd, s, m.store, out, diag)
	yielded, yieldErr := m.shutdown()
	if stepErr != nil {
		return stepErr
	}
	if !yielded && yieldErr != nil {
		_, err = fmt.Fprintln(diag, yieldFailure(yieldErr))
	}
	return err
}

// advanceUnderHold appends the event and advances the witness. A claim that
// follows a yield (the previous command's) takes the witness's advance hold,
// which only the owner's acknowledgement lifts; the store refuses the advance
// before it stages anything and keeps issuing. So the command says what the
// owner must do, once, and retries until the owner acknowledged or the command
// is stopped.
func advanceUnderHold(ctx context.Context, env *managedEnv, cmd command, store *enrollment.Store, event assignment.Event, diag io.Writer) error {
	told := false
	for {
		_, err := enrollment.AppendAndAdvance(ctx, store, event)
		var e *enrollment.Error
		if err == nil || !errors.As(err, &e) || e.Reason != enrollment.HoldUnacknowledged {
			if err != nil {
				return managedRefusal(err)
			}
			return nil
		}
		if !told {
			told = true
			fmt.Fprintf(diag, "project %s %s waiting: the witness holds advances after this claim, which follows a yield; "+
				"on the authority host read slot-status and acknowledge it with slot-reclaim-ack (the command retries every %s)\n",
				cmd.project, cmd.step, holdRetry)
		}
		if err := env.awaitHold(ctx); err != nil {
			return fmt.Errorf("project %s %s: stopped while the witness held the advance: %w", cmd.project, cmd.step, err)
		}
	}
}

func projectStep(ctx context.Context, env *managedEnv, cmd command, s *managedSetup, store *enrollment.Store, out, diag io.Writer) error {
	signer, err := wire.NewSigner(s.binding.Header, s.pairing.home.key)
	if err != nil {
		return err
	}
	ledger, err := store.Ledger()
	if err != nil {
		return managedRefusal(err)
	}
	p := managedProject(cmd, s.binding, s.pin)
	var event assignment.Event
	switch cmd.step {
	case "seed":
		event, err = homeproject.Seed(ledger, p, signer)
	case "confirm":
		event, err = homeproject.ConfirmReceipt(ledger, p, signer, homeproject.Route)
	case "open":
		event, err = homeproject.Open(ledger, p, signer)
	}
	if errors.Is(err, homeproject.ErrApplied) {
		_, err = fmt.Fprintf(out, "project %s %s already applied\n", cmd.project, cmd.step)
		return err
	}
	if err != nil {
		return fmt.Errorf("project %s %s: %w", cmd.project, cmd.step, err)
	}
	if err := advanceUnderHold(ctx, env, cmd, store, event, diag); err != nil {
		return err
	}
	if ledger, err = store.Ledger(); err != nil {
		return managedRefusal(err)
	}
	row, ok := ledger.Row(p.Key)
	if !ok {
		return fmt.Errorf("project %s %s: the row is missing after the append", cmd.project, cmd.step)
	}
	_, err = fmt.Fprintf(out, "project %s %s done generation %d revision %d\n", cmd.project, cmd.step, row.Head.Generation, row.Head.Revision)
	return err
}
