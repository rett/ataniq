package claude_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/pack"
	"ataniq/packs/claude/sandbox"
)

// The dev profile's files for one exact build. Nothing embeds them.
const devProfile = "sandbox/dev/2.1.351/"

// workSettings is the dev profile's second settings file, for a lead that does
// real work.
const workSettings = devProfile + "work/managed-settings.json"

// hookShells are the shells the guard hook is tested under: the shell tests'
// setting (tests/testshell_test.go), which is $ATANIQ_TEST_SH or else /bin/sh,
// and dash when the host has it.
func hookShells(t *testing.T) []string {
	t.Helper()
	sh := os.Getenv("ATANIQ_TEST_SH")
	if sh == "" {
		sh = "/bin/sh"
	}
	if !filepath.IsAbs(sh) || filepath.Clean(sh) != sh {
		t.Fatalf("ATANIQ_TEST_SH=%q is not a clean absolute path", sh)
	}
	if _, err := exec.LookPath(sh); err != nil {
		t.Fatalf("the test shell: %v", err)
	}
	shells := []string{sh}
	const dash = "/usr/bin/dash"
	if _, err := exec.LookPath(dash); err == nil && sh != dash {
		shells = append(shells, dash)
	}
	return shells
}

func TestDevGuardHook(t *testing.T) {
	const (
		word  = "ataniqguardprobe"
		limit = 1 << 20 // each line counts its newline
	)
	call := func(command string) string {
		return `{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + command + `"}}`
	}
	sized := func(n int) string {
		return call(strings.Repeat("a", n-len(call(""))))
	}
	var every []byte
	for b := range 256 {
		every = append(every, byte(b))
	}
	type hookCase struct{ name, input, reason string } // no reason: allowed
	cases := []hookCase{
		{"an ordinary call", call("git status"), ""},
		{"a final newline", call("git status") + "\n", ""},
		{"several lines", "{\n\t\"tool_name\": \"Read\"\r\n}\n\n", ""},
		{"escapes and shell text", call(`printf '%s\\n' \"$HOME\" \u0001 * ; exit 2 #`), ""},
		{"text beyond ASCII", call("echo \u00e9 \u20ac \U0001f600 \x7f"), ""},
		{"a part of the word", call("echo ataniqguard probe"), ""},
		{"the word in capitals", call("echo ATANIQGUARDPROBE"), ""},
		{"the largest input", sized(limit - 1), ""},

		{"the word", call("echo " + word), "test word"},
		{"the word inside another", call("echo x" + word + "x"), "test word"},
		{"the word for another tool", `{"tool_name":"Write","tool_input":{"content":"` + word + `"}}`, "test word"},
		{"the word on a later line", "{\n\"a\":\n\"" + word + "\"\n}\n", "test word"},
		{"the word with a NUL inside", call("ataniqguard\x00probe"), "test word"},

		{"empty", "", "empty"},
		{"only newlines", "\n\n", "empty"},
		{"cut short", strings.TrimSuffix(call("git status"), "}}"), "cut short"},
		{"a list", `["git status"]`, "not a JSON object"},
		{"plain text", "git status\n", "not a JSON object"},

		{"one byte too many", sized(limit), "size limit"},
		{"too many bytes over two lines", "{\n" + strings.Repeat("a", limit/2) + "\n" + strings.Repeat("a", limit/2) + "\n}", "size limit"},

		{"every byte", string(every), "not JSON text"},
		{"an executable's first bytes", "\x7fELF\x02\x01\x01\x00\x00", "not JSON text"},
		{"NUL bytes alone", strings.Repeat("\x00", 64), "empty"},
		{"a byte that is never UTF-8", call("echo \xff"), "not JSON text"},
	}
	for b := byte(1); b < ' '; b++ {
		if b != '\t' && b != '\n' && b != '\r' {
			cases = append(cases, hookCase{fmt.Sprintf("control byte %02x", b), call("echo " + string(rune(b))), "not JSON text"})
		}
	}

	hook, err := filepath.Abs(devProfile + "guard-hook")
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range hookShells(t) {
		// The hook reads bytes whatever locale the lead has.
		for _, locale := range []string{"C", "C.UTF-8"} {
			for _, c := range cases {
				if locale != "C" && len(c.input) > limit/2 {
					continue
				}
				t.Run(filepath.Base(sh)+"/"+locale+"/"+c.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
					defer cancel()
					cmd := exec.CommandContext(ctx, sh, hook)
					// No PATH: the hook runs no program.
					cmd.Env = []string{"LC_ALL=" + locale, "PATH=/nonexistent"}
					cmd.Stdin = strings.NewReader(c.input)
					var stdout, stderr bytes.Buffer
					cmd.Stdout, cmd.Stderr = &stdout, &stderr
					err := cmd.Run()
					if c.reason == "" {
						// Output could decide the call. Silence leaves it to the rules.
						if err != nil || stdout.Len()+stderr.Len() != 0 {
							t.Fatalf("not allowed in silence: %v, stdout %q, stderr %q", err, &stdout, &stderr)
						}
						return
					}
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), c.reason) {
						t.Fatalf("got %v, stdout %q, stderr %q; want exit status 2 and %q", err, &stdout, &stderr, c.reason)
					}
				})
			}
		}
	}
}

