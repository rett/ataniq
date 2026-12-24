package wire_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// Test bytes of a drain: obvious ids, desk connection hashes and a launch.
var (
	drainID     = strings.Repeat("ab", 16)
	drainConnA  = strings.Repeat("a1", 32)
	drainConnB  = strings.Repeat("b2", 32)
	drainLaunch = wire.LaunchID{Epoch: 3, Intent: strings.Repeat("c3", 16)}
)

func drainOrder() wire.DrainOrder {
	return wire.DrainOrder{RevokeID: drainID, Revision: 9, Launch: drainLaunch, DeskConns: []string{drainConnA, drainConnB}}
}

func drainRequest() wire.Request {
	d := drainOrder()
	return wire.Request{Op: wire.OpDrain, Epoch: 3, Drain: &d}
}

func drainReceipt() wire.DrainReceipt {
	return wire.DrainReceipt{RevokeID: drainID, Revision: 9, Launch: drainLaunch, Viewers: 1, Tickets: 2}
}

const (
	drainLaunchJSON = `{"role_epoch":3,"launch_intent":"c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"}`
	drainOrderJSON  = `"drain":{"revoke_id":"abababababababababababababababab","revision":9,"launch":` + drainLaunchJSON +
		`,"desk_conns":["a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1","b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"]}`
	drainReceiptJSON = `"drain":{"revoke_id":"abababababababababababababababab","revision":9,"launch":` + drainLaunchJSON + `,"viewers":1,"tickets":2}`
)

func drainRefusedRequest(t *testing.T, name string, payload []byte) {
	t.Helper()
	r, err := wire.DecodeRequest(payload)
	if !errors.Is(err, wire.ErrInvalid) || r.Drain != nil {
		t.Errorf("request, %s: %+v, %v", name, r, err)
	} else if strings.Contains(err.Error(), drainConnA[:16]) || strings.Contains(err.Error(), drainLaunch.Intent) {
		t.Errorf("request, %s: the refusal carries a hash or an intent", name)
	}
}

func drainRefusedResponse(t *testing.T, name string, payload []byte) {
	t.Helper()
	r, err := wire.DecodeResponse(payload)
	if !errors.Is(err, wire.ErrInvalid) || r.Drain != nil {
		t.Errorf("response, %s: %+v, %v", name, r, err)
	}
}

func drainEdited(t *testing.T, f func(d map[string]any)) []byte {
	t.Helper()
	p, err := wire.EncodeRequest(drainRequest())
	if err != nil {
		t.Fatal(err)
	}
	return mutate(t, p, func(m map[string]any) { f(sub(m, "drain")) })
}

func receiptEdited(t *testing.T, f func(d map[string]any)) []byte {
	t.Helper()
	p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: ptr(drainReceipt())})
	if err != nil {
		t.Fatal(err)
	}
	return mutate(t, p, func(m map[string]any) { f(sub(m, "drain")) })
}

