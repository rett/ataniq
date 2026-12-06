package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/instanceid"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadregistry"
)

func TestConcurrentManagedInitWithLabels(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	labels := []string{"first", "second"}
	codes := make([]int, len(labels))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, label := range labels {
		app := newTestApp(t, nil)
		wg.Go(func() {
			<-start
			codes[i] = app.run([]string{"init", "--managed", "--state-dir", state, "--label", label})
		})
	}
	close(start)
	wg.Wait()

	winner := 0
	if codes[1] == leaddaemon.ExitOK {
		winner = 1
	}
	if codes[winner] != leaddaemon.ExitOK || codes[1-winner] != leaddaemon.ExitState {
		t.Fatalf("concurrent init exits %v, want one success and one state error", codes)
	}
	view, err := instanceid.LoadPublic(state)
	if err != nil {
		t.Fatal(err)
	}
	if view.Label != labels[winner] {
		t.Errorf("stored label %q, want winner's label %q", view.Label, labels[winner])
	}
	if _, err := os.Lstat(journalPath(state)); !os.IsNotExist(err) {
		t.Errorf("expected no journal after managed init, got %v", err)
	}
}

func TestIdentityExportAfterManagedInit(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	args := []string{"init", "--managed", "--state-dir", state}
	app := newTestApp(t, nil)
	if code := app.run(append(args, "--restored")); code != leaddaemon.ExitUsage {
		t.Fatalf("managed restore: exit %d, %s", code, app.err.String())
	}
	app = newTestApp(t, nil)
	if code := app.run(append(args, "--label", "sample")); code != leaddaemon.ExitOK {
		t.Fatalf("managed init: exit %d, %s", code, app.err.String())
	}
	view, err := instanceid.LoadPublic(state)
	if err != nil {
		t.Fatal(err)
	}
	want := "authority=" + view.Authority + "\nincarnation=" + view.Incarnation + "\nlabel=sample\njournal=none\n"
	if app.out.String() != want {
		t.Fatalf("init output %q, want %q", app.out.String(), want)
	}
	app = newTestApp(t, nil)
	if code := app.run(args); code != leaddaemon.ExitOK || app.out.String() != want {
		t.Fatalf("repeat init: exit %d, stdout %q, stderr %q", code, app.out.String(), app.err.String())
	}
	app = newTestApp(t, nil)
	if code := app.run([]string{"identity", "export", "--state-dir", state}); code != leaddaemon.ExitOK {
		t.Fatalf("export: exit %d, %s", code, app.err.String())
	}
	var pin daemonPin
	if err := json.Unmarshal(app.out.Bytes(), &pin); err != nil {
		t.Fatal(err)
	}
	if pin != (daemonPin{Version: 1, Authority: view.Authority, Incarnation: view.Incarnation, Store: daemonStore, PublicKey: hex.EncodeToString(view.PublicKey)}) {
		t.Fatalf("exported pin %+v", pin)
	}
	if _, err := os.Lstat(journalPath(state)); !os.IsNotExist(err) {
		t.Fatalf("expected no journal after managed init and export, got %v", err)
	}
}

