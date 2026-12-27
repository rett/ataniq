package tests

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The mailbox of a project, which --collector renders beside the exchange: the
// socket and the service through which the account NAME puts one file at a time
// into the lead's mailbox folder. The names and helpers that start with dlakX are
// the exchange's.

const (
	dlakMSocket  = "ataniq-dev-mail-sample.socket"
	dlakMService = "ataniq-dev-mail-sample@.service"
	dlakMSock    = "/run/ataniq-devlaunch-mail/sample/lead.sock"
	dlakMServe   = "internal/exchange/mailboxserve/serve.go"
)

// dlakMBox is the lead's mailbox folder of the sample, on the host.
var dlakMBox = dlakSampleVals.ws + "/state/mailbox/lead"

func TestDevLaunchAgentKitMailUnits(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"SocketUnit", dlakMSocketUnit},
		{"ServiceUnit", dlakMServiceUnit},
		{"View", dlakMViewHolds},
		{"FenceOfTheExchange", dlakMFence},
		{"OnlyTheMailboxIsWritable", dlakMWritable},
		{"OptionsInTheirSections", func(t *testing.T) { dlakInSections(t, dlakMSections) }},
		{"TimeLimit", dlakMSeconds},
		{"Names", dlakMNames},
		{"LongestProject", dlakMLongest},
	} {
		t.Run(c.name, c.f)
	}
}

func dlakMSocketUnit(t *testing.T) {
	const want = `# Made by agent-kit.sh --collector: the mail socket of the project sample.
[Socket]
ListenStream=` + dlakMSock + `
SocketUser=` + dlakXCollector + `
SocketGroup=root
SocketMode=0600
DirectoryMode=0755
Accept=yes
MaxConnections=2
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
`
	got := string(dlakRead(t, dlakXGolden+"/"+dlakMSocket))
	if got != want {
		t.Errorf("the socket unit is\n%s\nwant\n%s", got, want)
	}
	// Below the two lines that name it, it is the exchange's socket.
	below := func(unit string) string { return unit[strings.Index(unit, "\nSocketUser="):] }
	if below(got) != below(string(dlakRead(t, dlakXGolden+"/"+dlakXSocket))) {
		t.Error("the mail socket is not as closed as the exchange's")
	}
}

// dlakMView are the bubblewrap words of the mail service's view: the exchange's,
// with another host name and the writable mailbox folder in the place of the tree.
func dlakMView(t *testing.T) []string {
	t.Helper()
	view := dlakXView(t)
	view[slices.Index(view, "--hostname")+1] = "ataniq-mail"
	i := slices.Index(view, dlakSampleVals.ws+"/state/leads/lead/tree")
	if i < 1 || view[i-1] != "--ro-bind" {
		t.Fatalf("the exchange's view does not bind the tree read-only: %q", view)
	}
	return slices.Replace(view, i-1, i+2, "--bind", dlakMBox, "/ataniq/mail-in/"+dlakSample)
}

// dlakMSecond are the lines of the second layer, these and no others.
var dlakMSecond = []string{
	"TemporaryFileSystem=/srv/ataniq-dev/sample:ro",
	"BindPaths=/srv/ataniq-dev/sample/state/mailbox/lead",
	"ReadWritePaths=/srv/ataniq-dev/sample/state/mailbox/lead",
	"PrivateNetwork=yes",
	"IPAddressDeny=any",
	"RestrictAddressFamilies=AF_UNIX AF_NETLINK",
	"NoNewPrivileges=yes",
	"ProtectSystem=strict",
	"PrivateTmp=yes",
	"KeyringMode=private",
	"UMask=0077",
	"RuntimeMaxSec=60",
	"MemoryMax=128M",
	"MemorySwapMax=0",
	"TasksMax=64",
	"KillMode=control-group",
}

var dlakMSections = map[string]map[string][]string{
	dlakMSocket: dlakXSections[dlakXSocket],
	dlakMService: {
		"[Unit]": {"CollectMode"},
		"[Service]": {"User", "Group", "StandardInput", "StandardOutput", "StandardError", "ExecStart",
			"TemporaryFileSystem", "BindPaths", "ReadWritePaths", "PrivateNetwork", "IPAddressDeny", "RestrictAddressFamilies", "NoNewPrivileges",
			"ProtectSystem", "PrivateTmp", "KeyringMode", "UMask", "RuntimeMaxSec", "MemoryMax", "MemorySwapMax", "TasksMax", "KillMode"},
	},
}

// dlakMLayers are the lines of a service above its second layer and those of it.
func dlakMLayers(t *testing.T, name string) (first, second []string) {
	t.Helper()
	unit := string(dlakRead(t, dlakXGolden+"/"+name))
	above, rest, ok := strings.Cut(unit, "\n# The second layer: never loosened by hand.\n")
	layer, last, ok2 := strings.Cut(rest, "\n# The end of the second layer: never loosened by hand.\n")
	if !ok || !ok2 || last != "" {
		t.Fatalf("%s does not end with the second layer between its two comment lines:\n%s", name, unit)
	}
	return strings.Split(above, "\n"), strings.Split(layer, "\n")
}

