// Command ataniq-witness serves one durable checkpoint store on the authority
// host. A build with the dev launch tag serves the same store on the scratch
// machine under the dev layout and refuses a production host.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/authorityhost/decisionguard"
	"ataniq/internal/authorityhost/noaicheck"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/hostlayout"
)

const usage = `usage: ataniq-witness run|check|status|acknowledge|init|recover|complete-publication --config FILE
       ataniq-witness init --anchor --config FILE
       ataniq-witness anchor-enroll --config FILE --broker-key 'PUBLIC KEY LINE'
       ataniq-witness anchor-status|anchor-retire --config FILE --slot FINGERPRINT
       ataniq-witness enroll-submit --config FILE --prepared FILE --receipt-out FILE [--expect-digest HEX]
       ataniq-witness slot-read --config FILE [--archive-out FILE]
       ataniq-witness slot-status --config FILE
       ataniq-witness slot-policy --config FILE --auto-reclaim on|off --asked WORDS
       ataniq-witness slot-reclaim-ack --config FILE --asked WORDS [--seen-count N --seen-digest HEX|none]
       ataniq-witness slot-release --config FILE --asked WORDS
       ataniq-witness slot-retire --config FILE --asked WORDS`
const ownerUID = 0 // The owner administers this private socket locally as root.
const ownerTimeout = 5 * time.Second

type command struct {
	op, configPath, prepared, receiptOut, expectDigest string
	brokerKey, anchorSlot                              string
	initAnchor                                         bool
	archiveOut, asked, autoReclaim                     string
	seenCount, seenDigest                              string // slot-reclaim-ack: the reclaims the owner saw in slot-status
}

func parseCommand(args []string) (command, bool) {
	var cmd command
	if len(args) == 0 {
		return cmd, false
	}
	cmd.op = args[0]
	if cmd.op == "init" && len(args) == 4 && args[1] == "--anchor" && args[2] == "--config" {
		cmd.initAnchor = true
		cmd.configPath = args[3]
		return cmd, cmd.configPath != ""
	}
	options := map[string]*string{"--config": &cmd.configPath}
	switch cmd.op {
	case "run", "check", "init", "status", "acknowledge", "recover", "complete-publication":
		if len(args) != 3 || args[1] != "--config" {
			return cmd, false
		}
		cmd.configPath = args[2]
		return cmd, true
	case "enroll-submit":
		options["--prepared"], options["--receipt-out"], options["--expect-digest"] = &cmd.prepared, &cmd.receiptOut, &cmd.expectDigest
	case "anchor-enroll":
		options["--broker-key"] = &cmd.brokerKey
	case "anchor-status", "anchor-retire":
		options["--slot"] = &cmd.anchorSlot
	case "slot-read":
		options["--archive-out"] = &cmd.archiveOut
	case "slot-status":
	case "slot-release", "slot-retire":
		options["--asked"] = &cmd.asked
	case "slot-reclaim-ack":
		options["--asked"], options["--seen-count"], options["--seen-digest"] = &cmd.asked, &cmd.seenCount, &cmd.seenDigest
	case "slot-policy":
		options["--asked"], options["--auto-reclaim"] = &cmd.asked, &cmd.autoReclaim
	default:
		return cmd, false
	}
	for args = args[1:]; len(args) > 0; args = args[2:] {
		dst := options[args[0]]
		if dst == nil || len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
			return cmd, false
		}
		*dst = args[1]
		delete(options, args[0])
	}
	delete(options, "--expect-digest")
	delete(options, "--archive-out")
	delete(options, "--seen-count")
	delete(options, "--seen-digest")
	if _, _, ok := cmd.seen(); !ok {
		return cmd, false
	}
	if cmd.op == "slot-policy" && cmd.autoReclaim != "on" && cmd.autoReclaim != "off" {
		return cmd, false
	}
	return cmd, len(options) == 0 && (cmd.asked == "" || strings.TrimSpace(cmd.asked) != "")
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := entry(ctx, "/", os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// entry is what main runs: the start checks of a dev build (devStart; none in
// a release build), then run. The tests call run.
func entry(ctx context.Context, hostRoot string, args []string, out, diag io.Writer) int {
	if err := devStart(hostRoot, args, diag); err != nil {
		return 1
	}
	return run(ctx, hostRoot, args, out, diag)
}

func run(ctx context.Context, hostRoot string, args []string, out, diag io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		fmt.Fprintln(out, usage)
		return 0
	}
	cmd, ok := parseCommand(args)
	if !ok {
		fmt.Fprintln(diag, usage)
		return 2
	}
	if err := execute(ctx, hostRoot, cmd, out, diag); err != nil {
		diagnose(diag, cmd, err)
		return 1
	}
	return 0
}

