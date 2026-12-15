package launcher

import (
	"bytes"
	"encoding/hex"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
)

// sectionThreeCodes is the closed list of refusal codes as the design writes it.
var sectionThreeCodes = []string{
	"malformed", "bad-signature", "foreign-log", "foreign-instance", "other-boot", "expired", "name-mismatch", "decision-missing",
	"activation-off", "activation-invalid", "activation-mismatch", "build-mismatch", "trust-root", "unknown-project", "supervisor-refused", "digest-mismatch", "tagged-executable", "dev-residue",
	"layout-mismatch", "name-used", "name-collision", "open-predecessor", "parent-not-live", "not-newest", "workload-sent",
	"holder-not-live", "go-file-present", "folder-exists", "pty-lost", "record-rollback", "not-consumed", "not-sent", "not-observed",
	"invocation-changed", "unbound", "not-loaded", "still-open", "unavailable", "start-lost",
	"partial-signal", "ptrace-scope", "holder-refused",
}

func init() {
	addCase("wire", "StrictBodies", func(t *testing.T) {
		rg := newRig(t)
		line, _ := testRecord(t, recOpts{})
		name := "ataniq-m2-" + strings.Repeat("0", 32) + "-holder.service"
		inv, cg := strings.Repeat("a", 32), "/system.slice/x.service"
		// Each request is the bytes of its canonical form, and round trips.
		reqs := map[byte]brokerwire.Request{
			brokerwire.KindStartHolder:   &brokerwire.StartHolderRequest{Seq: 1, Line: line, HolderSecret: rigSecret, Definition: rigDefinition()},
			brokerwire.KindStartWorkload: &brokerwire.StartRequest{Seq: 2, Line: line},
			brokerwire.KindRetire:        &brokerwire.StartRequest{Seq: 3, Line: line},
			brokerwire.KindInspect:       &brokerwire.NameRequest{Seq: 4, Line: line, Name: name},
			brokerwire.KindObserve:       &brokerwire.NameRequest{Seq: 5, Line: line, Name: name},
			brokerwire.KindFence:         &brokerwire.NameRequest{Seq: 6, Line: line, Name: name},
			brokerwire.KindSignal:        &brokerwire.SignalRequest{Seq: 7, Line: line, Name: name, Signal: "SIGKILL", InvocationID: inv, ControlGroup: cg, ControlGroupID: "1:2:0"},
			brokerwire.KindEmpty:         &brokerwire.EmptyRequest{Seq: 8, Line: line, Name: name, InvocationID: inv, ControlGroup: cg, ControlGroupID: "1:2:0"},
			brokerwire.KindConsumed:      &brokerwire.ConsumedRequest{Seq: 9, Name: name},
		}
		for kind, req := range reqs {
			body, err := frame.Marshal(req, frame.MaxFrame)
			if err != nil {
				t.Fatal(err)
			}
			got, err := brokerwire.DecodeRequest(kind, body)
			if err != nil {
				t.Fatalf("kind %d: %v", kind, err)
			}
			again, err := frame.Marshal(got, frame.MaxFrame)
			if err != nil || !bytes.Equal(again, body) {
				t.Errorf("kind %d does not round trip", kind)
			}
			// Missing, extra, duplicate, non-canonical and truncated bodies.
			s := string(body)
			first := strings.Index(s[1:], `"`) + 1
			member := s[first+1 : first+1+strings.Index(s[first+1:], `"`)]
			bad := map[string]string{
				"unknown member":   strings.Replace(s, `{`, `{"zzz":"1",`, 1),
				"duplicate":        strings.Replace(s, `{`, `{"`+member+`":"1",`, 1),
				"white space":      strings.Replace(s, `":"`, `": "`, 1),
				"trailing byte":    s + " ",
				"not an object":    `[]`,
				"empty":            ``,
				"a number as seq":  strings.Replace(s, `"seq":"`+strconv.Itoa(int(req.RequestSeq()))+`"`, `"seq":`+strconv.Itoa(int(req.RequestSeq())), 1),
				"upper-case names": strings.Replace(s, `"seq"`, `"Seq"`, 1),
			}
			// A member removed.
			if i := strings.Index(s, `"seq":"`); i >= 0 {
				j := i + len(`"seq":"`)
				j += strings.Index(s[j:], `"`) + 1
				rest := s[j:]
				rest = strings.TrimPrefix(rest, ",")
				pre := strings.TrimSuffix(s[:i], ",")
				bad["missing seq"] = pre + rest
			}
			for what, b := range bad {
				if _, err := brokerwire.DecodeRequest(kind, []byte(b)); !errors.Is(err, frame.ErrMalformed) {
					t.Errorf("kind %d, %s: %v", kind, what, err)
				}
				_, ref, err := rg.rawCall(kind, []byte(b))
				if err != nil || ref == nil || ref.Code != brokerwire.CodeMalformed {
					t.Errorf("kind %d, %s: the server answered %+v %v", kind, what, ref, err)
				}
			}
		}
		// An oversize frame is refused, and the connection closed.
		{
			big := bytes.Repeat([]byte{'x'}, frame.MaxFrame+1)
			c1, c2 := net.Pipe()
			done := make(chan struct{})
			go func() {
				rg.srv.ServeConn(t.Context(), c2)
				close(done)
			}()
			go frame.Write(c1, brokerwire.KindStartHolder, big, frame.MaxLarge)
			f, err := brokerwire.ReadFrame(c1, 5*time.Second, 5*time.Second)
			if err != nil {
				t.Fatalf("oversize frame: %v", err)
			}
			if _, ref, err := brokerwire.DecodeReply(f); err != nil || ref == nil || ref.Code != brokerwire.CodeMalformed {
				t.Errorf("oversize frame: %+v %v", ref, err)
			}
			c1.Close()
			<-done
		}
		// Replies round trip byte for byte.
		yes := true
		for _, o := range []brokerwire.OK{
			{Seq: 1},
			{Seq: 2, Empty: &yes},
			{Seq: 3, Consumed: &brokerwire.ConsumedBody{Consumed: true, Sent: true, Closed: "fenced"}},
			{Seq: 4, State: &brokerwire.StateBody{Unit: name, Active: "unknown", Names: []string{}, DropInPaths: []string{}}},
		} {
			var buf bytes.Buffer
			if err := brokerwire.WriteOK(&buf, o); err != nil {
				t.Fatal(err)
			}
			f, err := frame.Read(&buf, frame.MaxFrame)
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := brokerwire.DecodeReply(f)
			if err != nil {
				t.Fatal(err)
			}
			a, _ := frame.Marshal(o, frame.MaxFrame)
			b, _ := frame.Marshal(got, frame.MaxFrame)
			if !bytes.Equal(a, b) || !bytes.Equal(a, f.Body) {
				t.Errorf("reply %d does not round trip: %s != %s", o.Seq, a, b)
			}
			bad := bytes.Replace(f.Body, []byte(`"seq"`), []byte(`"seq2"`), 1)
			if _, _, err := brokerwire.DecodeReply(frame.Frame{Kind: brokerwire.KindOK, Body: bad}); err == nil {
				t.Error("a reply with an unknown member was decoded")
			}
		}
	})

	// A start-workload or retire body with the secret is not a body of its
	// kind: the strict decoder refuses the member as unknown.
	withSecret := func(t *testing.T, line string) []byte {
		t.Helper()
		body, err := frame.Marshal(map[string]any{"seq": "1", "line": line, "holder_secret": rigSecret}, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}

	addCase("wire", "SecretOnWorkloadRefused", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		body := withSecret(t, l.line)
		if _, err := brokerwire.DecodeRequest(brokerwire.KindStartWorkload, body); !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("the decoder took the secret: %v", err)
		}
		before := rg.snap()
		ok, ref, err := rg.rawCall(brokerwire.KindStartWorkload, body)
		if err != nil {
			t.Fatal(err)
		}
		rg.mustRefuse(ok, ref, brokerwire.CodeMalformed)
		if got := rg.snap(); got != before {
			t.Errorf("starts and records %+v, were %+v", got, before)
		}
		// The same line without the member starts the workload.
		rg.mustOK(rg.startWorkload(l.line))
	})

	addCase("wire", "SecretOnRetireRefused", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		for _, n := range []string{l.holder, l.workload} {
			ok, ref := rg.fence(l.line, n)
			if n == l.holder {
				rg.fake.Crash(l.holder)
				ok, ref = rg.fence(l.line, n)
			}
			rg.mustOK(ok, ref)
		}
		body := withSecret(t, l.line)
		if _, err := brokerwire.DecodeRequest(brokerwire.KindRetire, body); !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("the decoder took the secret: %v", err)
		}
		before := rg.snap()
		ok, ref, err := rg.rawCall(brokerwire.KindRetire, body)
		if err != nil {
			t.Fatal(err)
		}
		rg.mustRefuse(ok, ref, brokerwire.CodeMalformed)
		if got := rg.snap(); got != before {
			t.Errorf("starts and records %+v, were %+v", got, before)
		}
		launch, hook := rg.folders(l.rec)
		for _, p := range []string{launch, hook} {
			if _, err := os.Lstat(p); err != nil {
				t.Errorf("a refused retire removed %s: %v", p, err)
			}
		}
		rg.mustOK(rg.retire(l.line))
	})

	// badSecret sends a start-holder body whose secret member is v (absent
	// when v is ""), and holds the refusal to its rules: malformed, before the
	// record or the activation record is read, nothing written, and a detail
	// with no digit of what was sent.
	badSecret := func(t *testing.T, what, v string) {
		t.Helper()
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		base, err := frame.Marshal(map[string]any{"definition": rigDefinition(), "seq": "1", "line": line}, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		body := base
		if v != "" {
			body = bytes.Replace(base, []byte(`,"line":`), []byte(`,"holder_secret":`+v+`,"line":`), 1)
		}
		rg.act.forbid = func() { t.Errorf("%s: the activation record was read", what) }
		before := rg.snap()
		ok, ref, err := rg.rawCall(brokerwire.KindStartHolder, body)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		rg.mustRefuse(ok, ref, brokerwire.CodeMalformed)
		rg.nothingHappened(before, rec)
		sent := strings.Trim(v, `"`)
		if strings.ContainsAny(ref.Detail, "0123456789") || (len(sent) >= 8 && strings.Contains(strings.ToLower(ref.Detail), strings.ToLower(sent[:8]))) {
			t.Errorf("%s: the detail %q holds a digit of what was sent", what, ref.Detail)
		}
	}

	addCase("wire", "MissingSecretRefused", func(t *testing.T) {
		digits := hex.EncodeToString(rigSecret[:])
		for what, v := range map[string]string{
			"no member":  "",
			"null":       `null`,
			"empty":      `""`,
			"63 digits":  `"` + digits[:63] + `"`,
			"upper-case": `"` + strings.ToUpper(digits) + `"`,
		} {
			badSecret(t, what, v)
		}
	})

	addCase("wire", "ZeroSecretRefused", func(t *testing.T) {
		badSecret(t, "64 zeros", `"`+strings.Repeat("0", 64)+`"`)
	})

	addCase("wire", "UnknownKindRefused", func(t *testing.T) {
		rg := newRig(t)
		for _, kind := range []byte{0, 1, 10, 50, 127, 0x80, 0x81, 255} {
			body, _ := frame.Marshal(map[string]any{"seq": "1"}, frame.MaxFrame)
			c1, c2 := net.Pipe()
			done := make(chan struct{})
			go func() {
				rg.srv.ServeConn(t.Context(), c2)
				close(done)
			}()
			if err := frame.Write(c1, kind, body, frame.MaxFrame); err != nil {
				t.Fatal(err)
			}
			f, err := brokerwire.ReadFrame(c1, 5*time.Second, 5*time.Second)
			if err != nil {
				t.Fatalf("kind %d: %v", kind, err)
			}
			_, ref, err := brokerwire.DecodeReply(f)
			if err != nil || ref == nil || ref.Code != brokerwire.CodeMalformed {
				t.Errorf("kind %d: %+v %v", kind, ref, err)
			}
			// The connection is closed: a second read ends.
			c1.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := brokerwire.ReadFrame(c1, 5*time.Second, 5*time.Second); err == nil {
				t.Errorf("kind %d: the connection stayed open", kind)
			}
			<-done
			c1.Close()
		}
		if rg.starts() != 0 || rg.records() != 0 {
			t.Error("units or records")
		}
	})

	addCase("wire", "RefusalCodesClosed", func(t *testing.T) {
		got := brokerwire.Codes()
		if strings.Join(got, ",") != strings.Join(sectionThreeCodes, ",") {
			t.Errorf("the exported list is %v", got)
		}
		for _, c := range sectionThreeCodes {
			if !brokerwire.ValidCode(c) {
				t.Errorf("%s is not valid", c)
			}
		}
		// Every code the server's source can send is a constant of the list: a
		// refusal is made only with a brokerwire.Code constant, never a literal.
		fset := token.NewFileSet()
		files, _ := filepath.Glob("*.go")
		used := map[string]bool{}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				id, ok := call.Fun.(*ast.Ident)
				if !ok || (id.Name != "refuse" && id.Name != "trustRefusal") || len(call.Args) == 0 || id.Name == "trustRefusal" {
					return true
				}
				sel, ok := call.Args[0].(*ast.SelectorExpr)
				if !ok {
					t.Errorf("%s: a refusal with a code that is not a brokerwire constant", fset.Position(call.Pos()))
					return true
				}
				if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "brokerwire" || !strings.HasPrefix(sel.Sel.Name, "Code") {
					t.Errorf("%s: a refusal with a code that is not a brokerwire constant", fset.Position(call.Pos()))
				}
				used[sel.Sel.Name] = true
				return true
			})
		}
		if len(used) == 0 {
			t.Fatal("no refusal was found in the source")
		}
		// The codes the server answered with in these tests are in the list.
		seenMu.Lock()
		var seen []string
		for c := range seenCodes {
			seen = append(seen, c)
		}
		seenMu.Unlock()
		sort.Strings(seen)
		for _, c := range seen {
			if !brokerwire.ValidCode(c) {
				t.Errorf("the server answered with %q", c)
			}
		}
	})
}
