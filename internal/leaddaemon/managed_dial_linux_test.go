package leaddaemon

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
)

// The made-up values of the dial's tests: no host, user or path of a host.
const (
	dtInst16  = "0123456789abcdef"
	dtHolder  = "ataniq-m2-" + "abababababababababababababababab" + "-holder.service"
	dtCgroup  = "/test.slice/holder-fixture.service"
	dtOwner   = 4500
	dtDaemon  = 4100
	dtSibling = 4501
)

var dtT0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

// dtTree is a launch folder tree in a short temporary folder: the instance
// run folder, the instance, holder/, the launch folder and its ctl/, all the
// test user's; Fstat reports the test user as root and ctl/ as the holder
// user's, so no test needs chown.
type dtTree struct {
	t     *testing.T
	root  string
	run   string
	ctl   string
	cfg   dialConfig
	peers *peercred.Fake
	clock *leadunit.FakeClock
	// owner and folderOwner, when set, change what Fstat reports.
	owner func(st *unix.Stat_t)
}

func newDTTree(t *testing.T, run string) *dtTree {
	t.Helper()
	return newDTTreeAt(t, dtRoot(t), run)
}

// dtRoot is a short temporary folder for one tree. Its name's length varies
// (MkdirTemp's suffix), so a test that needs a path of an exact length
// measures this root and builds its tree under it.
func dtRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "sd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

func newDTTreeAt(t *testing.T, root, run string) *dtTree {
	t.Helper()
	stem, _ := launchStem(dtHolder)
	launch := filepath.Join(root, run, dtInst16, launchHolderFolder, stem)
	ctl := filepath.Join(launch, wire.ControlFolderName)
	if err := os.MkdirAll(ctl, 0o755); err != nil {
		t.Fatal(err)
	}
	for p := ctl; len(p) > len(root); p = filepath.Dir(p) {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Chmod(ctl, 0o2750); err != nil {
		t.Fatal(err)
	}
	x := &dtTree{t: t, root: root, run: run, ctl: ctl, clock: leadunit.NewFakeClock(dtT0),
		peers: &peercred.Fake{Cred: peercred.Cred{UID: dtOwner, Cgroup: dtCgroup}}}
	var ctlSt unix.Stat_t
	if err := unix.Stat(ctl, &ctlSt); err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid())
	x.cfg = dialConfig{Root: root, InstanceRun: "/" + run, Inst16: dtInst16, RootUID: me, DaemonUID: dtDaemon,
		DaemonGID: uint32(os.Getgid()), Peers: x.peers, Clock: x.clock, DialTimeout: managedDialTimeout, Retry: managedDialRetry,
		Fstat: func(fd int, st *unix.Stat_t) error {
			if err := unix.Fstat(fd, st); err != nil {
				return err
			}
			if st.Ino == ctlSt.Ino && st.Dev == ctlSt.Dev {
				st.Uid = dtOwner
			}
			if x.owner != nil {
				x.owner(st)
			}
			return nil
		}}
	return x
}

// dtControlPath is the control socket's path in a tree of newDTTreeAt.
func dtControlPath(root, run string) string {
	stem, _ := launchStem(dtHolder)
	return filepath.Join(root, run, dtInst16, launchHolderFolder, stem, wire.ControlFolderName, managedControlSocket)
}

// dtListener is a holder's control socket: bound at a short path in the
// tree's root and moved into ctl/, which keeps the bound inode.
type dtListener struct {
	l     *net.UnixListener
	conns chan net.Conn
}

func (x *dtTree) listen(name string) *dtListener {
	x.t.Helper()
	short := filepath.Join(x.root, "s"+strconv.Itoa(len(name)))
	l, err := net.Listen("unix", short)
	if err != nil {
		x.t.Fatal(err)
	}
	ul := l.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	x.t.Cleanup(func() { ul.Close() })
	if err := os.Rename(short, filepath.Join(x.ctl, name)); err != nil {
		x.t.Fatal(err)
	}
	d := &dtListener{l: ul, conns: make(chan net.Conn, 8)}
	go func() {
		for {
			c, err := ul.Accept()
			if err != nil {
				return
			}
			d.conns <- c
		}
	}()
	return d
}

// accepted is the next connection the listener took.
func (d *dtListener) accepted(t *testing.T) net.Conn {
	t.Helper()
	select {
	case c := <-d.conns:
		t.Cleanup(func() { c.Close() })
		return c
	case <-time.After(10 * time.Second):
		t.Fatal("the listener took no connection")
		return nil
	}
}

