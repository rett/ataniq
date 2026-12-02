// The five bodies, the rules every body obeys, and the one encoder and
// decoder. The encoder writes the struct fields in declaration order, so the
// order of the fields below is the canonical order of the members.

package startwire

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// Body is the body of one frame: [Hello], [Start], [Ready], [LaunchOrder] or
// [End]. The set is closed; this package has the only implementations.
type Body interface {
	// Kind is the kind byte of the frame the body travels in.
	Kind() Kind
	// normalize returns the body with every empty list as an empty list, not
	// nil, so that it is written as [] and never as null.
	normalize() Body
	// check applies the rules of the body: one function for the encoder and
	// the decoder both.
	check() *Error
}

// Hello is the first frame, starter to holder. The stem is the last element
// of the starter's hook folder; the holder judges it, this package bounds it.
type Hello struct {
	V    int    `json:"v"`
	Stem string `json:"stem"`
}

// Launch is the launch tuple as it is on the wire: plain values, no parent
// (stage 1 has lead roles only). The consumer converts it and classifies the
// role; this package only bounds them.
type Launch struct {
	Authority   string `json:"authority"`
	Incarnation string `json:"incarnation"`
	Role        string `json:"role"`
	RoleEpoch   uint64 `json:"role_epoch"`
	Intent      string `json:"intent"`
}

// FileID is a device and an inode: the gate's own file, and the identities of
// the holder's folders and their ancestors. The consumer converts it.
type FileID struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}

// Canary is the holder's three canary values. TCP2 may be empty.
type Canary struct {
	TCP      string `json:"tcp"`
	TCP2     string `json:"tcp2"`
	Abstract string `json:"abstract"`
}

// HolderFacts is what the holder tells the starter of itself. Paths are the
// holder's own folders: the starter writes them into the spec as folders that
// must not exist inside the sandbox, and never opens them.
type HolderFacts struct {
	Paths      []string `json:"paths"`
	Identities []FileID `json:"identities"`
	Canary     Canary   `json:"canary"`
}

// PlanRef names a plan by the plan's digest (the profile digest) and the
// digest of the argument vector the starter built.
type PlanRef struct {
	Digest     string `json:"digest"`
	ArgvSHA256 string `json:"argv_sha256"`
}

// Start is the second frame, holder to starter.
type Start struct {
	V            int         `json:"v"`
	Launch       Launch      `json:"launch"`
	InputsSHA256 string      `json:"inputs_sha256"`
	Gate         FileID      `json:"gate"`
	HolderFacts  HolderFacts `json:"holder_facts"`
	Plan         PlanRef     `json:"plan"`
}

// Walk is the start walk as it is on the wire: whether it ran to its end, and
// how many problems it found. That the previous instance stopped is never the
// starter's word, and the walk's first path and detail do not cross.
type Walk struct {
	Made     bool `json:"made"`
	Problems int  `json:"problems"`
}

// Step is one step of the starter's sequence: its name, and its status (ok,
// failed or skipped).
type Step struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Versions is one line for each tool the starter ran a version of.
type Versions struct {
	Pasta string `json:"pasta"`
	Bwrap string `json:"bwrap"`
}

// Ready is the third frame, starter to holder: the plan the starter
// recomputed, the encoded spec, and what it found.
type Ready struct {
	V        int      `json:"v"`
	Plan     PlanRef  `json:"plan"`
	Spec     []byte   `json:"spec"`
	Walk     Walk     `json:"walk"`
	LockHeld bool     `json:"lock_held"`
	Steps    []Step   `json:"steps"`
	Versions Versions `json:"versions"`
	Notes    []string `json:"notes"`
}

// LaunchOrder is the body of the frame of kind [KindLaunch], holder to
// starter: the plan digest the holder compared and accepted.
type LaunchOrder struct {
	V          int    `json:"v"`
	PlanDigest string `json:"plan_digest"`
}

// Exit says how the child ended: How is "exited" with its status in Code, or
// "signaled" with the signal in Signal. The member that does not apply is 0.
type Exit struct {
	How    string `json:"how"`
	Code   int    `json:"code"`
	Signal int    `json:"signal"`
}

// Values of Exit.How.
const (
	HowExited   = "exited"
	HowSignaled = "signaled"
)

// End is the last frame, starter to holder. Step is empty or the name of the
// step that failed. Exit is nil when no child ran, and is then left out; the
// code "exited" requires it.
type End struct {
	V      int    `json:"v"`
	Code   string `json:"code"`
	Step   string `json:"step"`
	Detail string `json:"detail"`
	Exit   *Exit  `json:"exit,omitempty"`
}

func (Hello) Kind() Kind       { return KindHello }
func (Start) Kind() Kind       { return KindStart }
func (Ready) Kind() Kind       { return KindReady }
func (LaunchOrder) Kind() Kind { return KindLaunch }
func (End) Kind() Kind         { return KindEnd }

func (b Hello) normalize() Body       { return b }
func (b LaunchOrder) normalize() Body { return b }
func (b End) normalize() Body         { return b }

