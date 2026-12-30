//go:build linux

package managedprovision

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const (
	inputsRel, lockRel, stampRel = "inputs/sample/lead.json", "inputs/sample/lead.lock", "inputs/sample/lead.provisioned"
	dirRel                       = "inputs/sample"
)

// tree is a temporary tree read through a Rule of its own root and the test's uid.
type tree struct {
	t    *testing.T
	root string
	rule Rule
	gid  uint32
}

func (tr *tree) at(rel string) string { return filepath.Join(tr.root, rel) }

func (tr *tree) must(errs ...error) {
	tr.t.Helper()
	for _, err := range errs {
		if err != nil {
			tr.t.Fatal(err)
		}
	}
}

// put writes a file at exactly the mode.
func (tr *tree) put(rel string, data []byte, mode os.FileMode) {
	tr.t.Helper()
	tr.must(os.WriteFile(tr.at(rel), data, mode), os.Chmod(tr.at(rel), mode))
}

// goodTree adds a good inputs file, lock and stamp.
func newTree(t *testing.T) *tree {
	t.Helper()
	tr := &tree{t: t, root: t.TempDir(), gid: uint32(os.Getegid())}
	tr.rule = Rule{Root: tr.root, Owner: uint32(os.Geteuid())}
	tr.must(os.Chmod(tr.root, 0o755), os.Mkdir(tr.at("inputs"), 0o755), os.Mkdir(tr.at(dirRel), 0o755))
	return tr
}

func goodTree(t *testing.T) *tree {
	tr := newTree(t)
	tr.put(inputsRel, []byte(golden(t)), 0o644)
	tr.put(lockRel, nil, 0o640)
	tr.put(stampRel, nil, 0o644)
	return tr
}

// reads runs Read, OpenLock and CheckStamp below dir and returns their errors.
func (tr *tree) reads(dir string) (errs [3]error) {
	_, _, errs[0] = Read(tr.rule, "/"+dir+"/lead.json")
	l, err := OpenLock(tr.rule, "/"+dir+"/lead.lock", tr.gid)
	if l != nil {
		l.Close()
	}
	errs[1] = err
	_, errs[2] = CheckStamp(tr.rule, "/"+dir+"/lead.provisioned")
	return
}

// refusedAll checks that all three reads are refused as ErrRule.
func refusedAll(t *testing.T, what string, errs [3]error) {
	t.Helper()
	for i, err := range errs {
		refused(t, what+[]string{" (inputs)", " (lock)", " (stamp)"}[i], err, ErrRule)
	}
}

const removedRel = "inputs/sample/lead.removed"

