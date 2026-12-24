package recorder

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A write of period-start that a crash cut off leaves only the temporary
// name: the next segment removes it, writes period-start whole and records.
// The leftover is no failure.
func TestInterruptedStartWriteRecovers(t *testing.T) {
	r := newRig(t, Limits{})
	tmp := filepath.Join(r.project, StartTempName)
	must(t, os.WriteFile(tmp, []byte("2026-03-0"), 0o640))
	r.start()
	c := r.conn()
	c.welcome()
	first := r.clk.Now()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	line, err := os.ReadFile(filepath.Join(r.project, StartFileName))
	must(t, err)
	if string(line) != formatStart(first) {
		t.Fatalf("period-start %q", line)
	}
	if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
		t.Fatalf("the temporary name is still there: %v", err)
	}
	if st := r.rec.Status(); st.Failures != 0 || st.State != StateRecording || st.Segments != 1 {
		t.Fatalf("status %+v", st)
	}
}

// worker starts only the worker of a recorder on the rig's folders, so that a
// test can call the loop's file steps itself.
func (r *rig) worker() *Recorder {
	r.t.Helper()
	rec, err := New(r.cfg)
	must(r.t, err)
	r.rec = rec
	go rec.worker()
	r.t.Cleanup(func() { close(rec.jobs) })
	return rec
}

// An existing period-start is never replaced: writeStart takes its time, or
// stops with start-file when it is wrong, and leaves it as it is.
func TestExistingStartFileIsNeverReplaced(t *testing.T) {
	old := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		content string
		period  time.Time
		code    string
	}{
		"valid":     {formatStart(old), old, ""},
		"malformed": {"not a time\n", time.Time{}, StateStartFile},
		"empty":     {"", time.Time{}, StateStartFile},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			path := filepath.Join(r.project, StartFileName)
			must(t, os.WriteFile(path, []byte(tc.content), 0o640))
			rec := r.worker()
			period, code := rec.writeStart(r.clk.Now())
			if !period.Equal(tc.period) || code != tc.code {
				t.Fatalf("writeStart: %v, %q; want %v, %q", period, code, tc.period, tc.code)
			}
			got, err := os.ReadFile(path)
			must(t, err)
			if string(got) != tc.content {
				t.Fatalf("period-start replaced: %q", got)
			}
			if _, err := os.Lstat(filepath.Join(r.project, StartTempName)); !os.IsNotExist(err) {
				t.Fatalf("the temporary name is left: %v", err)
			}
		})
	}
}

// A temporary name that is a link or a link to period-start's own name does
// not redirect the write: it is unlinked, and period-start is a new regular
// file with the new line. A folder there stops the write with start-file. A
// file of another owner is not a case: the owner is read only by Lstat and
// ReadSmall, which writeStart never calls on the temporary name, and a real
// one needs a second user, which a test of this package cannot make; unlink
// takes the folder's permission, not the file's owner.
func TestPlantedTemporaryName(t *testing.T) {
	cases := map[string]func(r *rig, tmp string){
		"link-outside": func(r *rig, tmp string) {
			must(r.t, os.WriteFile(filepath.Join(r.root, "outside"), []byte("keep"), 0o644))
			must(r.t, os.Symlink(filepath.Join(r.root, "outside"), tmp))
		},
		"link-to-period-start": func(r *rig, tmp string) {
			must(r.t, os.Symlink(filepath.Join(r.project, StartFileName), tmp))
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			tmp := filepath.Join(r.project, StartTempName)
			plant(r, tmp)
			rec := r.worker()
			now := r.clk.Now()
			period, code := rec.writeStart(now)
			if code != "" || !period.Equal(now) {
				t.Fatalf("writeStart: %v, %q", period, code)
			}
			path := filepath.Join(r.project, StartFileName)
			fi, err := os.Lstat(path)
			must(t, err)
			if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o640 {
				t.Fatalf("period-start has mode %v", fi.Mode())
			}
			got, err := os.ReadFile(path)
			must(t, err)
			if string(got) != formatStart(now) {
				t.Fatalf("period-start %q", got)
			}
			if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
				t.Fatalf("the temporary name is left: %v", err)
			}
			if b, err := os.ReadFile(filepath.Join(r.root, "outside")); err == nil && string(b) != "keep" {
				t.Fatalf("the link's target was written: %q", b)
			}
		})
	}
	t.Run("folder", func(t *testing.T) {
		r := newRig(t, Limits{})
		must(t, os.Mkdir(filepath.Join(r.project, StartTempName), 0o700))
		rec := r.worker()
		if _, code := rec.writeStart(r.clk.Now()); code != StateStartFile {
			t.Fatalf("code %q", code)
		}
		if _, err := os.Lstat(filepath.Join(r.project, StartFileName)); !os.IsNotExist(err) {
			t.Fatalf("period-start made: %v", err)
		}
	})
}

