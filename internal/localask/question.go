package localask

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// MaxInput is the most bytes of JSON that Parse takes.
	MaxInput = 256 << 10
	// MaxShown is the most bytes of agent text that a question shows, escapes
	// included. An ordinary JSON of that much text is below MaxInput: no escape
	// there has more than twice the bytes of what is shown for it.
	MaxShown = 64 << 10

	maxSummary = 160
)

var (
	// ErrTooLarge means that the JSON is over MaxInput. TooLong is the result
	// to give the client.
	ErrTooLarge = errors.New("localask: the question is too large")
	// ErrFormat means that the JSON is not a permission question. The error
	// never holds a word of the JSON.
	ErrFormat = errors.New("localask: not a permission question")
)

// Question is what an agent asks, in the form the user sees. Only Parse makes
// a valid one.
type Question struct {
	Tool   string
	Folder string // where the client works, empty if it did not say
	Fields []Field

	// Escaped says that a character is shown as an escape: \t, \r, \xNN,
	// \u{HEX}, \\ for a backslash, \" for a quote inside a nested string, or \n
	// for a line feed in the tool's name, the folder or a field's name.
	Escaped bool
	// Cut says that the text is over MaxShown and ends early.
	Cut bool

	summary string
}

// Field is one input of the tool.
type Field struct {
	Name string
	// Lines is the value, split at each line feed, which is not shown. A
	// carriage return is shown, also before a line feed: a shell takes it as
	// part of the command.
	Lines []string
	// NotShown is the size in bytes of a value that is left out, or 0. Only a
	// known file tool has one, and never for the path.
	NotShown int
}

// Whole says that the question shows all that the agent asks. No other question
// can be allowed.
func (q Question) Whole() bool {
	return !q.Cut && !slices.ContainsFunc(q.Fields, func(f Field) bool { return f.NotShown > 0 })
}

// fileTools names the input with the path for the client's own file tools. There
// a content that is too long is left out as a whole, so that the user still sees
// the path and the other fields. An unknown tool never gets that.
var fileTools = map[string]string{
	"Read":         "file_path",
	"Write":        "file_path",
	"Edit":         "file_path",
	"MultiEdit":    "file_path",
	"NotebookEdit": "notebook_path",
}

// Parse reads the JSON of a client's permission hook. It ignores members it
// does not know, and it refuses an object that names a member twice, because
// the client could take the other one.
func Parse(r io.Reader) (Question, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxInput+1))
	if err != nil {
		return Question{}, fmt.Errorf("localask: reading the question: %w", err)
	}
	if len(data) > MaxInput {
		return Question{}, ErrTooLarge
	}
	// json.Valid also limits the depth, which the token reader does not.
	if !utf8.Valid(data) || !json.Valid(data) {
		return Question{}, fmt.Errorf("%w: not valid JSON", ErrFormat)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	v, err := readValue(d)
	if err != nil {
		return Question{}, err
	}
	top, ok := v.(object)
	if !ok {
		return Question{}, fmt.Errorf("%w: not an object", ErrFormat)
	}
	if top.get("hook_event_name") != "PermissionRequest" {
		return Question{}, fmt.Errorf("%w: another hook event", ErrFormat)
	}
	tool, _ := top.get("tool_name").(string)
	if tool == "" {
		return Question{}, fmt.Errorf("%w: no tool name", ErrFormat)
	}
	input, ok := top.get("tool_input").(object)
	if !ok {
		return Question{}, fmt.Errorf("%w: the tool input is not an object", ErrFormat)
	}
	folder, ok := top.get("cwd").(string)
	if !ok && top.get("cwd") != nil {
		return Question{}, fmt.Errorf("%w: the folder is not a string", ErrFormat)
	}
	return newQuestion(tool, folder, input), nil
}

func readValue(d *json.Decoder) (any, error) {
	tok, err := d.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: not valid JSON", ErrFormat)
	}
	switch tok {
	case json.Delim('['):
		list := []any{}
		for d.More() {
			v, err := readValue(d)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err = d.Token()
		return list, err
	case json.Delim('{'):
		obj := object{}
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, fmt.Errorf("%w: not valid JSON", ErrFormat)
			}
			if seen[name] {
				return nil, fmt.Errorf("%w: a member is named twice", ErrFormat)
			}
			seen[name] = true
			v, err := readValue(d)
			if err != nil {
				return nil, err
			}
			obj = append(obj, member{name, v})
		}
		_, err = d.Token()
		return obj, err
	}
	return tok, nil
}

func newQuestion(tool, folder string, input object) Question {
	first := fileTools[tool]
	path, _ := input.get(first).(string)
	file := path != ""
	if !file {
		first = "command"
	}
	if i := slices.IndexFunc(input, func(m member) bool { return m.name == first }); i > 0 {
		input = slices.Concat(input[i:i+1], input[:i], input[i+1:])
	}

	t := text{left: MaxShown}
	part := func(write func()) string {
		start := t.Len()
		write()
		return t.String()[start:]
	}
	var q Question
	q.Tool = part(func() { t.write(tool, oneLine) })
	q.Folder = part(func() { t.write(folder, oneLine) })
	for i, m := range input {
		if t.cut {
			break
		}
		f := Field{Name: part(func() { t.write(m.name, oneLine) })}
		if file && i > 0 {
			f.NotShown = sizeOver(m.value, t.left)
		}
		if f.NotShown == 0 {
			f.Lines = strings.Split(part(func() { t.value(m.value) }), "\n")
		}
		q.Fields = append(q.Fields, f)
	}
	q.Escaped, q.Cut = t.escaped, t.cut
	if len(input) > 0 {
		s := text{left: maxSummary, flat: true}
		s.value(input[0].value)
		q.summary = s.String()
		if s.cut {
			q.summary += "…"
		}
	}
	return q
}

// sizeOver returns 0 if v can be shown in left bytes, else its size.
func sizeOver(v any, left int) int {
	full := text{left: math.MaxInt}
	full.value(v)
	if full.Len() <= left {
		return 0
	}
	if s, ok := v.(string); ok {
		return len(s)
	}
	return full.Len()
}

func (q Question) clone() Question {
	q.Fields = slices.Clone(q.Fields)
	for i := range q.Fields {
		q.Fields[i].Lines = slices.Clone(q.Fields[i].Lines)
	}
	return q
}