func TestDrainWire(t *testing.T) {
	t.Run("RequestRoundTrip", func(t *testing.T) {
		p, err := wire.EncodeRequest(drainRequest())
		if err != nil {
			t.Fatal(err)
		}
		want := `{"op":"drain","epoch":3,` + drainOrderJSON + `}`
		if string(p) != want {
			t.Fatalf("request\n got %s\nwant %s", p, want)
		}
		r, err := wire.DecodeRequest(p)
		if err != nil {
			t.Fatal(err)
		}
		if r.Op != wire.OpDrain || r.Drain == nil || r.Drain.RevokeID != drainID || r.Drain.Revision != 9 ||
			r.Drain.Launch != drainLaunch || len(r.Drain.DeskConns) != 2 || r.Drain.DeskConns[0] != drainConnA || r.Drain.DeskConns[1] != drainConnB {
			t.Fatalf("decoded %+v", r)
		}
		with := drainRequest()
		with.CommandID = "c-1"
		p, err = wire.EncodeRequest(with)
		if err != nil || !strings.HasSuffix(string(p), `]},"command_id":"c-1"}`) {
			t.Fatalf("with a command id: %s, %v", p, err)
		}
		// Sixteen entries are the most.
		d := drainOrder()
		d.DeskConns = nil
		for i := 0; i < wire.MaxDrainConns; i++ {
			d.DeskConns = append(d.DeskConns, fmt.Sprintf("%02x", i+1)+strings.Repeat("e5", 31))
		}
		if _, err := wire.EncodeRequest(wire.Request{Op: wire.OpDrain, Epoch: 3, Drain: &d}); err != nil {
			t.Fatalf("16 entries: %v", err)
		}
	})

	t.Run("ReceiptRoundTrip", func(t *testing.T) {
		p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: ptr(drainReceipt())})
		if err != nil {
			t.Fatal(err)
		}
		want := `{"ok":true,` + drainReceiptJSON + `}`
		if string(p) != want {
			t.Fatalf("response\n got %s\nwant %s", p, want)
		}
		r, err := wire.DecodeResponse(p)
		if err != nil || !r.OK || r.Drain == nil || *r.Drain != drainReceipt() {
			t.Fatalf("decoded %+v, %v", r, err)
		}
		// Counts of 0 and 255 are in range.
		for _, n := range []int{0, 255} {
			rc := drainReceipt()
			rc.Viewers, rc.Tickets = n, n
			p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: &rc})
			if err != nil {
				t.Fatalf("count %d: %v", n, err)
			}
			if got, err := wire.DecodeResponse(p); err != nil || *got.Drain != rc {
				t.Fatalf("count %d: %+v, %v", n, got, err)
			}
		}
	})

	t.Run("NullRefused", func(t *testing.T) {
		drainRefusedRequest(t, "null on a drain request", []byte(`{"op":"drain","epoch":3,"drain":null}`))
		drainRefusedRequest(t, "null on a status request", []byte(`{"op":"status","epoch":3,"drain":null}`))
		drainRefusedRequest(t, "null on a ticket request", []byte(`{"op":"ticket","epoch":3,"role":"viewer","ticket":"`+boundTicket+`","drain":null}`))
		drainRefusedResponse(t, "null on an ok response", []byte(`{"ok":true,"drain":null}`))
		drainRefusedResponse(t, "null on a refusal", []byte(`{"ok":false,"code":"busy","drain":null}`))
		// Other non-object forms of the member.
		for name, v := range map[string]string{"a string": `"x"`, "a list": `[]`, "a number": `1`, "empty": `{}`, "false": `false`} {
			drainRefusedRequest(t, "request "+name, []byte(`{"op":"drain","epoch":3,"drain":`+v+`}`))
			drainRefusedResponse(t, "response "+name, []byte(`{"ok":true,"drain":`+v+`}`))
		}
		// The same bytes without the member decode.
		if _, err := wire.DecodeRequest([]byte(`{"op":"status","epoch":3}`)); err != nil {
			t.Error(err)
		}
		if _, err := wire.DecodeResponse([]byte(`{"ok":true}`)); err != nil {
			t.Error(err)
		}
	})

	t.Run("DrainOnlyOnDrainOp", func(t *testing.T) {
		ticketReq := `{"op":"ticket","epoch":3,"role":"viewer","ticket":"` + boundTicket + `",`
		for name, raw := range map[string]string{
			"ticket":         ticketReq + drainOrderJSON + `}`,
			"status":         `{"op":"status","epoch":3,` + drainOrderJSON + `}`,
			"stop":           `{"op":"stop","epoch":3,` + drainOrderJSON + `}`,
			"release-writer": `{"op":"release-writer","epoch":3,` + drainOrderJSON + `}`,
			"inject":         `{"op":"inject","epoch":3,` + drainOrderJSON + `}`,
			"inject with id": `{"op":"inject","epoch":3,` + drainOrderJSON + `,"message_id":"m-1","text":"hi"}`,
		} {
			drainRefusedRequest(t, name, []byte(raw))
			without := strings.Replace(raw, `,`+drainOrderJSON, "", 1)
			if without == raw {
				without = strings.Replace(raw, drainOrderJSON+`,`, "", 1)
			}
			if _, err := wire.DecodeRequest([]byte(without)); err != nil {
				t.Errorf("%s without the member: %v", name, err)
			}
		}
		for _, op := range []wire.Operation{wire.OpStatus, wire.OpStop, wire.OpReleaseWriter, wire.OpInject, wire.OpInterrupt} {
			d := drainOrder()
			if p, err := wire.EncodeRequest(wire.Request{Op: op, Epoch: 3, Drain: &d}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded %s with a drain order: %s, %v", op, p, err)
			}
		}
		b, d := testBinding(), drainOrder()
		if p, err := wire.EncodeRequest(wire.Request{Op: wire.OpTicket, Epoch: 3, Role: wire.RoleViewer, Ticket: boundTicket, Bind: &b, Drain: &d}); !errors.Is(err, wire.ErrInvalid) || p != nil {
			t.Errorf("encoded a ticket with a drain order: %s, %v", p, err)
		}
		// A receipt belongs to a response, a request carries an order.
		drainRefusedRequest(t, "a receipt in a request", []byte(`{"op":"drain","epoch":3,`+drainReceiptJSON+`}`))
		drainRefusedResponse(t, "an order in a response", []byte(`{"ok":true,`+drainOrderJSON+`}`))
	})

	t.Run("DrainRequiredOnDrainOp", func(t *testing.T) {
		if p, err := wire.EncodeRequest(wire.Request{Op: wire.OpDrain, Epoch: 3}); !errors.Is(err, wire.ErrInvalid) || p != nil {
			t.Errorf("encoded a drain request without an order: %s, %v", p, err)
		}
		drainRefusedRequest(t, "no order", []byte(`{"op":"drain","epoch":3}`))
		extras := map[string]string{
			"role":       `"role":"viewer"`,
			"ticket":     `"ticket":"` + boundTicket + `"`,
			"bind":       bindJSON,
			"message_id": `"message_id":"m-1"`,
			"text":       `"text":"hi"`,
		}
		for name, extra := range extras {
			drainRefusedRequest(t, "drain with "+name, []byte(`{"op":"drain","epoch":3,`+extra+`,`+drainOrderJSON+`}`))
		}
		for _, r := range []wire.Request{
			func() wire.Request { r := drainRequest(); r.Role = wire.RoleViewer; return r }(),
			func() wire.Request { r := drainRequest(); r.Ticket = boundTicket; return r }(),
			func() wire.Request { r := drainRequest(); r.Bind = ptr(testBinding()); return r }(),
			func() wire.Request { r := drainRequest(); r.MessageID = "m-1"; return r }(),
			func() wire.Request { r := drainRequest(); r.Text = "hi"; return r }(),
		} {
			if p, err := wire.EncodeRequest(r); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded %+v: %s, %v", r, p, err)
			}
		}
		// Epoch 0 is still refused.
		drainRefusedRequest(t, "epoch 0", []byte(`{"op":"drain","epoch":0,`+drainOrderJSON+`}`))
	})

	t.Run("BadRevokeIDRefused", func(t *testing.T) {
		set := func(v any) func(d map[string]any) { return func(d map[string]any) { d["revoke_id"] = v } }
		for name, f := range map[string]func(d map[string]any){
			"31 characters": set(drainID[:31]),
			"33 characters": set(drainID + "a"),
			"upper case":    set(strings.ToUpper(drainID)),
			"not hex":       set(strings.Repeat("g", 32)),
			"all zero":      set(strings.Repeat("0", 32)),
			"empty":         set(""),
			"a number":      set(123456789),
			"null":          set(nil),
			"missing":       func(d map[string]any) { delete(d, "revoke_id") },
		} {
			drainRefusedRequest(t, name, drainEdited(t, f))
			drainRefusedResponse(t, name, receiptEdited(t, f))
		}
		for _, id := range []string{drainID[:31], drainID + "a", strings.ToUpper(drainID), strings.Repeat("0", 32), ""} {
			d := drainOrder()
			d.RevokeID = id
			if p, err := wire.EncodeRequest(wire.Request{Op: wire.OpDrain, Epoch: 3, Drain: &d}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded an order with revoke_id %q: %v", id, err)
			}
			rc := drainReceipt()
			rc.RevokeID = id
			if p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: &rc}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded a receipt with revoke_id %q: %v", id, err)
			}
		}
	})

	t.Run("BadRevisionRefused", func(t *testing.T) {
		set := func(v any) func(d map[string]any) { return func(d map[string]any) { d["revision"] = v } }
		for name, f := range map[string]func(d map[string]any){
			"zero":       set(0),
			"negative":   set(-1),
			"a string":   set("9"),
			"a fraction": set(1.5),
			"null":       set(nil),
			"missing":    func(d map[string]any) { delete(d, "revision") },
		} {
			drainRefusedRequest(t, name, drainEdited(t, f))
			drainRefusedResponse(t, name, receiptEdited(t, f))
		}
		d := drainOrder()
		d.Revision = 0
		if p, err := wire.EncodeRequest(wire.Request{Op: wire.OpDrain, Epoch: 3, Drain: &d}); !errors.Is(err, wire.ErrInvalid) || p != nil {
			t.Errorf("encoded revision 0: %v", err)
		}
	})

	t.Run("BadDeskConnsRefused", func(t *testing.T) {
		set := func(v any) func(d map[string]any) { return func(d map[string]any) { d["desk_conns"] = v } }
		sixteen := func(n int) []any {
			var l []any
			for i := 0; i < n; i++ {
				l = append(l, fmt.Sprintf("%02x", i+1)+strings.Repeat("e5", 31))
			}
			return l
		}
		for name, f := range map[string]func(d map[string]any){
			"empty list":      set([]any{}),
			"null":            set(nil),
			"missing":         func(d map[string]any) { delete(d, "desk_conns") },
			"17 entries":      set(sixteen(17)),
			"a duplicate":     set([]any{drainConnA, drainConnB, drainConnA}),
			"63 characters":   set([]any{drainConnA[:63]}),
			"65 characters":   set([]any{drainConnA + "a"}),
			"upper case":      set([]any{strings.ToUpper(drainConnA)}),
			"all zero":        set([]any{strings.Repeat("0", 64)}),
			"not hex":         set([]any{strings.Repeat("g", 64)}),
			"a number":        set([]any{12345678}),
			"a null entry":    set([]any{nil}),
			"a string":        set(drainConnA),
			"unknown member":  func(d map[string]any) { d["extra"] = "x" },
			"a redemption":    func(d map[string]any) { d["redemption"] = drainConnA },
			"wrong case":      func(d map[string]any) { d["Desk_Conns"] = d["desk_conns"]; delete(d, "desk_conns") },
			"the single form": func(d map[string]any) { d["desk_conn"] = drainConnA; delete(d, "desk_conns") },
		} {
			drainRefusedRequest(t, name, drainEdited(t, f))
		}
		for _, l := range [][]string{nil, {}, {drainConnA, drainConnA}, {drainConnA[:63]}, {strings.Repeat("0", 64)}} {
			d := drainOrder()
			d.DeskConns = l
			if p, err := wire.EncodeRequest(wire.Request{Op: wire.OpDrain, Epoch: 3, Drain: &d}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded desk_conns %d entries: %v", len(l), err)
			}
		}
	})

	t.Run("BadLaunchRefused", func(t *testing.T) {
		launch := func(f func(l map[string]any)) func(d map[string]any) {
			return func(d map[string]any) { f(sub(d, "launch")) }
		}
		set := func(v any) func(d map[string]any) { return func(d map[string]any) { d["launch"] = v } }
		cases := map[string]func(d map[string]any){
			"launch missing":        func(d map[string]any) { delete(d, "launch") },
			"launch null":           set(nil),
			"launch a string":       set(drainLaunch.Intent),
			"launch empty":          set(map[string]any{}),
			"launch list":           set([]any{}),
			"launch unknown member": launch(func(l map[string]any) { l["extra"] = 0 }),
			"epoch missing":         launch(func(l map[string]any) { delete(l, "role_epoch") }),
			"intent missing":        launch(func(l map[string]any) { delete(l, "launch_intent") }),
			"epoch 0":               launch(func(l map[string]any) { l["role_epoch"] = 0 }),
			"epoch negative":        launch(func(l map[string]any) { l["role_epoch"] = -1 }),
			"epoch a string":        launch(func(l map[string]any) { l["role_epoch"] = "3" }),
			"epoch null":            launch(func(l map[string]any) { l["role_epoch"] = nil }),
			"intent upper case":     launch(func(l map[string]any) { l["launch_intent"] = strings.Repeat("AB", 16) }),
			"intent 31":             launch(func(l map[string]any) { l["launch_intent"] = strings.Repeat("ab", 15) + "a" }),
			"intent 33":             launch(func(l map[string]any) { l["launch_intent"] = strings.Repeat("ab", 16) + "a" }),
			"intent not hex":        launch(func(l map[string]any) { l["launch_intent"] = strings.Repeat("g", 32) }),
			"intent a number":       launch(func(l map[string]any) { l["launch_intent"] = 44444444444444444 }),
			"intent null":           launch(func(l map[string]any) { l["launch_intent"] = nil }),
		}
		for name, f := range cases {
			drainRefusedRequest(t, name, drainEdited(t, f))
			drainRefusedResponse(t, name, receiptEdited(t, f))
		}
		for _, l := range []wire.LaunchID{{}, {Epoch: 0, Intent: drainLaunch.Intent}, {Epoch: 3}, {Epoch: 3, Intent: strings.Repeat("AB", 16)}, {Epoch: 3, Intent: strings.Repeat("ab", 17)}} {
			d := drainOrder()
			d.Launch = l
			if p, err := wire.EncodeRequest(wire.Request{Op: wire.OpDrain, Epoch: 3, Drain: &d}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded an order with launch %+v: %v", l, err)
			}
			rc := drainReceipt()
			rc.Launch = l
			if p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: &rc}); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded a receipt with launch %+v: %v", l, err)
			}
		}
	})

	t.Run("ReceiptOnlyOnOK", func(t *testing.T) {
		rc := drainReceipt()
		for name, r := range map[string]wire.Response{
			"a refusal":      {OK: false, Code: wire.CodeBusy, Text: "t", Drain: &rc},
			"with a status":  {OK: true, Drain: &rc, Status: &wire.Status{}},
			"with an inject": {OK: true, Drain: &rc, Inject: &wire.InjectResult{}},
		} {
			if p, err := wire.EncodeResponse(r); !errors.Is(err, wire.ErrInvalid) || p != nil {
				t.Errorf("encoded %s: %s, %v", name, p, err)
			}
		}
		drainRefusedResponse(t, "a refusal", []byte(`{"ok":false,"code":"busy","text":"t",`+drainReceiptJSON+`}`))
		drainRefusedResponse(t, "an ok with a refusal code", []byte(`{"ok":true,"code":"busy",`+drainReceiptJSON+`}`))
		drainRefusedResponse(t, "with an inject result", []byte(`{"ok":true,"inject":{"outcome":"delivered","reason":"none","written":"all"},`+drainReceiptJSON+`}`))
		p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: &rc})
		if err != nil {
			t.Fatal(err)
		}
		withStatus := mutate(t, p, func(m map[string]any) { m["status"] = map[string]any{"epoch": 3} })
		drainRefusedResponse(t, "with a status member", withStatus)
	})

	t.Run("BadCountsRefused", func(t *testing.T) {
		for _, key := range []string{"viewers", "tickets"} {
			for name, v := range map[string]any{"minus one": -1, "256": 256, "a string": "1", "null": nil, "a fraction": 0.5} {
				key, v := key, v
				drainRefusedResponse(t, key+" "+name, receiptEdited(t, func(d map[string]any) { d[key] = v }))
			}
			drainRefusedResponse(t, key+" missing", receiptEdited(t, func(d map[string]any) { delete(d, key) }))
		}
		for _, n := range []int{-1, 256} {
			for _, rc := range []wire.DrainReceipt{
				{RevokeID: drainID, Revision: 9, Launch: drainLaunch, Viewers: n},
				{RevokeID: drainID, Revision: 9, Launch: drainLaunch, Tickets: n},
			} {
				if p, err := wire.EncodeResponse(wire.Response{OK: true, Drain: &rc}); !errors.Is(err, wire.ErrInvalid) || p != nil {
					t.Errorf("encoded a receipt with a count of %d: %v", n, err)
				}
			}
		}
	})

	t.Run("UnchangedBytes", func(t *testing.T) {
		for _, c := range []struct {
			name string
			r    wire.Request
			want string
		}{
			{"ticket", wire.Request{Op: wire.OpTicket, Epoch: 7, Role: wire.RoleViewer, Ticket: boundTicket}, `{"op":"ticket","epoch":7,"role":"viewer","ticket":"` + boundTicket + `"}`},
			{"bound ticket", boundRequest(), `{"op":"ticket","epoch":7,"role":"viewer","ticket":"` + boundTicket + `",` + bindJSON + `}`},
			{"status", wire.Request{Op: wire.OpStatus, Epoch: 2, CommandID: "c-1"}, `{"op":"status","epoch":2,"command_id":"c-1"}`},
			{"inject", wire.Request{Op: wire.OpInject, Epoch: 2, MessageID: "m-1", Text: "hi"}, `{"op":"inject","epoch":2,"message_id":"m-1","text":"hi"}`},
		} {
			p, err := wire.EncodeRequest(c.r)
			if err != nil || string(p) != c.want {
				t.Errorf("%s request:\n got %s, %v\nwant %s", c.name, p, err, c.want)
			}
		}
		for _, c := range []struct {
			name string
			r    wire.Response
			want string
		}{
			{"ok", wire.Response{OK: true}, `{"ok":true}`},
			{"refusal", wire.Response{Code: wire.CodeBusy, Text: "t"}, `{"ok":false,"code":"busy","text":"t"}`},
		} {
			p, err := wire.EncodeResponse(c.r)
			if err != nil || string(p) != c.want {
				t.Errorf("%s response:\n got %s, %v\nwant %s", c.name, p, err, c.want)
			}
		}
		for _, name := range []string{"ticket-request.json", "inject-request.json"} {
			golden, err := os.ReadFile(filepath.Join("testdata", "canary", name))
			if err != nil {
				t.Fatal(err)
			}
			g, err := wire.DecodeRequest(golden)
			if err != nil || g.Drain != nil {
				t.Fatalf("%s: %+v, %v", name, g, err)
			}
			if again, err := wire.EncodeRequest(g); err != nil || !bytes.Equal(again, golden) {
				t.Fatalf("%s is not written as it was: %s, %v", name, again, err)
			}
		}
		if wire.ControlVersion != 1 {
			t.Errorf("control version %d", wire.ControlVersion)
		}
	})

	t.Run("StringRedacts", func(t *testing.T) {
		d, rc, r := drainOrder(), drainReceipt(), drainRequest()
		resp := wire.Response{OK: true, Drain: &rc}
		for _, s := range []string{
			fmt.Sprint(d), fmt.Sprintf("%v|%+v|%#v|%s", d, d, d, d), fmt.Sprintf("%v|%+v|%#v", &d, &d, &d),
			fmt.Sprint(rc), fmt.Sprintf("%v|%+v|%#v|%s", rc, rc, rc, rc), fmt.Sprintf("%v|%+v|%#v", &rc, &rc, &rc),
			fmt.Sprint(r), fmt.Sprintf("%v|%+v|%#v", r, r, r), fmt.Sprintf("%v|%+v|%#v", &r, &r, &r),
			fmt.Sprint(resp), fmt.Sprintf("%v|%+v|%#v", resp, resp, resp),
		} {
			for _, leak := range []string{
				drainConnA, drainConnA[:16], drainConnB[:16], strings.ToUpper(drainConnA[:16]), drainLaunch.Intent, drainLaunch.Intent[:16],
			} {
				if strings.Contains(s, leak) {
					t.Errorf("%.80q carries %.16q", s, leak)
				}
			}
		}
	})
}
