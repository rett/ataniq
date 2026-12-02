package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/homegate"
)

// The made-up values of the test config. The keys come from fixed test seeds
// that no key of anyone uses; the addresses are documentation addresses.
var (
	testHomeKey    = ed25519.NewKeyFromSeed([]byte("managed config test home seed!!!")).Public().(ed25519.PublicKey)
	testWitnessKey = ed25519.NewKeyFromSeed([]byte("managed config test witness seed")).Public().(ed25519.PublicKey)
)

const (
	testAuthority   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	testIncarnation = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	testLedgerAuth  = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	testLedgerInc   = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
	testLedgerID    = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
)

// goldenConfig is a full valid config, one member per line, so that a case can
// change one line.
func goldenConfig() string {
	return fmt.Sprintf(`{
 "version": 1,
 "state_dir": "/srv/managed/state",
 "runtime_dir": "/srv/managed/run",
 "daemon_uid": 61001,
 "home_uid": 61002,
 "instance": {"authority": "%s", "incarnation": "%s"},
 "home": {
  "public_key": "%s",
  "ledger": {"authority": "%s", "store": "home-store", "incarnation": "%s", "ledger_id": "%s"},
  "log_id": "launch-log-1"
 },
 "witness": {
  "public_key": "%s",
  "slot": {"witness": "witness-1", "authority": "witness authority", "store": "witness-store"},
  "slot_epoch": "3"
 },
 "seat_gate": {"address": "192.0.2.10:7443", "origin": "https://seat.example"}
}
`, testAuthority, testIncarnation, hex.EncodeToString(testHomeKey), testLedgerAuth, testLedgerInc, testLedgerID,
		hex.EncodeToString(testWitnessKey))
}

// goldenWant is what goldenConfig decodes to.
func goldenWant() managedConfig {
	return managedConfig{
		Version: 1, StateDir: "/srv/managed/state", RuntimeDir: "/srv/managed/run", DaemonUID: 61001, HomeUID: 61002,
		Instance: activation.Instance{Authority: testAuthority, Incarnation: testIncarnation},
		Home: homegate.HomePin{
			PublicKey: testHomeKey,
			Ledger:    homegate.Ledger{Authority: testLedgerAuth, Store: "home-store", Incarnation: testLedgerInc, LedgerID: testLedgerID},
			LogID:     "launch-log-1",
		},
		Witness: managedWitness{
			PublicKey: testWitnessKey,
			Slot:      activation.Slot{Witness: "witness-1", Authority: "witness authority", Store: "witness-store"},
			SlotEpoch: 3,
		},
		SeatGate: &managedSeatGate{Address: netip.MustParseAddrPort("192.0.2.10:7443"), Origin: "https://seat.example"},
	}
}

// replaceOnce changes the one occurrence of old in s.
func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if n := strings.Count(s, old); n != 1 {
		t.Fatalf("%q occurs %d times in the config", old, n)
	}
	return strings.Replace(s, old, new, 1)
}

// dropLine removes the line of s that starts, after its spaces, with prefix,
// and the comma that ended the line before it when the dropped line was the
// last of its object.
func dropLine(t *testing.T, s, prefix string) string {
	t.Helper()
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) {
			if !strings.HasSuffix(l, ",") && i > 0 {
				lines[i-1] = strings.TrimSuffix(lines[i-1], ",")
			}
			return strings.Join(append(lines[:i:i], lines[i+1:]...), "\n")
		}
	}
	t.Fatalf("no line starts with %q", prefix)
	return ""
}

// testOwned is the trust rule of the tests: the test's own UID and GID, not
// writable by group or others.
func testOwned(st unix.Stat_t) error {
	if st.Uid != uint32(os.Getuid()) || st.Gid != uint32(os.Getgid()) || st.Mode&0o022 != 0 {
		return errConfigUntrusted
	}
	return nil
}

// configTree is a temporary tree with the config at base/etc/managed/managed.json.
type configTree struct {
	base, etc, file string
}

const treeConfigPath = "/etc/managed/managed.json"

