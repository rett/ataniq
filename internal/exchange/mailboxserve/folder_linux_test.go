//go:build linux

package mailboxserve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/exchange/mailboxwire"
)

func TestNames(t *testing.T) {
	for _, n := range []fileName{{1, result, nonce(1)}, {mailboxwire.MaxNumber, letter, nonce(2)}, {20, log, strings.Repeat("f", 32)}} {
		if got, ok := parseName(n.String()); !ok || got != n {
			t.Errorf("%s parsed to %+v, %v", n, got, ok)
		}
	}
	good := fileName{1, log, nonce(1)}.String()
	for _, s := range []string{
		"", ".txt", "x", good + ".txt", good + "~", " " + good, strings.TrimSuffix(good, ".txt"), "0" + good, good[1:],
		strings.Replace(good, "00000001", "00000000", 1), strings.Replace(good, "log", "note", 1),
		strings.Replace(good, "log", "LOG", 1), strings.Replace(good, "-log-", "-log--", 1), strings.Replace(good, "a", "A", 1) + "x",
	} {
		if n, ok := parseName(s); ok {
			t.Errorf("%q parsed to %+v", s, n)
		}
	}
}

// TestOddFolder: anything in the folder that this service does not put there
// is a refusal, whatever it is and under whichever name, and it stays as it
// is.
func TestOddFolder(t *testing.T) {
	final := fileName{1, letter, nonce(9)}.String()
	plants := map[string]func(p string) error{
		"a link to a file":  func(p string) error { return os.Symlink("/etc/passwd", p) },
		"a link to nothing": func(p string) error { return os.Symlink("nothing", p) },
		"a FIFO":            func(p string) error { return unix.Mkfifo(p, 0o600) },
		"a folder":          func(p string) error { return os.Mkdir(p, 0o700) },
		"a socket":          func(p string) error { return unix.Mknod(p, unix.S_IFSOCK|0o600, 0) },
	}
	for what, plant := range plants {
		for _, name := range []string{final, leftoverName, "other"} {
			root, box := makeView(t)
			if err := plant(filepath.Join(box, name)); err != nil {
				t.Fatal(err)
			}
			unchanged(t, box, func() {
				got := serve(t, passing(root), hello(t, letter, nonce(1), "x")+"x")
				if got.errw != "refused odd-folder\n" {
					t.Errorf("%s named %s: %+v", what, name, got)
				}
			})
		}
	}
	for what, spoil := range map[string]func(t *testing.T, box string){
		"a file of another name": func(t *testing.T, box string) { writeFile(t, filepath.Join(box, "notes.txt"), "x") },
		"another leftover":       func(t *testing.T, box string) { writeFile(t, filepath.Join(box, ".incoming2"), "x") },
		"a number twice": func(t *testing.T, box string) {
			writeFile(t, filepath.Join(box, fileName{4, letter, nonce(8)}.String()), "x")
			writeFile(t, filepath.Join(box, fileName{4, letter, nonce(9)}.String()), "x")
		},
		"a nonce twice": func(t *testing.T, box string) {
			writeFile(t, filepath.Join(box, fileName{4, letter, nonce(9)}.String()), "x")
			writeFile(t, filepath.Join(box, fileName{5, letter, nonce(9)}.String()), "x")
		},
		"a folder that a group may write": func(t *testing.T, box string) {
			if err := os.Chmod(box, 0o770); err != nil {
				t.Fatal(err)
			}
		},
	} {
		root, box := makeView(t)
		spoil(t, box)
		unchanged(t, box, func() {
			if got := serve(t, passing(root), hello(t, letter, nonce(1), "x")+"x"); got.errw != "refused odd-folder\n" {
				t.Errorf("%s: %+v", what, got)
			}
		})
	}
}

