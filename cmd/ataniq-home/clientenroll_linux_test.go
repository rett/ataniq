package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/homegate"
	"ataniq/internal/instanceid"
)

// nonTestSources are the command's Go files that are not tests.
func nonTestSources(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	must(t, err)
	var out []string
	for _, f := range files {
		if !strings.HasSuffix(f, "_test.go") {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		t.Fatal("no source file")
	}
	return out
}

// selectors lists the selectors X.Sel of the non-test files whose X is an
// import of the package path, by name.
func selectors(t *testing.T, path string) map[string]int {
	t.Helper()
	found := make(map[string]int)
	for _, f := range nonTestSources(t) {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		must(t, err)
		names := map[string]bool{}
		for _, imp := range file.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == path {
				name := filepath.Base(p)
				if imp.Name != nil {
					name = imp.Name.Name
				}
				names[name] = true
			}
		}
		for node := range ast.Preorder(file) {
			sel, ok := node.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Obj == nil && names[x.Name] {
				found[sel.Sel.Name]++
			}
		}
	}
	return found
}

// noPin fails when daemon.pin or its temporary file exists.
func (m *managedPilot) noPin(t *testing.T) {
	t.Helper()
	for _, name := range []string{daemonPinName, daemonPinName + ".tmp"} {
		if _, err := os.Lstat(filepath.Join(m.bindingDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s written: %v", name, err)
		}
	}
}

func TestClientEnroll(t *testing.T) {
	t.Run("PinFromFile", func(t *testing.T) {
		for _, lf := range []bool{true, false} {
			m := newManagedPilot(t)
			m.writeExport(t, m.export(), lf)
			out, _ := cli(t, 0, m.enrollArgs()...)
			if want := "daemon_pin authority=" + m.authority + " incarnation=" + testIncarnation + " uid=4242\n"; out != want {
				t.Fatalf("output %q, want %q", out, want)
			}
			if got := read(t, m.pinPath()); !bytes.Equal(got, m.canonicalPin(t)) {
				t.Fatalf("daemon.pin %q, want %q", got, m.canonicalPin(t))
			}
			fi, err := os.Lstat(m.pinPath())
			must(t, err)
			if fi.Mode() != 0600 {
				t.Fatalf("daemon.pin mode %v", fi.Mode())
			}
			d, err := directory(m.bindingDir, false)
			must(t, err)
			pin, err := readDaemonPin(d, m.b.Header.Authority)
			d.Close()
			must(t, err)
			want := homegate.DaemonPin{UID: testDaemonUID, Authority: m.authority, Incarnation: testIncarnation,
				Store: "ataniqd", PublicKey: m.daemon.Public().(ed25519.PublicKey)}
			if pin.UID != want.UID || pin.Authority != want.Authority || pin.Incarnation != want.Incarnation ||
				pin.Store != want.Store || !pin.PublicKey.Equal(want.PublicKey) || pin.Cgroup != testCgroup {
				t.Fatalf("decoded %+v, want %+v and cgroup %s", pin, want, testCgroup)
			}
		}
	})
	t.Run("AuthorityMismatchRefused", func(t *testing.T) {
		m := newManagedPilot(t)
		_, other, err := ed25519.GenerateKey(nil)
		must(t, err)
		otherAuthority := instanceid.AuthorityOf(other.Public().(ed25519.PublicKey))
		for name, edit := range map[string]func(map[string]any){
			"authority of another key": func(e map[string]any) { e["authority"] = otherAuthority },
			"store other":              func(e map[string]any) { e["store"] = "other" },
			"version 2":                func(e map[string]any) { e["version"] = 2 },
			"unknown member":           func(e map[string]any) { e["extra"] = "x" },
			"incarnation x":            func(e map[string]any) { e["incarnation"] = "x" },
			"incarnation upper-case":   func(e map[string]any) { e["incarnation"] = strings.ToUpper(testIncarnation) },
			"incarnation 31 digits":    func(e map[string]any) { e["incarnation"] = testIncarnation[1:] },
			"incarnation 33 digits":    func(e map[string]any) { e["incarnation"] = testIncarnation + "0" },
		} {
			e := m.export()
			edit(e)
			line := exportLine(t, e)
			if v, ok := e["extra"]; ok {
				line = append(bytes.TrimSuffix(line, []byte("}")), []byte(`,"extra":"`+v.(string)+`"}`)...)
			}
			must(t, os.WriteFile(m.exportPath, line, 0600))
			if _, diag := cli(t, 1, m.enrollArgs()...); !strings.Contains(diag, "daemon_pin") {
				t.Errorf("%s: %q", name, diag)
			}
			m.noPin(t)
		}
		dup := exportLine(t, m.export())
		dup = append(bytes.TrimSuffix(dup, []byte("}")), []byte(`,"store":"ataniqd"}`)...)
		must(t, os.WriteFile(m.exportPath, dup, 0600))
		if _, diag := cli(t, 1, m.enrollArgs()...); !strings.Contains(diag, "duplicate") {
			t.Errorf("duplicate member: %q", diag)
		}
		m.noPin(t)

		// The daemon of another home: its own key and authority, which are
		// consistent, but not the ledger's.
		foreign := newManagedPilot(t)
		foreign.daemon, foreign.authority = other, otherAuthority
		foreign.writeExport(t, foreign.export(), true)
		if _, diag := cli(t, 1, foreign.enrollArgs()...); !strings.Contains(diag, "not the ledger's") {
			t.Errorf("authority not the ledger's: %q", diag)
		}
		foreign.noPin(t)
	})
	t.Run("StoredPinIncarnationIsHex", func(t *testing.T) {
		m := newManagedPilot(t)
		good := storedPin{Authority: m.authority, Cgroup: testCgroup, Incarnation: testIncarnation,
			PublicKey: hex.EncodeToString(m.daemon.Public().(ed25519.PublicKey)), Store: "ataniqd", UID: testDaemonUID, Version: 1}
		if _, err := decodeStoredPin(good.encode(), m.authority); err != nil {
			t.Fatalf("the canonical pin: %v", err)
		}
		for _, inc := range []string{"x", strings.ToUpper(testIncarnation), testIncarnation[1:], testIncarnation + "0"} {
			bad := good
			bad.Incarnation = inc
			if _, err := decodeStoredPin(bad.encode(), m.authority); err == nil || !strings.Contains(err.Error(), "incarnation") {
				t.Errorf("incarnation %q in daemon.pin: %v", inc, err)
			}
		}
	})
	t.Run("NeverOpensDaemonRoot", func(t *testing.T) {
		m := newManagedPilot(t)
		state := filepath.Join(filepath.Dir(m.exportPath), "state")
		must(t, os.Mkdir(state, 0700))
		must(t, os.WriteFile(filepath.Join(state, "instance.key"), []byte("secret"), 0000))
		m.enrolled(t)
		if got := selectors(t, "ataniq/internal/instanceid"); len(got) != 1 || got["AuthorityOf"] == 0 {
			t.Errorf("instanceid selectors %v, want only AuthorityOf", got)
		}
		for _, f := range nonTestSources(t) {
			if strings.Contains(string(read(t, f)), "instance.key") {
				t.Errorf("%s names instance.key", f)
			}
		}
		// A pin path that is a symlink, a directory or group-writable.
		dir := filepath.Dir(m.exportPath)
		link := filepath.Join(dir, "link.json")
		must(t, os.Symlink(m.exportPath, link))
		writable := filepath.Join(dir, "writable.json")
		must(t, os.WriteFile(writable, read(t, m.exportPath), 0600))
		must(t, os.Chmod(writable, 0620))
		for _, path := range []string{link, state, writable} {
			args := m.enrollArgs("--replace")
			args[slices.Index(args, "--daemon-pin")+1] = path
			if _, diag := cli(t, 1, args...); !strings.Contains(diag, "daemon_pin") {
				t.Errorf("%s: %q", path, diag)
			}
		}
	})
	t.Run("ReplaceTakesLock", func(t *testing.T) {
		m := newManagedPilot(t)
		m.enrolled(t)
		before := read(t, m.pinPath())
		if out, _ := cli(t, 0, m.enrollArgs()...); out != "daemon pin unchanged\n" {
			t.Fatalf("the identical pin: %q", out)
		}
		other := m.enrollArgs()
		other[slices.Index(other, "--uid")+1] = "4343"
		if _, diag := cli(t, 1, other...); !strings.Contains(diag, "--replace") {
			t.Fatalf("another pin without --replace: %q", diag)
		}
		lock, err := lockInstallation(m.c.Binding, false)
		must(t, err)
		if _, diag := cli(t, 1, append(other, "--replace")...); !strings.Contains(diag, "busy") {
			t.Fatalf("--replace under a shared lock: %q", diag)
		}
		must(t, lock.Close())
		if !bytes.Equal(read(t, m.pinPath()), before) {
			t.Fatal("a refused enroll changed the pin")
		}
		out, _ := cli(t, 0, append(other, "--replace")...)
		if !strings.HasSuffix(out, " uid=4343\n") || !bytes.Contains(read(t, m.pinPath()), []byte(`"uid":4343`)) {
			t.Fatalf("--replace: %q, pin %q", out, read(t, m.pinPath()))
		}
	})
	t.Run("UIDAndCgroupRules", func(t *testing.T) {
		m := newManagedPilot(t)
		for flag, values := range map[string][]string{
			"--uid":    {"0", strconv.Itoa(os.Geteuid()), "01", "-1", "x"},
			"--cgroup": {"relative", "/", "/a/../b", "/system.slice/a b.service", "/" + strings.Repeat("c", 128)},
		} {
			for _, v := range values {
				args := m.enrollArgs()
				args[slices.Index(args, flag)+1] = v
				if _, diag := cli(t, 1, args...); !strings.Contains(diag, strings.TrimPrefix(flag, "--")) {
					t.Errorf("%s %q: %q", flag, v, diag)
				}
				m.noPin(t)
			}
		}
	})
	t.Run("RefusedWithoutBinding", func(t *testing.T) {
		m := newManagedPilot(t)
		var fields map[string]any
		must(t, json.Unmarshal(read(t, m.path), &fields))
		for name, edit := range map[string]func(map[string]any){
			"unconfigured":      func(f map[string]any) { delete(f, "binding") },
			"absent":            func(f map[string]any) { f["binding"] = filepath.Join(m.bindingDir, "other-binding") },
			"inside state root": func(f map[string]any) { f["binding"] = filepath.Join(m.c.State, "binding") },
		} {
			edited := cloneFields(fields)
			edit(edited)
			writeConfig(t, m.path, edited)
			if _, diag := cli(t, 1, m.enrollArgs()...); !strings.Contains(diag, "binding") {
				t.Errorf("%s: %q", name, diag)
			}
			m.noPin(t)
			if _, err := os.Lstat(filepath.Join(m.c.State, daemonPinName)); !os.IsNotExist(err) {
				t.Errorf("%s: a pin in the state root", name)
			}
		}
	})
}

// cloneFields is a shallow copy of a decoded config.
func cloneFields(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
