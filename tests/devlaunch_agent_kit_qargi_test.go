//go:build linux

package tests

import (
	"archive/tar"
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func dlakTar(t *testing.T, entries ...tar.Header) string {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, h := range entries {
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestDevLaunchAgentKitQargiArchive(t *testing.T) {
	dlakUnprivileged(t)
	program := tar.Header{Name: "bin/qargi", Mode: 0100}
	file := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg} }
	link := func(name, target string) tar.Header {
		return tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target}
	}
	const (
		nameRule   = "each name must be relative printable ASCII without backslashes or empty, . or .. parts"
		kindRule   = "only regular files, folders and symbolic links are allowed"
		modeRule   = "setuid, setgid and sticky bits are refused"
		binRule    = "bin/qargi must be a regular file with an execute bit"
		linkRule   = "a symbolic link leads outside the tree"
		parentRule = "an entry lies below a link or file"
	)
	for _, c := range []struct {
		name, rule string
		entries    []tar.Header
	}{
		{"absolute", nameRule, []tar.Header{file("/outside")}},
		{"dotdot", nameRule, []tar.Header{file("hidden/../file")}},
		{"dot", nameRule, []tar.Header{file("./file")}},
		{"empty", nameRule, []tar.Header{file("hidden//file")}},
		{"folder", "an empty name part", []tar.Header{{Name: "a//", Typeflag: tar.TypeDir}}},
		{"backslash", nameRule, []tar.Header{file("bad\\file")}},
		{"newline", nameRule, []tar.Header{file("hidden\n-rwxr-xr-x 0/0 0 bin/qargi")}},
		{"pax", nameRule, []tar.Header{file(strings.Repeat("z", 120) + "\n")}},
		{"nonascii", nameRule, []tar.Header{file("caf\u00e9")}},
		{"escape", linkRule, []tar.Header{link("lib/file", "../../outside")}},
		{"absolute-link", "a symbolic link needs a relative printable target", []tar.Header{link("file", "/elsewhere")}},
		{"chain", linkRule, []tar.Header{link("up", "."), link("out", "up/../outside")}},
		{"below", parentRule, []tar.Header{link("dir", "lib"), file("dir/file")}},
		{"below-first", parentRule, []tar.Header{file("dir/file"), link("dir", "lib")}},
		{"hard", kindRule, []tar.Header{{Name: "hard", Typeflag: tar.TypeLink, Linkname: "bin/qargi"}}},
		{"fifo", kindRule, []tar.Header{{Name: "pipe", Typeflag: tar.TypeFifo}}},
		{"device", kindRule, []tar.Header{{Name: "device", Typeflag: tar.TypeChar}}},
		{"duplicate", "a name occurs twice", []tar.Header{program}},
		{"setuid", modeRule, []tar.Header{{Name: "exec", Mode: 04755}}},
		{"setgid", modeRule, []tar.Header{{Name: "exec", Mode: 02755}}},
		{"sticky", modeRule, []tar.Header{{Name: "exec", Mode: 01755}}},
		{"missing", binRule, nil},
		{"not-executable", binRule, []tar.Header{file("bin/qargi")}},
		{"program-link", binRule, []tar.Header{link("bin/qargi", "other")}},
		{"hook", "the top name guard-hook is reserved", []tar.Header{file("guard-hook")}},
		{"implicit-hook", "the top name guard-hook is reserved", []tar.Header{file("guard-hook/file")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.rule != binRule {
				c.entries = append([]tar.Header{program}, c.entries...)
			}
			dlakBadTar(t, dlakTar(t, c.entries...), c.rule)
		})
	}
	t.Run("count", func(t *testing.T) {
		entries := []tar.Header{program}
		for i := 0; i < 20000; i++ {
			entries = append(entries, file(fmt.Sprint(i)))
		}
		dlakBadTar(t, dlakTar(t, entries...), "more than 20000 entries")
	})
	t.Run("truncated", func(t *testing.T) {
		dlakBadTar(t, dlakTar(t, program)[:512], "the tar is cut short or has data after its last member")
	})
}

