package peercred

import (
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func me() Sender {
	return Sender{PID: os.Getpid(), UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
}

func TestSenderCred(t *testing.T) {
	t.Run("SentCredentialsRead", func(t *testing.T) {
		a, b := pair(t)
		if err := SendCredentials(a, []byte("hello")); err != nil {
			t.Fatal(err)
		}
		got, s, err := ReadCredentialed(b, 5)
		if err != nil || string(got) != "hello" || s != me() {
			t.Fatalf("ReadCredentialed = %q, %+v, %v; want hello from %+v", got, s, err, me())
		}
	})

	// Data written before the receiver turned SO_PASSCRED on carries no
	// credentials: the kernel's answer then has process ID 0.
	t.Run("WithoutCredentialsRefused", func(t *testing.T) {
		a, b := pair(t)
		if _, err := a.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		if got, _, err := ReadCredentialed(b, 5); !errors.Is(err, ErrNoSenderCredentials) {
			t.Fatalf("ReadCredentialed = %q, %v; want ErrNoSenderCredentials", got, err)
		}
	})

	// Once the receiver asks, the kernel adds the writer's own credentials to
	// what it writes: a writer cannot leave them out.
	t.Run("KernelAddsCredentialsOncePassed", func(t *testing.T) {
		a, b := pair(t)
		if err := PassCredentials(b); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		if got, s, err := ReadCredentialed(b, 5); err != nil || s != me() || string(got) != "hello" {
			t.Fatalf("ReadCredentialed = %q, %+v, %v", got, s, err)
		}
	})

	t.Run("StopsAtN", func(t *testing.T) {
		a, b := pair(t)
		if err := SendCredentials(a, []byte("helloworld")); err != nil {
			t.Fatal(err)
		}
		if got, _, err := ReadCredentialed(b, 5); err != nil || string(got) != "hello" {
			t.Fatalf("ReadCredentialed = %q, %v", got, err)
		}
		rest := make([]byte, 16)
		b.SetReadDeadline(time.Now().Add(5 * time.Second))
		if k, err := b.Read(rest); err != nil || string(rest[:k]) != "world" {
			t.Fatalf("the rest = %q, %v", rest[:k], err)
		}
	})

	t.Run("EndOfStreamRefused", func(t *testing.T) {
		a, b := pair(t)
		if err := SendCredentials(a, []byte("hel")); err != nil {
			t.Fatal(err)
		}
		a.Close()
		if got, _, err := ReadCredentialed(b, 5); err == nil {
			t.Fatalf("ReadCredentialed = %q after the stream ended", got)
		}
	})

	// A descriptor passed with the credentials refuses the read, and the
	// receiver's copy is closed: the pipe's reader then sees its end.
	t.Run("DescriptorsRefusedAndClosed", func(t *testing.T) {
		a, b := pair(t)
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pr.Close()
		oob := append(unix.UnixRights(int(pw.Fd())), unix.UnixCredentials(&unix.Ucred{
			Pid: int32(os.Getpid()), Uid: uint32(os.Geteuid()), Gid: uint32(os.Getegid()),
		})...)
		if _, _, err := a.WriteMsgUnix([]byte("hello"), oob, nil); err != nil {
			t.Fatal(err)
		}
		pw.Close()
		if got, _, err := ReadCredentialed(b, 5); err == nil {
			t.Fatalf("ReadCredentialed = %q with a descriptor passed", got)
		}
		pr.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := pr.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("the passed descriptor stayed open: %v", err)
		}
	})

	t.Run("NotUnixRefused", func(t *testing.T) {
		x, y := net.Pipe()
		defer x.Close()
		defer y.Close()
		if err := SendCredentials(x, []byte("x")); !errors.Is(err, ErrNotUnix) {
			t.Errorf("SendCredentials: %v", err)
		}
		if _, _, err := ReadCredentialed(x, 1); !errors.Is(err, ErrNotUnix) {
			t.Errorf("ReadCredentialed: %v", err)
		}
		if err := PassCredentials(x); !errors.Is(err, ErrNotUnix) {
			t.Errorf("PassCredentials: %v", err)
		}
	})
}
