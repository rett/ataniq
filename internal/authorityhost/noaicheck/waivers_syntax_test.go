package noaicheck

import (
	"slices"
	"strings"
	"testing"
)

// A file is parsed in the syntax of the scan that reads it: a profile the
// startup scan reads as shell words, and the same file named by an
// EnvironmentFile= line as KEY=VALUE lines (systemd ignores the lines it
// cannot read and loads the others). The parse cache and the marks of what
// was read are kept for each syntax, so the key a file holds is found by the
// scan that reads it as environment whichever scan came first.

// heredocKey is a profile in which the shell sees a here-document, and no
// setting, and an environment file in which systemd sees a setting.
const heredocKey = ": <<'E'\nSEAT_API_KEY=sk\nE\n"

// bothOrders runs the check on a fixture made by build in two orders, the
// startup scan first (what the check does) and the scan of the unit files
// first (a unit that reaches the file before the startup scan reads it), and
// returns each report.
func bothOrders(t *testing.T, build func(t *testing.T) *fixture) (startupFirst, envFirst Report) {
	t.Helper()
	c := newWaiverChecker(build(t))
	within(t, func() { startupFirst = c.RunAll(nil) })
	c = newWaiverChecker(build(t))
	within(t, func() {
		s := c.newEnvScan()
		c.scanUnitFiles(s.unit)
		s.drain()
		envFirst = c.RunAll(nil)
	})
	return startupFirst, envFirst
}

func TestEnvFileOfAStartupFileIsReadAsAnEnvironmentFile(t *testing.T) {
	cases := map[string]struct {
		build func(t *testing.T) *fixture
		want  Hit
	}{
		"a user unit names the user's profile": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("home/user/.profile", heredocKey)
				f.file("home/user/.config/systemd/user/sshd.service", "[Service]\nExecStart=/usr/bin/ls\nEnvironmentFile=%h/.profile\n")
				f.link("home/user/.config/systemd/user/default.target.wants/sshd.service", "../sshd.service")
				return f
			},
			Hit{Kind: KindEnv, Path: "/home/user/.profile", Detail: "SEAT_API_KEY"},
		},
		"a system unit names a file a profile links to": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("etc/app/k.env", heredocKey)
				f.link("etc/profile.d/k.sh", "/etc/app/k.env")
				f.file("usr/lib/systemd/system/app.service", "[Service]\nExecStart=/usr/bin/ls\nEnvironmentFile=/etc/app/k.env\n")
				f.link("etc/systemd/system/multi-user.target.wants/app.service", "/usr/lib/systemd/system/app.service")
				f.file("etc/ataniq/units.allow", "")
				return f
			},
			Hit{Kind: KindEnv, Path: "/etc/app/k.env", Detail: "SEAT_API_KEY"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			startupFirst, envFirst := bothOrders(t, tc.build)
			for order, r := range map[string]Report{"startup scan first": startupFirst, "unit scan first": envFirst} {
				if !slices.Contains(r.Hits, tc.want) {
					t.Errorf("%s: no hit %+v in %v", order, tc.want, r.Hits)
				}
				if r.ExitStatus() == 0 {
					t.Errorf("%s: the check passes with a key in the file", order)
				}
				// The shell scan sees no setting in the file.
				for _, h := range r.Hits {
					if h.Kind == KindEnv && strings.HasPrefix(h.Path, "/etc/profile.d/") {
						t.Errorf("%s: the shell scan reported what the environment scan read: %+v", order, h)
					}
				}
			}
			if !slices.Equal(startupFirst.Hits, envFirst.Hits) {
				t.Errorf("the hits depend on the order of the scans:\nstartup first %v\nunit first    %v", startupFirst.Hits, envFirst.Hits)
			}
		})
	}
}

