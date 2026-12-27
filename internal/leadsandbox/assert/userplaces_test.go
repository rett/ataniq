package assert

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

// Assertion 2 in the user mode, the places of that mode: the machine id, the
// empty /mnt and the two temporary folders. Each row breaks one of them.
func TestUserPlacesInside(t *testing.T) {
	const id, mnt, varTmp, lock = "/etc/machine-id", "/mnt", "/var/tmp", "/run/lock"
	const host = "00112233445566778899aabbccddeeff"
	mount := func(point string, change func(*Mount)) func(*fakeSys) {
		return func(f *fakeSys) {
			i := slices.IndexFunc(f.mounts, func(m Mount) bool { return m.Point == point })
			change(&f.mounts[i])
		}
	}
	noMount := func(point string) func(*fakeSys) {
		return func(f *fakeSys) {
			f.mounts = slices.DeleteFunc(f.mounts, func(m Mount) bool { return m.Point == point })
		}
	}
	readOnly := func(m *Mount) { m.Options = "ro,relatime" }
	writable := func(m *Mount) { m.Options = "rw,relatime" }
	type row struct {
		name   string
		mutate func(f *fakeSys)
		status Status
		detail string
	}
	rows := []row{
		{"as the profile says", func(f *fakeSys) {}, StatusOK, "/etc/machine-id is the lead's made-up one"},

		{"the host's machine id", func(f *fakeSys) { f.setFile(id, host+"\n") }, StatusFailed, "has not the form"},
		{"another lead's machine id", func(f *fakeSys) { f.setFile(id, "1"+testMachineID[1:]+"\n") }, StatusFailed, "does not hold the machine id of the spec"},
		{"a machine id without its newline", func(f *fakeSys) { f.setFile(id, testMachineID) }, StatusFailed, "has not the form"},
		{"an empty machine id", func(f *fakeSys) { f.setFile(id, "") }, StatusFailed, "has not the form"},
		{"a machine id with more", func(f *fakeSys) { f.setFile(id, testMachineID+"\nx") }, StatusFailed, "longer than a machine id"},
		{"a machine id that cannot be read", func(f *fakeSys) { f.readErr[id] = syscall.EACCES }, StatusNotChecked, "cannot be read"},

		{"something in mnt", func(f *fakeSys) { f.setFile(mnt+"/disk", "x") }, StatusFailed, `empty folder "/mnt" is not empty`},
		{"a mnt that cannot be listed", func(f *fakeSys) { f.dirErr[mnt] = syscall.EACCES }, StatusNotChecked, "whether it is empty"},

		{"a writable root", mount("/", writable), StatusFailed, "is on a writable root"},
		{"a writable var", func(f *fakeSys) { f.writable["/var"] = true }, StatusFailed, `"/var" is writable by access(W_OK)`},
		{"a run that is a mount", func(f *fakeSys) { f.setMount("/run", true) }, StatusFailed, `"/run" is not on the root's mount but on the one at "/run"`},
		{"an etc that is a mount", func(f *fakeSys) { f.setMount("/etc", true) }, StatusFailed, `"/etc" is not on the root's mount`},
		{"no mount IDs", func(f *fakeSys) { f.noMountID = true }, StatusNotChecked, "no mount ID"},
	}
	for _, p := range []string{id, mnt} {
		rows = append(rows,
			row{p + " writable", func(f *fakeSys) { f.writable[p] = true }, StatusFailed, `"` + p + `" is writable by access(W_OK)`},
			row{p + " on a writable mount", mount(p, writable), StatusFailed, `"` + p + `" is on a writable mount`},
		)
	}
	for _, p := range []string{varTmp, lock} {
		rows = append(rows,
			row{p + " with something in it", func(f *fakeSys) { f.setFile(p+"/left", "x") }, StatusFailed, `temporary folder "` + p + `" is not empty`},
			row{p + " that cannot be listed", func(f *fakeSys) { f.dirErr[p] = syscall.EACCES }, StatusNotChecked, "whether it is empty"},
			row{p + " on a read-only mount", mount(p, readOnly), StatusFailed, `"` + p + `" is on a read-only mount`},
			row{p + " not writable", func(f *fakeSys) { f.writable[p] = false }, StatusFailed, `"` + p + `" is not writable by access(W_OK)`},
			row{p + " a folder of a disk", mount(p, func(m *Mount) { m.FSType = "ext4" }), StatusFailed, `type "ext4", not a tmpfs`},
		)
	}
	for _, p := range []string{id, mnt, varTmp, lock} {
		rows = append(rows,
			row{p + " missing", func(f *fakeSys) { delete(f.nodes, p) }, StatusFailed, `"` + p + `" does not exist`},
			row{p + " a link", func(f *fakeSys) { f.nodes[p] = fakeNode{info: FileInfo{Mode: fs.ModeSymlink | 0o777}} }, StatusFailed, `"` + p + `" is `},
			row{p + " unreadable", func(f *fakeSys) { f.lstatErr[p] = syscall.EACCES }, StatusNotChecked, p},
			row{p + " not a mount", noMount(p), StatusFailed, `"` + p + `" is not a mount of its own`},
		)
	}
	for _, tt := range rows {
		t.Run(tt.name, func(t *testing.T) {
			s := userSpec()
			f := goodSystem(s)
			tt.mutate(f)
			rep := RunInside(s, f)
			want(t, rep, 2, tt.status, tt.detail)
			if d := find(t, rep, 2).Detail; strings.Contains(d, host) || strings.Contains(d, testMachineID[1:]) {
				t.Errorf("the detail names a machine id: %q", d)
			}
		})
	}
	// A runtime without the managed places has these too, and another mode is
	// not asked about them.
	s := testSpec(profile.Runtimes()[1])
	s.Identity, s.MachineID, s.QargiRecords = profile.IdentityUser, testMachineID, testRecords
	f := goodSystem(s)
	want(t, RunInside(s, f), 2, StatusOK, "/run/lock are empty")
	f.setFile(mnt+"/disk", "x")
	want(t, RunInside(s, f), 2, StatusFailed, "is not empty")
	s = testSpec(profile.Runtimes()[0])
	f = goodSystem(s)
	for _, p := range []string{id, mnt, varTmp, lock} {
		f.lstatErr[p] = syscall.EACCES
	}
	want(t, RunInside(s, f), 2, StatusOK, "the environment equals")
}

