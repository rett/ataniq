package verify

import (
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/exchange/sandboxplan"
)

// ShellGate returns the gate that runs command as /bin/sh -c COMMAND inside
// the verification sandbox, under the given name. The name must pass
// [sandboxplan.ValidName] ([a-z0-9][a-z0-9-]{0,62}), and the command must not
// be empty or hold a NUL byte or a newline. It is the one rule for a gate
// written as a name and a shell command, as the command line and a project's
// policy file give one.
func ShellGate(name, command string) (Gate, error) {
	if !sandboxplan.ValidName(name) {
		return Gate{}, errors.New("verify: a gate's name is a lower-case letter or digit followed by letters, digits or dashes")
	}
	if command == "" || strings.ContainsAny(command, "\x00\n") {
		return Gate{}, fmt.Errorf("verify: gate %s: the command must not be empty or hold a NUL byte or a newline", name)
	}
	return Gate{Name: name, Argv: []string{"/bin/sh", "-c", command}}, nil
}
