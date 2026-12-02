//go:build linux

package launchhandoff

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// marker is the test secret: 32 obvious test bytes.
var marker = bytes.Repeat([]byte{0x5a}, SecretSize)

func markerArray() [SecretSize]byte {
	var a [SecretSize]byte
	copy(a[:], marker)
	return a
}

// markerForms are the ways a secret could be written: raw, hex in both cases,
// and both base64 alphabets.
func markerForms() []string {
	h := hex.EncodeToString(marker)
	return []string{
		string(marker), h, strings.ToUpper(h),
		base64.StdEncoding.EncodeToString(marker), base64.URLEncoding.EncodeToString(marker),
		base64.RawStdEncoding.EncodeToString(marker), base64.RawURLEncoding.EncodeToString(marker),
	}
}

// pair makes a pair whose two ends the test closes.
func pair(t *testing.T) (l, h *os.File) {
	t.Helper()
	l, h, err := Pair()
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	t.Cleanup(func() { l.Close(); h.Close() })
	return l, h
}

// pollable returns a duplicate of f that takes deadlines, as the holder makes
// of its standard input.
func pollable(t *testing.T, f *os.File) *os.File {
	t.Helper()
	fd, err := unix.FcntlInt(uintptr(fdOf(t, f)), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		t.Fatal(err)
	}
	p := os.NewFile(uintptr(fd), "pollable")
	t.Cleanup(func() { p.Close() })
	return p
}

func fdOf(t *testing.T, f *os.File) int {
	t.Helper()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	fd := -1
	rc.Control(func(u uintptr) { fd = int(u) })
	return fd
}

// rawSend sends one message on f with the descriptors as one SCM_RIGHTS
// message, or none.
func rawSend(t *testing.T, f *os.File, data []byte, fds ...int) {
	t.Helper()
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	if err := unix.Sendmsg(fdOf(t, f), data, oob, nil, unix.MSG_NOSIGNAL); err != nil {
		t.Fatalf("sendmsg: %v", err)
	}
}

// rawRecv reads one message of f without waiting, and closes what it received.
func rawRecv(t *testing.T, f *os.File) (data []byte, nfds int, err error) {
	t.Helper()
	buf, oob := make([]byte, 256), make([]byte, unix.CmsgSpace(16*4))
	n, oobn, _, _, err := unix.Recvmsg(fdOf(t, f), buf, oob, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	if err != nil {
		return nil, 0, err
	}
	msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
	for i := range msgs {
		fds, _ := unix.ParseUnixRights(&msgs[i])
		for _, fd := range fds {
			unix.Close(fd)
		}
		nfds += len(fds)
	}
	return buf[:n], nfds, nil
}

// openFDs counts the descriptors of the process.
func openFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(ents)
}

// openPTY opens a real pseudo-terminal pair: the master of /dev/ptmx and its
// slave, unlocked.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	master = os.NewFile(uintptr(fd), "ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	sfd, err := unix.Open("/dev/pts/"+strconv.Itoa(n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open the slave: %v", err)
	}
	slave = os.NewFile(uintptr(sfd), "pts")
	t.Cleanup(func() { slave.Close() })
	return master, slave
}

// aPipe returns the two descriptors of a pipe, which the test closes.
func aPipe(t *testing.T) (r, w int) {
	t.Helper()
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(p[0]); unix.Close(p[1]) })
	return p[0], p[1]
}

func handoffBytes(n int) []byte {
	b := append([]byte{Version}, marker...)
	for len(b) < n {
		b = append(b, 0x5a)
	}
	return b[:n]
}

// refused fails the test unless err is a refusal of the package, and unless
// the descriptors are as they were.
func refused(t *testing.T, what string, err error, fdsBefore int) {
	t.Helper()
	if !errors.Is(err, ErrRefused) {
		t.Errorf("%s: %v, want a refusal", what, err)
	}
	if n := openFDs(t); n != fdsBefore {
		t.Errorf("%s: %d descriptors open, were %d: a received one was not closed", what, n, fdsBefore)
	}
}

