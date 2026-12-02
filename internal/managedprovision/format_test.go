package managedprovision

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"ataniq/internal/leadrole"
)

// goldenSHA256 pins testdata/inputs.golden: the value the holder sends as
// start.inputs_sha256 and the starter compares.
const goldenSHA256 = "2f416dd3732ac344eccaa8cebaa64842358c85b778219167a3a864a0c43487d7"

const (
	sampleProject, sampleWorkspace = "sample", "/srv/sample/ws"
	sampleProfile                  = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

func sampleAgent() Agent {
	return Agent{Argv: []string{"/ataniq/agent/bin/agent"}, HostPath: "/usr/lib/ataniq-agents/agent-1.2.3/bin/agent",
		SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Env: []string{"SAMPLE_MODE=1"}}
}

// inputsCases are the subtests of TestManagedInputs; each file adds its own.
var inputsCases = map[string]func(*testing.T){}

func TestManagedInputs(t *testing.T) {
	for name, fn := range inputsCases {
		t.Run(name, fn)
	}
}

func golden(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/inputs.golden")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// refused checks that err is want and that its text holds no value of the sample.
func refused(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: err = %v, want %v", what, err, want)
	} else if strings.ContainsAny(err.Error(), "/\"") || strings.Contains(err.Error(), "sample") || strings.Contains(err.Error(), "zzmark") {
		t.Errorf("%s: the error text %q holds a value", what, err)
	}
}

func init() {
	inputsCases["UnknownKeyRefused"] = func(t *testing.T) {
		g := golden(t)
		for name, s := range map[string]string{
			"unknown outer member": strings.Replace(g, `{"version":1,`, `{"zzmark":"zzmark","version":1,`, 1),
			"unknown agent member": strings.Replace(g, `"agent":{`, `"agent":{"zzmark":1,`, 1),
			"repeated member":      strings.Replace(g, `{"version":1,`, `{"version":1,"version":1,`, 1),
			"another case":         strings.Replace(g, `"project":"sample","layout_role"`, `"Project":"sample","layout_role"`, 1),
			"version 2":            strings.Replace(g, `"version":1,"project"`, `"version":2,"project"`, 1),
			"trailing data":        g + "zzmark",
			"a second object":      g + g,
		} {
			_, err := Decode([]byte(s))
			refused(t, name, err, ErrInvalid)
		}
		// Each member missing, and each null (agent's members too).
		var outer, agent map[string]json.RawMessage
		rebuild := func(drop, null string) string {
			if json.Unmarshal([]byte(g), &outer) != nil || json.Unmarshal(outer["agent"], &agent) != nil {
				t.Fatal("the golden is not JSON")
			}
			enc := func(order []string, m map[string]json.RawMessage) string {
				var parts []string
				for _, k := range order {
					if v, ok := m[k]; ok && k != drop {
						if k == null {
							v = json.RawMessage("null")
						}
						parts = append(parts, `"`+k+`":`+string(v))
					}
				}
				return "{" + strings.Join(parts, ",") + "}"
			}
			outer["agent"] = json.RawMessage(enc([]string{"argv", "host_path", "sha256", "env"}, agent))
			return enc([]string{"version", "project", "layout_role", "workspace", "inputs", "agent", "profile_digest"}, outer) + "\n"
		}
		for _, k := range []string{"version", "project", "layout_role", "workspace", "inputs", "agent", "profile_digest", "argv", "host_path", "sha256", "env"} {
			_, err := Decode([]byte(rebuild(k, "")))
			refused(t, "missing "+k, err, ErrInvalid)
			_, err = Decode([]byte(rebuild("", k)))
			refused(t, "null "+k, err, ErrInvalid)
		}
	}
	inputsCases["CoordinatorRoleRefused"] = func(t *testing.T) {
		for _, role := range []string{"coord", "supervisor", "lead2", ""} {
			_, err := Decode([]byte(strings.Replace(golden(t), `"layout_role":"lead"`, `"layout_role":"`+role+`"`, 1)))
			refused(t, "layout_role "+role, err, ErrRole)
		}
		coord, _ := leadrole.Coordinator("p", "f")
		lead, _ := leadrole.Lead("p")
		for name, role := range map[string]leadrole.Role{"supervisor": leadrole.Supervisor(), "coordinator": coord, "zero": {}} {
			if _, err := PathFor("/in", role); !errors.Is(err, ErrRole) {
				t.Errorf("PathFor(%s) err = %v, want ErrRole", name, err)
			}
		}
		if got, err := PathFor("/in", lead); err != nil || got != "/in/p/lead.json" {
			t.Errorf("PathFor(lead) = %q, %v", got, err)
		}
		for _, p := range []string{"/in/p/coord/f.json", "/in/p/x.json"} {
			if _, _, err := ParsePath(p); !errors.Is(err, ErrRole) {
				t.Errorf("ParsePath(%q) err = %v, want ErrRole", p, err)
			}
		}
	}
	inputsCases["InnerInputsKeptAsBytes"] = func(t *testing.T) {
		inner := `{"z":[1,{"b":null,"a":{"c":"x"}}],"version":99,"unknown":true,"a":1.50}`
		raw, _ := Draft(sampleProject, sampleWorkspace, []byte(inner), sampleAgent(), sampleProfile)
		if m, err := Decode(raw); err != nil || string(m.Inputs) != inner {
			t.Errorf("Inputs = %q, %v, want the bytes given", m.Inputs, err)
		}
		g := golden(t)
		i, j := strings.Index(g, `"inputs":`)+len(`"inputs":`), strings.Index(g, `,"agent":`)
		for _, bad := range []string{`[1]`, `"s"`, `5`, `null`, `{"a": 1}`, `{"a":`, ` {"a":1}`, "{\"a\":1}\n"} {
			_, err := Draft(sampleProject, sampleWorkspace, []byte(bad), sampleAgent(), sampleProfile)
			refused(t, "draft with inner "+bad, err, ErrInvalid)
			_, err = Decode([]byte(g[:i] + bad + g[j:]))
			refused(t, "decode with inner "+bad, err, ErrInvalid)
		}
	}
	inputsCases["AgentFormRefused"] = func(t *testing.T) {
		long := func(n int) []string {
			return append([]string{"/a"}, strings.Split(strings.Repeat("x ", n), " ")[:n]...)
		}
		env := func(n int) (l []string) {
			for i := 0; i < n; i++ {
				l = append(l, fmt.Sprintf("E%d=1", i))
			}
			return
		}
		a := func(f func(*Agent)) Agent { x := sampleAgent(); f(&x); return x }
		for name, ag := range map[string]Agent{
			"empty argv":       a(func(x *Agent) { x.Argv = nil }),
			"relative argv[0]": a(func(x *Agent) { x.Argv = []string{"zzmark/agent"} }),
			"65 entries":       a(func(x *Agent) { x.Argv = long(64) }),
			"an empty entry":   a(func(x *Agent) { x.Argv = []string{"/a", ""} }),
			"a quote":          a(func(x *Agent) { x.Argv = []string{"/a", `zzmark"`} }),
			"relative path":    a(func(x *Agent) { x.HostPath = "zzmark/agent" }),
			"sha256 of 63":     a(func(x *Agent) { x.SHA256 = strings.Repeat("a", 63) }),
			"env without =":    a(func(x *Agent) { x.Env = []string{"ZZMARK"} }),
			"lower-case name":  a(func(x *Agent) { x.Env = []string{"zzmark=1"} }),
			"name twice":       a(func(x *Agent) { x.Env = []string{"ZZ=1", "ZZ=zzmark"} }),
			"value with <":     a(func(x *Agent) { x.Env = []string{"ZZ=zzmark<"} }),
			"value with quote": a(func(x *Agent) { x.Env = []string{`ZZ=zzmark"`} }),
			"control byte":     a(func(x *Agent) { x.Env = []string{"ZZ=zzmark\x01"} }),
			"65 variables":     a(func(x *Agent) { x.Env = env(65) }),
		} {
			_, err := Draft(sampleProject, sampleWorkspace, []byte(`{}`), ag, sampleProfile)
			refused(t, name, err, ErrInvalid)
		}
		ok := a(func(x *Agent) { x.Argv = long(63); x.Env = env(64); x.Argv[1] = strings.Repeat("z", 4096) })
		if _, err := Draft(sampleProject, sampleWorkspace, []byte(`{}`), ok, sampleProfile); err != nil {
			t.Errorf("the limits are refused: %v", err)
		}
	}
	inputsCases["PrepareArgvGolden"] = func(t *testing.T) {
		b, _ := os.ReadFile("testdata/prepare-argv.golden")
		lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		if !strings.HasSuffix(string(b), "\n") || strings.ContainsAny(string(b), "\r") || len(lines) != 4 || lines[0] != "@PROBE@" ||
			lines[1] != PrepareFlag || lines[2] != InputsFlag || lines[3] != "@INPUTS@" {
			t.Fatalf("the golden is not the four lines, got %q", lines)
		}
		got, err := PrepareArgv("/opt/sample/probe", "/srv/in/p/lead.json")
		if err != nil || strings.Join(got, "\n") != "/opt/sample/probe\n"+strings.Join(lines[1:3], "\n")+"\n/srv/in/p/lead.json" {
			t.Errorf("PrepareArgv = %q, %v", got, err)
		}
		for _, c := range [][2]string{{"probe", "/in/p/lead.json"}, {"/opt/probe", "p/lead.json"}, {"/opt/probe", "/in/p/other.json"}, {"/opt/probe", "/lead.json"}} {
			if _, err := PrepareArgv(c[0], c[1]); err == nil {
				t.Errorf("PrepareArgv accepted %q", c)
			}
		}
	}
}