// orEmpty is s, or an empty list in place of nil.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (b Start) normalize() Body {
	b.HolderFacts.Paths, b.HolderFacts.Identities = orEmpty(b.HolderFacts.Paths), orEmpty(b.HolderFacts.Identities)
	return b
}

func (b Ready) normalize() Body {
	b.Steps, b.Notes = orEmpty(b.Steps), orEmpty(b.Notes)
	return b
}

// The bounds of the members, chosen so that a body with every member at its
// maximum, every string of escaped characters, fits the bound of its kind.
const (
	maxStem, maxRole       = 64, 133
	maxPaths, maxPathBytes = 8, 512
	maxIdentities          = 64
	maxTCP, maxAbstract    = 64, 100
	maxProblems            = 1000000
	maxSteps, maxStepName  = 32, 32
	maxVersionLine         = 512
	maxNotes, maxNoteBytes = 16, 512
	maxDetail              = 200
	maxExitCode, maxSignal = 255, 64
)

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func inBytes(s string, lo, hi int) bool { return len(s) >= lo && len(s) <= hi }

func printableIn(s string, lo, hi int) bool { return inBytes(s, lo, hi) && printable(s) }

// charsIn says every byte of s is a lower-case letter or a digit, or one of
// the extra bytes.
func charsIn(s, extra string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && strings.IndexByte(extra, c) < 0 {
			return false
		}
	}
	return true
}

// isName is the form of a stem and of a step name: 1 to max bytes of a-z, 0-9
// and hyphen.
func isName(s string, max int) bool { return inBytes(s, 1, max) && charsIn(s, "-") }

// isHex is the form of a digest and of an identifier: exactly n lower-case
// hex digits.
func isHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}

// all says ok holds for every element.
func all[T any](xs []T, ok func(T) bool) bool {
	for _, x := range xs {
		if !ok(x) {
			return false
		}
	}
	return true
}

// rule is nil when ok holds, and a malformed refusal with the reason when not.
func rule(ok bool, reason string) *Error {
	if ok {
		return nil
	}
	return malformed(reason)
}

// first is the first refusal of the list, or nil. Every rule is a pure
// check, so all of them may be computed before the first is picked.
func first(es ...*Error) *Error {
	for _, e := range es {
		if e != nil {
			return e
		}
	}
	return nil
}

func malformed(reason string) *Error { return refuse(CodeStartMalformed, reason) }

func checkV(v int) *Error {
	if v != Version {
		return refuse(CodeStartVersion, "the version member is not 1")
	}
	return nil
}

func (b Hello) check() *Error {
	return first(checkV(b.V), rule(isName(b.Stem, maxStem), "the stem is not 1 to 64 bytes of a-z, 0-9 and hyphen"))
}

func (b LaunchOrder) check() *Error {
	return first(checkV(b.V), rule(isHex(b.PlanDigest, 64), "the plan digest is not 64 lower-case hex digits"))
}

func (b Launch) check() *Error {
	return first(
		rule(isHex(b.Authority, 64), "the authority is not 64 lower-case hex digits"),
		rule(isHex(b.Incarnation, 32), "the incarnation is not 32 lower-case hex digits"),
		rule(inBytes(b.Role, 1, maxRole) && charsIn(b.Role, "-/"), "the role is not 1 to 133 bytes of a-z, 0-9, hyphen and slash"),
		rule(b.RoleEpoch >= 1, "the role epoch is not 1 or more"),
		rule(isHex(b.Intent, 32), "the intent is not 32 lower-case hex digits"))
}

func (b PlanRef) check() *Error {
	return first(
		rule(isHex(b.Digest, 64), "the plan digest is not 64 lower-case hex digits"),
		rule(isHex(b.ArgvSHA256, 64), "the argument vector digest is not 64 lower-case hex digits"))
}

func (b HolderFacts) check() *Error {
	c := b.Canary
	return first(
		rule(len(b.Paths) <= maxPaths, "the holder lists more than 8 folders"),
		rule(all(b.Paths, func(p string) bool { return printableIn(p, 1, maxPathBytes) }),
			"a holder folder is not 1 to 512 bytes of printable ASCII"),
		rule(len(b.Identities) <= maxIdentities, "the holder lists more than 64 identities"),
		rule(printableIn(c.TCP, 1, maxTCP), "the first canary value is not 1 to 64 bytes of printable ASCII"),
		rule(printableIn(c.TCP2, 0, maxTCP), "the second canary value is not 0 to 64 bytes of printable ASCII"),
		rule(printableIn(c.Abstract, 1, maxAbstract), "the abstract canary value is not 1 to 100 bytes of printable ASCII"))
}

func (b Start) check() *Error {
	return first(checkV(b.V), b.Launch.check(),
		rule(isHex(b.InputsSHA256, 64), "the inputs digest is not 64 lower-case hex digits"),
		b.HolderFacts.check(), b.Plan.check())
}

