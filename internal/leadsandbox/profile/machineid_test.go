package profile

import (
	"strings"
	"testing"
)

// Made-up ids: neither is a host's.
const (
	testHostID  = "00112233445566778899aabbccddeeff"
	otherHostID = "00112233445566778899aabbccddeefe"
)

func leadID(t *testing.T, host, project, role, workspace string) string {
	t.Helper()
	id, err := LeadMachineID([]byte(host), project, role, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The vector was worked out by another program from the rule in words.
func TestLeadMachineIDVector(t *testing.T) {
	const want = "84ad01e043dd496d9dab60a24b2b0019"
	for _, host := range []string{testHostID, testHostID + "\n"} {
		if got := leadID(t, host, "demo", "demo-lead", "/srv/work/demo"); got != want {
			t.Errorf("the id is %q, want %q", got, want)
		}
	}
}

func TestLeadMachineIDDiffers(t *testing.T) {
	seen := map[string]string{testHostID: "the host's"}
	for _, c := range []struct{ name, host, project, role, workspace string }{
		{"the first", testHostID, "demo", "demo-lead", "/srv/work/demo"},
		{"another workspace", testHostID, "demo", "demo-lead", "/srv/work/demo2"},
		{"another role", testHostID, "demo", "demo-lead2", "/srv/work/demo"},
		{"another project", testHostID, "demo2", "demo-lead", "/srv/work/demo"},
		{"another host", otherHostID, "demo", "demo-lead", "/srv/work/demo"},
		{"a moved boundary", testHostID, "demod", "emo-lead", "/srv/work/demo"},
	} {
		id := leadID(t, c.host, c.project, c.role, c.workspace)
		if !ValidLeadMachineID(id) {
			t.Errorf("%s: %q has not the form of a machine id", c.name, id)
		}
		if was, ok := seen[id]; ok {
			t.Errorf("%s has the id of %s", c.name, was)
		}
		seen[id] = c.name
		if again := leadID(t, c.host, c.project, c.role, c.workspace); again != id {
			t.Errorf("%s: a second start has another id", c.name)
		}
	}
}

func TestLeadMachineIDRefusesTheHost(t *testing.T) {
	for name, host := range map[string]string{
		"no content":       "",
		"a newline":        "\n",
		"not set yet":      "uninitialized\n",
		"all zero":         strings.Repeat("0", 32) + "\n",
		"upper case":       strings.ToUpper(testHostID) + "\n",
		"one digit less":   testHostID[1:] + "\n",
		"one digit more":   testHostID + "0\n",
		"two newlines":     testHostID + "\n\n",
		"a blank before":   " " + testHostID,
		"dashes":           "00112233-4455-6677-8899-aabbccddeeff\n",
		"no digit":         strings.Repeat("g", 32) + "\n",
		"a NUL at the end": testHostID + "\x00",
	} {
		id, err := LeadMachineID([]byte(host), "demo", "demo-lead", "/srv/work/demo")
		if err != ErrHostMachineID || id != "" {
			t.Errorf("%s: got %q and the error %v", name, id, err)
		}
	}
	for _, f := range [][3]string{{"", "r", "/w"}, {"p", "", "/w"}, {"p", "r", ""}} {
		if id, err := LeadMachineID([]byte(testHostID), f[0], f[1], f[2]); err == nil || id != "" || strings.Contains(err.Error(), testHostID) {
			t.Errorf("%q: got %q and the error %v", f, id, err)
		}
	}
}

func TestValidLeadMachineID(t *testing.T) {
	good := leadID(t, testHostID, "demo", "demo-lead", "/srv/work/demo")
	for name, s := range map[string]string{
		"a newline":      good + "\n",
		"no version":     good[:12] + "5" + good[13:],
		"no variant":     good[:16] + "7" + good[17:],
		"a host's form":  testHostID,
		"not hex":        "x" + good[1:],
		"a digit more":   good + "0",
		"nothing at all": "",
	} {
		if ValidLeadMachineID(s) {
			t.Errorf("%s: %q passes", name, s)
		}
	}
	if !ValidLeadMachineID(good) {
		t.Errorf("%q does not pass", good)
	}
}
