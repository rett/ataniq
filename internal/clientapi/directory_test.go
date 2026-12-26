package clientapi

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestDirectoryRowRemovedJSON(t *testing.T) {
	id := DirectoryTarget{Authority: "ab", ProjectID: "demo", LeadRole: "demo/lead", Generation: 4, BindingID: "bind-demo-1"}
	count, waiting := 0, false
	row := DirectoryRow{DirectoryTarget: id, Target: id.ID(), DisplayName: "Demo", Coordinators: &count, DialogWaiting: &waiting,
		Launch: &DirectoryLaunch{Epoch: 7, Intent: "0123456789abcdef0123456789abcdef"}}
	encode := func(r DirectoryRow) (members map[string]json.RawMessage, back DirectoryRow) {
		t.Helper()
		b, err := json.Marshal(r)
		if err = errors.Join(err, json.Unmarshal(b, &members), json.Unmarshal(b, &back)); err != nil {
			t.Fatal(err)
		}
		return members, back
	}
	plain, back := encode(row)
	if v, there := plain["removed"]; there || back.Removed {
		t.Errorf("a row without the member encodes removed = %s and decodes to %v", v, back.Removed)
	}
	row.Removed = true
	marked, back := encode(row)
	if string(marked["removed"]) != "true" || !reflect.DeepEqual(back, row) {
		t.Errorf("removed = %s, decoded %+v, want %+v", marked["removed"], back, row)
	}
	delete(marked, "removed")
	if !reflect.DeepEqual(marked, plain) {
		t.Errorf("the member changes others:\n with    %s\n without %s", marked, plain)
	}
	if back.Target != id.ID() || back.DirectoryTarget.ID() != id.ID() {
		t.Errorf("the target is %q, want %q", back.Target, id.ID())
	}
}

