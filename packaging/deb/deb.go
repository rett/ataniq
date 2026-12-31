package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// fileTime is the time of every file in a package, whatever the building
// machine says, so that the same input gives the same bytes.
var fileTime = time.Unix(1767225600, 0).UTC()

// maxSource bounds what is read of one file into memory.
const maxSource = 256 << 20

// file is one file of a package.
type file struct {
	path string // where it is installed, without the first "/"
	from string // where it is now
	mode int64
}

// readSource reads a file that goes into a package. Root installs its bytes on
// other machines, so it is refused when another user could have written them.
func readSource(name string) ([]byte, error) {
	st, err := os.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case st.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("%s is a symbolic link, and a package takes files only", name)
	case !st.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a file", name)
	case st.Mode().Perm()&0o002 != 0:
		return nil, fmt.Errorf("%s may be written by anyone: chmod o-w it, or build it again", name)
	case st.Size() == 0:
		return nil, fmt.Errorf("%s is empty", name)
	case st.Size() > maxSource:
		return nil, fmt.Errorf("%s is larger than %d bytes", name, maxSource)
	}
	return os.ReadFile(name)
}

// buildDeb returns the bytes of a binary package: an ar archive of the format's
// version, the control files and the installed files. control makes the text of
// the control file from the installed size in KiB.
func buildDeb(files []file, control func(size int64) string) ([]byte, error) {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.path, b.path) })

	var data []tarEntry
	var sums strings.Builder
	var size int64
	dirs := map[string]bool{}
	for i, f := range files {
		if path.IsAbs(f.path) || path.Clean(f.path) != f.path || strings.HasPrefix(f.path, "..") || strings.ContainsAny(f.path, "\n\\") {
			return nil, fmt.Errorf("%q is no path of a package", f.path)
		}
		if i > 0 && files[i-1].path == f.path {
			return nil, fmt.Errorf("%s is in the package twice", f.path)
		}
		b, err := readSource(f.from)
		if err != nil {
			return nil, err
		}
		for dir := path.Dir(f.path); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
			data = append(data, tarEntry{name: dirName(dir), mode: 0o755})
			size++
		}
		data = append(data, tarEntry{name: "./" + f.path, mode: f.mode, data: b})
		size += (int64(len(b)) + 1023) / 1024
		fmt.Fprintf(&sums, "%x  %s\n", md5.Sum(b), f.path)
	}
	// A folder's name ends in "/", so it comes before all that is in it.
	slices.SortFunc(data, func(a, b tarEntry) int { return strings.Compare(a.name, b.name) })

	controlTar, err := tarGz([]tarEntry{
		{name: "./", mode: 0o755},
		{name: "./control", mode: 0o644, data: []byte(control(size))},
		{name: "./md5sums", mode: 0o644, data: []byte(sums.String())},
	})
	if err != nil {
		return nil, err
	}
	dataTar, err := tarGz(data)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	out.WriteString("!<arch>\n")
	arMember(&out, "debian-binary", []byte("2.0\n"))
	arMember(&out, "control.tar.gz", controlTar)
	arMember(&out, "data.tar.gz", dataTar)
	return out.Bytes(), nil
}

func dirName(dir string) string {
	if dir == "." {
		return "./"
	}
	return "./" + dir + "/"
}

// tarEntry is a folder when its name ends in "/".
type tarEntry struct {
	name string
	mode int64
	data []byte
}

func tarGz(entries []tarEntry) ([]byte, error) {
	var out bytes.Buffer
	zw, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{
			Typeflag: tar.TypeReg, Name: e.name, Mode: e.mode, Size: int64(len(e.data)), ModTime: fileTime,
			Uname: "root", Gname: "root",
			// dpkg does not read PAX headers. With this format the writer
			// refuses what would need one.
			Format: tar.FormatUSTAR,
		}
		if strings.HasSuffix(e.name, "/") {
			h.Typeflag = tar.TypeDir
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if _, err := tw.Write(e.data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func arMember(out *bytes.Buffer, name string, data []byte) {
	fmt.Fprintf(out, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", name, fileTime.Unix(), 0, 0, "100644", len(data))
	out.Write(data)
	if len(data)%2 == 1 {
		out.WriteByte('\n')
	}
}
