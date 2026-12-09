package rbjson

import (
	"reflect"
	"strings"
	"testing"
)

func TestWireRefusals(t *testing.T) {
	for _, tc := range []struct{ name, wire string }{
		{"bom", "\xef\xbb\xbf{}"},
		{"invalid UTF-8", "{\"\xff\":1}"},
		{"literal surrogate", "{\"s\":\"\xed\xa0\x80\"}"},
		{"isolated low surrogate", `{"s":"\udfff"}`},
		{"high surrogate at end", `{"s":"\ud800"}`},
		{"two high surrogates", `{"s":"\ud800\ud800"}`},
		{"surrogate before letter", `{"s":"\ud800\u0061"}`},
		{"nested duplicate", `{"a":[{"k":null,"\u006b":false}]}`},
		{"non-ASCII name", `{"é":0}`},
		{"escaped non-ASCII name", `{"\u0080":false}`},
		{"fraction", `{"x":-3.1}`},
		{"exponent", `{"x":1E+12}`},
		{"minus zero", `{"x":[-0]}`},
		{"below minimum", `{"n":-9007199254740992}`},
		{"above maximum", `{"n":9007199254740992}`},
		{"overflow", `{"n":123456789012345678901}`},
		{"nan", `{"n":NaN}`},
		{"infinity", `{"n":Infinity}`},
		{"minus infinity", `{"n":-Infinity}`},
		{"leading zero", `{"n":01}`},
		{"leading plus", `{"n":+1}`},
		{"missing digits", `{"n":-}`},
		{"empty", ""},
		{"array record", `[]`},
		{"scalar record", `false`},
		{"trailing object", `{} {}`},
		{"non-JSON space", "\u00a0{}"},
		{"unquoted name", `{x:1}`},
		{"no colon", `{"x" 1}`},
		{"no value", `{"x":}`},
		{"array comma", `{"x":[1,]}`},
		{"object comma", `{"x":1,}`},
		{"no comma", `{"x":[true false]}`},
		{"unterminated string", `{"x":"`},
		{"unterminated array", `{"x":[`},
		{"wrong delimiter", `{"x":[1}}`},
		{"invalid escape", `{"x":"\v"}`},
		{"short escape", `{"x":"\u000"}`},
		{"nonhex escape", `{"x":"\u0x41"}`},
		{"raw control", "{\"x\":\"\n\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if v, err := Parse([]byte(tc.wire)); err != ErrMalformed || v != nil {
				t.Fatalf("Parse = %v, %v; want nil, MALFORMED", v, err)
			}
		})
	}
}

func TestWireValues(t *testing.T) {
	got, err := Parse([]byte(" \r\t\n" + `{"\u0041":[{},[],true,null,"\ud800\udc00"],"a":-9007199254740991}` + " \r\t\n"))
	want := map[string]any{
		"A": []any{map[string]any{}, []any{}, true, nil, "\U00010000"},
		"a": int64(-9007199254740991),
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %#v, %v; want %#v", got, err, want)
	}
}

func TestCanonicalEscapesAndOrder(t *testing.T) {
	wire := `{"z":"","\u000b":"\u0000\u0008\u0009\u000a\u000b\u000c\u000d\u001E\/","Z":"\u007f\ufffd"}`
	want := `{"\u000b":"\u0000\b\t\n\u000b\f\r\u001e/","Z":"` + "\x7f\ufffd" + `","z":""}`
	got, err := Canonicalize([]byte(wire))
	if err != nil || string(got) != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestWireNestedArrays(t *testing.T) {
	const depth = 10000
	wire := `{"x":` + strings.Repeat("[", depth) + "0" + strings.Repeat("]", depth) + "}"
	got, err := Canonicalize([]byte(wire))
	if err != nil || string(got) != wire {
		t.Fatalf("nested arrays differ, err = %v", err)
	}
}

func TestDigestKinds(t *testing.T) {
	const wire = `{ "signature":1, "a":{"signature":2} }`
	for _, tc := range []struct {
		name     string
		digest   func([]byte) (string, error)
		preimage string
	}{
		{"record", RecordDigest, `{"a":{"signature":2}}`},
		{"body", BodyDigest, `{"a":{"signature":2},"signature":1}`},
		{"bytes", func(b []byte) (string, error) { return ByteDigest(b), nil }, wire},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.digest([]byte(wire))
			if want := ByteDigest([]byte(tc.preimage)); err != nil || got != want {
				t.Fatalf("digest = %s, %v; want %s", got, err, want)
			}
		})
	}
	for _, digest := range []func([]byte) (string, error){RecordDigest, BodyDigest} {
		if got, err := digest([]byte(`{"signature":{"x":1,"x":2}}`)); got != "" || err != ErrMalformed {
			t.Fatalf("malformed signature yielded %q, %v", got, err)
		}
	}
}
