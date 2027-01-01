package main

import (
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// readUnit returns the values of a unit file by SECTION.NAME. No name may be there
// twice.
func readUnit(t *testing.T, name string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../..", unitSource, name))
	if err != nil {
		t.Fatal(err)
	}
	out, section := map[string]string{}, ""
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		if l[0] == '[' {
			section = strings.Trim(l, "[]")
			continue
		}
		key, value, ok := strings.Cut(l, "=")
		if _, twice := out[section+"."+key]; !ok || twice || section == "" {
			t.Errorf("%s: the line %q", name, l)
		}
		out[section+"."+key] = value
	}
	return out
}

// TestUnits holds the units to these lines. A setting that needs a user namespace
// would keep the service from starting on a system that refuses them.
func TestUnits(t *testing.T) {
	const documentation = "file:/" + docDir + "working-alone.md"
	for name, want := range map[string]map[string]string{
		"ataniq-phone.service": {
			"Unit.Description":                "Ataniq: answer your agents on your phone",
			"Unit.Documentation":              documentation,
			"Unit.StartLimitIntervalSec":      "5min",
			"Unit.StartLimitBurst":            "5",
			"Service.Type":                    "exec",
			"Service.ExecStart":               installed(t, "ataniq-phone"),
			"Service.Restart":                 "on-failure",
			"Service.RestartSec":              "5s",
			"Service.TimeoutStopSec":          "30s",
			"Service.UMask":                   "0077",
			"Service.NoNewPrivileges":         "yes",
			"Service.LockPersonality":         "yes",
			"Service.MemoryDenyWriteExecute":  "yes",
			"Service.RestrictAddressFamilies": "AF_UNIX AF_INET AF_INET6",
			"Service.SystemCallArchitectures": "native",
			"Install.WantedBy":                "default.target",
		},
		"ataniq-jobs.service": {
			"Unit.Description":        "Ataniq: start the jobs of your agents that are due",
			"Unit.Documentation":      documentation,
			"Service.Type":            "oneshot",
			"Service.ExecStart":       installed(t, "ataniq") + " run-due",
			"Service.TimeoutStartSec": "300",
		},
		"ataniq-jobs.timer": {
			"Unit.Description":   "Ataniq: look each minute for jobs that are due",
			"Unit.Documentation": documentation,
			"Timer.OnCalendar":   "*-*-* *:*:00",
			"Timer.AccuracySec":  "1s",
			"Install.WantedBy":   "timers.target",
		},
	} {
		if got := readUnit(t, name); !reflect.DeepEqual(got, want) {
			t.Errorf("%s has\n%q\nwant\n%q", name, got, want)
		}
	}
	files, err := os.ReadDir(filepath.Join("../..", unitSource))
	if err != nil || len(files) != len(units) {
		t.Errorf("%d files for %d units of the package, %v", len(files), len(units), err)
	}
}

// installed is where the package puts a program.
func installed(t *testing.T, name string) string {
	t.Helper()
	for _, p := range programs {
		if p.name == name {
			return path.Join("/", p.dir, p.name)
		}
	}
	t.Errorf("the package has no %s", name)
	return ""
}
