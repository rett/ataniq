package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/client"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
)

// The operator commands: root's commands on the operator socket, and the
// receipts read on the gate socket (internal/renderbroker/client). Each
// prints the broker's answer plainly on standard output, exits 0 when the
// broker did what was asked and 1 on a refusal or a failure, and 2 for a
// wrong use. Local failures go to standard error.
//
// What they print is only the fields named here, each checked against its
// own form first: a kind and a code are ones the specification or the server
// names (client.ShownKind, client.ShownCode), a state one of its values, an
// identifier (an envelope id, an attempt id, a key label) matches the
// identifier grammar of the specification exactly (identifier), and free text
// (a vendor, a plan tier) is shown when it is of that grammar too or, the
// specification giving it none, when it is plain bounded text that the
// credential store would not accept as a key and that holds no address and
// nothing shaped like a credential (shown). A key a faulty broker placed in a
// field is never of these forms. No command prints a record, a URL or a key:
// the broker answers none of the three by the specification, and the
// commands do not trust that alone. The one other provider value is the plain
// job id, which only lookup prints (the owner's decision), through
// client.ShownJobID. Where the operator supplied a value in the record it
// sent (the envelope of a registration, the attempt of a lookup), the command
// prints that value in preference to the broker's.

// operatorCommands are the first words of the commands entry hands to
// operate; every other word goes to run.
var operatorCommands = []string{"key", "operator", "register", "reconcile", "release", "lookup", "receipts"}

// streams are a command's standard input, output and error.
type streams struct {
	stdin          io.Reader
	stdout, stderr io.Writer
}

// cliOptions are the settings a test changes.
type cliOptions struct {
	// timeout bounds one exchange; zero takes the client's default.
	timeout time.Duration
}

// recordKinds are the commands that send a record file unchanged, each the
// request kind of its name.
var recordKinds = map[string]ipc.Kind{
	"operator":  ipc.KindOperator,
	"register":  ipc.KindRegister,
	"reconcile": ipc.KindReconcile,
	"release":   ipc.KindRelease,
	"lookup":    ipc.KindLookup,
}

// operate runs an operator command. It answers 2 for a wrong use, 1 for a
// refusal or a failure and 0 when the broker did what was asked.
func operate(ctx context.Context, args []string, s streams, h host, l hostlayout.Layout, o cliOptions) int {
	logf := func(format string, a ...any) { fmt.Fprintf(s.stderr, "ataniq-render: "+format+"\n", a...) }
	cmd := strings.Join(args[:min(len(args), 2)], " ")
	switch {
	case len(args) == 3 && args[0] == "key" && args[1] == "enter",
		len(args) == 2 && args[0] == "key" && args[1] == "list",
		len(args) == 2 && recordKinds[args[0]] != "":
		if args[0] != "key" {
			cmd = args[0]
		}
		if h.Geteuid() != 0 {
			logf("refused: %s is root's: the operator socket and the broker's state folder admit root alone", cmd)
			return 1
		}
	case len(args) >= 4 && args[0] == "receipts":
		if h.Geteuid() == 0 {
			logf("refused: receipts reads on the gate socket, which never admits root: run it as a gate peer's account")
			return 1
		}
	default:
		fmt.Fprintln(s.stderr, usage)
		return 2
	}
	brokerUID, _, err := h.LookupUser(l.RenderUser)
	if err != nil {
		logf("the broker's account %s: %v", l.RenderUser, err)
		return 1
	}
	if args[0] == "key" && args[1] == "list" {
		if err := listKeys(s.stdout, l.RenderStateDir, brokerUID); err != nil {
			logf("%v", err)
			return 1
		}
		return 0
	}
	cfg := client.Config{Path: filepath.Join(l.RenderOperatorSocketDir, operatorSocketName), Socket: ipc.Operator,
		BrokerUID: brokerUID, Timeout: o.timeout}
	if args[0] == "receipts" {
		cfg = client.Config{Path: filepath.Join(l.RenderSocketDir, gateSocketName), Socket: ipc.Gate,
			BrokerUID: brokerUID, Project: args[1], Role: args[2], Timeout: o.timeout}
		if !rbjson.ValidIdentifier(args[1]) || !rbjson.ValidIdentifier(args[2]) {
			logf("refused: the project and the role are not identifiers ([a-z0-9][a-z0-9-]{0,63})")
			return 1
		}
	}
	c, err := client.New(cfg)
	if err != nil {
		logf("%v", err)
		return 1
	}
	switch args[0] {
	case "key":
		return enterKey(ctx, args[2], s, c, logf)
	case "receipts":
		return readLedger(ctx, args[3:], s.stdout, c, logf)
	}
	kind := recordKinds[args[0]]
	if kind == ipc.KindLookup {
		return lookup(ctx, args[1], s.stdout, c, logf)
	}
	record, err := readArgument(args[1], 2)
	if err != nil {
		logf("%v", err)
		return 1
	}
	a, err := c.SendRecord(ctx, kind, record)
	own := ""
	if kind == ipc.KindRegister {
		own = ownIdentifier(record, "id")
	}
	return report(s.stdout, a, err, own, logf)
}

