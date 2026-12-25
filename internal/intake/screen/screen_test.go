package screen

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestScreenCleanHistoryPasses: plain files, an executable file, a merge
// commit and a deleted file give no finding, with and without known commits.
func TestScreenCleanHistoryPasses(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me\n")
	l.put("src/main.go", "package main\n")
	l.putExec("bin/run.sh", "#!/bin/sh\nexit 0\n")
	root := l.commit("root\n")
	l.put("src/main.go", "package main\n\nfunc main() {}\n")
	a := l.commit("change main\n")
	l.checkout(root)
	l.put("docs/guide.md", "a guide\n")
	b := l.commit("add a guide\n")
	l.checkout(a)
	l.put("docs/guide.md", "a guide\n")
	merge := l.commit("merge\n", a, b)
	l.remove("README.md")
	tip := l.commit("remove the readme\n")

	c := testConfig()
	c.LoginNames = []string{"sample-login"}
	refs := []string{"refs/heads/work"}
	want(t, l.check(c, refs, []string{tip}, nil))
	want(t, l.check(c, refs, []string{tip}, []string{root}))
	want(t, l.check(c, refs, []string{tip, merge}, []string{a}))
	want(t, l.check(c, refs, nil, nil))
	want(t, l.check(c, refs, []string{tip}, []string{tip}))
}

// TestScreenRefusesALinkAddedAndRemoved: every commit is judged, so a link
// that one commit adds and the next removes is found, although the net
// change of the branch holds no link.
func TestScreenRefusesALinkAddedAndRemoved(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me\n")
	base := l.commit("root\n")
	l.link("src/shortcut", "../README.md")
	l.commit("add a link\n")
	l.remove("src/shortcut")
	tip := l.commit("remove the link\n")
	if out := l.run(nil, "diff-tree", "-r", "--raw", base, tip); out != "" {
		t.Fatalf("the net change is not empty: %q", out)
	}
	want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLink, 1)
}

// TestScreenRefusesASubmodule: a gitlink entry.
func TestScreenRefusesASubmodule(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me\n")
	base := l.commit("root\n")
	l.gitlink("vendor/lib")
	tip := l.commit("add a submodule\n")
	want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindSubmodule, 1)
}

// TestScreenRefusesAnOddMode: git cannot be made to report an entry with a
// mode other than the four. A tree object written byte by byte with the mode
// 100664 (as old versions of git wrote) is read by git as 100644, and one
// with 100000 likewise, so the history passes; the rule is tested on the
// record judge.
func TestScreenRefusesAnOddMode(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me\n")
	base := l.commit("root\n")
	id := l.blob("plain text\n")
	for _, mode := range []string{"100664", "100000", "100600"} {
		raw := []byte(mode + " odd.txt\x00")
		raw = append(raw, hexBytes(t, id)...)
		tree := l.run(raw, "hash-object", "-t", "tree", "--literally", "-w", "--stdin")
		tip := l.commitTree(tree, "an odd mode\n", base)
		got := l.run(nil, "diff-tree", "-r", "--raw", base, tip)
		if !strings.Contains(got, " 100644 ") {
			t.Errorf("%s: git reports %q; the screen would count the kind mode", mode, got)
		}
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}))
	}

	s, err := New(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []uint32{0o100664, 0o100600, 0o100000, 0o040000, 0o000644, 0o170000} {
		f := findings{}
		rec := record{newMode: mode, newID: id, oldID: zeroID, status: 'A', path: "odd.txt"}
		if file, _ := s.judge(rec, f); file {
			t.Errorf("%06o: the content would be judged as a file", mode)
		}
		if len(f) != 1 || f[KindMode] != 1 {
			t.Errorf("%06o: findings %v, want mode 1", mode, f)
		}
	}
	for _, mode := range []uint32{0o100644, 0o100755} {
		f := findings{}
		file, content := s.judge(record{newMode: mode, newID: id, oldID: zeroID, status: 'A', path: "file.txt"}, f)
		if !file || !content || len(f) != 0 {
			t.Errorf("%06o: file %v content %v findings %v", mode, file, content, f)
		}
		// A change of the mode alone names the same object: it is a file
		// whose content was judged where it came in.
		file, content = s.judge(record{oldMode: modeFile, newMode: mode, newID: id, oldID: id, status: 'M', path: "file.txt"}, f)
		if !file || content || len(f) != 0 {
			t.Errorf("%06o from 100644: file %v content %v findings %v", mode, file, content, f)
		}
	}
}

