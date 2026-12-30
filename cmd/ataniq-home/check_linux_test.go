package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/seatgate"
)

func fullConfig(t *testing.T) (string, map[string]any) {
	t.Helper()
	path, m, _, _ := witnessConfig(t)
	return path, m
}

func witnessConfig(t *testing.T) (string, map[string]any, ed25519.PrivateKey, seatgate.Identity) {
	t.Helper()
	path, m := fixture(t)
	pub, signingKey, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	cert, key, err := seatgate.GenerateIdentity(rand.Reader, time.Now(), "witness")
	must(t, err)
	id, err := seatgate.ParseIdentity(cert, key)
	must(t, err)
	block, _ := pem.Decode(cert)
	certPath := filepath.Join(filepath.Dir(path), "witness.der")
	must(t, os.WriteFile(certPath, block.Bytes, 0644))
	m["witness_public_key"] = hex.EncodeToString(pub)
	m["witness_tls_pin"] = id.Fingerprint()
	m["witness_cert"] = certPath
	writeConfig(t, path, m)
	return path, m, signingKey, id
}

func TestCheckReadOnly(t *testing.T) {
	path, m := fullConfig(t)
	dir := filepath.Dir(path)
	m["binding"] = dir + "/binding"
	m["pending_journal"] = dir + "/journal"
	writeConfig(t, path, m)
	before := names(t, dir)
	refused(t, path, "check", "home_key")
	if !slices.Equal(before, names(t, dir)) {
		t.Fatal("check created a missing identity")
	}
	call(t, path, "identity-init")
	before = names(t, dir)
	files := []string{"config.json", "seed", "tls/cert.pem", "tls/key.pem", "witness.der"}
	type snapshot struct {
		sum      [32]byte
		mode     os.FileMode
		modified time.Time
	}
	snap := func(name string) snapshot {
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		must(t, err)
		return snapshot{sha256.Sum256(read(t, p)), fi.Mode(), fi.ModTime()}
	}
	saved := map[string]snapshot{}
	for _, name := range files {
		saved[name] = snap(name)
	}
	if got := call(t, path, "check"); got != "home check ok\n" {
		t.Fatal(got)
	}
	if got, _ := cli(t, 0, "serve", "--check", "--config", path); got != "home check ok\n" {
		t.Fatal(got)
	}
	if !slices.Equal(before, names(t, dir)) || !slices.Equal(names(t, dir+"/tls"), []string{"cert.pem", "key.pem"}) {
		t.Fatal("check changed directory entries")
	}
	for name, want := range saved {
		if snap(name) != want {
			t.Errorf("check changed %s", name)
		}
	}
}

func TestCheckKeyRolesAndCertificate(t *testing.T) {
	path, m := fullConfig(t)
	call(t, path, "identity-init")
	pins := strings.Split(strings.TrimSpace(call(t, path, "pins")), "\n")
	for _, tc := range []struct{ field, value string }{
		{"witness_public_key", strings.TrimPrefix(pins[1], "home_public_key=")},
		{"witness_public_key", strings.Repeat("ff", 32)},
		{"witness_tls_pin", strings.TrimPrefix(pins[0], "home_tls_pin=")},
		{"witness_tls_pin", strings.Repeat("ab", 32)},
	} {
		save := m[tc.field]
		m[tc.field] = tc.value
		writeConfig(t, path, m)
		refused(t, path, "check", tc.field)
		m[tc.field] = save
	}
	writeConfig(t, path, m)
	certPath := m["witness_cert"].(string)
	der := read(t, certPath)
	armored := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	for _, data := range [][]byte{der, armored} {
		must(t, os.WriteFile(certPath, data, 0600))
		call(t, path, "check")
	}
	for _, data := range [][]byte{nil, []byte("not DER"), bytes.Repeat(der, 2), append(bytes.Clone(der), 0),
		append([]byte("prefix\n"), armored...), append(bytes.Clone(armored), '\n'), bytes.Repeat(armored, 2),
		append([]byte("-----BEGIN CERTIFICATE-----\ntorn\n"), armored...), append(bytes.Clone(armored), 'x'),
		append(bytes.Clone(bytes.TrimSuffix(armored, []byte("\n"))), ' '),
		pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Headers: map[string]string{"Comment": "extra"}, Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bytes.Repeat(der, 2)})} {
		must(t, os.WriteFile(certPath, data, 0600))
		refused(t, path, "check", "witness_cert")
	}
	must(t, os.Remove(certPath))
	refused(t, path, "check", "witness_cert")
	if _, err := os.Lstat(certPath); !os.IsNotExist(err) {
		t.Fatal("missing certificate created")
	}
}

