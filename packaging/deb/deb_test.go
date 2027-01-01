package main

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The reader below shares no code with the writer. It reads the ar archive and
// the tar headers by their byte positions, and fails on all that dpkg does not
// need to accept: other member names, PAX and GNU headers, wrong checksums.

const wantTime = 1767225600

type member struct {
	name string
	data []byte
}

func readAr(t *testing.T, b []byte) []member {
	t.Helper()
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(b, []byte(magic)) {
		t.Fatalf("no ar archive: %.8q", b)
	}
	b = b[len(magic):]
	var out []member
	for len(b) > 0 {
		if len(b) < 60 || string(b[58:60]) != "`\n" {
			t.Fatalf("no ar header after %d members", len(out))
		}
		field := func(from, to int) string { return strings.TrimRight(string(b[from:to]), " ") }
		if got, want := field(16, 58-10), fmt.Sprintf("%-12d%-6d%-6d%s", wantTime, 0, 0, "100644"); got != want {
			t.Errorf("time, owner, group and mode of %s: %q, want %q", field(0, 16), got, want)
		}
		size, err := strconv.Atoi(field(48, 58))
		if err != nil || len(b) < 60+size+size%2 {
			t.Fatalf("the size of %s is %q", field(0, 16), field(48, 58))
		}
		out = append(out, member{field(0, 16), b[60 : 60+size]})
		if size%2 == 1 && b[60+size] != '\n' {
			t.Errorf("%s is padded with %q", field(0, 16), b[60+size])
		}
		b = b[60+size+size%2:]
	}
	return out
}

type entry struct {
	Type         byte
	Mode         int64
	Owner, Group string // ID:NAME
	Time         int64
	Data         string
}

// readTarGz returns the entries and their names in the archive's order.
func readTarGz(t *testing.T, b []byte) (map[string]entry, []string) {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if zr.Name != "" || zr.Comment != "" || len(zr.Extra) != 0 || !zr.ModTime.IsZero() {
		t.Errorf("the gzip header says %+v", zr.Header)
	}
	b, err = io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	entries, names := map[string]entry{}, []string{}
	for ; len(b) >= 512 && b[0] != 0; b = b[512:] {
		text := func(from, size int) string {
			s, _, _ := strings.Cut(string(b[from:from+size]), "\x00")
			return strings.TrimSpace(s)
		}
		number := func(from, size int) int64 {
			n, err := strconv.ParseInt(text(from, size), 8, 64)
			if err != nil {
				t.Fatalf("a number of the tar header of %s: %v", text(0, 100), err)
			}
			return n
		}
		sum := int64(8 * ' ')
		for i, c := range b[:512] {
			if i < 148 || i >= 156 {
				sum += int64(c)
			}
		}
		if string(b[257:265]) != "ustar\x0000" || sum != number(148, 8) || text(157, 100) != "" {
			t.Fatalf("the tar header of %s is no plain ustar header", text(0, 100))
		}
		name := text(0, 100)
		if prefix := text(345, 155); prefix != "" {
			name = prefix + "/" + name
		}
		if _, twice := entries[name]; twice {
			t.Errorf("%s is there twice", name)
		}
		size := int(number(124, 12))
		entries[name] = entry{
			Type: b[156], Mode: number(100, 8), Time: number(136, 12), Data: string(b[512 : 512+size]),
			Owner: fmt.Sprintf("%d:%s", number(108, 8), text(265, 32)),
			Group: fmt.Sprintf("%d:%s", number(116, 8), text(297, 32)),
		}
		names = append(names, name)
		b = b[(size+511)/512*512:]
	}
	if len(b) < 1024 || len(bytes.Trim(b, "\x00")) != 0 {
		t.Errorf("the tar archive ends with %d bytes that are no end mark", len(b))
	}
	return entries, names
}

func dirEntry() entry {
	return entry{Type: '5', Mode: 0o755, Owner: "0:root", Group: "0:root", Time: wantTime}
}

func fileEntry(mode int64, data string) entry {
	return entry{Type: '0', Mode: mode, Owner: "0:root", Group: "0:root", Time: wantTime, Data: data}
}

