// The cases of the package. Every frame a case reads is built here, in
// memory. No case opens a file, a socket or a process.

package startwire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/iotest"
)

const (
	h64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	h32 = "0123456789abcdef0123456789abcdef"
	// a name no refusal may repeat
	marker = "zzmarkerzz"
)

func sampleHello() Hello { return Hello{V: 1, Stem: "stem-a"} }

func sampleStart() Start {
	return Start{
		V:            1,
		Launch:       Launch{Authority: h64, Incarnation: h32, Role: "proj/lead", RoleEpoch: 1, Intent: h32},
		InputsSHA256: h64,
		Gate:         FileID{Dev: 1, Ino: 2},
		HolderFacts: HolderFacts{
			Paths:      []string{"/launch", "/hook"},
			Identities: []FileID{{Dev: 1, Ino: 3}, {Dev: 1, Ino: 4}},
			Canary:     Canary{TCP: "tcp-a", TCP2: "tcp2-a", Abstract: "abstract-a"},
		},
		Plan: PlanRef{Digest: h64, ArgvSHA256: h64},
	}
}

func sampleReady() Ready {
	return Ready{
		V:        1,
		Plan:     PlanRef{Digest: h64, ArgvSHA256: h64},
		Spec:     []byte("spec"),
		Walk:     Walk{Made: true, Problems: 0},
		LockHeld: true,
		Steps:    []Step{{Name: "check-host", Status: "ok"}},
		Versions: Versions{Pasta: "pasta 1", Bwrap: "bwrap 1"},
		Notes:    []string{"note"},
	}
}

func sampleLaunch() LaunchOrder { return LaunchOrder{V: 1, PlanDigest: h64} }

func sampleEnd() End { return End{V: 1, Code: CodeStartPeer, Detail: "no"} }

func sampleExited() End {
	return End{V: 1, Code: CodeExited, Exit: &Exit{How: HowExited, Code: 3}}
}

// The canonical bytes of the samples, written out.
const (
	goldHello  = `{"v":1,"stem":"stem-a"}`
	goldLaunch = `{"v":1,"plan_digest":"` + h64 + `"}`
	goldStart  = `{"v":1,"launch":{"authority":"` + h64 + `","incarnation":"` + h32 +
		`","role":"proj/lead","role_epoch":1,"intent":"` + h32 + `"},"inputs_sha256":"` + h64 +
		`","gate":{"dev":1,"ino":2},"holder_facts":{"paths":["/launch","/hook"],"identities":[{"dev":1,"ino":3},` +
		`{"dev":1,"ino":4}],"canary":{"tcp":"tcp-a","tcp2":"tcp2-a","abstract":"abstract-a"}},"plan":{"digest":"` +
		h64 + `","argv_sha256":"` + h64 + `"}}`
	goldReady = `{"v":1,"plan":{"digest":"` + h64 + `","argv_sha256":"` + h64 + `"},"spec":"c3BlYw==",` +
		`"walk":{"made":true,"problems":0},"lock_held":true,"steps":[{"name":"check-host","status":"ok"}],` +
		`"versions":{"pasta":"pasta 1","bwrap":"bwrap 1"},"notes":["note"]}`
	goldEnd    = `{"v":1,"code":"start-peer","step":"","detail":"no"}`
	goldExited = `{"v":1,"code":"exited","step":"","detail":"","exit":{"how":"exited","code":3,"signal":0}}`
)

// rawFrame is a frame with the length as the test says.
func rawFrame(length uint32, kind byte, body string) []byte {
	b := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(b, length)
	b[4] = kind
	return append(b, body...)
}

// frameOf is a well-formed frame around the body bytes.
func frameOf(kind Kind, body string) []byte {
	return rawFrame(uint32(1+len(body)), byte(kind), body)
}

func mustWrite(t *testing.T, b Body) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, b); err != nil {
		t.Fatalf("Write(%T): %v", b, err)
	}
	return buf.Bytes()
}

// prefixOf says which side reads a kind and which frames come before it.
func prefixOf(kind Kind) (starter bool, before []Body) {
	switch kind {
	case KindStart:
		return true, nil
	case KindLaunch:
		return true, []Body{sampleStart()}
	case KindReady:
		return false, []Body{sampleHello()}
	case KindEnd:
		return false, []Body{sampleHello(), sampleReady()}
	}
	return false, nil
}

// guard is a reader that fails the test when it is read after its data ran
// out, and counts what it gave.
type guard struct {
	t    *testing.T
	data []byte
	n    int
}

