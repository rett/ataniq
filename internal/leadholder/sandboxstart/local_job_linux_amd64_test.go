//go:build linux && amd64 && !ataniq_canary && !ataniq_devlaunch

package sandboxstart

import (
	"strings"
	"testing"
)

func TestLocalJobArguments(t *testing.T) {
	good := []string{"-p", "Read /a/b.", "--most", "1.50"}
	for name, c := range map[string]struct {
		job  []string
		goOn string
		ok   bool
	}{
		"a job":          {good, "", true},
		"and a flag":     {good, "--continue", false},
		"an empty word":  {[]string{"-p", ""}, "", false},
		"two lines":      {[]string{"-p", "a\nb"}, "", false},
		"a long word":    {[]string{strings.Repeat("x", 201)}, "", false},
		"too many words": {strings.Split(strings.Repeat("x ", 16)+"x", " "), "", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			w.cfg.Job, w.cfg.Continue = c.job, c.goOn
			_, err := w.start()
			if c.ok != (err == nil) || !c.ok && !strings.Contains(err.Error(), "agent command line") {
				t.Errorf("the start gives %v", err)
			}
		})
	}
}
