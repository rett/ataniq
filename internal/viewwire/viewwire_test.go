package viewwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
)

// minPayload is the shortest payload the holder's frame layer takes for typ.
func minPayload(t *testing.T, typ byte) int {
	t.Helper()
	for n := 0; n <= 64; n++ {
		if wire.Write(io.Discard, wire.ToClient, typ, make([]byte, n)) == nil {
			return n
		}
	}
	t.Fatalf("no payload of up to 64 bytes for %s", wire.TypeName(typ))
	return 0
}

// pattern is n bytes that are not all alike, so that a reordered or dropped
// part shows: a block of a prime length, repeated.
func pattern(n int, seed byte) []byte {
	block := make([]byte, 4099)
	for i := range block {
		block[i] = byte(i*7) ^ seed ^ byte(i>>5)
	}
	b := make([]byte, n)
	for off := 0; off < n; off += len(block) {
		copy(b[off:], block)
	}
	return b
}

// stream joins lines into the bytes of a stream.
func stream(lines ...[]byte) io.Reader {
	var b bytes.Buffer
	for _, l := range lines {
		b.Write(l)
		b.WriteByte('\n')
	}
	return &b
}

func mustFrame(t *testing.T, e *Encoder, typ byte, payload []byte) [][]byte {
	t.Helper()
	lines, err := e.Frame(typ, payload)
	if err != nil {
		t.Fatalf("encode %s of %d bytes: %v", wire.TypeName(typ), len(payload), err)
	}
	return lines
}

// goodLine is one well-formed line: a whole Output frame of 8 zero bytes.
const goodLine = `{"protocol":"ataniq.client/2","frame":"view","seq":1,"type":"output","part":0,"last":true,"data":"AAAAAAAAAAA="}`

func TestBoundDeskViewParams(t *testing.T) {
	const intent = "0123456789abcdef0123456789abcdef"
	const id = "launch/18446744073709551615/" + intent
	const valid = `{"v":2,"launch":"` + id + `"}`
	want := clientapi.DirectoryLaunch{Epoch: ^uint64(0), Intent: intent}
	if raw, err := OpenParams(want); err != nil || string(raw) != valid {
		t.Fatalf("params %s, %v", raw, err)
	}
	if got, err := DecodeOpenParams(json.RawMessage(valid)); err != nil || got != want {
		t.Fatalf("decoded %v, %v", got, err)
	}
	for _, l := range []clientapi.DirectoryLaunch{{}, {Intent: intent}, {Epoch: 1, Intent: intent[:31]}} {
		if raw, err := OpenParams(l); err == nil || raw != nil {
			t.Error("encoded an invalid selection")
		}
	}
	bad := []string{
		`{"v":1}`, `{"v":2}`, `{"v":2,"launch":null}`, `{"v":2,"launch":7}`,
		`{"v":2,"launch":{"epoch":7,"intent":"` + intent + `"}}`,
		valid + `{}`, valid[:len(valid)-1] + `,"extra":0}`,
		valid[:len(valid)-1] + `,"\u006caunch":"` + id + `"}`,
	}
	for _, version := range []string{`1`, `3`, `2.0`, `2e0`, `"2"`, `null`, `2,"v":2`} {
		bad = append(bad, strings.Replace(valid, ":2", ":"+version, 1))
	}
	for _, epoch := range []string{"", "0", "01", "+1", "-1", "1.0", "18446744073709551616"} {
		bad = append(bad, strings.Replace(valid, id, "launch/"+epoch+"/"+intent, 1))
	}
	for _, value := range []string{"", "1/" + intent, "launch/1/", id[:len(id)-1], id + "0", id + "/", strings.ToUpper(id), "launch/1/" + strings.ToUpper(intent)} {
		bad = append(bad, strings.Replace(valid, id, value, 1))
	}
	for _, raw := range bad {
		if got, err := DecodeOpenParams(json.RawMessage(raw)); !errors.Is(err, ErrLine) || got != (clientapi.DirectoryLaunch{}) || strings.Contains(err.Error(), intent) {
			t.Errorf("invalid params %q returned %v, %v", raw, got, err)
		}
	}
}