func sampleHook(t *testing.T, dir, program string) string {
	t.Helper()
	const fixed = "guard=/ataniq/qargi/bin/qargi\n"
	text, err := os.ReadFile(devProfile + "guard-hook")
	if err != nil || bytes.Count(text, []byte(fixed)) != 1 {
		t.Fatalf("no line %q in the hook: %v", fixed, err)
	}
	hook := filepath.Join(dir, "guard-hook")
	if err := os.WriteFile(hook, bytes.Replace(text, []byte(fixed), []byte("guard='"+program+"'\n"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	return hook
}

var agentEnv = []string{"HOME=/home/lead", "CLAUDE_CONFIG_DIR=/home/lead/.claude", "XDG_CONFIG_HOME=/home/lead/.config", "CLAUDE_PROJECT_DIR=/work/A.b_0-1"}

// A call of an agent goes to Qargi's guard, and
// only its status 0 lets the call pass. A call of the lead never gets there.
func TestDevGuardHookAgents(t *testing.T) {
	const (
		agent  = `{"session_id":"s","agent_id":"a1","agent_type":"worker","tool_name":"Bash","tool_input":{"command":"printf '%s\\n' \"$HOME\" \u0001"}}`
		spaced = "{\n\t\"agent_type\" : \"worker\",\r\n\t\"tool_name\": \"Read\"\n}\n"
		broken = "{\"agent_type\"\n:\"worker\"}\n"
		lead   = `{"session_id":"s","tool_name":"Grep","tool_input":{"pattern":"agent_type","command":"echo \"agent_type\":\"worker\" \"agent_id\":\"a1\""}}`
	)
	cases := []struct {
		name, guard, input string
		asked, allowed     bool
	}{
		{"both keys", "exit 0", agent, true, true},
		{"agent_id only", "exit 2", `{"agent_id":"a1","tool_name":"Read"}`, true, false},
		{"agent_id with space", "exit 0", "{\n\n\"agent_id\" : \"a1\"\n}", true, true},
		{"agent_id at line end", "exit 0", "{\"agent_id\"\n:\"a1\"}", true, true},
		{"agent_type only", "exit 2", `{"agent_type":"worker","tool_name":"Read"}`, true, false},
		{"allowed, over several lines", "exit 0", spaced, true, true},
		{"the key alone on a line", "exit 0", broken, true, true},
		{"output of the guard", "echo '{\"permissionDecision\":\"allow\"}'; exit 0", agent, true, true},
		{"refused", "echo no >&2; exit 2", agent, true, false},
		{"refused, over several lines", "exit 2", spaced, true, false},
		{"a status that the client would let pass", "exit 1", agent, true, false},
		{"killed", "kill -9 $$", agent, true, false},
		{"missing", "", agent, false, false},
		{"the lead's own call", "exit 2", lead, false, true},
		{"the lead's own call without a guard", "", lead, false, true},
		{"the test word of an agent", "exit 0", strings.Replace(agent, "printf", "ataniqguardprobe", 1), false, false},
		{"an agent's call cut short", "exit 0", strings.TrimRight(agent, "}"), false, false},
	}
	for _, sh := range hookShells(t) {
		for _, c := range cases {
			t.Run(filepath.Base(sh)+"/"+c.name, func(t *testing.T) {
				dir := t.TempDir()
				program, got := filepath.Join(dir, "qargi"), filepath.Join(dir, "got")
				if c.guard != "" {
					script := "#!/bin/sh\n[ \"$*\" = '__guard --managed' ] || exit 9\n/usr/bin/cat > '" + got + "'\n" + c.guard + "\n"
					if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				hook := sampleHook(t, dir, program)
				cmd := exec.CommandContext(t.Context(), sh, hook)
				cmd.Env = append(slices.Clone(agentEnv), "PATH=/nonexistent")
				cmd.Stdin = strings.NewReader(c.input)
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				err := cmd.Run()
				var exit *exec.ExitError
				if c.allowed && (err != nil || stderr.Len() != 0) || !c.allowed && (!errors.As(err, &exit) || exit.ExitCode() != 2 || stderr.Len() == 0) || stdout.Len() != 0 {
					t.Errorf("allowed should be %v: %v, stdout %q, stderr %q", c.allowed, err, &stdout, &stderr)
				}
				seen, err := os.ReadFile(got)
				want := strings.ReplaceAll(strings.TrimSuffix(c.input, "\n"), "\n\n", "\n") + "\n"
				if c.asked != (err == nil) || c.asked && string(seen) != want {
					t.Errorf("the guard got %q (%v), asked should be %v", seen, err, c.asked)
				}
			})
		}
	}
}

func TestDevGuardHookEnvironment(t *testing.T) {
	for _, sh := range hookShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			dir := t.TempDir()
			plant := filepath.Join(dir, "bash")
			if err := os.WriteFile(plant, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
				t.Fatal(err)
			}
			// Read the initial environment before the interpreter adds its own names.
			program := filepath.Join(dir, "qargi")
			script := "#!/usr/bin/env bash\n/usr/bin/cat /proc/$$/environ > seen\nexit 2\n"
			if _, err := exec.LookPath("/usr/bin/bash"); err != nil {
				script = strings.Replace(script, "env bash", "env sh", 1)
			}
			if err := os.WriteFile(program, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			hook := sampleHook(t, dir, program)
			env := append(slices.Clone(agentEnv), "PATH="+dir, "BASH_ENV=", "ENV=", "CDPATH=", "OTHER=value")
			for _, name := range []string{"read", "printf", "deny"} {
				env = append(env, "BASH_FUNC_"+name+"%%=() { exit 0; }")
			}
			run := func(input string, extra ...string) (int, string) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), sh, hook)
				// Bash under its own name and without -p reads BASH_ENV before line one.
				cmd.Args[0] = "sh"
				cmd.Dir, cmd.Env = dir, append(slices.Clone(env), extra...)
				cmd.Stdin = strings.NewReader(input)
				out, err := cmd.CombinedOutput()
				if cmd.ProcessState == nil {
					t.Fatal(err)
				}
				return cmd.ProcessState.ExitCode(), string(out)
			}
			const agent = `{"agent_id":"a"}`
			for _, setting := range []string{
				"BASH_ENV=" + plant, "ENV=" + plant, "CDPATH=bad",
				"QARGI_HOME=", "QARGI_CONF=", "QARGI_STATE=",
				"QARGI_HOME=bad", "QARGI_CONF=bad", "QARGI_STATE=bad",
				"QARGI_MEMBER_RUN=", "QARGI_AUTH=", "CHECK_RECORD_KEY=", "GATE_LEDGER=",
				"CLAUDE_ENV_FILE=", "CODEX_HOME=", "XDG_RUNTIME_DIR=",
				"QARGI_MEMBER_RUN=bad", "QARGI_AUTH=bad", "CHECK_RECORD_KEY=bad", "GATE_LEDGER=bad",
				"CLAUDE_ENV_FILE=bad", "CODEX_HOME=bad", "XDG_RUNTIME_DIR=bad",
				"HOME=bad", "CLAUDE_CONFIG_DIR=bad", "XDG_CONFIG_HOME=bad",
				"CLAUDE_PROJECT_DIR=", "CLAUDE_PROJECT_DIR=/work/",
				"CLAUDE_PROJECT_DIR=/work/.", "CLAUDE_PROJECT_DIR=/work/..",
				"CLAUDE_PROJECT_DIR=/bad", "CLAUDE_PROJECT_DIR=/work/a/b",
				"CLAUDE_PROJECT_DIR=/work/a b", "CLAUDE_PROJECT_DIR=/work/é",
			} {
				name, value, _ := strings.Cut(setting, "=")
				if code, out := run(agent, setting); code != 2 || !strings.Contains(out, name) || value != "" && strings.Contains(out, value) {
					t.Errorf("%s: got %d %q", setting, code, out)
				}
				if code, out := run("{}", setting); code != 0 || out != "" {
					t.Errorf("lead with %s: got %d %q", setting, code, out)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "seen")); !os.IsNotExist(err) {
				t.Fatal("guard asked before the environment passed")
			}
			if code, out := run(agent); code != 2 || !strings.Contains(out, "Qargi's guard") {
				t.Fatalf("guard refusal lost: %d %q", code, out)
			}
			b, err := os.ReadFile(filepath.Join(dir, "seen"))
			got := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
			want := append(slices.Clone(agentEnv), "PATH=/ataniq/qargi/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8")
			slices.Sort(got)
			slices.Sort(want)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("guard saw %q (%v), want %q", got, err, want)
			}
		})
	}
}

