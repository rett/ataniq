package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/activation"
	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
)

// activationRig is a managed rig whose seams answer: the config seam returns
// the golden config and records the path, the hasher returns a made-up hash
// per path and records it, the clock is fixed, the user is the config's
// daemon user, and the reader returns state. Every call is counted.
type activationRig struct {
	*managedRig
	configPaths, hashed []string
	state               activation.State
	hashErr             error
}

// draftClock is the fixed time of the drafts, with a fraction that the draft
// drops.
var draftClock = time.Date(2026, 12, 1, 9, 30, 15, 500, time.FixedZone("test", 3600))

// fakeHash is the made-up hash of the executable at path.
func fakeHash(path string) string {
	sum := sha256.Sum256([]byte("executable bytes of " + path))
	return hex.EncodeToString(sum[:])
}

func newActivationRig(t *testing.T) *activationRig {
	t.Helper()
	r := &activationRig{managedRig: newManagedRig(t)}
	r.readManagedConfig = func(p string) (managedConfig, error) {
		r.seamCalls["readManagedConfig"]++
		r.configPaths = append(r.configPaths, p)
		return goldenWant(), nil
	}
	r.hashExe = func(p string) (string, error) {
		r.seamCalls["hashExe"]++
		r.hashed = append(r.hashed, p)
		if r.hashErr != nil {
			return "", r.hashErr
		}
		return fakeHash(p), nil
	}
	r.now = func() time.Time {
		r.seamCalls["now"]++
		return draftClock
	}
	r.loadActivation = func() activation.State {
		r.seamCalls["loadActivation"]++
		return r.state
	}
	return r
}

// noReads checks that none of the config, the hasher and the reader was
// called.
func (r *activationRig) noReads(t *testing.T) {
	t.Helper()
	for _, name := range []string{"readManagedConfig", "hashExe", "loadActivation"} {
		if r.seamCalls[name] != 0 {
			t.Errorf("the seam %s was called %d times", name, r.seamCalls[name])
		}
	}
}

// draftArgs is a full draft command line, the projects, the profiles and the
// providers given out of order.
func draftArgs(config string) []string {
	return []string{"activation", "draft", "--config", config,
		"--project", "zeta-app", "--project", "alpha-app",
		"--phase", "1", "--epoch", "2", "--release", "0.0.14",
		"--profile-digest", strings.Repeat("9", 64), "--profile-digest", strings.Repeat("1", 64),
		"--report-digest", strings.Repeat("5", 64),
		"--provider", "pack-b=build-1", "--provider", "pack-a=build-2", "--provider", "pack-a=build-1",
	}
}

// layoutExes are the executable paths the draft checks, in the order of the
// record's builds.
func layoutExes() []string {
	l := hostlayout.Current()
	var out []string
	for _, name := range []string{l.DaemonExe, l.HolderExe, l.LauncherExe, l.ProbeExe, l.HookExe, l.HomeExe, l.RenderExe, l.RenderWitnessExe} {
		out = append(out, filepath.Join(l.LibDir, name))
	}
	return out
}

const devBuild = hostlayout.Mode != "release"

// devDraftRefusal checks the refusal of a draft in a dev launch build.
func devDraftRefusal(t *testing.T, r *activationRig, code int) {
	t.Helper()
	if code != leaddaemon.ExitUsage || !strings.Contains(r.err.String(), "in a dev launch build the waiver is written by hand") || r.out.Len() != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q; want the dev refusal", code, r.out.String(), r.err.String())
	}
	r.noReads(t)
}

// seatpairWords reads the 256 words of the seat fingerprint from the source
// of internal/approval/seatpair, the wordList variable, without importing the
// package: no file of this command built without the owner channel's tag may
// import a package under internal/approval (owner_imports_test.go).
func seatpairWords(t *testing.T) []string {
	t.Helper()
	name := filepath.Join("..", "..", "internal", "approval", "seatpair", "words.go")
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "wordList" || len(spec.Values) != 1 {
			return true
		}
		lit, ok := spec.Values[0].(*ast.CompositeLit)
		if !ok {
			t.Fatal("seatpair's wordList is not a composite literal")
		}
		for _, e := range lit.Elts {
			b, ok := e.(*ast.BasicLit)
			if !ok || b.Kind != token.STRING {
				t.Fatal("seatpair's wordList holds an element that is not a string literal")
			}
			w, err := strconv.Unquote(b.Value)
			if err != nil {
				t.Fatal(err)
			}
			words = append(words, w)
		}
		return false
	})
	if len(words) != 256 {
		t.Fatalf("seatpair's wordList: %d words, want 256", len(words))
	}
	return words
}

