//go:build linux

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/exchange/boundedexec"
)

// These tests know one account only, the one that runs them. Its number stands
// for the account that shares its records, and that number plus one for a
// wrong one. That a second account reads through the group, and that it cannot
// write, needs root and a host, and is not shown here.

// sharedRecords makes a records folder outside the state root, as root prepares
// it for the readers.
func (w *world) sharedRecords() string {
	w.t.Helper()
	dir := filepath.Join(w.other, "shared-records")
	if err := os.Mkdir(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	setMode(w.t, dir, readersMode)
	return dir
}

// wrongOwner is the number of an account that owns nothing here.
func wrongOwner() string { return strconv.Itoa(os.Geteuid() + 1) }

// TestVerifyRecordsForReaders: verify writes into a folder that a group may
// read only with --records-readers, and with it into no other. A refused folder
// is refused before anything runs. The group gets the record and not the raw
// output.
func TestVerifyRecordsForReaders(t *testing.T) {
	w, _ := collected(t)
	fr := &fakeRunner{res: boundedexec.Result{Stdout: []byte("exchange-sample-marker\n")}}
	w.runner = fr
	dir := w.sharedRecords()
	args := append(w.verifyArgs(testRole, "feature", "true"), "--records", dir)
	for _, tc := range []struct {
		mode fs.FileMode
		args []string
		want string
	}{
		{readersMode, nil, "mode 2750, not 0700"},
		{readersMode, []string{"--records-readers=false"}, "mode 2750, not 0700"},
		{0o700, []string{"--records-readers"}, "mode 0700, not 2750"},
		{0o750, []string{"--records-readers"}, "mode 0750, not 2750"},
		{fs.ModeSetgid | 0o770, []string{"--records-readers"}, "mode 2770, not 2750"},
		{fs.ModeSetgid | 0o755, []string{"--records-readers"}, "mode 2755, not 2750"},
	} {
		setMode(t, dir, tc.mode)
		code, out, errb := w.sub("verify", append(args[:len(args):len(args)], tc.args...)...)
		if code != exitFailed || out != "" || !strings.Contains(errb, tc.want) {
			t.Errorf("mode %v, %q: exit %d, want %d and %q\n%s\n%s", tc.mode, tc.args, code, exitFailed, tc.want, out, errb)
		}
		isEmpty(t, "a refused records folder", dir)
	}
	if fr.calls != 0 {
		t.Fatalf("a refused records folder: %d runs", fr.calls)
	}

	setMode(t, dir, readersMode)
	w.mustOK(w.sub("verify", append(args[:len(args):len(args)], "--records-readers")...))
	modes := map[string]fs.FileMode{}
	for _, name := range strings.Split(listed(t, dir), "\n") {
		modes[filepath.Ext(name)] = modeOf(t, filepath.Join(dir, name))
	}
	if fr.calls != 1 || len(modes) != 2 || modes[".json"] != 0o640 || modes[".out"] != 0o600 {
		t.Errorf("%d runs, modes %v; want a record of mode 0640 and an output of mode 0600", fr.calls, modes)
	}
	isEmpty(t, "the other records folder", w.records)
}

// TestReaderRecordsFlagUsage: each misuse of the flags for the records of
// another account is a usage error that names the flag, and an empty value
// never means the caller's own account.
func TestReaderRecordsFlagUsage(t *testing.T) {
	w := newWorld(t)
	w.initMirror()
	review := []string{"review", "--state", w.state, "--project", testProject, "--role", testRole, "--branch", "feature", "--target", "main"}
	classify := []string{"classify", "--policy", "x"}
	verify := append([]string{"verify", "--state", w.state, "--project", testProject}, w.verifyArgs(testRole, "feature", "true")...)
	type usageCase struct {
		name string
		args []string
		want string
	}
	with := func(base []string, extra ...string) []string { return append(base[:len(base):len(base)], extra...) }
	cases := []usageCase{
		{"review, an owner alone", with(review, "--records-owner", own()), "--records-owner needs --records"},
		{"review, an owner of no folder", with(review, "--records", "", "--records-owner", own()), "--records-owner needs --records"},
		{"classify, an owner alone", with(classify, "--records-owner", own()), "--records-owner needs --records"},
		{"classify, two owners", with(classify, "--records", w.records, "--records-owner", own(), "--records-owner", own()), "records-owner"},
		{"verify, an owner", with(verify, "--records-owner", own()), "not defined: -records-owner"},
		{"review, the switch of verify", with(review, "--records", w.records, "--records-readers"), "not defined: -records-readers"},
	}
	for _, bad := range []string{"", "-1", "+1", "01", "4294967295", "owner"} {
		cases = append(cases,
			usageCase{"review, the number " + quote(bad), with(review, "--records", w.records, "--records-owner", bad), "not the number of an account"},
			usageCase{"classify, the number " + quote(bad), with(classify, "--records", w.records, "--records-owner", bad), "not the number of an account"})
	}
	for _, tc := range cases {
		code, out, errb := w.run(tc.args...)
		if code != exitUsage || out != "" || !strings.Contains(errb, tc.want) {
			t.Errorf("%s: exit %d, want %d and %q\n%s\n%s", tc.name, code, exitUsage, tc.want, out, errb)
		}
	}
	if len(w.loads) != 0 {
		t.Errorf("a usage error loaded a template: %v", w.loads)
	}
}

// TestReviewAndClassifyReadAnotherRecordsFolder: with --records-owner, review
// and classify print what they print for the owner of the same records, and
// refuse the folder of any account but the named one. They write nothing.
func TestReviewAndClassifyReadAnotherRecordsFolder(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"src/a.go": "package a\n"})
	s.mustOK(s.verifyPolicy())
	s.mustOK(s.sub("integrate", s.signedArgs(s.reviewPolicy(), "--accept-path", "src/a.go")...))
	s.change(map[string]string{"docs/b.md": "b\n"})
	s.mustOK(s.verifyPolicy())

	readings := map[string]struct {
		read func(extra ...string) (int, string, string)
		code int
		want string
	}{
		"review": {func(extra ...string) (int, string, string) {
			return s.sub("review", append([]string{"--role", testRole, "--branch", "feature", "--target", acceptedTopic, "--records", s.records}, extra...)...)
		}, exitOK, "\n  pass of "},
		"review under the policy": {func(extra ...string) (int, string, string) {
			return s.sub("review", s.policyArgs(append([]string{"--target", acceptedTopic, "--records", s.records}, extra...)...)...)
		}, exitOK, "\nVerdict: ordinary\n"},
		"classify": {func(extra ...string) (int, string, string) {
			return classifyRaw(strings.NewReader(rawRecord("000000", "100644", "A", "src/a.go")),
				append([]string{"--policy", s.path, "--records", s.records}, extra...)...)
		}, exitRefused, "\n    signed in the intake of "},
	}
	mine := map[string]string{}
	for name, r := range readings {
		code, out, errb := r.read()
		if code != r.code || errb != "" || !strings.Contains(out, r.want) {
			t.Fatalf("%s, my own folder: exit %d, want %d and %q\n%s\n%s", name, code, r.code, r.want, out, errb)
		}
		mine[name] = out
		if code, out, errb := r.read("--records-owner", own()); code != exitFailed || out != "" || !strings.Contains(errb, "mode 0700, not 2750") {
			t.Errorf("%s, a folder that is not shared: exit %d\n%s\n%s", name, code, out, errb)
		}
	}

	setMode(t, s.records, readersMode)
	before := listed(t, s.records)
	for name, r := range readings {
		code, out, errb := r.read("--records-owner", own())
		if code != r.code || out != mine[name] || errb != "" {
			t.Errorf("%s with --records-owner: exit %d, want %d\n%s\n%s\nwant\n%s", name, code, r.code, out, errb, mine[name])
		}
		if code, out, errb := r.read("--records-owner", wrongOwner()); code != exitFailed || out != "" || !strings.Contains(errb, "the folder is owned by the user id "+own()) {
			t.Errorf("%s, a wrong account: exit %d\n%s\n%s", name, code, out, errb)
		}
		if code, out, errb := r.read(); code != exitFailed || out != "" || !strings.Contains(errb, "mode 2750, not 0700") {
			t.Errorf("%s, a shared folder without the flag: exit %d\n%s\n%s", name, code, out, errb)
		}
	}
	if got := listed(t, s.records); got != before {
		t.Errorf("a reading changed the folder:\n%s\nwas:\n%s", got, before)
	}
}
