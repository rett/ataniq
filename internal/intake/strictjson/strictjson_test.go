package strictjson

import (
	"strings"
	"testing"
)

type file struct {
	A int      `json:"a"`
	B []string `json:"b"`
	C *struct {
		D string `json:"d"`
	} `json:"c"`
}

var shape = Shape{
	Keys:     map[string][]string{"": {"a", "b", "c?"}, "c": {"d"}},
	MaxDepth: 2,
}

func TestDecodeAccepts(t *testing.T) {
	var f file
	if err := shape.Decode([]byte(` {"a":1,"b":["x"],"c":{"d":"y"}} `+"\n"), &f); err != nil {
		t.Fatal(err)
	}
	if f.A != 1 || len(f.B) != 1 || f.C == nil || f.C.D != "y" {
		t.Fatalf("decoded %+v", f)
	}
	f = file{}
	if err := shape.Decode([]byte(`{"b":[],"a":2}`), &f); err != nil || f.C != nil {
		t.Fatalf("without the optional key: %v %+v", err, f)
	}
}

func TestDecodeRefuses(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"nothing":               {``, "EOF"},
		"a list":                {`[]`, "not a JSON object"},
		"an unknown key":        {`{"a":1,"b":[],"x":1}`, `unknown key "x" in the file`},
		"a key in another case": {`{"A":1,"b":[]}`, `unknown key "A"`},
		"a key twice":           {`{"a":1,"a":2,"b":[]}`, `key "a" twice`},
		"an escaped key twice":  {`{"a":1,"\u0061":2,"b":[]}`, `key "a" twice`},
		"a missing key":         {`{"a":1}`, `key "b" missing`},
		"a missing inner key":   {`{"a":1,"b":[],"c":{}}`, `key "d" missing in c`},
		"a null":                {`{"a":null,"b":[]}`, "null at a"},
		"a null in a list":      {`{"a":1,"b":[null]}`, "null at b[]"},
		"an object for a list":  {`{"a":1,"b":{}}`, "an object where the format has none (b)"},
		"too deep":              {`{"a":1,"b":[["x"]]}`, "nested too deep"},
		"a second value":        {`{"a":1,"b":[]} {}`, "data after"},
		"a second bracket":      {`{"a":1,"b":[]}]`, "data after"},
		"cut off":               {`{"a":1,"b":[]`, "unexpected end"},
		"a wrong type":          {`{"a":"1","b":[]}`, "cannot unmarshal"},
		"not UTF-8":             {"{\"a\":1,\"b\":[\"\xff\"]}", "not UTF-8"},
	} {
		var f file
		err := shape.Decode([]byte(c.in), &f)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q in it", name, err, c.want)
		}
	}
}
