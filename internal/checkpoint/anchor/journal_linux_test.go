package anchor

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

func directory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	check(t, os.Chmod(dir, 0700))
	return dir
}
func content(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	check(t, err)
	return b
}

func TestRefusalsPreserveJournal(t *testing.T) {
	dir := directory(t)
	cfg := config(2)
	s, err := Create(dir, cfg)
	check(t, err)
	k, other := key("broker"), key("other")
	check(t, s.Enroll(k.pub()))
	refuse := func(b []byte, want Code) {
		t.Helper()
		j, tip := content(t, dir, journalName), content(t, dir, tipName)
		advance(t, s, b, want)
		if !bytes.Equal(j, content(t, dir, journalName)) || !bytes.Equal(tip, content(t, dir, tipName)) {
			t.Fatal("refusal changed journal")
		}
	}
	r := record(10, nil)
	first := signed(t, k, r)
	refuse(signed(t, k, record(12, &r.Mark)), Conflict)
	refuse(signed(t, other, r), UnknownKey)
	// Address the enrolled slot but sign with a different key.
	forged := r
	forged.Format, forged.BrokerKeyID = recordFormat, k.KeyID()
	b, err := sign(&forged, &forged.Signature, other.Sign)
	check(t, err)
	refuse(b, Malformed)
	// The signature's stated ID is also untrusted.
	forged.Signature.KeyID = k.KeyID()
	b, err = canonical(forged)
	check(t, err)
	refuse(b, Malformed)
	a := advance(t, s, first, "")
	j := content(t, dir, journalName)
	if !bytes.Equal(advance(t, s, first, ""), a) || !bytes.Equal(j, content(t, dir, journalName)) {
		t.Fatal("repeat appended")
	}
	for _, tc := range []struct {
		name   string
		change func(*Record)
		want   Code
	}{
		{"lower sequence", func(q *Record) { q.Seq = 9 }, Behind},
		{"different head at same sequence", func(q *Record) { q.Seq = 10 }, Conflict},
		{"lower generation", func(q *Record) { q.Generation-- }, Behind},
		{"wrong previous head", func(q *Record) { q.Previous = &Mark{10, q.Head} }, Conflict},
		{"wrong previous seq", func(q *Record) { q.Previous = &Mark{9, r.Head} }, Conflict},
		{"missing previous", func(q *Record) { q.Previous = nil }, Conflict},
		{"wrong epoch", func(q *Record) { q.Epoch++ }, Malformed},
		{"near repeat", func(q *Record) { *q = r; q.Time = "2026-01-03T03:04:05Z" }, Conflict},
	} {
		t.Run(tc.name, func(t *testing.T) { q := record(12, &r.Mark); tc.change(&q); refuse(signed(t, k, q), tc.want) })
	}
	refuse(append(bytes.Clone(first), ' '), Malformed)
	q := record(12, &r.Mark)
	second := signed(t, k, q)
	receipt := advance(t, s, second, "")
	refuse(signed(t, k, record(13, &q.Mark)), Capacity)
	check(t, s.Close())
	s, err = Open(dir, cfg)
	check(t, err)
	if !bytes.Equal(advance(t, s, second, ""), receipt) {
		t.Fatal("replay changed receipt")
	}
	st, err := s.Status(k.KeyID())
	check(t, err)
	if st != (Status{Mark: q.Mark, Generation: q.Generation, Time: q.Time, Count: 2}) {
		t.Fatal(st)
	}
	check(t, s.Retire(k.KeyID()))
	check(t, s.Close())
	s, err = Open(dir, cfg)
	check(t, err)
	defer s.Close()
	refuse(second, UnknownKey)
	if err := s.Enroll(k.pub()); !errors.Is(err, ErrEnrolled) {
		t.Fatal(err)
	}
}

// failAt injects a partial physical write, a failed sync, or a failed rename.
// The step names distinguish the two directory syncs on either side of rename.
func failAt(step string, dir string) diskIO {
	o := localIO
	failure := errors.New("simulated storage error")
	o.write = func(f *os.File, b []byte) (int, error) {
		if "write "+f.Name() == step {
			n, err := f.Write(b[:len(b)/2])
			return n, errors.Join(failure, err)
		}
		return localIO.write(f, b)
	}
	dirs := 0
	o.sync = func(f *os.File) error {
		name := f.Name()
		if name == dir {
			dirs++
			name = []string{"stage directory", "publication directory", "final directory"}[dirs-1]
		}
		if "sync "+name == step {
			return failure
		}
		return localIO.sync(f)
	}
	o.rename = func(old int, a string, newfd int, b string) error {
		if step == "rename" {
			return failure
		}
		return localIO.rename(old, a, newfd, b)
	}
	return o
}

