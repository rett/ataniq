//go:build linux

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/fakeagent"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
)

func TestCF01(t *testing.T) {
	// A descriptor opened without close-on-exec after run's own sweep, from the
	// seam run calls next, must not reach the agent: Start marks every
	// descriptor from 3 just before it forks, and gives the agent only the
	// terminal. (The test before it, TestAgentEnvironmentIsExactlyTheEnvList,
	// leaks one before the sweep.)
	t.Run("HolderChildFDsExact", func(t *testing.T) {
		r := newRig(t)
		report := filepath.Join(r.agentFiles, "report")
		leak := filepath.Join(r.agentFiles, "leaked-after-the-sweep")
		if err := os.WriteFile(leak, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var lfd = -1
		d := r.deps()
		inner := d.ignoredSignals
		d.ignoredSignals = func() ([]syscall.Signal, error) {
			if lfd < 0 {
				fd, err := unix.Open(leak, unix.O_RDONLY, 0) // no O_CLOEXEC
				if err != nil {
					t.Errorf("open the leak: %v", err)
				} else {
					lfd = fd
				}
			}
			return inner()
		}
		t.Cleanup(func() {
			if lfd >= 0 {
				unix.Close(lfd)
			}
		})
		script := "raw; report " + report + "; say REPORTED; echo 1; exit 0"
		spec := r.spec(script)
		go func() { r.done <- run(spec.build(), d) }()
		r.waitReady()
		if lfd < 0 {
			t.Fatal("the seam did not run before the agent started")
		}
		c := r.attach(wire.RoleWriter)
		c.waitText("REPORTED")
		c.input("x")
		if code := r.wait(); code != exitOK {
			t.Fatalf("the holder exited %d; stderr: %s", code, r.errbuf.String())
		}
		rep, err := fakeagent.ReadReport(report)
		if err != nil {
			t.Fatal(err)
		}
		for fd := 0; fd <= 2; fd++ {
			if !strings.HasPrefix(rep.Fds[fd], "/dev/pts/") {
				t.Errorf("the agent's descriptor %d is %q, want the terminal", fd, rep.Fds[fd])
			}
		}
		// Of descriptors above 2 the agent has only its own runtime's (it is a
		// Go program), and never the leaked file.
		for fd, target := range rep.Fds {
			if fd > 2 && (!strings.HasPrefix(target, "anon_inode:") || strings.Contains(target, "leaked-after-the-sweep")) {
				t.Errorf("the agent has descriptor %d (%s)", fd, target)
			}
		}
		// The sweep of Start marked it, which is why the agent lacks it.
		if flags, err := unix.FcntlInt(uintptr(lfd), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("the leaked descriptor is not close-on-exec after the start: %d, %v", flags, err)
		}
	})

	// The managed mode makes none of what a scratch holder makes: no control or
	// attach socket, no ctl/ entry and no name of the scratch rule's folders
	// and files anywhere under the root; and the walk can see them (the scratch
	// run of the same rig makes its two sockets in its own runtime folder).
	t.Run("NoScratchPathnames", func(t *testing.T) {
		r := newRig(t)
		scratchNames := []string{
			serve.ControlSocket, serve.AttachSocket, "ctl", "hook", StateFileName, eventlog.FileName,
			session.FinalName, "role.lock", "daemon.lock", "ticket",
		}
		found := func() []string {
			var out []string
			err := filepath.WalkDir(r.root, func(p string, _ fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				for _, n := range scratchNames {
					if strings.HasPrefix(filepath.Base(p), n) {
						out = append(out, p)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		// The rig itself holds the stand-in daemon's lock, and the fixture
		// makes the launch's empty hook folder, as the launcher does: that is
		// the baseline, taken once both exist. The temporary folder is
		// resolved first, as newMHost does: the holder refuses a recordings
		// folder reached through a link (checkRecordingsFolder), so the case
		// must not depend on whether the temporary folder is one.
		realRoot, err := filepath.EvalSymlinks(r.root)
		if err != nil {
			t.Fatal(err)
		}
		f := newMFixIn(t, newMHostIn(t, filepath.Join(realRoot, "managed")))
		base := found()
		if !f.underTag(f.lineArgs()...) {
			f.refusedWith(codeNotReady, f.lineArgs()...)
		}
		if got := found(); strings.Join(got, "\n") != strings.Join(base, "\n") {
			t.Errorf("the managed run made scratch pathnames: %v, from %v", got, base)
		}
		r.start(r.spec("raw; say READY; wait").build())
		r.waitReady()
		got := strings.Join(found(), "\n")
		for _, sock := range []string{serve.ControlSocket, serve.AttachSocket} {
			if !strings.Contains(got, string(filepath.Separator)+sock) {
				t.Errorf("the scratch run made %q, which has no %s", got, sock)
			}
		}
		if resp := r.mustControl(wire.Request{Op: wire.OpStop, Epoch: testEpoch}); !resp.OK {
			t.Fatalf("stop: %+v", resp)
		}
		if code := r.wait(); code != exitOK {
			t.Fatalf("the holder exited %d; stderr: %s", code, r.errbuf.String())
		}
	})

	// A scratch holder has no launch secret, so it answers an authenticated
	// offer as unavailable and goes on serving.
	t.Run("ScratchHolderRefusesLaunchAuth", func(t *testing.T) {
		r := newRig(t)
		r.start(r.spec("raw; say READY; wait").build())
		r.waitReady()
		offer, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: 1, Max: 3}, wire.LaunchBinding{
			Role: "scratch/t", Home: strings.Repeat("ab", 32), BindingID: "binding-1:test",
			Holder: wire.LaunchHolder{Authority: strings.Repeat("cd", 32), Store: "store-1", Incarnation: strings.Repeat("ef", 16)},
			Epoch:  testEpoch, Intent: strings.Repeat("5a", 16),
		}, []byte("0123456789abcdef0123456789abcdef"))
		if err != nil {
			t.Fatal(err)
		}
		p, err := wire.EncodeLaunchAuthOffer(offer)
		if err != nil {
			t.Fatal(err)
		}
		c, err := r.sockDial("control.sock")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := wire.Write(c, wire.ControlRequests, wire.TypeRequest, p); err != nil {
			t.Fatal(err)
		}
		f, err := wire.NewReader(c, wire.ControlResponses).Next()
		if err != nil {
			t.Fatal(err)
		}
		resp, err := wire.DecodeResponse(f.Payload)
		if err != nil || resp.OK || resp.Code != string(wire.RefuseAuthUnavailable) {
			t.Fatalf("answer %s, %v; want launch-auth-unavailable", f.Payload, err)
		}
		if st := r.status(); st.Epoch != testEpoch || st.Facts.TUIExited != wire.FactNo {
			t.Errorf("status after the refusal: %+v", st)
		}
		if resp := r.mustControl(wire.Request{Op: wire.OpStop, Epoch: testEpoch}); !resp.OK {
			t.Fatalf("stop: %+v", resp)
		}
		if code := r.wait(); code != exitOK {
			t.Fatalf("the holder exited %d; stderr: %s", code, r.errbuf.String())
		}
	})
}
