package controlcard

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/webauthntest"
)

// supersedesObject finds the supersedes object of a start card, which holds no
// other object.
var supersedesObject = regexp.MustCompile(`"supersedes":\{[^}]*\}`)

func sampleNonce() []byte {
	n := make([]byte, 32)
	for i := range n {
		n[i] = byte(0x20 + i)
	}
	return n
}

func mustEncode(t testing.TB, c Card) []byte {
	t.Helper()
	b, err := Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustDigest(t testing.TB, c Card) string {
	t.Helper()
	d, err := Digest(c)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mustChallenge(t testing.TB, c Card, decision string) []byte {
	t.Helper()
	ch, err := c.Challenge(sampleInstance, decision, sampleNonce())
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func refusedWith(t testing.TB, err error, code record.Code, what string) {
	t.Helper()
	var e *record.Error
	if !errors.As(err, &e) {
		t.Errorf("%s: %v, want a refusal %s", what, err, code)
		return
	}
	if e.Code != code {
		t.Errorf("%s: refused %s, want %s", what, e.Code, code)
	}
}

// The checked-in vectors: the canonical bytes of each kind (also read back by a
// program that shares no code with this one, which wrote the same bytes), the
// SHA-256 of them, and the challenge of each, computed by that program.
var goldens = map[string]struct{ digest, approve, deny string }{
	"key-add-unbound": {"98e3221ba0bb899a927e8d67f2a1df86adb58a4063ab8f3b149f98195a1ee285",
		"55090bbebd8ff65e518d346c8d7d777f3a4420055579ac9c1f334d77a5aa1f63",
		"c513d830119997f7b8ab1632f969448bec9b81dc53571f558655ee33ee58eb15"},
	KindKeyAdd: {"4093ae2ba1aed56c1cd81c82fc8122643377207bedfb4af9e3d7c5d17af29d96",
		"83a22ebd997a3a4ed92e1937bec9f5a0e360d6f3ee64747ba4243078f4729277",
		"97d509198625d2f3e123b26c5bad1201c268cef96cb4fed6718c3509f37c39c1"},
	KindWindow: {"d1cb8292cf8479ed11df9a80a7b278e7f40c1490e748546e2674eba9a7fce04d",
		"768d5205e3c0c941bd075b0042a04cc9fc3b079d6e08caf2db47bbdaa4458121",
		"f0ead94c83d6b3f8a1ccfa64520d654c2a8e0b10240efd9328cb912a8c75bb3a"},
	KindRenew: {"6051a5dacccd717f36754071f2cbbae53f053be7930c8026cdb3cd4b400d85ea",
		"57e1d64b06270c3d1401fba102767b7123b088af83eb0e4ac1919e092bded9d0",
		"3d6845da54030e49a13339d26dcd4c2c56b6f26cf4e26abfc8c0db4740c755fd"},
	KindStart: {"5f52c6cebd4d237fb28f33189bcb80c8c7128acdf61cc6f49027184a565fd612",
		"ed7f0fa91d81737e77a4ff7b5dbe4671a2cdf38a5f6903a3702fbf15c7ed79ae",
		"896a5212da8ee7e764857d3f065aa052455a839aecaa2e7060f2705ad0d063dd"},
	KindUnlock: {"24832fcce060b6630e2d41c2393fc5b767254fb54b6013f220c06bcabeb6590c",
		"4db758f241452ff8917265f33b60600444846f4639f17d68818135940e74aec4",
		"ff38d6e6cca54d263849431a0f62ffdd1f7e48729be55a89b77753c19773e724"},
}

func TestN4(t *testing.T) {
	t.Run("WindowCardFirstLaunch", func(t *testing.T) {
		const member = `"launch":{"launch_intent":"77c1e000000000000000000000000000","role_epoch":"3"},`
		for _, c := range []Card{sampleWindow(), sampleRenew()} {
			golden, err := os.ReadFile(filepath.Join("testdata", c.Kind+".json"))
			if err != nil {
				t.Fatal(err)
			}
			c.Window.Targets[1].Launch = nil
			raw := mustEncode(t, c)
			if string(raw) != strings.Replace(string(golden), member, "", 1) || !reflect.DeepEqual(mustDecode(t, raw), c) {
				t.Fatalf("%s: first launch did not round trip with just its launch omitted", c.Kind)
			}
			if mustDigest(t, c) == goldens[c.Kind].digest || hex.EncodeToString(mustChallenge(t, c, record.DecisionApprove)) == goldens[c.Kind].approve {
				t.Fatalf("%s: absent launch is not bound to approval", c.Kind)
			}
			for _, v := range []string{"null", "{}"} {
				if _, err := Decode([]byte(strings.Replace(string(golden), member, `"launch":`+v+",", 1))); err == nil {
					t.Fatalf("accepted launch %s", v)
				}
			}
			c.Window.Targets[0].Launch = nil
			if !reflect.DeepEqual(mustDecode(t, mustEncode(t, c)), c) {
				t.Fatal("all first launches did not round trip")
			}
		}
		for _, bad := range []*Launch{{Intent: sampleLaunch("3", "aa").Intent}, {RoleEpoch: "3", Intent: "aa"}} {
			c := sampleWindow()
			c.Window.Targets[1].Launch = bad
			if _, err := Encode(c); err == nil {
				t.Fatal("encoded invalid launch")
			}
			if _, err := Decode(recordBytes(t, c)); err == nil {
				t.Fatal("decoded invalid launch")
			}
		}
	})
	t.Run("GoldenVectors", func(t *testing.T) {
		for kind, want := range goldens {
			file, err := os.ReadFile(filepath.Join("testdata", kind+".json"))
			if err != nil {
				t.Fatal(err)
			}
			c := samples()[kind]
			if got := mustEncode(t, c); !bytes.Equal(got, file) {
				t.Errorf("%s: the canonical bytes are\n%s\nwant\n%s", kind, got, file)
			}
			if got := record.Digest(file); got != want.digest || mustDigest(t, c) != want.digest {
				t.Errorf("%s: the digest is %s, want %s", kind, got, want.digest)
			}
			back, err := Decode(file)
			if err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
			if !reflect.DeepEqual(back, c) {
				t.Errorf("%s: the vector does not decode to the sample", kind)
			}
			for decision, wantHex := range map[string]string{record.DecisionApprove: want.approve, record.DecisionDeny: want.deny} {
				if got := hex.EncodeToString(mustChallenge(t, c, decision)); got != wantHex {
					t.Errorf("%s: the %s challenge is %s, want %s", kind, decision, got, wantHex)
				}
			}
		}
		// Another spelling of a card reads to the same card and the same digest.
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, mustEncode(t, sampleWindow()), "", "  "); err != nil {
			t.Fatal(err)
		}
		c, err := Decode(pretty.Bytes())
		if err != nil || mustDigest(t, c) != goldens[KindWindow].digest {
			t.Errorf("the indented window card: %v", err)
		}
	})

	// The short code is in the digest, so the challenge binds the code the
	// owner compared with the console's.
	t.Run("ChallengeBindsCode", func(t *testing.T) {
		for kind, c := range samples() {
			other := c
			other.Code = "B3F-9HT"
			if c.Code == other.Code {
				other.Code = "K7Q-4MZ"
			}
			if mustDigest(t, c) == mustDigest(t, other) {
				t.Errorf("%s: another code, the same digest", kind)
			}
			if bytes.Equal(mustChallenge(t, c, record.DecisionApprove), mustChallenge(t, other, record.DecisionApprove)) {
				t.Errorf("%s: another code, the same challenge", kind)
			}
		}
		for _, bad := range []string{"", "K7Q4MZ", "k7q-4mz", "K7Q-4M", "K7Q-4MZZ", "K7Q 4MZ", "I7Q-4MZ", "K7L-4MO", "K7U-4MZ", "K7Q--MZ"} {
			c := sampleWindow()
			c.Code = bad
			if _, err := Encode(c); err == nil {
				t.Errorf("the code %q was accepted", bad)
			}
		}
	})

	// The instance of the challenge is the gate the card names.
	t.Run("ChallengeNamesItsGate", func(t *testing.T) {
		for kind, c := range samples() {
			other := hexRun("ab", 32)
			if other == c.Home.Gate {
				other = hexRun("cd", 32)
			}
			if _, err := c.Challenge(other, record.DecisionApprove, sampleNonce()); err == nil {
				t.Errorf("%s: a challenge for another instance than the card's gate was made", kind)
			} else {
				refusedWith(t, err, record.CodeRecordInvalid, kind+": another instance")
			}
			if _, err := c.Challenge("", record.DecisionApprove, sampleNonce()); err == nil {
				t.Errorf("%s: a challenge with no instance was made", kind)
			}
			if _, err := c.Challenge(c.Home.Gate, record.DecisionApprove, sampleNonce()); err != nil {
				t.Errorf("%s: %v", kind, err)
			}
		}
	})

	// The hash of the connection, and the rest of what the card says of the
	// connection, are in the digest.
	t.Run("ChallengeBindsConnHash", func(t *testing.T) {
		for _, kind := range []string{KindWindow, KindRenew, KindStart} {
			c := samples()[kind]
			want := mustChallenge(t, c, record.DecisionApprove)
			changes := map[string]func(*Conn){
				"the hash":   func(n *Conn) { n.Hash = hexRun("cd", 32) },
				"the nonce":  func(n *Conn) { n.Nonce = hexRun("5d", 16) },
				"the opened": func(n *Conn) { n.Opened = "2026-11-28T10:41:56Z" },
				"the count":  func(n *Conn) { n.Count = 2 },
			}
			for name, change := range changes {
				other := c
				conn := *c.Desk.Conn
				change(&conn)
				other.Desk.Conn = &conn
				if bytes.Equal(want, mustChallenge(t, other, record.DecisionApprove)) {
					t.Errorf("%s: another %s, the same challenge", kind, name)
				}
			}
			for name, bad := range map[string]string{"a short hash": hexRun("ab", 31), "a hash in capitals": strings.ToUpper(hexRun("ab", 32)), "no hash": ""} {
				other := c
				conn := *c.Desk.Conn
				conn.Hash = bad
				other.Desk.Conn = &conn
				if _, err := Encode(other); err == nil {
					t.Errorf("%s: %s was accepted", kind, name)
				}
			}
			noConn := c
			noConn.Desk.Conn = nil
			if _, err := Encode(noConn); err == nil {
				t.Errorf("%s: a card with no connection was accepted", kind)
			}
		}
	})

	// The kind is in the bytes, and a card's blocks are those of its kind, so
	// an assertion for one kind of card is none for another.
	t.Run("CrossKindRefused", func(t *testing.T) {
		// The same common fields under another kind give another digest and
		// another challenge, once the kind's own block is there.
		window := sampleWindow()
		renew := window
		renew.Kind = KindRenew
		renew.Renew = sampleRenew().Renew
		if mustDigest(t, window) == mustDigest(t, renew) || bytes.Equal(mustChallenge(t, window, record.DecisionApprove), mustChallenge(t, renew, record.DecisionApprove)) {
			t.Error("a window and a renewal share a digest or a challenge")
		}
		// A card of one kind with the block of another, or with an extra
		// block, or with a block missing, is no card.
		start, unlock := sampleStart(), sampleUnlock()
		for name, c := range map[string]Card{
			"a window that says renew":      withKind(sampleWindow(), KindRenew),
			"a renewal that says window":    withKind(sampleRenew(), KindWindow),
			"a window that says start":      withKind(sampleWindow(), KindStart),
			"a window that says unlock":     withKind(sampleWindow(), KindUnlock),
			"a start that says window":      withKind(start, KindWindow),
			"a start that says unlock":      withKind(start, KindUnlock),
			"an unlock that says start":     withKind(unlock, KindStart),
			"an unlock that says window":    withKind(unlock, KindWindow),
			"a window with a start block":   withBlock(sampleWindow(), func(c *Card) { c.Start = start.Start }),
			"a start with a window block":   withBlock(sampleStart(), func(c *Card) { c.Window = sampleWindowBlock() }),
			"an unlock with a window block": withBlock(sampleUnlock(), func(c *Card) { c.Window = sampleWindowBlock() }),
			"a window with no block":        withBlock(sampleWindow(), func(c *Card) { c.Window = nil }),
			"a renewal with no renew block": withBlock(sampleRenew(), func(c *Card) { c.Renew = nil }),
			"a start with no block":         withBlock(sampleStart(), func(c *Card) { c.Start = nil }),
			"an unlock with no block":       withBlock(sampleUnlock(), func(c *Card) { c.Unlock = nil }),
			"a card of no kind":             withKind(sampleWindow(), ""),
			"a card of another kind":        withKind(sampleWindow(), "permission"),
			"a window with a renew block":   withBlock(sampleWindow(), func(c *Card) { c.Renew = sampleRenew().Renew }),
			"an unlock with a connection":   withBlock(sampleUnlock(), func(c *Card) { c.Desk.Conn = sampleConn() }),
		} {
			if _, err := Encode(c); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
		// Bytes that name one kind with the block of another are refused on
		// reading too.
		raw := bytes.Replace(mustEncode(t, sampleWindow()), []byte(`"kind":"window"`), []byte(`"kind":"unlock"`), 1)
		_, err := Decode(raw)
		refusedWith(t, err, record.CodeRecordInvalid, "a window card's bytes with the kind of an unlock")

		// An assertion made for one card does not verify for a card of
		// another kind, whatever the rest: they have other challenges.
		a, cred := pairedCredential(t)
		forWindow := mustChallenge(t, sampleWindow(), record.DecisionApprove)
		as := assertionOf(t, a, forWindow)
		for kind, c := range samples() {
			_, err := credkind.Verify(cred, as, expect(mustChallenge(t, c, record.DecisionApprove)))
			if kind == KindWindow && err != nil {
				t.Errorf("the window's own assertion: %v", err)
			}
			if kind != KindWindow && !errors.Is(err, credkind.ErrChallenge) {
				t.Errorf("an assertion for a window card taken for a %s card: %v", kind, err)
			}
		}
		// An approve is not a deny.
		_, err = credkind.Verify(cred, as, expect(mustChallenge(t, sampleWindow(), record.DecisionDeny)))
		if !errors.Is(err, credkind.ErrChallenge) {
			t.Errorf("an approve taken for a deny: %v", err)
		}
	})

	// A login assertion, and a Qargi decision's, are made over challenges of
	// other domains: verified against the control challenge of a card, each is
	// refused.
	t.Run("LoginAssertionRefused", func(t *testing.T) {
		a, cred := pairedCredential(t)
		login, err := ownerwire.LoginChallenge(sampleInstance, sampleNonce())
		if err != nil {
			t.Fatal(err)
		}
		qargi, err := ownerwire.DecisionChallenge(sampleInstance, ownerwire.DecisionFrame{
			ID: "ap-20261128-0001", BindingSHA256: goldens[KindWindow].digest, Decision: record.DecisionApprove, SignedOff: []record.SignOff{}}, sampleNonce())
		if err != nil {
			t.Fatal(err)
		}
		for kind, c := range samples() {
			control := expect(mustChallenge(t, c, record.DecisionApprove))
			for name, ch := range map[string][]byte{"login": login, "Qargi decision": qargi} {
				_, err := credkind.Verify(cred, assertionOf(t, a, ch), control)
				if !errors.Is(err, credkind.ErrChallenge) {
					t.Errorf("a %s assertion taken for a %s card: %v", name, kind, err)
				}
			}
			// The right assertion is accepted, so the refusals are the
			// challenge's and not the setup's.
			if _, err := credkind.Verify(cred, assertionOf(t, a, mustChallenge(t, c, record.DecisionApprove)), control); err != nil {
				t.Errorf("the %s card's own assertion: %v", kind, err)
			}
		}
		// And the reverse: a control assertion is no login.
		_, err = credkind.Verify(cred, assertionOf(t, a, mustChallenge(t, sampleWindow(), record.DecisionApprove)), expect(login))
		if !errors.Is(err, credkind.ErrChallenge) {
			t.Errorf("a control assertion taken for a login: %v", err)
		}
	})

	// Every field of every kind is in the canonical bytes, and each part of
	// the cards of the design is a field.
	t.Run("CardFieldsComplete", func(t *testing.T) {
		exercised := map[string]bool{}
		all := samples()
		all["start-skills"] = sampleStartSkills()
		for kind, c := range all {
			orig := recordBytes(t, c)
			n := leafCount(reflect.ValueOf(&c).Elem())
			for i := 0; i < n; i++ {
				copy := mustDecode(t, mustEncode(t, c))
				path := mutateLeaf(reflect.ValueOf(&copy).Elem(), i)
				exercised[path] = true
				if bytes.Equal(recordBytes(t, copy), orig) {
					t.Errorf("%s: a change of %s does not change the bytes", kind, path)
				}
			}
		}
		// Every field of every type was reached by some kind's sample.
		for _, p := range typePaths(reflect.TypeOf(Card{}), "") {
			if !exercised[p] {
				t.Errorf("no sample holds %s", p)
			}
		}

		// The lines of the window card and of the renew, start and unlock
		// cards of the design, each as a path in the bytes.
		want := map[string][]string{
			KindWindow: {"home.name", "home.gate", "desk.account", "desk.principal", "desk.conn.opened", "desk.conn.count", "desk.conn.hash",
				"desk.conn.nonce", "code", "id", "kind", "schema", "requested", "seat_keys", "window.targets[].lead.project", "window.targets[].lead.role",
				"window.targets[].lead.authority", "window.targets[].lead.generation", "window.targets[].lead.binding_id",
				"window.targets[].launch.role_epoch", "window.targets[].launch.launch_intent", "window.ops[]", "window.idle_seconds",
				"window.absolute_seconds", "window.closes_by", "window.other_window_open", "window.last_closed.at", "window.last_closed.reason", "window.held"},
			KindRenew: {"renew.epoch", "renew.opened", "renew.operations", "renew.queued[].lead.project", "renew.queued[].count", "window.targets[].launch.launch_intent"},
			KindStart: {"start.window_opened", "start.window_epoch", "start.key.home", "start.key.project", "start.key.role", "start.head.generation",
				"start.head.binding_id", "start.role", "start.supersedes.role_epoch", "start.supersedes.launch_intent", "start.supersedes.outcome",
				"start.profile_digest", "start.definition.revision", "start.definition.sha256", "start.provider.name", "start.provider.build",
				"start.provider.permission_mode", "start.provider.class", "start.provider.remote_control_off", "start.provider.workspace_hooks_off",
				"start.provider.hook_settings_read_only", "start.sandbox.profile", "start.sandbox.revision", "start.sandbox.egress",
				"start.sandbox.egress_revision", "start.workspace", "start.budget", "desk.conn.hash"},
			KindUnlock: {"desk.principal", "desk.account", "unlock.locked_at", "unlock.locked_by", "unlock.held", "unlock.brake_restored", "code"},
			KindKeyAdd: {"add_key.principal", "add_key.id", "add_key.credential_sha256", "add_key.key_sha256", "add_key.words[]",
				"add_key.kind", "add_key.aaguid", "add_key.backup_eligible", "add_key.backup_state", "add_key.expires"},
		}
		for kind, paths := range want {
			var generic any
			if err := json.Unmarshal(mustEncode(t, samples()[kind]), &generic); err != nil {
				t.Fatal(err)
			}
			have := map[string]bool{}
			flatten(generic, "", have)
			for _, p := range paths {
				if !have[p] {
					t.Errorf("%s: the bytes have no %s", kind, p)
				}
			}
		}
		// The unlock card has no connection, and the others have one.
		if sampleUnlock().Desk.Conn != nil {
			t.Error("the unlock sample has a connection")
		}
	})

	// A start card holds the values the bind-launch request carries.
	t.Run("StartCardCarriesRequestValues", func(t *testing.T) {
		c := sampleStart()
		got, err := c.StartValues()
		if err != nil {
			t.Fatal(err)
		}
		s := c.Start
		want := RequestValues{
			Key:           Key{Home: sampleHome, Project: "tools", Role: "lead"},
			Head:          Head{BindingID: "bd-tools-5e21", Generation: "4"},
			Role:          "lead",
			Supersedes:    &Supersedes{RoleEpoch: "12", Intent: "a3f09c" + hexRun("0", 26), Outcome: "stopped"},
			ProfileDigest: hexRun("d1", 32),
		}
		if !got.Equal(want) {
			t.Errorf("the values are %+v, want %+v", got, want)
		}
		// Their bytes are the request's members under its names: key,
		// head.{binding_id,generation}, role, supersedes, profile_digest.
		wantBytes := `{"head":{"binding_id":"bd-tools-5e21","generation":"4"},"key":{"home":"` + sampleHome + `","project":"tools","role":"lead"},` +
			`"profile_digest":"` + hexRun("d1", 32) + `","role":"lead","supersedes":{"launch_intent":"` + "a3f09c" + hexRun("0", 26) + `","outcome":"stopped","role_epoch":"12"}}`
		if b, err := got.Bytes(); err != nil || string(b) != wantBytes {
			t.Errorf("the bytes are %s (%v), want %s", b, err, wantBytes)
		}
		// Each of the six is under the digest and moves the values.
		base := mustDigest(t, c)
		for name, change := range map[string]func(*Start){
			"the key":        func(s *Start) { s.Key.Project = "web" },
			"the generation": func(s *Start) { s.Head.Generation = "5" },
			"the binding id": func(s *Start) { s.Head.BindingID = "bd-tools-5e22" },
			"the role":       func(s *Start) { s.Role = "coordinator" },
			"the supersedes": func(s *Start) {
				s.Supersedes = &Supersedes{RoleEpoch: "13", Intent: s.Supersedes.Intent, Outcome: "stopped"}
			},
			"its outcome": func(s *Start) {
				s.Supersedes = &Supersedes{RoleEpoch: "12", Intent: s.Supersedes.Intent, Outcome: "crashed"}
			},
			"the profile":           func(s *Start) { s.ProfileDigest = hexRun("d2", 32) },
			"a first launch":        func(s *Start) { s.Supersedes = nil },
			"the workspace":         func(s *Start) { s.Workspace = "tools/other" },
			"the provider":          func(s *Start) { s.Provider.Build = "pinned build 2" },
			"the egress":            func(s *Start) { s.Sandbox.EgressRevision = "3" },
			"the definition":        func(s *Start) { s.Definition.Revision = "8" },
			"the budget":            func(s *Start) { s.Budget = "none" },
			"the window it's under": func(s *Start) { s.WindowEpoch = 4 },
		} {
			other := mustDecode(t, mustEncode(t, c))
			change(other.Start)
			if mustDigest(t, other) == base {
				t.Errorf("%s: the digest is the same", name)
			}
			ov, err := other.StartValues()
			if err != nil {
				t.Fatal(err)
			}
			wantSame := strings.HasPrefix(name, "the workspace") || name == "the provider" || name == "the egress" || name == "the definition" || name == "the budget" || name == "the window it's under"
			if ov.Equal(got) != wantSame {
				t.Errorf("%s: the request values are equal to the card's: %v", name, ov.Equal(got))
			}
		}
		// The first launch of a role has no supersedes: absent on the card,
		// the request's null in the values.
		first := mustDecode(t, mustEncode(t, c))
		first.Start.Supersedes = nil
		raw := mustEncode(t, first)
		if bytes.Contains(raw, []byte("supersedes")) {
			t.Errorf("a first launch writes a supersedes: %s", raw)
		}
		if v, err := first.StartValues(); err != nil || v.Supersedes != nil || v.Equal(got) {
			t.Errorf("a first launch's values: %+v, %v", v, err)
		}
		v0 := func(c Card) RequestValues {
			v, err := c.StartValues()
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		// Its bytes carry the member, null: the request requires it.
		fb, err := v0(first).Bytes()
		wantFirst := `{"head":{"binding_id":"bd-tools-5e21","generation":"4"},"key":{"home":"` + sampleHome + `","project":"tools","role":"lead"},` +
			`"profile_digest":"` + hexRun("d1", 32) + `","role":"lead","supersedes":null}`
		if err != nil || string(fb) != wantFirst {
			t.Errorf("a first launch's bytes are %s (%v), want %s", fb, err, wantFirst)
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(fb, &members); err != nil || len(members) != 5 || string(members["supersedes"]) != "null" {
			t.Errorf("a first launch's members: %v, %v", members, err)
		}
		// The card never reads a null supersedes: it is absent for a first
		// launch. A null alone is refused, and so is an unknown key alone.
		enc := mustEncode(t, c)
		withNull := supersedesObject.ReplaceAll(enc, []byte(`"supersedes":null`))
		if bytes.Equal(withNull, enc) {
			t.Fatal("the test did not find the supersedes")
		}
		if _, err := Decode(withNull); err == nil {
			t.Error("a null supersedes was accepted")
		}
		if _, err := Decode(bytes.Replace(enc, []byte(`"supersedes":{`), []byte(`"x":1,"supersedes":{`), 1)); err == nil {
			t.Error("an unknown key was accepted")
		}
		// A copy of the values is not a view of the card.
		got.Supersedes.Outcome = "x"
		if s.Supersedes.Outcome != "stopped" {
			t.Error("the values share the card's supersedes")
		}
		// Only a start has them.
		for _, kind := range []string{KindWindow, KindRenew, KindUnlock} {
			if _, err := samples()[kind].StartValues(); !errors.Is(err, ErrNotStart) {
				t.Errorf("%s: %v", kind, err)
			}
			if _, err := samples()[kind].SeatStartDecision(time.Unix(0, 0)); !errors.Is(err, ErrNotStart) {
				t.Errorf("%s: %v", kind, err)
			}
		}
		// The decision member of the launch record.
		d, err := c.SeatStartDecision(time.Date(2026, 11, 28, 10, 45, 1, 999, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		wantD := Decision{Kind: "seat-start", CardID: c.ID, CardSHA256: goldens[KindStart].digest, DecidedAt: "2026-11-28T10:45:01Z"}
		if d != wantD {
			t.Errorf("the decision is %+v, want %+v", d, wantD)
		}
		if b, err := record.Marshal(&d, "decision"); err != nil || string(b) != `{"card_id":"cc-20261128-0003","card_sha256":"`+goldens[KindStart].digest+`","decided_at":"2026-11-28T10:45:01Z","kind":"seat-start"}` {
			t.Errorf("the decision's bytes are %s (%v)", b, err)
		}
		// A launch's short form.
		if got := sampleStart().Start.Supersedes; got.RoleEpoch+"·"+got.Intent[:6] != (Launch{RoleEpoch: got.RoleEpoch, Intent: got.Intent}).Short() {
			t.Error("the short launch is not the epoch and the first 6 digits")
		}
		// The three launch rules must hold for a card to exist.
		for name, change := range map[string]func(*Provider){
			"remote control on": func(p *Provider) { p.RemoteControlOff = false },
			"workspace hooks":   func(p *Provider) { p.WorkspaceHooksOff = false },
			"writable hooks":    func(p *Provider) { p.HookSettingsReadOnly = false },
		} {
			bad := mustDecode(t, mustEncode(t, c))
			change(&bad.Start.Provider)
			if _, err := Encode(bad); err == nil {
				t.Errorf("a start card with %s was accepted", name)
			}
		}
	})

	t.Run("FreshCodePerCard", func(t *testing.T) {
		// Four cards from one coder have four codes, and so four digests, even
		// when everything else is the same.
		coder := NewCoder(bytes.NewReader(seqBytes(4 * 8)))
		seen := map[string]bool{}
		digests := map[string]bool{}
		for _, kind := range []string{KindWindow, KindRenew, KindStart, KindUnlock} {
			code, err := coder.Next()
			if err != nil {
				t.Fatal(err)
			}
			if !ValidCode(code) || seen[code] {
				t.Errorf("the code %q is invalid or given twice", code)
			}
			seen[code] = true
			c := samples()[kind]
			c.Code = code
			digests[mustDigest(t, c)] = true
		}
		if len(digests) != 4 {
			t.Errorf("%d digests for 4 cards", len(digests))
		}
		// The form: 30 bits as two groups of Crockford characters. The bytes
		// 0xFFFFFFFC give 30 one bits, and zero gives zeros.
		for in, want := range map[string]string{"\x00\x00\x00\x00": "000-000", "\xff\xff\xff\xff": "ZZZ-ZZZ", "\x12\x34\x56\x78": "28T-5CY", "\x00\x00\x00\x04": "000-001"} {
			got, err := NewCoder(strings.NewReader(in)).Next()
			if err != nil || got != want {
				t.Errorf("the code of % x is %q (%v), want %q", in, got, err, want)
			}
		}
		// Many draws from a real-looking stream do not repeat.
		many := NewCoder(&counter{})
		got := map[string]bool{}
		for i := 0; i < 3*remembered; i++ {
			code, err := many.Next()
			if err != nil {
				t.Fatal(err)
			}
			if got[code] {
				t.Fatalf("the code %s was given twice", code)
			}
			got[code] = true
		}
		// A repeated draw is drawn again; a stuck source gives up.
		again := NewCoder(strings.NewReader("\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x04"))
		a, _ := again.Next()
		b, err := again.Next()
		if err != nil || a != "000-000" || b != "000-001" {
			t.Errorf("the second code is %q (%v) after %q", b, err, a)
		}
		stuck := NewCoder(constReader{})
		if _, err := stuck.Next(); err != nil {
			t.Fatal(err)
		}
		if _, err := stuck.Next(); !errors.Is(err, ErrNoFreshCode) {
			t.Errorf("a stuck source: %v", err)
		}
		// A short or failing source gives an error, not a code.
		if code, err := NewCoder(strings.NewReader("\x01\x02")).Next(); err == nil || code != "" {
			t.Errorf("a short source gave %q (%v)", code, err)
		}
	})

	t.Run("UnlockKind", func(t *testing.T) {
		c := sampleUnlock()
		if c.Kind != KindUnlock || c.Unlock == nil || c.Window != nil || c.Start != nil || c.Desk.Conn != nil {
			t.Fatalf("the unlock sample is not an unlock: %+v", c)
		}
		// The members the design gives it: principal, account, when and by
		// what the desk was locked, the held sends, and that the brake comes
		// back.
		var generic map[string]any
		if err := json.Unmarshal(mustEncode(t, c), &generic); err != nil {
			t.Fatal(err)
		}
		block := generic["unlock"].(map[string]any)
		keys := make([]string, 0, len(block))
		for k := range block {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, []string{"brake_restored", "held", "locked_at", "locked_by"}) {
			t.Errorf("the unlock block has %v", keys)
		}
		// It signs a challenge of its own: its kind is in the bytes, and the
		// same common fields as a window give another one.
		window := sampleCommon(KindWindow, c.ID, c.Code, true)
		window.Window = sampleWindowBlock()
		if bytes.Equal(mustChallenge(t, c, record.DecisionApprove), mustChallenge(t, window, record.DecisionApprove)) {
			t.Error("an unlock and a window share a challenge")
		}
		for name, change := range map[string]func(*Unlock){
			"by the console": func(u *Unlock) { u.LockedBy = LockedByConsole },
			"later":          func(u *Unlock) { u.LockedAt = "2026-11-28T10:31:00Z" },
			"more held":      func(u *Unlock) { u.Held = 3 },
		} {
			other := mustDecode(t, mustEncode(t, c))
			change(other.Unlock)
			if mustDigest(t, other) == goldens[KindUnlock].digest {
				t.Errorf("%s: the same digest", name)
			}
		}
		// What it refuses: a lock by another word, a card that does not say the
		// brake comes back, a lock after the card was raised, no principal, no
		// held count.
		for name, change := range map[string]func(*Card){
			"locked by a lead":         func(c *Card) { c.Unlock.LockedBy = "lead" },
			"no brake":                 func(c *Card) { c.Unlock.BrakeRestored = false },
			"locked after the request": func(c *Card) { c.Unlock.LockedAt = "2026-11-28T10:43:00Z" },
			"no principal":             func(c *Card) { c.Desk.Principal = "" },
			"a negative held count":    func(c *Card) { c.Unlock.Held = -1 },
		} {
			bad := mustDecode(t, mustEncode(t, c))
			change(&bad)
			if _, err := Encode(bad); err == nil {
				t.Errorf("an unlock card %s was accepted", name)
			}
		}
		// A start grant is for a start card only.
		if _, err := c.SeatStartDecision(time.Unix(0, 0)); !errors.Is(err, ErrNotStart) {
			t.Errorf("a start decision from an unlock card: %v", err)
		}
	})
}

// The form: decoding is as strict as the records', and a card of another
// content is refused.
func TestDecodeIsStrict(t *testing.T) {
	good := mustEncode(t, sampleWindow())
	for name, mutate := range map[string]func([]byte) []byte{
		"an unknown field": func(b []byte) []byte { return bytes.Replace(b, []byte(`"code":`), []byte(`"extra":1,"code":`), 1) },
		"a repeated key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"code":`), []byte(`"code":"K7Q-4MZ","code":`), 1)
		},
		"a null":                func(b []byte) []byte { return bytes.Replace(b, []byte(`"seat_keys":1`), []byte(`"seat_keys":null`), 1) },
		"a float":               func(b []byte) []byte { return bytes.Replace(b, []byte(`"seat_keys":1`), []byte(`"seat_keys":1.0`), 1) },
		"a key in capitals":     func(b []byte) []byte { return bytes.Replace(b, []byte(`"code":`), []byte(`"Code":`), 1) },
		"trailing data":         func(b []byte) []byte { return append(append([]byte(nil), b...), []byte(" {}")...) },
		"a missing field":       func(b []byte) []byte { return bytes.Replace(b, []byte(`"seat_keys":1,`), nil, 1) },
		"a control character":   func(b []byte) []byte { return bytes.Replace(b, []byte("tools home"), []byte("tools\\u0007home"), 1) },
		"another schema":        func(b []byte) []byte { return bytes.Replace(b, []byte(Schema), []byte("ataniq.control-card/2"), 1) },
		"a string for a number": func(b []byte) []byte { return bytes.Replace(b, []byte(`"seat_keys":1`), []byte(`"seat_keys":"1"`), 1) },
	} {
		if _, err := Decode(mutate(good)); err == nil {
			t.Errorf("%s: accepted", name)
		} else {
			refusedWith(t, err, record.CodeRecordInvalid, name)
		}
	}
	over := append(append([]byte(nil), good[:len(good)-1]...), bytes.Repeat([]byte(" "), MaxCardBytes)...)
	_, err := Decode(append(over, '}'))
	refusedWith(t, err, record.CodeRecordTooLarge, "a card over the cap")
	if _, err := Decode(nil); err == nil {
		t.Error("an empty card was accepted")
	}
	if _, err := Encode(Card{}); err == nil {
		t.Error("the zero card was encoded")
	}
}

// The content of every field: a value of another form is refused.
func TestContentIsChecked(t *testing.T) {
	cases := map[string]func(*Card){
		"another schema":                func(c *Card) { c.Schema = "x" },
		"a pending id":                  func(c *Card) { c.ID = "ap-20261128-0001" },
		"no id":                         func(c *Card) { c.ID = "" },
		"no home name":                  func(c *Card) { c.Home.Name = "" },
		"a home name with a new line":   func(c *Card) { c.Home.Name = "a\nb" },
		"a home name that is not ASCII": func(c *Card) { c.Home.Name = "h‮ome" },
		"a short gate":                  func(c *Card) { c.Home.Gate = c.Home.Gate[:63] },
		"a bad account":                 func(c *Card) { c.Desk.Account = "Desk Owner" },
		"a bad principal":               func(c *Card) { c.Desk.Principal = "desk owner" },
		"no time":                       func(c *Card) { c.Requested = "" },
		"a time with an offset":         func(c *Card) { c.Requested = "2026-11-28T10:42:07+00:00" },
		"no seat key":                   func(c *Card) { c.SeatKeys = 0 },
		"a session opened after":        func(c *Card) { c.Desk.Conn.Opened = "2026-11-28T10:42:08Z" },
		"a short nonce":                 func(c *Card) { c.Desk.Conn.Nonce = hexRun("5c", 7) },
		"no connection count":           func(c *Card) { c.Desk.Conn.Count = 0 },
		"no target":                     func(c *Card) { c.Window.Targets = nil },
		"17 targets": func(c *Card) {
			for i := 0; i < 16; i++ {
				c.Window.Targets = append(c.Window.Targets, Target{Lead: sampleLead("p"+strings.Repeat("x", i), "1"), Launch: sampleLaunch("1", "aa")})
			}
		},
		"a lead twice":                   func(c *Card) { c.Window.Targets[1].Lead = c.Window.Targets[0].Lead },
		"a bad authority":                func(c *Card) { c.Window.Targets[0].Lead.Authority = "abc" },
		"a project with space":           func(c *Card) { c.Window.Targets[0].Lead.Project = "to ols" },
		"a generation of 01":             func(c *Card) { c.Window.Targets[0].Lead.Generation = "01" },
		"a role epoch of -1":             func(c *Card) { c.Window.Targets[0].Launch.RoleEpoch = "-1" },
		"a short intent":                 func(c *Card) { c.Window.Targets[0].Launch.Intent = "a3f09c" },
		"no operation":                   func(c *Card) { c.Window.Ops = nil },
		"an operation twice":             func(c *Card) { c.Window.Ops = []string{OpStop, OpStop} },
		"operations out of order":        func(c *Card) { c.Window.Ops = []string{OpStart, OpStop} },
		"another operation":              func(c *Card) { c.Window.Ops = []string{"kill"} },
		"an idle limit of 0":             func(c *Card) { c.Window.IdleSeconds = 0 },
		"idle over absolute":             func(c *Card) { c.Window.IdleSeconds = c.Window.AbsoluteSeconds + 1 },
		"an absolute over a day":         func(c *Card) { c.Window.AbsoluteSeconds = MaxWindowSeconds + 1 },
		"a close before the request":     func(c *Card) { c.Window.ClosesBy = c.Requested },
		"a last close with no reason":    func(c *Card) { c.Window.LastClosed.Reason = "" },
		"a last close after the request": func(c *Card) { c.Window.LastClosed.At = "2026-11-28T10:42:08Z" },
		"a negative held":                func(c *Card) { c.Window.Held = -1 },
	}
	for name, change := range cases {
		c := mustDecode(t, mustEncode(t, sampleWindow()))
		change(&c)
		if _, err := Encode(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	renew := map[string]func(*Card){
		"no epoch":            func(c *Card) { c.Renew.Epoch = 0 },
		"an opening after":    func(c *Card) { c.Renew.Opened = "2026-11-28T10:42:08Z" },
		"a queue of 0":        func(c *Card) { c.Renew.Queued[0].Count = 0 },
		"a queued lead twice": func(c *Card) { c.Renew.Queued = append(c.Renew.Queued, c.Renew.Queued[0]) },
	}
	for name, change := range renew {
		c := mustDecode(t, mustEncode(t, sampleRenew()))
		change(&c)
		if _, err := Encode(c); err == nil {
			t.Errorf("a renewal with %s was accepted", name)
		}
	}
	// A renewal may queue nothing; the list is then empty and present.
	c := mustDecode(t, mustEncode(t, sampleRenew()))
	c.Renew.Queued = []Queued{}
	if b := mustEncode(t, c); !bytes.Contains(b, []byte(`"queued":[]`)) {
		t.Errorf("an empty queue is written %s", b)
	}
	start := map[string]func(*Card){
		"a window opened after the request": func(c *Card) { c.Start.WindowOpened = "2026-11-28T10:44:31Z" },
		"no window epoch":                   func(c *Card) { c.Start.WindowEpoch = 0 },
		"a bad home":                        func(c *Card) { c.Start.Key.Home = "x" },
		"no binding id":                     func(c *Card) { c.Start.Head.BindingID = "" },
		"a bad profile digest":              func(c *Card) { c.Start.ProfileDigest = "x" },
		"a bad definition digest":           func(c *Card) { c.Start.Definition.SHA256 = "x" },
		"a bad outcome":                     func(c *Card) { c.Start.Supersedes.Outcome = "Stopped" },
		"a workspace with a new line":       func(c *Card) { c.Start.Workspace = "a\nb" },
		"no budget":                         func(c *Card) { c.Start.Budget = "" },
		"a bad provider":                    func(c *Card) { c.Start.Provider.Name = "" },
		"a capital in the name":             func(c *Card) { c.Start.Provider.Name = "Example" },
		"a capital in the class":            func(c *Card) { c.Start.Provider.Class = "Ask" },
		"no mode":                           func(c *Card) { c.Start.Provider.PermissionMode = "" },
		"a spaced mode":                     func(c *Card) { c.Start.Provider.PermissionMode = "a b" },
		"an underscore in the mode":         func(c *Card) { c.Start.Provider.PermissionMode = "a_b" },
		"a letter outside ASCII":            func(c *Card) { c.Start.Provider.PermissionMode = "a\u212ab" },
		"a mode of 33 bytes":                func(c *Card) { c.Start.Provider.PermissionMode = strings.Repeat("A", 33) },
	}
	for name, change := range start {
		c := mustDecode(t, mustEncode(t, sampleStart()))
		change(&c)
		if _, err := Encode(c); err == nil {
			t.Errorf("a start with %s was accepted", name)
		}
	}
	// The mode is the provider's own name: a capital is kept, byte for byte.
	for _, mode := range []string{"sampleEdits", "ABCDEFGHIJKLMNOPQRSTUVWXYZ-a0z9b"} {
		c := sampleStart()
		c.Start.Provider.PermissionMode = mode
		if got := mustDecode(t, mustEncode(t, c)).Start.Provider.PermissionMode; got != mode {
			t.Errorf("the mode %q came back as %q", mode, got)
		}
	}
	// The card is not larger than its cap in the worst case of its caps.
	big := sampleRenew()
	for i := 0; i < MaxTargets-2; i++ {
		l := sampleLead("p"+strings.Repeat("x", i+1), "1")
		big.Window.Targets = append(big.Window.Targets, Target{Lead: l, Launch: sampleLaunch("1", "aa")})
	}
	if b := mustEncode(t, big); len(b) > MaxCardBytes/2 {
		t.Errorf("a card of 16 targets is %d bytes, over half the cap", len(b))
	}
}

// Nothing in a refusal repeats a byte the card brought.
func TestRefusalsHoldNoCardBytes(t *testing.T) {
	c := sampleWindow()
	c.Home.Name = "secret-\x07-name"
	_, err := Encode(c)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("the refusal is %v", err)
	}
	_, err = Decode([]byte(`{"schema":"secret-schema"}`))
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("the refusal is %v", err)
	}
}

// helpers

func withKind(c Card, kind string) Card { c.Kind = kind; return c }

func withBlock(c Card, f func(*Card)) Card {
	if c.Desk.Conn != nil {
		conn := *c.Desk.Conn
		c.Desk.Conn = &conn
	}
	f(&c)
	return c
}

func mustDecode(t testing.TB, b []byte) Card {
	t.Helper()
	c, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// recordBytes writes a card with no check, so that a test can write one the
// checks would refuse.
func recordBytes(t testing.TB, c Card) []byte {
	t.Helper()
	b, err := record.Marshal(&c, "card")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// leafCount counts the leaf fields of v that a card holds: the fields of its
// structs and the elements of its lists, nil pointers not entered.
func leafCount(v reflect.Value) int {
	n := 0
	walkLeaves(v, "", func(string, reflect.Value) { n++ })
	return n
}

// mutateLeaf changes the i-th leaf of v to another value and returns its path.
func mutateLeaf(v reflect.Value, i int) string {
	var path string
	n := 0
	walkLeaves(v, "", func(p string, leaf reflect.Value) {
		if n == i {
			path = p
			switch leaf.Kind() {
			case reflect.String:
				leaf.SetString(leaf.String() + "x")
			case reflect.Int:
				leaf.SetInt(leaf.Int() + 1)
			case reflect.Bool:
				leaf.SetBool(!leaf.Bool())
			default:
				panic("a leaf of kind " + leaf.Kind().String())
			}
		}
		n++
	})
	return path
}

func walkLeaves(v reflect.Value, path string, fn func(string, reflect.Value)) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			walkLeaves(v.Elem(), path, fn)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			walkLeaves(v.Index(i), path+"[]", fn)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			p := name
			if path != "" {
				p = path + "." + name
			}
			walkLeaves(v.Field(i), p, fn)
		}
	default:
		fn(path, v)
	}
}

// typePaths lists the path of every leaf field of a type.
func typePaths(t reflect.Type, path string) []string {
	switch t.Kind() {
	case reflect.Pointer:
		return typePaths(t.Elem(), path)
	case reflect.Slice:
		return typePaths(t.Elem(), path+"[]")
	case reflect.Struct:
		var out []string
		for i := 0; i < t.NumField(); i++ {
			name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			p := name
			if path != "" {
				p = path + "." + name
			}
			out = append(out, typePaths(t.Field(i).Type, p)...)
		}
		return out
	}
	return []string{path}
}

// flatten puts the path of every leaf of decoded JSON in have; a list adds [].
func flatten(v any, path string, have map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			flatten(e, p, have)
		}
	case []any:
		if len(x) == 0 {
			have[path+"[]"] = true
		}
		for _, e := range x {
			flatten(e, path+"[]", have)
		}
	default:
		have[path] = true
	}
}

func seqBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*37 + 11)
	}
	return b
}

