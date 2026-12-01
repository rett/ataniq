package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
)

func init() {
	n4("JournalCheckReadOnly", testJournalCheckReadOnly)
	n4("JournalCheckFindsDigest", testJournalCheckFindsDigest)
}

// runCheck runs journal-check and returns its exit code and what it printed.
func runCheck(args ...string) (code int, out, errout string) {
	var o, e bytes.Buffer
	code = dispatch(context.Background(), append([]string{"journal-check"}, args...), &o, &e)
	return code, o.String(), e.String()
}

// checkJournalFindsStart requires journal-check to find the decision on the
// digest of a start card in the journal of dir.
func checkJournalFindsStart(t *testing.T, dir, sha string) {
	t.Helper()
	code, out, errout := runCheck("--seat-journal", dir, "--card-sha256", sha)
	if code != 0 || !strings.Contains(out, "kind start") || !strings.Contains(out, "decision approve") || !strings.Contains(out, "decision: seq 2 ") {
		t.Errorf("journal-check did not find the start card's decision: %d %q %q", code, out, errout)
	}
}

// checkJournalListsUncertain requires journal-check to list the seq of a
// decision with no outcome.
func checkJournalListsUncertain(t *testing.T, dir string, seq int) {
	t.Helper()
	code, out, errout := runCheck("--seat-journal", dir)
	if code != 0 || !strings.Contains(out, "uncertain: ") || !strings.Contains(out, " "+string(rune('0'+seq))) {
		t.Errorf("journal-check did not list seq %d as uncertain: %d %q %q", seq, code, out, errout)
	}
}

