package tests

// This file holds the two recorded screens of the run kit's replay to what the
// injection fence takes: the stand-in of pass A replays them in the second
// epoch, and the fence must press Enter on the second one. The screens are read
// with the injection library's own recogniser. Nothing here runs a pass.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"ataniq/internal/inject/screen"
	"ataniq/internal/inject/versions"
)

// replayPlanLine is the line of a dry run that names the two screens.
var replayPlanLine = regexp.MustCompile(`(?m)^\[dry\]   \S+/conf/replay-screens \((\S+) as 1, (\S+) as 2, report\.txt\), recorded from claude (\S+)$`)

// loadReplayScreen reads the recorded screen path.json with path.txt beside it.
func loadReplayScreen(t *testing.T, path string) screen.Snapshot {
	t.Helper()
	raw, err := os.ReadFile(path + ".json")
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Cols, Rows   int
		CursorX      int  `json:"cursor_x"`
		CursorY      int  `json:"cursor_y"`
		CursorHidden bool `json:"cursor_hidden"`
		AltScreen    bool `json:"alt_screen"`
		Title        string
		Faint        []screen.Span
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("%s.json: %v", path, err)
	}
	return screen.Snapshot{Text: string(text), Cols: s.Cols, Rows: s.Rows, CursorX: s.CursorX, CursorY: s.CursorY,
		CursorHidden: s.CursorHidden, AltScreen: s.AltScreen, Title: s.Title, Faint: s.Faint}
}

// checkReplayPair says why the fence would not press Enter on a replay of the
// two screens, on a holder started with the version, the mode and the size: the
// first must be an empty composer in that mode, and the second one marker for a
// pasted text and nothing else. The fence also takes the message alone, but a
// recorded screen cannot hold it: the run writes its date into the message.
func checkReplayPair(version, mode string, cols, rows int, idle, pasted screen.Snapshot) error {
	rec, ok := screen.For("claude", version)
	if !ok {
		return fmt.Errorf("claude %s is not a tested version", version)
	}
	for n, s := range []screen.Snapshot{idle, pasted} {
		if s.Cols != cols || s.Rows != rows {
			return fmt.Errorf("screen %d was recorded at %d by %d, the holder has %d by %d", n+1, s.Cols, s.Rows, cols, rows)
		}
	}
	one, two := rec.Read(idle), rec.Read(pasted)
	switch {
	case !one.Known || !one.ComposerEmpty || !one.CursorInComposer:
		return fmt.Errorf("the first screen is no empty composer: %+v", one)
	case one.Mode != mode:
		return fmt.Errorf("the first screen shows the mode %q, the config expects %q", one.Mode, mode)
	case !two.Known || !two.CursorInComposer:
		return fmt.Errorf("the second screen is no composer: %+v", two)
	case !two.HoldsOnlyMarker():
		return fmt.Errorf("the second screen holds more than one marker alone: %q", two.ComposerText)
	}
	return nil
}