// counter is a reader whose every four bytes are the next number, so that
// the 30 bits each code takes are all different.
type counter struct{ n uint32 }

func (c *counter) Read(p []byte) (int, error) {
	for i := 0; i+4 <= len(p); i += 4 {
		c.n++
		p[i], p[i+1], p[i+2], p[i+3] = byte(c.n>>24), byte(c.n>>16), byte(c.n>>8), byte(c.n)
	}
	return len(p) / 4 * 4, nil
}

type constReader struct{}

func (constReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0x55
	}
	return len(p), nil
}

// WebAuthn helpers: the real verifier on assertions of a test authenticator.

const (
	rpID   = "seat.example.test"
	origin = "https://seat.example.test"
)

func pairedCredential(t testing.TB) (*webauthntest.Authenticator, credkind.Credential) {
	t.Helper()
	a, err := webauthntest.New(rpID, origin)
	if err != nil {
		t.Fatal(err)
	}
	reg := a.Create(bytes.Repeat([]byte{9}, 32))
	cred, err := credkind.Register(credkind.RegistrationInput{RPID: rpID, CredentialID: reg.CredentialID, SPKI: reg.PublicKey, AuthenticatorData: reg.AuthenticatorData})
	if err != nil {
		t.Fatal(err)
	}
	return a, cred
}

