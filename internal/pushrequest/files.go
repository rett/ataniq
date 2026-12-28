package pushrequest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"ataniq/internal/exchange/safefs"
)

// openPlain opens the regular file at path. Neither the file nor its folder
// may be a link, and the running user must own the file.
func openPlain(path string) (*os.File, fs.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, nil, errors.New("the path is not absolute and clean")
	}
	root, err := safefs.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if uid, ok := ownerUID(fi); !ok || uid != uint32(os.Geteuid()) {
		f.Close()
		return nil, nil, errors.New("the file is not owned by the running user")
	}
	return f, fi, nil
}

// readAtMost reads f to its end and refuses more than max bytes.
func readAtMost(f *os.File, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("the file has more than %d bytes", max)
	}
	return data, nil
}

// readOwn reads a file that only the running user can write.
func readOwn(path string, max int64) ([]byte, error) {
	f, fi, err := openPlain(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("the file is writable by its group or others")
	}
	return readAtMost(f, max)
}

// openSecret opens a file that nobody but the running user can read: the mode
// is 0600 and nothing else.
func openSecret(path string) (*os.File, error) {
	f, fi, err := openPlain(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode() != 0o600 || fi.Size() == 0 {
		f.Close()
		return nil, errors.New("the file is empty or its mode is not 0600")
	}
	return f, nil
}

// checkSecret looks at a secret file and does not read it.
func checkSecret(path string) error {
	f, err := openSecret(path)
	if err != nil {
		return err
	}
	return f.Close()
}

// secret holds a text that must never be shown. It is a function, so that a
// print of a value that holds it shows an address and not the text.
type secret func() string

// readToken reads the token file: one line of printable characters.
func readToken(path string) (secret, error) {
	f, err := openSecret(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := readAtMost(f, 4<<10)
	if err != nil {
		return nil, err
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
	}
	if len(data) == 0 {
		return nil, errors.New("the file holds no token")
	}
	for _, c := range data {
		if c <= ' ' || c > '~' {
			return nil, errors.New("the file is not one line of printable characters")
		}
	}
	s := string(data)
	return func() string { return s }, nil
}