// checkout is a stand-in for a checkout after the builds of make local-package.
func checkout(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(name, data string, mode os.FileMode) {
		name = filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	// The modes differ from those in the package.
	for _, p := range programs {
		write("build/local/"+p.name, "program "+p.name+strings.Repeat(".", 2000), 0o700)
	}
	for _, u := range units {
		write("packaging/systemd/"+u, "unit "+u+"\n", 0o600)
	}
	write("packaging/systemd/left-over.service", "not in the package", 0o600)
	write("build/local/left-over", "not in the package", 0o755)
	write("VERSION", "1.2.3\n", 0o600)
	write("LICENSE", "the licence\n", 0o600)
	write("third_party/modernc-sqlite/x-sys/LICENSE", "go licence\n", 0o600)
	write("third_party/modernc-sqlite/x-sys/PATENTS", "go patents\n", 0o600)
	write("third_party/patched/x-vt/LICENSE", "vt licence\n", 0o600)
	write("third_party/patched/x-vt/NOTICE.md", "vt is changed\n", 0o600)
	write("third_party/patched/x-vt/screen.go", "package vt\n", 0o600)
	return root
}

var testModules = []string{"github.com/charmbracelet/x/vt", goItself}

func TestPackage(t *testing.T) {
	root := checkout(t)
	name, deb, err := makePackage(root, testModules)
	if err != nil {
		t.Fatal(err)
	}
	if name != "ataniq_1.2.3_amd64.deb" {
		t.Errorf("name %q", name)
	}
	members := readAr(t, deb)
	var memberNames []string
	for _, m := range members {
		memberNames = append(memberNames, m.name)
	}
	if want := []string{"debian-binary", "control.tar.gz", "data.tar.gz"}; !slices.Equal(memberNames, want) {
		t.Fatalf("members %q, want %q", memberNames, want)
	}
	if got := string(members[0].data); got != "2.0\n" {
		t.Errorf("format version %q", got)
	}

	program := func(name string) string { return "program " + name + strings.Repeat(".", 2000) }
	files := map[string]entry{
		"usr/bin/ataniq": fileEntry(0o755, program("ataniq")),
		"usr/libexec/ataniq-local/ataniq-console":                              fileEntry(0o755, program("ataniq-console")),
		"usr/libexec/ataniq-local/ataniq-egress":                               fileEntry(0o755, program("ataniq-egress")),
		"usr/libexec/ataniq-local/ataniq-holder":                               fileEntry(0o755, program("ataniq-holder")),
		"usr/libexec/ataniq-local/ataniq-phone":                                fileEntry(0o755, program("ataniq-phone")),
		"usr/libexec/ataniq-local/ataniq-probe":                                fileEntry(0o755, program("ataniq-probe")),
		"usr/lib/systemd/user/ataniq-jobs.service":                             fileEntry(0o644, "unit ataniq-jobs.service\n"),
		"usr/lib/systemd/user/ataniq-jobs.timer":                               fileEntry(0o644, "unit ataniq-jobs.timer\n"),
		"usr/lib/systemd/user/ataniq-phone.service":                            fileEntry(0o644, "unit ataniq-phone.service\n"),
		"usr/share/doc/ataniq/copyright":                                       fileEntry(0o644, "the licence\n"),
		"usr/share/doc/ataniq/notices/go/LICENSE":                              fileEntry(0o644, "go licence\n"),
		"usr/share/doc/ataniq/notices/go/PATENTS":                              fileEntry(0o644, "go patents\n"),
		"usr/share/doc/ataniq/notices/github.com/charmbracelet/x/vt/LICENSE":   fileEntry(0o644, "vt licence\n"),
		"usr/share/doc/ataniq/notices/github.com/charmbracelet/x/vt/NOTICE.md": fileEntry(0o644, "vt is changed\n"),
	}
	want := map[string]entry{}
	for _, dir := range []string{
		"", "usr/", "usr/bin/", "usr/lib/", "usr/lib/systemd/", "usr/lib/systemd/user/", "usr/libexec/", "usr/libexec/ataniq-local/", "usr/share/", "usr/share/doc/", "usr/share/doc/ataniq/",
		"usr/share/doc/ataniq/notices/", "usr/share/doc/ataniq/notices/go/", "usr/share/doc/ataniq/notices/github.com/",
		"usr/share/doc/ataniq/notices/github.com/charmbracelet/", "usr/share/doc/ataniq/notices/github.com/charmbracelet/x/",
		"usr/share/doc/ataniq/notices/github.com/charmbracelet/x/vt/",
	} {
		want["./"+dir] = dirEntry()
	}
	size := len(want) // each folder counts as one KiB
	var sums strings.Builder
	for _, p := range slices.Sorted(maps.Keys(files)) {
		want["./"+p] = files[p]
		size += (len(files[p].Data) + 1023) / 1024
		fmt.Fprintf(&sums, "%x  %s\n", md5.Sum([]byte(files[p].Data)), p)
	}
	data, names := readTarGz(t, members[2].data)
	if !reflect.DeepEqual(data, want) {
		t.Errorf("installed files\n%+v\nwant\n%+v", data, want)
	}
	for i, name := range names {
		short := strings.TrimSuffix(name, "/")
		if parent := short[:strings.LastIndex(short, "/")+1]; name != "./" && !slices.Contains(names[:i], parent) {
			t.Errorf("%s comes before its folder", name)
		}
	}

	control, _ := readTarGz(t, members[1].data)
	// Any other file here could be a script that dpkg runs as root.
	if want := map[string]entry{
		"./": dirEntry(), "./md5sums": fileEntry(0o644, sums.String()), "./control": fileEntry(0o644, control["./control"].Data),
	}; !reflect.DeepEqual(control, want) {
		t.Errorf("control files\n%+v\nwant\n%+v", control, want)
	}
	fields, description, _ := strings.Cut(control["./control"].Data, "\nDescription: ")
	if want := fmt.Sprintf(`Package: ataniq
Version: 1.2.3
Architecture: amd64
Maintainer: The Ataniq project
Installed-Size: %d
Depends: bubblewrap (>= 0.10.0), systemd (>= 254), libpam-systemd, dbus-user-session
Section: utils
Priority: optional
Homepage: https://github.com/rett/ataniq`, size); fields != want {
		t.Errorf("fields\n%s\nwant\n%s", fields, want)
	}
	for i, line := range strings.Split(strings.TrimSuffix(description, "\n"), "\n") {
		if i > 0 && !strings.HasPrefix(line, " ") || strings.TrimSpace(line) == "" || len(line) > 80 {
			t.Errorf("line %d of the description is %q", i+1, line)
		}
	}
	if !strings.Contains(strings.ReplaceAll(description, "\n", ""), "reaches only its provider, unless you allow it the web.") {
		t.Errorf("the description does not say what the agent reaches: %q", description)
	}
	if !strings.HasSuffix(description, "\n") || !strings.Contains(description, "ataniq new notes") {
		t.Errorf("description %q", description)
	}
}

func TestPackageHasTheGuideWhenThereIsOne(t *testing.T) {
	root := checkout(t)
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, page := range guides {
		if err := os.WriteFile(filepath.Join(root, page), []byte("# "+page+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, deb, err := makePackage(root, testModules)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := readTarGz(t, readAr(t, deb)[2].data)
	for _, name := range []string{"one-machine.md", "working-alone.md"} {
		if got := data["./usr/share/doc/ataniq/"+name]; got != fileEntry(0o644, "# docs/"+name+"\n") {
			t.Errorf("%s is %+v", name, got)
		}
	}
}

// The pages for users link to each other by names that hold in the folder of the
// package too. TestRepositoryDocumentationLinks checks the anchors.
func TestGuidesLinkToEachOther(t *testing.T) {
	link := regexp.MustCompile(`\]\(([^)#:]+\.md)(?:#[^)]*)?\)`)
	for i, page := range guides {
		b, err := os.ReadFile(filepath.Join("../..", page))
		if err != nil {
			t.Fatal(err)
		}
		other, found := path.Base(guides[1-i]), false
		for _, m := range link.FindAllStringSubmatch(string(b), -1) {
			if path.Base(m[1]) == other {
				found = true
				if m[1] != other {
					t.Errorf("%s links to %s, which is not so in the package", page, m[1])
				}
			}
		}
		if !found {
			t.Errorf("%s does not link to %s", page, other)
		}
	}
}

// TestSameBytes builds from two checkouts whose files differ in place, time and
// mode only.
func TestSameBytes(t *testing.T) {
	_, first, err := makePackage(checkout(t), testModules)
	if err != nil {
		t.Fatal(err)
	}
	root := checkout(t)
	err = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return errors.Join(os.Chtimes(name, fileTime, fileTime), os.Chmod(name, 0o755))
	})
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := makePackage(root, []string{testModules[1], testModules[0]})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two builds from the same files differ")
	}
}

func TestRefusedFiles(t *testing.T) {
	const holder, licence = "build/local/ataniq-holder", "third_party/patched/x-vt/LICENSE"
	for name, tc := range map[string]struct {
		change func(root string) error
		want   string
	}{
		"missing program": {func(r string) error { return os.Remove(r + "/" + holder) }, "ataniq-holder: no such file"},
		"linked program": {func(r string) error {
			return errors.Join(os.Rename(r+"/"+holder, r+"/real"), os.Symlink(r+"/real", r+"/"+holder))
		}, "ataniq-holder is a symbolic link"},
		"program that anyone may write": {func(r string) error { return os.Chmod(r+"/"+holder, 0o757) }, "ataniq-holder may be written by anyone"},
		"folder for a program": {func(r string) error {
			return errors.Join(os.Remove(r+"/"+holder), os.Mkdir(r+"/"+holder, 0o755))
		}, "ataniq-holder is not a file"},
		"empty program":                {func(r string) error { return os.Truncate(r+"/"+holder, 0) }, "ataniq-holder is empty"},
		"notice that anyone may write": {func(r string) error { return os.Chmod(r+"/"+licence, 0o646) }, "LICENSE may be written by anyone"},
		"missing licence":              {func(r string) error { return os.Remove(r + "/LICENSE") }, "LICENSE: no such file"},
		"module without its licence":   {func(r string) error { return os.Remove(r + "/" + licence) }, "has no licence of the module"},
		"missing unit":                 {func(r string) error { return os.Remove(r + "/packaging/systemd/ataniq-jobs.timer") }, "ataniq-jobs.timer: no such file"},
		"unit that anyone may write": {func(r string) error {
			return os.Chmod(r+"/packaging/systemd/ataniq-phone.service", 0o646)
		}, "ataniq-phone.service may be written by anyone"},
		"linked guide": {func(r string) error {
			return errors.Join(os.Mkdir(r+"/docs", 0o755), os.Symlink("nowhere", r+"/docs/one-machine.md"))
		}, "one-machine.md is a symbolic link"},
		"linked second page": {func(r string) error {
			return errors.Join(os.Mkdir(r+"/docs", 0o755), os.Symlink("nowhere", r+"/docs/working-alone.md"))
		}, "working-alone.md is a symbolic link"},
		"version": {func(r string) error { return os.WriteFile(r+"/VERSION", []byte("1.2.3\nDepends: x\n"), 0o600) }, "which is no version"},
	} {
		t.Run(name, func(t *testing.T) {
			root := checkout(t)
			if err := tc.change(root); err != nil {
				t.Fatal(err)
			}
			_, deb, err := makePackage(root, testModules)
			if err == nil || !strings.Contains(err.Error(), tc.want) || deb != nil {
				t.Errorf("%d bytes, error %v, want %q", len(deb), err, tc.want)
			}
		})
	}
	if _, _, err := makePackage(checkout(t), []string{"example.org/unknown"}); err == nil || !strings.Contains(err.Error(), "example.org/unknown") {
		t.Errorf("a module without notices: %v", err)
	}
}

func TestRefusedPaths(t *testing.T) {
	from := filepath.Join(checkout(t), "LICENSE")
	control := func(int64) string { return "" }
	long := strings.Repeat("x", 101)
	for _, paths := range [][]string{{"/usr/bin/a"}, {"../a"}, {"usr/../a"}, {"a\nb"}, {long}, {"a", "a"}} {
		var files []file
		for _, p := range paths {
			files = append(files, file{p, from, 0o644})
		}
		if _, err := buildDeb(files, control); err == nil {
			t.Errorf("%q is accepted", paths)
		}
	}
}

// goodInfos is what the programs of one build say of themselves.
func goodInfos() map[string]*debug.BuildInfo {
	infos := map[string]*debug.BuildInfo{}
	for _, p := range programs {
		infos[p.name] = &debug.BuildInfo{
			Path: "ataniq/cmd/" + p.name, GoVersion: "go1.99.0", Deps: []*debug.Module{{Path: "golang.org/x/sys"}},
			Settings: []debug.BuildSetting{
				{Key: "-trimpath", Value: "true"}, {Key: "CGO_ENABLED", Value: "0"}, {Key: "GOARCH", Value: "amd64"}, {Key: "GOOS", Value: "linux"},
				{Key: "GOAMD64", Value: "v1"}, {Key: "vcs.revision", Value: "1111"}, {Key: "vcs.modified", Value: "false"},
			},
		}
	}
	return infos
}

func TestCheckPrograms(t *testing.T) {
	modules, changed, err := checkPrograms(goodInfos())
	if want := []string{goItself, "golang.org/x/sys"}; !slices.Equal(modules, want) || changed || err != nil {
		t.Errorf("%q, %v, %v", modules, changed, err)
	}
	set := func(infos map[string]*debug.BuildInfo, name, key, value string) {
		bi := infos[name]
		bi.Settings = slices.DeleteFunc(bi.Settings, func(s debug.BuildSetting) bool { return s.Key == key })
		bi.Settings = append(bi.Settings, debug.BuildSetting{Key: key, Value: value})
	}
	all := goodInfos()
	for name := range all {
		set(all, name, "vcs.modified", "true")
	}
	if _, changed, err := checkPrograms(all); !changed || err != nil {
		t.Errorf("a checkout with changes: %v, %v", changed, err)
	}
	for _, tc := range [][2]string{
		{"GOOS", "darwin"}, {"GOARCH", "arm64"}, {"GOAMD64", "v3"}, {"CGO_ENABLED", "1"}, {"-trimpath", ""}, {"-tags", "x"},
		{"vcs.revision", ""}, {"vcs.revision", "2222"}, {"vcs.modified", "true"},
	} {
		infos := goodInfos()
		set(infos, "ataniq-probe", tc[0], tc[1])
		if _, _, err := checkPrograms(infos); err == nil || !strings.Contains(err.Error(), "ataniq-probe") {
			t.Errorf("%s=%q: %v", tc[0], tc[1], err)
		}
	}
	infos := goodInfos()
	infos["ataniq-probe"].Path = "ataniq/cmd/ataniq-hook"
	if _, _, err := checkPrograms(infos); err == nil {
		t.Error("another program under the name of the probe is accepted")
	}
	infos = goodInfos()
	infos["ataniq-probe"].GoVersion = "go1.98.0"
	if _, _, err := checkPrograms(infos); err == nil {
		t.Error("programs of two Go versions are accepted")
	}
}

func TestRunRefusesStandIns(t *testing.T) {
	root := checkout(t)
	var out strings.Builder
	if err := run(root, &out); err == nil || !strings.Contains(err.Error(), "build/local/ataniq") {
		t.Errorf("error %v", err)
	}
	if left, _ := filepath.Glob(root + "/build/local/*.deb"); len(left) != 0 || out.Len() != 0 {
		t.Errorf("left %q, said %q", left, out.String())
	}
}

// TestNoticesOfEveryModule compares the list of notices with the modules that
// the programs are built from, and finds each notice in this checkout.
func TestNoticesOfEveryModule(t *testing.T) {
	args := []string{"list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}{{end}}{{end}}"}
	for _, p := range programs {
		args = append(args, "ataniq/cmd/"+p.name)
	}
	cmd := exec.Command("go", args...) // go test puts its own Go first in the PATH
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	modules := append(strings.Fields(string(out)), goItself)
	slices.Sort(modules)
	modules = slices.Compact(modules)
	if got := slices.Sorted(maps.Keys(notices)); !slices.Equal(got, modules) {
		t.Errorf("notices for\n%q\nand the programs have\n%q", got, modules)
	}
	if _, err := contents("../..", modules); err != nil {
		t.Error(err)
	}
}
