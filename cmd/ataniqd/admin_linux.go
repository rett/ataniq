package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/peercred"
)

// This file is root's commands of the daemon's admin socket (N4 1.4, 2.3 and
// 4.2): break-glass list and open, the pairing of seat credentials,
// and desk unlock and brake-off. They run as root on a managed host, check the
// socket's path, dial it, check that the daemon's hello came from the
// configured daemon user, and make one call per connection. No command starts
// a lead or writes to one: break-glass allows only stop. A build with either
// tag refuses every admin command before it reads anything.

const adminUsage = `ataniqd admin break-glass list [--config CONFIG]
       ataniqd admin break-glass open --conn CONN --lead TARGET [--lead TARGET]...
           --minutes N --ops stop [--reason TEXT] [--config CONFIG]
       ataniqd admin pair [--replace] [--config CONFIG]
       ataniqd admin pair --add [--replace] [--config CONFIG]
       ataniqd admin desk unlock --desk ACCOUNT [--config CONFIG]
       ataniqd admin desk brake-off --desk ACCOUNT [--config CONFIG]`

// exitAdminRefused is the exit code of a request the daemon refused.
const exitAdminRefused = 3

// adminNoSocket is the line of exit 20, after the command's name: no socket at
// the admin socket's path, or none that answers.
const adminNoSocket = "no admin socket (the managed daemon is down, or serves no admin socket)"

// The seams of the admin commands. Tests set them and restore them, and do
// not run in parallel.
var (
	// adminInput is where pair reads root's yes or no.
	adminInput io.Reader = os.Stdin
	// adminSleep waits between two reads of the pairing's status.
	adminSleep = time.Sleep
	// adminDial connects to the admin socket with SO_PASSCRED on.
	adminDial = func(ctx context.Context, path string) (net.Conn, error) {
		d := net.Dialer{Control: peercred.PassCredControl}
		return d.DialContext(ctx, "unix", path)
	}
	// adminCheckPath is the admin socket's path rule.
	adminCheckPath = clientapi.CheckAdminSocketPath
	// adminReadHello reads the daemon's hello with its sender's credentials.
	adminReadHello leaddaemon.AdminHelloReader = peercred.ReadCredentialed
	// adminNow is the clock.
	adminNow = time.Now
)

// adminPollEvery is the pause between two reads of the pairing's status.
const adminPollEvery = 2 * time.Second

// adminCallTimeout bounds one call of the admin socket.
const adminCallTimeout = 30 * time.Second

// adminExplain is the fixed explanation of each refusal word.
var adminExplain = map[string]string{
	leaddaemon.AdminUnknownOp:         "the daemon does not know this operation",
	leaddaemon.AdminMalformed:         "the daemon could not read the request",
	leaddaemon.AdminConnUnknown:       "no listed connection has that short form, or more than one has; list them again",
	leaddaemon.AdminConnGone:          "the connection ended; list them again",
	leaddaemon.AdminLocked:            "the desk is locked; unlock it first with admin desk unlock",
	leaddaemon.AdminWindowOpen:        "a window is open or a request waits on that connection; close it from the console first",
	leaddaemon.AdminTargetUnknown:     "a lead is not in the desk's directory, or has no launch",
	leaddaemon.AdminStartNever:        "break-glass never starts a lead",
	leaddaemon.AdminStopOnly:          "break-glass only stops a lead; it never sends to one or interrupts it",
	leaddaemon.AdminOpNotBuilt:        "an operation is not in this build's phase",
	leaddaemon.AdminMinutes:           "a break-glass window lasts 1 to 30 minutes",
	leaddaemon.AdminReasonNeeded:      "the seat is up: give a --reason, or decide from the seat",
	leaddaemon.AdminReasonInvalid:     "the reason is not 1 to 256 printable characters without quotes, backslashes, <, > or &",
	leaddaemon.AdminJournal:           "the control journal could not record it; nothing was opened",
	leaddaemon.AdminDeskUnknown:       "no desk has that account",
	leaddaemon.AdminNotLocked:         "the desk is neither locked nor without its brake",
	leaddaemon.AdminPairingOpen:       "a pairing is already open; run pair --replace to end it",
	leaddaemon.AdminNoPairing:         "no credential waits to be confirmed",
	leaddaemon.AdminPairingChanged:    "the pending credential changed; nothing was confirmed",
	leaddaemon.AdminPairingExpired:    "the pending credential expired; nothing was paired",
	leaddaemon.AdminCredentialInvalid: "the credential needs a valid passkey registration",
	leaddaemon.AdminOwnerRecovery:     "owner recovery needed; root cannot pair a replacement",
	leaddaemon.AdminKeysUnavailable:   "the list of seat keys cannot be used",
	leaddaemon.AdminKeysFull:          "the list of seat keys is full",
	leaddaemon.AdminSeatConfirmNeeded: "a seat credential is already paired. Run admin pair --add and confirm at the seat with an existing key.",
	leaddaemon.AdminNotEnrolled:       "no seat credential has been enrolled. Run admin pair without --add to pair the first one.",
	leaddaemon.AdminFailed:            "the daemon failed; its log says more",
}

