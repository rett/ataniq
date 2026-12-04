package main

import (
	"bytes"
	"strings"
	"testing"

	"ataniq/internal/activation"
)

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
		// showRecord and showSHA256, the hash of the record's file bytes,
		// are the build's (devlaunch_linux_test.go and
		// devlaunch_off_linux_test.go). The words are the seat list's for
		// 00 ff 01 02 03 04 05 06.
		want := "activation ok epoch 7 sha256 " + showSHA256 +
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