func TestDirectoryTargetV2Golden(t *testing.T) {
	small := DirectoryTarget{Authority: "ab", ProjectID: "é", LeadRole: ":lead", Generation: 1, BindingID: "b:1"}
	demo := DirectoryTarget{
		Authority: "8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e",
		ProjectID: "demo", LeadRole: "demo/lead", Generation: 4, BindingID: "bind-demo-1",
	}
	intent := "0123456789abcdef0123456789abcdef"

	t.Run("Vectors", func(t *testing.T) {
		for _, c := range []struct {
			target DirectoryTarget
			want   string
		}{
			{small, "lead2/2:ab2:é5::lead1:13:b:1"},
			{demo, "lead2/64:8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e4:demo9:demo/lead1:411:bind-demo-1"},
		} {
			if got := c.target.ID(); got != c.want {
				t.Errorf("ID(%+v) = %q, want %q", c.target, got, c.want)
			}
		}
	})

	t.Run("EveryFieldChangesID", func(t *testing.T) {
		for name, change := range map[string]func(*DirectoryTarget){
			"Authority":  func(v *DirectoryTarget) { v.Authority = "ac" },
			"ProjectID":  func(v *DirectoryTarget) { v.ProjectID = "e" },
			"LeadRole":   func(v *DirectoryTarget) { v.LeadRole = ":leads" },
			"Generation": func(v *DirectoryTarget) { v.Generation++ },
			"BindingID":  func(v *DirectoryTarget) { v.BindingID = "b:2" },
		} {
			v := small
			change(&v)
			if v.ID() == small.ID() {
				t.Errorf("%s: %+v and %+v share the ID %q", name, small, v, v.ID())
			}
		}
	})

	t.Run("LengthPrefixUnambiguous", func(t *testing.T) {
		// Moving a field boundary keeps the concatenation of the bytes; the
		// length prefixes must still tell the targets apart.
		for _, change := range []func(*DirectoryTarget){
			func(v *DirectoryTarget) { v.Authority, v.ProjectID = "a", "bé" },
			func(v *DirectoryTarget) { v.ProjectID, v.LeadRole = "é:", "lead" },
			func(v *DirectoryTarget) { v.LeadRole, v.BindingID = ":lea", "db:1" },
			func(v *DirectoryTarget) { v.Generation, v.BindingID = 13, ":1" },
		} {
			v := small
			change(&v)
			if v.ID() == small.ID() {
				t.Errorf("target collision for %+v and %+v", small, v)
			}
		}
	})

	t.Run("PrefixLead2", func(t *testing.T) {
		for _, v := range []DirectoryTarget{{}, small, demo} {
			if id := v.ID(); !strings.HasPrefix(id, "lead2/") {
				t.Errorf("ID %q does not start with lead2/", id)
			}
		}
		if got := (DirectoryTarget{}).ID(); got != "lead2/0:0:0:1:00:" {
			t.Errorf("empty target = %q", got)
		}
	})

	t.Run("LaunchIDGolden", func(t *testing.T) {
		for _, c := range []struct {
			launch DirectoryLaunch
			want   string
		}{
			{DirectoryLaunch{Epoch: 1, Intent: intent}, "launch/1/0123456789abcdef0123456789abcdef"},
			{DirectoryLaunch{Epoch: 42, Intent: "ffffffffffffffffffffffffffffffff"}, "launch/42/ffffffffffffffffffffffffffffffff"},
			{DirectoryLaunch{Epoch: math.MaxUint64, Intent: intent}, "launch/18446744073709551615/0123456789abcdef0123456789abcdef"},
		} {
			if got := c.launch.ID(); got != c.want {
				t.Errorf("ID(%+v) = %q, want %q", c.launch, got, c.want)
			}
		}
	})

	t.Run("LaunchValid", func(t *testing.T) {
		if !(DirectoryLaunch{Epoch: 1, Intent: intent}).Valid() || !(DirectoryLaunch{Epoch: math.MaxUint64, Intent: intent}).Valid() {
			t.Fatal("a valid launch is refused")
		}
		for name, l := range map[string]DirectoryLaunch{
			"EpochZero":    {Epoch: 0, Intent: intent},
			"IntentEmpty":  {Epoch: 1},
			"IntentShort":  {Epoch: 1, Intent: intent[:31]},
			"IntentLong":   {Epoch: 1, Intent: intent + "0"},
			"IntentUpper":  {Epoch: 1, Intent: strings.ToUpper(intent)},
			"IntentNotHex": {Epoch: 1, Intent: "0123456789abcdef0123456789abcdeg"},
			"IntentSpace":  {Epoch: 1, Intent: "0123456789abcdef 123456789abcdef"},
		} {
			if l.Valid() {
				t.Errorf("%s: %+v is valid", name, l)
			}
		}
	})

	t.Run("LaunchIDDeskGrammar", func(t *testing.T) {
		for _, l := range []DirectoryLaunch{{Epoch: 1, Intent: intent}, {Epoch: math.MaxUint64, Intent: "ffffffffffffffffffffffffffffffff"}} {
			if id := l.ID(); !validLaunchID(id) {
				t.Errorf("launch ID %q is outside the desk grammar", id)
			}
		}
	})

	t.Run("RowJSONGolden", func(t *testing.T) {
		row := DirectoryRow{
			DirectoryTarget: demo, Target: demo.ID(),
			Launch: &DirectoryLaunch{Epoch: 7, Intent: intent},
			Stale:  true, StaleReason: "home-unreachable", DisplayName: "Demo",
		}
		got, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"authority":"8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e",` +
			`"project_id":"demo","lead_role":"demo/lead","generation":4,"binding_id":"bind-demo-1",` +
			`"target":"lead2/64:8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e4:demo9:demo/lead1:411:bind-demo-1",` +
			`"launch":{"epoch":7,"intent":"0123456789abcdef0123456789abcdef"},` +
			`"stale":true,"stale_reason":"home-unreachable",` +
			`"display_name":"Demo","conversation_id":"","conversation_available":false}`
		if string(got) != want {
			t.Fatalf("row JSON\n got %s\nwant %s", got, want)
		}
		for _, gone := range []string{`"launch_epoch"`, `"launched"`, `"home_generation"`, `"revision"`} {
			if strings.Contains(string(got), gone) {
				t.Errorf("row JSON keeps %s", gone)
			}
		}
		var back DirectoryRow
		if err := json.Unmarshal(got, &back); err != nil || back.Launch == nil || *back.Launch != *row.Launch ||
			back.DirectoryTarget != row.DirectoryTarget || back.Target != row.Target || !back.Stale || back.StaleReason != row.StaleReason {
			t.Fatalf("round trip = %+v, %v", back, err)
		}
	})

	t.Run("NeverLaunchedNull", func(t *testing.T) {
		row := DirectoryRow{DirectoryTarget: small, Target: small.ID(), DisplayName: "x"}
		got, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), `"launch":null,`) {
			t.Fatalf("never launched row = %s", got)
		}
		back := DirectoryRow{Launch: &DirectoryLaunch{Epoch: 3, Intent: intent}}
		if err := json.Unmarshal(got, &back); err != nil || back.Launch != nil {
			t.Fatalf("null launch decodes to %+v, %v", back.Launch, err)
		}
	})
}
