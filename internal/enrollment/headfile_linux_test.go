package enrollment

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cp "ataniq/internal/checkpoint"
)

func TestReadLaunchHead(t *testing.T) {
	t.Run("Absent", func(t *testing.T) {
		l := newLfix(t)
		head, found, err := ReadLaunchHead(l.bind)
		if err != nil || found || head != (cp.LaunchHead{}) {
			t.Fatalf("head %+v found %v err %v", head, found, err)
		}
	})
	t.Run("MatchesStore", func(t *testing.T) {
		l := newLfix(t)
		s := l.readyOpen(t, nil)
		first, found, err := ReadLaunchHead(l.bind)
		check(t, err)
		want, err := s.LaunchHead()
		check(t, err)
		if !found || first != want || first.Sequence != 0 {
			t.Fatalf("before a bind: head %+v found %v, the store %+v", first, found, want)
		}
		l.bindOK(t, s, reqID(1), "project")
		head, found, err := ReadLaunchHead(l.bind)
		check(t, err)
		want, err = s.LaunchHead()
		check(t, err)
		if !found || head != want || head.Sequence != 1 || head.LogID != first.LogID {
			t.Fatalf("after a bind: head %+v found %v, the store %+v", head, found, want)
		}
	})
	t.Run("DamagedRefused", func(t *testing.T) {
		l := newLfix(t)
		s := l.readyOpen(t, nil)
		l.bindOK(t, s, reqID(1), "project")
		good := contents(t, l.headPath())
		h, ok := parseLaunchHead(good)
		if !ok {
			t.Fatal("the store's head file does not parse")
		}
		short := h
		short.LogID = h.LogID[:31]
		other := filepath.Join(l.bind, "elsewhere")
		check(t, os.WriteFile(other, good, 0600))
		for name, damage := range map[string]func(){
			"31 hex":                func() { put(t, l.headPath(), formatLaunchHead(short)) },
			"leading zero sequence": func() { put(t, l.headPath(), []byte(h.LogID+" 01 "+h.ChainHash+"\n")) },
			"trailing byte":         func() { put(t, l.headPath(), append(bytes.Clone(good), 'x')) },
			"symlink": func() {
				check(t, os.Remove(l.headPath()))
				check(t, os.Symlink(other, l.headPath()))
			},
		} {
			damage()
			head, found, err := ReadLaunchHead(l.bind)
			var e *Error
			if !errors.As(err, &e) || found || head != (cp.LaunchHead{}) {
				t.Errorf("%s: head %+v found %v err %v", name, head, found, err)
			}
			check(t, os.Remove(l.headPath()))
			put(t, l.headPath(), good)
		}
	})
}
