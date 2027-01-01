package localask

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"ataniq/internal/exchange/leadtext"
)

// object is a JSON object with its members in the order they came.
type object []member

type member struct {
	name  string
	value any // string, json.Number, bool, nil, object or []any
}

func (o object) get(name string) any {
	for _, m := range o {
		if m.name == name {
			return m.value
		}
	}
	return nil
}

// text collects agent text in its shown form, up to left more bytes. It never
// splits an escape. Once something did not fit, cut is set and nothing more is
// added. A raw line feed in it is always a break that write added.
type text struct {
	strings.Builder
	left    int
	cut     bool
	escaped bool
}

func (t *text) add(s string) {
	if t.cut || len(s) > t.left {
		t.cut = true
		return
	}
	t.WriteString(s)
	t.left -= len(s)
}

type style int

const (
	oneLine style = iota // a line feed is only an escape
	lines                // a line feed is an escape and then a break
	quoted               // as lines, inside the quotes of a nested string
)

func (t *text) write(s string, as style) {
	start := len(s) - len(strings.TrimLeft(s, " "))
	end := len(strings.TrimRight(s, " "))
	for i, r := range s {
		if t.cut {
			return
		}
		plain := string(r)
		shown := leadtext.Escape(plain)
		switch {
		case r == ' ' && as != quoted && (i < start || i >= end):
			shown = `\x20` // nobody sees a blank at the edge of a value
		case r == utf8.RuneError, // may stand for half a surrogate pair, which JSON can hold
			r == 0x1D159,                       // a musical sign without a picture
			i == 0 && unicode.Is(unicode.M, r): // would join what stands before the value
			shown = fmt.Sprintf(`\u{%X}`, r)
		case r == '"' && as == quoted:
			shown = `\"`
		}
		if shown != plain {
			t.escaped = true
		}
		if r == '\n' && as != oneLine {
			shown += "\n"
		}
		t.add(shown)
	}
}

// value writes a JSON value: a string as it is, anything else as JSON whose
// strings are escaped as write does it.
func (t *text) value(v any) {
	if s, ok := v.(string); ok {
		t.write(s, lines)
		return
	}
	t.nested(v)
}

func (t *text) nested(v any) {
	switch v := v.(type) {
	case nil:
		t.add("null")
	case bool:
		t.add(strconv.FormatBool(v))
	case json.Number:
		t.add(v.String())
	case string:
		t.add(`"`)
		t.write(v, quoted)
		t.add(`"`)
	case []any:
		t.add("[")
		for i, e := range v {
			if i > 0 {
				t.add(", ")
			}
			t.nested(e)
		}
		t.add("]")
	case object:
		t.add("{")
		for i, m := range v {
			if i > 0 {
				t.add(", ")
			}
			t.nested(m.name)
			t.add(": ")
			t.nested(m.value)
		}
		t.add("}")
	default:
		t.cut = true // never show less than there is without saying so
	}
}
