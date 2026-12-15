package diskstore

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
)

// stateDir makes a private state folder, as the service's StateDirectory.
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
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// domainBytes is a store domain in canonical form with the given envelopes,
// each envelope a JSON object text.
func domainBytes(t *testing.T, envelopes map[string]string) []byte {
	t.Helper()
	var members []string
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range envelopes {
			if !yield(id) {
				return
			}
		}
	}) {
		members = append(members, fmt.Sprintf("%q:%s", id, envelopes[id]))
	}
	wire := `{"audit":[],"config":{"version":"v"},"envelopes":{` + strings.Join(members, ",") +
		`},"fenced":{},"last_time":null,"qualifications":{}}`
	canonical, err := rbjson.Canonicalize([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

// entry is an envelope entry with one attempt whose outputs hold the given
// base64 bodies by slot.
func entry(n int, bodies map[string]string) string {
	var outputs []string
	for slot, body := range bodies {
		outputs = append(outputs, fmt.Sprintf(`%q:{"body_b64":%q,"media_type":"image/png","sha256":"sha256:x","size":1}`, slot, body))
	}
	return fmt.Sprintf(`{"attempts":{"a1":{"outputs":{%s},"phase":"settled"}},"counters":{"n":%d},"receipts":[]}`,
		strings.Join(outputs, ","), n)
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func mustLoad(t *testing.T, s *Store) []byte {
	t.Helper()
	wire, err := s.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode()
}

func list(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A saved domain reads back byte for byte, in this process and the next,
// laid out as one file per envelope and per output body, all private.
func TestDiskRoundTrip(t *testing.T) {
	dir := stateDir(t)
	s := openStore(t, dir)
	if _, err := s.LoadStore(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("new folder: %v, want ErrEmpty", err)
	}
	wire := domainBytes(t, map[string]string{
		"renv-a": entry(1, map[string]string{"out": b64("ABC"), "empty": ""}),
		"renv-b": entry(2, map[string]string{"out": b64("ABC"), "odd": "not base64!"}),
		"renv-c": `{"attempts":{},"counters":{"n":3}}`,
	})
	if err := s.SaveStore(wire); err != nil {
		t.Fatal(err)
	}
	if got := mustLoad(t, s); !bytes.Equal(got, wire) {
		t.Fatalf("load:\n%s\nwant\n%s", got, wire)
	}
	domain := filepath.Join(dir, "store")
	if m := mode(t, domain); m != os.ModeDir|0o700 {
		t.Fatalf("domain folder mode %v", m)
	}
	for _, sub := range []string{"envelopes", "outputs"} {
		if m := mode(t, filepath.Join(domain, sub)); m != os.ModeDir|0o700 {
			t.Fatalf("%s mode %v", sub, m)
		}
		for _, name := range list(t, filepath.Join(domain, sub)) {
			if m := mode(t, filepath.Join(domain, sub, name)); m != 0o600 {
				t.Fatalf("%s/%s mode %v", sub, name, m)
			}
		}
	}
	if m := mode(t, filepath.Join(domain, "root")); m != 0o600 {
		t.Fatalf("root mode %v", m)
	}
	if n := len(list(t, filepath.Join(domain, "envelopes"))); n != 3 {
		t.Fatalf("%d envelope files, want 3", n)
	}
	// "ABC" twice and the empty body; the body that is not base64 stays in
	// its entry.
	outputs := list(t, filepath.Join(domain, "outputs"))
	if len(outputs) != 2 {
		t.Fatalf("output files %v, want 2", outputs)
	}
	abc := refOf([]byte("ABC")).name
	if raw, err := os.ReadFile(filepath.Join(domain, "outputs", abc)); err != nil || string(raw) != "ABC" {
		t.Fatalf("the output file holds %q, %v", raw, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadStore(); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed: %v", err)
	}
	again := openStore(t, dir)
	if got := mustLoad(t, again); !bytes.Equal(got, wire) {
		t.Fatal("the next process reads another domain")
	}
}

// The witness has a folder of its own beside the store, with no outputs.
func TestDiskWitness(t *testing.T) {
	dir := stateDir(t)
	w, err := OpenWitness(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	s := openStore(t, dir)
	wire := []byte(`{"audit":0,"envelopes":{"renv-a":{"current":null,"previous":null}},"generation":1,"last_time":null}`)
	if err := w.SaveWitness(wire, rbstate.Evidence{}); err != nil {
		t.Fatal(err)
	}
	if got, err := w.LoadWitness(); err != nil || !bytes.Equal(got, wire) {
		t.Fatalf("witness: %s, %v", got, err)
	}
	if _, err := s.LoadStore(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("the store reads the witness: %v", err)
	}
	if names := list(t, filepath.Join(dir, "witness")); !slices.Equal(names, []string{"envelopes", "root"}) {
		t.Fatalf("witness folder %v", names)
	}
	// A witness root copied into the store's folder is not a store.
	root, _ := os.ReadFile(filepath.Join(dir, "witness", "root"))
	if err := os.WriteFile(filepath.Join(dir, "store", "root"), root, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadStore(); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a witness root read as the store: %v", err)
	}
}

// The state folder also holds the broker key (broker.key, written through
// broker.key.new). The store makes, reads, lists and removes nothing there
// but its own folder.
func TestDiskLeavesBrokerKeyAlone(t *testing.T) {
	dir := stateDir(t)
	for _, name := range []string{"broker.key", "broker.key.new"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+" secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Names the store would remove inside its own folders.
	odd := []string{tmpPrefix + "0011", refOf([]byte("x")).name}
	for _, name := range odd {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := list(t, dir)
	for round := range 3 {
		s := openStore(t, dir)
		w, err := OpenWitness(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			wire := domainBytes(t, map[string]string{"renv-a": entry(round*2+i, map[string]string{"out": b64(fmt.Sprint(round, i))})})
			if err := s.SaveStore(wire); err != nil {
				t.Fatal(err)
			}
			mustLoad(t, s)
			if err := w.SaveWitness([]byte(fmt.Sprintf(`{"envelopes":{},"generation":%d}`, round*2+i)), rbstate.Evidence{}); err != nil {
				t.Fatal(err)
			}
		}
		s.Close()
		w.Close()
	}
	after := list(t, dir)
	if want := append(slices.Clone(before), "store", "witness"); !slices.Equal(after, slices.Sorted(slices.Values(want))) {
		t.Fatalf("state folder %v, before %v", after, before)
	}
	for _, name := range []string{"broker.key", "broker.key.new"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != name+" secret" {
			t.Fatalf("%s: %q, %v", name, data, err)
		}
	}
}

// A save writes only the envelope and output files that changed, and
// removes the ones the new root no longer names.
func TestDiskWritesOnlyChangedEnvelopes(t *testing.T) {
	dir := stateDir(t)
	s := openStore(t, dir)
	var points []string
	s.d.step = func(p string) error { points = append(points, p); return nil }
	first := domainBytes(t, map[string]string{
		"renv-a": entry(1, map[string]string{"out": b64("big body a")}),
		"renv-b": entry(1, map[string]string{"out": b64("big body b")}),
	})
	if err := s.SaveStore(first); err != nil {
		t.Fatal(err)
	}
	count := func(point string) int {
		n := 0
		for _, p := range points {
			if p == point {
				n++
			}
		}
		return n
	}
	if count("rename envelope") != 2 || count("rename output") != 2 || count("rename root") != 1 {
		t.Fatalf("first save: %v", points)
	}
	points = nil
	second := domainBytes(t, map[string]string{
		"renv-a": entry(2, map[string]string{"out": b64("big body a")}),
		"renv-b": entry(1, map[string]string{"out": b64("big body b")}),
	})
	if err := s.SaveStore(second); err != nil {
		t.Fatal(err)
	}
	if count("rename envelope") != 1 || count("rename output") != 0 || count("rename root") != 1 {
		t.Fatalf("second save: %v", points)
	}
	if n := len(list(t, filepath.Join(dir, "store", "envelopes"))); n != 2 {
		t.Fatalf("%d envelope files after the second save, want 2", n)
	}
	// The next process checks every file once, and then rewrites none it
	// read back.
	s.Close()
	s = openStore(t, dir)
	if !bytes.Equal(mustLoad(t, s), second) {
		t.Fatal("load")
	}
	points = nil
	s.d.step = func(p string) error { points = append(points, p); return nil }
	if err := s.SaveStore(second); err != nil {
		t.Fatal(err)
	}
	if count("rename envelope") != 0 || count("rename output") != 0 {
		t.Fatalf("unchanged save rewrote files: %v", points)
	}
}

func TestDiskLocked(t *testing.T) {
	dir := stateDir(t)
	s := openStore(t, dir)
	if _, err := OpenStore(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second open: %v, want ErrLocked", err)
	}
	// The witness is another domain with a lock of its own.
	w, err := OpenWitness(dir)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	s.Close()
	openStore(t, dir)
}

// Folders and files that are not private, symbolic links and things that
// are not plain files are refused.
func TestDiskRefusesNotPrivate(t *testing.T) {
	t.Run("state folder", func(t *testing.T) {
		dir := stateDir(t)
		os.Chmod(dir, 0o750)
		if _, err := OpenStore(dir); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("state folder link", func(t *testing.T) {
		dir := stateDir(t)
		link := dir + "-link"
		os.Symlink(dir, link)
		if _, err := OpenStore(link); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("relative path", func(t *testing.T) {
		if _, err := OpenStore("state"); err == nil {
			t.Fatal("accepted")
		}
	})
	t.Run("domain folder", func(t *testing.T) {
		dir := stateDir(t)
		os.Mkdir(filepath.Join(dir, "store"), 0o700)
		os.Chmod(filepath.Join(dir, "store"), 0o705)
		if _, err := OpenStore(dir); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("domain folder link", func(t *testing.T) {
		dir := stateDir(t)
		other := stateDir(t)
		os.Symlink(other, filepath.Join(dir, "store"))
		if _, err := OpenStore(dir); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("envelopes link", func(t *testing.T) {
		dir := stateDir(t)
		os.Mkdir(filepath.Join(dir, "store"), 0o700)
		os.Symlink(stateDir(t), filepath.Join(dir, "store", "envelopes"))
		if _, err := OpenStore(dir); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	saved := func(t *testing.T) (string, *Store) {
		dir := stateDir(t)
		s := openStore(t, dir)
		if err := s.SaveStore(domainBytes(t, map[string]string{"renv-a": entry(1, map[string]string{"out": b64("x")})})); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, "store"), s
	}
	t.Run("root mode", func(t *testing.T) {
		domain, s := saved(t)
		os.Chmod(filepath.Join(domain, "root"), 0o640)
		if _, err := s.LoadStore(); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("root link", func(t *testing.T) {
		domain, s := saved(t)
		os.Rename(filepath.Join(domain, "root"), filepath.Join(domain, "elsewhere"))
		os.Symlink("elsewhere", filepath.Join(domain, "root"))
		if _, err := s.LoadStore(); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("root pipe", func(t *testing.T) {
		domain, s := saved(t)
		os.Remove(filepath.Join(domain, "root"))
		if err := syscall.Mkfifo(filepath.Join(domain, "root"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoadStore(); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("output link", func(t *testing.T) {
		domain, s := saved(t)
		name := refOf([]byte("x")).name
		path := filepath.Join(domain, "outputs", name)
		os.Rename(path, path+"-moved")
		os.Symlink(name+"-moved", path)
		s.Close()
		s = openStore(t, filepath.Dir(domain))
		if _, err := s.LoadStore(); !errors.Is(err, ErrNotPrivate) {
			t.Fatalf("%v", err)
		}
	})
}

// Any change to a file the root names is found on read.
func TestDiskDetectsDamage(t *testing.T) {
	wire := func(t *testing.T) []byte {
		return domainBytes(t, map[string]string{"renv-a": entry(1, map[string]string{"out": b64("output bytes")})})
	}
	outputName := refOf([]byte("output bytes")).name
	envelopeFile := func(t *testing.T, domain string) string {
		names := list(t, filepath.Join(domain, "envelopes"))
		if len(names) != 1 {
			t.Fatalf("envelope files %v", names)
		}
		return filepath.Join(domain, "envelopes", names[0])
	}
	for name, damage := range map[string]func(t *testing.T, domain string){
		"output byte flipped": func(t *testing.T, domain string) {
			path := filepath.Join(domain, "outputs", outputName)
			data, _ := os.ReadFile(path)
			data[0] ^= 1
			os.WriteFile(path, data, 0o600)
		},
		"output cut short": func(t *testing.T, domain string) {
			os.Truncate(filepath.Join(domain, "outputs", outputName), 3)
		},
		"output missing": func(t *testing.T, domain string) {
			os.Remove(filepath.Join(domain, "outputs", outputName))
		},
		"envelope changed": func(t *testing.T, domain string) {
			path := envelopeFile(t, domain)
			data, _ := os.ReadFile(path)
			os.WriteFile(path, bytes.Replace(data, []byte(`"n":1`), []byte(`"n":2`), 1), 0o600)
		},
		"envelope missing": func(t *testing.T, domain string) {
			os.Remove(envelopeFile(t, domain))
		},
		"root digest": func(t *testing.T, domain string) {
			path := filepath.Join(domain, "root")
			data, _ := os.ReadFile(path)
			i := bytes.LastIndex(data, []byte(`"sha256":"sha256:`)) + len(`"sha256":"sha256:`)
			data[i] ^= 1
			os.WriteFile(path, data, 0o600)
		},
		"root names a path": func(t *testing.T, domain string) {
			path := filepath.Join(domain, "root")
			data, _ := os.ReadFile(path)
			name := filepath.Base(envelopeFile(t, domain))
			os.WriteFile(path, bytes.Replace(data, []byte(name), []byte("../../broker.key"), 1), 0o600)
		},
		"root not canonical": func(t *testing.T, domain string) {
			path := filepath.Join(domain, "root")
			data, _ := os.ReadFile(path)
			os.WriteFile(path, append([]byte(" "), data...), 0o600)
		},
		"root over the limit": func(t *testing.T, domain string) {
			os.Truncate(filepath.Join(domain, "root"), MaxDocumentBytes+1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := stateDir(t)
			s := openStore(t, dir)
			if err := s.SaveStore(wire(t)); err != nil {
				t.Fatal(err)
			}
			s.Close()
			damage(t, filepath.Join(dir, "store"))
			s = openStore(t, dir)
			if got, err := s.LoadStore(); !errors.Is(err, ErrDamaged) {
				t.Fatalf("load after damage: %v\n%s", err, got)
			}
			// Damage found on read does not break the store: a save
			// writes the domain whole again.
			if err := s.SaveStore(wire(t)); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(mustLoad(t, s), wire(t)) {
				t.Fatal("rewritten domain")
			}
		})
	}
}

// A save refused before it writes leaves the store as it was and usable.
func TestDiskRefusesInput(t *testing.T) {
	if MaxOutputBytes != 256<<20 {
		t.Fatalf("MaxOutputBytes %d, want 256 MiB", MaxOutputBytes)
	}
	dir := stateDir(t)
	s := openStore(t, dir)
	good := domainBytes(t, map[string]string{"renv-a": entry(1, map[string]string{"out": b64("1234")})})
	if err := s.SaveStore(good); err != nil {
		t.Fatal(err)
	}
	s.d.limits.output = 4
	for name, c := range map[string]struct {
		wire []byte
		want error
	}{
		"spaces":       {append([]byte(" "), good...), ErrMalformed},
		"not json":     {[]byte("{"), ErrMalformed},
		"no envelopes": {[]byte(`{"config":{}}`), ErrMalformed},
		"null entry":   {[]byte(`{"envelopes":{"renv-a":null}}`), ErrMalformed},
		"over limit":   {domainBytes(t, map[string]string{"renv-a": entry(1, map[string]string{"out": b64("12345")})}), ErrTooLarge},
	} {
		if err := s.SaveStore(c.wire); !errors.Is(err, c.want) || errors.Is(err, ErrBroken) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if !bytes.Equal(mustLoad(t, s), good) {
		t.Fatal("a refused save changed the domain")
	}
	at := domainBytes(t, map[string]string{"renv-a": entry(2, map[string]string{"out": b64("1234")})})
	if err := s.SaveStore(at); err != nil {
		t.Fatalf("a refused save broke the store: %v", err)
	}
	s.d.limits.document = 64
	if err := s.SaveStore(good); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("document over the limit: %v", err)
	}
}