// readArgument reads the record file named by the command's argument at
// position n (client.ReadRecordFile). Its error names the position, never
// the value given there: what was typed in a file's place may be anything
// pasted there, such as a signed URL.
func readArgument(path string, n int) ([]byte, error) {
	record, err := client.ReadRecordFile(path)
	if err != nil {
		return nil, fmt.Errorf("argument %d: %w", n, err)
	}
	return record, nil
}

// ownIdentifier is the member name of the record the operator sent, when the
// record holds it as an identifier, and "" otherwise (a record that does not
// parse is the broker's to refuse).
func ownIdentifier(record []byte, name string) string {
	obj, err := rbjson.Parse(record)
	if err != nil {
		return ""
	}
	if id, ok := memberString(obj, name); ok && rbjson.ValidIdentifier(id) {
		return id
	}
	return ""
}

// report prints an answer that did what was asked and answers 0, or prints
// the refusal and answers 1: the code of a refusal plainly, and what the
// broker answered of an answer of another kind. own is the envelope the
// operator's record named, or "".
func report(w io.Writer, a rbstate.Answer, err error, own string, logf func(string, ...any)) int {
	var r *client.Refusal
	switch {
	case errors.As(err, &r) && (r.IPC || r.Kind == "error"):
		fmt.Fprintln(w, r.Error())
		return 1
	case errors.As(err, &r):
		printAnswer(w, r.Answer, own)
		fmt.Fprintln(w, "not done: the broker "+r.Error())
		return 1
	case err != nil:
		logf("%v", err)
		return 1
	}
	printAnswer(w, a, own)
	return 0
}

// withheld is what is printed in place of a value that is not of its form
// or not safe to show.
const withheld = "[withheld]"

// printAnswer prints an answer's kind and code, the envelope state, the
// registration an acknowledgement names (of the envelope own, when the
// operator's record named one), the sequences returned and a line for each
// receipt. It never prints a record.
func printAnswer(w io.Writer, a rbstate.Answer, own string) {
	fmt.Fprintln(w, "answer: "+orWithheld(client.ShownKind(a.Kind)))
	if a.Code != nil {
		fmt.Fprintln(w, "code: "+orWithheld(client.ShownCode(string(*a.Code))))
	}
	if a.EnvelopeState != nil {
		fmt.Fprintln(w, "envelope state: "+oneOf(*a.EnvelopeState, envelopeStates))
	}
	if a.Ack != nil {
		fmt.Fprintln(w, "registration: "+registration(a.Ack, own))
	}
	if len(a.Returned) > 0 && len(a.Receipts) == 0 {
		seqs := make([]string, 0, len(a.Returned))
		for _, n := range a.Returned {
			seqs = append(seqs, fmt.Sprint(n))
		}
		fmt.Fprintln(w, "stored receipts: "+strings.Join(seqs, ", "))
	}
	for _, r := range a.Receipts {
		fmt.Fprintln(w, receiptLine(r))
	}
}

// The values of the enumerated members the commands print.
var (
	envelopeStates = []string{"open", "stopped"}
	receiptKinds   = []string{"attempt", "stop", "reconcile", "release"}
	statuses       = []string{"settled", "uncertain", "refused", "unsupported"}
	termsSources   = []string{"owner-declared"}
)

func orWithheld(s string) string {
	if s == "" {
		return withheld
	}
	return s
}

// oneOf is s when it is one of values.
func oneOf(s string, values []string) string {
	if slices.Contains(values, s) {
		return s
	}
	return withheld
}

// identifier is s when it matches the identifier grammar of section 2.5 of
// the specification exactly ([a-z0-9][a-z0-9-]{0,63}), and [withheld]
// otherwise: a key of another shape (mixed case, an underscore, a mark, or
// longer than 64 bytes) is never one.
func identifier(s string) string {
	if rbjson.ValidIdentifier(s) {
		return s
	}
	return withheld
}

