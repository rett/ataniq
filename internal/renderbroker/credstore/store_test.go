package credstore

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/transport"
)

const plantedKey = "bfl-PLANTED-" + "7c1e0a5d93f4b2869e1d0c7a5b3f8e2d"

// stateDir makes a broker state folder at 0700.
func stateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// noKey fails when err's text holds the key or a part of it.
func noKey(t *testing.T, err error, key string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, part := range []string{key, key[:min(len(key), 12)], key[max(0, len(key)-12):]} {
		if part != "" && strings.Contains(err.Error(), part) {
			t.Fatalf("the error holds key bytes: %v", err)
		}
	}
}

func TestEnterKeyRoundTrip(t *testing.T) {
	dir := stateDir(t)
	s := openStore(t, dir)
	folder := filepath.Join(dir, DirName)
	info, err := os.Lstat(folder)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("credentials folder %v %v", info, err)
	}
	if s.Entered() {
		t.Fatal("an empty store has a key")
	}
	if k, ok := s.Key("flux-prepaid-test"); ok || k != "" {
		t.Fatal("a key from an empty store")
	}
	if err := s.Check("flux-prepaid-test"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("check: %v", err)
	}
	must(t, s.Enter("flux-prepaid-test", []byte(plantedKey)))
	if k, ok := s.Key("flux-prepaid-test"); !ok || k != plantedKey {
		t.Fatalf("key %q %v", k, ok)
	}
	if !s.Entered() {
		t.Fatal("no key entered")
	}
	info, err = os.Lstat(filepath.Join(folder, "flux-prepaid-test"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", info, err)
	}
	names, _ := os.ReadDir(folder)
	if len(names) != 1 {
		t.Fatalf("folder holds %v", names)
	}
	labels, err := s.Labels()
	if err != nil || !slices.Equal(labels, []string{"flux-prepaid-test"}) {
		t.Fatalf("labels %v %v", labels, err)
	}

	// A new key replaces the old; a reopened store reads it.
	must(t, s.Enter("flux-prepaid-test", []byte("second-key")))
	again := openStore(t, dir)
	if k, ok := again.Key("flux-prepaid-test"); !ok || k != "second-key" {
		t.Fatalf("rotated key %q %v", k, ok)
	}
	must(t, again.Remove("flux-prepaid-test"))
	if _, ok := s.Key("flux-prepaid-test"); ok || s.Entered() {
		t.Fatal("a removed key is still there")
	}
	if err := s.Remove("flux-prepaid-test"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("remove twice: %v", err)
	}
}