func TestIdentityExport(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	id, err := leadregistry.InitInstance(root, leadregistry.DirName, "desk one")
	if err != nil {
		t.Fatal(err)
	}
	// The key file is "ataniq-instance-key/2\n", the 32-byte seed, the label
	// and a SHA-256 of all before it.
	raw, err := os.ReadFile(filepath.Join(root, instanceid.FileName))
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "ataniq-instance-key/2\n"
	seed := raw[len(prefix) : len(prefix)+ed25519.SeedSize]
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)

	t.Run("PrintsPin", func(t *testing.T) {
		ta := newTestApp(t, nil)
		if code := ta.run([]string{"identity", "export", "--state-dir", root}); code != 0 || ta.err.Len() != 0 {
			t.Fatalf("exit %d: %s", code, ta.err.String())
		}
		want := `{"version":1,"authority":"` + id.Authority + `","incarnation":"` + id.Incarnation +
			`","store":"ataniqd","public_key":"` + hex.EncodeToString(pub) + "\"}\n"
		if ta.out.String() != want {
			t.Fatalf("output:\n%s\nwant:\n%s", ta.out.String(), want)
		}
		// The authority in the pin is derived from the public key in it.
		var pin map[string]any
		if err := json.Unmarshal(ta.out.Bytes(), &pin); err != nil {
			t.Fatal(err)
		}
		got, _ := hex.DecodeString(pin["public_key"].(string))
		sum := sha256.Sum256(append([]byte("ataniq-instance-authority/1"), got...))
		if pin["authority"] != hex.EncodeToString(sum[:]) {
			t.Fatalf("authority %v is not the hash of the public key", pin["authority"])
		}
		// Without --state-dir the daemon's default folder is read.
		home := t.TempDir()
		if err := os.Mkdir(filepath.Join(home, "ataniq"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := copyTree(root, filepath.Join(home, "ataniq")); err != nil {
			t.Fatal(err)
		}
		def := newTestApp(t, map[string]string{"XDG_STATE_HOME": home})
		if code := def.run([]string{"identity", "export"}); code != 0 || def.out.String() != want {
			t.Fatalf("default folder: exit %d %q %q", code, def.out.String(), def.err.String())
		}
		// Refusals: no identity, bad words, extra operands.
		for _, c := range []struct {
			args []string
			code int
		}{
			{[]string{"identity", "export", "--state-dir", filepath.Join(t.TempDir(), "none")}, leaddaemon.ExitState},
			{[]string{"identity"}, leaddaemon.ExitUsage},
			{[]string{"identity", "show"}, leaddaemon.ExitUsage},
			{[]string{"identity", "export", "extra"}, leaddaemon.ExitUsage},
			{[]string{"identity", "export", "--no-such"}, leaddaemon.ExitUsage},
		} {
			bad := newTestApp(t, nil)
			if code := bad.run(c.args); code != c.code || bad.out.Len() != 0 || bad.err.Len() == 0 {
				t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, bad.out.String(), bad.err.String())
			}
		}
	})

	t.Run("NoPrivateBytes", func(t *testing.T) {
		ta := newTestApp(t, nil)
		if code := ta.run([]string{"identity", "export", "--state-dir", root}); code != 0 {
			t.Fatalf("exit %d: %s", code, ta.err.String())
		}
		// Only these members, and the one that is the key is the public key.
		var pin map[string]any
		if err := json.Unmarshal(ta.out.Bytes(), &pin); err != nil || len(pin) != 5 {
			t.Fatalf("pin %v, %v", pin, err)
		}
		for _, k := range []string{"version", "authority", "incarnation", "store", "public_key"} {
			if _, ok := pin[k]; !ok {
				t.Errorf("pin has no %s", k)
			}
		}
		// The seed, the whole key file and the expanded private key appear
		// nowhere in the output, in raw, hex or base64 form; neither do the
		// label or the checksum of the key file.
		expanded := ed25519.NewKeyFromSeed(seed)
		secrets := map[string][]byte{"seed": seed, "key file": raw, "private key": expanded, "label": []byte("desk one")}
		for name, b := range secrets {
			for _, enc := range []string{string(b), hex.EncodeToString(b), base64.StdEncoding.EncodeToString(b), base64.RawURLEncoding.EncodeToString(b)} {
				if strings.Contains(ta.out.String()+ta.err.String(), enc) {
					t.Errorf("the output holds the %s", name)
				}
			}
		}
		if bytes.Contains(ta.out.Bytes(), raw[len(raw)-sha256.Size:]) {
			t.Error("the output holds the key file's checksum")
		}
		// A damaged key prints nothing of the file either.
		damaged := filepath.Join(t.TempDir(), "state")
		if _, err := leadregistry.InitInstance(damaged, leadregistry.DirName, ""); err != nil {
			t.Fatal(err)
		}
		bad, _ := os.ReadFile(filepath.Join(damaged, instanceid.FileName))
		bad[len(prefix)+3] ^= 0xff
		if err := os.WriteFile(filepath.Join(damaged, instanceid.FileName), bad, 0600); err != nil {
			t.Fatal(err)
		}
		fail := newTestApp(t, nil)
		if code := fail.run([]string{"identity", "export", "--state-dir", damaged}); code != leaddaemon.ExitState || fail.out.Len() != 0 ||
			!strings.Contains(fail.err.String(), instanceid.ErrInvalid.Error()) || strings.Contains(fail.err.String(), hex.EncodeToString(bad[len(prefix):len(prefix)+ed25519.SeedSize])) {
			t.Fatalf("damaged key: exit %d, stdout %q, stderr %q", code, fail.out.String(), fail.err.String())
		}
	})
}

// copyTree copies the key and the incarnation of a state root, which is all
// the export reads, into an empty private folder.
func copyTree(from, to string) error {
	for _, name := range []string{instanceid.FileName, instanceid.IncarnationFile} {
		b, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(to, name), b, 0600); err != nil {
			return err
		}
	}
	return nil
}