const zeroID = "0000000000000000000000000000000000000000"

func hexBytes(t *testing.T, id string) []byte {
	t.Helper()
	out := make([]byte, len(id)/2)
	for i := range out {
		var b byte
		for _, c := range id[2*i : 2*i+2] {
			b <<= 4
			switch {
			case c >= '0' && c <= '9':
				b |= byte(c - '0')
			case c >= 'a' && c <= 'f':
				b |= byte(c-'a') + 10
			default:
				t.Fatalf("not hex: %q", id)
			}
		}
		out[i] = b
	}
	return out
}

// longPath returns a path of n bytes whose elements are at most 200 bytes.
func longPath(n int) string {
	var b strings.Builder
	for b.Len() < n {
		if b.Len() > 0 {
			b.WriteByte('/')
		}
		b.WriteString(strings.Repeat("e", min(200, n-b.Len())))
	}
	return b.String()
}

// TestScreenRefusesNames: each odd name is the kind name; the names at the
// edge of the limits pass.
func TestScreenRefusesNames(t *testing.T) {
	cases := []struct {
		name, path string
		bad        bool
	}{
		{"a control character", "src/a\x01b.txt", true},
		{"a newline", "src/a\nb.txt", true},
		{"a colon", "src/a:b.txt", true},
		{"an element of 256 bytes", "src/" + strings.Repeat("n", 256), true},
		{"an element of 255 bytes", "src/" + strings.Repeat("n", 255), false},
		{"a path of 4 097 bytes", longPath(4097), true},
		{"a path of 4 096 bytes", longPath(4096), false},
		{".GIT", ".GIT/config", true},
		{".git.", "src/.git./config", true},
		{".git with a blank", ".git /config", true},
		{".Git. .", ".Git. ./hooks", true},
		{".gitignore", ".gitignore", false},
		{"git", "git/x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.path) != 4097 && len(tc.path) != 4096 && strings.HasPrefix(tc.name, "a path") {
				t.Fatalf("path is %d bytes", len(tc.path))
			}
			l := newLab(t)
			l.put("README.md", "read me\n")
			base := l.commit("root\n")
			l.put(tc.path, "content\n")
			tip := l.commit("add a file\n")
			err := l.check(testConfig(), nil, []string{tip}, []string{base})
			if tc.bad {
				want(t, err, KindName, 1)
			} else {
				want(t, err)
			}
		})
	}
	for _, p := range []string{"", "a//b", "/a", "a/", ".", "a/./b", "..", "a/../b"} {
		if !badName(p) {
			t.Errorf("badName(%q) = false", p)
		}
	}
}

// TestScreenRefusesALargeFile: a file of MaxBlobBytes plus one byte is the
// kind large-file; one of exactly MaxBlobBytes passes. A commit object over
// MaxBlobBytes is large-file too, and is not searched for the markers; its
// parents are still read.
func TestScreenRefusesALargeFile(t *testing.T) {
	c := testConfig()
	c.MaxBlobBytes = 1024
	for _, tc := range []struct {
		size int
		bad  bool
	}{{1024, false}, {1025, true}} {
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		l.put("data.bin", strings.Repeat("x", tc.size))
		tip := l.commit("add data\n")
		err := l.check(c, nil, []string{tip}, []string{base})
		if tc.bad {
			want(t, err, KindLargeFile, 1)
		} else {
			want(t, err)
		}
	}
	// The content of a file over the limit is not read: a marker in it is
	// not found, and the size alone refuses it.
	l := newLab(t)
	l.put("README.md", "read me\n")
	base := l.commit("root\n")
	l.put("data.bin", sampleMarker+strings.Repeat("x", int(c.MaxBlobBytes)+1-len(sampleMarker)))
	tip := l.commit("add data\n")
	want(t, l.check(c, nil, []string{tip}, []string{base}), KindLargeFile, 1)

	t.Run("a commit object", func(t *testing.T) {
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		tree := l.tree(l.files)
		// The header of a commit on this tree and parent has a fixed size:
		// the dates keep their number of digits.
		head := l.size(l.commitTree(tree, "x", base)) - 1
		body := func(n int64) string { return sampleMarker + strings.Repeat("m", int(n)-len(sampleMarker)) }
		exact := l.commitTree(tree, body(c.MaxBlobBytes-head), base)
		if l.size(exact) != c.MaxBlobBytes {
			t.Fatalf("commit of %d bytes", l.size(exact))
		}
		want(t, l.check(c, nil, []string{exact}, []string{base}), KindLoginMarker, 1)
		over := l.commitTree(tree, body(c.MaxBlobBytes-head+1), base)
		want(t, l.check(c, nil, []string{over}, []string{base}), KindLargeFile, 1)
		// A link in a side branch, brought in by a large merge, is judged in
		// its own commit and not again: the merge's parents were read.
		l.link("src/shortcut", "../README.md")
		side := l.commit("a link\n", base)
		merge := l.commitTree(l.tree(l.files), strings.Repeat("m", int(c.MaxBlobBytes)), over, side)
		want(t, l.check(c, nil, []string{merge}, []string{base}), KindLargeFile, 2, KindLink, 1)
	})
}