// adminCmd is ataniqd admin.
func (a *app) adminCmd(args []string) int {
	if tags := managedRefusingTags(); len(tags) > 0 {
		fmt.Fprintf(a.stderr, "ataniqd admin: a build with the tag %s never runs managed; nothing was read\n", strings.Join(tags, " and "))
		return leaddaemon.ExitUsage
	}
	if rc, handled := a.devAdmin(args); handled {
		return rc
	}
	req, code := a.adminParse(args)
	if code >= 0 {
		return code
	}
	origin := ""
	c, code := a.adminClientFor("ataniqd admin", req.config, func(cfg managedConfig) int {
		if cfg.SeatGate != nil {
			origin = cfg.SeatGate.Origin
		}
		if req.verb == "pair" && origin == "" {
			fmt.Fprintln(a.stderr, "ataniqd admin: pairing origin not configured")
			return leaddaemon.ExitConfig
		}
		return -1
	})
	if code >= 0 {
		return code
	}
	switch req.verb {
	case "list":
		return c.list()
	case "open":
		return c.open(req)
	case "pair":
		return c.pair(req, origin)
	}
	return c.desk(req)
}

// adminClientFor is the setup every command of the admin socket shares, after
// its command line is parsed: root only (before anything is read), the managed
// configuration (config, or the build's own path), check (when not nil, run
// right after the configuration is read: a code of 0 or more ends the command
// there), the instance, the socket's path and its rule. name is the command's
// own name in its messages. It returns the client, with the code -1, or the
// code to end with, having said why.
func (a *app) adminClientFor(name, config string, check func(managedConfig) int) (adminClient, int) {
	if a.effectiveUID()() != 0 {
		fmt.Fprintln(a.stderr, name+": run as root (sudo); nothing was read")
		return adminClient{}, leaddaemon.ExitConfig
	}
	path := config
	if path == "" {
		path = hostlayout.Current().ManagedConfig
	}
	cfg, err := a.managedConfigReader()(path)
	if err != nil {
		fmt.Fprintf(a.stderr, "%s: no managed configuration (%s); the admin socket exists only on a managed host\n", name, leaddaemon.SafeText(err.Error()))
		return adminClient{}, leaddaemon.ExitConfig
	}
	if check != nil {
		if code := check(cfg); code >= 0 {
			return adminClient{}, code
		}
	}
	authority := cfg.Instance.Authority
	if len(authority) < 16 {
		fmt.Fprintln(a.stderr, name+": the managed configuration names no instance")
		return adminClient{}, leaddaemon.ExitConfig
	}
	sock, err := hostlayout.Current().AdminSocket(authority[:16])
	if err != nil {
		fmt.Fprintf(a.stderr, "%s: the admin socket is refused: %s\n", name, leaddaemon.SafeText(err.Error()))
		return adminClient{}, leaddaemon.ExitConfig
	}
	if err := adminCheckPath(sock); err != nil {
		// No socket at the path is a daemon that serves none, as a refused
		// connection is; a path that is there but not root's is refused.
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(a.stderr, name+": "+adminNoSocket)
			return adminClient{}, leaddaemon.ExitNoDaemon
		}
		fmt.Fprintf(a.stderr, "%s: the admin socket is refused: %s\n", name, leaddaemon.SafeText(err.Error()))
		return adminClient{}, leaddaemon.ExitConfig
	}
	return adminClient{a: a, name: name, sock: sock, uid: cfg.DaemonUID, stateDir: cfg.StateDir}, -1
}

