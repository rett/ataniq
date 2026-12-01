// Command ah-switch is the one switch of the authority host: it activates a
// release folder under /opt/authority-host/releases, rolls back to the previous
// one, or shows the state. See deploy/authority-host/README.md.
//
// stage copies an incoming release folder, or a release archive ID.tar of
// ah-release build (a regular file, read in Go and refused unless it is in
// the builder's canonical form), into a new root-owned folder of
// /var/lib/authority-host/stage with the switch's import rules, checks that
// copy (names, modes, sums, no signature brought with it, MANIFEST against
// the typed ID, the command lists, the units' environment, the counter),
// compares it with the live release (every change listed with its class,
// expected or unexpected; no content of a file is shown), and prints a
// summary and the SHA-256 of its SHA256SUMS, and for an archive the
// archive's SHA-256; it runs, signs and switches nothing, and never makes
// the state folder, a journal or an import record. A change is expected
// only by the fixed rules (the id, counter and commit lines of MANIFEST
// naming the two releases, a plain service unit
// etc/systemd/system/NAME.service that differs only by the release id; no
// drop-in, template, instance, other unit type or other file of
// etc/systemd/) or by a matching second build:
// --second-builder-digest HEX, for a stage from an archive only, is the
// SHA-256 a second builder printed for the archive (64 lowercase hex
// digits); the stage compares it with the archive's own and fails (builder-digest-mismatch) when they differ, and
// when they are equal every change is expected (the archive is what the
// tagged source builds). Any other added, changed or removed path, in any
// folder, fails the stage (compare-failed, naming the path): it needs a
// matching second build. In practice every pull carries the digest of an
// independent rebuild. With no live release (no current) no fixed rule
// explains any path, so a first release is staged only with a matching
// digest; without one the stage fails (first-release-needs-builder).
//
// netproof proves, before the fetch client of a pull starts, that the
// transient fetch unit UNIT may reach only ADDR: from systemctl show, that
// IPAddressDeny is any and IPAddressAllow exactly ADDR, with no accounting,
// no filter path of its own and no RestrictNetworkInterfaces, and that no
// parent slice, up to -.slice, sets an address list, a filter path or
// accounting; from the kernel, that cgroup_skb programs are attached to the
// unit's own cgroup for ingress and for egress; and that the unit did not
// change across the query. It prints the escaped report and exits 0 only on
// a full proof, 1 on any refusal. It runs only as root, on the running host:
// it takes no --root.
//
//	ah-switch [--root DIR [--allow-exec]] [--dry] [--mode manual|signed] [--noaicheck PATH] [--from INCOMING_DIR] [--counter-jump N] ID
//	ah-switch [--root DIR [--allow-exec]] [--dry] [--mode manual|signed] [--noaicheck PATH] --rollback-to previous
//	ah-switch [--root DIR] stage ID --from INCOMING_DIR|ARCHIVE.tar [--counter-jump N] [--second-builder-digest HEX]
//	ah-switch netproof UNIT --allow ADDR
//	ah-switch [--root DIR] status
//	ah-switch [--root DIR [--allow-exec]] boot
//	ah-switch [--root DIR [--allow-exec]] [--dry] recover --counter N
//	ah-switch [--root DIR [--allow-exec]] [--dry] recover --package-state SNAPSHOT
//	ah-switch [--root DIR [--allow-exec]] [--dry] recover --services-stopped
//	ah-switch [--root DIR [--allow-exec]] [--dry] recover --discard-journal TXN
//	ah-switch [--root DIR] [--dry] inhibit-clear --asked WORDS
//	ah-switch [--root DIR] [--dry] ack --txn ID[,ID...] --asked WORDS
//
// A release whose counter is more than 8 above the highest counter ever
// attempted is switched to or staged only with --counter-jump N, N that very
// counter.
//
// Exit codes: 0 ok, 1 failed (the outcome is recorded; a stage records
// nothing and keeps no copy; netproof refused), 2 usage (netproof not run as
// root included), 3 locked, 4 boot found nothing ever deployed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"ataniq/internal/authorityhost/switcher"
)

