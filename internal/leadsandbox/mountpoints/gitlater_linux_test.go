//go:build linux

package mountpoints

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/profile"
)

// newLaterFixture is an agent that was made and started without a .git, and has
// one now.
func newLaterFixture(t *testing.T) *fixture {
	t.Helper()
	f := newPlainFixture(t, false)
	f.prepare()
	f.fakeClone(true)
	f.in.GitMeta = f.layout().GitMeta()
	return f
}

func (f *fixture) read(p string) string {
	f.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

// ready checks that a start accepts everything as it is now.
func (f *fixture) ready() {
	f.t.Helper()
	if rep := f.plainFolder(uint32(os.Getuid())); !rep.OK() {
		f.t.Fatal(rep.Err())
	}
	if rep := f.check(); !rep.OK() {
		f.t.Fatal(rep.Err())
	}
	if err := f.sources(); err != nil {
		f.t.Fatal(err)
	}
}

func TestAddGitMetaIsPreparesCopy(t *testing.T) {
	fill := func(f *fixture) {
		f.write(f.tree+"/.git/hooks/pre-commit", "#!/bin/sh\n")
		f.write(f.tree+"/.git/info/attributes", "* text\n")
		f.symlink("/nowhere", f.tree+"/.git/info/planted")
	}
	first := newPlainFixture(t, true)
	fill(first)
	first.prepare()

	f := newLaterFixture(t)
	fill(f)
	before := listing(t, f.tree)
	if err := AddGitMeta(f.in); err != nil {
		t.Fatal(err)
	}
	sameListing(t, before, listing(t, f.tree))
	sameListing(t, listing(t, first.gitMeta), listing(t, f.gitMeta))
	f.ready()
	f.prepare()
}

func TestAddGitMetaMakesOnlyHooks(t *testing.T) {
	f := newLaterFixture(t)
	f.fakeClone(false)
	before := listing(t, f.tree)
	if err := AddGitMeta(f.in); err != nil {
		t.Fatal(err)
	}
	f.ready()
	if err := os.Remove(f.tree + "/.git/hooks"); err != nil { // which wants it empty
		t.Fatal(err)
	}
	sameListing(t, before, listing(t, f.tree))
}

// Each case is refused, and nothing is written anywhere.
func TestAddGitMetaRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *fixture, git string)
		kind  error
	}{
		{"no .git", func(f *fixture, git string) { f.remove(git) }, ErrPlainFolder},
		{"a .git file", func(f *fixture, git string) { f.remove(git); f.write(git, "gitdir: /elsewhere\n") }, ErrPlainFolder},
		{"a .git link", func(f *fixture, git string) {
			mustRename(f.t, git, f.out+"/real.git")
			f.symlink(f.out+"/real.git", git)
		}, ErrSymlink},
		{"a commondir", func(f *fixture, git string) { f.write(git+"/commondir", "../x\n") }, ErrPlainFolder},
		{"an include", func(f *fixture, git string) { f.write(git+"/config", "[core]\n[include]\n\tpath = ../x\n") }, ErrInclude},
		{"an includeIf", func(f *fixture, git string) {
			f.write(git+"/config", "[IncludeIf \"gitdir:/\"]\n\tpath = ../x\n")
		}, ErrInclude},
		{"a config link", func(f *fixture, git string) { f.remove(git + "/config"); f.symlink(f.out+"/x", git+"/config") }, ErrSymlink},
		{"a config FIFO", func(f *fixture, git string) {
			f.remove(git + "/config")
			if err := unix.Mkfifo(git+"/config", 0o600); err != nil {
				f.t.Fatal(err)
			}
		}, ErrWrongType},
		{"a config with another name", func(f *fixture, git string) {
			if err := os.Link(git+"/config", f.tree+"/second"); err != nil {
				f.t.Fatal(err)
			}
		}, ErrWrongType},
		{"a config that is too large", func(f *fixture, git string) {
			f.write(git+"/config", strings.Repeat("#", maxGitConfig+1))
		}, ErrUnreadable},
		{"no config", func(f *fixture, git string) { f.remove(git + "/config") }, ErrMissing},
		{"no info", func(f *fixture, git string) { f.remove(git + "/info") }, ErrMissing},
		{"an info link", func(f *fixture, git string) { f.remove(git + "/info"); f.symlink(f.out, git+"/info") }, ErrSymlink},
		{"an info file that is too large", func(f *fixture, git string) {
			f.write(git+"/info/exclude", strings.Repeat("#", maxInfoFile+1))
		}, ErrUnreadable},
		{"a hooks link", func(f *fixture, git string) { f.remove(git + "/hooks"); f.symlink(f.out, git+"/hooks") }, ErrSymlink},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newLaterFixture(t)
			c.setup(f, f.tree+"/.git")
			before := listing(t, f.base)
			wantKind(t, AddGitMeta(f.in), c.kind)
			wantKind(t, LookPlainFolder(f.in), c.kind)
			sameListing(t, before, listing(t, f.base))
		})
	}
}