// Assertion 2 lists /var and /run: nothing is there but the temporary folder and,
// when the inputs put them there, the lead's Qargi records.
func TestUserPlacesHoldNothingElse(t *testing.T) {
	list := func(f *fakeSys, dir string, err error) { f.namesErr[dir] = err }
	for _, tt := range []struct {
		name, records string
		mutate        func(f *fakeSys)
		status        Status
		detail        string
	}{
		{"nothing else", testRecords, func(f *fakeSys) {}, StatusOK, "hold nothing that the start does not put there"},
		{"a file in var", testRecords, func(f *fakeSys) { f.setFile("/var/left", "x") }, StatusFailed, `folder "/var" holds "left", which the start does not put there`},
		{"a file in run", testRecords, func(f *fakeSys) { f.setFile("/run/some.sock", "") }, StatusFailed, `folder "/run" holds "some.sock"`},
		{"a folder in var", testRecords, func(f *fakeSys) { f.setDir("/var/lib") }, StatusFailed, `folder "/var" holds "lib"`},
		{"a folder in run", testRecords, func(f *fakeSys) { f.setDir("/run/user") }, StatusFailed, `folder "/run" holds "user"`},
		{"a name that starts like the plan's", testRecords, func(f *fakeSys) { f.setDir("/var/tmp2") }, StatusFailed, `folder "/var" holds "tmp2"`},
		{"var cannot be listed", testRecords, func(f *fakeSys) { list(f, "/var", syscall.EACCES) }, StatusNotChecked, `folder "/var": cannot tell what it holds`},
		{"run cannot be listed", testRecords, func(f *fakeSys) { list(f, "/run", syscall.EACCES) }, StatusNotChecked, `folder "/run": cannot tell what it holds`},
		{"too much in run", testRecords, func(f *fakeSys) { list(f, "/run", ErrTooLarge) }, StatusFailed, `folder "/run" holds more than 64 entries`},

		{"the records in var", "/var/lib/q", func(f *fakeSys) {}, StatusOK, "hold nothing"},
		{"the records in run", "/run/q", func(f *fakeSys) {}, StatusOK, "hold nothing"},
		{"the lead's files in the records", "/var/lib/q", func(f *fakeSys) { f.setFile("/var/lib/q/note", "x") }, StatusOK, "hold nothing"},
		{"a file beside the records in var", "/var/lib/q", func(f *fakeSys) { f.setFile("/var/lib/other", "x") }, StatusFailed, `folder "/var/lib" holds "other"`},
		{"a folder beside the records in run", "/run/q", func(f *fakeSys) { f.setDir("/run/user") }, StatusFailed, `folder "/run" holds "user"`},
		{"the records of var do not count in run", "/var/q", func(f *fakeSys) { f.setDir("/run/q") }, StatusFailed, `folder "/run" holds "q"`},
		{"the folder of the records cannot be listed", "/var/lib/q", func(f *fakeSys) { list(f, "/var/lib", syscall.EACCES) }, StatusNotChecked, `folder "/var/lib": cannot tell what it holds`},
		{"a writable folder above the records", "/var/lib/q", func(f *fakeSys) { f.writable["/var/lib"] = true }, StatusFailed, `folder above the Qargi records "/var/lib" is writable`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := userSpec()
			s.QargiRecords = tt.records
			f := goodSystem(s)
			if tt.records != testRecords {
				for dir := path.Dir(tt.records); dir != "/"; dir = path.Dir(dir) {
					f.setDir(dir)
				}
				f.setDir(tt.records)
				f.setMount(tt.records, false)
			}
			tt.mutate(f)
			want(t, RunInside(s, f), 2, tt.status, tt.detail)
		})
	}
	// Another mode is not asked about the two.
	s := testSpec(profile.Runtimes()[0])
	f := goodSystem(s)
	list(f, "/var", syscall.EACCES)
	f.setFile("/run/some.sock", "")
	want(t, RunInside(s, f), 2, StatusOK, "the environment equals")
}
