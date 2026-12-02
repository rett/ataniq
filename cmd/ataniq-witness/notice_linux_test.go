package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestReclaimNotice(t *testing.T) {
	t.Run("ConfigNoticeSocket", func(t *testing.T) {
		c, path := fixture(t)
		if _, _, err := loadConfig(path); err != nil {
			t.Fatalf("absent: %v", err)
		}
		if loaded, _, _ := loadConfig(path); loaded.NoticeSocket != "" {
			t.Fatal("a notice socket from nowhere")
		}
		for name, value := range map[string]string{
			"relative":         "seat-notify/notify.sock",
			"unclean":          "/run/seat-notify/../seat-notify/notify.sock",
			"root":             "/",
			"too long":         "/" + strings.Repeat("n", 110),
			"the state":        c.State,
			"inside the state": filepath.Join(c.State, "notify.sock"),
			"above the state":  filepath.Dir(c.State),
			"the seed":         c.Seed,
			"the guard":        guardDirectory,
			"inside the guard": filepath.Join(guardDirectory, "notify.sock"),
			"the owner socket": c.Socket,
			"in service_tls":   filepath.Join(c.ServiceTLS, "notify.sock"),
			"in owner_tls":     filepath.Join(c.OwnerTLS, "notify.sock"),
		} {
			bad := c
			bad.NoticeSocket = value
			writeConfig(t, path, bad)
			_, _, err := loadConfig(path)
			if !errors.Is(err, errConfig) || !strings.Contains(err.Error(), "invalid witness configuration") || !strings.Contains(err.Error(), "notice_socket") {
				t.Errorf("%s: %v", name, err)
			}
		}
		// check validates the member and never dials or looks at the socket.
		good := c
		good.NoticeSocket = "/nonexistent-wn-folder/notify.sock"
		writeConfig(t, path, good)
		call(t, path, "init", 0)
		if got := call(t, path, "check", 0); got != "witness check ok\n" {
			t.Fatal(got)
		}
	})
}