// testSigner is the fixed test signer of the check's record: a test value
// that no key of anyone uses.
func testSigner() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("ataniqd activation check seed!!!"))
}

// pinFor is a signer pin with the one key line of pub.
func pinFor(pub ed25519.PublicKey) []byte {
	blob := []byte{0, 0, 0, 11}
	blob = append(blob, "ssh-ed25519"...)
	blob = append(blob, 0, 0, 0, byte(len(pub)))
	blob = append(blob, pub...)
	return []byte("owner namespaces=\"" + activation.Namespace + "\" ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " test\n")
}

func TestActivationCmd(t *testing.T) {
	t.Run("DraftRenderPair", func(t *testing.T) {
		if devBuild {
			r := newActivationRig(t)
			devDraftRefusal(t, r, r.run(draftArgs(r.config)))
			return
		}
		l := hostlayout.Current()
		for _, tc := range []struct {
			name            string
			broker, witness bool
		}{
			{"both", true, true}, {"neither", false, false},
			{"broker alone", true, false}, {"witness alone", false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				for _, path := range layoutExes() {
					name := filepath.Base(path)
					if (name == l.RenderExe && !tc.broker) || (name == l.RenderWitnessExe && !tc.witness) {
						continue
					}
					if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				r := newActivationRig(t)
				r.hashExe = func(path string) (string, error) {
					if filepath.Dir(path) != l.LibDir {
						t.Fatalf("executable outside build folder: %s", path)
					}
					return hashExecutable(filepath.Join(dir, filepath.Base(path)))
				}
				code := r.run(draftArgs(r.config))
				if tc.broker != tc.witness {
					if code != leaddaemon.ExitConfig || r.out.Len() != 0 || !strings.Contains(r.err.String(), "incomplete-render-pair") {
						t.Fatalf("exit %d, stdout %q, stderr %q", code, r.out.String(), r.err.String())
					}
					return
				}
				if code != leaddaemon.ExitOK {
					t.Fatalf("exit %d: %s", code, r.err.String())
				}
				sum := sha256.Sum256(r.out.Bytes())
				wantErr := "sha256 " + hex.EncodeToString(sum[:]) + "\n" + draftReminder + "\n"
				if !tc.broker {
					wantErr += "note: both render executables are absent. Render services and the anchor relay will refuse to start under this record.\n"
				}
				if r.err.String() != wantErr {
					t.Errorf("stderr %q, want %q", r.err.String(), wantErr)
				}
				rec, err := activation.Decode(r.out.Bytes())
				if err != nil {
					t.Fatal(err)
				}
				for name, got := range map[string]string{l.RenderExe: rec.Builds.Render, l.RenderWitnessExe: rec.Builds.RenderWitness} {
					want := ""
					if tc.broker {
						sum := sha256.Sum256([]byte(name))
						want = hex.EncodeToString(sum[:])
					}
					if got != want {
						t.Errorf("%s = %q, want %q", name, got, want)
					}
				}
			})
		}
	})

	t.Run("DraftFromPins", func(t *testing.T) {
		r := newActivationRig(t)
		code := r.run(draftArgs(r.config))
		if devBuild {
			devDraftRefusal(t, r, code)
			return
		}
		if code != leaddaemon.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, r.err.String())
		}
		cfg := goldenWant()
		exes := layoutExes()
		want := activation.Record{
			Format: activation.Format, Schema: activation.Schema, ActivationEpoch: 2,
			Instance: activation.Instance{Authority: testAuthority, Incarnation: testIncarnation},
			Home: activation.Home{
				KeyID: homegate.KeyID(testHomeKey), LedgerID: testLedgerID, Store: "home-store", Incarnation: testLedgerInc,
			},
			Witness: activation.Witness{
				Slot:      activation.Slot{Witness: "witness-1", Authority: "witness authority", Store: "witness-store"},
				SlotEpoch: 3, PublicKeySHA256: activation.WitnessKeySHA256(cfg.Witness.PublicKey),
			},
			Scope: []activation.Scope{{Home: testLedgerAuth, Project: "alpha-app"}, {Home: testLedgerAuth, Project: "zeta-app"}},
			Phase: 1,
			Builds: activation.Builds{
				Release: "0.0.14", Ataniqd: fakeHash(exes[0]), Holder: fakeHash(exes[1]), Launcher: fakeHash(exes[2]),
				Probe: fakeHash(exes[3]), Hook: fakeHash(exes[4]), Home: fakeHash(exes[5]),
				Render: fakeHash(exes[6]), RenderWitness: fakeHash(exes[7]),
			},
			ProfileDigests: []string{strings.Repeat("1", 64), strings.Repeat("9", 64)},
			ReportDigest:   strings.Repeat("5", 64),
			Providers:      []activation.Provider{{Pack: "pack-a", Build: "build-1"}, {Pack: "pack-a", Build: "build-2"}, {Pack: "pack-b", Build: "build-1"}},
			SignedAt:       "2026-12-01T08:30:15Z",
		}
		file, err := activation.Encode(want)
		if err != nil {
			t.Fatal(err)
		}
		if r.out.String() != string(file) {
			t.Errorf("stdout\n%q\nwant\n%q", r.out.String(), file)
		}
		if !strings.HasSuffix(r.out.String(), "}\n") || strings.Count(r.out.String(), "\n") != 1 {
			t.Errorf("stdout is not one line ending in one LF: %q", r.out.String())
		}
		got, err := activation.Decode(r.out.Bytes())
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Decode: %+v %v", got, err)
		}
		sum := sha256.Sum256(r.out.Bytes())
		wantErr := "sha256 " + hex.EncodeToString(sum[:]) + "\n" + draftReminder + "\n"
		if r.err.String() != wantErr {
			t.Errorf("stderr %q, want %q", r.err.String(), wantErr)
		}
	})

	t.Run("DraftReadsOnly", func(t *testing.T) {
		r := newActivationRig(t)
		before := managedTree(t, r.base)
		code := r.run(draftArgs(r.config))
		if devBuild {
			devDraftRefusal(t, r, code)
			r.out.Reset()
			r.seamCalls = map[string]int{}
			r.untouched(t, before)
			return
		}
		if code != leaddaemon.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, r.err.String())
		}
		if !slices.Equal(r.configPaths, []string{r.config}) {
			t.Errorf("the config seam read %q, want %q once", r.configPaths, r.config)
		}
		if !slices.Equal(r.hashed, layoutExes()) {
			t.Errorf("hashed %q, want exactly %q", r.hashed, layoutExes())
		}
		if r.seamCalls["loadActivation"] != 0 {
			t.Errorf("the reader was called %d times", r.seamCalls["loadActivation"])
		}
		if r.managerCalls != 0 {
			t.Errorf("the manager factory was called %d times", r.managerCalls)
		}
		// Nothing was written in the tree or in the XDG folders.
		r.out.Reset()
		r.seamCalls = map[string]int{}
		r.untouched(t, before)

		// Without --config the draft reads the layout's config.
		r = newActivationRig(t)
		args := draftArgs(r.config)
		args = slices.Delete(args, 2, 4)
		if code := r.run(args); code != leaddaemon.ExitOK || !slices.Equal(r.configPaths, []string{hostlayout.Current().ManagedConfig}) {
			t.Errorf("default config: exit %d, read %q", code, r.configPaths)
		}

		// An executable that cannot be hashed: exit 10 and nothing on
		// standard output.
		r = newActivationRig(t)
		r.hashErr = errors.New("not a regular file")
		if code := r.run(draftArgs(r.config)); code != leaddaemon.ExitConfig || r.out.Len() != 0 ||
			!strings.Contains(r.err.String(), "executable "+hostlayout.Current().DaemonExe+": not a regular file") {
			t.Errorf("hash failure: exit %d, stdout %q, stderr %q", code, r.out.String(), r.err.String())
		}
		// A config the reader refuses: exit 10, nothing hashed.
		r = newActivationRig(t)
		r.readManagedConfig = func(string) (managedConfig, error) {
			return managedConfig{}, configRefusal("version", "expected the integer 1")
		}
		if code := r.run(draftArgs(r.config)); code != leaddaemon.ExitConfig || r.out.Len() != 0 || len(r.hashed) != 0 {
			t.Errorf("config refused: exit %d, stdout %q, hashed %q", code, r.out.String(), r.hashed)
		}
		// A record that Encode refuses (a release name it does not take):
		// exit 10, nothing on standard output.
		r = newActivationRig(t)
		args = draftArgs(r.config)
		args[slices.Index(args, "0.0.14")] = "Release 1"
		if code := r.run(args); code != leaddaemon.ExitConfig || r.out.Len() != 0 || !strings.Contains(r.err.String(), "builds.release") {
			t.Errorf("record refused: exit %d, stdout %q, stderr %q", code, r.out.String(), r.err.String())
		}
	})

	t.Run("DraftNeedsTypedFlags", func(t *testing.T) {
		full := draftArgs("/etc/managed/managed.json")
		var cases [][]string
		// Each typed flag missing.
		for _, name := range []string{"--project", "--phase", "--epoch", "--release", "--profile-digest", "--report-digest", "--provider"} {
			var args []string
			for i := 0; i < len(full); i++ {
				if full[i] == name {
					i++
					continue
				}
				args = append(args, full[i])
			}
			cases = append(cases, args)
		}
		with := func(extra ...string) []string { return append(slices.Clone(full), extra...) }
		cases = append(cases,
			// Each duplicate.
			with("--project", "alpha-app"), with("--profile-digest", strings.Repeat("1", 64)),
			with("--provider", "pack-a=build-1"), with("--phase", "1"), with("--epoch", "2"),
			with("--release", "0.0.14"), with("--report-digest", strings.Repeat("5", 64)),
			with("--config", "/etc/managed/managed.json"),
			// Bad values.
			with("--phase", "3"), with("--provider", "pack-c"), with("--provider", "pack-c=build=1"),
			with("extra"),
		)
		for _, phase := range []string{"0", "3", "01", "one"} {
			args := slices.Clone(full)
			args[slices.Index(args, "--phase")+1] = phase
			cases = append(cases, args)
		}
		for _, epoch := range []string{"0", "01", "+1", "-1", "1.0"} {
			args := slices.Clone(full)
			args[slices.Index(args, "--epoch")+1] = epoch
			cases = append(cases, args)
		}
		for _, config := range []string{"", "etc/managed.json", "/", "/etc/../managed.json"} {
			args := slices.Clone(full)
			args[slices.Index(args, "--config")+1] = config
			cases = append(cases, args)
		}
		for _, args := range cases {
			r := newActivationRig(t)
			if code := r.run(args); code != leaddaemon.ExitUsage || r.out.Len() != 0 {
				t.Errorf("%q: exit %d, stdout %q; want 2", args, code, r.out.String())
			}
			for name, n := range r.seamCalls {
				if n != 0 {
					t.Errorf("%q: the seam %s was called %d times", args, name, n)
				}
			}
		}
		r := newActivationRig(t)
		args := slices.Clone(full)
		i := slices.Index(args, "--phase")
		args = slices.Delete(args, i, i+2)
		r.run(args)
		if !strings.Contains(r.err.String(), "--phase is required; it has no default") {
			t.Errorf("a missing flag is not named: %q", r.err.String())
		}
	})

	t.Run("DraftRefusedAsRoot", func(t *testing.T) {
		r := newActivationRig(t)
		r.geteuid = func() int {
			r.seamCalls["geteuid"]++
			return 0
		}
		if code := r.run(draftArgs(r.config)); code != leaddaemon.ExitConfig || r.out.Len() != 0 ||
			!strings.Contains(r.err.String(), "refusing to draft as root") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, r.out.String(), r.err.String())
		}
		if r.seamCalls["geteuid"] != 1 {
			t.Errorf("the user seam was called %d times", r.seamCalls["geteuid"])
		}
		r.noReads(t)
	})

	t.Run("CheckOk", func(t *testing.T) {
		if devBuild {
			t.Skip("a dev launch build reads the waiver, which has no signature; the signed record is the release profile's")
		}
		rec := activation.Record{
			Format: activation.Format, Schema: activation.Schema, ActivationEpoch: 7,
			Instance: activation.Instance{Authority: testAuthority, Incarnation: testIncarnation},
			Home:     activation.Home{KeyID: homegate.KeyID(testHomeKey), LedgerID: testLedgerID, Store: "home-store", Incarnation: testLedgerInc},
			Witness: activation.Witness{
				Slot:      activation.Slot{Witness: "witness-1", Authority: "witness authority", Store: "witness-store"},
				SlotEpoch: 3, PublicKeySHA256: activation.WitnessKeySHA256(testWitnessKey),
			},
			Scope: []activation.Scope{{Home: testLedgerAuth, Project: "alpha-app"}},
			Phase: 2,
			Builds: activation.Builds{
				Release: "0.0.14", Ataniqd: strings.Repeat("a", 64), Holder: strings.Repeat("b", 64), Launcher: strings.Repeat("c", 64),
				Probe: strings.Repeat("d", 64), Hook: strings.Repeat("e", 64), Home: strings.Repeat("f", 64),
			},
			ProfileDigests: []string{strings.Repeat("1", 64)}, ReportDigest: strings.Repeat("5", 64),
			Providers: []activation.Provider{{Pack: "pack-a", Build: "build-1"}},
			SignedAt:  "2026-12-01T08:30:15Z",
		}
		file, err := activation.Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		key := testSigner()
		sig, err := awire.SignNamespace(key, activation.Namespace, file)
		if err != nil {
			t.Fatal(err)
		}
		v, err := activation.Verify(file, sig, pinFor(key.Public().(ed25519.PublicKey)))
		if err != nil {
			t.Fatal(err)
		}
		r := newActivationRig(t)
		r.state = activation.State{Status: activation.Valid, Verified: &v}
		code := r.run([]string{"activation", "check"})
		sum := sha256.Sum256(file)
		digest, _ := hex.DecodeString(activation.Digest(file))
		var words []string
		list := seatpairWords(t)
		for _, b := range digest[:8] {
			words = append(words, list[b])
		}
		want := "activation ok epoch 7 sha256 " + hex.EncodeToString(sum[:]) + " digest " + strings.Join(words, " ") + "\n"
		if code != leaddaemon.ExitOK || r.out.String() != want {
			t.Errorf("exit %d, stdout %q; want 0 and %q", code, r.out.String(), want)
		}
		if r.seamCalls["loadActivation"] != 1 || r.seamCalls["readManagedConfig"] != 0 {
			t.Errorf("seam calls %v; want the reader once and nothing else", r.seamCalls)
		}
	})

	t.Run("CheckOff", func(t *testing.T) {
		r := newActivationRig(t)
		r.state = activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "no managed activation record is installed"}}
		if code := r.run([]string{"activation", "check"}); code != exitActivationOff || r.out.String() != "activation off reason absent\n" {
			t.Errorf("exit %d, stdout %q", code, r.out.String())
		}
		if r.seamCalls["loadActivation"] != 1 {
			t.Errorf("the reader was called %d times", r.seamCalls["loadActivation"])
		}
	})

	t.Run("CheckInvalid", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			state activation.State
			want  string
		}{
			{"invalid", activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: "signature: not valid for the pinned signer"}},
				"activation invalid reason signature: not valid for the pinned signer\n"},
			{"invalid, control bytes", activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: "file: \x1b[31mred"}},
				"activation invalid reason file: \\x1b[31mred\n"},
			{"invalid, no reason", activation.State{Status: activation.Invalid}, "activation invalid reason no reason given\n"},
			{"valid without the verified record", activation.State{Status: activation.Valid}, "activation invalid reason the reader returned no verified record\n"},
			{"valid with a record Encode refuses", activation.State{Status: activation.Valid, Verified: &activation.Verified{Digest: strings.Repeat("0", 64)}}, ""},
			{"unknown status", activation.State{Status: activation.Status(9)}, "activation invalid reason no reason given\n"},
		} {
			r := newActivationRig(t)
			r.state = c.state
			code := r.run([]string{"activation", "check"})
			if code != exitActivationInvalid || strings.Contains(r.out.String(), "ok") ||
				!strings.HasPrefix(r.out.String(), "activation invalid reason ") || (c.want != "" && r.out.String() != c.want) {
				t.Errorf("%s: exit %d, stdout %q; want 4 and %q", c.name, code, r.out.String(), c.want)
			}
		}
		// Anything but no argument is usage.
		for _, args := range [][]string{{"activation", "check", "now"}, {"activation", "check", "--json"}, {"activation"}, {"activation", "show"}, {"activation", "draft", "extra"}} {
			r := newActivationRig(t)
			if code := r.run(args); code != leaddaemon.ExitUsage || r.out.Len() != 0 || r.seamCalls["loadActivation"] != 0 {
				t.Errorf("%q: exit %d, stdout %q", args, code, r.out.String())
			}
		}
	})

	t.Run("DigestWordsRule", func(t *testing.T) {
		var b [32]byte
		for i := range b {
			b[i] = byte(i)
		}
		got, err := digestWords(hex.EncodeToString(b[:]))
		if want := "acorn almond anchor anvil apple arrow aspen atlas"; err != nil || got != want {
			t.Errorf("golden: %q %v, want %q", got, err, want)
		}
		// The copy is the seat fingerprint's list, word for word.
		list := seatpairWords(t)
		if !slices.Equal(list, digestWordList[:]) {
			t.Errorf("the digest's word list is not the seat fingerprint's:\n%q\n%q", digestWordList, list)
		}
		d := activation.Digest([]byte("any record bytes\n"))
		raw, _ := hex.DecodeString(d)
		var want []string
		for i := 0; i < 8; i++ {
			want = append(want, strings.ToLower(list[raw[i]]))
		}
		if got, err := digestWords(d); err != nil || got != strings.Join(want, " ") {
			t.Errorf("rule: %q %v, want %q", got, err, want)
		}
		for _, bad := range []string{"", strings.Repeat("A", 64), strings.Repeat("0", 62), strings.Repeat("0", 66), strings.Repeat("g", 64)} {
			if _, err := digestWords(bad); err == nil {
				t.Errorf("%q: accepted", bad)
			}
		}
	})

	t.Run("ReaderIsLoad", func(t *testing.T) {
		a := newApp([]string{"activation", "check"})
		if a.loadActivation != nil || a.readManagedConfig != nil || a.hashExe != nil || a.now != nil || a.geteuid != nil {
			t.Fatal("newApp set a seam of managed mode")
		}
		if reflect.ValueOf(a.activationReader()).Pointer() != reflect.ValueOf(activation.Load).Pointer() {
			t.Error("the production reader of activation check is not activation.Load")
		}
		if reflect.ValueOf(a.managedConfigReader()).Pointer() != reflect.ValueOf(readManagedConfigFile).Pointer() ||
			reflect.ValueOf(a.exeHasher()).Pointer() != reflect.ValueOf(hashExecutable).Pointer() ||
			reflect.ValueOf(a.wallClock()).Pointer() != reflect.ValueOf(time.Now).Pointer() ||
			reflect.ValueOf(a.effectiveUID()).Pointer() != reflect.ValueOf(os.Geteuid).Pointer() {
			t.Error("a production seam is not the real function")
		}
	})

	t.Run("HashExecutable", func(t *testing.T) {
		dir := shortDir(t)
		exe := filepath.Join(dir, "exe")
		if err := os.WriteFile(exe, []byte("executable bytes"), 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte("executable bytes"))
		if got, err := hashExecutable(exe); err != nil || got != hex.EncodeToString(sum[:]) {
			t.Errorf("a regular file: %q %v", got, err)
		}
		if err := os.Symlink("exe", filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"link", "fifo", ".", "missing"} {
			if got, err := hashExecutable(filepath.Join(dir, name)); err == nil {
				t.Errorf("%s: hashed %q", name, got)
			}
		}
	})
}
