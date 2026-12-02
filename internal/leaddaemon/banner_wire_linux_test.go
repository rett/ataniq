package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
)

// The banner of these tests is made up: the digest and the words stand for no
// waiver.
func bannerValue() *clientapi.DevLaunch {
	return &clientapi.DevLaunch{
		WaiverSHA256: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		Words:        "acorn almond anchor anvil apple arrow aspen atlas",
		NotAfter:     time.Date(2026, 3, 8, 12, 30, 0, 0, time.UTC),
		Epoch:        3,
		Projects:     []string{"alpha", "beta-2"},
	}
}

const bannerLine = `dev-launch epoch=3 expires=2026-03-08T12:30:00Z sha256=00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff projects=alpha,beta-2 words="acorn almond anchor anvil apple arrow aspen atlas"` + "\n"

// rawResult sends one request to the daemon's socket and returns the whole
// response line.
func rawResult(t *testing.T, socket, op string) string {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte(`{"protocol":"ataniq.client/1","request_id":"r1","op":"` + op + `"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func TestDevLaunchDaemon(t *testing.T) {
	sameBanner := func(t *testing.T, got *clientapi.DevLaunch, want *clientapi.DevLaunch) {
		t.Helper()
		if got == nil || got.WaiverSHA256 != want.WaiverSHA256 || got.Words != want.Words || !got.NotAfter.Equal(want.NotAfter) ||
			got.Epoch != want.Epoch || !slices.Equal(got.Projects, want.Projects) {
			t.Errorf("the banner is %+v, want %+v", got, want)
		}
	}

	t.Run("ServedInHelloAndStatus", func(t *testing.T) {
		e := newEnv(t)
		cfg := e.config()
		cfg.DevLaunch = bannerValue()
		r := e.startDaemon(cfg)
		// The caller changes its value after the start; nothing served changes.
		cfg.DevLaunch.Projects[0] = "changed"
		cfg.DevLaunch.Epoch = 99

		c, err := clientapi.Dial(context.Background(), r.socket)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for i := 0; i < 2; i++ {
			hello, err := c.Hello(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			sameBanner(t, hello.DevLaunch, bannerValue())
			status, err := c.Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			sameBanner(t, status.DevLaunch, bannerValue())
		}
		for _, op := range []string{"hello", "status"} {
			if line := rawResult(t, r.socket, op); !strings.Contains(line, `"dev_launch":{"waiver_sha256":"0011`) ||
				!strings.Contains(line, `"projects":["alpha","beta-2"]}`) {
				t.Errorf("%s: %s", op, line)
			}
		}
	})

	t.Run("AbsentByDefault", func(t *testing.T) {
		e := newEnv(t)
		r := e.startDaemon(e.config())
		for _, op := range []string{"hello", "status"} {
			if line := rawResult(t, r.socket, op); strings.Contains(line, "dev_launch") || !strings.Contains(line, `"ok":true`) {
				t.Errorf("%s: %s", op, line)
			}
		}
	})

	t.Run("InvalidRefusedAtConfig", func(t *testing.T) {
		for name, mutate := range map[string]func(*clientapi.DevLaunch){
			"epoch zero":  func(v *clientapi.DevLaunch) { v.Epoch = 0 },
			"seven words": func(v *clientapi.DevLaunch) { v.Words = "acorn almond anchor anvil apple arrow aspen" },
		} {
			t.Run(name, func(t *testing.T) {
				e := newEnv(t)
				cfg := e.config()
				cfg.DevLaunch = bannerValue()
				mutate(cfg.DevLaunch)
				err := e.runToEnd(cfg)
				se := mustFail(t, err, StepConfig, ExitConfig)
				if !strings.Contains(se.Error(), "dev_launch") || strings.Contains(se.Error(), "acorn") {
					t.Errorf("the error: %v", se)
				}
				e.noSocketMade()
				if _, err := os.Stat(e.state); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the state folder was made: %v", err)
				}
				if got := e.order.get(); len(got) != 1 || got[0] != StepConfig {
					t.Errorf("steps %v", got)
				}
			})
		}
	})

	t.Run("StatusTextLine", func(t *testing.T) {
		e := newEnv(t)
		cfg := e.config()
		cfg.DevLaunch = bannerValue()
		r := e.startDaemon(cfg)
		code, out, errText := runStatus(t, StatusOptions{Socket: r.socket})
		if code != ExitOK || errText != "" {
			t.Fatalf("code %d, stderr %q", code, errText)
		}
		first, rest, _ := strings.Cut(out, "\n")
		if first+"\n" != bannerLine {
			t.Errorf("first line:\n%s\nwant:\n%s", first, bannerLine)
		}
		if !strings.HasPrefix(rest, "daemon version=9.9.9-test ") {
			t.Errorf("after the banner:\n%s", rest)
		}
		if strings.Count(out, "dev-launch") != 1 {
			t.Errorf("output:\n%s", out)
		}

		e2 := newEnv(t)
		r2 := e2.startDaemon(e2.config())
		code, out, errText = runStatus(t, StatusOptions{Socket: r2.socket})
		if code != ExitOK || errText != "" || strings.Contains(out, "dev-launch") || !strings.HasPrefix(out, "daemon version=") {
			t.Errorf("without the member: code %d, stderr %q, output:\n%s", code, errText, out)
		}
	})

	t.Run("WriteStatusDirect", func(t *testing.T) {
		// writeStatus alone, with and without the member: the text of
		// the first line and the line after it.
		var out bytes.Buffer
		b := bannerValue()
		writeStatus(&out, "v", clientapi.StatusResult{DevLaunch: b})
		if !strings.HasPrefix(out.String(), bannerLine+"daemon version=v ") {
			t.Errorf("output:\n%s", out.String())
		}
		out.Reset()
		writeStatus(&out, "v", clientapi.StatusResult{})
		if strings.Contains(out.String(), "dev-launch") {
			t.Errorf("output:\n%s", out.String())
		}
	})

	t.Run("StatusJSONCarriesIt", func(t *testing.T) {
		e := newEnv(t)
		cfg := e.config()
		cfg.DevLaunch = bannerValue()
		r := e.startDaemon(cfg)
		code, out, errText := runStatus(t, StatusOptions{Socket: r.socket, JSON: true})
		if code != ExitOK || errText != "" {
			t.Fatalf("code %d, stderr %q", code, errText)
		}
		var doc struct {
			DevLaunch *clientapi.DevLaunch `json:"dev_launch"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("the output is not JSON: %v\n%s", err, out)
		}
		sameBanner(t, doc.DevLaunch, bannerValue())
		if !strings.Contains(out, `"dev_launch": {`) {
			t.Errorf("output:\n%s", out)
		}

		e2 := newEnv(t)
		r2 := e2.startDaemon(e2.config())
		_, out, _ = runStatus(t, StatusOptions{Socket: r2.socket, JSON: true})
		if strings.Contains(out, "dev_launch") {
			t.Errorf("without the member:\n%s", out)
		}
	})
}
