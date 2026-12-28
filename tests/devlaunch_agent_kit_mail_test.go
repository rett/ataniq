package tests

import (
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/inject/command"
	"ataniq/internal/intake/policy"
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
	dlakMLetter  = "mail-letter.txt"
	dlakMMarkers = "mail-markers.json"

	dlakMLetterText = "This is a test of the mailbox. Nothing is asked of you."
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

// dlakMWho are the steps of the mailbox and who types each, as the kit's table and
// the README's list have them.
var dlakMWho = [][2]string{{"mail-units", "root, lead"}, {"mail-on", "root, lead"}, {"mail-check", "root, lead"}, {"mail-off", "root, lead"}}

// dlakMSteps are the mail steps of a STEPS text.
func dlakMSteps(t *testing.T, text string) []dlakStep {
	t.Helper()
	_, tail, ok := strings.Cut(text, "\nstep mail-units ")
	if !ok {
		t.Fatal("the text has no step mail-units")
	}
	return dlakSteps("step mail-units " + tail)
}

func TestDevLaunchAgentKitMailSteps(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"PlacesAndActors", dlakMPlaces},
		{"Commands", dlakMCommands},
		{"DigestsAreLiterals", dlakMDigests},
		{"LetterAndNonce", dlakMLetterFile},
		{"MarkersOfThePolicy", dlakMMarkerList},
		{"MarkersRefused", dlakMMarkersRefused},
		{"LinesOfDeliver", dlakMLines},
		{"Words", dlakMWords},
	} {
		t.Run(c.name, c.f)
	}
}

// dlakMPlaces: the four steps come last, right after exchange-off, in every run
// with the option, and one table says who types them.
func dlakMPlaces(t *testing.T) {
	dlakUnprivileged(t)
	var table [][2]string
	for _, l := range dlakBlock(string(dlakRead(t, dlakScript)), "K_MAIL_WHO") {
		id, who, _ := strings.Cut(l, " ")
		table = append(table, [2]string{id, who})
	}
	if !slices.Equal(table, dlakMWho) {
		t.Errorf("K_MAIL_WHO is %v, want %v", table, dlakMWho)
	}
	for _, x := range dlakXRuns() {
		out, _ := x.run(t, "")
		var got [][2]string
		for _, s := range dlakSteps(dlakXOut(t, out, "STEPS")) {
			got = append(got, [2]string{s.id, s.who})
		}
		if n := len(got) - len(dlakMWho); n < 1 || !slices.Equal(got[n:], dlakMWho) || got[n-1][0] != "exchange-off" {
			t.Errorf("%s: the steps end with %v, want exchange-off and %v", x.name, got[max(n-1, 0):], dlakMWho)
		}
	}
}

// dlakMNonce is the nonce of the sample's test letter.
var dlakMNonce = dlakSha([]byte("mail-check " + dlakSample + " " + dlakMLetterText + "\n"))[:32]

func dlakMTry(user, rest string) string {
	return "runuser -u " + user + " -- env -i PATH=/usr/bin:/bin /usr/lib/ataniq-devlaunch/ataniq-intake deliver --socket " + dlakMSock +
		" --project sample --role lead " + rest + `; echo "status $?"`
}

// dlakMDeliver is the one command of a mail step that reads OUT other than by a
// closed copy: the collecting account runs it, not root.
var dlakMDeliver = dlakMTry(dlakXCollector, "--kind letter --nonce "+dlakMNonce+" --markers OUT/"+dlakMMarkers+" OUT/"+dlakMLetter)

