package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/localagent"
)

// Ataniq's own programs, besides this one.
const (
	probeProgram   = "ataniq-probe"
	holderProgram  = "ataniq-holder"
	egressProgram  = "ataniq-egress"
	consoleProgram = "ataniq-console"
)

// notReady lists what the machine lacks. It is the one error of several lines: in
// any other a line break comes from a name on the disk.
type notReady string

func (e notReady) Error() string { return string(e) }

// newAgent makes an agent, and then gives it the level web.
func (a *app) newAgent(ctx context.Context, name, folder, web string) error {
	if err := localagent.CheckName(name); err != nil {
		return err
	}
	tools, missing := a.prerequisites()
	if len(missing) > 0 {
		// When nothing else is missing, New finds the client itself. It can ask the
		// program for its version, and this cannot.
		if err := a.store.CheckClient(); err != nil {
			missing = append(missing, "the client that the agent runs, which you install yourself.\n   "+visible(err.Error(), ""))
		}
		var b strings.Builder
		b.WriteString("this computer is not ready for an agent yet, and nothing was made. What is missing:\n")
		for i, m := range missing {
			fmt.Fprintf(&b, "\n%d. %s\n", i+1, m)
		}
		b.WriteString("\nThen run the same command again.")
		return notReady(b.String())
	}
	ag, err := a.store.New(name, folder, tools)
	if errors.Is(err, localagent.ErrExists) {
		return fmt.Errorf("%w: open it with: ataniq open %s, or choose another name", err, name)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, `The agent %q is made. It is not running yet.

Its folder:  %s
Its client:  a copy of your %s, version %s, in
             %s
             taken from %s
             SHA-256 %s

Before you start it:
- Treat the files it leaves in the folder like a download: look at them before
  you open or run them.
- Run no git command in the folder, not even in a repository of your own: it can
  run the agent's commands outside the sandbox. To use the agent's commits, make
  a copy with: git clone --no-local FOLDER COPY
- The sandbox keeps the agent away from your other files. An agent that broke
  out of it would reach all that your own account can reach.
- Nobody outside the project has audited the sandbox.
`, ag.Name, printable(ag.Folder), ag.Inputs.Runtime, ag.ClientVersion,
		printable(ag.Inputs.Sources.AgentInstall), printable(a.store.ClientFrom()), ag.ClientSHA256)
	a.untested(ag)
	if web != localagent.WebOff {
		c := change{"web", web}
		changed, _, err := a.changeAccess(ctx, name, c)
		if err != nil {
			return a.madeOnly(name, web, err)
		}
		fmt.Fprintln(a.out)
		a.sayChange(changed, c)
	}
	fmt.Fprintf(a.out, "\nStart it with:  ataniq open %s\n", ag.Name)
	return nil
}

// madeOnly is the error of a new agent whose web could not be set as the user wants.
func (a *app) madeOnly(name, web string, err error) error {
	again := fmt.Sprintf("ataniq access %s web %s", name, web)
	now, unread := a.store.Access(name)
	if unread != nil || now.Web != localagent.WebOff {
		return fmt.Errorf("the agent %q is made, but the change for the web did not come to its end: %w. To end it: %s", name, err, again)
	}
	return fmt.Errorf("the agent %q is made, with the web off, because the change for the web failed: %w. To try that again: %s. To use the agent as it is: ataniq open %s", name, err, again, name)
}

// prerequisites finds the programs of a start and names all that the machine
// lacks but the client, each with what helps.
func (a *app) prerequisites() (tools localagent.Tools, missing []string) {
	lack := func(format string, args ...any) { missing = append(missing, fmt.Sprintf(format, args...)) }

	var err error
	if tools.Bwrap, err = a.host.Bwrap(); err != nil {
		lack(`bubblewrap, the program that makes the sandbox.
   Install the package "bubblewrap" of your system, for example:
   sudo apt install bubblewrap`)
	}
	a.userNamespaces(tools.Bwrap, lack)
	a.userSystemd(lack)
	for _, name := range []string{probeProgram, holderProgram, egressProgram, consoleProgram} {
		p, err := a.host.Program(name)
		if err != nil {
			lack(`%s, a part of Ataniq itself.
   Install the package of Ataniq again.`, name)
		}
		if name == probeProgram {
			tools.Probe = p
		}
	}
	return tools, missing
}

// userNamespaces tries a sandbox when it can. The settings only explain a
// failure: a system can allow bubblewrap alone.
func (a *app) userNamespaces(bwrap string, lack func(string, ...any)) {
	why := ""
	if bwrap != "" {
		err := a.host.TrySandbox(bwrap)
		if err == nil {
			return
		}
		why = "\n   bubblewrap says: " + printable(firstLine(err.Error()))
	}
	const what = "user namespaces, which the sandbox is built from. "
	const keep = `
   To keep it after a restart, write the setting into a file in /etc/sysctl.d.`
	switch {
	case a.host.Setting("user.max_user_namespaces") == "0":
		lack(what+`Your system has turned them off.
   Allow them with: sudo sysctl user.max_user_namespaces=15000%s%s`, keep, why)
	case a.host.Setting("kernel.unprivileged_userns_clone") == "0":
		lack(what+`Your system allows them to root only.
   Allow them with: sudo sysctl kernel.unprivileged_userns_clone=1%s%s`, keep, why)
	case bwrap == "":
		// Without bubblewrap there is no trial, and no setting forbids it.
	case a.host.Setting("kernel.apparmor_restrict_unprivileged_userns") == "1":
		lack(what+`The AppArmor of your system keeps
   bubblewrap from using them. Give bubblewrap its AppArmor profile:%s
   sudo systemctl reload apparmor%s`, a.appArmorProfile(), why)
	default:
		lack(what+`A trial sandbox failed.
   A container or a hardened kernel can forbid them: use an ordinary Linux
   system, or ask who runs this one to allow user namespaces.%s`, why)
	}
}

// appArmorProfile is what brings the profile that lets bubblewrap make user
// namespaces to its place. Systems have it in place, as an extra, or have lost
// the file that came with AppArmor.
func (a *app) appArmorProfile() string {
	const (
		name  = "bwrap-userns-restrict"
		place = "/etc/apparmor.d/"
		extra = "/usr/share/apparmor/extra-profiles/"
	)
	switch {
	case a.host.Exists(place + name):
		return ""
	case a.host.Exists(extra + name):
		return "\n   sudo cp " + extra + name + " " + place
	}
	return "\n   sudo apt install --reinstall -o Dpkg::Options::=--force-confmiss apparmor"
}

func (a *app) userSystemd(lack func(string, ...any)) {
	switch v, err := a.units.Version(); {
	case err != nil:
		lack(`a systemd of your own login, which runs the agent in the background.
   Log in to this computer in the ordinary way, not through su or sudo. On
   Debian and Ubuntu it needs the packages "libpam-systemd" and
   "dbus-user-session": install them, log out and log in again.
   (%s)`, printable(err.Error()))
	case v < minSystemd:
		lack(`a newer systemd: yours is version %d, and Ataniq needs %d or later.
   Update your system to a release that has it.`, v, minSystemd)
	}
}
