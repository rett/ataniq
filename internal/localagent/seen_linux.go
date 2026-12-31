package localagent

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"golang.org/x/sys/unix"
)

// seen is what Ataniq learnt of one file that could be the user's client. While
// the file stays as it was, an open need not read all of it again.
type seen struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"` // in nanoseconds, as the next
	Ctime int64  `json:"ctime"` // a program can set the mtime, and not this
	Inode uint64 `json:"inode"`

	Version string `json:"version"` // "" for a file that does not say it
	SHA256  string `json:"sha256"`
}

// memory is the files of the last look at the user's client, and those of this
// one. It only saves time. The version is judged anew each time, and a copy is
// made only if it has the SHA-256 that is remembered.
type memory struct {
	old, now []seen
	news     bool // a file was read, because it was not known as it is
}

const maxMemory = 64 << 10

func (s *Store) memoryFile() string { return s.client.dir() + ".json" }

// recall reads the memory. One that cannot be used is an empty one.
func (s *Store) recall(t *tree) *memory {
	m := &memory{}
	if data, err := t.readOwn(s.memoryFile(), maxMemory); err == nil && json.Unmarshal(data, &m.old) != nil {
		m.old = nil
	}
	return m
}

// keep writes the memory for the next look, when there is news. An error costs
// that look its time and nothing else.
func (s *Store) keep(t *tree, m *memory) {
	if !m.news {
		return
	}
	if data, err := json.Marshal(m.now); err == nil {
		s.forget(t)
		t.write(s.memoryFile(), append(data, '\n'))
	}
}

func (s *Store) forget(t *tree) { t.remove(s.memoryFile(), 0) }

// learn gives what is known of the file f at the path p. It calls read for a file
// that is not known, or not as it is now.
func (m *memory) learn(f *os.File, p string, read func() (pin, error)) (pin, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return pin{}, fmt.Errorf("localagent: %s: %w", p, err)
	}
	is := seen{Path: p, Size: st.Size, Mtime: st.Mtim.Nano(), Ctime: st.Ctim.Nano(), Inode: st.Ino}
	all := slices.Concat(m.now, m.old)
	i := slices.IndexFunc(all, func(e seen) bool {
		e.Version, e.SHA256 = "", ""
		return e == is
	})
	if i >= 0 {
		is = all[i]
	} else {
		m.news = true
		got, err := read()
		if err != nil {
			return pin{}, err
		}
		is.Version, is.SHA256 = got.version, got.sha256
	}
	m.now = append(m.now, is)
	return pin{is.Version, is.SHA256}, nil
}