// diagnose writes the one fixed line for a failed command. OS and codec errors
// can contain paths or input, so only fixed diagnoses cross this boundary.
func diagnose(diag io.Writer, cmd command, err error) {
	var storage durable.StorageError
	var refusal enrollmentRefusal
	var reason *cp.Reason
	switch {
	case errors.As(err, &refusal):
		fmt.Fprintln(diag, refusal)
	case errors.As(err, &storage):
		fmt.Fprintln(diag, storage)
	case errors.Is(err, anchor.ErrBroken):
		fmt.Fprintln(diag, anchor.ErrBroken)
	case errors.Is(err, errSocket):
		fmt.Fprintln(diag, errSocket)
	case errors.Is(err, os.ErrExist):
		fmt.Fprintln(diag, "witness store or socket already exists")
	case errors.Is(err, cp.ErrUnknownOutcome):
		fmt.Fprintln(diag, "witness outcome unknown; check signed status")
	case errors.Is(err, errEgress), errors.Is(err, errConfig), errors.Is(err, errFiles), errors.Is(err, errIdentity):
		fmt.Fprintln(diag, err)
	case errors.As(err, &reason) && reason.Kind == cp.NoticeNotReady:
		fmt.Fprintln(diag, "automatic reclaim stays off: the witness has no ready notice path; check notice_socket and that the phone showed the test notice")
	case errors.As(err, &reason) && reason.Kind == cp.ReclaimsChanged && cmd.op == "slot-reclaim-ack":
		fmt.Fprintln(diag, "reclaims changed since you read slot-status; read it again and repeat the command with the new --seen-count and --seen-digest")
	case errors.As(err, &reason) && reason.Kind == cp.PredecessorMismatch && (cmd.op == "slot-policy" || cmd.op == "slot-reclaim-ack"):
		fmt.Fprintln(diag, "reclaim controls changed since they were read; read them again and repeat the command")
	default:
		fmt.Fprintln(diag, "witness operation refused")
	}
}

func execute(ctx context.Context, hostRoot string, cmd command, out, diag io.Writer) (retErr error) {
	op := cmd.op
	isAnchorCommand := strings.HasPrefix(op, "anchor-")
	if isAnchorCommand && os.Geteuid() != ownerUID {
		return cp.ErrRefused
	}
	c, store, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	if isAnchorCommand {
		if c.Anchor == nil {
			return cp.ErrRefused
		}
		return ownerCall(ctx, c, store, cmd, out)
	}
	if cmd.initAnchor {
		if c.Anchor == nil {
			return errConfig
		}
		a, err := openAnchor(c, store, true)
		if err != nil {
			return err
		}
		if err := a.Close(); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "anchor store initialized")
		return err
	}
	if op == "enroll-submit" {
		return enrollSubmit(ctx, c, store, cmd, out, ownerAdministration)
	}
	if op == "status" || op == "acknowledge" || strings.HasPrefix(op, "slot-") {
		return ownerCall(ctx, c, store, cmd, out)
	}
	server, err := serviceConfig(c, store)
	if err != nil {
		return err
	}
	if op == "check" || op == "run" || op == "recover" {
		if err := checkSocket(c.Socket); err != nil {
			return err
		}
	}
	guardDir := filepath.Join(hostRoot, guardDirectory)
	if op == "check" || op == "run" {
		var guardErr *decisionguard.Error
		if err := decisionguard.Check(guardDir); err != nil && !(errors.As(err, &guardErr) && guardErr.Code == decisionguard.CodeInhibited) {
			return errFiles
		}
		address, err := noaicheck.WitnessEgressAddress(hostRoot, hostlayout.Current().WitnessUnit, op == "check")
		want, _ := noaicheck.WitnessHomeAddress(c.Home)
		if err != nil || address.IsValid() && address != want {
			return errEgress
		}
		if err := checkState(store.Directory); err != nil {
			return err
		}
		if op == "check" {
			if c.Anchor != nil {
				if err := c.Anchor.checkFiles(); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintln(out, "witness check ok")
			return err
		}
	}
	open := durable.Open
	switch op {
	case "init":
		open = durable.Create
	case "recover":
		open = durable.OpenForRecovery
	case "complete-publication":
		open = durable.CompletePublication
	}
	w, err := open(store)
	if err != nil {
		return err
	}
	if op == "init" || op == "complete-publication" {
		if err := w.Close(); err != nil {
			return err
		}
		message := "witness store initialized"
		if op == "complete-publication" {
			message = "witness publication completed"
		}
		_, err := fmt.Fprintln(out, message)
		return err
	}
	defer func() { retErr = errors.Join(retErr, w.Close()) }()
	recoveryOnly := op == "recover"
	if !recoveryOnly {
		if err := w.Grant(c.Slot, store.HomePin, true); err != nil {
			return err
		}
	}
	g := &guardedWitness{Witness: w, slot: c.Slot, dir: guardDir, recoveryOnly: recoveryOnly, turn: make(chan struct{}, 1)}
	if !recoveryOnly && c.Anchor != nil {
		a, err := openAnchor(c, store, false)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, a.Close()) }()
		g.anchor = &anchorService{a, *c.Anchor, guardDir}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: c.Socket, Net: "unix"})
	if err != nil {
		return errSocket
	}
	// Only run pushes notices; recover serves the owner alone and sends none.
	if op == "run" && c.NoticeSocket != "" {
		client, err := newNoticeClient(c.NoticeSocket, diag)
		if err != nil {
			ln.Close()
			return errConfig
		}
		// No client means no notifier user on this host: no notice path.
		if client != nil {
			g.notice = newNoticeSender(client, w, c.Slot, store.Pin, diag)
			g.notice.seed(ctx, w)
		}
	}
	return serve(ctx, server, g, ln, c.OwnerPin, ownerUID)
}

