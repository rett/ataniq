package buildtags_test

import (
	"bytes"
	"debug/buildinfo"
	"errors"
	"io"
	"os"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"

	"ataniq/internal/buildtags"
	"ataniq/internal/buildtags/buildtagstest"
)

// inspectFile inspects the executable at path.
func inspectFile(t *testing.T, path string) (buildtags.Result, []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := buildtags.Inspect(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return res, data
}

func settings(tags ...string) *debug.BuildInfo {
	bi := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "CGO_ENABLED", Value: "0"}}}
	for _, v := range tags {
		bi.Settings = append(bi.Settings, debug.BuildSetting{Key: "-tags", Value: v})
	}
	return bi
}

// failingReader serves the bytes of data and fails with err at and after off.
type failingReader struct {
	data []byte
	off  int64
	err  error
}

func (f failingReader) ReadAt(p []byte, off int64) (int, error) {
	if off+int64(len(p)) > f.off {
		return 0, f.err
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func TestBuildTags(t *testing.T) {
	t.Run("Untagged", func(t *testing.T) {
		res, data := inspectFile(t, buildtagstest.Fixtures(t)[buildtagstest.Untagged])
		if res.Format != buildtags.ELF || len(res.Tags) != 0 || res.Mark || res.Unreadable || res.Detail() != "" {
			t.Errorf("%+v, detail %q", res, res.Detail())
		}
		if bytes.Contains(data, []byte(buildtags.Mark())) {
			t.Error("a binary that links the package holds the mark")
		}
	})
	for name, tag := range map[string]string{"Canary": buildtagstest.Canary, "OwnerChannel": buildtagstest.Owner} {
		t.Run(name, func(t *testing.T) {
			res, _ := inspectFile(t, buildtagstest.Fixtures(t)[tag])
			if res.Format != buildtags.ELF || !reflect.DeepEqual(res.Tags, []string{tag}) || res.Mark || res.Unreadable || res.Detail() != tag {
				t.Errorf("%+v, detail %q", res, res.Detail())
			}
		})
	}
	t.Run("DevLaunch", func(t *testing.T) {
		res, _ := inspectFile(t, buildtagstest.Fixtures(t)[buildtagstest.DevLaunch])
		if !reflect.DeepEqual(res.Tags, []string{buildtags.TagDevLaunch}) || !res.Mark || res.Unreadable || res.Detail() != buildtags.TagDevLaunch {
			t.Errorf("%+v, detail %q", res, res.Detail())
		}
	})
	t.Run("MarkWithoutTag", func(t *testing.T) {
		res, _ := inspectFile(t, buildtagstest.Fixtures(t)[buildtagstest.MarkOnly])
		if len(res.Tags) != 0 || !res.Mark || res.Unreadable || res.Detail() != "mark" {
			t.Errorf("%+v, detail %q", res, res.Detail())
		}
	})
	t.Run("Unreadable", func(t *testing.T) {
		path := buildtagstest.Fixtures(t)[buildtagstest.Unreadable]
		res, _ := inspectFile(t, path)
		if res.Format != buildtags.ELF || !res.Unreadable || len(res.Tags) != 0 || res.Mark || res.Detail() != "unreadable" {
			t.Errorf("%+v, detail %q", res, res.Detail())
		}
		if _, err := buildinfo.ReadFile(path); err == nil {
			t.Error("the standard reader reads the build information of the unreadable variant")
		}
	})
	t.Run("ScriptsAndData", func(t *testing.T) {
		mark := buildtags.Mark()
		for _, tc := range []struct {
			name   string
			data   string
			format buildtags.Format
		}{
			{"script", "#!/bin/sh\nexit 0\n", buildtags.Script},
			{"data", "app of 0008-cd34ef5\n", buildtags.Other},
			{"empty", "", buildtags.Other},
			{"short", "\x7fEL", buildtags.Other},
		} {
			res, err := buildtags.Inspect(strings.NewReader(tc.data), int64(len(tc.data)))
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if res.Format != tc.format || len(res.Tags) != 0 || res.Mark || res.Unreadable || res.Detail() != "" {
				t.Errorf("%s: %+v, detail %q", tc.name, res, res.Detail())
			}
			with := tc.data + "\n" + mark + "\n"
			res, err = buildtags.Inspect(strings.NewReader(with), int64(len(with)))
			if err != nil {
				t.Fatalf("%s with the mark: %v", tc.name, err)
			}
			if res.Format != tc.format || !res.Mark || res.Unreadable || res.Detail() != "mark" {
				t.Errorf("%s with the mark: %+v, detail %q", tc.name, res, res.Detail())
			}
		}
	})
	t.Run("MarkAcrossChunks", func(t *testing.T) {
		mark := buildtags.Mark()
		const chunk = buildtags.ChunkSize
		for _, boundary := range []int{chunk, 2 * chunk} {
			for at := boundary - len(mark); at <= boundary+1; at++ {
				data := make([]byte, boundary+chunk)
				copy(data[at:], mark)
				res, err := buildtags.Inspect(bytes.NewReader(data), int64(len(data)))
				if err != nil || !res.Mark {
					t.Errorf("mark at %d: %+v, %v", at, res, err)
				}
			}
		}
		// A mark cut short by the end of the file is not found, and neither
		// is one cut short by the size, whatever follows it in the reader.
		for _, size := range []int{chunk + len(mark) - 1, 2*chunk - 1, len(mark) - 1} {
			data := make([]byte, size)
			copy(data[len(data)-min(size, len(mark)-1):], mark[:len(mark)-1])
			res, err := buildtags.Inspect(bytes.NewReader(data), int64(len(data)))
			if err != nil || res.Mark {
				t.Errorf("a short mark at the end of %d bytes: %+v, %v", size, res, err)
			}
		}
		whole := append(bytes.Repeat([]byte{'a'}, chunk-3), mark...)
		res, err := buildtags.Inspect(bytes.NewReader(whole), int64(len(whole)-1))
		if err != nil || res.Mark {
			t.Errorf("a mark cut by the size: %+v, %v", res, err)
		}
	})
	t.Run("TagSetting", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			bi   *debug.BuildInfo
			want []string
		}{
			{"both, either order", settings("ataniq_devlaunch,ataniq_canary"), []string{"ataniq_canary", "ataniq_devlaunch"}},
			{"all three", settings("ataniq_devlaunch,ataniq_ownerchannel,ataniq_canary"), buildtags.Refused()},
			{"among others", settings("netgo,ataniq_canary,osusergo"), []string{"ataniq_canary"}},
			{"owner channel", settings("ataniq_ownerchannel"), []string{"ataniq_ownerchannel"}},
			{"longer name", settings("ataniq_canary2"), nil},
			{"upper case", settings("ATANIQ_CANARY"), nil},
			{"prefix", settings("ataniq_canar,xataniq_canary,ataniq_ownerchannel_x"), nil},
			{"spaces", settings("ataniq_canary ,netgo"), nil},
			{"empty", settings(""), nil},
			{"no setting", settings(), nil},
			{"another key", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "-ldflags", Value: "ataniq_canary"}}}, nil},
			{"nil", nil, nil},
		} {
			if got := buildtags.TagsOf(tc.bi); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
			}
		}
		a, b := buildtags.Refused(), buildtags.Refused()
		if !reflect.DeepEqual(a, []string{"ataniq_canary", "ataniq_ownerchannel", "ataniq_devlaunch"}) {
			t.Errorf("Refused: %v", a)
		}
		a[0] = "changed"
		if b[0] != "ataniq_canary" || buildtags.Refused()[0] != "ataniq_canary" {
			t.Error("Refused shares its slice between calls")
		}
	})
	t.Run("ReadErrorReturned", func(t *testing.T) {
		boom := errors.New("boom")
		mark := buildtags.Mark()
		plain := append(bytes.Repeat([]byte{'a'}, 3*buildtags.ChunkSize), mark...)
		elf, err := os.ReadFile(buildtagstest.Fixtures(t)[buildtagstest.Untagged])
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			data []byte
			off  int64
		}{
			{"data, in the scan", plain, int64(buildtags.ChunkSize + 10)},
			{"data, at the start", plain, 0},
			{"ELF, in the scan", elf, int64(len(elf) - 10)},
			{"ELF, at the start", elf, 0},
			{"ELF, where the build information is", elf, int64(len(elf) / 2)},
		} {
			res, err := buildtags.Inspect(failingReader{tc.data, tc.off, boom}, int64(len(tc.data)))
			if !errors.Is(err, boom) {
				t.Errorf("%s: %+v, %v", tc.name, res, err)
			}
			if res.Detail() != "" || res.Mark || res.Unreadable {
				t.Errorf("%s: a clean or partial result with the error: %+v", tc.name, res)
			}
		}
		// A file shorter than its size is an error too, not a clean file.
		if _, err := buildtags.Inspect(strings.NewReader("abc"), 10); err == nil {
			t.Error("a file shorter than its size passed")
		}
	})
	t.Run("SizeLimit", func(t *testing.T) {
		if _, err := buildtags.Inspect(strings.NewReader(""), buildtags.MaxSize+1); !errors.Is(err, buildtags.ErrTooLarge) {
			t.Errorf("over the limit: %v", err)
		}
		if _, err := buildtags.Inspect(strings.NewReader(""), -1); err == nil {
			t.Error("a negative size passed")
		}
	})
	t.Run("MarkIsAssembled", func(t *testing.T) {
		if got := buildtags.Mark(); !strings.HasPrefix(got, "ATANIQ-") || !strings.HasSuffix(got, "-v1") {
			t.Errorf("Mark %q", got)
		}
	})
}