// adminRequest is a parsed admin command line.
type adminRequest struct {
	verb    string // list, open, pair, unlock or brake-off
	config  string
	conn    string
	leads   []string
	minutes int
	ops     []string
	reason  string
	replace bool
	add     bool
	desk    string
}

// adminUsageExit prints the usage and returns the usage code. It prints
// usageText, as every other command of the daemon does, so the dev launch
// build's refused admin command names that build's own admin commands.
func (a *app) adminUsageExit(format string, args ...any) (adminRequest, int) {
	if format != "" {
		fmt.Fprintf(a.stderr, "ataniqd admin: "+format+"\n", args...)
	}
	fmt.Fprint(a.stderr, usageText())
	return adminRequest{}, leaddaemon.ExitUsage
}

// adminParse reads the command line. It returns -1 to go on, or the code to
// end with; it reads nothing but its arguments.
func (a *app) adminParse(args []string) (adminRequest, int) {
	var req adminRequest
	var rest []string
	switch {
	case len(args) >= 2 && args[0] == "break-glass" && args[1] == "list":
		req.verb, rest = "list", args[2:]
	case len(args) >= 2 && args[0] == "break-glass" && args[1] == "open":
		req.verb, rest = "open", args[2:]
	case len(args) >= 1 && args[0] == "pair":
		req.verb, rest = "pair", args[1:]
	case len(args) >= 2 && args[0] == "desk" && (args[1] == "unlock" || args[1] == "brake-off"):
		req.verb, rest = args[1], args[2:]
	default:
		return a.adminUsageExit("")
	}
	fs := flag.NewFlagSet("ataniqd admin", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&req.config, "config", "", "managed configuration")
	var minutes, ops string
	var reasonSet bool
	switch req.verb {
	case "open":
		fs.StringVar(&req.conn, "conn", "", "connection")
		fs.Func("lead", "lead", func(s string) error { req.leads = append(req.leads, s); return nil })
		fs.StringVar(&minutes, "minutes", "", "minutes")
		fs.StringVar(&ops, "ops", "", "operations")
		fs.Func("reason", "reason", func(s string) error { req.reason, reasonSet = s, true; return nil })
	case "pair":
		fs.BoolVar(&req.replace, "replace", false, "replace an open pairing")
		fs.BoolVar(&req.add, "add", false, "ask the seat to approve another credential")
	case "unlock", "brake-off":
		fs.StringVar(&req.desk, "desk", "", "desk account")
	}
	if err := fs.Parse(rest); err != nil {
		return a.adminUsageExit("%s", leaddaemon.SafeText(err.Error()))
	}
	if fs.NArg() != 0 {
		return a.adminUsageExit("unexpected argument %q", leaddaemon.SafeText(fs.Arg(0)))
	}
	if req.config != "" && !managedConfigPath(req.config) {
		return a.adminUsageExit("--config is not a clean absolute path")
	}
	switch req.verb {
	case "open":
		for _, op := range strings.Split(ops, ",") {
			if op == "start" {
				fmt.Fprintln(a.stderr, "ataniqd admin: break-glass never starts a lead")
				return adminRequest{}, leaddaemon.ExitUsage
			}
		}
		if ops == "" {
			return a.adminUsageExit("--ops is required")
		}
		words := strings.Split(ops, ",")
		if slices.Contains(words, "send") || slices.Contains(words, "interrupt") {
			return a.adminUsageExit("--ops takes only stop: break-glass never sends to a lead or interrupts one")
		}
		if ops != "stop" {
			return a.adminUsageExit("--ops takes only stop")
		}
		req.ops = []string{ops}
		n, ok := adminMinutes(minutes)
		if !ok {
			return a.adminUsageExit("--minutes is a whole number from 1 to 30, written without a sign or a leading zero")
		}
		req.minutes = n
		if len(req.conn) != 16 || strings.Trim(req.conn, "0123456789abcdef") != "" {
			return a.adminUsageExit("--conn is the 16 hex digits break-glass list shows")
		}
		if len(req.leads) == 0 {
			return a.adminUsageExit("--lead is required")
		}
		if reasonSet && !controljournal.ValidRootReason(req.reason) {
			return a.adminUsageExit("--reason is 1 to 256 printable characters without quotes, backslashes, <, > or &, and no space at either end")
		}
	case "unlock", "brake-off":
		if req.desk == "" {
			return a.adminUsageExit("--desk is required")
		}
	}
	return req, -1
}

