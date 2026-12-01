package wire_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// Test bytes of a bound viewer ticket: an obvious desk connection hash, a
// ticket and a launch.
var (
	boundDeskConn = strings.Repeat("d1", 32)
	boundTicket   = strings.Repeat("7e", 32)
	boundLaunch   = wire.LaunchID{Epoch: 7, Intent: strings.Repeat("5a", 16)}
)

func testBinding() wire.AttachBinding {
	return wire.AttachBinding{DeskConn: boundDeskConn, Launch: boundLaunch}
}

func boundRequest() wire.Request {
	b := testBinding()
	return wire.Request{Op: wire.OpTicket, Epoch: 7, Role: wire.RoleViewer, Ticket: boundTicket, Bind: &b}
}

func boundHello() wire.Hello {
	b := testBinding()
	return wire.Hello{Version: wire.ProtocolVersion, Ticket: boundTicket, Bind: &b, Name: "test-console", Columns: 80, Rows: 24}
}

// bindJSON is the binding as the encoder writes it.
const bindJSON = `"bind":{"desk_conn":"` + "d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1" +
	`","launch":{"role_epoch":7,"launch_intent":"5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a"}}`

// requestAndHello encodes a bound request and Hello, applies f to the
// binding of each (as a JSON tree) and returns the two payloads.
func requestAndHello(t *testing.T, f func(bind map[string]any)) (req, hello []byte) {
	t.Helper()
	r, err := wire.EncodeRequest(boundRequest())
	if err != nil {
		t.Fatal(err)
	}
	h, err := wire.EncodeHello(boundHello())
	if err != nil {
		t.Fatal(err)
	}
	edit := func(m map[string]any) { f(sub(m, "bind")) }
	return mutate(t, r, edit), mutate(t, h, edit)
}

// refusedBoth checks that a request and a Hello payload are both refused by
// the decoder, with an error that wraps ErrInvalid and holds no desk
// connection hash.
func refusedBoth(t *testing.T, name string, req, hello []byte) {
	t.Helper()
	if r, err := wire.DecodeRequest(req); !errors.Is(err, wire.ErrInvalid) || r.Bind != nil {
		t.Errorf("request, %s: %+v, %v", name, r, err)
	} else if strings.Contains(err.Error(), boundDeskConn[:16]) {
		t.Errorf("request, %s: the refusal carries the desk connection hash", name)
	}
	if h, err := wire.DecodeHello(hello); !errors.Is(err, wire.ErrInvalid) || h.Bind != nil {
		t.Errorf("hello, %s: %+v, %v", name, h, err)
	} else if strings.Contains(err.Error(), boundDeskConn[:16]) {
		t.Errorf("hello, %s: the refusal carries the desk connection hash", name)
	}
}

