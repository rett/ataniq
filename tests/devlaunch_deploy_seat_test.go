package tests

import (
	"bytes"
	"debug/buildinfo"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The seat of the dev launch deploy kit is accepted only by its Go build
// information, found by the ELF section headers. These tests build real Go
// executables at test time, into a folder of their own that TestMain removes,
// and never run one; no binary is committed.

// The two sentinels of Go's module information (cmd/go/internal/modload) and
// the section's name.
const (
	devLaunchDeploySentStart = "\x30\x77\xaf\x0c\x92\x74\x08\x02\x41\xe1\xc1\x07\xe6\xd6\x18\xe6"
	devLaunchDeploySentEnd   = "\xf9\x32\x43\x31\x86\x18\x20\x72\x00\x82\x42\x10\x41\x16\xd8\xf2"
	devLaunchDeployBuildInfo = ".go.buildinfo"
)

// devLaunchDeploySeatBuilt holds the fixtures: built once per variant per test
// process, on first use, into a folder made with os.MkdirTemp. A failed build
// is kept and fails every test that asks.
var devLaunchDeploySeatBuilt struct {
	sync.Mutex
	dir  string
	made map[string]*devLaunchDeploySeatMade
}

type devLaunchDeploySeatMade struct {
	path string
	err  error
}

// devLaunchDeploySeatCleanup removes the folder of the fixtures, if one was
// made. TestMain calls it after the tests.
func devLaunchDeploySeatCleanup() {
	devLaunchDeploySeatBuilt.Lock()
	defer devLaunchDeploySeatBuilt.Unlock()
	if devLaunchDeploySeatBuilt.dir != "" {
		os.RemoveAll(devLaunchDeploySeatBuilt.dir)
	}
}

// devLaunchDeployModule is the module of the repository's go.mod and its go
// line, read from it so that the fixtures follow a rename.
func devLaunchDeployModule(t *testing.T) (module, goLine string) {
	t.Helper()
	for _, l := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), "go.mod"))), "\n") {
		if strings.HasPrefix(l, "module ") && module == "" {
			module = strings.TrimSpace(strings.TrimPrefix(l, "module "))
		} else if strings.HasPrefix(l, "go ") && goLine == "" {
			goLine = strings.TrimSpace(l)
		}
	}
	if module == "" || goLine == "" {
		t.Fatalf("go.mod has no module or go line: %q %q", module, goLine)
	}
	return module, goLine
}

// devLaunchDeploySeatPath is the import path of the seat's command.
func devLaunchDeploySeatPath(t *testing.T) string {
	t.Helper()
	module, _ := devLaunchDeployModule(t)
	return module + "/cmd/" + devLaunchDeploySeatExe
}

// devLaunchDeploySeatBait is the module information a byte search would
// accept: the sentinels around the seat's own lines.
func devLaunchDeploySeatBait(module, path string) string {
	return devLaunchDeploySentStart + "path\t" + path + "\nmod\t" + module + "\t(devel)\t\n" +
		"build\t-buildmode=exe\nbuild\t-compiler=gc\nbuild\t-trimpath=true\nbuild\tCGO_ENABLED=0\nbuild\tGOARCH=amd64\nbuild\tGOOS=linux\n" + devLaunchDeploySentEnd
}

// devLaunchDeploySeatFixture returns the bytes of a Go executable built for
// the variant: seat (the release recipe: CGO_ENABLED=0, -trimpath, no tag,
// linux/amd64), tagged (with the dev tag), notrim (without -trimpath), pie
// (-buildmode=pie), other (another command of the module, whose program holds
// the bait as a string) and othermod (the seat's command of another module).
func devLaunchDeploySeatFixture(t *testing.T, variant string) []byte {
	t.Helper()
	b := &devLaunchDeploySeatBuilt
	b.Lock()
	defer b.Unlock()
	if b.made == nil {
		b.made = map[string]*devLaunchDeploySeatMade{}
	}
	m, ok := b.made[variant]
	if !ok {
		if b.dir == "" {
			dir, err := os.MkdirTemp("", "ataniq-deploy-seat-")
			if err != nil {
				t.Fatal(err)
			}
			b.dir = dir
		}
		m = &devLaunchDeploySeatMade{}
		m.path, m.err = devLaunchDeploySeatCompile(t, b.dir, variant)
		b.made[variant] = m
	}
	if m.err != nil {
		t.Fatal(m.err)
	}
	return devLaunchDeployRead(t, m.path)
}