func dlakMServiceUnit(t *testing.T) {
	v := dlakSampleVals
	exec := append(dlakMView(t), "/usr/lib/ataniq-devlaunch/ataniq-intake", "mail-serve", "--project", v.project, "--role", "lead")
	want := []string{
		"# Made by agent-kit.sh --collector: puts the file of one connection into the mailbox of the project sample.",
		"[Unit]", "CollectMode=inactive-or-failed", "",
		"[Service]", "User=" + v.wu, "Group=" + v.gid,
		"StandardInput=socket", "StandardOutput=socket", "StandardError=journal",
		"ExecStart=" + strings.Join(exec, " "),
	}
	first, second := dlakMLayers(t, dlakMService)
	if !slices.Equal(first, want) {
		t.Errorf("above the second layer the service is\n%s\nwant\n%s", strings.Join(first, "\n"), strings.Join(want, "\n"))
	}
	if !slices.Equal(second, dlakMSecond) {
		t.Errorf("the second layer is\n%s\nwant\n%s", strings.Join(second, "\n"), strings.Join(dlakMSecond, "\n"))
	}
}

// dlakMExec are the words of the mail service's ExecStart.
func dlakMExec(t *testing.T) []string {
	t.Helper()
	first, _ := dlakMLayers(t, dlakMService)
	line, ok := strings.CutPrefix(first[len(first)-1], "ExecStart=")
	if !ok {
		t.Fatalf("the line above the second layer is %q", first[len(first)-1])
	}
	return strings.Fields(line)
}

// dlakMViewHolds: read word by word, the view holds the paths that mail-serve wants
// and no other, and nothing in it shows the host's /proc, /etc, /run, a home, the
// tree or the login folder.
func dlakMViewHolds(t *testing.T) {
	words := dlakMExec(t)
	takes := map[string]int{"--hostname": 1, "--cap-drop": 1, "--chdir": 1, "--dev": 1, "--ro-bind": 2, "--symlink": 2, "--bind": 2}
	var paths []string
	i := 1
	for ; i < len(words) && strings.HasPrefix(words[i], "--"); i++ {
		n := takes[words[i]]
		switch words[i] {
		case "--ro-bind", "--symlink", "--bind", "--dev":
			paths = append(paths, words[i]+" "+strings.Join(words[i+1:i+1+n], " "))
		}
		i += n
	}
	if words[0] != "/usr/bin/bwrap" || words[i] != "/usr/lib/ataniq-devlaunch/ataniq-intake" {
		t.Errorf("the service starts %q in the view of %q", words[i], words[0])
	}
	want := []string{"--ro-bind /usr /usr", "--symlink usr/bin /bin", "--symlink usr/lib /lib", "--symlink usr/lib64 /lib64", "--dev /dev",
		"--bind " + dlakMBox + " /ataniq/mail-in/" + dlakSample}
	if !slices.Equal(paths, want) {
		t.Errorf("the view holds\n%s\nwant\n%s", strings.Join(paths, "\n"), strings.Join(want, "\n"))
	}
	// The place is the one that the service itself checks.
	if serve := string(dlakRead(t, dlakMServe)); !strings.Contains(serve, `filepath.Join(cfg.viewRoot(), "ataniq", "mail-in", cfg.Project)`) {
		t.Error("mail-serve takes another folder as the mailbox")
	}
	// It is the folder that the step workspace makes and the lead sees.
	if made := strings.Join(dlakStepByID(dlakGoldenSteps(t), "workspace").cmds, "\n"); !strings.Contains(made, " state/mailbox/lead ") {
		t.Errorf("the step workspace makes no state/mailbox/lead: %s", made)
	}
}

// dlakMFence: no option of the exchange's fence is missing in the mail unit, in
// bubblewrap's words or in systemd's lines, and each has the same value but for
// the stated differences.
func dlakMFence(t *testing.T) {
	_, exchange := dlakMLayers(t, dlakXService)
	_, mail := dlakMLayers(t, dlakMService)
	differs := map[string]string{
		"BindReadOnlyPaths": "BindPaths=" + dlakMBox,
		"RuntimeMaxSec":     "RuntimeMaxSec=60",
		"MemoryMax":         "MemoryMax=128M",
	}
	for _, line := range exchange {
		key, _, _ := strings.Cut(line, "=")
		if want, ok := differs[key]; ok {
			line = want
		}
		if !slices.Contains(mail, line) {
			t.Errorf("the mail service has no line %s", line)
		}
	}
	words := dlakMExec(t)
	for _, w := range dlakXView(t) {
		if strings.HasPrefix(w, "--") && !slices.Contains(words, w) {
			t.Errorf("the mail service's bubblewrap has no option %s", w)
		}
	}
}