// The marks of what a scan queued from are kept for each syntax too: a file
// read as an environment file first, then as a manager configuration file,
// still has its EnvironmentFile= lines followed.
func TestEnvScanMarksAreKeptForEachSyntax(t *testing.T) {
	for name, order := range map[string][2]envSyntax{
		"environment file first": {syntaxEnvFile, syntaxSystemd},
		"configuration first":    {syntaxSystemd, syntaxEnvFile},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/app/a.conf", "[Manager]\nEnvironmentFile=/etc/app/b.env\n")
			f.file("etc/app/b.env", "SEAT_API_KEY=sk\n")
			c := newWaiverChecker(f)
			s := c.newEnvScan()
			for _, syn := range order {
				s.scan("etc/app/a.conf", syn)
			}
			s.drain()
			// A file read as an environment file has no EnvironmentFile= lines;
			// as a configuration file it has, whichever read came first.
			want := Hit{Kind: KindEnv, Path: "/etc/app/b.env", Detail: "SEAT_API_KEY"}
			if !slices.Contains(c.hits, want) {
				t.Errorf("the file a.conf names was not followed: %v", c.hits)
			}
		})
	}
}

// The startup scan reads a file once for each syntax too: a file that an
// environment.d folder and a profile folder both reach is judged in each.
func TestStartupFileReadInTwoSyntaxes(t *testing.T) {
	const shellKey = "true && export SEAT_API_KEY=sk\n"
	cases := map[string]struct {
		build func(t *testing.T) *fixture
		want  []Hit
		not   []Hit
	}{
		"the profile folder first": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("etc/app/k", heredocKey)
				f.link("etc/profile.d/k.sh", "/etc/app/k")
				f.link("etc/environment.d/k.conf", "/etc/app/k")
				return f
			},
			[]Hit{{Kind: KindEnv, Path: "/etc/environment.d/k.conf", Detail: "SEAT_API_KEY"}},
			[]Hit{{Kind: KindEnv, Path: "/etc/profile.d/k.sh", Detail: "SEAT_API_KEY"}},
		},
		"the environment file first": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("etc/app/k", shellKey)
				mustRemoveAll(f, "etc/environment")
				f.link("etc/environment", "/etc/app/k")
				f.link("etc/profile", "/etc/app/k")
				return f
			},
			[]Hit{{Kind: KindEnv, Path: "/etc/profile", Detail: "SEAT_API_KEY"}},
			nil,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newWaiverChecker(tc.build(t)).RunAll(nil)
			for _, h := range tc.want {
				if !slices.Contains(r.Hits, h) {
					t.Errorf("no hit %+v in %v", h, r.Hits)
				}
			}
			for _, h := range tc.not {
				if slices.Contains(r.Hits, h) {
					t.Errorf("hit %+v in %v", h, r.Hits)
				}
			}
		})
	}
}

// The same name read in two syntaxes, the shell read second: an environment
// file that a profile sources holds one variable as an environment file (the
// line is A=1 and the rest is a word the environment file keeps whole) and
// the key as shell words. The scan of the profile is a parse of its own, so
// its mark and its cache entry are not the environment file's.
func TestStartupFileReadAsEnvironmentThenAsShell(t *testing.T) {
	f := cleanFixture(t)
	f.file("home/user/.profile", ". ~/.config/environment.d/k.conf\n")
	f.file("home/user/.config/environment.d/k.conf", "A=1 SEAT_API_KEY=2\n")
	r := newWaiverChecker(f).RunAll(nil)
	want := Hit{Kind: KindEnv, Path: "/home/user/.config/environment.d/k.conf", Detail: "SEAT_API_KEY"}
	if !slices.Contains(r.Hits, want) {
		t.Errorf("no hit %+v in %v", want, r.Hits)
	}
	if r.ExitStatus() != 1 {
		t.Errorf("exit %d, want 1", r.ExitStatus())
	}
}

// parseKey is the key of both scans' parses: two syntaxes for one path are
// two keys, a shell file in two dialects is two keys, and one syntax and
// dialect for one path is one.
func TestParseKeyIsPerSyntaxAndDialect(t *testing.T) {
	const p = "etc/app/k"
	if parseKey(syntaxEnvFile, false, p) != parseKey(syntaxEnvFile, false, p) {
		t.Error("one syntax and one path gave two keys")
	}
	if parseKey(syntaxEnvFile, false, p) == parseKey(syntaxShell, false, p) {
		t.Error("two syntaxes for one path gave one key")
	}
	if parseKey(syntaxEnvFile, false, p) == parseKey(syntaxEnvFile, false, p+"x") {
		t.Error("two paths in one syntax gave one key")
	}
	if parseKey(syntaxShell, false, p) == parseKey(syntaxShell, true, p) {
		t.Error("a shell file read as POSIX and as fish gave one key")
	}
	if parseKey(syntaxEnvFile, false, p) != parseKey(syntaxEnvFile, true, p) {
		t.Error("the dialect made two keys for a file that is not a shell file's")
	}
}

