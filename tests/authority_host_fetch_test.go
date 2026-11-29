package tests

// The checks of the authority host's pull helper, share/ah-fetch, run by
// TestAuthorityHostFetch. The helper runs in its test mode, `--root DIR`: every
// host path is below DIR, and its tools are the ones in DIR/usr/bin, which
// are links to the real coreutils and recording stubs for what a test must
// never start for real (systemd-run and systemctl, mount, the switch, the
// signing, and the fetch client).
// The stubs record their arguments in one file, so the order of the calls is
// checked. The test needs no root, no network and no terminal.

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
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	ahfScript = "deploy/authority-host/share/ah-fetch"
	ahfID     = "0017-ab12cd3"
	ahfLiveID = "0016-aaaaaaa"
	// ahfHost is the AI host's address: the helper takes an address, never a
	// name (192.0.2.0/24 is the documentation range).
	ahfHost = "192.0.2.10"
	// ahfTools is the tool list --self-test prints and the helper checks.
	ahfTools = "systemd-run systemctl sftp ssh-keygen setsid flock sh timeout mount umount mktemp mkdir rm cp chown chmod find sort comm cut grep sed sha256sum cat diff cmp env id sleep wc du date head"
	// ahfMountOpts are the options of the fetch's tmpfs.
	ahfMountOpts = "size=512m,nr_inodes=20100,nosuid,nodev,noexec,mode=0711"
	// ahfOptsSh are the sftp options of the fetch as the helper prints them in
	// --self-test and gives them to the shell of the unit: the key and the
	// known_hosts file are the unit's credentials.
	ahfOptsSh = `-F /dev/null -b "$CREDENTIALS_DIRECTORY/batch" -i "$CREDENTIALS_DIRECTORY/fetch-key" -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="$CREDENTIALS_DIRECTORY/known_hosts" -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no`
	// ahfFetchUID is the number the id stub gives the unit's dynamic user (in
	// systemd's range for dynamic users, 61184 to 65519): no file of the test is
	// owned by it.
	ahfFetchUID = "63417"
	// ahfOwnedName is the name of a file the find stub takes for one owned by the
	// dynamic uid (a test cannot chown).
	ahfOwnedName = "ah-fetch-owned"
	// ahfTreeCmd is the command that gives the tree digest of a release folder, as
	// the helper prints it for a second builder.
	ahfTreeCmd = `(cd RELEASE-FOLDER && { find . -mindepth 1 -type d -printf "d %P\n"; find . -type f ! -path ./SHA256SUMS.sig -perm /111 -printf "x %P\n"; find . -type f ! -path ./SHA256SUMS.sig ! -perm /111 -printf "f %P\n"; } | LC_ALL=C sort | sha256sum | cut -d " " -f1)`
	// ahfForeignName is the name of an entry of the fetch folder that the find
	// stub takes for one that the dynamic uid does not own.
	ahfForeignName = "ah-fetch-foreign"
)

// ahfStatus is the /proc/self/status the unit's probe reads in the test mode:
// what a unit that is sandboxed as asked shows.
const ahfStatus = "Name:\tsh\nNoNewPrivs:\t1\nSeccomp:\t2\nSeccomp_filters:\t1\nCapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapBnd:\t0000000000000000\nCapAmb:\t0000000000000000\n"

// ahfMounts is the /proc/self/mounts of the fake host (mount points are host
// paths): the filesystems the second line looks from, and the ones it does not
// (read-only, kernel and network ones).
const ahfMounts = `rootfs / rootfs rw 0 0
/dev/root / ext4 rw,relatime 0 0
/dev/root /var ext4 rw,relatime 0 0
tmpfs /tmp tmpfs rw,nosuid,nodev 0 0
tmpfs /var/tmp tmpfs rw 0 0
tmpfs /dev/shm tmpfs rw 0 0
tmpfs /run tmpfs rw 0 0
tmpfs /run/user tmpfs rw 0 0
proc /proc proc rw 0 0
sysfs /sys sysfs rw 0 0
devtmpfs /dev devtmpfs rw 0 0
/dev/boot /boot ext4 ro,relatime 0 0
server:/export /mnt/net nfs4 rw,relatime 0 0
`

// ahfOwnedStarts are the places the second line starts find from, as it gives
// them (with the prefix of the test mode, sorted and without a repeat).
func ahfOwnedStarts(root string, mounts ...string) []string {
	var starts []string
	for _, m := range mounts {
		starts = append(starts, root+m)
	}
	sort.Strings(starts)
	for i, s := range starts {
		starts[i] = "[" + s + "]"
	}
	return starts
}

// ahfOpts are the sftp options of the fetch as the client gets them after the
// shell of the unit expanded $CREDENTIALS_DIRECTORY: cred is that folder.
func ahfOpts(cred string) string {
	return strings.NewReplacer(`"$CREDENTIALS_DIRECTORY`, cred, `fetch-key"`, "fetch-key", `known_hosts"`, "known_hosts", `batch"`, "batch").Replace(ahfOptsSh)
}

// ahArgs is an option list as the recording stub writes ssh's arguments.
func ahArgs(opts string) string {
	return "[" + strings.Join(strings.Fields(opts), "] [") + "]"
}

// ahfUnitArgs are the arguments of systemd-run, in the helper's order: the one
// property line of the note's Revision 2. root is the prefix of the test mode,
// empty on a host; addr is the AI host's address and host how sftp names it.
func ahfUnitArgs(root, unit, in, uidFile, okFile, addr, host, port, batch string) []string {
	tool := root + "/usr/bin"
	args := []string{"--wait", "--pipe", "--collect", "--quiet", "--expand-environment=no", "--unit=" + unit}
	for _, p := range []string{
		"DynamicUser=yes", "KeyringMode=private", "PrivateTmp=disconnected", "PrivateIPC=yes", "PrivateDevices=yes",
		"InaccessiblePaths=-" + root + "/dev/shm -" + root + "/dev/mqueue -" + root + "/dev/hugepages",
		"ProtectSystem=strict", "ProtectHome=yes", "ReadWritePaths=" + root + "/run/ah-fetch-in",
		"TemporaryFileSystem=" + root + "/run:ro " + root + "/var:ro", "BindReadOnlyPaths=" + root + "/run/systemd/userdb/io.systemd.DynamicUser", "BindPaths=" + root + "/run/ah-fetch-in",
		"NoNewPrivileges=yes", "CapabilityBoundingSet=", "AmbientCapabilities=",
		"RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "LockPersonality=yes", "MemoryDenyWriteExecute=yes", "RestrictRealtime=yes",
		"SystemCallFilter=@system-service", "SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register", "SystemCallArchitectures=native", "SystemCallErrorNumber=EPERM",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes", "ProtectControlGroups=yes",
		"ProtectClock=yes", "ProtectHostname=yes", "ProtectProc=invisible", "ProcSubset=pid",
		"MemoryMax=1G", "TasksMax=32", "LimitFSIZE=536870912", "RuntimeMaxSec=600", "TimeoutStopSec=10",
		"IPAddressDeny=any", "IPAddressAllow=" + addr, "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX",
		"LoadCredential=fetch-key:" + root + "/etc/authority-host/fetch/fetch-key",
		"LoadCredential=known_hosts:" + root + "/etc/authority-host/fetch/known_hosts",
		"LoadCredential=batch:" + batch,
		"ExecStartPre=+" + tool + "/chown " + unit + " " + in,
		"ExecStartPre=+" + tool + "/chmod 0700 " + in,
		"ExecStartPre=+" + tool + `/sh -c "` + tool + "/id -u " + unit + " >" + uidFile + `"`,
		"ExecStartPre=+" + tool + `/sh -c "` + ahfNet(root, addr, unit, okFile[:strings.LastIndex(okFile, "/")]) + `"`,
		"ExecStartPre=" + tool + `/sh -c "` + ahfProbe(root, addr, unit) + `"`,
		"ExecStartPre=+" + tool + `/sh -c "echo ok >` + okFile + `"`,
	} {
		args = append(args, "-p", p)
	}
	args = append(args, "--", "sh", "-c", "exec sftp "+ahfOptsSh+` "$@" </dev/null`, "ah-fetch-sh")
	if port != "" {
		args = append(args, "-o", "Port="+port)
	}
	return append(args, "ah-releases@"+host)
}

// The probe's own lines, one for each way the unit can be less than asked.
const (
	ahfMsgSeccomp  = "the unit has no seccomp filter (Seccomp is not 2)"
	ahfMsgNoNew    = "the unit can gain privileges (NoNewPrivs is not 1)"
	ahfMsgCapBnd   = "the unit has a capability bounding set (CapBnd is not zero)"
	ahfMsgCapEff   = "the unit has an effective capability (CapEff is not zero)"
	ahfMsgPID1     = "the unit sees PID 1 in /proc (ProtectProc=invisible is not in force)"
	ahfMsgProcSys  = "the unit sees /proc/sys (ProcSubset=pid is not in force)"
	ahfMsgIDUn     = "the name service does not know the user of the unit (id -un failed: nss-systemd could not look up the dynamic user, which is not the address rule)"
	ahfMsgMemory   = "the memory limit of the unit is not in force (memory.max is not 1073741824: the memory controller is not on for the unit)"
	ahfMsgPids     = "the task limit of the unit is not in force (pids.max is not 32: the pids controller is not on for the unit)"
	ahfMsgConnect6 = "an IPv6 connect to ::1, outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force for IPv6, this host has no ::1 on its loopback, or this ssh words its connect line differently)"

	// The privileged check of the unit's network: its lines.
	ahfMsgNetSlice = "the unit is not in system.slice (its parent slices are not the ones this helper checked)"
	ahfMsgNetDeny  = "the IPAddressDeny of the unit is not any (0.0.0.0/0 ::/0): the address rule is not what was asked for (systemctl show says the lines below)"
	ahfMsgNetSAll  = "system.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)"
	ahfMsgNetRAll  = "-.slice sets an IPAddressAllow, which is added to that of the unit: the unit may reach more than the AI host (systemctl show says the lines below)"
)

// ahfMsgNetAllow is the line for an IPAddressAllow that is not the AI host's address.
func ahfMsgNetAllow(addr string) string {
	return "the IPAddressAllow of the unit is not exactly the address of the AI host, " + addr + " (systemctl show says the lines below: an IPv6 address has to be written in fetch.conf as systemctl shows it)"
}

// ahfNet is the privileged check of the unit's network, as the helper writes it:
// the ExecStartPre=+ before the probe. work is the helper's work folder.
func ahfNet(root, addr, unit, work string) string {
	tool := root + "/usr/bin"
	full := "/32"
	if strings.Contains(addr, ":") {
		full = "/128"
	}
	show, grep := tool+"/systemctl show", tool+"/grep"
	step := func(test, msg, file string) string {
		return test + ` || { echo \"ah-fetch probe: ` + msg + `\" >&2; ` + tool + `/cat ` + file + ` >&2; exit 1; }; `
	}
	return step(show+" -p Slice --value "+unit+".service >"+work+"/net.slice && "+grep+" -Fxq system.slice "+work+"/net.slice", ahfMsgNetSlice, work+"/net.slice") +
		step(show+" -p IPAddressDeny --value "+unit+".service >"+work+"/net.deny && { "+grep+` -Fxq \"0.0.0.0/0 ::/0\" `+work+"/net.deny || "+grep+` -Fxq \"::/0 0.0.0.0/0\" `+work+"/net.deny; }", ahfMsgNetDeny, work+"/net.deny") +
		step(show+" -p IPAddressAllow --value "+unit+".service >"+work+"/net.allow && { "+grep+" -Fxq "+addr+" "+work+"/net.allow || "+grep+" -Fxq "+addr+full+" "+work+"/net.allow; }", ahfMsgNetAllow(addr), work+"/net.allow") +
		step(show+" -p IPAddressAllow --value -- system.slice >"+work+"/net.sallow && "+grep+` -Eqx \"\" `+work+"/net.sallow && ! "+grep+" -Eq . "+work+"/net.sallow", ahfMsgNetSAll, work+"/net.sallow") +
		step(show+" -p IPAddressAllow --value -- -.slice >"+work+"/net.rallow && "+grep+` -Eqx \"\" `+work+"/net.rallow && ! "+grep+" -Eq . "+work+"/net.rallow", ahfMsgNetRAll, work+"/net.rallow")
}

// ahfMsgConnect is the probe's line for a connect that was not stopped.
func ahfMsgConnect(probeAddr string) string {
	return "a connect to " + probeAddr + ", outside the allow rule, did not give the ssh line of a blocked connect (the address rule is not in force, or this ssh words its connect line differently)"
}

// ahfProbe is the unit's check of its own sandbox, as the helper writes it: the
// last ExecStartPre= with no +. It holds no dollar sign, no percent sign, no
// apostrophe and no backslash but the \" that quotes for systemd and then for the
// shell.
func ahfProbe(root, addr, unit string) string {
	tool := root + "/usr/bin"
	probeAddr := "127.0.0.1"
	if addr == "127.0.0.1" {
		probeAddr = "127.0.0.2"
	}
	step := func(test, msg string) string {
		return test + ` || { echo \"ah-fetch probe: ` + msg + `\" >&2; exit 1; }; `
	}
	check := func(pattern, msg string) string {
		return step(tool+`/grep -Eqx \"`+pattern+`\" `+root+`/proc/self/status`, msg)
	}
	cg := root + "/sys/fs/cgroup/system.slice/" + unit + ".service"
	return check("Seccomp:[[:space:]]+2", ahfMsgSeccomp) +
		check("NoNewPrivs:[[:space:]]+1", ahfMsgNoNew) +
		check("CapBnd:[[:space:]]+0+", ahfMsgCapBnd) +
		check("CapEff:[[:space:]]+0+", ahfMsgCapEff) +
		step("[ ! -e "+root+"/proc/1 ]", ahfMsgPID1) +
		step("[ ! -e "+root+"/proc/sys ]", ahfMsgProcSys) +
		step(tool+"/id -un >/dev/null 2>&1", ahfMsgIDUn) +
		step(tool+"/grep -Fxq 1073741824 "+cg+"/memory.max", ahfMsgMemory) +
		step(tool+"/grep -Fxq 32 "+cg+"/pids.max", ahfMsgPids) +
		step(tool+"/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 "+probeAddr+
			` 2>&1 </dev/null | `+tool+`/grep -Eqx \"ssh: connect to host `+probeAddr+` port 9: (Operation not permitted|Connection timed out)\"`, ahfMsgConnect(probeAddr)) +
		step(tool+"/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -o ProxyCommand=none -o ProxyJump=none -o ClearAllForwardings=yes -P 9 "+`\"[::1]\"`+
			` 2>&1 </dev/null | `+tool+`/grep -Eqx \"ssh: connect to host ::1 port 9: (Operation not permitted|Connection timed out)\"`, ahfMsgConnect6)
}

// ahfBracket is a line of the call record: each argument in brackets.
func ahfBracket(args []string) string {
	return "[" + strings.Join(args, "] [") + "]"
}

// ahfShell is a command line as --self-test prints it: a word with a blank, a
// quote mark or a dollar sign in single quotes.
func ahfShell(args []string) string {
	var words []string
	for _, a := range args {
		if strings.ContainsAny(a, " \t\"$") {
			a = "'" + a + "'"
		}
		words = append(words, a)
	}
	return strings.Join(words, " ")
}

// ahfFix is one fake authority host below root, with its stubs.
type ahfFix struct {
	t      *testing.T
	base   string
	root   string
	ctl    string // the stubs read their switches here, outside the fake host
	calls  string
	export string // what the fetch stub serves: export/ID
	state  string
	mnt    string
	live   string
}

// ahfTool finds a real tool.
func ahfTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("the test needs %s: %v", name, err)
	}
	return p
}

// ahfWrite writes a file, in place of an existing one (a sealed file is read-only).
func ahfWrite(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// ahfSeal makes the files below dir as the switch leaves what it imports: 0555
// for a file that can run and 0444 for any other (a folder stays as it is, so
// that the test can still remove the tree).
func ahfSeal(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o444)
		if info.Mode().Perm()&0o111 != 0 {
			mode = 0o555
		}
		return os.Chmod(p, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// ahfDefaultFiles is a small release: a program, two lists and a unit that
// names its own release folder.
func ahfDefaultFiles(id string) map[string]string {
	return map[string]string{
		"bin/ah-switch":                          "program-v1\n",
		"share/reload.list":                      "systemctl restart ataniq-seat.service\n",
		"share/health.cmd":                       "true\n",
		"etc/systemd/system/ataniq-seat.service": "[Service]\nExecStart=/opt/authority-host/releases/" + id + "/bin/ah-switch run\n",
	}
}

func ahfManifest(id string, counter int) string {
	short := strings.SplitN(id, "-", 2)[1]
	return fmt.Sprintf("id: %s\ncounter: %d\ncommit: %s\nbuilt_on: dev-linux-amd64\ngo_version: go1.27.2\npackage_snapshot: static-2\n",
		id, counter, short+strings.Repeat("0", 40-len(short)))
}

// ahfSums writes the SHA256SUMS of the files below dir (all but SHA256SUMS
// and its signature), in the sort order of the C locale.
func ahfSums(t *testing.T, dir string) {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "SHA256SUMS" || rel == "SHA256SUMS.sig" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i][66:] < lines[j][66:] })
	ahfWrite(t, filepath.Join(dir, "SHA256SUMS"), strings.Join(lines, "\n")+"\n", 0o644)
}

// ahfRelease builds a release folder named id with that counter. edit may
// change the files before they are written ("MANIFEST" and "SHA256SUMS" set
// those two files as they are), and the folder is returned.
func ahfRelease(t *testing.T, dir string, counter int, edit func(files map[string]string)) string {
	t.Helper()
	id := filepath.Base(dir)
	files := ahfDefaultFiles(id)
	if edit != nil {
		edit(files)
	}
	if _, ok := files["MANIFEST"]; !ok {
		files["MANIFEST"] = ahfManifest(id, counter)
	}
	sums, haveSums := files["SHA256SUMS"]
	delete(files, "SHA256SUMS")
	for name, data := range files {
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		ahfWrite(t, filepath.Join(dir, name), data, mode)
	}
	if haveSums {
		ahfWrite(t, filepath.Join(dir, "SHA256SUMS"), sums, 0o644)
	} else {
		ahfSums(t, dir)
	}
	return dir
}

const ahfRec = `{ printf '%s' '@NAME@'; for a in "$@"; do printf ' [%s]' "$a"; done; printf '\n'; } >>'@CALLS@'
`

// The stubs. @CTL@, @CALLS@, @EXPORT@, @CP@, @SETSID@, @FIND@, @ID@, @STATE@
// and @OWNED@ are filled in.
const (
	// A call with -P 9 is the unit's probe (a connect to an address outside the
	// allow rule), not the fetch: it is recorded as probe-connect, and the
	// probe-connect file says how the connect went (the default is EPERM).
	ahfStubSftp = `#!/bin/sh
CTL='@CTL@'
case " $* " in
  *' -P 9 '*)
    printf 'probe-connect [%s]\n' "$*" >>'@CALLS@'
    for h; do :; done
    h=${h#[}; h=${h%]}
    pc=probe-connect
    [ "$h" != ::1 ] || pc=probe-connect-v6
    case "$(cat "$CTL/$pc" 2>/dev/null)" in
      refused) echo "ssh: connect to host $h port 9: Connection refused" >&2; exit 255 ;;
      timeout) echo "ssh: connect to host $h port 9: Connection timed out" >&2; exit 255 ;;
      banner) echo "kex_exchange_identification: Connection timed out during banner exchange" >&2; echo "Connection to $h port 9 timed out" >&2; exit 255 ;;
      suffix) echo "ssh: connect to host $h port 9: Operation not permitted, banner exchange" >&2; exit 255 ;;
      prefix) echo "log: ssh: connect to host $h port 9: Operation not permitted" >&2; exit 255 ;;
      open) echo "Host key verification failed." >&2; exit 255 ;;
      silent) exit 0 ;;
    esac
    echo "ssh: connect to host $h port 9: Operation not permitted" >&2
    exit 255
    ;;
esac
` + ahfRec + `b=; prev=
for a; do [ "$prev" != -b ] || b=$a; prev=$a; done
read -r cmd f1 f2 src dest <"$b"
printf 'sftp-stdin bytes=%s\n' "$(cat | wc -c)" >>'@CALLS@'
printf 'batch [%s] [%s] [%s] [%s] [%s]\n' "$cmd" "$f1" "$f2" "$src" "$dest" >>'@CALLS@'
t0=no; t1=no; t2=no; ct=no
[ -t 0 ] && t0=yes
[ -t 1 ] && t1=yes
[ -t 2 ] && t2=yes
( : </dev/tty ) 2>/dev/null && ct=yes
printf 'sftp-tty stdin=%s stdout=%s stderr=%s ctty=%s\n' "$t0" "$t1" "$t2" "$ct" >>'@CALLS@'
printf 'sftp-cred dir=%s key=%s known=%s\n' "$CREDENTIALS_DIRECTORY" "$(cat "$CREDENTIALS_DIRECTORY/fetch-key" 2>&1)" "$(cat "$CREDENTIALS_DIRECTORY/known_hosts" 2>&1)" >>'@CALLS@'
printf 'sftp-folder mode=%s\n' "$('@STAT@' -c %a "${dest%/*}")" >>'@CALLS@'
if [ -f "$CTL/sftp-open" ]; then chmod 0777 "${dest%/*}"; fi
if [ -f "$CTL/sftp-foreign" ]; then : >"${dest%/*}/@FOREIGN@-x"; fi
if [ -f "$CTL/sftp-noise" ]; then cat "$CTL/sftp-noise"; cat "$CTL/sftp-noise" >&2; fi
if [ -f "$CTL/sftp-hold" ]; then sleep 30 & echo $! >"$CTL/holder.pid"; date +%s%N >"$CTL/sftp-done"; fi
if [ -f "$CTL/sftp-wait" ]; then
  : >"$CTL/sftp-started"
  i=0
  while [ -f "$CTL/sftp-wait" ] && [ "$i" -lt 600 ]; do sleep 0.1; i=$((i + 1)); done
fi
if [ -f "$CTL/sftp-entries" ]; then
  n=$(cat "$CTL/sftp-entries"); i=0
  while [ "$i" -lt "$n" ]; do : >"${dest%/*}/e$i"; i=$((i + 1)); done
fi
if [ -f "$CTL/sftp-rc" ]; then
  cat "$CTL/sftp-msg" >&2
  exit "$(cat "$CTL/sftp-rc")"
fi
id=${src##*/}
if [ ! -d '@EXPORT@'/"$id" ]; then echo "$src: No such file or directory" >&2; exit 1; fi
exec '@CP@' -a --sparse=always '@EXPORT@'/"$id" "$dest"
`
	// systemd-run does what the real one does with a unit that the test can
	// see: it loads the credentials into a folder of its own, runs the
	// privileged steps (ExecStartPre=+), and runs the command with
	// CREDENTIALS_DIRECTORY set. It keeps no sandbox: the properties are only
	// recorded. The unit counts as active while it runs.
	ahfStubSystemdRun = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `printf 'systemd-run-stdin bytes=%s tty=%s\n' "$(cat | wc -c)" "$([ -t 0 ] && echo yes || echo no)" >>'@CALLS@'
rm -f "$CTL/seen-allow" "$CTL/seen-deny"
unit=; pre=; rt=
while [ $# -gt 0 ]; do
  case "$1" in
    --unit=*) unit=${1#--unit=} ;;
    -p)
      shift
      case "$1" in
        LoadCredential=*)
          c=${1#LoadCredential=}; name=${c%%:*}; src=${c#*:}
          mkdir -p "$CTL/cred"
          cat "$src" >"$CTL/cred/$name" || exit 1
          ;;
        RuntimeMaxSec=*) rt=${1#RuntimeMaxSec=} ;;
        IPAddressAllow=*) echo "${1#IPAddressAllow=}" >>"$CTL/seen-allow" ;;
        IPAddressDeny=*) echo "${1#IPAddressDeny=}" >>"$CTL/seen-deny" ;;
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
: >"$CTL/unit-$unit"
if [ -f "$CTL/prestep-fail" ]; then exit 1; fi
if [ -f "$CTL/skip-pre" ]; then pre=; fi
# The unit's cgroup, as systemd makes it: the limits that were set (cg-memory
# and cg-pids say otherwise, cg-none says there is no controller).
if [ ! -f "$CTL/cg-none" ]; then
  cg='@ROOT@/sys/fs/cgroup/system.slice'/"$unit.service"
  mkdir -p "$cg"
  { cat "$CTL/cg-memory" 2>/dev/null || echo 1073741824; } >"$cg/memory.max"
  { cat "$CTL/cg-pids" 2>/dev/null || echo 32; } >"$cg/pids.max"
fi
printf '%s' "$pre" | while IFS= read -r line; do
  case "$line" in *probe.ok*) [ ! -f "$CTL/skip-ok" ] || continue ;; esac
  sh -c "$line" || exit 1
done || exit 1
CREDENTIALS_DIRECTORY="$CTL/cred"
export CREDENTIALS_DIRECTORY
if [ -f "$CTL/run-hang" ]; then echo $$ >"$CTL/hang.pid"; exec sleep 60; fi
if [ -n "$rt" ]; then timeout "$rt" "$@"; else "$@"; fi
rc=$?
if [ "$rc" = 124 ] && [ -f "$CTL/timeout-rc" ]; then rc=$(cat "$CTL/timeout-rc"); fi
rm -f "$CTL/unit-$unit"
exit $rc
`
	// systemctl stop ends the processes the test left in the unit: the one that
	// hangs, and the one that holds the log pipe (it says when it ended that).
	// is-active says what ctl files tell it.
	ahfStubSystemctl = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `case "$1" in
  --version)
    v=$(cat "$CTL/systemd-version" 2>/dev/null || echo 262)
    printf 'systemd %s (%s.1-1-test)\n+PAM +AUDIT +SELINUX\n' "$v" "$v"
    exit 0
    ;;
  show)
    # What systemd says of the unit it was started with (the stub of systemd-run
    # kept the allow and deny it was given), and of its parent slices.
    for last; do :; done
    prop=; prev=
    for a; do [ "$prev" != -p ] || prop=$a; prev=$a; done
    case "$last" in
      system.slice) printf '%s\n' "$(cat "$CTL/show-slice-allow" 2>/dev/null)"; exit 0 ;;
      -.slice) printf '%s\n' "$(cat "$CTL/show-root-allow" 2>/dev/null)"; exit 0 ;;
    esac
    case "$prop" in
      Slice) if [ -f "$CTL/show-slice" ]; then cat "$CTL/show-slice"; else echo system.slice; fi ;;
      IPAddressDeny)
        if [ -f "$CTL/show-deny" ]; then cat "$CTL/show-deny"
        elif grep -qx any "$CTL/seen-deny" 2>/dev/null; then echo '0.0.0.0/0 ::/0'
        else echo; fi
        ;;
      IPAddressAllow)
        if [ -f "$CTL/show-allow" ]; then cat "$CTL/show-allow"
        else v=; while IFS= read -r l; do v="$v${v:+ }$l"; done <"$CTL/seen-allow" 2>/dev/null; printf '%s\n' "$v"; fi
        ;;
    esac
    exit 0
    ;;
  stop)
    for f in hang.pid holder.pid; do
      if [ -f "$CTL/$f" ] && [ ! -f "$CTL/$f.ended" ]; then
        pid=$(cat "$CTL/$f")
        if kill -KILL "$pid" 2>/dev/null; then
          date +%s%N >"$CTL/stop-at"
          echo "$pid" >"$CTL/stop-killed"
        fi
        : >"$CTL/$f.ended"
      fi
    done
    exit 0
    ;;
  is-active)
    '@WC@' -c 2>/dev/null <'@STATE@/fetch.out' >"$CTL/fetchout-size"
    if [ -f "$CTL/unit-stuck" ]; then echo active; exit 0; fi
    if [ -f "$CTL/unit-state" ]; then cat "$CTL/unit-state"; exit 3; fi
    if [ -f "$CTL/unit-busy" ]; then
      c=$(cat "$CTL/unit-seen" 2>/dev/null || echo 0); c=$((c + 1)); echo "$c" >"$CTL/unit-seen"
      if [ "$c" -le "$(cat "$CTL/unit-busy")" ]; then echo active; exit 0; fi
    fi
    echo inactive
    exit 3
    ;;
esac
exit 0
`
	// The id stub knows the unit's dynamic user, which the test host has not.
	ahfStubID = `#!/bin/sh
if [ "$#" = 1 ] && [ "$1" = -un ] && [ -f '@CTL@/idun-fail' ]; then echo "id: cannot find name for user ID ` + ahfFetchUID + `" >&2; exit 1; fi
case "$2" in ah-fetch-*) if [ "$1" = -u ]; then if [ -f '@CTL@/id-bad' ]; then echo not-a-uid; elif [ -f '@CTL@/id-value' ]; then cat '@CTL@/id-value'; else echo '` + ahfFetchUID + `'; fi; exit 0; fi ;; esac
exec '@ID@' "$@"
`
	// The find stub stands in for files of the dynamic user: a test that cannot
	// chown plants files named ah-fetch-owned*, and a find that is asked for the
	// user's number looks for those names instead. Every such find is recorded.
	// A find that asks for the entries the uid does not own (! -uid) is the check
	// of the fetch folder: it is recorded as find-foreign and looks for names
	// ah-fetch-foreign* instead.
	ahfStubFind = `#!/bin/sh
prev=; pp=; hit=no; neg=no
if [ -f '@CTL@/find-any-fail' ]; then
  pat=$(cat '@CTL@/find-any-fail')
  case "$*" in *"$pat"*) echo "find: simulated failure" >&2; exit 1 ;; esac
fi
for a; do
  if [ "$prev" = -uid ]; then
    if [ "$pp" = '!' ]; then neg=yes; elif [ "$a" = '` + ahfFetchUID + `' ]; then hit=yes; fi
  fi
  pp=$prev; prev=$a
done
if [ "$neg" = yes ]; then
  { printf 'find-foreign'; for a; do printf ' [%s]' "$a"; done; printf '\n'; } >>'@CALLS@'
  i=$#
  while [ "$i" -gt 0 ]; do
    if [ "$1" = '!' ] && [ "$2" = -uid ]; then set -- "$@" -name '@FOREIGN@*'; shift 3; i=$((i - 3)); else set -- "$@" "$1"; shift; i=$((i - 1)); fi
  done
elif [ "$hit" = yes ]; then
` + ahfRec + `  [ ! -f '@CTL@/find-hang' ] || exec sleep 60
  if [ -f '@CTL@/find-fail' ]; then
    pat=$(cat '@CTL@/find-fail')
    case "$*" in *"$pat"*) echo "find: '$pat': Permission denied" >&2; exit 1 ;; esac
  fi
  i=$#
  while [ "$i" -gt 0 ]; do
    if [ "$1" = -uid ] && [ "$2" = '` + ahfFetchUID + `' ]; then set -- "$@" -name '@OWNED@*'; shift 2; i=$((i - 2)); else set -- "$@" "$1"; shift; i=$((i - 1)); fi
  done
  if [ -f '@CTL@/find-mkdir-unexpected' ]; then
    for d in '@STATE@'/work.*; do mkdir "$d/unexpected.txt"; done
  fi
  if [ -f '@CTL@/find-rcdir' ]; then
    for d in '@STATE@'/work.*; do rm -f "$d/owned.rc"; mkdir "$d/owned.rc"; done
  fi
  '@FIND@' "$@"
  rc=$?
  if [ -f '@CTL@/find-stderr' ]; then cat '@CTL@/find-stderr' >&2; fi
  if [ -f '@CTL@/find-rc' ]; then exit "$(cat '@CTL@/find-rc')"; fi
  exit $rc
fi
exec '@FIND@' "$@"
`
	// The tools of the comparison with the live release fail (status 2) when a
	// ctl file named for the tool holds a text that their arguments contain.
	ahfStubFailing = `#!/bin/sh
if [ -f '@CTL@/fail-@NAME@' ]; then
  pat=$(cat '@CTL@/fail-@NAME@')
  case "$*" in *"$pat"*) echo "@NAME@: simulated failure" >&2; exit 2 ;; esac
fi
exec '@REAL@' "$@"
`
	ahfStubSetsid = `#!/bin/sh
` + ahfRec + `exec '@SETSID@' "$@"
`
	// The cp stub records the mode of the folder the stage is copied from: a
	// fetch folder that is not 0700 then is one that was left open.
	ahfStubCp = `#!/bin/sh
` + ahfRec + `if [ "$1" = -R ]; then
  for a; do pre=$last; last=$a; done
  s=${pre%/.}
  printf 'cp-folder mode=%s\n' "$('@STAT@' -c %a "${s%/*}")" >>'@CALLS@'
fi
exec '@CP@' "$@"
`
	ahfStubQuiet = `#!/bin/sh
` + ahfRec + `[ ! -f '@CTL@/@NAME@-fail' ] || exit 1
[ "$1" != root:root ] || [ ! -f '@CTL@/chown-back-fail' ] || exit 1
exit 0
`
	// The mount stub fails for every target with mount-fail.
	ahfStubMount = `#!/bin/sh
` + ahfRec + `[ ! -f '@CTL@/mount-fail' ] || exit 1
exit 0
`
	ahfStubKeygen = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `case "$2" in
  sign)
    env >"$CTL/keygen.env"
    if [ -f "$CTL/sign-fail" ]; then echo "incorrect passphrase supplied to decrypt private key" >&2; exit 255; fi
    for last; do :; done
    printf 'SIGSTUB\n' >"$last.sig"
    echo "Signing file $last"
    exit 0
    ;;
  verify)
    cat >/dev/null
    if [ -f "$CTL/verify-fail" ]; then echo "Could not verify signature." >&2; exit 255; fi
    echo 'Good "authority-host-release" signature for release-signer with ED25519 key SHA256:stub'
    exit 0
    ;;
esac
exit 4
`
	ahfStubSwitch = `#!/bin/sh
CTL='@CTL@'
` + ahfRec + `printf 'ah-switch-self [%s]\n' "$0" >>'@CALLS@'
case "$1" in
  status)
    echo "status: nothing is owed; the ack is: ah-switch ack"
    exit 0
    ;;
  --dry)
    printf 'ah-switch-stage sig=%s\n' "$([ -f "$3/SHA256SUMS.sig" ] && echo yes || echo no)" >>'@CALLS@'
    if [ -f "$CTL/dry-fail" ]; then printf 'step 1/9 verify: FAILED: unit-env-missing\033[2J\007\r\n' >&2; exit 1; fi
    printf 'dry run ok\033[2J\007\rtail\n'
    exit 0
    ;;
esac
printf 'ah-switch-stage sig=%s\n' "$([ -f "$2/SHA256SUMS.sig" ] && echo yes || echo no)" >>'@CALLS@'
if [ -f "$CTL/switch-wait" ]; then
  : >"$CTL/switch-ready"
  i=0
  while [ -f "$CTL/switch-wait" ] && [ "$i" -lt 600 ]; do sleep 0.1; i=$((i + 1)); done
  : >"$CTL/switch-survived"
fi
if [ -f "$CTL/switch-noise" ]; then printf '\033[2Jswitch noise\n'; fi
if [ -f "$CTL/switch-rc" ]; then exit "$(cat "$CTL/switch-rc")"; fi
echo "switched"
`
)