func TestLaunchHandoff(t *testing.T) {
	t.Run("ReadyThenOneMessageOneDescriptor", func(t *testing.T) {
		l, h := pair(t)
		hp := pollable(t, h)
		master, _ := openPTY(t)
		if err := SendReady(h); err != nil {
			t.Fatalf("SendReady: %v", err)
		}
		if err := AwaitReady(l, 5*time.Second); err != nil {
			t.Fatalf("AwaitReady: %v", err)
		}
		secret := markerArray()
		if err := SendHandoff(l, &secret, master); err != nil {
			t.Fatalf("SendHandoff: %v", err)
		}
		if !bytes.Equal(secret[:], marker) {
			t.Error("SendHandoff changed the caller's secret")
		}
		rawSend(t, l, []byte("second"))
		got, m, err := ReceiveHandoff(hp, 5*time.Second)
		if err != nil {
			t.Fatalf("ReceiveHandoff: %v", err)
		}
		defer m.Close()
		if !bytes.Equal(got[:], marker) {
			t.Error("the received secret is not the one sent")
		}
		want, err := unix.IoctlGetInt(fdOf(t, master), unix.TIOCGPTN)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := unix.IoctlGetInt(fdOf(t, m), unix.TIOCGPTN); err != nil || n != want {
			t.Errorf("the received descriptor is terminal %d (%v), want the master of %d", n, err, want)
		}
		if fl, err := unix.FcntlInt(uintptr(fdOf(t, m)), unix.F_GETFD, 0); err != nil || fl&unix.FD_CLOEXEC == 0 {
			t.Errorf("the received descriptor has no close-on-exec: %v", err)
		}
		// The second message was not read by the same call.
		if data, n, err := rawRecv(t, hp); err != nil || string(data) != "second" || n != 0 {
			t.Errorf("the next message is %q with %d descriptors (%v), want the second", data, n, err)
		}
	})

	t.Run("ShortMessageRefused", func(t *testing.T) {
		master, _ := openPTY(t)
		mfd := fdOf(t, master)
		for _, n := range []int{HandoffSize - 1, HandoffSize + 1, 0} {
			l, h := pair(t)
			hp := pollable(t, h)
			before := openFDs(t)
			rawSend(t, l, handoffBytes(n), mfd)
			secret, m, err := ReceiveHandoff(hp, 5*time.Second)
			if m != nil || !allZero(secret[:]) {
				t.Errorf("a handoff of %d bytes gave a master or a secret", n)
			}
			refused(t, "a handoff of "+strconv.Itoa(n)+" bytes", err, before)
		}
		for _, b := range [][]byte{{Version}, {Version, CodeReady, 0}, {}} {
			l, h := pair(t)
			before := openFDs(t)
			rawSend(t, h, b)
			refused(t, "a ready of "+strconv.Itoa(len(b))+" bytes", AwaitReady(l, 5*time.Second), before)
		}
	})

	t.Run("TwoDescriptorsRefused", func(t *testing.T) {
		r, w := aPipe(t)
		for _, fds := range [][]int{{r, w}, {}} {
			l, h := pair(t)
			hp := pollable(t, h)
			before := openFDs(t)
			rawSend(t, l, handoffBytes(HandoffSize), fds...)
			_, m, err := ReceiveHandoff(hp, 5*time.Second)
			if m != nil {
				t.Error("a master was returned")
			}
			refused(t, strconv.Itoa(len(fds))+" descriptors", err, before)
		}
	})

	t.Run("TruncatedRefused", func(t *testing.T) {
		master, _ := openPTY(t)
		mfd := fdOf(t, master)
		r, w := aPipe(t)
		cases := []struct {
			what string
			data []byte
			fds  []int
		}{
			{"data over the buffer", handoffBytes(dataRoom + 8), []int{mfd}},
			{"rights over the control buffer", handoffBytes(HandoffSize), []int{mfd, r, w}},
		}
		for _, c := range cases {
			l, h := pair(t)
			hp := pollable(t, h)
			before := openFDs(t)
			rawSend(t, l, c.data, c.fds...)
			_, m, err := ReceiveHandoff(hp, 5*time.Second)
			if m != nil {
				t.Errorf("%s: a master was returned", c.what)
			}
			if !errors.Is(err, ErrTruncated) {
				t.Errorf("%s: %v, want truncated", c.what, err)
			}
			refused(t, c.what, err, before)
		}
		// The ready too.
		l, h := pair(t)
		before := openFDs(t)
		rawSend(t, h, bytes.Repeat([]byte{Version}, dataRoom+1))
		err := AwaitReady(l, 5*time.Second)
		if !errors.Is(err, ErrTruncated) {
			t.Errorf("a long ready: %v, want truncated", err)
		}
		refused(t, "a long ready", err, before)
	})

	t.Run("NotAMasterRefused", func(t *testing.T) {
		_, slave := openPTY(t)
		r, _ := aPipe(t)
		file, err := os.Create(filepath.Join(t.TempDir(), "plain"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		for what, fd := range map[string]int{"a pipe": r, "a regular file": fdOf(t, file), "a terminal slave": fdOf(t, slave)} {
			l, h := pair(t)
			hp := pollable(t, h)
			before := openFDs(t)
			rawSend(t, l, handoffBytes(HandoffSize), fd)
			secret, m, err := ReceiveHandoff(hp, 5*time.Second)
			if m != nil || !allZero(secret[:]) {
				t.Errorf("%s: a master or a secret was returned", what)
			}
			if !errors.Is(err, ErrNotMaster) {
				t.Errorf("%s: %v, want not a master", what, err)
			}
			refused(t, what, err, before)
		}
		// A real master with an all-zero secret is refused, and closed.
		master, _ := openPTY(t)
		l, h := pair(t)
		hp := pollable(t, h)
		before := openFDs(t)
		rawSend(t, l, make([]byte, HandoffSize-1+1), fdOf(t, master))
		_, m, err := ReceiveHandoff(hp, 5*time.Second)
		if m != nil {
			t.Error("a master was returned")
		}
		if !errors.Is(err, ErrVersion) && !errors.Is(err, ErrZeroSecret) {
			t.Errorf("a zero message: %v", err)
		}
		refused(t, "a zero message", err, before)
		zero := append([]byte{Version}, make([]byte, SecretSize)...)
		rawSend(t, l, zero, fdOf(t, master))
		_, m, err = ReceiveHandoff(hp, 5*time.Second)
		if m != nil || !errors.Is(err, ErrZeroSecret) {
			t.Errorf("a zero secret: %v", err)
		}
		refused(t, "a zero secret", err, before)
		// And SendHandoff sends nothing for a zero secret.
		var zs [SecretSize]byte
		if err := SendHandoff(l, &zs, master); !errors.Is(err, ErrZeroSecret) {
			t.Errorf("SendHandoff of a zero secret: %v", err)
		}
		if _, _, err := rawRecv(t, hp); !errors.Is(err, unix.EAGAIN) {
			t.Errorf("a zero secret was sent: %v", err)
		}
	})

	t.Run("WrongReadyRefused", func(t *testing.T) {
		r, _ := aPipe(t)
		for _, c := range []struct {
			what string
			data []byte
			fds  []int
		}{
			{"version 2", []byte{2, CodeReady}, nil},
			{"another code", []byte{Version, 2}, nil},
			{"a descriptor", []byte{Version, CodeReady}, []int{r}},
		} {
			l, h := pair(t)
			before := openFDs(t)
			rawSend(t, h, c.data, c.fds...)
			refused(t, c.what, AwaitReady(l, 5*time.Second), before)
		}
		// End of file.
		l, h := pair(t)
		h.Close()
		if err := AwaitReady(l, 5*time.Second); !errors.Is(err, ErrNoMessage) {
			t.Errorf("end of file: %v", err)
		}
		// Nothing sent within a short timeout.
		l, _ = pair(t)
		if err := AwaitReady(l, 20*time.Millisecond); !errors.Is(err, ErrNoMessage) {
			t.Errorf("silence: %v", err)
		}
		// A file that takes no deadline: the holder's own blocking end.
		_, h = pair(t)
		if _, _, err := ReceiveHandoff(h, time.Second); !errors.Is(err, ErrNoDeadline) {
			t.Errorf("a blocking end: %v", err)
		}
	})

	t.Run("PeerGoneEndsTheWait", func(t *testing.T) {
		l, h := pair(t)
		done := make(chan error, 1)
		go func() { done <- AwaitReady(l, time.Minute) }()
		h.Close()
		select {
		case err := <-done:
			if !errors.Is(err, ErrNoMessage) {
				t.Errorf("AwaitReady after the holder closed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("AwaitReady did not end when the holder closed its end")
		}

		l, h = pair(t)
		hp := pollable(t, h)
		h.Close()
		type got struct {
			m   *os.File
			err error
		}
		done2 := make(chan got, 1)
		go func() {
			_, m, err := ReceiveHandoff(hp, time.Minute)
			done2 <- got{m, err}
		}()
		l.Close()
		select {
		case g := <-done2:
			if g.m != nil || !errors.Is(g.err, ErrNoMessage) {
				t.Errorf("ReceiveHandoff after the launcher closed: %v", g.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("ReceiveHandoff did not end when the launcher closed its end")
		}
	})

	t.Run("ImportsAreTheTwo", func(t *testing.T) {
		checkImports(t)
		// Every refusal, fed the marker, holds none of its forms.
		var errs []error
		l, h := pair(t)
		hp := pollable(t, h)
		r, _ := aPipe(t)
		for _, c := range []struct {
			data []byte
			fds  []int
		}{
			{handoffBytes(HandoffSize - 1), []int{r}},
			{handoffBytes(HandoffSize + 1), []int{r}},
			{append([]byte{2}, marker...), []int{r}},
			{handoffBytes(HandoffSize), []int{r}},
			{handoffBytes(HandoffSize), nil},
			{handoffBytes(dataRoom + 1), []int{r}},
		} {
			rawSend(t, l, c.data, c.fds...)
			_, _, err := ReceiveHandoff(hp, 5*time.Second)
			errs = append(errs, err)
		}
		for _, b := range [][]byte{marker[:2], marker[:3], marker, {}} {
			rawSend(t, h, b)
			errs = append(errs, AwaitReady(l, 5*time.Second))
		}
		errs = append(errs, AwaitReady(l, time.Millisecond))
		errs = append(errs, ErrSize, ErrVersion, ErrRights, ErrTruncated, ErrNoMessage, ErrNotMaster, ErrZeroSecret, ErrNoDeadline, ErrSocket)
		for i, err := range errs {
			if !errors.Is(err, ErrRefused) {
				t.Errorf("error %d: %v is not a refusal", i, err)
				continue
			}
			for _, f := range markerForms() {
				if strings.Contains(err.Error(), f) {
					t.Errorf("error %d holds a form of the marker: %q", i, err.Error())
				}
			}
			if strings.ContainsAny(err.Error(), "Z") {
				t.Errorf("error %d holds a byte of a message: %q", i, err.Error())
			}
		}
	})
}
