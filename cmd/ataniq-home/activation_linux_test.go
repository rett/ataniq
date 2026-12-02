package main

import (
	"bytes"
	"strings"
	"testing"

	"ataniq/internal/activation"
)

// showRecord is the golden record of the activation package's tests
// (internal/activation/testdata/record.json) at epoch 7. Every value is made
// up.
func showRecord() activation.Record {
	home := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return activation.Record{
		Format: activation.Format, Schema: activation.Schema, ActivationEpoch: 7,
		Instance: activation.Instance{Authority: home, Incarnation: "00112233445566778899aabbccddeeff"},
		Home: activation.Home{KeyID: "SHA256:Gig69XssBGeWwssq4cXMcw03lGsz1rR/jTREy0EAMoE", LedgerID: "ffeeddccbbaa99887766554433221100",
			Store: "home-store", Incarnation: "0f1e2d3c4b5a69788796a5b4c3d2e1f0"},
		Witness: activation.Witness{Slot: activation.Slot{Witness: "witness-one", Authority: "authority-one", Store: "witness-store"},
			SlotEpoch: 2, PublicKeySHA256: "be70f5706593ee27530294e87963165ee8aa2decd672374a5ad8605782d914af"},
		Scope: []activation.Scope{{Home: home, Project: "alpha"}, {Home: home, Project: "beta"},
			{Home: "89abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567", Project: "gamma"}},
		Phase: 1,
		Builds: activation.Builds{Release: "0.1.0-test",
			Ataniqd:  "984421547a2b06c04c757ac150fb723f931096ddbe3a7ea571fd1b5f0045918a",
			Holder:   "5f3fb2cd9db7480736902d994d0015a43c4b8ef29b21ef58ee98accd41af93b4",
			Launcher: "61e611a4cbcd1bcb328271cbad599f8495d476c57373c0eca085903a411041dd",
			Probe:    "95b3f8e73e598caa8b4cef7fc5d65c4ee2009f25bb2f19fb1f3adc298fef1737",
			Hook:     "48798a4fa2aa8033d4da1512a1108210bf033261179240ec06050b73e44ef20f",
			Home:     "28130f454a043594d39b7a0594fcd43fd007921d450924a702dab0a4ed5023af"},
		ProfileDigests: []string{"0e6e83df5f191b313dc936769201cd3b4d1f3910717e811acfe11a7557a7488f",
			"a2fc13f22f663db0857cb487de5a0b2040c6aef5be0d776d5890ef4ae81639c9"},
		ReportDigest: "c39cb890e7d2885211b24ffa9d0cc193f36c74affc92ab1f9ed9434b97f2a6d6",
		Providers:    []activation.Provider{{Pack: "pack-a", Build: "build-1"}, {Pack: "pack-b", Build: "build-2"}},
		SignedAt:     "2026-01-02T03:04:05Z",
	}
}

// show runs activation show with the reader returning st.
func show(t *testing.T, st activation.State) (int, string, string) {
	t.Helper()
	path, _ := fixture(t)
	env := productionEnv()
	calls := 0
	env.activation = func() activation.State { calls++; return st }
	var out, diag bytes.Buffer
	code := runEnv(env, []string{"activation", "show", "--config", path}, &out, &diag, 1000)
	if calls != 1 {
		t.Fatalf("the record was read %d times", calls)
	}
	return code, out.String(), diag.String()
}

func TestActivationShow(t *testing.T) {
	t.Run("PrintsDigestWords", func(t *testing.T) {
		st := activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: showRecord(),
			Digest: "00ff010203040506" + strings.Repeat("0", 48), KeyID: "SHA256:" + fill("signer", 43)}}
		// The sha256 is of the record's file bytes, made outside Go once:
		//   sed 's/"activation_epoch":"3"/"activation_epoch":"7"/' \
		//     internal/activation/testdata/record.json | sha256sum
		// The words are the seat list's for 00 ff 01 02 03 04 05 06.
		want := "activation ok epoch 7 sha256 5e7a4345f4696c4b0c59cf93f8783ceed20cd4e49990c42a60bc2da96a11e148" +
			" digest acorn zipper almond anchor anvil apple arrow aspen\n"
		if code, out, diag := show(t, st); code != 0 || out != want || diag != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q; want %q", code, out, diag, want)
		}
	})
	t.Run("OffWhenAbsent", func(t *testing.T) {
		st := activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "missing"}}
		if code, out, diag := show(t, st); code != 3 || out != "activation off reason absent\n" || diag != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, diag)
		}
	})
	t.Run("InvalidReason", func(t *testing.T) {
		st := activation.State{Status: activation.Invalid,
			Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: "record file: over\x01 limit"}}
		want := "activation invalid reason record file: over\\x01 limit\n"
		if code, out, diag := show(t, st); code != 4 || out != want || diag != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q; want %q", code, out, diag, want)
		}
	})
}