func (g *guard) Read(p []byte) (int, error) {
	if len(g.data) == 0 {
		g.t.Errorf("the reader read past the bytes the case gave")
		return 0, io.ErrNoProgress
	}
	n := copy(p, g.data)
	g.data = g.data[n:]
	g.n += n
	return n, nil
}

// readerFor returns the reader of the side that takes kind, placed before
// the kind, over the frames that come before it and then tail.
func readerFor(t *testing.T, kind Kind, tail io.Reader) *Reader {
	t.Helper()
	starter, before := prefixOf(kind)
	return readerAfter(t, starter, tail, before...)
}

// readerAfter returns a reader of a side that has read the frames already.
func readerAfter(t *testing.T, starter bool, tail io.Reader, frames ...Body) *Reader {
	t.Helper()
	var pre bytes.Buffer
	for _, f := range frames {
		pre.Write(mustWrite(t, f))
	}
	in := io.MultiReader(&pre, tail)
	r := NewHolderReader(in)
	if starter {
		r = NewStarterReader(in)
	}
	for _, f := range frames {
		got, err := r.Next()
		if err != nil || !reflect.DeepEqual(got, f) {
			t.Fatalf("the prefix frame %T did not read back: %v", f, err)
		}
	}
	return r
}

// readOne reads the frame bytes at their place in the conversation.
func readOne(t *testing.T, kind Kind, frame []byte) (Body, error) {
	t.Helper()
	return readerFor(t, kind, bytes.NewReader(frame)).Next()
}

// wantRefusal checks that err is a refusal with the code, and that its text
// holds none of the bytes the test put into the frame.
func wantRefusal(t *testing.T, err error, code string, forbidden ...string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || !errors.Is(err, ErrRefused) {
		t.Fatalf("want a refusal %s, got %v", code, err)
	}
	if e.Code != code {
		t.Fatalf("want code %s, got %s (%s)", code, e.Code, e.Reason)
	}
	for _, f := range forbidden {
		if strings.Contains(err.Error(), f) {
			t.Fatalf("the refusal text holds %q: %v", f, err)
		}
	}
}

// once replaces the one place of from in s.
func once(t *testing.T, s, from, to string) string {
	t.Helper()
	if strings.Count(s, from) != 1 {
		t.Fatalf("%q is not once in %q", from, s)
	}
	return strings.Replace(s, from, to, 1)
}

type kindCase struct {
	name   string
	kind   Kind
	body   Body
	golden string
	open   string   // the golden's start, up to and with the first member
	nested []string // the starts of the nested objects, up to and with the open brace
}

func kindCases() []kindCase {
	return []kindCase{
		{"hello", KindHello, sampleHello(), goldHello, `{"v":1,`, nil},
		{"start", KindStart, sampleStart(), goldStart, `{"v":1,`,
			[]string{`"launch":{`, `"gate":{`, `"holder_facts":{`, `"canary":{`, `"plan":{`, `"identities":[{`}},
		{"ready", KindReady, sampleReady(), goldReady, `{"v":1,`,
			[]string{`"plan":{`, `"walk":{`, `"steps":[{`, `"versions":{`}},
		{"launch", KindLaunch, sampleLaunch(), goldLaunch, `{"v":1,`, nil},
		{"end", KindEnd, sampleExited(), goldExited, `{"v":1,`, []string{`"exit":{`}},
	}
}

