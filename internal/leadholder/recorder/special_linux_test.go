package recorder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// A FIFO or a folder at the switch path or at period-start's path is no file
// to read: the recorder reaches switch-off or start-file within the operation
// time, on the system clock, and never disk-hung. Without O_NONBLOCK the open
// of a FIFO would wait for a writer and the operation would hang.
func TestSpecialFilesAtTheReadPaths(t *testing.T) {
	cases := []struct {
		name  string
		plant func(r *rig)
		want  string
	}{
		{"switch-fifo", func(r *rig) {
			must(r.t, os.Remove(r.switchF))
			must(r.t, syscall.Mkfifo(r.switchF, 0o644))
		}, StateSwitchOff},
		{"switch-folder", func(r *rig) {
			must(r.t, os.Remove(r.switchF))
			must(r.t, os.Mkdir(r.switchF, 0o755))
		}, StateSwitchOff},
		{"start-fifo", func(r *rig) {
			must(r.t, syscall.Mkfifo(filepath.Join(r.project, StartFileName), 0o640))
		}, StateStartFile},
		{"start-folder", func(r *rig) {
			must(r.t, os.Mkdir(filepath.Join(r.project, StartFileName), 0o750))
		}, StateStartFile},
	}
	const opTime = 2 * time.Second
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Limits{OpTimeout: opTime})
			r.cfg.Clock = SystemClock{}
			tc.plant(r)
			t0 := time.Now()
			r.start()
			r.eventually("a state", func() bool { return r.state() != "" })
			if d := time.Since(t0); d >= opTime {
				t.Fatalf("the check took %v", d)
			}
			if got := r.lines(); !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("state lines %v, want [%s]", got, tc.want)
			}
			if n := r.hub.attempts(); n != 0 {
				t.Fatalf("%d attach calls", n)
			}
		})
	}
}

// OSDisk.ReadSmall reads a small regular file and refuses, at once, a FIFO, a
// folder, a link, a missing file and a file over the bound.
func TestReadSmall(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "regular")
	must(t, os.WriteFile(regular, []byte("7d\n"), 0o644))
	big := filepath.Join(dir, "big")
	must(t, os.WriteFile(big, make([]byte, 65), 0o644))
	fifo := filepath.Join(dir, "fifo")
	must(t, syscall.Mkfifo(fifo, 0o644))
	folder := filepath.Join(dir, "folder")
	must(t, os.Mkdir(folder, 0o755))
	link := filepath.Join(dir, "link")
	must(t, os.Symlink(regular, link))

	type result struct {
		data []byte
		info Info
		err  error
	}
	read := func(path string) result {
		t.Helper()
		got := make(chan result, 1)
		go func() {
			b, fi, err := OSDisk{}.ReadSmall(path, 64)
			got <- result{b, fi, err}
		}()
		select {
		case res := <-got:
			return res
		case <-time.After(5 * time.Second):
			t.Fatalf("ReadSmall of %s hangs", filepath.Base(path))
		}
		return result{}
	}

	if res := read(regular); res.err != nil || string(res.data) != "7d\n" || !res.info.Mode.IsRegular() ||
		res.info.UID != uint32(os.Getuid()) || res.info.Mode.Perm() != 0o644 {
		t.Fatalf("regular: %q %+v %v", res.data, res.info, res.err)
	}
	if res := read(fifo); res.err == nil || res.info.Mode&fs.ModeIrregular == 0 {
		t.Fatalf("fifo: %+v %v", res.info, res.err)
	}
	if res := read(folder); res.err == nil || !res.info.Mode.IsDir() {
		t.Fatalf("folder: %+v %v", res.info, res.err)
	}
	if res := read(link); !errors.Is(res.err, syscall.ELOOP) {
		t.Fatalf("link: %v", res.err)
	}
	if res := read(filepath.Join(dir, "missing")); !errors.Is(res.err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", res.err)
	}
	if res := read(big); res.err == nil {
		t.Fatal("a file over the bound was read")
	}
}
