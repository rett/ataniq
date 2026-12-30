package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// confPath is the root-owned file that names the daemon's desk socket, the
// user it runs as and, optionally, the recordings folder. It is a constant of
// the build: no argument, variable or file the desk user can write chooses it.
const confPath = "/etc/ataniq/desk.conf"

// maxConfBytes bounds the file, and maxSocketPath is the longest path a unix
// socket address holds (sun_path is 108 bytes with its NUL).
const (
	maxConfBytes  = 4 << 10
	maxSocketPath = 107
)

// conf is the desk configuration.
type conf struct {
	// socket is the daemon's desk socket, an absolute clean path.
	socket string
	// uid is the user the daemon runs as; the socket's peer must be it.
	uid uint32
	// recordings is the folder of the holders' recordings, an absolute clean
	// path, or empty when the file does not name one: the desk then reads
	// no recording state.
	recordings string
	// playback is whether the desk may play the recordings in that folder. The
	// file never has it without recordings.
	playback bool
}

// readConf reads and checks the file at path: a regular file that was opened
// without following a link, owned by owner (root in a real run), writable by
// no one else, at most maxConfBytes. The file is lines of key=value, with
// blank lines and lines starting # ignored; the keys are socket and uid, each
// once, and the optional recordings and playback, each at most once. No other
// key is accepted.
func readConf(path string, owner uint32) (conf, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return conf{}, fmt.Errorf("desk configuration: %w", err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return conf{}, fmt.Errorf("desk configuration: %w", err)
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return conf{}, errors.New("desk configuration: not a regular file")
	case st.Uid != owner:
		return conf{}, fmt.Errorf("desk configuration: owned by user %d, not %d", st.Uid, owner)
	case st.Mode&0o022 != 0:
		return conf{}, errors.New("desk configuration: writable by group or others")
	case st.Size > maxConfBytes:
		return conf{}, errors.New("desk configuration: too large")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfBytes+1))
	if err != nil {
		return conf{}, fmt.Errorf("desk configuration: %w", err)
	}
	if len(data) > maxConfBytes {
		return conf{}, errors.New("desk configuration: too large")
	}
	return parseConf(string(data))
}

// parseConf reads the lines of the file. socket and uid are required, once
// each; recordings may be given once, and only with it playback once, whose one
// value is on. An error names a key or a rule, never the value given.
func parseConf(text string) (conf, error) {
	var c conf
	var haveSocket, haveUID, haveRecordings, havePlayback bool
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok {
			return conf{}, errors.New("desk configuration: a line is not key=value")
		}
		switch key {
		case "socket":
			if haveSocket {
				return conf{}, errors.New("desk configuration: socket given twice")
			}
			if err := checkSocketPath(value); err != nil {
				return conf{}, err
			}
			c.socket, haveSocket = value, true
		case "uid":
			if haveUID {
				return conf{}, errors.New("desk configuration: uid given twice")
			}
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil || n == 0 {
				return conf{}, errors.New("desk configuration: uid is not a positive number")
			}
			c.uid, haveUID = uint32(n), true
		case "recordings":
			if haveRecordings {
				return conf{}, errors.New("desk configuration: recordings given twice")
			}
			if !cleanAbsolute(value) {
				return conf{}, errors.New("desk configuration: recordings is not a clean absolute path")
			}
			c.recordings, haveRecordings = value, true
		case "playback":
			if havePlayback {
				return conf{}, errors.New("desk configuration: playback given twice")
			}
			if value != "on" {
				return conf{}, errors.New("desk configuration: playback has a value that is not allowed")
			}
			c.playback, havePlayback = true, true
		default:
			return conf{}, fmt.Errorf("desk configuration: unknown key %q", key)
		}
	}
	if err := sc.Err(); err != nil {
		return conf{}, fmt.Errorf("desk configuration: %w", err)
	}
	if !haveSocket || !haveUID {
		return conf{}, errors.New("desk configuration: socket and uid are both required")
	}
	if havePlayback && !haveRecordings {
		return conf{}, errors.New("desk configuration: playback without recordings")
	}
	return c, nil
}

// checkSocketPath accepts an absolute path with no NUL, no empty, "." or ".."
// element and no trailing slash, short enough for a socket address.
func checkSocketPath(p string) error {
	if len(p) == 0 || len(p) > maxSocketPath || p[0] != '/' || strings.ContainsRune(p, 0) || strings.HasSuffix(p, "/") {
		return errors.New("desk configuration: socket is not a usable absolute path")
	}
	for _, e := range strings.Split(p[1:], "/") {
		if e == "" || e == "." || e == ".." {
			return errors.New("desk configuration: socket is not a clean path")
		}
	}
	return nil
}

// cleanAbsolute reports whether p is an absolute path with no NUL, no empty,
// "." or ".." element and no trailing slash. The root alone is none.
func cleanAbsolute(p string) bool {
	if len(p) < 2 || p[0] != '/' || strings.ContainsRune(p, 0) || strings.HasSuffix(p, "/") {
		return false
	}
	for _, e := range strings.Split(p[1:], "/") {
		if e == "" || e == "." || e == ".." {
			return false
		}
	}
	return true
}