func assertionOf(t testing.TB, a *webauthntest.Authenticator, challenge []byte) credkind.AssertionInput {
	t.Helper()
	as, err := a.Get(challenge)
	if err != nil {
		t.Fatal(err)
	}
	return credkind.AssertionInput{CredentialID: as.CredentialID, ClientDataJSON: as.ClientDataJSON, AuthenticatorData: as.AuthenticatorData, Signature: as.Signature}
}

func expect(challenge []byte) credkind.Expect {
	return credkind.Expect{Challenge: challenge, Origin: origin, RPID: rpID}
}

func TestKeyAddStrict(t *testing.T) {
	for name, change := range map[string]func(*Card){
		"desk":                       func(c *Card) { c.Desk = sampleDesk(false) },
		"connection":                 func(c *Card) { c.Desk.Conn = sampleConn() },
		"missing block":              func(c *Card) { c.AddKey = nil },
		"extra block":                func(c *Card) { c.Unlock = sampleUnlock().Unlock },
		"removal":                    func(c *Card) { c.RemoveKeyID = c.AddKey.ID },
		"add on unlock":              func(c *Card) { k := c.AddKey; *c = sampleUnlock(); c.AddKey = k },
		"unknown kind":               func(c *Card) { c.Kind = "key-new" },
		"blank principal":            func(c *Card) { c.AddKey.Principal = " " },
		"desk principal":             func(c *Card) { c.AddKey.Principal = "desk:owner" },
		"wrong id":                   func(c *Card) { c.AddKey.ID = hexRun("ac", 8) },
		"short credential digest":    func(c *Card) { c.AddKey.CredentialSHA256 = "ab" },
		"key digest":                 func(c *Card) { c.AddKey.KeySHA256 = hexRun("CD", 32) },
		"wrong word count":           func(c *Card) { c.AddKey.Words = c.AddKey.Words[:7] },
		"bad word":                   func(c *Card) { c.AddKey.Words[0] = "A" },
		"unknown claim":              func(c *Card) { c.AddKey.Kind = "security-key" },
		"bad aaguid":                 func(c *Card) { c.AddKey.AAGUID = "1234" },
		"backup without eligibility": func(c *Card) { c.AddKey.BackupState, c.AddKey.BackupEligible = true, false },
		"late":                       func(c *Card) { c.AddKey.Expires = "2026-11-28T10:47:08Z" },
		"early":                      func(c *Card) { c.AddKey.Expires = "2026-11-28T10:47:06Z" },
	} {
		c := sampleKeyAdd()
		change(&c)
		_, err := Encode(c)
		refusedWith(t, err, record.CodeRecordInvalid, name)
		_, err = Decode(recordBytes(t, c))
		refusedWith(t, err, record.CodeRecordInvalid, name)
	}
	c := sampleKeyAdd()
	empty := bytes.Replace(mustEncode(t, c), []byte(`"principal":"seat-1"`), []byte(`"principal":""`), 1)
	_, err := Decode(empty)
	refusedWith(t, err, record.CodeRecordInvalid, "explicit empty add_key.principal")
	c.AddKey.AAGUID = ""
	good := string(mustEncode(t, c))
	mustDecode(t, []byte(good))
	for _, bad := range []string{"", `"unknown":false,`, `"backup_state":null,`, `"backup_state":false,"backup_state":true,`} {
		_, err := Decode([]byte(strings.Replace(good, `"backup_state":false,`, bad, 1)))
		refusedWith(t, err, record.CodeRecordInvalid, bad)
	}
}

func TestSkillBindingCodec(t *testing.T) {
	c := sampleStart()
	c.Start.Skills = &Skills{InstructionSHA256: strings.Repeat("a", 64), Packs: []SkillPack{{Name: "sample", SHA256: strings.Repeat("b", 64)}}}
	raw := mustEncode(t, c)
	decoded := mustDecode(t, raw)
	if !reflect.DeepEqual(c, decoded) {
		t.Fatalf("round trip: %+v", decoded.Start.Skills)
	}
	d := mustDigest(t, c)
	c.Start.Skills.Packs[0].SHA256 = strings.Repeat("c", 64)
	if mustDigest(t, c) == d {
		t.Fatal("pack hash not bound")
	}
	c.Start.Skills.Packs[0].Name = ""
	if _, err := Encode(c); err == nil {
		t.Fatal("empty pack name accepted")
	}
}