func (b Ready) check() *Error {
	line := func(s string) bool { return printableIn(s, 1, maxVersionLine) }
	return first(checkV(b.V), b.Plan.check(),
		rule(len(b.Spec) >= 1 && len(b.Spec) <= MaxSpecBytes, "the spec is not 1 to 262144 bytes"),
		rule(b.Walk.Problems >= 0 && b.Walk.Problems <= maxProblems, "the walk's problem count is not 0 to 1000000"),
		rule(len(b.Steps) <= maxSteps, "the starter lists more than 32 steps"),
		rule(all(b.Steps, func(s Step) bool { return isName(s.Name, maxStepName) }),
			"a step name is not 1 to 32 bytes of a-z, 0-9 and hyphen"),
		rule(all(b.Steps, func(s Step) bool { return s.Status == "ok" || s.Status == "failed" || s.Status == "skipped" }),
			"a step status is not ok, failed or skipped"),
		rule(line(b.Versions.Pasta) && line(b.Versions.Bwrap), "a version line is not 1 to 512 bytes of printable ASCII"),
		rule(len(b.Notes) <= maxNotes, "the starter sends more than 16 notes"),
		rule(all(b.Notes, func(n string) bool { return printableIn(n, 0, maxNoteBytes) }),
			"a note is not 0 to 512 bytes of printable ASCII"))
}

func (b End) check() *Error {
	if e := first(checkV(b.V),
		rule(ValidCode(b.Code), "the code is not one of the closed list"),
		rule(b.Step == "" || isName(b.Step, maxStepName), "the step is neither empty nor a step name"),
		rule(printableIn(b.Detail, 0, maxDetail), "the detail is not 0 to 200 bytes of printable ASCII")); e != nil {
		return e
	}
	x := b.Exit
	switch {
	case x == nil:
		return rule(b.Code != CodeExited, "the code exited has no exit member")
	case x.How == HowExited:
		return rule(x.Code >= 0 && x.Code <= maxExitCode && x.Signal == 0,
			"an exit that exited has a status outside 0 to 255 or a signal")
	case x.How == HowSignaled:
		return rule(x.Signal >= 1 && x.Signal <= maxSignal && x.Code == 0,
			"an exit that was signaled has a signal outside 1 to 64 or a status")
	}
	return malformed("the exit is neither exited nor signaled")
}

// encode returns the canonical bytes of a body: the members in the order of
// the types, no white space, no trailing newline, and the characters < > and &
// as they are. It does not check the rules.
func encode(b Body) ([]byte, *Error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(b.normalize()); err != nil {
		return nil, malformed("the body cannot be encoded")
	}
	out := buf.Bytes()
	return out[:len(out)-1], nil
}

// peekVersion looks at the member v alone, before the strict decode, so that
// a later version with members this one does not know is a version refusal
// and not a malformed one. It sees that the body is one JSON object, that it
// has exactly one member v (a second is a refusal whatever its value), and
// that v is a whole number.
func peekVersion(data []byte) *Error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return malformed("the body is not a JSON object")
	}
	var raw json.RawMessage
	seen := false
	for dec.More() {
		t, err := dec.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return malformed("the body is not one JSON object")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return malformed("the body is not one JSON object")
		}
		if key == "v" {
			if seen {
				return malformed("the body has the version member twice")
			}
			seen, raw = true, val
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return malformed("the body is not one JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return malformed("the body is not one JSON object")
	}
	if !seen {
		return malformed("the body has no version member")
	}
	v := string(raw)
	if v == "" || (v[0] != '-' && (v[0] < '0' || v[0] > '9')) || strings.ContainsAny(v, ".eE") {
		return malformed("the version member is not a whole number")
	}
	if v != "1" {
		return refuse(CodeStartVersion, "the version member is not 1")
	}
	return nil
}

// strict decodes data into a T and refuses an unknown member and a wrong type.
func strict[T Body](data []byte) (Body, bool) {
	var v T
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

// decode turns the bytes of a body into the value of its kind. It looks at
// the version, decodes strictly, applies the rules and then requires the
// bytes to be equal to what encode writes for the value, which refuses an
// unknown or duplicate member, a name in another case, a null, a missing
// member, an order of members that is not the canonical one, white space, a
// trailing byte, an escape that is not the encoder's and base64 that is not
// the encoder's.
func decode(kind Kind, data []byte) (Body, *Error) {
	if e := peekVersion(data); e != nil {
		return nil, e
	}
	var b Body
	var ok bool
	switch kind {
	case KindHello:
		b, ok = strict[Hello](data)
	case KindStart:
		b, ok = strict[Start](data)
	case KindReady:
		b, ok = strict[Ready](data)
	case KindLaunch:
		b, ok = strict[LaunchOrder](data)
	case KindEnd:
		b, ok = strict[End](data)
	}
	if !ok {
		return nil, malformed("the body does not decode to the members of its kind")
	}
	if e := b.check(); e != nil {
		return nil, e
	}
	canon, e := encode(b)
	if e != nil {
		return nil, e
	}
	if !bytes.Equal(canon, data) {
		return nil, malformed("the body is not the canonical bytes of its value")
	}
	return b, nil
}