func newConfigTree(t *testing.T, content string) configTree {
	t.Helper()
	base := shortDir(t)
	tr := configTree{base: base, etc: filepath.Join(base, "etc"), file: filepath.Join(base, "etc", "managed", "managed.json")}
	for _, d := range []string{tr.etc, filepath.Dir(tr.file)} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tr.write(t, content)
	for _, d := range []string{base, tr.etc, filepath.Dir(tr.file)} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return tr
}

func (tr configTree) write(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(tr.file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tr.file, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tr configTree) load() (managedConfig, error) {
	return loadManagedConfig(tr.base, treeConfigPath, testOwned)
}

// refusedFor checks that err refuses the config naming member.
func refusedFor(t *testing.T, err error, member string, values ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("accepted; want a refusal naming %s", member)
		return
	}
	if !strings.Contains(err.Error(), member+":") {
		t.Errorf("error %q does not name %s", err, member)
	}
	for _, v := range values {
		if v != "" && strings.Contains(err.Error(), v) {
			t.Errorf("error %q holds the value %q", err, v)
		}
	}
}

func TestManagedConfig(t *testing.T) {
	t.Run("Golden", func(t *testing.T) {
		got, err := decodeManagedConfig([]byte(goldenConfig()))
		if err != nil {
			t.Fatal(err)
		}
		if want := goldenWant(); !reflect.DeepEqual(got, want) {
			t.Errorf("decoded\n%+v\nwant\n%+v", got, want)
		}
		// The same through the reader, from a tree.
		got, err = newConfigTree(t, goldenConfig()).load()
		if err != nil || !reflect.DeepEqual(got, goldenWant()) {
			t.Errorf("read: %+v %v", got, err)
		}
		// Without the two optional members.
		short := dropLine(t, dropLine(t, goldenConfig(), `"seat_gate"`), `"log_id"`)
		got, err = decodeManagedConfig([]byte(short))
		want := goldenWant()
		want.Home.LogID, want.SeatGate = "", nil
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("without log_id and seat_gate: %+v %v", got, err)
		}
	})

	t.Run("StrictDecode", func(t *testing.T) {
		g := goldenConfig()
		homeKey := hex.EncodeToString(testHomeKey)
		for _, c := range []struct {
			name, config, member, value string
		}{
			{"unknown top", replaceOnce(t, g, `"version": 1,`, `"version": 1, "extra_member": "x",`), "file", "extra_member"},
			{"unknown nested", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": "3", "weight": 2`), "witness", "weight"},
			// A name in key position is data of the file, never a member of the
			// form: the refusal names the object it is in and not the key.
			{"unknown top, secret as the name", replaceOnce(t, g, `"version": 1,`, `"version": 1, "pw-0123456789abcdefSECRET": "x",`), "file", "pw-0123456789abcdefSECRET"},
			{"unknown nested, secret as the name", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": "3", "pw-0123456789abcdefSECRET": 2`), "witness", "pw-0123456789abcdefSECRET"},
			{"missing top", dropLine(t, g, `"home_uid"`), "home_uid", ""},
			{"missing nested", replaceOnce(t, g, `"store": "home-store", `, ``), "home.ledger.store", ""},
			{"duplicate top", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": 61001, "daemon_uid": 61003,`), "daemon_uid", "61003"},
			{"duplicate nested", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": "3", "slot_epoch": "4"`), "witness.slot_epoch", ""},
			{"trailing data", g + `{}`, "file", ""},
			{"trailing garbage", g + `x`, "file", ""},
			{"invalid UTF-8", replaceOnce(t, g, `"launch-log-1"`, "\"launch-\xff\""), "file", ""},
			{"top not an object", `[1]`, "file", ""},
			{"version as string", replaceOnce(t, g, `"version": 1,`, `"version": "1",`), "version", ""},
			{"version 2", replaceOnce(t, g, `"version": 1,`, `"version": 2,`), "version", ""},
			{"uid as string", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": "61001",`), "daemon_uid", ""},
			{"uid null", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": null,`), "daemon_uid", ""},
			{"uid leading zero", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": 01,`), "daemon_uid", ""},
			{"uid fraction", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": 1.0,`), "daemon_uid", ""},
			{"uid exponent", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": 1e0,`), "daemon_uid", ""},
			{"uid negative", replaceOnce(t, g, `"home_uid": 61002,`, `"home_uid": -1,`), "home_uid", ""},
			{"uid too large", replaceOnce(t, g, `"home_uid": 61002,`, `"home_uid": 4294967295,`), "home_uid", "4294967295"},
			{"instance not an object", replaceOnce(t, g, `"instance": {"authority": "`+testAuthority+`", "incarnation": "`+testIncarnation+`"},`, `"instance": "`+testAuthority+`",`), "instance", testAuthority},
			{"slot_epoch zero", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": "0"`), "witness.slot_epoch", ""},
			{"slot_epoch leading zero", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": "01"`), "witness.slot_epoch", ""},
			{"slot_epoch sign", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": "+1"`), "witness.slot_epoch", ""},
			{"slot_epoch number", replaceOnce(t, g, `"slot_epoch": "3"`, `"slot_epoch": 3`), "witness.slot_epoch", ""},
			{"upper-case hex", replaceOnce(t, g, testAuthority, strings.ToUpper(testAuthority)), "instance.authority", strings.ToUpper(testAuthority)},
			{"short hex", replaceOnce(t, g, testIncarnation, testIncarnation[2:]), "instance.incarnation", testIncarnation[2:]},
			{"long hex", replaceOnce(t, g, testLedgerID, testLedgerID+"e5"), "home.ledger.ledger_id", testLedgerID + "e5"},
			{"short key", replaceOnce(t, g, homeKey, homeKey[2:]), "home.public_key", homeKey[2:]},
			{"bad Ed25519 key", replaceOnce(t, g, homeKey, strings.Repeat("ff", 32)), "home.public_key", strings.Repeat("ff", 32)},
			{"bad witness key", replaceOnce(t, g, hex.EncodeToString(testWitnessKey), strings.Repeat("ff", 32)), "witness.public_key", strings.Repeat("ff", 32)},
			{"equal folders", replaceOnce(t, g, `"/srv/managed/run"`, `"/srv/managed/state"`), "runtime_dir", ""},
			{"runtime under state", replaceOnce(t, g, `"/srv/managed/run"`, `"/srv/managed/state/run"`), "runtime_dir", ""},
			{"state under runtime", replaceOnce(t, g, `"/srv/managed/state"`, `"/srv/managed/run/state"`), "runtime_dir", ""},
			{"unclean folder", replaceOnce(t, g, `"/srv/managed/state"`, `"/srv/managed/../managed/state"`), "state_dir", "/srv/managed/../managed/state"},
			{"relative folder", replaceOnce(t, g, `"/srv/managed/run"`, `"srv/managed/run"`), "runtime_dir", "srv/managed/run"},
			{"root folder", replaceOnce(t, g, `"/srv/managed/run"`, `"/"`), "runtime_dir", ""},
			{"bad token", replaceOnce(t, g, `"home-store"`, `"home store"`), "home.ledger.store", "home store"},
			{"empty token", replaceOnce(t, g, `"home-store"`, `""`), "home.ledger.store", ""},
			{"bad slot member", replaceOnce(t, g, `"witness-store"`, `"witness\u0007store"`), "witness.slot.store", ""},
		} {
			_, err := decodeManagedConfig([]byte(c.config))
			var ce *configError
			if err != nil && !errors.As(err, &ce) {
				t.Errorf("%s: error %v is not a config refusal", c.name, err)
			}
			refusedFor(t, err, c.member, c.value)
		}
	})

	t.Run("WritableRefused", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o664, 0o646} {
			tr := newConfigTree(t, goldenConfig())
			if err := os.Chmod(tr.file, mode); err != nil {
				t.Fatal(err)
			}
			if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "file: owner or mode not trusted") {
				t.Errorf("file %v: %v", mode, err)
			}
		}
		for _, mode := range []os.FileMode{0o775, 0o757} {
			tr := newConfigTree(t, goldenConfig())
			if err := os.Chmod(tr.etc, mode); err != nil {
				t.Fatal(err)
			}
			if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "folder etc: owner or mode not trusted") {
				t.Errorf("folder %v: %v", mode, err)
			}
		}
	})

	t.Run("SymlinkRefused", func(t *testing.T) {
		// The file is a link to a good config.
		tr := newConfigTree(t, goldenConfig())
		real := filepath.Join(filepath.Dir(tr.file), "real.json")
		if err := os.Rename(tr.file, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.json", tr.file); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("linked file: %v", err)
		}
		// A folder on the way is a link to a good folder.
		tr = newConfigTree(t, goldenConfig())
		if err := os.Rename(tr.etc, tr.etc+"-real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("etc-real", tr.etc); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "folder etc") {
			t.Errorf("linked folder: %v", err)
		}
		// The file has a second name.
		tr = newConfigTree(t, goldenConfig())
		if err := os.Link(tr.file, tr.file+".copy"); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "one link") {
			t.Errorf("hard-linked file: %v", err)
		}
	})

	t.Run("OversizeRefused", func(t *testing.T) {
		g := goldenConfig()
		pad := strings.Repeat(" ", maxManagedConfigBytes-len(g))
		tr := newConfigTree(t, g+pad)
		if _, err := tr.load(); err != nil {
			t.Errorf("a config of exactly %d bytes: %v", maxManagedConfigBytes, err)
		}
		tr.write(t, g+pad+" ")
		if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "over 16384 bytes") {
			t.Errorf("%d bytes: %v", maxManagedConfigBytes+1, err)
		}
		if _, err := decodeManagedConfig([]byte(g + pad + " ")); err == nil {
			t.Error("the decoder took an oversized config")
		}
	})

	t.Run("RootRuleRefusesTestOwner", func(t *testing.T) {
		tr := newConfigTree(t, goldenConfig())
		if os.Geteuid() == 0 {
			// As root the tree would be root's own: give it away first.
			if err := os.Chown(tr.base, 65534, 65534); err != nil {
				t.Fatal(err)
			}
		}
		_, err := loadManagedConfig(tr.base, treeConfigPath, rootOwnedConfig)
		if err == nil || !strings.Contains(err.Error(), "folder /: owner or mode not trusted") {
			t.Errorf("the root rule on a test tree: %v", err)
		}
		if _, err := tr.load(); err != nil {
			t.Errorf("the test rule on the same tree: %v", err)
		}
	})

	t.Run("RootUIDRefused", func(t *testing.T) {
		g := goldenConfig()
		for _, c := range []struct{ name, config, member string }{
			{"daemon_uid 0", replaceOnce(t, g, `"daemon_uid": 61001,`, `"daemon_uid": 0,`), "daemon_uid"},
			{"home_uid 0", replaceOnce(t, g, `"home_uid": 61002,`, `"home_uid": 0,`), "home_uid"},
			{"equal UIDs", replaceOnce(t, g, `"home_uid": 61002,`, `"home_uid": 61001,`), "home_uid"},
		} {
			_, err := decodeManagedConfig([]byte(c.config))
			refusedFor(t, err, c.member)
		}
		cfg := goldenWant()
		if err := checkManagedUser(cfg, 0); err == nil || !strings.Contains(err.Error(), "root") {
			t.Errorf("EUID 0: %v", err)
		}
		if err := checkManagedUser(cfg, 61002); err == nil || !strings.Contains(err.Error(), "daemon_uid") {
			t.Errorf("EUID other than daemon_uid: %v", err)
		}
		if err := checkManagedUser(cfg, 61001); err != nil {
			t.Errorf("EUID daemon_uid: %v", err)
		}
	})

	t.Run("ScratchMarkerRefused", func(t *testing.T) {
		state := func(tr configTree) string { return filepath.Join(tr.base, "srv", "managed", "state") }
		for _, marker := range []string{managedScratchMarkerName, managedCanaryMarkerName} {
			for kind, mk := range map[string]func(string) error{
				"file":             func(p string) error { return os.WriteFile(p, []byte("{}\n"), 0o600) },
				"folder":           func(p string) error { return os.Mkdir(p, 0o700) },
				"dangling symlink": func(p string) error { return os.Symlink("nowhere", p) },
			} {
				tr := newConfigTree(t, goldenConfig())
				if err := os.MkdirAll(state(tr), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := mk(filepath.Join(state(tr), marker)); err != nil {
					t.Fatal(err)
				}
				_, err := tr.load()
				if err == nil || !strings.Contains(err.Error(), "state_dir: holds the root marker "+marker) {
					t.Errorf("%s as a %s: %v", marker, kind, err)
				}
			}
		}
		// A state folder that cannot be searched: the marker's place is
		// unknown, which is a refusal.
		tr := newConfigTree(t, goldenConfig())
		if err := os.MkdirAll(state(tr), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(state(tr), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(state(tr), 0o700) })
		if os.Geteuid() != 0 {
			if _, err := tr.load(); err == nil || !strings.Contains(err.Error(), "cannot be checked") {
				t.Errorf("an unsearchable state folder: %v", err)
			}
		}
		// An absent state folder, and an empty one, pass.
		tr = newConfigTree(t, goldenConfig())
		if _, err := tr.load(); err != nil {
			t.Errorf("an absent state folder: %v", err)
		}
		if err := os.MkdirAll(state(tr), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.load(); err != nil {
			t.Errorf("an empty state folder: %v", err)
		}
	})

	t.Run("LogIDOptional", func(t *testing.T) {
		g := goldenConfig()
		got, err := decodeManagedConfig([]byte(dropLine(t, g, `"log_id"`)))
		if err != nil || got.Home.LogID != "" {
			t.Errorf("absent: %q %v", got.Home.LogID, err)
		}
		for _, v := range []string{`""`, `"launch log"`, `"launch\u0001log"`, `7`, `null`} {
			_, err := decodeManagedConfig([]byte(replaceOnce(t, g, `"launch-log-1"`, v)))
			refusedFor(t, err, "home.log_id", "launch log")
		}
	})

	t.Run("SeatGateRules", func(t *testing.T) {
		g := goldenConfig()
		for _, c := range []struct{ member, old, new string }{
			{"seat_gate.address", `"192.0.2.10:7443"`, `"0.0.0.0:7443"`},
			{"seat_gate.address", `"192.0.2.10:7443"`, `"[::]:7443"`},
			{"seat_gate.address", `"192.0.2.10:7443"`, `"seat.example:7443"`},
			{"seat_gate.address", `"192.0.2.10:7443"`, `"192.0.2.10:0"`},
			{"seat_gate.address", `"192.0.2.10:7443"`, `"192.0.2.10"`},
			{"seat_gate.address", `"192.0.2.10:7443"`, `"[::ffff:192.0.2.10]:7443"`},
			{"seat_gate.address", `"192.0.2.10:7443"`, `"[2001:DB8::10]:7443"`},
			{"seat_gate.origin", `"https://seat.example"`, `"http://seat.example"`},
			{"seat_gate.origin", `"https://seat.example"`, `"https://Seat.example"`},
			{"seat_gate.origin", `"https://seat.example"`, `"https://seat.example/path"`},
			{"seat_gate.origin", `"https://seat.example"`, `"https://seat.example:443"`},
			{"seat_gate.origin", `"https://seat.example"`, `"https://seat.example:8443"`},
			{"seat_gate.origin", `{"address": "192.0.2.10:7443", "origin": "https://seat.example"}`, `{"address": "192.0.2.10:7443"}`},
		} {
			_, err := decodeManagedConfig([]byte(replaceOnce(t, g, c.old, c.new)))
			refusedFor(t, err, c.member, strings.Trim(c.new, `"`))
		}
		got, err := decodeManagedConfig([]byte(replaceOnce(t, g, `"192.0.2.10:7443"`, `"[2001:db8::10]:7443"`)))
		if err != nil || got.SeatGate == nil || got.SeatGate.Address != netip.MustParseAddrPort("[2001:db8::10]:7443") {
			t.Errorf("a canonical IPv6 address: %+v %v", got.SeatGate, err)
		}
	})
}