// adminMinutes reads --minutes: a canonical decimal from 1 to 30.
func adminMinutes(s string) (int, bool) {
	if s == "" || len(s) > 2 || s[0] == '0' || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 30 {
		return 0, false
	}
	return n, true
}

// adminClient makes the calls of one command. name is the command's name in
// its messages: ataniqd admin, or the dev launch build's own.
type adminClient struct {
	a        *app
	name     string
	sock     string
	uid      uint32
	stateDir string
}

// call dials the socket and makes one call. It returns -1 when the call
// answered, or the code to end with, having said why.
func (c adminClient) call(op leaddaemon.AdminOp, params, result any) int {
	ctx, cancel := context.WithTimeout(context.Background(), adminCallTimeout)
	defer cancel()
	conn, err := adminDial(ctx, c.sock)
	if err != nil {
		fmt.Fprintln(c.a.stderr, c.name+": "+adminNoSocket)
		return leaddaemon.ExitNoDaemon
	}
	defer conn.Close()
	err = leaddaemon.AdminCall(ctx, conn, op, params, result, adminReadHello, c.uid)
	var refused *leaddaemon.AdminRefusedError
	switch {
	case err == nil:
		return -1
	case errors.As(err, &refused):
		fmt.Fprintf(c.a.stderr, "%s: refused: %s\n", c.name, refused.Word)
		if refused.CredentialUncertain {
			fmt.Fprintln(c.a.stderr, leaddaemon.FirstCredentialRecovery)
		} else if op == leaddaemon.AdminPairConfirm && refused.Word == leaddaemon.AdminOwnerRecovery {
			fmt.Fprintln(c.a.stderr, leaddaemon.PairOwnerRecovery)
		} else if why, ok := adminWhy(refused.Word); ok {
			fmt.Fprintln(c.a.stderr, why)
		}
		return exitAdminRefused
	case errors.Is(err, leaddaemon.ErrAdminProtocol):
		fmt.Fprintf(c.a.stderr, "%s: protocol error: %s\n", c.name, leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitProtocol
	}
	fmt.Fprintf(c.a.stderr, "%s: %s\n", c.name, leaddaemon.SafeText(err.Error()))
	return leaddaemon.ExitFailure
}

// adminWhy is the fixed explanation of a refusal word: the admin socket's own,
// or the dev launch build's (an empty one in every other build).
func adminWhy(word string) (string, bool) {
	if why, ok := adminExplain[word]; ok {
		return why, true
	}
	return "", false
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// list is admin break-glass list.
func (c adminClient) list() int {
	var l leaddaemon.AdminList
	if code := c.call(leaddaemon.AdminBreakGlassList, leaddaemon.AdminEmpty{}, &l); code >= 0 {
		return code
	}
	w := c.a.stdout
	if len(l.Conns) == 0 {
		fmt.Fprintln(w, "no live desk control connection")
	}
	for _, conn := range l.Conns {
		fmt.Fprintf(w, "conn %s\n", leaddaemon.SafeText(conn.Conn))
		fmt.Fprintf(w, "  account: %s\n", leaddaemon.SafeText(conn.Account))
		fmt.Fprintf(w, "  principal: %s\n", leaddaemon.SafeText(conn.Principal))
		fmt.Fprintf(w, "  opened: %s\n", leaddaemon.SafeText(conn.OpenedAt))
		fmt.Fprintf(w, "  window: %s\n", yesNo(conn.Window))
		fmt.Fprintf(w, "  break-glass: %s\n", yesNo(conn.BreakGlass))
		fmt.Fprintf(w, "  pending: %s\n", yesNo(conn.Pending))
		fmt.Fprintf(w, "  locked: %s\n", yesNo(conn.Locked))
		for _, t := range conn.Targets {
			fmt.Fprintf(w, "  lead %s at %s\n", leaddaemon.SafeText(t.Target), leaddaemon.SafeText(t.Launch))
		}
	}
	if l.SeatUp {
		fmt.Fprintln(w, "seat: up")
	} else {
		fmt.Fprintln(w, "seat: away")
	}
	return leaddaemon.ExitOK
}

// open is admin break-glass open.
func (c adminClient) open(req adminRequest) int {
	var out leaddaemon.AdminOpened
	params := leaddaemon.AdminOpenParams{Conn: req.conn, Targets: req.leads, Ops: req.ops, Minutes: req.minutes, Reason: req.reason}
	if code := c.call(leaddaemon.AdminBreakGlassOpen, params, &out); code >= 0 {
		return code
	}
	w := c.a.stdout
	fmt.Fprintf(w, "principal: %s\n", leaddaemon.SafeText(out.Principal))
	fmt.Fprintf(w, "account: %s\n", leaddaemon.SafeText(out.Account))
	fmt.Fprintf(w, "conn: %s\n", leaddaemon.SafeText(out.Conn))
	fmt.Fprintf(w, "conn_hash: %s\n", leaddaemon.SafeText(out.ConnHash))
	fmt.Fprintf(w, "window_epoch: %d\n", uint64(out.WindowEpoch))
	for _, t := range out.Targets {
		fmt.Fprintf(w, "lead: %s at %s\n", leaddaemon.SafeText(t.Target), leaddaemon.SafeText(t.Launch))
	}
	fmt.Fprintf(w, "ops: %s\n", leaddaemon.SafeText(strings.Join(out.Ops, ",")))
	fmt.Fprintf(w, "opened_at: %s\n", leaddaemon.SafeText(out.OpenedAt))
	fmt.Fprintf(w, "closes_at: %s\n", leaddaemon.SafeText(out.ClosesAt))
	if out.Reason == "" {
		fmt.Fprintln(w, "reason: (none)")
	} else {
		fmt.Fprintf(w, "reason: %s\n", leaddaemon.SafeText(out.Reason))
	}
	fmt.Fprintf(w, "seat_up: %s\n", yesNo(out.SeatUp))
	if out.NoticeQueued {
		fmt.Fprintln(w, "notice queued for the seat")
	}
	return leaddaemon.ExitOK
}

// desk is admin desk unlock and admin desk brake-off.
func (c adminClient) desk(req adminRequest) int {
	op, done := leaddaemon.AdminDeskUnlock, "unlocked"
	if req.verb == "brake-off" {
		op, done = leaddaemon.AdminDeskBrakeOff, "brake off for"
	}
	if code := c.call(op, leaddaemon.AdminDeskParams{Account: req.desk}, &leaddaemon.AdminEmpty{}); code >= 0 {
		return code
	}
	fmt.Fprintf(c.a.stdout, "%s %s\n", done, leaddaemon.SafeText(req.desk))
	return leaddaemon.ExitOK
}

// adminWordsOK reports whether words are eight short lower-case words.
func adminWordsOK(words []string) bool {
	if len(words) != 8 {
		return false
	}
	for _, w := range words {
		if len(w) < 1 || len(w) > 16 || strings.Trim(w, "abcdefghijklmnopqrstuvwxyz") != "" {
			return false
		}
	}
	return true
}

// pair is admin pair: the code as a QR drawing and nothing else, then the
// pairing's status every two seconds, and root's yes or no on the words.
func (c adminClient) pair(req adminRequest, origin string) int {
	var code leaddaemon.AdminPairCodeResult
	params := leaddaemon.AdminPairCodeParams{Replace: req.replace, Add: req.add}
	if rc := c.call(leaddaemon.AdminPairCode, params, &code); rc >= 0 {
		return rc
	}
	lines, err := adminDrawQR(origin + "/pair/#" + code.Code)
	code.Code = ""
	if err != nil {
		fmt.Fprintln(c.a.stderr, "ataniqd admin: the pairing address does not fit a QR code; nothing was paired")
		return leaddaemon.ExitFailure
	}
	w := c.a.stdout
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	// The status is read until the code is used or ends; a daemon that says
	// waiting past the code's end is not waited for.
	limit := adminNow().Add(11 * time.Minute)
	if at, err := time.Parse(time.RFC3339, code.ExpiresAt); err == nil {
		fmt.Fprintf(w, "the code expires at %s UTC\n", at.UTC().Format("15:04:05"))
		limit = at.Add(30 * time.Second)
	}
	fmt.Fprintln(w, "Scan the code with the phone and make the passkey there.")
	var st leaddaemon.AdminPairState
	for {
		if rc := c.call(leaddaemon.AdminPairStatus, leaddaemon.AdminEmpty{}, &st); rc >= 0 {
			return rc
		}
		if st.Phase != leaddaemon.AdminPhaseWaiting || !adminNow().Before(limit) {
			break
		}
		adminSleep(adminPollEvery)
	}
	if st.Phase != leaddaemon.AdminPhasePending {
		fmt.Fprintln(c.a.stderr, "ataniqd admin: the code expired; nothing was paired")
		return leaddaemon.ExitFailure
	}
	if !adminWordsOK(st.Words) {
		fmt.Fprintln(c.a.stderr, "ataniqd admin: the pending credential's words cannot be shown; nothing was confirmed")
		return leaddaemon.ExitFailure
	}
	for i, word := range st.Words {
		fmt.Fprintf(w, "%d. %s\n", i+1, word)
	}
	if st.Kind != "" {
		claim := "Claimed, not proven: " + leaddaemon.SafeText(st.Kind)
		if st.BackupState {
			claim += ", synced"
		}
		fmt.Fprintln(w, claim)
		guid := leaddaemon.SafeText(st.AAGUID)
		if guid == "" {
			guid = "(none)"
		}
		fmt.Fprintf(w, "AAGUID: %s\nbackup eligible: %s\nbacked up: %s\n", guid, yesNo(st.BackupEligible), yesNo(st.BackupState))
	}
	fmt.Fprintln(w, "Type yes if every word matches the phone, no to reject:")
	line, err := bufio.NewReader(adminInput).ReadString('\n')
	if err != nil {
		line = ""
	}
	switch strings.TrimSuffix(line, "\n") {
	case "yes":
		var paired leaddaemon.AdminPaired
		if rc := c.call(leaddaemon.AdminPairConfirm, leaddaemon.AdminPendingParams{PendingID: st.PendingID}, &paired); rc >= 0 {
			return rc
		}
		if req.add || paired.Card != "" {
			return c.waitKeyAdd(paired)
		}
		fmt.Fprintf(w, "paired: %s\n", leaddaemon.SafeText(paired.ID))
		fmt.Fprintf(w, "words: %s\n", leaddaemon.SafeText(paired.Words))
		return leaddaemon.ExitOK
	case "no":
		if rc := c.call(leaddaemon.AdminPairReject, leaddaemon.AdminPendingParams{PendingID: st.PendingID}, &leaddaemon.AdminEmpty{}); rc >= 0 {
			return rc
		}
		fmt.Fprintln(c.a.stderr, "ataniqd admin: rejected")
		return leaddaemon.ExitFailure
	}
	fmt.Fprintln(c.a.stderr, "ataniqd admin: nothing confirmed; the credential stays pending until it expires")
	return leaddaemon.ExitFailure
}

// pair.status reports a card while it waits or decides. Its disappearance
// alone says nothing about approval, and a replacement can start another
// pairing. Only the journal can identify the outcome of this particular card.
func (c adminClient) waitKeyAdd(p leaddaemon.AdminPaired) int {
	if p.Card == "" || p.Code == "" {
		fmt.Fprintln(c.a.stderr, "ataniqd admin: missing key-add card or short code. Pairing outcome unknown.")
		return leaddaemon.ExitProtocol
	}
	w := c.a.stdout
	fmt.Fprintf(w, "key-add card: %s\nCompare the code and all eight words at the seat before approving.\n", leaddaemon.SafeText(p.Code))
	limit := adminNow().Add(5*time.Minute + 30*time.Second)
	for {
		var st leaddaemon.AdminPairState
		if rc := c.call(leaddaemon.AdminPairStatus, leaddaemon.AdminEmpty{}, &st); rc >= 0 {
			fmt.Fprintln(c.a.stderr, "ataniqd admin: key-add outcome unknown. Check the seat's key list before trying again.")
			return rc
		}
		if st.Phase != leaddaemon.AdminPhaseCard || !adminNow().Before(limit) {
			break
		}
		adminSleep(adminPollEvery)
	}
	end, err := keyAddOutcome(c.stateDir, c.uid, p)
	if err != nil {
		fmt.Fprintf(c.a.stderr, "ataniqd admin: key-add outcome uncertain (%s). Check the seat's key list before trying again.\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitFailure
	}
	fmt.Fprintf(w, "key-add: %s\n", end)
	if end != "applied" {
		return leaddaemon.ExitFailure
	}
	fmt.Fprintf(w, "paired: %s\nwords: %s\nkind: %s\n", leaddaemon.SafeText(p.ID), leaddaemon.SafeText(p.Words), leaddaemon.SafeText(p.Kind))
	return leaddaemon.ExitOK
}