// The look comes before Ataniq's own folders are made.
func TestLookPlainFolder(t *testing.T) {
	for _, git := range []bool{false, true} {
		f := newPlainFixture(t, git)
		f.remove(f.state)
		if err := LookPlainFolder(f.in); err != nil {
			t.Errorf("git %v: %v", git, err)
		}
		f.remove(f.tree)
		wantKind(t, LookPlainFolder(f.in), ErrMissing)
	}
	wantKind(t, LookPlainFolder(newFixture(t, profile.Runtimes()[0]).in), ErrInvalid)
}

func TestAddGitMetaWantsAPlainFolderWithGit(t *testing.T) {
	wantKind(t, AddGitMeta(newPlainFixture(t, false).in), ErrInvalid)
	f := newPlainFixture(t, true)
	f.in.GitMeta = ""
	wantKind(t, AddGitMeta(f.in), ErrInvalid)
}

// A copy that is there, whole or not, is never the one that is used.
func TestAddGitMetaNeverKeepsACopy(t *testing.T) {
	f := newLaterFixture(t)
	errStop := errors.New("ended here")
	beforeGitMetaMove = func() error { return errStop }
	err := AddGitMeta(f.in)
	beforeGitMetaMove = func() error { return nil }
	wantKind(t, err, ErrUnreadable)
	if _, err := os.Lstat(f.gitMeta); !os.IsNotExist(err) {
		t.Fatalf("an unfinished copy is in its place: %v", err)
	}

	for i, config := range []string{"[core]\n\ta = 1\n", "[core]\n\ta = 2\n"} {
		f.write(f.tree+"/.git/config", config)
		if err := AddGitMeta(f.in); err != nil {
			t.Fatal(err)
		}
		if got := f.read(f.gitMeta + "/config"); got != config {
			t.Errorf("call %d: the copy is %q, want %q", i, got, config)
		}
		f.ready()
	}
	if got := f.read(f.gitMeta + ".old-2/config"); got != "[core]\n\ta = 1\n" {
		t.Errorf("the first copy was not set aside: %q", got)
	}
}

func TestSetGitMetaAside(t *testing.T) {
	f := newPlainFixture(t, true)
	f.prepare()
	f.mkdir(f.gitMeta+".old-1", 0o700)
	f.mkdir(f.gitMeta+".tmp", 0o700)
	copied := listing(t, f.gitMeta)
	f.remove(f.tree + "/.git")
	f.in.GitMeta = ""
	before := listing(t, f.tree)
	for range 2 {
		if err := SetGitMetaAside(f.in); err != nil {
			t.Fatal(err)
		}
	}
	sameListing(t, copied, listing(t, f.gitMeta+".old-2"))
	for _, gone := range []string{f.gitMeta, f.gitMeta + ".tmp", f.gitMeta + ".old-4"} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is there: %v", gone, err)
		}
	}
	sameListing(t, before, listing(t, f.tree))
	f.ready()
}