func newAhf(t *testing.T) *ahfFix {
	t.Helper()
	base := t.TempDir()
	f := &ahfFix{t: t, base: base, root: filepath.Join(base, "root"), ctl: filepath.Join(base, "ctl")}
	f.calls = filepath.Join(f.ctl, "calls")
	f.export = filepath.Join(f.ctl, "export")
	f.state = filepath.Join(f.root, "var/lib/ah-fetch")
	f.mnt = filepath.Join(f.root, "run/ah-fetch-in")
	for _, d := range []string{"etc/authority-host/fetch", "var/lib/authority-host", "opt/authority-host/releases", "usr/bin", "usr/local/sbin", "run", "proc/self", "root/ataniq-signing", "tmp", "var/tmp", "dev/shm", "run/lock", "run/user", "proc", "sys", "dev", "boot", "mnt/net"} {
		if err := os.MkdirAll(filepath.Join(f.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ahfWrite(t, filepath.Join(f.root, "proc/self/mounts"), ahfMounts, 0o644)
	ahfWrite(t, filepath.Join(f.root, "proc/self/status"), ahfStatus, 0o644)
	if err := os.MkdirAll(f.export, 0o755); err != nil {
		t.Fatal(err)
	}
	ahfWrite(t, filepath.Join(f.root, "etc/authority-host/fetch.conf"), "# the AI host\nAI_HOST="+ahfHost+"\nAI_PORT=2222\n", 0o600)
	ahfWrite(t, filepath.Join(f.root, "etc/authority-host/fetch/known_hosts"), ahfHost+" ssh-ed25519 AAAA\n", 0o644)
	ahfWrite(t, filepath.Join(f.root, "etc/authority-host/allowed_signers"), "release-signer ssh-ed25519 AAAA release-signer\n", 0o644)
	ahfWrite(t, filepath.Join(f.root, "etc/authority-host/fetch/fetch-key"), "fetch-key-secret\n", 0o600)
	ahfWrite(t, filepath.Join(f.root, "root/ataniq-signing/owner_ed25519"), "key\n", 0o400)
	ahfWrite(t, filepath.Join(f.root, "var/lib/authority-host/highest-counter"), "16\n", 0o644)
	f.live = ahfRelease(t, filepath.Join(f.root, "opt/authority-host/releases", ahfLiveID), 16, nil)
	// The live release is as the switch leaves it: 0444 and 0555.
	ahfSeal(t, f.live)
	if err := os.Symlink("releases/"+ahfLiveID, filepath.Join(f.root, "opt/authority-host/current")); err != nil {
		t.Fatal(err)
	}
	ahfRelease(t, filepath.Join(f.export, ahfID), 17, nil)

	bin := filepath.Join(f.root, "usr/bin")
	for _, name := range strings.Fields("cat chmod cmp date du env flock grep head mkdir mktemp rm sh sha256sum sleep timeout wc") {
		if err := os.Symlink(ahfTool(t, name), filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	fill := strings.NewReplacer("@CTL@", f.ctl, "@CALLS@", f.calls, "@EXPORT@", f.export, "@CP@", ahfTool(t, "cp"), "@SETSID@", ahfTool(t, "setsid"), "@FIND@", ahfTool(t, "find"), "@ID@", ahfTool(t, "id"), "@ROOT@", f.root, "@STAT@", ahfTool(t, "stat"), "@WC@", ahfTool(t, "wc"), "@STATE@", f.state, "@OWNED@", ahfOwnedName, "@FOREIGN@", ahfForeignName)
	stub := func(path, name, body string) {
		ahfWrite(t, path, fill.Replace(strings.NewReplacer("@NAME@", name).Replace(body)), 0o755)
	}
	for _, name := range []string{"comm", "cut", "diff", "sed", "sort"} {
		ahfWrite(t, filepath.Join(bin, name), strings.NewReplacer("@NAME@", name, "@REAL@", ahfTool(t, name), "@CTL@", f.ctl).Replace(ahfStubFailing), 0o755)
	}
	stub(filepath.Join(bin, "sftp"), "sftp", ahfStubSftp)
	stub(filepath.Join(bin, "systemd-run"), "systemd-run", ahfStubSystemdRun)
	stub(filepath.Join(bin, "systemctl"), "systemctl", ahfStubSystemctl)
	stub(filepath.Join(bin, "id"), "id", ahfStubID)
	stub(filepath.Join(bin, "find"), "find", ahfStubFind)
	stub(filepath.Join(bin, "setsid"), "setsid", ahfStubSetsid)
	stub(filepath.Join(bin, "cp"), "cp", ahfStubCp)
	for _, name := range []string{"umount", "chown"} {
		stub(filepath.Join(bin, name), name, ahfStubQuiet)
	}
	stub(filepath.Join(bin, "mount"), "mount", ahfStubMount)
	stub(filepath.Join(bin, "ssh-keygen"), "ssh-keygen", ahfStubKeygen)
	stub(filepath.Join(f.root, "usr/local/sbin/ah-switch"), "ah-switch", ahfStubSwitch)
	return f
}

// ctlSet makes a switch file of the stubs.
func (f *ahfFix) ctlSet(name, data string) {
	f.t.Helper()
	ahfWrite(f.t, filepath.Join(f.ctl, name), data, 0o644)
}

// mkState makes the state folder as the helper does, for a test that puts
// something in it first.
func (f *ahfFix) mkState() {
	f.t.Helper()
	if err := os.MkdirAll(f.state, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(f.state, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *ahfFix) ctlClear(name string) {
	_ = os.Remove(filepath.Join(f.ctl, name))
}

func (f *ahfFix) env() []string {
	return []string{
		"PATH=/usr/bin:/bin", "HOME=" + f.base, "SUDO_USER=owner",
		"SSH_ASKPASS=/evil/askpass", "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "SSH_AUTH_SOCK=/evil/agent",
	}
}

func (f *ahfFix) command(stdin string, args ...string) *exec.Cmd {
	cmd := exec.Command("/bin/sh", append([]string{filepath.Join(root(f.t), ahfScript), "--root", f.root}, args...)...)
	cmd.Dir = f.base
	cmd.Env = f.env()
	cmd.Stdin = strings.NewReader(stdin)
	return cmd
}

// run runs the helper to its end and returns its output (both streams) and
// exit status.
func (f *ahfFix) run(stdin string, args ...string) (string, int) {
	f.t.Helper()
	out, err := f.command(stdin, args...).CombinedOutput()
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			f.t.Fatalf("the helper did not run: %v", err)
		}
		return string(out), exit.ExitCode()
	}
	return string(out), 0
}

// pull runs `ah-fetch ID` with the answers typed at its prompts.
func (f *ahfFix) pull(stdin string, extra ...string) (string, int) {
	f.t.Helper()
	return f.run(stdin, append(extra, ahfID)...)
}

func (f *ahfFix) callLines() []string {
	f.t.Helper()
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

// index is the position of the first call with the prefix at or after from, or -1.
func (f *ahfFix) index(prefix string, from int) int {
	for i, line := range f.callLines() {
		if i >= from && strings.HasPrefix(line, prefix) {
			return i
		}
	}
	return -1
}

var ahfStageName = regexp.MustCompile(`^[0-9]{4,18}-[0-9a-f]{7,40}\.[A-Za-z0-9]{8}$`)

// stages lists the stage folders and the markers of the state folder.
func (f *ahfFix) stages() (dirs, markers []string) {
	entries, err := os.ReadDir(f.state)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		f.t.Fatal(err)
	}
	for _, e := range entries {
		switch {
		case e.IsDir() && ahfStageName.MatchString(e.Name()):
			dirs = append(dirs, filepath.Join(f.state, e.Name()))
		case strings.HasSuffix(e.Name(), ".kept"):
			markers = append(markers, filepath.Join(f.state, e.Name()))
		}
	}
	return dirs, markers
}

func (f *ahfFix) noStage() {
	f.t.Helper()
	if dirs, markers := f.stages(); len(dirs) != 0 || len(markers) != 0 {
		f.t.Errorf("a stage is left: %v %v", dirs, markers)
	}
}

func (f *ahfFix) never(prefixes ...string) {
	f.t.Helper()
	for _, p := range prefixes {
		if got := f.called(p); len(got) != 0 {
			f.t.Errorf("%q was called: %v", p, got)
		}
	}
}

// refused checks a refusal: exit 1, the message, no signing, no switch, no
// stage left behind.
func (f *ahfFix) refused(out string, code int, msg string) {
	f.t.Helper()
	if code != 1 || !strings.Contains(out, msg) {
		f.t.Errorf("want exit 1 and %q, got exit %d:\n%s", msg, code, out)
	}
	f.never("ssh-keygen", "ah-switch")
	f.noStage()
	if strings.ContainsRune(out, 0x1b) {
		f.t.Errorf("the output holds a raw escape byte:\n%q", out)
	}
}

// exportRelease makes export/id with a counter and edits.
func (f *ahfFix) exportRelease(id string, counter int, edit func(files map[string]string)) string {
	f.t.Helper()
	dir := filepath.Join(f.export, id)
	if err := os.RemoveAll(dir); err != nil {
		f.t.Fatal(err)
	}
	return ahfRelease(f.t, dir, counter, edit)
}

// replaceRelease makes the release of the default ID again, edited.
func (f *ahfFix) replaceRelease(edit func(files map[string]string)) string {
	return f.exportRelease(ahfID, 17, edit)
}

// ahfAll has the answers of a whole run: the ID at the first prompt and at the second.
const ahfAll = ahfID + "\n" + ahfID + "\n"

func TestAuthorityHostFetch(t *testing.T) {
	t.Run("SelfTestPrintsPinnedOptions", func(t *testing.T) {
		out, err := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--self-test").CombinedOutput()
		if err != nil {
			t.Fatalf("--self-test: %v\n%s", err, out)
		}
		lines := strings.Split(string(out), "\n")
		// The one systemd-run line, with its placeholders: the line a pull runs.
		unitLine := "setsid -w systemd-run " + ahfShell(ahfUnitArgs("", "ah-fetch-SUFFIX", "FETCH-FOLDER", "WORK-FOLDER/fetch.uid", "WORK-FOLDER/probe.ok", "AI-HOST-ADDR", "AI-HOST-ADDR", "", "WORK-FOLDER/batch")) + " </dev/null"
		for _, want := range []string{
			"sftp: sftp " + ahfOptsSh + " [-o Port=PORT] ah-releases@AI-HOST-ADDR",
			"tools: " + ahfTools,
			"fetch folder: /run/ah-fetch-in (tmpfs " + ahfMountOpts + ")",
			"fetch key and known_hosts: /etc/authority-host/fetch/fetch-key and /etc/authority-host/fetch/known_hosts, by LoadCredential= only",
			"fetch: " + unitLine + ", batch (a credential of the unit, so that the unit's input is /dev/null): get -R -p /releases/ID FETCH-FOLDER/ID",
			"second line: after every fetch that started, stop the unit once and refuse when systemctl is-active (asked until it is gone, at most 2 s) says it is still there, or when a file owned by the unit's dynamic uid (one in 61184-65519, else refused) exists outside the fetch folder: find -xdev MOUNT-POINT... -uid UID, one MOUNT-POINT for each local filesystem of /proc/self/mounts that is not read-only (not proc, sysfs, devtmpfs, network or kernel filesystems; a writable FUSE mount is looked at by a find of its own, and one that cannot be looked at is named and stops the run), at most 300 s in all; a look is clean only when every find recorded a status of 0 and wrote nothing on its standard error (any other status, no status or any standard error stops the run); the count is printed and the list is written to /var/lib/ah-fetch/owned.list",
			"systemd: a pull refuses a systemd older than 256 (systemctl --version); the unit's own probe (an ExecStartPre= with no +, the last of the unit's own steps) stops it before sftp starts unless /proc/self/status shows Seccomp 2, NoNewPrivs 1 and all-zero CapBnd and CapEff, /proc/1 and /proc/sys are not there, id -un names the unit's user, its cgroup holds memory.max 1073741824 and pids.max 32, and a TCP connect to an address outside the allow rule fails with the whole ssh line (Operation not permitted or Connection timed out), over IPv4 (127.0.0.1) and over IPv6 (::1); a privileged step before it (ExecStartPre=+) reads systemctl show and stops the unit unless it is in system.slice, its IPAddressDeny is any (0.0.0.0/0 ::/0), its IPAddressAllow is the AI host's address and nothing else, and neither system.slice nor -.slice sets an IPAddressAllow; the privileged step after the probe writes probe.ok in the work folder, and a probe failure is reported only when that marker is absent (a probe line in the output of a unit with the marker is the AI host's)",
			"hidden: the host's /dev/shm, /dev/mqueue and /dev/hugepages (InaccessiblePaths=; PrivateDevices=yes alone would bind them into the unit's /dev), all of /run but the one userdb socket and the fetch folder (TemporaryFileSystem=/run:ro), all of /var (TemporaryFileSystem=/var:ro; only the privileged ExecStartPre= steps use /var/lib/ah-fetch, outside the unit's namespace); a socket file in another folder (/etc, /usr, /srv, /opt, /mnt, /media) stays reachable when its mode lets the unit's user connect, and so do the abstract-namespace sockets of the host's network namespace",
			"timeout: a fetch took longer than 600 s only by the measured time, never by an exit code (124, 137 and 143 after a short time are a failed fetch whose exit code the AI host can choose)",
			"tree digest: a second builder runs, in the folder of his own build of the release, " + ahfTreeCmd + "; it must match the tree sha256 shown next to the SHA256SUMS one (executable bits and folders, which SHA256SUMS does not cover); both digests have to match",
			"limits: 20000 entries, 2 GiB in all, 512 MiB per file, 128 bytes per name, 16 folders deep, 512 bytes per path; a counter jump above 8 needs --counter-jump N",
			"manifest values: go_version, built_on and package_snapshot match ^[A-Za-z0-9._:+-]{1,128}$",
			"sign: env -i PATH=... LC_ALL=C ssh-keygen -Y sign -f SIGN-KEY -n authority-host-release STAGE/SHA256SUMS (SIGN-KEY default /root/ataniq-signing/owner_ed25519)",
			"switch: /usr/local/sbin/ah-switch --dry --from STAGE ID, then /usr/local/sbin/ah-switch --from STAGE ID",
		} {
			found := false
			for _, line := range lines {
				found = found || line == want
			}
			if !found {
				t.Errorf("--self-test does not print the line\n%s\nit printed\n%s", want, out)
			}
		}
		// The line it prints is the line it runs: a real run starts sftp with
		// the same options, then the port and the account.
		f := newAhf(t)
		if out, code := f.pull(""); code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		want := "sftp " + ahArgs(ahfOpts(f.ctl+"/cred")+" -o Port=2222 ah-releases@"+ahfHost)
		if got := f.called("sftp "); len(got) != 1 || got[0] != want {
			t.Errorf("the fetch ran\n%v\nwant\n%s", got, want)
		}
	})

	t.Run("SelfTestRunsNothing", func(t *testing.T) {
		f := newAhf(t)
		before := ahSnapshot(t, f.base)
		for _, args := range [][]string{{"--self-test"}, {"--root", f.root, "--self-test"}, {"--self-test", ahfID}} {
			cmd := exec.Command("/bin/sh", append([]string{filepath.Join(root(t), ahfScript)}, args...)...)
			cmd.Dir = f.base
			cmd.Env = f.env()
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "nothing was run, read or written") {
				t.Errorf("%v: %v\n%s", args, err, out)
			}
		}
		if got := f.callLines(); got != nil {
			t.Errorf("--self-test called %v", got)
		}
		if after := ahSnapshot(t, f.base); strings.Join(after, "\n") != strings.Join(before, "\n") {
			t.Errorf("--self-test changed the tree\nbefore %v\nafter  %v", before, after)
		}
		// Without --root it asks for root, and does nothing else.
		cmd := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), ahfID)
		cmd.Env = f.env()
		cmd.Dir = f.base
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "run as root") {
			t.Errorf("not root: %s", out)
		}
	})

	t.Run("RefusesControlBytesInManifest", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(func(m map[string]string) {
			m["MANIFEST"] = strings.Replace(ahfManifest(ahfID, 17), "go1.27.2", "go1.27.2\x1b[2J\x1b[Hnothing changed", 1)
		})
		out, code := f.pull(ahfAll)
		f.refused(out, code, "control byte in MANIFEST")

		f.replaceRelease(func(m map[string]string) {
			m["SHA256SUMS"] = "\x1b[2J" + strings.Repeat("a", 64) + "  share/health.cmd\n"
		})
		out, code = f.pull(ahfAll)
		f.refused(out, code, "control byte in SHA256SUMS")

		// A carriage return is a control byte too.
		f.replaceRelease(func(m map[string]string) {
			m["MANIFEST"] = strings.Replace(ahfManifest(ahfID, 17), "\n", "\r\n", 1)
		})
		out, code = f.pull(ahfAll)
		f.refused(out, code, "control byte in MANIFEST")
	})

	t.Run("DiffNeverPrintsControlBytes", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(func(m map[string]string) {
			m["share/reload.list"] = "systemctl restart ataniq-seat.service\n\x1b[2J\x1b[1;1Hunchanged\x07\r\n"
			m["share/health.cmd"] = "true\nsystemctl status ataniq-seat.service\n"
		})
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		for _, raw := range []rune{0x1b, 0x07, '\r'} {
			if strings.ContainsRune(out, raw) {
				t.Errorf("the output holds the control byte %#x:\n%q", raw, out)
			}
		}
		for _, want := range []string{
			"changed share/reload.list: changed, holds control bytes: not shown",
			"+systemctl status ataniq-seat.service", // a printable change is shown as a diff
			"2 unexpected changes",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		f.never("ssh-keygen", "ah-switch")
	})

	t.Run("FetchOutputNeverReachesTerminal", func(t *testing.T) {
		const noise = "\x1b[2Jclear screen\x1b]0;a title\x07\r\n"
		noRaw := func(out string) {
			t.Helper()
			for _, raw := range []rune{0x1b, 0x07, '\r'} {
				if strings.ContainsRune(out, raw) {
					t.Errorf("a raw control byte %#x reached the terminal:\n%q", raw, out)
				}
			}
		}
		// A fetch that works shows nothing it wrote.
		f := newAhf(t)
		f.ctlSet("sftp-noise", noise)
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		noRaw(out)
		if strings.Contains(out, "clear screen") || strings.Contains(out, "output of the fetch") {
			t.Errorf("the output of a fetch that worked is shown:\n%s", out)
		}
		// The root-only log is the helper's own, and is gone when it ends.
		if _, err := os.Stat(filepath.Join(f.state, "fetch.out")); err == nil {
			t.Error("fetch.out is left")
		}

		// A fetch that fails shows it, each line after '| ' and made visible.
		g := newAhf(t)
		g.ctlSet("sftp-noise", noise)
		g.ctlSet("sftp-rc", "1")
		g.ctlSet("sftp-msg", "connection refused\n")
		out, code = g.pull("")
		g.refused(out, code, "the fetch failed")
		noRaw(out)
		for _, want := range []string{"output of the fetch", "| ^[[2Jclear screen^[]0;a title^G^M", "| connection refused"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		// Every line of what the fetch wrote carries the prefix: none starts a line of its own.
		inLog := false
		for _, line := range strings.Split(out, "\n") {
			switch {
			case strings.HasPrefix(line, "output of the fetch"):
				inLog = true
			case inLog && line == "":
				inLog = false
			case inLog && !strings.HasPrefix(line, "| "):
				t.Errorf("a line of the fetch's output has no prefix: %q", line)
			}
		}
		if _, err := os.Stat(filepath.Join(g.state, "fetch.out")); err == nil {
			t.Error("fetch.out is left after a failed fetch")
		}
		// A line that looks like the helper's own is behind the prefix.
		h := newAhf(t)
		h.ctlSet("sftp-noise", "release 0017-ab12cd3: no unexpected change\n")
		h.ctlSet("sftp-rc", "1")
		out, _ = h.pull("")
		if strings.Contains(out, "\nrelease 0017-ab12cd3: no unexpected change") || !strings.Contains(out, "| release 0017-ab12cd3: no unexpected change") {
			t.Errorf("a forged line is not behind the prefix:\n%s", out)
		}
	})

	t.Run("TypedTextNeverLogged", func(t *testing.T) {
		f := newAhf(t)
		const one, two = "TYPED-TEXT-ONE-7f3a", "TYPED-TEXT-TWO-91bc"
		out, code := f.pull(one + "\n")
		if code != 1 || strings.Contains(out, one) {
			t.Errorf("exit %d\n%s", code, out)
		}
		out, code = f.pull(ahfID + "\n" + two + "\n")
		if code != 1 || strings.Contains(out, two) {
			t.Errorf("exit %d\n%s", code, out)
		}
		for _, dir := range []string{f.root, f.ctl} {
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
					return nil
				}
				data, _ := os.ReadFile(p)
				for _, typed := range []string{one, two} {
					if bytes.Contains(data, []byte(typed)) {
						t.Errorf("%s holds what was typed", p)
					}
				}
				return nil
			})
		}
		// The log has its fields, and only a yes or no for the second ID.
		log, err := os.ReadFile(filepath.Join(f.state, "log"))
		if err != nil || !regexp.MustCompile(`(?m)^\S+ `+ahfID+` [0-9a-f]{64} owner kept typed-twice=no$`).Match(log) {
			t.Errorf("log: %v\n%s", err, log)
		}
		// A run that is typed twice says so.
		f2 := newAhf(t)
		if out, code := f2.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		log, _ = os.ReadFile(filepath.Join(f2.state, "log"))
		if !regexp.MustCompile(`(?m)^\S+ ` + ahfID + ` [0-9a-f]{64} owner switched typed-twice=yes$`).Match(log) {
			t.Errorf("log: %s", log)
		}
	})

	t.Run("FetchFolderIsCappedTmpfsOutsideHomes", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		wantMount := "mount [-t] [tmpfs] [-o] [" + ahfMountOpts + "] [tmpfs] [" + f.mnt + "]"
		if got := f.called("mount [-t] [tmpfs] [-o] [" + ahfMountOpts + "]"); len(got) != 1 || got[0] != wantMount {
			t.Errorf("mount: %v\nwant %s", got, wantMount)
		}
		batch := f.called("batch ")
		if len(batch) != 1 {
			t.Fatalf("batch: %v", batch)
		}
		m := regexp.MustCompile(`^batch \[get\] \[-R\] \[-p\] \[/releases/` + ahfID + `\] \[(.*)\]$`).FindStringSubmatch(batch[0])
		if m == nil {
			t.Fatalf("the sftp batch is %s", batch[0])
		}
		dest := m[1]
		if !strings.HasPrefix(dest, f.mnt+"/in.") || !strings.HasSuffix(dest, "/"+ahfID) {
			t.Errorf("the fetch folder %s is not in the tmpfs %s", dest, f.mnt)
		}
		for _, home := range []string{"var/lib", "root", "home"} {
			if strings.HasPrefix(dest, filepath.Join(f.root, home)+"/") {
				t.Errorf("the fetch folder is in a home: %s", dest)
			}
		}
		// The folder is root's and 0700 until the unit starts: the unit's own
		// privileged step gives it to the unit's user and no one else (it is never
		// open to others), and it is the only place the unit may write.
		folder := filepath.Dir(dest)
		if got := f.called("sftp-folder "); len(got) != 1 || got[0] != "sftp-folder mode=700" {
			t.Errorf("the folder when the client starts: %v", got)
		}
		run := f.called("systemd-run ")
		if len(run) != 1 {
			t.Fatalf("systemd-run: %v", run)
		}
		unit := regexp.MustCompile(`\[--unit=(ah-fetch-[A-Za-z0-9]{8})\]`).FindStringSubmatch(run[0])[1]
		if n := strings.Count(run[0], "[ReadWritePaths="); n != 1 || !strings.Contains(run[0], "[ReadWritePaths="+f.mnt+"] ") {
			t.Errorf("the unit may write elsewhere than the fetch tmpfs: %s", run[0])
		}
		for _, want := range []string{"[ExecStartPre=+" + f.root + "/usr/bin/chown " + unit + " " + folder + "]", "[ExecStartPre=+" + f.root + "/usr/bin/chmod 0700 " + folder + "]"} {
			if strings.Count(run[0], want) != 1 {
				t.Errorf("the unit's own step does not give the folder to the unit's user and 0700 (%s): %s", want, run[0])
			}
		}
		// Nothing makes it open to others: no 0777, no go+w, no a+w, no sticky bit.
		for _, m := range regexp.MustCompile(`chmod ([^ \]]+)`).FindAllStringSubmatch(run[0], -1) {
			if m[1] != "0700" {
				t.Errorf("the unit's steps give the folder the mode %s, not 0700: %s", m[1], run[0])
			}
		}
		// It goes to the unit's user, and back to root as soon as the unit is gone
		// and before anything reads it (the scan, the copy).
		chowns := f.called("chown [")
		if len(chowns) != 3 || chowns[0] != "chown ["+unit+"] ["+folder+"]" || chowns[1] != "chown [root:root] ["+folder+"]" || !strings.HasPrefix(chowns[2], "chown [-R] [root:root] ["+f.state+"/"+ahfID+".") {
			t.Errorf("chown: %v", chowns)
		}
		iUnitChown, iBack, iActive, iFind, iCpAt := f.index("chown ["+unit+"]", 0), f.index("chown [root:root] ["+folder+"]", 0), f.index("systemctl [is-active]", 0), f.index("find ", 0), f.index("cp ", 0)
		if !(0 <= iUnitChown && iUnitChown < f.index("sftp ", 0) && f.index("sftp ", 0) < iActive && iActive < iBack && iBack < iFind && iFind < iCpAt) {
			t.Errorf("order: chown to the unit %d, sftp %d, is-active %d, chown back %d, scan %d, cp %d\n%v", iUnitChown, f.index("sftp ", 0), iActive, iBack, iFind, iCpAt, f.callLines())
		}
		if got := f.called("cp-folder "); len(got) != 1 || got[0] != "cp-folder mode=700" {
			t.Errorf("the folder when the copy starts: %v", got)
		}
		// The fetch's entries are checked against the unit's uid, once, after the scan
		// for stray files and before the copy.
		if got := f.called("find-foreign "); len(got) != 1 || !strings.Contains(got[0], "[!] [-uid] ["+ahfFetchUID+"]") || !strings.HasPrefix(got[0], "find-foreign ["+folder+"]") {
			t.Errorf("the check of who owns the fetch's entries: %v", got)
		}
		if iForeign := f.index("find-foreign ", 0); !(iFind < iForeign && iForeign < iCpAt) {
			t.Errorf("order: scan %d, owner check %d, cp %d", iFind, iForeign, iCpAt)
		}
		iMount, iSftp, iCp, iUmount := f.index("mount ", 0), f.index("sftp ", 0), f.index("cp ", 0), f.index("umount ", 0)
		if !(iMount >= 0 && iMount < iSftp && iSftp < iCp && iCp < iUmount) {
			t.Errorf("order: mount %d sftp %d cp %d umount %d\n%v", iMount, iSftp, iCp, iUmount, f.callLines())
		}
		if entries, _ := os.ReadDir(f.mnt); len(entries) != 0 {
			t.Errorf("the fetch folder is left: %v", entries)
		}
		// A tmpfs that is already mounted is refused before anything is fetched.
		f2 := newAhf(t)
		ahfWrite(t, filepath.Join(f2.root, "proc/self/mounts"), "tmpfs /run/ah-fetch-in tmpfs rw,nosuid 0 0\n", 0o644)
		out, code := f2.pull("")
		f2.refused(out, code, "is already mounted")
		f2.never("mount ", "sftp ", "umount ")
	})

	t.Run("FetchFolderIsNeverOpenToOthers", func(t *testing.T) {
		// A client that opens the folder to everyone while it runs (it owns it then)
		// finds it closed again, to root only, before anything reads it.
		f := newAhf(t)
		f.ctlSet("sftp-open", "")
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := f.called("cp-folder "); len(got) != 1 || got[0] != "cp-folder mode=700" {
			t.Errorf("the folder was not closed before the copy: %v", got)
		}
		if got := f.called("chown [root:root] ["); len(got) != 1 {
			t.Errorf("the folder was not given back to root: %v", f.called("chown ["))
		}

		// An entry that the unit's uid does not own was put there by another account:
		// refused, nothing copied, and the fetch folder is gone.
		g := newAhf(t)
		g.ctlSet("sftp-foreign", "")
		out, code := g.pull(ahfAll)
		g.refused(out, code, "another account wrote there")
		if !strings.Contains(out, "("+ahfForeignName+"-x)") || !strings.Contains(out, "treat the accounts of this host as hostile") {
			t.Errorf("the entry is not named, or the host is not called hostile:\n%s", out)
		}
		g.never("cp ", "chown [-R]")
		if len(g.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", g.callLines())
		}
		if entries, _ := os.ReadDir(g.mnt); len(entries) != 0 {
			t.Errorf("the fetch folder is left: %v", entries)
		}
		// A foreign entry anywhere in the tree counts, not only at the top.
		h := newAhf(t)
		h.replaceRelease(func(m map[string]string) { m["share/"+ahfForeignName+"-deep"] = "x\n" })
		out, code = h.pull(ahfAll)
		h.refused(out, code, "another account wrote there")

		// A name with a control byte is not printed raw.
		k := newAhf(t)
		k.replaceRelease(func(m map[string]string) { m["share/"+ahfForeignName+"-\x1b[2J"] = "x\n" })
		out, code = k.pull(ahfAll)
		k.refused(out, code, "another account wrote there")
		if strings.Contains(out, "\x1b") {
			t.Errorf("a raw escape byte in the output: %q", out)
		}

		// The folder that cannot be given back to root is no go.
		n := newAhf(t)
		n.ctlSet("chown-back-fail", "")
		out, code = n.pull(ahfAll)
		n.refused(out, code, "cannot give the fetch folder back to root")
		n.never("cp ", "find-foreign ")
		if len(n.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", n.callLines())
		}

		// A failed fetch does not look at the folder's entries (nothing is staged).
		m := newAhf(t)
		m.ctlSet("sftp-rc", "1")
		m.ctlSet("sftp-msg", "boom\n")
		out, code = m.pull("")
		m.refused(out, code, "the fetch failed (systemd-run exit 1)")
		m.never("find-foreign ")
	})

	t.Run("RefusesTooManyEntriesBeforeCopy", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(nil)
		bulk := filepath.Join(f.export, ahfID, "share/bulk")
		if err := os.MkdirAll(bulk, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20001; i++ {
			fh, err := os.Create(filepath.Join(bulk, "f"+strconv.Itoa(i)))
			if err != nil {
				t.Fatal(err)
			}
			fh.Close()
		}
		out, code := f.pull(ahfAll)
		f.refused(out, code, "too many entries")
		f.never("cp ", "chown [-R]")
		if len(f.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", f.callLines())
		}
	})

	t.Run("RefusesTooLargeBeforeCopy", func(t *testing.T) {
		f := newAhf(t)
		// One file over 512 MiB (sparse: it takes no room).
		f.replaceRelease(nil)
		if err := os.Truncate(ahfAppend(t, filepath.Join(f.export, ahfID, "share/big")), 513<<20); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull(ahfAll)
		f.refused(out, code, "too large: a file is over 512 MiB")
		f.never("cp ")

		// Files that are each within the bound but over 2 GiB together.
		f.replaceRelease(nil)
		for i := 0; i < 5; i++ {
			if err := os.Truncate(ahfAppend(t, filepath.Join(f.export, ahfID, "share/part"+strconv.Itoa(i))), 450<<20); err != nil {
				t.Fatal(err)
			}
		}
		out, code = f.pull(ahfAll)
		f.refused(out, code, "too large: the release is over 2 GiB")
		f.never("cp ")
	})

	t.Run("UnmountsOnExitAndSignal", func(t *testing.T) {
		umounts := func(f *ahfFix) []string { return f.called("umount [" + f.mnt + "]") }
		// A run to its end.
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := umounts(f); len(got) != 1 {
			t.Errorf("success: %v", got)
		}
		// A refusal.
		f = newAhf(t)
		f.ctlSet("sftp-rc", "1")
		f.ctlSet("sftp-msg", "connection refused\n")
		if out, code := f.pull(""); code != 1 || !strings.Contains(out, "the fetch failed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := umounts(f); len(got) != 1 {
			t.Errorf("refusal: %v", got)
		}
		// A signal while the fetch runs.
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
			f = newAhf(t)
			f.ctlSet("sftp-wait", "")
			cmd := f.command("")
			cmd.Args = append(cmd.Args, ahfID)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			ahfWaitFile(t, filepath.Join(f.ctl, "sftp-started"))
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Errorf("%v: the helper ended with status 0", sig)
				}
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("%v: the helper did not end", sig)
			}
			f.ctlClear("sftp-wait")
			if got := umounts(f); len(got) != 1 {
				t.Errorf("%v: umount %v\n%s", sig, got, out.String())
			}
			if got := f.called("systemctl [stop] [ah-fetch-"); len(got) == 0 {
				t.Errorf("%v: the unit of the fetch was not stopped", sig)
			}
			f.noStage()
		}
		// A unit that takes a moment to go: the signal path asks again, and
		// unmounts only when systemctl is-active says it is gone.
		f = newAhf(t)
		f.ctlSet("sftp-wait", "")
		f.ctlSet("unit-busy", "3")
		cmd := f.command("")
		cmd.Args = append(cmd.Args, ahfID)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ahfWaitFile(t, filepath.Join(f.ctl, "sftp-started"))
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the helper did not end\n%s", out.String())
		}
		f.ctlClear("sftp-wait")
		iUmount := f.index("umount ", 0)
		asks := 0
		for i, line := range f.callLines() {
			if i < iUmount && strings.HasPrefix(line, "systemctl [is-active] [ah-fetch-") {
				asks++
			}
		}
		if iUmount < 0 || asks < 4 {
			t.Errorf("umount at %d after %d is-active calls, want 4 (3 busy, then gone)\n%v", iUmount, asks, f.callLines())
		}
	})

	t.Run("FetchHasNoTerminal", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		// The client of systemd-run has no controlling terminal (setsid -w), and
		// the unit's own client gets no terminal either, and no input at all: the
		// unit, systemd-run's own stdin and the client's are /dev/null, and the batch
		// is a credential the client reads with -b.
		if got := f.called("setsid [-w] [systemd-run] [--wait] [--pipe] [--collect] [--quiet] ["); len(got) != 1 {
			t.Errorf("setsid: %v", f.called("setsid "))
		}
		if got := f.called("sftp-tty "); len(got) != 1 || got[0] != "sftp-tty stdin=no stdout=no stderr=no ctty=no" {
			t.Errorf("the fetch's terminals: %v", got)
		}
		if got := f.called("systemd-run-stdin "); len(got) != 1 || got[0] != "systemd-run-stdin bytes=0 tty=no" {
			t.Errorf("what the unit gets as input: %v", got)
		}
		if got := f.called("sftp-stdin "); len(got) != 1 || got[0] != "sftp-stdin bytes=0" {
			t.Errorf("what the client gets as input: %v", got)
		}
		batch := f.called("batch ")
		if len(batch) != 1 || !strings.HasPrefix(batch[0], "batch [get] [-R] [-p] [/releases/"+ahfID+"] [") {
			t.Fatalf("batch: %v", batch)
		}
		if got := string(ahfRead(t, filepath.Join(f.ctl, "cred", "batch"))); got != "get -R -p /releases/"+ahfID+" "+strings.TrimSuffix(strings.TrimPrefix(batch[0], "batch [get] [-R] [-p] [/releases/"+ahfID+"] ["), "]")+"\n" {
			t.Errorf("the batch credential: %q", got)
		}
		if run := f.called("systemd-run "); len(run) != 1 || !strings.Contains(run[0], "[LoadCredential=batch:"+f.state+"/work.") || !strings.Contains(run[0], ` "$@" </dev/null]`) {
			t.Errorf("the batch is no credential of the unit, or the client's input is not /dev/null: %v", run)
		}
		// Its output went to the log, which is gone when the helper has ended.
		if _, err := os.Stat(filepath.Join(f.state, "fetch.out")); err == nil {
			t.Error("fetch.out is left")
		}
	})

	// The name is kept: the account of the fetch is now the unit's dynamic user,
	// and what must not be left is the unit.
	t.Run("RefusesWhileFetchAccountHasProcesses", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("unit-stuck", "")
		out, code := f.pull(ahfAll)
		f.refused(out, code, "a unit of the fetch is still active")
		f.never("cp ", "chown [-R]", "umount ")
		if !strings.Contains(out, "is left mounted") {
			t.Errorf("a tmpfs left under a unit is not said:\n%s", out)
		}
		if i, j := f.index("systemctl [stop] [ah-fetch-", 0), f.index("systemctl [is-active] [ah-fetch-", 0); i < 0 || j < i {
			t.Errorf("stop %d, is-active %d\n%v", i, j, f.callLines())
		}
		// Nothing was copied, so no stage was made.
		f.noStage()
	})

	t.Run("RefusesCounterJump", func(t *testing.T) {
		const id = "0040-ab12cd3"
		f := newAhf(t)
		f.exportRelease(id, 40, nil)
		out, code := f.run("", id)
		f.refused(out, code, "counter jumps from 16 to 40")
		if !strings.Contains(out, "--counter-jump 40") {
			t.Errorf("the message does not name the flag:\n%s", out)
		}
		// Another counter does not do.
		out, code = f.run("", "--counter-jump", "41", id)
		f.refused(out, code, "counter jumps from 16 to 40")
		// The exact counter does: it goes on to the show.
		out, code = f.run("x\n", "--counter-jump", "40", id)
		if code != 1 || !strings.Contains(out, "counter: 16 -> 40") || !strings.Contains(out, "not signed") {
			t.Errorf("exit %d\n%s", code, out)
		}
		// A step of 8 is allowed, 9 is not.
		f.exportRelease("0024-ab12cd3", 24, nil)
		f.exportRelease("0025-ab12cd3", 25, nil)
		if out, code = f.run("x\n", "0024-ab12cd3"); !strings.Contains(out, "counter: 16 -> 24") {
			t.Errorf("a step of 8: exit %d\n%s", code, out)
		}
		out, code = f.run("", "0025-ab12cd3")
		f.refused(out, code, "counter jumps from 16 to 25")
		if out, code := f.run("", "--counter-jump", "x", id); code != 2 {
			t.Errorf("--counter-jump x: exit %d\n%s", code, out)
		}
	})

	t.Run("RefusesIDTheSwitchRefuses", func(t *testing.T) {
		f := newAhf(t)
		for _, id := range []string{
			"0000000000000000017-ab12cd3",     // 19 digits: the switch's counter has at most 18
			"017-ab12cd3",                     // fewer than 4 digits
			"0017-AB12CD3",                    // upper case
			"0017-ab12cd",                     // 6 hex digits
			"0017-" + strings.Repeat("a", 41), // 41 hex digits
			"0017_ab12cd3", "0017-ab12cd3 ", "0017-ab12cd3\n", "0017ab12cd3", "-0017-ab12cd3", "0017-ab12cdg",
		} {
			out, code := f.run("", id)
			if code != 2 {
				t.Errorf("%q: exit %d\n%s", id, code, out)
			}
		}
		// The longest ids the switch accepts are accepted.
		f.exportRelease("000000000000000017-"+strings.Repeat("a", 40), 17, nil)
		out, code := f.run("x\n", "000000000000000017-"+strings.Repeat("a", 40))
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Errorf("the longest id: exit %d\n%s", code, out)
		}
		f.never("ssh-keygen", "ah-switch")
	})

	t.Run("RefusesBadID", func(t *testing.T) {
		f := newAhf(t)
		for _, id := range []string{"", "abc", "../x", ahfID + "/../x", "a\nb", "0017-ab12cd3;touch", "$(id)", "0017-\x1b[2J"} {
			out, code := f.run("", id)
			if code != 2 {
				t.Errorf("%q: exit %d\n%s", id, code, out)
			}
			if strings.ContainsRune(out, 0x1b) {
				t.Errorf("%q: a raw escape byte is echoed: %q", id, out)
			}
		}
		for _, args := range [][]string{{}, {ahfID, ahfID}, {"--resume"}, {"--local", f.base}, {"--bogus", ahfID}} {
			if out, code := f.run("", args...); code != 2 {
				t.Errorf("%v: exit %d\n%s", args, code, out)
			}
		}
		if got := f.callLines(); got != nil {
			t.Errorf("something was called: %v", got)
		}
		if _, err := os.Stat(f.state); err == nil {
			t.Error("the state folder was made for a bad id")
		}
	})

	t.Run("RefusesExistingRelease", func(t *testing.T) {
		f := newAhf(t)
		if err := os.Mkdir(filepath.Join(f.root, "opt/authority-host/releases", ahfID), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{ahfID}, {"--local", f.export + "/" + ahfID, ahfID}, {"--resume", ahfID}} {
			out, code := f.run(ahfAll, args...)
			f.refused(out, code, "releases/"+ahfID+" exists")
		}
		f.never("mount ", "sftp ", "setsid ")
	})

	t.Run("RefusesLinkInStage", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(nil)
		if err := os.Symlink("/etc/hostname", filepath.Join(f.export, ahfID, "share/link")); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull(ahfAll)
		f.refused(out, code, "link or special file in the release: share/link")
		f.never("chown [-R]")
		// A link whose name holds control bytes is named visibly.
		f.replaceRelease(nil)
		if err := os.Symlink("x", filepath.Join(f.export, ahfID, "share/a\x1b[2Jb")); err != nil {
			t.Fatal(err)
		}
		out, code = f.pull(ahfAll)
		f.refused(out, code, "a name with a character outside A-Za-z0-9._@+- in the release: share/a^[[2Jb")
	})

	t.Run("RefusesHardLink", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(nil)
		dir := filepath.Join(f.export, ahfID)
		if err := os.Link(filepath.Join(dir, "share/health.cmd"), filepath.Join(dir, "share/health.copy")); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull(ahfAll)
		f.refused(out, code, "hard-linked file in the release")
		out, code = f.run(ahfAll, "--local", dir, ahfID)
		f.refused(out, code, "hard-linked file in the release")
	})

	t.Run("RefusesUnlistedFile", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(nil)
		ahfWrite(t, filepath.Join(f.export, ahfID, "share/extra"), "x\n", 0o644)
		out, code := f.pull(ahfAll)
		f.refused(out, code, "file not listed: share/extra")
	})

	t.Run("RefusesMissingFile", func(t *testing.T) {
		f := newAhf(t)
		dir := f.replaceRelease(nil)
		if err := os.Remove(filepath.Join(dir, "share/health.cmd")); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull(ahfAll)
		f.refused(out, code, "listed file missing: share/health.cmd")
	})

	t.Run("RefusesSumMismatch", func(t *testing.T) {
		f := newAhf(t)
		dir := f.replaceRelease(nil)
		ahfWrite(t, filepath.Join(dir, "share/reload.list"), "systemctl restart other.service\n", 0o644)
		out, code := f.pull(ahfAll)
		f.refused(out, code, "sha256sum -c failed")
		if !strings.Contains(out, "share/reload.list: FAILED") {
			t.Errorf("the failed file is not named:\n%s", out)
		}
		// A long name is cut like every path of the release: 80 bytes and three dots.
		g := newAhf(t)
		long := "share/" + strings.Repeat("n", 100)
		gdir := g.replaceRelease(func(m map[string]string) { m[long] = "x\n" })
		ahfWrite(t, filepath.Join(gdir, long), "y\n", 0o644)
		out, code = g.pull(ahfAll)
		g.refused(out, code, "sha256sum -c failed")
		if !strings.Contains(out, long[:80]+"...") || strings.Contains(out, long[:81]) {
			t.Errorf("the failed line is not cut to 80 bytes:\n%s", out)
		}
	})

	t.Run("RefusesBadSumsLine", func(t *testing.T) {
		f := newAhf(t)
		good := strings.Repeat("a", 64)
		for _, tc := range []struct{ name, line string }{
			{"short hash", strings.Repeat("a", 63) + "  share/health.cmd"},
			{"upper case hash", strings.Repeat("A", 64) + "  share/health.cmd"},
			{"one space", good + " share/health.cmd"},
			{"binary marker", good + " *share/health.cmd"},
			{"parent part", good + "  ../health.cmd"},
			{"inner parent part", good + "  share/../health.cmd"},
			{"dot part", good + "  ./share/health.cmd"},
			{"leading slash", good + "  /share/health.cmd"},
			{"doubled slash", good + "  share//health.cmd"},
			{"trailing slash", good + "  share/"},
			{"odd character", good + "  share/a b"},
			{"no path", good + "  "},
		} {
			f.replaceRelease(func(m map[string]string) { m["SHA256SUMS"] = tc.line + "\n" })
			out, code := f.pull(ahfAll)
			f.refused(out, code, "bad line 1 in SHA256SUMS")
			_ = tc.name
		}
		// A path listed twice, and an empty list.
		f.replaceRelease(func(m map[string]string) {
			m["SHA256SUMS"] = good + "  share/health.cmd\n" + good + "  share/health.cmd\n"
		})
		out, code := f.pull(ahfAll)
		f.refused(out, code, "listed twice")
		f.replaceRelease(func(m map[string]string) { m["SHA256SUMS"] = "" })
		out, code = f.pull(ahfAll)
		f.refused(out, code, "lists no file")
	})

	t.Run("RefusesManifestMismatch", func(t *testing.T) {
		f := newAhf(t)
		for _, tc := range []struct{ manifest, msg string }{
			{strings.Replace(ahfManifest(ahfID, 17), "id: "+ahfID, "id: 0017-ffffff0", 1), "MANIFEST does not say id: " + ahfID},
			{strings.Replace(ahfManifest(ahfID, 17), "counter: 17", "counter: 18", 1), "MANIFEST counter 18 is not the counter of " + ahfID},
			{strings.Replace(ahfManifest(ahfID, 17), "commit: ab12cd3", "commit: ff12cd3", 1), "MANIFEST commit does not start with ab12cd3"},
			{strings.Replace(ahfManifest(ahfID, 17), "counter: 17", "counter: x17", 1), "counter is not a number"},
			{strings.Replace(ahfManifest(ahfID, 17), "go_version: go1.27.2\n", "", 1), "go_version is missing"},
			{ahfManifest(ahfID, 17) + "id: " + ahfID + "\n", "id is missing or given twice"},
			{strings.Replace(ahfManifest(ahfID, 17), "static-2", "static 2", 1), "package_snapshot is not"},
		} {
			f.replaceRelease(func(m map[string]string) { m["MANIFEST"] = tc.manifest })
			out, code := f.pull(ahfAll)
			f.refused(out, code, tc.msg)
		}
	})

	t.Run("RefusesCounterNotAbove", func(t *testing.T) {
		f := newAhf(t)
		for _, c := range []struct {
			id      string
			counter int
		}{{"0016-ab12cd3", 16}, {"0009-ab12cd3", 9}} {
			f.exportRelease(c.id, c.counter, nil)
			out, code := f.run(ahfAll, c.id)
			f.refused(out, code, fmt.Sprintf("counter %d is not above the highest, 16", c.counter))
		}
		// A highest-counter that holds no counter stops the run.
		ahfWrite(t, filepath.Join(f.root, "var/lib/authority-host/highest-counter"), "sixteen\n", 0o644)
		out, code := f.pull(ahfAll)
		f.refused(out, code, "highest-counter does not hold a counter")
	})

	t.Run("RefusesSigFromAIHost", func(t *testing.T) {
		f := newAhf(t)
		dir := f.replaceRelease(nil)
		ahfWrite(t, filepath.Join(dir, "SHA256SUMS.sig"), "SIGNATURE\n", 0o644)
		out, code := f.pull(ahfAll)
		f.refused(out, code, "the AI host sent a SHA256SUMS.sig")
		out, code = f.run(ahfAll, "--local", dir, ahfID)
		f.refused(out, code, "the AI host sent a SHA256SUMS.sig")
	})

	t.Run("StageIsFreshAndNotTheFetchFolder", func(t *testing.T) {
		f := newAhf(t)
		// A stage of an earlier run is never taken.
		f.mkState()
		old := filepath.Join(f.state, ahfID+".AAAAAAAA")
		ahfWrite(t, filepath.Join(old, "SHA256SUMS"), "stale\n", 0o600)
		var stages []string
		for i := 0; i < 2; i++ {
			if out, code := f.pull(ahfAll); code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			sw := f.called("ah-switch [--from] [")
			m := regexp.MustCompile(`\[--from\] \[([^\]]+)\] \[` + ahfID + `\]$`).FindStringSubmatch(sw[len(sw)-1])
			if m == nil {
				t.Fatalf("the switch: %v", sw)
			}
			stages = append(stages, m[1])
			_ = os.Remove(f.calls)
		}
		for _, st := range stages {
			if !ahfStageName.MatchString(filepath.Base(st)) || filepath.Dir(st) != f.state || strings.HasPrefix(st, f.mnt) {
				t.Errorf("the stage %q is not a fresh folder of the state folder", st)
			}
			if st == old {
				t.Error("the stage of an earlier run was used")
			}
		}
		if stages[0] == stages[1] {
			t.Errorf("two runs used the stage %s", stages[0])
		}
		if _, err := os.Stat(old); err != nil {
			t.Errorf("the stage of an earlier run was touched: %v", err)
		}
		// The copy takes links as links, goes to the stage, and the stage is root's and read-only for others.
		f = newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		cp := f.called("cp [-R] [-P] [--preserve=mode] [" + f.mnt + "/in.")
		if len(cp) != 1 || !strings.Contains(cp[0], "/"+ahfID+"/.] [") {
			t.Fatalf("cp: %v", f.called("cp"))
		}
		stage := regexp.MustCompile(`\[(` + regexp.QuoteMeta(f.state) + `/[^\]]+)/\]$`).FindStringSubmatch(cp[0])
		if stage == nil {
			t.Fatalf("cp: %s", cp[0])
		}
		if got := f.called("chown [-R] [root:root] [" + stage[1] + "]"); len(got) != 1 {
			t.Errorf("chown: %v", f.called("chown"))
		}
		if _, err := os.Stat(stage[1]); err == nil {
			t.Error("the stage is left after the switch")
		}
	})

	t.Run("ShowsDigestAndChangedPaths", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(func(m map[string]string) { m["share/health.cmd"] = "true\nfalse\n" })
		out, code := f.pull("no\n")
		if code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		sums, err := os.ReadFile(filepath.Join(f.export, ahfID, "SHA256SUMS"))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(sums)
		for _, want := range []string{
			"release:          " + ahfID,
			"counter: 16 -> 17",
			"commit:           ab12cd3" + strings.Repeat("0", 33),
			"go_version:       go1.27.2",
			"built_on:         dev-linux-amd64",
			"package_snapshot: static-2",
			"SHA256SUMS sha256: " + hex.EncodeToString(digest[:]),
			"live release:     " + ahfLiveID + " (signed: no)",
			"highest counter:   16",
			"  changed MANIFEST (id, counter, commit)",
			"  changed etc/systemd/system/ataniq-seat.service (only the release id differs)",
			"  changed share/health.cmd",
			"+false",
			"1 unexpected changes",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		// The digest and the count are said again just above the prompt.
		if !strings.Contains(out, "SHA256SUMS sha256: "+hex.EncodeToString(digest[:])+"\ntree sha256:       ") || !strings.Contains(out, "\n1 unexpected changes: read each one, or compare a second builder's digests (both: SHA256SUMS and tree), before signing\ntype the release ID to sign it") {
			t.Errorf("no recap above the prompt:\n%s", out)
		}
		if n := strings.Count(out, "SHA256SUMS sha256: "+hex.EncodeToString(digest[:])); n != 2 {
			t.Errorf("the digest is shown %d times, want 2:\n%s", n, out)
		}
		// A signed live release says so; a release without one that is unchanged says so.
		f2 := newAhf(t)
		ahfWrite(t, filepath.Join(f2.live, "SHA256SUMS.sig"), "sig\n", 0o644)
		out, _ = f2.pull("no\n")
		if !strings.Contains(out, "(signed: yes)") || !strings.Contains(out, "no unexpected change") {
			t.Errorf("signed live release:\n%s", out)
		}
	})

	t.Run("ClassesExpectedAndUnexpectedChanges", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(func(m map[string]string) {
			m["bin/ah-switch"] = "program-v2\n"
			m["share/reload.list"] = "systemctl restart ataniq-seat.service\nsystemctl restart other.service\n"
			m["share/new.list"] = "added\n"
			m["share/run.sh"] = "#!/bin/sh\n"
			delete(m, "share/health.cmd")
		})
		// A file that can run is marked when it is added.
		if err := os.Chmod(filepath.Join(f.export, ahfID, "share/run.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull("no\n")
		if code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		expected, unexpected, ok := strings.Cut(out, " unexpected:\n")
		if !ok {
			t.Fatalf("no unexpected block:\n%s", out)
		}
		_, expected, _ = strings.Cut(expected, " expected:\n")
		for _, want := range []string{"changed MANIFEST (id, counter, commit)", "changed etc/systemd/system/ataniq-seat.service (only the release id differs)"} {
			if !strings.Contains(expected, want) {
				t.Errorf("expected block lacks %q:\n%s", want, expected)
			}
		}
		for _, want := range []string{
			"changed bin/ah-switch (a program: not shown)",
			"changed share/reload.list",
			"+systemctl restart other.service",
			"added share/new.list\n",
			"+added",
			"added share/run.sh (executable)",
			"removed share/health.cmd",
			"-true",
			"5 unexpected changes: read each one",
		} {
			if !strings.Contains(unexpected, want) {
				t.Errorf("unexpected block lacks %q:\n%s", want, unexpected)
			}
		}
		if strings.Contains(unexpected, "program-v") {
			t.Error("a program's bytes were shown")
		}
		// Nothing but the expected: no unexpected change.
		f = newAhf(t)
		out, _ = f.pull("no\n")
		if !strings.Contains(out, "no unexpected change") {
			t.Errorf("the default release has unexpected changes:\n%s", out)
		}
	})

	t.Run("UnitDiffersOnlyByReleaseID", func(t *testing.T) {
		const unit = "etc/systemd/system/ataniq-seat.service"
		f := newAhf(t)
		// The id appears twice in the live unit and twice in the new one.
		livePath := filepath.Join(f.live, unit)
		ahfWrite(t, livePath, "[Service]\nExecStart=/opt/authority-host/releases/"+ahfLiveID+"/bin/ah-switch run\nWorkingDirectory=/opt/authority-host/releases/"+ahfLiveID+"\n", 0o644)
		ahfSums(t, f.live)
		f.replaceRelease(func(m map[string]string) {
			m[unit] = "[Service]\nExecStart=/opt/authority-host/releases/" + ahfID + "/bin/ah-switch run\nWorkingDirectory=/opt/authority-host/releases/" + ahfID + "\n"
		})
		out, _ := f.pull("no\n")
		if !strings.Contains(out, "changed "+unit+" (only the release id differs)") || !strings.Contains(out, "no unexpected change") {
			t.Errorf("an id-only unit change:\n%s", out)
		}
		// One more line is a change of what runs: unexpected, with its diff.
		f.replaceRelease(func(m map[string]string) {
			m[unit] = "[Service]\nExecStart=/opt/authority-host/releases/" + ahfID + "/bin/ah-switch run\nWorkingDirectory=/opt/authority-host/releases/" + ahfID + "\nUser=root\n"
		})
		out, _ = f.pull("no\n")
		if strings.Contains(out, "(only the release id differs)") || !strings.Contains(out, "+User=root") || !strings.Contains(out, "1 unexpected changes") {
			t.Errorf("a unit with another change:\n%s", out)
		}
		// The id twice in one line, as in a unit that names its folder and its state.
		twice := func(id string) string {
			return "[Service]\nExecStart=/opt/authority-host/releases/" + id + "/bin/ah-switch run --state /opt/authority-host/releases/" + id + "/state\n"
		}
		ahfWrite(t, livePath, twice(ahfLiveID), 0o644)
		ahfSums(t, f.live)
		f.replaceRelease(func(m map[string]string) { m[unit] = twice(ahfID) })
		out, _ = f.pull("no\n")
		if !strings.Contains(out, "changed "+unit+" (only the release id differs)") || !strings.Contains(out, "no unexpected change") {
			t.Errorf("an id twice in one line:\n%s", out)
		}
		// One of the two ids is not the new release's: a change.
		f.replaceRelease(func(m map[string]string) {
			m[unit] = "[Service]\nExecStart=/opt/authority-host/releases/" + ahfID + "/bin/ah-switch run --state /opt/authority-host/releases/0099-ffffff0/state\n"
		})
		out, _ = f.pull("no\n")
		if strings.Contains(out, "(only the release id differs)") || !strings.Contains(out, "1 unexpected changes") {
			t.Errorf("a second id that is another release's:\n%s", out)
		}
		// The new unit has the id where the live one had none, or the other way round.
		f.replaceRelease(func(m map[string]string) {
			m[unit] = "[Service]\nExecStart=/opt/authority-host/releases/" + ahfID + "/bin/ah-switch run --state /var/lib/ah\n"
		})
		out, _ = f.pull("no\n")
		if strings.Contains(out, "(only the release id differs)") {
			t.Errorf("an id that went missing:\n%s", out)
		}
		ahfWrite(t, livePath, "[Service]\nExecStart=/opt/authority-host/releases/"+ahfLiveID+"/bin/ah-switch run\nWorkingDirectory=/opt/authority-host/releases/"+ahfLiveID+"\n", 0o644)
		ahfSums(t, f.live)
		// An id that is another one than the live one's is a change too.
		f.replaceRelease(func(m map[string]string) {
			m[unit] = "[Service]\nExecStart=/opt/authority-host/releases/0099-ffffff0/bin/ah-switch run\nWorkingDirectory=/opt/authority-host/releases/" + ahfID + "\n"
		})
		out, _ = f.pull("no\n")
		if strings.Contains(out, "(only the release id differs)") {
			t.Errorf("another release id passed as the same:\n%s", out)
		}
		// A new unit is not expected.
		f.replaceRelease(func(m map[string]string) { m["etc/systemd/system/other.service"] = "[Service]\n" })
		out, _ = f.pull("no\n")
		if !strings.Contains(out, "added etc/systemd/system/other.service") {
			t.Errorf("a new unit:\n%s", out)
		}
	})

	t.Run("LocalFolderGetsEveryCheck", func(t *testing.T) {
		f := newAhf(t)
		dir := filepath.Join(f.base, "usb", ahfID)
		ahfRelease(t, dir, 17, nil)
		out, code := f.run(ahfAll, "--local", dir, ahfID)
		if code != 0 || !strings.Contains(out, "switching:") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		f.never("sftp ", "mount ", "umount ", "systemd-run ", "systemctl ", "setsid ")
		if got := f.called("ah-switch [--from] ["); len(got) != 1 {
			t.Errorf("the switch: %v", f.callLines())
		}
		// The same refusals as for a fetched folder.
		for _, tc := range []struct {
			name string
			edit func(dir string)
			msg  string
		}{
			{"link", func(d string) { _ = os.Symlink("x", filepath.Join(d, "share/link")) }, "link or special file in the release"},
			{"unlisted", func(d string) { ahfWrite(t, filepath.Join(d, "share/x"), "x", 0o644) }, "file not listed: share/x"},
			{"missing", func(d string) { _ = os.Remove(filepath.Join(d, "share/health.cmd")) }, "listed file missing: share/health.cmd"},
			{"mismatch", func(d string) { ahfWrite(t, filepath.Join(d, "share/health.cmd"), "x", 0o644) }, "sha256sum -c failed"},
			{"signature", func(d string) { ahfWrite(t, filepath.Join(d, "SHA256SUMS.sig"), "x", 0o644) }, "the AI host sent a SHA256SUMS.sig"},
			{"sums line", func(d string) { ahfWrite(t, filepath.Join(d, "SHA256SUMS"), "bad\n", 0o644) }, "bad line 1 in SHA256SUMS"},
			{"control byte", func(d string) {
				ahfWrite(t, filepath.Join(d, "MANIFEST"), "id: "+ahfID+"\x1b\n", 0o644)
			}, "control byte in MANIFEST"},
			{"manifest", func(d string) {
				ahfWrite(t, filepath.Join(d, "MANIFEST"), strings.Replace(ahfManifest(ahfID, 17), "id: "+ahfID, "id: 0017-ffffff0", 1), 0o644)
				ahfSums(t, d)
			}, "MANIFEST does not say id"},
		} {
			g := newAhf(t)
			d := filepath.Join(g.base, "usb", ahfID)
			ahfRelease(t, d, 17, nil)
			tc.edit(d)
			out, code := g.run(ahfAll, "--local", d, ahfID)
			g.refused(out, code, tc.msg)
			g.never("sftp ", "mount ")
		}
		// The counter rules apply.
		g := newAhf(t)
		d := filepath.Join(g.base, "usb", "0030-ab12cd3")
		ahfRelease(t, d, 30, nil)
		out, code = g.run(ahfAll, "--local", d, "0030-ab12cd3")
		g.refused(out, code, "counter jumps from 16 to 30")
		// A bad folder is refused before anything is made.
		for _, bad := range []string{"relative/dir", filepath.Join(g.base, "missing")} {
			if out, code := g.run("", "--local", bad, ahfID); code != 2 {
				t.Errorf("%s: exit %d\n%s", bad, code, out)
			}
		}
		link := filepath.Join(g.base, "linkdir")
		if err := os.Symlink(d, link); err != nil {
			t.Fatal(err)
		}
		if out, code := g.run("", "--local", link, ahfID); code != 2 {
			t.Errorf("a link: exit %d\n%s", code, out)
		}
	})

	t.Run("ResumeRunsEveryCheckAgain", func(t *testing.T) {
		kept := func() *ahfFix {
			f := newAhf(t)
			// The second ID is not typed: the signed stage is kept.
			out, code := f.pull(ahfID + "\nno\n")
			if code != 1 || !strings.Contains(out, "the signed stage is kept for ah-fetch --resume "+ahfID) {
				t.Fatalf("exit %d\n%s", code, out)
			}
			dirs, markers := f.stages()
			if len(dirs) != 1 || len(markers) != 1 || markers[0] != dirs[0]+".kept" {
				t.Fatalf("stages %v %v", dirs, markers)
			}
			data, _ := os.ReadFile(markers[0])
			sum := sha256.Sum256(ahfRead(t, filepath.Join(dirs[0], "SHA256SUMS")))
			if strings.TrimSpace(string(data)) != hex.EncodeToString(sum[:]) {
				t.Errorf("the marker holds %q", data)
			}
			if _, err := os.Stat(filepath.Join(dirs[0], "SHA256SUMS.sig")); err != nil {
				t.Errorf("the kept stage has no signature: %v", err)
			}
			f.ctlClear("calls")
			return f
		}
		// An untouched stage: every check, the signature, the show; the ID once.
		f := kept()
		out, code := f.run(ahfID+"\n", "--resume", ahfID)
		if code != 0 || !strings.Contains(out, "SHA256SUMS sha256: ") || !strings.Contains(out, "counter: 16 -> 17") || !strings.Contains(out, "signature verified") {
			t.Fatalf("resume: exit %d\n%s", code, out)
		}
		if got := f.called("ssh-keygen [-Y] [verify]"); len(got) != 1 {
			t.Errorf("the signature was not checked again: %v", f.callLines())
		}
		f.never("ssh-keygen [-Y] [sign]", "sftp ", "mount ")
		if got := f.called("ah-switch [--from] ["); len(got) != 1 {
			t.Errorf("the switch: %v", f.callLines())
		}
		f.noStage()

		// A stage that changed since it was kept fails the checks and is removed.
		for _, tc := range []struct {
			name string
			edit func(stage string)
			msg  string
		}{
			{"content", func(s string) { ahfWrite(t, filepath.Join(s, "share/health.cmd"), "tampered\n", 0o644) }, "sha256sum -c failed"},
			{"new file", func(s string) { ahfWrite(t, filepath.Join(s, "share/new"), "x\n", 0o644) }, "file not listed: share/new"},
			{"link", func(s string) { _ = os.Symlink("x", filepath.Join(s, "share/l")) }, "link or special file in the release"},
			{"sums", func(s string) {
				ahfWrite(t, filepath.Join(s, "SHA256SUMS"), strings.Repeat("a", 64)+"  share/health.cmd\n", 0o644)
			}, "file not listed"},
			{"marker", func(s string) { ahfWrite(t, s+".kept", "deadbeef\n", 0o600) }, "the kept stage changed since it was kept"},
			{"manifest", func(s string) { ahfWrite(t, filepath.Join(s, "MANIFEST"), "id: "+ahfID+"\x1b\n", 0o644) }, "control byte in MANIFEST"},
		} {
			f := kept()
			dirs, _ := f.stages()
			tc.edit(dirs[0])
			out, code := f.run(ahfID+"\n", "--resume", ahfID)
			if code != 1 || !strings.Contains(out, tc.msg) {
				t.Errorf("%s: exit %d\n%s", tc.name, code, out)
			}
			f.never("ah-switch")
			f.noStage()
		}
		// A counter that is no longer above the highest.
		f = kept()
		ahfWrite(t, filepath.Join(f.root, "var/lib/authority-host/highest-counter"), "17\n", 0o644)
		out, code = f.run(ahfID+"\n", "--resume", ahfID)
		if code != 1 || !strings.Contains(out, "counter 17 is not above the highest, 17") {
			t.Errorf("exit %d\n%s", code, out)
		}
		// A signature that no longer verifies is removed, and the stage kept to sign again.
		f = kept()
		f.ctlSet("verify-fail", "")
		out, code = f.run(ahfID+"\n", "--resume", ahfID)
		dirs, markers := f.stages()
		if code != 1 || !strings.Contains(out, "does not verify") || len(dirs) != 1 || len(markers) != 1 {
			t.Errorf("exit %d\n%s\n%v %v", code, out, dirs, markers)
		}
		if _, err := os.Stat(filepath.Join(dirs[0], "SHA256SUMS.sig")); err == nil {
			t.Error("the bad signature was kept")
		}
		f.ctlClear("verify-fail")
		out, code = f.run(ahfAll, "--resume", ahfID)
		if code != 0 || len(f.called("ssh-keygen [-Y] [sign]")) != 1 {
			t.Errorf("sign again: exit %d\n%s", code, out)
		}
		// --drop removes a kept stage.
		f = kept()
		if out, code := f.run("", "--drop", ahfID); code != 0 {
			t.Errorf("drop: exit %d\n%s", code, out)
		}
		f.noStage()
		if out, code := f.run("", "--drop", ahfID); code != 1 || !strings.Contains(out, "no kept stage") {
			t.Errorf("drop again: exit %d\n%s", code, out)
		}
	})

	t.Run("ResumeRefusesUnmarkedStage", func(t *testing.T) {
		f := newAhf(t)
		release := ahfRelease(t, filepath.Join(f.base, "unmarked", ahfID), 17, nil)
		stage := filepath.Join(f.state, ahfID+".ABCDEFGH")
		if err := os.MkdirAll(f.state, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cp", "-a", release, stage).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		out, code := f.run(ahfID+"\n", "--resume", ahfID)
		if code != 1 || !strings.Contains(out, "no kept stage for "+ahfID) {
			t.Errorf("exit %d\n%s", code, out)
		}
		f.never("ssh-keygen", "ah-switch")
		if _, err := os.Stat(stage); err != nil {
			t.Errorf("the unmarked stage was removed: %v", err)
		}
		// --drop does not take it either.
		if out, code := f.run("", "--drop", ahfID); code != 1 {
			t.Errorf("drop: exit %d\n%s", code, out)
		}
		if _, err := os.Stat(stage); err != nil {
			t.Errorf("the unmarked stage was dropped: %v", err)
		}
		// A marker without its stage is refused, too.
		ahfWrite(t, stage+".kept", "x\n", 0o600)
		if err := os.RemoveAll(stage); err != nil {
			t.Fatal(err)
		}
		out, code = f.run(ahfID+"\n", "--resume", ahfID)
		if code != 1 || !strings.Contains(out, "kept stage for "+ahfID+" is missing") {
			t.Errorf("exit %d\n%s", code, out)
		}
		// A pull does not use or remove it, and says so.
		f2 := newAhf(t)
		f2.mkState()
		stage2 := filepath.Join(f2.state, ahfID+".ABCDEFGH")
		ahfWrite(t, filepath.Join(stage2, "SHA256SUMS"), "x\n", 0o600)
		out, _ = f2.pull("no\n")
		if _, err := os.Stat(stage2); err != nil {
			t.Errorf("a pull removed the unmarked stage: %v", err)
		}
		if !strings.Contains(out, "stage left by an earlier run: "+stage2) {
			t.Errorf("not reported:\n%s", out)
		}
	})

	t.Run("SwitchSurvivesHangup", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("switch-wait", "")
		f.ctlSet("switch-noise", "")
		cmd := f.command(ahfAll, ahfID)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ahfWaitFile(t, filepath.Join(f.ctl, "switch-ready"))
		// The terminal goes away: hangup, then an interrupt and a terminate, to the whole group.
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
		f.ctlClear("switch-wait")
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the helper: %v\n%s", err, out.String())
			}
		case <-time.After(15 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			t.Fatalf("the helper did not end\n%s", out.String())
		}
		if _, err := os.Stat(filepath.Join(f.ctl, "switch-survived")); err != nil {
			t.Errorf("the switch did not live through the hangup: %v", err)
		}
		if strings.ContainsRune(out.String(), 0x1b) || !strings.Contains(out.String(), "^[[2Jswitch noise") {
			t.Errorf("the switch's output is not shown made visible:\n%q", out.String())
		}
		log, _ := os.ReadFile(filepath.Join(f.state, "log"))
		if !strings.Contains(string(log), " switched ") {
			t.Errorf("log: %s", log)
		}
		// Before the switch, the helper does end on a signal; a failed switch is a failure.
		f2 := newAhf(t)
		f2.ctlSet("switch-rc", "3")
		out2, code := f2.pull(ahfAll)
		if code != 1 || !strings.Contains(out2, "the switch failed (ah-switch exit 3)") {
			t.Errorf("exit %d\n%s", code, out2)
		}
		f2.noStage()
	})

	t.Run("SignRunsWithClearedEnvironment", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		data, err := os.ReadFile(filepath.Join(f.ctl, "keygen.env"))
		if err != nil {
			t.Fatal(err)
		}
		env := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			k, v, _ := strings.Cut(line, "=")
			env[k] = v
		}
		for _, bad := range []string{"SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "DISPLAY", "SSH_AUTH_SOCK", "HOME", "SUDO_USER"} {
			if _, ok := env[bad]; ok {
				t.Errorf("ssh-keygen got %s: %v", bad, env)
			}
		}
		if env["PATH"] != filepath.Join(f.root, "usr/bin") || env["LC_ALL"] != "C" {
			t.Errorf("the environment of ssh-keygen: %v", env)
		}
		key := filepath.Join(f.root, "root/ataniq-signing/owner_ed25519")
		stage := f.called("ssh-keygen [-Y] [sign] [-f] [" + key + "] [-n] [authority-host-release] [")
		if len(stage) != 1 || !strings.HasSuffix(stage[0], "/SHA256SUMS]") {
			t.Errorf("sign: %v", f.called("ssh-keygen"))
		}
		// The key is a setting of the config.
		g := newAhf(t)
		ahfWrite(t, filepath.Join(g.root, "etc/authority-host/fetch.conf"), "AI_HOST="+ahfHost+"\nSIGN_KEY=/keys/release_ed25519\n", 0o600)
		ahfWrite(t, filepath.Join(g.root, "keys/release_ed25519"), "key\n", 0o400)
		if out, code := g.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := g.called("ssh-keygen [-Y] [sign] [-f] [" + filepath.Join(g.root, "keys/release_ed25519") + "]"); len(got) != 1 {
			t.Errorf("the configured key: %v", g.called("ssh-keygen"))
		}
		// A passphrase that was wrong: nothing signed, the stage kept.
		h := newAhf(t)
		h.ctlSet("sign-fail", "")
		out, code := h.pull(ahfAll)
		dirs, markers := h.stages()
		if code != 1 || !strings.Contains(out, "run ah-fetch --resume "+ahfID) || len(dirs) != 1 || len(markers) != 1 {
			t.Errorf("exit %d\n%s\n%v %v", code, out, dirs, markers)
		}
		h.never("ah-switch")
		// A missing key is refused before the fetch.
		k := newAhf(t)
		_ = os.Remove(filepath.Join(k.root, "root/ataniq-signing/owner_ed25519"))
		out, code = k.pull(ahfAll)
		k.refused(out, code, "no signing key at /root/ataniq-signing/owner_ed25519")
		k.never("mount ", "sftp ")
	})

	t.Run("NoSignWithoutTypedID", func(t *testing.T) {
		f := newAhf(t)
		for _, typed := range []string{"", "\n", "no\n", " " + ahfID + "\n", ahfID + " \n", strings.ToUpper(ahfID) + "\n", "0017\n", ahfID[:len(ahfID)-1] + "\n", "y\n"} {
			out, code := f.pull(typed)
			f.refused(out, code, "not signed: the stage was removed")
			if _, err := os.Stat(filepath.Join(f.ctl, "keygen.env")); err == nil {
				t.Errorf("%q: ssh-keygen ran", typed)
			}
		}
	})

	t.Run("SignatureCheckedBeforeDry", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		iSign := f.index("ssh-keygen [-Y] [sign]", 0)
		iVerify := f.index("ssh-keygen [-Y] [verify]", 0)
		iDry := f.index("ah-switch [--dry]", 0)
		iSwitch := f.index("ah-switch [--from]", 0)
		if !(0 <= iSign && iSign < iVerify && iVerify < iDry && iDry < iSwitch) {
			t.Errorf("order: sign %d verify %d dry %d switch %d\n%v", iSign, iVerify, iDry, iSwitch, f.callLines())
		}
		wantVerify := "ssh-keygen [-Y] [verify] [-f] [" + filepath.Join(f.root, "etc/authority-host/allowed_signers") + "] [-I] [release-signer] [-n] [authority-host-release] [-s] ["
		if got := f.called(wantVerify); len(got) == 0 || !strings.HasSuffix(got[0], "/SHA256SUMS.sig]") {
			t.Errorf("verify: %v", f.called("ssh-keygen"))
		}
		// A signature that does not verify: no dry run, the .sig removed, the stage kept.
		g := newAhf(t)
		g.ctlSet("verify-fail", "")
		out, code := g.pull(ahfAll)
		if code != 1 || !strings.Contains(out, "signature does not verify against allowed_signers for release-signer") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		g.never("ah-switch")
		dirs, markers := g.stages()
		if len(dirs) != 1 || len(markers) != 1 {
			t.Fatalf("stages %v %v", dirs, markers)
		}
		if _, err := os.Stat(filepath.Join(dirs[0], "SHA256SUMS.sig")); err == nil {
			t.Error("the bad signature was kept")
		}
	})

	t.Run("NoSwitchWithoutSecondTypedID", func(t *testing.T) {
		f := newAhf(t)
		out, code := f.pull(ahfID + "\n" + "nope\n")
		if code != 1 || !strings.Contains(out, "not switched: the signed stage is kept for ah-fetch --resume "+ahfID) {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if len(f.called("ah-switch [--dry]")) != 1 || len(f.called("ah-switch [--from]")) != 0 {
			t.Errorf("calls: %v", f.callLines())
		}
		dirs, markers := f.stages()
		if len(dirs) != 1 || len(markers) != 1 {
			t.Errorf("the signed stage is not kept: %v %v", dirs, markers)
		}
		// A dry run that fails keeps it too, and says what to do.
		g := newAhf(t)
		g.ctlSet("dry-fail", "")
		out, code = g.pull(ahfAll)
		if code != 1 || !strings.Contains(out, "the dry run failed") || !strings.Contains(out, "unit-env-missing^[[2J^G^M") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		for _, raw := range []rune{0x1b, 0x07, '\r'} {
			if strings.ContainsRune(out, raw) {
				t.Errorf("the failed dry run's output holds the control byte %#x:\n%q", raw, out)
			}
		}
		if len(g.called("ah-switch [--from]")) != 0 {
			t.Errorf("the switch ran after a failed dry run: %v", g.callLines())
		}
		if dirs, markers := g.stages(); len(dirs) != 1 || len(markers) != 1 {
			t.Errorf("stages %v %v", dirs, markers)
		}
	})

	t.Run("SwitchGetsStageAndInstalledPath", func(t *testing.T) {
		f := newAhf(t)
		out, code := f.pull(ahfAll)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		installed := filepath.Join(f.root, "usr/local/sbin/ah-switch")
		for _, got := range f.called("ah-switch-self ") {
			if got != "ah-switch-self ["+installed+"]" {
				t.Errorf("the switch that ran is %s, not the installed %s", got, installed)
			}
		}
		dry := f.called("ah-switch [--dry] [--from] [")
		sw := f.called("ah-switch [--from] [")
		st := f.called("ah-switch [status]")
		if len(dry) != 1 || len(sw) != 1 || len(st) != 1 {
			t.Fatalf("calls: %v", f.callLines())
		}
		stageRe := regexp.MustCompile(`^ah-switch (?:\[--dry\] )?\[--from\] \[(` + regexp.QuoteMeta(f.state) + `/` + ahfID + `\.[A-Za-z0-9]{8})\] \[` + ahfID + `\]$`)
		a, b := stageRe.FindStringSubmatch(dry[0]), stageRe.FindStringSubmatch(sw[0])
		if a == nil || b == nil || a[1] != b[1] {
			t.Errorf("the stage of the dry run and the switch: %v %v", dry, sw)
		}
		// The signed stage is what the switch gets.
		for _, line := range f.called("ah-switch-stage ") {
			if line != "ah-switch-stage sig=yes" {
				t.Errorf("the switch got a stage without its signature: %s", line)
			}
		}
		if !strings.Contains(out, "type the ack that status prints, in your own words") || len(f.called("ah-switch [ack]")) != 0 {
			t.Errorf("the ack:\n%s", out)
		}
		// The dry run printed an escape, a bell and a carriage return; they are shown made visible.
		if !strings.Contains(out, "dry run ok^[[2J^G^Mtail") {
			t.Errorf("the dry run's output is not shown escaped:\n%q", out)
		}
		for _, raw := range []rune{0x1b, 0x07, '\r'} {
			if strings.ContainsRune(out, raw) {
				t.Errorf("the output holds the control byte %#x:\n%q", raw, out)
			}
		}
	})

	t.Run("NeverRunsAFileOfTheStage", func(t *testing.T) {
		f := newAhf(t)
		mark := filepath.Join(f.base, "RAN")
		script := "#!/bin/sh\ntouch '" + mark + "'\n"
		f.replaceRelease(func(m map[string]string) {
			m["bin/ah-switch"] = script
			m["share/ah-fetch"] = script
			m["share/check-witness-stop"] = script
			m["share/health.cmd"] = "touch '" + mark + "'\n"
			m["share/validators.list"] = "sh {release}/share/check-witness-stop\n"
		})
		out, code := f.pull(ahfAll)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Error("a file of the release was run")
		}
		for _, line := range f.callLines() {
			if strings.Contains(line, "/bin/ah-switch") && !strings.HasPrefix(line, "ah-switch-self") {
				t.Errorf("a program of the stage is named in a call: %s", line)
			}
		}
	})

	t.Run("LeftStageIsReported", func(t *testing.T) {
		f := newAhf(t)
		f.mkState()
		left := filepath.Join(f.state, "0009-1234567.QWERTY12")
		kept := filepath.Join(f.state, ahfID+".KEPT0001")
		ahfWrite(t, filepath.Join(left, "x"), "x\n", 0o600)
		ahfWrite(t, filepath.Join(kept, "x"), "x\n", 0o600)
		ahfWrite(t, kept+".kept", "x\n", 0o600)
		out, _ := f.run("", "--drop", "0009-1234567")
		if !strings.Contains(out, "stage left by an earlier run: "+left) || !strings.Contains(out, "kept stage "+kept) {
			t.Errorf("the left stages are not reported:\n%s", out)
		}
		for _, p := range []string{left, kept, kept + ".kept"} {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("%s was touched: %v", p, err)
			}
		}
		// A pull refuses while a stage is kept for its ID.
		out, code := f.pull("")
		f.never("mount ", "sftp ")
		if code != 1 || !strings.Contains(out, "a stage is kept for "+ahfID) {
			t.Errorf("exit %d\n%s", code, out)
		}
	})

	t.Run("ConfigIsReadNotSourced", func(t *testing.T) {
		f := newAhf(t)
		mark := filepath.Join(f.base, "SOURCED")
		conf := filepath.Join(f.root, "etc/authority-host/fetch.conf")
		for _, text := range []string{
			"AI_HOST=$(touch " + mark + ")\n",
			"AI_HOST=`touch " + mark + "`\n",
			"AI_HOST=" + ahfHost + ";touch" + mark + "\n",
			"touch " + mark + "\nAI_HOST=" + ahfHost + "\n",
			". " + mark + "\n",
			"AI_HOST=" + ahfHost + "\nAI_PORT=22;touch " + mark + "\n",
			"AI_HOST=" + ahfHost + "\nAI_PORT=70000\n",
			"AI_HOST=" + ahfHost + "\nAI_PORT=0\n",
			"AI_HOST=" + ahfHost + "\nSIGN_KEY=/keys/../k\n",
			"AI_HOST=" + ahfHost + "\nSIGN_KEY=relative\n",
			"AI_HOST=" + ahfHost + "\nSIGN_KEY=/keys/$(touch " + mark + ")\n",
			"AI_HOST=-oProxyCommand=x\n",
			"AI_HOST=ai-host.example.invalid\n",
			"AI_HOST=localhost\n",
			"AI_HOST=[" + ahfHost + "]\n",
			"AI_HOST=" + ahfHost + "\nOTHER=1\n",
			"AI_HOST=\"" + ahfHost + "\"\n",
			"AI_HOST=" + ahfHost + "\x1b\n",
			"# only a comment\n",
		} {
			ahfWrite(t, conf, text, 0o600)
			out, code := f.pull(ahfAll)
			if code != 2 {
				t.Errorf("%q: exit %d\n%s", text, code, out)
			}
			if _, err := os.Stat(mark); err == nil {
				t.Fatalf("%q: the config was run", text)
			}
			f.never("sftp ", "mount ", "ssh-keygen", "ah-switch")
		}
		// Owner and mode: a group-writable config, a link and a missing one are refused.
		ahfWrite(t, conf, "AI_HOST="+ahfHost+"\n", 0o664)
		if out, code := f.pull(ahfAll); code != 2 || !strings.Contains(out, "root-owned file that is not group- or other-writable") {
			t.Errorf("group-writable: exit %d\n%s", code, out)
		}
		ahfWrite(t, conf, "AI_HOST="+ahfHost+"\n", 0o606)
		if out, code := f.pull(ahfAll); code != 2 {
			t.Errorf("other-writable: exit %d\n%s", code, out)
		}
		real := filepath.Join(f.base, "real.conf")
		ahfWrite(t, real, "AI_HOST="+ahfHost+"\n", 0o600)
		_ = os.Remove(conf)
		if err := os.Symlink(real, conf); err != nil {
			t.Fatal(err)
		}
		if out, code := f.pull(ahfAll); code != 2 {
			t.Errorf("a link: exit %d\n%s", code, out)
		}
		_ = os.Remove(conf)
		if out, code := f.pull(ahfAll); code != 2 || !strings.Contains(out, "no "+conf) {
			t.Errorf("missing: exit %d\n%s", code, out)
		}
		// A good config is read: bracketed IPv6 and the defaults.
		ahfWrite(t, conf, "AI_HOST=[2001:db8::1]\n", 0o600)
		out, code := f.pull("no\n")
		if code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		want := "sftp " + ahArgs(ahfOpts(f.ctl+"/cred")+" ah-releases@[2001:db8::1]")
		if got := f.called("sftp "); len(got) != 1 || got[0] != want {
			t.Errorf("sftp: %v\nwant %s", got, want)
		}
	})

	// Not named by the note's list, and part of the helper's behaviour.
	t.Run("WarnsWhenInstalledHelperDiffers", func(t *testing.T) {
		f := newAhf(t)
		ahfWrite(t, filepath.Join(f.live, "share/ah-fetch"), "#!/bin/sh\nnew\n", 0o644)
		ahfWrite(t, filepath.Join(f.root, "usr/local/sbin/ah-fetch"), "#!/bin/sh\nold\n", 0o755)
		out, _ := f.pull("no\n")
		if !strings.Contains(out, "notice: current/share/ah-fetch differs from the installed ah-fetch") {
			t.Errorf("no notice:\n%s", out)
		}
		ahfWrite(t, filepath.Join(f.root, "usr/local/sbin/ah-fetch"), "#!/bin/sh\nnew\n", 0o755)
		out, _ = f.pull("no\n")
		if strings.Contains(out, "notice: current/share/ah-fetch") {
			t.Errorf("a notice for equal files:\n%s", out)
		}
	})

	t.Run("ActivationIsNotBuilt", func(t *testing.T) {
		f := newAhf(t)
		out, code := f.run("", "activation")
		if code != 2 || !strings.Contains(out, "TODO, note Q9a") {
			t.Errorf("exit %d\n%s", code, out)
		}
		f.never("sftp ", "mount ")
	})

	t.Run("FetchFailureIsShownAndCleaned", func(t *testing.T) {
		f := newAhf(t)
		f.ctlSet("sftp-rc", "255")
		f.ctlSet("sftp-msg", "Host key verification failed.\n")
		out, code := f.pull("")
		f.refused(out, code, "the fetch failed (systemd-run exit 255)")
		if !strings.Contains(out, "| Host key verification failed.") {
			t.Errorf("the fetch's own message is not shown, after the prefix:\n%s", out)
		}
		f.never("cp ")
		// A release that is not exported.
		f.ctlClear("sftp-rc")
		out, code = f.run("", "0018-ab12cd3")
		f.refused(out, code, "the AI host's output says release 0018-ab12cd3 is not in its export folder (its words, not a check of this helper")
		// An exit code of 124, 137 or 143 after a short time is no timeout: the AI
		// host can make the client exit with any of them at once, so the verdict
		// is the measured time's alone, and the message says whose code it is.
		for _, rc := range []string{"124", "137", "143"} {
			k := newAhf(t)
			k.ctlSet("sftp-rc", rc)
			k.ctlSet("sftp-msg", "Connection reset by peer\n")
			out, code = k.pull("")
			k.refused(out, code, "the fetch failed (systemd-run exit "+rc+", after ")
			for _, want := range []string{"less than 600 s: not a timeout", "the AI host can choose that exit code", "nothing was staged"} {
				if !strings.Contains(out, want) {
					t.Errorf("exit %s: no %q:\n%s", rc, want, out)
				}
			}
			if strings.Contains(out, "took longer") {
				t.Errorf("exit %s after a short time is called a timeout:\n%s", rc, out)
			}
			k.never("cp ")
		}
		// A refusal of the unit itself (its first step fails): nothing ran, nothing is left.
		g := newAhf(t)
		g.ctlSet("prestep-fail", "")
		out, code = g.pull("")
		g.refused(out, code, "the fetch failed (systemd-run exit 1)")
		g.never("sftp ", "cp ")
		if len(g.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", g.callLines())
		}
	})

	t.Run("FetchLogIsBounded", func(t *testing.T) {
		f := newAhf(t)
		// A fetch that floods its output (3 MiB on each stream) cannot fill the disk.
		ahfWrite(t, filepath.Join(f.ctl, "sftp-noise"), strings.Repeat("flood flood flood flood flood flood\n", 3<<20/36), 0o644)
		out, code := f.pull("")
		f.refused(out, code, "the fetch wrote more than 1 MiB of output")
		// The log was at most 1 MiB when the helper looked at it, and is gone now.
		size, err := strconv.Atoi(strings.TrimSpace(string(ahfRead(t, filepath.Join(f.ctl, "fetchout-size")))))
		if err != nil || size > 1<<20 {
			t.Errorf("fetch.out was %d bytes: %v", size, err)
		}
		if _, err := os.Stat(filepath.Join(f.state, "fetch.out")); err == nil {
			t.Error("fetch.out is left")
		}
		if len(out) > 64<<10 || !strings.Contains(out, "| flood flood") {
			t.Errorf("the output is %d bytes, or lacks the prefixed lines", len(out))
		}
		f.never("cp ")
	})

	t.Run("ManifestSemanticChangeIsUnexpected", func(t *testing.T) {
		// Only the id, the counter and the commit may differ without notice.
		f := newAhf(t)
		out, _ := f.pull("no\n")
		if !strings.Contains(out, "  changed MANIFEST (id, counter, commit)") || !strings.Contains(out, "no unexpected change") {
			t.Errorf("the default release:\n%s", out)
		}
		liveManifest := func(extra string) {
			ahfWrite(t, filepath.Join(f.live, "MANIFEST"), ahfManifest(ahfLiveID, 16)+extra, 0o644)
			ahfSums(t, f.live)
		}
		// The package snapshot and the components differ.
		liveManifest("components: seat-1\x1b[2J\x07\n")
		f.replaceRelease(func(m map[string]string) {
			m["MANIFEST"] = strings.Replace(ahfManifest(ahfID, 17), "static-2", "static-3", 1) + "components: seat-2\n"
		})
		out, code := f.pull("no\n")
		if code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		_, unexpected, ok := strings.Cut(out, " unexpected:\n")
		if !ok {
			t.Fatalf("no unexpected block:\n%s", out)
		}
		for _, want := range []string{
			"MANIFEST package_snapshot: static-2 -> static-3",
			"MANIFEST components: seat-1^[[2J^G -> seat-2", // the live value holds control bytes: shown made visible
			"2 unexpected changes",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		for _, raw := range []rune{0x1b, 0x07, '\r'} {
			if strings.ContainsRune(out, raw) {
				t.Errorf("the output holds the control byte %#x:\n%q", raw, out)
			}
		}
		// The id, the counter and the commit are not among them; MANIFEST is still listed as changed.
		if strings.Contains(unexpected, "MANIFEST id:") || strings.Contains(unexpected, "MANIFEST counter:") || strings.Contains(unexpected, "MANIFEST commit:") {
			t.Errorf("an expected key is unexpected:\n%s", unexpected)
		}
		if !strings.Contains(out, "  changed MANIFEST (id, counter, commit)") {
			t.Errorf("the expected keys are not listed:\n%s", out)
		}
		// The count and the digest are repeated above the prompt.
		if !strings.Contains(out, "2 unexpected changes: read each one, or compare a second builder's digests (both: SHA256SUMS and tree), before signing\ntype the release ID to sign it") {
			t.Errorf("no recap above the prompt:\n%s", out)
		}
		// go_version, built_on, a key that is added and a key that is removed.
		liveManifest("removed_key: x\n")
		f.replaceRelease(func(m map[string]string) {
			man := strings.NewReplacer("go1.27.2", "go1.27.3", "dev-linux-amd64", "dev-linux-arm64").Replace(ahfManifest(ahfID, 17))
			m["MANIFEST"] = man + "added_key: y\n"
		})
		out, _ = f.pull("no\n")
		for _, want := range []string{
			"MANIFEST go_version: go1.27.2 -> go1.27.3",
			"MANIFEST built_on: dev-linux-amd64 -> dev-linux-arm64",
			"MANIFEST added_key: (absent) -> y",
			"MANIFEST removed_key: x -> (absent)",
			"4 unexpected changes",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		// A key of the three that is only in one of the files is a change too.
		liveManifest("")
		ahfWrite(t, filepath.Join(f.live, "MANIFEST"), strings.Replace(ahfManifest(ahfLiveID, 16), "commit: ", "x-commit: ", 1), 0o644)
		ahfSums(t, f.live)
		f.replaceRelease(nil)
		out, _ = f.pull("no\n")
		for _, want := range []string{"MANIFEST commit: (absent) -> ab12cd3", "MANIFEST x-commit: aaaaaaa"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		f.never("ssh-keygen", "ah-switch")
	})

	t.Run("FoldersAreUnexpected", func(t *testing.T) {
		f := newAhf(t)
		// Folders hold no sum: the live release has two the new one lacks, the new one has one.
		for _, d := range []string{"share/gone", "share/ev\x1b[2Jil"} {
			if err := os.MkdirAll(filepath.Join(f.live, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		f.replaceRelease(nil)
		if err := os.MkdirAll(filepath.Join(f.export, ahfID, "share/new"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull("no\n")
		if code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		for _, want := range []string{"  removed folder share/gone", "  removed folder share/ev^[[2Jil", "  added folder share/new", "3 unexpected changes"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		if strings.ContainsRune(out, 0x1b) {
			t.Errorf("the output holds an escape byte:\n%q", out)
		}
		// A new folder with files lists the folder and its files.
		g := newAhf(t)
		g.replaceRelease(func(m map[string]string) { m["share/more/one.list"] = "x\n" })
		out, _ = g.pull("no\n")
		if !strings.Contains(out, "  added folder share/more") || !strings.Contains(out, "added share/more/one.list") || !strings.Contains(out, "2 unexpected changes") {
			t.Errorf("a new folder with a file:\n%s", out)
		}
	})

	t.Run("ReleaseNameGrammar", func(t *testing.T) {
		// A unit template and a name with a plus are names of the switch's own set.
		f := newAhf(t)
		f.replaceRelease(func(m map[string]string) {
			m["etc/systemd/system/ataniq-seat@.service"] = "[Service]\n"
			m["etc/systemd/system/ataniq-seat@a+b.service"] = "[Service]\n"
			m["share/c++-notes.list"] = "x\n"
		})
		out, code := f.pull(ahfAll)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		for _, want := range []string{"added etc/systemd/system/ataniq-seat@.service", "added etc/systemd/system/ataniq-seat@a+b.service", "added share/c++-notes.list"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		// A name outside the set is refused, listed in SHA256SUMS or not.
		for _, name := range []string{"share/a b", "share/a$b", "share/a'b", "share/a;b", "share/a*b", "share/caf\u00e9", "share/a\\b", "share/a\x1b[2Jb", "share/a\nb", "share/a:b", "share/a,b", "share/a=b"} {
			g := newAhf(t)
			g.replaceRelease(func(m map[string]string) { m[name] = "x\n" })
			out, code := g.pull(ahfAll)
			g.refused(out, code, "a name with a character outside A-Za-z0-9._@+- in the release")
			g.never("cp ")
		}
		// The same name in a SHA256SUMS line alone is a bad line.
		good := strings.Repeat("a", 64)
		for _, name := range []string{"share/a b", "share/a$b", "share/a:b", "share/a*b"} {
			g := newAhf(t)
			g.replaceRelease(func(m map[string]string) { m["SHA256SUMS"] = good + "  " + name + "\n" })
			out, code := g.pull(ahfAll)
			g.refused(out, code, "bad line 1 in SHA256SUMS")
		}
	})

	t.Run("RefusesMissingHighestCounter", func(t *testing.T) {
		highest := func(f *ahfFix) string { return filepath.Join(f.root, "var/lib/authority-host/highest-counter") }
		f := newAhf(t)
		if err := os.Remove(highest(f)); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull(ahfAll)
		f.refused(out, code, "highest-counter is missing but a current release exists")
		// Not 0: a counter of 1 would be taken as a first release.
		f.exportRelease("0001-ab12cd3", 1, nil)
		out, code = f.run(ahfAll, "0001-ab12cd3")
		f.refused(out, code, "highest-counter is missing but a current release exists")
		// A link in its place is refused too.
		real := filepath.Join(f.base, "real-counter")
		ahfWrite(t, real, "16\n", 0o644)
		if err := os.Symlink(real, highest(f)); err != nil {
			t.Fatal(err)
		}
		out, code = f.pull(ahfAll)
		f.refused(out, code, "highest-counter is not a regular file")
		// A host with no current release has no counter: 0.
		g := newAhf(t)
		if err := os.Remove(highest(g)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(g.root, "opt/authority-host/current")); err != nil {
			t.Fatal(err)
		}
		g.exportRelease("0005-ab12cd3", 5, nil)
		out, code = g.run("no\n", "0005-ab12cd3")
		if code != 1 || !strings.Contains(out, "counter: 0 -> 5") || !strings.Contains(out, "live release:     none found") {
			t.Errorf("first release: exit %d\n%s", code, out)
		}
	})

	t.Run("CounterJumpSurvivesResume", func(t *testing.T) {
		const id = "0040-ab12cd3"
		kept := func() *ahfFix {
			f := newAhf(t)
			f.exportRelease(id, 40, nil)
			// The jump is named; the second ID is not typed: the signed stage is kept.
			out, code := f.run(id+"\nno\n", "--counter-jump", "40", id)
			if code != 1 || !strings.Contains(out, "the signed stage is kept for ah-fetch --resume "+id) {
				t.Fatalf("exit %d\n%s", code, out)
			}
			dirs, markers := f.stages()
			if len(dirs) != 1 || len(markers) != 1 {
				t.Fatalf("stages %v %v", dirs, markers)
			}
			sum := sha256.Sum256(ahfRead(t, filepath.Join(dirs[0], "SHA256SUMS")))
			if want := hex.EncodeToString(sum[:]) + "\ncounter-jump=40\n"; string(ahfRead(t, markers[0])) != want {
				t.Errorf("the marker holds %q, want %q", ahfRead(t, markers[0]), want)
			}
			f.ctlClear("calls")
			return f
		}
		// Resume without the flag: the accepted jump stands, every check still runs.
		f := kept()
		out, code := f.run(id+"\n", "--resume", id)
		if code != 0 || !strings.Contains(out, "counter: 16 -> 40") || len(f.called("ah-switch [--from] [")) != 1 {
			t.Fatalf("resume: exit %d\n%s", code, out)
		}
		f.noStage()
		// The marker without its jump line: the jump is refused again.
		f = kept()
		_, markers := f.stages()
		sum := strings.SplitN(string(ahfRead(t, markers[0])), "\n", 2)[0]
		ahfWrite(t, markers[0], sum+"\n", 0o600)
		out, code = f.run(id+"\n", "--resume", id)
		if code != 1 || !strings.Contains(out, "counter jumps from 16 to 40") {
			t.Errorf("no jump line: exit %d\n%s", code, out)
		}
		f.never("ah-switch")
		// The stage of an ordinary step has no jump line (ResumeRunsEveryCheckAgain reads its marker whole).
		g := newAhf(t)
		if out, code := g.pull(ahfID + "\nno\n"); code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		_, markers = g.stages()
		if strings.Contains(string(ahfRead(t, markers[0])), "counter-jump") {
			t.Errorf("a marker of an ordinary step has a jump line: %q", ahfRead(t, markers[0]))
		}
		// Another counter on the command line does not do either.
		h := kept()
		out, code = h.run(id+"\n", "--resume", "--counter-jump", "41", id)
		if code != 1 || !strings.Contains(out, "counter jumps from 16 to 40") {
			t.Errorf("a wrong flag on resume: exit %d\n%s", code, out)
		}
	})

	t.Run("RootRefusesDotParts", func(t *testing.T) {
		f := newAhf(t)
		for _, bad := range []string{f.root + "/..", f.root + "/.", f.base + "/./root", f.base + "/root/../root", f.base + "//root", f.root + "/a/..", "/", "relative"} {
			cmd := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--root", bad, "--self-test")
			cmd.Env = f.env()
			out, err := cmd.CombinedOutput()
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 2 {
				t.Errorf("--root %q: %v\n%s", bad, err, out)
			}
		}
		// The prefix with a trailing slash is the same prefix.
		cmd := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--root", f.root+"/", "--self-test")
		cmd.Env = f.env()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("a trailing slash: %v\n%s", err, out)
		}
	})

	t.Run("OnlyOneRunAtATime", func(t *testing.T) {
		// A run that holds the lock on the state folder: the next is refused before it does anything.
		f := newAhf(t)
		f.mkState()
		dir, err := os.Open(f.state)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull(ahfAll)
		if code != 2 || !strings.Contains(out, "another ah-fetch is running") {
			t.Errorf("exit %d\n%s", code, out)
		}
		f.never("mount ", "sftp ", "ssh-keygen", "ah-switch")
		for _, args := range [][]string{{"--drop", ahfID}, {"--resume", ahfID}} {
			if out, code := f.run("", args...); code != 2 || !strings.Contains(out, "another ah-fetch is running") {
				t.Errorf("%v: exit %d\n%s", args, code, out)
			}
		}
		if _, err := os.Stat(filepath.Join(f.state, "log")); err == nil {
			t.Error("a refused run wrote a line to the log")
		}
		_ = dir.Close()
		if out, code := f.pull(ahfAll); code != 0 {
			t.Errorf("after the lock was released: exit %d\n%s", code, out)
		}

		// A real overlap: a run that is in its fetch, and a second one.
		g := newAhf(t)
		g.ctlSet("sftp-wait", "")
		cmd := g.command("no\n", ahfID)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ahfWaitFile(t, filepath.Join(g.ctl, "sftp-started"))
		out, code = g.run("no\n", ahfID)
		if code != 2 || !strings.Contains(out, "another ah-fetch is running") {
			t.Errorf("second run: exit %d\n%s", code, out)
		}
		if got := g.called("mount [-t] [tmpfs] [-o] [" + ahfMountOpts + "]"); len(got) != 1 {
			t.Errorf("the second run mounted: %v", g.callLines())
		}
		g.ctlClear("sftp-wait")
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the first run did not end\n%s", buf.String())
		}
		// The fetch account's process did not get the lock: it is released when the helper ends.
		if out, code := g.run("no\n", ahfID); code != 1 || !strings.Contains(out, "not signed") {
			t.Errorf("after the first run: exit %d\n%s", code, out)
		}
	})

	t.Run("FetchRunsInSystemdSandbox", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		run := f.called("systemd-run ")
		if len(run) != 1 {
			t.Fatalf("systemd-run: %v", run)
		}
		m := regexp.MustCompile(`\[--unit=(ah-fetch-([A-Za-z0-9]{8}))\]`).FindStringSubmatch(run[0])
		batch := regexp.MustCompile(`^batch \[get\] \[-R\] \[-p\] \[/releases/` + ahfID + `\] \[(.*)/` + ahfID + `\]$`).FindStringSubmatch(strings.Join(f.called("batch "), "\n"))
		if m == nil || batch == nil {
			t.Fatalf("no unit name or no batch in %s %v", run[0], f.called("batch "))
		}
		unit, in := m[1], batch[1]
		// The whole line, as the helper's one place builds it, and the line --self-test prints.
		args := ahfUnitArgs(f.root, unit, in, f.state+"/work."+m[2]+"/fetch.uid", f.state+"/work."+m[2]+"/probe.ok", ahfHost, ahfHost, "2222", f.state+"/work."+m[2]+"/batch")
		if want := "systemd-run " + ahfBracket(args); run[0] != want {
			t.Errorf("systemd-run\n%s\nwant\n%s", run[0], want)
		}
		if got := f.called("setsid "); len(got) != 1 || got[0] != "setsid [-w] [systemd-run] "+strings.TrimPrefix(run[0], "systemd-run ") {
			t.Errorf("the client does not run in its own session, or with other arguments: %v", got)
		}
		// Every property of the note's Revision 2, one by one.
		for _, p := range []string{
			"DynamicUser=yes", "KeyringMode=private", "PrivateTmp=disconnected", "PrivateIPC=yes", "PrivateDevices=yes",
			"InaccessiblePaths=-" + f.root + "/dev/shm -" + f.root + "/dev/mqueue -" + f.root + "/dev/hugepages",
			"ProtectSystem=strict", "ProtectHome=yes", "ReadWritePaths=" + f.mnt,
			"TemporaryFileSystem=" + f.root + "/run:ro " + f.root + "/var:ro", "BindReadOnlyPaths=" + f.root + "/run/systemd/userdb/io.systemd.DynamicUser", "BindPaths=" + f.mnt,
			"SystemCallErrorNumber=EPERM",
			"NoNewPrivileges=yes", "CapabilityBoundingSet=", "AmbientCapabilities=",
			"RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "LockPersonality=yes", "MemoryDenyWriteExecute=yes", "RestrictRealtime=yes",
			"SystemCallFilter=@system-service", "SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register", "SystemCallArchitectures=native",
			"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes", "ProtectControlGroups=yes",
			"ProtectClock=yes", "ProtectHostname=yes", "ProtectProc=invisible", "ProcSubset=pid",
			"MemoryMax=1G", "TasksMax=32", "LimitFSIZE=536870912", "RuntimeMaxSec=600",
			"IPAddressDeny=any", "IPAddressAllow=" + ahfHost, "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX",
			"LoadCredential=fetch-key:" + f.root + "/etc/authority-host/fetch/fetch-key",
			"LoadCredential=known_hosts:" + f.root + "/etc/authority-host/fetch/known_hosts",
		} {
			if n := strings.Count(run[0], "[-p] ["+p+"] "); n != 1 {
				t.Errorf("the property %q is given %d times: %s", p, n, run[0])
			}
		}
		for _, fl := range []string{"--wait", "--pipe", "--collect", "--quiet", "--expand-environment=no"} {
			if !strings.Contains(run[0], "["+fl+"] ") {
				t.Errorf("systemd-run lacks %s: %s", fl, run[0])
			}
		}
		// Nothing that widens it: no named user, no other place to write, no
		// shared network or tmp, no environment from the helper.
		for _, bad := range []string{"[-p] [User=", "[-p] [Group=", "[-p] [PrivateNetwork=no", "[-p] [PrivateTmp=no", "[-p] [PrivateTmp=yes", "[-p] [ProtectSystem=full", "[-p] [ProtectSystem=yes", "[-p] [Environment=", "[-p] [PassEnvironment=", "[-p] [SupplementaryGroups=", "[-p] [ReadWritePaths=" + f.root + "/var", "[-p] [BindReadOnlyPaths=" + f.root + "/run/systemd/userdb]", "[-p] [BindReadOnlyPaths=" + f.root + "/run/systemd]", "[-p] [BindReadOnlyPaths=" + f.root + "/run]", "[-E]", "[--uid=", "[--gid=", "[--property=", "[--pty]", "[--scope]"} {
			if strings.Contains(run[0], bad) {
				t.Errorf("the unit is widened by %s: %s", bad, run[0])
			}
		}
		// /run is an empty read-only tmpfs but for the one socket of userdb (which ssh
		// needs to look up the dynamic user: not the multiplexer, the name-service one
		// that runs the host's NSS modules, homed or machined) and the fetch folder (it lives under
		// /run, so it is bound back, writable); nothing else is bound.
		for prefix, want := range map[string]int{"[-p] [BindPaths=": 1, "[-p] [BindReadOnlyPaths=": 1, "[-p] [TemporaryFileSystem=": 1, "[-p] [InaccessiblePaths=": 1} {
			if n := strings.Count(run[0], prefix); n != want {
				t.Errorf("%s is given %d times, want %d: %s", prefix, n, want, run[0])
			}
		}
		// PrivateDevices=yes binds the host's /dev/shm, /dev/mqueue and /dev/hugepages
		// into the unit's /dev: they are hidden, each with the leading - (no error
		// when one is not there), and /var is an empty read-only tmpfs next to /run
		// (the helper's privileged steps, which are the only users of
		// /var/lib/ah-fetch, run outside the unit's namespace), with nothing bound
		// back into it.
		for _, p := range []string{
			"InaccessiblePaths=-" + f.root + "/dev/shm -" + f.root + "/dev/mqueue -" + f.root + "/dev/hugepages",
			"TemporaryFileSystem=" + f.root + "/run:ro " + f.root + "/var:ro",
		} {
			if n := strings.Count(run[0], "[-p] ["+p+"] "); n != 1 {
				t.Errorf("the property %q is given %d times: %s", p, n, run[0])
			}
		}
		for _, bad := range []string{"[-p] [BindPaths=" + f.root + "/var", "[-p] [BindReadOnlyPaths=" + f.root + "/var", "[-p] [ReadWritePaths=" + f.root + "/var", "[-p] [ReadOnlyPaths=", "[-p] [PrivateDevices=no", "[-p] [PrivateMounts=no"} {
			if strings.Contains(run[0], bad) {
				t.Errorf("the unit is widened by %s: %s", bad, run[0])
			}
		}
		// The keyring and io_uring calls are taken out after the allow list.
		if i, j := strings.Index(run[0], "[SystemCallFilter=@system-service]"), strings.Index(run[0], "[SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register]"); i < 0 || j < i {
			t.Errorf("the deny list of system calls does not follow the allow list: %s", run[0])
		}
		// The probe is the last step before the client, and has no + (so it runs
		// in the sandbox, which a + step does not).
		if n := strings.Count(run[0], "[-p] [ExecStartPre="+f.root+"/usr/bin/sh -c "); n != 1 {
			t.Errorf("the probe is given %d times without a +: %s", n, run[0])
		}
		if i, j := strings.Index(run[0], "[ExecStartPre=+"+f.root+"/usr/bin/sh -c"), strings.Index(run[0], "[ExecStartPre="+f.root+"/usr/bin/sh -c"); i < 0 || j < i {
			t.Errorf("the probe does not come after the privileged steps: %s", run[0])
		}
		if bare := strings.ReplaceAll(ahfProbe(f.root, ahfHost, unit), `\"`, ""); strings.ContainsAny(bare, "$%\\'`") || !strings.Contains(run[0], ahfProbe(f.root, ahfHost, unit)) {
			t.Errorf("the probe holds a $, a %%, a backslash that is no quote or a quote that systemd would read: %s", run[0])
		}
		// The pieces of the old hand-built sandbox are gone, and no standing
		// account is left.
		f.never("setpriv ", "unshare ", "runuser ", "pkill ", "pgrep ")
		if data := ahfRead(t, filepath.Join(root(t), ahfScript)); regexp.MustCompile(`setpriv|unshare|runuser|pkill|pgrep|ah-pull|\bat\.deny|cron\.deny`).Match(data) {
			t.Errorf("the helper still names the hand-built sandbox: %s", regexp.MustCompile(`setpriv|unshare|runuser|pkill|pgrep|ah-pull|\bat\.deny|cron\.deny`).Find(data))
		}
		// The order: the tmpfs, the unit in its own session, the client, the stop, the
		// look at the unit, the copy, the unmount.
		iMount, iSetsid, iRun, iSftp := f.index("mount ", 0), f.index("setsid ", 0), f.index("systemd-run ", 0), f.index("sftp ", 0)
		iStop, iActive, iFind, iCp, iUmount := f.index("systemctl [stop] ["+unit+".service]", 0), f.index("systemctl [is-active] ["+unit+".service]", 0), f.index("find ", 0), f.index("cp ", 0), f.index("umount ", 0)
		if !(0 <= iMount && iMount < iSetsid && iSetsid < iRun && iRun < iSftp && iSftp < iStop && iStop < iActive && iActive < iFind && iFind < iCp && iCp < iUmount) {
			t.Errorf("order: mount %d setsid %d systemd-run %d sftp %d stop %d is-active %d find %d cp %d umount %d\n%v", iMount, iSetsid, iRun, iSftp, iStop, iActive, iFind, iCp, iUmount, f.callLines())
		}
		// The dynamic uid the unit's own first step wrote is the one the scan looks for.
		if got := f.called("find "); len(got) != 1 || !strings.Contains(got[0], "[-uid] ["+ahfFetchUID+"]") {
			t.Errorf("the scan does not look for the unit's uid: %v", got)
		}
		// A unit name of the helper is the same one in the stop, and no file of
		// the helper's work folder is left.
		if got := f.called("systemctl "); len(got) < 3 || got[0] != "systemctl [--version]" {
			t.Errorf("systemctl: %v", got)
		}
		for _, line := range f.called("systemctl ") {
			if line == "systemctl [--version]" {
				continue
			}
			if strings.HasPrefix(line, "systemctl [show] ") {
				// The privileged check of the network asks about the unit and its parent slices.
				if !strings.HasSuffix(line, "["+unit+".service]") && !strings.HasSuffix(line, "[system.slice]") && !strings.HasSuffix(line, "[-.slice]") {
					t.Errorf("systemctl show asks about another unit: %s", line)
				}
				continue
			}
			if !strings.Contains(line, "["+unit+".service]") {
				t.Errorf("systemctl names another unit: %s", line)
			}
		}
		if entries, _ := os.ReadDir(f.state); len(entries) != 1 || entries[0].Name() != "log" {
			t.Errorf("the state folder holds %v after a run", entries)
		}
	})

	t.Run("FetchKeyByCredential", func(t *testing.T) {
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		keyPath := f.root + "/etc/authority-host/fetch/fetch-key"
		cred := f.ctl + "/cred"
		// The key and the known_hosts file are loaded as credentials.
		run := f.called("systemd-run ")
		if len(run) != 1 || strings.Count(run[0], "[-p] [LoadCredential=fetch-key:"+keyPath+"]") != 1 || strings.Count(run[0], "[-p] [LoadCredential=known_hosts:"+f.root+"/etc/authority-host/fetch/known_hosts]") != 1 {
			t.Errorf("the credentials: %v", run)
		}
		// The client asks for them in the unit's credentials folder and nowhere else.
		sftp := f.called("sftp ")
		if len(sftp) != 1 || !strings.Contains(sftp[0], "[-i] ["+cred+"/fetch-key]") || !strings.Contains(sftp[0], "[UserKnownHostsFile="+cred+"/known_hosts]") {
			t.Errorf("the client: %v", sftp)
		}
		if strings.Contains(sftp[0], keyPath) || strings.Contains(sftp[0], f.root+"/etc/authority-host/fetch/known_hosts") {
			t.Errorf("the client names a host path of the key: %s", sftp[0])
		}
		// What the client could read there is the key as the host has it.
		if got := f.called("sftp-cred "); len(got) != 1 || got[0] != "sftp-cred dir="+cred+" key=fetch-key-secret known="+ahfHost+" ssh-ed25519 AAAA" {
			t.Errorf("what the unit saw: %v", got)
		}
		// The shell of the unit expands the folder; the helper does not.
		if !strings.Contains(run[0], `"$CREDENTIALS_DIRECTORY/fetch-key"`) {
			t.Errorf("the unit's command does not name the credentials folder: %s", run[0])
		}
		// The key is not copied: never read or written by the helper.
		for _, line := range f.callLines() {
			if (strings.HasPrefix(line, "cp ") || strings.HasPrefix(line, "chown ")) && strings.Contains(line, keyPath) {
				t.Errorf("the key was handled: %s", line)
			}
		}
		// A key or a known_hosts file that is not root's alone is refused before the tmpfs.
		for _, tc := range []struct {
			name    string
			corrupt func(g *ahfFix)
			msg     string
		}{
			{"no key", func(g *ahfFix) { _ = os.Remove(g.root + "/etc/authority-host/fetch/fetch-key") }, "no fetch key at /etc/authority-host/fetch/fetch-key"},
			{"key readable by the group", func(g *ahfFix) { _ = os.Chmod(g.root+"/etc/authority-host/fetch/fetch-key", 0o640) }, "no fetch key"},
			{"key readable by others", func(g *ahfFix) { _ = os.Chmod(g.root+"/etc/authority-host/fetch/fetch-key", 0o604) }, "no fetch key"},
			{"key a link", func(g *ahfFix) {
				k := g.root + "/etc/authority-host/fetch/fetch-key"
				_ = os.Remove(k)
				ahfWrite(t, g.base+"/elsewhere-key", "k\n", 0o600)
				_ = os.Symlink(g.base+"/elsewhere-key", k)
			}, "no fetch key"},
			{"key a folder", func(g *ahfFix) {
				k := g.root + "/etc/authority-host/fetch/fetch-key"
				_ = os.Remove(k)
				_ = os.Mkdir(k, 0o700)
			}, "no fetch key"},
			{"no known_hosts", func(g *ahfFix) { _ = os.Remove(g.root + "/etc/authority-host/fetch/known_hosts") }, "no known_hosts file at /etc/authority-host/fetch/known_hosts"},
			{"known_hosts writable by the group", func(g *ahfFix) { _ = os.Chmod(g.root+"/etc/authority-host/fetch/known_hosts", 0o664) }, "no known_hosts file"},
			{"known_hosts a link", func(g *ahfFix) {
				k := g.root + "/etc/authority-host/fetch/known_hosts"
				_ = os.Remove(k)
				ahfWrite(t, g.base+"/elsewhere-hosts", "h\n", 0o644)
				_ = os.Symlink(g.base+"/elsewhere-hosts", k)
			}, "no known_hosts file"},
		} {
			g := newAhf(t)
			tc.corrupt(g)
			out, code := g.pull(ahfAll)
			g.refused(out, code, tc.msg)
			g.never("mount ", "systemd-run ", "sftp ")
			if tc.name == "no key" {
				// A folder that the owner brought himself needs no fetch key.
				d := ahfRelease(t, filepath.Join(g.base, "usb", ahfID), 17, nil)
				if out, code := g.run(ahfAll, "--local", d, ahfID); code != 0 {
					t.Errorf("--local without the fetch key: exit %d\n%s", code, out)
				}
				g.never("systemd-run ", "systemctl [stop]", "systemctl [is-active]")
			}
		}
	})

	t.Run("NetworkOnlyToAIHost", func(t *testing.T) {
		props := func(line string) (deny, allow []string, other []string) {
			for _, m := range regexp.MustCompile(`\[-p\] \[([^\]]*)\]`).FindAllStringSubmatch(line, -1) {
				switch {
				case strings.HasPrefix(m[1], "IPAddressDeny="):
					deny = append(deny, m[1])
				case strings.HasPrefix(m[1], "IPAddressAllow="):
					allow = append(allow, m[1])
				case strings.HasPrefix(m[1], "PrivateNetwork=") || strings.HasPrefix(m[1], "RestrictAddressFamilies="):
					other = append(other, m[1])
				}
			}
			return
		}
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		run := f.called("systemd-run ")[0]
		deny, allow, other := props(run)
		if len(deny) != 1 || deny[0] != "IPAddressDeny=any" || len(allow) != 1 || allow[0] != "IPAddressAllow="+ahfHost || len(other) != 1 || other[0] != "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX" {
			t.Errorf("the network of the unit: deny %v allow %v other %v", deny, allow, other)
		}
		if strings.Index(run, "[IPAddressDeny=any]") > strings.Index(run, "[IPAddressAllow=") {
			t.Errorf("the allow comes before the deny: %s", run)
		}
		// The client goes to that address and nowhere else.
		if got := f.called("sftp "); len(got) != 1 || !strings.HasSuffix(got[0], " [-o] [Port=2222] [ah-releases@"+ahfHost+"]") {
			t.Errorf("the client's host: %v", got)
		}
		if got := f.called("batch "); len(got) != 1 {
			t.Errorf("batch: %v", got)
		}
		// Other addresses of the family go through: IPv4 and IPv6, the allow is the bare
		// address, the client names an IPv6 host in brackets.
		for _, addr := range []string{"255.255.255.255", "10.0.0.1", "0.0.0.0", "2001:db8::1", "::", "1::", "1:2:3:4:5:6:7:8", "2001:db8:0:0:0:0:0:1", "fe80::1", "1:2:3:4:5:6:7::"} {
			forms := []string{addr}
			if strings.Contains(addr, ":") {
				forms = append(forms, "["+addr+"]") // a bracket is only for an IPv6 address
			}
			for _, form := range forms {
				g := newAhf(t)
				ahfWrite(t, g.root+"/etc/authority-host/fetch.conf", "AI_HOST="+form+"\n", 0o600)
				out, code := g.pull("no\n")
				if code != 1 || !strings.Contains(out, "not signed") {
					t.Errorf("AI_HOST=%s: exit %d\n%s", form, code, out)
					continue
				}
				run := g.called("systemd-run ")
				host := addr
				if strings.Contains(addr, ":") {
					host = "[" + addr + "]"
				}
				if len(run) != 1 || !strings.Contains(run[0], "[-p] [IPAddressAllow="+addr+"] [") || !strings.HasSuffix(run[0], " [ah-releases@"+host+"]") {
					t.Errorf("AI_HOST=%s: %v", form, run)
				}
			}
		}
		// ::1 is the address the unit's own check connects to over IPv6 to see its
		// rule hold, in any spelling: an AI host there is refused, nothing is started.
		for _, loop := range []string{"::1", "[::1]", "0:0:0:0:0:0:0:1", "0::1", "::0001", "0000:0:0::1"} {
			g := newAhf(t)
			ahfWrite(t, g.root+"/etc/authority-host/fetch.conf", "AI_HOST="+loop+"\n", 0o600)
			out, code := g.pull(ahfAll)
			if code != 2 || !strings.Contains(out, "AI_HOST is ::1, the address the unit's own check connects to over IPv6") {
				t.Errorf("AI_HOST=%s: exit %d\n%s", loop, code, out)
			}
			g.never("mount ", "systemd-run ", "sftp ", "systemctl ")
		}
		// Not ::1: an address that only looks like it.
		for _, near := range []string{"1::1", "::2", "::1:0", "fe80::1", "2001:db8::1"} {
			g := newAhf(t)
			ahfWrite(t, g.root+"/etc/authority-host/fetch.conf", "AI_HOST="+near+"\n", 0o600)
			if out, code := g.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
				t.Errorf("AI_HOST=%s: exit %d\n%s", near, code, out)
			}
		}
		// A name is refused, so are text that is no address and an address that
		// is not one; nothing is mounted or started.
		for _, bad := range []string{
			"ai-host.example.invalid", "localhost", "example.com", "any", "-oProxyCommand=x",
			"1.2.3", "1.2.3.4.5", "256.1.1.1", "1.2.3.256", "01.2.3.4", "1.2.3.4/24", "1.2.3.4:22", "0x7f.0.0.1", "1.2.3.4,5.6.7.8", "1.2.3.-4", "1..3.4",
			"2001:db8::1::2", "1:2::3:4::5:6:7:8", "1::2::3", "2001:db8:::1", ":1:2:3:4:5:6:7", "1:2:3:4:5:6:7:", "1:2:3:4:5:6:7:8:9", "1:2:3:4:5:6:7", "12345::1", "fe80::1%eth0", "g::1", "2001:db8::1/64", "::ffff:1.2.3.4",
			"[1.2.3.4]", "[2001:db8::1", "2001:db8::1]", "[[2001:db8::1]]", "[]", "[:]", ":", "::::",
		} {
			g := newAhf(t)
			ahfWrite(t, g.root+"/etc/authority-host/fetch.conf", "AI_HOST="+bad+"\n", 0o600)
			out, code := g.pull(ahfAll)
			if code != 2 {
				t.Errorf("AI_HOST=%s: exit %d\n%s", bad, code, out)
			}
			g.never("mount ", "systemd-run ", "sftp ", "systemctl ")
		}
		// No config at all: the message says what to write, an address.
		g0 := newAhf(t)
		_ = os.Remove(g0.root + "/etc/authority-host/fetch.conf")
		if out, code := g0.pull(ahfAll); code != 2 || !strings.Contains(out, "write AI_HOST=ADDRESS there") || strings.Contains(out, "NAME-OR-ADDRESS") {
			t.Errorf("no config: exit %d\n%s", code, out)
		}
		// The message says what to write.
		g := newAhf(t)
		ahfWrite(t, g.root+"/etc/authority-host/fetch.conf", "AI_HOST=ai-host.example.invalid\n", 0o600)
		if out, code := g.pull(ahfAll); code != 2 || !strings.Contains(out, "AI_HOST must be an IPv4 address or an IPv6 address") {
			t.Errorf("a name: exit %d\n%s", code, out)
		}
	})

	t.Run("NetworkRuleIsReadFromSystemd", func(t *testing.T) {
		// A privileged step of the unit (outside its sandbox, so it can ask systemd)
		// reads what systemd says of the unit and of its parent slices before the
		// probe connects, and stops the unit unless the rule is the AI host's address
		// and nothing else.
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		run := f.called("systemd-run ")[0]
		unit := regexp.MustCompile(`\[--unit=(ah-fetch-[A-Za-z0-9]{8})\]`).FindStringSubmatch(run)[1]
		work := f.state + "/work." + strings.TrimPrefix(unit, "ah-fetch-")
		net := "[-p] [ExecStartPre=+" + f.root + `/usr/bin/sh -c "` + ahfNet(f.root, ahfHost, unit, work) + `"]`
		probe := "[-p] [ExecStartPre=" + f.root + `/usr/bin/sh -c "` + ahfProbe(f.root, ahfHost, unit) + `"]`
		if strings.Count(run, net) != 1 || strings.Index(run, net) > strings.Index(run, probe) || strings.Index(run, net) < strings.Index(run, "[ExecStartPre=+"+f.root+"/usr/bin/sh -c \""+f.root+"/usr/bin/id -u") {
			t.Errorf("the check of the network is not once, privileged, after the uid step and before the probe:\n%s", run)
		}
		// It holds nothing that systemd would read as a quote, a variable or a
		// specifier (the same bare-text rule as the probe's).
		if bare := strings.ReplaceAll(ahfNet(f.root, ahfHost, unit, work), `\"`, ""); strings.ContainsAny(bare, "$%\\'`") {
			t.Errorf("the check of the network holds a $, a %%, a backslash that is no quote or a quote that systemd would read: %s", bare)
		}
		// systemd was asked about the unit and about both parent slices, in the unit's
		// own start, before the client.
		shows := f.called("systemctl [show] ")
		if len(shows) != 5 {
			t.Fatalf("systemctl show: %v", shows)
		}
		for i, want := range []string{"[Slice] [--value] [" + unit + ".service]", "[IPAddressDeny] [--value] [" + unit + ".service]", "[IPAddressAllow] [--value] [" + unit + ".service]", "[IPAddressAllow] [--value] [--] [system.slice]", "[IPAddressAllow] [--value] [--] [-.slice]"} {
			if !strings.HasSuffix(shows[i], want) {
				t.Errorf("systemctl show #%d is %s, want it to end %s", i, shows[i], want)
			}
		}
		if iShow, iProbe, iSftp := f.index("systemctl [show]", 0), f.index("probe-connect ", 0), f.index("sftp ", 0); !(0 <= iShow && iShow < iProbe && iProbe < iSftp) {
			t.Errorf("order: show %d, probe connect %d, client %d", iShow, iProbe, iSftp)
		}

		// Each way the rule can be less than asked stops the unit before the probe and
		// the client, with the line of the step and what systemctl said under it.
		for _, c := range []struct {
			name, file, data, msg string
		}{
			{"unit in another slice", "show-slice", "user.slice\n", ahfMsgNetSlice},
			{"deny is empty", "show-deny", "\n", ahfMsgNetDeny},
			{"deny is only IPv4", "show-deny", "0.0.0.0/0\n", ahfMsgNetDeny},
			{"deny is only IPv6", "show-deny", "::/0\n", ahfMsgNetDeny},
			{"deny is more", "show-deny", "0.0.0.0/0 ::/0 10.0.0.0/8\n", ahfMsgNetDeny},
			{"allow is empty", "show-allow", "\n", ahfMsgNetAllow(ahfHost)},
			{"allow is another address", "show-allow", "198.51.100.1\n", ahfMsgNetAllow(ahfHost)},
			{"allow has another address too", "show-allow", ahfHost + " 198.51.100.1\n", ahfMsgNetAllow(ahfHost)},
			{"allow is the whole network", "show-allow", ahfHost + "/24\n", ahfMsgNetAllow(ahfHost)},
			{"allow is the address and any", "show-allow", ahfHost + " 0.0.0.0/0\n", ahfMsgNetAllow(ahfHost)},
			{"allow of system.slice", "show-slice-allow", "10.0.0.0/8\n", ahfMsgNetSAll},
			{"allow of system.slice, the AI host's own address", "show-slice-allow", ahfHost + "\n", ahfMsgNetSAll},
			{"allow of the root slice", "show-root-allow", "0.0.0.0/0\n", ahfMsgNetRAll},
		} {
			g := newAhf(t)
			g.ctlSet(c.file, c.data)
			out, code := g.pull(ahfAll)
			g.refused(out, code, "the unit's own check of its sandbox failed")
			if !strings.Contains(out, "| ah-fetch probe: "+c.msg+"\n") {
				t.Errorf("%s: the line of the check is not shown after '| ':\n%s", c.name, out)
			}
			if strings.TrimSpace(c.data) != "" && !strings.Contains(out, "| "+strings.TrimSpace(c.data)+"\n") {
				t.Errorf("%s: what systemctl said is not shown:\n%s", c.name, out)
			}
			if strings.Contains(out, "imitates") {
				t.Errorf("%s: a failed check is called an imitation:\n%s", c.name, out)
			}
			g.never("sftp ", "batch ", "cp ", "chown [-R]", "probe-connect ")
			if len(g.called("umount ")) != 1 || len(g.called("find [")) != 1 {
				t.Errorf("%s: the clean-up or the second line did not run: %v", c.name, g.callLines())
			}
		}
		// The address with its full prefix is the address (systemctl may print either).
		for _, how := range []string{ahfHost, ahfHost + "/32"} {
			g := newAhf(t)
			g.ctlSet("show-allow", how+"\n")
			if out, code := g.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
				t.Errorf("allow %q: exit %d\n%s", how, code, out)
			}
		}
		// An IPv6 address: with /128 or without, as systemctl prints it; written as
		// the other spelling it is refused, with what systemctl said under the line.
		for _, c := range []struct {
			conf, shows string
			ok          bool
		}{
			{"2001:db8::1", "2001:db8::1", true},
			{"2001:db8::1", "2001:db8::1/128", true},
			{"2001:db8:0:0:0:0:0:1", "2001:db8::1", false},
			{"2001:DB8::1", "2001:db8::1", false},
			{"2001:db8::1", "2001:db8::1/64", false},
			{"2001:db8::1", "2001:db8::1 192.0.2.10", false},
		} {
			g := newAhf(t)
			ahfWrite(t, g.root+"/etc/authority-host/fetch.conf", "AI_HOST="+c.conf+"\n", 0o600)
			g.ctlSet("show-allow", c.shows+"\n")
			out, code := g.pull("no\n")
			if c.ok && (code != 1 || !strings.Contains(out, "not signed")) {
				t.Errorf("%s shown as %s: exit %d\n%s", c.conf, c.shows, code, out)
			}
			if !c.ok {
				g.refused(out, code, "the unit's own check of its sandbox failed")
				if !strings.Contains(out, "| ah-fetch probe: "+ahfMsgNetAllow(c.conf)+"\n") || !strings.Contains(out, "| "+c.shows+"\n") {
					t.Errorf("%s shown as %s: the line or what systemctl said is not shown:\n%s", c.conf, c.shows, out)
				}
			}
		}
		// A network rule that the helper did not ask for is no pass: with no deny and
		// no allow in the unit (the properties left out by hand) the check stops it.
		h := newAhf(t)
		h.ctlSet("show-deny", "\n")
		h.ctlSet("show-allow", "\n")
		out, code := h.pull(ahfAll)
		h.refused(out, code, "the unit's own check of its sandbox failed")
		// The marker is written only after the check and the probe passed.
		if _, err := os.Stat(filepath.Join(h.state, "probe.ok")); err == nil {
			t.Error("a marker is left")
		}
	})

	t.Run("NoUnitLeftAfterFetch", func(t *testing.T) {
		unitOf := func(f *ahfFix) string {
			run := f.called("systemd-run ")
			if len(run) != 1 {
				t.Fatalf("systemd-run: %v", run)
			}
			return regexp.MustCompile(`\[--unit=(ah-fetch-[A-Za-z0-9]{8})\]`).FindStringSubmatch(run[0])[1]
		}
		// A unit that is gone: stopped, then asked about, before the copy; the same unit.
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		unit := unitOf(f)
		for _, want := range []string{"systemctl [stop] [" + unit + ".service]", "systemctl [is-active] [" + unit + ".service]"} {
			if got := f.called(want); len(got) == 0 {
				t.Errorf("no %s: %v", want, f.called("systemctl "))
			}
		}
		if iActive, iCp := f.index("systemctl [is-active]", 0), f.index("cp ", 0); !(0 <= iActive && iActive < iCp) {
			t.Errorf("the unit was not looked at before the copy: is-active %d cp %d", iActive, iCp)
		}
		// A unit in any state but inactive or failed is a unit that is left: the
		// helper does not copy, does not unmount, and says so.
		for _, state := range []string{"active", "deactivating", "unknown-text"} {
			g := newAhf(t)
			g.ctlSet("unit-state", state+"\n")
			out, code := g.pull(ahfAll)
			g.refused(out, code, "a unit of the fetch is still active")
			g.never("cp ", "umount ", "chown [-R]")
			if !strings.Contains(out, "is left mounted") || !strings.Contains(out, "systemctl status "+unitOf(g)+".service") {
				t.Errorf("%s: the unit and the tmpfs are not named:\n%s", state, out)
			}
			// It was stopped once after the fetch and once in the wait, and then asked
			// about again and again: a stop takes up to a minute, so it is not repeated
			// at each tick (at most two of them in a row, 20 asks).
			if n := len(g.called("systemctl [stop] [" + unitOf(g) + ".service]")); n != 2 {
				t.Errorf("%s: the unit was stopped %d times, want 2", state, n)
			}
			if n := len(g.called("systemctl [is-active] [" + unitOf(g) + ".service]")); n < 20 {
				t.Errorf("%s: the unit was asked about %d times, want at least 20", state, n)
			}
		}
		// A unit that is inactive, or failed (collected with it), is gone.
		for _, state := range []string{"inactive", "failed"} {
			g := newAhf(t)
			g.ctlSet("unit-state", state+"\n")
			if out, code := g.pull(ahfAll); code != 0 {
				t.Errorf("%s: exit %d\n%s", state, code, out)
			}
		}
		// A unit that goes after a few asks: the helper waits for it.
		h := newAhf(t)
		h.ctlSet("unit-busy", "5")
		if out, code := h.pull(ahfAll); code != 0 {
			t.Errorf("a unit that took a moment: exit %d\n%s", code, out)
		}
		if n := len(h.called("systemctl [is-active]")); n < 6 {
			t.Errorf("is-active asked %d times", n)
		}
		// A unit that ended well without its first step having written its uid is a
		// unit the helper cannot look for the files of: refused. One that failed
		// before that step is only a failed fetch: nothing of it ran, nothing to scan.
		n := newAhf(t)
		n.ctlSet("skip-pre", "")
		out, code := n.pull(ahfAll)
		n.refused(out, code, "ended well but wrote no uid")
		n.never("cp ", "find [")
		n2 := newAhf(t)
		n2.ctlSet("skip-pre", "")
		n2.ctlSet("sftp-rc", "1")
		n2.ctlSet("sftp-msg", "boom\n")
		out, code = n2.pull("")
		n2.refused(out, code, "the fetch failed (systemd-run exit 1)")
		n2.never("cp ", "find [")
		// A bad uid: the unit may have run, so it is refused, and the unit is gone.
		k := newAhf(t)
		k.ctlSet("id-bad", "")
		out, code = k.pull(ahfAll)
		k.refused(out, code, "wrote no usable uid")
		k.never("cp ", "find [")
		if len(k.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", k.callLines())
		}
		// A file of the unit's dynamic uid anywhere that is writable and local, and
		// the log of it: the count, a few paths cut, the whole list in a root-only file.
		for _, rel := range []string{"etc/" + ahfOwnedName + "-1", "opt/" + ahfOwnedName + "-2", "tmp/" + ahfOwnedName + "-3", "run/user/" + ahfOwnedName + "-4"} {
			g := newAhf(t)
			ahfWrite(t, filepath.Join(g.root, rel), "x\n", 0o644)
			out, code := g.pull(ahfAll)
			g.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
			if !strings.Contains(out, "/"+rel) || !strings.Contains(out, "files owned by uid "+ahfFetchUID+" outside the fetch folder: 1;") {
				t.Errorf("%s: the file or the count is not said:\n%s", rel, out)
			}
			g.never("cp ")
			if len(g.called("umount ")) != 1 {
				t.Errorf("%s: the tmpfs was not unmounted", rel)
			}
		}
	})

	t.Run("RefusesFilesOfFetchAccountOutsideFetchFolder", func(t *testing.T) {
		// A file of the account inside the fetch folder is the fetch itself.
		f := newAhf(t)
		f.replaceRelease(func(m map[string]string) { m["share/"+ahfOwnedName+"-inside"] = "x\n" })
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("a file in the fetch folder: exit %d\n%s", code, out)
		}
		// The second line looked where the note says, after the fetch and before the copy.
		finds := f.called("find ")
		if len(finds) != 1 {
			t.Fatalf("the second line ran %d times: %v", len(finds), finds)
		}
		// The places it looks from are the writable local filesystems of the
		// mounts file, once each: not /proc, /sys, /dev (kernel), /boot (read-only)
		// or /mnt/net (network).
		starts := ahfOwnedStarts(f.root, "/", "/var", "/tmp", "/var/tmp", "/dev/shm", "/run", "/run/user")
		wantPrefix := "find " + strings.Join(starts, " ") + " [-xdev] [(] [-path] [" + f.mnt + "/in."
		if !strings.HasPrefix(finds[0], wantPrefix) || !strings.HasSuffix(finds[0], "[-prune] [-o] [-uid] ["+ahfFetchUID+"] [(] [-path] [*[!A-Za-z0-9._/@+-]*] [-printf] [?%D:%i\\n] [-o] [-print] [)]") {
			t.Errorf("find: %s\nwant it to start with %s", finds[0], wantPrefix)
		}
		if iFind, iSftp, iCp := f.index("find ", 0), f.index("sftp ", 0), f.index("cp ", 0); !(iSftp < iFind && iFind < iCp) {
			t.Errorf("order: sftp %d find %d cp %d", iSftp, iFind, iCp)
		}

		// A file of the account anywhere else is refused, whatever else the fetch did.
		for _, rel := range []string{"var/lib/" + ahfOwnedName + "-1", "tmp/" + ahfOwnedName + "-2", "var/tmp/" + ahfOwnedName + "-3", "dev/shm/" + ahfOwnedName + "-4", "run/lock/" + ahfOwnedName + "-5", "run/user/" + ahfOwnedName + "-6", "etc/" + ahfOwnedName + "-7", "opt/" + ahfOwnedName + "-8"} {
			g := newAhf(t)
			ahfWrite(t, filepath.Join(g.root, rel), "x\n", 0o644)
			out, code := g.pull(ahfAll)
			g.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
			if !strings.Contains(out, "/"+rel) {
				t.Errorf("%s: the file is not named:\n%s", rel, out)
			}
			// A dynamic uid is handed out again, so the message says a stale file of an
			// earlier service of the same uid can be a false alarm.
			if !strings.Contains(out, "the uid is one that systemd hands out again, so a file of a stopped DynamicUser service from before keeps it and can be a false alarm") {
				t.Errorf("%s: the message does not say that a recycled uid can be a false alarm:\n%s", rel, out)
			}
			g.never("cp ", "chown [-R]")
			if len(g.called("umount ")) != 1 {
				t.Errorf("%s: the tmpfs was not unmounted: %v", rel, g.callLines())
			}
		}
		// A name with a byte outside A-Za-z0-9._/@+- is counted and never printed
		// (a name with a newline is one file, not several lines), and the stop comes
		// before what the fetch's own exit says.
		h := newAhf(t)
		ahfWrite(t, filepath.Join(h.root, "tmp/"+ahfOwnedName+"-\x1b[2J"), "x\n", 0o644)
		ahfWrite(t, filepath.Join(h.root, "tmp/"+ahfOwnedName+"-two\n  forged-line"), "x\n", 0o644)
		h.ctlSet("sftp-rc", "1")
		h.ctlSet("sftp-msg", "connection refused\n")
		out, code = h.pull("")
		h.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
		if strings.Contains(out, "the fetch failed") || strings.Contains(out, ahfOwnedName+"-") || strings.Contains(out, "forged-line") || strings.Contains(out, "^[") {
			t.Errorf("a name with a bad byte is printed, or the fetch's own failure came first:\n%s", out)
		}
		if !strings.Contains(out, "files owned by uid "+ahfFetchUID+" outside the fetch folder: 2 (2 of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid "+ahfFetchUID+" finds them);") {
			t.Errorf("the two files are not counted once each:\n%s", out)
		}
		if list := string(ahfRead(t, filepath.Join(h.state, "owned.list"))); strings.Count(list, "\n") != 1 || strings.Contains(list, "forged") || !strings.HasPrefix(list, "not listed: (2 of them") {
			t.Errorf("owned.list:\n%q", list)
		}
		// A run of --local does not fetch, so it does not look.
		k := newAhf(t)
		ahfWrite(t, filepath.Join(k.root, "tmp/"+ahfOwnedName+"-9"), "x\n", 0o644)
		dir := ahfRelease(t, filepath.Join(k.base, "usb", ahfID), 17, nil)
		if out, code := k.run(ahfAll, "--local", dir, ahfID); code != 0 {
			t.Errorf("--local: exit %d\n%s", code, out)
		}
		k.never("find [")

		// Many files: the count, a few paths cut, and the whole list in a file
		// only root can read, with the names that are safe to print.
		m := newAhf(t)
		long := "etc/" + ahfOwnedName + "-0" + strings.Repeat("L", 200)
		ahfWrite(t, filepath.Join(m.root, long), "x\n", 0o644)
		ahfWrite(t, filepath.Join(m.root, "etc/"+ahfOwnedName+"-esc\x1b[2J"), "x\n", 0o644)
		for i := 0; i < 25; i++ {
			ahfWrite(t, filepath.Join(m.root, "opt/"+ahfOwnedName+"-"+strconv.Itoa(100+i)), "x\n", 0o644)
		}
		out, code = m.pull(ahfAll)
		m.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
		if !strings.Contains(out, "files owned by uid "+ahfFetchUID+" outside the fetch folder: 27 (1 of them with a byte in the name outside A-Za-z0-9._/@+-: not listed, find / -xdev -uid "+ahfFetchUID+" finds them); the list (names of letters, digits and ._@+-/ only) is in "+m.state+"/owned.list") {
			t.Errorf("the count is not said:\n%s", out)
		}
		shown := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "  ") && strings.Contains(line, ahfOwnedName) {
				shown++
				if len(line) > 2+80+3 {
					t.Errorf("a path is printed whole (%d bytes): %s", len(line), line)
				}
			}
		}
		if shown != 10 {
			t.Errorf("%d paths are shown, want 10:\n%s", shown, out)
		}
		list := filepath.Join(m.state, "owned.list")
		info, err := os.Stat(list)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("owned.list: %v %v", info, err)
		}
		data := ahfRead(t, list)
		if n := strings.Count(string(data), "\n"); n != 27 || !strings.Contains(string(data), strings.Repeat("L", 200)) || strings.Contains(string(data), "-esc") || bytes.ContainsRune(data, 0x1b) {
			t.Errorf("owned.list holds %d lines (the note and 26 paths), or lacks the long path, or names the odd one:\n%s", n, data)
		}
	})

	t.Run("SecondLineLooksFromWritableLocalMounts", func(t *testing.T) {
		const mounts = "/dev/a / ext4 ro,relatime 0 0\n" +
			"/dev/b /srv ext4 rw,relatime 0 0\n" +
			"/dev/b /srv ext4 rw,relatime 0 0\n" +
			"server:/x /home nfs rw,relatime 0 0\n" +
			"remote /mnt/net fuse.sshfs rw 0 0\n" +
			"proc /proc proc rw 0 0\n"
		set := func(f *ahfFix, data string) {
			ahfWrite(f.t, filepath.Join(f.root, "proc/self/mounts"), data, 0o644)
			for _, d := range []string{"srv", "home"} {
				if err := os.MkdirAll(filepath.Join(f.root, d), 0o755); err != nil {
					f.t.Fatal(err)
				}
			}
		}
		// Only the writable local filesystem is a start of the first find, once; the
		// writable FUSE mount is looked at by a find of its own (the read-only root
		// and the network filesystem are not looked at).
		f := newAhf(t)
		set(f, mounts)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		finds := f.called("find ")
		want := "find [" + f.root + "/srv] [-xdev] [(] [-path] [" + f.mnt + "/in."
		wantFuse := "find [" + f.root + "/mnt/net] [-xdev] [(] [-path] [" + f.mnt + "/in."
		if len(finds) != 2 || !strings.HasPrefix(finds[0], want) || !strings.HasPrefix(finds[1], wantFuse) {
			t.Errorf("find: %v\nwant two, starting with %s and %s", finds, want, wantFuse)
		}
		// A file of the account on it is found, and a file on the read-only root is not looked for.
		g := newAhf(t)
		set(g, mounts)
		ahfWrite(t, filepath.Join(g.root, "srv/"+ahfOwnedName+"-1"), "x\n", 0o644)
		out, code := g.pull(ahfAll)
		g.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
		if !strings.Contains(out, "/srv/"+ahfOwnedName+"-1") {
			t.Errorf("the file is not named:\n%s", out)
		}
		h := newAhf(t)
		set(h, mounts)
		ahfWrite(t, filepath.Join(h.root, "etc/"+ahfOwnedName+"-2"), "x\n", 0o644)
		if out, code := h.pull(ahfAll); code != 0 {
			t.Errorf("a file on a read-only filesystem was looked for: exit %d\n%s", code, out)
		}
		// A writable mount point whose name cannot be listed safely, no mounts file
		// and no writable filesystem are refusals: the check is never skipped.
		for _, c := range []struct{ name, data, msg string }{
			{"odd name", "/dev/b /srv\\040x ext4 rw 0 0\n", "cannot be listed safely"},
			{"none", "/dev/a / ext4 ro 0 0\n", "no writable local filesystem"},
			{"missing", "", "cannot read"},
		} {
			k := newAhf(t)
			set(k, c.data)
			if c.name == "missing" {
				if err := os.Remove(filepath.Join(k.root, "proc/self/mounts")); err != nil {
					t.Fatal(err)
				}
			}
			out, code := k.pull(ahfAll)
			k.refused(out, code, "could not look for files of the fetch's dynamic user")
			if !strings.Contains(out, c.msg) {
				t.Errorf("%s: the reason is not said:\n%s", c.name, out)
			}
			k.never("cp ")
		}
	})

	t.Run("StrayFilesAreNamedOnEveryExit", func(t *testing.T) {
		const stray = "tmp/" + ahfOwnedName + "-late"
		const named = "a file of the fetch's dynamic user exists outside the fetch folder"
		// A signal while the fetch runs.
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
			f := newAhf(t)
			ahfWrite(t, filepath.Join(f.root, stray), "x\n", 0o644)
			f.ctlSet("sftp-wait", "")
			cmd := f.command("")
			cmd.Args = append(cmd.Args, ahfID)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			ahfWaitFile(t, filepath.Join(f.ctl, "sftp-started"))
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("%v: the helper did not end\n%s", sig, out.String())
			}
			f.ctlClear("sftp-wait")
			if !strings.Contains(out.String(), "/"+stray) || !strings.Contains(out.String(), named) {
				t.Errorf("%v: the stray file is not named:\n%s", sig, out.String())
			}
			if !strings.Contains(out.String(), "the uid is one that systemd hands out again, so a file of a stopped DynamicUser service from before keeps it and can be a false alarm") {
				t.Errorf("%v: the message does not say that a recycled uid can be a false alarm:\n%s", sig, out.String())
			}
			if !strings.Contains(out.String(), "ends within 300 s, and Ctrl-C does not stop it") {
				t.Errorf("%v: the last scan does not say it cannot be stopped:\n%s", sig, out.String())
			}
			if got := f.called("find "); len(got) != 1 {
				t.Errorf("%v: the second line ran %d times: %v", sig, len(got), got)
			}
			if got := f.called("umount "); len(got) != 1 {
				t.Errorf("%v: the tmpfs was not unmounted: %v", sig, got)
			}
			f.noStage()
		}
		// A log over the bound: the file is named, and so is the log.
		f := newAhf(t)
		ahfWrite(t, filepath.Join(f.root, stray), "x\n", 0o644)
		ahfWrite(t, filepath.Join(f.ctl, "sftp-noise"), strings.Repeat("flood flood flood flood flood flood\n", 3<<20/36), 0o644)
		out, code := f.pull("")
		f.refused(out, code, "the fetch wrote more than 1 MiB of output")
		if !strings.Contains(out, "/"+stray) || !strings.Contains(out, named) || !strings.Contains(out, "can be a false alarm") {
			t.Errorf("a flood: the stray file is not named, or the false alarm is not said:\n%s", out)
		}
		// A unit that will not go.
		g := newAhf(t)
		ahfWrite(t, filepath.Join(g.root, stray), "x\n", 0o644)
		g.ctlSet("unit-stuck", "")
		out, code = g.pull(ahfAll)
		g.refused(out, code, "a unit of the fetch is still active")
		if !strings.Contains(out, "/"+stray) || !strings.Contains(out, named) {
			t.Errorf("a stuck unit: the stray file is not named:\n%s", out)
		}
		// A signal with nothing stray says nothing about files.
		h := newAhf(t)
		h.ctlSet("sftp-wait", "")
		cmd := h.command("")
		cmd.Args = append(cmd.Args, ahfID)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ahfWaitFile(t, filepath.Join(h.ctl, "sftp-started"))
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the helper did not end\n%s", buf.String())
		}
		h.ctlClear("sftp-wait")
		if strings.Contains(buf.String(), "outside the fetch folder") || len(h.called("find ")) != 1 {
			t.Errorf("a clean signal run: %v\n%s", h.called("find "), buf.String())
		}
	})

	t.Run("CleanScanNeedsRecordedZeroStatus", func(t *testing.T) {
		const refusal = "could not look for files of the fetch's dynamic user outside the fetch folder"
		// A find that ended with any status but 0 is a look that is not clean, whether
		// or not it printed anything: the run stops before the copy and says what the
		// status was.
		for _, rc := range []string{"1", "2", "3", "141", "255"} {
			f := newAhf(t)
			f.ctlSet("find-rc", rc+"\n")
			out, code := f.pull(ahfAll)
			f.refused(out, code, refusal)
			if !strings.Contains(out, "the scan of the local filesystems: find ended with status "+rc) {
				t.Errorf("status %s: the status is not said:\n%s", rc, out)
			}
			f.never("cp ", "chown [-R]")
			if len(f.called("umount ")) != 1 {
				t.Errorf("status %s: the tmpfs was not unmounted: %v", rc, f.callLines())
			}
		}
		// Anything on find's standard error is an incomplete look, status 0 or not.
		g := newAhf(t)
		g.ctlSet("find-stderr", "find: '/srv/x': Permission denied\n")
		out, code := g.pull(ahfAll)
		g.refused(out, code, refusal)
		if !strings.Contains(out, "find wrote on its standard error (find: '/srv/x': Permission denied)") {
			t.Errorf("the standard error is not said:\n%s", out)
		}
		g.never("cp ")
		// A status that was not recorded (the file cannot be written) is no clean look.
		h := newAhf(t)
		h.ctlSet("find-rcdir", "")
		out, code = h.pull(ahfAll)
		h.refused(out, code, refusal)
		if !strings.Contains(out, "no status of find was recorded") {
			t.Errorf("the missing status is not said:\n%s", out)
		}
		h.never("cp ")
		// What was found is kept: the file is named, and the incomplete look is said too.
		k := newAhf(t)
		ahfWrite(t, filepath.Join(k.root, "etc/"+ahfOwnedName+"-1"), "x\n", 0o644)
		k.ctlSet("find-rc", "1\n")
		out, code = k.pull(ahfAll)
		k.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
		if !strings.Contains(out, "/etc/"+ahfOwnedName+"-1") || !strings.Contains(out, "the look was incomplete too (the scan of the local filesystems: find ended with status 1)") {
			t.Errorf("the file is not named, or the incomplete look is not said:\n%s", out)
		}
		if list := string(ahfRead(t, filepath.Join(k.state, "owned.list"))); !strings.Contains(list, "/etc/"+ahfOwnedName+"-1") {
			t.Errorf("owned.list lacks the file:\n%s", list)
		}
		k.never("cp ")
		// A clean look is a recorded 0 and no standard error.
		m := newAhf(t)
		m.ctlSet("find-rc", "0\n")
		if out, code := m.pull(ahfAll); code != 0 {
			t.Errorf("a clean look: exit %d\n%s", code, out)
		}
		// The way out is no different: a signal during the fetch, then a look that is
		// incomplete says so (and the stray file is named when it is found too).
		n := newAhf(t)
		n.ctlSet("find-rc", "1\n")
		n.ctlSet("sftp-wait", "")
		cmd := n.command("")
		cmd.Args = append(cmd.Args, ahfID)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ahfWaitFile(t, filepath.Join(n.ctl, "sftp-started"))
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the helper did not end\n%s", buf.String())
		}
		n.ctlClear("sftp-wait")
		if !strings.Contains(buf.String(), refusal) || !strings.Contains(buf.String(), "find ended with status 1") {
			t.Errorf("a signal and a look that is not clean:\n%s", buf.String())
		}
	})

	t.Run("WritableFuseMountsAreScanned", func(t *testing.T) {
		const mounts = "/dev/a / ext4 rw,relatime 0 0\n" +
			"remote /mnt/net fuse.sshfs rw,nosuid 0 0\n" +
			"gvfs /srv fuse rw 0 0\n" +
			"remote /boot fuse.sshfs ro 0 0\n" +
			"fusectl /sys/fs/fuse/connections fusectl rw 0 0\n"
		set := func(f *ahfFix, data string) {
			ahfWrite(f.t, filepath.Join(f.root, "proc/self/mounts"), data, 0o644)
			if err := os.MkdirAll(filepath.Join(f.root, "srv"), 0o755); err != nil {
				f.t.Fatal(err)
			}
		}
		// Each writable FUSE mount (fuse and fuse.*) is a find of its own, after the
		// find of the local filesystems; a read-only one and fusectl are not looked at.
		f := newAhf(t)
		set(f, mounts)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		finds := f.called("find ")
		if len(finds) != 3 || !strings.HasPrefix(finds[0], "find ["+f.root+"/] [-xdev]") || !strings.HasPrefix(finds[1], "find ["+f.root+"/mnt/net] [-xdev]") || !strings.HasPrefix(finds[2], "find ["+f.root+"/srv] [-xdev]") {
			t.Errorf("finds: %v", finds)
		}
		// A file on one of them is found and named.
		for _, rel := range []string{"mnt/net/" + ahfOwnedName + "-1", "srv/" + ahfOwnedName + "-2"} {
			g := newAhf(t)
			set(g, mounts)
			ahfWrite(t, filepath.Join(g.root, rel), "x\n", 0o644)
			out, code := g.pull(ahfAll)
			g.refused(out, code, "a file of the fetch's dynamic user exists outside the fetch folder")
			if !strings.Contains(out, "/"+rel) {
				t.Errorf("%s: the file is not named:\n%s", rel, out)
			}
			g.never("cp ")
		}
		// A FUSE mount that cannot be looked at is named, and stops the run.
		h := newAhf(t)
		set(h, mounts)
		h.ctlSet("find-fail", "/mnt/net")
		out, code := h.pull(ahfAll)
		h.refused(out, code, "could not look for files of the fetch's dynamic user outside the fetch folder")
		for _, want := range []string{"the fuse.sshfs mount /mnt/net: find ended with status 1", "find wrote on its standard error (find: '/mnt/net': Permission denied)"} {
			if !strings.Contains(out, want) {
				t.Errorf("the mount is not named (%q):\n%s", want, out)
			}
		}
		h.never("cp ")
		// So is one whose mount point root cannot reach, and one with an odd name.
		for _, c := range []struct{ name, data, msg string }{
			{"not there", "/dev/a / ext4 rw 0 0\nremote /mnt/ghost fuse.sshfs rw 0 0\n", "the writable fuse.sshfs mount /mnt/ghost cannot be looked at"},
			{"odd name", "/dev/a / ext4 rw 0 0\nremote /mnt/a\\040b fuse.sshfs rw 0 0\n", "cannot be listed safely"},
		} {
			k := newAhf(t)
			set(k, c.data)
			out, code := k.pull(ahfAll)
			k.refused(out, code, "could not look for files of the fetch's dynamic user")
			if !strings.Contains(out, c.msg) {
				t.Errorf("%s: the mount is not named:\n%s", c.name, out)
			}
			k.never("cp ")
		}
		// A mount that cannot be looked at and nothing else to look at is still a stop.
		m := newAhf(t)
		set(m, "remote /mnt/ghost fuse.sshfs rw 0 0\n")
		out, code = m.pull(ahfAll)
		m.refused(out, code, "the writable fuse.sshfs mount /mnt/ghost cannot be looked at")
	})

	t.Run("FinalScanIsBounded", func(t *testing.T) {
		// A find that never ends: the second line gives up at its bound, and says so.
		f := newAhf(t)
		f.ctlSet("find-hang", "")
		start := time.Now()
		out, code := f.run(ahfAll, "--scan-timeout", "1", ahfID)
		f.refused(out, code, "could not look for files of the fetch's dynamic user")
		if !strings.Contains(out, "the scan did not end within 1 s") {
			t.Errorf("the bound is not said:\n%s", out)
		}
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("the run took %v", took)
		}
		f.never("cp ")
		// The same on the way out: a signal, then a scan that cannot be stopped by
		// another signal and ends at its bound.
		g := newAhf(t)
		g.ctlSet("find-hang", "")
		g.ctlSet("sftp-wait", "")
		cmd := g.command("", "--scan-timeout", "1", ahfID)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		ahfWaitFile(t, filepath.Join(g.ctl, "sftp-started"))
		_ = cmd.Process.Signal(syscall.SIGTERM)
		time.Sleep(300 * time.Millisecond)
		_ = cmd.Process.Signal(syscall.SIGINT) // it does not stop the scan
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the helper did not end\n%s", buf.String())
		}
		g.ctlClear("sftp-wait")
		if !strings.Contains(buf.String(), "the scan did not end within 1 s") || !strings.Contains(buf.String(), "Ctrl-C does not stop it") {
			t.Errorf("a signal and a scan that hangs:\n%s", buf.String())
		}
		if len(g.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", g.callLines())
		}
		// The bound is a test option here, and needs --root.
		cmd2 := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--scan-timeout", "1", ahfID)
		cmd2.Env = g.env()
		if out, err := cmd2.CombinedOutput(); err == nil || !strings.Contains(string(out), "needs --root") {
			t.Errorf("--scan-timeout without --root: %v\n%s", err, out)
		}
	})

	t.Run("ManifestValuesAreTheBuildersSet", func(t *testing.T) {
		f := newAhf(t)
		edit := func(old, new string) {
			f.replaceRelease(func(m map[string]string) {
				m["MANIFEST"] = strings.Replace(ahfManifest(ahfID, 17), old, new, 1)
			})
		}
		// A value the builder would not write is refused before anything is shown.
		for _, c := range []struct{ key, old, new string }{
			{"go_version", "go1.27.2", "go1.27.2 and more"},
			{"go_version", "go1.27.2", "go1.27.2;ls"},
			{"go_version", "go1.27.2", "go1.27.2,x"},
			{"go_version", "go1.27.2", strings.Repeat("g", 129)},
			{"built_on", "dev-linux-amd64", "dev linux"},
			{"built_on", "dev-linux-amd64", "host/linux"},
			{"built_on", "dev-linux-amd64", "a=b"},
			{"built_on", "dev-linux-amd64", strings.Repeat("b", 129)},
			{"package_snapshot", "static-2", "static 2"},
			{"package_snapshot", "static-2", "static-2#x"},
			{"package_snapshot", "static-2", strings.Repeat("s", 129)},
		} {
			edit(c.old, c.new)
			out, code := f.pull(ahfAll)
			f.refused(out, code, "MANIFEST: "+c.key+" is not 1 to 128 bytes of letters, digits and ._:+-")
			if strings.Contains(out, c.new) && len(c.new) < 40 {
				t.Errorf("%s: the value was shown:\n%s", c.key, out)
			}
		}
		// The whole set, and the longest value, go through; so does a plus.
		long := "go1.27.2+x:" + strings.Repeat("a", 117)
		if len(long) != 128 {
			t.Fatalf("the test value has %d bytes", len(long))
		}
		edit("go1.27.2", long)
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") || !strings.Contains(out, long) {
			t.Errorf("a 128-byte go_version: exit %d\n%s", code, out)
		}
		f.replaceRelease(func(m map[string]string) {
			m["MANIFEST"] = strings.NewReplacer("dev-linux-amd64", "Dev.linux:amd64+1-x", "static-2", "static+2").Replace(ahfManifest(ahfID, 17))
		})
		out, code = f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") || !strings.Contains(out, "package_snapshot: static+2") {
			t.Errorf("a plus in package_snapshot: exit %d\n%s", code, out)
		}
	})

	t.Run("RefusesNamesAndPathsOverTheSwitchsLimits", func(t *testing.T) {
		const fill = "a"
		f := newAhf(t)
		add := func(rel string) {
			f.replaceRelease(func(m map[string]string) { m[rel] = "x\n" })
		}
		// A name of 128 bytes is allowed, 129 is not.
		add("share/" + strings.Repeat(fill, 128))
		if out, code := f.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
			t.Errorf("a name of 128 bytes: exit %d\n%s", code, out)
		}
		add("share/" + strings.Repeat(fill, 129))
		out, code := f.pull(ahfAll)
		f.refused(out, code, "a name of more than 128 bytes")
		if len(out) > 4096 {
			t.Errorf("the output is %d bytes: the long name is shown whole", len(out))
		}
		// A folder name too, and the check is on every name below the top.
		add("share/" + strings.Repeat(fill, 129) + "/f")
		out, code = f.pull(ahfAll)
		f.refused(out, code, "a name of more than 128 bytes")
		// A path of 512 bytes is allowed, 513 is not.
		long := func(total int) string {
			dir := strings.Repeat(fill, 100)
			head := "share/" + dir + "/" + dir + "/" + dir + "/" + dir + "/"
			return head + strings.Repeat("b", total-len(head))
		}
		add(long(512))
		if out, code := f.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
			t.Errorf("a path of 512 bytes: exit %d\n%s", code, out)
		}
		add(long(513))
		out, code = f.pull(ahfAll)
		f.refused(out, code, "a path of more than 512 bytes")
		// Folders: 16 parts are allowed, a folder of 17 is not.
		deep := func(folders int) string {
			parts := []string{"share"}
			for i := 1; i < folders; i++ {
				parts = append(parts, "d")
			}
			return strings.Join(parts, "/") + "/f"
		}
		add(deep(16))
		if out, code := f.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
			t.Errorf("16 folders deep: exit %d\n%s", code, out)
		}
		add(deep(17))
		out, code = f.pull(ahfAll)
		f.refused(out, code, "a folder more than 16 deep")
		// The names and the lengths are checked before anything else of the release is
		// said: a link that sits beside a long name is not named, and the long name is cut.
		add("share/" + strings.Repeat(fill, 129))
		if err := os.Symlink("x", filepath.Join(f.export, ahfID, "share/zlink")); err != nil {
			t.Fatal(err)
		}
		out, code = f.pull(ahfAll)
		f.refused(out, code, "a name of more than 128 bytes")
		if strings.Contains(out, "zlink") || strings.Contains(out, strings.Repeat(fill, 81)) || !strings.Contains(out, "share/"+strings.Repeat(fill, 74)+"...") {
			t.Errorf("a path is named before the names are checked, or is not cut:\n%s", out)
		}
		// A name outside the set, and long: cut, with its control bytes made visible.
		add("share/" + strings.Repeat("b", 100) + "\x1b[2J" + strings.Repeat("b", 100))
		out, code = f.pull(ahfAll)
		f.refused(out, code, "a name with a character outside A-Za-z0-9._@+- in the release: share/"+strings.Repeat("b", 74)+"...")
		// A link whose path is long, a file that is not listed and a file that was added:
		// each is printed cut to 80 bytes, with three dots.
		deepDir := "share/" + strings.Repeat("a", 100) + "/" + strings.Repeat("c", 100)
		add(deepDir + "/f")
		if err := os.Symlink("x", filepath.Join(f.export, ahfID, deepDir, "l")); err != nil {
			t.Fatal(err)
		}
		out, code = f.pull(ahfAll)
		f.refused(out, code, "link or special file in the release: share/"+strings.Repeat("a", 74)+"...")
		if strings.Contains(out, "cccc") {
			t.Errorf("the link's path is printed whole:\n%s", out)
		}
		add("share/" + strings.Repeat("d", 100))
		ahfWrite(t, filepath.Join(f.export, ahfID, "share/"+strings.Repeat("e", 100)), "x\n", 0o644)
		out, code = f.pull(ahfAll)
		f.refused(out, code, "file not listed: share/"+strings.Repeat("e", 74)+"...")
		add("share/" + strings.Repeat("d", 100))
		out, code = f.pull("no\n")
		if code != 1 || !strings.Contains(out, "  added share/"+strings.Repeat("d", 74)+"...\n") || strings.Contains(out, strings.Repeat("d", 75)) {
			t.Errorf("an added file with a long name: exit %d\n%s", code, out)
		}
		// The same checks run on a folder that was brought by hand.
		dir := filepath.Join(f.base, "usb", ahfID)
		ahfRelease(t, dir, 17, func(m map[string]string) { m["share/"+strings.Repeat(fill, 129)] = "x\n" })
		out, code = f.run(ahfAll, "--local", dir, ahfID)
		f.refused(out, code, "a name of more than 128 bytes")
	})

	t.Run("TreeDigestCoversModesAndFolders", func(t *testing.T) {
		digests := func(out string) (sums, tree string) {
			t.Helper()
			ms := regexp.MustCompile(`(?m)^SHA256SUMS sha256: ([0-9a-f]{64})$`).FindAllStringSubmatch(out, -1)
			mt := regexp.MustCompile(`(?m)^tree sha256:\s+([0-9a-f]{64})`).FindAllStringSubmatch(out, -1)
			// Both are shown with the release and repeated just above the prompt.
			if len(ms) < 1 || len(mt) != 2 || mt[0][1] != mt[1][1] {
				t.Fatalf("the digests are not shown (twice for the tree digest, which the prompt repeats):\n%s", out)
			}
			return ms[0][1], mt[0][1]
		}
		// The command the helper prints, run in the folder of a build, gives the
		// digest the helper shows for it.
		own := func(out, dir string) string {
			t.Helper()
			m := regexp.MustCompile(`(?m)^  (\(cd RELEASE-FOLDER .*\))$`).FindStringSubmatch(out)
			if m == nil || m[1] != ahfTreeCmd {
				t.Fatalf("the command for a second builder is not printed as pinned (%v):\n%s", m, out)
			}
			got, err := exec.Command("/bin/sh", "-c", strings.Replace(m[1], "RELEASE-FOLDER", dir, 1)).Output()
			if err != nil {
				t.Fatal(err)
			}
			return strings.TrimSpace(string(got))
		}
		f := newAhf(t)
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		sums0, tree0 := digests(out)
		if got := own(out, filepath.Join(f.export, ahfID)); got != tree0 {
			t.Errorf("the second builder's command gives %s, the helper shows %s", got, tree0)
		}
		if !strings.Contains(out, "a second builder must match both digests") {
			t.Errorf("it is not said that both digests are to match:\n%s", out)
		}
		// The same release again: the same digests.
		out, _ = f.pull("no\n")
		if sums1, tree1 := digests(out); sums1 != sums0 || tree1 != tree0 {
			t.Errorf("the digests of the same release differ: %s %s / %s %s", sums0, tree0, sums1, tree1)
		}
		// An executable bit changes no sum of SHA256SUMS: the tree digest changes.
		if err := os.Chmod(filepath.Join(f.export, ahfID, "share/health.cmd"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, _ = f.pull("no\n")
		sums2, tree2 := digests(out)
		if sums2 != sums0 || tree2 == tree0 {
			t.Errorf("an executable bit: the SHA256SUMS digest %s -> %s, the tree digest %s -> %s", sums0, sums2, tree0, tree2)
		}
		if got := own(out, filepath.Join(f.export, ahfID)); got != tree2 {
			t.Errorf("the second builder's command gives %s, the helper shows %s", got, tree2)
		}
		// An added empty folder is in no sum either.
		g := newAhf(t)
		if err := os.MkdirAll(filepath.Join(g.export, ahfID, "share/empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, _ = g.pull("no\n")
		sums3, tree3 := digests(out)
		if sums3 != sums0 || tree3 == tree0 {
			t.Errorf("an empty folder: the SHA256SUMS digest %s -> %s, the tree digest %s -> %s", sums0, sums3, tree0, tree3)
		}
		if got := own(out, filepath.Join(g.export, ahfID)); got != tree3 {
			t.Errorf("the second builder's command gives %s, the helper shows %s", got, tree3)
		}
		// A changed file is what SHA256SUMS covers: its digest changes, and the tree
		// digest (kinds, executable bits and paths) does not.
		h := newAhf(t)
		h.replaceRelease(func(m map[string]string) { m["share/health.cmd"] = "false\n" })
		out, _ = h.pull("no\n")
		if sums4, tree4 := digests(out); sums4 == sums0 || tree4 != tree0 {
			t.Errorf("a changed file: %s %s -> %s %s", sums0, tree0, sums4, tree4)
		}
		// The signature of a stage that is kept after it was signed is no part of the
		// tree digest, so a resumed stage shows the digest it had.
		k := newAhf(t)
		k.ctlSet("dry-fail", "")
		out, code = k.pull(ahfAll)
		if code != 1 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		sums5, tree5 := digests(out)
		k.ctlClear("dry-fail")
		out, code = k.run("no\n", "--resume", ahfID)
		if code != 0 && code != 1 {
			t.Fatalf("resume: exit %d\n%s", code, out)
		}
		if sums6, tree6 := func() (string, string) {
			ms := regexp.MustCompile(`(?m)^SHA256SUMS sha256: ([0-9a-f]{64})$`).FindStringSubmatch(out)
			mt := regexp.MustCompile(`(?m)^tree sha256:\s+([0-9a-f]{64})`).FindStringSubmatch(out)
			if ms == nil || mt == nil {
				t.Fatalf("the resumed stage does not show its digests:\n%s", out)
			}
			return ms[1], mt[1]
		}(); sums6 != sums5 || tree6 != tree5 {
			t.Errorf("a resumed stage shows %s %s, not %s %s", sums6, tree6, sums5, tree5)
		}
		// A listing that fails is no digest: nothing is shown or signed.
		for _, pat := range []string{"printf d %P", "printf x %P", "printf f %P"} {
			n := newAhf(t)
			n.ctlSet("find-any-fail", pat)
			out, code := n.pull(ahfAll)
			n.refused(out, code, "cannot list the stage for its tree digest")
			if strings.Contains(out, "tree sha256:") {
				t.Errorf("%s: a tree digest is shown:\n%s", pat, out)
			}
		}
	})

	t.Run("IncompleteComparisonStopsBeforeSigning", func(t *testing.T) {
		// A release that has something to say in every part of the comparison: a
		// changed MANIFEST key, a file that differs (a diff), a file made executable,
		// an added folder.
		prep := func(f *ahfFix) {
			f.replaceRelease(func(m map[string]string) {
				m["MANIFEST"] = strings.Replace(ahfManifest(ahfID, 17), "static-2", "static-3", 1)
				m["share/health.cmd"] = "true\nfalse\n"
			})
			if err := os.Chmod(filepath.Join(f.export, ahfID, "share/reload.list"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(f.export, ahfID, "share/empty"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// The release itself is shown, with all of it.
		f := newAhf(t)
		prep(f)
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		for _, want := range []string{"MANIFEST package_snapshot: static-2 -> static-3", "+false", "mode changed share/reload.list: not executable -> executable", "added folder share/empty", "4 unexpected changes"} {
			if !strings.Contains(out, want) {
				t.Fatalf("the release does not show %q:\n%s", want, out)
			}
		}
		// Each producer of a file of the comparison that fails, and the write of one,
		// is an incomplete comparison: the run stops before the digests and the
		// prompt, nothing is signed, and the message says what failed.
		for _, c := range []struct{ tool, pat, msg string }{
			{"sort", "mf.old.raw", "the live MANIFEST could not be listed"},
			{"sort", "mf.new.raw", "MANIFEST could not be listed"},
			{"sed", "mf.old", "the two MANIFESTs could not be put together"},
			{"sort", "mf.tagged", "the two MANIFESTs could not be merged"},
			{"find", "%P\\texe", "the executable bits of the live release could not be listed"},
			{"sort", "live.modes.raw", "the executable bits of the live release could not be listed"},
			{"sort", "new.modes.raw", "the executable bits of the stage could not be listed"},
			{"sed", "live.modes", "the executable bits could not be put together"},
			{"sort", "modes.tagged", "the executable bits could not be merged"},
			{"find", "-type d -printf %P", "the folders of the live release could not be listed"},
			{"sort", "live.dirs.raw", "the folders of the live release could not be sorted"},
			{"sort", "new.dirs.raw", "the folders of the stage could not be sorted"},
			{"comm", "live.dirs", "the removed folders could not be compared"},
			{"sort", "current/SHA256SUMS", "the sums of the live release could not be sorted"},
			{"comm", "/live ", "the sums could not be compared"},
			{"cut", "changed.lines", "the changed paths could not be cut"},
			{"sort", "changed.cut", "the changed paths could not be sorted"},
			{"cut", "/live", "the paths of the live release could not be cut"},
			{"sort", "live.cut", "the paths of the live release could not be sorted"},
			{"cut", "/new", "the paths of the stage could not be cut"},
			{"sort", "new.cut", "the paths of the stage could not be sorted"},
			{"sed", "/changed", "the paths could not be put together"},
			{"sort", "kinds.tagged", "the paths could not be merged"},
			{"diff", "live/share/health.cmd", "the difference of share/health.cmd could not be made"},
		} {
			g := newAhf(t)
			prep(g)
			if c.tool == "find" {
				g.ctlSet("find-any-fail", c.pat)
			} else {
				g.ctlSet("fail-"+c.tool, c.pat)
			}
			out, code := g.pull(ahfAll)
			g.refused(out, code, "the comparison with the live release is incomplete ("+c.msg+")")
			for _, not := range []string{"SHA256SUMS sha256:", "tree sha256:", "unexpected change", "type the release ID"} {
				if strings.Contains(out, not) {
					t.Errorf("%s %q: a summary or a prompt follows an incomplete comparison (%q):\n%s", c.tool, c.pat, not, out)
				}
			}
			if len(g.called("umount ")) != 1 {
				t.Errorf("%s %q: the tmpfs was not unmounted", c.tool, c.pat)
			}
		}
		// A list that cannot be written: the file is a folder.
		h := newAhf(t)
		prep(h)
		h.ctlSet("find-mkdir-unexpected", "")
		out, code = h.pull(ahfAll)
		h.refused(out, code, "the comparison with the live release is incomplete (the list of unexpected changes could not be written)")
		if strings.Contains(out, "type the release ID") {
			t.Errorf("a prompt follows an incomplete comparison:\n%s", out)
		}
		// The same stop for a stage that is resumed.
		k := newAhf(t)
		prep(k)
		k.ctlSet("dry-fail", "")
		if out, code := k.pull(ahfAll); code != 1 || !strings.Contains(out, "the dry run failed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		k.ctlClear("dry-fail")
		k.ctlSet("fail-sort", "mf.tagged")
		out, code = k.run("", "--resume", ahfID)
		k.never("ah-switch [--from")
		if code != 1 || !strings.Contains(out, "the comparison with the live release is incomplete (the two MANIFESTs could not be merged)") || strings.Contains(out, "type the release ID") {
			t.Errorf("resume: exit %d\n%s", code, out)
		}
	})

	t.Run("ComparisonOfABigReleaseIsOnePass", func(t *testing.T) {
		// 1500 MANIFEST keys that all differ, 1500 files that all lose their execute
		// bit and 600 added files: every one is listed once, and the run does not
		// take a scan of a table for each of them.
		const n = 1500
		f := newAhf(t)
		var live, fresh strings.Builder
		live.WriteString(ahfManifest(ahfLiveID, 16))
		fresh.WriteString(ahfManifest(ahfID, 17))
		for i := 0; i < n; i++ {
			fmt.Fprintf(&live, "key%04d: old%d\n", i, i)
			fmt.Fprintf(&fresh, "key%04d: new%d\n", i, i)
		}
		ahfWrite(t, filepath.Join(f.live, "MANIFEST"), live.String(), 0o644)
		for i := 0; i < n; i++ {
			ahfWrite(t, filepath.Join(f.live, fmt.Sprintf("share/m%04d", i)), "x\n", 0o555)
		}
		ahfSums(t, f.live)
		ahfSeal(t, f.live)
		f.replaceRelease(func(m map[string]string) {
			m["MANIFEST"] = fresh.String()
			for i := 0; i < n; i++ {
				m[fmt.Sprintf("share/m%04d", i)] = "x\n"
			}
			for i := 0; i < 600; i++ {
				m[fmt.Sprintf("share/a%04d", i)] = "a\n"
			}
		})
		start := time.Now()
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("exit %d\n%.2000s", code, out)
		}
		if took := time.Since(start); took > 90*time.Second {
			t.Errorf("the run took %v", took)
		}
		for want, count := range map[string]int{"\n  MANIFEST key": n, "\n  mode changed share/m": n, "\n  added share/a": 600} {
			if got := strings.Count(out, want); got != count {
				t.Errorf("%q is listed %d times, want %d", want, got, count)
			}
		}
		if !strings.Contains(out, fmt.Sprintf("%d unexpected changes", 2*n+600)) {
			t.Errorf("the count is not %d:\n%s", 2*n+600, out[len(out)-600:])
		}
		// A few of them, each with its own old and new value and mode.
		for _, want := range []string{"MANIFEST key0000: old0 -> new0", "MANIFEST key1499: old1499 -> new1499", "mode changed share/m0000: executable -> not executable", "added share/a0599"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q", want)
			}
		}
	})

	t.Run("ModeOnlyChangeIsUnexpected", func(t *testing.T) {
		f := newAhf(t)
		f.replaceRelease(nil)
		// The bytes are the same, so the sums are: only whether it can run differs.
		if err := os.Chmod(filepath.Join(f.export, ahfID, "share/health.cmd"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, code := f.pull("no\n")
		if code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		_, unexpected, ok := strings.Cut(out, " unexpected:\n")
		if !ok || !strings.Contains(unexpected, "  mode changed share/health.cmd: not executable -> executable") || !strings.Contains(out, "1 unexpected changes") {
			t.Errorf("a share/ file made executable:\n%s", out)
		}
		if strings.Contains(unexpected, "  changed share/health.cmd") {
			t.Errorf("a file with the same bytes is listed as changed:\n%s", unexpected)
		}
		// A program that can no longer run, and a file whose bytes and mode both changed.
		g := newAhf(t)
		g.replaceRelease(func(m map[string]string) { m["share/health.cmd"] = "true\nfalse\n" })
		for rel, mode := range map[string]os.FileMode{"bin/ah-switch": 0o644, "share/health.cmd": 0o700} {
			if err := os.Chmod(filepath.Join(g.export, ahfID, rel), mode); err != nil {
				t.Fatal(err)
			}
		}
		out, _ = g.pull("no\n")
		for _, want := range []string{"  mode changed bin/ah-switch: executable -> not executable", "  mode changed share/health.cmd: not executable -> executable", "  changed share/health.cmd", "+false", "3 unexpected changes"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		// The switch seals what it imports to 0444 and 0555: the live release has
		// those modes and the new one 0644 and 0755, and that is no change. Neither
		// is any other difference in the write, read or sticky bits.
		h := newAhf(t)
		h.replaceRelease(nil)
		for rel, mode := range map[string]os.FileMode{"share/health.cmd": 0o664, "share/reload.list": 0o600, "bin/ah-switch": 0o775} {
			if err := os.Chmod(filepath.Join(h.export, ahfID, rel), mode); err != nil {
				t.Fatal(err)
			}
		}
		if info, err := os.Stat(filepath.Join(h.live, "share/health.cmd")); err != nil || info.Mode().Perm() != 0o444 {
			t.Fatalf("the live release is not sealed: %v %v", info, err)
		}
		if info, err := os.Stat(filepath.Join(h.live, "bin/ah-switch")); err != nil || info.Mode().Perm() != 0o555 {
			t.Fatalf("the live release's program is not sealed: %v %v", info, err)
		}
		out, _ = h.pull("no\n")
		if strings.Contains(out, "mode changed") || !strings.Contains(out, "no unexpected change") {
			t.Errorf("a difference in the write bits is a change:\n%s", out)
		}
		// The default release, sealed live and unsealed new, has no unexpected change.
		k := newAhf(t)
		out, _ = k.pull("no\n")
		if strings.Contains(out, "mode changed") || !strings.Contains(out, "no unexpected change") {
			t.Errorf("the default release:\n%s", out)
		}
	})

	t.Run("FetchCannotHangOnHeldPipe", func(t *testing.T) {
		killPid := func(path string) {
			if data, err := os.ReadFile(path); err == nil {
				if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		}
		runLimited := func(f *ahfFix, limit time.Duration, args ...string) (string, int) {
			t.Helper()
			var out bytes.Buffer
			cmd := f.command(ahfAll, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if exit, ok := err.(*exec.ExitError); ok {
					return out.String(), exit.ExitCode()
				}
				return out.String(), 0
			case <-time.After(limit):
				_ = cmd.Process.Kill()
				t.Fatalf("the helper did not end within %v\n%s", limit, out.String())
			}
			return "", -1
		}
		// A child of the fetch that keeps the log pipe open after the client has ended.
		f := newAhf(t)
		f.ctlSet("sftp-hold", "")
		t.Cleanup(func() { killPid(filepath.Join(f.ctl, "holder.pid")) })
		start := time.Now()
		out, code := runLimited(f, 40*time.Second, ahfID)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("the run took %v", took)
		}
		if iSftp, iStop := f.index("sftp ", 0), f.index("systemctl [stop] [ah-fetch-", 0); iStop < iSftp {
			t.Errorf("the unit was not stopped after the fetch: %v", f.callLines())
		}
		// The stub did hold the pipe, and the helper did not wait for it.
		if _, err := os.Stat(filepath.Join(f.ctl, "holder.pid")); err != nil {
			t.Errorf("the stub did not hold the pipe: %v", err)
		}
		// The holder is ended by the stop of the unit that the helper makes
		// when it has read the fetch's status: the systemctl stub is the only thing
		// in the test that ends it, and it says when. Without that stop the
		// helper waits out the three seconds it gives the pipe, and the holder
		// is ended later by the stop of the check that follows.
		holder := strings.TrimSpace(string(ahfRead(t, filepath.Join(f.ctl, "holder.pid"))))
		if got, err := os.ReadFile(filepath.Join(f.ctl, "stop-killed")); err != nil || strings.TrimSpace(string(got)) != holder {
			t.Errorf("the stop did not end the holder %s: %q %v", holder, got, err)
		}
		stamp := func(name string) int64 {
			n, err := strconv.ParseInt(strings.TrimSpace(string(ahfRead(t, filepath.Join(f.ctl, name)))), 10, 64)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return n
		}
		if gap := time.Duration(stamp("stop-at") - stamp("sftp-done")); gap < 0 || gap > 2*time.Second {
			t.Errorf("the holder was ended %v after the fetch: the stop that ends it did not come at once", gap)
		}

		// A fetch that does not end at its timeout is killed, and the helper stops with a reason.
		g := newAhf(t)
		g.ctlSet("run-hang", "")
		t.Cleanup(func() { killPid(filepath.Join(g.ctl, "hang.pid")) })
		start = time.Now()
		out, code = runLimited(g, 40*time.Second, "--fetch-timeout", "1", ahfID)
		g.refused(out, code, "the fetch did not end within 3 s")
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("the run took %v", took)
		}
		if got := g.called("systemctl [stop] [ah-fetch-"); len(got) == 0 {
			t.Errorf("the unit was not stopped: %v", g.callLines())
		}
		if len(g.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", g.callLines())
		}
		g.never("cp ")

		// A fetch that ends at its timeout says so.
		h := newAhf(t)
		h.ctlSet("sftp-wait", "")
		out, code = runLimited(h, 40*time.Second, "--fetch-timeout", "1", ahfID)
		h.refused(out, code, "fetch took longer than 1 s")
		// systemd-run says what it says of a unit that its run-time limit ended (the
		// stub says 1 here, not the 124 of timeout): a fetch that used up its time
		// is a timeout all the same.
		h2 := newAhf(t)
		h2.ctlSet("sftp-wait", "")
		h2.ctlSet("timeout-rc", "1")
		out, code = runLimited(h2, 40*time.Second, "--fetch-timeout", "1", ahfID)
		h2.refused(out, code, "fetch took longer than 1 s")
		// Whatever code it ends with, the time used up is the verdict.
		for _, rc := range []string{"137", "143"} {
			h3 := newAhf(t)
			h3.ctlSet("sftp-wait", "")
			h3.ctlSet("timeout-rc", rc)
			out, code = runLimited(h3, 40*time.Second, "--fetch-timeout", "1", ahfID)
			h3.refused(out, code, "fetch took longer than 1 s")
		}

		// The timeout is a test option: it needs --root.
		cmd := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--fetch-timeout", "1", ahfID)
		cmd.Env = h.env()
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "needs --root") {
			t.Errorf("--fetch-timeout without --root: %v\n%s", err, out)
		}
	})

	t.Run("RefusesOldSystemd", func(t *testing.T) {
		// A pull needs the properties of systemd 256 or newer (PrivateTmp=disconnected);
		// an older one, or one that does not say, is refused with the reason, before
		// anything is mounted or started.
		for _, v := range []string{"219", "247", "248", "253", "255", "99", "not-a-number"} {
			f := newAhf(t)
			f.ctlSet("systemd-version", v+"\n")
			out, code := f.pull(ahfAll)
			want := "systemd " + v + " is older than 256"
			if v == "not-a-number" {
				want = "cannot tell the version of systemd"
			}
			if code != 2 || !strings.Contains(out, want) || (v != "not-a-number" && !strings.Contains(out, "PrivateTmp=disconnected 256")) {
				t.Errorf("systemd %s: exit %d\n%s", v, code, out)
			}
			f.never("mount ", "systemd-run ", "setsid ", "sftp ", "cp ", "ssh-keygen", "ah-switch")
			f.noStage()
		}
		// 256 and newer go on, also with a suffix of a release candidate.
		for _, v := range []string{"256", "256~rc3", "257", "262", "1000"} {
			f := newAhf(t)
			f.ctlSet("systemd-version", v+"\n")
			if out, code := f.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
				t.Errorf("systemd %s: exit %d\n%s", v, code, out)
			}
		}
		// A folder the owner brought himself needs no systemd.
		g := newAhf(t)
		g.ctlSet("systemd-version", "100\n")
		d := ahfRelease(t, filepath.Join(g.base, "usb", ahfID), 17, nil)
		if out, code := g.run(ahfAll, "--local", d, ahfID); code != 0 {
			t.Errorf("--local: exit %d\n%s", code, out)
		}
		g.never("systemctl ", "systemd-run ")
	})

	t.Run("SandboxProbeStopsRunBeforeSftp", func(t *testing.T) {
		// The probe is the unit's own last ExecStartPre= with no +: it reads the unit's
		// /proc/self/status, looks for PID 1 and /proc/sys, asks the name service for the
		// unit's user, reads the limits of the unit's cgroup and tries a connect to an
		// address outside the allow rule. In the test mode the stub of systemd-run runs
		// the steps in order, so a probe that fails ends the unit before the client starts.
		f := newAhf(t)
		if out, code := f.pull(ahfAll); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		run := f.called("systemd-run ")[0]
		unit := regexp.MustCompile(`\[--unit=(ah-fetch-[A-Za-z0-9]{8})\]`).FindStringSubmatch(run)[1]
		probe := "[-p] [ExecStartPre=" + f.root + `/usr/bin/sh -c "` + ahfProbe(f.root, ahfHost, unit) + `"]`
		if strings.Count(run, probe) != 1 || strings.Index(run, probe) < strings.Index(run, "[ExecStartPre=+") {
			t.Errorf("the probe is not the last step of the unit's own, once, with no +:\n%s", run)
		}
		// The marker comes right after the probe, privileged, in the work folder.
		marker := "[-p] [ExecStartPre=+" + f.root + `/usr/bin/sh -c "echo ok >` + f.state + "/work." + strings.TrimPrefix(unit, "ah-fetch-") + `/probe.ok"]`
		if strings.Count(run, marker) != 1 || strings.Index(run, marker) < strings.Index(run, probe) {
			t.Errorf("the marker of the probe is not once, privileged, after the probe:\n%s", run)
		}
		conn := f.called("probe-connect ")
		if len(conn) != 2 || !strings.Contains(conn[0], " -P 9 127.0.0.1]") || !strings.Contains(conn[1], " -P 9 [::1]]") {
			t.Errorf("the probe's connects (IPv4, then IPv6): %v", conn)
		}
		if iProbe, iFetch := f.index("probe-connect ", 0), f.index("sftp ", 0); !(0 <= iProbe && iProbe < iFetch) {
			t.Errorf("the connect of the probe (%d) does not come before the fetch (%d)", iProbe, iFetch)
		}
		// An AI host that is itself 127.0.0.1 gets another address to try, outside its own rule.
		l := newAhf(t)
		ahfWrite(t, l.root+"/etc/authority-host/fetch.conf", "AI_HOST=127.0.0.1\n", 0o600)
		if out, code := l.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
			t.Fatalf("AI_HOST=127.0.0.1: exit %d\n%s", code, out)
		}
		if got := l.called("probe-connect "); len(got) != 2 || !strings.Contains(got[0], " -P 9 127.0.0.2]") || !strings.Contains(got[1], " -P 9 [::1]]") {
			t.Errorf("the probe's addresses when the AI host is 127.0.0.1: %v", got)
		}
		// A connect that is dropped (EPERM from the rule, or no answer: 'timed out')
		// is the rule at work.
		for _, how := range []string{"", "timeout"} {
			for _, file := range []string{"probe-connect", "probe-connect-v6"} {
				g := newAhf(t)
				g.ctlSet(file, how)
				if out, code := g.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
					t.Errorf("%s %q: exit %d\n%s", file, how, code, out)
				}
			}
		}
		// Each way the sandbox can be less than asked stops the run before sftp.
		type breakage struct {
			name    string
			prep    func(g *ahfFix)
			msg     string // the probe's own line, after 'ah-fetch probe: '
			connect bool   // the probe got as far as its connect
		}
		status := func(from, to string) func(g *ahfFix) {
			return func(g *ahfFix) {
				if !strings.Contains(ahfStatus, from) {
					t.Fatalf("no %q in the status", from)
				}
				ahfWrite(t, g.root+"/proc/self/status", strings.Replace(ahfStatus, from, to, 1), 0o644)
			}
		}
		connect := func(how string) func(g *ahfFix) {
			return func(g *ahfFix) { g.ctlSet("probe-connect", how) }
		}
		connect6 := func(how string) func(g *ahfFix) {
			return func(g *ahfFix) { g.ctlSet("probe-connect-v6", how) }
		}
		cgroup := func(file, data string) func(g *ahfFix) {
			return func(g *ahfFix) { g.ctlSet(file, data) }
		}
		noConnect := ahfMsgConnect("127.0.0.1")
		for _, b := range []breakage{
			{"no seccomp", status("Seccomp:\t2", "Seccomp:\t0"), ahfMsgSeccomp, false},
			{"strict seccomp", status("Seccomp:\t2", "Seccomp:\t1"), ahfMsgSeccomp, false},
			{"no seccomp line", status("Seccomp:\t2\n", ""), ahfMsgSeccomp, false},
			{"seccomp 20", status("Seccomp:\t2", "Seccomp:\t20"), ahfMsgSeccomp, false},
			{"new privileges", status("NoNewPrivs:\t1", "NoNewPrivs:\t0"), ahfMsgNoNew, false},
			{"bounding set", status("CapBnd:\t0000000000000000", "CapBnd:\t000001ffffffffff"), ahfMsgCapBnd, false},
			{"low bit of the bounding set", status("CapBnd:\t0000000000000000", "CapBnd:\t0000000000000001"), ahfMsgCapBnd, false},
			{"effective capability", status("CapEff:\t0000000000000000", "CapEff:\t0000000000000400"), ahfMsgCapEff, false},
			// ProtectProc=invisible and ProcSubset=pid do nothing without hidepid and
			// subset= per mount: PID 1 and /proc/sys are then in sight.
			{"PID 1 is visible", func(g *ahfFix) { _ = os.MkdirAll(g.root+"/proc/1", 0o755) }, ahfMsgPID1, false},
			{"/proc/sys is visible", func(g *ahfFix) { _ = os.MkdirAll(g.root+"/proc/sys", 0o755) }, ahfMsgProcSys, false},
			// The name service cannot name the dynamic user (nss-systemd does not find it
			// with /run hidden): its own line, not the address rule's.
			{"user not known", func(g *ahfFix) { g.ctlSet("idun-fail", "") }, ahfMsgIDUn, false},
			// MemoryMax and TasksMax do nothing when the controllers are not on.
			{"memory limit is max", cgroup("cg-memory", "max\n"), ahfMsgMemory, false},
			{"memory limit is another", cgroup("cg-memory", "1073741825\n"), ahfMsgMemory, false},
			{"memory limit is half", cgroup("cg-memory", "536870912\n"), ahfMsgMemory, false},
			{"task limit is max", cgroup("cg-pids", "max\n"), ahfMsgPids, false},
			{"task limit is another", cgroup("cg-pids", "320\n"), ahfMsgPids, false},
			{"no cgroup files", cgroup("cg-none", ""), ahfMsgMemory, false},
			{"connect refused", connect("refused"), noConnect, true},
			{"connect works", connect("open"), noConnect, true},
			{"connect says nothing", connect("silent"), noConnect, true},
			// 'timed out' is also what a connect that worked says to a listener that
			// stays silent (port 9 is the discard service): the whole line is the match.
			{"timed out during the banner exchange", connect("banner"), noConnect, true},
			{"line with a suffix", connect("suffix"), noConnect, true},
			{"line with a prefix", connect("prefix"), noConnect, true},
			// The same over IPv6: a rule that holds for IPv4 only is not the rule.
			{"IPv6 connect refused", connect6("refused"), ahfMsgConnect6, true},
			{"IPv6 connect works", connect6("open"), ahfMsgConnect6, true},
			{"IPv6 connect says nothing", connect6("silent"), ahfMsgConnect6, true},
			{"IPv6 timed out during the banner exchange", connect6("banner"), ahfMsgConnect6, true},
			{"IPv6 line with a suffix", connect6("suffix"), ahfMsgConnect6, true},
			{"IPv6 line with a prefix", connect6("prefix"), ahfMsgConnect6, true},
		} {
			g := newAhf(t)
			b.prep(g)
			out, code := g.pull(ahfAll)
			g.refused(out, code, "the unit's own check of its sandbox failed")
			if !strings.Contains(out, "| ah-fetch probe: "+b.msg+"\n") {
				t.Errorf("%s: the probe's line is not shown after '| ':\n%s", b.name, out)
			}
			// It is the probe's, not the AI host's: no marker, so no word of imitation.
			if strings.Contains(out, "imitates") {
				t.Errorf("%s: a failed probe is called an imitation:\n%s", b.name, out)
			}
			// The client never started, nothing was copied, and the tmpfs went.
			g.never("sftp ", "batch ", "cp ", "chown [-R]")
			if !b.connect {
				g.never("probe-connect ")
			} else if want := map[bool]int{false: 1, true: 2}[strings.HasPrefix(b.name, "IPv6")]; len(g.called("probe-connect ")) != want {
				t.Errorf("%s: the probe's connects were not made (want %d): %v", b.name, want, g.callLines())
			}
			if len(g.called("umount ")) != 1 {
				t.Errorf("%s: the tmpfs was not unmounted: %v", b.name, g.callLines())
			}
			// The privileged steps ran before it, so the files of the unit are still looked for.
			if len(g.called("find [")) != 1 {
				t.Errorf("%s: the second line did not look: %v", b.name, g.callLines())
			}
			if strings.Contains(out, "the fetch failed (systemd-run exit") {
				t.Errorf("%s: it is reported as a plain failed fetch:\n%s", b.name, out)
			}
		}
	})

	t.Run("ProbeMarkerSaysWhoseLineItIs", func(t *testing.T) {
		// The probe's lines share the log with what the client prints, and the AI host
		// decides what that is. Only a unit that passed its probe leaves the marker (a
		// privileged step writes it in the helper's root-only work folder), so a probe
		// failure is reported only when the marker is absent.
		const forged = "ah-fetch probe: the unit has no seccomp filter (Seccomp is not 2)"
		for name, msg := range map[string]string{
			"alone":                   forged + "\n",
			"in a sentence":           "remote: see " + forged + " in the log\n",
			"with the other messages": "No such file or directory\nNo space left on device\n" + forged + "\n",
		} {
			f := newAhf(t)
			f.ctlSet("sftp-rc", "255")
			f.ctlSet("sftp-msg", msg)
			out, code := f.pull(ahfAll)
			f.refused(out, code, "imitates the unit's own check of its sandbox")
			for _, want := range []string{"treat the AI host as hostile", "its marker is there"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: %q is not said:\n%s", name, want, out)
				}
			}
			for _, not := range []string{"check of its sandbox failed", "not in the AI host's export folder", "its tmpfs is full", "do not run the fetch until it is"} {
				if strings.Contains(out, not) {
					t.Errorf("%s: it says %q:\n%s", name, not, out)
				}
			}
			// The client ran, so the second line looked and the tmpfs went.
			if len(f.called("sftp ")) != 1 || len(f.called("find [")) != 1 || len(f.called("umount ")) != 1 {
				t.Errorf("%s: the client or the clean-up did not run as it should: %v", name, f.callLines())
			}
			f.never("cp ")
		}
		// The genuine line, from a unit that failed its probe, has no marker.
		g := newAhf(t)
		ahfWrite(t, g.root+"/proc/self/status", strings.Replace(ahfStatus, "Seccomp:\t2", "Seccomp:\t0", 1), 0o644)
		out, code := g.pull(ahfAll)
		g.refused(out, code, "the unit's own check of its sandbox failed")
		if strings.Contains(out, "imitates") {
			t.Errorf("a genuine probe failure is called an imitation:\n%s", out)
		}
		{
			// The imitation is looked for whatever the client's exit status: a fetch that
			// ended well (exit 0, a release and all) with such a line is refused too, and
			// so is one that ended with any other status.
			for _, rc := range []string{"0", "1", "2", "255"} {
				k := newAhf(t)
				k.ctlSet("sftp-noise", "fine\n"+forged+"\n")
				if rc != "0" {
					k.ctlSet("sftp-rc", rc)
					k.ctlSet("sftp-msg", forged+"\n")
				}
				out, code := k.pull(ahfAll)
				k.refused(out, code, "imitates the unit's own check of its sandbox")
				k.never("cp ")
				if len(k.called("sftp ")) != 1 || len(k.called("umount ")) != 1 {
					t.Errorf("exit %s: the client or the clean-up did not run as it should: %v", rc, k.callLines())
				}
			}
			// A fetch that ended well and printed nothing of the kind goes on.
			if out, code := newAhf(t).pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
				t.Errorf("a clean fetch: exit %d\n%s", code, out)
			}
			// 'No such file' and 'No space left' are read at all only when the marker is
			// there: without it the client never ran, and the words are not its answer.
			// With it they are the AI host's words and are worded so, never as the
			// helper's own finding.
			const hisWords = "its words, not a check of this helper"
			h := newAhf(t)
			h.ctlSet("sftp-rc", "1")
			h.ctlSet("sftp-msg", "get: No such file or directory\n")
			out, code = h.pull(ahfAll)
			h.refused(out, code, "the AI host's output says release "+ahfID+" is not in its export folder ("+hisWords)
			if strings.Contains(out, "is not in the AI host's export folder") {
				t.Errorf("the AI host's claim is worded as the helper's own finding:\n%s", out)
			}
			k := newAhf(t)
			k.ctlSet("skip-ok", "")
			k.ctlSet("sftp-rc", "1")
			k.ctlSet("sftp-msg", "get: No such file or directory\n")
			out, code = k.pull(ahfAll)
			k.refused(out, code, "the fetch failed (systemd-run exit 1)")
			if strings.Contains(out, "export folder") {
				t.Errorf("without the marker the words are read as the AI host's answer:\n%s", out)
			}
			k.never("cp ")
			// 'No space left': a fetch folder that is not full is no 'too large'; it is
			// the AI host's claim about a folder the helper measured as empty enough.
			full := func(f *ahfFix) {
				f.ctlSet("sftp-rc", "1")
				f.ctlSet("sftp-msg", "write: No space left on device\n")
			}
			m := newAhf(t)
			full(m)
			out, code = m.pull(ahfAll)
			m.refused(out, code, "the AI host's output says 'No space left', but the fetch folder holds ")
			for _, want := range []string{"KiB of 524288 and ", " entries, so it is not full (its words, not a finding of this helper)"} {
				if !strings.Contains(out, want) {
					t.Errorf("the measure is not said (%q):\n%s", want, out)
				}
			}
			for _, not := range []string{"the fetch is too large", "its tmpfs is full", "too many entries"} {
				if strings.Contains(out, not) {
					t.Errorf("a folder that is not full is called %q:\n%s", not, out)
				}
			}
			// The helper's own evidence: the folder's blocks against the size of its tmpfs.
			n := newAhf(t)
			full(n)
			out, code = n.run(ahfAll, "--tmpfs-kb", "1", ahfID)
			n.refused(out, code, "the fetch is too large: the fetch folder holds ")
			if !strings.Contains(out, " KiB of the 1 KiB it may have (this helper's own measure of it)") || strings.Contains(out, "AI host's output says") {
				t.Errorf("a full folder is not said from the helper's own measure:\n%s", out)
			}
			// ... and its entries against the release's limit.
			e := newAhf(t)
			full(e)
			e.ctlSet("sftp-entries", "20000")
			out, code = e.pull(ahfAll)
			e.refused(out, code, "the fetch has too many entries: the fetch folder holds ")
			if !strings.Contains(out, "this helper's own count; it has room for 20100 inodes and a release may have 20000") {
				t.Errorf("the entries are not said from the helper's own count:\n%s", out)
			}
			// Without the marker, the same words are no answer of the AI host.
			q := newAhf(t)
			q.ctlSet("skip-ok", "")
			full(q)
			out, code = q.pull(ahfAll)
			q.refused(out, code, "the fetch failed (systemd-run exit 1)")
			if strings.Contains(out, "No space left', but") || strings.Contains(out, "too large") {
				t.Errorf("the words are read without the marker:\n%s", out)
			}
			// --tmpfs-kb is a test option, and needs --root.
			cmd := exec.Command("/bin/sh", filepath.Join(root(t), ahfScript), "--tmpfs-kb", "1", ahfID)
			cmd.Env = q.env()
			if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "needs --root") {
				t.Errorf("--tmpfs-kb without --root: %v\n%s", err, out)
			}
		}
		// A unit that ended well and left no marker is not trusted.
		n := newAhf(t)
		n.ctlSet("skip-ok", "")
		out, code = n.pull(ahfAll)
		n.refused(out, code, "ended well but left no marker")
		n.never("cp ")
		if len(n.called("umount ")) != 1 {
			t.Errorf("the tmpfs was not unmounted: %v", n.callLines())
		}
	})

	t.Run("RefusesUidOutsideDynamicRange", func(t *testing.T) {
		// The uid the unit writes is looked for on every writable filesystem: it has
		// to be one of systemd's dynamic users (61184 to 65519), else the scan could
		// look for a real account's files.
		for _, uid := range []string{"0", "1", "1000", "60000", "61183", "65520", "65534", "4242424", "4294967295"} {
			f := newAhf(t)
			f.ctlSet("id-value", uid+"\n")
			out, code := f.pull(ahfAll)
			f.refused(out, code, "wrote no usable uid")
			if !strings.Contains(out, "outside 61184-65519") {
				t.Errorf("uid %s: the range is not said:\n%s", uid, out)
			}
			f.never("cp ", "find [")
			if len(f.called("umount ")) != 1 {
				t.Errorf("uid %s: the tmpfs was not unmounted", uid)
			}
		}
		// The ends of the range, and a uid with leading zeros (which is the same
		// number), are the unit's: the run goes on.
		for _, uid := range []string{"61184", "65519", "063417"} {
			f := newAhf(t)
			f.ctlSet("id-value", uid+"\n")
			if out, code := f.pull(ahfAll); code != 0 {
				t.Errorf("uid %s: exit %d\n%s", uid, code, out)
			}
			// The scan looks for the number, without the zeros.
			if got := f.called("find ["); uid == "063417" && (len(got) != 1 || !strings.Contains(got[0], "[-uid] ["+ahfFetchUID+"]")) {
				t.Errorf("uid %s: the scan does not look for %s: %v", uid, ahfFetchUID, got)
			}
		}
	})

	t.Run("SigningKeyIsRootOnly", func(t *testing.T) {
		// Not tested: the owner of the key. The check is `find -user ME` (root in a
		// pull), and the test mode runs as the owner of the fixture, so it cannot make
		// a key that another user owns; a mutation that drops `-user` survives. The
		// mode bits, the type and a link are tested below.
		const key = "/root/ataniq-signing/owner_ed25519"
		const msg = "no signing key at "
		for _, tc := range []struct {
			name    string
			corrupt func(g *ahfFix)
		}{
			{"missing", func(g *ahfFix) { _ = os.Remove(g.root + key) }},
			{"readable by the group", func(g *ahfFix) { _ = os.Chmod(g.root+key, 0o440) }},
			{"readable by others", func(g *ahfFix) { _ = os.Chmod(g.root+key, 0o404) }},
			{"writable by the group", func(g *ahfFix) { _ = os.Chmod(g.root+key, 0o620) }},
			{"world readable", func(g *ahfFix) { _ = os.Chmod(g.root+key, 0o644) }},
			{"a link", func(g *ahfFix) {
				_ = os.Remove(g.root + key)
				ahfWrite(t, g.base+"/elsewhere-sign", "k\n", 0o400)
				_ = os.Symlink(g.base+"/elsewhere-sign", g.root+key)
			}},
			{"a folder", func(g *ahfFix) {
				_ = os.Remove(g.root + key)
				_ = os.Mkdir(g.root+key, 0o700)
			}},
		} {
			g := newAhf(t)
			tc.corrupt(g)
			out, code := g.pull(ahfAll)
			g.refused(out, code, msg+key)
			if !strings.Contains(out, "root-owned, with no access for group or others") {
				t.Errorf("%s: the rule is not said:\n%s", tc.name, out)
			}
			// It is checked before anything is mounted or started.
			g.never("mount ", "systemd-run ", "sftp ")
		}
		// 0400 and 0600 are fine; a key elsewhere (SIGN_KEY) follows the same rule.
		for _, mode := range []os.FileMode{0o400, 0o600} {
			g := newAhf(t)
			_ = os.Chmod(g.root+key, mode)
			if out, code := g.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
				t.Errorf("mode %o: exit %d\n%s", mode, code, out)
			}
		}
		h := newAhf(t)
		ahfWrite(t, h.root+"/etc/authority-host/fetch.conf", "AI_HOST="+ahfHost+"\nSIGN_KEY=/srv/keys/owner\n", 0o600)
		ahfWrite(t, h.root+"/srv/keys/owner", "k\n", 0o640)
		out, code := h.pull(ahfAll)
		h.refused(out, code, msg+"/srv/keys/owner")
		_ = os.Chmod(h.root+"/srv/keys/owner", 0o400)
		if out, code := h.pull("no\n"); code != 1 || !strings.Contains(out, "not signed") {
			t.Errorf("a key at SIGN_KEY: exit %d\n%s", code, out)
		}
		// The other ways in (a folder from the owner, a kept stage) check it as well.
		k := newAhf(t)
		_ = os.Chmod(k.root+key, 0o644)
		d := ahfRelease(t, filepath.Join(k.base, "usb", ahfID), 17, nil)
		out, code = k.run(ahfAll, "--local", d, ahfID)
		k.refused(out, code, msg+key)
	})

	t.Run("AbstractSocketsAreSaidToStayReachable", func(t *testing.T) {
		// /run is hidden, but an abstract-namespace socket of the host's network
		// namespace is not, and the unit's network is the host's: the header of the
		// helper and the changelog fragment say so, so that nobody takes the unit for
		// closed to the host's own services.
		for _, path := range []string{ahfScript, "changelog.d/added-authority-host-fetch-helper.md"} {
			data := strings.ToLower(string(ahfRead(t, filepath.Join(root(t), path))))
			compact := strings.Join(strings.Fields(strings.ReplaceAll(data, "#", " ")), " ")
			if !strings.Contains(compact, "abstract") || !strings.Contains(compact, "reachable") {
				t.Errorf("%s does not say that abstract sockets stay reachable", path)
			}
			// ... and that the one socket of userdb is the dynamic user's, not the folder.
			if !strings.Contains(compact, "run/systemd/userdb/io.systemd.dynamicuser") {
				t.Errorf("%s does not name the one socket of userdb that is bound", path)
			}
			// The paths that are hidden are named exactly, /var among them, and
			// the claim of a private /dev that was only half true is gone.
			for _, want := range []string{"/dev/shm", "/dev/mqueue", "/dev/hugepages", "inaccessiblepaths=", "temporaryfilesystem=", "/var:ro", "/var/lib", "/var/spool"} {
				if !strings.Contains(compact, want) {
					t.Errorf("%s does not name %s", path, want)
				}
			}
			for _, bad := range []string{"private ipc and /dev", "private /dev", "private `/dev`", "private keyring, ipc and `/dev`", "because /run is hidden", "since /run is hidden"} {
				if strings.Contains(compact, strings.ToLower(bad)) {
					t.Errorf("%s still says %q", path, bad)
				}
			}
			if strings.Contains(compact, "no socket of a service of the authority host is there") {
				t.Errorf("%s says that no socket of a service of the authority host is there, which the userdb socket and the abstract sockets make untrue", path)
			}
		}
	})

	t.Run("ScriptIsPortableShell", func(t *testing.T) {
		script := filepath.Join(root(t), ahfScript)
		if out, err := exec.Command("/bin/sh", "-n", script).CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v\n%s", err, out)
		}
		if sc, err := exec.LookPath("shellcheck"); err == nil {
			if out, err := exec.Command(sc, "-s", "sh", script).CombinedOutput(); err != nil {
				t.Errorf("shellcheck: %v\n%s", err, out)
			}
		}
		data := ahfRead(t, script)
		for _, re := range []string{`\[\[ `, `(?m)^[ \t]*local [A-Za-z_]`, `echo -e`, `(?m)^\s*source\s`, `<<<`, `(?m)^\s*set -e`, `\bfunction\s+\w+`, `(?m)^\s*\w+=\(`} {
			if regexp.MustCompile(re).Match(data) {
				t.Errorf("the script uses %s, which is not POSIX sh or is not wanted", re)
			}
		}
	})
}

// ahfAppend makes an empty file at path (and its folder) and returns the path.
func ahfAppend(t *testing.T, path string) string {
	t.Helper()
	ahfWrite(t, path, "", 0o644)
	return path
}

// ahfWaitFile waits for a file to appear.
func ahfWaitFile(t *testing.T, path string) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s did not appear", path)
}

func ahfRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
