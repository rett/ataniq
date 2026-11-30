package noaicheck

import "testing"

// A glob matches a name that starts with a '.' only when its pattern starts
// with an explicit '.': the rule of the invoking shell and of systemd's
// glob. An ordinary wildcard, a bracket and a '?' never match such a name.
func TestGlobMatchLeadingDot(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{".*.conf", ".p.conf", true},
		{".p.conf", ".p.conf", true},
		{`\.p.conf`, ".p.conf", true},
		{".*", ".p", true},
		{"*.conf", ".p.conf", false},
		{"*", ".p", false},
		{"?p.conf", ".p.conf", false},
		{"[.]p.conf", ".p.conf", false},
		{"*.conf", "p.conf", true},
		{".*.conf", "p.conf", false},
		{"*.conf", "p.sh", false},
	} {
		if got := globMatch(tc.pattern, tc.name); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

// A profile that sources a glob reads the dot files an explicit dot pattern
// matches, and a provider assignment in one is a finding; the same files are
// not read by an ordinary wildcard, as the shell does not read them.
func TestSourcedGlobAppliesTheLeadingDotRule(t *testing.T) {
	const dotConf = "export OPENAI_API_KEY=x\n"
	for name, tc := range map[string]struct {
		pattern string
		want    []Hit
	}{
		"an explicit dot pattern": {".*.conf", []Hit{{Kind: KindEnv, Path: "/etc/extra.d/.p.conf", Detail: "OPENAI_API_KEY"}}},
		"an ordinary wildcard":    {"*.conf", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/extra.d/.p.conf", dotConf)
			f.file("etc/extra.d/q.conf", "export LANG=C\n")
			f.file("etc/profile.d/x.sh", ". /etc/extra.d/"+tc.pattern+"\n")
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			got := c.Report().Hits
			if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
				t.Errorf("hits %v, want %v", got, tc.want)
			}
		})
	}
}

// An EnvironmentFile= glob follows the same rule.
func TestEnvironmentFileGlobAppliesTheLeadingDotRule(t *testing.T) {
	for name, tc := range map[string]struct {
		pattern string
		want    []Hit
	}{
		"an explicit dot pattern": {".*.env", []Hit{{Kind: KindEnv, Path: "/etc/app.d/.p.env", Detail: "OPENAI_API_KEY"}}},
		"an ordinary wildcard":    {"*.env", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/app.d/.p.env", "OPENAI_API_KEY=x\n")
			f.file("etc/app.d/q.env", "LANG=C\n")
			f.file("etc/systemd/system/app.service", "[Service]\nEnvironmentFile=-/etc/app.d/"+tc.pattern+"\n")
			f.link("etc/systemd/system/multi-user.target.wants/app.service", "../app.service")
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			var got []Hit
			for _, h := range c.Report().Hits {
				if h.Kind == KindEnv {
					got = append(got, h)
				}
			}
			if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
				t.Errorf("hits %v, want %v", got, tc.want)
			}
		})
	}
}
