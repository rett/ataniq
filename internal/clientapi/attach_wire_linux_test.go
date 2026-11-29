package clientapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// attachCases are the subtests of TestCF01 for the wire and the ticket
// record, which need no stream.
var attachCases = []struct {
	name string
	run  func(*testing.T)
}{
	{"StrictIssueDecoder", testStrictIssueDecoder},
	{"StrictOpenDecoder", testStrictOpenDecoder},
	{"TicketDigestCoversFields", testTicketDigestCoversFields},
	{"TicketDigestGolden", testTicketDigestGolden},
	{"ConnHashIsDomainSeparated", testConnHashIsDomainSeparated},
}

func sampleTicket() Ticket {
	return Ticket{
		Redemption: strings.Repeat("ab", 16), Principal: Principal{Issuer: "home", ClientID: "owner"},
		Device: "laptop", Session: "s1", EnrollmentRev: 4, PolicyRev: 9, Target: "lead-a",
		Launch: "launch-7-a3f09c", Mode: ModeViewer, Conn: ConnID{9}.Hash(),
		ExpiresAt: time.Date(2026, 11, 28, 10, 0, 30, 0, time.UTC), TokenHash: sha256.Sum256([]byte("token")),
	}
}

func testTicketDigestCoversFields(t *testing.T) {
	tk := sampleTicket()
	mutations := map[string]func(*Ticket){
		"redemption": func(x *Ticket) { x.Redemption = strings.Repeat("0", 32) },
		"issuer":     func(x *Ticket) { x.Principal.Issuer = "other" },
		"client":     func(x *Ticket) { x.Principal.ClientID = "other" },
		"device":     func(x *Ticket) { x.Device = "other" },
		"session":    func(x *Ticket) { x.Session = "other" },
		"enrollment": func(x *Ticket) { x.EnrollmentRev++ },
		"policy":     func(x *Ticket) { x.PolicyRev++ },
		"target":     func(x *Ticket) { x.Target = "other" },
		"launch":     func(x *Ticket) { x.Launch = "other" },
		"mode":       func(x *Ticket) { x.Mode = ModeWriter },
		"conn":       func(x *Ticket) { x.Conn[0] ^= 1 },
		"expiry":     func(x *Ticket) { x.ExpiresAt = x.ExpiresAt.Add(time.Second) },
		"token":      func(x *Ticket) { x.TokenHash[0] ^= 1 },
	}
	base := tk.Digest()
	if tk.Digest() != base {
		t.Fatal("the digest is not stable")
	}
	for name, mutate := range mutations {
		m := tk
		mutate(&m)
		if m.Digest() == base {
			t.Errorf("digest ignores %s", name)
		}
	}
	// Framing: moving bytes between neighbouring fields changes the digest.
	a, b := tk, tk
	a.Device, a.Session = "ab", "c"
	b.Device, b.Session = "a", "bc"
	if a.Digest() == b.Digest() {
		t.Error("the digest does not frame its fields")
	}
	// A log line made with %v shows neither the token hash nor the whole
	// connection hash.
	line := fmt.Sprintf("%v %+v", tk, tk)
	if strings.Contains(line, fmt.Sprintf("%x", tk.Conn)) || strings.Contains(line, fmt.Sprintf("%x", tk.TokenHash)) {
		t.Fatalf("ticket prints private bytes: %s", line)
	}
}

// The golden vectors pin the two hashes that cross a process boundary: a
// change of the connection hash or of the ticket framing is a change of the
// holder's contract, and must be made on purpose. They were computed apart
// from this package: SHA-256 over the domain string "ataniq-desk-conn/1" and
// a NUL and the 16 ID bytes; and SHA-256 over the 8-byte big-endian length
// and the bytes of each field in order (the domain "ataniq-attach-ticket/1",
// redemption, issuer, client ID, device, session, enrollment revision,
// policy revision, target, launch, mode, connection hash, expiry as Unix
// nanoseconds, token hash), a number being the 8 bytes of its big-endian value.
const (
	goldenConnHash     = "2e6d166a18c1d694666420317f914d04babdbb0ae1a389c1beaf36d2faac4097"
	goldenTicketDigest = "0d94bd0b8bd256aabe5d8919f76d5d32ee0384f0f4acd3f94920a703766dd94f"
)

