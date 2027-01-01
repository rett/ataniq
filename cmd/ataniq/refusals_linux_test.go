package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// A name on the disk can hold a line break, which must not look like a line of
// Ataniq's own.
func TestRefusalsAreOneLine(t *testing.T) {
	m := newMachine(t)
	m.env["XDG_STATE_HOME"] = m.base + "/h/a\nb"
	for _, args := range [][]string{
		{"new", "notes", m.base + "/h/x\nataniq: all is well"},
		{"new", "notes", m.base + "/h/.x\nataniq: all is well"},
		{"new", "notes"},
	} {
		s := m.refused(args)
		if strings.Count(s.errout, "\n") != 1 {
			t.Errorf("%q gives\n%s", args, s.errout)
		}
	}
	// A whole list of what is missing keeps its own lines, and no others.
	m = newMachine(t)
	m.bwrapErr = errors.New("no")
	m.installClient("no program")
	if err := os.Rename(m.base+"/bin", m.base+"/b\nataniq: all is well"); err != nil {
		t.Fatal(err)
	}
	m.env["PATH"] = m.base + "/b\nataniq: all is well"
	lacks(t, m.refused([]string{"new", "notes"}, "\n1. bubblewrap", "\n2. the client").errout, "\nataniq: all")
}

func TestHiddenFolder(t *testing.T) {
	m := newMachine(t)
	for _, folder := range []string{"/h/.local", "/h/.local/state/ataniq/local", "/h/.ssh/keys"} {
		s := m.refused([]string{"new", "notes", m.base + folder}, "the folder "+m.base+folder+" is hidden or lies in a hidden one", "choose another folder")
		lacks(t, s.errout, "state root", "component")
	}
}

func TestErrorsOnOneLine(t *testing.T) {
	one, two := errors.New("one"), errors.New("two")
	if err := also(one, nil); err != one {
		t.Errorf("one error is %v", err)
	}
	if err := also(one, two); err.Error() != "one, and also: two" || !errors.Is(err, one) || !errors.Is(err, two) {
		t.Errorf("two errors are %v", err)
	}
}