func TestViewWire(t *testing.T) {
	t.Run("RoundTripEveryType", func(t *testing.T) {
		// The table is wire's holder-to-client set, with wire's names.
		var want []byte
		for b := 0; b < 256; b++ {
			if !errors.Is(wire.Write(io.Discard, wire.ToClient, byte(b), nil), wire.ErrUnknownType) {
				want = append(want, byte(b))
			}
		}
		if len(want) != len(holderTypes) {
			t.Fatalf("wire has %d holder-to-client types, the table %d", len(want), len(holderTypes))
		}
		for _, typ := range want {
			name, ok := typeName(typ)
			if !ok || name != wire.TypeName(typ) {
				t.Errorf("type %q: name %q %v, wire's %q", typ, name, ok, wire.TypeName(typ))
			}
		}
		var e Encoder
		var lines [][]byte
		var frames []wire.Frame
		for i, typ := range want {
			lo := minPayload(t, typ)
			hi, _ := wire.Cap(typ)
			for _, n := range []int{lo, lo + 13, hi} {
				p := pattern(n, byte(i))
				lines = append(lines, mustFrame(t, &e, typ, p)...)
				frames = append(frames, wire.Frame{Type: typ, Payload: p})
			}
		}
		r := NewReader(stream(lines...))
		for i, want := range frames {
			got, err := r.Next()
			if err != nil {
				t.Fatalf("frame %d (%s of %d bytes): %v", i, wire.TypeName(want.Type), len(want.Payload), err)
			}
			if got.Type != want.Type || !bytes.Equal(got.Payload, want.Payload) {
				t.Fatalf("frame %d: %s of %d bytes, want %s of %d", i, wire.TypeName(got.Type), len(got.Payload), wire.TypeName(want.Type), len(want.Payload))
			}
		}
		if _, err := r.Next(); err != io.EOF {
			t.Fatalf("after the last frame: %v, want EOF", err)
		}
		// A type that is not holder-to-client is refused on encode.
		for _, typ := range []byte{wire.TypeHello, wire.TypeInput, wire.TypePaste, wire.TypeResize, wire.TypeDetach, wire.TypeRequest, wire.TypeResponse, 'x'} {
			if _, err := e.Frame(typ, []byte("{}")); !errors.Is(err, ErrLine) {
				t.Errorf("encode %q: %v", typ, err)
			}
		}
		// A payload over the cap of its type is refused on encode.
		if _, err := e.Frame(wire.TypeOutput, make([]byte, wire.MaxHolderPayload+1)); !errors.Is(err, ErrTooLarge) {
			t.Errorf("an output over its cap: %v", err)
		}
	})

	t.Run("SnapshotSplitsUnderLineCap", func(t *testing.T) {
		p := pattern(wire.MaxSnapshotPayload, 0x5c)
		var e Encoder
		lines := mustFrame(t, &e, wire.TypeSnapshot, p)
		if len(lines) < 2 {
			t.Fatalf("%d lines", len(lines))
		}
		for i, l := range lines {
			if len(l)+1 > clientapi.MaxResponseBytes || bytes.IndexByte(l, '\n') >= 0 {
				t.Fatalf("line %d is %d bytes", i, len(l))
			}
		}
		f, err := NewReader(stream(lines...)).Next()
		if err != nil || f.Type != wire.TypeSnapshot || !bytes.Equal(f.Payload, p) {
			t.Fatalf("reassembled %s of %d bytes, %v", wire.TypeName(f.Type), len(f.Payload), err)
		}
	})

	t.Run("StrictLines", func(t *testing.T) {
		if _, err := decodeLine([]byte(goodLine)); err != nil {
			t.Fatalf("the good line: %v", err)
		}
		bad := map[string]string{
			"Unknown":        strings.Replace(goodLine, `"data"`, `"x":1,"data"`, 1),
			"Missing":        strings.Replace(goodLine, `"last":true,`, ``, 1),
			"Repeated":       strings.Replace(goodLine, `"seq":1,`, `"seq":1,"seq":1,`, 1),
			"CaseFolded":     strings.Replace(goodLine, `"seq"`, `"Seq"`, 1),
			"Null":           strings.Replace(goodLine, `"last":true`, `"last":null`, 1),
			"NullData":       strings.Replace(goodLine, `"AAAAAAAAAAA="`, `null`, 1),
			"OtherProtocol":  strings.Replace(goodLine, `client/2`, `client/1`, 1),
			"NoPadding":      strings.Replace(goodLine, `AAAAAAAAAAA=`, `AAAAAAAAAAA`, 1),
			"ExtraPadding":   strings.Replace(goodLine, `AAAAAAAAAAA=`, `AAAAAAAAAAA==`, 1),
			"PaddingBits":    strings.Replace(goodLine, `AAAAAAAAAAA=`, `AAAAAAAAAAB=`, 1),
			"URLAlphabet":    strings.Replace(goodLine, `AAAAAAAAAAA=`, `-_AAAAAAAAA=`, 1),
			"EscapedNewline": strings.Replace(goodLine, `AAAAAAAAAAA=`, `AAAA\nAAAAAAA=`, 1),
			"Escape":         strings.Replace(goodLine, `"output"`, `"outp`+"\\"+`u0075t"`, 1),
			"Space":          strings.Replace(goodLine, `"seq":1`, `"seq": 1`, 1),
			"Order":          strings.Replace(goodLine, `"type":"output","part":0`, `"part":0,"type":"output"`, 1),
			"LeadingZero":    strings.Replace(goodLine, `"seq":1`, `"seq":01`, 1),
			"SeqZero":        strings.Replace(goodLine, `"seq":1`, `"seq":0`, 1),
			"SeqText":        strings.Replace(goodLine, `"seq":1`, `"seq":"1"`, 1),
			"LastText":       strings.Replace(goodLine, `"last":true`, `"last":"true"`, 1),
			"InputType":      strings.Replace(goodLine, `"output"`, `"input"`, 1),
			"HelloType":      strings.Replace(goodLine, `"output"`, `"hello"`, 1),
			"DetachType":     strings.Replace(goodLine, `"output"`, `"detach"`, 1),
			"ControlType":    strings.Replace(goodLine, `"output"`, `"request"`, 1),
			"UpperType":      strings.Replace(goodLine, `"output"`, `"Output"`, 1),
			"OtherFrame":     strings.Replace(goodLine, `"frame":"view"`, `"frame":"open"`, 1),
			"LFInside":       strings.Replace(goodLine, `,"part"`, "\n,\"part\"", 1),
			"Trailing":       goodLine + `{}`,
			"NotObject":      `[` + goodLine + `]`,
			"NotUTF8":        strings.Replace(goodLine, `"output"`, "\"outp\xffut\"", 1),
			"EndOnViewLine":  strings.Replace(goodLine, `"data"`, `"reason":"closing","data"`, 1),
		}
		for name, line := range bad {
			if _, err := decodeLine([]byte(line)); !errors.Is(err, ErrLine) {
				t.Errorf("%s: %v, want ErrLine", name, err)
			} else if strings.Contains(err.Error(), "AAAA") {
				t.Errorf("%s: the error holds the data: %v", name, err)
			}
		}
		// Through the reader, a bad line ends the stream for good.
		r := NewReader(stream([]byte(bad["Unknown"]), []byte(goodLine)))
		if _, err := r.Next(); !errors.Is(err, ErrLine) {
			t.Fatalf("reader: %v", err)
		}
		if _, err := r.Next(); !errors.Is(err, ErrLine) {
			t.Fatalf("reader after the error: %v", err)
		}
		// A line over the response cap is refused from its length.
		long := bytes.Repeat([]byte("a"), clientapi.MaxResponseBytes+8)
		if _, err := NewReader(stream(long)).Next(); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("a long line: %v", err)
		}
	})

	t.Run("SequenceAndParts", func(t *testing.T) {
		part := pattern(MaxPartBytes, 1)
		view := func(seq uint64, name string, p uint64, last bool, data []byte) []byte {
			return appendView(nil, seq, name, p, last, data)
		}
		pos := make([]byte, 8)
		cases := map[string][][]byte{
			"Gap":         {view(1, "output", 0, true, pos), view(3, "output", 0, true, pos)},
			"Repeat":      {view(1, "output", 0, true, pos), view(1, "output", 0, true, pos)},
			"StartsAt2":   {view(1, "output", 2, true, pos)},
			"PartSkipped": {view(1, "output", 0, false, part), view(2, "output", 2, true, pos)},
			"PartAgain":   {view(1, "output", 0, false, part), view(2, "output", 0, true, pos)},
			"TypeChange":  {view(1, "output", 0, false, part), view(2, "snapshot", 1, true, pos)},
			"EmptyPart":   {view(1, "output", 0, false, part), view(2, "output", 1, true, nil)},
			"EmptyFirst":  {view(1, "output", 0, false, nil), view(2, "output", 1, true, pos)},
			"EndInside":   {view(1, "output", 0, false, part), appendEnd(nil, 2, EndClosing)},
		}
		for name, lines := range cases {
			r := NewReader(stream(lines...))
			var err error
			for range lines {
				if _, err = r.Next(); err != nil {
					break
				}
			}
			if !errors.Is(err, ErrLine) {
				t.Errorf("%s: %v, want ErrLine", name, err)
			}
		}
		// A frame of two parts in order is whole.
		r := NewReader(stream(view(1, "output", 0, false, part), view(2, "output", 1, true, pos)))
		if f, err := r.Next(); err != nil || len(f.Payload) != len(part)+len(pos) {
			t.Fatalf("two parts: %d bytes, %v", len(f.Payload), err)
		}
		// A line after the end line is refused; the end line itself is read.
		r = NewReader(stream(appendEnd(nil, 1, EndHolderEnded), view(2, "output", 0, true, pos)))
		var end *EndError
		if _, err := r.Next(); !errors.As(err, &end) || end.Reason != EndHolderEnded {
			t.Fatalf("the end line: %v", err)
		}
		if _, err := r.Next(); !errors.Is(err, ErrLine) {
			t.Fatalf("a line after the end line: %v", err)
		}
		// The end of the stream after the end line is EOF.
		r = NewReader(stream(appendEnd(nil, 1, EndClosing)))
		r.Next()
		if _, err := r.Next(); err != io.EOF {
			t.Fatalf("after the end line: %v, want EOF", err)
		}
		// A stream that stops inside a frame is cut.
		r = NewReader(stream(view(1, "output", 0, false, part)))
		if _, err := r.Next(); err != io.ErrUnexpectedEOF {
			t.Fatalf("a cut frame: %v", err)
		}
		// The encoder writes nothing after its end line.
		var e Encoder
		if _, err := e.End(EndClosing); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Frame(wire.TypeOutput, pos); !errors.Is(err, ErrEnded) {
			t.Fatalf("a frame after the end: %v", err)
		}
		if _, err := e.End(EndClosing); !errors.Is(err, ErrEnded) {
			t.Fatalf("a second end: %v", err)
		}
	})

	t.Run("AssembledCapPerType", func(t *testing.T) {
		// Three parts of an Output frame pass its 1 MiB cap on the third:
		// the reader refuses it then and reads no line after it.
		pr, pw := io.Pipe()
		part := pattern(MaxPartBytes, 2)
		lines := [][]byte{
			appendView(nil, 1, "output", 0, false, part),
			appendView(nil, 2, "output", 1, false, part),
			appendView(nil, 3, "output", 2, false, part),
			appendView(nil, 4, "output", 3, true, part),
		}
		fourth := make(chan error, 1)
		go func() {
			for i, l := range lines {
				_, err := pw.Write(append(l, '\n'))
				if i == len(lines)-1 {
					fourth <- err
				}
				if err != nil {
					return
				}
			}
		}()
		_, err := NewReader(pr).Next()
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("a frame past its cap: %v", err)
		}
		pr.CloseWithError(errors.New("the test closed the stream"))
		if err := <-fourth; err == nil {
			t.Fatal("the reader read the line after the refused part")
		}
		// Per type: a Notice frame (cap 1 MiB) of three parts is refused
		// too; a Snapshot of the same size is not.
		var e Encoder
		big := pattern(wire.MaxHolderPayload+MaxPartBytes, 3)
		snap := mustFrame(t, &e, wire.TypeSnapshot, big)
		if f, err := NewReader(stream(snap...)).Next(); err != nil || len(f.Payload) != len(big) {
			t.Fatalf("a snapshot of %d bytes: %v", len(big), err)
		}
		notice := make([][]byte, len(snap))
		for i, l := range snap {
			notice[i] = bytes.Replace(l, []byte(`"type":"snapshot"`), []byte(`"type":"notice"`), 1)
		}
		if _, err := NewReader(stream(notice...)).Next(); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("a notice over its cap: %v", err)
		}
		// A frame under its type's minimum is refused by wire's reader, and
		// by the encoder.
		short := appendView(nil, 1, "modes", 0, true, []byte("{"))
		if _, err := NewReader(stream(short)).Next(); !errors.Is(err, ErrLine) {
			t.Fatalf("a modes frame of one byte: %v", err)
		}
		if _, err := e.Frame(wire.TypeModes, []byte("{")); !errors.Is(err, ErrLine) {
			t.Fatalf("encode a modes frame of one byte: %v", err)
		}
	})

	t.Run("EndCodesClosed", func(t *testing.T) {
		if len(EndReasons()) != 8 {
			t.Fatalf("%d reasons", len(EndReasons()))
		}
		for _, reason := range EndReasons() {
			var e Encoder
			lines := mustFrame(t, &e, wire.TypeOutput, make([]byte, 8))
			end, err := e.End(reason)
			if err != nil {
				t.Fatalf("%s: %v", reason, err)
			}
			r := NewReader(stream(append(lines, end)...))
			if _, err := r.Next(); err != nil {
				t.Fatal(err)
			}
			var ee *EndError
			if _, err := r.Next(); !errors.As(err, &ee) || ee.Reason != reason {
				t.Fatalf("%s: read %v", reason, err)
			}
		}
		for _, reason := range []string{"", "other", "Closing", "holder_ended", "closing "} {
			var e Encoder
			if _, err := e.End(reason); !errors.Is(err, ErrLine) {
				t.Errorf("encode %q: %v", reason, err)
			}
			line := `{"protocol":"ataniq.client/2","frame":"view-end","seq":1,"reason":"` + reason + `"}`
			if _, err := decodeLine([]byte(line)); !errors.Is(err, ErrLine) {
				t.Errorf("decode %q: %v", reason, err)
			}
		}
		// An end line has exactly its four members.
		for _, line := range []string{
			`{"protocol":"ataniq.client/2","frame":"view-end","seq":1}`,
			`{"protocol":"ataniq.client/2","frame":"view-end","seq":1,"reason":"closing","data":""}`,
		} {
			if _, err := decodeLine([]byte(line)); !errors.Is(err, ErrLine) {
				t.Errorf("decode %s: %v", line, err)
			}
		}
	})

	t.Run("OpenFrameAndAnswer", func(t *testing.T) {
		token := strings.Repeat("0f", 16)
		line, err := EncodeOpen("v1", token)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"protocol":"ataniq.client/2","frame":"open","request_id":"v1","kind":"view-stream","token":"` + token + `"}`
		if string(line) != want {
			t.Fatalf("open line %s, want %s", line, want)
		}
		for _, bad := range []string{"", strings.Repeat("a", 65), "a\x01"} {
			if _, err := EncodeOpen(bad, token); err == nil {
				t.Errorf("request ID %q taken", bad)
			}
		}
		if _, err := EncodeOpen("v1", strings.ToUpper(token)); err == nil {
			t.Error("a malformed token taken")
		}
		ok := `{"protocol":"ataniq.client/2","request_id":"v1","ok":true,"result":{"kind":"view-stream","conn":"0a1b2c3d"}}`
		if err := DecodeOpenAnswer([]byte(ok), "v1"); err != nil {
			t.Fatalf("ok: %v", err)
		}
		forbidden := `{"protocol":"ataniq.client/2","request_id":"v1","ok":false,"error":{"code":"forbidden","message":"the managed request is not authorized"}}`
		var re *RefusedError
		if err := DecodeOpenAnswer([]byte(forbidden), "v1"); !errors.As(err, &re) || re.Code != "forbidden" {
			t.Fatalf("forbidden: %v", err)
		}
		// clientapi answers a first line it cannot read with no request ID:
		// a refusal of this stream.
		noID := strings.Replace(forbidden, `"request_id":"v1"`, `"request_id":""`, 1)
		if err := DecodeOpenAnswer([]byte(noID), "v1"); !errors.As(err, &re) {
			t.Fatalf("a refusal without a request ID: %v", err)
		}
		unsupported := `{"protocol":"ataniq.client/2","request_id":"","ok":false,"error":{"code":"unsupported-protocol","message":"m","supported_protocols":["ataniq.client/2"]}}`
		if err := DecodeOpenAnswer([]byte(unsupported), "v1"); !errors.As(err, &re) || re.Code != "unsupported-protocol" {
			t.Fatalf("unsupported protocol: %v", err)
		}
		for name, line := range map[string]string{
			"OtherRequestOK":      strings.Replace(ok, `"v1"`, `"v2"`, 1),
			"OtherRequestRefusal": strings.Replace(forbidden, `"v1"`, `"v2"`, 1),
			"OkWithoutID":         strings.Replace(ok, `"request_id":"v1"`, `"request_id":""`, 1),
			"ControlKind":         strings.Replace(ok, `"view-stream"`, `"control"`, 1),
			"ExtraMember":         strings.Replace(ok, `"ok":true`, `"ok":true,"x":1`, 1),
			"ExtraResult":         strings.Replace(ok, `"conn":`, `"x":1,"conn":`, 1),
			"NullResult":          strings.Replace(ok, `{"kind":"view-stream","conn":"0a1b2c3d"}`, `null`, 1),
			"OkText":              strings.Replace(ok, `"ok":true`, `"ok":"true"`, 1),
			"BothMembers":         strings.Replace(ok, `}}`, `},"error":{"code":"forbidden","message":"m"}}`, 1),
			"OtherProtocol":       strings.Replace(ok, `client/2`, `client/1`, 1),
			"NotJSON":             `{"protocol":`,
			"BadCode":             strings.Replace(forbidden, `"forbidden"`, `"Forbidden!"`, 1),
		} {
			if err := DecodeOpenAnswer([]byte(line), "v1"); !errors.Is(err, ErrLine) {
				t.Errorf("%s: %v, want ErrLine", name, err)
			}
		}
		// Through the reader: the answer, then the lines of the stream.
		var e Encoder
		lines := mustFrame(t, &e, wire.TypeOutput, make([]byte, 8))
		r := NewReader(stream(append([][]byte{[]byte(ok)}, lines...)...))
		if err := r.OpenAnswer("v1"); err != nil {
			t.Fatal(err)
		}
		if f, err := r.Next(); err != nil || f.Type != wire.TypeOutput {
			t.Fatalf("after the answer: %v", err)
		}
	})

	t.Run("OpenAnswerConnIsADisplayID", func(t *testing.T) {
		answer := func(conn string) []byte {
			return []byte(`{"protocol":"ataniq.client/2","request_id":"v1","ok":true,"result":{"kind":"view-stream","conn":"` + conn + `"}}`)
		}
		for _, id := range []clientapi.ConnID{{0x0a, 0x1b, 0x2c, 0x3d}, {0xff, 0xff, 0xff, 0xff}, {0, 0, 0, 1}} {
			if err := DecodeOpenAnswer(answer(id.Short()), "v1"); err != nil {
				t.Errorf("conn %s: %v", id.Short(), err)
			}
		}
		for _, conn := range []string{"x", "", "0A1B2C3D", "0a1b2c3", "0a1b2c3d0", "0a1b2c3g", " 0a1b2c3", `0a1b2c3\n`, strings.Repeat("0f", 16)} {
			err := DecodeOpenAnswer(answer(conn), "v1")
			var re *RefusedError
			if !errors.Is(err, ErrLine) || errors.As(err, &re) {
				t.Errorf("conn %q: %v, want ErrLine", conn, err)
				continue
			}
			if conn != "" && strings.Contains(err.Error(), conn) {
				t.Errorf("conn %q: the text holds it: %v", conn, err)
			}
		}
	})

	t.Run("OpenRefusalCodesClosed", func(t *testing.T) {
		refusal := func(id, code string) []byte {
			extra := ""
			if code == "unsupported-protocol" {
				extra = `,"supported_protocols":["ataniq.client/2"]`
			}
			return []byte(`{"protocol":"ataniq.client/2","request_id":"` + id + `","ok":false,"error":{"code":"` + code + `","message":"m"` + extra + `}}`)
		}
		for _, code := range []string{"forbidden", "invalid-request", "unsupported-protocol", "too-large", "busy", "unauthorized"} {
			for _, id := range []string{"v1", ""} {
				err := DecodeOpenAnswer(refusal(id, code), "v1")
				var re *RefusedError
				if !errors.As(err, &re) || re.Code != code || err.Error() != "viewwire: the daemon refused the view stream ("+code+")" {
					t.Errorf("code %s, request ID %q: %v", code, id, err)
				}
			}
		}
		token := strings.Repeat("0f", 16)
		for _, code := range []string{token, "view-busy", "attach-busy", "internal", "unsupported-operation", "refused", "forbidden-x", "busy2"} {
			err := DecodeOpenAnswer(refusal("v1", code), "v1")
			var re *RefusedError
			if !errors.Is(err, ErrLine) || errors.As(err, &re) || strings.Contains(err.Error(), code) {
				t.Errorf("code %s: %v, want ErrLine without the code", code, err)
			}
			if code == token {
				for i := 0; i+8 <= len(token); i += 8 {
					if strings.Contains(err.Error(), token[i:i+8]) {
						t.Errorf("the text holds a piece of the token: %v", err)
					}
				}
			}
		}
		// Through the reader.
		r := NewReader(stream(refusal("v1", token)))
		if err := r.OpenAnswer("v1"); !errors.Is(err, ErrLine) {
			t.Fatalf("OpenAnswer of a refusal with a token for a code: %v", err)
		}
	})

	t.Run("ViewOpenStrict", func(t *testing.T) {
		launch := clientapi.DirectoryLaunch{Epoch: 7, Intent: strings.Repeat("ab", 16)}
		params, err := OpenParams(launch)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeOpenParams(params); err != nil || got != launch {
			t.Fatalf("open params: %v, %v", got, err)
		}
		for _, p := range []string{
			``, `null`, `[]`, `{}`, `{"v":2}`, `{"v":"1"}`, `{"v":1.0}`, `{"v":null}`, `{"V":1}`,
			`{"v":1,"v":1}`, `{"v":1,"x":0}`, `{"v":1}{}`,
		} {
			if _, err := DecodeOpenParams(json.RawMessage(p)); err == nil {
				t.Errorf("params %s taken", p)
			}
		}
		token := strings.Repeat("ab", 16)
		res, err := NewOpenResult(token)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(res)
		if err != nil || string(raw) != `{"v":1,"token":"`+token+`"}` {
			t.Fatalf("result %s, %v", raw, err)
		}
		if got, err := DecodeOpenResult(raw); err != nil || got != token {
			t.Fatalf("decode: %q, %v", got, err)
		}
		for _, s := range []string{fmt.Sprint(res), fmt.Sprintf("%v %+v %#v %s", res, res, res, res)} {
			if strings.Contains(s, token) {
				t.Fatalf("a formatted result holds the token: %s", s)
			}
		}
		for _, bad := range []string{
			strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("AB", 16), strings.Repeat("g", 32), "",
		} {
			if CheckToken(bad) == nil {
				t.Errorf("token %q taken", bad)
			}
			if _, err := NewOpenResult(bad); err == nil {
				t.Errorf("result with token %q made", bad)
			}
			if _, err := DecodeOpenResult(json.RawMessage(`{"v":1,"token":"` + bad + `"}`)); err == nil {
				t.Errorf("result with token %q decoded", bad)
			}
		}
		for _, r := range []string{
			`{"v":1}`, `{"token":"` + token + `"}`, `{"v":2,"token":"` + token + `"}`, `{"v":1,"token":null}`,
			`{"v":1,"token":"` + token + `","x":1}`, `{"v":1,"Token":"` + token + `"}`,
			`{"v":1,"token":"` + token + `","token":"` + token + `"}`,
		} {
			if _, err := DecodeOpenResult(json.RawMessage(r)); err == nil {
				t.Errorf("result %s decoded", r)
			}
		}
	})
}
