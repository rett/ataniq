package leaddaemon

import (
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// These tests build homeclient.View values by hand: there is no client, no
// home and no dial.

const hdvAuthority = "5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e5a1e"

// hdvBinding is the ledger row's holder of project, as the home encodes it.
func hdvBinding(project string) assignment.Binding {
	return assignment.Binding{Authority: hdvAuthority, Conversation: "conv-" + project, ID: "bind-" + project,
		Incarnation: dv2Incarnation, Kind: "managed", Store: launchrec.DaemonStore}
}

// hdvEncode is the canonical encoding of v.
func hdvEncode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := frame.Marshal(v, frame.MaxFrame)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// hdvRow is the snapshot row of project's lead.
func hdvRow(t *testing.T, project string) homegate.SnapshotRow {
	t.Helper()
	head := dv2Head(hdvAuthority, project, 2, "bind-"+project)
	return homegate.SnapshotRow{Head: hdvEncode(t, head), Holder: hdvEncode(t, hdvBinding(project)),
		PublicDigest: strings.Repeat("d", 64)}
}

// hdvView is a fresh view whose snapshot holds rows.
func hdvView(rows ...homegate.SnapshotRow) homeclient.View {
	return homeclient.View{Snapshot: &homegate.SnapshotBody{Rows: rows}}
}

// hdvRead reads the port over a view.
func hdvRead(v homeclient.View) DirectorySnapshot {
	return HomeDirectorySnapshots{View: func() homeclient.View { return v }}.DirectorySnapshot()
}

// hdvFallback fails the test unless s is the malformed fallback.
func hdvFallback(t *testing.T, s DirectorySnapshot) {
	t.Helper()
	if s.Present || len(s.Rows) != 0 || !s.Stale || s.Reason != "snapshot-malformed" {
		t.Fatalf("snapshot = %+v, want the malformed fallback", s)
	}
}

func TestDirectoryHomeView(t *testing.T) {
	t.Run("DecodesRowsAndHolders", func(t *testing.T) {
		v := hdvView(hdvRow(t, "alpha"), hdvRow(t, "beta"))
		// The view's launches and latest launches are not read.
		v.Launches = []homeclient.Launch{{Role: "alpha/lead", LaunchID: assignment.LaunchID{Epoch: 99, Intent: strings.Repeat("f", 32)}}}
		v.Snapshot.LatestLaunch = map[string]homegate.Raw{"alpha/lead": []byte(`{"not":"read"}`)}
		s := hdvRead(v)
		if !s.Present || s.Stale || s.Reason != "" || len(s.Rows) != 2 {
			t.Fatalf("snapshot = %+v", s)
		}
		for i, project := range []string{"alpha", "beta"} {
			want := DirectoryLedgerRow{
				Head:   dv2Head(hdvAuthority, project, 2, "bind-"+project),
				Holder: launchrec.Holder{Authority: hdvAuthority, BindingID: "bind-" + project, Incarnation: dv2Incarnation, Store: launchrec.DaemonStore},
			}
			if s.Rows[i] != want {
				t.Fatalf("row %d = %+v, want %+v", i, s.Rows[i], want)
			}
		}
		// The directory shows the decoded rows, fresh, with the registry's
		// launch and not the view's.
		h, f := newDirectoryFixtureAt(t, hdvAuthority)
		f.snap = s
		rows := openDirectoryStream(t, h).list(t)
		if len(rows) != 2 {
			t.Fatalf("rows = %+v", rows)
		}
		for _, row := range rows {
			if row.Stale || row.Launch == nil || row.Launch.Epoch != 7 || row.BindingID != "bind-"+row.ProjectID {
				t.Fatalf("row = %+v", row)
			}
		}
	})

	t.Run("NilSnapshotAbsent", func(t *testing.T) {
		s := hdvRead(homeclient.View{Stale: true, Reason: homeclient.ReasonUnreachable})
		if s.Present || len(s.Rows) != 0 || !s.Stale || s.Reason != homeclient.ReasonUnreachable {
			t.Fatalf("snapshot = %+v", s)
		}
		// A port with no view reads as no snapshot.
		if s := (HomeDirectorySnapshots{}).DirectorySnapshot(); s.Present || !s.Stale || s.Reason != "no-snapshot" {
			t.Fatalf("no view = %+v", s)
		}
	})

	t.Run("StaleAndReasonCopied", func(t *testing.T) {
		for _, c := range []struct {
			stale  bool
			reason string
		}{{true, homeclient.ReasonWitnessStale}, {true, homeclient.ReasonServeCheck}, {false, ""}} {
			v := hdvView(hdvRow(t, "alpha"))
			v.Stale, v.Reason = c.stale, c.reason
			s := hdvRead(v)
			if !s.Present || len(s.Rows) != 1 || s.Stale != c.stale || s.Reason != c.reason {
				t.Fatalf("view %+v: snapshot %+v", c, s)
			}
		}
		// Without a snapshot, as well.
		s := hdvRead(homeclient.View{Stale: true, Reason: homeclient.ReasonRegistryBehind})
		if s.Present || !s.Stale || s.Reason != homeclient.ReasonRegistryBehind {
			t.Fatalf("absent snapshot = %+v", s)
		}
	})

	t.Run("MalformedHeadFallsBack", func(t *testing.T) {
		for name, head := range map[string]string{
			"NotJSON":       `{"binding_id":`,
			"UnknownMember": `{"binding_id":"b","extra":1,"generation":"2","key":{"home":"h","project":"p","role":"lead"},"phase":"confirmed","revision":"3","transfer_id":""}`,
			"NumberNotText": `{"binding_id":"b","generation":2,"key":{"home":"h","project":"p","role":"lead"},"phase":"confirmed","revision":"3","transfer_id":""}`,
			"Oversized":     `{"binding_id":"` + strings.Repeat("b", 5000) + `","generation":"2","key":{"home":"h","project":"p","role":"lead"},"phase":"confirmed","revision":"3","transfer_id":""}`,
		} {
			r := hdvRow(t, "beta")
			r.Head = []byte(head)
			v := hdvView(hdvRow(t, "alpha"), r)
			v.Stale, v.Reason = true, homeclient.ReasonWitnessStale
			t.Run(name, func(t *testing.T) { hdvFallback(t, hdvRead(v)) })
		}
	})

	t.Run("MalformedHolderFallsBack", func(t *testing.T) {
		for name, holder := range map[string]string{
			"NotJSON":       `[`,
			"WrongShape":    `{"authority":"` + hdvAuthority + `","binding_id":"bind-beta","incarnation":"` + dv2Incarnation + `","store":"ataniqd"}`,
			"UnknownMember": `{"authority":"a","conversation":"c","extra":true,"id":"i","incarnation":"n","kind":"managed","launch_intent":"","role_epoch":"0","store":"ataniqd"}`,
			"Empty":         ``,
		} {
			r := hdvRow(t, "beta")
			r.Holder = []byte(holder)
			t.Run(name, func(t *testing.T) { hdvFallback(t, hdvRead(hdvView(hdvRow(t, "alpha"), r))) })
		}
	})

	t.Run("NonCanonicalFallsBack", func(t *testing.T) {
		head := dv2Head(hdvAuthority, "beta", 2, "bind-beta")
		canon := string(hdvEncode(t, head))
		for name, change := range map[string]func(*homegate.SnapshotRow){
			"HeadSpaced": func(r *homegate.SnapshotRow) { r.Head = []byte(strings.Replace(canon, ":", ": ", 1)) },
			"HeadReordered": func(r *homegate.SnapshotRow) {
				r.Head = []byte(`{"generation":"2",` + strings.Replace(canon[1:], `"generation":"2",`, "", 1))
			},
			"HeadNewline":  func(r *homegate.SnapshotRow) { r.Head = []byte(canon + "\n") },
			"HolderSpaced": func(r *homegate.SnapshotRow) { r.Holder = []byte(" " + string(r.Holder)) },
			"HeadLeadingZero": func(r *homegate.SnapshotRow) {
				r.Head = []byte(strings.Replace(canon, `"generation":"2"`, `"generation":"02"`, 1))
			},
		} {
			r := hdvRow(t, "beta")
			change(&r)
			t.Run(name, func(t *testing.T) { hdvFallback(t, hdvRead(hdvView(hdvRow(t, "alpha"), r))) })
		}
	})

	t.Run("DuplicateKeyFallsBack", func(t *testing.T) {
		// Two rows with one key, even with other heads, are no usable
		// snapshot.
		other := hdvRow(t, "alpha")
		other.Head = hdvEncode(t, dv2Head(hdvAuthority, "alpha", 3, "bind-alpha-3"))
		s := hdvRead(hdvView(hdvRow(t, "alpha"), hdvRow(t, "beta"), other))
		hdvFallback(t, s)
		// The directory then shows the registry's rows, stale with the
		// reason: the brake's target stays visible.
		h, f := newDirectoryFixtureAt(t, hdvAuthority)
		f.snap = s
		rows := openDirectoryStream(t, h).list(t)
		if len(rows) != 2 {
			t.Fatalf("rows = %+v", rows)
		}
		for _, row := range rows {
			if !row.Stale || row.StaleReason != "snapshot-malformed" || row.Generation != 2 {
				t.Fatalf("row = %+v", row)
			}
		}
	})
}
