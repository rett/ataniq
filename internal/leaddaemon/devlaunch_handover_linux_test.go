//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrole"
)

const (
	handoverTestBoot = "11111111-2222-3333-4444-555555555555"
	handoverTestNow  = uint64(5_000 * time.Second)
)

var (
	handoverTestSelf   = strings.Repeat("e", 64)
	handoverTestRecord = handoverRecordID{Digest: strings.Repeat("d", 64), Epoch: 8}
	handoverTestWant   = handoverWant{Authority: strings.Repeat("a", 64), Incarnation: strings.Repeat("b", 32), Record: handoverTestRecord}
)

// handoverOf makes a whole record of n leads, each with the marker as its
// secret.
func handoverOf(t *testing.T, n int) *leadHandover {
	t.Helper()
	h := &leadHandover{handoverHead: handoverHead{
		Form: handoverFormat, BootID: handoverTestBoot, WrittenNS: handoverTestNow,
		Authority: handoverTestWant.Authority, Incarnation: handoverTestWant.Incarnation,
		ControlPinSHA256: strings.Repeat("c", 64),
		From:             handoverRecordID{Digest: strings.Repeat("f", 64), Epoch: 7},
		To:               handoverNext{handoverRecordID: handoverTestRecord, Ataniqd: handoverTestSelf},
	}}
	for i := range n {
		role, err := leadrole.Lead(fmt.Sprintf("project-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		unit := func(purpose, invocation string) handoverUnit {
			name := fmt.Sprintf("ataniq-m2-%032x-%s.service", i+1, purpose)
			return handoverUnit{Unit: name, Invocation: strings.Repeat(invocation, 32), ControlGroup: "/ataniq.slice/ataniq-leads.slice/" + name}
		}
		secret := newHandoverSecret()
		copy(secret.bytes(), secretMarker)
		h.Leads = append(h.Leads, handoverLead{
			handoverLeadHead: handoverLeadHead{
				Role: role, LaunchEpoch: 3, LaunchIntent: fmt.Sprintf("%032x", i+100),
				Holder: unit("holder", "1"), Workload: unit("workload", "2"),
				Waiver: handoverOwnWaiver{Digest: strings.Repeat("9", 64), NotAfter: time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)},
				Auth:   wire.LaunchAuthVersion,
			},
			Secret: secret,
		})
	}
	return h
}