// dlakMWritable: one bind of the view and one path of systemd's layer can be
// written, and both are the mailbox folder.
func dlakMWritable(t *testing.T) {
	words := dlakMExec(t)
	for i, w := range words {
		if strings.Contains(w, "bind") && w != "--ro-bind" && (w != "--bind" || words[i+1] != dlakMBox) || strings.Contains(w, "tmpfs") || strings.Contains(w, "overlay") {
			t.Errorf("the view can be written at %q", words[i:min(i+3, len(words))])
		}
	}
	if n := strings.Count(strings.Join(words, " "), " --bind "); n != 1 {
		t.Errorf("the view has %d writable binds, want 1", n)
	}
	_, second := dlakMLayers(t, dlakMService)
	for _, line := range second {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "BindPaths", "ReadWritePaths":
			if value != dlakMBox {
				t.Errorf("the second layer opens %s", line)
			}
		case "TemporaryFileSystem":
			if value != dlakSampleVals.ws+":ro" {
				t.Errorf("the second layer does not hide the workspace read-only: %s", line)
			}
		case "StateDirectory", "RuntimeDirectory", "CacheDirectory", "LogsDirectory", "ConfigurationDirectory":
			t.Errorf("the second layer makes a folder: %s", line)
		}
	}
	if !slices.Contains(second, "ProtectSystem=strict") {
		t.Error("the rest of the system is not read-only")
	}
}

// dlakMSeconds: the unit's limit is one constant of the kit, and more than twice
// what the service's own limits allow together.
func dlakMSeconds(t *testing.T) {
	g := regexp.MustCompile(`(?m)^K_MAIL_SECONDS=([0-9]+) # `).FindStringSubmatch(string(dlakRead(t, dlakScript)))
	if g == nil || !slices.Contains(dlakMSecond, "RuntimeMaxSec="+g[1]) {
		t.Fatalf("the kit's constant is %v", g)
	}
	limit, _ := strconv.Atoi(g[1])
	serve, sum := string(dlakRead(t, dlakMServe)), 0
	for name, want := range map[string]int{"hello": 5, "body": 10, "lock": 5} {
		l := regexp.MustCompile(`(?m)^\t` + name + `Timeout +=\s+([0-9]+) \* time\.Second$`).FindStringSubmatch(serve)
		if l == nil || l[1] != strconv.Itoa(want) {
			t.Fatalf("mail-serve has no limit %sTimeout of %d seconds: %v", name, want, l)
		}
		sum += want
	}
	if limit < 2*sum {
		t.Errorf("RuntimeMaxSec is %d seconds, and the service's own limits are %d together", limit, sum)
	}
}

// dlakMNames: none of the three unit name prefixes starts another, so that no
// pattern of one kind of unit finds one of another.
func dlakMNames(t *testing.T) {
	script := string(dlakRead(t, dlakScript))
	prefixes := []string{dlakLLines(t, script)["L_UNIT_PREFIX"][0]}
	for _, name := range []string{"K_EXCHANGE_UNIT", "K_MAIL_UNIT"} {
		g := regexp.MustCompile(`(?m)^` + name + `=(\S+) # `).FindStringSubmatch(script)
		if g == nil {
			t.Fatalf("the kit has no %s", name)
		}
		prefixes = append(prefixes, g[1])
	}
	for i, a := range prefixes {
		for j, b := range prefixes {
			if a == "" || i != j && strings.HasPrefix(a, b) {
				t.Errorf("the unit prefix %q starts with %q", a, b)
			}
		}
	}
	if !strings.HasPrefix(dlakMSocket, prefixes[2]) || !strings.HasPrefix(dlakMService, prefixes[2]) {
		t.Errorf("the mail units do not start with %q", prefixes[2])
	}
}

// dlakMLongest: a project name of the full 63 bytes gives a socket path that an
// address can hold.
func dlakMLongest(t *testing.T) {
	dlakUnprivileged(t)
	project := "p" + strings.Repeat("0-", 30) + "zz"
	tree := dlakTree(t)
	for f, change := range map[string][2]string{"sample/projects": {"project=sample ", "project=" + project + " "}, "sample/args": {"--project\nsample\n", "--project\n" + project + "\n"}} {
		dlakWrite(t, filepath.Join(tree, dlakSamples, f), strings.Replace(string(dlakRead(t, dlakSamples+"/"+f)), change[0], change[1], 1))
	}
	out, _ := dlakXRuns()[0].run(t, tree)
	unit := dlakXOut(t, out, "ataniq-dev-mail-"+project+".socket")
	path := "/run/ataniq-devlaunch-mail/" + project + "/lead.sock"
	if !strings.Contains(unit, "\nListenStream="+path+"\n") || len(path) > 107 {
		t.Errorf("the socket path is not %s, or longer than 107 bytes:\n%s", path, unit)
	}
}