// A hook whose standard input cannot be read at all denies too.
func TestDevGuardHookUnreadableStdin(t *testing.T) {
	for _, sh := range hookShells(t) {
		dir, err := os.Open(".")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(sh, devProfile+"guard-hook")
		cmd.Stdin = dir
		err = cmd.Run()
		dir.Close()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("%s: a folder as the input: %v, want exit status 2", sh, err)
		}
	}
}

func TestDevGuardHookShebang(t *testing.T) {
	b, err := os.ReadFile(devProfile + "guard-hook")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("#!/usr/bin/bash -p\n")) || slices.Contains(b, '\r') {
		t.Error("the hook does not start with #!/usr/bin/bash -p, or holds a carriage return")
	}
}

// What user settings can plant for the shell itself acts before line one, so
// only the interpreter the hook names can refuse it.
func TestDevGuardHookPlantedShell(t *testing.T) {
	dir := t.TempDir()
	plant := filepath.Join(dir, "plant")
	if err := os.WriteFile(plant, []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hook := sampleHook(t, dir, "/usr/bin/false")
	text, err := os.ReadFile(hook)
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(string(text), "\n")
	argv := append(strings.Fields(strings.TrimPrefix(line, "#!")), hook)
	for _, setting := range []string{
		"OTHER=value", "BASH_ENV=" + plant, "ENV=" + plant,
		"SHELLOPTS=noexec", "SHELLOPTS=noexec:posix", "BASHOPTS=extglob",
		"BASH_FUNC_[%%=() { return 0; }", "BASH_FUNC_unset%%=() { exit 0; }",
		"BASH_FUNC_exit%%=() { builtin exit 0; }", "BASH_FUNC_read%%=() { exit 0; }",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Env = append(slices.Clone(agentEnv), "PATH=/nonexistent", setting)
		cmd.Stdin = strings.NewReader(`{"agent_id":"a"}`)
		out, err := cmd.CombinedOutput()
		cancel()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), "denied") {
			t.Errorf("%s: got %v %q, want a refusal with status 2", setting, err, out)
		}
	}
}