func dlakMWant(t *testing.T) map[string][]string {
	t.Helper()
	units := dlakXUnits + dlakMSocket + " " + dlakXUnits + dlakMService
	refused := "--kind result --nonce " + dlakMNonce + " /proc/self/comm"
	view := dlakW(dlakSampleVals) + " " + strings.Join(dlakMView(t), " ")
	return map[string][]string{
		"mail-units": {
			"install -T -o root -g root -m 0600 OUT/" + dlakMSocket + " " + dlakXUnits + dlakMSocket,
			"install -T -o root -g root -m 0600 OUT/" + dlakMService + " " + dlakXUnits + dlakMService,
			"sha256sum -- " + units,
			"chmod 0644 -- " + units,
			"systemd-analyze verify " + units,
			"systemctl daemon-reload",
		},
		"mail-on": {"systemctl enable --now " + dlakMSocket},
		"mail-check": {
			"systemctl is-enabled " + dlakMSocket,
			"systemctl is-active " + dlakMSocket,
			"stat -c '%U:%G %a %F' -- " + dlakMSock,
			dlakMTry("ataniq-dev-h01", refused),
			dlakMTry(dlakSampleVals.wu, refused),
			dlakMDeliver,
			view + " /usr/bin/ls -1A / /ataniq /ataniq/mail-in",
			view + ` /usr/bin/ls /proc; echo "status $?"`,
		},
		"mail-off": {
			"systemctl stop " + dlakMSocket,
			"systemctl disable " + dlakMSocket,
			"systemctl stop 'ataniq-dev-mail-sample@*.service'",
			"rm -f -- " + units,
			"systemctl daemon-reload",
			"systemctl is-active " + dlakMSocket,
		},
	}
}

// dlakMCommands: the commands of each step, in both agents' runs. For a workspace
// that holds a login no step names a path of it or lists the view.
func dlakMCommands(t *testing.T) {
	dlakUnprivileged(t)
	for _, x := range dlakXRuns() {
		out, _ := x.run(t, "")
		for _, s := range dlakMSteps(t, dlakXOut(t, out, "STEPS")) {
			want := dlakMWant(t)[s.id]
			if s.id == "mail-check" && x.agent != dlakStandin {
				want = want[:6]
				if !strings.Contains(s.text, "a workspace that holds a login is looked at by no one") {
					t.Errorf("%s: mail-check does not say why it lists no view: %s", x.name, s.text)
				}
			}
			if !slices.Equal(s.cmds, want) {
				t.Errorf("%s: the commands of %s are\n%s\nwant\n%s", x.name, s.id, strings.Join(s.cmds, "\n"), strings.Join(want, "\n"))
			}
			if x.agent == dlakStandin {
				continue
			}
			for _, bad := range []string{"bwrap", "/usr/bin/ls", dlakSampleVals.ws, "state/", "--bind"} {
				if text := s.text + "\n" + strings.Join(s.cmds, "\n"); strings.Contains(text, bad) {
					t.Errorf("%s: the step %s names %q: %s", x.name, s.id, bad, text)
				}
			}
		}
	}
	// mail-off is exchange-off for the other pair of units, command by command.
	steps := string(dlakRead(t, dlakXGolden+"/STEPS"))
	exchange := strings.Join(dlakStepByID(dlakXSteps(t, steps), "exchange-off").cmds, "\n")
	if mail := strings.Join(dlakStepByID(dlakMSteps(t, steps), "mail-off").cmds, "\n"); mail != strings.ReplaceAll(exchange, "ataniq-dev-exchange-", "ataniq-dev-mail-") {
		t.Errorf("mail-off does not do what exchange-off does:\n%s", mail)
	}
}

// dlakMDigests: the values that mail-units compares are literals of its own text.
func dlakMDigests(t *testing.T) {
	for _, dir := range []string{dlakXGolden, dlakXUpdate} {
		text := dlakStepByID(dlakMSteps(t, string(dlakRead(t, dir+"/STEPS"))), "mail-units").text
		for _, want := range []string{
			" It must print " + dlakSha(dlakRead(t, dir+"/"+dlakMSocket)) + " for " + dlakXUnits + dlakMSocket + " and " + dlakSha(dlakRead(t, dir+"/"+dlakMService)) + " for " + dlakXUnits + dlakMService +
				", the SHA-256 that the kit computed of the files it rendered: if a value differs, type no further command of this step, do mail-off, which removes both installed copies, and report.",
			" Type the fourth command, the chmod, only when both values are the same. The fifth command is systemd-analyze verify. It must print nothing." +
				" Its exit status is 0 even for a key that systemd does not know and ignores, so the output counts, not the status:" +
				" on any line stop, type mail-off and tell the lead. Type the sixth command, the reload, only when the fifth printed nothing."} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: mail-units does not say %q: %s", dir, want, text)
			}
		}
	}
}