// Only a name that cannot be unlinked because it is a folder (EISDIR, or EPERM
// for a folder) stops writeStart with start-file. Every other failure of the
// unlink is a disk failure, and the temporary name is left as it is.
func TestTemporaryNameUnlinkFailure(t *testing.T) {
	file := func(r *rig, tmp string) { must(r.t, os.WriteFile(tmp, []byte("2026-03-0"), 0o640)) }
	folder := func(r *rig, tmp string) { must(r.t, os.Mkdir(tmp, 0o700)) }
	cases := []struct {
		name  string
		plant func(r *rig, tmp string)
		errno error
		want  string
	}{
		{"eisdir", folder, syscall.EISDIR, StateStartFile},
		{"eperm-folder", folder, syscall.EPERM, StateStartFile},
		{"eperm-file", file, syscall.EPERM, StateDiskFailed},
		{"eperm-link", func(r *rig, tmp string) { must(r.t, os.Symlink(r.root, tmp)) }, syscall.EPERM, StateDiskFailed},
		{"eio", file, syscall.EIO, StateDiskFailed},
		{"erofs", file, syscall.EROFS, StateDiskFailed},
		{"eacces", file, syscall.EACCES, StateDiskFailed},
		{"enospc", file, syscall.ENOSPC, StateDiskFull},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			tmp := filepath.Join(r.project, StartTempName)
			tc.plant(r, tmp)
			r.disk.set(func(d *fakeDisk) { d.removeErr = map[string]error{tmp: tc.errno} })
			rec := r.worker()
			period, code := rec.writeStart(r.clk.Now())
			if !period.IsZero() || code != tc.want {
				t.Fatalf("writeStart: %v, %q; want the zero time, %q", period, code, tc.want)
			}
			if _, err := os.Lstat(filepath.Join(r.project, StartFileName)); !os.IsNotExist(err) {
				t.Fatalf("period-start made: %v", err)
			}
			if _, err := os.Lstat(tmp); err != nil {
				t.Fatalf("the temporary name is gone: %v", err)
			}
		})
	}
}

// In a running recorder a folder at the temporary name is the state
// start-file and no failure; any other failure of the unlink is disk-failed
// and counted in Failures. Both are tried again once a minute and record when
// the cause is gone.
func TestTemporaryNameBlocksTheRecording(t *testing.T) {
	cases := []struct {
		name     string
		plant    func(r *rig, tmp string)
		clear    func(r *rig, tmp string)
		want     string
		failures uint64
	}{
		{"folder",
			func(r *rig, tmp string) { must(r.t, os.Mkdir(tmp, 0o700)) },
			func(r *rig, tmp string) { must(r.t, os.Remove(tmp)) },
			StateStartFile, 0},
		{"eio",
			func(r *rig, tmp string) {
				r.disk.set(func(d *fakeDisk) { d.removeErr = map[string]error{tmp: syscall.EIO} })
			},
			func(r *rig, tmp string) { r.disk.set(func(d *fakeDisk) { d.removeErr = nil }) },
			StateDiskFailed, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			tmp := filepath.Join(r.project, StartTempName)
			tc.plant(r, tmp)
			r.start()
			c := r.conn()
			c.welcome()
			c.snapshot(0, size100x30)
			r.waitState(tc.want)
			r.eventually("the connection closed", c.closed)
			r.idle()
			if st := r.rec.Status(); st.Failures != tc.failures || st.Segments != 0 {
				t.Fatalf("status %+v", st)
			}
			if _, err := os.Lstat(filepath.Join(r.project, StartFileName)); !os.IsNotExist(err) {
				t.Fatalf("period-start made: %v", err)
			}
			tc.clear(r, tmp)
			r.clk.advance(time.Minute)
			c2 := r.conn()
			c2.welcome()
			c2.snapshot(0, size100x30)
			r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
			if st := r.rec.Status(); st.Failures != tc.failures || st.State != StateRecording || st.Segments != 1 {
				t.Fatalf("status %+v", st)
			}
			if _, err := os.Stat(filepath.Join(r.project, StartFileName)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
