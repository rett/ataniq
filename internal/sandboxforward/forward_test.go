package sandboxforward

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const patience = 20 * time.Second

// socketPath is a socket name short enough for a Unix address, whatever the
// length of TMPDIR.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "f")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

// serveSocket runs handle on every connection to a new listener at path,
// until the returned function or the end of the test.
func serveSocket(t *testing.T, path string, handle func(*net.UnixConn)) (stop func()) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns []*net.UnixConn
		wg    sync.WaitGroup
	)
	wg.Go(func() {
		for {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			wg.Go(func() {
				defer c.Close()
				handle(c)
			})
		}
	})
	stop = sync.OnceFunc(func() {
		ln.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	t.Cleanup(stop)
	return stop
}

func echo(c *net.UnixConn) {
	io.Copy(c, c)
	c.CloseWrite()
}

func start(t *testing.T, path string) *Forwarder {
	t.Helper()
	f, err := Listen(0, path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.Serve()
	}()
	t.Cleanup(func() {
		f.Close()
		<-done
	})
	return f
}

func dial(t *testing.T, f *Forwarder) *net.TCPConn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", f.Addr().String(), patience)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(patience))
	return c.(*net.TCPConn)
}

func roundTrip(c net.Conn, message []byte) error {
	written := make(chan error, 1)
	go func() {
		_, err := c.Write(message)
		written <- err
	}()
	got := make([]byte, len(message))
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if !bytes.Equal(got, message) {
		return io.ErrUnexpectedEOF
	}
	return <-written
}

// ends reports whether the forwarder ended c without sending anything.
func ends(t *testing.T, c net.Conn) {
	t.Helper()
	n, err := c.Read(make([]byte, 1))
	if n != 0 || err == nil || os.IsTimeout(err) {
		t.Fatalf("read %d bytes, error %v, want the connection ended", n, err)
	}
}

func TestListenRefuses(t *testing.T) {
	for _, c := range []struct {
		port int
		path string
	}{{0, ""}, {0, "relative/s"}, {0, "@abstract"}, {-1, "/s"}, {65536, "/s"}} {
		if f, err := Listen(c.port, c.path); err == nil {
			f.Close()
			t.Errorf("Listen(%d, %q) took it", c.port, c.path)
		}
	}
}