// geteuid is the effective user id; the tests replace it.
var geteuid = os.Geteuid

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage: ah-switch [--root DIR [--allow-exec]] [--dry] [--mode manual|signed] [--noaicheck PATH] [--from INCOMING_DIR] [--counter-jump N] ID
       ah-switch [--root DIR [--allow-exec]] [--dry] [--mode ...] [--noaicheck PATH] --rollback-to previous
       ah-switch [--root DIR] stage ID --from INCOMING_DIR|ARCHIVE.tar [--counter-jump N] [--second-builder-digest HEX]
       ah-switch netproof UNIT --allow ADDR
       ah-switch [--root DIR] status
       ah-switch [--root DIR [--allow-exec]] boot
       ah-switch [--root DIR [--allow-exec]] [--dry] recover --counter N
       ah-switch [--root DIR [--allow-exec]] [--dry] recover --package-state SNAPSHOT
       ah-switch [--root DIR [--allow-exec]] [--dry] recover --services-stopped
       ah-switch [--root DIR [--allow-exec]] [--dry] recover --discard-journal TXN
       ah-switch [--root DIR] [--dry] inhibit-clear --asked WORDS
       ah-switch [--root DIR] [--dry] ack --txn ID[,ID...] --asked WORDS
`

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ah-switch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	root := fs.String("root", "/", "the folder that holds opt/authority-host and var/lib/authority-host")
	dry := fs.Bool("dry", false, "print every step and what it would do; run nothing, change nothing")
	allowExec := fs.Bool("allow-exec", false, "with --root other than /: run the release's programs all the same (an isolated test runner only)")
	mode := fs.String("mode", "", "manual (SHA256SUMS only) or signed (also SHA256SUMS.sig); default and minimum: the switch policy's")
	noai := fs.String("noaicheck", "", "the no-AI check program instead of the release's bin/ah-noaicheck: an absolute path on the host (below --root), root-owned and protected, bound by its SHA-256; refused under sudo")
	rollback := fs.String("rollback-to", "", "previous: go back to the release previous points at")
	from := fs.String("from", "", "import the release from this incoming folder into releases/ID first; stage: the folder or release archive (ID.tar) to copy the release from")
	counter := fs.Uint64("counter", 0, "recover: the highest counter this host ever switched to")
	counterJump := fs.Uint64("counter-jump", 0, "a switch or stage: the release's own counter, when it is more than 8 above the highest ever attempted (a jump the owner names)")
	secondBuilder := fs.String("second-builder-digest", "", "stage from ARCHIVE.tar: the SHA-256 a second builder printed for the archive, 64 lowercase hex digits; the stage fails when the archive's differs, and a match makes every change expected; without one any change but the fixed ones (MANIFEST's id, counter and commit lines, a unit that differs only by the release id) fails the stage, and a first release (no live release) is refused")
	allowAddr := fs.String("allow", "", "netproof: the one address the fetch unit may reach")
	stopped := fs.Bool("services-stopped", false, "recover: the decision services are stopped (settles a switch whose stop commands failed)")
	pkgState := fs.String("package-state", "", "recover: the package snapshot the host is at, after a package step that did not finish")
	discard := fs.String("discard-journal", "", "recover: set aside the journal of this transaction (as status shows it), which does not match the host")
	txns := fs.String("txn", "", "ack: the transactions of every outcome owed, as status shows them, comma-separated")
	asked := fs.String("asked", "", "inhibit-clear, ack: what the owner asked or saw before removing the decision inhibit or acknowledging the outcomes owed (recorded with the time)")
	bad := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "ah-switch: "+format+"\n", a...)
		fmt.Fprint(stderr, usage)
		return switcher.ExitUsage
	}

	// Flags may come before or after the one argument.
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stdout, usage)
				fs.SetOutput(stdout)
				fs.PrintDefaults()
				return switcher.ExitOK
			}
			// The flag package's message repeats what was typed.
			return bad("%s", switcher.EscapeLine(err.Error()))
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	abs := func(p string) (string, error) {
		if p == "" {
			return "", nil
		}
		return filepath.Abs(p)
	}
	rootAbs, err := abs(*root)
	if *root == "" {
		return bad("--root needs a folder")
	}
	if err != nil {
		return bad("--root %s: %s", switcher.QuoteField(*root), switcher.EscapeLine(err.Error()))
	}

	if set["second-builder-digest"] && (len(pos) == 0 || pos[0] != "stage") {
		return bad("--second-builder-digest is only for stage")
	}
	if set["allow"] && (len(pos) == 0 || pos[0] != "netproof") {
		return bad("--allow is only for netproof")
	}
	if len(pos) > 0 && pos[0] == "netproof" {
		other := false
		fs.Visit(func(f *flag.Flag) { other = other || f.Name != "allow" })
		switch {
		case set["root"]:
			return bad("netproof takes no --root: it reads the running host's systemd and kernel")
		case other:
			return bad("netproof takes only UNIT and --allow ADDR")
		case len(pos) != 2:
			return bad("netproof takes one unit: netproof UNIT --allow ADDR")
		case !set["allow"] || *allowAddr == "":
			return bad("netproof needs --allow ADDR: the one address the fetch unit may reach")
		}
		addr, err := netip.ParseAddr(*allowAddr)
		if err != nil {
			return bad("--allow %s is not an IP address", switcher.QuoteField(*allowAddr))
		}
		if geteuid() != 0 {
			return bad("netproof runs only as root: the kernel query needs it")
		}
		return runNetproof(pos[1], addr, stdout)
	}
	if len(pos) == 1 && pos[0] == "status" && !set["rollback-to"] {
		for _, name := range []string{"dry", "mode", "noaicheck", "from", "allow-exec", "counter", "counter-jump", "services-stopped", "package-state", "discard-journal", "asked", "txn"} {
			if set[name] {
				return bad("status takes only --root")
			}
		}
		return switcher.New(switcher.Config{Root: rootAbs, Out: stdout, Err: stderr}).Status()
	}
	if len(pos) == 1 && pos[0] == "boot" && !set["rollback-to"] {
		for _, name := range []string{"dry", "mode", "noaicheck", "from", "counter", "counter-jump", "services-stopped", "package-state", "discard-journal", "asked", "txn"} {
			if set[name] {
				return bad("boot takes only --root and --allow-exec")
			}
		}
		return switcher.New(switcher.Config{Root: rootAbs, AllowExec: *allowExec, Out: stdout, Err: stderr}).Boot(context.Background())
	}
	if len(pos) == 1 && pos[0] == "inhibit-clear" && !set["rollback-to"] {
		for _, name := range []string{"mode", "noaicheck", "from", "allow-exec", "counter", "counter-jump", "services-stopped", "package-state", "discard-journal", "txn"} {
			if set[name] {
				return bad("inhibit-clear takes only --root, --dry and --asked WORDS")
			}
		}
		if !set["asked"] {
			return bad("inhibit-clear needs --asked WORDS: what the owner asked or saw")
		}
		return switcher.New(switcher.Config{Root: rootAbs, Dry: *dry, Out: stdout, Err: stderr}).InhibitClear(context.Background(), *asked)
	}
	if len(pos) == 1 && pos[0] == "ack" && !set["rollback-to"] {
		for _, name := range []string{"mode", "noaicheck", "from", "allow-exec", "counter", "counter-jump", "services-stopped", "package-state", "discard-journal"} {
			if set[name] {
				return bad("ack takes only --root, --dry, --txn ID[,ID...] and --asked WORDS")
			}
		}
		if !set["txn"] || *txns == "" {
			return bad("ack needs --txn ID[,ID...]: the transactions of every outcome owed, as status shows them")
		}
		if !set["asked"] {
			return bad("ack needs --asked WORDS: what the owner asked or saw of the outcomes owed")
		}
		return switcher.New(switcher.Config{Root: rootAbs, Dry: *dry, Out: stdout, Err: stderr}).Ack(context.Background(), strings.Split(*txns, ","), *asked)
	}
	if set["asked"] {
		return bad("--asked is only for inhibit-clear and ack")
	}
	if set["txn"] {
		return bad("--txn is only for ack")
	}
	if len(pos) == 1 && pos[0] == "recover" && !set["rollback-to"] {
		for _, name := range []string{"mode", "noaicheck", "from", "counter-jump"} {
			if set[name] {
				return bad("recover takes only --root, --allow-exec, --dry and one of --counter N, --package-state SNAPSHOT, --services-stopped and --discard-journal TXN")
			}
		}
		forms := 0
		for _, name := range []string{"counter", "services-stopped", "package-state", "discard-journal"} {
			if set[name] {
				forms++
			}
		}
		if forms != 1 {
			return bad("recover needs one of --counter N, --package-state SNAPSHOT, --services-stopped and --discard-journal TXN")
		}
		if set["discard-journal"] && *discard == "" {
			return bad("--discard-journal needs the id of a transaction")
		}
		o := switcher.RecoverOptions{
			Counter: *counter, SetCounter: set["counter"],
			ServicesStopped: set["services-stopped"] && *stopped,
			PackageState:    *pkgState, SetPackageState: set["package-state"],
			DiscardJournal: *discard,
		}
		if set["services-stopped"] && !*stopped {
			return bad("--services-stopped takes no value")
		}
		return switcher.New(switcher.Config{Root: rootAbs, Dry: *dry, AllowExec: *allowExec, Out: stdout, Err: stderr}).Recover(context.Background(), o)
	}
	if set["counter"] || set["services-stopped"] || set["package-state"] || set["discard-journal"] {
		return bad("--counter, --package-state, --services-stopped and --discard-journal are only for recover")
	}

	if len(pos) > 0 && pos[0] == "stage" {
		for _, name := range []string{"dry", "mode", "noaicheck", "allow-exec", "rollback-to"} {
			if set[name] {
				return bad("stage takes only --root, --from INCOMING_DIR|ARCHIVE.tar, --counter-jump N and --second-builder-digest HEX")
			}
		}
		switch {
		case len(pos) != 2:
			return bad("stage takes one release id: stage ID --from INCOMING_DIR|ARCHIVE.tar")
		case !set["from"] || *from == "":
			return bad("stage needs --from INCOMING_DIR|ARCHIVE.tar: the folder or release archive to copy the release from")
		case set["counter-jump"] && *counterJump == 0:
			return bad("--counter-jump needs the release's counter")
		case set["second-builder-digest"] && *secondBuilder == "":
			return bad("--second-builder-digest needs the SHA-256 the second builder printed")
		}
		fromAbs, err := abs(*from)
		if err != nil {
			return bad("--from %s: %s", switcher.QuoteField(*from), switcher.EscapeLine(err.Error()))
		}
		return switcher.New(switcher.Config{Root: rootAbs, From: fromAbs, CounterJump: *counterJump, SecondBuilderDigest: *secondBuilder, Out: stdout, Err: stderr}).Stage(pos[1])
	}

	switch {
	case set["rollback-to"] && len(pos) != 0:
		return bad("--rollback-to takes no release id")
	case set["rollback-to"] && set["from"]:
		return bad("--rollback-to takes no --from")
	case set["rollback-to"] && set["counter-jump"]:
		return bad("--rollback-to takes no --counter-jump")
	case set["counter-jump"] && *counterJump == 0:
		return bad("--counter-jump needs the release's counter")
	case set["from"] && *from == "":
		return bad("--from needs a folder")
	case !set["rollback-to"] && len(pos) != 1:
		return bad("give one release id, --rollback-to previous, stage, netproof, status, boot, recover, inhibit-clear or ack")
	}
	// A path on the host, below --root: never resolved against the
	// working folder.
	if *noai != "" && !filepath.IsAbs(*noai) {
		return bad("--noaicheck %s is not an absolute path", switcher.QuoteField(*noai))
	}
	// The override replaces the release's no-AI check with any protected
	// program of the host (a root-owned /usr/bin/true is one), so it is
	// the owner's own: a sudo rule for the switch never chooses it.
	if *noai != "" && (os.Getenv("SUDO_UID") != "" || os.Getenv("SUDO_USER") != "") {
		return bad("--noaicheck is refused under sudo (SUDO_UID or SUDO_USER is set): it replaces the release's no-AI check, so only the owner's own root session, without SUDO_UID and SUDO_USER, may give it")
	}
	fromAbs, err := abs(*from)
	if err != nil {
		return bad("--from %s: %s", switcher.QuoteField(*from), switcher.EscapeLine(err.Error()))
	}

	s := switcher.New(switcher.Config{
		Root:      rootAbs,
		Dry:       *dry,
		AllowExec: *allowExec,
		Mode:      *mode,
		NoAICheck: *noai,
		From:      fromAbs,
		Out:       stdout,
		Err:       stderr,

		CounterJump: *counterJump,
	})
	ctx := context.Background()
	if set["rollback-to"] {
		return s.RollBack(ctx, *rollback)
	}
	return s.Switch(ctx, pos[0])
}