// A leftover temporary file from a crashed write is never read or listed,
// and the next write of its label removes it.
func TestLeftoverTemporary(t *testing.T) {
	dir := stateDir(t)
	s := openStore(t, dir)
	folder := filepath.Join(dir, DirName)
	must(t, os.WriteFile(filepath.Join(folder, "lbl.new"), []byte("half"), 0o600))
	if _, ok := s.Key("lbl"); ok || s.Entered() {
		t.Fatal("a leftover temporary file is read")
	}
	if labels, err := s.Labels(); err != nil || len(labels) != 0 {
		t.Fatalf("labels %v %v", labels, err)
	}
	must(t, s.Enter("lbl", []byte(plantedKey)))
	if _, err := os.Lstat(filepath.Join(folder, "lbl.new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("leftover still there: %v", err)
	}
}

func TestEnterRefusals(t *testing.T) {
	dir := stateDir(t)
	s := openStore(t, dir)
	for _, label := range []string{"", "broker.key", "broker.key.new", "Flux", "../x", "a/b", "-a", strings.Repeat("a", 65)} {
		err := s.Enter(label, []byte(plantedKey))
		if !errors.Is(err, ErrLabel) {
			t.Fatalf("label %q: %v", label, err)
		}
		noKey(t, err, plantedKey)
		if _, ok := s.Key(label); ok {
			t.Fatalf("label %q read", label)
		}
	}
	for name, key := range map[string]string{
		"empty":     "",
		"space":     plantedKey[:20] + " " + plantedKey[20:],
		"LF":        plantedKey + "\n",
		"CR":        plantedKey + "\r",
		"tab":       "\t" + plantedKey,
		"non-ASCII": plantedKey + "é",
		"DEL":       plantedKey + "\x7f",
		"too long":  strings.Repeat("k", MaxKeyBytes+1),
	} {
		err := s.Enter("lbl", []byte(key))
		if !errors.Is(err, ErrKey) {
			t.Fatalf("%s: %v", name, err)
		}
		noKey(t, err, key)
	}
	names, _ := os.ReadDir(filepath.Join(dir, DirName))
	if len(names) != 0 {
		t.Fatalf("a refused entry wrote %v", names)
	}
	must(t, s.Enter("lbl", []byte(strings.Repeat("k", MaxKeyBytes))))
}

func TestOpenRefusals(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"group-readable state folder": func(t *testing.T) string {
			dir := stateDir(t)
			must(t, os.Chmod(dir, 0o750))
			return dir
		},
		"state folder a link": func(t *testing.T) string {
			dir := stateDir(t)
			link := filepath.Join(filepath.Dir(dir), "link")
			must(t, os.Symlink(dir, link))
			return link
		},
		"state folder a file": func(t *testing.T) string {
			file := filepath.Join(t.TempDir(), "file")
			must(t, os.WriteFile(file, nil, 0o600))
			return file
		},
		"missing state folder": func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") },
		"credentials folder 0755": func(t *testing.T) string {
			dir := stateDir(t)
			must(t, os.Mkdir(filepath.Join(dir, DirName), 0o700))
			must(t, os.Chmod(filepath.Join(dir, DirName), 0o755))
			return dir
		},
		"credentials folder a link": func(t *testing.T) string {
			dir := stateDir(t)
			other := filepath.Join(dir, "other")
			must(t, os.Mkdir(other, 0o700))
			must(t, os.Symlink("other", filepath.Join(dir, DirName)))
			return dir
		},
		"credentials folder a file": func(t *testing.T) string {
			dir := stateDir(t)
			must(t, os.WriteFile(filepath.Join(dir, DirName), nil, 0o600))
			return dir
		},
	}
	for name, make := range cases {
		t.Run(name, func(t *testing.T) {
			s, err := Open(make(t))
			if s != nil || !errors.Is(err, ErrUntrusted) {
				t.Fatalf("%v %v", s, err)
			}
		})
	}
	t.Run("another uid", func(t *testing.T) {
		s, err := open(stateDir(t), uint32(os.Getuid())+1)
		if s != nil || !errors.Is(err, ErrUntrusted) {
			t.Fatalf("%v %v", s, err)
		}
	})
	t.Run("umask", func(t *testing.T) {
		dir := stateDir(t)
		old := syscall.Umask(0o277)
		defer syscall.Umask(old)
		s := openStore(t, dir)
		must(t, s.Enter("lbl", []byte(plantedKey)))
		if _, ok := s.Key("lbl"); !ok {
			t.Fatal("no key under a tight umask")
		}
	})
}

