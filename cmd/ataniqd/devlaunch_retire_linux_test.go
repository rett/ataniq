//go:build linux && ataniq_devlaunch

package main

import (
	"strings"
	"testing"

	"ataniq/internal/leaddaemon"
)

func TestDevAdminRetire(t *testing.T) {
	w := admSetup(t)
	w.euid = 1000
	if code, _, _ := w.run(t, "retire", "--project", "sample"); code != leaddaemon.ExitConfig || w.reads != 0 {
		t.Fatal("non-root retire read config")
	}
	w.euid = 0
	for _, args := range [][]string{
		{},
		{"--project", ""},
		{"--project", "a/b"},
		{"--project", "scratch-one"},
		{"--project", "throwaway-one"},
		{"--project", "sample", "--project", "other"},
		{"--project", "sample", "other"},
		{"--project", "sample", "--config", "relative.json"},
		{"--project", "sample", "--force"},
	} {
		code, out, usage := w.run(t, append([]string{"retire"}, args...)...)
		if code != leaddaemon.ExitUsage || out != "" || w.reads != 0 || len(w.dials) != 0 {
			t.Fatalf("accepted %q", args)
		}
		if !strings.HasPrefix(usage, "ataniqd admin: expected retire --project NAME [--config CONFIG]\n") {
			t.Fatalf("%q: the refusal does not name the command: %s", args, usage)
		}
	}
	if !strings.Contains(usageText(), "admin retire --project NAME") {
		t.Fatal("the usage does not name the command")
	}
	for _, c := range []struct {
		res  leaddaemon.AdminRetired
		code int
		out  string
	}{
		{leaddaemon.AdminRetired{Retired: 4, Codes: []string{}, Removed: true}, leaddaemon.ExitOK,
			"sample: retired 4\nsample: removed yes\n"},
		{leaddaemon.AdminRetired{Retired: 1, Left: 1, Codes: []string{"still-open"}}, leaddaemon.ExitFailure,
			"sample: retired 1\nsample: left 1 (still-open)\nsample: removed no\n"},
		{leaddaemon.AdminRetired{Left: 3, Codes: []string{"still-open", "unavailable"}, Removed: true}, leaddaemon.ExitFailure,
			"sample: retired 0\nsample: left 3 (still-open unavailable)\nsample: removed yes\n"},
	} {
		w.daemon.reply[leaddaemon.AdminRetire] = admOK(c.res)
		if code, out, why := w.run(t, "retire", "--project", "sample"); code != c.code || out != c.out || why != "" {
			t.Fatalf("retire %+v: %d %q %q, want %d %q", c.res, code, out, why, c.code, c.out)
		}
	}
	reqs := w.daemon.requests()
	if last := reqs[len(reqs)-1]; last.op != leaddaemon.AdminRetire || string(last.raw[1:]) != `{"project":"sample"}` {
		t.Fatalf("the request is %s %q", last.op, last.raw)
	}
	// A refusal has the word and define's exit code.
	w.daemon.reply[leaddaemon.AdminDefine] = admRefuse("define-refused")
	w.daemon.reply[leaddaemon.AdminRetire] = admRefuse("retire-refused")
	defineCode, _, _ := w.run(t, "define", "--project", "sample")
	code, out, why := w.run(t, "retire", "--project", "sample")
	if code != defineCode || code != exitAdminRefused || out != "" || why != "ataniqd-devlaunch admin retire: refused: retire-refused\n" {
		t.Fatalf("a refusal: %d %q %q, define's %d", code, out, why, defineCode)
	}
}