func TestCheckRemoved(t *testing.T) {
	if p, err := RemovedPath("/" + inputsRel); err != nil || p != "/"+removedRel {
		t.Errorf("RemovedPath = %q, %v, want %q", p, err, "/"+removedRel)
	}
	if p, err := RemovedPath("/" + stampRel); err == nil {
		t.Errorf("RemovedPath of a path that is not an inputs file = %q", p)
	}
	tr := newTree(t)
	if ok, err := CheckRemoved(tr.rule, "/"+removedRel); ok || err != nil {
		t.Errorf("no mark = %v, %v, want false, nil", ok, err)
	}
	tr.put(removedRel, nil, 0o644)
	if ok, err := CheckRemoved(tr.rule, "/"+removedRel); !ok || err != nil {
		t.Errorf("a good mark = %v, %v, want true, nil", ok, err)
	}
	// The mark is not the stamp, and neither passes under the other's name.
	if ok, err := CheckStamp(tr.rule, "/"+stampRel); ok || err != nil {
		t.Errorf("the stamp beside a mark = %v, %v, want false, nil", ok, err)
	}
	if ok, err := CheckStamp(tr.rule, "/"+removedRel); ok || !errors.Is(err, ErrInvalid) {
		t.Errorf("CheckStamp of the mark = %v, %v, want false and ErrInvalid", ok, err)
	}
	for _, p := range []string{"/" + stampRel, "/" + inputsRel, "/" + removedRel + "x", "/" + dirRel, "/inputs/Proj/lead.removed", removedRel} {
		if ok, err := CheckRemoved(tr.rule, p); ok || !errors.Is(err, ErrInvalid) {
			t.Errorf("CheckRemoved(%q) = %v, %v, want false and ErrInvalid", p, ok, err)
		}
	}
	for name, edit := range map[string]func(*tree){
		"content":     func(tr *tree) { tr.put(removedRel, []byte("x"), 0o644) },
		"mode 0664":   func(tr *tree) { tr.put(removedRel, nil, 0o664) },
		"a dead link": func(tr *tree) { tr.must(os.Symlink("nowhere", tr.at(removedRel))) },
		"a link to a good mark": func(tr *tree) {
			tr.put(removedRel+".real", nil, 0o644)
			tr.must(os.Symlink("lead.removed.real", tr.at(removedRel)))
		},
		"two links": func(tr *tree) {
			tr.put(removedRel, nil, 0o644)
			tr.must(os.Link(tr.at(removedRel), tr.at(removedRel+".copy")))
		},
		"a folder":          func(tr *tree) { tr.must(os.Mkdir(tr.at(removedRel), 0o755)) },
		"no project folder": func(tr *tree) { tr.must(os.Remove(tr.at(dirRel))) },
		"a loose folder": func(tr *tree) {
			tr.put(removedRel, nil, 0o644)
			tr.must(os.Chmod(tr.at(dirRel), 0o757))
		},
		"another owner": func(tr *tree) {
			tr.put(removedRel, nil, 0o644)
			tr.rule.Owner++
		},
	} {
		tr := newTree(t)
		edit(tr)
		if ok, err := CheckRemoved(tr.rule, "/"+removedRel); ok || !errors.Is(err, ErrRule) {
			t.Errorf("%s: %v, %v, want false and ErrRule", name, ok, err)
		}
	}
}

func TestInputsAbsent(t *testing.T) {
	tr := newTree(t)
	if absent, err := InputsAbsent(tr.rule, "/"+inputsRel); !absent || err != nil {
		t.Errorf("no inputs file = %v, %v, want true, nil", absent, err)
	}
	// What is there is not judged: only a name with nothing at it is absent.
	for name, edit := range map[string]func(*tree){
		"a good file":   func(tr *tree) { tr.put(inputsRel, []byte(golden(t)), 0o644) },
		"a loose mode":  func(tr *tree) { tr.put(inputsRel, []byte(golden(t)), 0o666) },
		"bad content":   func(tr *tree) { tr.put(inputsRel, []byte("not an inputs file"), 0o644) },
		"an empty file": func(tr *tree) { tr.put(inputsRel, nil, 0o644) },
		"a folder":      func(tr *tree) { tr.must(os.Mkdir(tr.at(inputsRel), 0o755)) },
	} {
		tr := newTree(t)
		edit(tr)
		if absent, err := InputsAbsent(tr.rule, "/"+inputsRel); absent || err != nil {
			t.Errorf("%s = %v, %v, want false, nil", name, absent, err)
		}
	}
	for name, edit := range map[string]func(*tree){
		"no project folder": func(tr *tree) { tr.must(os.Remove(tr.at(dirRel))) },
		"a link on the way": func(tr *tree) {
			tr.must(os.Rename(tr.at(dirRel), tr.at("inputs/real")), os.Symlink("real", tr.at(dirRel)))
		},
		"a loose folder":    func(tr *tree) { tr.must(os.Chmod(tr.at(dirRel), 0o775)) },
		"a dead link at it": func(tr *tree) { tr.must(os.Symlink("nowhere", tr.at(inputsRel))) },
		"a link to a file": func(tr *tree) {
			tr.put("real", []byte(golden(t)), 0o644)
			tr.must(os.Symlink("../../real", tr.at(inputsRel)))
		},
		"another owner's":    func(tr *tree) { tr.rule.Owner++ },
		"a loose root of it": func(tr *tree) { tr.must(os.Chmod(tr.root, 0o777)) },
	} {
		tr := newTree(t)
		edit(tr)
		if absent, err := InputsAbsent(tr.rule, "/"+inputsRel); absent || !errors.Is(err, ErrRule) {
			t.Errorf("%s = %v, %v, want false and ErrRule", name, absent, err)
		}
	}
	// ParsePath's error comes back as it is.
	for p, want := range map[string]error{"/" + removedRel: ErrInvalid, "/inputs/sample/other.json": ErrRole, inputsRel: ErrInvalid} {
		if absent, err := InputsAbsent(tr.rule, p); absent || !errors.Is(err, want) {
			t.Errorf("InputsAbsent(%q) = %v, %v, want false and %v", p, absent, err, want)
		}
	}
}