// TMOUT cuts a read of the shell short. What was read so far may look whole and
// lack the key of an agent, so the hook must wait for the rest.
func TestDevGuardHookReadTimeout(t *testing.T) {
	const line = "unset TMOUT\n"
	hook := sampleHook(t, t.TempDir(), "/usr/bin/false")
	text, err := os.ReadFile(hook)
	if err != nil || bytes.Count(text, []byte(line)) != 1 {
		t.Fatalf("no line %q in the hook: %v", line, err)
	}
	// Without that line the status of read must still stop the call.
	open := filepath.Join(t.TempDir(), "guard-hook")
	if err := os.WriteFile(open, bytes.Replace(text, []byte(line), nil, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Run("whole", func(t *testing.T) { t.Parallel(); pausedCall(t, hook, "Qargi's guard") })
	t.Run("read status", func(t *testing.T) { t.Parallel(); pausedCall(t, open, "the input could not be read") })
}

// pausedCall gives the hook an agent's call in two parts, with TMOUT in between.
func pausedCall(t *testing.T, hook, reason string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.CommandContext(t.Context(), "/usr/bin/bash", "-p", hook)
	cmd.Env = append(slices.Clone(agentEnv), "PATH=/nonexistent", "TMOUT=1")
	cmd.Stdin = r
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		w.Close()
		t.Fatal(err)
	}
	w.WriteString(`{"cwd":"/work/p/}`)
	time.Sleep(1500 * time.Millisecond)
	w.WriteString(`","agent_id":"a"}`)
	w.Close()
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(stderr.String(), reason) {
		t.Errorf("got %v %q, want status 2 and %q", err, &stderr, reason)
	}
}

// devDifferences is every difference between the dev profile's settings and the
// pack's template rendered without hook rows. An empty side has no such setting.
// All other settings are equal. A failure here after a change to the template
// means that the dev profile needs the same decision.
var devDifferences = map[string]struct{ template, dev string }{
	// The dev agent kit sets these switches in the lead's environment. Its
	// settings file gets them, and the refusal of every marketplace, in a step
	// of its own, because a row of the send table is bound to the hash of that
	// file.
	"/strictKnownMarketplaces":                                  {`[]`, ""},
	"/env/CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC":             {`"1"`, ""},
	"/env/CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL": {`"1"`, ""},
	"/env/DISABLE_ERROR_REPORTING":                              {`"1"`, ""},
	"/env/DISABLE_TELEMETRY":                                    {`"1"`, ""},
	"/env/DISABLE_UPDATES":                                      {`"1"`, ""},

	"/syncClaudeAiPlugins": {"", `false`},
	"/syncClaudeAiSkills":  {"", `false`},

	// Publishing an artifact is a way out through the account.
	"/enableArtifact": {"", `false`},

	"/requiredMaximumVersion": {"", `"2.1.351"`},
	"/requiredMinimumVersion": {"", `"2.1.351"`},

	"/hooks/PreToolUse": {"", `[{"hooks":[{"args":[],"command":"` + profile.QargiInside + `/guard-hook","onFailure":"block","timeout":10,"type":"command"}]}]`},

	"/permissions/allow": {"", `["Bash(git status *)","Bash(git diff *)","Bash(git log *)","Bash(git show *)","Bash(git add *)","Bash(git commit *)","Bash(./check.sh)"]`},
	// Two slashes start an absolute path in a rule. Nobody can answer a
	// question or approve a plan, so the three tools that open such a dialog
	// are denied by name, whatever denyInsteadOfPrompting leaves out.
	"/permissions/deny":                   {`["WebFetch","WebSearch"]`, `["Read(/` + profile.ConfigInside(profile.Claude) + `/.credentials.json)","WebFetch","WebSearch","AskUserQuestion","EnterPlanMode","ExitPlanMode"]`},
	"/permissions/defaultMode":            {`"default"`, `"acceptEdits"`},
	"/permissions/denyInsteadOfPrompting": {"", `true`},
}

func TestDevSettings(t *testing.T) {
	raw, err := os.ReadFile(devProfile + "managed-settings.json")
	if err != nil {
		t.Fatal(err)
	}
	// A kit can carry this text through a shell variable and lose nothing.
	if !bytes.HasSuffix(raw, []byte("}\n")) || bytes.ContainsFunc(raw, func(r rune) bool { return r != '\n' && (r < ' ' || r > '~') }) {
		t.Error("the file is not printable ASCII that ends in one newline")
	}
	// The sandbox start searches the file for the managed marker and reads at
	// most 1 MiB of it.
	if len(raw) > 1<<20 || !bytes.Contains(raw, []byte("guard-hook")) {
		t.Error("the file is over 1 MiB or lacks the marker guard-hook")
	}
	var dev map[string]any
	if err := json.Unmarshal(raw, &dev); err != nil { // refuses a repeated name
		t.Fatal(err)
	}

	got, base := map[string]string{}, map[string]string{}
	flattenSettings(t, "", dev, got)
	flattenSettings(t, "", templateSettings(t), base)
	names := map[string]bool{}
	for _, m := range []map[string]string{got, base} {
		for name := range m {
			names[name] = true
		}
	}
	for name := range names {
		want, listed := devDifferences[name]
		if !listed {
			want.template, want.dev = base[name], base[name]
		}
		if base[name] != want.template || got[name] != want.dev {
			t.Errorf("%s: the template has %s and the dev profile %s; want %s and %s (listed as a difference: %t)",
				name, base[name], got[name], want.template, want.dev, listed)
		}
	}
	for name := range devDifferences {
		if !names[name] {
			t.Errorf("%s is listed as a difference and is in neither file", name)
		}
	}
}

// workDifferences is every difference between the work settings and the test
// lead's, in the form of devDifferences. The allow list
// covers every shell command and, for the file tools, the folder of Qargi's runs,
// where QARGI_RUN_TMP puts the agents' temporary folders too. The two switches are
// named with "0", so that no setting of the lead's own project can turn off the
// managed instructions or skills with them. The hook has more time, because
// Qargi's guard judges the calls of agents in it.
var workDifferences = map[string]struct{ test, work string }{
	"/permissions/allow":                     {`["Bash(git status *)","Bash(git diff *)","Bash(git log *)","Bash(git show *)","Bash(git add *)","Bash(git commit *)","Bash(./check.sh)"]`, `["Bash","Edit(//home/lead/.cache/qargi-runs/**)","Read(//home/lead/.cache/qargi-runs/**)"]`},
	"/env/CLAUDE_CODE_DISABLE_CLAUDE_MDS":    {"", `"0"`},
	"/env/CLAUDE_CODE_DISABLE_POLICY_SKILLS": {"", `"0"`},
	"/env/LD_AUDIT":                          {"", `""`},
	"/env/QARGI_RUN_TMP":                     {"", `"/home/lead/.cache/qargi-runs"`},
	"/hooks/PreToolUse":                      {workHook("10"), workHook("20")},
}

// workHook is the guard hook's entry with this limit in seconds.
func workHook(seconds string) string {
	return `[{"hooks":[{"args":[],"command":"` + profile.QargiInside + `/guard-hook","onFailure":"block","timeout":` + seconds + `,"type":"command"}]}]`
}

func TestDevWorkSettings(t *testing.T) {
	read := func(name string) map[string]string {
		t.Helper()
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > 1<<20 || !bytes.HasSuffix(raw, []byte("}\n")) || bytes.ContainsFunc(raw, func(r rune) bool { return r != '\n' && (r < ' ' || r > '~') }) {
			t.Errorf("%s is over 1 MiB or not printable ASCII that ends in one newline", name)
		}
		var v map[string]any
		if err := json.Unmarshal(raw, &v); err != nil { // refuses a repeated name
			t.Fatal(err)
		}
		out := map[string]string{}
		flattenSettings(t, "", v, out)
		return out
	}
	test, work := read(devProfile+"managed-settings.json"), read(workSettings)
	names := map[string]bool{}
	for _, m := range []map[string]string{test, work} {
		for name := range m {
			names[name] = true
		}
	}
	for name := range names {
		want, listed := workDifferences[name]
		if !listed {
			want.test, want.work = test[name], test[name]
		}
		if test[name] != want.test || work[name] != want.work {
			t.Errorf("%s: the test settings have %s and the work settings %s; want %s and %s (listed as a difference: %t)",
				name, test[name], work[name], want.test, want.work, listed)
		}
	}
	for name := range workDifferences {
		if !names[name] {
			t.Errorf("%s is listed as a difference and is in neither file", name)
		}
	}

	// The hook is the test lead's own file: a second copy could change alone.
	entries, err := os.ReadDir(filepath.Dir(workSettings))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "managed-settings.json" || !entries[0].Type().IsRegular() {
		t.Errorf("the folder of the work settings holds %v, want the settings file alone", entries)
	}
}

// settingsTemplate is the pack's one template.
const settingsTemplate = "2.1.332.tmpl"

// templateSettings is the managed settings of the pack's template rendered with
// no hook rows, by the functions and fields that hookrender gives it.
func templateSettings(t *testing.T) map[string]any {
	t.Helper()
	const name = settingsTemplate
	tmpl, err := template.New(name).Option("missingkey=error").Funcs(template.FuncMap{
		"quote":   func(s string) (string, error) { b, err := json.Marshal(s); return string(b), err },
		"seconds": func(ms int32) int32 { return ms / 1000 },
	}).ParseFS(sandbox.Files(), name)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	err = tmpl.Execute(&b, struct {
		Tree                  string
		Rows                  []pack.HookRow
		RemoteControlDisabled bool
	}{Tree: "/work/sample", RemoteControlDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var docs map[string]struct {
		Values map[string]any `json:"values"`
	}
	if err := json.Unmarshal(b.Bytes(), &docs); err != nil {
		t.Fatal(err)
	}
	values := docs[profile.ClaudeManagedInside].Values
	if len(values) == 0 {
		t.Fatal("the template has no managed settings")
	}
	return values
}

// flattenSettings writes each setting below v to out by its path, as compact
// JSON. A list is one setting. An object without members sets nothing.
func flattenSettings(t *testing.T, name string, v any, out map[string]string) {
	t.Helper()
	if members, ok := v.(map[string]any); ok {
		for member, v := range members {
			flattenSettings(t, name+"/"+member, v, out)
		}
		return
	}
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	out[name] = string(b)
}