func TestCrashAtAppend(t *testing.T) {
	for _, step := range []string{"write pending", "sync pending", "sync stage directory", "write journal", "sync journal", "rename", "sync publication directory"} {
		t.Run(step, func(t *testing.T) {
			dir := directory(t)
			cfg := config(1)
			s, err := Create(dir, cfg)
			check(t, err)
			k := key("broker")
			check(t, s.Enroll(k.pub()))
			wire := signed(t, k, record(5, nil))
			s.log.(*disk).io = failAt(step, dir)
			a, err := s.Advance(wire)
			if a != nil || !errors.Is(err, ErrBroken) {
				t.Fatalf("failed advance returned %s, %v", a, err)
			}
			_, advanceErr := s.Advance(wire)
			_, statusErr := s.Status(k.KeyID())
			_, readErr := s.Read(k.KeyID(), Challenge{1})
			for _, err := range []error{advanceErr, statusErr, readErr, s.Enroll(k.pub()), s.Retire(k.KeyID())} {
				if !errors.Is(err, ErrBroken) {
					t.Fatalf("missing latch: %v", err)
				}
			}
			check(t, s.Close())
			s, err = Open(dir, cfg)
			check(t, err)
			defer s.Close()
			st, err := s.Status(k.KeyID())
			check(t, err)
			want := uint64(0)
			if step == "sync publication directory" {
				want = 1
			}
			if st.Count != want {
				t.Fatalf("recovered count %d, want %d", st.Count, want)
			}
			receipt := advance(t, s, wire, "")
			a, err = s.Advance(wire)
			check(t, err)
			if !bytes.Equal(a, receipt) {
				t.Fatal("retry differs")
			}
			st, err = s.Status(k.KeyID())
			check(t, err)
			if st.Count != 1 || st.Mark != record(5, nil).Mark {
				t.Fatal(st)
			}
		})
	}
}

func TestInterruptedCreate(t *testing.T) {
	for _, step := range []string{"write pending", "sync pending", "sync stage directory", "sync journal", "sync publication directory", "rename", "sync final directory"} {
		t.Run(step, func(t *testing.T) {
			dir := directory(t)
			cfg := config(0)
			s, err := start(dir, cfg, true, failAt(step, dir))
			if err == nil {
				s.Close()
				t.Fatal("missing failure")
			}
			s, err = Open(dir, cfg)
			if errors.Is(err, fs.ErrNotExist) {
				s, err = Create(dir, cfg)
			}
			check(t, err)
			defer s.Close()
			check(t, s.Enroll(key("broker").pub()))
		})
	}
}

func TestDamagedJournal(t *testing.T) {
	for _, damage := range []string{"partial frame", "whole frame", "extra bytes", "damaged byte", "missing tip", "wrong epoch", "wrong key", "inner signature", "inner receipt", "false predecessor"} {
		t.Run(damage, func(t *testing.T) {
			dir := directory(t)
			cfg := config(0)
			s, err := Create(dir, cfg)
			check(t, err)
			if locked, err := Open(dir, cfg); err == nil {
				locked.Close()
				t.Fatal("second writer opened")
			}
			k := key("broker")
			check(t, s.Enroll(k.pub()))
			q := record(1, nil)
			advance(t, s, signed(t, k, q), "")
			check(t, s.Close())
			b := content(t, dir, journalName)
			switch damage {
			case "whole frame":
				b = b[:bytes.IndexByte(b, '\n')+1]
			case "partial frame":
				b = b[:len(b)-1]
			case "extra bytes":
				b = append(b, '!')
			case "damaged byte":
				b[1] ^= 1
			case "missing tip":
				check(t, os.Remove(filepath.Join(dir, tipName)))
			case "wrong epoch":
				cfg.Epoch++
			case "wrong key":
				cfg.Authority = key("other").PrivateKey
			default:
				// Re-sign the enclosing journal and its tip. Replay must
				// independently prove the record, receipt and predecessor.
				idx := bytes.IndexByte(b, '\n') + 1
				var f frame
				check(t, decode(b[idx:len(b)-1], &f))
				switch damage {
				case "inner signature":
					var r Record
					check(t, decode(f.Operation.Record, &r))
					r.Signature = &rbsig.EdSignature{}
					f.Operation.Record, err = canonical(r)
				case "inner receipt":
					var a AdvanceAnswer
					check(t, decode(f.Operation.Receipt, &a))
					a.StoreSeq++
					f.Operation.Receipt, err = sign(&a, &a.Signature, s.sign)
				case "false predecessor":
					f.Previous = rbjson.ByteDigest(nil)
				}
				check(t, err)
				line, err := sign(&f, &f.Signature, s.sign)
				check(t, err)
				check(t, os.WriteFile(filepath.Join(dir, tipName), line, 0600))
				b = append(append(b[:idx], line...), '\n')
			}
			check(t, os.WriteFile(filepath.Join(dir, journalName), b, 0600))
			if opened, err := Open(dir, cfg); !errors.Is(err, ErrDamaged) {
				if opened != nil {
					opened.Close()
				}
				t.Fatalf("want ErrDamaged, got %v", err)
			}
		})
	}
}