func TestEchoBothWays(t *testing.T) {
	path := socketPath(t)
	serveSocket(t, path, echo)
	f := start(t, path)
	if ip := f.Addr().(*net.TCPAddr).IP.String(); ip != "127.0.0.1" {
		t.Fatalf("listens on %s", ip)
	}
	c := dial(t, f)
	for _, message := range [][]byte{[]byte("one"), bytes.Repeat([]byte{0, 1, 0xff}, 1<<20)} {
		if err := roundTrip(c, message); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHalfCloseByClient(t *testing.T) {
	path := socketPath(t)
	serveSocket(t, path, func(c *net.UnixConn) {
		got, err := io.ReadAll(c)
		if err != nil {
			return
		}
		c.Write(append([]byte("after the end of "), got...))
	})
	c := dial(t, start(t, path))
	if _, err := c.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "after the end of request" {
		t.Fatalf("read %q, error %v", got, err)
	}
}

func TestHalfCloseBySocket(t *testing.T) {
	path := socketPath(t)
	heard := make(chan string, 1)
	serveSocket(t, path, func(c *net.UnixConn) {
		c.Write([]byte("greeting"))
		c.CloseWrite()
		got, _ := io.ReadAll(c)
		heard <- string(got)
	})
	c := dial(t, start(t, path))
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "greeting" {
		t.Fatalf("read %q, error %v", got, err)
	}
	if _, err := c.Write([]byte("answer after the end")); err != nil {
		t.Fatal(err)
	}
	c.CloseWrite()
	select {
	case s := <-heard:
		if s != "answer after the end" {
			t.Fatalf("the socket heard %q", s)
		}
	case <-time.After(patience):
		t.Fatal("the socket heard nothing")
	}
}

// A socket that answers and closes while the client still sends: the answer
// arrives whole.
func TestReplyOfSocketThatClosedEarly(t *testing.T) {
	path := socketPath(t)
	reply := bytes.Repeat([]byte("no "), 1000)
	serveSocket(t, path, func(c *net.UnixConn) {
		io.ReadFull(c, make([]byte, 1))
		c.Write(reply)
	})
	f := start(t, path)
	for range 20 {
		c := dial(t, f)
		written := make(chan struct{})
		go func() {
			defer close(written)
			c.Write(make([]byte, 4<<20))
			c.CloseWrite()
		}()
		got, err := io.ReadAll(c)
		if err != nil || !bytes.Equal(got, reply) {
			t.Fatalf("read %d of %d bytes, error %v", len(got), len(reply), err)
		}
		<-written
		c.Close()
	}
}

func TestClientResetEndsSocketSide(t *testing.T) {
	path := socketPath(t)
	ended := make(chan struct{})
	serveSocket(t, path, func(c *net.UnixConn) {
		defer close(ended)
		c.Write([]byte("x"))
		// Ends only when the forwarder closes: a half-close would end the
		// read and not the write.
		io.ReadAll(c)
		for {
			if _, err := c.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	c := dial(t, start(t, path))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	c.SetLinger(0)
	c.Close()
	select {
	case <-ended:
	case <-time.After(patience):
		t.Fatal("the socket side stayed open")
	}
}

func TestManyAtOnce(t *testing.T) {
	path := socketPath(t)
	serveSocket(t, path, echo)
	f := start(t, path)
	var wg sync.WaitGroup
	for i := range MaxConns {
		c := dial(t, f)
		wg.Go(func() {
			message := bytes.Repeat([]byte{byte(i), byte(i + 1), byte(i + 2)}, 100_000)
			if err := roundTrip(c, message); err != nil {
				t.Errorf("connection %d: %v", i, err)
				return
			}
			c.CloseWrite()
			if rest, err := io.ReadAll(c); err != nil || len(rest) != 0 {
				t.Errorf("connection %d: %d bytes more, error %v", i, len(rest), err)
			}
		})
	}
	wg.Wait()
}

func TestLimit(t *testing.T) {
	if MaxConns != 64 {
		t.Fatalf("MaxConns is %d", MaxConns)
	}
	path := socketPath(t)
	serveSocket(t, path, echo)
	f := start(t, path)
	held := make([]*net.TCPConn, MaxConns)
	for i := range held {
		held[i] = dial(t, f)
		if err := roundTrip(held[i], []byte("held")); err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
	}
	ends(t, dial(t, f))
	if err := roundTrip(held[0], []byte("still")); err != nil {
		t.Fatalf("a held connection after the refusal: %v", err)
	}

	held[0].Close()
	// The place is free once the forwarder has seen the end.
	for deadline := time.Now().Add(patience); ; {
		c := dial(t, f)
		err := roundTrip(c, []byte("freed"))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the place did not come free: %v", err)
		}
		c.Close()
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSocketMissingThenPresentThenRestarted(t *testing.T) {
	path := socketPath(t)
	f := start(t, path)
	ends(t, dial(t, f))

	for _, round := range []string{"present", "restarted"} {
		stop := serveSocket(t, path, echo)
		if err := roundTrip(dial(t, f), []byte(round)); err != nil {
			t.Fatalf("%s: %v", round, err)
		}
		// Closing a Unix listener removes its file.
		stop()
		ends(t, dial(t, f))
	}
}

func TestCloseCutsConnections(t *testing.T) {
	path := socketPath(t)
	serveSocket(t, path, echo)
	f := start(t, path)
	c := dial(t, f)
	if err := roundTrip(c, []byte("open")); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		f.Close()
	}()
	select {
	case <-closed:
	case <-time.After(patience):
		t.Fatal("Close did not return")
	}
	ends(t, c)
}
