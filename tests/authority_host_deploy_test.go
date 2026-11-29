package tests

// The deploy driver's checks, run by TestAuthorityHostDeployScripts. The
// driver gets a PATH whose ssh, rsync and ah-release only record their
// arguments (see ahStubs), so no test reaches a host, and the host name the
// driver reads from AUTHORITY_HOST_SSH is a reserved one that the output must
// never show.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	ahTestHost = "tester@host.example.invalid"
	ahTestID   = "0007-ab12cd3"
	// ahSSHOpts are the driver's ssh options, before the known-hosts file and
	// the port: no ssh configuration file, the checked agent's key only, no
	// key file, public-key authentication only, no proxy, no shared
	// connection, no agent forwarded further, only the host key the owner's
	// known-hosts file names.
	ahSSHOpts = "-F /dev/null -o BatchMode=yes -o IdentityFile=none -o IdentitiesOnly=no -o IdentityAgent=SSH_AUTH_SOCK -o PreferredAuthentications=publickey -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -o GSSAPIAuthentication=no -o HostbasedAuthentication=no -o PKCS11Provider=none -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null"
	// ahSelfTestKnownHosts is the known-hosts file --self-test shows when
	// AUTHORITY_HOST_KNOWN_HOSTS is not set.
	ahSelfTestKnownHosts = "/KNOWN-HOSTS-FILE"
)

// ahOpts is the whole option list of the driver for a known-hosts file.
func ahOpts(knownHosts string) string {
	return ahSSHOpts + " -o UserKnownHostsFile=" + knownHosts
}

// ahArgs is an option list as the recording stub writes ssh's arguments.
func ahArgs(opts string) string {
	return "[" + strings.Join(strings.Fields(opts), "] [") + "]"
}

// ahEffective reads ssh's arguments as ssh does: -F FILE, and -o KEY=VALUE,
// where the first value of a key wins (keys are case-insensitive). It returns
// the effective options and the keys given more than once.
func ahEffective(t *testing.T, words []string) (map[string]string, []string) {
	t.Helper()
	eff := map[string]string{}
	var twice []string
	for i := 0; i < len(words); i++ {
		var key, value string
		switch words[i] {
		case "-F":
			key, value = "configfile", words[i+1]
		case "-o":
			k, v, ok := strings.Cut(words[i+1], "=")
			if !ok {
				t.Fatalf("an -o without KEY=VALUE: %q", words[i+1])
			}
			key, value = strings.ToLower(k), v
		default:
			t.Fatalf("an ssh argument that is not an option: %q in %q", words[i], words)
		}
		i++
		if _, ok := eff[key]; ok {
			twice = append(twice, key)
			continue
		}
		eff[key] = value
	}
	return eff, twice
}

// ahWantEffective is what every connection of the driver must have, for a
// known-hosts file.
func ahWantEffective(knownHosts string) map[string]string {
	return map[string]string{
		"configfile": "/dev/null", "batchmode": "yes", "identityfile": "none", "identitiesonly": "no",
		"identityagent": "SSH_AUTH_SOCK", "preferredauthentications": "publickey", "passwordauthentication": "no",
		"kbdinteractiveauthentication": "no", "gssapiauthentication": "no", "hostbasedauthentication": "no",
		"pkcs11provider": "none", "proxycommand": "none", "proxyjump": "none", "controlmaster": "no",
		"controlpath": "none", "forwardagent": "no", "stricthostkeychecking": "yes",
		"globalknownhostsfile": "/dev/null", "userknownhostsfile": knownHosts,
	}
}

// ahAgentStub replaces the recording ssh-add of bin with one that also exits
// with STUB_AGENT_RC (default 0): `ssh-add -l` exits 1 for an agent with no
// key and 2 for one it cannot reach.
func ahAgentStub(t *testing.T, bin, calls string) {
	t.Helper()
	body := "#!/bin/sh\n" +
		"printf '%s' 'ssh-add' >>'" + calls + "'\n" +
		"for a in \"$@\"; do printf ' [%s]' \"$a\" >>'" + calls + "'; done\n" +
		"printf '\\n' >>'" + calls + "'\n" +
		"exit \"${STUB_AGENT_RC-0}\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh-add"), []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