func devLaunchDeploySeatCompile(t *testing.T, dir, variant string) (string, error) {
	module, goLine := devLaunchDeployModule(t)
	srcModule, command := module, devLaunchDeploySeatExe
	args := []string{"build", "-trimpath", "-buildvcs=false"}
	switch variant {
	case "seat":
	case "tagged":
		args = append(args, "-tags", devLaunchTag)
	case "notrim":
		args = []string{"build", "-buildvcs=false"}
	case "pie":
		args = append(args, "-buildmode=pie")
	case "other":
		command = "ataniq-other"
	case "othermod":
		srcModule = "example.invalid/" + module
	default:
		return "", fmt.Errorf("no seat fixture variant %q", variant)
	}
	src := filepath.Join(dir, "src-"+variant)
	files := map[string]string{
		"go.mod": "module " + srcModule + "\n\n" + goLine + "\n",
		// If this program is ever run it leaves a mark in $HOME.
		"cmd/" + devLaunchDeploySeatExe + "/main.go": "package main\n\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\n\n" +
			"func main() {\n\t_ = os.WriteFile(filepath.Join(os.Getenv(\"HOME\"), \"seat-ran\"), nil, 0o644)\n\tos.Exit(3)\n}\n",
		"cmd/ataniq-other/main.go": "package main\n\nimport \"os\"\n\nvar bait = " + strconv.Quote(devLaunchDeploySeatBait(module, module+"/cmd/"+devLaunchDeploySeatExe)) +
			"\n\nfunc main() {\n\tif len(os.Args) > 99 {\n\t\tos.Stdout.WriteString(bait)\n\t}\n}\n",
	}
	for name, body := range files {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	out := filepath.Join(dir, variant+".bin")
	cmd := exec.Command(canaryGoTool(t), append(args, "-o", out, "./cmd/"+command)...)
	cmd.Dir = src
	cmd.Env = append(canaryGoEnv(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
	if o, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("building the %s fixture: %v\n%s", variant, err, o)
	}
	return out, nil
}

// devLaunchDeploySeatPatch returns a copy of b with repl at off in place of
// old, which it checks first: a patch never changes the length.
func devLaunchDeploySeatPatch(t *testing.T, b []byte, off int, old, repl string) []byte {
	t.Helper()
	if len(old) != len(repl) || off < 0 || off+len(old) > len(b) || string(b[off:off+len(old)]) != old {
		t.Fatalf("the bytes at %d are not %q", off, old)
	}
	c := bytes.Clone(b)
	copy(c[off:], repl)
	return c
}

// devLaunchDeploySeatSpots finds, with debug/elf, the name of the build
// information section in the name table and the section itself.
func devLaunchDeploySeatSpots(t *testing.T, b []byte) (nameAt, infoOff int, info []byte) {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	sec, names := f.Section(devLaunchDeployBuildInfo), f.Section(".shstrtab")
	if sec == nil || names == nil {
		t.Fatal("the fixture has no .go.buildinfo or .shstrtab section")
	}
	table, name := b[names.Offset:names.Offset+names.Size], []byte(devLaunchDeployBuildInfo+"\x00")
	if bytes.Count(table, name) != 1 {
		t.Fatalf("the name table does not hold %q once", name)
	}
	return int(names.Offset) + bytes.Index(table, name), int(sec.Offset), b[sec.Offset : sec.Offset+sec.Size]
}

// --- what the helper and deploy.sh do with a seat -----------------------------------

// devLaunchDeploySeatHelperRun stages body as the seat of the helper's sample
// tree, with an old waiver and set-builds' output ready, and runs install.
func devLaunchDeploySeatHelperRun(t *testing.T, body []byte) (f *devLaunchDeployFix, out string, rc int, rootDiff []string) {
	t.Helper()
	f = devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	devLaunchDeploySetExe(f, devLaunchDeploySeatExe, body)
	devLaunchDeployStageAll(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	before := devLaunchDeploySnapshot(t, f.rootDir)
	out, rc = devLaunchDeployHelperRun(f, "install")
	return f, out, rc, devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir))
}

// devLaunchDeploySeatHelperRefuses checks that the helper refuses body as the
// seat: exit 2, build-info of the seat, the sample root unchanged, and the
// daemon (set-builds) never run.
func devLaunchDeploySeatHelperRefuses(t *testing.T, name string, body []byte) {
	t.Helper()
	f, out, rc, diff := devLaunchDeploySeatHelperRun(t, body)
	if rc != 2 || !devLaunchDeployHas(out, "refused: build-info "+devLaunchDeploySeatExe) {
		t.Errorf("the helper, %s: exit %d, want 2 and refused: build-info %s\n%s", name, rc, devLaunchDeploySeatExe, out)
	}
	if len(diff) != 0 {
		t.Errorf("the helper, %s: the sample root changed: %v", name, diff)
	}
	if _, err := os.Stat(filepath.Join(f.ctl, "argv")); err == nil {
		t.Errorf("the helper, %s: set-builds ran", name)
	}
}

// devLaunchDeploySeatKitRun runs deploy.sh --run through the stubs with body as
// the built seat.
func devLaunchDeploySeatKitRun(t *testing.T, body []byte) (f *devLaunchDeployFix, out string, rc int) {
	t.Helper()
	f = devLaunchDeployNewFix(t)
	devLaunchDeploySetExe(f, devLaunchDeploySeatExe, body)
	devLaunchDeployPreflightOK(f)
	devLaunchDeployCtlFile(f, "install.out", devLaunchDeployInstallReply(f, "pin waiver written"))
	out, rc = devLaunchDeployRunKit(f, "--run", "scratch")
	return f, out, rc
}

// devLaunchDeploySeatKitRefuses checks that deploy.sh refuses body as the built
// seat at its step 5: exit 2, build-info of the seat, no scp.
func devLaunchDeploySeatKitRefuses(t *testing.T, name string, body []byte) {
	t.Helper()
	f, out, rc := devLaunchDeploySeatKitRun(t, body)
	if rc != 2 || !devLaunchDeployHas(out, "refused: build-info "+devLaunchDeploySeatExe) {
		t.Errorf("deploy.sh, %s: exit %d, want 2 and refused: build-info %s\n%s", name, rc, devLaunchDeploySeatExe, out)
	}
	if devLaunchDeployRan(f, "scp") {
		t.Errorf("deploy.sh, %s: scp ran", name)
	}
	devLaunchDeployEmptyFolders(f, name)
}

// --- the tests -------------------------------------------------------------------------

func devLaunchDeploySeatRealExecutableAccepted(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	module, _ := devLaunchDeployModule(t)
	seat := devLaunchDeploySeatFixture(t, "seat")

	// The fixture is what this test says it is.
	bi, err := buildinfo.Read(bytes.NewReader(seat))
	if err != nil {
		t.Fatal(err)
	}
	if bi.Path != devLaunchDeploySeatPath(t) || bi.Main.Path != module {
		t.Errorf("the fixture's path is %q and its module %q, want %s and %s", bi.Path, bi.Main.Path, devLaunchDeploySeatPath(t), module)
	}
	settings := map[string]string{}
	for _, s := range bi.Settings {
		settings[s.Key] = s.Value
	}
	for k, want := range map[string]string{"CGO_ENABLED": "0", "-trimpath": "true", "GOOS": "linux", "GOARCH": "amd64", "-buildmode": "exe"} {
		if settings[k] != want {
			t.Errorf("the fixture's setting %s is %q, want %q", k, settings[k], want)
		}
	}
	if v, ok := settings["-tags"]; ok {
		t.Errorf("the fixture has the tags %q", v)
	}
	f, err := elf.NewFile(bytes.NewReader(seat))
	if err != nil {
		t.Fatal(err)
	}
	sections := 0
	for _, s := range f.Sections {
		if s.Name == devLaunchDeployBuildInfo {
			sections++
		}
	}
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != elf.EM_X86_64 || f.Type != elf.ET_EXEC || sections != 1 {
		t.Errorf("the fixture is %v %v %v %v with %d .go.buildinfo sections", f.Class, f.Data, f.Machine, f.Type, sections)
	}

	// The helper installs it, and deploy.sh passes its step 5 with it and
	// stages it, byte for byte.
	h, out, rc, _ := devLaunchDeploySeatHelperRun(t, seat)
	hash := devLaunchDeploySha(seat)
	if rc != 0 || !devLaunchDeployHas(out, "installed "+devLaunchDeploySeatExe+" "+hash) || !devLaunchDeployHas(out, "install: ok") {
		t.Fatalf("the helper: exit %d, want 0 and installed %s %s\n%s", rc, devLaunchDeploySeatExe, hash, out)
	}
	if got := devLaunchDeployRead(t, devLaunchDeployInRoot(h, filepath.Join(h.n.lib, devLaunchDeploySeatExe))); !bytes.Equal(got, seat) {
		t.Error("the installed seat is not the fixture")
	}
	k, out, rc := devLaunchDeploySeatKitRun(t, seat)
	if rc != 0 {
		t.Fatalf("deploy.sh: exit %d\n%s", rc, out)
	}
	if got := devLaunchDeployRead(t, filepath.Join(k.ctl, "staged", devLaunchDeploySeatExe)); !bytes.Equal(got, seat) {
		t.Error("the staged seat is not the fixture")
	}
}

func devLaunchDeploySeatTextBuildLinesRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	module, _ := devLaunchDeployModule(t)
	path := devLaunchDeploySeatPath(t)
	// The base's sample: a script, the build lines after its exit.
	sample := "#!/bin/sh\nexit 0\n# " + devLaunchDeploySeatExe + "\nbuild\t-trimpath=true\nbuild\tCGO_ENABLED=0\n"
	for _, c := range []struct{ name, body string }{
		{"the text sample", sample},
		{"a text file with the seat's path line", sample + "path\t" + path + "\n"},
		{"a text file with the whole bait", sample + devLaunchDeploySeatBait(module, path)},
		{"an empty file", ""},
	} {
		devLaunchDeploySeatHelperRefuses(t, c.name, []byte(c.body))
		devLaunchDeploySeatKitRefuses(t, c.name, []byte(c.body))
	}
}

func devLaunchDeploySeatOtherCommandRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	module, _ := devLaunchDeployModule(t)
	other := devLaunchDeploySeatFixture(t, "other")
	// The bait is there: a search of the bytes finds the seat's lines.
	for _, line := range []string{"path\t" + devLaunchDeploySeatPath(t) + "\n", "build\tCGO_ENABLED=0\n", "build\t-trimpath=true\n"} {
		if !bytes.Contains(other, []byte(line)) {
			t.Errorf("the other command's executable does not hold %q", line)
		}
	}
	if bytes.Contains(other, []byte("build\t-tags=")) {
		t.Error("the other command's executable holds a tags line")
	}
	if bi, err := buildinfo.Read(bytes.NewReader(other)); err != nil || bi.Path != module+"/cmd/ataniq-other" {
		t.Errorf("the other command's own path is %v (%v), want %s/cmd/ataniq-other", bi, err, module)
	}
	for _, v := range []string{"other", "othermod"} {
		devLaunchDeploySeatHelperRefuses(t, v, devLaunchDeploySeatFixture(t, v))
		devLaunchDeploySeatKitRefuses(t, v, devLaunchDeploySeatFixture(t, v))
	}
}

func devLaunchDeploySeatWrongPlatformRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seat := devLaunchDeploySeatFixture(t, "seat")
	_, infoOff, info := devLaunchDeploySeatSpots(t, seat)
	at := func(text string) int { return infoOff + bytes.Index(info, []byte(text)) }
	arch := devLaunchDeploySeatPatch(t, seat, at("GOARCH=amd64"), "GOARCH=amd64", "GOARCH=arm64")
	machine := func(b []byte) []byte {
		return devLaunchDeploySeatPatch(t, b, 18, "\x3e\x00", "\xb7\x00")
	}
	for _, c := range []struct {
		name string
		body []byte
	}{{"GOARCH=arm64", arch}, {"e_machine 183", machine(seat)}, {"both", machine(arch)},
		{"GOOS=plan9", devLaunchDeploySeatPatch(t, seat, at("GOOS=linux"), "GOOS=linux", "GOOS=plan9")}} {
		devLaunchDeploySeatHelperRefuses(t, c.name, c.body)
	}
	devLaunchDeploySeatKitRefuses(t, "GOARCH=arm64", arch)
}

func devLaunchDeploySeatBuildSettingsRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seat := devLaunchDeploySeatFixture(t, "seat")
	_, infoOff, info := devLaunchDeploySeatSpots(t, seat)
	cgo := devLaunchDeploySeatPatch(t, seat, infoOff+bytes.Index(info, []byte("CGO_ENABLED=0")), "CGO_ENABLED=0", "CGO_ENABLED=1")
	for _, c := range []struct {
		name string
		body []byte
	}{{"tagged", devLaunchDeploySeatFixture(t, "tagged")}, {"notrim", devLaunchDeploySeatFixture(t, "notrim")},
		{"pie", devLaunchDeploySeatFixture(t, "pie")}, {"CGO_ENABLED=1", cgo}} {
		devLaunchDeploySeatHelperRefuses(t, c.name, c.body)
	}
	devLaunchDeploySeatKitRefuses(t, "tagged", devLaunchDeploySeatFixture(t, "tagged"))
}

func devLaunchDeploySeatStructureRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seat := devLaunchDeploySeatFixture(t, "seat")
	nameAt, infoOff, info := devLaunchDeploySeatSpots(t, seat)
	at := func(text string) int { return infoOff + bytes.Index(info, []byte(text)) }
	path := "path\t" + devLaunchDeploySeatPath(t) + "\n"
	patch := func(off int, old, repl string) []byte { return devLaunchDeploySeatPatch(t, seat, off, old, repl) }
	past := make([]byte, 8)
	binary.LittleEndian.PutUint64(past, uint64(len(seat))+4096)
	for _, c := range []struct {
		name string
		body []byte
	}{
		{"the ELF magic", patch(0, "\x7f", "\x7e")},
		{"class 1", patch(4, "\x02", "\x01")},
		{"data 2", patch(5, "\x01", "\x02")},
		{"e_type 3", patch(16, "\x02", "\x03")},
		{"e_shentsize 40", patch(58, "\x40", "\x28")},
		{"e_shoff past the end", patch(40, string(seat[40:48]), string(past))},
		{"the section name .go.buildinfX", patch(nameAt+len(devLaunchDeployBuildInfo)-1, "o", "X")},
		{"the build information magic", patch(infoOff, "\xff", "\xfe")},
		{"pointer size 4", patch(infoOff+14, "\x08", "\x04")},
		{"flags 0", patch(infoOff+15, "\x02", "\x00")},
		{"flags 3", patch(infoOff+15, "\x02", "\x03")},
		{"the start sentinel", patch(at(devLaunchDeploySentStart), devLaunchDeploySentStart[:1], "\x31")},
		{"the end sentinel", patch(at(devLaunchDeploySentEnd)+15, devLaunchDeploySentEnd[15:], "\xf3")},
		{"the byte before the end sentinel", patch(at(devLaunchDeploySentEnd)-1, "\n", " ")},
		{"the path line", patch(at(path)+len(path)-2, path[len(path)-2:len(path)-1], "u")},
		{"cut to its first half", seat[:len(seat)/2]},
		{"empty", nil},
	} {
		devLaunchDeploySeatHelperRefuses(t, c.name, c.body)
	}
}