// The dialect of a shell file is the invoking shell's: it is carried from the
// startup entry through the files it sources, whatever their names, and it is
// part of the key of a parse and of the files the scan has done. A fish
// config that links to, or sources, a file without the .fish suffix is read
// as fish (set -x sets a variable there), and a file two shells both reach is
// read once in each.
func TestFishDialectIsCarriedFromTheStartupEntry(t *testing.T) {
	const fishKey = "set -x OPENAI_API_KEY sk\n"
	want := func(file string) Hit { return Hit{Kind: KindEnv, Path: file, Detail: "OPENAI_API_KEY"} }
	cases := map[string]struct {
		build func(t *testing.T) *fixture
		want  []Hit
		not   []Hit
	}{
		"a fish config that links to a file without a suffix": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("home/user/fishenv", fishKey)
				f.link("home/user/.config/fish/config.fish", "/home/user/fishenv")
				return f
			},
			[]Hit{want("/home/user/.config/fish/config.fish")}, nil,
		},
		"a fish config that sources a file without a suffix": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("home/user/.config/fish/config.fish", "source ~/fishenv\n")
				f.file("home/user/fishenv", fishKey)
				return f
			},
			[]Hit{want("/home/user/fishenv")}, nil,
		},
		"a file that a fish conf.d file sources, and that sources another": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("home/user/.config/fish/conf.d/a.fish", "source ~/one\n")
				f.file("home/user/one", "source ~/two\n")
				f.file("home/user/two", fishKey)
				return f
			},
			[]Hit{want("/home/user/two")}, nil,
		},
		"a file two shells reach, bash first": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("home/user/.bashrc", ". ~/shared\n")
				f.file("home/user/.config/fish/config.fish", "source ~/shared\n")
				f.file("home/user/shared", fishKey)
				return f
			},
			[]Hit{want("/home/user/shared")}, nil,
		},
		"a file only bash reaches is not read as fish": {
			func(t *testing.T) *fixture {
				f := cleanFixture(t)
				f.file("home/user/.bashrc", ". ~/shared.fish\n")
				f.file("home/user/shared.fish", fishKey)
				return f
			},
			nil, []Hit{want("/home/user/shared.fish")},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newWaiverChecker(tc.build(t)).RunAll(nil)
			for _, h := range tc.want {
				if !slices.Contains(r.Hits, h) {
					t.Errorf("no hit %+v in %v", h, r.Hits)
				}
			}
			for _, h := range tc.not {
				if slices.Contains(r.Hits, h) {
					t.Errorf("hit %+v in %v", h, r.Hits)
				}
			}
			if len(tc.want) > 0 && r.ExitStatus() != ExitAIFinding {
				t.Errorf("exit %d", r.ExitStatus())
			}
		})
	}
}

// A unit file read through the link that enables it is reached through a
// link: a line for it is refused, as for any file reached so.
func TestWaiverRefusedForAUnitFileReachedThroughItsEnablingLink(t *testing.T) {
	const unit = "[Service]\nEnvironmentFile=%z/x\n"
	f := cleanFixture(t)
	f.file("usr/lib/systemd/system/app.service", unit)
	f.link("etc/systemd/system/multi-user.target.wants/app.service", "/usr/lib/systemd/system/app.service")
	f.file(WaiverFolder+"/"+WaiverName, "env-syntax /usr/lib/systemd/system/app.service "+sum(unit)+"\n")
	r := newWaiverChecker(f).RunAll(nil)
	hit := Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/usr/lib/systemd/system/app.service"}
	if !slices.Contains(r.Hits, hit) {
		t.Fatalf("no hit: %v", r.Hits)
	}
	if got := r.ClassOf(hit); got != ClassFinding || !contains(r.Notes, refusal(WhyLink, "/usr/lib/systemd/system/app.service")) {
		t.Errorf("class %q, notes %v", got, r.Notes)
	}
}