// A key file of the wrong type, mode, link count or owner is never read.
func TestKeyFileRefusals(t *testing.T) {
	cases := map[string]func(t *testing.T, folder string){
		"mode 0644": func(t *testing.T, folder string) {
			must(t, os.Chmod(filepath.Join(folder, "lbl"), 0o644))
		},
		"mode 0400": func(t *testing.T, folder string) {
			must(t, os.Chmod(filepath.Join(folder, "lbl"), 0o400))
		},
		"a link": func(t *testing.T, folder string) {
			outside := filepath.Join(filepath.Dir(folder), "outside")
			must(t, os.Rename(filepath.Join(folder, "lbl"), outside))
			must(t, os.Symlink(outside, filepath.Join(folder, "lbl")))
		},
		"two links": func(t *testing.T, folder string) {
			must(t, os.Link(filepath.Join(folder, "lbl"), filepath.Join(folder, "copy")))
		},
		"a FIFO": func(t *testing.T, folder string) {
			must(t, os.Remove(filepath.Join(folder, "lbl")))
			must(t, syscall.Mkfifo(filepath.Join(folder, "lbl"), 0o600))
		},
		"a folder": func(t *testing.T, folder string) {
			must(t, os.Remove(filepath.Join(folder, "lbl")))
			must(t, os.Mkdir(filepath.Join(folder, "lbl"), 0o600))
		},
		"an empty file": func(t *testing.T, folder string) {
			must(t, os.Truncate(filepath.Join(folder, "lbl"), 0))
		},
		"a bad byte": func(t *testing.T, folder string) {
			must(t, os.WriteFile(filepath.Join(folder, "lbl"), []byte(plantedKey+"\n"), 0o600))
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			dir := stateDir(t)
			s := openStore(t, dir)
			must(t, s.Enter("lbl", []byte(plantedKey)))
			damage(t, filepath.Join(dir, DirName))
			if k, ok := s.Key("lbl"); ok || k != "" {
				t.Fatal("a refused key file is read")
			}
			err := s.Check("lbl")
			if err == nil {
				t.Fatal("check passes")
			}
			noKey(t, err, plantedKey)
			if s.Entered() {
				t.Fatal("a refused key counts as entered")
			}
		})
	}
	t.Run("another uid", func(t *testing.T) {
		dir := stateDir(t)
		s := openStore(t, dir)
		must(t, s.Enter("lbl", []byte(plantedKey)))
		s.uid++
		if _, ok := s.Key("lbl"); ok {
			t.Fatal("a key of another uid is read")
		}
	})
	t.Run("a stray name", func(t *testing.T) {
		dir := stateDir(t)
		s := openStore(t, dir)
		must(t, s.Enter("lbl", []byte(plantedKey)))
		must(t, os.WriteFile(filepath.Join(dir, DirName, "Stray.txt"), nil, 0o600))
		if _, err := s.Labels(); !errors.Is(err, ErrUntrusted) {
			t.Fatalf("labels: %v", err)
		}
		if s.Entered() {
			t.Fatal("entered with a stray name")
		}
	})
}

// Readers during a rotation see the old key or the new one, whole.
func TestConcurrentRotation(t *testing.T) {
	s := openStore(t, stateDir(t))
	keys := []string{strings.Repeat("a", 2048), strings.Repeat("b", 2048)}
	must(t, s.Enter("lbl", []byte(keys[0])))
	var wg sync.WaitGroup
	stop := make(chan struct{})
	bad := make(chan string, 1)
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				k, ok := s.Key("lbl")
				if !ok || !slices.Contains(keys, k) {
					select {
					case bad <- "a torn or missing key":
					default:
					}
					return
				}
			}
		})
	}
	for i := range 200 {
		must(t, s.Enter("lbl", []byte(keys[i%2])))
	}
	close(stop)
	wg.Wait()
	select {
	case msg := <-bad:
		t.Fatal(msg)
	default:
	}
}

type nullTransport struct{}

func (nullTransport) Send(rbstate.Request) (rbstate.Response, error) { return rbstate.Response{}, nil }

// The store is the transport's Credentials: Select keeps the fake transport
// until an owner-entered key exists.
func TestTransportSelect(t *testing.T) {
	s := openStore(t, stateDir(t))
	o := transport.Options{Allow: []string{"api.example.com"}, Hosts: []string{"api.example.com"}, Credentials: s}
	fake := nullTransport{}
	got, err := transport.Select(fake, o)
	if err != nil || got != rbstate.Transport(fake) {
		t.Fatalf("no key: %T %v", got, err)
	}
	must(t, s.Enter("lbl", []byte(plantedKey)))
	got, err = transport.Select(fake, o)
	if _, real := got.(*transport.Transport); err != nil || !real {
		t.Fatalf("a key on file: %T %v", got, err)
	}
}
