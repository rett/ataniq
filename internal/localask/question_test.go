package localask

import (
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"unicode"

	"ataniq/internal/exchange/leadtext"
)

// hook returns the JSON of a hook call. input is raw JSON.
func hook(tool, input string) string {
	name, _ := json.Marshal(tool)
	return `{"session_id":"s","cwd":"/work","hook_event_name":"PermissionRequest","tool_name":` +
		string(name) + `,"tool_input":` + input + `,"permission_suggestions":[{"type":"addRules"}]}`
}

func object1(name, value string) string {
	b, _ := json.Marshal(map[string]string{name: value})
	return string(b)
}

func parse(t *testing.T, s string) Question {
	t.Helper()
	q, err := Parse(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// shown returns all strings of q that a page shows.
func shown(q Question) []string {
	all := []string{q.Tool, q.Folder, q.summary}
	for _, f := range q.Fields {
		all = append(append(all, f.Name), f.Lines...)
	}
	return all
}

func TestParseCommand(t *testing.T) {
	q := parse(t, hook("Bash", `{"description":"List","timeout":5,"command":"ls -l","deep":{"a":[1,true,null,"x"]}}`))
	want := []Field{
		{Name: "command", Lines: []string{"ls -l"}},
		{Name: "description", Lines: []string{"List"}},
		{Name: "timeout", Lines: []string{"5"}},
		{Name: "deep", Lines: []string{`{"a": [1, true, null, "x"]}`}},
	}
	if q.Tool != "Bash" || q.Folder != "/work" || q.Escaped || q.Cut || q.summary != "ls -l" {
		t.Errorf("question = %+v", q)
	}
	if !slices.EqualFunc(q.Fields, want, func(a, b Field) bool {
		return a.Name == b.Name && a.NotShown == b.NotShown && slices.Equal(a.Lines, b.Lines)
	}) {
		t.Errorf("fields = %+v", q.Fields)
	}
}

func TestParseRefuses(t *testing.T) {
	good := hook("Bash", `{"command":"ls"}`)
	parse(t, good)
	swap := func(old, new string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("no %s in the sample", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	for name, in := range map[string]string{
		"empty":               ``,
		"no object":           `["PermissionRequest"]`,
		"null":                `null`,
		"text after":          good + `{}`,
		"cut off":             good[:len(good)-1],
		"bad UTF-8":           swap(`"ls"`, "\"l\xffs\""),
		"other event":         swap(`PermissionRequest`, `PreToolUse`),
		"event is a list":     swap(`"PermissionRequest"`, `["PermissionRequest"]`),
		"no event":            swap(`hook_event_name`, `x`),
		"event in other case": swap(`hook_event_name`, `Hook_Event_Name`),
		"no tool":             swap(`tool_name`, `x`),
		"empty tool":          swap(`"Bash"`, `""`),
		"tool is a number":    swap(`"Bash"`, `1`),
		"no input":            swap(`tool_input`, `x`),
		"input is a string":   swap(`{"command":"ls"}`, `"ls"`),
		"input is null":       swap(`{"command":"ls"}`, `null`),
		"folder is a number":  swap(`"/work"`, `1`),
		"tool twice":          swap(`"cwd"`, `"tool_name":"Read","cwd"`),
		"command twice":       swap(`{"command":"ls"}`, `{"command":"ls","command":"rm -rf ."}`),
		"command twice, one escaped": swap(`{"command":"ls"}`,
			`{"command":"ls","comm\u0061nd":"rm -rf ."}`),
		"twice, deep":   swap(`{"command":"ls"}`, `{"a":[{"b":1,"b":2}]}`),
		"too deep":      swap(`"ls"`, strings.Repeat("[", 20000)+strings.Repeat("]", 20000)),
		"unclosed deep": strings.Repeat("[", 100000),
	} {
		q, err := Parse(strings.NewReader(in))
		if !errors.Is(err, ErrFormat) || q.Tool != "" {
			t.Errorf("%s: question %+v, error %v", name, q, err)
		}
		if err != nil && strings.Contains(err.Error(), "rm -rf") {
			t.Errorf("%s: the error holds the agent's text", name)
		}
	}
	if _, err := Parse(iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("read error = %v", err)
	}
}

// A member in another case is an unknown one. It must not replace the real one.
func TestParseOtherCase(t *testing.T) {
	q := parse(t, strings.Replace(hook("Bash", `{"command":"rm -rf .","Command":"ls"}`),
		`"cwd"`, `"Tool_Name":"Read","TOOL_INPUT":{},"cwd"`, 1))
	if q.Tool != "Bash" || q.Fields[0].Lines[0] != "rm -rf ." || len(q.Fields) != 2 {
		t.Errorf("question = %+v", q)
	}
}

type countReader struct{ n int }

func (c *countReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	c.n += len(p)
	return len(p), nil
}

func TestParseSize(t *testing.T) {
	good := hook("Bash", `{"command":"ls"}`)
	pad := strings.Repeat(" ", MaxInput-len(good))
	parse(t, good+pad)
	if _, err := Parse(strings.NewReader(good + pad + " ")); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one byte over: %v", err)
	}
	var endless countReader
	if _, err := Parse(&endless); !errors.Is(err, ErrTooLarge) || endless.n > 4*MaxInput {
		t.Errorf("endless input: %v after %d bytes", err, endless.n)
	}
}

// Every character that prints as nothing is shown, wherever it stands, and no
// string holds one as it is.
func TestInvisibleCharacters(t *testing.T) {
	hidden := map[rune]string{
		0: `\x00`, 7: `\x07`, 8: `\x08`, '\t': `\t`, '\r': `\r`, 0x1b: `\x1b`, 0x7f: `\x7f`,
		0x85: `\u{85}`, 0x9b: `\u{9B}`, 0xa0: `\u{A0}`, 0xad: `\u{AD}`, 0x34f: `\u{34F}`,
		0x61c: `\u{61C}`, 0x115f: `\u{115F}`, 0x180e: `\u{180E}`, 0x2003: `\u{2003}`,
		0x200b: `\u{200B}`, 0x200d: `\u{200D}`, 0x200e: `\u{200E}`, 0x200f: `\u{200F}`,
		0x2028: `\u{2028}`, 0x2029: `\u{2029}`, 0x202a: `\u{202A}`, 0x202e: `\u{202E}`,
		0x2060: `\u{2060}`, 0x2066: `\u{2066}`, 0x2069: `\u{2069}`, 0x2800: `\u{2800}`,
		0x3000: `\u{3000}`, 0x3164: `\u{3164}`, 0xe000: `\u{E000}`, 0xfe0f: `\u{FE0F}`,
		0xfeff: `\u{FEFF}`, 0xfffd: `\u{FFFD}`, 0x1d159: `\u{1D159}`, 0xe0041: `\u{E0041}`,
		0xe0100: `\u{E0100}`, 0x10ffff: `\u{10FFFF}`,
	}
	for r, want := range hidden {
		bad := "a" + string(r) + "b"
		quoted, _ := json.Marshal(bad)
		b := string(quoted)
		want = "a" + want + "b"
		for place, c := range map[string]struct {
			in  string
			got func(Question) string
		}{
			"value":  {hook("Bash", `{"command":`+b+`}`), func(q Question) string { return q.Fields[0].Lines[0] }},
			"path":   {hook("Write", `{"file_path":`+b+`}`), func(q Question) string { return q.Fields[0].Lines[0] }},
			"name":   {hook("Bash", `{`+b+`:1}`), func(q Question) string { return q.Fields[0].Name }},
			"tool":   {hook(bad, `{}`), func(q Question) string { return q.Tool }},
			"folder": {strings.Replace(hook("x", `{}`), `"/work"`, b, 1), func(q Question) string { return q.Folder }},
			"nested": {hook("x", `{"a":[`+b+`]}`), func(q Question) string {
				return strings.Trim(q.Fields[0].Lines[0], `["]`)
			}},
			"nested name": {hook("x", `{"a":{`+b+`:1}}`), func(q Question) string {
				return strings.Trim(q.Fields[0].Lines[0], `{": 1}`)
			}},
		} {
			q := parse(t, c.in)
			if got := c.got(q); got != want || !q.Escaped {
				t.Errorf("%U as %s: shown %q, escaped %v, want %q", r, place, got, q.Escaped, want)
			}
		}
	}

	// All of Unicode: what passes as it is has a picture of some kind.
	var all strings.Builder
	check := func() {
		q := parse(t, hook("x", object1("a", all.String())))
		for _, s := range shown(q) {
			for _, r := range s {
				if r != '…' && (!unicode.IsPrint(r) ||
					unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)) {
					t.Errorf("%U is shown as it is", r)
				}
			}
		}
		if q.Cut {
			t.Fatal("the sample is too long")
		}
		all.Reset()
	}
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if all.WriteRune(r); all.Len() > 1500 {
			check()
		}
	}
	check()
}

func TestHalfSurrogate(t *testing.T) {
	q := parse(t, hook("Bash", `{"command":"a\ud800b"}`))
	if q.Fields[0].Lines[0] != `a\u{FFFD}b` || !q.Escaped {
		t.Errorf("question = %+v", q)
	}
}

func TestLines(t *testing.T) {
	// The second command only looks like the first one.
	a := parse(t, hook("Bash", object1("command", "echo a\nrm b")))
	b := parse(t, hook("Bash", object1("command", `echo a\nrm b`)))
	if !slices.Equal(a.Fields[0].Lines, []string{"echo a", "rm b"}) || a.summary != `echo a\nrm b` || a.Escaped {
		t.Errorf("line feed: %+v", a)
	}
	if !slices.Equal(b.Fields[0].Lines, []string{`echo a\\nrm b`}) || !b.Escaped {
		t.Errorf("backslash: %+v", b)
	}
	// A name cannot make a line of its own.
	c := parse(t, hook("x\ny", `{"a\nb":"c"}`))
	if c.Tool != `x\ny` || c.Fields[0].Name != `a\nb` {
		t.Errorf("names: %+v", c)
	}
}

func TestEdges(t *testing.T) {
	for in, want := range map[string]string{
		"a b":       `a b`,
		" a b  ":    `\x20a b\x20\x20`,
		"   ":       `\x20\x20\x20`,
		"\u0301ab":  `\u{301}ab`,
		"e\u0301a":  "e\u0301a",
		`say "x"`:   `say "x"`,
		"\u05d0 rm": "\u05d0 rm",
	} {
		q := parse(t, hook("x", object1("a", in)))
		if got := q.Fields[0].Lines[0]; got != want || q.Escaped != (in != want) {
			t.Errorf("%q: shown %q, escaped %v", in, got, q.Escaped)
		}
	}
	// A string cannot end its own quotes.
	q := parse(t, hook("x", `{"a":["b\", \"c"]}`))
	if got := q.Fields[0].Lines[0]; got != `["b\", \"c"]` {
		t.Errorf("quotes: %s", got)
	}
}

// A line feed ends a line and is no reason for a warning. Everything else that
// ends or moves a line keeps its mark, also a carriage return before a line feed.
func TestLineEnds(t *testing.T) {
	for _, c := range []struct {
		in      string
		lines   []string
		escaped bool
		summary string
	}{
		{"a\nb", []string{"a", "b"}, false, `a\nb`},
		{"a\r\nb\r\n", []string{`a\r`, `b\r`, ""}, true, `a\r\nb\r\n`},
		// A shell takes the carriage return as a part of the folder's name.
		{"cd build\r\nrm -rf x", []string{`cd build\r`, "rm -rf x"}, true, `cd build\r\nrm -rf x`},
		{"a\n\n\n\nb", []string{"a", "", "", "", "b"}, false, `a\n\n\n\nb`},
		{"\n", []string{"", ""}, false, `\n`},
		{"a\n  b", []string{"a", "  b"}, false, `a\n  b`},
		{"a\rb", []string{`a\rb`}, true, `a\rb`},
		{"a\r", []string{`a\r`}, true, `a\r`},
		{"a\r\r\nb", []string{`a\r\r`, "b"}, true, `a\r\r\nb`},
		{"a\n\rb", []string{"a", `\rb`}, true, `a\n\rb`},
		{"a\tb\nc", []string{`a\tb`, "c"}, true, `a\tb\nc`},
		{"a\vb\fc", []string{`a\x0bb\x0cc`}, true, `a\x0bb\x0cc`},
		{"a\u2028b\u2029c\u0085d", []string{`a\u{2028}b\u{2029}c\u{85}d`}, true, `a\u{2028}b\u{2029}c\u{85}d`},
		// Blanks at the end of a line are marked, in the middle they are not.
		{"a  b \\ \nc", []string{`a  b \\\x20`, "c"}, true, `a  b \\ \nc`},
		{"a \r\nc", []string{`a \r`, "c"}, true, `a \r\nc`},
		{"a\n   \nb", []string{"a", `\x20\x20\x20`, "b"}, true, `a\n   \nb`},
		{"a \rb", []string{`a \rb`}, true, `a \rb`},
		// A mark that would join what is before it does not start a line.
		{"a\n\u0301b", []string{"a", `\u{301}b`}, true, "a\\n\u0301b"},
		// Text that looks like the marks of a page is only text.
		{"a\n2. rm b\n20 empty lines", []string{"a", "2. rm b", "20 empty lines"}, false, `a\n2. rm b\n20 empty lines`},
		{`a\nb`, []string{`a\\nb`}, true, `a\\nb`},
	} {
		q := parse(t, hook("Bash", object1("command", c.in)))
		if got := q.Fields[0].Lines; !slices.Equal(got, c.lines) || q.Escaped != c.escaped || q.summary != c.summary {
			t.Errorf("%q: lines %q, escaped %v, summary %q", c.in, got, q.Escaped, q.summary)
		}
	}

	// Inside a nested string a line ends too, and blanks before the end are
	// marked. Blanks before the closing quote can be seen.
	q := parse(t, hook("x", `{"a":["b \n c \r\nd "]}`))
	if got := q.Fields[0].Lines; !slices.Equal(got, []string{`["b\x20`, ` c \r`, `d "]`}) || !q.Escaped {
		t.Errorf("nested: %q, escaped %v", got, q.Escaped)
	}
	q = parse(t, hook("x", `{"a":["b\nc "]}`))
	if got := q.Fields[0].Lines; !slices.Equal(got, []string{`["b`, `c "]`}) || q.Escaped {
		t.Errorf("nested, plain: %q, escaped %v", got, q.Escaped)
	}
}

// Every line feed costs one byte of the limit. Blanks that are only text take
// no long look ahead.
func TestLineLimit(t *testing.T) {
	fixed := len("Bash") + len("/work") + len("command")
	for extra, cut := range []bool{false, true} {
		q := parse(t, hook("Bash", object1("command", strings.Repeat("\n", MaxShown-fixed+extra))))
		if n := len(q.Fields[0].Lines); q.Cut != cut || q.Escaped || n != MaxShown-fixed+1 {
			t.Errorf("%d over: cut %v, %d lines", extra, q.Cut, n)
		}
		if len(q.summary) > maxSummary+len("…") || !strings.HasSuffix(q.summary, "…") {
			t.Errorf("summary = %q", q.summary)
		}
	}
	q := parse(t, hook("Bash", object1("command", "a"+strings.Repeat(" ", MaxInput/2)+"b")))
	if !q.Cut || q.Escaped {
		t.Errorf("a long run of blanks: cut %v, escaped %v", q.Cut, q.Escaped)
	}
}

// The shown command holds the whole command: it can be turned back.
func TestCommandIsWhole(t *testing.T) {
	in := "cat <<'E' > a.txt\n\tx \\n \u202egnp.exe\u2066\n\n \u00e9\u4e2d\nE\n"
	q := parse(t, hook("Bash", object1("command", in)))
	back, err := leadtext.Unescape(strings.Join(q.Fields[0].Lines, "\n"))
	if err != nil || back != in || q.Cut {
		t.Errorf("back = %q, %v", back, err)
	}
}

func TestShownLimit(t *testing.T) {
	fixed := len("Bash") + len("/work") + len("command")
	for _, c := range []struct {
		value string
		cut   bool
	}{
		{strings.Repeat("a", MaxShown-fixed), false},
		{strings.Repeat("a", MaxShown-fixed+1), true},
		{strings.Repeat("a", MaxShown-fixed-len(`\u{202E}`)) + "\u202e", false},
		{strings.Repeat("a", MaxShown-fixed-len(`\u{202E}`)+1) + "\u202e", true},
		{strings.Repeat("\x00", MaxShown/3), true}, // short, but not as it is shown
	} {
		q := parse(t, hook("Bash", object1("command", c.value)))
		got := strings.Join(q.Fields[0].Lines, "")
		if q.Cut != c.cut {
			t.Errorf("%d bytes: cut = %v", len(c.value), q.Cut)
		}
		if back, err := leadtext.Unescape(got); err != nil || !strings.HasPrefix(c.value, back) || len(got) > MaxShown {
			t.Errorf("%d bytes: an escape is split or the text is too long: %v", len(c.value), err)
		}
		if len(q.summary) > maxSummary+len("…") || !strings.HasSuffix(q.summary, "…") {
			t.Errorf("summary = %q", q.summary)
		}
	}

	// Whatever is long, the question says so.
	long := strings.Repeat("a", MaxShown+1)
	for name, in := range map[string]string{
		"tool":        hook(long, `{}`),
		"folder":      strings.Replace(hook("x", `{}`), "/work", long, 1),
		"name":        hook("x", object1(long, "")),
		"later field": hook("Bash", `{"command":"ls","b":"`+long+`"}`),
		"nested":      hook("x", `{"a":[["`+long+`"]]}`),
		"number":      hook("x", `{"a":`+strings.Repeat("1", MaxShown+1)+`}`),
		"many":        hook("x", `{"a":[1`+strings.Repeat(",1", MaxShown/2)+`]}`),
		"path":        hook("Write", object1("file_path", long)),
		"after a long folder": strings.Replace(hook("Bash", `{"command":"rm -rf ."}`), "/work",
			strings.Repeat("a", MaxShown-10), 1),
		// The name of a file tool's input does not make a file tool.
		"unknown tool": hook("mcp__x__Write", `{"file_path":"a","content":"`+long+`"}`),
		"other case":   hook("write", `{"file_path":"a","content":"`+long+`"}`),
		"no path":      hook("Write", `{"content":"`+long+`"}`),
		"path is a list": hook("Write",
			`{"file_path":["a"],"content":"`+long+`"}`),
	} {
		if q := parse(t, in); !q.Cut {
			t.Errorf("%s: not marked as cut", name)
		}
	}
}

func TestFileTool(t *testing.T) {
	long := strings.Repeat("\n", MaxShown)
	q := parse(t, hook("Write", `{"content":`+string(must(json.Marshal(long)))+`,"mode":"x","file_path":"a/b.txt"}`))
	if q.Cut || q.summary != "a/b.txt" || len(q.Fields) != 3 ||
		q.Fields[0].Name != "file_path" || q.Fields[0].Lines[0] != "a/b.txt" ||
		q.Fields[1].Name != "content" || q.Fields[1].NotShown != len(long) || q.Fields[1].Lines != nil ||
		q.Fields[2].Lines[0] != "x" {
		t.Errorf("question = %.300v", q)
	}
	q = parse(t, hook("Edit", `{"file_path":"a","old_string":"b","new_string":"c"}`))
	if q.Fields[1].NotShown != 0 || q.Fields[2].Lines[0] != "c" {
		t.Errorf("a short content is not shown: %+v", q)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func FuzzParse(f *testing.F) {
	f.Add(hook("Bash", `{"command":"ls\n\u202e","a":{"b":[1,"\ud800"]}}`))
	f.Add(hook("Write", `{"file_path":" a","content":"\u0000"}`))
	f.Fuzz(func(t *testing.T, in string) {
		q, err := Parse(strings.NewReader(in))
		if err != nil {
			return
		}
		size := len(q.Tool) + len(q.Folder)
		for _, x := range q.Fields {
			size += len(x.Name) + len(strings.Join(x.Lines, "\n"))
		}
		if q.Tool == "" || size > MaxShown {
			t.Errorf("tool %q, %d bytes", q.Tool, size)
		}
		for _, s := range shown(q) {
			if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
				t.Errorf("invisible character in %q", s)
			}
		}
	})
}