func init() {
	// readGolden returns the golden and what Read gave of it in a tree.
	readGolden := func(t *testing.T) (g string, m Managed, raw []byte) {
		tr := goodTree(t)
		m, raw, err := Read(tr.rule, "/"+inputsRel)
		tr.must(err)
		return golden(t), m, raw
	}
	inputsCases["GoldenRoundTrip"] = func(t *testing.T) {
		g, m, raw := readGolden(t)
		again, err := Encode(m)
		drafted, err2 := Draft(sampleProject, sampleWorkspace, m.Inputs, sampleAgent(), sampleProfile)
		i, j := strings.Index(g, `"inputs":`)+len(`"inputs":`), strings.Index(g, `,"agent":`)
		if err != nil || err2 != nil || string(again) != g || string(drafted) != g || string(raw) != g || string(m.Inputs) != g[i:j] {
			t.Errorf("a form differs from the golden: %v %v", err, err2)
		}
	}
	inputsCases["GoldenDigestIsThePin"] = func(t *testing.T) {
		g, m, raw := readGolden(t)
		again, _ := Encode(m)
		for what, b := range map[string][]byte{"the golden": []byte(g), "Read": raw, "Encode(Decode)": again} {
			if got := Digest(b); got != goldenSHA256 {
				t.Errorf("Digest of %s = %s, want the pin", what, got)
			}
		}
		if other, err := Draft(sampleProject, sampleWorkspace+"x", m.Inputs, sampleAgent(), sampleProfile); err != nil || Digest(other) == goldenSHA256 {
			t.Errorf("a changed member keeps the digest: %v", err)
		}
		// One content has one byte form.
		for name, form := range map[string]string{
			"a space":     strings.Replace(g, `1,"project"`, `1, "project"`, 1),
			"swapped":     strings.Replace(g, `"project":"sample","layout_role":"lead"`, `"layout_role":"lead","project":"sample"`, 1),
			"no final LF": strings.TrimSuffix(g, "\n"),
			"two LF":      g + "\n",
			"CRLF":        strings.TrimSuffix(g, "\n") + "\r\n",
		} {
			if _, err := Decode([]byte(form)); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: err = %v, want ErrInvalid", name, err)
			}
		}
	}
	inputsCases["NotRootOwnedRefused"] = func(t *testing.T) {
		if r := RootRule(); r.Owner != 0 || r.Root != "/" {
			t.Errorf("RootRule() = %+v", r)
		}
		tr := goodTree(t)
		tr.rule.Owner++ // the first folder, the root of the tree, is the test's
		refusedAll(t, "another owner", tr.reads(dirRel))
		const me, other = 1000, 1001
		file := func(mode uint32) *unix.Stat_t {
			return &unix.Stat_t{Mode: unix.S_IFREG | mode, Uid: me, Gid: 50, Nlink: 1}
		}
		dir := &unix.Stat_t{Mode: unix.S_IFDIR | 0o755, Uid: me}
		if judgeFile(file(0o644), me, 0o644, false, 0)+judgeFile(file(0o640), me, 0o640, true, 0)+judgeFolder(dir, me) != "" {
			t.Fatal("a good entry of the owner is refused")
		}
		if judgeFile(file(0o644), other, 0o644, false, 0) == "" || judgeFile(file(0o640), other, 0o640, true, 0) == "" || judgeFolder(dir, other) == "" {
			t.Error("an entry of another owner is accepted")
		}
	}
	inputsCases["LooseModeRefused"] = func(t *testing.T) {
		mode := func(rel string, m os.FileMode, i int) error {
			tr := goodTree(t)
			tr.must(os.Chmod(tr.at(rel), m))
			return tr.reads(dirRel)[i]
		}
		for _, m := range []os.FileMode{0o664, 0o646, 0o666, 0o644 | os.ModeSetuid, 0o644 | os.ModeSetgid, 0o644 | os.ModeSticky} {
			if err := mode(inputsRel, m, 0); !errors.Is(err, ErrRule) {
				t.Errorf("inputs at %v: %v", m, err)
			}
		}
		for _, m := range []os.FileMode{0o600, 0o640} {
			if err := mode(inputsRel, m, 0); err != nil {
				t.Errorf("inputs at %v: %v", m, err)
			}
		}
		for _, m := range []os.FileMode{0o775, 0o757} {
			for i := 0; i < 3; i++ {
				if err := mode(dirRel, m, i); !errors.Is(err, ErrRule) {
					t.Errorf("a folder on the way at %v: %v", m, err)
				}
			}
		}
		for _, m := range []os.FileMode{0o644, 0o660, 0o600, 0o440} {
			if err := mode(lockRel, m, 1); !errors.Is(err, ErrRule) {
				t.Errorf("lock at %v: %v", m, err)
			}
		}
		if err := mode(stampRel, 0o664, 2); !errors.Is(err, ErrRule) {
			t.Errorf("stamp at 0664: %v", err)
		}
	}
	inputsCases["LinkOnTheWayRefused"] = func(t *testing.T) {
		tr := goodTree(t)
		tr.must(os.Symlink("inputs", tr.at("linked")), os.Symlink("sample", tr.at("inputs/lp")))
		refusedAll(t, "a link as a folder", tr.reads("linked/sample"))
		refusedAll(t, "a link as the project folder", tr.reads("inputs/lp"))
		for _, target := range []string{"real", "nowhere"} { // a link as the file: to a good file, dangling
			tr = goodTree(t)
			for _, rel := range []string{inputsRel, lockRel, stampRel} {
				tr.must(os.Rename(tr.at(rel), tr.at(rel+".real")), os.Symlink(filepath.Base(rel)+"."+target, tr.at(rel)))
			}
			refusedAll(t, "a link as the file to "+target, tr.reads(dirRel))
		}
		tr = goodTree(t)
		for _, rel := range []string{inputsRel, lockRel, stampRel} {
			tr.must(os.Link(tr.at(rel), tr.at(rel+".copy")))
		}
		refusedAll(t, "a second link", tr.reads(dirRel))
	}
	inputsCases["OversizeRefused"] = func(t *testing.T) {
		tr := newTree(t)
		tr.put(inputsRel, []byte(strings.Repeat("a", MaxBytes+1)), 0o644)
		_, _, err := Read(tr.rule, "/"+inputsRel)
		refused(t, "65537 bytes", err, ErrRule)
		tr.put(inputsRel, []byte(strings.Repeat("a", MaxBytes)), 0o644)
		if _, _, err := Read(tr.rule, "/"+inputsRel); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrRule) {
			t.Errorf("65536 bytes: err = %v, want the decoder's ErrInvalid", err)
		}
		big := []byte(`{"x":"` + strings.Repeat("p", MaxBytes) + `"}`) // Encode refuses a form over MaxBytes
		if _, err := Draft(sampleProject, sampleWorkspace, big, sampleAgent(), sampleProfile); !errors.Is(err, ErrInvalid) {
			t.Errorf("a form over %d bytes: err = %v", MaxBytes, err)
		}
	}
	inputsCases["KeyNotThePathRefused"] = func(t *testing.T) {
		tr := goodTree(t)
		tr.must(os.Mkdir(tr.at("inputs/p2"), 0o755))
		tr.put("inputs/p2/lead.json", []byte(strings.Replace(golden(t), `"project":"sample"`, `"project":"p1"`, 1)), 0o644)
		if _, _, err := Read(tr.rule, "/inputs/p2/lead.json"); !errors.Is(err, ErrKey) {
			t.Errorf("a file of p1 at the path of p2: err = %v, want ErrKey", err)
		}
		for _, p := range []string{"inputs/p/lead.json", "/inputs//p/lead.json", "/lead.json", "/inputs/Proj/lead.json",
			"/inputs/-p/lead.json", "/inputs/" + strings.Repeat("a", 64) + "/lead.json", "/inputs/p/lead"} {
			if _, _, err := ParsePath(p); err == nil {
				t.Errorf("ParsePath accepted %q", p)
			}
		}
	}
	inputsCases["LockFileRule"] = func(t *testing.T) {
		tr := goodTree(t)
		first, err := OpenLock(tr.rule, "/"+lockRel, tr.gid)
		tr.must(err)
		if fl, err := unix.FcntlInt(first.f.Fd(), unix.F_GETFL, 0); err != nil || fl&unix.O_ACCMODE != unix.O_RDONLY {
			t.Errorf("the lock is not open read-only: %d, %v", fl, err)
		}
		tr.must(first.Take())
		second, err := OpenLock(tr.rule, "/"+lockRel, tr.gid)
		tr.must(err)
		if err := second.Take(); !errors.Is(err, ErrLockHeld) {
			t.Errorf("a second Take: err = %v, want ErrLockHeld", err)
		}
		tr.must(first.Close())
		if err := second.Take(); err != nil {
			t.Errorf("Take after the first Close: %v", err)
		}
		tr.must(second.Close())
		for name, edit := range map[string]func(*tree){
			"content":   func(tr *tree) { tr.put(lockRel, []byte("x"), 0o640) },
			"two links": func(tr *tree) { tr.must(os.Link(tr.at(lockRel), tr.at(lockRel+".copy"))) },
			"a folder":  func(tr *tree) { tr.must(os.Remove(tr.at(lockRel)), os.Mkdir(tr.at(lockRel), 0o750)) },
			"a link": func(tr *tree) {
				tr.must(os.Rename(tr.at(lockRel), tr.at("real")), os.Symlink("../../real", tr.at(lockRel)))
			},
			"no file": func(tr *tree) { tr.must(os.Remove(tr.at(lockRel))) },
			"a group": func(tr *tree) { tr.gid++ },
		} {
			tr := goodTree(t)
			edit(tr)
			if _, err := OpenLock(tr.rule, "/"+lockRel, tr.gid); !errors.Is(err, ErrRule) {
				t.Errorf("%s: err = %v, want ErrRule", name, err)
			}
		}
	}
	inputsCases["StampRule"] = func(t *testing.T) {
		tr := newTree(t)
		if ok, err := CheckStamp(tr.rule, "/"+stampRel); ok || err != nil {
			t.Errorf("no stamp = %v, %v, want false, nil", ok, err)
		}
		tr.put(stampRel, nil, 0o644)
		if ok, err := CheckStamp(tr.rule, "/"+stampRel); !ok || err != nil {
			t.Errorf("a good stamp = %v, %v, want true, nil", ok, err)
		}
		// Anything else at the name, or on the way, is neither present nor absent.
		for name, edit := range map[string]func(*tree){
			"content":      func(tr *tree) { tr.put(stampRel, []byte("x"), 0o644) },
			"a loose mode": func(tr *tree) { tr.put(stampRel, nil, 0o664) },
			"two links": func(tr *tree) {
				tr.put(stampRel, nil, 0o644)
				tr.must(os.Link(tr.at(stampRel), tr.at(stampRel+".copy")))
			},
			"a link":         func(tr *tree) { tr.must(os.Symlink("nowhere", tr.at(stampRel))) },
			"a folder":       func(tr *tree) { tr.must(os.Mkdir(tr.at(stampRel), 0o755)) },
			"a FIFO":         func(tr *tree) { tr.must(unix.Mkfifo(tr.at(stampRel), 0o644)) },
			"a loose folder": func(tr *tree) { tr.must(os.Chmod(tr.at(dirRel), 0o757)) },
			"no folder":      func(tr *tree) { tr.must(os.Remove(tr.at(dirRel))) },
		} {
			tr := newTree(t)
			edit(tr)
			if ok, err := CheckStamp(tr.rule, "/"+stampRel); ok || !errors.Is(err, ErrRule) {
				t.Errorf("%s: %v, %v, want false and ErrRule", name, ok, err)
			}
		}
	}
}