func testJournalCheckReadOnly(t *testing.T) {
	type snap struct {
		data  []byte
		mtime int64
	}
	take := func(dir string) snap {
		fi, err := os.Stat(journalPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		return snap{readJournal(t, dir), fi.ModTime().UnixNano()}
	}
	same := func(name string, before, after snap) {
		t.Helper()
		if !bytes.Equal(before.data, after.data) || before.mtime != after.mtime {
			t.Errorf("%s: journal-check changed the file", name)
		}
	}
	// A good file, while a writer holds the lock: no lock is taken.
	dir := goodFile(t)
	writer := mustOpen(t, dir, journalOptions{})
	before := take(dir)
	code, out, errout := runCheck("--seat-journal", dir)
	if code != 0 || errout != "" {
		t.Errorf("a good file: %d %q", code, errout)
	}
	for _, want := range []string{"records: 4\n", "approve: 1\n", "deny: 0\n", "act: 1\n", "uncertain: none\n", "torn tail: no\n", "chain ok\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("a good file: no %q in %q", want, out)
		}
	}
	same("a good file", before, take(dir))
	// The writer was not disturbed by it.
	mustAppend(t, writer, actEntry("lock", 0))
	writer.Close()
	// A torn tail is reported and not cut.
	f, err := os.OpenFile(journalPath(dir), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"at":"2026-11-28T10:46`)
	f.Close()
	before = take(dir)
	code, out, _ = runCheck("--seat-journal", dir)
	if code != 0 || !strings.Contains(out, "torn tail: yes, 23 bytes\n") || !strings.Contains(out, "chain ok\n") {
		t.Errorf("a torn tail: %d %q", code, out)
	}
	same("a torn tail", before, take(dir))
	// A damaged file is refused and left as it was.
	data := goodFile(t)
	b := readJournal(t, data)
	b[len(b)/3] ^= 0x01
	damaged := writeFile(t, b)
	before = take(damaged)
	code, out, errout = runCheck("--seat-journal", damaged)
	if code != 1 || !strings.Contains(errout, "damaged") || strings.Contains(out, "chain ok") {
		t.Errorf("a damaged file: %d %q %q", code, out, errout)
	}
	if strings.Contains(errout, damaged) {
		t.Error("the damage message holds the path")
	}
	same("a damaged file", before, take(damaged))
	// A missing file, a link and a usage error.
	if code, _, errout := runCheck("--seat-journal", journalDir(t)); code != 1 || strings.Contains(errout, "damaged") {
		t.Errorf("a missing folder: %d %q", code, errout)
	}
	for name, args := range map[string][]string{
		"no folder":        {},
		"a relative path":  {"--seat-journal", "journal"},
		"a stray argument": {"--seat-journal", dir, "more"},
		"an unknown flag":  {"--seat-journal", dir, "--fix"},
	} {
		if code, _, errout := runCheck(args...); code != 2 || !strings.Contains(errout, "Usage: ataniq-seat journal-check") {
			t.Errorf("%s: %d %q", name, code, errout)
		}
	}
}

func testJournalCheckFindsDigest(t *testing.T) {
	g := golden(t, controlcard.KindStart)
	w := golden(t, controlcard.KindWindow)
	dir := journalDir(t)
	j := mustOpen(t, dir, journalOptions{})
	d1 := mustAppend(t, j, decisionEntry(g, "approve"))
	mustAppend(t, j, outcomeEntry(d1))
	d2 := mustAppend(t, j, decisionEntry(g, "deny"))
	mustAppend(t, j, decisionEntry(w, "approve"))
	j.Close()
	code, out, errout := runCheck("--seat-journal", dir, "--card-sha256", g.sha)
	if code != 0 || errout != "" {
		t.Fatalf("a known digest: %d %q", code, errout)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var found []string
	for _, l := range lines {
		if strings.HasPrefix(l, "decision: ") {
			found = append(found, l)
		}
	}
	if len(found) != 2 {
		t.Fatalf("%d decisions printed, want 2: %q", len(found), out)
	}
	short := g.card.Home.Gate[:6] + ".." + g.card.Home.Gate[len(g.card.Home.Gate)-2:]
	for _, want := range []string{"seq 2 ", "gate " + short, "card " + g.card.ID, "kind start", "decision approve", "outcome reported approved", "key " + testKeyID} {
		if !strings.Contains(found[0], want) {
			t.Errorf("the first decision's line lacks %q: %s", want, found[0])
		}
	}
	for _, want := range []string{"seq " + string(rune('0'+d2)) + " ", "decision deny", "outcome none (uncertain)"} {
		if !strings.Contains(found[1], want) {
			t.Errorf("the second decision's line lacks %q: %s", want, found[1])
		}
	}
	if strings.Contains(out, g.card.Home.Gate) {
		t.Error("the gate is printed in full")
	}
	// Neither card bytes nor a whole credential id are printed.
	for _, s := range []string{base64.StdEncoding.EncodeToString(g.bytes)[:40], string(g.bytes[:30]), base64.RawURLEncoding.EncodeToString(testCredential), string(testCredential)} {
		if strings.Contains(out, s) || strings.Contains(errout, s) {
			t.Errorf("the output holds %q", s)
		}
	}
	// The window's digest is its own; an unknown one has no match.
	if code, out, _ := runCheck("--seat-journal", dir, "--card-sha256", w.sha); code != 0 || strings.Count(out, "decision: ") != 1 {
		t.Errorf("another digest: %d %q", code, out)
	}
	if code, out, _ := runCheck("--seat-journal", dir, "--card-sha256", strings.Repeat("0", 64)); code != 1 || !strings.Contains(out, "no decision has that card digest") {
		t.Errorf("an unknown digest: %d %q", code, out)
	}
	for name, sha := range map[string]string{"short": g.sha[:63], "upper-case": strings.ToUpper(g.sha), "not hex": strings.Repeat("g", 64)} {
		if code, _, errout := runCheck("--seat-journal", dir, "--card-sha256", sha); code != 2 || !strings.Contains(errout, "Usage:") {
			t.Errorf("a %s digest: %d %q", name, code, errout)
		}
	}
}