func testTicketDigestGolden(t *testing.T) {
	tk := sampleTicket()
	conn := ConnID{9}.Hash()
	if got := hex.EncodeToString(conn[:]); got != goldenConnHash {
		t.Fatalf("connection hash = %s, want %s", got, goldenConnHash)
	}
	d := tk.Digest()
	if got := hex.EncodeToString(d[:]); got != goldenTicketDigest {
		t.Fatalf("ticket digest = %s, want %s", got, goldenTicketDigest)
	}
	// The digest does not depend on the zone of the expiry.
	tk.ExpiresAt = tk.ExpiresAt.In(time.FixedZone("x", 3600))
	if tk.Digest() != d {
		t.Fatal("the digest depends on the zone of the expiry")
	}
}

func testConnHashIsDomainSeparated(t *testing.T) {
	id := ConnID{1, 2, 3}
	if id.Hash() == (ConnHash{}) || id.Hash() != id.Hash() || id.Hash() == (ConnID{1, 2, 4}).Hash() {
		t.Fatal("the connection hash is not a function of the ID")
	}
	if bare := sha256.Sum256(id[:]); ConnHash(bare) == id.Hash() {
		t.Fatal("the connection hash is a bare SHA-256 of the ID")
	}
	// The vector is the card's hash too: deskcontrol.HashConn is its hex.
	vec := ConnID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	if got := hex.EncodeToString(func() []byte { h := vec.Hash(); return h[:] }()); got != "c65bacfabbcef71d9eafef53c8ddfd9467481329ee1eb08cf36a14bc03ab465b" {
		t.Fatalf("the connection hash of the vector changed: %s", got)
	}
	if len(id.Hash().String()) != 8 {
		t.Fatal("the hash prints more than its short form")
	}
}

func rawObj(s string) json.RawMessage { return json.RawMessage(s) }

func testStrictIssueDecoder(t *testing.T) {
	long := strings.Repeat("l", 257)
	for _, tc := range []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"v":1,"launch":"L1","mode":"viewer"}`, true},
		{"valid writer parses", `{"v":1,"launch":"L1","mode":"writer"}`, true},
		{"empty object", `{}`, false},
		{"no version", `{"launch":"L1","mode":"viewer"}`, false},
		{"version 2", `{"v":2,"launch":"L1","mode":"viewer"}`, false},
		{"version string", `{"v":"1","launch":"L1","mode":"viewer"}`, false},
		{"version float", `{"v":1.0,"launch":"L1","mode":"viewer"}`, false},
		{"version null", `{"v":null,"launch":"L1","mode":"viewer"}`, false},
		{"no launch", `{"v":1,"mode":"viewer"}`, false},
		{"no mode", `{"v":1,"launch":"L1"}`, false},
		{"extra member", `{"v":1,"launch":"L1","mode":"viewer","x":1}`, false},
		{"extra principal", `{"v":1,"launch":"L1","mode":"viewer","principal":{}}`, false},
		{"case variant", `{"v":1,"Launch":"L1","mode":"viewer"}`, false},
		{"duplicate key", `{"v":1,"launch":"L1","launch":"L2","mode":"viewer"}`, false},
		{"launch null", `{"v":1,"launch":null,"mode":"viewer"}`, false},
		{"launch number", `{"v":1,"launch":7,"mode":"viewer"}`, false},
		{"launch empty", `{"v":1,"launch":"","mode":"viewer"}`, false},
		{"launch long", `{"v":1,"launch":"` + long + `","mode":"viewer"}`, false},
		{"launch max", `{"v":1,"launch":"` + long[:256] + `","mode":"viewer"}`, true},
		{"launch space", `{"v":1,"launch":"a b","mode":"viewer"}`, false},
		{"launch edge characters", `{"v":1,"launch":"!~","mode":"viewer"}`, true},
		{"launch del", `{"v":1,"launch":"a\u007fb","mode":"viewer"}`, false},
		{"launch control", `{"v":1,"launch":"a\u0001b","mode":"viewer"}`, false},
		{"launch non-ascii", `{"v":1,"launch":"café","mode":"viewer"}`, false},
		{"launch lone surrogate", `{"v":1,"launch":"\ud800","mode":"viewer"}`, false},
		{"mode unknown", `{"v":1,"launch":"L1","mode":"admin"}`, false},
		{"mode case", `{"v":1,"launch":"L1","mode":"Viewer"}`, false},
		{"array", `[1]`, false},
		{"string", `"x"`, false},
		{"null", `null`, false},
		{"empty", ``, false},
		{"trailing", `{"v":1,"launch":"L1","mode":"viewer"} {}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := DecodeAttachIssue(rawObj(tc.raw))
			if (err == nil) != tc.ok {
				t.Fatalf("DecodeAttachIssue(%s) = %+v, %v; want ok=%v", tc.raw, p, err, tc.ok)
			}
			if err != nil && p != (AttachIssueParams{}) {
				t.Fatalf("a refused decode returned %+v", p)
			}
		})
	}
}