var (
	// freeText is the characters free text may hold to be shown.
	freeText = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._,()+-]{0,63}$`)
	// domainLike is a dot between a letter or digit and a letter: a host
	// name.
	domainLike = regexp.MustCompile(`[A-Za-z0-9]\.[A-Za-z]`)
	// alnumRun is a run of letters and digits.
	alnumRun = regexp.MustCompile(`[A-Za-z0-9]+`)
	// datePattern is a date of section 2.5.
	datePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// shown is the free text s (a vendor, a plan tier: the specification gives
// them no grammar) when it is safe to show and [withheld] otherwise. A value
// of the identifier grammar is shown, as an identifier is. Any other value is
// shown only when it is plain, bounded text: not one the credential store
// would accept as a key (validKey: 1 to 4096 visible ASCII characters, so a
// value without a space, "Vendor.io" and "Pro_2" among them); 1 to 64
// letters, digits, spaces and the marks . , ( ) + - _, starting with a
// letter or a digit; no host name (a dot between a letter or digit and a
// letter); and nothing shaped like a credential: six digits or more in all, a
// run of twenty letters and digits or more, or a run of twelve or more that
// mixes letters and digits. A URL always fails the second rule (it holds a
// colon or a slash). The rules are a guard beside the broker's own, which
// answers no URL and no credential.
func shown(s string) string {
	if rbjson.ValidIdentifier(s) {
		return s
	}
	if validKey([]byte(s)) || !freeText.MatchString(s) || strings.HasSuffix(s, " ") || domainLike.MatchString(s) {
		return withheld
	}
	digits := 0
	for _, c := range []byte(s) {
		if c >= '0' && c <= '9' {
			digits++
		}
	}
	if digits >= 6 {
		return withheld
	}
	for _, run := range alnumRun.FindAllString(s, -1) {
		if len(run) >= 20 || (len(run) >= 12 && strings.ContainsAny(run, "0123456789") &&
			strings.IndexFunc(run, func(r rune) bool { return r < '0' || r > '9' }) >= 0) {
			return withheld
		}
	}
	return s
}

// member answers obj's member at the path of names.
func member(obj map[string]any, names ...string) any {
	var v any = obj
	for _, name := range names {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[name]
	}
	return v
}

func memberString(obj map[string]any, names ...string) (string, bool) {
	s, ok := member(obj, names...).(string)
	return s, ok
}

func memberInt(obj map[string]any, names ...string) string {
	if n, ok := member(obj, names...).(int64); ok {
		return fmt.Sprint(n)
	}
	return withheld
}

// registration is the line of a registration acknowledgement: the envelope
// id (the operator's own when its record named one, else the broker's) and
// the ledger head's sequence.
func registration(ack []byte, own string) string {
	obj, err := rbjson.Parse(ack)
	if err != nil {
		return withheld
	}
	id := own
	if id == "" {
		id, _ = memberString(obj, "envelope", "id")
	}
	head := "none"
	if member(obj, "head") != nil {
		head = "sequence " + memberInt(obj, "head", "sequence")
	}
	return "envelope " + identifier(id) + ", ledger head " + head
}

// receiptLine is one line for a receipt: its sequence, kind, attempt,
// status, code, envelope state and cumulative meter. It reads no other
// member: a receipt's terms hold the provider's terms URL.
func receiptLine(raw []byte) string {
	obj, err := rbjson.Parse(raw)
	if err != nil {
		return "receipt: " + withheld
	}
	kind, _ := memberString(obj, "kind")
	parts := []string{oneOf(kind, receiptKinds)}
	if id, ok := memberString(obj, "attempt_id"); ok {
		parts = append(parts, "attempt "+identifier(id))
	}
	if status, ok := memberString(obj, "status"); ok {
		parts = append(parts, oneOf(status, statuses))
	}
	if code, ok := memberString(obj, "code"); ok {
		parts = append(parts, "code "+orWithheld(client.ShownCode(code)))
	}
	state, _ := memberString(obj, "envelope_state")
	parts = append(parts, "envelope "+oneOf(state, envelopeStates),
		"calls "+memberInt(obj, "cumulative", "calls"),
		"reserved "+memberInt(obj, "cumulative", "reserved_open"),
		"settled "+memberInt(obj, "cumulative", "settled"))
	return "receipt " + memberInt(obj, "sequence") + ": " + strings.Join(parts, ", ")
}

// lookup sends a job lookup record and prints the attempt (the one the
// operator's record named), the plain provider job id, the vendor, the key
// label, the owner-declared terms without their URL and the audit sequence.
// A job id that is not plain (client.ShownJobID) is withheld;
// the job reference, the envelope digest and every other field are never
// printed.
func lookup(ctx context.Context, path string, w io.Writer, c *client.Client, logf func(string, ...any)) int {
	record, err := readArgument(path, 2)
	if err != nil {
		logf("%v", err)
		return 1
	}
	j, a, err := c.Lookup(ctx, record)
	var r *client.Refusal
	if err != nil && !errors.As(err, &r) {
		if a.Kind != "" {
			printAnswer(w, a, "")
		}
		logf("%v", err)
		return 1
	}
	if err != nil {
		return report(w, a, err, "", logf)
	}
	printAnswer(w, a, "")
	jobID := "none recorded"
	if j.Recorded {
		jobID = withheld
		if j.JobID != nil {
			jobID = orWithheld(client.ShownJobID(*j.JobID))
		}
	}
	attempt := j.AttemptID
	if own := ownIdentifier(record, "attempt_id"); own != "" {
		attempt = own
	}
	fmt.Fprintln(w, "attempt: "+identifier(attempt))
	fmt.Fprintln(w, "job id: "+jobID)
	fmt.Fprintln(w, "vendor: "+shown(j.Vendor))
	fmt.Fprintln(w, "key label: "+identifier(j.KeyLabel))
	declared := withheld
	if d := string(j.Terms.DeclaredOn); datePattern.MatchString(d) {
		declared = d
	}
	fmt.Fprintln(w, "terms: plan tier "+shown(j.Terms.PlanTier)+", "+oneOf(j.Terms.Source, termsSources)+" on "+declared)
	fmt.Fprintf(w, "audit sequence: %d\n", j.AuditSequence)
	return 0
}

// pageFiles is the PageSigner of the receipts command: each page's request
// is the next file, which must ask from the sequence the broker answered and
// name the first file's envelope. The broker judges the request. A file is
// named by its argument position, never by the value given (readArgument).
type pageFiles struct {
	files    []string
	next     int
	envelope string
}

// firstFile is the argument position of the receipts command's first request
// file: receipts PROJECT ROLE REQUEST...
const firstFile = 4

// errNoRequest is a ledger that goes on past the last request file.
type errNoRequest struct{ from int64 }

func (e errNoRequest) Error() string {
	return fmt.Sprintf("the ledger goes on at sequence %d and no request file is left: the gate signs a render-receipts/1 request from sequence %d", e.from, e.from)
}

func (p *pageFiles) sign(from int64) ([]byte, error) {
	if p.next >= len(p.files) {
		return nil, errNoRequest{from}
	}
	n := firstFile + p.next
	record, err := readArgument(p.files[p.next], n)
	p.next++
	if err != nil {
		return nil, err
	}
	asks, envelope, ok := pageRequest(record)
	switch {
	case !ok:
		return nil, fmt.Errorf("argument %d: the request file is not a render-receipts/1 request", n)
	case asks != from:
		return nil, fmt.Errorf("argument %d: the request file asks from sequence %d, and the ledger goes on at sequence %d", n, asks, from)
	case p.envelope != "" && envelope != p.envelope:
		return nil, fmt.Errorf("argument %d: the request file names another envelope than the first file", n)
	}
	p.envelope = envelope
	return record, nil
}

// pageRequest reads the from_sequence and the envelope id of a
// render-receipts/1 request, without judging it otherwise.
func pageRequest(record []byte) (int64, string, bool) {
	obj, err := rbjson.Parse(record)
	if err != nil {
		return 0, "", false
	}
	format, _ := memberString(obj, "format")
	from, ok := member(obj, "from_sequence").(int64)
	id, idOK := memberString(obj, "envelope", "id")
	if format != "render-receipts/1" || !ok || from < 1 || !idOK || !rbjson.ValidIdentifier(id) {
		return 0, "", false
	}
	return from, id, true
}

// readLedger reads an envelope's receipts on the gate socket from the first
// request file's sequence to the end of the ledger, a page per request file,
// and prints a line for each receipt and the envelope state.
func readLedger(ctx context.Context, files []string, w io.Writer, c *client.Client, logf func(string, ...any)) int {
	first, err := readArgument(files[0], firstFile)
	if err != nil {
		logf("%v", err)
		return 1
	}
	from, _, ok := pageRequest(first)
	if !ok {
		logf("argument %d: the request file is not a render-receipts/1 request", firstFile)
		return 1
	}
	pages := &pageFiles{files: files}
	l, err := c.Ledger(ctx, from, pages.sign)
	for _, r := range l.Receipts {
		fmt.Fprintln(w, receiptLine(r))
	}
	if l.EnvelopeState != nil {
		fmt.Fprintln(w, "envelope state: "+oneOf(*l.EnvelopeState, envelopeStates))
	}
	fmt.Fprintf(w, "receipts: %d from sequence %d\n", len(l.Receipts), from)
	var r *client.Refusal
	switch {
	case errors.As(err, &r):
		fmt.Fprintln(w, r.Error())
		return 1
	case err != nil:
		logf("%v", err)
		return 1
	}
	if left := len(files) - pages.next; left > 0 {
		logf("the ledger ended: %d request files were not sent", left)
	}
	return 0
}
