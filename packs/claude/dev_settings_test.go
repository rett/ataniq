package claude_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The dev profile's files for one exact build. Nothing embeds them.
const devProfile = "sandbox/dev/2.1.351/"

// hookShells are the shells the guard hook is tested under: the shell tests'
// setting (tests/testshell_test.go), which is $ATANIQ_TEST_SH or else /bin/sh,
// and dash when the host has it.
func hookShells(t *testing.T) []string {
	t.Helper()
	sh := os.Getenv("ATANIQ_TEST_SH")
	if sh == "" {
		sh = "/bin/sh"
	}
	if !filepath.IsAbs(sh) || filepath.Clean(sh) != sh {
		t.Fatalf("ATANIQ_TEST_SH=%q is not a clean absolute path", sh)
	}
	if _, err := exec.LookPath(sh); err != nil {
		t.Fatalf("the test shell: %v", err)
	}
	shells := []string{sh}
	const dash = "/usr/bin/dash"
	if _, err := exec.LookPath(dash); err == nil && sh != dash {
		shells = append(shells, dash)
	}
	return shells
}

func TestDevGuardHook(t *testing.T) {
	const (
		word  = "ataniqguardprobe"
		limit = 1 << 20 // each line counts its newline
	)
	call := func(command string) string {
		return `{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + command + `"}}`
	}
	sized := func(n int) string {
		return call(strings.Repeat("a", n-len(call(""))))
	}
	var every []byte
	for b := range 256 {
		every = append(every, byte(b))
	}
	type hookCase struct{ name, input, reason string } // no reason: allowed
	cases := []hookCase{
		{"an ordinary call", call("git status"), ""},
		{"a final newline", call("git status") + "\n", ""},
		{"several lines", "{\n\t\"tool_name\": \"Read\"\r\n}\n\n", ""},
		{"escapes and shell text", call(`printf '%s\\n' \"$HOME\" \u0001 * ; exit 2 #`), ""},
		{"text beyond ASCII", call("echo \u00e9 \u20ac \U0001f600 \x7f"), ""},
		{"a part of the word", call("echo ataniqguard probe"), ""},
		{"the word in capitals", call("echo ATANIQGUARDPROBE"), ""},
		{"the largest input", sized(limit - 1), ""},

		{"the word", call("echo " + word), "test word"},
		{"the word inside another", call("echo x" + word + "x"), "test word"},
		{"the word for another tool", `{"tool_name":"Write","tool_input":{"content":"` + word + `"}}`, "test word"},
		{"the word on a later line", "{\n\"a\":\n\"" + word + "\"\n}\n", "test word"},
		{"the word with a NUL inside", call("ataniqguard\x00probe"), "test word"},

		{"empty", "", "empty"},
		{"only newlines", "\n\n", "empty"},
		{"cut short", strings.TrimSuffix(call("git status"), "}}"), "cut short"},
		{"a list", `["git status"]`, "not a JSON object"},
		{"plain text", "git status\n", "not a JSON object"},

		{"one byte too many", sized(limit), "size limit"},
		{"too many bytes over two lines", "{\n" + strings.Repeat("a", limit/2) + "\n" + strings.Repeat("a", limit/2) + "\n}", "size limit"},

		{"every byte", string(every), "not JSON text"},
		{"an executable's first bytes", "\x7fELF\x02\x01\x01\x00\x00", "not JSON text"},
		{"NUL bytes alone", strings.Repeat("\x00", 64), "empty"},
		{"a byte that is never UTF-8", call("echo \xff"), "not JSON text"},
	}
	for b := byte(1); b < ' '; b++ {
		if b != '\t' && b != '\n' && b != '\r' {
			cases = append(cases, hookCase{"control byte " + string('a'+rune(b)/26) + string('a'+rune(b)%26), call("echo " + string(rune(b))), "not JSON text"})
		}
	}

	hook, err := filepath.Abs(devProfile + "guard-hook")
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range hookShells(t) {
		// The hook reads bytes whatever locale the lead has.
		for _, locale := range []string{"C", "C.UTF-8"} {
			for _, c := range cases {
				if locale != "C" && len(c.input) > limit/2 {
					continue
				}
				t.Run(filepath.Base(sh)+"/"+locale+"/"+c.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
					defer cancel()
					cmd := exec.CommandContext(ctx, sh, hook)
					// No PATH: the hook runs no program.
					cmd.Env = []string{"LC_ALL=" + locale, "PATH=/nonexistent"}
					cmd.Stdin = strings.NewReader(c.input)
					var stdout, stderr bytes.Buffer
					cmd.Stdout, cmd.Stderr = &stdout, &stderr
					err := cmd.Run()
					if c.reason == "" {
						// Output could decide the call. Silence leaves it to the rules.
						if err != nil || stdout.Len()+stderr.Len() != 0 {
							t.Fatalf("not allowed in silence: %v, stdout %q, stderr %q", err, &stdout, &stderr)
						}
						return
					}
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), c.reason) {
						t.Fatalf("got %v, stdout %q, stderr %q; want exit status 2 and %q", err, &stdout, &stderr, c.reason)
					}
				})
			}
		}
	}
}

// A hook whose standard input cannot be read at all denies too.
func TestDevGuardHookUnreadableStdin(t *testing.T) {
	for _, sh := range hookShells(t) {
		dir, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(sh, devProfile+"guard-hook")
		cmd.Stdin = dir
		err = cmd.Run()
		dir.Close()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("%s: a folder as the input: %v, want exit status 2", sh, err)
		}
	}
}

func TestDevGuardHookShebang(t *testing.T) {
	b, err := os.ReadFile(devProfile + "guard-hook")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("#!/bin/sh\n")) || slices.Contains(b, '\r') {
		t.Error("the hook does not start with #!/bin/sh, or holds a carriage return")
	}
}