// TestScreenRefusesALoginName: an element that is a configured login name,
// at the top, in a folder and as a folder. A name that only holds it passes.
func TestScreenRefusesALoginName(t *testing.T) {
	name := "sample" + "-" + "login"
	c := testConfig()
	c.LoginNames = []string{"other-login", name}
	for _, tc := range []struct {
		path string
		bad  bool
	}{
		{name, true},
		{"notes/" + name, true},
		{name + "/notes.txt", true},
		{name + ".txt", false},
		{"notes/my-" + name, false},
	} {
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		l.put(tc.path, "content\n")
		tip := l.commit("add a file\n")
		err := l.check(c, nil, []string{tip}, []string{base})
		if tc.bad {
			want(t, err, KindLoginName, 1)
		} else {
			want(t, err)
		}
	}
}

// TestScreenRefusesAMarker: a marker in a file, a file name, a folder name, a
// commit message, an author name, a committer mail and a ref name. A marker
// cut in two by a line break is not found: the search is for the plain
// bytes, and that is its stated limit.
func TestScreenRefusesAMarker(t *testing.T) {
	setup := func(t *testing.T) (*lab, string) {
		l := newLab(t)
		l.put("README.md", "read me\n")
		return l, l.commit("root\n")
	}
	t.Run("in a file", func(t *testing.T) {
		l, base := setup(t)
		l.put("notes.txt", "before "+sampleMarker+" after\n")
		tip := l.commit("add notes\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLoginMarker, 1)
	})
	t.Run("in a file name", func(t *testing.T) {
		// An empty file whose name is the marker: no other kind fires.
		l, base := setup(t)
		l.put("notes/"+sampleMarker+".md", "")
		tip := l.commit("add notes\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLoginMarker, 1)
	})
	t.Run("in a folder name", func(t *testing.T) {
		// Each record under the folder holds the marker in its path.
		l, base := setup(t)
		l.put("notes/x-"+sampleMarker+"-y/a.md", "")
		l.put("notes/x-"+sampleMarker+"-y/b.md", "plain\n")
		tip := l.commit("add notes\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLoginMarker, 2)
	})
	t.Run("in a commit message", func(t *testing.T) {
		l, base := setup(t)
		l.put("notes.txt", "plain\n")
		tip := l.commit("add notes\n\nthe body names " + sampleMarker + "\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLoginMarker, 1)
	})
	t.Run("in an author name", func(t *testing.T) {
		l, base := setup(t)
		l.put("notes.txt", "plain\n")
		l.authorName = "Name " + sampleMarker
		tip := l.commit("add notes\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLoginMarker, 1)
	})
	t.Run("in a committer mail", func(t *testing.T) {
		l, base := setup(t)
		l.put("notes.txt", "plain\n")
		l.committerMail = sampleMarker + "@example.invalid"
		tip := l.commit("add notes\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}), KindLoginMarker, 1)
	})
	t.Run("in a branch name", func(t *testing.T) {
		l, base := setup(t)
		l.put("notes.txt", "plain\n")
		tip := l.commit("add notes\n")
		refs := []string{"refs/heads/work", "refs/heads/" + sampleMarker}
		want(t, l.check(testConfig(), refs, []string{tip}, []string{base}), KindLoginMarker, 1)
	})
	t.Run("in a deleted path", func(t *testing.T) {
		// The file came in with a known commit; the new commit deletes it,
		// and its path is still a changed path.
		l, _ := setup(t)
		l.put("notes/"+sampleMarker+".md", "plain\n")
		known := l.commit("add notes\n")
		l.remove("notes/" + sampleMarker + ".md")
		tip := l.commit("remove notes\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{known}), KindLoginMarker, 1)
	})
	t.Run("in a known commit only", func(t *testing.T) {
		l, _ := setup(t)
		l.put("notes.txt", "before "+sampleMarker+" after\n")
		known := l.commit("add notes\n")
		l.put("other.txt", "plain\n")
		tip := l.commit("add other\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{known}))
	})
	t.Run("cut by a line break is not found", func(t *testing.T) {
		l, base := setup(t)
		half := len(sampleMarker) / 2
		cut := sampleMarker[:half] + "\n" + sampleMarker[half:]
		l.put("notes.txt", "before "+cut+" after\n")
		tip := l.commit("add notes\n\n" + cut + "\n")
		want(t, l.check(testConfig(), nil, []string{tip}, []string{base}))
	})
}

// TestScreenRefusalNamesNoPathOrContent: a history with a finding of every
// kind that git can be made to report (all but mode, see
// TestScreenRefusesAnOddMode) gives a refusal whose text is the counts alone:
// no path, name, marker or id of the fixture. Neither does the error of a
// failed git run or of a bad call.
func TestScreenRefusalNamesNoPathOrContent(t *testing.T) {
	name := "sample" + "-" + "login"
	l := newLab(t)
	l.put("README.md", "read me\n")
	base := l.commit("root\n")
	l.link("src/link-path", "../README.md")
	l.gitlink("vendor/module-path")
	l.put("src/odd\x01name.txt", "content\n")
	l.put("src/large-path.bin", strings.Repeat("x", 1000))
	l.put("src/"+name, "content\n")
	l.put("src/marker-path.txt", "text "+sampleMarker+" text\n")
	l.put("src/zz-budget-a.txt", strings.Repeat("a", 60))
	l.put("src/zz-budget-b.txt", strings.Repeat("b", 61))
	tip := l.commit("add everything\n")

	c := testConfig()
	c.MaxBlobBytes = 999
	c.LoginNames = []string{name}
	// The commit and the files it reads fit, the sizes of all new entries
	// (the large file's among them) not.
	var entries int64
	for p, e := range l.files {
		if p != "README.md" && p != "src/link-path" && p != "vendor/module-path" {
			entries += l.size(e.id)
		}
	}
	c.MaxScanBytes = entries - 1
	if l.size(tip) > c.MaxBlobBytes || l.size(tip)+entries-1000 > c.MaxScanBytes {
		t.Fatalf("the fixture's commit is %d bytes; the case needs it smaller", l.size(tip))
	}
	refs := []string{"refs/heads/" + sampleMarker}
	err := l.check(c, refs, []string{tip}, []string{base})
	want(t, err, KindLimit, 1, KindLink, 1, KindSubmodule, 1, KindName, 1, KindLargeFile, 1,
		KindLoginName, 1, KindLoginMarker, 2)

	all := &Refusal{Counts: map[Kind]int{}}
	for i, k := range kinds {
		all.Counts[k] = i + 1
	}
	pattern := regexp.MustCompile(`^refused by the screen: ([a-z-]+ [0-9]+)(, [a-z-]+ [0-9]+)*$`)
	secrets := []string{name, sampleMarker, "link-path", "module-path", "odd", "large-path", "marker-path",
		"budget", "README", l.dir, base, tip, base[:7], tip[:7]}
	for id := range l.files {
		secrets = append(secrets, l.files[id].id[:7])
	}
	for _, text := range []string{err.Error(), all.Error()} {
		if !pattern.MatchString(text) {
			t.Errorf("refusal text %q does not have the form", text)
		}
		noneOf(t, text, secrets)
	}
	if got := all.Error(); got != "refused by the screen: limit 1, mode 2, link 3, submodule 4, name 5, large-file 6, login-name 7, login-marker 8" {
		t.Errorf("order: %q", got)
	}

	// The errors of a failed git run and of a bad call.
	missing := strings.Repeat("7", 40)
	s, nerr := New(c)
	if nerr != nil {
		t.Fatal(nerr)
	}
	for _, call := range []struct {
		dir         string
		tips, known []string
	}{
		{l.dir, []string{tip}, []string{missing}},
		{l.dir, []string{missing}, nil},
		{l.dir + "/no-such-folder", []string{tip}, nil},
		{"relative/" + name, []string{tip}, nil},
		{l.dir, []string{"refs/heads/" + name}, nil},
	} {
		err := s.Check(context.Background(), l.git, call.dir, refs, call.tips, call.known)
		var r *Refusal
		if err == nil || errors.As(err, &r) {
			t.Errorf("%v: want an error, got %v", call, err)
			continue
		}
		noneOf(t, err.Error(), append(secrets, missing, missing[:7]))
	}
}

func noneOf(t *testing.T, text string, secrets []string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			t.Errorf("%q holds %q", text, s)
		}
	}
}

// TestScreenLimits: more than MaxCommits new commits, more than MaxRecords
// change records and more than MaxScanBytes of content are each the kind
// limit; exactly the limit passes.
func TestScreenLimits(t *testing.T) {
	t.Run("commits", func(t *testing.T) {
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		var tips []string
		for i := range 3 {
			l.put("f.txt", strings.Repeat("v", i+1))
			tips = append(tips, l.commit("next\n"))
		}
		c := testConfig()
		c.MaxCommits = 3
		want(t, l.check(c, nil, tips[2:], []string{base}))
		c.MaxCommits = 2
		want(t, l.check(c, nil, tips[2:], []string{base}), KindLimit, 1)
		want(t, l.check(c, nil, tips[2:], []string{tips[0]}))
	})
	t.Run("records", func(t *testing.T) {
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		for _, p := range []string{"a", "b", "c"} {
			l.put(p, p)
		}
		three := l.commit("three files\n")
		l.put("d", "d")
		four := l.commit("one more\n")
		c := testConfig()
		c.MaxRecords = 4
		want(t, l.check(c, nil, []string{four}, []string{base}))
		c.MaxRecords = 3
		want(t, l.check(c, nil, []string{three}, []string{base}))
		want(t, l.check(c, nil, []string{four}, []string{base}), KindLimit, 1)
	})
	t.Run("scanned bytes", func(t *testing.T) {
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		l.put("a.txt", strings.Repeat("a", 100))
		l.put("b.txt", strings.Repeat("b", 100))
		tip := l.commit("two files\n")
		c := testConfig()
		c.MaxScanBytes = l.size(tip) + 200
		want(t, l.check(c, nil, []string{tip}, []string{base}))
		c.MaxScanBytes--
		want(t, l.check(c, nil, []string{tip}, []string{base}), KindLimit, 1)
		// The commits count too.
		c.MaxScanBytes = l.size(tip) - 1
		want(t, l.check(c, nil, []string{tip}, []string{base}), KindLimit, 1)
		// Without a marker no file is read: the commit and the entries (200
		// bytes) each fit, their sum need not.
		c.Markers = nil
		c.MaxScanBytes = max(l.size(tip), 200)
		want(t, l.check(c, nil, []string{tip}, []string{base}))
	})
	t.Run("one object at many paths", func(t *testing.T) {
		// One object of 100 bytes at five paths is read once, but a
		// checkout writes it five times: the entries count 500 bytes.
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		for _, p := range []string{"a", "b", "c", "d/e", "d/f"} {
			l.put(p, strings.Repeat("z", 100))
		}
		tip := l.commit("one object five times\n")
		if l.size(tip)+100 >= 499 {
			t.Fatalf("the commit is %d bytes; the case needs it smaller", l.size(tip))
		}
		for _, markers := range [][][]byte{nil, testConfig().Markers} {
			c := testConfig()
			c.Markers = markers
			c.MaxScanBytes = 500
			want(t, l.check(c, nil, []string{tip}, []string{base}))
			c.MaxScanBytes = 499
			want(t, l.check(c, nil, []string{tip}, []string{base}), KindLimit, 1)
		}
		// A later commit that names the object at one more path counts
		// that record; the paths of the first commit are known.
		l.put("g", strings.Repeat("z", 100))
		next := l.commit("once more\n")
		c := testConfig()
		c.MaxScanBytes = 499
		want(t, l.check(c, nil, []string{next}, []string{tip}))
	})
	t.Run("output cap", func(t *testing.T) {
		// Four records are within MaxRecords, but their paths of 4 000
		// bytes take the output of diff-tree over its cap of 16 KiB (at
		// least, and 1 KiB a record): the kind limit, not an error.
		l := newLab(t)
		l.put("README.md", "read me\n")
		base := l.commit("root\n")
		for _, p := range []string{"a", "b", "c", "d"} {
			l.put(p+longPath(3999), "content\n")
		}
		tip := l.commit("long paths\n")
		c := testConfig()
		c.MaxRecords = 4
		want(t, l.check(c, nil, []string{tip}, []string{base}), KindLimit, 1)
		c.MaxRecords = 16
		want(t, l.check(c, nil, []string{tip}, []string{base}))
	})
	t.Run("time", func(t *testing.T) {
		// A check that runs out of time is an error, which names nothing
		// of the repository.
		l := newLab(t)
		l.put("README.md", "read me\n")
		tip := l.commit("root\n")
		c := testConfig()
		c.Timeout = time.Nanosecond
		err := l.check(c, nil, []string{tip}, nil)
		var r *Refusal
		if err == nil || errors.As(err, &r) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want a time error, got %v", err)
		}
		noneOf(t, err.Error(), []string{l.dir, tip, tip[:7]})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s, nerr := New(testConfig())
		if nerr != nil {
			t.Fatal(nerr)
		}
		if err := s.Check(ctx, l.git, l.dir, nil, []string{tip}, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled: %v", err)
		}
	})
}

// TestScreenKnownCommitsAreNotJudgedAgain: a link in a commit reachable from
// a known id is not counted, also when a new merge brings that commit in. A
// link that the new commits add is counted once.
func TestScreenKnownCommitsAreNotJudgedAgain(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me\n")
	root := l.commit("root\n")
	l.link("src/shortcut", "../README.md")
	known := l.commit("add a link\n")
	l.checkout(root)
	l.put("src/new.txt", "new\n")
	side := l.commit("a new file\n")
	l.link("src/shortcut", "../README.md")
	merge := l.commit("merge\n", side, known)
	l.put("src/after.txt", "after\n")
	tip := l.commit("after the merge\n")

	want(t, l.check(testConfig(), nil, []string{known}, []string{known}))
	want(t, l.check(testConfig(), nil, []string{tip}, []string{known}))
	want(t, l.check(testConfig(), nil, []string{tip}, []string{root, known}))
	// Without the known commit the link is new, and counted once, in the
	// commit that added it; the merge brought it from that parent.
	want(t, l.check(testConfig(), nil, []string{tip}, []string{root}), KindLink, 1)
	want(t, l.check(testConfig(), nil, []string{merge}, nil), KindLink, 1)
	// A merge that adds a link of its own is judged for it.
	l.checkout(side)
	l.link("src/own", "new.txt")
	l.link("src/shortcut", "../README.md")
	own := l.commit("merge with a link\n", side, known)
	want(t, l.check(testConfig(), nil, []string{own}, []string{known}), KindLink, 1)
}

// TestScreenConfigRules: New refuses each bad configuration, without naming
// the marker or the name; Defaults holds no marker and no name.
func TestScreenConfigRules(t *testing.T) {
	d := Defaults()
	if d.MaxCommits != 2000 || d.MaxRecords != 80000 || d.MaxBlobBytes != 4<<20 || d.MaxScanBytes != 1<<30 ||
		d.Timeout != 120*time.Second {
		t.Errorf("defaults: %+v", d)
	}
	if d.Markers != nil || d.LoginNames != nil {
		t.Errorf("defaults hold markers or names: %+v", d)
	}
	if _, err := New(d); err != nil {
		t.Errorf("New(Defaults()): %v", err)
	}
	many := func(n int, f func(i int) string) []string {
		var out []string
		for i := range n {
			out = append(out, f(i))
		}
		return out
	}
	markers := func(ss []string) [][]byte {
		var out [][]byte
		for _, s := range ss {
			out = append(out, []byte(s))
		}
		return out
	}
	short := "short-m"
	bad := map[string]func(*Config){
		"MaxCommits 0":                  func(c *Config) { c.MaxCommits = 0 },
		"MaxRecords 0":                  func(c *Config) { c.MaxRecords = 0 },
		"MaxBlobBytes 0":                func(c *Config) { c.MaxBlobBytes = 0 },
		"MaxScanBytes 0":                func(c *Config) { c.MaxScanBytes = 0 },
		"negative":                      func(c *Config) { c.MaxCommits = -1 },
		"Timeout 0":                     func(c *Config) { c.Timeout = 0 },
		"Timeout < 0":                   func(c *Config) { c.Timeout = -time.Second },
		"MaxCommits over its ceiling":   func(c *Config) { c.MaxCommits = 1<<24 + 1 },
		"MaxRecords over its ceiling":   func(c *Config) { c.MaxRecords = 1<<24 + 1 },
		"MaxBlobBytes over its ceiling": func(c *Config) { c.MaxBlobBytes = 1<<40 + 1 },
		"MaxScanBytes over its ceiling": func(c *Config) { c.MaxScanBytes = 1<<40 + 1 },
		"MaxScanBytes at the top":       func(c *Config) { c.MaxScanBytes = math.MaxInt64 },
		"a short marker":                func(c *Config) { c.Markers = markers([]string{sampleMarker, short}) },
		"an empty name":                 func(c *Config) { c.LoginNames = []string{""} },
		"a slash":                       func(c *Config) { c.LoginNames = []string{"name/slash"} },
		"a NUL":                         func(c *Config) { c.LoginNames = []string{"name\x00nul"} },
		"65 markers": func(c *Config) {
			c.Markers = markers(many(65, func(i int) string { return sampleMarker + strings.Repeat("x", i) }))
		},
		"65 names": func(c *Config) { c.LoginNames = many(65, func(i int) string { return "n" + strings.Repeat("x", i) }) },
	}
	for name, change := range bad {
		c := Defaults()
		change(&c)
		_, err := New(c)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		noneOf(t, err.Error(), []string{short, sampleMarker, "name/slash", "nul"})
	}
	ok := Defaults()
	ok.Markers = markers(many(64, func(i int) string { return sampleMarker + strings.Repeat("x", i) }))
	ok.LoginNames = many(64, func(i int) string { return "n" + strings.Repeat("x", i) })
	ok.Markers[0] = []byte("8-bytes!")
	if _, err := New(ok); err != nil {
		t.Errorf("64 markers and names: %v", err)
	}
	top := Defaults()
	top.MaxCommits, top.MaxRecords, top.MaxBlobBytes, top.MaxScanBytes = 1<<24, 1<<24, 1<<40, 1<<40
	if _, err := New(top); err != nil {
		t.Errorf("limits at their ceilings: %v", err)
	}
	// The sum of the file entries at the ceilings: a size near MaxScanBytes
	// named by MaxRecords records would overflow as a product; the sum
	// stops instead.
	for _, tc := range []struct {
		sum, size, uses int64
		fits            bool
	}{
		{0, 1 << 40, 1 << 24, false},
		{0, 1 << 40, 1, true},
		{1 << 39, 1 << 39, 1, true},
		{1 << 39, 1<<39 + 1, 1, false},
		{0, 1 << 16, 1 << 24, true},
		{1, 1 << 16, 1 << 24, false},
	} {
		got, fits := addEntries(tc.sum, tc.size, tc.uses, 1<<40)
		if fits != tc.fits || (fits && got != tc.sum+tc.size*tc.uses) || got < 0 {
			t.Errorf("addEntries(%d, %d, %d) = %d, %v", tc.sum, tc.size, tc.uses, got, fits)
		}
	}
	// New copies the configuration.
	c := testConfig()
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	c.Markers[0][0] = 'X'
	if !s.hasMarker([]byte(sampleMarker)) {
		t.Error("the screen shares the caller's marker bytes")
	}
}