// ahFakeRelease makes a release folder named id with a MANIFEST that says
// so, and returns its path.
func ahFakeRelease(t *testing.T, id string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), id)
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"MANIFEST":    "id: " + id + "\ncounter: 7\n",
		"SHA256SUMS":  "",
		"bin/program": "x\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func testAuthorityHostDeploy(t *testing.T) {
	bin, calls := ahStubs(t, "ssh", "rsync", "ah-release", "ssh-add")
	ahAgentStub(t, bin, calls)
	stubRelease := filepath.Join(bin, "ah-release")
	workDir := t.TempDir()
	// The owner's known-hosts file, and the options with it; --self-test
	// without it shows a placeholder.
	knownHosts := filepath.Join(workDir, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("host.example.invalid ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := ahOpts(knownHosts)
	args := ahArgs(opts)
	stOpts := ahOpts(ahSelfTestKnownHosts)

	// The environment is exactly this: no SSH_AUTH_SOCK of the test's own
	// reaches the driver, and its ssh-add is the stub, so no agent is asked.
	env := func(extra ...string) []string {
		return append([]string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + workDir}, extra...)
	}
	withHost := func(extra ...string) []string {
		return env(append([]string{"AUTHORITY_HOST_SSH=" + ahTestHost, "AUTHORITY_HOST_KNOWN_HOSTS=" + knownHosts, "SSH_AUTH_SOCK=" + filepath.Join(workDir, "agent.sock")}, extra...)...)
	}
	run := func(env []string, args ...string) (string, int) {
		t.Helper()
		_ = os.Remove(calls)
		out, code := ahRun(t, ahDeployScript, workDir, env, args...)
		for _, private := range []string{"example.invalid", "tester@"} {
			if strings.Contains(out, private) {
				t.Errorf("the output names the host (%q):\n%s", private, out)
			}
		}
		return out, code
	}
	called := func(prefix string) []string {
		var got []string
		for _, line := range ahCalls(t, calls) {
			if strings.HasPrefix(line, prefix+" ") {
				got = append(got, line)
			}
		}
		return got
	}
	names := func() []string {
		var got []string
		for _, line := range ahCalls(t, calls) {
			got = append(got, strings.SplitN(line, " ", 2)[0])
		}
		return got
	}

	t.Run("refuses without AUTHORITY_HOST_SSH", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}, {}} {
			args := append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)
			out, code := run(env(), args...)
			if code != 2 || !strings.Contains(out, "AUTHORITY_HOST_SSH is not set") {
				t.Errorf("%v: exit %d\n%s", mode, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("%v: something was called: %v", mode, got)
			}
		}
		// An empty value is the same as none.
		if out, code := run(env("AUTHORITY_HOST_SSH="), "--release", rel, "--dry"); code != 2 || !strings.Contains(out, "is not set") {
			t.Errorf("empty: exit %d\n%s", code, out)
		}
		// --self-test needs none.
		out, code := run(env(), "--release", rel, "--self-test")
		if code != 0 || !strings.Contains(out, "self-test: computed") {
			t.Errorf("self-test: exit %d\n%s", code, out)
		}
		if got := ahCalls(t, calls); got != nil {
			t.Errorf("self-test called: %v", got)
		}
	})

	t.Run("refuses a bad host value", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, bad := range []string{"-oProxyCommand=x", "a b", "a;b", "a'b", "-x@y"} {
			out, code := run(env("AUTHORITY_HOST_SSH="+bad), "--release", rel, "--dry")
			if code != 2 || !strings.Contains(out, "AUTHORITY_HOST_SSH must be") {
				t.Errorf("%q: exit %d\n%s", bad, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("%q: called %v", bad, got)
			}
		}
	})

	t.Run("refuses a bad id", func(t *testing.T) {
		for _, id := range []string{
			"latest", "7-ab12cd3", "0007-AB12CD3", "0007-ab12cd", "0007-ab12cd3x", "0007_ab12cd3",
			"0007-" + strings.Repeat("a", 41), "00007", "-0007-ab12cd3", "0007-ab12cd3 x", "0007-ab12cd3;rm",
		} {
			rel := ahFakeRelease(t, id)
			for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", id}, {"--self-test"}} {
				out, code := run(withHost(), append([]string{"--release", rel}, mode...)...)
				if code != 2 || !strings.Contains(out, "must be a release id") {
					t.Errorf("%q %v: exit %d\n%s", id, mode, code, out)
				}
				if got := ahCalls(t, calls); got != nil {
					t.Errorf("%q %v: called %v", id, mode, got)
				}
			}
		}
		// Good ids of other shapes are accepted.
		for _, id := range []string{"0007-ab12cd3", "12345-0123456789abcdef0123456789abcdef01234567"} {
			if out, code := run(withHost(), "--release", ahFakeRelease(t, id), "--self-test"); code != 0 {
				t.Errorf("%q: exit %d\n%s", id, code, out)
			}
		}
		// The folder must be what its name says, and a real folder.
		rel := ahFakeRelease(t, ahTestID)
		if err := os.WriteFile(filepath.Join(rel, "MANIFEST"), []byte("id: 0008-ab12cd3\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, code := run(withHost(), "--release", rel, "--dry"); code != 2 || !strings.Contains(out, "does not say id") {
			t.Errorf("manifest id: exit %d\n%s", code, out)
		}
		link := filepath.Join(t.TempDir(), ahTestID)
		if err := os.Symlink(ahFakeRelease(t, ahTestID), link); err != nil {
			t.Fatal(err)
		}
		if out, code := run(withHost(), "--release", link, "--dry"); code != 2 || !strings.Contains(out, "not a link") {
			t.Errorf("linked folder: exit %d\n%s", code, out)
		}
		if out, code := run(withHost(), "--release", filepath.Join(t.TempDir(), ahTestID), "--dry"); code != 2 {
			t.Errorf("missing folder: exit %d\n%s", code, out)
		}
	})

	// The stub rsync only records its arguments. The real `rsync -n` to
	// USER@HOST:PATH starts ssh and a remote rsync by itself to read the
	// host's listing, so --dry does contact the host (read-only); this test
	// only shows that the driver runs no ssh command of its own, and so never
	// the switch. --self-test is the mode that starts nothing.
	t.Run("dry lists with rsync -n and runs no ssh command of its own", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		out, code := run(withHost(), "--release", rel, "--ah-release", stubRelease, "--dry")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := called("ssh"); got != nil {
			t.Fatalf("a dry run ran an ssh command of its own: %v", got)
		}
		if got := names(); !slices.Equal(got, []string{"ssh-add", "ah-release", "rsync"}) {
			t.Fatalf("calls: %v", got)
		}
		if got := called("ah-release")[0]; got != "ah-release [check] [--no-noaicheck] ["+rel+"]" {
			t.Errorf("ah-release: %s", got)
		}
		want := "rsync [-a] [-n] [--delete] [--itemize-changes] [-e] [ssh " + opts + "] [--] [" + rel + "/] [" + ahTestHost + ":incoming/" + ahTestID + "/]"
		if got := called("rsync")[0]; got != want {
			t.Errorf("rsync:\n got %s\nwant %s", got, want)
		}
		if !strings.Contains(out, "sudo /usr/local/sbin/ah-switch --from") || !strings.Contains(out, "the authority host") ||
			!strings.Contains(out, "dry run, nothing was copied and nothing was switched") {
			t.Errorf("the dry output lacks the ssh command or the host's name for it:\n%s", out)
		}
		// After the checks, the reminder: the use must have popped a
		// confirmation on the laptop, and without one the deploy stops.
		done := strings.Index(out, "dry run, nothing was copied and nothing was switched")
		reminder := strings.Index(out, "reminder: this dry run used the deploy key once")
		if reminder < done {
			t.Errorf("the dry output lacks the confirmation reminder after the checks:\n%s", out)
		}
		for _, want := range []string{
			"must have popped a confirmation on the laptop",
			"If none popped, the key is not loaded with ssh-add -c: stop here, do not run --go",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the dry output does not say %q:\n%s", want, out)
			}
		}
		if again, code := run(withHost(), "--release", rel, "--ah-release", stubRelease); code != 0 || again != out {
			t.Errorf("--dry is not the default: exit %d\n%s", code, again)
		}
	})

	t.Run("go requires a matching confirm", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, confirm := range [][]string{nil, {"--confirm", ""}, {"--confirm", "0008-ab12cd3"}, {"--confirm", "0007-ab12cd"}, {"--confirm", ahTestID + " "}} {
			args := append([]string{"--release", rel, "--ah-release", stubRelease, "--go"}, confirm...)
			out, code := run(withHost(), args...)
			if code != 2 || !strings.Contains(out, "--confirm") {
				t.Errorf("%v: exit %d\n%s", confirm, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("%v: something was called before the confirm: %v", confirm, got)
			}
		}

		out, code := run(withHost(), "--release", rel, "--ah-release", stubRelease, "--go", "--confirm", ahTestID)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := names(); !slices.Equal(got, []string{"ssh-add", "ah-release", "rsync", "ssh"}) {
			t.Fatalf("calls: %v", got)
		}
		if got := called("rsync")[0]; strings.Contains(got, "[-n]") || !strings.Contains(got, "[--delete] [--itemize-changes] [-e] [ssh "+opts+"]") {
			t.Errorf("rsync: %s", got)
		}
		wantSSH := "ssh " + args + " [--] [" + ahTestHost + "] [sudo /usr/local/sbin/ah-switch --from \"$HOME/incoming/" + ahTestID + "\" " + ahTestID + "]"
		if got := called("ssh")[0]; got != wantSSH {
			t.Errorf("ssh:\n got %s\nwant %s", got, wantSSH)
		}
		if !strings.Contains(out, "switched") {
			t.Errorf("the go output lacks the verdict:\n%s", out)
		}
	})

	t.Run("a failed step stops the later ones", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		args := []string{"--release", rel, "--ah-release", stubRelease, "--go", "--confirm", ahTestID}
		for _, c := range []struct {
			fail string
			want []string
		}{
			{"ah-release", []string{"ssh-add", "ah-release"}},
			{"rsync", []string{"ssh-add", "ah-release", "rsync"}},
			{"ssh", []string{"ssh-add", "ah-release", "rsync", "ssh"}},
		} {
			out, code := run(withHost("STUB_FAIL="+c.fail), args...)
			if code != 1 || strings.Contains(out, "switched;") {
				t.Errorf("%s: exit %d\n%s", c.fail, code, out)
			}
			if got := names(); !slices.Equal(got, c.want) {
				t.Errorf("%s: calls %v, want %v", c.fail, got, c.want)
			}
		}
		// A failing dry rsync stops the dry run too.
		if out, code := run(withHost("STUB_FAIL=rsync"), "--release", rel, "--ah-release", stubRelease, "--dry"); code != 1 {
			t.Errorf("dry rsync failure: exit %d\n%s", code, out)
		}
	})

	t.Run("skip-check and the release tool", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		out, code := run(withHost(), "--release", rel, "--skip-check", "--dry")
		if code != 0 || !strings.Contains(out, "warning: --skip-check") {
			t.Errorf("skip-check: exit %d\n%s", code, out)
		}
		if got := names(); !slices.Equal(got, []string{"ssh-add", "rsync"}) {
			t.Errorf("skip-check calls: %v", got)
		}
		// Without --ah-release the tool comes from PATH: found there, it is run.
		if out, code := run(withHost(), "--release", rel, "--dry"); code != 0 {
			t.Errorf("ah-release in PATH: exit %d\n%s", code, out)
		}
		if got := names(); !slices.Equal(got, []string{"ssh-add", "ah-release", "rsync"}) {
			t.Errorf("ah-release in PATH: calls %v", got)
		}
		// With none there, or a missing file named, the driver refuses.
		noTool := []string{"PATH=/usr/bin:/bin", "HOME=" + workDir, "AUTHORITY_HOST_SSH=" + ahTestHost, "AUTHORITY_HOST_KNOWN_HOSTS=" + knownHosts}
		if out, code := run(noTool, "--release", rel, "--dry"); code != 2 || !strings.Contains(out, "ah-release is not in PATH") {
			t.Errorf("no ah-release: exit %d\n%s", code, out)
		}
		if got := ahCalls(t, calls); got != nil {
			t.Errorf("no ah-release: called %v", got)
		}
		if out, code := run(withHost(), "--release", rel, "--ah-release", filepath.Join(workDir, "missing"), "--dry"); code != 2 {
			t.Errorf("missing --ah-release: exit %d\n%s", code, out)
		}
	})

	t.Run("self-test computes without running anything", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		out, code := run(env(), "--release", rel, "--incoming-base", "/srv/incoming", "--self-test")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := ahCalls(t, calls); got != nil {
			t.Fatalf("self-test called %v", got)
		}
		for _, want := range []string{
			"step 1: ah-release check --no-noaicheck " + rel,
			"rsync -a -n --delete --itemize-changes -e 'ssh " + stOpts + "' -- " + rel + "/ <the authority host>:/srv/incoming/" + ahTestID + "/",
			"step 3: ssh " + stOpts + " -- <the authority host> ",
			"/usr/local/sbin/ah-switch --from /srv/incoming/" + ahTestID + " " + ahTestID,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the self-test output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("incoming base", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, bad := range []string{
			"relative/path", "", "/", "/opt/authority-host", "/opt/authority-host/releases", "/opt/authority-host/incoming",
			"/a/../b", "/a/./b", "/a//b", "/a b", "/a;b", "/a/", "~", "~/", "~/../x", "~user/x", "/a$HOME", "/a'b",
		} {
			out, code := run(withHost(), "--release", rel, "--ah-release", stubRelease, "--incoming-base", bad, "--dry")
			if code != 2 || !strings.Contains(out, "--incoming-base must be") {
				t.Errorf("%q: exit %d\n%s", bad, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("%q: called %v", bad, got)
			}
		}
		out, code := run(withHost(), "--release", rel, "--ah-release", stubRelease, "--incoming-base", "/srv/in-1/x_y", "--dry")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := called("rsync")[0]; !strings.HasSuffix(got, "["+ahTestHost+":/srv/in-1/x_y/"+ahTestID+"/]") {
			t.Errorf("rsync: %s", got)
		}
	})

	t.Run("check never runs the no-AI check on the development host", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}} {
			out, code := run(withHost(), append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...)
			if code != 0 {
				t.Fatalf("%v: exit %d\n%s", mode, code, out)
			}
			if got := called("ah-release"); len(got) != 1 || got[0] != "ah-release [check] [--no-noaicheck] ["+rel+"]" {
				t.Errorf("%v: ah-release calls %v", mode, got)
			}
			if strings.Contains(out, "ah-release check "+rel) {
				t.Errorf("%v: the plan shows a check without --no-noaicheck:\n%s", mode, out)
			}
		}
	})

	t.Run("no step executes a file from the incoming folder", func(t *testing.T) {
		// The incoming folder belongs to the deploying user, so a program in
		// it must never be run as root before the switch has verified the
		// copy: the only command sent to the host is the installed switch.
		// The switch itself runs the no-AI check, on the verified copy.
		rel := ahFakeRelease(t, ahTestID)
		wantSwitch := "sudo /usr/local/sbin/ah-switch --from \"$HOME/incoming/" + ahTestID + "\" " + ahTestID
		for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}, {"--self-test"}} {
			out, code := run(withHost(), append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...)
			if code != 0 {
				t.Fatalf("%v: exit %d\n%s", mode, code, out)
			}
			if strings.Contains(out, "ah-noaicheck") || strings.Contains(out, "remote no-AI check") {
				t.Errorf("%v: the plan runs a program of the incoming folder:\n%s", mode, out)
			}
			for _, line := range called("ssh") {
				if want := "ssh " + args + " [--] [" + ahTestHost + "] [" + wantSwitch + "]"; line != want {
					t.Errorf("%v: an ssh call other than the switch:\n got %s\nwant %s", mode, line, want)
				}
			}
		}
		// --go is exactly the copy and then the switch.
		if _, code := run(withHost(), "--release", rel, "--ah-release", stubRelease, "--go", "--confirm", ahTestID); code != 0 {
			t.Fatalf("go: exit %d", code)
		}
		if got := names(); !slices.Equal(got, []string{"ssh-add", "ah-release", "rsync", "ssh"}) {
			t.Errorf("go calls: %v", got)
		}
		// The removed flag is refused, before anything runs.
		out, code := run(withHost(), "--release", rel, "--ah-release", stubRelease, "--go", "--confirm", ahTestID, "--remote-check")
		if code != 2 || !strings.Contains(out, "usage:") {
			t.Errorf("--remote-check: exit %d\n%s", code, out)
		}
		if got := ahCalls(t, calls); got != nil {
			t.Errorf("--remote-check: something was called: %v", got)
		}
		// The self-test of an absolute base shows the switch alone, as step 3.
		out, code = run(env(), "--release", rel, "--incoming-base", "/srv/incoming", "--self-test")
		if code != 0 {
			t.Fatalf("self-test: exit %d\n%s", code, out)
		}
		want := "step 3: ssh " + stOpts + " -- <the authority host> 'sudo /usr/local/sbin/ah-switch --from /srv/incoming/" + ahTestID + " " + ahTestID + "'"
		if !strings.Contains(out, want) || strings.Contains(out, "step 4") {
			t.Errorf("the self-test output lacks %q:\n%s", want, out)
		}
	})

	t.Run("logs in with the agent's key only", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		// --self-test prints the exact options, without an agent and
		// without running anything, and every command it shows has them.
		out, code := run(env(), "--release", rel, "--self-test")
		if code != 0 {
			t.Fatalf("self-test: exit %d\n%s", code, out)
		}
		if got := ahCalls(t, calls); got != nil {
			t.Fatalf("self-test called %v", got)
		}
		if !strings.Contains(out, "ssh options: "+stOpts+"\n") {
			t.Errorf("the self-test output lacks the exact ssh options:\n%s", out)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "step 2: ") || strings.HasPrefix(line, "step 3: ") {
				for _, opt := range []string{"-o BatchMode=yes", "-o IdentityFile=none", "-o PasswordAuthentication=no", "-o KbdInteractiveAuthentication=no"} {
					if !strings.Contains(line, opt) {
						t.Errorf("%q lacks %s", line, opt)
					}
				}
			}
		}

		// Without SSH_AUTH_SOCK, or with an empty one, every other mode
		// refuses before it runs anything, ssh-add included.
		for _, sock := range [][]string{nil, {"SSH_AUTH_SOCK="}} {
			for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}, {}} {
				noAgent := env(append([]string{"AUTHORITY_HOST_SSH=" + ahTestHost, "AUTHORITY_HOST_KNOWN_HOSTS=" + knownHosts}, sock...)...)
				out, code := run(noAgent, append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...)
				if code != 2 || !strings.Contains(out, "SSH_AUTH_SOCK is not set") || !strings.Contains(out, "never a key file") {
					t.Errorf("%v %v: exit %d\n%s", sock, mode, code, out)
				}
				if got := ahCalls(t, calls); got != nil {
					t.Errorf("%v %v: something was called: %v", sock, mode, got)
				}
			}
		}

		// An agent with no key, or one that cannot be reached: refused
		// after ssh-add -l alone, which uses no key.
		for _, c := range []struct{ rc, want string }{{"1", "holds no key"}, {"2", "cannot reach the agent"}} {
			for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}} {
				out, code := run(withHost("STUB_AGENT_RC="+c.rc), append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...)
				if code != 2 || !strings.Contains(out, c.want) {
					t.Errorf("ssh-add exit %s %v: exit %d\n%s", c.rc, mode, code, out)
				}
				if got := ahCalls(t, calls); !slices.Equal(got, []string{"ssh-add [-l]"}) {
					t.Errorf("ssh-add exit %s %v: calls %v", c.rc, mode, got)
				}
			}
		}

		// With a key in the agent, every ssh the driver runs, and the ssh of
		// every rsync, carries the options, and nothing names a key file.
		for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}} {
			if out, code := run(withHost(), append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...); code != 0 {
				t.Fatalf("%v: exit %d\n%s", mode, code, out)
			}
			for _, line := range ahCalls(t, calls) {
				switch {
				case strings.HasPrefix(line, "ssh "):
					if !strings.HasPrefix(line, "ssh "+args+" [--] ") {
						t.Errorf("%v: ssh without the options: %s", mode, line)
					}
				case strings.HasPrefix(line, "rsync "):
					if !strings.Contains(line, "[-e] [ssh "+opts+"]") {
						t.Errorf("%v: rsync without the options: %s", mode, line)
					}
				}
				if strings.Contains(line, "[-i]") || strings.Contains(line, "-i ") {
					t.Errorf("%v: a key file is named: %s", mode, line)
				}
			}
		}
	})

	t.Run("needs the owner's known-hosts file", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		noKH := env("AUTHORITY_HOST_SSH="+ahTestHost, "SSH_AUTH_SOCK="+filepath.Join(workDir, "agent.sock"))
		for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}, {}} {
			out, code := run(noKH, append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...)
			if code != 2 || !strings.Contains(out, "AUTHORITY_HOST_KNOWN_HOSTS is not set") {
				t.Errorf("%v: exit %d\n%s", mode, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("%v: something was called: %v", mode, got)
			}
		}
		link := filepath.Join(workDir, "kh-link")
		if err := os.Symlink(knownHosts, link); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct{ value, want string }{
			{"known_hosts", "must be an absolute path"},
			{"/a b", "must be an absolute path"},
			{"/a/../b", "must be an absolute path"},
			{"/a;b", "must be an absolute path"},
			{"/a/", "must be an absolute path"},
			{filepath.Join(workDir, "missing"), "must name a regular file (not a link)"},
			{workDir, "must name a regular file (not a link)"},
			{link, "must name a regular file (not a link)"},
		} {
			out, code := run(env("AUTHORITY_HOST_SSH="+ahTestHost, "AUTHORITY_HOST_KNOWN_HOSTS="+c.value, "SSH_AUTH_SOCK=x"), "--release", rel, "--ah-release", stubRelease, "--dry")
			if code != 2 || !strings.Contains(out, "AUTHORITY_HOST_KNOWN_HOSTS "+c.want) {
				t.Errorf("%q: exit %d\n%s", c.value, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("%q: called %v", c.value, got)
			}
		}
		// --self-test needs none, and shows the owner's when it is set.
		if out, code := run(env(), "--release", rel, "--self-test"); code != 0 || !strings.Contains(out, "-o UserKnownHostsFile="+ahSelfTestKnownHosts+"\n") {
			t.Errorf("self-test: exit %d\n%s", code, out)
		}
		if out, code := run(env("AUTHORITY_HOST_KNOWN_HOSTS="+knownHosts), "--release", rel, "--self-test"); code != 0 || !strings.Contains(out, "ssh options: "+opts+"\n") {
			t.Errorf("self-test with the file: exit %d\n%s", code, out)
		}
	})

	t.Run("an alias does not work, a port does", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, alias := range []string{"authority", "host.example.invalid"} {
			out, code := run(env("AUTHORITY_HOST_SSH="+alias), "--release", rel, "--dry")
			if code != 2 || !strings.Contains(out, "an alias does not work") {
				t.Errorf("%q: exit %d\n%s", alias, code, out)
			}
		}
		for _, bad := range []string{"0", "65536", "22;x", "-1", "022", "port"} {
			out, code := run(withHost("AUTHORITY_HOST_PORT="+bad), "--release", rel, "--ah-release", stubRelease, "--dry")
			if code != 2 || !strings.Contains(out, "AUTHORITY_HOST_PORT must be a port number") {
				t.Errorf("port %q: exit %d\n%s", bad, code, out)
			}
			if got := ahCalls(t, calls); got != nil {
				t.Errorf("port %q: called %v", bad, got)
			}
		}
		if out, code := run(withHost("AUTHORITY_HOST_PORT=2222"), "--release", rel, "--ah-release", stubRelease, "--go", "--confirm", ahTestID); code != 0 {
			t.Fatalf("port: exit %d\n%s", code, out)
		}
		if got := called("ssh")[0]; !strings.HasPrefix(got, "ssh "+ahArgs(opts+" -o Port=2222")+" [--] ") {
			t.Errorf("port: %s", got)
		}
		if got := called("rsync")[0]; !strings.Contains(got, "[-e] [ssh "+opts+" -o Port=2222]") {
			t.Errorf("port: %s", got)
		}
	})

	// The options as ssh reads them, the first value of each winning: every
	// connection, the ssh of rsync too, has exactly the effective options of
	// ahWantEffective, each given once, and reads no configuration file.
	t.Run("the effective options of every connection", func(t *testing.T) {
		rel := ahFakeRelease(t, ahTestID)
		for _, c := range []struct {
			extra []string
			port  string
		}{{nil, ""}, {[]string{"AUTHORITY_HOST_PORT=2200"}, "2200"}} {
			want := ahWantEffective(knownHosts)
			if c.port != "" {
				want["port"] = c.port
			}
			for _, mode := range [][]string{{"--dry"}, {"--go", "--confirm", ahTestID}} {
				if out, code := run(withHost(c.extra...), append([]string{"--release", rel, "--ah-release", stubRelease}, mode...)...); code != 0 {
					t.Fatalf("%v: exit %d\n%s", mode, code, out)
				}
				n := 0
				for _, line := range ahCalls(t, calls) {
					var words []string
					switch {
					case strings.HasPrefix(line, "ssh "):
						before, _, ok := strings.Cut(strings.TrimPrefix(line, "ssh "), " [--] ")
						if !ok {
							t.Fatalf("a connection without --: %s", line)
						}
						words = strings.Fields(strings.NewReplacer("[", "", "]", "").Replace(before))
					case strings.HasPrefix(line, "rsync "):
						i := strings.Index(line, "[-e] [ssh ")
						if i < 0 {
							t.Fatalf("rsync without its -e: %s", line)
						}
						rest := line[i+len("[-e] [ssh "):]
						words = strings.Fields(rest[:strings.Index(rest, "]")])
					default:
						continue
					}
					n++
					if len(words) < 2 || words[0] != "-F" || words[1] != "/dev/null" {
						t.Errorf("%v: the connection does not start with -F /dev/null: %s", mode, line)
					}
					got, twice := ahEffective(t, words)
					if len(twice) != 0 {
						t.Errorf("%v: options given twice %q: %s", mode, twice, line)
					}
					for k, v := range want {
						if got[k] != v {
							t.Errorf("%v: %s is %q, want %q: %s", mode, k, got[k], v, line)
						}
					}
					for k := range got {
						if _, ok := want[k]; !ok {
							t.Errorf("%v: an option the driver should not set: %s=%s", mode, k, got[k])
						}
					}
				}
				if (mode[0] == "--dry" && n != 1) || (mode[0] == "--go" && n != 2) {
					t.Errorf("%v: %d connections checked", mode, n)
				}
			}
		}
	})

	// What the ssh client itself makes of the options: its -G prints the
	// effective configuration and connects to nothing. A hostile ~/.ssh/config
	// of the development host, which a control run that selects it shows to
	// take effect, changes none of it.
	t.Run("the client's own view with a hostile config", func(t *testing.T) {
		client, err := exec.LookPath("ssh")
		if err != nil {
			t.Skip("no ssh client is installed")
		}
		rel := ahFakeRelease(t, ahTestID)
		out, code := run(env("AUTHORITY_HOST_KNOWN_HOSTS="+knownHosts), "--release", rel, "--self-test")
		if code != 0 {
			t.Fatalf("self-test: exit %d\n%s", code, out)
		}
		var words []string
		for _, line := range strings.Split(out, "\n") {
			if o, ok := strings.CutPrefix(line, "ssh options: "); ok {
				words = strings.Fields(o)
			}
		}
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
			t.Fatal(err)
		}
		hostile := "Host *\n  IdentityFile ~/.ssh/evil-key\n  IdentityAgent /run/evil-agent.sock\n  ProxyJump evil@jump.invalid\n" +
			"  ControlMaster auto\n  ControlPath ~/.ssh/evil-%r@%h\n  ForwardAgent yes\n  User evil\n  Port 2222\n  PasswordAuthentication yes\n" +
			"  StrictHostKeyChecking no\n  UserKnownHostsFile ~/.ssh/evil_known_hosts\n  PKCS11Provider /usr/lib/evil.so\n"
		hostileFile := filepath.Join(home, ".ssh", "config")
		if err := os.WriteFile(hostileFile, []byte(hostile), 0o600); err != nil {
			t.Fatal(err)
		}
		clientEnv := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SSH_AUTH_SOCK=" + filepath.Join(workDir, "agent.sock")}
		view := func(args ...string) (map[string][]string, string) {
			t.Helper()
			cmd := exec.Command(client, append(args, "-G", ahTestHost)...)
			cmd.Env = clientEnv
			data, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("-G: %v\n%s", err, data)
			}
			got := map[string][]string{}
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				k, v, _ := strings.Cut(line, " ")
				got[k] = append(got[k], v)
			}
			return got, string(data)
		}
		// The positive control: a configuration-only run that selects the
		// hostile file explicitly shows its distinctive values, so the file
		// is one the client reads and their absence below is the driver's
		// doing. (OpenSSH finds ~/.ssh/config from the account database, not
		// from HOME, so only -F proves the file would take effect.)
		ctl, ctlData := view("-F", hostileFile)
		for k, v := range map[string]string{"port": "2222", "proxyjump": "evil@jump.invalid", "forwardagent": "yes", "passwordauthentication": "yes", "stricthostkeychecking": "false"} {
			if !slices.Equal(ctl[k], []string{v}) {
				t.Errorf("the control: -G -F with the hostile file says %s %q, want %q:\n%s", k, ctl[k], v, ctlData)
			}
		}
		// The driver's isolated option vector, with the same file in place.
		got, data := view(words...)
		for k, v := range map[string]string{
			"user": "tester", "port": "22", "batchmode": "yes", "identityfile": "none", "identitiesonly": "no",
			"identityagent": "SSH_AUTH_SOCK", "preferredauthentications": "publickey", "passwordauthentication": "no",
			"kbdinteractiveauthentication": "no", "gssapiauthentication": "no", "hostbasedauthentication": "no",
			"controlmaster": "false", "forwardagent": "no", "stricthostkeychecking": "true",
			"globalknownhostsfile": "/dev/null", "userknownhostsfile": knownHosts,
		} {
			if !slices.Equal(got[k], []string{v}) {
				t.Errorf("-G says %s %q, want %q", k, got[k], v)
			}
		}
		for _, k := range []string{"proxyjump", "proxycommand", "controlpath", "pkcs11provider"} {
			for _, v := range got[k] {
				if v != "none" {
					t.Errorf("-G says %s %s", k, v)
				}
			}
		}
		if strings.Contains(data, "evil") || strings.Contains(data, "2222") {
			t.Errorf("the hostile config reached the connection:\n%s", data)
		}
	})

	t.Run("a hostile release path is one argument", func(t *testing.T) {
		rel := filepath.Join(t.TempDir(), "a dir; touch pwned '$(x)'")
		release := filepath.Join(rel, ahTestID)
		if err := os.MkdirAll(release, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(release, "MANIFEST"), []byte("id: "+ahTestID+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, code := run(withHost(), "--release", release, "--ah-release", stubRelease, "--dry")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := called("ah-release")[0]; got != "ah-release [check] [--no-noaicheck] ["+release+"]" {
			t.Errorf("ah-release: %s", got)
		}
		if _, err := os.Stat(filepath.Join(workDir, "pwned")); err == nil {
			t.Error("the path was run as a command")
		}
	})
}

// testAuthorityHostDeployHelp checks that the driver's own help text is as
// honest as the manual about what --dry and --self-test start.
func testAuthorityHostDeployHelp(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ahDeployScript))
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(strings.ReplaceAll(string(data), "\n#", "\n")), " ")
	for _, want := range []string{
		"contacts the host, read-only (ssh and rsync -n)",
		"starts nothing",
		"The remote rsync reads the destination; no files are copied and the switch is not run.",
		"The key is the agent's, never a key file.",
		"-o IdentityFile=none", "-o PasswordAuthentication=no", "-o KbdInteractiveAuthentication=no",
		"Except for --self-test the script refuses, before it runs anything else, when SSH_AUTH_SOCK is unset or empty",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("deploy.sh's help does not say %q", want)
		}
	}
	if strings.Contains(flat, "runs no command there") {
		t.Error("deploy.sh's help says --dry runs no command on the host, right after the remote rsync it starts")
	}
}

