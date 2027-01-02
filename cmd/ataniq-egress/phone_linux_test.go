package main

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
	"ataniq/internal/phonectl"
)

// setPhone writes the settings of the phone with this address.
func (u *user) setPhone(t *testing.T, origin string) (folder string) {
	t.Helper()
	places, err := phonectl.FindPlaces(u.getenv)
	if err == nil {
		err = places.Make()
	}
	if err == nil {
		err = phonectl.WriteSettings(places.State, phonectl.Settings{Origin: origin, Port: 18674})
	}
	if err != nil {
		t.Fatal(err)
	}
	return places.State
}

// The web is on and the address is among the websites too. A change of the address
// counts for the agent that runs. A refused host is never looked up, so the test asks
// for no other.
func TestRefusesThePhonesAddress(t *testing.T) {
	u := newUser(t, "demo")
	access := localagent.Access{Web: localagent.WebOn, Sites: []string{"box.example.com"}}
	u.setAccess(t, "demo", access)
	u.setPhone(t, "https://box.example.com")
	r := u.start(t, "demo", access.Digest())
	refused := func(host string) {
		t.Helper()
		if err := socketPolicy(t).CheckProxyAnswer(ask(t, r.socket, string(sandboxnet.ProxyRequest(host+":443"))), 403); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	refused("box.example.com")
	refused("BOX.example.com")
	refused("box.example.com.")
	u.setPhone(t, "https://other.example.com")
	refused("other.example.com")
	log, _ := r.end(t, syscall.SIGTERM)
	for _, host := range []string{"box.example.com", "other.example.com"} {
		if !strings.Contains(log, "refused reason=denied ") || !strings.Contains(log, " host="+host+"\n") {
			t.Errorf("the log does not have %s: %q", host, log)
		}
	}
}

func TestPhoneHost(t *testing.T) {
	u := newUser(t)
	var log []string
	is := phoneHost(u.getenv, func(line string) { log = append(log, line) })
	check := func(when string, host string, want bool) {
		t.Helper()
		if got := is(host); got != want {
			t.Errorf("%s: %s is refused: %v, want %v", when, host, got, want)
		}
	}
	check("not set up", "box.example.com", false)
	check("not set up", "", false)
	folder := u.setPhone(t, "https://box.example.com")
	check("set up", "box.example.com", true)
	check("set up", "example.com", false)
	check("set up", "a.box.example.com", false)
	u.setPhone(t, "https://other.example.com")
	check("changed", "box.example.com", false)
	check("changed", "other.example.com", true)
	if len(log) != 0 {
		t.Errorf("the log has %q", log)
	}
	settings := folder + "/settings.json"
	damage := func() {
		t.Helper()
		if err := os.WriteFile(settings, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	damage()
	check("damaged", "other.example.com", true)
	check("damaged", "other.example.com", true)
	check("damaged", "box.example.com", false)
	check("damaged", "", false)
	if len(log) != 1 || !strings.Contains(log[0], "settings.json") || !strings.Contains(log[0], "still refused") || strings.Contains(log[0], "\n") {
		t.Errorf("the log has %q", log)
	}
	u.setPhone(t, "https://box.example.com")
	check("set up again", "box.example.com", true)
	check("set up again", "other.example.com", false)

	if err := os.Chmod(folder, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, err := phonectl.ReadSettings(folder); err == nil {
		t.Error("settings are read that others can write")
	}
	check("another mode", "box.example.com", true)
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	check("removed", "box.example.com", false)
	damage()
	check("damaged after that", "box.example.com", false)
	check("damaged after that", "box.example.com", false)
	u.setPhone(t, "https://box.example.com")
	check("set up at last", "box.example.com", true)
	check("set up at last", "box.example.com", true)
	damage()
	check("damaged at last", "box.example.com", true)
	// One line for each change of what is so, and none for a second connection.
	want := []string{
		"is still refused: ", "in order again", // damaged, and set up again
		"is still refused: ", "in order again", // another mode, and removed
		"is not known, so it is not refused: ", "in order again",
		"is still refused: ",
	}
	if !slices.EqualFunc(log, want, strings.Contains) {
		t.Errorf("the log has %q, want %q", log, want)
	}
}

// What was never read is not known, and the log says that.
func TestPhoneHostThatWasNeverRead(t *testing.T) {
	u := newUser(t)
	if err := os.WriteFile(u.setPhone(t, "https://box.example.com")+"/settings.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, getenv := range map[string]func(string) string{
		"damaged":   u.getenv,
		"no places": func(string) string { return "" },
	} {
		var log []string
		is := phoneHost(getenv, func(line string) { log = append(log, line) })
		for _, host := range []string{"", "box.example.com"} {
			if is(host) {
				t.Errorf("%s: %q is refused", name, host)
			}
		}
		if len(log) != 1 || !strings.Contains(log[0], "is not known, so it is not refused") {
			t.Errorf("%s: the log has %q", name, log)
		}
	}
}

// A damaged file stops nothing, and is in the log before the agent asks for anything.
func TestServesWithDamagedSettingsOfThePhone(t *testing.T) {
	u := newUser(t, "demo")
	folder := u.setPhone(t, "https://box.example.com")
	if err := os.WriteFile(folder+"/settings.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := u.start(t, "demo", off)
	refuses(t, r.socket)
	refuses(t, r.socket)
	log, status := r.end(t, syscall.SIGTERM)
	lines := strings.Split(log, "\n")
	if n := len(slices.DeleteFunc(lines, func(l string) bool { return !strings.Contains(l, "settings.json") })); n != 1 || status != 0 {
		t.Errorf("status %d, %d lines about the file: %q", status, n, log)
	}
}