func (x *dtTree) open() (*holderDial, error) {
	return openHolderDial(context.Background(), x.cfg, dtHolder, dtCgroup)
}

func wantDialCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || dialCode(err) != code {
		t.Fatalf("error %v, want %s", err, code)
	}
	for _, bad := range []string{os.TempDir(), "/r/", strconv.Itoa(dtOwner), dtCgroup, dtInst16} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("the error %q names %q", err, bad)
		}
	}
}

// devInstanceRun reads the dev layout's InstanceRun from its source.
func devInstanceRun(t *testing.T) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../hostlayout/layout_devlaunch.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out string
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "InstanceRun" {
			if lit, ok := kv.Value.(*ast.BasicLit); ok {
				out, _ = strconv.Unquote(lit.Value)
			}
		}
		return true
	})
	if out == "" {
		t.Fatal("the dev layout's InstanceRun is not found")
	}
	return out
}

func TestManagedDial(t *testing.T) {
	bg := context.Background()

	t.Run("DevLayoutControlPathIs114BytesAndDials", func(t *testing.T) {
		stem, _ := launchStem(dtHolder)
		dev := devInstanceRun(t) + "/" + dtInst16 + "/" + launchHolderFolder + "/" + stem + "/" + wire.ControlFolderName + "/" + managedControlSocket
		if len(dev) != 114 {
			t.Fatalf("the dev layout's control path is %d bytes, want 114", len(dev))
		}
		// The run folder is padded so that the control path under this one
		// root is as long as the dev layout's, or longer when the root alone
		// makes it so: the root is measured once and the tree is built under
		// it, since another MkdirTemp root may be shorter or longer.
		root := dtRoot(t)
		want := max(len(dev), len(dtControlPath(root, "r")))
		x := newDTTreeAt(t, root, "r"+strings.Repeat("x", want-len(dtControlPath(root, "r"))))
		long := filepath.Join(x.ctl, managedControlSocket)
		if len(long) != want || len(long) < len(dev) {
			t.Fatalf("the test's control path is %d bytes, want %d", len(long), want)
		}
		l := x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		defer h.Close()
		c, err := h.Dial(bg)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer c.Close()
		srv := l.accepted(t)
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 1)
		if _, err := io.ReadFull(srv, b); err != nil || b[0] != 'x' {
			t.Fatalf("read %q %v", b, err)
		}
		for _, a := range []net.Addr{c.LocalAddr(), c.RemoteAddr()} {
			if a != nil && strings.Contains(a.String(), x.ctl) {
				t.Fatalf("a socket address holds the launch path: %s", a)
			}
		}
	})

	t.Run("EveryConnectionThroughTheFolderDescriptor", func(t *testing.T) {
		x := newDTTree(t, "r")
		l := x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		// The run folder is moved away and another tree made at its path,
		// with another holder's socket: later connections still go through
		// the kept ctl/ descriptor, to the first socket.
		if err := os.Rename(filepath.Join(x.root, "r"), filepath.Join(x.root, "moved")); err != nil {
			t.Fatal(err)
		}
		y := &dtTree{t: t, root: x.root, ctl: x.ctl}
		if err := os.MkdirAll(x.ctl, 0o755); err != nil {
			t.Fatal(err)
		}
		other := y.listen(managedControlSocket)
		for i := 0; i < 3; i++ {
			c, err := h.Dial(bg)
			if err != nil {
				t.Fatalf("dial %d: %v", i, err)
			}
			l.accepted(t)
			c.Close()
		}
		select {
		case <-other.conns:
			t.Fatal("a connection reached the socket at the path")
		default:
		}
	})

	t.Run("LaunchFolderNotRootsRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		x.listen(managedControlSocket)
		launch := filepath.Dir(x.ctl)
		var lst unix.Stat_t
		if err := unix.Stat(launch, &lst); err != nil {
			t.Fatal(err)
		}
		x.owner = func(st *unix.Stat_t) {
			if st.Ino == lst.Ino {
				st.Uid = dtOwner
			}
		}
		_, err := x.open()
		wantDialCode(t, err, codeHolderPeer)
		x.owner = nil
		if err := os.Chmod(launch, 0o775); err != nil {
			t.Fatal(err)
		}
		_, err = x.open()
		wantDialCode(t, err, codeHolderPeer)
		if err := os.Chmod(launch, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(x.root, "r"), 0o757); err != nil {
			t.Fatal(err)
		}
		_, err = x.open()
		wantDialCode(t, err, codeHolderPeer)
	})

	t.Run("CtlOwnerNotThePeerRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		l := x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		x.peers.Cred.UID = dtSibling + 1
		_, err = h.Dial(bg)
		wantDialCode(t, err, codeHolderPeer)
		wantNoBytes(t, l.accepted(t))
	})

	t.Run("PeerOutsideTheRecordedCgroupRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		l := x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		// A sibling holder of the project: the user of ctl/, another
		// control group.
		x.peers.Cred.Cgroup = "/test.slice/holder-sibling.service"
		_, err = h.Dial(bg)
		wantDialCode(t, err, codeHolderPeer)
		wantNoBytes(t, l.accepted(t))
		x.peers.Cred.Cgroup, x.peers.Cred.CgroupErr = dtCgroup, peercred.ErrGone
		_, err = h.Dial(bg)
		wantDialCode(t, err, codeHolderPeer)
	})

	t.Run("OtherInodeOnALaterDialRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		c, err := h.Dial(bg)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if err := os.Remove(filepath.Join(x.ctl, managedControlSocket)); err != nil {
			t.Fatal(err)
		}
		x.listen(managedControlSocket)
		_, err = h.Dial(bg)
		wantDialCode(t, err, codeHolderPeer)
	})

	t.Run("CtlModeOrGroupRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		x.listen(managedControlSocket)
		if err := os.Chmod(x.ctl, 0o750); err != nil {
			t.Fatal(err)
		}
		_, err := x.open()
		wantDialCode(t, err, codeHolderPeer)
		if err := unix.Chmod(x.ctl, 0o2770); err != nil {
			t.Fatal(err)
		}
		_, err = x.open()
		wantDialCode(t, err, codeHolderPeer)
		if err := unix.Chmod(x.ctl, 0o2750); err != nil {
			t.Fatal(err)
		}
		x.cfg.DaemonGID++
		_, err = x.open()
		wantDialCode(t, err, codeHolderPeer)
	})

	t.Run("LinkOnTheWayRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		x.listen(managedControlSocket)
		inst := filepath.Join(x.root, "r", dtInst16)
		if err := os.Rename(filepath.Join(inst, launchHolderFolder), filepath.Join(inst, "real")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real", filepath.Join(inst, launchHolderFolder)); err != nil {
			t.Fatal(err)
		}
		_, err := x.open()
		wantDialCode(t, err, codeHolderPeer)

		y := newDTTree(t, "r")
		y.listen("real.sock")
		if err := os.Symlink("real.sock", filepath.Join(y.ctl, managedControlSocket)); err != nil {
			t.Fatal(err)
		}
		_, err = y.open()
		wantDialCode(t, err, codeHolderPeer)
	})

	t.Run("PeerIsRootOrDaemonRefused", func(t *testing.T) {
		x := newDTTree(t, "r")
		l := x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		for _, uid := range []uint32{x.cfg.RootUID, dtDaemon} {
			x.peers.Cred.UID = uid
			_, err := h.Dial(bg)
			wantDialCode(t, err, codeHolderPeer)
			wantNoBytes(t, l.accepted(t))
		}
		// ctl/ owned by root or by the daemon is refused before any pin.
		for _, uid := range []uint32{x.cfg.RootUID, dtDaemon} {
			x.owner = func(st *unix.Stat_t) {
				if st.Uid == dtOwner {
					st.Uid = uid
				}
			}
			_, err := x.open()
			wantDialCode(t, err, codeHolderPeer)
		}
	})

	t.Run("NoByteBeforeThePeerCheck", func(t *testing.T) {
		x := newDTTree(t, "r")
		l := x.listen(managedControlSocket)
		h, err := x.open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		x.peers.Err = errors.New("no peer")
		_, err = h.Dial(bg)
		wantDialCode(t, err, codeHolderPeer)
		wantNoBytes(t, l.accepted(t))
	})

	t.Run("HolderGoneIsUnreachable", func(t *testing.T) {
		x := newDTTree(t, "r")
		done := make(chan error, 1)
		go func() {
			_, err := x.open()
			done <- err
		}()
		for {
			select {
			case err := <-done:
				wantDialCode(t, err, codeDriveHolderUnreachable)
				if got := x.clock.Now().Sub(dtT0); got < managedDialTimeout {
					t.Fatalf("gave up after %s, want %s", got, managedDialTimeout)
				}
				return
			default:
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
			if x.clock.BlockUntil(ctx, 1) == nil {
				x.clock.Advance(managedDialRetry)
			}
			cancel()
		}
	})

	t.Run("ControlSocketNameIsTheHolders", func(t *testing.T) {
		if managedControlSocket != serve.ControlSocket {
			t.Fatalf("the daemon dials %q, the holder serves %q", managedControlSocket, serve.ControlSocket)
		}
	})

	t.Run("AttachSocketNameIsTheHolders", func(t *testing.T) {
		if managedAttachSocket != serve.AttachSocket {
			t.Fatalf("the daemon dials %q, the holder serves %q", managedAttachSocket, serve.AttachSocket)
		}
	})

	t.Run("AttachDialThroughTheFolderDescriptor", func(t *testing.T) {
		x := newDTTree(t, "r")
		attach := x.listen(managedAttachSocket)
		h, err := openHolderSocket(bg, x.cfg, dtHolder, dtCgroup, managedAttachSocket)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		connect := func() {
			t.Helper()
			c, err := h.Dial(bg)
			if err != nil {
				t.Fatal(err)
			}
			attach.accepted(t)
			c.Close()
		}
		connect()
		control := x.listen(managedControlSocket)
		if err := os.Rename(x.ctl, x.ctl+"-moved"); err != nil {
			t.Fatal(err)
		}
		connect()
		select {
		case <-control.conns:
			t.Fatal("the attach dial reached the control socket")
		default:
		}
		// Even an invalid holder name must not reach the walk for an unknown socket.
		_, err = openHolderSocket(bg, x.cfg, "", "", "../other")
		wantDialCode(t, err, codeDriveHolderUnreachable)
	})

	t.Run("AttachPeerCheckedBeforeAnyByte", func(t *testing.T) {
		x := newDTTree(t, "r")
		attach := x.listen(managedAttachSocket)
		open := func() (*holderDial, error) {
			return openHolderSocket(bg, x.cfg, dtHolder, dtCgroup, managedAttachSocket)
		}
		h, err := open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		for _, cred := range []peercred.Cred{
			{UID: dtOwner, Cgroup: "/other.slice"},
			{UID: x.cfg.RootUID, Cgroup: dtCgroup},
			{UID: dtDaemon, Cgroup: dtCgroup},
		} {
			x.peers.Cred = cred
			_, err := h.Dial(bg)
			wantDialCode(t, err, codeHolderPeer)
			wantNoBytes(t, attach.accepted(t))
		}
		path := filepath.Join(x.ctl, managedAttachSocket)
		if err := os.Rename(path, path+"-moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(managedAttachSocket+"-moved", path); err != nil {
			t.Fatal(err)
		}
		_, err = open()
		wantDialCode(t, err, codeHolderPeer)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = open()
		wantDialCode(t, err, codeHolderPeer)
	})

	t.Run("StemIsTheLaunchers", func(t *testing.T) {
		// The launcher's folderStem (internal/launcher/spec.go): the stem is
		// what it trims, and holder/ is its holderFolderName.
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "../launcher/spec.go", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var body strings.Builder
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "folderStem" {
				printer.Fprint(&body, fset, fd.Body)
			}
		}
		if want := `strings.TrimSuffix(holderName, "-"+string(unitid.Holder)+".service")`; !strings.Contains(body.String(), want) {
			t.Fatalf("the launcher's folderStem no longer returns %s:\n%s", want, body.String())
		}
		names, err := parser.ParseFile(token.NewFileSet(), "../launcher/names.go", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		ast.Inspect(names, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, id := range vs.Names {
				if id.Name == "holderFolderName" && i < len(vs.Values) {
					lit, _ := vs.Values[i].(*ast.BasicLit)
					found = lit != nil && lit.Value == strconv.Quote(launchHolderFolder)
				}
			}
			return true
		})
		if !found {
			t.Fatalf("the launcher's holderFolderName is not %q", launchHolderFolder)
		}
		stem, ok := launchStem(dtHolder)
		if !ok || stem+"-holder.service" != dtHolder {
			t.Fatalf("stem %q of %q", stem, dtHolder)
		}
		for _, bad := range []string{"ataniq-m2-" + strings.Repeat("ab", 16) + "-workload.service", "x-holder.service", ""} {
			if _, ok := launchStem(bad); ok {
				t.Fatalf("%q has a stem", bad)
			}
		}
	})
}

// wantNoBytes checks that the client closed its end having written nothing.
func wantNoBytes(t *testing.T, srv net.Conn) {
	t.Helper()
	srv.SetReadDeadline(time.Now().Add(10 * time.Second))
	n, err := io.Copy(io.Discard, srv)
	if n != 0 || err != nil {
		t.Fatalf("the holder read %d bytes (%v) from a refused connection", n, err)
	}
}