// TestCanaryRunKitReplayScreensAreOnesTheFenceAccepts: the screens the kit
// names in its plan are the ones it copies, they belong to the version, the mode
// and the size its pass A config declares, and the fence accepts them. That the
// accepting-path test of the holder replays the same two is
// TestCanaryRunKitReplayScreensAreTheHoldersAcceptingPathScreens.
func TestCanaryRunKitReplayScreensAreOnesTheFenceAccepts(t *testing.T) {
	e := canaryStubKit(t)
	r := filepath.Join(e.dir, "set-up")
	plan, code := e.run(t, canaryPrepareScript, "", e.prepareArgs(t, r, "--dry")...)
	if code != 0 {
		t.Fatalf("exit status %d:\n%s", code, plan)
	}
	m := replayPlanLine.FindStringSubmatch(plan)
	if m == nil {
		t.Fatalf("the plan does not name the two replay screens and their version:\n%s", plan)
	}
	idleName, pastedName, recorded := m[1], m[2], m[3]

	if out, code := e.run(t, canaryPrepareScript, "", e.prepareArgs(t, r)...); code != 0 {
		t.Fatalf("exit status %d:\n%s", code, out)
	}
	raw, err := os.ReadFile(filepath.Join(r, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Holder struct{ Cols, Rows int }
		Agent  struct {
			RuntimeVersion string `json:"runtime_version"`
			FooterMode     string `json:"footer_mode"`
		}
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("config.json: %v\n%s", err, raw)
	}
	if cfg.Agent.RuntimeVersion != recorded {
		t.Errorf("the config declares version %s, the plan says the screens are of %s", cfg.Agent.RuntimeVersion, recorded)
	}
	if want := fmt.Sprintf("footer_mode %s, screen %d by %d,", cfg.Agent.FooterMode, cfg.Holder.Cols, cfg.Holder.Rows); !strings.Contains(plan, want) {
		t.Errorf("the plan does not say %q, what the config declares:\n%s", want, plan)
	}
	entry, ok := versions.Lookup("claude", cfg.Agent.RuntimeVersion)
	if !ok {
		t.Fatalf("the config declares version %s, which the table does not list", cfg.Agent.RuntimeVersion)
	}
	screens := filepath.Join(r, "conf/replay-screens")
	for n, name := range map[string]string{"1": idleName, "2": pastedName} {
		for _, ext := range []string{".json", ".txt"} {
			got, _ := os.ReadFile(filepath.Join(screens, n+ext))
			want, err := os.ReadFile(filepath.Join(root(t), "internal/inject/screen/testdata", entry.Fixtures, name+ext))
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("%s%s is not a copy of the recorded %s of %s: %v", n, ext, name, entry.Fixtures, err)
			}
		}
	}
	if err := checkReplayPair(cfg.Agent.RuntimeVersion, cfg.Agent.FooterMode, cfg.Holder.Cols, cfg.Holder.Rows,
		loadReplayScreen(t, filepath.Join(screens, "1")), loadReplayScreen(t, filepath.Join(screens, "2"))); err != nil {
		t.Errorf("the second epoch of pass A would not end submitted: %v", err)
	}
	report, err := os.ReadFile(filepath.Join(screens, "report.txt"))
	if want := "state=idle:app=" + entry.App + "\n"; err != nil || string(report) != want {
		t.Errorf("report.txt is %q (%v), want %q", report, err, want)
	}
}

// TestCanaryRunKitReplayCheckRefusesTheOldScreens: the check above refuses the
// three recordings that have text or a second marker beside the marker, the
// kit's former second screen among them, and a screen at another size or mode.
func TestCanaryRunKitReplayCheckRefusesTheOldScreens(t *testing.T) {
	dir := filepath.Join(root(t), "internal/inject/screen/testdata")
	old := func(name string) screen.Snapshot {
		return loadReplayScreen(t, filepath.Join(dir, "claude-2.1.325", name))
	}
	idle := loadReplayScreen(t, filepath.Join(dir, "claude-2.1.351/offline-idle-empty"))
	pasted := loadReplayScreen(t, filepath.Join(dir, "claude-2.1.351/offline-paste-collapsed"))
	if err := checkReplayPair("2.1.351", "acceptEdits", 80, 24, idle, pasted); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string]struct {
		err  error
		want string
	}{
		"footer a":      {checkReplayPair("2.1.325", "manual", 120, 36, old("idle-before-paste"), old("collapsed-paste-footer-a")), "more than one marker alone"},
		"footer b":      {checkReplayPair("2.1.325", "manual", 120, 36, old("idle-before-paste"), old("collapsed-paste-footer-b")), "more than one marker alone"},
		"footer c":      {checkReplayPair("2.1.325", "manual", 120, 36, old("idle-before-paste"), old("collapsed-paste-footer-c")), "more than one marker alone"},
		"another size":  {checkReplayPair("2.1.351", "acceptEdits", 120, 40, idle, pasted), "was recorded at 80 by 24"},
		"another mode":  {checkReplayPair("2.1.351", "manual", 80, 24, idle, pasted), "shows the mode"},
		"no paste":      {checkReplayPair("2.1.351", "acceptEdits", 80, 24, idle, idle), "more than one marker alone"},
		"marker before": {checkReplayPair("2.1.351", "acceptEdits", 80, 24, pasted, pasted), "no empty composer"},
	} {
		if c.err == nil {
			c.err = errors.New("no error")
		}
		if !strings.Contains(c.err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", what, c.err, c.want)
		}
	}
}
