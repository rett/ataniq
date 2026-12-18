package deliverywire

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/pack"
)

type sample struct {
	c    Context
	b    lp.DeliveryBinds
	e    lp.DeliveryEvidence
	line []byte
}

func sum(s string) string { return digest([]byte(s)) }

func fixture(t *testing.T) sample {
	t.Helper()
	id := lp.DeliveryIdentity{
		Pack: "sample", Builtin: "sample@2.0+build+r1", Version: "1.0", Transport: pack.Terminal,
		DeclarationDigest: sum("declaration"), ProfileDigest: sum("requested"), SpecDigest: sum("spec"),
		Epoch: 7, RegistryID: "sample/lead", IntentID: strings.Repeat("2", 32), Config: "/config", Tree: "/tree",
	}
	b := lp.DeliveryBinds{
		Layout: pack.BindLayout{Config: id.Config, Tree: id.Tree, CoreRows: []string{"/config/skills", "/etc/hosts", "/ataniq/hook"}},
		Declared: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/sample/settings"},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "empty"},
			{Role: pack.TreeOverlay, Kind: "file", Inside: "hidden", Optional: true},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/live"},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/old", Optional: true},
		},
		Optional: map[string]bool{"/tree/hidden": true, "/config/old": false},
	}
	e := lp.DeliveryEvidence{Identity: id, Rows: []lp.Measurement{
		{Dest: "/etc/sample/settings", Kind: "file", ReadOnly: true, BindRole: pack.ProviderPolicy, Role: "settings", SHA256: sum("policy")},
		{Dest: "/tree/empty", Kind: "folder", ReadOnly: true, BindRole: pack.TreeOverlay, SHA256: sum("")},
		{Dest: "/tree/hidden", Kind: "file", ReadOnly: true, BindRole: pack.TreeOverlay, SHA256: sum("")},
		{Dest: "/ataniq/hook/table.json", Kind: "file", ReadOnly: true, Role: "helper-table", SHA256: sum("table")},
		{Dest: "/ataniq/hook/ataniq-hook", Kind: "file", ReadOnly: true, Role: "helper-binary", SHA256: sum("helper")},
	}}
	pin, err := PinsDigest(id, b, e)
	if err != nil {
		t.Fatal(err)
	}
	c := Context{
		BindingSHA256: sum("binding"), WrapperSHA256: sum("wrapper"), ManifestSHA256: sum("manifest"),
		SandboxProfileSHA256: sum("sandbox"), SpecSHA256: id.SpecDigest, HelperSHA256: sum("helper"), PinsSHA256: pin,
	}
	report := assert.Report{Version: assert.ReportVersion, Digest: c.SandboxProfileSHA256}
	for _, a := range assert.Assertions() {
		if a.HasInside() {
			report.Results = append(report.Results, assert.Result{Number: a.Number, ID: a.ID, Status: assert.StatusOK, Detail: "test detail"})
		}
	}
	return sample{c, b, e, assert.EncodeLine(report)}
}

func counts() delivery.Evidence { return delivery.Evidence{Files: 4, Folders: 1, Stores: 1, Bytes: 17} }

func (s sample) issue(t *testing.T) (Holder, []byte, Key) {
	t.Helper()
	h, req, key, err := NewRequest(s.c, s.e.Identity, s.b, s.e)
	if err != nil {
		t.Fatal(err)
	}
	return h, req, key
}