func testStrictOpenDecoder(t *testing.T) {
	red := strings.Repeat("ab", 16)
	tok := strings.Repeat("A", 43)
	obj := func(extra string) string {
		return `{"v":1,"redemption":"` + red + `","token":"` + tok + `","launch":"L1","mode":"viewer"` + extra + `}`
	}
	for _, tc := range []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", obj(""), true},
		{"extra", obj(`,"x":1`), false},
		{"duplicate", obj(`,"token":"` + tok + `"`), false},
		{"upper redemption", strings.Replace(obj(""), red, strings.ToUpper(red), 1), false},
		{"short redemption", strings.Replace(obj(""), red, red[:31], 1), false},
		{"long redemption", strings.Replace(obj(""), red, red+"0", 1), false},
		{"non-hex redemption", strings.Replace(obj(""), red, strings.Repeat("g", 32), 1), false},
		{"short token", strings.Replace(obj(""), tok, tok[:42], 1), false},
		{"long token", strings.Replace(obj(""), tok, tok+"A", 1), false},
		{"padded token", strings.Replace(obj(""), tok, tok[:42]+"=", 1), false},
		{"standard base64 token", strings.Replace(obj(""), tok, tok[:42]+"+", 1), false},
		{"token symbols", strings.Replace(obj(""), tok, strings.Repeat("-_", 21)+"A", 1), true},
		{"launch space", strings.Replace(obj(""), `"L1"`, `"L 1"`, 1), false},
		{"no token", `{"v":1,"redemption":"` + red + `","launch":"L1","mode":"viewer"}`, false},
		{"no redemption", `{"v":1,"token":"` + tok + `","launch":"L1","mode":"viewer"}`, false},
		{"no launch", `{"v":1,"redemption":"` + red + `","token":"` + tok + `","mode":"viewer"}`, false},
		{"no mode", `{"v":1,"redemption":"` + red + `","token":"` + tok + `","launch":"L1"}`, false},
		{"version 0", strings.Replace(obj(""), `"v":1`, `"v":0`, 1), false},
		{"mode empty", strings.Replace(obj(""), `"viewer"`, `""`, 1), false},
		{"token number", strings.Replace(obj(""), `"`+tok+`"`, `7`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := DecodeAttachOpen(rawObj(tc.raw))
			if (err == nil) != tc.ok {
				t.Fatalf("DecodeAttachOpen(%s) = %+v, %v; want ok=%v", tc.raw, p, err, tc.ok)
			}
			if err != nil && p != (AttachOpenParams{}) {
				t.Fatalf("a refused decode returned %+v", p)
			}
		})
	}
}
