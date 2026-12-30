package tests

// The checks of the authority host's pull helper, share/ah-fetch, run by
// TestAuthorityHostFetch. The helper runs in its test mode, `--root DIR`:
// every host path is below DIR, and its tools are the ones in DIR/usr/bin,
// links to the real coreutils and recording stubs for what a test must never
// start for real: systemd-run and systemctl, mount and umount, sftp,
// ssh-keygen and the installed switch. The stub of systemd-run runs the
// unit's steps as the real one would (the probe, then the gate with the
// helper's FIFO as its input) and keeps systemd's record of them for the
// stub of systemctl show, but keeps no sandbox. The stubs record their
// arguments in one file, one whole line per call (ahfRec), so the order of
// the calls is checked. The test needs no root, no network and no terminal.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	ahfScript = "deploy/authority-host/share/ah-fetch"
	ahfID     = "0017-ab12cd3"
	// ahfHost is the AI host's address (192.0.2.0/24 is a documentation
	// range): the helper takes an address, never a name.
	ahfHost = "192.0.2.10"
	// ahfMaxCode is the most lines of code (comments and blank lines apart)
	// the thin helper may have.
	ahfMaxCode = 260
	// ahfGuideStep is the heading of DEPLOY.md whose step installs the
	// helper by hand, named by its notice after a switch.
	ahfGuideStep = "2. Set the host up, once: bootstrap, dry then apply"
	// ahfStatus is the /proc/self/status the unit's probe reads: what a unit
	// sandboxed as asked shows.
	ahfStatus = "Name:\tsh\nNoNewPrivs:\t1\nSeccomp:\t2\nSeccomp_filters:\t1\nCapEff:\t0000000000000000\nCapBnd:\t0000000000000000\n"
	// ahfArchive stands for the release archive on the AI host; the stub of
	// the switch never parses it.
	ahfArchive = "release archive of " + ahfID + "\x1b[2J\n"
)

// ahfRec is the recording functions of the stubs: put TEXT adds the line TEXT
// to the calls, rec NAME ARG... the line of a call. Two stubs can run at the
// same time (the unit's and the one the helper runs meanwhile), and a shell
// may write a long line in parts, so a line is written under an exclusive
// lock on the calls file: no line has a part of another's in it, however long
// it is. The lock is flock's, on a descriptor that is open only while put
// runs, so the kernel drops it when a stub is killed. Both functions return
// only when the line is in the file: what a stub starts or lets go on after
// them comes later in the calls.
const ahfRec = `put() { { flock 9 && printf '%s\n' "$1" >&9; } 9>>'@CALLS@' || { printf '%s: not recorded: %s\n' "$0" "$1" >&2; exit 96; }; }
rec() { r=$1; shift; for a in "$@"; do r="$r [$a]"; done; put "$r"; }
`

const (
	ahfStubSystemdRun = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `rec systemd-run "$@"
t=no; [ -t 0 ] && t=yes
put "systemd-run-stdin tty=$t"
unit='' pre=''
while [ $# -gt 0 ]; do
  case $1 in
    --unit=*) unit=${1#--unit=} ;;
    -p)
      shift
      case $1 in
        LoadCredential=*) c=${1#LoadCredential=}; mkdir -p "$CTL/cred"; cat "${c#*:}" >"$CTL/cred/${c%%:*}" || exit 1 ;;
        ExecStartPre=+*) pre="$pre${1#ExecStartPre=+}
" ;;
        ExecStartPre=*) pre="$pre${1#ExecStartPre=}
" ;;
      esac
      ;;
    --) shift; break ;;
  esac
  shift
done
echo "$unit" >"$CTL/unit"
echo activating >"$CTL/state"
# ctl/show is the record systemctl show prints, as systemd keeps it: the
# unit's state, then one ExecStartPre record per step (ctl/pre.N), first not
# yet run, then with its pid and exit status once it ran. A collected unit
# has none.
show() { { printf 'ActiveState=%s\nSubState=%s\n' "$1" "$2"; cat "$CTL"/pre.* 2>/dev/null; } >"$CTL/show"; }
record() { printf 'ExecStartPre={ path=%s ; argv[]=%s ; ignore_errors=no ; start_time=[%s] ; stop_time=[%s] ; pid=%s ; code=%s ; status=%s }\n' "${2%% *}" "$2" "$3" "$3" "$4" "$5" "$6" >"$CTL/pre.$1"; }
n=0
printf '%s' "$pre" | while IFS= read -r line; do n=$((n + 1)); record "$n" "$line" n/a 0 '(null)' 0/0; done
show activating start-pre
n=0
printf '%s' "$pre" | while IFS= read -r line; do
  n=$((n + 1))
  sh -c "$line" </dev/null & p=$!
  wait "$p"; r=$?
  record "$n" "$line" 'Mon 2026-11-30 10:00:00 UTC' "$p" exited "$r"
  [ "$r" = 0 ] || exit 1
done || { echo failed >"$CTL/state"; show failed failed; exit 1; }
echo active >"$CTL/state"
show active running
CREDENTIALS_DIRECTORY=$CTL/cred
export CREDENTIALS_DIRECTORY
# A background command of a shell without job control gets /dev/null as
# its stdin before its own redirections (POSIX; dash does this, bash does
# not), so <&0 would read /dev/null: keep the real stdin on fd 3 first.
exec 3<&0
"$@" <&3 3<&- &
m=$!
echo "$m" >"$CTL/main.pid"
# ctl/unit-life: the unit ends after that many seconds, its gate still
# waiting for its byte.
[ ! -f "$CTL/unit-life" ] || { sleep "$(cat "$CTL/unit-life")"; kill "$m"; } 2>/dev/null &
wait "$m"
rc=$?
echo inactive >"$CTL/state"
rm -f "$CTL"/pre.*
show inactive dead
exit $rc
`
	ahfStubSystemctl = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `case $1 in
  --version) printf 'systemd %s (%s.1-1-test)\n+PAM +AUDIT\n' "$(cat "$CTL/systemd-version" 2>/dev/null || echo 262)" x; exit 0 ;;
  is-active) if [ -f "$CTL/stuck" ]; then echo active; else cat "$CTL/state" 2>/dev/null || echo inactive; fi; exit 0 ;;
  # show prints the fields of ctl/show-pin when a test pins them, else the
  # record the stub of systemd-run keeps (active, running and the probe's
  # record with status=0 once the probe passed); its last arguments are in
  # ctl/show-args. A pinned record is of a unit that was started: show waits
  # for the unit's gate (ctl/main.pid) before it prints one, so that the
  # helper never goes on while the stub of systemd-run still records its
  # call. For a unit that has not started in a minute the pin does not count.
  show)
    printf '%s\n' "$*" >"$CTL/show-args"
    i=0; while [ -f "$CTL/show-pin" ] && [ ! -f "$CTL/main.pid" ] && [ "$i" -lt 600 ]; do sleep 0.1; i=$((i + 1)); done
    if [ -f "$CTL/show-pin" ] && [ -f "$CTL/main.pid" ]; then cat "$CTL/show-pin"; else cat "$CTL/show" 2>/dev/null || printf 'ActiveState=inactive\nSubState=dead\n'; fi
    exit 0 ;;
  stop) rec systemctl "$@"; [ ! -f "$CTL/main.pid" ] || kill "$(cat "$CTL/main.pid")" 2>/dev/null; exit 0 ;;
esac
rec systemctl "$@"
`
	// A call with -P 9 is the probe's connect outside the allow rule. Its
	// error is Operation not permitted, Connection refused with
	// ctl/probe-refused, or the text of ctl/probe-err; like real ssh and
	// sftp, it ends each line it prints with a carriage return and a line
	// feed, and sftp says Connection closed after it.
	ahfStubSftp = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `case " $* " in
  *' -P 9 '*)
    rec probe-connect "$@"
    for h; do :; done; h=${h#\[}; h=${h%\]}
    e='Operation not permitted'
    [ ! -f "$CTL/probe-refused" ] || e='Connection refused'
    [ ! -f "$CTL/probe-err" ] || e=$(cat "$CTL/probe-err")
    printf 'ssh: connect to host %s port 9: %s\r\nConnection closed\r\n' "$h" "$e" >&2; exit 255 ;;
esac
rec sftp "$@"
t=no; [ -t 0 ] && t=yes
put "sftp-stdin bytes=$(cat | wc -c) tty=$t"
b='' prev=''
for a; do [ "$prev" != -b ] || b=$a; prev=$a; done
read -r cmd src dest <"$b"
rec batch "$cmd" "$src" "$dest"
put "sftp-cred key=$(cat "$CREDENTIALS_DIRECTORY/fetch-key") known=$(cat "$CREDENTIALS_DIRECTORY/known_hosts")"
if [ -f "$CTL/sftp-rc" ]; then cat "$CTL/sftp-msg" >&2; exit "$(cat "$CTL/sftp-rc")"; fi
cat "$CTL/export/${src##*/}" >"$dest"
`
	// The stub of the switch records its argv and keeps the switch's counter
	// rule: with ctl/jump the release's counter is a jump, and stage, the dry
	// run and the switch each refuse it unless --counter-jump names it.
	ahfStubSwitch = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `rec ah-switch "$@"
j='' prev=''
for a; do [ "$prev" != --counter-jump ] || j=$a; prev=$a; done
case $1 in stage | --dry | --from)
  [ ! -f "$CTL/jump" ] || [ "$j" = "$(cat "$CTL/jump")" ] || { printf '%s: FAILED: counter-jump\n' "$1"; exit 1; } ;;
esac
# flood VERB: when ctl/flood names VERB, waits until the stub of cat has gone
# (ctl/vis-gone), then writes more than a pipe holds; a write that fails
# leaves ctl/flood-broken, one that was all written ctl/flood-done.
flood() {
  w=''; [ ! -f "$CTL/flood" ] || read -r w <"$CTL/flood"
  [ "$w" = "$1" ] || return 0
  i=0; while [ ! -f "$CTL/vis-gone" ] && [ "$i" -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
  i=0; while [ "$i" -lt 400 ]; do printf '%0512d\n' 0 || { : >"$CTL/flood-broken"; exit 3; }; i=$((i + 1)); done
  : >"$CTL/flood-done"
}
# stages WORD: records WORD and the folders below the stage folder, in the
# order of the shell's glob, so that a case sees which stages are there when
# the switch starts and when the status is asked for.
stages() {
  set -- "$1"
  for d in '@STAGES@'/*; do [ ! -d "$d" ] || set -- "$@" "${d##*/}"; done
  rec "$@"
}
case $1 in
  netproof)
    if [ -f "$CTL/netproof-fail" ]; then printf 'netproof: REFUSED: no program attached\033[2J\nresult: no proof\n'; exit 1; fi
    echo "netproof ok: unit $2"; exit 0 ;;
  stage)
    put "stage-input sha=$(sha256sum <"$4" | cut -c1-64)"
    n=$(cat "$CTL/stage-n" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" >"$CTL/stage-n"
    d='@STAGES@'/$2.$(printf '%016x' "$n")
    mkdir -p "$d/bin"
    sha256sum <"$4" >"$d/SHA256SUMS"
    # A failed stage here leaves its folder, so that only the exit status
    # can stop the helper.
    if [ -f "$CTL/stage-fail" ]; then printf 'stage: FAILED: counter\033]0;title\007\r\n'; exit 1; fi
    printf '%s\necho RAN >>%s\n' '@SHEBANG@' "'@CALLS@'" >"$d/bin/run-me"; chmod 755 "$d/bin/run-me"
    printf 'stage: summary of %s\033[31m red\n' "$2"
    exit 0 ;;
  status) stages status-stages; echo "status: nothing owed"; flood status; exit 0 ;;
  --dry)
    put "dry-sig $([ -f "$3/SHA256SUMS.sig" ] && echo yes || echo no)"
    # dry-die: the step dies before it writes its status, as when the
    # helper's subshell around it is killed: the stub kills that subshell.
    if [ -f "$CTL/dry-die" ]; then kill -KILL "$PPID"; exit 0; fi
    if [ -f "$CTL/dry-fail" ]; then printf 'dry: FAILED\033[2J\n'; exit 1; fi
    printf 'dry run ok\033[2J\n'; exit 0 ;;
  --from)
    stages switch-stages
    if [ -f "$CTL/switch-wait" ]; then
      : >"$CTL/switch-ready"; i=0
      while [ -f "$CTL/switch-wait" ] && [ "$i" -lt 600 ]; do sleep 0.1; i=$((i + 1)); done
      : >"$CTL/switch-survived"
    fi
    printf '\033[2Jswitch noise\n'
    flood --from
    exit "$(cat "$CTL/switch-rc" 2>/dev/null || echo 0)" ;;
esac
exit 2
`
	// The signature of the stub is the SHA-256 of the signed bytes, so a
	// signature verifies only on the same bytes.
	ahfStubKeygen = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `rec ssh-keygen "$@"
case $2 in
  sign)
    env >"$CTL/keygen.env"
    # sign-wait: the passphrase prompt, waiting for the owner.
    if [ -f "$CTL/sign-wait" ]; then
      : >"$CTL/sign-ready"; i=0
      while [ -f "$CTL/sign-wait" ] && [ "$i" -lt 600 ]; do sleep 0.1; i=$((i + 1)); done
    fi
    if [ -f "$CTL/sign-fail" ]; then echo "incorrect passphrase supplied to decrypt private key" >&2; exit 255; fi
    for last; do :; done
    printf 'SIG %s\n' "$(sha256sum <"$last" | cut -c1-64)" >"$last.sig"; exit 0 ;;
  verify)
    s='' prev=''
    for a; do [ "$prev" != -s ] || s=$a; prev=$a; done
    want="SIG $(sha256sum | cut -c1-64)"
    if [ -f "$CTL/verify-fail" ] || [ "$(cat "$s")" != "$want" ]; then echo "Could not verify signature." >&2; exit 255; fi
    exit 0 ;;
esac
exit 4
`
	ahfStubQuiet = `#!/bin/sh
` + ahfRec + `rec @NAME@ "$@"
[ ! -f '@CTL@/@NAME@-fail' ] || exit 1
`
)

