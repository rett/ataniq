package launcher

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/peercred"
)

// countConn counts the bytes the server reads from and writes to the
// connection.
type countConn struct {
	net.Conn
	read, wrote atomic.Int64
}

func (c *countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

func (c *countConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.wrote.Add(int64(n))
	return n, err
}

func init() {
	closedAtOnce := func(t *testing.T, cred peercred.Cred, readErr error) {
		rg := newRig(t)
		rg.peers.Cred = cred
		rg.peers.Err = readErr
		c1, c2 := net.Pipe()
		cc := &countConn{Conn: c2}
		done := make(chan struct{})
		go func() {
			rg.srv.ServeConn(context.Background(), cc)
			close(done)
		}()
		// The client sends a request; a server that reads would take it.
		go func() {
			line, _ := testRecord(t, recOpts{})
			brokerwire.WriteRequest(c1, brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{Seq: 1, Line: line, HolderSecret: rigSecret, Definition: rigDefinition()})
		}()
		c1.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := c1.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Errorf("the client's read: %v, want the end of the connection", err)
		}
		<-done
		c1.Close()
		if cc.read.Load() != 0 || cc.wrote.Load() != 0 {
			t.Errorf("the server read %d bytes and wrote %d", cc.read.Load(), cc.wrote.Load())
		}
		if rg.starts() != 0 || rg.records() != 0 {
			t.Error("units or records")
		}
		if n := len(rg.fake.Calls()); n != 0 {
			t.Errorf("%d manager calls", n)
		}
	}
	good := peercred.Cred{UID: tDaemonUID, GID: tDaemonGID, PID: 1, Cgroup: tDaemonCgroup}

	addCase("peer", "WrongUIDClosed", func(t *testing.T) {
		for _, uid := range []uint32{0, 1000, tDaemonUID + 1, tHolderUID} {
			c := good
			c.UID = uid
			closedAtOnce(t, c, nil)
		}
		closedAtOnce(t, good, peercred.ErrNoPidfd)
	})

	addCase("peer", "WrongCgroupClosed", func(t *testing.T) {
		for _, cg := range []string{"/system.slice/other.service", "/system.slice/ataniqd.service/", "/user.slice/ataniqd.service", "/system.slice/ataniqd.servic", ""} {
			c := good
			c.Cgroup = cg
			closedAtOnce(t, c, nil)
		}
		c := good
		c.CgroupErr = peercred.ErrGone
		closedAtOnce(t, c, nil)
		c = good
		c.CgroupErr = peercred.ErrOtherNamespace
		closedAtOnce(t, c, nil)
	})

	addCase("peer", "RightPeerServed", func(t *testing.T) {
		rg := newRig(t)
		ok, ref := rg.consumed("ataniq-m2-" + strings.Repeat("0", 32) + "-holder.service")
		if a := rg.mustOK(ok, ref); a.Consumed == nil || a.Consumed.Consumed {
			t.Errorf("%+v", a)
		}
	})
}