type witnessLinks interface {
	ServeOwner(net.Listener, cp.Administration, link.WitnessEvidence, string, uint32) error
	Poll(context.Context, link.Witness) error
	PollAnchor(context.Context, link.Remote, time.Duration, uint64, link.AnchorWitness) error
}

func serve(ctx context.Context, s witnessLinks, g *guardedWitness, ln net.Listener, pin string, uid uint32) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 4)
	var admin cp.Administration = ownerAdmin{g}
	if g.anchor != nil {
		admin = struct {
			ownerAdmin
			link.AnchorAdministration
		}{ownerAdmin{g}, g.anchor}
	}
	go func() { done <- s.ServeOwner(ln, admin, g, pin, uid) }()
	workers := 1
	if !g.recoveryOnly {
		workers++
		go func() { done <- s.Poll(ctx, g) }()
		if a := g.anchor; a != nil {
			workers++
			go func() { done <- a.poll(ctx, s, g.WitnessEpoch()) }()
		}
		if g.notice != nil {
			workers++
			go func() { done <- g.notice.run(ctx) }()
		}
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-done:
		workers--
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		err = nil
	}
	cancel()
	ln.Close()
	for range workers {
		<-done
	}
	return err
}

func ownerAdministration(c config, store durable.Config) (cp.RecoveryAdministration, error) {
	id, err := loadTLS(c.OwnerTLS, c.OwnerPin)
	if err != nil {
		return nil, err
	}
	remote := link.Remote{Network: "unix", Address: c.Socket, ServerPin: c.ServicePin, WitnessPin: store.Pin, Epoch: c.Identity.Epoch}
	return remote.Administration(id)
}

func ownerCall(ctx context.Context, c config, store durable.Config, cmd command, out io.Writer) error {
	admin, err := ownerAdministration(c, store)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, ownerTimeout)
	defer cancel()
	if strings.HasPrefix(cmd.op, "anchor-") {
		return anchorCommand(ctx, admin.(link.AnchorAdministration), cmd, out)
	}
	if strings.HasPrefix(cmd.op, "slot-") {
		return slotCommand(ctx, admin, c, store, cmd, out)
	}
	if cmd.op == "acknowledge" {
		if err := admin.AcknowledgeStorageError(ctx); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "witness storage acknowledged")
		return err
	}
	return printStatus(ctx, admin, store.Pin, c.Identity.Epoch, out)
}

func signedStatus(ctx context.Context, admin cp.RecoveryAdministration, pin ed25519.PublicKey, epoch uint64) (cp.DirectoryStatus, error) {
	var challenge cp.ID
	rand.Read(challenge[:])
	r, err := admin.Status(ctx, challenge)
	if err != nil {
		return cp.DirectoryStatus{}, err
	}
	return cp.VerifyDirectoryStatus(pin, epoch, challenge, r)
}

func printStatus(ctx context.Context, admin cp.RecoveryAdministration, pin ed25519.PublicKey, epoch uint64, out io.Writer) error {
	st, err := signedStatus(ctx, admin, pin, epoch)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "epoch=%d sequence=%d digest=%s slots=%d receipts=%d fences=%d inhibition=%q\n", st.Epoch, st.Sequence, st.Digest, st.Slots, st.Receipts, st.Fences, st.Inhibition)
	if err == nil && st.Inhibition != cp.Ready && st.Inhibition != cp.ServiceInhibited {
		return cp.ErrUnavailable
	}
	return err
}
