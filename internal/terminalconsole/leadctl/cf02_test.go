package leadctl

import "testing"

// managedRow is a directory row of a managed home, as the console's managed
// adapter lists it: no role, no unit, and an offer map that only chooses the
// words of why each control is not offered.
func managedRow(home, key string, reasons map[Control]string) Lead {
	l := Lead{
		HomeID: home, ProjectID: "project-" + key, ID: "lead-" + key, ConversationID: "thread-" + key,
		Key: key, State: "unknown", Epoch: 2, Actions: make(map[Control]Availability),
	}
	for _, k := range capabilityKeys {
		if r, ok := reasons[k.control]; ok {
			l.Actions[k.control] = Availability{Reason: r}
		}
	}
	return l
}

func TestCF02(t *testing.T) {
	// The reason of every control of a directory row comes from what the
	// home's capabilities say, and is drawn in the hint and on the key.
	t.Run("ReasonsFromCapabilities", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			reasons map[Control]string
			want    map[string]string // key -> reason code the row shows
		}{
			{"ViewOnly", map[Control]string{
				{Op: OpStart}: ReasonReadOnlyDesk, {Op: OpStop}: ReasonReadOnlyDesk, {Op: OpInject}: ReasonReadOnlyDesk,
				{Op: OpDefine}: ReasonDefineAtHome, {Op: OpTicket, Writer: true}: ReasonNoManagedWriter,
				{Op: OpTicket}: ReasonReadOnlyDesk,
			}, map[string]string{
				"s": ReasonReadOnlyDesk, "x": ReasonReadOnlyDesk, "m": ReasonReadOnlyDesk,
				"d": ReasonDefineAtHome, "w": ReasonNoManagedWriter, "v": ReasonReadOnlyDesk,
			}},
			{"ControlCanBeAsked", map[Control]string{
				{Op: OpStart}: ReasonNoControlWindow, {Op: OpStop}: ReasonNoControlWindow, {Op: OpInject}: ReasonNoControlWindow,
				{Op: OpTicket}: ReasonViewerUnbuilt,
			}, map[string]string{
				"s": ReasonNoControlWindow, "x": ReasonNoControlWindow, "m": ReasonNoControlWindow,
				"d": ReasonDirectoryRow, "w": ReasonDirectoryRow, "v": ReasonViewerUnbuilt,
			}},
			{"OfferedByTheHome", map[Control]string{
				{Op: OpStart}: ReasonControlUnbuilt, {Op: OpStop}: ReasonControlUnbuilt,
			}, map[string]string{
				"s": ReasonControlUnbuilt, "x": ReasonControlUnbuilt, "m": ReasonDirectoryRow,
				"d": ReasonDirectoryRow, "w": ReasonDirectoryRow, "v": ReasonDirectoryRow,
			}},
			{"NoMapOrUnknownWords", map[Control]string{
				{Op: OpStart}: "a reason the view has no code for",
			}, map[string]string{
				"s": ReasonDirectoryRow, "x": ReasonDirectoryRow, "m": ReasonDirectoryRow,
				"d": ReasonDirectoryRow, "w": ReasonDirectoryRow, "v": ReasonDirectoryRow,
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				b := newBackend(t)
				b.listing.Leads = []Lead{managedRow("home-east", "shared", tc.reasons)}
				r := newRig(t, b, 120, 24)
				r.key("j")
				for _, k := range capabilityKeys {
					r.seen("[" + k.key + "] " + k.label + " (" + reasonText(tc.want[k.key]) + ")")
				}
				for _, k := range capabilityKeys {
					r.key(k.key)
					if got := r.m.note; got != reasonText(tc.want[k.key]) {
						t.Fatalf("%s: note %q, want %q", k.key, got, reasonText(tc.want[k.key]))
					}
				}
				if b.total() != 0 || len(r.actions) != 0 || r.m.FieldOpen() {
					t.Fatalf("a directory row made a call: %+v", b.calls)
				}
			})
		}
	})

	// A directory row is never written to: whatever its map offers, every key
	// of the view makes no call, opens no field and asks for no attach.
	t.Run("ZeroWriterCalls", func(t *testing.T) {
		b := newBackend(t)
		open := managedRow("home-east", "open", nil)
		open.Actions = OfferAll()
		open.Inject, open.Role, open.Defined, open.Provision, open.Unit = true, "scratch-open/lead", true, "done", "unit.service"
		b.listing.Leads = []Lead{open, managedRow("home-west", "open", nil)}
		r := newRig(t, b, 140, 24)
		for i := 0; i < 2; i++ {
			r.key("j")
			for _, key := range []string{"d", "s", "x", "y", "m", "w", "v", "enter", "y"} {
				r.key(key)
				if r.m.FieldOpen() || r.m.confirm != nil {
					t.Fatalf("%s on row %d opened a control", key, i)
				}
			}
			r.typ("hello")
		}
		lists := b.lists
		r.key("r")
		r.m.MarkOffline()
		for _, key := range []string{"d", "s", "x", "m", "w", "v"} {
			r.key(key)
		}
		if b.total() != 0 || len(r.actions) != 0 || b.lists != lists+1 {
			t.Fatalf("calls %+v, actions %+v, lists %d", b.calls, r.actions, b.lists)
		}
	})

	// A listing of directory rows has no limit of running leads to say.
	t.Run("NoRunningLimitLine", func(t *testing.T) {
		b := newBackend(t)
		b.listing.Leads = []Lead{managedRow("home-east", "shared", nil)}
		r := newRig(t, b, 120, 24)
		r.seen("home-east/shared")
		r.notSeen("running of")
		b.listing.MaxRunning, b.listing.Running = 4, 1
		b.listing.Leads = []Lead{aRunning("alpha")}
		r.key("r")
		r.seen("1 running of 4")
	})
}