func dlakBadTar(t *testing.T, data, rule string) {
	t.Helper()
	dir := t.TempDir()
	dlakWrite(t, filepath.Join(dir, "args"), string(dlakRead(t, dlakSamples+"/sample-claude/args")))
	dlakWrite(t, filepath.Join(dir, "expected.txt"), "refused: qargi-tree "+rule+"\n")
	if err := os.WriteFile(filepath.Join(dir, "qargi.tar"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	out, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--self-test", "case", dir)
	if code != 0 || out != "self-test: ok bad "+filepath.Base(dir)+"\n" {
		t.Errorf("archive case exited %d: %s", code, out)
	}
}

func dlakQargiRootTools(t *testing.T, bin string) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	dlakLink(t, python, filepath.Join(bin, "python3"))
	body := testShebang + "test \"$1 $2 $3\" = '-hR root:root --' && test -d \"$4/bin\"\n"
	if err := os.WriteFile(filepath.Join(bin, "chown"), []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
}

func dlakQargiName(t *testing.T, out string) string {
	t.Helper()
	sum := func(file string) string {
		b, err := os.ReadFile(filepath.Join(out, file))
		if err != nil {
			t.Fatal(err)
		}
		return dlakSha(b)
	}
	return dlakClaude.hookDir + "-" + dlakSha([]byte(sum("qargi.tar") + sum("guard-hook")))[:16]
}

const dlakNoQargi = "Without a Qargi tree the guard hook denies every call of an agent."

func TestDevLaunchAgentKitQargiGoldens(t *testing.T) {
	dlakUnprivileged(t)
	for _, x := range []dlakXRun{
		{name: "golden-qargi-tree", words: []string{"qargi-tree"}},
		{name: "golden-update-qargi-tree", update: true, words: []string{"fresh", "qargi-tree"}},
	} {
		out, text := x.run(t, "")
		for _, name := range []string{"lead.json", "SHA256SUMS", "STEPS"} {
			if dlakXOut(t, out, name) != string(dlakRead(t, dlakSamples+"/"+x.name+"/"+name)) {
				t.Errorf("%s differs in %s", x.name, name)
			}
		}
		base := "golden-claude"
		if x.update {
			base = "golden-update-fresh"
		}
		folder := dlakConstsOf(t).agents + "/" + dlakQargiName(t, out)
		want := strings.Replace(string(dlakRead(t, dlakSamples+"/"+base+"/lead.json")), dlakConstsOf(t).agents+"/"+dlakClaude.hookDir, folder, 1)
		if dlakXOut(t, out, "lead.json") != want {
			t.Fatal("the only change must be qargi_install")
		}
		steps := dlakSteps(text)
		if !strings.Contains(string(dlakRead(t, dlakSamples+"/"+base+"/STEPS")), dlakNoQargi) || strings.Contains(text, dlakNoQargi) {
			t.Error("only a lead without a Qargi tree needs the warning")
		}
		dlakCheckPlan(t, steps, dlakInstalledSum(t, x.name))
		at := slices.IndexFunc(steps, func(s dlakStep) bool { return s.id == "qargi" })
		prev, count := "agent", 28
		if x.update {
			prev, count = "hook", 6
		}
		if len(steps) != count || at < 1 || steps[at].who != "root, lead" || steps[at-1].id != prev || steps[at+1].id != "inputs" {
			t.Errorf("wrong Qargi step in %s", x.name)
		}
		check := dlakStepByID(steps, "check").cmds
		hook := dlakSha(dlakRead(t, dlakPack+"guard-hook"))
		if len(check) != 4 || !strings.Contains(check[2], hook+"  "+folder+"/guard-hook") ||
			!strings.Contains(check[2], dlakSha([]byte("sample\n"))+"  "+folder+"/bin/qargi") ||
			check[3] != "stat -c '%U:%G %a %n' -- "+folder+" "+folder+"/bin/qargi "+folder+"/guard-hook" {
			t.Error("check did not read back the Qargi folder, program and hook")
		}
	}
}

func TestDevLaunchAgentKitQargiRoot(t *testing.T) {
	for _, what := range []string{"install", "stale", "qargi.tar", "guard-hook", "rename", "writable", "link", "file", "race"} {
		t.Run(what, func(t *testing.T) {
			h := dlakRootHostOf(t, dlakClaude, "qargi-tree")
			dlakMkdir(t, h.libs)
			name := dlakQargiName(t, h.out)
			dst := filepath.Join(h.libs, name)
			cmds := dlakStepByID(h.steps, "qargi").cmds
			if len(cmds) != 2 || strings.Count(cmds[1], "install -T -o root -g root -m 0600 ") != 2 ||
				!strings.Contains(cmds[1], "-type d -uid 0 ! -perm /022") || !strings.Contains(cmds[1], "mv -nT --") {
				t.Fatal("missing private copies, ownership check or no-replace rename")
			}
			switch what {
			case "qargi.tar", "guard-hook":
				dlakWrite(t, filepath.Join(h.out, what), "changed")
			case "rename":
				h.noMove = name
			case "link":
				dlakLink(t, h.host, dst)
			case "file":
				dlakWrite(t, dst, "keep")
			case "writable":
				dlakMkdir(t, dst)
				dlakChmod(t, dst, 0775)
			case "stale":
				dlakMkdir(t, filepath.Join(h.conf, "sandbox-inputs"))
				p := filepath.Join(h.conf, "sandbox-inputs", dlakSample)
				dlakMkdir(t, p)
				dlakWrite(t, filepath.Join(p, "lead.json"), "changed")
			case "race":
				mkdir, err := exec.LookPath("mkdir")
				if err != nil {
					t.Fatal(err)
				}
				h.meanwhile = dlakReal(mkdir) + " -m 0755 -- \"$a\""
			}
			before := dlakSnapshot(t, h.host)
			out, errOut, code := h.run(t, "qargi", -1)
			if what != "install" && what != "race" {
				if code != 1 || !strings.Contains(errOut, "stop: ") || !maps.Equal(before, dlakSnapshot(t, h.host)) {
					t.Fatalf("expected stop without changes, got %d %q %q", code, out, errOut)
				}
				return
			}
			if what == "race" {
				if code != 1 || !strings.Contains(errOut, "stop: the installed bin/qargi or guard-hook differs") {
					t.Fatalf("accepted an empty folder after the rename: %d %q", code, errOut)
				}
			} else if code != 0 || out != "" || errOut != "" {
				t.Fatalf("exit %d %q %q", code, out, errOut)
			}
			if entries, err := os.ReadDir(h.libs); err != nil || len(entries) != 1 || entries[0].Name() != name {
				t.Fatalf("staging files left: %v %v", entries, err)
			}
			if what == "race" {
				if files, err := os.ReadDir(dst); err != nil || len(files) != 0 {
					t.Fatal("replaced the other folder")
				}
				return
			}
			for p, mode := range map[string]os.FileMode{"": 0555, "bin": 0555, "bin/qargi": 0555, "read me": 0444, "guard-hook": 0555} {
				if s, err := os.Lstat(filepath.Join(dst, p)); err != nil || s.Mode().Perm() != mode {
					t.Errorf("%s mode: %v %v", p, s, err)
				}
			}
			if target, err := os.Readlink(filepath.Join(dst, "bin/notes")); err != nil || target != "../read me" {
				t.Fatal("lost link")
			}
			if dlakXOut(t, dst, "bin/qargi") != "sample\n" || dlakXOut(t, dst, "guard-hook") != string(dlakRead(t, dlakPack+"guard-hook")) {
				t.Fatal("wrong program or hook")
			}
			info, err := os.Stat(dst)
			if err != nil {
				t.Fatal(err)
			}
			dlakRemove(t, filepath.Join(h.out, "qargi.tar"))
			if _, stderr, code := h.run(t, "qargi", -1); code != 0 {
				t.Fatalf("second install: %d %q", code, stderr)
			}
			if again, err := os.Stat(dst); err != nil || !os.SameFile(info, again) {
				t.Fatal("second install replaced the folder")
			}
			check := dlakStepByID(h.steps, "check").cmds[2:3]
			if _, stderr, code := h.runCommands(t, check); code != 0 {
				t.Fatalf("check of installed program: %d %q", code, stderr)
			}
			for _, p := range []string{"guard-hook", "bin/qargi"} {
				file := filepath.Join(dst, p)
				put := func(text string) {
					dlakChmod(t, file, 0755)
					dlakWrite(t, file, text)
					dlakChmod(t, file, 0555)
				}
				whole := dlakXOut(t, dst, p)
				put("changed")
				if _, _, code := h.runCommands(t, check); code == 0 {
					t.Fatalf("check accepted a changed %s", p)
				}
				before = dlakSnapshot(t, h.host)
				if _, stderr, code := h.run(t, "qargi", -1); code != 1 || !strings.Contains(stderr, "stop: the installed bin/qargi or guard-hook differs") || !maps.Equal(before, dlakSnapshot(t, h.host)) {
					t.Fatalf("expected stop without replacing a changed %s: %d %q", p, code, stderr)
				}
				put(whole)
			}
		})
	}
}

func TestDevLaunchAgentKitQargiUpdate(t *testing.T) {
	dlakUnprivileged(t)
	old := dlakRead(t, dlakSamples+"/golden-qargi-tree/lead.json")
	for _, change := range []string{"omitted", "same", "different", "none", "new-client"} {
		t.Run(change, func(t *testing.T) {
			installed := old
			if change == "new-client" {
				installed = dlakRead(t, dlakSamples+"/sample-update/lead.json")
			}
			r, _ := dlakUpdateRoot(t, dlakRootOpts{}, installed)
			out := r + "/out"
			args := []string{"--self-test", "update", r, out, "continue"}
			switch change {
			case "omitted":
			case "none":
				args = append(args, "none")
			case "different":
				// A Git archive can carry both a global comment and long pax paths.
				data := dlakTar(t, tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": strings.Repeat("a", 40)}},
					tar.Header{Name: "bin/qargi", Mode: 0001}, tar.Header{Name: strings.Repeat("long ", 24)})
				dlakWrite(t, r+"/qargi.tar", data)
				args = append(args, "qargi-tree")
			default:
				args = append(args, "qargi-tree")
			}
			text, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, args...)
			if change == "omitted" {
				if code != 2 || !strings.HasPrefix(text, "refused: qargi-tree ") || !strings.Contains(text, "--qargi-tree FILE") || !strings.Contains(text, "--qargi-tree none") {
					t.Fatalf("update without a choice: %d %s", code, text)
				}
				return
			}
			if code != 0 {
				t.Fatalf("update: %d %s", code, text)
			}
			steps := dlakSteps(text)
			dlakCheckPlan(t, steps, dlakSha(installed))
			after := dlakStepByID(steps, "after").text
			lead := dlakXOut(t, out, "lead.json")
			if change == "none" {
				if dlakStepByID(steps, "qargi").id != "" || !strings.Contains(after, "gives up its Qargi tree") || !strings.Contains(after, dlakNoQargi) || lead != dlakUpdates[1].golden(t, "lead.json") {
					t.Error("the deliberate removal did not return to the shared hook")
				}
				return
			}
			name := dlakQargiName(t, out)
			if !strings.Contains(lead, name) || strings.Contains(after, name) != (change != "same") || dlakStepByID(steps, "qargi").id == "" {
				t.Errorf("wrong Qargi update for %s", change)
			}
			if change == "different" && dlakXOut(t, out, "qargi.tar") != dlakXOut(t, r, "qargi.tar") {
				t.Error("the archive changed")
			}
			if change == "new-client" && (steps[1].id != "agent" || steps[2].id != "qargi") {
				t.Error("a new client needs both installs")
			}
		})
	}
}

func TestDevLaunchAgentKitQargiFile(t *testing.T) {
	dlakUnprivileged(t)
	for _, kind := range []string{"link", "empty", "folder", "too-large", "invalid"} {
		t.Run(kind, func(t *testing.T) {
			r := dlakRoot(t, "", dlakRootOpts{})
			p := r + "/qargi.tar"
			switch kind {
			case "link":
				dlakLink(t, r+"/usr/bin/pasta", p)
			case "folder":
				dlakMkdir(t, p)
			case "empty":
				dlakWrite(t, p, "")
			case "too-large":
				dlakWrite(t, p, "")
				if err := os.Truncate(p, (128<<20)+1); err != nil {
					t.Fatal(err)
				}
			case "invalid":
				dlakWrite(t, p, "not a tar")
			}
			text, code, _ := dlakSampleRun(t, "", r, r+"/out", "qargi-tree")
			if code != 2 || !strings.HasPrefix(text, "refused: qargi-tree ") || strings.Count(text, "\n") != 1 {
				t.Errorf("bad file gave %d: %s", code, text)
			}
		})
	}
	if _, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--dry", "--agent", "claude", "--qargi-tree", "none"); code != 2 {
		t.Error("dry took the option")
	}
}

// The Qargi step combines both copies, comparison and publication in one
// subshell so its exit trap can clean up after any failure.
func dlakQargiFaults(cmds []string, sums map[string]string) []string {
	if len(cmds) != 2 || dlakRootSource.MatchString(cmds[0]) {
		return []string{"qargi: expected the lead.json check and a single install command"}
	}
	cmd := cmds[1]
	const copyFiles = `install -T -o root -g root -m 0600 OUT/qargi.tar "$stage/qargi.tar" && install -T -o root -g root -m 0600 OUT/guard-hook "$stage/guard-hook"`
	compare := `(cd -- "$stage" && printf '%s\n' '` + sums["OUT/qargi.tar"] + `  qargi.tar' '` + sums["OUT/guard-hook"] + `  guard-hook' | sha256sum --check --strict --status)`
	rest := strings.Replace(cmd, copyFiles, "", 1)
	if dlakRootSource.MatchString(rest) || !strings.Contains(cmd, copyFiles+" || stop 'cannot copy Qargi or the hook'; "+compare+` || stop 'the Qargi archive or hook differs'; (cd -- "$stage" && python3 -ISB`) {
		return []string{"qargi: both private copies must match their literals before unpacking"}
	}
	return nil
}
