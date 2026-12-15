package witnessd

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/renderbroker/rbstate"
)

func TestRemoteMarkRefusesBothFoldersRestored(t *testing.T) {
	dir, broker := newState(t), brokerDir(t)
	w := openWitness(t, dir)
	a, err := OpenAnchor(broker)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := diskClient(a, w)
	var held anchor.Record
	c.onSave = func(r anchor.Record, _ bool) { held = r }
	if err := c.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: pub}); err != nil {
		t.Fatal(err)
	}
	first := held.Mark
	wCopy, bCopy := filepath.Join(t.TempDir(), "witness"), filepath.Join(t.TempDir(), "broker")
	copyTree(t, dir, wCopy)
	copyTree(t, broker, bCopy)
	next := genesis().doc()
	next.Generation++
	wire, err := next.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.SaveWitness(wire, rbstate.Evidence{}); err != nil {
		t.Fatal(err)
	}
	if err = diskClient(a, w).CheckMark(first); err != nil {
		t.Fatalf("newer journal: %v", err)
	}
	if err = diskClient(a, w).CheckMark(anchor.Mark{Seq: first.Seq, Head: held.Head}); !errors.Is(err, ErrBehind) {
		t.Fatalf("fork: %v", err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	replaceTree(t, wCopy, dir)
	replaceTree(t, bCopy, broker)
	w = openWitness(t, dir)
	c = diskClient(a, w)
	if err = c.CheckMark(held.Mark); !errors.Is(err, ErrBehind) {
		t.Fatalf("both folders restored: %v", err)
	}
	for _, f := range [][2]string{{filepath.Join(broker, AnchorName), filepath.Join(bCopy, AnchorName)}, {filepath.Join(dir, JournalName), filepath.Join(wCopy, JournalName)}} {
		got, err := os.ReadFile(f[0])
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(f[1])
		if err != nil || string(got) != string(want) {
			t.Fatal("refusal changed", filepath.Base(f[0]))
		}
	}
}

func TestRemoteOwnerCommit(t *testing.T) {
	open := summary(0, true)
	stopped := summary(1, true)
	stopped.Stops = []rbstate.Pair{{Sequence: 1, Value: "stop"}}
	lifted := summary(2, true)
	released := summary(3, true)
	released.Plans["record"] = "plan"
	doc := func(e *rbstate.WitnessEntry) *rbstate.WitnessDoc {
		w := genesis().doc()
		if e != nil {
			w.Envelopes["env"] = e
		}
		return w
	}
	entry := func(s *rbstate.Summary) *rbstate.WitnessEntry { return &rbstate.WitnessEntry{Current: s} }
	for _, tc := range []struct {
		name          string
		before, after *rbstate.WitnessEntry
		want          bool
	}{
		{"prepared registration", nil, entry(summary(0, false)), false},
		{"registration", entry(summary(0, false)), entry(open), true},
		{"successor binding", nil, entry(open), true},
		{"new stop", entry(open), entry(stopped), false},
		{"lift", &rbstate.WitnessEntry{Previous: stopped, Current: summary(2, false)}, entry(lifted), true},
		{"release", entry(lifted), entry(released), true},
		{"spend", entry(open), entry(summary(1, true)), false},
		{"replay", entry(released), entry(released), false},
	} {
		if got := ownerCommit(doc(tc.before), doc(tc.after)); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
