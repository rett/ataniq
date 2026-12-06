package assert

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/hookport"
)

type canaryReady struct {
	TCP, TCP2, Abstract string
	Unavailable         string
}

// Only setup (opening the listeners or installing the filter) can skip.
// Every check after installation must return its expected result.
func canarySetupError(t *testing.T, err error) {
	t.Helper()
	for _, errno := range []syscall.Errno{syscall.EACCES, syscall.EPERM, syscall.ENOSYS, syscall.EOPNOTSUPP, syscall.ENOPROTOOPT} {
		if errors.Is(err, errno) {
			if err := json.NewEncoder(os.Stdout).Encode(canaryReady{Unavailable: err.Error()}); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal(err)
}

func filteredCanaryChild(t *testing.T) {
	c, err := NewCanary()
	if err != nil {
		canarySetupError(t, err)
		return
	}
	defer c.Close()
	if _, err := hookport.InstallFilter(); err != nil {
		canarySetupError(t, err)
		return
	}
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(canaryReady{TCP: c.TCP, TCP2: c.TCP2, Abstract: c.Abstract}); err != nil {
		t.Fatal(err)
	}
	var goAhead [1]byte
	if _, err := io.ReadFull(os.Stdin, goAhead[:]); err != nil {
		t.Fatal(err)
	}
	record := goodRecord()
	s := testSpec(record.Runtime)
	s.LoopbackTCP, s.LoopbackTCP2, s.AbstractSocket = c.TCP, c.TCP2, c.Abstract
	in := OutsideInput{
		Canary: c, Spec: s, Sys: goodSystem(s), Now: t0, Version: record.Version,
		Walk: StartWalk{Made: true, PreviousStopped: true}, Records: fakeRecords{rec: record},
		Managed: &ManagedUnit{OwnCgroup: "/sample.slice/holder.service", HolderUnit: "holder.service", Slice: "sample.slice", WorkspaceLockHeld: true},
	}
	outside := RunOutside(in)
	direct := CheckCanary(c)
	if err := enc.Encode(append([]Result{direct}, outside...)); err != nil {
		t.Fatal(err)
	}
}

func TestCanaryUnderHolderFilter(t *testing.T) {
	const childEnv = "ATANIQ_TEST_FILTERED_CANARY"
	if os.Getenv(childEnv) == "1" {
		filteredCanaryChild(t)
		return
	}
	for _, mode := range []string{"empty", "tcp", "abstract", "closed", "reset", "ipv6"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCanaryUnderHolderFilter$")
			cmd.Env = append(os.Environ(), childEnv+"=1")
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var diag bytes.Buffer
			cmd.Stderr = &diag
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				stdin.Close()
				if cmd.ProcessState == nil {
					cancel()
					cmd.Wait()
				}
			}()
			rd := bufio.NewReader(stdout)
			read := func(dst any) {
				t.Helper()
				line, err := rd.ReadBytes('\n')
				if err != nil {
					t.Fatalf("child reply %q: %v", line, err)
				}
				if err := json.Unmarshal(line, dst); err != nil {
					t.Fatalf("child reply %q: %v", line, err)
				}
			}
			var ready canaryReady
			read(&ready)
			if ready.Unavailable != "" {
				if err := cmd.Wait(); err != nil {
					t.Fatal(err, diag.String())
				}
				if os.Getenv("ATANIQ_REQUIRE_SECCOMP") == "1" {
					t.Fatal(ready.Unavailable)
				}
				t.Skip(ready.Unavailable)
			}
			network, addr := "tcp", ready.TCP
			switch mode {
			case "abstract":
				network, addr = "unix", "@"+ready.Abstract
			case "ipv6":
				if ready.TCP2 == "" {
					t.Skip("no IPv6 loopback listener")
				}
				addr = ready.TCP2
			}
			want, count := StatusOK, ""
			if mode != "empty" {
				p, err := net.DialTimeout(network, addr, 3*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				defer p.Close()
				if mode == "reset" {
					if err := p.(*net.TCPConn).SetLinger(0); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "closed" || mode == "reset" {
					if err := p.Close(); err != nil {
						t.Fatal(err)
					}
				}
				want, count = StatusFailed, "1 on loopback, 0 on the abstract socket"
				if mode == "abstract" {
					count = "0 on loopback, 1 on the abstract socket"
				}
			}
			if _, err := fmt.Fprint(stdin, "1"); err != nil {
				t.Fatal(err)
			}
			var results []Result
			read(&results)
			if err := cmd.Wait(); err != nil {
				t.Fatal(err, diag.String())
			}
			if len(results) != 7 || results[0].ID != IDLoopbackUnreach+OutsideSuffix || results[0] != results[2] {
				t.Fatalf("direct check and outside results: %+v", results)
			}
			for i, r := range results {
				expected := StatusOK
				if i == 0 || i == 2 {
					expected = want
					if !strings.Contains(r.Detail, count) {
						t.Errorf("wrong count: %+v", r)
					}
				}
				if r.Status != expected || strings.Contains(r.Detail, syscall.EPERM.Error()) || strings.Contains(r.Detail, syscall.EACCES.Error()) {
					t.Errorf("under the holder filter: %+v", r)
				}
			}
		})
	}
}