func TestAttachBinding(t *testing.T) {
	t.Run("RequestRoundTrip", func(t *testing.T) {
		p, err := wire.EncodeRequest(boundRequest())
		if err != nil {
			t.Fatal(err)
		}
		want := `{"op":"ticket","epoch":7,"role":"viewer","ticket":"` + boundTicket + `",` + bindJSON + `}`
		if string(p) != want {
			t.Fatalf("request\n got %s\nwant %s", p, want)
		}
		r, err := wire.DecodeRequest(p)
		if err != nil {
			t.Fatal(err)
		}
		if r.Bind == nil || !r.Bind.Equal(testBinding()) || *r.Bind != testBinding() || r.Role != wire.RoleViewer || r.Ticket != boundTicket {
			t.Fatalf("decoded %+v", r)
		}
		// With a command id, the binding stays after the ticket.
		with := boundRequest()
		with.CommandID = "c-1"
		p, err = wire.EncodeRequest(with)
		if err != nil || !strings.Contains(string(p), `"ticket":"`+boundTicket+`",`+bindJSON+`,"command_id":"c-1"}`) {
			t.Fatalf("with a command id: %s, %v", p, err)
		}
	})

	t.Run("HelloRoundTrip", func(t *testing.T) {
		p, err := wire.EncodeHello(boundHello())
		if err != nil {
			t.Fatal(err)
		}
		want := `{"version":1,"ticket":"` + boundTicket + `",` + bindJSON + `,"name":"test-console","columns":80,"rows":24,"colors":{}}`
		if string(p) != want {
			t.Fatalf("hello\n got %s\nwant %s", p, want)
		}
		h, err := wire.DecodeHello(p)
		if err != nil {
			t.Fatal(err)
		}
		if h.Bind == nil || *h.Bind != testBinding() || h.Ticket != boundTicket {
			t.Fatalf("decoded %+v", h)
		}
	})

	t.Run("WriterBindRefused", func(t *testing.T) {
		r := boundRequest()
		r.Role = wire.RoleWriter
		if p, err := wire.EncodeRequest(r); !errors.Is(err, wire.ErrInvalid) || p != nil {
			t.Errorf("encoded a writer ticket with a binding: %s, %v", p, err)
		}
		raw := []byte(`{"op":"ticket","epoch":7,"role":"writer","ticket":"` + boundTicket + `",` + bindJSON + `}`)
		if got, err := wire.DecodeRequest(raw); !errors.Is(err, wire.ErrInvalid) || got.Bind != nil || got.Role != "" {
			t.Errorf("decoded a writer ticket with a binding: %+v, %v", got, err)
		}
		// The same bytes for a viewer decode.
		if _, err := wire.DecodeRequest(bytes.Replace(raw, []byte(`"writer"`), []byte(`"viewer"`), 1)); err != nil {
			t.Errorf("the viewer form: %v", err)
		}
	})

	t.Run("NullBindRefused", func(t *testing.T) {
		req := []byte(`{"op":"ticket","epoch":7,"role":"viewer","ticket":"` + boundTicket + `","bind":null}`)
		hello := []byte(`{"version":1,"ticket":"` + boundTicket + `","bind":null,"name":"test-console","columns":80,"rows":24}`)
		refusedBoth(t, "bind null", req, hello)
		// The same without the member decode.
		if _, err := wire.DecodeRequest(bytes.Replace(req, []byte(`,"bind":null`), nil, 1)); err != nil {
			t.Errorf("request without the member: %v", err)
		}
		if _, err := wire.DecodeHello(bytes.Replace(hello, []byte(`"bind":null,`), nil, 1)); err != nil {
			t.Errorf("hello without the member: %v", err)
		}
		// Other non-object forms of the member.
		for name, v := range map[string]string{"a string": `"` + boundDeskConn + `"`, "a list": `[]`, "a number": `1`, "empty": `{}`, "false": `false`} {
			refusedBoth(t, "bind "+name,
				bytes.Replace(req, []byte(`"bind":null`), []byte(`"bind":`+v), 1),
				bytes.Replace(hello, []byte(`"bind":null`), []byte(`"bind":`+v), 1))
		}
	})

	t.Run("BadDeskConnRefused", func(t *testing.T) {
		set := func(v any) func(b map[string]any) { return func(b map[string]any) { b["desk_conn"] = v } }
		cases := []struct {
			name string
			f    func(b map[string]any)
		}{
			{"63 characters", set(boundDeskConn[:63])},
			{"65 characters", set(boundDeskConn + "d")},
			{"upper case", set(strings.ToUpper(boundDeskConn))},
			{"not hex", set(strings.Repeat("g", 64))},
			{"all zero", set(strings.Repeat("0", 64))},
			{"empty", set("")},
			{"a number", set(12345678)},
			{"null", set(nil)},
			{"the short form", set(boundDeskConn[:8])},
			{"missing", func(b map[string]any) { delete(b, "desk_conn") }},
			{"wrong case", func(b map[string]any) { b["Desk_Conn"] = b["desk_conn"]; delete(b, "desk_conn") }},
			{"an unknown member", func(b map[string]any) { b["extra"] = "x" }},
			{"a ticket digest member", func(b map[string]any) { b["ticket_digest"] = boundDeskConn }},
		}
		for _, c := range cases {
			req, hello := requestAndHello(t, c.f)
			refusedBoth(t, c.name, req, hello)
		}
		// The encoders refuse the same.
		for _, dc := range []string{boundDeskConn[:63], boundDeskConn + "d", strings.ToUpper(boundDeskConn), strings.Repeat("g", 64), strings.Repeat("0", 64), ""} {
			r := boundRequest()
			r.Bind.DeskConn = dc
			if p, err := wire.EncodeRequest(r); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded a request with desk_conn %q: %v", dc, err)
			}
			h := boundHello()
			h.Bind.DeskConn = dc
			if p, err := wire.EncodeHello(h); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded a hello with desk_conn %q: %v", dc, err)
			}
			if err := (wire.AttachBinding{DeskConn: dc, Launch: boundLaunch}).Validate(); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("Validate accepted desk_conn %q", dc)
			}
		}
	})

	t.Run("BadLaunchRefused", func(t *testing.T) {
		launch := func(f func(l map[string]any)) func(b map[string]any) {
			return func(b map[string]any) { f(sub(b, "launch")) }
		}
		set := func(v any) func(b map[string]any) { return func(b map[string]any) { b["launch"] = v } }
		cases := []struct {
			name string
			f    func(b map[string]any)
		}{
			{"launch missing", func(b map[string]any) { delete(b, "launch") }},
			{"launch null", set(nil)},
			{"launch a string", set(boundLaunch.Intent)},
			{"launch empty", set(map[string]any{})},
			{"launch list", set([]any{})},
			{"launch unknown member", launch(func(l map[string]any) { l["extra"] = 0 })},
			{"launch epoch missing", launch(func(l map[string]any) { delete(l, "role_epoch") })},
			{"launch intent missing", launch(func(l map[string]any) { delete(l, "launch_intent") })},
			{"launch epoch 0", launch(func(l map[string]any) { l["role_epoch"] = 0 })},
			{"launch epoch negative", launch(func(l map[string]any) { l["role_epoch"] = -1 })},
			{"launch epoch a string", launch(func(l map[string]any) { l["role_epoch"] = "7" })},
			{"launch epoch null", launch(func(l map[string]any) { l["role_epoch"] = nil })},
			{"launch wrong case", launch(func(l map[string]any) { l["Role_Epoch"] = l["role_epoch"]; delete(l, "role_epoch") })},
			{"launch member of the binding", set(map[string]any{"epoch": 7, "launch_intent": boundLaunch.Intent})},
			{"launch intent at the binding's level", func(b map[string]any) {
				delete(sub(b, "launch"), "launch_intent")
				b["launch_intent"] = boundLaunch.Intent
			}},
		}
		for _, bad := range []struct {
			name  string
			value any
		}{
			{"upper-case", strings.Repeat("AB", 16)},
			{"31 characters", strings.Repeat("ab", 15) + "a"},
			{"33 characters", strings.Repeat("ab", 16) + "a"},
			{"not hex", strings.Repeat("g", 32)},
			{"empty", ""},
			{"a number", 44444444444444444},
			{"null", nil},
			{"a list", []string{strings.Repeat("ab", 16)}},
		} {
			cases = append(cases, struct {
				name string
				f    func(b map[string]any)
			}{"intent " + bad.name, launch(func(l map[string]any) { l["launch_intent"] = bad.value })})
		}
		for _, c := range cases {
			req, hello := requestAndHello(t, c.f)
			refusedBoth(t, c.name, req, hello)
		}
		// The encoders refuse the same.
		for _, l := range []wire.LaunchID{
			{}, {Epoch: 0, Intent: boundLaunch.Intent}, {Epoch: 7}, {Epoch: 7, Intent: strings.Repeat("AB", 16)},
			{Epoch: 7, Intent: strings.Repeat("ab", 15)}, {Epoch: 7, Intent: strings.Repeat("ab", 17)}, {Epoch: 7, Intent: strings.Repeat("g", 32)},
		} {
			r := boundRequest()
			r.Bind.Launch = l
			if p, err := wire.EncodeRequest(r); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded a request with launch %+v: %v", l, err)
			}
			h := boundHello()
			h.Bind.Launch = l
			if p, err := wire.EncodeHello(h); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded a hello with launch %+v: %v", l, err)
			}
		}
	})

	t.Run("BindOnlyOnTicket", func(t *testing.T) {
		for _, raw := range []string{
			`{"op":"status","epoch":7,` + bindJSON + `}`,
			`{"op":"stop","epoch":7,` + bindJSON + `}`,
			`{"op":"release-writer","epoch":7,` + bindJSON + `}`,
			`{"op":"inject","epoch":7,` + bindJSON + `}`,
			`{"op":"inject","epoch":7,` + bindJSON + `,"message_id":"m-1","text":"hi"}`,
		} {
			if r, err := wire.DecodeRequest([]byte(raw)); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("decoded %.40s...: %+v", raw, r)
			}
			without := strings.Replace(raw, `,`+bindJSON, "", 1)
			if _, err := wire.DecodeRequest([]byte(without)); err != nil {
				t.Errorf("the same without the binding, %s: %v", without, err)
			}
		}
		for _, op := range []wire.Operation{wire.OpStatus, wire.OpStop, wire.OpReleaseWriter, wire.OpInject} {
			b := testBinding()
			if p, err := wire.EncodeRequest(wire.Request{Op: op, Epoch: 7, Bind: &b}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded %s with a binding: %s, %v", op, p, err)
			}
		}
	})

	t.Run("UnboundBytesUnchanged", func(t *testing.T) {
		r := boundRequest()
		r.Bind = nil
		p, err := wire.EncodeRequest(r)
		if err != nil || string(p) != `{"op":"ticket","epoch":7,"role":"viewer","ticket":"`+boundTicket+`"}` {
			t.Errorf("unbound viewer request: %s, %v", p, err)
		}
		r.Role = wire.RoleWriter
		r.CommandID = "c-1"
		p, err = wire.EncodeRequest(r)
		if err != nil || string(p) != `{"op":"ticket","epoch":7,"role":"writer","ticket":"`+boundTicket+`","command_id":"c-1"}` {
			t.Errorf("unbound writer request: %s, %v", p, err)
		}
		h := boundHello()
		h.Bind = nil
		p, err = wire.EncodeHello(h)
		if err != nil || string(p) != `{"version":1,"ticket":"`+boundTicket+`","name":"test-console","columns":80,"rows":24,"colors":{}}` {
			t.Errorf("unbound hello: %s, %v", p, err)
		}
		if got, err := wire.DecodeHello(p); err != nil || got.Bind != nil {
			t.Errorf("unbound hello decoded: %+v, %v", got, err)
		}
		golden, err := os.ReadFile(filepath.Join("testdata", "canary", "ticket-request.json"))
		if err != nil {
			t.Fatal(err)
		}
		g, err := wire.DecodeRequest(golden)
		if err != nil || g.Bind != nil {
			t.Fatalf("the canary ticket request: %+v, %v", g, err)
		}
		if again, err := wire.EncodeRequest(g); err != nil || !bytes.Equal(again, golden) {
			t.Fatalf("the canary ticket request is not written as it was: %s, %v", again, err)
		}
	})

	t.Run("EqualIsExact", func(t *testing.T) {
		a := testBinding()
		if !a.Equal(testBinding()) {
			t.Fatal("a binding is not equal to itself")
		}
		raw, err := hex.DecodeString(a.DeskConn)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(raw)*8; i++ {
			flipped := bytes.Clone(raw)
			flipped[i/8] ^= 1 << (i % 8)
			b := a
			b.DeskConn = hex.EncodeToString(flipped)
			if a.Equal(b) || b.Equal(a) {
				t.Fatalf("bit %d of desk_conn: equal", i)
			}
		}
		for i := 0; i < 64; i++ {
			b := a
			b.Launch.Epoch ^= 1 << i
			if a.Equal(b) {
				t.Fatalf("bit %d of the role epoch: equal", i)
			}
		}
		intent, err := hex.DecodeString(a.Launch.Intent)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(intent)*8; i++ {
			flipped := bytes.Clone(intent)
			flipped[i/8] ^= 1 << (i % 8)
			b := a
			b.Launch.Intent = hex.EncodeToString(flipped)
			if a.Equal(b) {
				t.Fatalf("bit %d of the launch intent: equal", i)
			}
		}
		// No print of a binding, or of a request or a Hello that holds one,
		// carries the desk connection hash or the launch intent.
		r, h := boundRequest(), boundHello()
		for _, s := range []string{
			fmt.Sprint(a), fmt.Sprintf("%v|%+v|%#v|%s", a, a, a, a), fmt.Sprintf("%v|%+v|%#v", &a, &a, &a),
			fmt.Sprint(r), fmt.Sprintf("%v|%+v|%#v", r, r, r), fmt.Sprintf("%v|%+v|%#v", &r, &r, &r),
			fmt.Sprint(h), fmt.Sprintf("%v|%+v|%#v", h, h, h), fmt.Sprintf("%v|%+v|%#v", &h, &h, &h),
		} {
			for _, leak := range []string{boundDeskConn, boundDeskConn[:16], strings.ToUpper(boundDeskConn[:16]), boundLaunch.Intent} {
				if strings.Contains(s, leak) {
					t.Errorf("%.60q carries %.16q", s, leak)
				}
			}
		}
	})
}
