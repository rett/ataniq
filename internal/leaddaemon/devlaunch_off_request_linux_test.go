//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"net"
	"reflect"
	"sync"
	"testing"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

// The tests of the release counterpart of the dev launch build's request
// (devlaunch_off_request_linux.go): a build without the dev launch tag, the
// canary and owner-channel builds among them, has the eight operations of the
// admin socket and no other. They run over the admin helpers of
// admin_linux_test.go and open no socket.

// drOffDevName is the dev request's operation as the dev build spells it.
const drOffDevName AdminOp = "devlaunch.request-start"

// drOffConn is a connection that counts what is written to it.
type drOffConn struct {
	net.Conn
	mu     sync.Mutex
	writes int
}

func (c *drOffConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.writes++
	c.mu.Unlock()
	return c.Conn.Write(b)
}

func TestDevRequestOff(t *testing.T) {
	// Root's frame of the dev request's kind is an unknown operation, as every
	// kind that is none of the eight is.
	t.Run("KindUnknownInRelease", func(t *testing.T) {
		r := newCGRig(t)
		rec := &adRec{}
		s := adNew(t, adConfig(r, rec))
		for _, body := range []string{`{"project":"tools","role":"lead"}`, `{}`, ``} {
			if word := adRefusedWord(t)(adRaw(t, s, adFrame(0x40, body))); word != AdminUnknownOp {
				t.Errorf("body %q: %s", body, word)
			}
		}
		if len(rec.records()) != 0 || len(rec.noticeList()) != 0 || len(r.pendingIDs()) != 0 {
			t.Fatal("an unknown kind had an effect")
		}
	})

	// The operation has no name in this build: AdminCall does not find a kind
	// for it and writes nothing, and the admin service has no method to attach
	// a service to.
	t.Run("NoDevOpInRelease", func(t *testing.T) {
		if k, ok := AdminOpKind(drOffDevName); ok {
			t.Fatalf("the dev request has the kind %#02x", k)
		}
		if k, ok := AdminOpKind("devlaunch.nothing"); ok {
			t.Fatalf("an unknown operation has the kind %#02x", k)
		}
		srv, cli := net.Pipe()
		defer srv.Close()
		c := &drOffConn{Conn: cli}
		hello := func(net.Conn, int) ([]byte, peercred.Sender, error) {
			t.Error("the hello was read for an operation that is not one")
			return nil, peercred.Sender{}, errors.New("no")
		}
		err := AdminCall(context.Background(), c, drOffDevName, map[string]string{"project": "tools", "role": "lead"}, &AdminEmpty{},
			AdminHelloReader(hello), adDaemonUID)
		if err == nil || errors.Is(err, ErrAdminProtocol) || c.writes != 0 {
			t.Fatalf("AdminCall of the dev request: %v, %d writes", err, c.writes)
		}
		if _, ok := reflect.TypeOf(&Admin{}).MethodByName("AttachDevRequests"); ok {
			t.Fatal("an Admin of this build has AttachDevRequests")
		}
		for _, op := range AdminOps() {
			if op == drOffDevName {
				t.Fatalf("the dev request is among the operations")
			}
		}
	})

	// A word of the dev request is no word here: it is a protocol error in the
	// reply to each of the eight operations, as any word of no set is.
	t.Run("DevWordsRefusedInRelease", func(t *testing.T) {
		for _, word := range []string{"waiver-expired", "request-waiting", "seat-unreachable", "launch-gate", "devlaunch-sunset"} {
			for _, op := range AdminOps() {
				srv, cli := net.Pipe()
				go func() {
					srv.Write(AdminHello())
					frame.Read(srv, frame.MaxFrame)
					frame.WriteValue(srv, AdminKindRefused, adminRefusal{Code: word}, frame.MaxFrame)
					srv.Close()
				}()
				err := AdminCall(context.Background(), cli, op, AdminEmpty{}, &AdminEmpty{}, adHelloAs(adDaemonUID), adDaemonUID)
				cli.Close()
				if !errors.Is(err, ErrAdminProtocol) {
					t.Errorf("%s in the reply to %s: %v", word, op, err)
				}
			}
		}
	})
}