// TestANameThatAppears: a link or a FIFO that appears at the temporary or at
// the final name after the folder was read is neither followed, opened nor
// replaced.
func TestANameThatAppears(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	writeFile(t, outside, "as it was")
	final := fileName{1, letter, nonce(1)}.String()
	for _, tc := range []struct{ part, name string }{{"look", leftoverName}, {"look", final}, {"sync-file", final}} {
		for what, plant := range map[string]func(p string) error{
			"a link": func(p string) error { return os.Symlink(outside, p) },
			"a FIFO": func(p string) error { return unix.Mkfifo(p, 0o600) },
			"a file": func(p string) error { return os.WriteFile(p, []byte("another"), 0o600) },
		} {
			root, box := makeView(t)
			planted := filepath.Join(box, tc.name)
			cfg := passing(root)
			cfg.after = func(part string) {
				if part == tc.part {
					if err := plant(planted); err != nil {
						t.Error(err)
					}
				}
			}
			got := serve(t, cfg, hello(t, letter, nonce(1), "x")+"x")
			if got.errw != "refused odd-folder\n" {
				t.Errorf("%s at %s after %s: %+v", what, tc.name, tc.part, got)
			}
			if n := names(t, box); !slices.Equal(n, []string{tc.name}) {
				t.Errorf("%s at %s after %s: the folder holds %q", what, tc.name, tc.part, n)
			}
			if fi, err := os.Lstat(planted); err != nil || (what == "a file") != fi.Mode().IsRegular() {
				t.Errorf("%s at %s was replaced: %v, %v", what, tc.name, fi, err)
			}
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "as it was" {
		t.Errorf("the link's target holds %q", b)
	}
}

// crash is what a test panics with to stop a delivery as a kill would.
type crash struct{}

// TestCrash stops a delivery after each part. The folder then holds only what
// the rules allow, never a part of a file under a final name, and the same
// delivery again gets the number 1 with the whole file; so does a second one
// the number 2.
func TestCrash(t *testing.T) {
	body := "the whole text\n"
	whole := FirstLine(letter) + "\n" + body
	final := fileName{1, letter, nonce(1)}.String()
	parts := []string{"lock", "look", "clean", "create", "half", "write", "sync-file", "rename", "sync-folder"}
	for _, stop := range parts {
		t.Run(stop, func(t *testing.T) {
			root, box := makeView(t)
			// A delivery that died before left its file.
			writeFile(t, filepath.Join(box, leftoverName), "an old part")
			cfg := passing(root)
			reached := false
			cfg.after = func(part string) {
				if part == stop {
					reached = true
					panic(crash{})
				}
			}
			if stop == "half" {
				cfg.write = func(f *os.File, b []byte) (int, error) {
					f.Write(b[:len(b)/2])
					cfg.after("half")
					return 0, nil
				}
			}
			func() {
				defer func() {
					if r := recover(); r != nil && r != (crash{}) {
						panic(r)
					}
				}()
				serve(t, cfg, hello(t, letter, nonce(1), body)+body)
			}()
			if !reached {
				t.Fatal("the delivery did not reach the part")
			}
			for _, n := range names(t, box) {
				if b, _ := os.ReadFile(filepath.Join(box, n)); n != leftoverName && (n != final || string(b) != whole) {
					t.Errorf("after the crash %s holds %q", n, b)
				}
			}
			deliver(t, passing(root), letter, nonce(1), body, 1)
			deliver(t, passing(root), letter, nonce(2), body, 2)
			if n := names(t, box); !slices.Equal(n, []string{final, fileName{2, letter, nonce(2)}.String()}) {
				t.Errorf("the folder holds %q", n)
			}
			if b, _ := os.ReadFile(filepath.Join(box, final)); string(b) != whole {
				t.Errorf("the file holds %q", b)
			}
		})
	}
}

// TestTheOrderOfTheParts: the file is synced before it gets its name, and the
// folder after.
func TestTheOrderOfTheParts(t *testing.T) {
	root, box := makeView(t)
	var parts []string
	cfg := passing(root)
	cfg.after = func(part string) { parts = append(parts, part) }
	cfg.sync = func(name string, f *os.File) error {
		parts = append(parts, "sync "+name+" "+strings.Join(names(t, box), ","))
		return f.Sync()
	}
	deliver(t, cfg, letter, nonce(1), "x", 1)
	want := []string{"view-names", "view", "lock", "look", "create", "write", "sync file .incoming", "sync-file", "rename",
		"sync folder " + fileName{1, letter, nonce(1)}.String(), "sync-folder"}
	if !slices.Equal(parts, want) {
		t.Errorf("the parts %q\nwant %q", parts, want)
	}
}

// TestWriteFails: a full disk or a failing sync is a refusal that leaves
// nothing, and the next delivery passes.
func TestWriteFails(t *testing.T) {
	for name, spoil := range map[string]func(*Config){
		"no room at all": func(c *Config) { c.write = func(*os.File, []byte) (int, error) { return 0, unix.ENOSPC } },
		"room for a part": func(c *Config) {
			c.write = func(f *os.File, b []byte) (int, error) { n, _ := f.Write(b[:3]); return n, unix.ENOSPC }
		},
		"a short write": func(c *Config) { c.write = func(f *os.File, b []byte) (int, error) { return f.Write(b[:3]) } },
		"the sync": func(c *Config) {
			c.sync = func(name string, f *os.File) error { return map[string]error{"file": unix.EIO}[name] }
		},
	} {
		root, box := makeView(t)
		cfg := passing(root)
		spoil(&cfg)
		unchanged(t, box, func() { refused(t, serve(t, cfg, hello(t, letter, nonce(1), "text")+"text"), "write") })
		if t.Failed() {
			t.Fatalf("the case: %s", name)
		}
		deliver(t, passing(root), letter, nonce(1), "text", 1)
	}
}

// TestTheFolderSyncFails: the file is there and nobody knows for how long, so
// the caller gets no answer. The same delivery again is unclear as long as the
// sync fails and then gets the number.
func TestTheFolderSyncFails(t *testing.T) {
	root, box := makeView(t)
	bad := passing(root)
	bad.sync = func(name string, f *os.File) error { return map[string]error{"folder": unix.EIO}[name] }
	for range 2 {
		got := serve(t, bad, hello(t, letter, nonce(1), "text")+"text")
		if got.status != 1 || got.socket != "" || got.errw != "unclear kind=letter number=00000001 size=4 project=p role=r\n" {
			t.Errorf("%+v", got)
		}
	}
	deliver(t, passing(root), letter, nonce(1), "text", 1)
	if n := names(t, box); len(n) != 1 {
		t.Errorf("the folder holds %q", n)
	}
}

// TestRepeats: the same nonce, kind and body again gives the number that is
// there and writes nothing; another body is refused; another kind is another
// delivery.
func TestRepeats(t *testing.T) {
	root, box := makeView(t)
	cfg := passing(root)
	res := resultBody(t, nonce(1))
	deliver(t, cfg, letter, nonce(1), "one\n", 1)
	deliver(t, cfg, log, nonce(1), "| one\n", 2)
	deliver(t, cfg, result, nonce(1), res, 3)
	unchanged(t, box, func() {
		deliver(t, cfg, letter, nonce(1), "one\n", 1)
		deliver(t, cfg, log, nonce(1), "| one\n", 2)
		deliver(t, cfg, result, nonce(1), res, 3)
		for _, other := range []string{"two\n", "one", "one\n\n", FirstLine(letter) + "\none\n"} {
			refused(t, serve(t, cfg, hello(t, letter, nonce(1), other)+other), "nonce-used")
		}
	})
	// A file that an earlier wording of the first line heads is the same one.
	old := filepath.Join(box, fileName{4, letter, nonce(4)}.String())
	writeFile(t, old, "[An earlier wording.]\nfour\n")
	deliver(t, cfg, letter, nonce(4), "four\n", 4)
	// The number follows the highest and not the count.
	writeFile(t, filepath.Join(box, fileName{70, letter, nonce(70)}.String()), "x")
	deliver(t, cfg, letter, nonce(5), "five\n", 71)
}

// TestManyAtOnce: deliveries at the same moment each get a number of their
// own, and none is lost.
func TestManyAtOnce(t *testing.T) {
	const n = 24
	root, box := makeView(t)
	cfg := passing(root)
	cfg.LockTimeout = 60 * time.Second
	numbers := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		// Two of each delivery: the later one is a repeat.
		for range 2 {
			wg.Go(func() {
				body := fmt.Sprintf("letter %d\n", i)
				got := serve(t, cfg, hello(t, letter, nonce(i+1), body)+body)
				if got.number() == 0 {
					t.Errorf("letter %d: %+v", i, got)
				}
			})
		}
	}
	wg.Wait()
	for _, name := range names(t, box) {
		f, ok := parseName(name)
		if !ok {
			t.Fatalf("the folder holds %s", name)
		}
		var i int
		fmt.Sscanf(f.nonce, "%x", &i)
		if numbers[i-1] != 0 {
			t.Errorf("letter %d is there twice", i-1)
		}
		numbers[i-1] = f.number
		if b, _ := os.ReadFile(filepath.Join(box, name)); string(b) != FirstLine(letter)+"\n"+fmt.Sprintf("letter %d\n", i-1) {
			t.Errorf("%s holds %q", name, b)
		}
	}
	slices.Sort(numbers)
	for i, got := range numbers {
		if got != i+1 {
			t.Fatalf("the numbers are %v", numbers)
		}
	}
}

// TestBusy: a lock that is not given up is a refusal after the waiting time.
func TestBusy(t *testing.T) {
	root, box := makeView(t)
	held, err := os.Open(box)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := unix.Flock(int(held.Fd()), unix.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	cfg := passing(root)
	cfg.LockTimeout = 200 * time.Millisecond
	start := time.Now()
	refused(t, serve(t, cfg, hello(t, letter, nonce(1), "x")+"x"), "busy")
	within(t, start, 200*time.Millisecond, 4*time.Second)
	cfg.LockTimeout = 30 * time.Second
	freed := make(chan struct{})
	go func() {
		defer close(freed)
		time.Sleep(100 * time.Millisecond)
		held.Close()
	}()
	deliver(t, cfg, letter, nonce(1), "x", 1)
	<-freed
}

// TestFull holds the three ways in which the folder is full. Nothing is
// removed, a leftover included, and a repeat still gets its number.
func TestFull(t *testing.T) {
	fill := func(t *testing.T, box string, from, to int) {
		for i := from; i <= to; i++ {
			writeFile(t, filepath.Join(box, fileName{i, letter, nonce(i)}.String()), FirstLine(letter)+"\nx")
		}
	}
	full := func(t *testing.T, cfg Config, box string) {
		t.Helper()
		writeFile(t, filepath.Join(box, leftoverName), "a part")
		unchanged(t, box, func() {
			refused(t, serve(t, cfg, hello(t, letter, nonce(1000), "x")+"x"), "full")
			deliver(t, cfg, letter, nonce(1), "x", 1)
		})
	}
	t.Run("files", func(t *testing.T) {
		root, box := makeView(t)
		fill(t, box, 1, MaxFiles-1)
		deliver(t, passing(root), letter, nonce(MaxFiles), "x", MaxFiles)
		full(t, passing(root), box)
	})
	t.Run("bytes", func(t *testing.T) {
		root, box := makeView(t)
		fill(t, box, 1, 1)
		small := int64(len(FirstLine(letter)) + 2)
		// One sparse file leaves room for exactly one more letter.
		big := filepath.Join(box, fileName{2, letter, nonce(2)}.String())
		writeFile(t, big, "")
		if err := os.Truncate(big, MaxBytes-2*small); err != nil {
			t.Fatal(err)
		}
		if got := serve(t, passing(root), hello(t, letter, nonce(1000), "xx")+"xx"); got.errw != "refused full\n" {
			t.Errorf("one byte over: %+v", got)
		}
		deliver(t, passing(root), letter, nonce(3), "x", 3)
		full(t, passing(root), box)
	})
	t.Run("numbers", func(t *testing.T) {
		root, box := makeView(t)
		fill(t, box, 1, 1)
		fill(t, box, mailboxwire.MaxNumber-1, mailboxwire.MaxNumber-1)
		deliver(t, passing(root), letter, nonce(3), "x", mailboxwire.MaxNumber)
		full(t, passing(root), box)
	})
	t.Run("more names than are looked at", func(t *testing.T) {
		root, box := makeView(t)
		fill(t, box, 1, maxNames+1)
		if got := serve(t, passing(root), hello(t, letter, nonce(1), "x")+"x"); got.errw != "refused odd-folder\n" {
			t.Errorf("%+v", got)
		}
	})
}

// TestAReaderSeesNoPart reads the folder all the time while letters of the
// full size arrive: a file under a final name is always whole.
func TestAReaderSeesNoPart(t *testing.T) {
	root, box := makeView(t)
	body := strings.Repeat("a", mailboxwire.MaxBody(letter)-1) + "\n"
	want := len(FirstLine(letter)) + 1 + len(body)
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			found, _ := filepath.Glob(filepath.Join(box, "*.txt"))
			for _, p := range found {
				if b, err := os.ReadFile(p); err != nil || len(b) != want {
					done <- errors.Join(err, fmt.Errorf("%s has %d bytes", filepath.Base(p), len(b)))
					return
				}
			}
		}
	}()
	for i := 1; i <= 20; i++ {
		deliver(t, passing(root), letter, nonce(i), body, i)
	}
	close(stop)
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// TestAnotherAccount: the open folder and every file in it must belong to the
// account, also when the path did at the first check.
func TestAnotherAccount(t *testing.T) {
	root, box := makeView(t)
	writeFile(t, filepath.Join(box, fileName{1, letter, nonce(1)}.String()), "x")
	for euid, want := range map[int]bool{os.Geteuid(): true, os.Geteuid() + 1: false} {
		s := &server{cfg: passing(root), euid: euid}
		if dir, err := s.openView(); (err == nil) != want {
			t.Errorf("the folder for %d: %v", euid, err)
		} else if err == nil {
			dir.Close()
		}
		dir, err := openFolder(box)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := look(dir, euid); ok != want {
			t.Errorf("the file for %d: %v", euid, ok)
		}
		dir.Close()
	}
}