// dlakMLetterFile: the letter passes the rule for a letter, and its nonce follows
// the project's name, so that two projects have two and one project always the
// same.
func dlakMLetterFile(t *testing.T) {
	dlakUnprivileged(t)
	letter := string(dlakRead(t, dlakXGolden+"/"+dlakMLetter))
	if letter != dlakMLetterText+"\n" || dlakQuoted(t, string(dlakRead(t, dlakScript)), "K_MAIL_LETTER") != dlakMLetterText {
		t.Errorf("the letter is %q", letter)
	}
	if reason, _ := command.CheckBody(letter); reason != "" {
		t.Errorf("the service would refuse the letter: %s", reason)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(dlakMNonce) {
		t.Errorf("the nonce is %q", dlakMNonce)
	}
	tree := dlakTree(t)
	for f, change := range map[string][2]string{"sample/projects": {"project=sample ", "project=another "}, "sample/args": {"--project\nsample\n", "--project\nanother\n"}} {
		dlakWrite(t, filepath.Join(tree, dlakSamples, f), strings.Replace(string(dlakRead(t, dlakSamples+"/"+f)), change[0], change[1], 1))
	}
	out, _ := dlakXRuns()[0].run(t, tree)
	steps := dlakXOut(t, out, "STEPS")
	want := dlakSha([]byte("mail-check another " + dlakMLetterText + "\n"))[:32]
	if strings.Count(steps, "--nonce "+want+" ") != 3 || strings.Contains(steps, dlakMNonce) {
		t.Errorf("the steps of another project do not have the nonce %s", want)
	}
}

// dlakMMarkerList: OUT/mail-markers.json holds exactly the markers of the policy
// that the kit was given, and one sample marker for a policy without any.
func dlakMMarkerList(t *testing.T) {
	dlakUnprivileged(t)
	const none, some = "names no marker, so the list OUT/mail-markers.json holds one harmless sample marker, the word sample-marker: it finds no key and no token, so use another list for a real letter or log.",
		"The list OUT/mail-markers.json holds the markers of the policy CHECKOUT/policy.json."
	policies := map[string]string{
		"a list without any": `{"screen": {"markers_hex": [ ]}}`,
		"no such list":       "{}\n",
		"over some lines":    "{\"screen\":\n {\"markers_hex\"\t:\r\n[\n \"73616D706c652d31\" ,\n\t\"73616d706c652d32\"]}, \"x\": [\"y\"]}",
	}
	for _, f := range []string{"ataniq", "proof", "qargi"} {
		policies[f] = string(dlakRead(t, "qualification/exchange/"+f+".policy.json"))
	}
	filled := 0
	for name, text := range policies {
		var p struct {
			Screen struct {
				Markers []string `json:"markers_hex"`
			}
		}
		if err := json.Unmarshal([]byte(text), &p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tree := dlakTree(t)
		dlakWrite(t, filepath.Join(tree, dlakSamples, "sample-exchange/policy.json"), text)
		out, _ := dlakXRuns()[0].run(t, tree)
		var list struct {
			Markers []string `json:"markers_hex"`
		}
		got := dlakXOut(t, out, dlakMMarkers)
		if err := json.Unmarshal([]byte(got), &list); err != nil {
			t.Fatalf("%s: the list is %q: %v", name, got, err)
		}
		if _, err := policy.ParseMarkers([]byte(got)); err != nil {
			t.Errorf("%s: deliver refuses the list %s: %v", name, got, err)
		}
		want, says := p.Screen.Markers, some
		if len(want) == 0 {
			want, says = []string{hex.EncodeToString([]byte("sample-marker"))}, none
		} else {
			filled++
		}
		if !slices.Equal(list.Markers, want) {
			t.Errorf("%s: the list holds %q, want %q", name, list.Markers, want)
		}
		if check := dlakStepByID(dlakMSteps(t, dlakXOut(t, out, "STEPS")), "mail-check").text; !strings.Contains(check, says) {
			t.Errorf("%s: mail-check does not say %q: %s", name, says, check)
		}
	}
	if filled != 3 {
		t.Errorf("%d of the policies name markers, want 3", filled)
	}
}

// dlakMMarkersRefused: a list that deliver would not take is refused by a live run
// before anything is made, and never cut or left out.
func dlakMMarkersRefused(t *testing.T) {
	dlakUnprivileged(t)
	tree := dlakTree(t)
	p, template := filepath.Join(tree, "qualification/exchange/sample.policy.json"), filepath.Join(tree, "qualification/exchange/sample.json")
	dlakMkdir(t, filepath.Dir(p))
	dlakWrite(t, template, "{ }\n")
	const good = `"73616d706c652d31"`
	for name, list := range map[string]string{
		"no list":      `{"markers_hex": "73616d706c652d31"}`,
		"no end":       `{"markers_hex": [` + good,
		"two lists":    `{"markers_hex": [` + good + `], "markers_hex": []}`,
		"no hex":       `{"markers_hex": ["sample-marker-1"]}`,
		"a blank":      `{"markers_hex": ["7361 6d706c652d3131"]}`,
		"an escape":    `{"markers_hex": ["\u0037\u0033616d706c652d31"]}`,
		"half a byte":  `{"markers_hex": ["73616d706c652d311"]}`,
		"seven bytes":  `{"markers_hex": ["73616d706c652d"]}`,
		"257 bytes":    `{"markers_hex": ["` + strings.Repeat("61", 257) + `"]}`,
		"an empty one": `{"markers_hex": [` + good + `,]}`,
		"a number":     `{"markers_hex": [7361606706652031]}`,
		"65 markers":   `{"markers_hex": [` + strings.Repeat(good+",", 64) + good + `]}`,
	} {
		dlakWrite(t, p, list+"\n")
		args := dlakLiveArgs(t, "--provider-host", "host.sample", "--collector", dlakXCollector, "--exchange-policy", p, "--exchange-template", template)
		t.Run(name, func(t *testing.T) {
			dlakWriteRefusedBy(t, filepath.Join(tree, dlakScript), false,
				"refused: exchange --exchange-policy has a list markers_hex that is not one list of at most 64 markers, each hex of 8 to 256 bytes\n", args...)
		})
	}
}

// dlakMLines: the lines and statuses that mail-check names are those that deliver
// prints. A test of cmd/ataniq-intake runs it at a socket that may not be opened.
func dlakMLines(t *testing.T) {
	const wire = "internal/exchange/mailboxwire/wire.go"
	for name, want := range map[string]string{"CodeConnect": "connect", "CodeFile": "file", "CodeSize": "size", "CodeSocket": "socket", "CodeNoAnswer": "no-answer"} {
		if got := dlakGoConst(t, wire, name); got != want {
			t.Errorf("the word %s is %q, want %q", name, got, want)
		}
	}
	connect := string(dlakRead(t, "internal/exchange/mailboxconnect/connect.go"))
	for _, want := range []string{"\tstatusDelivered = 0\n\tstatusRefused   = 1\n\tstatusUsage     = 2\n\tstatusUnclear   = 3\n", `line, status := "unclear", statusUnclear`,
		`"refused "+string(code), statusRefused`, `"delivered "+mailboxwire.FormatNumber(number), statusDelivered`} {
		if !strings.Contains(connect, want) {
			t.Errorf("deliver does not hold %q", want)
		}
	}
}

func dlakMWords(t *testing.T) {
	const keep = "The mail socket stays on between deliveries, as long as the workspace exists."
	for _, dir := range []string{dlakXGolden, dlakXUpdate} {
		steps := dlakMSteps(t, string(dlakRead(t, dir+"/STEPS")))
		for id, phrases := range map[string][]string{
			"mail-units": {"This step starts nothing.", dlakXClosed, "If the socket is on from an earlier run, do mail-off first.", "must know mail-serve: a deploy of the commit of this kit comes first."},
			"mail-on":    {"only after mail-units passed", "It starts no lead and no service instance", keep},
			"mail-check": {"The first command must print enabled and the second active.", "The third must print " + dlakXCollector + ":root 600 socket.",
				"the project's holder account ataniq-dev-h01", "the workload account ataniq-dev-w01", "The expected result of both is refused: each must print exactly the line refused connect, and then status 1.",
				"because deliver takes only a file of the account that calls it", "so the two tries count only after the first three commands passed",
				"with the words " + dlakMLetterText + " It must print the word delivered with a number of eight digits, and then status 0.",
				"so the same command typed again prints the same number and makes no second file. After the line unclear and status 3 type it once more.",
				"If that was not " + dlakXCollector + ", the sixth ends with status 2 and a line on the list: then " + dlakXCollector + " first makes both files, with the same text, in a folder of its own, and the command names these.",
				"The letter must belong to " + dlakXCollector + ", and the list need only be readable for it.", "On anything else do mail-off, stop and report."},
			"mail-off": {keep, "before the workspace is removed", "Type every command, also when an earlier one says that the unit is not loaded or that its file does not exist, because the files may be gone already.",
				"its limit of 60 seconds", "This step removes no file of the mailbox.", "The last command must not print active: inactive or unknown is right. If it prints active, stop and report."},
		} {
			for _, p := range phrases {
				if text := dlakStepByID(steps, id).text; !strings.Contains(text, p) {
					t.Errorf("%s: the step %s does not say %q: %s", dir, id, p, text)
				}
			}
		}
	}
	check := dlakStepByID(dlakMSteps(t, string(dlakRead(t, dlakXGolden+"/STEPS"))), "mail-check").text
	for _, p := range []string{"under /: the names ataniq, bin, dev, lib, lib64 and usr, under /ataniq: the name mail-in, and under /ataniq/mail-in: the name sample.",
		"The eighth tries to list /proc in the same view. It must print one line in one of two forms, both right, and then status 2."} {
		if !strings.Contains(check, p) {
			t.Errorf("mail-check does not say %q: %s", p, check)
		}
	}
}

// The guides say what the kit renders and what nobody has tried.
func TestDevLaunchAgentKitMailGuide(t *testing.T) {
	flatten := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	_, section, ok := strings.Cut(string(dlakRead(t, dlakReadme)), "\n### The mailbox units\n")
	if !ok {
		t.Fatal("the README has no part ### The mailbox units")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	if listed := dlakXListed(section); !slices.Equal(listed, dlakMWho) {
		t.Errorf("the README lists the steps %v, want %v", listed, dlakMWho)
	}
	flat := flatten(section)
	for _, want := range []string{"`ataniq-dev-mail-PROJECT.socket`", "`ataniq-dev-mail-PROJECT@.service`", "`/run/ataniq-devlaunch-mail/PROJECT/lead.sock`",
		"That folder is the only thing the service can write.", "So the service writes one folder below the state folder and reads no login.",
		"`RuntimeMaxSec=60` does.", "`" + dlakMLetterText + "`", "`" + dlakMLetter + "` and `" + dlakMMarkers + "`",
		"each must print `refused connect` and end with status 1. A socket that is off gives the same line, so the state comes first.",
		"no step of the kit empties it", "Nobody has tried these two units on a host yet."} {
		if !strings.Contains(flat, want) {
			t.Errorf("the README's mailbox part does not say: %s", want)
		}
	}
	guide := flatten(string(dlakRead(t, "docs/lead-mailbox.md")))
	for _, want := range []string{"**Status: provisional, and not tried on a host yet.**", "(../qualification/devlaunch/README.md#the-mailbox-units)",
		"`/run/ataniq-devlaunch-mail/PROJECT/lead.sock`", "A result answers the request whose nonce stands in its `request`."} {
		if !strings.Contains(guide, want) {
			t.Errorf("the mailbox guide does not say: %s", want)
		}
	}
}
