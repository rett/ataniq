//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The tests of the dev launch build's recent part (managed_recent_linux.go):
// its number, what it changes in the session's configuration, and that the
// rows it keeps are in memory only. That the kept rows change nothing of what
// the screen shows is a test of the pane (TestRecentRingKeepsTheScreen).

// recentPart says p is the recent part.
func recentPart(p managedPart) bool { return p.name == "recent" }

// TestManagedRecentConstant: the part keeps the pane's provisional number of
// rows, and the build's part list has the part.
func TestManagedRecentConstant(t *testing.T) {
	if managedRecentRows != sessionpane.DefaultRecentRows {
		t.Errorf("the part keeps %d rows, the pane's default is %d", managedRecentRows, sessionpane.DefaultRecentRows)
	}
	if !slices.ContainsFunc(managedParts, recentPart) {
		t.Error("the build's part list has no recent part")
	}
}

// recentConfigText describes v, a value of a session's configuration, so that
// the configurations of two starts can be compared: a string without root, the
// start's own folder, a function, a pointer or an interface by whether it is
// set, and everything else by its value.
func recentConfigText(v reflect.Value, root string) string {
	switch v.Kind() {
	case reflect.String:
		return fmt.Sprintf("%q", strings.ReplaceAll(v.String(), root, "ROOT"))
	case reflect.Func, reflect.Pointer, reflect.Interface, reflect.Map, reflect.Chan:
		return fmt.Sprintf("%s set %v", v.Type(), !v.IsNil())
	case reflect.Slice, reflect.Array:
		out := []string{}
		for i := range v.Len() {
			out = append(out, recentConfigText(v.Index(i), root))
		}
		return "[" + strings.Join(out, ", ") + "]"
	case reflect.Struct:
		out := []string{}
		for i := range v.NumField() {
			out = append(out, v.Type().Field(i).Name+": "+recentConfigText(v.Field(i), root))
		}
		return "{" + strings.Join(out, ", ") + "}"
	default:
		return fmt.Sprint(v)
	}
}

// recentStart runs one managed start of the rig to its end with the build's
// parts as they are. It returns the session.Config the start used, each field
// as text, with its rows and size, and the size of the session's pane.
func recentStart(t *testing.T) (fields map[string]string, cfg session.Config, cols, rows int) {
	t.Helper()
	r := captureRig(t, nil)
	r.serving()
	c := r.sessionConfig()
	if c == nil {
		t.Fatal("the start has no session configuration")
	}
	fields = map[string]string{}
	v := reflect.ValueOf(*c)
	for i := range v.NumField() {
		fields[v.Type().Field(i).Name] = recentConfigText(v.Field(i), r.root)
	}
	r.config().Session.Screen(func(p *sessionpane.Pane, _ uint64) { cols, rows = p.Size() })
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	r.slave.Close()
	r.endedWith(exitOK, "", "")
	return fields, *c, cols, rows
}

// TestManagedRecentConfig: with the build's own parts, a managed start's
// session keeps 2000 rows on a terminal of 80 by 24, and every other field of
// its configuration is as it is in a start without the part.
func TestManagedRecentConfig(t *testing.T) {
	var with, without map[string]string
	t.Run("with the part", func(t *testing.T) {
		fields, cfg, cols, rows := recentStart(t)
		with = fields
		if cfg.RecentRows != 2000 {
			t.Errorf("the session keeps %d rows, want 2000", cfg.RecentRows)
		}
		if cfg.Cols != 80 || cfg.Rows != 24 || cols != 80 || rows != 24 {
			t.Errorf("the size is %d by %d and the pane's %d by %d, want 80 by 24", cfg.Cols, cfg.Rows, cols, rows)
		}
	})
	t.Run("without the part", func(t *testing.T) {
		withParts(t, slices.DeleteFunc(slices.Clone(managedParts), recentPart)...)
		fields, cfg, _, _ := recentStart(t)
		without = fields
		if cfg.RecentRows != 0 {
			t.Errorf("without the part the session keeps %d rows", cfg.RecentRows)
		}
	})
	if t.Failed() {
		return
	}
	if len(with) != reflect.TypeFor[session.Config]().NumField() {
		t.Errorf("%d fields were read of the configuration's %d", len(with), reflect.TypeFor[session.Config]().NumField())
	}
	for name, got := range with {
		if want := without[name]; name != "RecentRows" && got != want {
			t.Errorf("the field %s is %s with the part and %s without it", name, got, want)
		}
	}
}

