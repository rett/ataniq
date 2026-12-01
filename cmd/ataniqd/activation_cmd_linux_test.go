package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/activation"
	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
)

// activationRig is a managed rig whose reader returns state. Every call is
// counted.
type activationRig struct {
	*managedRig
	state activation.State
}

func newActivationRig(t *testing.T) *activationRig {
	t.Helper()
	r := &activationRig{managedRig: newManagedRig(t)}
	r.loadActivation = func() activation.State {
		r.seamCalls["loadActivation"]++
		return r.state
	}
	return r
}

const devBuild = hostlayout.Mode != "release"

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
		for _, args := range [][]string{{"activation", "check", "now"}, {"activation", "check", "--json"}, {"activation"}, {"activation", "show"}, {"activation", "draft"}} {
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
		if a.loadActivation != nil || a.readManagedConfig != nil {
			t.Fatal("newApp set a seam of managed mode")
		}
		if reflect.ValueOf(a.activationReader()).Pointer() != reflect.ValueOf(activation.Load).Pointer() {
			t.Error("the production reader of activation check is not activation.Load")
		}
		if reflect.ValueOf(a.managedConfigReader()).Pointer() != reflect.ValueOf(readManagedConfigFile).Pointer() {
			t.Error("a production seam is not the real function")
		}
	})


}