func TestCheckRequiresWitness(t *testing.T) {
	path, m := fullConfig(t)
	call(t, path, "identity-init")
	for _, field := range []string{"witness_cert", "witness_public_key", "witness_tls_pin"} {
		save := m[field]
		delete(m, field)
		writeConfig(t, path, m)
		refused(t, path, "check", field)
		call(t, path, "pins")
		m[field] = save
	}
}

func TestHomeUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"bad"}, {"pins"}, {"check", "-config", "/missing"}, {"pins", "--config", "/missing", "extra"},
		{"enroll"}, {"enroll", "unknown"}, {"enroll", "prepare", "--config", "/missing"},
		{"enroll", "finalize", "--config", "/missing", "--out", "/out"},
		{"enroll", "resume", "--out", "/one", "--out", "/two"},
		{"serve", "--check", "--check", "--config", "/missing"}, {"status", "--check"}, {"retire"}, {"retire", "--events", "1", "--config", "/c"}, {"observe"}, {"observe", "--events", "-1", "--config", "/c"}, {"observe", "--config", "/c", "--events", "17"}, {"observe", "--config", "/c", "--archive", "/a", "--archive", "/b"}} {
		var diag, out bytes.Buffer
		if code := run(args, &out, &diag, 1000); code != 2 || diag.String() != usage+"\n" || out.Len() != 0 {
			t.Error(args, code, out.String(), diag.String())
		}
	}
}

func TestCheckAndServePreflight(t *testing.T) {
	for _, kind := range []string{"retired", "unsafe directory", "locked installation"} {
		t.Run(kind, func(t *testing.T) {
			path, fields, _, _ := ceremonyConfig(t)
			call(t, path, "identity-init")
			var want string
			switch kind {
			case "retired":
				call(t, path, "retire")
				want = "home retired"
			case "unsafe directory":
				dir := filepath.Join(filepath.Dir(path), "unsafe")
				must(t, os.Mkdir(dir, 0700))
				must(t, os.Chmod(dir, 0777))
				fields["binding"] = filepath.Join(dir, "binding")
				writeConfig(t, path, fields)
				want = "binding directory"
			case "locked installation":
				dir, err := lockInstallation(fields["binding"].(string), true)
				must(t, err)
				defer dir.Close()
				want = "home installation busy"
			}
			_, first := cli(t, 1, "check", "--config", path)
			_, second := cli(t, 1, "serve", "--check", "--config", path)
			if !strings.Contains(first, want) || first != second {
				t.Fatalf("check %q, serve --check %q", first, second)
			}
		})
	}
}

// treeOf describes every entry below dir: its mode, size, modification time
// and a digest of what a regular file holds. A directory it cannot list is
// part of the description.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			tree[p] = "unreadable"
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		desc := fmt.Sprint(info.Mode(), " ", info.Size(), " ", info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			desc += fmt.Sprintf(" %x", sha256.Sum256(read(t, p)))
		}
		tree[p] = desc
		return nil
	}))
	return tree
}