func handoverBytes(t *testing.T, h *leadHandover) []byte {
	t.Helper()
	data, err := h.encode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// handoverSealed gives a line the hash line of its own bytes.
func handoverSealed(line string) []byte {
	sum := sha256.Sum256([]byte(line))
	return []byte(line + "\n" + hex.EncodeToString(sum[:]) + "\n")
}

// handoverPlace is a private folder below the test's own, with fakes for all
// that the code asks of the host.
func handoverPlace(t *testing.T) *handoverFile {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := newHandoverFile(dir)
	f.boot = func() (string, error) { return handoverTestBoot, nil }
	f.now = func() uint64 { return handoverTestNow }
	f.memory = func(int) (bool, error) { return true, nil }
	f.self = func() (string, error) { return handoverTestSelf, nil }
	return f
}

func (f *handoverFile) testPath(name string) string { return filepath.Join(f.dir, name) }

// handoverPut writes the bytes of a file under its final name.
func handoverPut(t *testing.T, f *handoverFile, data []byte) {
	t.Helper()
	path := f.testPath(handoverName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func handoverNames(t *testing.T, f *handoverFile) []string {
	t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// wantHandoverCode wants a refusal with the code, whose text shows no secret.
func wantHandoverCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	var he *handoverError
	if !errors.As(err, &he) || he.code != code {
		t.Errorf("%s: %v, want the code %s", what, err, code)
	}
	if err != nil {
		wantNoMarker(t, what, fmt.Sprintf("%v %+v %#v", err, err, err))
	}
}

func wantNoMarker(t *testing.T, what, out string) {
	t.Helper()
	for _, form := range append(markerForms(), "90 90 90", "90, 90, 90", "0x5a, 0x5a", "5a 5a 5a", "\\x5a", "ZZZZ") {
		if strings.Contains(out, form) {
			t.Errorf("%s shows the secret", what)
			return
		}
	}
}

func wantHandoverWiped(t *testing.T, what string, h *leadHandover) {
	t.Helper()
	for _, l := range h.Leads {
		if strings.Trim(string(l.Secret.bytes()), "\x00") != "" {
			t.Errorf("%s: the record still holds a secret", what)
			return
		}
	}
}

func TestDevLaunchHandoverCodec(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		for _, n := range []int{1, 2, handoverMaxLeads} {
			in := handoverOf(t, n)
			data := handoverBytes(t, in)
			if bytes.Count(data, []byte("\n")) != 2 || cap(data) != handoverMaxFile {
				t.Fatalf("%d leads: %d lines in a buffer of %d", n, bytes.Count(data, []byte("\n")), cap(data))
			}
			out, err := decodeHandover(data)
			if err != nil {
				t.Fatalf("%d leads: %v", n, err)
			}
			if out.handoverHead != in.handoverHead || len(out.Leads) != n {
				t.Fatalf("%d leads: the head or the number of leads changed", n)
			}
			for i := range out.Leads {
				if out.Leads[i].handoverLeadHead != in.Leads[i].handoverLeadHead || !bytes.Equal(out.Leads[i].Secret.bytes(), in.Leads[i].Secret.bytes()) {
					t.Errorf("%d leads: lead %d changed", n, i)
				}
			}
		}
	})

	t.Run("CutOrChanged", func(t *testing.T) {
		data := handoverBytes(t, handoverOf(t, 2))
		for n := range data {
			if _, err := decodeHandover(data[:n]); err == nil {
				t.Fatalf("a file cut to %d of %d bytes was taken", n, len(data))
			}
			changed := bytes.Clone(data)
			changed[n] ^= 1
			if _, err := decodeHandover(changed); err == nil {
				t.Fatalf("a file with byte %d changed was taken", n)
			}
		}
		_, err := decodeHandover(append(bytes.Clone(data), '\n'))
		wantHandoverCode(t, "a third line", err, handoverBad)
		wrong := bytes.Clone(data)
		copy(wrong[len(wrong)-65:], strings.Repeat("0", 64))
		_, err = decodeHandover(wrong)
		wantHandoverCode(t, "a wrong hash", err, handoverBad)
	})

	t.Run("Members", func(t *testing.T) {
		data := handoverBytes(t, handoverOf(t, 1))
		line := string(data[:len(data)-handoverTail])
		if _, err := decodeHandover(handoverSealed(line)); err != nil {
			t.Fatalf("the line itself: %v", err)
		}
		secret := hex.EncodeToString(secretMarker)
		edits := map[string][2]string{
			"an unknown member":           {`{"format"`, `{"extra":"1","format"`},
			"an unknown member of a lead": {`,"auth":3`, `,"extra":1,"auth":3`},
			"a repeated member":           {`{"format"`, `{"format":"` + handoverFormat + `","format"`},
			"a repeated secret":           {`,"secret":"`, `,"secret":"` + secret + `","secret":"`},
			"a missing member":            {`"incarnation":"` + handoverTestWant.Incarnation + `",`, ``},
			"a missing member of a lead":  {`,"auth":3`, ``},
			"a missing secret":            {`,"secret":"` + secret + `"`, ``},
			"a null secret":               {`"` + secret + `"`, `null`},
			"a short secret":              {secret, secret[2:]},
			"an upper-case secret":        {secret, strings.ToUpper(secret)},
			"a secret of zeros":           {secret, strings.Repeat("0", 64)},
			"another spelling of a name":  {`"boot_id"`, `"Boot_id"`},
			"a space":                     {`{"format"`, `{ "format"`},
			"a number for a string":       {`"written_ns":"`, `"written_ns":1,"x":"`},
			"a leading zero":              {`"launch_epoch":"3"`, `"launch_epoch":"03"`},
			"another format":              {handoverFormat, "ataniq.lead-handover/2"},
			"another auth":                {`"auth":3`, `"auth":2`},
			"another role grammar":        {"project-0", "Project-0"},
			"a second value":              {`]}`, `]}{}`},
		}
		for what, e := range edits {
			changed := strings.Replace(line, e[0], e[1], 1)
			if changed == line {
				t.Fatalf("%s: the edit changes nothing", what)
			}
			h, err := decodeHandover(handoverSealed(changed))
			if h != nil {
				t.Errorf("%s: a record came back", what)
			}
			wantHandoverCode(t, what, err, handoverBad)
		}
		for _, text := range []string{"", "\n", "null", "{}", "[]", `{"leads":null}`, strings.Repeat("[", 4096)} {
			if _, err := decodeHandover(handoverSealed(text)); err == nil {
				t.Errorf("%.10q was taken", text)
			}
		}
	})

	t.Run("Rules", func(t *testing.T) {
		for what, edit := range map[string]func(*leadHandover){
			"no leads":                func(h *leadHandover) { h.Leads = nil },
			"no boot":                 func(h *leadHandover) { h.BootID = "" },
			"no time":                 func(h *leadHandover) { h.WrittenNS = 0 },
			"no pin":                  func(h *leadHandover) { h.ControlPinSHA256 = "" },
			"no old epoch":            func(h *leadHandover) { h.From.Epoch = 0 },
			"no executable":           func(h *leadHandover) { h.To.Ataniqd = "" },
			"one role twice":          func(h *leadHandover) { h.Leads[1].Role = h.Leads[0].Role },
			"no role":                 func(h *leadHandover) { h.Leads[0].Role = leadrole.Role{} },
			"one holder twice":        func(h *leadHandover) { h.Leads[1].Holder, h.Leads[1].Workload = h.Leads[0].Holder, h.Leads[0].Workload },
			"a workload as holder":    func(h *leadHandover) { h.Leads[0].Holder = h.Leads[0].Workload },
			"another launch's units":  func(h *leadHandover) { h.Leads[0].Workload = h.Leads[1].Workload },
			"no invocation":           func(h *leadHandover) { h.Leads[0].Holder.Invocation = "" },
			"no control group":        func(h *leadHandover) { h.Leads[0].Workload.ControlGroup = "" },
			"a relative group":        func(h *leadHandover) { h.Leads[0].Holder.ControlGroup = "x" },
			"no waiver":               func(h *leadHandover) { h.Leads[0].Waiver = handoverOwnWaiver{} },
			"a waiver's part second":  func(h *leadHandover) { h.Leads[0].Waiver.NotAfter = h.Leads[0].Waiver.NotAfter.Add(1) },
			"no secret":               func(h *leadHandover) { h.Leads[1].Secret = handoverSecret{} },
			"a line break in a value": func(h *leadHandover) { h.Leads[0].Holder.Invocation = "a\nb" },
		} {
			h := handoverOf(t, 2)
			edit(h)
			data, err := h.encode()
			if data != nil {
				t.Errorf("%s: bytes came back", what)
			}
			wantHandoverCode(t, what, err, handoverBad)
		}
	})

	t.Run("Limits", func(t *testing.T) {
		_, err := handoverOf(t, handoverMaxLeads+1).encode()
		wantHandoverCode(t, "encode 65 leads", err, handoverBad)

		// Join a 65th lead to the bytes of 64.
		data := handoverBytes(t, handoverOf(t, handoverMaxLeads))
		line := string(data[:len(data)-handoverTail])
		one := handoverBytes(t, handoverOf(t, 1))
		lead := string(one[bytes.Index(one, []byte(`"leads":[`))+len(`"leads":[`) : len(one)-handoverTail-len(`]}`)])
		lead = strings.NewReplacer("project-0", "project-x", fmt.Sprintf("%032x", 1), strings.Repeat("7", 32)).Replace(lead)
		if more := strings.TrimSuffix(line, `]}`) + "," + lead + `]}`; len(more) <= handoverMaxLine {
			_, err = decodeHandover(handoverSealed(more))
			wantHandoverCode(t, "decode 65 leads", err, handoverBad)
		} else {
			t.Errorf("64 leads take %d bytes: no room to test a 65th", len(line))
		}

		// The longest line fits exactly, and one byte more does not.
		long := handoverOf(t, handoverMaxLeads)
		room := handoverMaxLine - len(line)
		for i := range long.Leads {
			n := min(room, 900)
			long.Leads[i].Holder.ControlGroup += strings.Repeat("x", n)
			room -= n
		}
		if room != 0 {
			t.Fatalf("%d bytes left to fill", room)
		}
		data = handoverBytes(t, long)
		if len(data) != handoverMaxFile {
			t.Fatalf("the longest file has %d bytes, want %d", len(data), handoverMaxFile)
		}
		if _, err := decodeHandover(data); err != nil {
			t.Errorf("the longest file: %v", err)
		}
		long.Leads[handoverMaxLeads-1].Holder.ControlGroup += "x"
		_, err = long.encode()
		wantHandoverCode(t, "encode a byte too many", err, handoverBad)
		_, err = decodeHandover(handoverSealed(strings.Repeat(" ", handoverMaxLine+1)))
		wantHandoverCode(t, "decode a byte too many", err, handoverBad)
	})
}

func TestDevLaunchHandoverWrite(t *testing.T) {
	t.Run("Private", func(t *testing.T) {
		f := handoverPlace(t)
		var sizes []int64
		f.memory = func(fd int) (bool, error) {
			var st unix.Stat_t
			if err := unix.Fstat(fd, &st); err != nil {
				t.Fatal(err)
			}
			if st.Mode&unix.S_IFMT == unix.S_IFREG {
				sizes = append(sizes, st.Size)
			}
			return true, nil
		}
		f.at = func(step string) error {
			if step == handoverStepRename {
				if names := handoverNames(t, f); !slices.Equal(names, []string{handoverTmpName}) {
					t.Errorf("before the rename the folder holds %v", names)
				}
			}
			return nil
		}
		h := handoverOf(t, 2)
		h.Form, h.BootID, h.WrittenNS = "", "", 0 // write sets them
		if err := f.write(h); err != nil {
			t.Fatal(err)
		}
		wantHandoverWiped(t, "after the write", h)
		if !slices.Equal(sizes, []int64{0}) {
			t.Errorf("the file system of the file was checked at the sizes %v, want once while it was empty", sizes)
		}
		if names := handoverNames(t, f); !slices.Equal(names, []string{handoverName}) {
			t.Fatalf("the folder holds %v", names)
		}
		var st unix.Stat_t
		if err := unix.Lstat(f.testPath(handoverName), &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode != unix.S_IFREG|0o600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
			t.Errorf("mode %o, own %v, %d links", st.Mode, st.Uid == uint32(os.Geteuid()), st.Nlink)
		}
		got, err := os.ReadFile(f.testPath(handoverName))
		if err != nil || !bytes.Equal(got, handoverBytes(t, handoverOf(t, 2))) {
			t.Errorf("the file does not hold the record (%v)", err)
		}
	})

	t.Run("NameTaken", func(t *testing.T) {
		for _, name := range []string{handoverTmpName, handoverName} {
			f := handoverPlace(t)
			if err := os.WriteFile(f.testPath(name), []byte("there"), 0o600); err != nil {
				t.Fatal(err)
			}
			h := handoverOf(t, 1)
			err := f.write(h)
			wantHandoverCode(t, name, err, handoverUnsafe)
			if !errors.Is(err, fs.ErrExist) {
				t.Errorf("%s: %v", name, err)
			}
			wantHandoverWiped(t, name, h)
			got, err := os.ReadFile(f.testPath(name))
			if names := handoverNames(t, f); !slices.Equal(names, []string{name}) || err != nil || string(got) != "there" {
				t.Errorf("%s: the folder holds %v, or the file changed (%v)", name, names, err)
			}
		}
		// A link under the new name is not followed.
		f := handoverPlace(t)
		target := filepath.Join(t.TempDir(), "target")
		if err := os.Symlink(target, f.testPath(handoverTmpName)); err != nil {
			t.Fatal(err)
		}
		wantHandoverCode(t, "a link", f.write(handoverOf(t, 1)), handoverUnsafe)
		if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the link was followed: %v", err)
		}
	})

	t.Run("NothingLeft", func(t *testing.T) {
		boom := errors.New("boom")
		at := func(want string) func(*handoverFile) {
			return func(f *handoverFile) {
				f.at = func(step string) error {
					if step == want {
						return boom
					}
					return nil
				}
			}
		}
		// memory answers with ok for the folder and with the given values for
		// the file, and wants no byte in it yet.
		memory := func(ok bool, err error) func(*handoverFile) {
			return func(f *handoverFile) {
				f.memory = func(fd int) (bool, error) {
					var st unix.Stat_t
					if e := unix.Fstat(fd, &st); e != nil || st.Mode&unix.S_IFMT == unix.S_IFDIR {
						return true, e
					}
					if st.Size != 0 {
						t.Error("the file had bytes before its file system was checked")
					}
					return ok, err
				}
			}
		}
		for what, c := range map[string]struct {
			set  func(*handoverFile)
			code string
		}{
			"a folder on a disk":     {func(f *handoverFile) { f.memory = func(int) (bool, error) { return false, nil } }, handoverUnsafe},
			"a file on a disk":       {memory(false, nil), handoverUnsafe},
			"an unknown file system": {memory(false, boom), handoverUnsafe},
			"a failed write":         {at(handoverStepWrite), handoverUnsafe},
			"a failed rename":        {at(handoverStepRename), handoverUnsafe},
			"an unknown boot":        {func(f *handoverFile) { f.boot = func() (string, error) { return "", boom } }, handoverStale},
			"an unknown time":        {func(f *handoverFile) { f.now = func() uint64 { return 0 } }, handoverBad},
			"a folder of mode 0750": {func(f *handoverFile) {
				if err := os.Chmod(f.dir, 0o750); err != nil {
					t.Fatal(err)
				}
			}, handoverUnsafe},
			"a folder of mode 0500": {func(f *handoverFile) {
				if err := os.Chmod(f.dir, 0o500); err != nil {
					t.Fatal(err)
				}
			}, handoverUnsafe},
		} {
			f := handoverPlace(t)
			c.set(f)
			h := handoverOf(t, 1)
			wantHandoverCode(t, what, f.write(h), c.code)
			wantHandoverWiped(t, what, h)
			if names := handoverNames(t, f); len(names) != 0 {
				t.Errorf("%s: the folder holds %v", what, names)
			}
		}

		f := handoverPlace(t)
		h := handoverOf(t, 1)
		h.Leads[0].Auth = 2
		wantHandoverCode(t, "a bad record", f.write(h), handoverBad)
		if names := handoverNames(t, f); len(names) != 0 {
			t.Errorf("a bad record: the folder holds %v", names)
		}
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(f.dir, link); err != nil {
			t.Fatal(err)
		}
		f.dir = link
		wantHandoverCode(t, "a link to the folder", f.write(handoverOf(t, 1)), handoverUnsafe)
	})

	t.Run("Host", func(t *testing.T) {
		f := newHandoverFile("/nowhere")
		proc, err := os.Open("/proc/self")
		if err != nil {
			t.Fatal(err)
		}
		defer proc.Close()
		if ok, err := f.memory(int(proc.Fd())); ok || err != nil {
			t.Errorf("/proc is memory storage: %v %v", ok, err)
		}
		if _, err := f.memory(-1); err == nil {
			t.Error("no error for no file")
		}
		if boot, err := f.boot(); err != nil || boot == "" || f.now() == 0 {
			t.Errorf("no boot identity or no time: %v", err)
		}
		exe, err := os.ReadFile("/proc/self/exe")
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(exe)
		if self, err := f.self(); err != nil || self != hex.EncodeToString(sum[:]) {
			t.Errorf("the hash of the running executable is wrong (%v)", err)
		}
	})
}