// ahFlat joins the lines of a Markdown text into one and drops the code marks.
func ahFlat(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ")
}

// testAuthorityHostDeployDoc checks the manual: its links resolve and it names
// the steps, the scripts' flags and the owner-only items.
func testAuthorityHostDeployDoc(t *testing.T) {
	t.Run("help", testAuthorityHostDeployHelp)
	path := filepath.Join(root(t), "deploy/authority-host/DEPLOY.md")
	if err := checkDoc(root(t), path); err != nil {
		t.Error(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CGO_ENABLED=0", "ah-release build", "host-bootstrap.sh --dry", "host-bootstrap.sh --apply",
		"--switch-sha256", "--link-caddy", "sudo ah-fetch ID", "ah-fetch --local DIR ID",
		"ah-switch status", "/healthz", "--rollback-to previous", "Owner-only items", "signers file",
		"When a step fails",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("DEPLOY.md does not mention %q", want)
		}
	}
	// Nothing of the push deploy is left: no deploying account, no forwarded
	// agent, no deploy driver's variables, no sudo rule for the switch.
	for _, gone := range []string{
		"DEPLOYUSER", "ssh-add -c -t 30m -h", "AUTHORITY_HOST_SSH", "AUTHORITY_HOST_KNOWN_HOSTS",
		"AUTHORITY_HOST_PORT", "--confirm", "--incoming-base", "rsync -n", "The deploy key",
		// The fetch has no account: no ah-pull, no drop to it by setpriv inside
		// unshare, no cron or at deny files, and never runuser.
		"ah-pull", "ahdrop", "setpriv", "unshare", "cron.deny", "at.deny", "runuser",
	} {
		if strings.Contains(string(data), gone) {
			t.Errorf("DEPLOY.md still mentions %q", gone)
		}
	}
	// No agent is forwarded: the word appears only as the option that turns it
	// off (the hand pull's sftp line carries it, as the helper's own option line
	// does), and the manual never gives an ssh-add command.
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Count(line, "ForwardAgent") != strings.Count(line, "-o ForwardAgent=no") {
			t.Errorf("DEPLOY.md mentions ForwardAgent as something but =no: %.80s", line)
		}
		if strings.Contains(line, "ssh-add") {
			t.Errorf("DEPLOY.md gives an ssh-add command: %.80s", line)
		}
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "NOPASSWD: /usr/local/sbin/ah-switch") {
			t.Errorf("DEPLOY.md gives a sudo rule for the switch: %s", line)
		}
	}
	// "Who may switch": no account but the owner's has a rule, and the
	// owner-only verbs stay with the owner's own root session. Wrapped text is
	// compared as one line, without code marks.
	flat := ahFlat(string(data))
	// The baseline's default-deny warning is for a missing active base chain
	// of type filter with policy drop, and only the first rule of a chain is
	// read.
	for _, want := range []string{
		"no active base chain of type filter with policy drop",
		"It reads only the first rule of such a chain: a first rule that is an unconditional accept makes the chain not count, while later accepts and jumps are not read",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	for _, want := range []string{
		"The fetch unit needs systemd 256 or newer (systemctl --version): the helper refuses an older one before it starts anything, and so does the hand pull.",
		"the hand pull uses the same two, and also findmnt and awk, which the helper does not need",
		"There is no deploying account and no NOPASSWD rule for the switch",
		"inhibit-clear, ack and recover run only from the owner's own root session",
		"NOPASSWD: ALL",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	// The package allowlist is empty on purpose (the owner's ruling): the
	// manual never has the baseline fill it, and an unlisted package is a note.
	for _, want := range []string{
		"The package allowlist, share/packages.allow, is empty on purpose and stays empty: it is not filled from the baseline, and an installed package it does not name is only a note, never a hit",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
	if strings.Contains(flat, "pacman -Qq") || strings.Contains(flat, "collect four files") {
		t.Error("DEPLOY.md still has the baseline fill the package allowlist")
	}
	// The first deploy: the shipped release restarts caddy in the switch and
	// needs /healthz from it, so the Caddyfile link comes before the first
	// switch (step 3, not after step 4), and the reported outcome is
	// acknowledged from the owner's session before a later different switch
	// or rollback, which the switch refuses while an outcome is owed.
	section := func(from, to string) string {
		i := strings.Index(flat, from)
		j := strings.Index(flat, to)
		if i < 0 || j < i {
			t.Fatalf("DEPLOY.md lacks the sections %q to %q in order", from, to)
		}
		return flat[i:j]
	}
	if !strings.Contains(section("### 3.", "### 4."), "Link the Caddyfile before the first switch") {
		t.Error("DEPLOY.md step 3 does not put the Caddyfile link before the first switch")
	}
	if strings.Contains(flat, "Do not use it before the first switch") || strings.Contains(flat, "link it now") {
		t.Error("DEPLOY.md still has the Caddyfile linked after the first switch")
	}
	if !strings.Contains(section("### 5.", "### 6."), "ah-switch ack --txn TXN --asked") {
		t.Error("DEPLOY.md step 5 does not acknowledge the outcome from the owner's session")
	}
	if !strings.Contains(flat, "copies the --txn value from ah-switch status after reading the outcome, never from a script") {
		t.Error("DEPLOY.md does not say that the owner copies the ack's --txn from status, never from a script")
	}
	rollback := section("### 6.", "## Owner-only items")
	if ack, back := strings.Index(rollback, "ah-switch ack --txn TXN --asked"), strings.Index(rollback, "--rollback-to previous"); ack < 0 || back < 0 || ack > back {
		t.Error("DEPLOY.md step 6 does not acknowledge the outcome before the rollback")
	}
	t.Run("bootstrap copies are root's own", func(t *testing.T) { testAuthorityHostRootCopies(t, section) })
	t.Run("pull", func(t *testing.T) { testAuthorityHostPull(t, string(data), section) })
	t.Run("first deploy", func(t *testing.T) { testAuthorityHostFirstDeploy(t, string(data), section) })
	readme, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ahFlat(string(readme)), "inhibit-clear, ack and recover run only from the owner's own root session") {
		t.Error("README.md does not say that inhibit-clear, ack and recover are the owner's own")
	}
	if strings.Contains(ahFlat(string(readme)), "Run the request once more to do it again") {
		t.Error("README.md still says a retry does the request again, though it only reports the owed outcome until the owner's ack")
	}
	if !strings.Contains(ahFlat(string(readme)), "until then a retry only reports") {
		t.Error("README.md does not say that a retry only reports the owed outcome until the ack")
	}
	// The README puts a release on the host by pull, never by a push to a
	// deploying account, and keeps the package allowlist empty.
	rf := ahFlat(string(readme))
	for _, want := range []string{
		"A release is pulled, never pushed.",
		"The owner runs sudo ah-fetch <id> in his own session on the host.",
		"There is no deploying account and no sudo rule for it",
		"share/packages.allow ships empty and stays so: it is not a policy the check needs filled.",
		"packages.allow: empty on purpose, and never filled from a baseline: the owner's rule is that the authority host has no package allowlist, so an unlisted package is a note, and forbidden-packages.list is the package control. An empty list never makes a check fail, --require-policy included.",
		"An empty packages.allow is the rule: it is only NOTE packages not enforced, in every phase and also with --require-policy.",
		"(an empty packages.allow is not one: it stays empty by rule)",
		"An empty packages.allow is a NOTE in every case and does not make the run incomplete.",
		"An empty packages.allow is not an unenforced policy.",
		"--packages is optional: the package allowlist is empty by rule",
		"**Packages.** Not collected: the list stays empty.",
		"The allowlist packages.allow stays empty by rule, so the check prints NOTE packages not enforced and any other package is only that note.",
		"The prevention is that nobody logs in and the egress filter; the package allowlist is empty by rule and is no control.",
		"What remains for it is forbidden-packages.list (a package that installs it) and the egress filter.",
		"an access control list or a capability that lets another user write them is not seen",
	} {
		if !strings.Contains(rf, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	// No statement says that the package allowlist is a control, is filled from
	// the baseline, or that an empty one is a hit.
	for _, gone := range []string{
		"the package allowlist cover", "left to the package allowlist", "with --require-policy any of the three empty is a hit",
		"an empty packages.allow is a hit", "units.allow, packages.allow or ports.allow", "from the four files", "with the four files replaced",
		"/home/DEPLOYUSER", "incoming folder with the bootstrap files",
		// The location rule is withdrawn: a deferred source and a root-only place
		// are findings like any other incomplete result.
		"stops a boot's decisions only when a non-root actor could have caused it",
		"a place whose every file and folder is owned by root",
		"which a non-root actor could have caused", "the line NOTE deferred-source <file>, which is not a hit",
		"as an unprivileged account that has no terminal", "The helper, its account, its checks",
	} {
		if strings.Contains(rf, gone) {
			t.Errorf("README.md still says %q", gone)
		}
	}
	// The no-AI check's exit statuses and the boot rule: only an AI finding
	// stops decisions at boot, and the other hits are owed.
	for _, want := range []string{
		"Exit status: 0 clean; 1 a hit that is a finding; 3 hits, and none of them a finding (notices and notes only",
		"A switch, a rollback, ah-switch boot and ah-release check fail on 1; a status of 3 is a notice: they pass it, and boot owes it",
		"#### Boot requalification",
		"Only a real AI finding stops decisions at boot.",
		"incomplete: true",
		"There is no seat notice path in the switch today",
		"a no-AI check that exits with a finding or with any status but 0 and 3",
		"Exit status 3 (notices and notes only) passes, and the step line says passed (phase pre) with notices",
		"the run says RUN incomplete, and exits 1: that hit is a finding unless the owner waived it (then NOTICE, RUN incomplete, and exit 3 when nothing else is a finding)",
		"Every hit is a finding, and the exit status is 1, unless it is",
		"Where a file lies decides nothing.",
		"The order is part of the check. The direct AI tests run first, each to completion and on a budget of its own, before any open-ended walk",
		"The test for a binary is a lookup: in each of those folders the check asks for each name by name and never lists the folder",
		"it adds HIT incomplete budget LIMIT (a finding that no waiver covers) to the hits, and the report still lists what the direct tests found.",
		"also when its no-AI check reported only notices, which are owed",
		"needs systemd 256 or newer and checks its own sandbox before it starts the transfer",
		"a no-AI check at boot that reported only notices included (its result is owed, see \"Boot requalification\")",
		"also records the outcome as it was decided, owes it with incomplete: true, and lets decisions run",
		// The owner's waiver of an incomplete result: its file, its line, its modes,
		// and what can never be waived.
		"### Waiving an incomplete result",
		"The owner can waive an incomplete result that is about **one file**, in /etc/authority-host/noaicheck-waivers.",
		"The file and every folder above it must be owned by root and not writable by group or others, and no link",
		"REASON PATH SHA256",
		"REASON is the word of the hit that says why the check is not complete, and no other: unreadable for HIT unreadable /path ..., and for HIT incomplete NAME /path the NAME, one of path, env-syntax, env-source and release-syntax (not the word incomplete: a line names the reason, so a waiver for one reason covers no other reason for the same file; env-file, env-xdg and caddy-import are never waivable, see below);",
		"A line waives only the hit that logged read gave: the log keeps, with each read, the hit it gave (the reason and the detail), and a hit at the same path from anything else (a walk, a folder's open, the release tree's failure) is never waived and marks the path as conflicting, so that no line waives anything at it. A hit about a required file that is not there (env-file, caddy-import) has no file to hash and is never waivable.",
		"HIT incomplete caddy-import <path> | a file a Caddyfile of the candidate release imports (pre, post) that is not there (no waiver covers it: no file was read)",
		"a required file that is not there, an XDG_CONFIG_HOME the check could not use or an input that is not a regular file can never be waived",
		"A file that is not root's, or that lies in a folder that is not root's, is never waived.",
		"HIT incomplete env-xdg <file> | a startup file sets XDG_CONFIG_HOME to a value the check cannot use: one it cannot resolve, or one given by a file reached only by sourcing, after the sources were resolved (no waiver covers it: whether the folders below it were scanned depends on other files, not on the bytes of this one)",
		"is HIT incomplete env-xdg <file> for the file that gives it, which no waiver covers",
		"SHA256 is the 64 lower-case hexadecimal digits of the bytes of that file, the first field of sha256sum's output",
		"What a line pins is the bytes the check **itself read** from the file in the run",
		"A file that is **not owned by root**, or is writable by group or others, is never waived, and neither is one whose folders above it, from the root down, are not all plain folders (no link) owned by root and not writable by group or others (as the waiver file's own folders must be): whoever can write the file or one of its folders can change the file after the check.",
		"The hit stays a finding and the report says so in a NOTE waiver not applied, the file and the folders above it must be owned by root and not writable by group or others to be waived: PATH line.",
		"NOTE waiver not applied",
		"Waive such a file only when its owner (root) has read it and knows what the source resolves to.",
		"One bad line makes the whole file malformed, and nothing it names is waived.",
		"The owner writes a line **after he read the file himself**, as root, from a copy that nobody else can change (the hash and the reading are of the same bytes):",
		"d=$(mktemp -d /root/waive.XXXXXX)",
		"cp -p \"$f\" \"$d/copy\"",
		"less \"$d/copy\"",
		"sha=$(sha256sum \"$d/copy\" | cut -d' ' -f1)",
		"printf 'env-source %s %s\\n' \"$f\" \"$sha\" >> /etc/authority-host/noaicheck-waivers",
		"chmod 0644 /etc/authority-host/noaicheck-waivers",
		"rm -r \"$d\"",
		"The next check prints NOTICE incomplete env-source /etc/profile.d/x.sh in place of the HIT.",
		"HIT incomplete waivers untrusted, malformed or unreadable",
		"Never waivable, because no file pins them: the budget (entries, bytes, time, memory, nesting), a walk's depth, an import chain stopped at its depth bound (caddy-import-depth), a required file that is not there (env-file, caddy-import), an XDG_CONFIG_HOME the check could not use (env-xdg: whether the folders below it were scanned depends on other files, not on the bytes of the one that sets it), an input that is not a regular file, the process list, the package database, the firewall listing, a unit link, a policy of the release and the waiver file itself.",
		"HIT incomplete caddy-import-depth <file>",
		"A source in a function body in a startup file that the check cannot resolve is HIT incomplete env-source FILE too, no longer a NOTE deferred-source.",
		"An incomplete result is a finding wherever it is: only the owner's waiver, by file and sha256, accepts one",
		"decisions stay inhibited until the next boot qualifies current",
	} {
		if !strings.Contains(rf, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	// The boot unit comes by the pull, beside the other bootstrap files.
	i := strings.Index(rf, "#### Boot requalification")
	j := strings.Index(rf, "### The journal and recover")
	if i < 0 || j < i {
		t.Fatal("README.md lacks the section Boot requalification")
	}
	boot := rf[i:j]
	for _, want := range []string{
		"/srv/ah-releases/releases/bootstrap, beside the other bootstrap files",
		`cp -P "$IN/bootstrap/ah-switch-boot.service" /root/ah-bootstrap/`,
		"umount /run/ah-fetch-in",
	} {
		if !strings.Contains(boot, want) {
			t.Errorf("README.md, Boot requalification, does not say %q", want)
		}
	}
	for _, gone := range []string{"as the deploying user", "A sudo rule for the deploying user", "HOST:INCOMING"} {
		if strings.Contains(rf, gone) {
			t.Errorf("README.md still says %q", gone)
		}
	}
	for _, want := range []string{
		"ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub",
		"Host key verification failed.",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("DEPLOY.md does not say %q", want)
		}
	}
}

// testAuthorityHostPull checks the owner's procedure for the pull: the export
// folder on the AI host (a chrooted, read-only sftp account with no shell,
// reachable from the authority host's address only), the fetch account and
// the signing key on the authority host, the helper's steps, its fallback,
// the rules for pasting, the hand pull, the removal of the deploying account
// of an older host, and the failure rows. It names only placeholders.
func testAuthorityHostPull(t *testing.T, data string, section func(from, to string) string) {
	export := section("## The export folder on the AI host", "## The signing key and the fetch key on the authority host")
	for _, want := range []string{
		"useradd --system --home-dir /srv/ah-releases --shell /usr/sbin/nologin ah-releases",
		"passwd -l ah-releases",
		"install -d -m 0755 -o NAME -g NAME /srv/ah-releases/releases",
		"Match User ah-releases", "AuthenticationMethods publickey", "AuthorizedKeysFile /etc/ssh/ah-releases.keys",
		"ChrootDirectory /srv/ah-releases", "ForceCommand internal-sftp -R", "AllowTcpForwarding no",
		"AllowAgentForwarding no", "PermitTTY no", "PermitTunnel no",
		`restrict,from="AUTH-ADDR" ssh-ed25519 AAAA...PUBLIC-KEY ah-fetch`,
		"root's so that the AI host's everyday user, and an agent running as that user, cannot add a key",
		"Port 22 from the AI hosts to the authority host stays closed.",
		"Do not change the authority host's firewall for this",
		"SHA256SUMS.sig is never exported, and the helper refuses a release that arrives with one",
		"IPAddressDeny=any", "IPAddressAllow= the AI host's address",
		"outbound TCP from the authority host to AI-HOST-ADDR on the sshd port, and nothing else for the fetch",
		"The fetch has no standing user to name (its dynamic user has no fixed name), so the rule is by destination.",
		"ah-fetch --local DIR ID",
	} {
		if !strings.Contains(export, want) {
			t.Errorf("DEPLOY.md, The export folder, does not say %q", want)
		}
	}
	account := section("## The signing key and the fetch key on the authority host", "## Pull: ah-fetch ID")
	for _, want := range []string{
		// The key: where it lives, how it is made, what it signs for.
		"install -d -m 0700 -o root -g root /root/ataniq-signing",
		"ssh-keygen -t ed25519 -a 100 -C release-signer -f /root/ataniq-signing/owner_ed25519",
		"chmod 0400 /root/ataniq-signing/owner_ed25519",
		`release-signer namespaces="authority-host-release" ssh-ed25519 AAAA...NEW-PUBLIC-KEY release-signer`,
		"ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release /root/sign-test",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /root/sign-test.sig < /root/sign-test",
		`must say Good "authority-host-release" signature for release-signer`,
		"It is written nowhere, never on an AI host and never in a message to the lead",
		"the helper never reads, stores or passes it",
		"Re-pin the AI host's activation signers",
		`namespaces="ataniq.managed.activation.v1"`,
		"Sign the activation record again with the new key",
		"ah-fetch activation is not built yet",
		"Recommended: no copy anywhere. A loss is a rotation",
		"Remove the old line only when neither current nor previous needs it",
		// The rotation points the helper at the new key before the next pull
		// is signed, and the exposed-key case does so before its pull.
		"Point the helper's config at the new key file (SIGN_KEY of /etc/authority-host/fetch.conf), before the next pull",
		"repoint SIGN_KEY at the new key (step 3) before the pull",
		// A fresh host has no /etc/authority-host: it is made first.
		"A fresh host has no /etc/authority-host yet",
		"install -d -m 0755 -o root -g root /etc/authority-host",
		"A signed policy with an unsigned live release is a reboot hazard.",
		"do not reboot the host until a release signed by this key is live",
		"ends failed (decisions inhibited, stop list run), not rolled-back",
		"That key's line leaves only when previous does not need it",
		// The fetch key: no account, a root-only key, the unit's credentials.
		"The fetch has no account",
		"install -d -m 0755 -o root -g root /etc/authority-host/fetch",
		`ssh-keygen -t ed25519 -N "" -C ah-fetch -f /etc/authority-host/fetch/fetch-key`,
		"chmod 0600 /etc/authority-host/fetch/fetch-key",
		"install -m 0644 -o root -g root /dev/null /etc/authority-host/fetch/known_hosts",
		"they reach the unit by LoadCredential=, which reads them as root",
		"/etc/authority-host/fetch/fetch-key.pub",
		// The sandbox of the hand steps is the helper's own systemd-run line.
		"the same systemd-run line that sh ah-fetch --self-test prints as fetch:",
		"ahunit() { setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no --unit=ah-fetch-hand -p DynamicUser=yes -p KeyringMode=private -p PrivateTmp=disconnected -p PrivateIPC=yes -p PrivateDevices=yes -p 'InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages' -p ProtectSystem=strict -p ProtectHome=yes -p ReadWritePaths=/run/ah-fetch-in -p 'TemporaryFileSystem=/run:ro /var:ro' -p BindReadOnlyPaths=/run/systemd/userdb/io.systemd.DynamicUser -p BindPaths=/run/ah-fetch-in -p NoNewPrivileges=yes -p CapabilityBoundingSet= -p AmbientCapabilities= -p RestrictNamespaces=yes -p RestrictSUIDSGID=yes -p LockPersonality=yes -p MemoryDenyWriteExecute=yes -p RestrictRealtime=yes -p SystemCallFilter=@system-service -p 'SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register' -p SystemCallArchitectures=native -p SystemCallErrorNumber=EPERM -p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectKernelLogs=yes -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes -p ProtectProc=invisible -p ProcSubset=pid -p MemoryMax=1G -p TasksMax=32 -p LimitFSIZE=536870912 -p RuntimeMaxSec=600 -p TimeoutStopSec=10 -p IPAddressDeny=any -p IPAddressAllow=AI-HOST-ADDR -p 'RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX' -p LoadCredential=fetch-key:/etc/authority-host/fetch/fetch-key -p LoadCredential=known_hosts:/etc/authority-host/fetch/known_hosts -p 'ExecStartPre=+/usr/bin/chmod 0777 /run/ah-fetch-in/in' -p 'ExecStartPre=+/usr/bin/sh -c \"/usr/bin/id -u ah-fetch-hand >/var/lib/ah-fetch/hand.uid\"' -p 'ExecStartPre=/usr/bin/sh -c \"/usr/bin/grep -Eqx \\\"Seccomp:[[:space:]]+2\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)\\\" >&2; exit 1; }; /usr/bin/grep -Eqx \\\"NoNewPrivs:[[:space:]]+1\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit can gain privileges (NoNewPrivs is not 1)\\\" >&2; exit 1; }; /usr/bin/grep -Eqx \\\"CapBnd:[[:space:]]+0+\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has a capability bounding set (CapBnd is not zero)\\\" >&2; exit 1; }; /usr/bin/grep -Eqx \\\"CapEff:[[:space:]]+0+\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has an effective capability (CapEff is not zero)\\\" >&2; exit 1; }; [ ! -e /proc/1 ] || { echo \\\"ah-fetch probe: the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)\\\" >&2; exit 1; }; [ ! -e /proc/sys ] || { echo \\\"ah-fetch probe: the unit sees /proc/sys (ProcSubset=pid is not in force)\\\" >&2; exit 1; }; /usr/bin/id -un >/dev/null 2>&1 || { echo \\\"ah-fetch probe: the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)\\\" >&2; exit 1; }; /usr/bin/grep -Fxq 1073741824 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/memory.max || { echo \\\"ah-fetch probe: the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)\\\" >&2; exit 1; }; /usr/bin/grep -Fxq 32 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/pids.max || { echo \\\"ah-fetch probe: the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)\\\" >&2; exit 1; }; /usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 127.0.0.1 2>&1 </dev/null | /usr/bin/grep -Eqx \\\"ssh: connect to host 127.0.0.1 port 9: (Operation not permitted|Connection timed out)\\\" || { echo \\\"ah-fetch probe: a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)\\\" >&2; exit 1; }; \"' -p 'ExecStartPre=+/usr/bin/sh -c \"echo ok >/var/lib/ah-fetch/hand.probe.ok\"' -- \"$@\"; }",
		"ahsftp() { ahunit sh -c 'exec sftp -F /dev/null -b - -i \"$CREDENTIALS_DIRECTORY/fetch-key\" -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=\"$CREDENTIALS_DIRECTORY/known_hosts\" -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no \"$@\"' ah-fetch-sh \"$@\"; }",
		"ahin() { install -d -m 0755 -o root -g root /run/ah-fetch-in && mount -t tmpfs -o size=512m,nr_inodes=20100,nosuid,nodev,noexec,mode=0711 tmpfs /run/ah-fetch-in && install -d -m 0700 -o root -g root /run/ah-fetch-in/in /var/lib/ah-fetch; }",
		"ahafter() { systemctl stop ah-fetch-hand.service >/dev/null 2>&1; systemctl is-active ah-fetch-hand.service; chmod 0700 /run/ah-fetch-in/in; U=$(cat /var/lib/ah-fetch/hand.uid); if [ -f /var/lib/ah-fetch/hand.probe.ok ]; then echo \"probe: passed\"; else echo \"probe: not passed\"; fi; rm -f /var/lib/ah-fetch/hand.uid /var/lib/ah-fetch/hand.probe.ok; echo \"uid: $U\"; findmnt -rn -o TARGET -O rw -t noproc,sysfs,devtmpfs,devpts,cgroup,cgroup2,mqueue,securityfs,debugfs,tracefs,configfs,fusectl,pstore,bpf,binfmt_misc,autofs,efivarfs,hugetlbfs,selinuxfs,rpc_pipefs,nsfs,fuse,nfs,nfs4,cifs,smb3,smbfs,afs,ceph,glusterfs,lustre,9p,ncpfs,coda | while read -r m; do find \"$m\" -xdev \\( -path /run/ah-fetch-in/in -o -path \"/run/ah-fetch-in/in/*\" \\) -prune -o -uid \"$U\" -print; done; }",
		"Put AI-HOST-ADDR in the IPAddressAllow= of ahunit: an address, never a name, and an IPv6 address without brackets there (the brackets belong only to the destination ah-releases@[ADDRESS] of sftp).",
		"ahafter is the second line the helper runs after every unit that started",
		"After every ahunit or ahsftp below, run ahafter: is-active must say inactive, probe: must say passed, uid: must name a number from 61184 to 65519, and the find must print nothing",
		"it stops the unit (silently: the unit is already gone after a normal run), requires is-active to say inactive, closes the fetch folder again to root (0700), says whether the unit's own check of its sandbox passed (probe:, from the marker the unit leaves, see below)",
		"and its marker /var/lib/ah-fetch/hand.probe.ok",
		"A privileged step right after it writes the marker hand.probe.ok, which only a unit that passed the check leaves, and which the unit's user cannot write.",
		"A line ah-fetch probe: in the output of the command with probe: passed is not the unit's: the AI host's client printed it, so treat the AI host as hostile; with probe: not passed it is the unit's own, and the command never ran.",
		"ahafter removes the uid file and the marker, so that the next run never reads an old one.",
		"The helper also skips every type that begins fuse., which findmnt cannot match by a pattern: if the host mounts one, add its exact type (fuse.NAME) to that list.",
		"Its last ExecStartPre= without a + is the unit's own check of its sandbox: it stops the unit before the command starts, with a line that begins ah-fetch probe:, unless the unit has a seccomp filter, no new privileges and no capability, /proc/1 and /proc/sys are not there, the name service knows the unit's user (id -un), the unit's cgroup holds the memory and task limits, and a connect to 127.0.0.1 (an address outside the allow rule) fails with Operation not permitted or Connection timed out.",
		"sees a /run that is empty but for the fetch folder, the credentials and the one socket /run/systemd/userdb/io.systemd.DynamicUser",
		"The helper signs only with a key that is a regular file (a link is refused), owned by root and with no access for group or others",
		"a regular file owned by root with no access for group or others",
		"ahunit ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR > /root/ai-host.key 2> /var/lib/ah-fetch/keyscan.err",
		"Read the AI host's host key with the authority host's own ssh-keyscan, run in the sandbox, never by pasting it",
		"install -m 0644 -o root -g root /root/ai-host.key /etc/authority-host/fetch/known_hosts",
		// The config: an address, never a name.
		"/etc/authority-host/fetch.conf, root:root, not writable by group or others",
		"read line by line as KEY=VALUE, never sourced",
		"AI_HOST=AI-HOST-ADDR", "AI_PORT=22", "SIGN_KEY=/root/ataniq-signing/owner_ed25519",
		"AI_HOST is required for a pull and must be an address: an IPv4 address, or an IPv6 address (in brackets or not). A name is refused",
		"the unit's network rule is an address, and a name could answer with another",
		"A line of another key is refused (fetch.conf line N: unknown key)",
		"--local and --resume read the file when it is there and need no AI_HOST",
		// "Prove it": the two batches, in the sandbox.
		`printf 'ls /\n' | ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/probe.out 2>&1`,
		"ahunit ssh-keyscan -T 10 -t ed25519 AI-HOST-ADDR > /root/ai-host.key 2> /var/lib/ah-fetch/keyscan.err ahafter cat -v /var/lib/ah-fetch/keyscan.err rm -f /var/lib/ah-fetch/keyscan.err wc -l < /root/ai-host.key",
		"The unit's error output goes to that root file, not away: when the unit's own check of its sandbox stops the run, ahafter says probe: not passed and the file holds the line ah-fetch probe: ... that names the setting that is not in force, so read it before anything else, and stop there",
		"ahafter after each must print inactive, probe: passed, a uid: line and nothing more",
		"ahafter prints inactive, probe: passed and a uid: line, and nothing more (stop at anything else), and the cat -v after it prints nothing or only what ssh-keyscan itself says.",
		`printf 'put /etc/hostname /releases/probe\n' | ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/probe.out 2>&1`,
		"must print releases and no other name",
		"sftp exit: is not 0",
		"must end with a timeout or Connection refused; Permission denied means port 22 is open and fails this proof",
		"sshd -T -C user=ah-releases,host=AUTH-ADDR,addr=AUTH-ADDR",
	} {
		if !strings.Contains(account, want) {
			t.Errorf("DEPLOY.md, The signing key and the fetch key, does not say %q", want)
		}
	}
	// The folder of the host's files is made before the signers file is written.
	if mk, w := strings.Index(account, "install -d -m 0755 -o root -g root /etc/authority-host"), strings.Index(account, "The signers file."); mk < 0 || w < 0 || mk > w {
		t.Errorf("DEPLOY.md makes /etc/authority-host after it writes the signers file (positions %d %d)", mk, w)
	}
	pull := section("## Pull: ah-fetch ID", "## The first deploy")
	for _, want := range []string{
		"share/ah-fetch, listed in SHA256SUMS and covered by the owner's signature",
		"install -m 0755 -o root -g root /opt/authority-host/current/share/ah-fetch /usr/local/sbin/ah-fetch",
		"diff -u /usr/local/sbin/ah-fetch /opt/authority-host/current/share/ah-fetch | cat -v",
		"never replacing itself",
		"sudo ah-fetch ID",
		"in tmux, in the owner's own session, with an id typed by hand, never pasted from a message",
		"/run/ah-fetch-in", "no terminal", "never raw",
		"in systemd's own service sandbox, not in one the helper built",
		"setsid -w systemd-run --wait --pipe --collect --quiet",
		"fetch: (the whole command line of the fetch, setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no --unit=ah-fetch-SUFFIX -p DynamicUser=yes ...: the hand steps below use the same line), second line:, systemd: (the systemd floor, the unit's own check of its sandbox and the marker it leaves), hidden: (the host's /dev/shm, /dev/mqueue and /dev/hugepages, /run and /var, which the unit does not see, and the socket paths that stay reachable), timeout: (a fetch took longer than 600 seconds only by the measured time, never by an exit code), tools: (the list above)",
		"DynamicUser=yes", "a private keyring and IPC, a /dev of its own with the host's /dev/shm, /dev/mqueue and /dev/hugepages hidden (PrivateDevices=yes alone binds them into it; InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages: sftp needs none, and a hijacked client then makes no file or queue there for another process of the authority host to see), and a /tmp and /var/tmp of its own in memory, not on the host's disk (PrivateTmp=disconnected: a tmpfs that MemoryMax= bounds)",
		"setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no (so that the line --self-test prints is exactly what sh gets)",
		"ProtectSystem=strict, ProtectHome=yes, ReadWritePaths= and BindPaths= that folder only",
		"a /run that is an empty read-only tmpfs but for the one socket /run/systemd/userdb/io.systemd.DynamicUser (read-only: ssh looks up the dynamic user through nss-systemd there; the other sockets of userdb, the multiplexer, the name-service one that runs the host's NSS modules, systemd-homed and systemd-machined, are not there), the fetch folder and the credentials (TemporaryFileSystem=/run:ro), a /var that is an empty read-only tmpfs (TemporaryFileSystem=/run:ro /var:ro: only the helper's own privileged ExecStartPre= steps use /var/lib/ah-fetch, and they run outside the unit's namespace; /var/tmp is the unit's own tmpfs)",
		"a denied call fails with EPERM (SystemCallErrorNumber=EPERM) instead of killing the process, so that a hijacked client that makes denied calls in children, up to TasksMax= for the whole run, makes no stream of kills for the kernel to log and no log to rotate older entries out",
		"What stays reachable besides: the one userdb socket above, and every socket of the abstract namespace",
		"less the keyring calls (@keyring: the unit's uid keeps no key after it ends) and io_uring (RestrictAddressFamilies= does not cover a socket made through it)",
		"A socket file of the authority host is out of reach only where its folder is hidden: everything under /run but the one socket above",
		"everything under /var, the homes and /run/user (ProtectHome=yes), and /tmp, /var/tmp and /dev, which are the unit's own. Linux lets a process connect to a socket file on a read-only mount, so a socket file in any other folder (/etc, /usr, /srv, /opt, /mnt, /media), which the unit sees read-only, stays reachable when its mode lets the unit's user connect: the authority host should keep none there that others may write to.",
		"every socket of the abstract namespace of the host's network namespace, which no file hides",
		"its last ExecStartPre= without a + (so under the same sandbox) stops the unit, and so the run before sftp starts, unless /proc/self/status shows Seccomp: 2, NoNewPrivs: 1 and an all-zero CapBnd and CapEff, /proc/1 and /proc/sys are not there (ProtectProc=invisible and ProcSubset=pid, which need a kernel with hidepid and subset= per mount), id -un names the unit's own user (the name service knows the dynamic user), the unit's cgroup holds memory.max 1073741824 and pids.max 32 (MemoryMax= and TasksMax=, which do nothing when the controllers are not on for the unit; they bound the tmpfs of /tmp and /var/tmp and the forks), and a TCP connect to an address outside the allow rule (127.0.0.1, or 127.0.0.2 when the AI host is 127.0.0.1) fails with the whole line ssh: connect to host ADDRESS port 9: Operation not permitted or ssh: connect to host ADDRESS port 9: Connection timed out, and no other (a refusal, a working connect, or timed out during banner exchange, which a connect that works to a silent listener gives, does not count; a host firewall that drops loopback port 9 gives the second line without the address rule, and the message of the probe says that the rule is not in force or that this ssh words its connect line differently)",
		"A privileged step right after it (ExecStartPre=+) writes the marker probe.ok in the root-only work folder: only a unit that passed the check leaves it, and the dynamic user cannot write there. The helper says that the check failed only when the marker is absent; with the marker there, a line like the check's in the output is the AI host's (the client prints what the server sends), and the helper says so and treats the host as hostile. The same marker decides whether No such file and No space left in the output are read as the AI host's answer.",
		"Not checked: LimitFSIZE= (a limit that cannot be off). The properties were tried in a user manager's unit, which has no dynamic user and no /run/systemd/userdb, so the dynamic user's lookup (id -un above), the mounts over the read-only /run and /var and the cgroup path have never run as a system unit before your host runs them. On a host that follows this guide the first system-unit runs are the key scan of \"The fetch key\" (step 4) and the proof of step 6, each before any pull, so a fault of one of them shows there first, as a line ah-fetch probe:; any of them that fails stops the run before sftp.",
		"That the fetch took longer than 600 seconds is told by the measured time alone, never by an exit code: the client's exit code is the AI host's to choose, so systemd-run exit 124, 137 or 143 after a shorter time is a failed fetch whose exit code the AI host can choose, and the helper says so.",
		"prints one line, files owned by uid N outside the fetch folder: COUNT[ (K of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid N finds them)]; the list (names of letters, digits and ._@+-/ only) is in /var/lib/ah-fetch/owned.list; the first ones: (the part in square brackets only when there are such files; COUNT is at least COUNT when the list was cut at 100000 lines), and then the first ten, cut to 80 bytes.",
		"a file whose name has any other byte is counted but not listed, and the first line of the list, not listed: (K of them ...), says how many.",
		"The uid must be one of systemd's range for dynamic users, 61184 to 65519, or the run stops",
		"A dynamic uid is handed out again, so a file of a stopped DynamicUser= service from before keeps it: a hit can be such a stale file, and each file is to be judged",
		"refuses a systemd older than 256 (systemctl --version), the oldest whose properties the unit needs (PrivateTmp=disconnected is 256, systemd-run's --expand-environment 254, PrivateIPC 248, ProtectProc, ProcSubset and LoadCredential 247), before it starts anything",
		"and the signing key (SIGN_KEY: a regular file, not a link, root-owned, with no access for group or others)",
		"Read systemctl --version first: the unit needs systemd 256 or newer, as the helper does.",
		"no new privileges, no capability (empty bounding and ambient sets), no namespaces, no SUID or SGID file",
		"the system calls of @system-service on the native architecture",
		"limits for memory (1G), tasks (32), file size (512 MiB) and run time (600 s)",
		"IPAddressDeny=any, IPAddressAllow= that address",
		"reach it by LoadCredential= and nothing else",
		"Afterwards the helper stops the unit (that ends every process of the fetch",
		"if a unit of the fetch is left (systemctl is-active)",
		"if any file owned by the unit's dynamic uid exists outside the fetch folder",
		"/var/lib/ah-fetch/owned.list",
		"strips the setuid, setgid and sticky bits and the write bits of group and others (chown -R root:root, chmod -R go-w,u-s,g-s,a-t)",
		"It removes the stage on every exit, whatever the outcome, also a refusal before any import, unless it is kept on purpose",
		"AI_HOST, which must be an address",
		"/etc/authority-host/fetch/fetch-key is a regular file, root-owned, with no access for group or others",
		"/etc/authority-host/fetch/known_hosts is a regular file, root-owned and not group- or other-writable",
		"a path that came from the AI host is printed cut to 80 bytes",
		"ah-fetch --self-test: nothing was run, read or written",
		"fetch key and known_hosts:",
		"the counter is above /var/lib/authority-host/highest-counter and at most 8 above it",
		"--counter-jump N", "no unexpected change",
		"changes are MANIFEST (when only its id, counter and commit differ, key by key) and a unit file that is byte-equal to the live one once the live release's id is replaced by the new id",
		"N unexpected changes: read each one, or compare a second builder's digest, before signing",
		"(a program: not shown)",
		// The helper's usage, its tool list and its exit statuses, as it prints them.
		"usage: ah-fetch [--counter-jump N] ID", "ah-fetch [--counter-jump N] --local DIR ID", "ah-fetch --resume ID", "ah-fetch --drop ID", "ah-fetch --self-test",
		"systemd-run systemctl sftp ssh-keygen setsid flock sh timeout mount umount mktemp mkdir rm cp chown chmod find sort comm cut grep sed sha256sum cat diff cmp env id sleep wc du date head",
		"Exit status: 0 done; 1 refused or failed after it started (the stage is removed unless it was kept on purpose); 2 refused before it made anything.",
		"manifest values:",
		"from the mount point of every local filesystem of /proc/self/mounts that is not read-only",
		"it requires that the fetch made exactly releases/ID",
		"At the start of a run the helper prints a notice when current/share/ah-fetch differs from the installed copy",
		"at most 128 bytes to a name, 16 folders deep and 512 bytes to a path",
		"go_version, built_on and package_snapshot are each 1 to 128 bytes of letters, digits and ._:+-",
		"mode changed PATH: OLD -> NEW",
		"/var/lib/ah-fetch/fetch.out",
		"typed-twice=yes or typed-twice=no",
		// The install: the signature of current is verified first.
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS",
		"nothing is installed from an unsigned release",
		"changed, holds control bytes: not shown",
		"The id he types is never printed, logged or passed on by the helper (the terminal itself does echo it, as he types it)",
		"with a cleared environment",
		"ah-switch --dry --from STAGE ID",
		"the helper ignores hangup, interrupt and terminate",
		"The owner types the ack himself, in his own words; the helper never types it for him",
		"ah-fetch --local DIR ID",
		"every check, the signature and the switch are the same",
		"ah-fetch --resume ID", "ah-fetch --drop ID", "ah-fetch --self-test",
		"A stage without a marker is never used",
		"prove that the release is what its commit would build",
		"A compromised AI host prints the digest of whatever it serves",
		"compare all 40 hex digits",
		// The rules for pasting.
		"Paste one line at a time. Read it on the authority host's screen before Enter.",
		"Never paste into the authority host's root shell a text the AI host produced at run time: a host key, a digest, an id.",
		"type ids by hand",
		// The pull by hand: the helper's own sandbox, the same second line, the
		// same stage and the same checks of the MANIFEST.
		"the fetch runs in the same sandbox",
		"as the unit ah-fetch-hand",
		"ahin; IN=/run/ah-fetch-in/in",
		"printf 'get -R -p /releases/EXPORT %s/EXPORT\\n' \"$IN\" | ahsftp ah-releases@AI-HOST-ADDR > /var/lib/ah-fetch/fetch.out 2>&1",
		"ahafter ls -A \"$IN\" find \"$IN\" | wc -l",
		"is-active must say inactive",
		"ls -A \"$IN\" must print EXPORT and nothing else",
		"test -d \"$IN/EXPORT\" -a ! -L \"$IN/EXPORT\" && echo real-folder",
		"The first line must print real-folder",
		"(cd /opt/authority-host/current && find . -type f -perm /111 | LC_ALL=C sort) > /root/exec-live.txt",
		"(cd \"$S\" && find . -type f -perm /111 | LC_ALL=C sort) > /root/exec-new.txt",
		"diff /root/exec-live.txt /root/exec-new.txt | cat -v",
		"(cd /opt/authority-host/current && find . -type d | LC_ALL=C sort) > /root/dirs-live.txt",
		"(cd \"$S\" && find . -type d | LC_ALL=C sort) > /root/dirs-new.txt",
		"diff /root/dirs-live.txt /root/dirs-new.txt | cat -v",
		"rm -r \"$S\" /root/have.txt /root/listed.txt /root/exec-live.txt /root/exec-new.txt /root/dirs-live.txt /root/dirs-new.txt",
		"cp -R -P --preserve=mode \"$IN/EXPORT/.\" \"$S/\"",
		"chown -R root:root \"$S\"; chmod -R go-w,u-s,g-s,a-t \"$S\"",
		"setuid, setgid and sticky bits stripped as the helper does",
		`for k in id counter commit built_on go_version package_snapshot; do printf '%s ' "$k"; grep -cE "^[[:space:]]*$k[[:space:]]*:" "$S/MANIFEST"; done`,
		`grep -E '^[[:space:]]*(go_version|built_on|package_snapshot)[[:space:]]*:' "$S/MANIFEST" | sed 's/^[^:]*:[[:space:]]*//; s/[[:space:]]*$//' | grep -cvE '^[A-Za-z0-9._:+-]{1,128}$'`,
		"a commit of lowercase hex (7 to 64 digits) that starts with the id's short commit",
		"go_version, built_on and package_snapshot of 1 to 128 bytes of letters, digits and ._:+-",
		"when a current release exists that file must be there and hold a number",
		"sha256sum -c --strict --quiet SHA256SUMS",
		`cut -c67- "$S/SHA256SUMS" | grep -cE '(^|/)\.\.?(/|$)|^/|//|/$'`,
		`ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release "$S/SHA256SUMS"`,
		`ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s "$S/SHA256SUMS.sig" < "$S/SHA256SUMS"`,
		`ah-switch --dry --from "$S" ID`, `ah-switch --from "$S" ID`,
		"only-the-id",
	} {
		if !strings.Contains(pull, want) {
			t.Errorf("DEPLOY.md, Pull: ah-fetch ID, does not say %q", want)
		}
	}
	// The fetch never runs as root on the AI host's bytes with a terminal: every
	// sftp the manual shows runs in the fetch's sandbox, through ahsftp, with no
	// terminal, from the one key and the one known-hosts file as credentials, and
	// no agent.
	for _, line := range strings.Split(data, "\n") {
		if strings.Contains(line, " sftp ") && strings.Contains(line, "exec sftp") {
			for _, want := range []string{
				"exec sftp -F /dev/null -b - -i \"$CREDENTIALS_DIRECTORY/fetch-key\"",
				"-o IdentitiesOnly=yes", "-o IdentityAgent=none", "-o BatchMode=yes", "-o StrictHostKeyChecking=yes",
				"-o GlobalKnownHostsFile=/dev/null", "-o UserKnownHostsFile=\"$CREDENTIALS_DIRECTORY/known_hosts\"",
				"-o ProxyCommand=none", "-o ClearAllForwardings=yes", "-o ForwardAgent=no",
			} {
				if !strings.Contains(line, want) {
					t.Errorf("DEPLOY.md shows an sftp command without %q: %s", want, line)
				}
			}
		} else if strings.Contains(line, " sftp ") && !strings.Contains(line, "systemctl sftp ssh-keygen") {
			t.Errorf("DEPLOY.md runs sftp outside the sandbox: %.100s", line)
		}
		if strings.Contains(line, "| ahsftp ") && !strings.Contains(line, "ah-releases@AI-HOST-ADDR") {
			t.Errorf("DEPLOY.md runs ahsftp without the destination ah-releases@AI-HOST-ADDR: %.100s", line)
		}
	}
	// The same sandbox as the helper's: every property the helper's line names
	// is in the manual's ahunit, once.
	if n := strings.Count(data, "ahunit() {"); n != 1 {
		t.Fatalf("DEPLOY.md defines ahunit %d times", n)
	}
	def := data[strings.Index(data, "ahunit() {"):]
	def = def[:strings.Index(def, "\n")]
	for _, prop := range []string{
		"DynamicUser=yes", "KeyringMode=private", "PrivateTmp=disconnected", "PrivateIPC=yes", "PrivateDevices=yes",
		"ProtectSystem=strict", "ProtectHome=yes", "NoNewPrivileges=yes", "CapabilityBoundingSet=", "AmbientCapabilities=",
		"RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "LockPersonality=yes", "MemoryDenyWriteExecute=yes",
		"RestrictRealtime=yes", "SystemCallFilter=@system-service", "SystemCallArchitectures=native",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes", "ProtectControlGroups=yes",
		"ProtectClock=yes", "ProtectHostname=yes", "ProtectProc=invisible", "ProcSubset=pid", "MemoryMax=1G",
		"TasksMax=32", "LimitFSIZE=536870912", "RuntimeMaxSec=600", "TimeoutStopSec=10", "IPAddressDeny=any",
		"IPAddressAllow=AI-HOST-ADDR", "ReadWritePaths=/run/ah-fetch-in",
		"BindReadOnlyPaths=/run/systemd/userdb/io.systemd.DynamicUser", "BindPaths=/run/ah-fetch-in", "SystemCallErrorNumber=EPERM",
		"LoadCredential=fetch-key:/etc/authority-host/fetch/fetch-key", "LoadCredential=known_hosts:/etc/authority-host/fetch/known_hosts",
	} {
		if strings.Count(def, " -p "+prop+" ") != 1 {
			t.Errorf("DEPLOY.md's ahunit lacks the property %q of the helper's systemd-run line", prop)
		}
	}
	if !strings.Contains(def, " -p 'RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX' ") {
		t.Error("DEPLOY.md's ahunit lacks RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX")
	}
	// The syscall deny list, the expansion switch and the unit's own probe
	// (its last ExecStartPre=, without the + that would lift the sandbox) are
	// the helper's, word for word.
	for _, want := range []string{
		" --quiet --expand-environment=no --unit=ah-fetch-hand ",
		" -p 'SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register' ",
		" -p 'InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages' ",
		" -p 'TemporaryFileSystem=/run:ro /var:ro' ",
		" -p 'ExecStartPre=+/usr/bin/chmod 0777 /run/ah-fetch-in/in' ",
		" -p 'ExecStartPre=+/usr/bin/sh -c \"/usr/bin/id -u ah-fetch-hand >/var/lib/ah-fetch/hand.uid\"' ",
		" -p 'ExecStartPre=/usr/bin/sh -c \"/usr/bin/grep -Eqx \\\"Seccomp:[[:space:]]+2\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Eqx \\\"NoNewPrivs:[[:space:]]+1\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit can gain privileges (NoNewPrivs is not 1)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Eqx \\\"CapBnd:[[:space:]]+0+\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has a capability bounding set (CapBnd is not zero)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Eqx \\\"CapEff:[[:space:]]+0+\\\" /proc/self/status || { echo \\\"ah-fetch probe: the unit has an effective capability (CapEff is not zero)\\\" >&2; exit 1; }; ",
		"[ ! -e /proc/1 ] || { echo \\\"ah-fetch probe: the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)\\\" >&2; exit 1; }; ",
		"[ ! -e /proc/sys ] || { echo \\\"ah-fetch probe: the unit sees /proc/sys (ProcSubset=pid is not in force)\\\" >&2; exit 1; }; ",
		"/usr/bin/id -un >/dev/null 2>&1 || { echo \\\"ah-fetch probe: the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Fxq 1073741824 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/memory.max || { echo \\\"ah-fetch probe: the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)\\\" >&2; exit 1; }; ",
		"/usr/bin/grep -Fxq 32 /sys/fs/cgroup/system.slice/ah-fetch-hand.service/pids.max || { echo \\\"ah-fetch probe: the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)\\\" >&2; exit 1; }; ",
		"/usr/bin/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 127.0.0.1 2>&1 </dev/null | /usr/bin/grep -Eqx \\\"ssh: connect to host 127.0.0.1 port 9: (Operation not permitted|Connection timed out)\\\" || { echo \\\"ah-fetch probe: a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)\\\" >&2; exit 1; }; ",
		"\"' -p 'ExecStartPre=+/usr/bin/sh -c \"echo ok >/var/lib/ah-fetch/hand.probe.ok\"' -- \"$@\"; }",
	} {
		if !strings.Contains(def, want) {
			t.Errorf("DEPLOY.md's ahunit lacks %q of the helper's systemd-run line", want)
		}
	}
	// The helper's own checks of a unit that started run after each unit of the
	// hand steps: ssh-keyscan, the two batches and the fetch.
	if n := strings.Count(data, "\n   ahafter\n"); n < 4 {
		t.Errorf("DEPLOY.md runs ahafter %d times after a unit of the hand steps, want at least 4 (ssh-keyscan, two batches, the fetch)", n)
	}
	// The deploying account of an older host is removed by steps, not only
	// looked for.
	removal := section("## Removing the deploying account of an older host", "## When a step fails")
	for _, want := range []string{
		"OLD-DEPLOY-USER", "visudo -c", "userdel OLD-DEPLOY-USER",
		"getent passwd OLD-DEPLOY-USER prints nothing",
		"grep -rl ah-switch /etc/sudoers /etc/sudoers.d prints nothing",
		"no key of a deploy or release role lives there any more",
	} {
		if !strings.Contains(removal, want) {
			t.Errorf("DEPLOY.md, Removing the deploying account, does not say %q", want)
		}
	}
	// The failure rows of the pull.
	table := section("## When a step fails", "A release that was imported stays in")
	for _, want := range []string{
		"ah-fetch: run as root (sudo ah-fetch ID)", "bad release id", "releases/ID exists",
		"fetch.conf must be a root-owned file that is not group- or other-writable",
		"fetch.conf line N: ", "no signing key at PATH (SIGN_KEY of fetch.conf)", "another ah-fetch is running",
		"the fetch failed (systemd-run exit N): nothing was staged",
		"Host key verification failed.", "Permission denied (publickey)",
		"release ID is not in the AI host's export folder: ask for it to be exported",
		"fetch took longer than 600 s",
		"systemd N is older than 256, the oldest the fetch unit's properties need (PrivateTmp=disconnected 256, systemd-run --expand-environment 254, PrivateIPC 248, ProtectProc, ProcSubset and LoadCredential 247): update systemd; nothing was started",
		"cannot tell the version of systemd (systemctl --version): the fetch unit needs systemd 256 or newer; nothing was started",
		"the unit's own check of its sandbox failed (the line that starts '\\| ah-fetch probe:' above says which): the unit is not what it should be on this host, so nothing was fetched; do not run the fetch until it is",
		"the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)",
		"the unit sees /proc/sys (ProcSubset=pid is not in force)",
		"the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)",
		"the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)",
		"the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)",
		"the unit has a capability bounding set (CapBnd is not zero)", "the unit has an effective capability (CapEff is not zero)",
		"the unit can gain privileges (NoNewPrivs is not 1)",
		"the output of the fetch has a line that imitates the unit's own check of its sandbox, though that check passed (its marker is there): the AI host's output is made to mislead; treat the AI host as hostile and do not go on",
		"the unit of the fetch ended well but left no marker of its own check of its sandbox: do not go on; look at it",
		"ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)", "a connect to 127.0.0.1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)",
		"or gave one outside 61184-65519, systemd's range for dynamic users: does the name service know dynamic users?",
		"but the uid is one that systemd hands out again, so a file of a stopped DynamicUser service from before keeps it and can be a false alarm: judge each file",
		"no signing key at PATH (SIGN_KEY of fetch.conf): it must be a regular file, not a link, root-owned, with no access for group or others",
		// The refusals and notices of the final helper, each with a row.
		"usage: ah-fetch [--counter-jump N] ID", "ah-fetch activation is not built (TODO, note Q9a: it belongs to the N6 build)",
		"ah-fetch: it needs a terminal: run it in your own session, inside tmux", "ah-fetch: missing tool: NAME",
		"--counter-jump takes the exact counter, a number", "--local DIR: DIR must be an absolute path",
		"--local DIR must be a real folder, not a link: PATH",
		"no /etc/authority-host/fetch.conf: write AI_HOST=ADDRESS there", "fetch.conf line N: not KEY=VALUE",
		"fetch.conf line N: unknown key",
		"fetch.conf line N: AI_HOST must be an IPv4 address or an IPv6 address (a name is refused: the unit may reach the AI host's address only)",
		"fetch.conf line N: AI_PORT must be a port number (1 to 65535)",
		"fetch.conf line N: SIGN_KEY must be an absolute path of letters, digits and . _ / -",
		"fetch.conf line N: SIGN_KEY has an empty, . or .. part", "fetch.conf has no AI_HOST",
		"/var/lib/ah-fetch must be a root-owned folder of mode 0700", "cannot make /var/lib/ah-fetch", "cannot open /var/lib/ah-fetch",
		"cannot make a work folder in /var/lib/ah-fetch",
		"another ah-fetch is running (it holds the lock on /var/lib/ah-fetch): wait until it has ended",
		"no fetch key at /etc/authority-host/fetch/fetch-key: it must be a regular file, root-owned, with no access for group or others",
		"no known_hosts file at /etc/authority-host/fetch/known_hosts: it must be a regular file, root-owned and not group- or other-writable, naming the AI host by its address",
		"missing tool: /usr/bin/chmod (the unit's first steps run it)",
		"no allowed_signers file at /etc/authority-host/allowed_signers", "no installed switch at /usr/local/sbin/ah-switch",
		"no kept stage for ID: /var/lib/ah-fetch does not exist",
		"a unit of the fetch is still active: do not go on; look at it (systemctl status UNIT.service) and treat the AI host as hostile",
		"the unit UNIT of the fetch is still there: /run/ah-fetch-in is left mounted",
		"could not unmount /run/ah-fetch-in: check that no ah-fetch runs, then umount it",
		"files owned by uid N outside the fetch folder: COUNT[ (K of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid N finds them)]; the list (names of letters, digits and ._@+-/ only) is in /var/lib/ah-fetch/owned.list; the first ones:",
		"The bracketed part counts the files whose name has a byte outside A-Za-z0-9._/@+-: they are never printed or listed (the list's first line, not listed:, repeats the count), so find them with the find the message gives",
		"the fetch failed (systemd-run exit 124, 137 or 143, after S s, less than 600 s: not a timeout; the AI host can choose that exit code, so treat it as a failed fetch of a host that may be hostile): nothing was staged",
		"A fetch took longer than its time only by the measured time (fetch took longer than 600 s), never by an exit code",
		"On a host that follows this guide the key scan of \"The fetch key\" (step 4) and the proof of step 6 are the first system-unit runs, each before any pull",
		"as the line ah-fetch probe: in the file that step 4 reads with cat -v (ahafter says probe: not passed)",
		"a file of the fetch's dynamic user exists outside the fetch folder: a fetch client wrote where it should not; do not go on, look at the files, remove them as root, and treat the AI host as hostile",
		"a file of the fetch's dynamic user exists outside the fetch folder: a fetch client wrote where it should not; look at the files above, remove them as root, and treat the AI host as hostile",
		"could not look for files of the fetch's dynamic user outside the fetch folder (WHY): do not go on",
		"look for them by hand (find / -xdev -uid UID)",
		"the unit's dynamic uid is not known", "cannot read /proc/self/mounts", "cannot write in the work folder",
		"a writable mount point has a name that cannot be listed safely: PATH",
		"no writable local filesystem in /proc/self/mounts", "the scan did not end within 300 s",
		"the unit of the fetch ended well but wrote no uid: do not go on; look at it and treat the AI host as hostile",
		"the unit of the fetch wrote no usable uid (id -u of its dynamic user failed, or gave one outside 61184-65519, systemd's range for dynamic users: does the name service know dynamic users?)",
		"the unit left no usable uid (none, or one outside 61184-65519): look for files of the fetch's dynamic user by hand",
		"cannot make /run/ah-fetch-in", "/run/ah-fetch-in is already mounted", "cannot make a fetch folder in /run/ah-fetch-in",
		"the fetch folder has an unsafe name", "the work folder has an unsafe name",
		"the fetch did not end within 630 s: its unit was stopped and the partial fetch was removed",
		"the fetch is too large (its tmpfs is full) or has too many entries: the partial fetch was removed",
		"too many entries: N (at most 20000)", "too large: a file is over 512 MiB", "too large: the release is over 2 GiB",
		"the fetch wrote more than 1 MiB of output: treat the AI host as hostile",
		"output of the fetch (control bytes made visible, every line starts with '\\| '):",
		"cannot make a stage in /var/lib/ah-fetch", "cannot copy the release into the stage", "cannot give the stage to root",
		"cannot make the stage read-only for others",
		"highest-counter is missing but a current release exists", "highest-counter is not a regular file", "highest-counter does not hold a counter",
		"changed MANIFEST: same keys and values, different bytes", "an added file marked (executable) can run",
		"not signed: the stage was removed", "SHA256SUMS.sig is not a regular file", "cannot write the marker of the kept stage",
		"the signature of the kept stage does not verify: the .sig was removed; run ah-fetch --resume ID to sign again",
		"notice: kept stage /var/lib/ah-fetch/ID.XXXXXXXX: ah-fetch --resume ID goes on with it, ah-fetch --drop ID removes it",
		"--root must be an absolute path of letters, digits and . _ / -", "--root has an empty, . or .. part",
		"--root is a test mode and is refused as root", "--fetch-timeout is a test option and needs --root",
		"--fetch-timeout takes a number of seconds", "--scan-timeout is a test option and needs --root",
		"--scan-timeout takes a number of seconds",
		"refused: an outcome is owed", "the dry run failed (ah-switch exit N)", "notice: stage left by an earlier run",
		"The hangup did not stop the switch", "the switch failed (ah-switch exit N)",
		"notice: current/share/ah-fetch differs from the installed ah-fetch", "At the start of a run, ah-fetch: notice",
		"the fetch did not make exactly releases/ID", "the kept stage changed since it was kept",
		"SHA256SUMS lists no file", "no MANIFEST in the release", "MANIFEST is over 4 MiB",
		"a name of more than 128 bytes in the release", "a path of more than 512 bytes in the release",
		"a folder more than 16 deep in the release",
		"link or special file in the release: PATH", "the AI host sent a SHA256SUMS.sig", "control byte in MANIFEST",
		"counter jumps from H to N", "changed, holds control bytes: not shown",
		"N unexpected changes", "incorrect passphrase supplied to decrypt private key",
		"signature does not verify against allowed_signers for release-signer",
		"MANIFEST: counter is not a number", "MANIFEST: commit is not lowercase hex",
		"MANIFEST: KEY is not 1 to 128 bytes of letters, digits and ._:+-",
		"MANIFEST KEY: OLD -> NEW", "mode changed PATH: OLD -> NEW", "removed folder PATH",
		"ah-fetch: interrupted",
		"no kept stage for ID", "more than one kept stage for ID",
		"ah-switch boot fails and decisions stay inhibited", "ah-fetch --local DIR ID",
		// The no-AI check's exit statuses, the waivers and the boot rule, in the rows.
		"HIT policy units.allow empty", "packages.allow is empty on purpose and never a cause",
		"exit status 1 with a HIT incomplete ... or HIT unreadable line means the check could not see a place",
		"waive it in /etc/authority-host/noaicheck-waivers", "HIT incomplete budget, depth, caddy-import-depth, env-file, env-xdg and caddy-import can never be waived (a file that is not there is made, not waived)",
		"HIT incomplete budget, depth, caddy-import-depth, env-file, env-xdg and caddy-import can never be waived; exit status 3",
		"exit status 3 is not a failure: the check found no AI and only waived results or notes",
		"passed (phase pre) with notices",
		"ah-switch boot ends result: ok ... its no-AI check reported only notices",
		"ah-switch boot ends failed at boot and the check printed HIT incomplete env-source FILE",
		"the switch has no seat notice path",
		"decisions stay inhibited until the next boot qualifies current",
	} {
		if !strings.Contains(table, want) {
			t.Errorf("DEPLOY.md, When a step fails, has no row for %q", want)
		}
	}
	// The owner-only item of the waiver file: its line, its modes and what can
	// never be waived.
	owner := section("## Owner-only items", "## Removing the deploying account of an older host")
	for _, want := range []string{
		"/etc/authority-host/noaicheck-waivers is the owner's, written by hand as root after he read the file a line names",
		"a line is REASON PATH SHA256, with single spaces, where REASON is the word of the hit that says why the check is not complete (unreadable for HIT unreadable PATH, and for HIT incomplete NAME PATH the NAME: path, env-syntax, env-source or release-syntax, not the word incomplete)",
		"and it waives only the hit that the check's own read of that file gave: a hit at the same path from a walk, a folder's open or the release tree is never waived and marks the path, so no line waives anything at it",
		"SHA256 is the first field of sha256sum of the file as it is now",
		"A line names one reason, so it covers no other reason for the same file",
		"Only a file owned by root and not writable by group or others is waived, and so must every folder above it, from the root down, be a plain folder (no link) owned by root and not writable by group or others (as the waiver file's own folders must be): whoever can write the file or one of its folders can change the file after the check.",
		"The hit of any other file stays a finding and the report says why (NOTE waiver not applied, the file and the folders above it must be owned by root and not writable by group or others to be waived: PATH), so a profile in a home that is not root's cannot be waived",
		"from a copy that nobody else can change, so that what he read and what he hashes are the same bytes",
		"d=$(mktemp -d /root/waive.XXXXXX)",
		"sha=$(sha256sum \"$d/copy\" | cut -d' ' -f1)",
		"Waiving env-source or path accepts whatever the unresolved source or PATH folder reaches when the file runs, which nothing pins",
		"The waiver file is root:root, mode 0644, with no link and with every folder above it root-owned and not writable by group or others",
		"HIT incomplete waivers untrusted",
		"chmod 0644 /etc/authority-host/noaicheck-waivers",
		"A waived hit is printed as NOTICE and the check exits 3",
		"The budget (entries, bytes, time, memory, nesting), a walk's depth, an import chain stopped at its depth bound (caddy-import-depth), a required file that is not there (env-file, caddy-import: no file was read, so no hash pins it), an XDG_CONFIG_HOME the check could not use (env-xdg: whether the folders below it were scanned depends on other files, not on the bytes of the one that sets it) and an input that is not a regular file can never be waived",
		"cp -p \"$f\" \"$d/copy\"",
		"less \"$d/copy\"",
		"rm -r \"$d\"",
	} {
		if !strings.Contains(owner, want) {
			t.Errorf("DEPLOY.md, Owner-only items, does not say %q", want)
		}
	}
	// The printf of the waiver line is one line, indented as the code block
	// is, with its newline written as an escape: a real newline there ends the
	// list item and drops the line from the command.
	const waivePrintf = "\n  printf 'env-source %s %s\\n' \"$f\" \"$sha\" >> /etc/authority-host/noaicheck-waivers\n"
	if strings.Count(string(data), waivePrintf) != 1 {
		t.Errorf("DEPLOY.md, Owner-only items, lacks the waiver printf as one indented line with its newline escape: %q", waivePrintf)
	}
	// Every pull row names a step the table has.
	for _, line := range strings.Split(data, "\n") {
		if strings.HasPrefix(line, "| `deploy") {
			t.Errorf("DEPLOY.md has a row for the retired deploy driver: %.80s", line)
		}
	}
	// The pull sections name no real login, host, address or home folder.
	ahPlaceholdersOnly(t, "DEPLOY.md, the pull", section("## How a release reaches the host", "## The first deploy"))
}

// testAuthorityHostRootCopies checks that the manual never has root read,
// judge or run a file of the fetch account's folder in place: the copies go
// into a new root-only folder first, their hashes are compared with the ones
// typed from the build host, and only the copies run, even for --dry. The
// baseline procedure does the same for the release's checker.
func testAuthorityHostRootCopies(t *testing.T, section func(from, to string) string) {
	step1 := section("### 1.", "### 2.")
	if !strings.Contains(step1, "sha256sum build/authority-host/ah-switch deploy/authority-host/bootstrap/host-bootstrap.sh") {
		t.Error("DEPLOY.md step 1 does not record a hash of the bootstrap script as well as of the switch")
	}
	step3 := section("### 3.", "### 4.")
	mk := strings.Index(step3, "mkdir -m 0700 /root/ah-bootstrap")
	cp := strings.Index(step3, `cp -P "$IN/bootstrap/host-bootstrap.sh" "$IN/bootstrap/ah-switch" /root/ah-bootstrap/`)
	sum := strings.Index(step3, "sha256sum /root/ah-bootstrap/host-bootstrap.sh /root/ah-bootstrap/ah-switch")
	dry := strings.Index(step3, "sh /root/ah-bootstrap/host-bootstrap.sh --dry")
	if mk < 0 || cp < mk || sum < cp || dry < sum {
		t.Errorf("DEPLOY.md step 3 does not copy into a new root-only folder, hash the copies, then run them (positions %d %d %d %d)", mk, cp, sum, dry)
	}
	for _, bad := range []string{"read the script, copy both files", "sh /root/host-bootstrap.sh", "--switch-bin /root/ah-switch", "incoming", "DEPLOYUSER"} {
		if strings.Contains(step3, bad) {
			t.Errorf("DEPLOY.md step 3 still has %q", bad)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	rf := ahFlat(string(readme))
	i := strings.Index(rf, "### Filling the allowlists")
	j := strings.Index(rf, "### The source tree of the first release")
	if i < 0 || j < i {
		t.Fatal("README.md lacks the section Filling the allowlists")
	}
	fill := rf[i:j]
	hash := strings.Index(fill, "sha256sum RELEASE/SHA256SUMS")
	verify := strings.Index(fill, "sha256sum -c SHA256SUMS")
	run := strings.Index(fill, "sudo RELEASE/bin/ah-noaicheck")
	if !strings.Contains(fill, "mkdir -m 0700 /root/ah-baseline") || hash < 0 || verify < hash || run < verify {
		t.Errorf("README.md baseline does not verify a root-owned copy of the release before running its checker (positions %d %d %d)", hash, verify, run)
	}
}

// testAuthorityHostFirstDeploy checks the first-deploy procedure against what
// the shipped release does: caddy listens on port 80 and is restarted by the
// switch, whose check after the reload refuses a listener ports.allow does
// not name; the baseline is taken with caddy stopped; and a failure of that
// check happens after the activation, not before anything changed.
func testAuthorityHostFirstDeploy(t *testing.T, data string, section func(from, to string) string) {
	caddyfile, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/etc/caddy/Caddyfile"))
	if err != nil || !strings.Contains(string(caddyfile), "\n:80 {") {
		t.Fatalf("the shipped Caddyfile no longer serves :80 (%v): revisit the first-deploy ports", err)
	}
	if !strings.Contains(section("### 2.", "### 3."), "add the line 80 to ports.txt") {
		t.Error("DEPLOY.md step 2 does not add port 80 to the collected ports before the baseline")
	}
	for _, flag := range []string{"--dry", "--apply"} {
		found := false
		for _, line := range strings.Split(data, "\n") {
			if strings.Contains(line, "host-bootstrap.sh "+flag+" ") && strings.Contains(line, "--switch-bin") {
				found = true
				if !strings.Contains(line, "--link-caddy") {
					t.Errorf("DEPLOY.md's bootstrap command %q lacks --link-caddy: %s", flag, line)
				}
			}
		}
		if !found {
			t.Errorf("DEPLOY.md has no bootstrap command with %s", flag)
		}
	}
	var post, hit string
	for _, line := range strings.Split(data, "\n") {
		switch {
		case strings.HasPrefix(line, "| Switch |") && strings.Contains(line, "postcheck"):
			post = line
		case strings.HasPrefix(line, "| Switch |") && strings.Contains(line, "(`HIT` lines"):
			hit = line
		}
	}
	if post == "" {
		t.Fatal("DEPLOY.md has no troubleshooting row for a failed post-activation check")
	}
	flatPost := ahFlat(post)
	if strings.Contains(flatPost, "Nothing was changed") {
		t.Error("DEPLOY.md says nothing was changed after a post-activation check failed")
	}
	for _, want := range []string{"already activated", "ah-switch status", "sha256sum -c SHA256SUMS", "ah-noaicheck --phase post", "--nft-listing", "higher counter"} {
		if !strings.Contains(flatPost, want) {
			t.Errorf("the post-check troubleshooting row does not say %q", want)
		}
	}
	if !strings.Contains(hit, "before activation") {
		t.Error("the HIT troubleshooting row does not say it is about the check before activation")
	}
}

var (
	// ahUserAtHost finds a USER@HOST word; ahDottedQuad an IPv4 address.
	ahUserAtHost = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
	ahDottedQuad = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)
	// ahPlaceholderHost is a host written as a placeholder: capitals,
	// digits and hyphens, such as AUTHORITY-HOST or GIT-HOST.
	ahPlaceholderHost = regexp.MustCompile(`^[A-Z][A-Z0-9-]*$`)
)

// ahPlaceholdersOnly checks that a text about keys names no real login, host,
// address or home folder: every USER@HOST has a placeholder host (or is the
// name of the FIDO2 key type), every address is in a documentation range, and
// no home folder is named.
func ahPlaceholdersOnly(t *testing.T, name, text string) {
	t.Helper()
	for _, m := range ahUserAtHost.FindAllString(text, -1) {
		host := m[strings.LastIndex(m, "@")+1:]
		if m != "sk-ssh-ed25519@openssh.com" && !ahPlaceholderHost.MatchString(host) {
			t.Errorf("%s names a login that is not a placeholder: %q", name, m)
		}
	}
	for _, m := range ahDottedQuad.FindAllString(text, -1) {
		// 127.0.0.1 is the address the unit's own probe connects to, outside its allow rule
		// (127.0.0.2 when the AI host itself is 127.0.0.1).
		if m != "127.0.0.1" && m != "127.0.0.2" && !strings.HasPrefix(m, "192.0.2.") && !strings.HasPrefix(m, "198.51.100.") && !strings.HasPrefix(m, "203.0.113.") {
			t.Errorf("%s names an address outside the documentation ranges: %s", name, m)
		}
	}
	for _, home := range []string{"/home/", "/Users/"} {
		for rest := text; ; {
			i := strings.Index(rest, home)
			if i < 0 {
				break
			}
			rest = rest[i+len(home):]
			t.Errorf("%s names a home folder: %s%.20s", name, home, rest)
		}
	}
}

// TestAuthorityHostDeployOutwardKeys checks the outward keys page: the
// owner's rule for the push and signing keys, the split of a read-only fetch
// from a push with the laptop's key, the forwarding of the agent for a push,
// signing with a public-key literal so the private part stays in the agent, a
// signing key without a destination constraint (which the agent would refuse
// for a signature), the authority host's release key that lives on the host,
// and protection left to the owner. It names only placeholders.
func TestAuthorityHostDeployOutwardKeys(t *testing.T) {
	path := filepath.Join(root(t), "docs/outward-keys.md")
	if err := checkDoc(root(t), path); err != nil {
		t.Error(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	flat := ahFlat(string(data))
	for _, want := range []string{
		"They live on the owner's laptop, in its ssh-agent",
		"ssh-add -c",
		"The agent is forwarded to the AI host only for a push or release session",
		"No private key for the git remote or for signing lives on the AI host",
		// The pull: no deploy key, no key of a deploy or release role on the
		// laptop, the release key on the authority host.
		"Releases reach it by pull",
		"the owner runs ah-fetch in his own session on the authority host",
		"So there is no deploy key, and the laptop holds no key of a deploy or release role",
		"the release signing key lives on the authority host, in a root-only folder, behind a passphrase",
		"This key does not sign authority-host releases. A release is signed on the authority host",
		"no key of the laptop is in it",
		"## Git: fetch and push",
		"git remote set-url origin https://GIT-HOST/OWNER/REPO.git",
		"git remote set-url --push origin ssh://git@GIT-HOST/OWNER/REPO.git",
		"is read-only: anonymous https when the repository is public",
		"ssh-add -c -t 30m -h AI-HOST -h 'AI-HOST>git@GIT-HOST' PUSH-KEY",
		"git config core.sshCommand 'ssh " + ahSSHOpts + " -o UserKnownHostsFile=/KNOWN-HOSTS-FILE'",
		"No ssh configuration file is read (-F /dev/null), so no IdentityFile, IdentityAgent or ProxyJump of yours applies",
		// The forwarding procedure of a push.
		"## Forwarding the agent for a push",
		"needs OpenSSH 8.9 or newer at both ends of every hop, client and server",
		"the AI host's sshd (which receives the forwarded agent) and its ssh",
		"the git host's sshd (which proves to the agent which host it is)",
		"ssh -o ControlMaster=no -o ControlPath=none -o ForwardAgent=~/.ssh/outward-agent.sock AI-HOST",
		"ssh -o ControlMaster=no -o ControlPath=none -A AI-HOST",
		"ForwardAgent ~/.ssh/outward-agent.sock ControlMaster no ControlPath none",
		"a login that reuses an existing master connection gets that master's forwarded agent",
		"accept a confirmation only right after you started the step that causes it",
		"Refuse any other prompt, and any prompt beyond that count, and treat it as an incident",
		"tear the forwarding down at once instead of waiting for -t",
		"SSH_AUTH_SOCK=~/.ssh/outward-agent.sock ssh-add -D",
		"and close the forwarded login (exit)",
		"with -h, every hop still needs OpenSSH 8.9 or newer, client and server",
		"## Signing commits and tags",
		"git config gpg.format ssh",
		"git config user.signingkey 'key::ssh-ed25519 AAAA...PUBLIC-KEY signing-key'",
		"the private part stays in the agent on the laptop",
		"ssh-add -c -t 30m SIGNING-KEY",
		"refuses it for any other signature",
		"Branch and tag protection on the git host is the owner's setting",
		"on a connection of its own (ControlMaster=no, ControlPath=none), and torn down when the step is done: ssh-add -D on the outward agent, then close the forwarded login",
		"A confirmation is accepted only right after the owner started the step that causes it; any other prompt is refused and treated as an incident",
		"## The cutover: from old keys to the laptop's",
		"Make the cutover once, for both keys",
		"Check the fingerprints.",
		"ssh-keygen -lf PUSH-KEY and ssh-keygen -lf SIGNING-KEY",
		// An exposed key is replaced by a distinct new keypair, never moved.
		"Such a key is exposed: it is replaced, never moved to the laptop.",
		"Make new, distinct keypairs on the laptop.",
		"ssh-keygen -t ed25519 -f PUSH-KEY and ssh-keygen -t ed25519 -f SIGNING-KEY",
		"never use one keypair for two roles", "two different fingerprints",
		// The release signers file is a key store of its own, and so is the AI
		// host's pin of the activation signer.
		"List what is trusted now, in every key store.", "There are three:",
		"the authority host's release signers: the file the switch policy names (allowed_signers in /etc/authority-host/switch-policy.json",
		"ssh-keygen -lf /etc/authority-host/allowed_signers",
		"It holds one key for the principal, the authority host's own release key",
		"the AI host's pin of the key that signs managed activation records, where the AI host has one",
		"restricted by namespaces= to that record's own namespace",
		"in the release signers file, only the key made on the authority host, never one of the laptop's",
		"remove the old deploy path of the host",
		"Withdraw the old trust.",
		"every line but the authority host's own key",
		// Git: revocation for current trust, recorded object ids for history.
		"Current trust:", "revoke the old signing key.", "git config gpg.ssh.revocationFile FILE",
		"git then refuses every signature it made, whatever date the signature claims",
		"Archival verification:", "before you revoke it, record the object ids of the commits and tags it signed",
		"git rev-parse TAG TAG^{commit}", "on a machine agents do not use",
		"Do not rely on valid-before in the allowed-signers file: git compares it with the signing time recorded in the object",
		"Check what remains usable once the laptop's keys are loaded.",
		"The authority host takes no login from an AI host at all",
		"must end with a timeout or Connection refused, never Permission denied",
		// The old key's rejection and the new key's acceptance in each verifier.
		"check the old key's rejection and the new key's acceptance in each verifier",
		"ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I PRINCIPAL -n authority-host-release -s SHA256SUMS.sig < SHA256SUMS",
		"The sums and signature of the last release the old key signed must now fail (Could not verify signature)",
		`must pass with Good "authority-host-release" signature for PRINCIPAL`,
		"a commit or tag signed with the old key does not verify (git verify-commit, git verify-tag), whatever its recorded date, and a new tag signed with the new key does",
		"What remains usable is the laptop's keys, through the forwarded agent, within their -h limits, one confirmation at a time.",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("docs/outward-keys.md does not say %q", want)
		}
	}
	// No deploy key is left in the page's rule, and the authority host's own
	// release key is never a laptop key.
	for _, gone := range []string{"DEPLOY-KEY", "DEPLOYUSER", "Check the fingerprints of all three keys", "the deploy driver", "deploy session"} {
		if strings.Contains(flat, gone) {
			t.Errorf("docs/outward-keys.md still says %q", gone)
		}
	}
	// valid-before is never offered as what keeps later signatures out.
	for _, bad := range []string{`keep an old signing key only with valid-before`, "none it makes after does", "for new operations"} {
		if strings.Contains(flat, bad) {
			t.Errorf("docs/outward-keys.md still says %q", bad)
		}
	}
	// The verifier the page checks is the one ah-switch runs: the same
	// namespace, and the principal given, never discovered.
	verify, err := os.ReadFile(filepath.Join(root(t), "internal/authorityhost/switcher/verify.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(verify), `const SignatureNamespace = "authority-host-release"`) ||
		!strings.Contains(string(verify), `"-Y", "verify", "-f", allowedSigners, "-I", principal, "-n", SignatureNamespace, "-s", signaturePath`) {
		t.Error("the switcher's verifier is not the ssh-keygen -Y verify -f FILE -I PRINCIPAL -n authority-host-release the page checks")
	}
	// The signing key is a literal, never a key file.
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "user.signingkey") && strings.Contains(line, "git config") && !strings.Contains(line, "key::") {
			t.Errorf("docs/outward-keys.md names a signing key file: %s", line)
		}
	}
	// Every ssh-add of a key the page loads asks for each use and expires.
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "ssh-add "); i >= 0 && strings.Contains(line, "-KEY") {
			load := line[i:]
			if !strings.Contains(load, " -t ") || (!strings.Contains(load, " -c ") && !strings.Contains(load, "-SK")) {
				t.Errorf("docs/outward-keys.md loads a key without -c or -t: %s", line)
			}
			if strings.Contains(load, "PUSH-KEY") && !strings.Contains(load, " -h ") {
				t.Errorf("docs/outward-keys.md loads the push key without -h: %s", line)
			}
		}
	}
	// Every connection of a login the page shows is a connection of its own.
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ssh ") && strings.HasSuffix(line, " AI-HOST") && !strings.Contains(line, "-o ControlMaster=no -o ControlPath=none") {
			t.Errorf("docs/outward-keys.md makes a login that may reuse a shared connection: %s", line)
		}
	}
	ahPlaceholdersOnly(t, "docs/outward-keys.md", string(data))
}

// ahBootUnit is the unit that runs ah-switch boot at every boot.
const ahBootUnit = "deploy/authority-host/bootstrap/ah-switch-boot.service"

// ahUnitKeys reads a systemd unit file into its sections' keys, each with
// its values in order. Comments and blank lines are skipped.
func ahUnitKeys(t *testing.T, text string) map[string][]string {
	t.Helper()
	keys := map[string][]string{}
	section := ""
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = strings.Trim(line, "[]")
		default:
			k, v, ok := strings.Cut(line, "=")
			if !ok || section == "" {
				t.Fatalf("%s line %d is neither a section nor KEY=VALUE: %q", ahBootUnit, i+1, line)
			}
			k = section + "." + strings.TrimSpace(k)
			keys[k] = append(keys[k], strings.TrimSpace(v))
		}
	}
	return keys
}

