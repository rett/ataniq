//go:build linux && ataniq_devlaunch

package main

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/wire"
)

func TestDevRefusedLine(t *testing.T) {
	long := strings.Repeat("a", 32) // 32 hex digits
	b64 := strings.Repeat("Qz", 25) // 50 base64 characters
	for _, c := range []struct{ name, step, text, want string }{
		{"plain", "validate-config", "the file's workspace is not the projects file's", "refused at validate-config: the file's workspace is not the projects file's"},
		{"control bytes", "check", "a\x00b\x1b[31mc\nd", "refused at check: a b [31mc d"},
		{"hex run cut", "check", "digest " + long + " differs", "refused at check: digest <cut> differs"},
		{"base64 run cut", "check", "value " + b64 + " end", "refused at check: value <cut> end"},
		{"short word kept", "check", "abc123 ok", "refused at check: abc123 ok"},
		{"path kept", "resolve-sources", "missing: /srv/state/mailbox/lead", "refused at resolve-sources: missing: /srv/state/mailbox/lead"},
	} {
		if got := devRefusedLine(c.step, c.text); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := devRefusedLine("x", strings.Repeat("-", 1000)); len(got) > len("refused at x: ")+devRefusedMax {
		t.Errorf("a long text is %d bytes", len(got))
	}
}

// The journal line is one non-blocking send on the holder's stream, carrying the
// failing step and the error text of the managed error, and nothing for another
// error.
func TestDevRefusedAtSendsOneLine(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	w, r := os.NewFile(uintptr(fds[0]), "w"), os.NewFile(uintptr(fds[1]), "r")
	defer w.Close()
	defer r.Close()
	out := holderOut{w: w}

	devRefusedAt(out, errors.New("not a managed error"))
	devRefusedAt(out, &sandboxstart.ManagedError{Reason: wire.StartNotQualified, Step: "validate-config", Err: errors.New("the inputs fail")})
	buf := make([]byte, 512)
	n, err := r.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(buf[:n]), "ataniq-holder: dev: refused at validate-config: the inputs fail\n"; got != want {
		t.Errorf("the journal got %q, want %q", got, want)
	}

	// An unknown step name is not repeated.
	devRefusedAt(out, &sandboxstart.ManagedError{Reason: wire.StartNotQualified, Step: "Bad Step!", Err: errors.New("x")})
	n, err = r.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(buf[:n]), "ataniq-holder: dev: refused at ?: x\n"; got != want {
		t.Errorf("the journal got %q, want %q", got, want)
	}
}
