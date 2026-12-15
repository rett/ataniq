//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/managedprovision"
)

// Use the production file and stamp readers with a private ownership root.
func provisionSample(t *testing.T, x *mrRun) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../qualification/devlaunch/agent-kit-self-test/golden/lead.json")
	if err != nil {
		t.Fatal(err)
	}
	rule := managedprovision.Rule{Root: t.TempDir(), Owner: uint32(os.Getuid())}
	x.cfg.inputsRule = &rule
	x.cfg.SandboxInputs = hostlayout.Current().SandboxInputs
	provisionDefineProject(t, x, "sample", raw)
	return raw
}

func provisionDefineProject(t *testing.T, x *mrRun, project string, raw []byte) {
	t.Helper()
	dir := filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, project)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lead.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lead.provisioned"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func defineSample(t *testing.T, m *managedDaemon, want string) {
	t.Helper()
	var res AdminDefined
	if err := adCall(t, m.admin, AdminDefine, AdminDefineParams{"sample"}, &res); err != nil || res.Outcome != want {
		t.Fatalf("define sample: %q %v, want %q", res.Outcome, err, want)
	}
}

func TestManagedDefine(t *testing.T) {
	setup := func(t *testing.T) (*mrRun, *managedDaemon) {
		t.Helper()
		r := newMRRig(t)
		x := newMRRun(t, r)
		provisionSample(t, x)
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
		w := &mrWitness{}
		w.sess.SessionKeyID, w.sess.Fence = x.home.session()
		x.cfg.Home.Witness = w
		m := composeDeskFixture(t, x)
		return x, m
	}
	checkHome := func(t *testing.T, m *managedDaemon) {
		t.Helper()
		if err := m.home.LaunchCheck(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func(t *testing.T, x *mrRun, m *managedDaemon, project, code string) {
		t.Helper()
		before := x.log.String()
		err := adCall(t, m.admin, AdminDefine, AdminDefineParams{project}, &AdminDefined{})
		log := strings.TrimPrefix(x.log.String(), before)
		if adWord(err) != "define-refused" || strings.Count(log, "\n") != 1 || !strings.HasSuffix(log, "managed define: refused "+code+"\n") {
			t.Fatalf("define: %v, journal %q", err, log)
		}
	}
	journal := func(t *testing.T, r *mrRig) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(r.regDir(), leadregistry.FileName))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Run("DefinesHeldRow", func(t *testing.T) {
		x, m := setup(t)
		refuse(t, x, m, "sample", "registry-behind")
		checkHome(t, m)
		var results [2]AdminDefined
		var errs [2]error
		done := make(chan int, 2)
		for i := range results {
			go func() { errs[i] = adCall(t, m.admin, AdminDefine, AdminDefineParams{"sample"}, &results[i]); done <- i }()
		}
		<-done
		<-done
		if errs[0] != nil || errs[1] != nil || results[0] == results[1] {
			t.Fatalf("concurrent defines: %v %v", results, errs)
		}
		rows := m.rowsOf(x.r.owner())
		if len(rows) != 1 || rows[0].Launch != nil || rows[0].Target != string(x.r.target("sample")) || rows[0].Stale {
			t.Fatalf("directory: %+v", rows)
		}
		entry, err := m.reg.Get(mrRole(t, "sample"))
		if err != nil || entry.Assignment == nil || entry.Assignment.Head != x.r.head("sample") || entry.Assignment.Ledger.LedgerID != mrLedger || entry.Assignment.Ledger.Sequence != 5 || entry.Assignment.Ledger.Digest != mrHex("9a8b7c6d") || entry.Assignment.PublicDigest != x.home.rows[0].PublicDigest {
			t.Fatalf("defined entry: %+v %v", entry, err)
		}
		wantProfile := leadregistry.Requested{
			Provider: leadregistry.ProviderClaude, Version: "standin", Model: "standin",
			Effort: "none", PermissionMode: "none", AccessMode: "workspace",
		}
		if entry.Requested != wantProfile {
			t.Fatalf("registered profile = %+v, want %+v", entry.Requested, wantProfile)
		}
		before := journal(t, x.r)
		if bytes.Count(before, []byte(`"kind":"define"`)) != 1 {
			t.Fatal("expected exactly one define in journal")
		}
		defineSample(t, m, "unchanged")
		if !bytes.Equal(before, journal(t, x.r)) {
			t.Fatal("an identical definition wrote to the journal")
		}
		x.home.mu.Lock()
		x.home.ledger = &homegate.LedgerHead{Sequence: 6, Digest: mrHex("ba")}
		x.home.mu.Unlock()
		defineSample(t, m, "unchanged")
		advance := bytes.TrimPrefix(journal(t, x.r), before)
		if bytes.Count(advance, []byte{'\n'}) != 1 || !bytes.Contains(advance, []byte(`"kind":"ledger-checkpoint"`)) {
			t.Fatalf("ledger-only movement: %s", advance)
		}
		head := x.r.head("sample")
		head.Revision++
		x.home.rows[0].Head, _ = frame.Marshal(head, frame.MaxFrame)
		x.home.rows[0].PublicDigest = mrHex("c1")
		refuse(t, x, m, "sample", "stale-ledger")
		x.home.ledger = &homegate.LedgerHead{Sequence: 7, Digest: mrHex("cd")}
		defineSample(t, m, "updated")
		if bytes.Count(journal(t, x.r), []byte(`"kind":"define"`)) != 2 {
			t.Fatal("expected one update")
		}
	})
	t.Run("CheckpointAcrossRolesAndRestart", func(t *testing.T) {
		x, m := setup(t)
		raw, err := os.ReadFile(filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, "sample", "lead.json"))
		if err != nil {
			t.Fatal(err)
		}
		provisionDefineProject(t, x, "other", bytes.ReplaceAll(raw, []byte("sample"), []byte("other")))
		other := mrRow(t, x.r, "other")
		x.home.rows = append(x.home.rows, other)
		checkHome(t, m)
		defineSample(t, m, "defined")
		next := homegate.LedgerHead{Sequence: 6, Digest: mrHex("ba")}
		x.home.ledger = &next
		defineSample(t, m, "unchanged")
		before := journal(t, x.r)
		m.home.Close()
		m.reg.Close()
		m.closeStores()
		m = composeDeskFixture(t, x)
		checkHome(t, m)

		x.home.ledger = nil // fixture checkpoint 5
		refuse(t, x, m, "sample", "stale-ledger")
		refuse(t, x, m, "other", "stale-ledger")
		x.home.ledger = &homegate.LedgerHead{Sequence: 6, Digest: mrHex("cf")}
		refuse(t, x, m, "other", "stale-ledger")
		x.home.ledger = &next
		otherHead := x.r.head("other")
		otherHead.Revision++
		x.home.rows[1].Head, _ = frame.Marshal(otherHead, frame.MaxFrame)
		refuse(t, x, m, "other", "stale-ledger")
		if !bytes.Equal(before, journal(t, x.r)) {
			t.Fatal("refused checkpoint changed the journal")
		}
		// At the identical checkpoint a different project may still be
		// defined for the first time, even if the home reorders the rows.
		x.home.rows[1], x.home.rows[0] = x.home.rows[0], other
		var res AdminDefined
		if err := adCall(t, m.admin, AdminDefine, AdminDefineParams{"other"}, &res); err != nil || res.Outcome != "defined" {
			t.Fatalf("first definition of other: %q %v", res.Outcome, err)
		}
	})
	t.Run("ReassignedAfterLaunchCheck", func(t *testing.T) {
		x, m := setup(t)
		checkHome(t, m)
		x.home.mu.Lock()
		x.home.rows = nil
		x.home.mu.Unlock()
		refuse(t, x, m, "sample", "key-refused")
		if bytes.Contains(journal(t, x.r), []byte(`"kind":"define"`)) {
			t.Fatal("reassigned row was defined")
		}
	})
	for name, mutate := range map[string]func(*assignment.Head, *assignment.Binding){
		"WrongProject":      func(h *assignment.Head, b *assignment.Binding) { h.Key.Project = "other" },
		"Coordinator":       func(h *assignment.Head, b *assignment.Binding) { h.Key.Role = "coordinator" },
		"OtherHome":         func(h *assignment.Head, b *assignment.Binding) { h.Key.Home = "other" },
		"WrongConversation": func(h *assignment.Head, b *assignment.Binding) { b.Conversation = "managed/other" },
		"WrongIncarnation":  func(h *assignment.Head, b *assignment.Binding) { b.Incarnation = "other" },
		"WrongStore":        func(h *assignment.Head, b *assignment.Binding) { b.Store = "other" },
		"WrongAuthority":    func(h *assignment.Head, b *assignment.Binding) { b.Authority = "other" },
		"WrongKind":         func(h *assignment.Head, b *assignment.Binding) { b.Kind = "legacy" },
		"LaunchMembers":     func(h *assignment.Head, b *assignment.Binding) { b.RoleEpoch = 1; b.LaunchIntent = "launch" },
		"BindingMismatch":   func(h *assignment.Head, b *assignment.Binding) { b.ID = "other" },
		"NoRevision":        func(h *assignment.Head, b *assignment.Binding) { h.Revision = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			x, m := setup(t)
			row := &x.home.rows[0]
			var h assignment.Head
			var b assignment.Binding
			if err := json.Unmarshal(row.Head, &h); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(row.Holder, &b); err != nil {
				t.Fatal(err)
			}
			mutate(&h, &b)
			row.Head, _ = frame.Marshal(h, frame.MaxFrame)
			row.Holder, _ = frame.Marshal(b, frame.MaxFrame)
			checkHome(t, m)
			code := "holder-refused"
			if h.Key != x.r.key("sample") {
				code = "key-refused"
			} else if h.Revision == 0 {
				code = "head-refused"
			}
			refuse(t, x, m, "sample", code)
			if bytes.Contains(journal(t, x.r), []byte(`"kind":"define"`)) {
				t.Fatal("refusal wrote a define")
			}
		})
	}
	t.Run("Provisioning", func(t *testing.T) {
		x, m := setup(t)
		checkHome(t, m)
		refuse(t, x, m, "/secret/name", "key-refused")
		path := filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, "sample")
		if err := os.Remove(filepath.Join(path, "lead.provisioned")); err != nil {
			t.Fatal(err)
		}
		refuse(t, x, m, "sample", "stamp-absent")
		if err := os.Remove(filepath.Join(path, "lead.json")); err != nil {
			t.Fatal(err)
		}
		refuse(t, x, m, "sample", "inputs-rule")
		if bytes.Contains(journal(t, x.r), []byte(`"kind":"define"`)) {
			t.Fatal("missing provisioning wrote a define")
		}
	})
	t.Run("StaleWitness", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		provisionSample(t, x)
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
		m := composeDeskFixture(t, x)
		_ = m.home.LaunchCheck(context.Background())
		refuse(t, x, m, "sample", "witness-stale")
	})
	for _, member := range []string{`"future":true,`, `"pack":{"name":"other","manifest_digest":"` + mrHex("af") + `"},`} {
		t.Run("PreserveProfile", func(t *testing.T) {
			r := newMRRig(t)
			r.define("sample")
			r.reg.Close()
			path := filepath.Join(r.regDir(), leadregistry.FileName)
			data := journal(t, r)
			lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
			if len(lines) != 2 {
				t.Fatal("expected header and define")
			}
			var header struct{ Hash string }
			if err := json.Unmarshal(lines[0], &header); err != nil {
				t.Fatal(err)
			}
			prev, err := hex.DecodeString(header.Hash)
			if err != nil {
				t.Fatal(err)
			}
			body, _, ok := bytes.Cut(lines[1], []byte(`,"hash":"`))
			if !ok {
				t.Fatal("no hash")
			}
			body = bytes.Replace(body, []byte(`"requested":{`), []byte(`"requested":{`+member), 1)
			sum := sha256.Sum256(append(prev, append(bytes.Clone(body), '}')...))
			modified := fmt.Sprintf("%s\n%s,\"hash\":\"%x\"}\n", lines[0], body, sum)
			if err := os.WriteFile(path, []byte(modified), 0600); err != nil {
				t.Fatal(err)
			}
			r.open()
			x := newMRRun(t, r)
			provisionSample(t, x)
			x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
			w := &mrWitness{}
			w.sess.SessionKeyID, w.sess.Fence = x.home.session()
			x.cfg.Home.Witness = w
			m := composeDeskFixture(t, x)
			checkHome(t, m)
			refuse(t, x, m, "sample", "profile-foreign")
			planner := newManagedPlanner(m.reg, m.home.StartAllowed, m.dir, m.cfg.readInputs, r.id.Authority, m.logf)
			if _, err := planner.plan("sample", "lead"); err != ErrPlanInvalid || !strings.Contains(x.log.String(), "start plan of sample/lead: refused profile-foreign") {
				t.Fatalf("planner over replayed profile: %v", err)
			}
			if string(journal(t, r)) != modified {
				t.Fatal("foreign profile overwritten")
			}
		})
	}
}