// TestAuthorityHostBootUnit checks the unit of ah-switch boot: a oneshot
// that stays active, runs the installed switch's boot verb as root, and
// fails closed (no condition skips it, no exit status but 0 is success,
// nothing restarts it, its failure is the switch's, which leaves the
// inhibit); it runs after what the health check and the no-AI check need
// (the front end, the firewall, the network), and no service is ordered
// after it, since the reload list it runs starts the decision services
// (an ordering would deadlock that reload). The manual says how the owner
// installs and enables it, and no script installs or enables it.
func TestAuthorityHostBootUnit(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ahBootUnit))
	if err != nil {
		t.Fatal(err)
	}
	keys := ahUnitKeys(t, string(data))
	one := func(key, want string) {
		t.Helper()
		if got := keys[key]; len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want exactly %q", key, got, want)
		}
	}
	one("Service.Type", "oneshot")
	one("Service.RemainAfterExit", "yes")
	one("Service.ExecStart", "/usr/local/sbin/ah-switch boot")
	one("Install.WantedBy", "multi-user.target")
	after := map[string]bool{}
	for _, v := range keys["Unit.After"] {
		for _, u := range strings.Fields(v) {
			after[u] = true
		}
	}
	for _, u := range []string{"local-fs.target", "network.target", "nftables.service", "caddy.service"} {
		if !after[u] {
			t.Errorf("Unit.After lacks %s, which the health check or the no-AI check needs", u)
		}
	}
	if got := keys["Service.TimeoutStartSec"]; len(got) != 1 || got[0] != "15min" {
		t.Errorf("Service.TimeoutStartSec = %q, want 15min: the no-AI check alone may take 5 minutes and the health window 1", got)
	}
	for key := range keys {
		name := key[strings.Index(key, ".")+1:]
		switch {
		case strings.HasPrefix(name, "Condition"), strings.HasPrefix(name, "Assert"):
			t.Errorf("%s: a condition would skip the unit, which then counts as started", key)
		case name == "SuccessExitStatus", name == "Restart", name == "RestartSec":
			t.Errorf("%s: a failed boot must stay a failure", key)
		case name == "User", name == "Group", name == "DynamicUser":
			t.Errorf("%s: ah-switch boot runs as root", key)
		case name == "Before", name == "Requires", name == "Wants", name == "BindsTo", name == "Requisite", name == "PartOf":
			t.Errorf("%s: no unit is ordered after this one or pulled in by it; the reload list starts the decision services", key)
		case strings.HasPrefix(name, "ExecStart") && name != "ExecStart", strings.HasPrefix(name, "ExecStop"):
			t.Errorf("%s: the unit runs ah-switch boot and nothing else", key)
		case name == "DefaultDependencies":
			t.Errorf("%s: the default dependencies stay", key)
		}
	}
	for _, private := range []string{"/home/", "/root/", "@", ".invalid"} {
		if strings.Contains(string(data), private) {
			t.Errorf("%s holds %q", ahBootUnit, private)
		}
	}
	for _, script := range []string{ahBootstrapScript, ahDeployScript} {
		text, err := os.ReadFile(filepath.Join(root(t), script))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), "ah-switch-boot") {
			t.Errorf("%s names the boot unit: only the owner installs and enables it", script)
		}
	}
	readme, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	flat := ahFlat(string(readme))
	i := strings.Index(flat, "#### Boot requalification")
	j := strings.Index(flat, "### The journal and recover")
	if i < 0 || j < i {
		t.Fatal("README.md lacks the Boot requalification subsection under The decision inhibit")
	}
	boot := flat[i:j]
	for _, want := range []string{
		ahBootUnit,
		"install -o root -g root -m 0644 /root/ah-bootstrap/ah-switch-boot.service /etc/systemd/system/ah-switch-boot.service",
		"systemctl enable ah-switch-boot.service",
		"ah-switch-boot.service to units.allow",
		"no decision-capable service is enabled to start on its own",
		"would deadlock",
	} {
		if !strings.Contains(boot, want) {
			t.Errorf("README.md, Boot requalification, does not say %q", want)
		}
	}
	sum := strings.Index(boot, "sha256sum /root/ah-bootstrap/ah-switch-boot.service")
	inst := strings.Index(boot, "install -o root")
	enable := strings.Index(boot, "systemctl enable")
	if sum < 0 || inst < sum || enable < inst {
		t.Errorf("README.md does not hash the root-owned copy of the unit before it is installed and enabled (positions %d %d %d)", sum, inst, enable)
	}
}