// TestCheckRefusesInvalidBinding: check prints "home check ok" only when
// status would not call the binding invalid or unknown and the ledger it names
// replays. An absent or unconfigured binding, which is the state before the
// enrollment, passes. Check and serve --check say the same, status refuses for
// the same reason, and none of them changes a file.
func TestCheckRefusesInvalidBinding(t *testing.T) {
	appendLedger := func(t *testing.T, f *pilot, tail string) {
		ledger, err := os.OpenFile(f.c.State+"/events.v1.jsonl", os.O_WRONLY|os.O_APPEND, 0)
		must(t, err)
		_, err = ledger.WriteString(tail)
		must(t, err)
		must(t, ledger.Close())
	}
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, f *pilot, m map[string]any)
		// refusal is a part of the first line that check prints, "" for a pass.
		refusal string
		// action is whether the owner's step follows the first line.
		action bool
	}{
		{name: "valid", damage: func(*testing.T, *pilot, map[string]any) {}},
		{name: "absent", damage: func(t *testing.T, f *pilot, _ map[string]any) {
			must(t, os.Remove(f.c.Binding))
		}},
		{name: "unconfigured", damage: func(_ *testing.T, _ *pilot, m map[string]any) {
			delete(m, "binding")
		}},
		{name: "damaged document", refusal: "binding: ", damage: func(t *testing.T, f *pilot, _ map[string]any) {
			raw := read(t, f.c.Binding)
			must(t, os.WriteFile(f.c.Binding, raw[:len(raw)-1], 0600))
		}},
		{name: "another epoch", refusal: "binding differs from the configured", damage: func(_ *testing.T, _ *pilot, m map[string]any) {
			m["epoch"] = "2"
		}},
		{name: "another home", refusal: "binding differs from the configured", damage: func(t *testing.T, f *pilot, _ map[string]any) {
			other := newPilot(t)
			must(t, os.WriteFile(f.c.Binding, read(t, other.c.Binding), 0600))
		}},
		{name: "ledger replaced by a copy", refusal: "binding: ", action: true, damage: func(t *testing.T, f *pilot, _ map[string]any) {
			ledger := f.c.State + "/events.v1.jsonl"
			must(t, os.Rename(ledger, ledger+".saved"))
			must(t, os.WriteFile(ledger, read(t, ledger+".saved"), 0600))
		}},
		{name: "root replaced by a copy", refusal: "binding: ", action: true, damage: func(t *testing.T, f *pilot, _ map[string]any) {
			files := snapshotTree(t, f.c.State)
			must(t, os.Rename(f.c.State, f.c.State+".saved"))
			must(t, os.Mkdir(f.c.State, 0700))
			restoreTree(t, f.c.State, files)
		}},
		{name: "ledger damaged after its header", refusal: "invalid ledger", damage: func(t *testing.T, f *pilot, _ map[string]any) {
			appendLedger(t, f, "damaged after the header\n")
		}},
		{name: "binding path below a file", refusal: "not a directory", damage: func(t *testing.T, f *pilot, m map[string]any) {
			must(t, os.WriteFile(f.c.State+"/file", nil, 0600))
			m["binding"] = f.c.State + "/file/binding"
		}},
		{name: "binding folder unreadable", refusal: "permission denied", damage: func(t *testing.T, f *pilot, m map[string]any) {
			folder := f.c.State + "/folder"
			must(t, os.Mkdir(folder, 0700))
			must(t, os.Chmod(folder, 0))
			t.Cleanup(func() { os.Chmod(folder, 0700) })
			m["binding"] = folder + "/binding"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPilot(t)
			m := map[string]any{}
			must(t, json.Unmarshal(read(t, f.path), &m))
			tc.damage(t, f, m)
			writeConfig(t, f.path, m)
			before := treeOf(t, filepath.Dir(f.path))
			var out, diag, serveOut, serveDiag bytes.Buffer
			code := run([]string{"check", "--config", f.path}, &out, &diag, 1000)
			serveCode := run([]string{"serve", "--check", "--config", f.path}, &serveOut, &serveDiag, 1000)
			if code != serveCode || out.String() != serveOut.String() || diag.String() != serveDiag.String() {
				t.Fatalf("check exit %d, %q, %q; serve --check exit %d, %q, %q", code, out.String(), diag.String(), serveCode, serveOut.String(), serveDiag.String())
			}
			var statusOut, statusDiag bytes.Buffer
			statusCode := run([]string{"status", "--config", f.path}, &statusOut, &statusDiag, 1000)
			if tc.refusal == "" {
				if code != 0 || out.String() != "home check ok\n" || diag.Len() != 0 || statusCode != 0 {
					t.Fatalf("check exit %d, %q, %q; status exit %d, %q", code, out.String(), diag.String(), statusCode, statusDiag.String())
				}
			} else {
				first, rest, _ := strings.Cut(diag.String(), "\n")
				if code != 1 || out.Len() != 0 || !strings.Contains(first, tc.refusal) || strings.Contains(out.String(), "home check ok") {
					t.Fatalf("check exit %d, %q, %q", code, out.String(), diag.String())
				}
				if hasAction := strings.HasPrefix(rest, "owner action: "); hasAction != tc.action {
					t.Fatalf("owner action %t, want %t: %q", hasAction, tc.action, diag.String())
				}
				if statusCode != 1 || !strings.Contains(statusDiag.String(), first) {
					t.Fatalf("status exit %d, %q does not hold %q", statusCode, statusDiag.String(), first)
				}
			}
			if after := treeOf(t, filepath.Dir(f.path)); !maps.Equal(before, after) {
				t.Fatalf("check or status changed a file: %v then %v", before, after)
			}
		})
	}
}
