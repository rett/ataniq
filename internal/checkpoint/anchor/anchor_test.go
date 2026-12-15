package anchor

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

type testKey struct{ ed25519.PrivateKey }

func key(label string) testKey {
	seed := sha256.Sum256([]byte("anchor fixture " + label))
	return testKey{ed25519.NewKeyFromSeed(seed[:])}
}
func (k testKey) pub() ed25519.PublicKey                   { return k.Public().(ed25519.PublicKey) }
func (k testKey) KeyID() string                            { id, _ := rbsig.KeyID(k.pub()); return id }
func (k testKey) Sign(b []byte) (rbsig.EdSignature, error) { return rbsig.SignEd25519(k.PrivateKey, b) }
func config(limit int) Config                              { return Config{key("authority").PrivateKey, 7, limit} }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func record(seq int64, prev *Mark) Record {
	n := strconv.FormatInt(seq, 10)
	digest := rbjson.ByteDigest([]byte("document " + n))
	return Record{Epoch: 7, Mark: Mark{seq, rbjson.ByteDigest([]byte("head " + n))}, Generation: 4,
		WitnessDigest: &digest, Previous: prev, Time: "2026-01-02T03:04:05Z"}
}

func signed(t *testing.T, k testKey, r Record) []byte {
	t.Helper()
	b, err := SignRecord(k, r)
	check(t, err)
	return b
}
func advance(t *testing.T, s *Store, b []byte, want Code) []byte {
	t.Helper()
	answer, err := s.Advance(b)
	check(t, err)
	a, err := VerifyAdvance(key("authority").pub(), 7, b, answer)
	check(t, err)
	if a.Reason != want {
		t.Fatalf("reason %q, want %q", a.Reason, want)
	}
	return answer
}
func golden(t *testing.T, name string) [][]byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".jsonl")
	check(t, err)
	lines := bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n"))
	if len(lines) != 3 {
		t.Fatal("expected three vectors in", name)
	}
	return lines
}

func TestCanonicalVectors(t *testing.T) {
	k := key("broker")
	s, err := NewMemory(config(0))
	check(t, err)
	check(t, s.Enroll(k.pub()))
	records, receipts, refusals := golden(t, "records"), golden(t, "receipts"), golden(t, "refusals")
	var prev *Mark
	for i := range records {
		r := record(int64(i+1), prev)
		b := signed(t, k, r)
		if !bytes.Equal(b, records[i]) {
			t.Fatalf("record %d differs", i)
		}
		if _, err := VerifyRecord(k.pub(), records[i]); err != nil {
			t.Fatal(err)
		}
		answer := advance(t, s, b, "")
		if !bytes.Equal(answer, receipts[i]) {
			t.Fatalf("receipt %d differs", i)
		}
		candidate, signer, reason := r, k, Conflict
		switch i {
		case 0:
			candidate.Time = "2026-01-02T03:04:06Z"
		case 1:
			candidate.Generation--
			reason = Behind
		case 2:
			signer, reason = key("other"), UnknownKey
		}
		retry := signed(t, signer, candidate)
		if !bytes.Equal(advance(t, s, retry, reason), refusals[i]) {
			t.Fatalf("refusal %d differs", i)
		}
		if _, err := VerifyAdvance(key("authority").pub(), 7, b, refusals[i]); err == nil {
			t.Fatal("refusal accepted for another record")
		}
		prev = &r.Mark
	}
}

func TestReadAndCapacityAcrossSlots(t *testing.T) {
	s, err := NewMemory(config(1))
	check(t, err)
	k, other, authority := key("broker"), key("other"), key("authority")
	nonce := Challenge{1}
	read := func(want Code, empty bool) {
		t.Helper()
		b, err := s.Read(k.KeyID(), nonce)
		check(t, err)
		r, reason, err := VerifyRead(authority.pub(), k.pub(), 7, nonce, b)
		check(t, err)
		if reason != want || (r == nil) != empty {
			t.Fatalf("read %v %v", r, reason)
		}
		if r != nil && r.Mark != record(1, nil).Mark {
			t.Fatalf("wrong mark: %v", r)
		}
		for _, args := range []struct {
			a, k  testKey
			epoch uint64
			n     Challenge
		}{
			{authority, k, 7, Challenge{2}}, {authority, other, 7, nonce}, {other, k, 7, nonce}, {authority, k, 8, nonce},
		} {
			if _, _, err := VerifyRead(args.a.pub(), args.k.pub(), args.epoch, args.n, b); err == nil {
				t.Fatal("accepted mismatched read")
			}
		}
	}
	read(UnknownKey, true)
	check(t, s.Enroll(k.pub()))
	check(t, s.Enroll(other.pub()))
	if err := s.Enroll(k.pub()); !errors.Is(err, ErrEnrolled) {
		t.Fatal(err)
	}
	read("", true)
	r := record(1, nil)
	r.WitnessDigest = nil
	b := signed(t, k, r)
	want := advance(t, s, b, "")
	read("", false)
	advance(t, s, signed(t, other, record(2, nil)), Capacity)
	if got := advance(t, s, b, ""); !bytes.Equal(got, want) {
		t.Fatal("retry changed at capacity")
	}
	check(t, s.Retire(k.KeyID()))
	advance(t, s, b, UnknownKey)
	read(UnknownKey, true)
	if err := s.Enroll(k.pub()); !errors.Is(err, ErrEnrolled) {
		t.Fatal(err)
	}
}

func TestConcurrentRepeat(t *testing.T) {
	s, err := NewMemory(config(1))
	check(t, err)
	k := key("broker")
	check(t, s.Enroll(k.pub()))
	b := signed(t, k, record(1, nil))
	var wg sync.WaitGroup
	replies := make([][]byte, 12)
	for i := range replies {
		wg.Go(func() {
			answer, err := s.Advance(b)
			if err != nil {
				t.Error(err)
			}
			replies[i] = answer
		})
	}
	wg.Wait()
	for _, a := range replies {
		if !bytes.Equal(a, replies[0]) {
			t.Fatal("concurrent repeat differed")
		}
	}
	st, err := s.Status(k.KeyID())
	check(t, err)
	if st.Count != 1 {
		t.Fatal(st)
	}
}
