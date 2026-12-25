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

// from are the flags with which integrate takes the checks from the folder.
func from(dir string) []string {
	return []string{"--verifications", dir, "--verifications-owner", own()}
}

// TestReadersFlow: one account collects and integrates, and another, which
// does not own the state, checks: init and fetch by the first, verify into the
// shared folder and review from it by the second, integrate by the first. The
// branch moves, the intake record is in the first one's own folder, and the
// shared folder gets no file.
func TestReadersFlow(t *testing.T) {
	w, tip := collected(t)
	shared := w.sharedRecords()
	reader := []string{"--state-owner", own()}

	w.mustOK(w.sub("verify", append(append(w.verifyArgs(testRole, "feature", "test -f feature.txt"), reader...), "--records", shared, "--records-readers")...))
	checks := listed(t, shared)
	if !strings.Contains(checks, "-verification-") {
		t.Fatalf("the shared folder holds %q", checks)
	}
	isEmpty(t, "after verify, the first one's records", w.records)

	r := w.review(testRole, "feature", "main", append(reader, "--records", shared, "--records-owner", own())...)
	if r.tip != tip || !strings.Contains(r.text, "\n  pass of ") {
		t.Errorf("the review from the shared folder:\n%s", r.text)
	}

	args := append(w.integrateArgs(testRole, "feature", "main", r, "Makefile"), from(shared)...)
	before := w.refs()
	for name, extra := range map[string][]string{
		"a wrong account":             {"--verifications-owner", wrongOwner()},
		"a folder that is not shared": {"--verifications", w.work},
	} {
		code, out, errb := w.sub("integrate", append(args[:len(args):len(args)], extra...)...)
		if code != exitFailed || out != "" || !strings.Contains(errb, "integrate: --verifications: ") || w.refs() != before {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
	}
	// The caller's own folder must still be closed to everybody else.
	setMode(t, w.records, readersMode)
	if code, out, errb := w.sub("integrate", args...); code != exitFailed || out != "" || !strings.Contains(errb, "mode 2750, not 0700") || w.refs() != before {
		t.Errorf("a shared folder as --records: exit %d\n%s\n%s", code, out, errb)
	}
	setMode(t, w.records, 0o700)
	isEmpty(t, "after the refusals, the first one's records", w.records)

	out := w.mustOK(w.sub("integrate", args...))
	checkOwnLines(t, "integrate --verifications", out)
	if want := "\nGates that the pass stands for (records of the account " + own() + ", shown escaped):\n  gate check: test -f feature.txt\n"; !strings.Contains(out, want) {
		t.Errorf("the output lacks %q:\n%s", want, out)
	}
	if got := refLines(w.refs())["refs/heads/main"]; got != tip {
		t.Errorf("main is at %s, want %s", got, tip)
	}
	if got := listed(t, w.records); !strings.Contains(got, "-intake-") || strings.Contains(got, "\n") {
		t.Errorf("the first one's records are %q, want one intake record", got)
	}
	// The intake record, which stays, names the account of the pass.
	stored, err := w.store().Intakes()
	if err != nil || len(stored) != 1 || stored[0].VerificationOwner == nil || strconv.FormatUint(uint64(*stored[0].VerificationOwner), 10) != own() {
		t.Errorf("the intake records are %+v, %v, want one that names the account %s", stored, err, own())
	}
	if got := listed(t, shared); got != checks {
		t.Errorf("integrate changed the shared folder:\n%s\nwas:\n%s", got, checks)
	}
}

// TestUnreadableSharedRecords: a shared folder that cannot be opened at all is a
// usage error, and a record in it that cannot be read is a failure, for review
// and for integrate. A mode without read permission stands for an account
// outside the group.
func TestUnreadableSharedRecords(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of any mode")
	}
	w, _ := collected(t)
	shared := w.sharedRecords()
	w.mustOK(w.sub("verify", append(w.verifyArgs(testRole, "feature", "true"), "--records", shared, "--records-readers")...))
	r := w.review(testRole, "feature", "main")
	before := w.refs()
	refused := func(what string, want int, words string) {
		t.Helper()
		for name, args := range map[string][]string{
			"review":    {"--role", testRole, "--branch", "feature", "--target", "main", "--records", shared, "--records-owner", own()},
			"integrate": append(w.integrateArgs(testRole, "feature", "main", r, "Makefile"), from(shared)...),
		} {
			code, out, errb := w.sub(name, args...)
			if code != want || out != "" || !strings.Contains(errb, words) || w.refs() != before {
				t.Errorf("%s, %s: exit %d, want %d and %q\n%s\n%s", name, what, code, want, words, out, errb)
			}
		}
		isEmpty(t, what, w.records)
	}
	records, err := filepath.Glob(filepath.Join(shared, "*.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("records %q, %v", records, err)
	}
	setMode(t, records[0], 0)
	refused("an unreadable record", exitFailed, "record "+filepath.Base(records[0]))
	setMode(t, shared, 0)
	refused("a folder that does not open", exitUsage, "cannot open the folder")
	setMode(t, shared, 0o700)
}

// integrateForms are the two forms of integrate under a policy, as flags.
var integrateForms = map[string][]string{"the owner's form": nil, "the ordinary form": {"--ordinary"}}

// TestIntegrateFailureInOwnRecordsIsFinal: with --verifications a failed check
// is final in whichever of the two folders it is, though the other holds a
// pass, and both forms refuse it as they do without the flag.
func TestIntegrateFailureInOwnRecordsIsFinal(t *testing.T) {
	for _, failedIn := range []string{"own", "shared"} {
		t.Run(failedIn, func(t *testing.T) {
			s := newPolicyScene(t)
			shared := s.sharedRecords()
			tip := s.change(map[string]string{"docs/a.md": "a\n"})
			intoShared := []string{"--records", shared, "--records-readers"}
			fail, pass := []string(nil), intoShared
			if failedIn == "shared" {
				fail, pass = pass, fail
			}
			s.fails()
			s.mustFail(s.verifyPolicy(fail...))
			s.passes()
			s.mustOK(s.verifyPolicy(pass...))
			records, checks := listed(t, s.records), listed(t, shared)

			r := s.reviewPolicy()
			for form, extra := range integrateForms {
				code, out, errb := s.sub("integrate", s.signedArgs(r, append(from(shared), extra...)...)...)
				if code != exitRefused || out != "" || !strings.HasPrefix(errb, "ataniq-intake integrate: refused: check-failed-final: a check of the policy failed on commit "+tip+" (run started at ") {
					t.Errorf("%s: exit %d\n%s\n%s", form, code, out, errb)
				}
				s.unmoved(form)
			}
			if listed(t, s.records) != records || listed(t, shared) != checks {
				t.Error("a refusal wrote a record")
			}
		})
	}
}

// TestIntegratePassFromVerificationsAlone: with --verifications a pass in the
// caller's own records counts for nothing, in both forms, and the advice does
// not send the caller to a verify of their own. A pass in the named folder
// integrates in both.
func TestIntegratePassFromVerificationsAlone(t *testing.T) {
	for form, extra := range integrateForms {
		t.Run(strings.ReplaceAll(form, " ", "-"), func(t *testing.T) {
			s := newPolicyScene(t)
			shared := s.sharedRecords()
			tip := s.change(map[string]string{"docs/a.md": "a\n"})
			s.mustOK(s.verifyPolicy())
			args := s.signedArgs(s.reviewPolicy(), append(from(shared), extra...)...)

			code, out, errb := s.sub("integrate", args...)
			want := "only a pass in the records of the account that --verifications-owner names counts"
			if extra != nil {
				want = "refused: needs-owner: no-pass 1; nothing was moved"
			}
			if code != exitRefused || out != "" || !strings.Contains(errb, want) || strings.Contains(errb, "Run 'ataniq-intake verify'") {
				t.Errorf("a pass in my own records: exit %d, want %q\n%s\n%s", code, want, out, errb)
			}
			s.unmoved(form)

			s.mustOK(s.verifyPolicy("--records", shared, "--records-readers"))
			s.mustOK(s.sub("integrate", args...))
			if got := s.target(); got != tip {
				t.Errorf("the target is at %s, want %s", got, tip)
			}
		})
	}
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
	integrate := append([]string{"integrate", "--state", w.state, "--project", testProject},
		w.integrateArgs(testRole, "feature", "main", reviewOut{tip: strings.Repeat("a", 40), digest: strings.Repeat("a", 64)})...)
	shared := w.sharedRecords()
	link := filepath.Join(w.other, "link")
	if err := os.Symlink(filepath.Dir(w.records), link); err != nil {
		t.Fatal(err)
	}
	type usageCase struct {
		name string
		args []string
		want string
	}
	with := func(base []string, extra ...string) []string { return append(base[:len(base):len(base)], extra...) }
	cases := []usageCase{
		{"review, an owner alone", with(review, "--records-owner", own()), "--records-owner needs --records"},
		{"review, an owner of no folder", with(review, "--records", "", "--records-owner", own()), "--records-owner needs --records"},
		{"classify, an owner", with(classify, "--records", w.records, "--records-owner", own()), "not defined: -records-owner"},
		{"verify, an owner", with(verify, "--records-owner", own()), "not defined: -records-owner"},
		{"review, the switch of verify", with(review, "--records", w.records, "--records-readers"), "not defined: -records-readers"},
		{"integrate, a folder without its owner", with(integrate, "--verifications", shared), "go together"},
		{"integrate, an owner without a folder", with(integrate, "--verifications-owner", own()), "go together"},
		{"integrate, an empty folder without its owner", with(integrate, "--verifications", ""), "go together"},
		{"integrate, an empty folder", with(integrate, "--verifications", "", "--verifications-owner", own()), "--verifications is required"},
		{"integrate, a folder in the state", with(integrate, from(filepath.Dir(w.mirrorPath()))...), "--verifications must not be the state root or inside it"},
		{"integrate, one folder twice", with(integrate, from(w.records)...), "--verifications and --records must be two folders"},
		{"integrate, one folder twice, by a symlink", with(integrate, from(filepath.Join(link, "records"))...), "--verifications and --records must be two folders"},
		{"integrate, an owner of the records", with(integrate, "--records-owner", own()), "not defined: -records-owner"},
	}
	for _, bad := range []string{"", "-1", "+1", "01", "4294967295", "owner"} {
		cases = append(cases,
			usageCase{"review, the number " + quote(bad), with(review, "--records", w.records, "--records-owner", bad), "not the number of an account"},
			usageCase{"integrate, the number " + quote(bad), with(integrate, "--verifications", shared, "--verifications-owner", bad), "not the number of an account"})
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

// TestReviewReadsAnotherRecordsFolder: with --records-owner, review prints what
// it prints for the owner of the same records, with and without a policy, but
// for the heading of the records, which names the account. It refuses the
// folder of any account but the named one, and writes nothing.
func TestReviewReadsAnotherRecordsFolder(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/b.md": "b\n"})
	s.mustOK(s.verifyPolicy())

	readings := map[string]struct {
		read func(extra ...string) (int, string, string)
		want string
	}{
		"review": {func(extra ...string) (int, string, string) {
			return s.sub("review", append([]string{"--role", testRole, "--branch", "feature", "--target", acceptedTopic, "--records", s.records}, extra...)...)
		}, "\n  pass of "},
		"review under the policy": {func(extra ...string) (int, string, string) {
			return s.sub("review", s.policyArgs(append([]string{"--target", acceptedTopic, "--records", s.records}, extra...)...)...)
		}, "\nVerdict: ordinary\n"},
	}
	mine := map[string]string{}
	for name, r := range readings {
		code, out, errb := r.read()
		if code != exitOK || errb != "" || !strings.Contains(out, r.want) {
			t.Fatalf("%s, my own folder: exit %d, want %q\n%s\n%s", name, code, r.want, out, errb)
		}
		if strings.Count(out, "\nVerification of this tip (your records, shown escaped):\n") != 1 {
			t.Fatalf("%s, my own folder, has not one heading of my records:\n%s", name, out)
		}
		mine[name] = strings.Replace(out, "(your records,", "(records of the account "+own()+",", 1)
		if code, out, errb := r.read("--records-owner", own()); code != exitFailed || out != "" || !strings.Contains(errb, "mode 0700, not 2750") {
			t.Errorf("%s, a folder that is not shared: exit %d\n%s\n%s", name, code, out, errb)
		}
	}

	setMode(t, s.records, readersMode)
	before := listed(t, s.records)
	for name, r := range readings {
		code, out, errb := r.read("--records-owner", own())
		if code != exitOK || out != mine[name] || errb != "" {
			t.Errorf("%s with --records-owner: exit %d\n%s\n%s\nwant\n%s", name, code, out, errb, mine[name])
		}
		checkOwnLines(t, name, out)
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

// TestReviewShowsTheNewestThreeRecords: of five runs for one tip, review shows
// the gates of the newest three, newest first, and the number of the others.
// The newest says that it decides, and no other does.
func TestReviewShowsTheNewestThreeRecords(t *testing.T) {
	w, _ := collected(t)
	for i := 1; i <= 5; i++ {
		w.mustOK(w.sub("verify", w.verifyArgs(testRole, "feature", "echo run-"+strconv.Itoa(i))...))
	}
	text := w.review(testRole, "feature", "main", "--records", w.records).text
	pos := func(n int) int { return strings.Index(text, "    gate check: echo run-"+strconv.Itoa(n)+"\n") }
	if !(pos(5) > 0 && pos(5) < pos(4) && pos(4) < pos(3)) || pos(2) >= 0 || pos(1) >= 0 {
		t.Errorf("review does not show run-5, run-4 and run-3 in this order and no other:\n%s", text)
	}
	if got := strings.Count(text, "\n2 earlier records are not shown.\n"); got != 1 {
		t.Errorf("%d lines that say 2 earlier records are not shown:\n%s", got, text)
	}
	if got := strings.Count(text, "the newest, which decides"); got != 1 {
		t.Errorf("%d times the newest, which decides:\n%s", got, text)
	}
	first := strings.Index(text, "\n  pass of ")
	if first < 0 || !strings.Contains(strings.SplitN(text[first+1:], "\n", 2)[0], "the newest, which decides") {
		t.Errorf("the newest record is not the first:\n%s", text)
	}
}
