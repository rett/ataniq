package verify

import (
	"reflect"
	"strings"
	"testing"
)

// TestShellGate holds the rule of a gate written as a name and a shell
// command: each refusal, and the value of an accepted one.
func TestShellGate(t *testing.T) {
	refused := []struct{ why, name, command string }{
		{"empty name", "", "make test"},
		{"upper-case name", "Test", "make test"},
		{"name starting with a dash", "-test", "make test"},
		{"name with a slash", "a/b", "make test"},
		{"name with a blank", "a b", "make test"},
		{"name with an equals sign", "a=b", "make test"},
		{"name over 63 bytes", strings.Repeat("a", 64), "make test"},
		{"empty command", "test", ""},
		{"command with a NUL", "test", "make\x00test"},
		{"command with a newline", "test", "make test\nrm -rf x"},
		{"command that is only a newline", "test", "\n"},
	}
	for _, c := range refused {
		if g, err := ShellGate(c.name, c.command); err == nil {
			t.Errorf("%s: accepted as %+v", c.why, g)
		}
	}
	accepted := []struct{ name, command string }{
		{"test", "make test"},
		{"a", "x"},
		{"0-go-test", `sh scripts/go-tool.sh test ./... -run 'A|B'`},
		{strings.Repeat("a", 63), " leading and trailing blanks stay "},
	}
	for _, c := range accepted {
		g, err := ShellGate(c.name, c.command)
		if err != nil {
			t.Errorf("%q=%q: %v", c.name, c.command, err)
			continue
		}
		want := Gate{Name: c.name, Argv: []string{"/bin/sh", "-c", c.command}}
		if !reflect.DeepEqual(g, want) {
			t.Errorf("%q=%q: got %+v, want %+v", c.name, c.command, g, want)
		}
		if err := validateGates([]Gate{g}); err != nil {
			t.Errorf("%q=%q: the gate is not valid for a run: %v", c.name, c.command, err)
		}
	}
}