func TestDevLaunchHandoverTakeOnce(t *testing.T) {
	t.Run("Once", func(t *testing.T) {
		f := handoverPlace(t)
		if err := f.write(handoverOf(t, 2)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.testPath(handoverTmpName), []byte("left behind"), 0o600); err != nil {
			t.Fatal(err)
		}
		var steps []string
		f.at = func(step string) error {
			steps = append(steps, step)
			names := handoverNames(t, f)
			if step == handoverStepUnlink && !slices.Equal(names, []string{handoverName}) || step == handoverStepRead && len(names) != 0 {
				t.Errorf("before the step %s the folder holds %v", step, names)
			}
			return nil
		}
		h, err := f.take(handoverTestWant)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(steps, []string{handoverStepUnlink, handoverStepRead}) {
			t.Errorf("the steps were %v", steps)
		}
		if len(h.Leads) != 2 || !bytes.Equal(h.Leads[1].Secret.bytes(), secretMarker) {
			t.Error("the record is not the one written")
		}
		h.wipe()
		wantHandoverWiped(t, "after wipe", h)
		again, err := f.take(handoverTestWant)
		wantHandoverCode(t, "a second take", err, handoverNone)
		if again != nil {
			t.Error("a second take gave a record")
		}
	})

	t.Run("NoFile", func(t *testing.T) {
		f := handoverPlace(t)
		f.memory = func(int) (bool, error) { return false, nil }
		_, err := f.take(handoverTestWant)
		wantHandoverCode(t, "an empty folder", err, handoverNone)
	})

	t.Run("NotUnlinked", func(t *testing.T) {
		for what, unlink := range map[string]func(*handoverFile) error{
			"a failed unlink": func(*handoverFile) error { return unix.EPERM },
			"gone already":    func(f *handoverFile) error { return os.Remove(f.testPath(handoverName)) },
			"a new second name": func(f *handoverFile) error {
				return os.Link(f.testPath(handoverName), f.testPath("second"))
			},
			"another file under the name": func(f *handoverFile) error {
				if err := os.Rename(f.testPath(handoverName), f.testPath("moved")); err != nil {
					return err
				}
				return os.WriteFile(f.testPath(handoverName), nil, 0o600)
			},
		} {
			f := handoverPlace(t)
			if err := f.write(handoverOf(t, 1)); err != nil {
				t.Fatal(err)
			}
			f.at = func(step string) error {
				if step == handoverStepUnlink {
					return unlink(f)
				}
				t.Errorf("%s: the file was read", what)
				return nil
			}
			h, err := f.take(handoverTestWant)
			wantHandoverCode(t, what, err, handoverUnsafe)
			if h != nil {
				t.Errorf("%s: a record came back", what)
			}
		}
	})

	t.Run("Remove", func(t *testing.T) {
		f := handoverPlace(t)
		if err := f.write(handoverOf(t, 1)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.testPath(handoverTmpName), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the second time there is nothing to remove
			if err := f.remove(); err != nil {
				t.Fatal(err)
			}
			if names := handoverNames(t, f); len(names) != 0 {
				t.Fatalf("the folder holds %v", names)
			}
		}
		if err := newHandoverFile(f.testPath("absent")).remove(); err != nil {
			t.Errorf("a folder that is not there: %v", err)
		}
		if err := os.Mkdir(f.testPath(handoverName), 0o700); err != nil {
			t.Fatal(err)
		}
		wantHandoverCode(t, "a name that stays", f.remove(), handoverUnsafe)
	})
}