func TestStartwire(t *testing.T) {
	t.Run("BodyBytesAreCanonical", func(t *testing.T) {
		for _, c := range kindCases() {
			enc, e := encode(c.body)
			if e != nil || string(enc) != c.golden {
				t.Fatalf("%s: encoded %s, %v", c.name, enc, e)
			}
			if back, e := decode(c.kind, []byte(c.golden)); e != nil || !reflect.DeepEqual(back, c.body) {
				t.Fatalf("%s: decoded %#v, %v", c.name, back, e)
			}
		}
	})

	t.Run("RoundTripEveryKind", func(t *testing.T) {
		for i, c := range kindCases() {
			got := mustWrite(t, c.body)
			if want := frameOf(c.kind, c.golden); !bytes.Equal(got, want) {
				t.Fatalf("%s: written\n%s\nwant\n%s", c.name, got, want)
			}
			if n := binary.BigEndian.Uint32(got[:4]); int(n) != 1+len(c.golden) || got[4] != byte(i+1) {
				t.Fatalf("%s: header length %d, kind %d", c.name, n, got[4])
			}
			back, err := readOne(t, c.kind, got)
			if err != nil || !reflect.DeepEqual(back, c.body) {
				t.Fatalf("%s: read back %#v, %v", c.name, back, err)
			}
		}
		// An end without exit, written and read back.
		e := sampleEnd()
		got := mustWrite(t, e)
		if want := frameOf(KindEnd, goldEnd); !bytes.Equal(got, want) {
			t.Fatalf("end without exit: %s", got)
		}
		if back, err := readOne(t, KindEnd, got); err != nil || !reflect.DeepEqual(back, e) {
			t.Fatalf("end without exit read back %#v, %v", back, err)
		}
		// An empty list is written as [], and read back as an empty list.
		s := sampleStart()
		s.HolderFacts.Paths, s.HolderFacts.Identities = nil, nil
		if raw := mustWrite(t, s); !bytes.Contains(raw, []byte(`"paths":[],"identities":[]`)) {
			t.Fatalf("empty lists: %s", raw)
		}
		// One whole conversation, in order, through both readers.
		toHolderR, toHolderW := io.Pipe()
		toStarterR, toStarterW := io.Pipe()
		holder, starter := NewHolderReader(toHolderR), NewStarterReader(toStarterR)
		for _, st := range []struct {
			toHolder bool
			body     Body
		}{{true, sampleHello()}, {false, sampleStart()}, {true, sampleReady()},
			{false, sampleLaunch()}, {true, sampleExited()}} {
			var w io.Writer = toStarterW
			r := starter
			if st.toHolder {
				w, r = toHolderW, holder
			}
			done := make(chan error, 1)
			go func() { done <- Write(w, st.body) }()
			got, err := r.Next()
			if werr := <-done; werr != nil || err != nil || !reflect.DeepEqual(got, st.body) {
				t.Fatalf("conversation at %T: %v %v", st.body, werr, err)
			}
		}
	})

	t.Run("UnknownMemberRefused", func(t *testing.T) {
		for _, c := range kindCases() {
			extra := `"` + marker + `":1,`
			bodies := []string{once(t, c.golden, c.open, c.open+extra)}
			for _, n := range c.nested {
				bodies = append(bodies, once(t, c.golden, n, n+extra))
			}
			for _, b := range bodies {
				_, err := readOne(t, c.kind, frameOf(c.kind, b))
				wantRefusal(t, err, CodeStartMalformed, marker)
			}
		}
		// A name in another case.
		for _, c := range []struct{ from, to string }{{`"v":1`, `"V":1`}, {`"stem"`, `"Stem"`}} {
			_, err := readOne(t, KindHello, frameOf(KindHello, once(t, goldHello, c.from, c.to)))
			wantRefusal(t, err, CodeStartMalformed, "Stem")
		}
	})

	t.Run("DuplicateMemberRefused", func(t *testing.T) {
		for _, c := range []struct {
			kind             Kind
			golden, from, to string
		}{
			{KindHello, goldHello, `"v":1,`, `"v":1,"v":1,`},
			{KindHello, goldHello, `"v":1,`, `"v":1,"v":2,`},
			{KindHello, goldHello, `"stem":"stem-a"`, `"stem":"stem-a","stem":"stem-a"`},
			{KindHello, goldHello, `"stem":"stem-a"`, `"stem":"stem-a","stem":"stem-b"`},
			{KindStart, goldStart, `"gate":{"dev":1,"ino":2}`, `"gate":{"dev":1,"ino":2},"gate":{"dev":1,"ino":2}`},
			{KindStart, goldStart, `"gate":{"dev":1,"ino":2}`, `"gate":{"dev":1,"ino":2,"ino":9}`},
			{KindReady, goldReady, `"made":true`, `"made":true,"made":false`},
			{KindEnd, goldExited, `"how":"exited"`, `"how":"exited","how":"signaled"`},
		} {
			_, err := readOne(t, c.kind, frameOf(c.kind, once(t, c.golden, c.from, c.to)))
			wantRefusal(t, err, CodeStartMalformed)
		}
	})

	t.Run("TrailingBytesRefused", func(t *testing.T) {
		for _, c := range kindCases() {
			for _, tail := range []string{" ", "\n", c.golden, "\x00", `{"v":1}`} {
				_, err := readOne(t, c.kind, frameOf(c.kind, c.golden+tail))
				wantRefusal(t, err, CodeStartMalformed)
			}
			moved := strings.Replace(c.golden, `"v":1,`, ``, 1) // the first member moved to the end
			for _, b := range []string{
				strings.Replace(c.golden, `{"v":1`, `{ "v":1`, 1), strings.Replace(c.golden, `"v":1,`, `"v": 1, `, 1),
				moved[:len(moved)-1] + `,"v":1}`,
			} {
				_, err := readOne(t, c.kind, frameOf(c.kind, b))
				wantRefusal(t, err, CodeStartMalformed)
			}
		}
		for _, c := range []struct {
			kind             Kind
			golden, from, to string
		}{
			{KindHello, goldHello, `"stem":"stem-a"`, `"stem":null`},
			{KindStart, goldStart, `"gate":{"dev":1,"ino":2}`, `"gate":null`},
			{KindStart, goldStart, `"paths":["/launch","/hook"]`, `"paths":null`},
			{KindReady, goldReady, `"notes":["note"]`, `"notes":null`},
			{KindLaunch, goldLaunch, `"plan_digest":"` + h64 + `"`, `"plan_digest":null`},
			{KindEnd, goldExited, `"exit":{"how":"exited","code":3,"signal":0}`, `"exit":null`},
			{KindHello, goldHello, `,"stem":"stem-a"`, ``}, // a missing member
			{KindStart, goldStart, `"gate":{"dev":1,"ino":2}`, `"gate":{"dev":1}`},
			{KindReady, goldReady, `"lock_held":true,`, ``},
			{KindEnd, goldExited, `"step":"",`, ``},
			{KindStart, goldStart, `"gate":{"dev":1,"ino":2}`, `"gate":{"ino":2,"dev":1}`}, // out of order
			{KindEnd, goldExited, `"code":"exited","step":""`, `"step":"","code":"exited"`},
		} {
			_, err := readOne(t, c.kind, frameOf(c.kind, once(t, c.golden, c.from, c.to)))
			wantRefusal(t, err, CodeStartMalformed)
		}
		// A second frame after a valid one is not trailing.
		two := append(frameOf(KindHello, goldHello), frameOf(KindEnd, goldEnd)...)
		r := NewHolderReader(bytes.NewReader(two))
		if _, err := r.Next(); err != nil {
			t.Fatal(err)
		}
		if got, err := r.Next(); err != nil || !reflect.DeepEqual(got, sampleEnd()) {
			t.Fatalf("the second frame: %v %v", got, err)
		}
	})

	t.Run("BadBase64Refused", func(t *testing.T) {
		for _, spec := range []string{
			`"spec":"c3Bl!w=="`, `"spec":"c3BlYw"`, `"spec":"-__-"`, // outside the alphabet, no padding, URL alphabet
			`"spec":"c3Bl\nYw=="`, `"spec":"c3Bl\r\nYw=="`, `"spec":"c3BlYx=="`, // line breaks, loose padding bits
			`"spec":5`, `"spec":""`, `"spec":null`,
		} {
			_, err := readOne(t, KindReady, frameOf(KindReady, once(t, goldReady, `"spec":"c3BlYw=="`, spec)))
			wantRefusal(t, err, CodeStartMalformed)
		}
	})

	t.Run("OversizeRefused", func(t *testing.T) {
		for _, c := range kindCases() {
			for _, n := range []uint32{uint32(Bound(c.kind)) + 1, 0xffffffff} {
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				g := &guard{t: t, data: rawFrame(n, byte(c.kind), "")[:5]}
				_, err := readerFor(t, c.kind, g).Next()
				runtime.ReadMemStats(&after)
				wantRefusal(t, err, CodeStartOversize)
				if grown := after.TotalAlloc - before.TotalAlloc; grown > 1<<20 {
					t.Fatalf("%s: %d bytes allocated for a length of %d", c.name, grown, n)
				}
			}
			// The lengths under the least frame.
			for _, n := range []uint32{0, 1, 2} {
				g := &guard{t: t, data: rawFrame(n, byte(c.kind), "")[:5]}
				_, err := readerFor(t, c.kind, g).Next()
				wantRefusal(t, err, CodeStartMalformed)
			}
		}
		// A value over a count or a length of the rules, by Write and by the reader.
		long := func(n int) string { return strings.Repeat("a", n) }
		ss, rd := func(f func(*Start)) Body { s := sampleStart(); f(&s); return s },
			func(f func(*Ready)) Body { r := sampleReady(); f(&r); return r }
		muts := []Body{
			ss(func(s *Start) { s.HolderFacts.Paths = slices.Repeat([]string{"/a"}, 9) }),
			ss(func(s *Start) { s.HolderFacts.Paths = []string{"/" + long(512)} }),
			ss(func(s *Start) { s.HolderFacts.Paths = []string{""} }),
			ss(func(s *Start) { s.HolderFacts.Paths = []string{"/\u00e9"} }),
			ss(func(s *Start) { s.HolderFacts.Identities = make([]FileID, 65) }),
			ss(func(s *Start) { s.HolderFacts.Canary.TCP = long(65) }), ss(func(s *Start) { s.HolderFacts.Canary.TCP = "" }),
			ss(func(s *Start) { s.HolderFacts.Canary.TCP2 = long(65) }),
			ss(func(s *Start) { s.HolderFacts.Canary.Abstract = long(101) }),
			ss(func(s *Start) { s.HolderFacts.Canary.Abstract = "" }), ss(func(s *Start) { s.Launch.Role = long(134) }),
			ss(func(s *Start) { s.Launch.RoleEpoch = 0 }), ss(func(s *Start) { s.Launch.Authority = h32 }),
			ss(func(s *Start) { s.InputsSHA256 = strings.ToUpper(h64) }),
			rd(func(r *Ready) { r.Steps = slices.Repeat([]Step{{"a", "ok"}}, 33) }),
			rd(func(r *Ready) { r.Steps[0].Name = long(33) }), rd(func(r *Ready) { r.Steps[0].Status = "OK" }),
			rd(func(r *Ready) { r.Notes = make([]string, 17) }), rd(func(r *Ready) { r.Notes = []string{long(513)} }),
			rd(func(r *Ready) { r.Versions.Pasta = long(513) }), rd(func(r *Ready) { r.Versions.Bwrap = "" }),
			rd(func(r *Ready) { r.Walk.Problems = 1000001 }), rd(func(r *Ready) { r.Walk.Problems = -1 }),
			rd(func(r *Ready) { r.Spec = []byte{} }), rd(func(r *Ready) { r.Spec = bytes.Repeat([]byte("a"), MaxSpecBytes+1) }),
			Hello{V: 1, Stem: long(65)}, Hello{V: 1}, Hello{V: 1, Stem: "Stem"},
			End{V: 1, Code: CodeStartPeer, Detail: long(201)}, End{V: 1, Code: CodeStartPeer, Detail: "a\x01"},
			End{V: 1, Code: CodeStartPeer, Detail: "a\x7f"}, End{V: 1, Code: CodeStartPeer, Step: long(33)},
			LaunchOrder{V: 1, PlanDigest: h32},
		}
		for i, m := range muts {
			var out bytes.Buffer
			if err := Write(&out, m); !errors.Is(err, ErrRefused) || out.Len() != 0 {
				t.Fatalf("case %d: Write: %v, %d bytes written", i, err, out.Len())
			}
			enc, e := encode(m)
			if e != nil {
				t.Fatalf("case %d: %v", i, e)
			}
			_, err := readOne(t, m.Kind(), frameOf(m.Kind(), string(enc)))
			wantRefusal(t, err, CodeStartMalformed)
		}
	})

	t.Run("BoundsHoldAFullSpec", func(t *testing.T) {
		for k, want := range map[Kind]int{KindHello: 1024, KindStart: 16384, KindReady: 532480, KindLaunch: 1024, KindEnd: 2048} {
			if Bound(k) != want {
				t.Fatalf("Bound(%d) = %d, want %d", k, Bound(k), want)
			}
		}
		if Bound(KindReady) != 2*MaxSpecBytes+8<<10 || MaxSpecBytes != 262144 || Version != 1 {
			t.Fatal("the bound of ready is not twice the spec plus 8 KiB")
		}
		rep := func(c string, n int) string { return strings.Repeat(c, n) } // a quote and a backslash are escaped
		maxID := FileID{Dev: 1<<64 - 1, Ino: 1<<64 - 1}
		full := Ready{V: 1, Plan: PlanRef{Digest: h64, ArgvSHA256: h64}, Spec: bytes.Repeat([]byte{0xfb}, MaxSpecBytes),
			Walk: Walk{Made: true, Problems: 1000000}, LockHeld: true, Versions: Versions{Pasta: rep(`"`, 512), Bwrap: rep(`\`, 512)},
			Steps: slices.Repeat([]Step{{rep("a", 32), "skipped"}}, 32), Notes: slices.Repeat([]string{rep(`"`, 512)}, 16)}
		fullStart := Start{V: 1, InputsSHA256: h64, Gate: maxID, Plan: PlanRef{Digest: h64, ArgvSHA256: h64},
			Launch: Launch{Authority: h64, Incarnation: h32, Role: rep("a", 133), RoleEpoch: 1<<64 - 1, Intent: h32},
			HolderFacts: HolderFacts{Paths: slices.Repeat([]string{rep(`"`, 512)}, 8), Identities: slices.Repeat([]FileID{maxID}, 64),
				Canary: Canary{TCP: rep(`"`, 64), TCP2: rep(`"`, 64), Abstract: rep(`"`, 100)}}}
		for _, b := range []Body{
			full, fullStart,
			Hello{V: 1, Stem: rep("a", 64)}, LaunchOrder{V: 1, PlanDigest: h64},
			End{V: 1, Code: CodeLaunchFailed, Step: rep("a", 32), Detail: rep(`"`, 200), Exit: &Exit{How: HowSignaled, Signal: 64}},
			End{V: 1, Code: CodeExited, Detail: rep(`\`, 200), Exit: &Exit{How: HowExited, Code: 255}},
		} {
			raw := mustWrite(t, b)
			if n := len(raw) - 4; n > Bound(b.Kind()) {
				t.Fatalf("%T: a length of %d is over %d", b, n, Bound(b.Kind()))
			}
			got, err := readOne(t, b.Kind(), raw)
			if err != nil || !reflect.DeepEqual(got, b) {
				t.Fatalf("%T at its maxima did not read back: %v", b, err)
			}
		}
	})

	t.Run("WrongVersionRefused", func(t *testing.T) {
		for _, c := range kindCases() {
			for _, v := range []string{`0`, `2`, `99999999999999999999`, `-1`} {
				_, err := readOne(t, c.kind, frameOf(c.kind, once(t, c.golden, `"v":1`, `"v":`+v)))
				wantRefusal(t, err, CodeStartVersion)
			}
			for _, v := range []string{`"1"`, `1.5`, `1.0`, `true`, `null`, `[1]`} {
				_, err := readOne(t, c.kind, frameOf(c.kind, once(t, c.golden, `"v":1`, `"v":`+v)))
				wantRefusal(t, err, CodeStartMalformed)
			}
			_, err := readOne(t, c.kind, frameOf(c.kind, once(t, c.golden, `"v":1,`, ``)))
			wantRefusal(t, err, CodeStartMalformed)
			// A later version with a member this one does not know.
			_, err = readOne(t, c.kind, frameOf(c.kind, `{"v":2,"`+marker+`":true}`))
			wantRefusal(t, err, CodeStartVersion, marker)
			// Write refuses the same.
			for _, v := range []int{0, 2} {
				var out bytes.Buffer
				wantRefusal(t, Write(&out, withVersion(c.body, v)), CodeStartVersion)
				if out.Len() != 0 {
					t.Fatal("Write wrote a refused frame")
				}
			}
		}
	})

	t.Run("OutOfOrderRefused", func(t *testing.T) {
		hdr := func(k Kind) []byte { return rawFrame(10, byte(k), "")[:5] }
		side := func(starter bool, k Kind, frames ...Body) error {
			_, err := readerAfter(t, starter, &guard{t: t, data: hdr(k)}, frames...).Next()
			return err
		}
		holder := func(k Kind, f ...Body) error { return side(false, k, f...) }
		starter := func(k Kind, f ...Body) error { return side(true, k, f...) }
		h, rd, st, la, en := sampleHello(), sampleReady(), sampleStart(), sampleLaunch(), sampleEnd()
		for i, err := range []error{
			holder(KindStart), holder(KindLaunch), holder(KindReady), // first
			holder(KindHello, h), holder(KindStart, h), holder(KindLaunch, h), // after hello
			holder(KindHello, h, rd), holder(KindReady, h, rd), // after ready
			holder(KindHello, en), holder(KindReady, h, en), holder(KindEnd, en), holder(KindEnd, h, rd, en), // after end
			starter(KindHello), starter(KindLaunch), starter(KindReady), starter(KindEnd), // first
			starter(KindStart, st), starter(KindReady, st), // after start
			starter(KindLaunch, st, la), starter(KindStart, st, la), starter(KindEnd, st, la), // after launch
		} {
			if wantRefusal(t, err, CodeStartOrder); t.Failed() {
				t.Fatalf("case %d", i)
			}
		}
		// An end that exited is only the third place's (its body says so); any other end is taken in all three.
		for i, frames := range [][]Body{nil, {h}, {h, rd}} {
			for _, c := range []struct {
				gold string
				want Body
			}{{goldExited, sampleExited()}, {goldEnd, en}} {
				got, err := readerAfter(t, false, bytes.NewReader(frameOf(KindEnd, c.gold)), frames...).Next()
				if i < 2 && c.gold == goldExited {
					wantRefusal(t, err, CodeStartOrder)
				} else if err != nil || !reflect.DeepEqual(got, c.want) {
					t.Fatalf("an end after %d frames: %v %v", i, got, err)
				}
			}
		}
		// A kind byte that is none of the five is malformed, before the order.
		for _, k := range []byte{0, 6, 255} {
			g := &guard{t: t, data: rawFrame(10, k, "")[:5]}
			_, err := NewHolderReader(g).Next()
			wantRefusal(t, err, CodeStartMalformed)
		}
		// After a refusal the same refusal comes back, and nothing is read.
		g := &guard{t: t, data: append(hdr(KindStart), "later bytes"...)}
		r := NewHolderReader(g)
		_, first := r.Next()
		read := g.n
		wantRefusal(t, first, CodeStartOrder)
		for i := 0; i < 3; i++ {
			if _, err := r.Next(); err != first || g.n != read {
				t.Fatalf("a spent reader: %v, %d bytes read after %d", err, g.n, read)
			}
		}
	})

	t.Run("PartialFrameRefused", func(t *testing.T) {
		whole := frameOf(KindHello, goldHello)
		for _, n := range []int{1, 2, 4, 5, 6, 5 + len(goldHello) - 1} {
			_, err := NewHolderReader(bytes.NewReader(whole[:n])).Next()
			wantRefusal(t, err, CodeStartMalformed)
		}
		for _, in := range []io.Reader{bytes.NewReader(nil), strings.NewReader("")} {
			r := NewHolderReader(in)
			for i := 0; i < 2; i++ {
				if _, err := r.Next(); err != io.EOF || errors.Is(err, ErrRefused) {
					t.Fatalf("an empty input: %v", err)
				}
			}
		}
		// The peer closes between frames: the first frame reads, then io.EOF.
		r := NewHolderReader(bytes.NewReader(whole))
		if _, err := r.Next(); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Next(); err != io.EOF {
			t.Fatalf("after the last frame: %v", err)
		}
		// A frame that arrives one byte at a time is read whole, and the hook
		// is called once per frame, after one byte of it and before the second.
		stream := append(append(frameOf(KindHello, goldHello), frameOf(KindReady, goldReady)...), frameOf(KindEnd, goldExited)...)
		offsets := []int{1, len(frameOf(KindHello, goldHello)) + 1,
			len(frameOf(KindHello, goldHello)) + len(frameOf(KindReady, goldReady)) + 1}
		cr := &countReader{r: iotest.OneByteReader(bytes.NewReader(stream))}
		r = NewHolderReader(cr)
		var seen []int
		r.OnFirstByte(func() { seen = append(seen, cr.n) })
		for _, want := range []Body{sampleHello(), sampleReady(), sampleExited()} {
			if got, err := r.Next(); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("one byte at a time: %v %v", got, err)
			}
		}
		if !reflect.DeepEqual(seen, offsets) {
			t.Fatalf("the hook saw %v bytes read, want %v", seen, offsets)
		}
	})

	t.Run("NoFrameCarriesAPath", func(t *testing.T) {
		var got []string
		for _, b := range []struct {
			name string
			v    any
		}{{"hello", Hello{}}, {"start", Start{}}, {"ready", Ready{}}, {"launch", LaunchOrder{}}, {"end", End{}}} {
			got = append(got, members(b.name, reflect.TypeOf(b.v))...)
		}
		sort.Strings(got)
		want := []string{
			"end.code", "end.detail", "end.exit", "end.exit.code", "end.exit.how", "end.exit.signal", "end.step", "end.v",
			"hello.stem", "hello.v",
			"launch.plan_digest", "launch.v",
			"ready.lock_held", "ready.notes[]", "ready.plan", "ready.plan.argv_sha256", "ready.plan.digest", "ready.spec",
			"ready.steps[]", "ready.steps[].name", "ready.steps[].status", "ready.v", "ready.versions",
			"ready.versions.bwrap", "ready.versions.pasta", "ready.walk", "ready.walk.made", "ready.walk.problems",
			"start.gate", "start.gate.dev", "start.gate.ino", "start.holder_facts", "start.holder_facts.canary",
			"start.holder_facts.canary.abstract", "start.holder_facts.canary.tcp", "start.holder_facts.canary.tcp2",
			"start.holder_facts.identities[]", "start.holder_facts.identities[].dev", "start.holder_facts.identities[].ino",
			"start.holder_facts.paths[]", "start.inputs_sha256", "start.launch", "start.launch.authority",
			"start.launch.incarnation", "start.launch.intent", "start.launch.role", "start.launch.role_epoch",
			"start.plan", "start.plan.argv_sha256", "start.plan.digest", "start.v",
		}
		sort.Strings(want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("the members are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		banned := []string{"path", "file", "dir", "inputs", "argv", "agent", "probe", "exec", "fd", "descriptor",
			"release", "binding", "secret", "nonce", "mac", "key", "token"}
		allowed := map[string]bool{"start.holder_facts.paths[]": true}
		for _, place := range got {
			name := place[strings.LastIndex(place, ".")+1:]
			name = strings.TrimSuffix(name, "[]")
			if name == "inputs_sha256" || name == "argv_sha256" || allowed[place] {
				continue
			}
			for _, b := range banned {
				if strings.Contains(name, b) {
					t.Errorf("%s names %q", place, b)
				}
			}
		}
		if !slices.Contains(got, "ready.walk.made") || !slices.Contains(got, "ready.walk.problems") || strings.Count(strings.Join(got, " "), "ready.walk.") != 2 {
			t.Fatal("the walk is not exactly made and problems")
		}
	})

	t.Run("CodesAreTheClosedList", func(t *testing.T) {
		want := []string{"exited", "start-version", "start-malformed", "start-oversize", "start-order", "start-peer",
			"start-launch", "inputs-refused", "tool-refused", "workspace-busy", "workspace-refused", "plan-no-release",
			"plan-mismatch", "spec-refused", "check-failed", "launch-failed", "holder-gone"}
		got := Codes()
		if !reflect.DeepEqual(got, want) || len(want) != 17 {
			t.Fatalf("Codes() = %v", got)
		}
		seen := map[string]bool{}
		for _, c := range got {
			if seen[c] || !ValidCode(c) {
				t.Fatalf("%q repeats or is not valid", c)
			}
			seen[c] = true
		}
		if got[0] = "changed"; Codes()[0] != "exited" {
			t.Fatal("a change to the slice reached the next call")
		}
		for _, c := range []string{"", "released", "gate-noise", "EXITED", "exited ", " exited", "exited\x00"} {
			if ValidCode(c) {
				t.Fatalf("%q is valid", c)
			}
		}
		// An end with a code outside the list is refused by Write and by the reader.
		var out bytes.Buffer
		wantRefusal(t, Write(&out, End{V: 1, Code: "released"}), CodeStartMalformed, "released")
		_, err := readOne(t, KindEnd, frameOf(KindEnd, `{"v":1,"code":"released","step":"","detail":""}`))
		wantRefusal(t, err, CodeStartMalformed, "released")
		// An exited end needs its exit; the exit's own rules hold.
		for _, e := range []End{
			{V: 1, Code: CodeExited},
			{V: 1, Code: CodeExited, Exit: &Exit{How: "exited", Code: 256}}, {V: 1, Code: CodeExited, Exit: &Exit{How: "stopped"}},
			{V: 1, Code: CodeExited, Exit: &Exit{How: "exited", Code: 1, Signal: 1}}, {V: 1, Code: CodeStartPeer, Exit: &Exit{How: "exited", Code: -1}},
			{V: 1, Code: CodeExited, Exit: &Exit{How: "signaled", Signal: 0}}, {V: 1, Code: CodeExited, Exit: &Exit{How: "signaled", Signal: 65}},
			{V: 1, Code: CodeExited, Exit: &Exit{How: "signaled", Signal: 9, Code: 1}},
		} {
			wantRefusal(t, Write(&out, e), CodeStartMalformed)
		}
		if err := Write(&out, End{V: 1, Code: CodeLaunchFailed, Exit: &Exit{How: "signaled", Signal: 9}}); err != nil {
			t.Fatalf("an exit with another code: %v", err)
		}
		// The codes an Error carries are in the list; the admission byte is no kind byte.
		for _, c := range []string{CodeStartVersion, CodeStartMalformed, CodeStartOversize, CodeStartOrder} {
			if !ValidCode(c) {
				t.Fatalf("%s is not in the list", c)
			}
		}
		if GateAdmit != 0x06 || GateAdmit <= byte(KindEnd) {
			t.Fatal("the admission byte is not 0x06, or is a kind byte")
		}
	})

	t.Run("ImportsStandardLibraryOnly", checkImports)
}

func withVersion(b Body, v int) Body {
	p := reflect.New(reflect.TypeOf(b)).Elem()
	p.Set(reflect.ValueOf(b))
	p.FieldByName("V").SetInt(int64(v))
	return p.Interface().(Body)
}

type countReader struct {
	r io.Reader
	n int
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// members lists every JSON member of a type with its dotted place. A list
// adds [] to its place; the members of its elements follow it.
func members(place string, t reflect.Type) []string {
	var out []string
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" {
			continue
		}
		at := place + "." + name
		ft := t.Field(i).Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Slice && ft.Elem().Kind() != reflect.Uint8 {
			at += "[]"
			ft = ft.Elem()
		}
		out = append(out, at)
		out = append(out, members(at, ft)...)
	}
	return out
}
