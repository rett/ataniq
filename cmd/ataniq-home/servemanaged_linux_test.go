package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/homeserve"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peercred"
	"golang.org/x/sys/unix"
)

// serveArgs is serve --managed for the rig.
func (r *homeRig) serveArgs() []string { return []string{"serve", "--managed", "--config", r.path} }

// noLaunchLog fails when the managed store left any launch log file.
func (r *homeRig) noLaunchLog() {
	r.t.Helper()
	for _, p := range []string{filepath.Join(r.c.State, "launches.v1.jsonl"), filepath.Join(r.bindingDir, "launches.head")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			r.t.Fatalf("%s exists: %v", p, err)
		}
	}
}

// invalidState is the state Load returns for a file whose owner or mode is not
// trusted.
func invalidState(what string) activation.State {
	return activation.State{Status: activation.Invalid,
		Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: what + ": owner or mode not trusted"}}
}

func TestServeManaged(t *testing.T) {
	t.Run("Order", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		r.recorded()
		s := r.startServe()
		if got := r.recorded(); !slices.Equal(got, []string{"link-listen", "witness-connect", "store-start", "gate-listen"}) {
			t.Fatalf("start calls %v", got)
		}
		served := false
		r.beforeShutdown = func() { served = r.linkServed() }
		code, out, diag := s.stop()
		if code != 0 || !strings.HasSuffix(out, "home serve managed stopped yielded=true\n") || diag != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, diag)
		}
		r.expectCalls("gate-closed", "store-shutdown", "link-closed")
		if !served {
			t.Fatal("the link was not served while Shutdown ran")
		}
		head := r.head
		want := "home serve managed started log_id=" + head.LogID + " sequence=0\nactivation off reason absent\n"
		if !strings.HasPrefix(out, want) {
			t.Fatalf("stdout %q, want it to start %q", out, want)
		}
	})
	t.Run("RefusesInternalBinding", func(t *testing.T) {
		r := newHomeRig(t)
		var fields map[string]any
		must(t, json.Unmarshal(read(t, r.path), &fields))
		for name, edit := range map[string]func(map[string]any){
			"unset":             func(f map[string]any) { delete(f, "binding") },
			"inside state root": func(f map[string]any) { f["binding"] = filepath.Join(r.c.State, "binding") },
			"the state root":    func(f map[string]any) { f["binding"] = r.c.State },
		} {
			edited := cloneFields(fields)
			edit(edited)
			writeConfig(t, r.path, edited)
			if _, diag := r.run(1, r.serveArgs()...); !strings.Contains(diag, "binding") {
				t.Errorf("%s: %q", name, diag)
			}
			r.expectCalls()
			r.noLaunchLog()
		}
	})
	t.Run("RefusesWithoutDaemonPin", func(t *testing.T) {
		r := newHomeRig(t)
		must(t, os.Remove(r.pinPath()))
		if _, diag := r.run(1, r.serveArgs()...); !strings.Contains(diag, "client enroll") {
			t.Fatalf("refusal %q", diag)
		}
		r.expectCalls()
		r.noLaunchLog()
	})
	t.Run("RefusesRoot", func(t *testing.T) {
		r := newHomeRig(t)
		before := names(t, r.bindingDir)
		for _, args := range [][]string{r.serveArgs(), r.enrollArgs("--replace"),
			r.projectArgs("alpha")} {
			var out, diag bytes.Buffer
			if code := runEnv(r.env(), args, &out, &diag, 0); code != 1 || out.Len() != 0 || !strings.Contains(diag.String(), "refusing root") {
				t.Errorf("%q as root: exit %d, %q %q", args, code, out.String(), diag.String())
			}
			// Refused before the config: a missing config gives the same.
			args[slices.Index(args, "--config")+1] = filepath.Join(t.TempDir(), "missing.json")
			if code := runEnv(r.env(), args, &out, &diag, 0); code != 1 {
				t.Errorf("%q as root with no config: exit %d", args, code)
			}
		}
		r.expectCalls()
		r.noLaunchLog()
		if !slices.Equal(before, names(t, r.bindingDir)) {
			t.Fatal("a refused command wrote in the binding directory")
		}
	})
	t.Run("GateSocketFromLayout", func(t *testing.T) {
		want := filepath.Join(hostlayout.Current().HomeGate, homeclient.GateSocketName)
		if gateSocketName != homeclient.GateSocketName || gateSocketPath() != want {
			t.Fatalf("gate socket %s, want %s", gateSocketPath(), want)
		}
		r := newHomeRig(t)
		r.startServe().stop()
		if r.gatePath != want {
			t.Fatalf("the gate listener was given %q, want %q", r.gatePath, want)
		}
	})
	t.Run("GateFolderRules", func(t *testing.T) {
		base := t.TempDir()
		folder := func(name string, mode os.FileMode) string {
			p := filepath.Join(base, name)
			must(t, os.Mkdir(p, 0700))
			must(t, os.Chmod(p, mode))
			return filepath.Join(p, gateSocketName)
		}
		good := folder("good", 0750|os.ModeSetgid)
		var st unix.Stat_t
		must(t, unix.Stat(filepath.Dir(good), &st))
		gid := st.Gid
		must(t, prepareGate(good, gid))
		for name, c := range map[string]struct {
			path string
			gid  uint32
		}{
			"0750 without setgid":            {folder("plain", 0750), gid},
			"2755":                           {folder("readable", 0755|os.ModeSetgid), gid},
			"2750 of an unrelated group":     {good, gid + 1},
			"3750 sticky":                    {folder("sticky", 0750|os.ModeSetgid|os.ModeSticky), gid},
			"3770 sticky and group-writable": {folder("stickyw", 0770|os.ModeSetgid|os.ModeSticky), gid},
			"2770 group-writable":            {folder("groupw", 0770|os.ModeSetgid), gid},
			"2751 with a bit for others":     {folder("others", 0751|os.ModeSetgid), gid},
		} {
			if err := prepareGate(c.path, c.gid); err == nil || !strings.Contains(err.Error(), "gate folder") {
				t.Errorf("%s: %v", name, err)
			}
		}
		link := filepath.Join(base, "link")
		must(t, os.Symlink(filepath.Dir(good), link))
		if err := prepareGate(filepath.Join(link, gateSocketName), gid); err == nil {
			t.Error("a symlink to a good folder was accepted")
		}
		must(t, os.WriteFile(good, nil, 0600))
		if err := prepareGate(good, gid); err == nil || !strings.Contains(err.Error(), gateSocketName) {
			t.Errorf("a regular file at the socket's name: %v", err)
		}
		if _, err := os.Lstat(good); err != nil {
			t.Fatal("the regular file was removed")
		}
	})
	t.Run("GateGroupFromLayout", func(t *testing.T) {
		var asked []string
		old := lookupGateGroup
		t.Cleanup(func() { lookupGateGroup = old })
		lookupGateGroup = func(name string) (uint32, error) {
			asked = append(asked, name)
			return 4242, nil
		}
		gid, err := gateGroupID()
		must(t, err)
		if want := hostlayout.Current().HomeGateGroup; gid != 4242 || want == "" || !slices.Equal(asked, []string{want}) {
			t.Fatalf("gid %d after asking for %q; want the layout's gate group %q", gid, asked, want)
		}
		// A failed lookup refuses before anything listens.
		lookupGateGroup = func(string) (uint32, error) { return 0, errors.New("no such group") }
		if _, err := gateGroupID(); err == nil {
			t.Fatal("a failed group lookup was accepted")
		}
		sock := filepath.Join(t.TempDir(), gateSocketName)
		if l, err := listenGate(sock); err == nil || !strings.Contains(err.Error(), "gate group") {
			if l != nil {
				l.Close()
			}
			t.Fatalf("listenGate with no gate group: %v", err)
		}
		if _, err := os.Lstat(sock); err == nil {
			t.Fatal("a socket was made without the gate group")
		}
	})
	t.Run("GateAdmitsOnlyPinnedDaemon", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		s := r.startServe()
		conn := s.daemon()
		body, err := conn.Snapshot(t.Context(), homegate.Raw(`"all"`), "")
		must(t, err)
		head, err := s.store().LaunchHead()
		must(t, err)
		if uint64(body.LaunchLog.Sequence) != head.Sequence || body.LaunchLog.ChainHash != head.ChainHash || len(body.Rows) != 1 {
			t.Fatalf("snapshot launch_log %+v, rows %d; the store's head %+v", body.LaunchLog, len(body.Rows), head)
		}
		for name, cred := range map[string]peercred.Cred{
			"another uid":    {UID: testDaemonUID + 1, Cgroup: testCgroup},
			"another cgroup": {UID: testDaemonUID, Cgroup: "/system.slice/other.service"},
		} {
			c := s.dial(cred)
			// The gate may refuse and close its end before this side sets a
			// deadline, and a closed pipe answers SetDeadline with
			// io.ErrClosedPipe: that is the refusal, not a failure. The read
			// below then sees the end of the stream at once; when the pipe is
			// still open the deadline bounds it.
			if err := c.SetDeadline(time.Now().Add(30 * time.Second)); err != nil && !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("%s: %v", name, err)
			}
			n, err := c.Read(make([]byte, 1))
			if n != 0 || !errors.Is(err, io.EOF) {
				t.Errorf("%s: read %d bytes, %v; want the connection closed without a reply", name, n, err)
			}
		}
		s.stop()
	})
	t.Run("BindThroughGate", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		rec := r.activationRecord(5, "alpha")
		st := r.validState(rec)
		r.setState(st)
		s := r.startServe()
		conn := s.daemon()
		line, err := conn.BindLaunch(t.Context(), s.bindBody(reqID(1), "alpha"))
		must(t, err)
		pins := call(t, r.path, "pins")
		logID := pins[strings.Index(pins, "log_id=")+len("log_id=") : len(pins)-1]
		v, err := launchrec.VerifyForStart(append(bytes.Clone(line), '\n'), launchrec.Expect{
			HomeKey: r.p.home.key.Public().(ed25519.PublicKey), LogID: logID, Authority: r.authority,
			Incarnation: testIncarnation, BootID: testBoot}, r.clock.Boottime())
		must(t, err)
		file, found, err := enrollment.ReadLaunchHead(r.bindingDir)
		must(t, err)
		if !found || file.Sequence != v.Record.Sequence || v.Record.Sequence != 1 || v.Record.ActivationDigest != st.Verified.Digest {
			t.Fatalf("launches.head %+v, the record's sequence %d", file, v.Record.Sequence)
		}
		if got := string(read(t, filepath.Join(r.bindingDir, seenName))); got != "5 "+st.Verified.Digest+"\n" {
			t.Fatalf("activation.seen %q", got)
		}
		s.stop()
	})
	t.Run("NoActivationNoRecord", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		s := r.startServe()
		conn := s.daemon()
		ref := s.refusedBind(conn, s.bindBody(reqID(1), "alpha"), homegate.CodeActivationOff)
		if !strings.HasPrefix(ref.Detail, "absent") {
			t.Fatalf("detail %q", ref.Detail)
		}
		if _, err := conn.LookupLaunch(t.Context(), homegate.LookupLaunchRequest{RequestID: reqID(1)}); err != nil {
			t.Fatalf("lookup-launch: %v", err)
		}
		if _, err := conn.Snapshot(t.Context(), homegate.Raw(`"all"`), ""); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		s.stop()
	})
	for name, what := range map[string]string{"ActivationFileWritableRefused": "record file", "SignersFileWritableRefused": "signer pin file"} {
		t.Run(name, func(t *testing.T) {
			r := newHomeRig(t)
			r.enrollProject("alpha")
			r.setState(invalidState(what))
			s := r.startServe()
			conn := s.daemon()
			ref := s.refusedBind(conn, s.bindBody(reqID(1), "alpha"), homegate.CodeActivationOff)
			if !strings.HasPrefix(ref.Detail, "invalid") {
				t.Fatalf("detail %q", ref.Detail)
			}
			_, out, _ := s.stop()
			if !strings.Contains(out, "\nactivation invalid reason "+what+": owner or mode not trusted\n") {
				t.Fatalf("stdout %q", out)
			}
		})
	}
	t.Run("SeenEpochOutsideState", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		before := snapshotTree(t, r.c.State)
		r.setState(r.validState(r.activationRecord(5, "alpha")))
		s := r.startServe()
		_, err := s.daemon().BindLaunch(t.Context(), s.bindBody(reqID(1), "alpha"))
		must(t, err)
		s.stop()
		if _, err := os.Lstat(filepath.Join(r.bindingDir, seenName)); err != nil {
			t.Fatal("no seen file in the binding directory")
		}
		must(t, filepath.WalkDir(r.c.State, func(p string, d fs.DirEntry, err error) error {
			if err == nil && strings.Contains(d.Name(), "seen") {
				t.Errorf("%s under the state root", p)
			}
			return err
		}))
		// The owner restores the state root from before the bind. The
		// store refuses its launch log, behind launches.head; with the log
		// put back the home starts, and the seen epoch was never in the
		// restored files.
		after := snapshotTree(t, r.c.State)
		restoreTree(t, r.c.State, before)
		if _, diag := r.run(1, r.serveArgs()...); !strings.Contains(diag, "behind") {
			t.Fatalf("a restored launch log: %q", diag)
		}
		logName := "launches.v1.jsonl"
		must(t, os.WriteFile(filepath.Join(r.c.State, logName), after[logName], 0600))
		r.setState(r.validState(r.activationRecord(4, "alpha")))
		s = r.startServe()
		conn := s.daemon()
		if ref := s.refusedBind(conn, s.bindBody(reqID(2), "alpha"), homegate.CodeActivationOff); !strings.HasPrefix(ref.Detail, "rollback") {
			t.Fatalf("epoch 4 after 5: %q", ref.Detail)
		}
		// A damaged seen file refuses every bind.
		must(t, os.WriteFile(filepath.Join(r.bindingDir, seenName), []byte("5 damaged\n"), 0600))
		r.setState(r.validState(r.activationRecord(6, "alpha")))
		if ref := s.refusedBind(conn, s.bindBody(reqID(3), "alpha"), homegate.CodeActivationOff); ref.Detail != "seen epoch unreadable" {
			t.Fatalf("a damaged seen file: %q", ref.Detail)
		}
		s.stop()
	})
	t.Run("StopYields", func(t *testing.T) {
		r := newHomeRig(t)
		r.startServe().stop()
		r.yielded()
		s := r.startServe()
		r.ordinaryClaim()
		if code, out, _ := s.stop(); code != 0 || !strings.HasSuffix(out, "yielded=true\n") {
			t.Fatalf("second serve: exit %d, %q", code, out)
		}
		r.yielded()
	})
	t.Run("FencedExitsNonZero", func(t *testing.T) {
		r := newHomeRig(t)
		s := r.startServe()
		r.recorded()
		// The owner releases the slot: the home's session is gone.
		m := cp.Mutation{Expected: r.witness()}
		rand.Read(m.ID[:])
		_, err := r.w.Administration().Release(t.Context(), m)
		must(t, err)
		released := r.witness()
		select {
		case r.ticks <- time.Now():
		case <-s.done:
		}
		code, _, diag := s.wait()
		if code != 1 || !strings.Contains(diag, "witness-fenced") || !strings.Contains(diag, "owner action") {
			t.Fatalf("exit %d, stderr %q", code, diag)
		}
		select {
		case <-s.gate.closed:
		default:
			t.Fatal("the gate is open")
		}
		r.expectCalls("gate-closed", "link-closed")
		if _, err := s.store().LaunchHead(); err == nil {
			t.Fatal("the store is open")
		}
		if r.witness() != released {
			t.Fatal("the fenced home changed the witness")
		}
	})
	t.Run("LookupWithoutFreshView", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		r.setState(r.validState(r.activationRecord(5, "alpha")))
		s := r.startServe()
		conn := s.daemon()
		line, err := conn.BindLaunch(t.Context(), s.bindBody(reqID(1), "alpha"))
		must(t, err)
		r.clock.advance(uint64(homeserve.F) + 1)
		got, err := conn.LookupLaunch(t.Context(), homegate.LookupLaunchRequest{RequestID: reqID(1)})
		must(t, err)
		if len(got.Records) != 1 || !bytes.Equal(got.Records[0], line) {
			t.Fatalf("lookup by request ID: %d records", len(got.Records))
		}
		since, limit := frame.Counter(0), frame.Counter(8)
		got, err = conn.LookupLaunch(t.Context(), homegate.LookupLaunchRequest{Since: &since, Limit: &limit})
		must(t, err)
		if len(got.Records) != 1 || !bytes.Equal(got.Records[0], line) || got.Head.Sequence != 1 {
			t.Fatalf("lookup by sequence: %d records, head %+v", len(got.Records), got.Head)
		}
		ref := s.refusedBind(conn, s.bindBody(reqID(2), "alpha"), homegate.CodeWitnessStale)
		if !ref.Retry {
			t.Fatal("witness-stale without retry")
		}
		s.stop()
	})
}

// snapshotTree reads every regular file below dir, by relative name.
func snapshotTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err == nil {
			files[rel] = read(t, p)
		}
		return err
	}))
	return files
}

// restoreTree puts the files back as they were and removes the others.
func restoreTree(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for rel := range snapshotTree(t, dir) {
		if _, ok := files[rel]; !ok {
			must(t, os.Remove(filepath.Join(dir, rel)))
		}
	}
	for rel, b := range files {
		must(t, os.WriteFile(filepath.Join(dir, rel), b, 0600))
	}
}