func TestDevLaunchHandoverTakeRefuses(t *testing.T) {
	path := func(f *handoverFile) string { return f.testPath(handoverName) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for what, c := range map[string]struct {
		set  func(f *handoverFile, want *handoverWant)
		code string // "" for a file that is taken
	}{
		"as written": {func(*handoverFile, *handoverWant) {}, ""},
		"a link": {func(f *handoverFile, _ *handoverWant) {
			must(os.Rename(path(f), f.testPath("other")))
			must(os.Symlink(f.testPath("other"), path(f)))
		}, handoverUnsafe},
		"a second hard link": {func(f *handoverFile, _ *handoverWant) {
			must(os.Link(path(f), f.testPath("other")))
		}, handoverUnsafe},
		"a FIFO": {func(f *handoverFile, _ *handoverWant) {
			must(os.Remove(path(f)))
			must(unix.Mkfifo(path(f), 0o600))
		}, handoverUnsafe},
		"mode 0640":      {func(f *handoverFile, _ *handoverWant) { must(os.Chmod(path(f), 0o640)) }, handoverUnsafe},
		"mode 0400":      {func(f *handoverFile, _ *handoverWant) { must(os.Chmod(path(f), 0o400)) }, handoverUnsafe},
		"mode 0":         {func(f *handoverFile, _ *handoverWant) { must(os.Chmod(path(f), 0)) }, handoverUnsafe},
		"an open folder": {func(f *handoverFile, _ *handoverWant) { must(os.Chmod(f.dir, 0o755)) }, handoverUnsafe},
		"a disk": {func(f *handoverFile, _ *handoverWant) {
			f.memory = func(int) (bool, error) { return false, nil }
		}, handoverUnsafe},
		"an empty file": {func(f *handoverFile, _ *handoverWant) { must(os.Truncate(path(f), 0)) }, handoverBad},
		"a cut file":    {func(f *handoverFile, _ *handoverWant) { must(os.Truncate(path(f), 500)) }, handoverBad},
		"a long file":   {func(f *handoverFile, _ *handoverWant) { must(os.Truncate(path(f), handoverMaxFile+1)) }, handoverBad},
		"a file that grows": {func(f *handoverFile, _ *handoverWant) {
			f.at = func(step string) error {
				if step != handoverStepUnlink {
					return nil
				}
				return os.Truncate(path(f), handoverMaxFile+9)
			}
		}, handoverBad},
		"a failed read": {func(f *handoverFile, _ *handoverWant) {
			f.at = func(step string) error {
				if step == handoverStepRead {
					return unix.EIO
				}
				return nil
			}
		}, handoverBad},
		"another boot": {func(f *handoverFile, _ *handoverWant) {
			f.boot = func() (string, error) { return "99999999-2222-3333-4444-555555555555", nil }
		}, handoverStale},
		"an unknown boot": {func(f *handoverFile, _ *handoverWant) {
			f.boot = func() (string, error) { return handoverTestBoot, errors.New("boom") }
		}, handoverStale},
		"120 s old": {func(f *handoverFile, _ *handoverWant) {
			f.now = func() uint64 { return handoverTestNow + uint64(120*time.Second) }
		}, ""},
		"just over 120 s old": {func(f *handoverFile, _ *handoverWant) {
			f.now = func() uint64 { return handoverTestNow + uint64(120*time.Second) + 1 }
		}, handoverStale},
		"121 s old": {func(f *handoverFile, _ *handoverWant) {
			f.now = func() uint64 { return handoverTestNow + uint64(121*time.Second) }
		}, handoverStale},
		"written in the future": {func(f *handoverFile, _ *handoverWant) {
			f.now = func() uint64 { return handoverTestNow - 1 }
		}, handoverStale},
		"an unknown time": {func(f *handoverFile, _ *handoverWant) { f.now = func() uint64 { return 0 } }, handoverStale},
		"another authority": {func(_ *handoverFile, w *handoverWant) {
			w.Authority = strings.Repeat("0", 64)
		}, handoverBad},
		"another incarnation": {func(_ *handoverFile, w *handoverWant) {
			w.Incarnation = strings.Repeat("0", 32)
		}, handoverBad},
		"another record": {func(_ *handoverFile, w *handoverWant) {
			w.Record.Digest = strings.Repeat("0", 64)
		}, handoverWaiver},
		"another epoch": {func(_ *handoverFile, w *handoverWant) { w.Record.Epoch++ }, handoverWaiver},
		"another binary": {func(f *handoverFile, _ *handoverWant) {
			f.self = func() (string, error) { return strings.Repeat("0", 64), nil }
		}, handoverBuild},
		"an unknown binary": {func(f *handoverFile, _ *handoverWant) {
			f.self = func() (string, error) { return handoverTestSelf, errors.New("boom") }
		}, handoverBuild},
	} {
		f := handoverPlace(t)
		handoverPut(t, f, handoverBytes(t, handoverOf(t, 1)))
		want := handoverTestWant
		c.set(f, &want)
		h, err := f.take(want)
		if c.code == "" {
			if err != nil || h == nil {
				t.Errorf("%s: %v", what, err)
			}
		} else {
			wantHandoverCode(t, what, err, c.code)
			if h != nil {
				t.Errorf("%s: a record came back", what)
			}
		}
		if _, err := os.Lstat(path(f)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the name is still there (%v)", what, err)
		}
	}

	t.Run("ANameThatCannotBeRemoved", func(t *testing.T) {
		for _, name := range []string{handoverName, handoverTmpName} {
			f := handoverPlace(t)
			if name == handoverTmpName {
				handoverPut(t, f, handoverBytes(t, handoverOf(t, 1)))
			}
			must(os.Mkdir(f.testPath(name), 0o700))
			h, err := f.take(handoverTestWant)
			wantHandoverCode(t, name, err, handoverUnsafe)
			if h != nil {
				t.Errorf("%s: a record came back", name)
			}
			if names := handoverNames(t, f); !slices.Equal(names, []string{name}) {
				t.Errorf("%s: the folder holds %v", name, names)
			}
		}
	})
}

func TestDevLaunchHandoverPrintsNoSecret(t *testing.T) {
	h := handoverOf(t, 2)
	type holds struct{ hidden leadHandover } // fmt cannot call Format through it
	values := map[string]any{
		"the record": h, "its value": *h, "its leads": h.Leads, "a lead": h.Leads[0], "a secret": h.Leads[0].Secret,
		"a pointer to a secret": &h.Leads[0].Secret, "a struct around it": holds{*h}, "a list of them": []any{*h, h.Leads[0].Secret},
	}
	for what, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "% x", "%#x", "%d", "%o", "%b", "%c", "%U", "%e", "%t", "%p", "%w", "%z", "%!"} {
			wantNoMarker(t, verb+" of "+what, fmt.Sprintf(verb, v))
		}
		if out, err := json.Marshal(v); err == nil {
			wantNoMarker(t, "the JSON of "+what, string(out))
		}
		var log bytes.Buffer
		slog.New(slog.NewTextHandler(&log, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "v", v)
		wantNoMarker(t, "the log of "+what, log.String())
	}
	for _, v := range []any{h, *h} {
		if got := fmt.Sprint(v); got != "lead handover (redacted)" {
			t.Errorf("the record prints as %q", got)
		}
	}

	// The errors of the ways that reach a secret. The tests of the refusals
	// search every other error.
	secret := hex.EncodeToString(secretMarker)
	line := `{"format":"` + secret + `","` + secret + `":1,"leads":[{"role":"` + secret + `","secret":"` + secret + `z"}]}`
	_, err := decodeHandover(handoverSealed(line))
	wantHandoverCode(t, "secrets in every place", err, handoverBad)
	var s handoverSecret
	for _, raw := range []string{`"` + secret + `5a"`, `"` + secret[:62] + `zz"`, secret} {
		err := s.UnmarshalJSON([]byte(raw))
		if err == nil {
			t.Fatal("a bad secret was read")
		}
		wantNoMarker(t, "the error of a bad secret", err.Error())
	}
}