type ahfFix struct {
	t                                       *testing.T
	base, root, ctl, calls, state, stages   string
	export, conf, key, signers, local, runf string
	// mark is the number of calls recorded before the last run started.
	mark int
}

func ahfTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
	return p
}

func ahfWrite(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// ahfStubText is the text of a stub as newAhf writes it: a first line of
// #!/bin/sh becomes shebang (a first line with its newline), and the stub's
// name, the fixture's folders and @SHEBANG@ (shebang without its newline,
// which the stubs never put in a printf format: the test shell's path may
// hold a %) are filled in.
func ahfStubText(body, name, shebang, ctl, calls, stages string) string {
	if rest, ok := strings.CutPrefix(body, "#!/bin/sh\n"); ok {
		body = shebang + rest
	}
	fill := strings.NewReplacer("@CTL@", ctl, "@CALLS@", calls, "@STAGES@", stages, "@SHEBANG@", strings.TrimSuffix(shebang, "\n"))
	return fill.Replace(strings.ReplaceAll(body, "@NAME@", name))
}

// ahfQuote quotes s as one word of the shell.
func ahfQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ahfHandOver fills in what a stub needs to hand over to the real tool:
// @REAL@ is the tool and @PATH@, a quoted word, the PATH of the test. The
// real tool may be a wrapper that runs the next tool of its name on PATH: on
// the helper's own PATH, which holds only the fixture's tools, that is the
// stub again.
func ahfHandOver(stub, real string) string {
	return strings.NewReplacer("@REAL@", real, "@PATH@", ahfQuote(os.Getenv("PATH"))).Replace(stub)
}

// ahfWrapTool puts such a wrapper of the tool first on the PATH of the test.
// It runs the next tool of its name after its own folder, with the PATH after
// that folder, and stops when it is started from itself more than three
// times.
func ahfWrapTool(t *testing.T, name string) {
	t.Helper()
	ahfTool(t, name)
	const wrapper = `self=@SELF@
AHF_WRAPPED=$((${AHF_WRAPPED:-0} + 1))
if [ "$AHF_WRAPPED" -gt 4 ]; then
  echo "the wrapper of @NAME@ was started from itself more than 3 times, last with PATH=$PATH" >&2
  exit 97
fi
next=:$PATH:
case $next in *":$self:"*) next=:${next#*":$self:"} ;; esac
next=${next#:}
PATH=${next%:}
export AHF_WRAPPED PATH
exec @NAME@ "$@"
`
	dir := t.TempDir()
	ahfWrite(t, filepath.Join(dir, name), testShebang+strings.NewReplacer("@SELF@", ahfQuote(dir), "@NAME@", name).Replace(wrapper), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newAhf(t *testing.T) *ahfFix {
	t.Helper()
	base := t.TempDir()
	f := &ahfFix{t: t, base: base, root: filepath.Join(base, "root"), ctl: filepath.Join(base, "ctl")}
	f.calls = filepath.Join(f.ctl, "calls")
	f.state = filepath.Join(f.root, "var/lib/ah-fetch")
	f.stages = filepath.Join(f.root, "var/lib/authority-host/stage")
	f.export = filepath.Join(f.ctl, "export", ahfID+".tar")
	f.conf = filepath.Join(f.root, "etc/authority-host/fetch.conf")
	f.key = filepath.Join(f.root, "root/ataniq-signing/owner_ed25519")
	f.signers = filepath.Join(f.root, "etc/authority-host/allowed_signers")
	f.runf = filepath.Join(f.root, "run/ah-fetch")
	for _, d := range []string{"usr/bin", "usr/local/sbin", "run", "var/lib/authority-host", "opt/authority-host/releases", "proc/self", "dev"} {
		if err := os.MkdirAll(filepath.Join(f.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ahfWrite(t, filepath.Join(f.root, "proc/self/status"), ahfStatus, 0o644)
	ahfWrite(t, f.conf, "# the AI host\nAI_HOST="+ahfHost+"\nAI_PORT=2222\n\nEXPORT=/releases\n", 0o600)
	ahfWrite(t, filepath.Join(f.root, "etc/authority-host/fetch/fetch-key"), "fetch-key-secret\n", 0o600)
	ahfWrite(t, filepath.Join(f.root, "etc/authority-host/fetch/known_hosts"), ahfHost+" ssh-ed25519 AAAA\n", 0o644)
	ahfWrite(t, f.signers, "release-signer ssh-ed25519 AAAA\n", 0o644)
	ahfWrite(t, f.key, "signing-key\n", 0o400)
	ahfWrite(t, f.export, ahfArchive, 0o644)
	f.local = filepath.Join(base, "brought", ahfID+".tar")
	ahfWrite(t, f.local, ahfArchive, 0o644)

	bin := filepath.Join(f.root, "usr/bin")
	for _, name := range strings.Fields("setsid flock timeout mkfifo mktemp mkdir mv rm find grep sed cat head wc cut sha256sum env id date sleep sh chmod") {
		target := testShPath
		if name != "sh" {
			target = ahfTool(t, name)
		}
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	stub := func(path, name, body string) {
		ahfWrite(t, path, ahfStubText(body, name, testShebang, f.ctl, f.calls, f.stages), 0o755)
	}
	stub(filepath.Join(bin, "systemd-run"), "systemd-run", ahfStubSystemdRun)
	stub(filepath.Join(bin, "systemctl"), "systemctl", ahfStubSystemctl)
	stub(filepath.Join(bin, "sftp"), "sftp", ahfStubSftp)
	stub(filepath.Join(bin, "ssh-keygen"), "ssh-keygen", ahfStubKeygen)
	stub(filepath.Join(bin, "mount"), "mount", ahfStubQuiet)
	stub(filepath.Join(bin, "umount"), "umount", ahfStubQuiet)
	stub(filepath.Join(f.root, "usr/local/sbin/ah-switch"), "ah-switch", ahfStubSwitch)
	return f
}

func (f *ahfFix) ctlSet(name, data string) {
	f.t.Helper()
	ahfWrite(f.t, filepath.Join(f.ctl, name), data, 0o644)
}

func (f *ahfFix) command(stdin string, args ...string) *exec.Cmd {
	f.mark = len(f.callLines())
	cmd := exec.Command(testShPath, append([]string{filepath.Join(root(f.t), ahfScript), "--root", f.root}, args...)...)
	cmd.Dir = f.base
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + f.base, "SUDO_USER=owner",
		"SSH_ASKPASS=/evil/askpass", "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "SSH_AUTH_SOCK=/evil/agent"}
	cmd.Stdin = strings.NewReader(stdin)
	return cmd
}

// run runs the helper to its end and returns its output (both streams) and
// exit status.
func (f *ahfFix) run(stdin string, args ...string) (string, int) {
	f.t.Helper()
	cmd := f.command(stdin, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if exit, ok := err.(*exec.ExitError); ok {
			return out.String(), exit.ExitCode()
		} else if err != nil {
			f.t.Fatalf("the helper did not run: %v", err)
		}
		return out.String(), 0
	case <-time.After(kitScriptPatience):
		_ = cmd.Process.Kill()
		<-done // the copying of the output has ended, so the buffer is quiet
		f.t.Fatalf("the helper did not end:\n%s", out.String())
	}
	return "", -1
}

// ahfPatience is how long a case waits for a helper it has started to come to
// a prompt, or to end: a bound for a helper that hangs, not a time a case
// measures.
const ahfPatience = 2 * time.Minute

// reach waits until reached says that the started helper is where the case
// wants it. A helper that ends first is reported at once, with its output;
// missing says what was not reached.
func (f *ahfFix) reach(cmd *exec.Cmd, done <-chan error, out *lockedBuf, missing string, reached func() bool) {
	f.t.Helper()
	limit := time.NewTimer(ahfPatience)
	defer limit.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for !reached() {
		select {
		case err := <-done:
			f.t.Fatalf("%s: the helper ended first: %v\n%s", missing, err, out.String())
		case <-limit.C:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			f.t.Fatalf("%s\n%s", missing, out.String())
		case <-tick.C:
		}
	}
}

// end waits for the started helper to end and returns how it ended; late says
// that it did not.
func (f *ahfFix) end(cmd *exec.Cmd, done <-chan error, out *lockedBuf, late string) error {
	f.t.Helper()
	limit := time.NewTimer(ahfPatience)
	defer limit.Stop()
	select {
	case err := <-done:
		return err
	case <-limit.C:
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		f.t.Fatalf("%s\n%s", late, out.String())
	}
	return nil
}

func (f *ahfFix) callLines() []string {
	if _, err := os.Stat(f.calls); err != nil {
		return nil
	}
	return ahCalls(f.t, f.calls)
}

// called returns the recorded calls that start with prefix.
func (f *ahfFix) called(prefix string) []string {
	var got []string
	for _, line := range f.callLines() {
		if strings.HasPrefix(line, prefix) {
			got = append(got, line)
		}
	}
	return got
}

// index is the position of the first call with the prefix, or -1.
func (f *ahfFix) index(prefix string) int {
	for i, line := range f.callLines() {
		if strings.HasPrefix(line, prefix) {
			return i
		}
	}
	return -1
}

func (f *ahfFix) never(prefixes ...string) {
	f.t.Helper()
	for _, p := range prefixes {
		if got := f.called(p); len(got) != 0 {
			f.t.Errorf("%q was called: %v", p, got)
		}
	}
}

// stageDirs lists the stage folders the switch's stub left.
func (f *ahfFix) stageDirs() []string {
	entries, _ := os.ReadDir(f.stages)
	var dirs []string
	for _, e := range entries {
		dirs = append(dirs, filepath.Join(f.stages, e.Name()))
	}
	return dirs
}

func (f *ahfFix) exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// kept says whether a stage of ahfID is kept: its marker and archive.
func (f *ahfFix) kept() bool {
	return f.exists(filepath.Join(f.state, ahfID+".kept")) && f.exists(filepath.Join(f.state, ahfID+".tar"))
}

// clean checks that nothing of a run is left: no stage, no marker, no work
// folder.
func (f *ahfFix) clean() {
	f.t.Helper()
	if dirs := f.stageDirs(); len(dirs) != 0 {
		f.t.Errorf("a stage is left: %v", dirs)
	}
	entries, _ := os.ReadDir(f.state)
	for _, e := range entries {
		if e.Name() != "log" {
			f.t.Errorf("left in the state folder: %s", e.Name())
		}
	}
}

// refused checks a refusal: the exit status, the message, nothing signed or
// switched by the last run, and no raw control byte shown.
func (f *ahfFix) refused(out string, code, want int, msg string) {
	f.t.Helper()
	if code != want || !strings.Contains(out, msg) {
		f.t.Errorf("want exit %d and %q, got exit %d:\n%s", want, msg, code, out)
	}
	for _, line := range f.callLines()[f.mark:] {
		for _, p := range []string{"ssh-keygen", "ah-switch [--dry]", "ah-switch [--from]"} {
			if strings.HasPrefix(line, p) {
				f.t.Errorf("a refused run called %s", line)
			}
		}
	}
	ahfVisible(f.t, out)
}

func (f *ahfFix) log() string {
	data, _ := os.ReadFile(filepath.Join(f.state, "log"))
	return string(data)
}

// ahfVisible fails when out holds a control byte other than a newline or a
// tab: everything shown went through cat -v.
func ahfVisible(t *testing.T, out string) {
	t.Helper()
	for _, b := range []byte(out) {
		if (b < 0x20 && b != '\n' && b != '\t') || b == 0x7f {
			t.Errorf("the output holds the raw byte 0x%02x:\n%q", b, out)
			return
		}
	}
}

// ahfSwitchArgv checks the exact argv of the dry run and the switch of the
// last run: both from the stage folder, with --counter-jump N when jump is
// N, and the ID last.
func ahfSwitchArgv(t *testing.T, f *ahfFix, stage, jump string) {
	t.Helper()
	args := "[--from] [" + stage + "]"
	if jump != "" {
		args += " [--counter-jump] [" + jump + "]"
	}
	args += " [" + ahfID + "]"
	if got := f.called("ah-switch [--dry]"); len(got) != 1 || got[0] != "ah-switch [--dry] "+args {
		t.Errorf("dry run: %v, want ah-switch [--dry] %s", got, args)
	}
	if got := f.called("ah-switch [--from]"); len(got) != 1 || got[0] != "ah-switch "+args {
		t.Errorf("switch: %v, want ah-switch %s", got, args)
	}
}

func ahfSum(data string) string {
	s := sha256.Sum256([]byte(data))
	return hex.EncodeToString(s[:])
}

func TestAuthorityHostFetch(t *testing.T) {
	script := filepath.Join(root(t), ahfScript)

	t.Run("SelfTestPrintsPinnedOptions", func(t *testing.T) {
		out, err := exec.Command(testShPath, script, "--self-test").CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		text := string(out)
		for _, want := range []string{
			"fetch: setsid -w systemd-run --wait --pipe --collect --quiet --expand-environment=no --unit=ah-fetch-SUFFIX ",
			"-p DynamicUser=yes -p KeyringMode=private -p PrivateTmp=disconnected -p PrivateIPC=yes -p PrivateDevices=yes ",
			"-p 'InaccessiblePaths=-/dev/shm -/dev/mqueue -/dev/hugepages' -p ProtectSystem=strict -p ProtectHome=yes -p ReadWritePaths=/run/ah-fetch/in -p BindPaths=/run/ah-fetch/in ",
			"-p 'TemporaryFileSystem=/run:ro /var:ro' -p BindReadOnlyPaths=/run/systemd/userdb/io.systemd.DynamicUser ",
			"-p NoNewPrivileges=yes -p CapabilityBoundingSet= -p AmbientCapabilities= ",
			"-p RestrictNamespaces=yes -p RestrictSUIDSGID=yes -p LockPersonality=yes -p MemoryDenyWriteExecute=yes -p RestrictRealtime=yes ",
			"-p SystemCallFilter=@system-service -p 'SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register' -p SystemCallArchitectures=native -p SystemCallErrorNumber=EPERM ",
			"-p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectKernelLogs=yes -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes -p ProtectProc=invisible -p ProcSubset=pid ",
			"-p MemoryMax=1G -p TasksMax=32 -p LimitFSIZE=536870912 -p RuntimeMaxSec=600 -p TimeoutStopSec=10 ",
			"-p IPAddressDeny=any -p IPAddressAllow=AI-HOST-ADDR -p 'RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX' ",
			"-p LoadCredential=fetch-key:/etc/authority-host/fetch/fetch-key -p LoadCredential=known_hosts:/etc/authority-host/fetch/known_hosts -p LoadCredential=batch:WORK/batch ",
			"'ExecStartPre=/usr/bin/sh -c \"/usr/bin/grep -Eqx 'Seccomp:[[:space:]]+2' /proc/self/status",
			"ah-fetch probe: a connect to ::1 was not refused",
			// The probe is the unit's one step before the gate: no
			// privileged step follows it.
			`ah-fetch probe: a connect to ::1 was not refused' >&2; exit 1; }; "' -- /usr/bin/sh -c '_b=$(/usr/bin/timeout 60 /usr/bin/head -c 1) && [ "$_b" = g ]`,
			`exec /usr/bin/sftp -F /dev/null -b "$CREDENTIALS_DIRECTORY/batch" -i "$CREDENTIALS_DIRECTORY/fetch-key" -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="$CREDENTIALS_DIRECTORY/known_hosts"`,
			`ah-fetch-gate -o Port=AI-PORT ah-releases@AI-HOST-ADDR <GATE-FIFO`,
			"gate: /usr/local/sbin/ah-switch netproof ah-fetch-SUFFIX.service --allow AI-HOST-ADDR, then one byte; systemd 257 or newer",
			"sign: env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C ssh-keygen -Y sign -f SIGN_KEY -n authority-host-release STAGE/SHA256SUMS",
			"verify: ssh-keygen -Y verify -f SIGNERS -I release-signer -n authority-host-release -s STAGE/SHA256SUMS.sig < STAGE/SHA256SUMS",
			"tools: systemd-run systemctl sftp ssh-keygen setsid flock timeout mount umount mkfifo mktemp mkdir mv rm find grep sed cat head wc cut sha256sum env id date sleep\n",
			"id grammar: ^[0-9]{4,18}-[0-9a-f]{7,40}$\n",
			"switch: /usr/local/sbin/ah-switch --dry --from STAGE [--counter-jump N] ID, a yes, /usr/local/sbin/ah-switch --from STAGE [--counter-jump N] ID, /usr/local/sbin/ah-switch status\n",
			"fetch-only: the fetch and its gate as above, then root's copy kept as /var/lib/ah-fetch/ID.tar and its path and SHA-256 printed; nothing staged, signed or switched\n",
			"helper: after a healthy switch, one notice when /usr/local/sbin/ah-fetch differs from /opt/authority-host/current/share/ah-fetch or that copy is missing; the release's copy is never copied, replaced or run (install it by hand: DEPLOY.md, \"" + ahfGuideStep + "\")\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("--self-test does not print %q:\n%s", want, text)
			}
		}
		// The handback, the uid walk, the stray-file scan and the bpftool
		// step are gone.
		for _, gone := range []string{"chown", "chmod", "id -u", "bpftool", "systemctl show", "find -xdev"} {
			if strings.Contains(text, gone) {
				t.Errorf("--self-test prints %q", gone)
			}
		}
	})

	t.Run("SelfTestRunsNothing", func(t *testing.T) {
		f := newAhf(t)
		out, code := f.run("", "--self-test")
		if code != 0 || !strings.Contains(out, "nothing was run, read or written") {
			t.Errorf("exit %d\n%s", code, out)
		}
		if lines := f.callLines(); len(lines) != 0 {
			t.Errorf("--self-test ran a tool: %v", lines)
		}
		if f.exists(f.state) || f.exists(f.runf) {
			t.Error("--self-test made a folder")
		}
	})

	// The cases read the order of the calls from the lines of one file, so a
	// line must be whole also when stubs record at the same time: here four
	// at once, each a few calls one after the other, with a line longer than
	// a shell writes in one go.
	t.Run("RecordsOfStubsAtTheSameTimeAreWhole", func(t *testing.T) {
		f := newAhf(t)
		const stubs, calls = 4, 5
		var wg sync.WaitGroup
		want, errs := make([][]string, stubs), make([]error, stubs)
		for i := range stubs {
			name := []string{"mount", "umount"}[i%2]
			var runs []*exec.Cmd
			for n := range calls {
				args := []string{"stub" + strconv.Itoa(i), "call" + strconv.Itoa(n)}
				for a := range 60 {
					args = append(args, strings.Repeat(string(rune('a'+i)), 100+a))
				}
				args = append(args, strings.Repeat(string(rune('A'+i)), 100_000), "end")
				cmd := exec.Command(filepath.Join(f.root, "usr/bin", name), args...)
				cmd.Env = []string{"PATH=" + filepath.Join(f.root, "usr/bin")}
				runs = append(runs, cmd)
				want[i] = append(want[i], name+" ["+strings.Join(args, "] [")+"]")
			}
			wg.Go(func() {
				for _, cmd := range runs {
					if out, err := cmd.CombinedOutput(); err != nil {
						errs[i] = fmt.Errorf("%w: %.500s", err, out)
						return
					}
				}
			})
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("stub %d: %v", i, err)
			}
		}
		// Every line is the next call of one of the stubs, and none is
		// missing.
		lines := f.callLines()
		for n, line := range lines {
			whole := false
			for i := range want {
				if len(want[i]) != 0 && line == want[i][0] {
					want[i], whole = want[i][1:], true
					break
				}
			}
			if !whole {
				t.Fatalf("line %d of %d is not a whole record in its order: %d bytes, %.60q ... %.60q", n+1, len(lines), len(line), line, line[max(0, len(line)-60):])
			}
		}
		if len(lines) != stubs*calls {
			t.Errorf("%d records, want %d", len(lines), stubs*calls)
		}
	})

	t.Run("TestModeIsRefusedAsRoot", func(t *testing.T) {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		// The refusal asks the host's own /usr/bin/id, real and effective
		// uid, and fails closed on an answer that is not a number above 0.
		// It comes right after the self-test (which runs no program, see
		// SelfTestRunsNothing) and before the first program taken from DIR,
		// the id of ME.
		text := string(data)
		check := `[ -z "$R" ] || case $(/usr/bin/id -ru 2>/dev/null):$(/usr/bin/id -u 2>/dev/null) in [1-9]*:[1-9]*) ;; *) die "--root is a test mode and is refused as root" ;; esac` + "\nME=$(id -u)\n"
		at := strings.Index(text, check)
		selfTestEnd := strings.Index(text, "\n  exit 0\nfi\n\n")
		if at < 0 || selfTestEnd < 0 || strings.Count(text, "refused as root\"") != 1 || strings.Contains(text[selfTestEnd+len("\n  exit 0\nfi\n\n"):at], "\n[") {
			t.Error("the helper does not refuse its test mode as root, with the host's /usr/bin/id, right after its self-test and before its first program from DIR")
		}
		if strings.Index(text, "$(id ") < at {
			t.Error("the helper takes id from PATH before its root check")
		}
		// DIR's own id is never asked whether the test mode runs as root: a
		// stub there that names another uid changes nothing.
		f := newAhf(t)
		idStub := filepath.Join(f.root, "usr/bin/id")
		if err := os.Remove(idStub); err != nil {
			t.Fatal(err)
		}
		lie := "0"
		if os.Geteuid() == 0 {
			lie = "1000"
		}
		ahfWrite(t, idStub, testShebang+"printf 'id-from-dir %s\\n' \"$*\" >>'"+f.calls+"'\necho "+lie+"\n", 0o755)
		out, code := f.run("", "bad-id")
		if os.Geteuid() == 0 {
			if code != 2 || !strings.Contains(out, "refused as root") || len(f.callLines()) != 0 {
				t.Errorf("as root, with DIR's id saying %s: exit %d, calls %v\n%s", lie, code, f.callLines(), out)
			}
			return
		}
		if code != 2 || strings.Contains(out, "refused as root") || !strings.Contains(out, "bad release id") {
			t.Errorf("not root, with DIR's id saying 0: exit %d, want the refusal of the id, not of root\n%s", code, out)
		}
	})

	t.Run("RefusesBadID", func(t *testing.T) {
		f := newAhf(t)
		for _, id := range []string{"17-ab12cd3", "0017-AB12CD3", "0017-ab12cd", "0017-ab12cd3 ", "0017-ab12cd3\n0018-ab12cd3", "\x1b[2J0017-ab12cd3", "../0017-ab12cd3", ""} {
			out, code := f.run("", id)
			f.refused(out, code, 2, "bad release id")
			if strings.Contains(out, "0018") {
				t.Errorf("the bad id is shown back: %q", out)
			}
		}
		f.never("systemd-run", "mount", "ah-switch")
		if f.exists(f.state) {
			t.Error("a refused id made the state folder")
		}
		if out, code := f.run("", "--clean", ahfID); code != 2 {
			t.Errorf("--clean took an id: exit %d\n%s", code, out)
		}
	})

	t.Run("ConfigIsReadNotSourced", func(t *testing.T) {
		for _, c := range []struct{ conf, msg string }{
			{"AI_HOST=$(touch PWNED)\n", "fetch.conf line 1"},
			{"AI_HOST=`touch PWNED`\n", "fetch.conf line 1"},
			{"# names are refused\nAI_HOST=ai.example.org\n", "fetch.conf line 2"},
			{"AI_HOST=192.0.2.256\n", "fetch.conf line 1"},
			{"AI_HOST=" + ahfHost + "\nAI_PORT=70000\n", "fetch.conf line 2"},
			{"AI_HOST=" + ahfHost + "\nEXPORT=/releases/../etc\n", "fetch.conf line 2"},
			{"AI_HOST=" + ahfHost + "\nEXPORT=releases\n", "fetch.conf line 2"},
			{"AI_HOST=" + ahfHost + "\nSIGN_KEY=/root/key; touch PWNED\n", "fetch.conf line 2"},
			{"AI_HOST=" + ahfHost + "\nPATH=/tmp\n", "fetch.conf line 2"},
			{" AI_HOST=" + ahfHost + "\n", "fetch.conf line 1"},
			{"AI_PORT=2222\n", "no AI_HOST"},
		} {
			f := newAhf(t)
			ahfWrite(t, f.conf, c.conf, 0o600)
			out, code := f.run("yes\n", ahfID)
			f.refused(out, code, 2, c.msg)
			f.never("systemd-run", "mount")
			if f.exists(filepath.Join(f.base, "PWNED")) {
				t.Errorf("%q: the config was run", c.conf)
			}
		}
		// Only a root-owned file, not a link, not writable by others.
		f := newAhf(t)
		if err := os.Chmod(f.conf, 0o620); err != nil {
			t.Fatal(err)
		}
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 2, "must be a root-owned file")
		g := newAhf(t)
		real := filepath.Join(g.base, "fetch.conf")
		ahfWrite(t, real, "AI_HOST="+ahfHost+"\n", 0o600)
		if err := os.Remove(g.conf); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, g.conf); err != nil {
			t.Fatal(err)
		}
		out, code = g.run("yes\n", ahfID)
		g.refused(out, code, 2, "must be a root-owned file")
		// An IPv6 address, comments and blank lines: the unit's rule and the
		// target take the address as written.
		h := newAhf(t)
		ahfWrite(t, h.conf, "# v6\n\nAI_HOST=2001:db8::10\nSIGNERS=/etc/authority-host/allowed_signers\n", 0o600)
		if out, code := h.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		run := strings.Join(h.called("systemd-run "), "\n")
		for _, want := range []string{"[IPAddressAllow=2001:db8::10]", "[Port=22] [ah-releases@[2001:db8::10]]"} {
			if !strings.Contains(run, want) {
				t.Errorf("systemd-run lacks %q: %s", want, run)
			}
		}
		if got := h.called("ah-switch [netproof]"); len(got) != 1 || !strings.HasSuffix(got[0], "[--allow] [2001:db8::10]") {
			t.Errorf("netproof: %v", got)
		}
	})

	t.Run("RefusesOldSystemd", func(t *testing.T) {
		for _, v := range []string{"256", "garbage"} {
			f := newAhf(t)
			f.ctlSet("systemd-version", v)
			out, code := f.run("yes\n", ahfID)
			f.refused(out, code, 2, "systemd 257 or newer")
			f.never("systemd-run", "mount")
		}
		// --local needs no systemd.
		f := newAhf(t)
		f.ctlSet("systemd-version", "250")
		if out, code := f.run("yes\n", "--local", f.local, ahfID); code != 0 {
			t.Errorf("--local: exit %d\n%s", code, out)
		}
	})

	t.Run("OnlyOneRunAtATime", func(t *testing.T) {
		f := newAhf(t)
		if err := os.MkdirAll(f.state, 0o700); err != nil {
			t.Fatal(err)
		}
		dir, err := os.Open(f.state)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{ahfID}, {"--resume", ahfID}, {"--drop", ahfID}, {"--clean"}} {
			out, code := f.run("yes\n", args...)
			f.refused(out, code, 2, "another ah-fetch is running")
		}
		f.never("systemd-run", "mount", "ah-switch")
		_ = dir.Close()
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Errorf("after the lock was released: exit %d\n%s", code, out)
		}
	})

	t.Run("FetchRunsInSystemdSandbox", func(t *testing.T) {
		f := newAhf(t)
		out, code := f.run("yes\n", ahfID)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		in := filepath.Join(f.runf, "in")
		mounts := f.called("mount ")
		if len(mounts) != 1 || mounts[0] != "mount [-t] [tmpfs] [-o] [size=536870912,nr_inodes=16,mode=0777,nosuid,nodev,noexec] [tmpfs] ["+in+"]" {
			t.Errorf("mount: %v", mounts)
		}
		if got := f.called("umount "); len(got) != 1 || got[0] != "umount ["+in+"]" {
			t.Errorf("umount: %v", got)
		}
		if info, err := os.Stat(f.runf); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("the fetch folder's parent is not 0700: %v %v", info, err)
		}
		runs := f.called("systemd-run ")
		if len(runs) != 1 {
			t.Fatalf("systemd-run: %v", runs)
		}
		unit, _ := os.ReadFile(filepath.Join(f.ctl, "unit"))
		if !regexp.MustCompile(`^ah-fetch-[A-Za-z0-9]{8}\n$`).Match(unit) {
			t.Errorf("unit name %q", unit)
		}
		for _, want := range []string{
			"systemd-run [--wait] [--pipe] [--collect] [--quiet] [--expand-environment=no] [--unit=ah-fetch-",
			"[-p] [DynamicUser=yes]", "[-p] [PrivateTmp=disconnected]", "[-p] [ProtectSystem=strict]", "[-p] [ProtectHome=yes]",
			"[-p] [ReadWritePaths=" + in + "]", "[-p] [BindPaths=" + in + "]", "[-p] [TemporaryFileSystem=" + f.root + "/run:ro " + f.root + "/var:ro]",
			"[-p] [CapabilityBoundingSet=]", "[-p] [NoNewPrivileges=yes]", "[-p] [IPAddressDeny=any]", "[-p] [IPAddressAllow=" + ahfHost + "]",
			"[-p] [RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX]", "[-p] [MemoryMax=1G]", "[-p] [TasksMax=32]", "[-p] [RuntimeMaxSec=600]",
			"[ah-fetch-gate] [-o] [Port=2222] [ah-releases@" + ahfHost + "]",
		} {
			if !strings.Contains(runs[0], want) {
				t.Errorf("systemd-run lacks %q:\n%s", want, runs[0])
			}
		}
		for _, gone := range []string{"chown", "chmod", "id -u", "bpftool", "systemctl show"} {
			if strings.Contains(runs[0], gone) {
				t.Errorf("the unit still has %q", gone)
			}
		}
		if got := f.called("systemd-run-stdin"); len(got) != 1 || got[0] != "systemd-run-stdin tty=no" {
			t.Errorf("the unit's input: %v", got)
		}
		if got := f.called("sftp-stdin"); len(got) != 1 || got[0] != "sftp-stdin bytes=0 tty=no" {
			t.Errorf("sftp's input is not /dev/null: %v", got)
		}
		if !strings.Contains(out, "netproof ok: unit ah-fetch-") || !strings.Contains(out, "^[[2J") {
			t.Errorf("the netproof report or the shown output:\n%s", out)
		}
		ahfVisible(t, out)
		f.clean()
	})

	t.Run("FetchKeyByCredential", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		in := filepath.Join(f.runf, "in")
		if got := f.called("batch "); len(got) != 1 || got[0] != "batch [get] [/releases/"+ahfID+".tar] ["+in+"/"+ahfID+".tar]" {
			t.Errorf("batch: %v", got)
		}
		if got := f.called("sftp-cred "); len(got) != 1 || got[0] != "sftp-cred key=fetch-key-secret known="+ahfHost+" ssh-ed25519 AAAA" {
			t.Errorf("credentials: %v", got)
		}
		cred := filepath.Join(f.ctl, "cred")
		sftp := f.called("sftp ")
		if len(sftp) != 1 || !strings.HasPrefix(sftp[0], "sftp [-F] [/dev/null] [-b] ["+cred+"/batch] [-i] ["+cred+"/fetch-key] [-o] [IdentitiesOnly=yes]") ||
			!strings.HasSuffix(sftp[0], "[-o] [Port=2222] [ah-releases@"+ahfHost+"]") {
			t.Errorf("sftp: %v", sftp)
		}
		// The key reaches the unit as a credential: one that others may read
		// is refused before anything starts.
		g := newAhf(t)
		if err := os.Chmod(filepath.Join(g.root, "etc/authority-host/fetch/fetch-key"), 0o640); err != nil {
			t.Fatal(err)
		}
		out, code := g.run("yes\n", ahfID)
		g.refused(out, code, 1, "the fetch key")
		g.never("systemd-run", "mount")
		g.clean()
	})

	t.Run("GateNeverOpensWhenNetproofFails", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("netproof-fail", "")
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "the gate's byte was not sent, sftp never started")
		if !strings.Contains(out, "netproof: REFUSED: no program attached^[[2J") {
			t.Errorf("netproof's output is not shown made visible:\n%s", out)
		}
		f.never("sftp ", "batch", "ah-switch [stage]")
		if f.index("probe-connect") < 0 || f.index("ah-switch [netproof]") < f.index("probe-connect") {
			t.Errorf("netproof did not run after the unit's own check: %v", f.callLines())
		}
		if f.index("systemctl [stop]") < f.index("ah-switch [netproof]") {
			t.Errorf("the unit was not stopped: %v", f.callLines())
		}
		if len(f.called("umount")) != 1 {
			t.Errorf("the fetch folder was not unmounted: %v", f.callLines())
		}
		f.clean()
		if !strings.Contains(f.log(), " fetch-failed\n") {
			t.Errorf("log: %q", f.log())
		}
	})

	t.Run("GateOpensOnlyAfterNetproof", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		unit, _ := os.ReadFile(filepath.Join(f.ctl, "unit"))
		proof := f.called("ah-switch [netproof]")
		if len(proof) != 1 || proof[0] != "ah-switch [netproof] ["+strings.TrimSpace(string(unit))+".service] [--allow] ["+ahfHost+"]" {
			t.Errorf("netproof: %v", proof)
		}
		if p, s := f.index("ah-switch [netproof]"), f.index("sftp "); p < 0 || s < p {
			t.Errorf("sftp started before the proof: %v", f.callLines())
		}
	})

	t.Run("SandboxProbeStopsRunBeforeSftp", func(t *testing.T) {
		for _, c := range []struct{ status, ctl, msg string }{
			{strings.Replace(ahfStatus, "Seccomp:\t2", "Seccomp:\t0", 1), "", "ah-fetch probe: Seccomp is not in force"},
			{strings.Replace(ahfStatus, "CapEff:\t0000000000000000", "CapEff:\t0000000000000400", 1), "", "ah-fetch probe: CapEff is not in force"},
			{ahfStatus, "probe-refused", "ah-fetch probe: a connect to 127.0.0.1 was not refused"},
		} {
			f := newAhf(t)
			ahfWrite(t, filepath.Join(f.root, "proc/self/status"), c.status, 0o644)
			if c.ctl != "" {
				f.ctlSet(c.ctl, "")
			}
			out, code := f.run("yes\n", ahfID)
			f.refused(out, code, 1, "failed its own check of its sandbox")
			if !strings.Contains(out, "the unit's own check of its sandbox said:\n") || !strings.Contains(out, "| "+c.msg) {
				t.Errorf("the probe's line is not shown:\n%s", out)
			}
			// What systemd recorded is shown in place of a marker.
			if !strings.Contains(out, "systemd's last record of the unit (its state and its own check's ExecStartPre; a collected unit has none):\n| ActiveState=") {
				t.Errorf("systemd's record of the unit is not shown:\n%s", out)
			}
			f.never("sftp ", "ah-switch")
			f.clean()
		}
		// PID 1 in the unit's /proc.
		f := newAhf(t)
		if err := os.MkdirAll(filepath.Join(f.root, "proc/1"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "failed its own check of its sandbox")
		f.never("sftp ", "ah-switch")
	})

	// The unit has no privileged step: an ExecStartPre= with + runs in the
	// unit's mount namespace, where /var and /run are read-only and empty, so
	// a marker it writes there never appears. The probe is the unit's one
	// step before the gate.
	t.Run("UnitHasNoPrivilegedStep", func(t *testing.T) {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "ExecStartPre=+") || strings.Contains(string(data), "probe.ok") {
			t.Error("the helper still has a privileged step or its marker")
		}
		st, err := exec.Command(testShPath, script, "--self-test").CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, st)
		}
		if n := strings.Count(string(st), "ExecStartPre="); n != 1 {
			t.Errorf("the unit line has %d ExecStartPre= steps, want the probe alone:\n%s", n, st)
		}
		f := newAhf(t)
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		run := f.called("systemd-run ")
		if len(run) != 1 || strings.Count(run[0], "[ExecStartPre=") != 1 || !strings.Contains(run[0], "[ExecStartPre="+filepath.Join(f.root, "usr/bin/sh")+" -c ") {
			t.Errorf("the unit's steps: %v", run)
		}
	})

	// systemd runs the gate only after every ExecStartPre exited 0, and its
	// own record says so: the helper sends the gate's byte only when
	// systemctl show gives ActiveState=active, SubState=running and the one
	// ExecStartPre record, the probe's, with code=exited and status=0. Each
	// other record is pinned while the unit's gate waits for its byte, until
	// the unit ends (ctl/unit-life): the byte is never sent (no netproof, no
	// sftp), and the run stops showing the record.
	t.Run("GateWaitsForSystemdsRecord", func(t *testing.T) {
		rec := func(f *ahfFix, path, tail string) string {
			sh := filepath.Join(f.root, "usr/bin/sh")
			if path == "" {
				path = sh
			}
			return "ExecStartPre={ path=" + path + " ; argv[]=" + sh + " -c probe; [ ok ] ; ignore_errors=no ; start_time=[Mon 2026-11-30 10:00:00 UTC] ; stop_time=[Mon 2026-11-30 10:00:01 UTC] ; " + tail + " }\n"
		}
		const up, ok = "ActiveState=active\nSubState=running\n", "pid=4242 ; code=exited ; status=0"
		for _, c := range []struct {
			name   string
			fields func(f *ahfFix) string
		}{
			// (a) The probe's record is missing or not an exit with status 0.
			{"NoProbeRecord", func(f *ahfFix) string { return up }},
			{"ProbeExited1", func(f *ahfFix) string { return up + rec(f, "", "pid=4242 ; code=exited ; status=1") }},
			{"ProbeExited10", func(f *ahfFix) string { return up + rec(f, "", "pid=4242 ; code=exited ; status=10") }},
			{"ProbeNotRun", func(f *ahfFix) string { return up + rec(f, "", "pid=0 ; code=(null) ; status=0/0") }},
			{"ProbeKilled", func(f *ahfFix) string { return up + rec(f, "", "pid=4242 ; code=killed ; status=15/TERM") }},
			{"ProbeNoPid", func(f *ahfFix) string { return up + rec(f, "", "pid=0 ; code=exited ; status=0") }},
			{"AnotherProgram", func(f *ahfFix) string { return up + rec(f, "/usr/bin/true", ok) }},
			{"ErrorsIgnored", func(f *ahfFix) string {
				return up + strings.Replace(rec(f, "", ok), "ignore_errors=no", "ignore_errors=yes", 1)
			}},
			{"TwoSteps", func(f *ahfFix) string { return up + rec(f, "", ok) + rec(f, "", ok) }},
			{"RecordWithTrailingText", func(f *ahfFix) string { return up + strings.TrimSuffix(rec(f, "", ok), "\n") + " x\n" }},
			// (b) SubState is not running, or missing.
			{"SubStateStartPre", func(f *ahfFix) string { return "ActiveState=active\nSubState=start-pre\n" + rec(f, "", ok) }},
			{"SubStateExited", func(f *ahfFix) string { return "ActiveState=active\nSubState=exited\n" + rec(f, "", ok) }},
			{"SubStateMissing", func(f *ahfFix) string { return "ActiveState=active\n" + rec(f, "", ok) }},
			{"SubStateRunningish", func(f *ahfFix) string { return "ActiveState=active\nSubState=running-ish\n" + rec(f, "", ok) }},
			// And ActiveState is not active, or missing.
			{"ActiveStateActivating", func(f *ahfFix) string { return "ActiveState=activating\nSubState=running\n" + rec(f, "", ok) }},
			{"ActiveStateMissing", func(f *ahfFix) string { return "SubState=running\n" + rec(f, "", ok) }},
			{"NothingRecorded", func(f *ahfFix) string { return "" }},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				f := newAhf(t)
				fields := c.fields(f)
				f.ctlSet("show-pin", fields)
				f.ctlSet("unit-life", "2")
				out, code := f.run("yes\n", ahfID)
				f.refused(out, code, 1, "the fetch unit failed its own check of its sandbox, ended, or did not start its gate in time: sftp never started")
				f.never("sftp ", "ah-switch", "batch ")
				if len(f.called("systemd-run ")) != 1 {
					t.Errorf("the unit did not start: %v", f.callLines())
				}
				unit, _ := os.ReadFile(filepath.Join(f.ctl, "unit"))
				if args, _ := os.ReadFile(filepath.Join(f.ctl, "show-args")); string(args) != "show -p ActiveState -p SubState -p ExecStartPre "+strings.TrimSpace(string(unit))+".service\n" {
					t.Errorf("systemctl show was not asked for the unit's record: %q", args)
				}
				shown := "systemd's last record of the unit (its state and its own check's ExecStartPre; a collected unit has none):\n"
				for line := range strings.Lines(fields) {
					shown += "| " + line
				}
				if !strings.Contains(out, shown+"\n") {
					t.Errorf("the record is not shown as systemd gave it, want\n%s\nin:\n%s", shown, out)
				}
				if !strings.Contains(f.log(), " fetch-failed\n") {
					t.Errorf("log: %q", f.log())
				}
				f.clean()
			})
		}
	})

	// (c) When all three hold, in any order, the helper goes on: netproof,
	// then the byte, then sftp.
	t.Run("GateOpensOnSystemdsRecord", func(t *testing.T) {
		f := newAhf(t)
		sh := filepath.Join(f.root, "usr/bin/sh")
		f.ctlSet("show-pin", "ExecStartPre={ path="+sh+" ; argv[]="+sh+" -c probe ; ignore_errors=no ; start_time=[Mon 2026-11-30 10:00:00 UTC] ; stop_time=[Mon 2026-11-30 10:00:01 UTC] ; pid=4242 ; code=exited ; status=0 }\nSubState=running\nActiveState=active\n")
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if p, s := f.index("ah-switch [netproof]"), f.index("sftp "); p < 0 || s < p {
			t.Errorf("sftp did not start after the proof: %v", f.callLines())
		}
		// The pinned record is there only once the unit runs its gate, so the
		// unit's own calls come before the proof.
		if u, c, p := f.index("systemd-run-stdin "), f.index("probe-connect "), f.index("ah-switch [netproof]"); u < 0 || c < u || p < c {
			t.Errorf("the pinned record was given before the unit was started: %v", f.callLines())
		}
		// The record the stub of systemd-run keeps is the default: after the
		// probe passed, active, running and the probe's record with status=0.
		g := newAhf(t)
		if out, code := g.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if g.index("sftp ") < 0 {
			t.Errorf("sftp did not start on the default record: %v", g.callLines())
		}
	})

	// Real ssh and sftp end each line they log with "\r\n": the probe's
	// whole-line match allows one control byte at the end of the line, so a
	// blocked connect reads as refused on a real host.
	t.Run("ProbeAcceptsRefusalLinesEndingInCR", func(t *testing.T) {
		for _, e := range []string{"Operation not permitted", "Connection timed out"} {
			f := newAhf(t)
			f.ctlSet("probe-err", e)
			stub, _ := exec.Command(filepath.Join(f.root, "usr/bin/sftp"), "-P", "9", "127.0.0.1").CombinedOutput()
			if want := "ssh: connect to host 127.0.0.1 port 9: " + e + "\r\nConnection closed\r\n"; string(stub) != want {
				t.Fatalf("the stub sftp does not print as real ssh does: %q, want %q", stub, want)
			}
			out, code := f.run("yes\n", ahfID)
			if code != 0 || strings.Contains(out, "ah-fetch probe:") {
				t.Fatalf("%s with \\r\\n is not taken as refused: exit %d\n%s", e, code, out)
			}
			if n := len(f.called("probe-connect")); n != 3 {
				t.Errorf("%s: want the stub's own call and the probe's two connects, have %d: %v", e, n, f.callLines())
			}
			if f.index("sftp ") < f.index("ah-switch [netproof]") {
				t.Errorf("%s: sftp started before the proof: %v", e, f.callLines())
			}
		}
	})

	// The one control byte at the end widens nothing: a line naming any other
	// error, ending in "\r\n" as real ssh prints it, is still not a refusal,
	// and neither is ssh's line with a carriage return in its middle or a
	// second one at its end (only ssh's own line is a refusal).
	t.Run("ProbeRefusesOtherErrorsEndingInCR", func(t *testing.T) {
		for _, e := range []string{"Connection refused", "Network is unreachable", "No route to host", "Operation not permitted here", "Connection timed out after 3 s",
			"Operation not\r permitted", "Connection timed out\r", "Operation not permitted\r\r"} {
			f := newAhf(t)
			f.ctlSet("probe-err", e)
			out, code := f.run("yes\n", ahfID)
			f.refused(out, code, 1, "failed its own check of its sandbox")
			if !strings.Contains(out, "| ah-fetch probe: a connect to 127.0.0.1 was not refused") {
				t.Errorf("%s: the probe's line is not shown:\n%s", e, out)
			}
			f.never("sftp ", "ah-switch")
			f.clean()
		}
	})

	t.Run("FetchOutputIsTheAIHostsWords", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("sftp-rc", "1")
		f.ctlSet("sftp-msg", "\x1b]0;owned\x07No space left on device\r\n"+strings.Repeat("flood\x1b[31m\n", 30000))
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "the fetch failed (exit 1)")
		if !strings.Contains(out, "the AI host's words") || !strings.Contains(out, "| ^[]0;owned^GNo space left on device^M") {
			t.Errorf("the AI host's words are not shown as theirs, made visible:\n%.2000s", out)
		}
		if len(out) > 200000 {
			t.Errorf("the fetch log is not bounded: %d bytes shown", len(out))
		}
		for _, guess := range []string{"too large", "is full", "not exported"} {
			if strings.Contains(out, guess) {
				t.Errorf("the helper guesses %q", guess)
			}
		}
		f.never("ah-switch [stage]")
		f.clean()
	})

	t.Run("NoUnitLeftAfterFetch", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("stuck", "")
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "is still there after the fetch")
		f.never("ah-switch [stage]")
		if len(f.called("systemctl [stop]")) == 0 {
			t.Errorf("the unit was not stopped: %v", f.callLines())
		}
		f.clean()
	})

	t.Run("StageGetsRootCopyAndFlags", func(t *testing.T) {
		f := newAhf(t)
		// The release's counter is a jump: the stub refuses stage, the dry
		// run and the switch unless each names it.
		f.ctlSet("jump", "40")
		// The second builder's digest goes to the stage as the owner typed it:
		// the helper checks its shape, the stage compares it with the archive.
		sbd := ahfSum(ahfArchive)
		if out, code := f.run("yes\n", "--counter-jump", "40", "--second-builder-digest", sbd, ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		stage := f.called("ah-switch [stage]")
		re := regexp.MustCompile(`^ah-switch \[stage\] \[` + ahfID + `\] \[--from\] \[` + regexp.QuoteMeta(f.state) + `/work\.[A-Za-z0-9]{8}/` + ahfID + `\.tar\] \[--counter-jump\] \[40\] \[--second-builder-digest\] \[` + sbd + `\]$`)
		if len(stage) != 1 || !re.MatchString(stage[0]) {
			t.Errorf("stage: %v", stage)
		}
		ahfSwitchArgv(t, f, filepath.Join(f.stages, ahfID+".0000000000000001"), "40")
		// Without a jump, neither the dry run nor the switch gets one.
		g := newAhf(t)
		if out, code := g.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		stage = g.called("ah-switch [stage]")
		re = regexp.MustCompile(`^ah-switch \[stage\] \[` + ahfID + `\] \[--from\] \[` + regexp.QuoteMeta(g.state) + `/work\.[A-Za-z0-9]{8}/` + ahfID + `\.tar\]$`)
		if len(stage) != 1 || !re.MatchString(stage[0]) {
			t.Errorf("stage: %v", stage)
		}
		ahfSwitchArgv(t, g, filepath.Join(g.stages, ahfID+".0000000000000001"), "")
		if got := f.called("stage-input"); len(got) != 1 || got[0] != "stage-input sha="+ahfSum(ahfArchive) {
			t.Errorf("stage read other bytes: %v", got)
		}
		if f.index("umount") > f.index("ah-switch [stage]") {
			t.Errorf("the fetch folder was still mounted at the stage: %v", f.callLines())
		}
		if !strings.Contains(f.log(), " "+ahfID+" "+ahfSum(ahfArchive)+" owner switched\n") {
			t.Errorf("log: %q", f.log())
		}
		for _, args := range [][]string{
			{"--counter-jump", "x", ahfID}, {"--counter-jump", "040", ahfID}, {"--counter-jump", "40\n41", ahfID}, {"--resume", "--counter-jump", "40", ahfID},
			{"--second-builder-match", ahfID}, {"--second-builder-digest", strings.ToUpper(sbd), ahfID}, {"--second-builder-digest", sbd[:63], ahfID},
			{"--second-builder-digest", sbd + "0", ahfID}, {"--second-builder-digest", sbd + "\n" + sbd, ahfID}, {"--second-builder-digest", ahfID},
			{"--drop", "--second-builder-digest", sbd, ahfID}, {"--resume", "--second-builder-digest", sbd, ahfID},
			// An empty value is refused, never read as a pull without the flag.
			{"--second-builder-digest", "", ahfID}, {"--counter-jump", "", ahfID}, {"--second-builder-digest", "", "--local", f.local, ahfID},
		} {
			out, code := f.run("yes\n", args...)
			f.refused(out, code, 2, "")
		}
		if n := len(f.called("ah-switch [stage]")); n != 1 {
			t.Errorf("a refused flag reached the stage: %d stages", n)
		}
	})

	t.Run("StageFailureStopsBeforeSigning", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("stage-fail", "")
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "ah-switch stage refused the release (exit 1): nothing was signed")
		if !strings.Contains(out, "stage: FAILED: counter^[]0;title^G^M") {
			t.Errorf("the stage's output is not shown made visible:\n%s", out)
		}
		f.never("ssh-keygen", "ah-switch [--dry]")
		if f.kept() {
			t.Error("a failed stage was kept")
		}
		// A stage folder of the release left by an earlier run stops a pull
		// before anything is fetched: the stage found afterwards must be the
		// only one.
		g := newAhf(t)
		for _, d := range []string{ahfID + ".0000000000000005"} {
			if err := os.MkdirAll(filepath.Join(g.stages, d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		out, code = g.run("yes\n", ahfID)
		g.refused(out, code, 1, "a stage of "+ahfID+" is kept or left")
		g.never("systemd-run", "ah-switch [stage]")
	})

	t.Run("SignRunsWithClearedEnvironment", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		env, _ := os.ReadFile(filepath.Join(f.ctl, "keygen.env"))
		for _, bad := range []string{"SSH_ASKPASS", "DISPLAY", "SSH_AUTH_SOCK", "SUDO_USER", "HOME="} {
			if strings.Contains(string(env), bad) {
				t.Errorf("ssh-keygen got %s:\n%s", bad, env)
			}
		}
		if !strings.Contains(string(env), "PATH="+filepath.Join(f.root, "usr/bin")+"\n") {
			t.Errorf("ssh-keygen's PATH:\n%s", env)
		}
		sign := f.called("ssh-keygen [-Y] [sign]")
		re := regexp.MustCompile(`^ssh-keygen \[-Y\] \[sign\] \[-f\] \[` + regexp.QuoteMeta(f.key) + `\] \[-n\] \[authority-host-release\] \[` + regexp.QuoteMeta(f.stages) + `/` + ahfID + `\.[0-9a-f]{16}/SHA256SUMS\]$`)
		if len(sign) != 1 || !re.MatchString(sign[0]) {
			t.Errorf("sign: %v", sign)
		}
		verify := f.called("ssh-keygen [-Y] [verify]")
		if len(verify) != 1 || !strings.HasPrefix(verify[0], "ssh-keygen [-Y] [verify] [-f] ["+f.signers+"] [-I] [release-signer] [-n] [authority-host-release] [-s] [") {
			t.Errorf("verify: %v", verify)
		}
		order := []string{"ah-switch [stage]", "ssh-keygen [-Y] [sign]", "ssh-keygen [-Y] [verify]", "ah-switch [--dry]", "ah-switch [--from]", "ah-switch [status]"}
		for i := 1; i < len(order); i++ {
			if a, b := f.index(order[i-1]), f.index(order[i]); a < 0 || b < a {
				t.Errorf("%s does not come before %s: %v", order[i-1], order[i], f.callLines())
			}
		}
		if got := f.called("dry-sig"); len(got) != 1 || got[0] != "dry-sig yes" {
			t.Errorf("the dry run did not see the signature: %v", got)
		}
		// The signing key is root's alone.
		g := newAhf(t)
		if err := os.Chmod(g.key, 0o440); err != nil {
			t.Fatal(err)
		}
		out, code := g.run("yes\n", ahfID)
		g.refused(out, code, 1, "the signing key")
		g.never("systemd-run", "mount")
	})

	t.Run("FailedSignatureKeepsStage", func(t *testing.T) {
		for _, c := range []struct{ ctl, msg string }{
			{"sign-fail", "nothing was signed; the stage is kept"},
			{"verify-fail", "does not verify against"},
			{"dry-fail", "the dry run failed (ah-switch exit 1)"},
		} {
			f := newAhf(t)
			f.ctlSet(c.ctl, "")
			out, code := f.run("yes\n", ahfID)
			if code != 1 || !strings.Contains(out, c.msg) {
				t.Errorf("%s: exit %d\n%s", c.ctl, code, out)
			}
			f.never("ah-switch [--from]")
			dirs := f.stageDirs()
			if !f.kept() || len(dirs) != 1 {
				t.Errorf("%s: the stage is not kept: %v", c.ctl, dirs)
				continue
			}
			sig := filepath.Join(dirs[0], "SHA256SUMS.sig")
			if c.ctl != "dry-fail" && f.exists(sig) {
				t.Errorf("%s: a signature is left", c.ctl)
			}
			if c.ctl == "dry-fail" && !f.exists(sig) {
				t.Errorf("%s: the signed stage lost its signature", c.ctl)
			}
			if c.ctl == "dry-fail" && !strings.Contains(out, "dry: FAILED^[[2J") {
				t.Errorf("the dry run's output is not shown made visible:\n%s", out)
			}
			ahfVisible(t, out)
		}
	})

	t.Run("StepThatDiesEarlyIsAFailure", func(t *testing.T) {
		// The dry run's subshell dies before it writes its status: the stage's
		// 0, written before it, must not be read as the dry run's.
		f := newAhf(t)
		f.ctlSet("dry-die", "")
		out, code := f.run("yes\n", ahfID)
		if code != 1 || !strings.Contains(out, "the dry run failed (ah-switch exit 1)") {
			t.Errorf("exit %d\n%s", code, out)
		}
		if len(f.called("ah-switch [--dry]")) != 1 {
			t.Errorf("no dry run: %v", f.callLines())
		}
		f.never("ah-switch [--from]")
		if !f.kept() {
			t.Error("the signed stage is not kept")
		}
		ahfVisible(t, out)
	})

	// The helper never goes on to a signature or a yes when the owner was not
	// shown what they decide on. The fixture's cat is a stub that counts its
	// calls as cat -v without a file (what vis runs), prints a part of its
	// input and exits 1 on the call a control file names, and else runs the
	// real cat. With --local FILE the calls are the stage 1, the dry run 2,
	// the switch 3 and the status 4. The switch's result never depends on the
	// terminal: a switch that was made is not reported as failed.
	unshown := func(t *testing.T) {
		realCat := ahfTool(t, "cat")
		const catStub = `#!/bin/sh
CTL='@CTL@'
if [ $# = 1 ] && [ "$1" = -v ]; then
  n=0; [ ! -f "$CTL/vis-n" ] || read -r n <"$CTL/vis-n"
  n=$((n + 1)); echo "$n" >"$CTL/vis-n"
  k=0; [ ! -f "$CTL/vis-fail" ] || read -r k <"$CTL/vis-fail"
  if [ "$n" = "$k" ]; then IFS= read -r l; printf '%s\n' "$l" | PATH=@PATH@ '@REAL@' -v; : >"$CTL/vis-gone"; exit 1; fi
fi
PATH=@PATH@ exec '@REAL@' "$@"
`
		newFix := func(fail int, extra string) *ahfFix {
			f := newAhf(t)
			cat := filepath.Join(f.root, "usr/bin/cat")
			if err := os.Remove(cat); err != nil {
				t.Fatal(err)
			}
			ahfWrite(t, cat, ahfHandOver(ahfStubText(catStub, "cat", testShebang, f.ctl, f.calls, f.stages), realCat), 0o755)
			f.ctlSet("vis-fail", strconv.Itoa(fail)+"\n")
			if extra != "" {
				f.ctlSet(extra, "")
			}
			return f
		}
		calls := func(f *ahfFix) string {
			data, _ := os.ReadFile(filepath.Join(f.ctl, "vis-n"))
			return strings.TrimSpace(string(data))
		}

		// The stage's output: nothing is signed, the stage is gone.
		f := newFix(1, "")
		out, code := f.run("yes\n", "--local", f.local, ahfID)
		f.refused(out, code, 1, "the stage's output could not be written to the terminal whole: nothing was signed")
		f.never("ssh-keygen", "ah-switch [--dry]", "ah-switch [--from]")
		if n := calls(f); n != "1" {
			t.Errorf("the helper went on after the stage's output: %s calls of cat -v", n)
		}
		f.clean()

		// The dry run's output: no question, the signed stage and its marker
		// are kept for --resume.
		f = newFix(2, "")
		out, code = f.run("yes\n", "--local", f.local, ahfID)
		if want := "the dry run's output could not be shown whole: nothing changed; the signed stage is kept for ah-fetch --resume " + ahfID; code != 1 || !strings.Contains(out, want) {
			t.Errorf("want exit 1 and %q, got exit %d:\n%s", want, code, out)
		}
		f.never("ah-switch [--from]")
		ahfVisible(t, out)
		if strings.Contains(out, "switch to "+ahfID+" now?") {
			t.Errorf("the question was asked after a dry run that was not shown whole:\n%s", out)
		}
		if dirs := f.stageDirs(); !f.kept() || len(dirs) != 1 || !f.exists(filepath.Join(dirs[0], "SHA256SUMS.sig")) {
			t.Errorf("the signed stage and its marker are not kept: %v", dirs)
		}

		// The switch and the status: the result of the switch is the command's.
		// After the failing cat has gone, the command writes more than a pipe
		// holds (over 64 KiB): vis reads its input to the end, so no write
		// fails (a broken pipe included) and the result stays the command's.
		for _, c := range []struct {
			fail  int
			flood string
		}{{3, "--from"}, {4, "status"}} {
			fail := c.fail
			f = newFix(fail, "")
			f.ctlSet("flood", c.flood+"\n")
			out, code = f.run("yes\n", "--local", f.local, ahfID)
			if f.exists(filepath.Join(f.ctl, "flood-broken")) || !f.exists(filepath.Join(f.ctl, "flood-done")) {
				t.Errorf("call %d of cat -v failed: a write of %s failed or did not end (the helper stopped reading)", fail, c.flood)
			}
			if code != 0 || !strings.Contains(f.log(), " switched\n") {
				t.Errorf("call %d of cat -v failed: exit %d, log %q:\n%s", fail, code, f.log(), out)
			}
			if n := len(f.called("ah-switch [--from]")); n != 1 {
				t.Errorf("call %d of cat -v failed: want the switch called once, have %d", fail, n)
			}
			if n := calls(f); n != "4" {
				t.Errorf("call %d of cat -v failed: %s calls of cat -v, want 4", fail, n)
			}
			f.clean()
		}

		// A failure of the command itself keeps its own message, which is looked
		// at first.
		f = newFix(1, "stage-fail")
		out, code = f.run("yes\n", "--local", f.local, ahfID)
		f.refused(out, code, 1, "ah-switch stage refused the release (exit 1): nothing was signed")
		if strings.Contains(out, "could not be written") {
			t.Errorf("the stage's own failure is reported as a terminal's:\n%s", out)
		}
		f = newFix(2, "dry-fail")
		out, code = f.run("yes\n", "--local", f.local, ahfID)
		if code != 1 || !strings.Contains(out, "the dry run failed (ah-switch exit 1): nothing changed") {
			t.Errorf("the dry run's own failure has not its own message: exit %d\n%s", code, out)
		}
		if strings.Contains(out, "could not be shown whole") || !f.kept() {
			t.Errorf("the dry run's own failure is reported as a terminal's, or its stage is not kept:\n%s", out)
		}
	}
	t.Run("UnshownOutputStopsBeforeTheYes", unshown)
	// The same where the cat of the machine is a wrapper.
	t.Run("UnshownOutputStopsBeforeTheYesBehindAWrapper", func(t *testing.T) {
		ahfWrapTool(t, "cat")
		unshown(t)
	})

	t.Run("InterruptAtPassphraseRemovesStage", func(t *testing.T) {
		// Ctrl-C at the passphrase prompt: the terminal sends SIGINT to the
		// foreground group, ssh-keygen and the helper. The run ends (130),
		// nothing is signed or switched, and nothing is kept: the stage, the
		// archive and the work folder are removed, as DEPLOY.md says.
		f := newAhf(t)
		f.ctlSet("sign-wait", "")
		cmd := f.command("yes\n", ahfID)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var out lockedBuf
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ready := filepath.Join(f.ctl, "sign-ready")
		f.reach(cmd, done, &out, "the passphrase prompt was not reached", func() bool { return f.exists(ready) })
		if len(f.stageDirs()) != 1 {
			t.Fatalf("no stage at the prompt: %v", f.stageDirs())
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		ended := f.end(cmd, done, &out, "the helper did not end")
		if exit, ok := ended.(*exec.ExitError); !ok || exit.ExitCode() != 130 {
			t.Errorf("want exit 130, got %v\n%s", ended, out.String())
		}
		f.never("ah-switch [--dry]", "ah-switch [--from]", "ssh-keygen [-Y] [verify]")
		if f.kept() {
			t.Error("an interrupted run kept the stage")
		}
		f.clean()
		if !strings.Contains(f.log(), " "+ahfID+" "+ahfSum(ahfArchive)+" owner interrupted\n") {
			t.Errorf("log: %q", f.log())
		}
		ahfVisible(t, out.String())
	})

	t.Run("InterruptAtSwitchQuestionRemovesSignedStage", func(t *testing.T) {
		// Ctrl-C at "switch to ID now?": the stage is signed and the dry run
		// passed, yet the run ends (130) and removes the signed stage, the
		// archive and the work folder, as DEPLOY.md says. Nothing is switched.
		f := newAhf(t)
		cmd := f.command("", ahfID)
		cmd.Stdin = nil
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var out lockedBuf
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		question := "switch to " + ahfID + " now?"
		f.reach(cmd, done, &out, "the question was not reached", func() bool { return strings.Contains(out.String(), question) })
		if len(f.stageDirs()) != 1 {
			t.Fatalf("no stage at the question: %v", f.stageDirs())
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		ended := f.end(cmd, done, &out, "the helper did not end")
		if exit, ok := ended.(*exec.ExitError); !ok || exit.ExitCode() != 130 {
			t.Errorf("want exit 130, got %v\n%s", ended, out.String())
		}
		_ = in.Close()
		if len(f.called("ah-switch [--dry]")) != 1 {
			t.Errorf("no dry run before the question: %v", f.callLines())
		}
		f.never("ah-switch [--from]")
		if f.kept() {
			t.Error("an interrupted run kept the signed stage")
		}
		f.clean()
		if !strings.Contains(f.log(), " "+ahfID+" "+ahfSum(ahfArchive)+" owner interrupted\n") {
			t.Errorf("log: %q", f.log())
		}
		ahfVisible(t, out.String())
	})

	t.Run("InterruptOnResumeKeepsNothing", func(t *testing.T) {
		// Ctrl-C at either prompt of --resume: the run ends (130) and keeps
		// nothing, the kept archive and marker included, so the new pull that
		// DEPLOY.md prescribes after a Ctrl-C is not refused.
		for _, c := range []struct{ name, keepCtl, waitCtl, ready string }{
			// A wrong passphrase kept an unsigned stage: the resume asks again.
			{"passphrase", "sign-fail", "sign-wait", "sign-ready"},
			// A no kept the signed stage: the resume asks the question again.
			{"question", "", "", ""},
		} {
			f := newAhf(t)
			if c.keepCtl != "" {
				f.ctlSet(c.keepCtl, "")
			}
			if _, code := f.run("no\n", ahfID); code != 1 || !f.kept() {
				t.Fatalf("%s: not kept", c.name)
			}
			if c.keepCtl != "" {
				if err := os.Remove(filepath.Join(f.ctl, c.keepCtl)); err != nil {
					t.Fatal(err)
				}
			}
			if c.waitCtl != "" {
				f.ctlSet(c.waitCtl, "")
			}
			cmd := f.command("", "--resume", ahfID)
			cmd.Stdin = nil
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var out lockedBuf
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			reached := func() bool {
				if c.ready != "" {
					return f.exists(filepath.Join(f.ctl, c.ready))
				}
				return strings.Contains(out.String(), "switch to "+ahfID+" now?")
			}
			f.reach(cmd, done, &out, c.name+": the prompt was not reached", reached)
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			ended := f.end(cmd, done, &out, c.name+": the helper did not end")
			if exit, ok := ended.(*exec.ExitError); !ok || exit.ExitCode() != 130 {
				t.Errorf("%s: want exit 130, got %v\n%s", c.name, ended, out.String())
			}
			_ = in.Close()
			f.never("ah-switch [--from]")
			if f.exists(filepath.Join(f.state, ahfID+".kept")) || f.exists(filepath.Join(f.state, ahfID+".tar")) {
				t.Errorf("%s: an interrupted resume kept the marker or the archive", c.name)
			}
			f.clean()
			if !strings.HasSuffix(f.log(), " "+ahfID+" "+ahfSum(ahfArchive)+" owner interrupted\n") {
				t.Errorf("%s: log: %q", c.name, f.log())
			}
			ahfVisible(t, out.String())
			// The new pull is not refused.
			if c.waitCtl != "" {
				if err := os.Remove(filepath.Join(f.ctl, c.waitCtl)); err != nil {
					t.Fatal(err)
				}
			}
			if out, code := f.run("yes\n", ahfID); code != 0 {
				t.Errorf("%s: the pull after the interrupted resume: exit %d\n%s", c.name, code, out)
			}
		}
	})

	t.Run("NoSwitchWithoutYes", func(t *testing.T) {
		for _, answer := range []string{"no\n", "YES\n", "yes \n", " yes\n", ahfID + "\n", ""} {
			f := newAhf(t)
			out, code := f.run(answer, ahfID)
			if code != 1 || !strings.Contains(out, "not switched: the signed stage is kept") {
				t.Errorf("%q: exit %d\n%s", answer, code, out)
			}
			if len(f.called("ah-switch [--dry]")) != 1 {
				t.Errorf("%q: no dry run before the question", answer)
			}
			f.never("ah-switch [--from]")
			if !f.kept() {
				t.Errorf("%q: the stage is not kept", answer)
			}
		}
	})

	t.Run("TypedTextNeverLogged", func(t *testing.T) {
		const secret = "typed-secret-words-9b1c"
		f := newAhf(t)
		out, code := f.run(secret+"\n", ahfID)
		if code != 1 || strings.Contains(out, secret) {
			t.Errorf("exit %d, or the answer is shown:\n%s", code, out)
		}
		_ = filepath.WalkDir(f.base, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte(secret)) {
				t.Errorf("%s holds what was typed", path)
			}
			return nil
		})
		if !strings.Contains(f.log(), " owner kept\n") {
			t.Errorf("log: %q", f.log())
		}
	})

	t.Run("SwitchSurvivesHangup", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("switch-wait", "")
		cmd := f.command("yes\n", ahfID)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var out lockedBuf
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ready := filepath.Join(f.ctl, "switch-ready")
		f.reach(cmd, done, &out, "the switch did not start", func() bool { return f.exists(ready) })
		for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM} {
			if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(300 * time.Millisecond)
		select {
		case err := <-done:
			t.Fatalf("the helper ended while the switch ran: %v\n%s", err, out.String())
		default:
		}
		if err := os.Remove(filepath.Join(f.ctl, "switch-wait")); err != nil {
			t.Fatal(err)
		}
		if err := f.end(cmd, done, &out, "the helper did not end"); err != nil {
			t.Errorf("the helper: %v\n%s", err, out.String())
		}
		if !f.exists(filepath.Join(f.ctl, "switch-survived")) {
			t.Error("the switch did not live through the hangup")
		}
		text := out.String()
		if !strings.Contains(text, "^[[2Jswitch noise") || !strings.Contains(text, "status: nothing owed") || !strings.Contains(text, "type the ack that status asks for yourself") {
			t.Errorf("the switch's output and status:\n%s", text)
		}
		ahfVisible(t, text)
		if strings.Contains(text, "ah-switch ack") {
			t.Errorf("the helper prints an ack:\n%s", text)
		}
		f.clean()
		// A failed switch is a failure, and its status is shown.
		g := newAhf(t)
		g.ctlSet("switch-rc", "1")
		out2, code := g.run("yes\n", ahfID)
		if code != 1 || !strings.Contains(out2, "the switch failed (ah-switch exit 1)") || !strings.Contains(out2, "status: nothing owed") {
			t.Errorf("exit %d\n%s", code, out2)
		}
		g.clean()
	})

	// The stage that was switched to is removed after the switch, passed or
	// failed, and before the status is asked for, so that the status does not
	// name a stage that is about to go. The stub of the switch records the
	// folders below the stage folder when the switch starts and when the status
	// is asked for. A stage of another release stays and is seen by both.
	t.Run("StageIsGoneBeforeTheStatus", func(t *testing.T) {
		const other = "0018-bbbbbbb.0000000000000009"
		for _, mode := range []string{"pull", "local", "resume"} {
			for _, rc := range []string{"0", "1"} {
				name := mode + " switch-rc " + rc
				f := newAhf(t)
				if err := os.MkdirAll(filepath.Join(f.stages, other), 0o755); err != nil {
					t.Fatal(err)
				}
				args, first := []string{ahfID}, ahfID+".0000000000000001"
				switch mode {
				case "local":
					args = []string{"--local", f.local, ahfID}
				case "resume":
					// The answer no keeps the stage; the resume stages it again.
					if out, code := f.run("no\n", ahfID); code != 1 || !f.kept() {
						t.Fatalf("%s: the first run: exit %d\n%s", name, code, out)
					}
					args, first = []string{"--resume", ahfID}, ahfID+".0000000000000002"
				}
				f.ctlSet("switch-rc", rc)
				out, code := f.run("yes\n", args...)
				if want := map[string]int{"0": 0, "1": 1}[rc]; code != want {
					t.Errorf("%s: exit %d, want %d\n%s", name, code, want, out)
				}
				if got, want := f.called("switch-stages"), "switch-stages ["+first+"] ["+other+"]"; len(got) != 1 || got[0] != want {
					t.Errorf("%s: the stages when the switch starts: %v, want %v", name, got, want)
				}
				if got, want := f.called("status-stages"), "status-stages ["+other+"]"; len(got) != 1 || got[0] != want {
					t.Errorf("%s: the stages when the status is asked for: %v, want %v", name, got, want)
				}
				if sw, st := f.index("ah-switch [--from]"), f.index("status-stages"); sw < 0 || st < sw {
					t.Errorf("%s: the switch is call %d and the status call %d", name, sw, st)
				}
				if dirs := f.stageDirs(); len(dirs) != 1 || dirs[0] != filepath.Join(f.stages, other) {
					t.Errorf("%s: stages left: %v", name, dirs)
				}
				entries, _ := os.ReadDir(f.state)
				for _, e := range entries {
					if e.Name() != "log" {
						t.Errorf("%s: left in the state folder: %s", name, e.Name())
					}
				}
				end := map[string]string{"0": " switched\n", "1": " switch-failed\n"}[rc]
				if !strings.HasSuffix(f.log(), end) {
					t.Errorf("%s: log %q does not end with %q", name, f.log(), end)
				}
			}
		}
	})

	// A stage that could not be removed after the switch is still there for
	// the status, which names it, and is tried again as the helper ends. The
	// fixture's rm is a stub that fails once on a stage and else runs the real
	// rm. The removal never changes the result of the switch.
	stageStays := func(t *testing.T) {
		realRm := ahfTool(t, "rm")
		const rmStub = `#!/bin/sh
CTL='@CTL@'
if [ $# = 3 ] && [ "$1" = -rf ] && [ "$2" = -- ] && [ -f "$CTL/rm-fail" ]; then
  case $3 in
    '@STAGES@'/*) PATH=@PATH@ '@REAL@' -f "$CTL/rm-fail"; echo "rm: cannot remove $3: stub" >&2; exit 1 ;;
  esac
fi
PATH=@PATH@ exec '@REAL@' "$@"
`
		for _, rc := range []string{"0", "1"} {
			f := newAhf(t)
			rm := filepath.Join(f.root, "usr/bin/rm")
			if err := os.Remove(rm); err != nil {
				t.Fatal(err)
			}
			ahfWrite(t, rm, ahfHandOver(ahfStubText(rmStub, "rm", testShebang, f.ctl, f.calls, f.stages), realRm), 0o755)
			f.ctlSet("rm-fail", "")
			f.ctlSet("switch-rc", rc)
			out, code := f.run("yes\n", "--local", f.local, ahfID)
			if want := map[string]int{"0": 0, "1": 1}[rc]; code != want {
				t.Errorf("switch-rc %s: exit %d, want %d\n%s", rc, code, want, out)
			}
			if f.exists(filepath.Join(f.ctl, "rm-fail")) {
				t.Errorf("switch-rc %s: the removal of the stage never failed", rc)
			}
			if got, want := f.called("status-stages"), "status-stages ["+ahfID+".0000000000000001]"; len(got) != 1 || got[0] != want {
				t.Errorf("switch-rc %s: the stages when the status is asked for: %v, want %v", rc, got, want)
			}
			end := map[string]string{"0": " switched\n", "1": " switch-failed\n"}[rc]
			if !strings.HasSuffix(f.log(), end) {
				t.Errorf("switch-rc %s: log %q does not end with %q", rc, f.log(), end)
			}
			f.clean()
		}
	}
	t.Run("StageThatStaysIsNamedAndTriedAgain", stageStays)
	// The same where the rm of the machine is a wrapper.
	t.Run("StageThatStaysIsNamedAndTriedAgainBehindAWrapper", func(t *testing.T) {
		ahfWrapTool(t, "rm")
		stageStays(t)
	})

	t.Run("HelperNoticeAfterSwitch", func(t *testing.T) {
		// The heading the notice names is DEPLOY.md's own.
		guide, err := os.ReadFile(filepath.Join(root(t), "deploy/authority-host/DEPLOY.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`(?m)^### ` + regexp.QuoteMeta(ahfGuideStep) + `$`).Match(guide) {
			t.Errorf("DEPLOY.md has no heading %q, which the notice names", ahfGuideStep)
		}
		helper, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name      string
			installed string // "" is the helper's own bytes
			copy      string // "-" is no copy in the live release
			current   bool   // whether current links to a release
			switchRC  string
			notice    string // "" is no notice
		}{
			{"differs", "", "copy", true, "0", "differs from the live release's copy "},
			{"missing copy", "", "-", true, "0", "cannot be compared: the live release has no copy at "},
			{"no current", "", "-", false, "0", "cannot be compared: the live release has no copy at "},
			{"equal", "copy", "copy", true, "0", ""},
			{"failed switch", "", "copy", true, "1", ""},
		} {
			f := newAhf(t)
			installed := filepath.Join(f.root, "usr/local/sbin/ah-fetch")
			copyPath := filepath.Join(f.root, "opt/authority-host/current/share/ah-fetch")
			// The release's copy records it when it is ever run.
			copyData := testShebang + "echo RAN-COPY >>'" + f.calls + "'\n"
			instData := string(helper)
			if c.installed == "copy" {
				instData = copyData
			}
			ahfWrite(t, installed, instData, 0o755)
			old := time.Now().Add(-time.Hour).Truncate(time.Second)
			if err := os.Chtimes(installed, old, old); err != nil {
				t.Fatal(err)
			}
			if c.current {
				rel := filepath.Join(f.root, "opt/authority-host/releases/0016-aaaaaaa")
				if err := os.MkdirAll(rel, 0o755); err != nil {
					t.Fatal(err)
				}
				if c.copy != "-" {
					ahfWrite(t, filepath.Join(rel, "share/ah-fetch"), copyData, 0o644)
				}
				if err := os.Symlink("releases/0016-aaaaaaa", filepath.Join(f.root, "opt/authority-host/current")); err != nil {
					t.Fatal(err)
				}
			}
			f.ctlSet("switch-rc", c.switchRC)
			out, code := f.run("yes\n", ahfID)
			if want := map[string]int{"0": 0, "1": 1}[c.switchRC]; code != want {
				t.Errorf("%s: exit %d, want %d\n%s", c.name, code, want, out)
			}
			ahfVisible(t, out)
			n := strings.Count(out, "notice:")
			if c.notice == "" && n != 0 {
				t.Errorf("%s: a notice was printed:\n%s", c.name, out)
			}
			if c.notice != "" {
				want := "notice: the installed helper " + installed + " " + c.notice + copyPath +
					"; a pull never replaces it: read the diff and install it by hand, as DEPLOY.md, \"" + ahfGuideStep + "\" says\n"
				if n != 1 || !strings.Contains(out, want) {
					t.Errorf("%s: want one notice %q:\n%s", c.name, want, out)
				}
			}
			// The installed helper is never written, the copy never run.
			fi, err := os.Lstat(installed)
			if err != nil {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(installed); string(data) != instData || fi.Mode() != 0o755 || !fi.ModTime().Equal(old) {
				t.Errorf("%s: the installed helper was written: mode %v, time %v", c.name, fi.Mode(), fi.ModTime())
			}
			if c.copy != "-" {
				if data, _ := os.ReadFile(copyPath); string(data) != copyData {
					t.Errorf("%s: the release's copy was changed", c.name)
				}
			}
			f.never("RAN-COPY")
		}
	})

	t.Run("LocalFileGetsEveryCheck", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.run("yes\n", "--local", f.local, ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		f.never("systemd-run", "mount", "sftp", "ah-switch [netproof]")
		if got := f.called("stage-input"); len(got) != 1 || got[0] != "stage-input sha="+ahfSum(ahfArchive) {
			t.Errorf("stage: %v", got)
		}
		stage := f.called("ah-switch [stage]")
		if len(stage) != 1 || !strings.Contains(stage[0], "[--from] ["+f.state+"/work.") {
			t.Errorf("the stage is not of root's copy: %v", stage)
		}
		for _, name := range []string{"ssh-keygen [-Y] [sign]", "ah-switch [--dry]", "ah-switch [--from]"} {
			if len(f.called(name)) != 1 {
				t.Errorf("%s was not called once: %v", name, f.callLines())
			}
		}
		f.clean()
		g := newAhf(t)
		link := filepath.Join(g.base, "link.tar")
		if err := os.Symlink(g.local, link); err != nil {
			t.Fatal(err)
		}
		for _, src := range []string{"brought/" + ahfID + ".tar", link, filepath.Dir(g.local), filepath.Join(g.base, "missing.tar")} {
			out, code := g.run("yes\n", "--local", src, ahfID)
			g.refused(out, code, 2, "--local FILE.tar")
		}
		g.never("ah-switch")
	})

	t.Run("FetchOnlyKeepsRootsArchive", func(t *testing.T) {
		// --fetch-only, for a baseline: the same gated fetch as a pull (the
		// unit's own check, netproof, then the gate's byte), then root's copy
		// is kept as STATE/ID.tar, root's alone, and its path and SHA-256 are
		// printed. Nothing is staged, signed or switched.
		f := newAhf(t)
		out, code := f.run("", "--fetch-only", ahfID)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		kept := filepath.Join(f.state, ahfID+".tar")
		if !strings.Contains(out, "fetched: "+kept+" (root's alone) sha256 "+ahfSum(ahfArchive)+"\n") {
			t.Errorf("the archive's path and digest are not printed:\n%s", out)
		}
		if data, err := os.ReadFile(kept); err != nil || string(data) != ahfArchive {
			t.Errorf("the kept archive: %q %v", data, err)
		}
		if info, err := os.Lstat(kept); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("the kept archive is not root's alone: %v %v", info, err)
		}
		unit, proof, sftp := f.index("systemd-run ["), f.index("ah-switch [netproof]"), f.index("sftp [")
		if unit < 0 || proof < unit || sftp < proof {
			t.Errorf("the fetch did not run in the unit, after its proof (positions %d %d %d): %v", unit, proof, sftp, f.callLines())
		}
		if f.index("umount") < 0 {
			t.Errorf("the fetch folder was not unmounted: %v", f.callLines())
		}
		f.never("ah-switch [stage]", "stage-input", "ssh-keygen", "ah-switch [--dry]", "ah-switch [--from]")
		if dirs := f.stageDirs(); len(dirs) != 0 {
			t.Errorf("a stage was made: %v", dirs)
		}
		entries, _ := os.ReadDir(f.state)
		for _, e := range entries {
			if e.Name() != "log" && e.Name() != ahfID+".tar" {
				t.Errorf("left in the state folder: %s", e.Name())
			}
		}
		if !strings.Contains(f.log(), " "+ahfID+" "+ahfSum(ahfArchive)+" owner fetched\n") {
			t.Errorf("log: %q", f.log())
		}
		ahfVisible(t, out)
		// The hint names the digest a stage of it needs, and says that it
		// is the second builder's, compared with the printed one, never
		// copied from it.
		if !strings.Contains(out, "ah-switch stage "+ahfID+" --from "+kept+" --second-builder-digest HEX stages it (HEX typed from an independent rebuild's own output, never copied from the sha256 above: the stage compares the two)") {
			t.Errorf("the hint does not give the stage's digest:\n%s", out)
		}
		// An archive of the ID already there, with no marker, is never
		// replaced: a second --fetch-only, a pull and --local are refused
		// before anything is fetched or staged, and say how to drop it.
		units := len(f.called("systemd-run ["))
		noMarker := kept + " is there already, with no marker (from an earlier --fetch-only or an interrupted run): nothing replaces it; ah-fetch --drop " + ahfID + " removes it"
		for _, args := range [][]string{{"--fetch-only", ahfID}, {ahfID}, {"--local", f.local, ahfID}} {
			out, code := f.run("yes\n", args...)
			f.refused(out, code, 1, noMarker)
		}
		if data, err := os.ReadFile(kept); err != nil || string(data) != ahfArchive || len(f.called("systemd-run [")) != units {
			t.Errorf("the archive was replaced or a fetch ran: %q %v", data, err)
		}
		f.never("ah-switch [stage]")
		// --drop removes the archive.
		if out, code := f.run("", "--drop", ahfID); code != 0 || f.exists(kept) {
			t.Errorf("drop: exit %d\n%s", code, out)
		}
		// An archive left with no marker by a run that moved it but could
		// not write its marker is refused the same way, and dropped.
		if err := os.WriteFile(kept, []byte(ahfArchive), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code = f.run("yes\n", ahfID)
		f.refused(out, code, 1, noMarker)
		f.never("ah-switch [stage]")
		if out, code := f.run("", "--drop", ahfID); code != 0 || f.exists(kept) {
			t.Errorf("drop: exit %d\n%s", code, out)
		}
		f.clean()
		// No flag of a stage and no --local with it, and an ID is needed.
		for _, args := range [][]string{
			{"--fetch-only", "--counter-jump", "40", ahfID}, {"--fetch-only", "--second-builder-digest", ahfSum(ahfArchive), ahfID},
			{"--fetch-only", "--local", f.local, ahfID}, {"--local", f.local, "--fetch-only", ahfID}, {"--fetch-only"}, {"--fetch-only", "--resume", ahfID},
		} {
			out, code := f.run("", args...)
			f.refused(out, code, 2, "")
		}
		f.never("ah-switch [stage]")
		// The gate stays closed when netproof gives no proof: no sftp, no
		// archive kept.
		g := newAhf(t)
		g.ctlSet("netproof-fail", "")
		out, code = g.run("", "--fetch-only", ahfID)
		g.refused(out, code, 1, "ah-switch netproof gave no proof")
		g.never("sftp [", "ah-switch [stage]")
		g.clean()
	})

	t.Run("ResumeRunsStageAgain", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("jump", "40")
		sbd := ahfSum(ahfArchive)
		if out, code := f.run("no\n", "--counter-jump", "40", "--second-builder-digest", sbd, ahfID); code != 1 || !f.kept() {
			t.Fatalf("exit %d\n%s", code, out)
		}
		marker, _ := os.ReadFile(filepath.Join(f.state, ahfID+".kept"))
		if !regexp.MustCompile(`^` + ahfSum(ahfArchive) + ` ` + ahfID + `\.[0-9a-f]{16} 40 ` + sbd + `\n$`).Match(marker) {
			t.Errorf("marker %q", marker)
		}
		if info, err := os.Stat(filepath.Join(f.state, ahfID+".tar")); err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("the kept archive is not root's alone: %v %v", info, err)
		}
		// A new pull of the same release is refused while one is kept.
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "is kept or left")
		out, code = f.run("yes\n", "--resume", ahfID)
		if code != 0 {
			t.Fatalf("resume: exit %d\n%s", code, out)
		}
		stages := f.called("ah-switch [stage]")
		if len(stages) != 2 || stages[1] != "ah-switch [stage] ["+ahfID+"] [--from] ["+f.state+"/"+ahfID+".tar] [--counter-jump] [40] [--second-builder-digest] ["+sbd+"]" {
			t.Errorf("resume did not stage again with the kept flags: %v", stages)
		}
		// The kept jump reaches the dry run and the switch of the resume too.
		resumed := filepath.Join(f.stages, ahfID+".0000000000000002")
		if dry := f.called("ah-switch [--dry]"); len(dry) != 2 || dry[1] != "ah-switch [--dry] [--from] ["+resumed+"] [--counter-jump] [40] ["+ahfID+"]" {
			t.Errorf("the resume's dry run: %v", dry)
		}
		if sw := f.called("ah-switch [--from]"); len(sw) != 1 || sw[0] != "ah-switch [--from] ["+resumed+"] [--counter-jump] [40] ["+ahfID+"]" {
			t.Errorf("the resume's switch: %v", sw)
		}
		if got := f.called("ssh-keygen [-Y] [sign]"); len(got) != 1 {
			t.Errorf("the kept signature was not reused: %v", got)
		}
		if got := f.called("systemd-run ["); len(got) != 1 {
			t.Errorf("resume fetched again: %d fetches", len(got))
		}
		if len(f.called("ah-switch [--from]")) != 1 {
			t.Errorf("resume did not switch: %v", f.callLines())
		}
		f.clean()

		// The kept archive changed: refused before the stage.
		g := newAhf(t)
		if _, code := g.run("no\n", ahfID); code != 1 || !g.kept() {
			t.Fatal("not kept")
		}
		// Without the flags the marker holds 0 and -.
		gm, _ := os.ReadFile(filepath.Join(g.state, ahfID+".kept"))
		if !regexp.MustCompile(`^` + ahfSum(ahfArchive) + ` ` + ahfID + `\.[0-9a-f]{16} 0 -\n$`).Match(gm) {
			t.Errorf("marker without flags %q", gm)
		}
		ahfWrite(t, filepath.Join(g.state, ahfID+".tar"), ahfArchive+"more", 0o600)
		out, code = g.run("yes\n", "--resume", ahfID)
		g.refused(out, code, 1, "the kept archive changed since it was kept")
		if len(g.called("ah-switch [stage]")) != 1 {
			t.Errorf("a changed archive was staged: %v", g.callLines())
		}
		// A marker that is not the helper's (the old flag field 0 or 1
		// included), or none.
		ahfWrite(t, filepath.Join(g.state, ahfID+".tar"), ahfArchive, 0o600)
		for _, m := range []string{"x\n", strings.Replace(string(gm), " 0 -\n", " 0 0\n", 1), strings.Replace(string(gm), " -\n", " "+strings.ToUpper(sbd)+"\n", 1)} {
			ahfWrite(t, filepath.Join(g.state, ahfID+".kept"), m, 0o600)
			out, code = g.run("yes\n", "--resume", ahfID)
			g.refused(out, code, 1, "is not a marker this helper wrote")
		}
		h := newAhf(t)
		out, code = h.run("yes\n", "--resume", ahfID)
		h.refused(out, code, 1, "no kept stage of "+ahfID)
		h.never("ah-switch")

		// A kept stage with no signature: resume signs it.
		k := newAhf(t)
		k.ctlSet("sign-fail", "")
		if _, code := k.run("", ahfID); code != 1 || !k.kept() {
			t.Fatal("not kept")
		}
		if err := os.Remove(filepath.Join(k.ctl, "sign-fail")); err != nil {
			t.Fatal(err)
		}
		if out, code := k.run("yes\n", "--resume", ahfID); code != 0 || len(k.called("ssh-keygen [-Y] [sign]")) != 2 {
			t.Errorf("exit %d, sign calls %v\n%s", code, k.called("ssh-keygen [-Y] [sign]"), out)
		}
	})

	t.Run("DropAndClean", func(t *testing.T) {
		f := newAhf(t)
		if _, code := f.run("no\n", ahfID); code != 1 || !f.kept() {
			t.Fatal("not kept")
		}
		other := filepath.Join(f.stages, "0018-bbbbbbb.0000000000000001")
		if err := os.MkdirAll(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, code := f.run("", "--drop", ahfID); code != 0 || f.kept() {
			t.Errorf("drop: exit %d\n%s", code, out)
		}
		if dirs := f.stageDirs(); len(dirs) != 1 || dirs[0] != other {
			t.Errorf("drop removed other stages, or not its own: %v", dirs)
		}
		if out, code := f.run("", "--clean"); code != 0 {
			t.Errorf("clean: exit %d\n%s", code, out)
		}
		f.clean()
		f.never("ah-switch [--from]")
	})

	t.Run("RefusesExistingRelease", func(t *testing.T) {
		f := newAhf(t)
		if err := os.MkdirAll(filepath.Join(f.root, "opt/authority-host/releases", ahfID), 0o755); err != nil {
			t.Fatal(err)
		}
		out, code := f.run("yes\n", ahfID)
		f.refused(out, code, 1, "releases/"+ahfID+" exists")
		f.never("systemd-run", "mount", "ah-switch")
	})

	t.Run("NeverRunsAFileOfTheStage", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.run("yes\n", ahfID); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		f.never("RAN")
		for _, line := range f.callLines() {
			if strings.Contains(line, "/bin/run-me") {
				t.Errorf("a file of the stage was named: %s", line)
			}
		}
	})

	t.Run("ScriptIsPortableShell", func(t *testing.T) {
		if out, err := exec.Command(testShPath, "-n", script).CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v\n%s", err, out)
		}
		if sc, err := exec.LookPath("shellcheck"); err == nil {
			if out, err := exec.Command(sc, "-s", "sh", script).CombinedOutput(); err != nil {
				t.Errorf("shellcheck: %v\n%s", err, out)
			}
		}
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(data, []byte("#!/bin/sh\n")) {
			t.Error("the helper does not start with #!/bin/sh")
		}
		for _, re := range []string{`\[\[ `, `(?m)^[ \t]*local [A-Za-z_]`, `echo -e`, `(?m)^\s*source\s`, `<<<`, `(?m)^\s*set -e`, `\bfunction\s+\w+`, `(?m)^\s*\w+=\(`, `\$\{\w+//`, `(?m)^\s*\. `, `\beval\b`} {
			if regexp.MustCompile(re).Match(data) {
				t.Errorf("the helper uses %s, which is not POSIX sh or is not wanted", re)
			}
		}
	})

	t.Run("HelperStaysThin", func(t *testing.T) {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		code := 0
		for _, line := range strings.Split(string(data), "\n") {
			if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") {
				code++
			}
		}
		if code > ahfMaxCode {
			t.Errorf("the helper has %d lines of code, more than %d: its checks belong in ah-switch", code, ahfMaxCode)
		}
	})
}

// lockedBuf is a buffer a test may read while a command still writes to it.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
