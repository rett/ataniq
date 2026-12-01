package launcher

import (
	"os"
	"testing"

	"ataniq/internal/buildtags"
	"ataniq/internal/buildtags/buildtagstest"
)

func init() {
	addCase("policy", "DevModeAcceptsOwnTag", func(t *testing.T) {
		fx := buildtagstest.Fixtures(t)
		inspect := func(name string) buildtags.Result {
			t.Helper()
			f, err := os.Open(fx[name])
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			res, err := buildtags.Inspect(f, st.Size())
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		for _, name := range buildtagstest.Variants() {
			res := inspect(name)
			release := buildRefusal(modeRelease, res)
			dev := buildRefusal(modeDevLaunch, res)
			switch name {
			case buildtagstest.Untagged:
				if release != "" || dev != "" {
					t.Errorf("untagged: release %q dev %q, want both accepted", release, dev)
				}
			case buildtagstest.DevLaunch, buildtagstest.MarkOnly:
				if release == "" {
					t.Errorf("%s: a release launcher accepts it", name)
				}
				if dev != "" {
					t.Errorf("%s: a dev launcher refuses it with %q", name, dev)
				}
			default:
				if release != name && !(name == buildtagstest.Unreadable && release == buildtags.DetailUnreadable) {
					t.Errorf("%s: release refuses with %q", name, release)
				}
				if dev == "" {
					t.Errorf("%s: a dev launcher accepts it", name)
				}
			}
		}
		if got := buildRefusal(modeRelease, buildtags.Result{Tags: []string{buildtags.TagDevLaunch}, Mark: true}); got != buildtags.TagDevLaunch {
			t.Errorf("release, dev tag and mark: %q", got)
		}
		// A dev tag with a canary tag is still refused by a dev launcher.
		if got := buildRefusal(modeDevLaunch, buildtags.Result{Tags: []string{buildtags.TagCanary, buildtags.TagDevLaunch}}); got != buildtags.TagCanary {
			t.Errorf("dev, canary and dev tags: %q", got)
		}
		// A mode that is not one of the two is a release.
		if got := buildRefusal("other", buildtags.Result{Mark: true}); got != buildtags.DetailMark {
			t.Errorf("unknown mode: %q", got)
		}
	})
}