func TestManagedSecretRestore(t *testing.T) {
	other := bytes.Repeat([]byte{0x3c}, wire.LaunchAuthSecretSize)
	drawn := func(t *testing.T) *launchSecrets {
		t.Helper()
		tab := newLaunchSecrets(bytes.NewReader(append(bytes.Clone(secretMarker), other...)))
		for _, holder := range []string{secretHolderA, secretHolderB} {
			if _, err := tab.draw(holder); err != nil {
				t.Fatal(err)
			}
		}
		return tab
	}

	t.Run("ReleasedGivesCopiesOfReleasedOnly", func(t *testing.T) {
		tab := drawn(t)
		if got := tab.released(); len(got) != 0 {
			t.Fatalf("%d secrets given out before a release", len(got))
		}
		tab.markReleased(secretHolderA)
		got := tab.released()
		if len(got) != 1 || got[secretHolderA] == nil || !bytes.Equal(got[secretHolderA].b[:], secretMarker) {
			t.Fatalf("%d secrets given out, want the released one alone", len(got))
		}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d", "%p"} {
			wantNoMarker(t, verb+" of the copies", fmt.Sprintf(verb, got))
		}
		clear(got[secretHolderA].b[:])
		if b, ok := tab.releasedSecret(secretHolderA); !ok || !bytes.Equal(b, secretMarker) {
			t.Error("changing a copy changed what is stored")
		}
		tab.forget(secretHolderA)
		if len(tab.released()) != 0 {
			t.Error("a forgotten secret is still given out")
		}
	})

	t.Run("RestoredAsReleased", func(t *testing.T) {
		tab := newLaunchSecrets(bytes.NewReader(nil))
		in := bytes.Clone(secretMarker)
		if err := tab.restore(secretHolderA, in); err != nil {
			t.Fatal(err)
		}
		clear(in)
		if b, ok := tab.releasedSecret(secretHolderA); !ok || !bytes.Equal(b, secretMarker) {
			t.Fatal("the restored secret is not the one given, or is not released")
		}
		if got := tab.released(); len(got) != 1 {
			t.Errorf("%d secrets can be handed over again, want 1", len(got))
		}
		held := tab.entries[secretHolderA]
		tab.forget(secretHolderA)
		if held.b != [wire.LaunchAuthSecretSize]byte{} || len(tab.entries) != 0 {
			t.Error("a restored secret is not zeroed when it is forgotten")
		}
	})

	t.Run("Refused", func(t *testing.T) {
		tab := drawn(t)
		// A is held and not released: a refused restore changes neither.
		if err := tab.restore(secretHolderA, other); !errors.Is(err, errSecretHeld) {
			t.Errorf("a held key: %v", err)
		}
		if b, _ := tab.secret(secretHolderA); !bytes.Equal(b, secretMarker) {
			t.Error("a refused restore changed the secret")
		}
		if _, ok := tab.releasedSecret(secretHolderA); ok {
			t.Error("a refused restore marked the launch released")
		}
		empty := newLaunchSecrets(bytes.NewReader(nil))
		for _, name := range []string{secretWorkloadA, "", "not a unit", "ataniq-lead-p.service"} {
			if err := empty.restore(name, secretMarker); !errors.Is(err, errSecretKey) {
				t.Errorf("the key %q: %v", name, err)
			}
		}
		for what, bad := range map[string][]byte{
			"no secret": nil, "a short secret": secretMarker[:31], "a long secret": append(bytes.Clone(secretMarker), 0x5a),
			"a secret of zeros": make([]byte, wire.LaunchAuthSecretSize),
		} {
			err := empty.restore(secretHolderA, bad)
			if !errors.Is(err, errSecretBad) {
				t.Fatalf("%s: %v", what, err)
			}
			wantNoMarker(t, what, err.Error())
		}
		if len(empty.entries) != 0 {
			t.Error("a refused restore stored a secret")
		}
	})

	t.Run("ThroughARecord", func(t *testing.T) {
		old := newLaunchSecrets(bytes.NewReader(append(bytes.Clone(secretMarker), other...)))
		h := handoverOf(t, 2)
		h.wipe()
		for _, l := range h.Leads {
			if _, err := old.draw(l.Holder.Unit); err != nil {
				t.Fatal(err)
			}
		}
		old.markReleased(h.Leads[0].Holder.Unit)
		if err := h.fillSecrets(old); err == nil {
			t.Fatal("a lead that is not released got a secret")
		}
		wantHandoverWiped(t, "after a failed fill", h)
		old.markReleased(h.Leads[1].Holder.Unit)
		if err := h.fillSecrets(old); err != nil {
			t.Fatal(err)
		}
		h, err := decodeHandover(handoverBytes(t, h))
		if err != nil {
			t.Fatal(err)
		}
		next := newLaunchSecrets(bytes.NewReader(nil))
		for i, want := range [][]byte{secretMarker, other} {
			if err := h.Leads[i].restoreSecret(next); err != nil {
				t.Fatal(err)
			}
			if b, ok := next.releasedSecret(h.Leads[i].Holder.Unit); !ok || !bytes.Equal(b, want) {
				t.Errorf("lead %d has another secret after the restart", i)
			}
		}
		wantHandoverWiped(t, "after the restore", h)
		if err := h.Leads[0].restoreSecret(next); !errors.Is(err, errSecretBad) {
			t.Errorf("a used secret: %v", err)
		}
		if err := (handoverLead{handoverLeadHead: h.Leads[0].handoverLeadHead}).restoreSecret(next); !errors.Is(err, errSecretBad) {
			t.Errorf("no secret: %v", err)
		}
	})
}