func worker(t *testing.T, c Context, k Key) Workload {
	t.Helper()
	w, err := NewWorkload(c, k)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func success(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error) {
	return counts(), nil
}

func TestRoundTrip(t *testing.T) {
	s := fixture(t)
	s.b.Layout.CheckExtraEnv = func(map[string]string) error { panic("environment callback") }
	h, req, k := s.issue(t)
	_, other, otherKey := s.issue(t)
	raw, err := k.Take()
	if err != nil {
		t.Fatal(err)
	}
	second, _ := otherKey.Take()
	if raw == second || bytes.Equal(req[4:36], other[4:36]) || bytes.Contains(req, raw[:]) ||
		bytes.Contains(req, []byte("CheckExtraEnv")) || bytes.Contains(req, []byte("test detail")) {
		t.Fatal("freshness or projection")
	}
	if _, err := k.Take(); err != ErrRefused {
		t.Fatal("key exported twice")
	}
	imported, err := ImportKey(raw[:])
	if err != nil {
		t.Fatal(err)
	}
	w := worker(t, s.c, imported)
	checkMAC := func(label string, frame []byte) {
		mac := hmac.New(sha256.New, raw[:])
		mac.Write([]byte(label))
		mac.Write(frame[:len(frame)-32])
		if !hmac.Equal(mac.Sum(nil), frame[len(frame)-32:]) {
			t.Fatal("wrong authenticated bytes")
		}
	}
	checkMAC("ataniq.deliverywire.v1.request\x00", req)
	// Mutating the source pins must not change the request or holder.
	clear(s.b.Optional)
	clear(s.b.Declared)
	clear(s.b.Layout.CoreRows)
	clear(s.e.Rows)
	want := fixture(t)
	reply, err := w.respond(req, s.line, func(id lp.DeliveryIdentity, b lp.DeliveryBinds, e lp.DeliveryEvidence) (delivery.Evidence, error) {
		if id != want.e.Identity || !reflect.DeepEqual(b, want.b) || !reflect.DeepEqual(e, want.e) {
			t.Fatal("lost pins")
		}
		return counts(), nil
	})
	if err != nil || len(reply) != ResponseBytes {
		t.Fatal("missing response")
	}
	checkMAC("ataniq.deliverywire.v1.response\x00", reply)
	if [32]byte(reply[4:]) != sha256.Sum256(req) || [32]byte(reply[36:]) != sha256.Sum256(s.line) {
		t.Fatal("wrong transcript")
	}
	clear(req)
	if got, err := h.Verify(reply, s.line); err != nil || got != counts() {
		t.Fatal("refused valid response")
	}
	if _, err := h.Verify(reply, s.line); err != ErrRefused {
		t.Fatal("replay")
	}
}

func TestRefusePins(t *testing.T) {
	for name, change := range map[string]func(*sample){
		"missing choice":        func(s *sample) { delete(s.b.Optional, "/config/old") },
		"extra choice":          func(s *sample) { s.b.Optional["/config/live"] = true },
		"deselected":            func(s *sample) { s.b.Optional["/tree/hidden"] = false },
		"duplicate destination": func(s *sample) { s.e.Rows = append(s.e.Rows, s.e.Rows[0]) },
		"duplicate core":        func(s *sample) { s.b.Layout.CoreRows = append(s.b.Layout.CoreRows, "/etc/hosts") },
		"layout":                func(s *sample) { s.b.Layout.Tree = "/other" },
		"too many binds":        func(s *sample) { s.b.Declared = make([]pack.Bind, maxBinds+1) },
		"too many rows":         func(s *sample) { s.e.Rows = make([]lp.Measurement, delivery.MaxEntries+1) },
		"long path":             func(s *sample) { s.b.Layout.CoreRows[0] = "/" + strings.Repeat("p", delivery.MaxPathBytes) },
		"invalid utf8":          func(s *sample) { s.b.Layout.CoreRows[0] = "/\xff" },
		"over budget": func(s *sample) {
			for n := range 180 {
				s.b.Layout.CoreRows = append(s.b.Layout.CoreRows, fmt.Sprintf("/%d%s", n, strings.Repeat("p", 3200)))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := fixture(t)
			change(&s)
			if _, err := PinsDigest(s.e.Identity, s.b, s.e); err != ErrRefused {
				t.Fatal("accepted")
			}
		})
	}
	s := fixture(t)
	id := s.e.Identity
	id.Epoch++
	if _, err := PinsDigest(id, s.b, s.e); err != ErrRefused {
		t.Fatal("other identity")
	}
	for _, v := range []string{"", strings.Repeat("0", 64), sum(""), strings.ToUpper(sum("binding")), strings.Repeat("g", 64)} {
		s.c.BindingSHA256 = v
		if _, _, _, err := NewRequest(s.c, s.e.Identity, s.b, s.e); err != ErrRefused {
			t.Fatal("invalid digest")
		}
	}
	for _, k := range [][]byte{nil, make([]byte, 32), bytes.Repeat([]byte{1}, 31), bytes.Repeat([]byte{1}, 33)} {
		if _, err := ImportKey(k); err != ErrRefused {
			t.Fatal("invalid key")
		}
	}
}

func refuseRequest(t *testing.T, w Workload, frame, line []byte) {
	t.Helper()
	reply, err := w.respond(frame, line, func(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error) {
		t.Fatal("measured before validation")
		return delivery.Evidence{}, nil
	})
	if err != ErrRefused || reply != nil {
		t.Fatal("did not refuse cleanly")
	}
}

func TestIndependentExpectations(t *testing.T) {
	s := fixture(t)
	for name, change := range map[string]func(*Context){
		"binding":  func(c *Context) { c.BindingSHA256 = sum("other") },
		"wrapper":  func(c *Context) { c.WrapperSHA256 = sum("other") },
		"manifest": func(c *Context) { c.ManifestSHA256 = sum("other") },
		"profile":  func(c *Context) { c.SandboxProfileSHA256 = sum("other") },
		"spec":     func(c *Context) { c.SpecSHA256 = sum("other") },
		"helper":   func(c *Context) { c.HelperSHA256 = sum("other") },
		"pins":     func(c *Context) { c.PinsSHA256 = sum("other") },
	} {
		t.Run(name, func(t *testing.T) {
			_, frame, k := s.issue(t)
			c := s.c
			change(&c)
			refuseRequest(t, worker(t, c, k), frame, s.line)
		})
	}
	_, frame, _ := s.issue(t)
	_, _, k := s.issue(t)
	refuseRequest(t, worker(t, s.c, k), frame, s.line)
}

func TestHolderRequiresApprovedPins(t *testing.T) {
	for name, change := range map[string]func(*sample){
		"helper": func(s *sample) { s.c.HelperSHA256 = sum("other") },
		"spec":   func(s *sample) { s.c.SpecSHA256 = sum("other") },
		"row":    func(s *sample) { s.e.Rows[0].SHA256 = sum("other") },
		"store":  func(s *sample) { s.b.Optional["/config/old"] = true },
	} {
		t.Run(name, func(t *testing.T) {
			s := fixture(t)
			change(&s)
			if _, frame, key, err := NewRequest(s.c, s.e.Identity, s.b, s.e); err != ErrRefused || frame != nil || key != (Key{}) {
				t.Fatal("issued request for unapproved inputs")
			}
		})
	}
}

func TestResponseToDifferentChallenge(t *testing.T) {
	s := fixture(t)
	h, req, k := s.issue(t)
	// A peer with the key can authenticate a different valid challenge.
	// Its genuine measurement still cannot answer the original request.
	body := req[4 : len(req)-32]
	body[0]++
	other := seal(requestLabel, k.state.raw, body)
	reply, err := worker(t, s.c, k).respond(other, s.line, success)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Verify(reply, s.line); err != ErrRefused {
		t.Fatal("accepted another request's measurement")
	}
}

func TestAuthenticatedEdits(t *testing.T) {
	s := fixture(t)
	_, req, _ := s.issue(t)
	raw := req[4+64 : len(req)-32]
	for name, edit := range map[string][2]string{
		"epoch":              {"\"Epoch\":7", "\"Epoch\":8"},
		"helper":             {s.c.HelperSHA256, sum("other")},
		"spec":               {s.c.SpecSHA256, sum("other")},
		"core":               {"/etc/hosts", "/etc/reserved"},
		"choice":             {"\"/config/old\":false", "\"/config/old\":true"},
		"unknown":            {"{", "{\"Extra\":1,"},
		"duplicate":          {"\"Epoch\":7", "\"Epoch\":7,\"Epoch\":7"},
		"duplicate optional": {"\"/config/old\":false", "\"/config/old\":false,\"/config/old\":false"},
		"missing false":      {",\"Optional\":false", ""},
		"noncanonical":       {"{", "{ "},
		"malformed":          {"{", "["},
	} {
		t.Run(name, func(t *testing.T) {
			changed := bytes.Replace(raw, []byte(edit[0]), []byte(edit[1]), 1)
			if bytes.Equal(changed, raw) {
				t.Fatal("ineffective edit")
			}
			c := s.c
			switch name {
			case "epoch", "core", "choice": // Valid edits must still match the pinned inputs.
			default: // Exercise strict decoding and independent helper and spec checks even with matching hashes.
				c.PinsSHA256 = digest(changed)
			}
			_, frame, k := s.issue(t)
			hash := c.hash()
			copy(frame[36:68], hash[:])
			forged := seal(requestLabel, k.state.raw, append(frame[4:68], changed...))
			refuseRequest(t, worker(t, c, k), forged, s.line)
		})
	}
}

func TestRequestFailuresConsume(t *testing.T) {
	s := fixture(t)
	for _, name := range []string{"short", "long", "length", "tag", "body", "direction", "zero challenge", "oversize", "measurement", "counts"} {
		t.Run(name, func(t *testing.T) {
			_, req, k := s.issue(t)
			w := worker(t, s.c, k)
			frame := bytes.Clone(req)
			body := frame[4 : len(frame)-32]
			switch name {
			case "short":
				frame = frame[:3]
			case "long":
				frame = append(frame, 0)
			case "length":
				frame[0]++
			case "tag":
				frame[len(frame)-1]++
			case "body":
				body[0]++
			case "direction":
				frame = seal(responseLabel, k.state.raw, body)
			case "zero challenge":
				clear(body[:32])
				frame = seal(requestLabel, k.state.raw, body)
			case "oversize":
				frame = make([]byte, MaxRequestBytes+1)
			}
			if name == "measurement" || name == "counts" {
				reply, err := w.respond(req, s.line, func(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error) {
					if name == "measurement" {
						return counts(), errors.New("sensitive diagnostic")
					}
					return delivery.Evidence{}, nil
				})
				if reply != nil || err != ErrRefused {
					t.Fatal("reported failure")
				}
			} else {
				refuseRequest(t, w, frame, s.line)
			}
			refuseRequest(t, w, req, s.line)
		})
	}
}

func TestLine(t *testing.T) {
	s := fixture(t)
	r, err := assert.ParseProbeLine(s.line)
	if err != nil {
		t.Fatal(err)
	}
	r.Results[0].Status = assert.StatusFailed
	failed := assert.EncodeLine(r)
	r.Results[0].Status = assert.StatusNotChecked
	for _, bad := range [][]byte{
		nil, s.line[:len(s.line)-1], append(bytes.Clone(s.line), '\n'), failed, assert.EncodeLine(r),
		bytes.Replace(s.line, []byte("\n"), []byte("\r\n"), 1),
		bytes.Replace(s.line, []byte("{"), []byte("{ "), 1),
		bytes.Replace(s.line, []byte(s.c.SandboxProfileSHA256), []byte(sum("other")), 1),
		bytes.Replace(s.line, []byte("holder-hidden"), []byte("other"), 1),
		make([]byte, assert.MaxReportLineBytes+1),
	} {
		_, req, k := s.issue(t)
		refuseRequest(t, worker(t, s.c, k), req, bad)
	}
}

func TestResponseFailuresConsume(t *testing.T) {
	s := fixture(t)
	for _, name := range []string{"short", "long", "length", "tag", "body", "direction", "request", "line digest", "other line", "files", "folders", "stores", "too few bytes", "per file", "total"} {
		t.Run(name, func(t *testing.T) {
			h, req, k := s.issue(t)
			raw := k.state.raw
			resp, err := worker(t, s.c, k).respond(req, s.line, success)
			if err != nil {
				t.Fatal(err)
			}
			frame := bytes.Clone(resp)
			body := frame[4 : len(frame)-32]
			line := s.line
			switch name {
			case "short":
				frame = frame[:len(frame)-1]
			case "long":
				frame = append(frame, 0)
			case "length":
				frame[0]++
			case "tag":
				frame[len(frame)-1]++
			case "body":
				body[79]++
			case "direction":
				frame = seal(requestLabel, raw, body)
			case "other line":
				line = bytes.Replace(line, []byte("test detail"), []byte("other"), 1)
			default:
				switch name {
				case "request":
					body[0]++
				case "line digest":
					body[32]++
				case "files":
					body[67]++
				case "folders":
					body[71]++
				case "stores":
					body[75]++
				case "too few bytes":
					binary.BigEndian.PutUint32(body[76:], 2)
				case "per file":
					binary.BigEndian.PutUint32(body[76:], 3*delivery.MaxFileBytes+1)
				case "total":
					binary.BigEndian.PutUint32(body[76:], delivery.MaxTotalBytes+1)
				}
				frame = seal(responseLabel, raw, body)
			}
			if got, err := h.Verify(frame, line); err != ErrRefused || got != (delivery.Evidence{}) {
				t.Fatal("accepted substitution")
			}
			if _, err := h.Verify(resp, s.line); err != ErrRefused {
				t.Fatal("allowed retry")
			}
		})
	}
}

func TestConcurrentCopies(t *testing.T) {
	s := fixture(t)
	h, req, k := s.issue(t)
	w := worker(t, s.c, k)
	var measurements, answers, accepted atomic.Int32
	var wg sync.WaitGroup
	var reply []byte
	for range 32 {
		wg.Go(func() {
			copyW := w
			frame, err := copyW.respond(req, s.line, func(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error) {
				measurements.Add(1)
				return counts(), nil
			})
			if err == nil && answers.Add(1) == 1 {
				reply = frame
			}
		})
	}
	wg.Wait()
	if measurements.Load() != 1 || answers.Load() != 1 {
		t.Fatal("expected one measurement and response")
	}
	for range 32 {
		wg.Go(func() {
			copyH := h
			if _, err := copyH.Verify(reply, s.line); err == nil {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatal("expected one acceptance")
	}
}