// recentRowText is the text of an encoded row.
func recentRowText(t *testing.T, row []byte) string {
	t.Helper()
	line, err := sessionpane.DecodeRecentRow(row)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range line {
		b.WriteString(c.Content)
	}
	return strings.TrimRight(b.String(), " ")
}

// TestManagedRecentRowsStayInMemory: 200 marked rows scroll off a managed
// lead's screen, and one last screen follows. While the lead runs its pane
// keeps the first of them. After the end no file below the rig's root holds
// that row, as text or as the ring encodes it, in the event log and the final
// record neither, and no line of the holder's journal does. The last screen is
// in the final record, so the search looks where the holder writes what the
// screen showed, and the journal has a line at least.
func TestManagedRecentRowsStayInMemory(t *testing.T) {
	const marked = 200
	mark := func(i int) string { return fmt.Sprintf("marked-row-%03d-of-the-lead", i) }
	const last = "the-last-screen-of-the-lead"
	r := captureRig(t, nil)
	journal := rigJournal(t, r)
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	r.stillServing()

	var out strings.Builder
	for i := range marked {
		out.WriteString(mark(i) + "\r\n")
	}
	for i := range managedRows {
		out.WriteString(fmt.Sprintf("%s-%02d", last, i))
		if i < managedRows-1 {
			out.WriteString("\r\n")
		}
	}
	if _, err := r.slave.Write([]byte(out.String())); err != nil {
		t.Fatal(err)
	}
	sess := r.config().Session
	lastRow := fmt.Sprintf("%s-%02d", last, managedRows-1)
	var recent sessionpane.Recent
	injAwait(t, "the last screen", func() bool {
		shown := false
		sess.Screen(func(p *sessionpane.Pane, _ uint64) {
			shown = strings.Contains(p.TextSnapshot().Text, lastRow)
			recent = p.Recent()
		})
		return shown
	})
	if len(recent.Entries) != marked || recent.Oldest != 0 {
		t.Fatalf("the pane keeps %d entries from row %d, want the %d marked rows from row 0", len(recent.Entries), recent.Oldest, marked)
	}
	first := bytes.Clone(recent.Entries[0].Row)
	if got := recentRowText(t, first); got != mark(0) {
		t.Fatalf("the oldest row kept is %q, want %q", got, mark(0))
	}

	r.slave.Close()
	r.endedWith(exitOK, "", "")

	events, final := false, false
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(p, mark(0)) {
			t.Errorf("the name %s holds the first marked row", p)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(mark(0))) || bytes.Contains(b, first) {
			t.Errorf("the file %s holds the first marked row", p)
		}
		switch p {
		case filepath.Join(r.stateDir, "events.jsonl"):
			events = len(b) > 0
		case filepath.Join(r.stateDir, "final.json"):
			final = bytes.Contains(b, []byte(lastRow))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !events || !final {
		t.Errorf("the search read an event log %v and a final record with the last screen %v, want both", events, final)
	}
	got := journal.text(t)
	if !strings.Contains(got, "ataniq-holder: ") {
		t.Errorf("the holder wrote no line to its journal, so there is nothing to search: %q", got)
	}
	if strings.Contains(got, mark(0)) || strings.Contains(got, string(first)) {
		t.Errorf("the holder's output holds the first marked row: %q", got)
	}
}
