package localagent

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Places finds an agent for a command that must work on a damaged one too. Only
// the places of the agent are set. Folder is "" when the record does not say it.
func (s *Store) Places(name string) (Agent, error) {
	if err := CheckName(name); err != nil {
		return Agent{}, err
	}
	t, err := s.openState(openTree)
	if errors.Is(err, fs.ErrNotExist) {
		return Agent{}, refuse(ErrNoAgent, "there is no agent %q", name)
	}
	if err != nil {
		return Agent{}, err
	}
	defer t.Close()
	r, err := s.readRecord(t, name)
	if errors.Is(err, ErrNoAgent) {
		return Agent{}, err
	}
	if err != nil || r.sealed().Seal != r.Seal {
		r = record{Name: name}
	}
	return s.places(r), nil
}

// Remove deletes an agent with all that Ataniq keeps for it, its login and
// its API key too, and never the folder that it works in. Nothing of the agent has to be whole. The
// caller knows that the agent does not run, and keeps it from being started.
//
// The record goes last. Until then the agent is in the list and cannot be
// started, and another Remove goes on from there.
func (s *Store) Remove(name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	t, unlock, err := s.change(name)
	if err != nil {
		return err
	}
	defer unlock()
	switch _, err := t.Lstat(recordFile(name)); {
	case errors.Is(err, fs.ErrNotExist):
		return refuse(ErrNoAgent, "there is no agent %q", name)
	case err != nil:
		return wrap(t.abs(recordFile(name)), err)
	}
	// The key goes first: it is worth more than all that follows.
	if err := t.dropKey(name); err != nil {
		return err
	}
	a, l := s.places(record{Name: name}), layout(s.state, name)
	remove := func(t *tree, all ...string) error {
		for _, p := range all {
			if err := t.removeAll(strings.TrimPrefix(p, t.path+"/")); err != nil {
				return err
			}
			if err := s.step("removed"); err != nil {
				return err
			}
		}
		return nil
	}
	run, err := openTree(s.runtime)
	if err == nil {
		defer run.Close()
		err = remove(run, a.Runtime, a.Egress)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The agent's own folders go before State with the lock that the caller has.
	// Without them nobody who finds State still there can start the agent.
	if err := remove(t, l.LeadDir(), l.Mirror(), l.Mailbox(), l.Published(), a.State, t.abs(recordFile(name))); err != nil {
		return err
	}
	s.dropClients(t)
	return nil
}

// dropClients deletes the copies of the client that no agent's record names, and
// what an interrupted copy left. When a record cannot be read, or belongs to a
// change that is not finished, it is not known which copies are needed, and none
// is deleted. The caller holds the lock.
//
// The change before it is done, so it reports no error: what stays is tried again
// after the next change.
func (s *Store) dropClients(t *tree) {
	all, err := s.list(t)
	if err != nil {
		return
	}
	needed := map[string]bool{}
	for _, e := range all {
		r, err := s.readRecord(t, e.Name)
		if err != nil || r.unfinished() {
			return
		}
		needed[r.ClientVersion] = true
	}
	dir := s.client.dir()
	names, err := t.ReadDirNames(dir, maxNames)
	if err != nil {
		return
	}
	// Under its own name half a copy would look like a damaged one.
	unused := dir + "/" + newCopy
	if t.removeAll(unused) != nil {
		return
	}
	for _, n := range names {
		if !versionName.MatchString(n) || needed[n] {
			continue
		}
		err := t.in(dir+"/"+n, func(fd int, name string) error {
			return unix.Renameat2(fd, name, fd, newCopy, unix.RENAME_NOREPLACE)
		})
		if err != nil || t.removeAll(unused) != nil {
			return
		}
	}
}

// removeAll removes rel, if it is there, and all that is in it. An agent wrote
// some of it: a folder can forbid even its owner to write, and folders can lie
// deeper in each other than a path or the open files of a process reach. No link
// is followed, and nothing is entered that is mounted there.
func (t *tree) removeAll(rel string) error {
	switch _, err := t.Lstat(rel); {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return wrap(t.abs(rel), err)
	}
	err := t.in(rel, func(dir int, name string) error {
		err := unlink(dir, name)
		if err != unix.EISDIR {
			return err
		}
		top, err := openToEmpty(dir, name)
		if err != nil {
			return err
		}
		defer top.Close()
		if err := flatten(top); err != nil {
			return err
		}
		return unix.Unlinkat(dir, name, unix.AT_REMOVEDIR)
	})
	if err != nil {
		return err
	}
	return t.sync(path.Dir(rel))
}

// flatten empties the folder top. The folders in a folder of top move up into
// top itself, so that three open folders are enough for any depth.
func flatten(top *os.File) error {
	up, moved := int(top.Fd()), 0
	return eachName(top, func(name string) error {
		err := unlink(up, name)
		if err != unix.EISDIR {
			return err
		}
		d, err := openToEmpty(up, name)
		if err != nil {
			return err
		}
		defer d.Close()
		from := int(d.Fd())
		err = eachName(d, func(name string) error {
			err := unlink(from, name)
			if err != unix.EISDIR {
				return err
			}
			// A folder that forbids writing cannot be moved.
			sub, err := openToEmpty(from, name)
			if err != nil {
				return err
			}
			sub.Close()
			for {
				moved++
				err := unix.Renameat2(from, name, up, "."+strconv.Itoa(moved), unix.RENAME_NOREPLACE)
				if err != unix.EEXIST {
					return err
				}
			}
		})
		if err != nil {
			return err
		}
		return unix.Unlinkat(up, name, unix.AT_REMOVEDIR)
	})
}

// eachName calls fn, which removes the name from the folder d, until d is empty.
func eachName(d *os.File, fn func(name string) error) error {
	for {
		if _, err := d.Seek(0, io.SeekStart); err != nil {
			return err
		}
		names, err := d.Readdirnames(256)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, n := range names {
			if err := fn(n); err != nil {
				return err
			}
		}
	}
}

// unlink removes what is no folder, and gives EISDIR for a folder.
func unlink(dir int, name string) error {
	if err := unix.Unlinkat(dir, name, 0); err != unix.ENOENT {
		return err
	}
	return nil
}

// openToEmpty opens the folder name in the folder dir and lets its owner, who
// must be this user, change it.
func openToEmpty(dir int, name string) (*os.File, error) {
	const beneath = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV
	p, err := unix.Openat2(dir, name, &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: beneath})
	if err != nil {
		return nil, err
	}
	defer unix.Close(p)
	var st unix.Stat_t
	if err := unix.Fstat(p, &st); err != nil {
		return nil, err
	}
	if st.Mode&dirMode != dirMode {
		// The folder may not be open to its owner yet, and fchmod takes no
		// handle of the kind that needs no permission.
		if err := unix.Chmod("/proc/self/fd/"+strconv.Itoa(p), dirMode); err != nil {
			return nil, err
		}
	}
	fd, err := unix.Openat(p, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