// devLaunchDeploySeatNeverNames are the programs judge_seat never runs.
var devLaunchDeploySeatNeverNames = regexp.MustCompile("(^|[|;&(]|\\$\\()\\s*(grep|strings|readelf|objdump|file|go|dd)\\s+[-\"'$]|head -c|tail -c")

func devLaunchDeploySeatJudgedAlikeInBoth(t *testing.T) {
	judgeSeat := devLaunchDeployFuncText(t, devLaunchDeployKit, "judge_seat")
	if judgeSeat != devLaunchDeployFuncText(t, devLaunchDeployHelper, "judge_seat") {
		t.Error("judge_seat differs between deploy.sh and deploy-root.sh")
	}
	build := devLaunchDeployFuncText(t, devLaunchDeployKit, "judge_build")
	if build != devLaunchDeployFuncText(t, devLaunchDeployHelper, "judge_build") {
		t.Error("judge_build differs between deploy.sh and deploy-root.sh")
	}
	if strings.Contains(build, "seat") {
		t.Errorf("judge_build still has a seat kind:\n%s", build)
	}
	var code []string
	for _, l := range strings.Split(judgeSeat, "\n") {
		if devLaunchDeployCode(l) {
			code = append(code, l)
		}
	}
	for _, want := range []string{"od -A n -v -t u1", "stat -c %s", "K_SEAT_PATH", "K_SEAT_PLATFORM", " -j ", " -N "} {
		if !strings.Contains(strings.Join(code, "\n"), want) {
			t.Errorf("judge_seat's code does not hold %q", want)
		}
	}
	if !strings.Contains(judgeSeat, devLaunchDeployBuildInfo) {
		t.Error("judge_seat does not name the section .go.buildinfo")
	}
	for _, l := range code {
		if devLaunchDeploySeatNeverNames.MatchString(l) {
			t.Errorf("judge_seat runs a program other than stat and od: %s", l)
		}
	}

	// Each script judges the seat's file with judge_seat once outside its
	// self-test (deploy.sh's run, the helper's install), and none judges it
	// with judge_build.
	for _, c := range []struct{ script, fn string }{{devLaunchDeployKit, "run"}, {devLaunchDeployHelper, "do_install"}} {
		calls := 0
		for _, l := range strings.Split(devLaunchDeployFuncText(t, c.script, c.fn), "\n") {
			if devLaunchDeployCode(l) && strings.Contains(l, `judge_seat "`) {
				calls++
			}
		}
		if calls != 1 {
			t.Errorf("%s: %s calls judge_seat %d times, want once", c.script, c.fn, calls)
		}
		for _, l := range devLaunchDeployCodeLines(t, c.script) {
			if regexp.MustCompile(`judge_build\s+"?(seat|\$K_SEAT)`).MatchString(l) {
				t.Errorf("%s judges the seat with judge_build: %s", c.script, l)
			}
		}
	}

	// Both names blocks hold the two lines, right after the seat's unit.
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		block, _, _ := devLaunchDeploySplit(t, s)
		i := slices.Index(block, "K_SEAT_UNIT="+devLaunchDeploySeatUnit+" # kit")
		if i < 0 || i+2 >= len(block) || block[i+1] != "K_SEAT_PATH="+devLaunchDeploySeatPath(t)+" # kit" || block[i+2] != "K_SEAT_PLATFORM=linux/amd64 # kit" {
			t.Errorf("%s's names block does not hold K_SEAT_PATH and K_SEAT_PLATFORM after K_SEAT_UNIT: %q", s, block)
		}
	}

	// No file of the kit's folder or of the tests is an ELF file.
	for _, dir := range []string{devLaunchDeployDir, "tests"} {
		err := filepath.WalkDir(filepath.Join(root(t), dir), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && bytes.HasPrefix(devLaunchDeployRead(t, p), []byte("\x7fELF")) {
				t.Errorf("%s is an ELF file", p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
