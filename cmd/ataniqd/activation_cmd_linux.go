package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
)

// This file is the owner's two read-only commands of the managed activation
// record: activation draft, which prints the unsigned record of this host for
// the owner to compare and sign, and activation check, which reads the
// installed record and prints one line the owner compares with the hash noted
// when signing. Neither writes a file, takes a lock, opens a socket or starts
// anything.

const activationUsage = `ataniqd activation draft [--config CONFIG] --project P [--project P]...
           --phase 1|2 --epoch N --release NAME --profile-digest HEX
           [--profile-digest HEX]... --report-digest HEX
           --provider PACK=BUILD [--provider PACK=BUILD]...
       ataniqd activation check`

// The exit codes of activation check beyond 0 (a valid record) and 2 (usage).
const (
	exitActivationOff     = 3
	exitActivationInvalid = 4
)

// maxExeBytes is the longest executable activation draft hashes.
const maxExeBytes = 1 << 30

// draftReminder is the line activation draft writes to standard error after
// the hash: the draft comes from this host, so nothing in it is trusted yet.
const draftReminder = "unsigned draft from this host: compare every member with its own source before you sign"

// activationReader is the reader of the installed record: the seam of app, or
// the production reader, which is activation.Load and nothing else.
func (a *app) activationReader() func() activation.State {
	if a.loadActivation != nil {
		return a.loadActivation
	}
	return activation.Load
}

// exeHasher hashes an executable: the seam of app, or hashExecutable.
func (a *app) exeHasher() func(string) (string, error) {
	if a.hashExe != nil {
		return a.hashExe
	}
	return hashExecutable
}

// wallClock is the clock of a draft's signed_at: the seam of app, or the
// real one.
func (a *app) wallClock() func() time.Time {
	if a.now != nil {
		return a.now
	}
	return time.Now
}

// effectiveUID is the effective user: the seam of app, or the process's.
func (a *app) effectiveUID() func() int {
	if a.geteuid != nil {
		return a.geteuid
	}
	return os.Geteuid
}

// hashExecutable returns the lower hex SHA-256 of the regular file at path,
// opened without following a link and read through its descriptor, of at
// most maxExeBytes.
func hashExecutable(path string) (string, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == unix.ENOENT {
		return "", os.ErrNotExist
	}
	if err != nil {
		return "", errors.New("missing, not openable, or a symlink")
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return "", errors.New("not readable")
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return "", errors.New("not a regular file")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxExeBytes+1))
	if err != nil {
		return "", errors.New("not readable")
	}
	if n > maxExeBytes {
		return "", fmt.Errorf("over %d bytes", maxExeBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// activationCmd runs "ataniqd activation draft|check".
func (a *app) activationCmd(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "draft":
			return a.activationDraft(args[1:])
		case "check":
			return a.activationCheck(args[1:])
		case "set-builds":
			return a.activationSetBuilds(args[1:])
		}
	}
	fmt.Fprintln(a.stderr, "usage:", activationUsage)
	return leaddaemon.ExitUsage
}

// draftFlags are the typed inputs of activation draft. None has a default but
// --config: no project, phase, epoch, release, profile, report or provider is
// ever guessed.
type draftFlags struct {
	config, release, report          string
	configSet, releaseSet, reportSet bool
	projects, profiles               []string
	phase                            int
	epoch                            uint64
	providers                        []activation.Provider
}

// once is a flag that may be given once.
func once(fs *flag.FlagSet, name, help string, set *bool, dst *string) {
	fs.Func(name, help, func(s string) error {
		if *set {
			return fmt.Errorf("--%s is given more than once", name)
		}
		*set, *dst = true, s
		return nil
	})
}

// list is a flag that may be given many times, each value once.
func list(fs *flag.FlagSet, name, help string, dst *[]string) {
	fs.Func(name, help, func(s string) error {
		if slices.Contains(*dst, s) {
			return fmt.Errorf("--%s: the same value is given twice", name)
		}
		*dst = append(*dst, s)
		return nil
	})
}

func (d *draftFlags) define(fs *flag.FlagSet) {
	once(fs, "config", "the managed configuration (default the layout's)", &d.configSet, &d.config)
	list(fs, "project", "a project of the scope, under the home's ledger authority", &d.projects)
	fs.Func("phase", "the phase, 1 or 2", func(s string) error {
		if d.phase != 0 {
			return errors.New("--phase is given more than once")
		}
		if s != "1" && s != "2" {
			return errors.New("--phase must be 1 or 2")
		}
		d.phase = int(s[0] - '0')
		return nil
	})
	fs.Func("epoch", "the activation epoch, a decimal of at least 1", func(s string) error {
		if d.epoch != 0 {
			return errors.New("--epoch is given more than once")
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || n < 1 || s != strconv.FormatUint(n, 10) {
			return errors.New("--epoch must be a decimal of at least 1, without sign or leading zero")
		}
		d.epoch = n
		return nil
	})
	once(fs, "release", "the release name", &d.releaseSet, &d.release)
	list(fs, "profile-digest", "a qualified sandbox profile digest", &d.profiles)
	once(fs, "report-digest", "the digest of the verified probe report", &d.reportSet, &d.report)
	fs.Func("provider", "a provider pack and the build qualified for it, PACK=BUILD", func(s string) error {
		pack, build, ok := strings.Cut(s, "=")
		if !ok || strings.Contains(build, "=") {
			return errors.New("--provider must be PACK=BUILD, with one =")
		}
		p := activation.Provider{Pack: pack, Build: build}
		if slices.Contains(d.providers, p) {
			return errors.New("--provider: the same value is given twice")
		}
		d.providers = append(d.providers, p)
		return nil
	})
}

// missing names the first typed flag that was not given, or "".
func (d *draftFlags) missing() string {
	for _, f := range []struct {
		name  string
		given bool
	}{
		{"--project", len(d.projects) > 0}, {"--phase", d.phase != 0}, {"--epoch", d.epoch != 0},
		{"--release", d.releaseSet}, {"--profile-digest", len(d.profiles) > 0}, {"--report-digest", d.reportSet},
		{"--provider", len(d.providers) > 0},
	} {
		if !f.given {
			return f.name
		}
	}
	return ""
}

// draftBuilds hashes only the named files. Only a missing render executable
// is optional. A symlink or unreadable file is always a drafting error.
func draftBuilds(l hostlayout.Layout, release string, hash func(string) (string, error)) (activation.Builds, error) {
	b := activation.Builds{Release: release}
	for _, exe := range []struct {
		name     string
		sum      *string
		optional bool
	}{
		{l.DaemonExe, &b.Ataniqd, false}, {l.HolderExe, &b.Holder, false},
		{l.LauncherExe, &b.Launcher, false}, {l.ProbeExe, &b.Probe, false},
		{l.HookExe, &b.Hook, false}, {l.HomeExe, &b.Home, false},
		{l.RenderExe, &b.Render, true}, {l.RenderWitnessExe, &b.RenderWitness, true},
	} {
		sum, err := hash(filepath.Join(l.LibDir, exe.name))
		if errors.Is(err, os.ErrNotExist) {
			if exe.optional {
				continue
			}
			err = errors.New("missing, not openable, or a symlink")
		}
		if err != nil {
			return activation.Builds{}, fmt.Errorf("executable %s: %w", exe.name, err)
		}
		*exe.sum = sum
	}
	if (b.Render == "") != (b.RenderWitness == "") {
		return activation.Builds{}, errors.New("incomplete-render-pair: expected both ataniq-render and ataniq-render-witness")
	}
	return b, nil
}

// activationDraft runs "ataniqd activation draft": it reads the managed
// configuration once and hashes the six executables and optional render pair, and
// nothing else, and prints the record file the owner signs.
func (a *app) activationDraft(args []string) int {
	var d draftFlags
	fs := flag.NewFlagSet("ataniqd activation draft", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	fs.Usage = func() { fmt.Fprintln(a.stderr, "usage:", activationUsage) }
	d.define(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return leaddaemon.ExitOK
		}
		return leaddaemon.ExitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(a.stderr, "ataniqd activation draft: unexpected argument %q\n", leaddaemon.SafeText(fs.Arg(0)))
		fs.Usage()
		return leaddaemon.ExitUsage
	}
	if name := d.missing(); name != "" {
		fmt.Fprintf(a.stderr, "ataniqd activation draft: %s is required; it has no default\n", name)
		return leaddaemon.ExitUsage
	}
	if !d.configSet {
		d.config = hostlayout.Current().ManagedConfig
	}
	if !managedConfigPath(d.config) {
		fmt.Fprintln(a.stderr, "ataniqd activation draft: --config must be a clean absolute path, not the root")
		return leaddaemon.ExitUsage
	}
	if a.effectiveUID()() == 0 {
		fmt.Fprintln(a.stderr, "ataniqd activation draft: refusing to draft as root; run it as the daemon user")
		return leaddaemon.ExitConfig
	}
	if hostlayout.Mode != "release" {
		fmt.Fprintln(a.stderr, "ataniqd activation draft: in a dev launch build the waiver is written by hand")
		return leaddaemon.ExitUsage
	}
	cfg, err := a.managedConfigReader()(d.config)
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd activation draft: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitConfig
	}
	builds, err := draftBuilds(hostlayout.Current(), d.release, a.exeHasher())
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd activation draft: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitConfig
	}
	scope := make([]activation.Scope, 0, len(d.projects))
	for _, p := range slices.Sorted(slices.Values(d.projects)) {
		scope = append(scope, activation.Scope{Home: cfg.Home.Ledger.Authority, Project: p})
	}
	providers := slices.SortedFunc(slices.Values(d.providers), func(p, q activation.Provider) int {
		if c := strings.Compare(p.Pack, q.Pack); c != 0 {
			return c
		}
		return strings.Compare(p.Build, q.Build)
	})
	file, err := activation.Encode(activation.Record{
		Format:          activation.Format,
		Schema:          activation.Schema,
		ActivationEpoch: d.epoch,
		Instance:        cfg.Instance,
		Home: activation.Home{
			KeyID:       homegate.KeyID(cfg.Home.PublicKey),
			LedgerID:    cfg.Home.Ledger.LedgerID,
			Store:       cfg.Home.Ledger.Store,
			Incarnation: cfg.Home.Ledger.Incarnation,
		},
		Witness: activation.Witness{
			Slot:            cfg.Witness.Slot,
			SlotEpoch:       cfg.Witness.SlotEpoch,
			PublicKeySHA256: activation.WitnessKeySHA256(cfg.Witness.PublicKey),
		},
		Scope:          scope,
		Phase:          d.phase,
		Builds:         builds,
		ProfileDigests: slices.Sorted(slices.Values(d.profiles)),
		ReportDigest:   d.report,
		Providers:      providers,
		SignedAt:       a.wallClock()().UTC().Format("2006-01-02T15:04:05Z"),
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd activation draft: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitConfig
	}
	if _, err := a.stdout.Write(file); err != nil {
		fmt.Fprintf(a.stderr, "ataniqd activation draft: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitFailure
	}
	fmt.Fprintf(a.stderr, "sha256 %x\n%s\n", sha256.Sum256(file), draftReminder)
	if builds.Render == "" {
		fmt.Fprintln(a.stderr, "note: both render executables are absent. Render services and the anchor relay will refuse to start under this record.")
	}
	return leaddaemon.ExitOK
}

// activationCheck runs "ataniqd activation check": it reads the installed
// record once and prints one line.
func (a *app) activationCheck(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(a.stderr, "usage:", activationUsage)
		return leaddaemon.ExitUsage
	}
	line, code := activationLine(a.activationReader()())
	fmt.Fprintln(a.stdout, line)
	return code
}

// activationLine is what activation check prints for st, and its exit code.
// Only a complete Valid state prints ok: its sha256 is the hash of the
// record's file bytes, which Encode of the verified record makes again (the
// reader proved the file equal to them), never of a re-read of the file.
func activationLine(st activation.State) (string, int) {
	switch st.Status {
	case activation.Valid:
		if st.Verified == nil {
			return invalidLine("the reader returned no verified record")
		}
		file, err := activation.Encode(st.Verified.Record)
		if err != nil {
			return invalidLine(err.Error())
		}
		words, err := digestWords(st.Verified.Digest)
		if err != nil {
			return invalidLine(err.Error())
		}
		return fmt.Sprintf("activation ok epoch %d sha256 %x digest %s",
			st.Verified.Record.ActivationEpoch, sha256.Sum256(file), words), leaddaemon.ExitOK
	case activation.Off:
		return "activation off reason absent", exitActivationOff
	}
	detail := "no reason given"
	if st.Reason != nil {
		detail = st.Reason.Detail
		if detail == "" {
			detail = string(st.Reason.Reason)
		}
	}
	return invalidLine(detail)
}

func invalidLine(detail string) (string, int) {
	return "activation invalid reason " + leaddaemon.SafeText(detail), exitActivationInvalid
}

// digestWordCount is the number of words of the digest, as of the seat
// fingerprint.
const digestWordCount = 8

// digestWords is the activation digest as the owner reads it: the words of the
// seat's word list for the first eight bytes of the digest, lower case, one
// space apart, the rule of the seat fingerprint.
func digestWords(digest string) (string, error) {
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != sha256.Size || hex.EncodeToString(b) != digest {
		return "", errors.New("the activation digest is not 64 lower hex")
	}
	words := make([]string, digestWordCount)
	for i := range words {
		words[i] = strings.ToLower(digestWordList[b[i]])
	}
	return strings.Join(words, " "), nil
}

// digestWordList is the seat fingerprint's 256 words (seatpair.WordList), the
// word of byte b at index b. It is a copy: no file of this command that is
// built without the owner channel's tag may import a package under
// internal/approval (owner_imports_test.go), so the command cannot read the
// list from seatpair. TestActivationCmd/DigestWordsRule holds the copy equal
// to the list of seatpair's source, word for word.
var digestWordList = [256]string{
	"acorn", "almond", "anchor", "anvil", "apple", "arrow", "aspen", "atlas",
	"aurora", "badge", "baker", "bamboo", "banjo", "banner", "barley", "barn",
	"basil", "basket", "beach", "beaver", "beetle", "bell", "berry", "birch",
	"bison", "blade", "boat", "bottle", "breeze", "brick", "bridge", "bronze",
	"brook", "bubble", "bucket", "cabin", "cactus", "camel", "candle",
	"canoe", "canyon", "carpet", "cashew", "castle", "cavern", "cedar",
	"celery", "cello", "chair", "chalk", "cherry", "chisel", "citrus",
	"cliff", "clock", "cloud", "clover", "coast", "cobalt", "cocoa", "comet",
	"condor", "copper", "coral", "cotton", "cougar", "crane", "crayon",
	"creek", "daisy", "delta", "desert", "dragon", "drift", "dune", "dusk",
	"eagle", "easel", "elbow", "ember", "fabric", "falcon", "fern", "fiddle",
	"field", "finch", "flame", "flask", "fleet", "flint", "flute", "forest",
	"fossil", "frost", "fudge", "galaxy", "garden", "garlic", "gecko",
	"geyser", "globe", "goblet", "gopher", "gravel", "guitar", "harbor",
	"harp", "hawk", "hazel", "hedge", "heron", "hippo", "honey", "horse",
	"iguana", "island", "ivory", "jacket", "jaguar", "jester", "jigsaw",
	"jungle", "kayak", "kettle", "kite", "kiwi", "koala", "ladder", "lagoon",
	"lake", "lark", "latte", "leaf", "lemon", "lentil", "lily", "lizard",
	"llama", "lotus", "magnet", "magpie", "mallet", "mango", "maple",
	"marble", "marsh", "mason", "meadow", "mint", "mirror", "mocha", "monkey",
	"moose", "mosaic", "nectar", "needle", "nickel", "nugget", "nutmeg",
	"oasis", "ocean", "olive", "onion", "onyx", "opal", "orange", "orbit",
	"orchid", "otter", "oyster", "paddle", "pagoda", "palm", "panda",
	"pebble", "pencil", "pepper", "petal", "piano", "pickle", "pigeon",
	"pine", "pixel", "planet", "plaza", "plum", "pond", "poppy", "prism",
	"pulley", "puma", "puzzle", "quail", "quartz", "quiver", "rabbit",
	"radish", "ranch", "raven", "reef", "rhino", "ribbon", "ripple", "river",
	"robin", "rocket", "ruby", "rudder", "sailor", "salmon", "sand", "scarf",
	"sesame", "shadow", "shark", "sheep", "shovel", "silver", "skate",
	"snail", "sponge", "sprout", "spruce", "squid", "stamp", "summit",
	"sunset", "swan", "tackle", "tiger", "timber", "tomato", "torch", "tower",
	"trail", "trout", "tulip", "tundra", "tunnel", "turtle", "valley",
	"vault", "velvet", "violet", "wagon", "walnut", "walrus", "whale",
	"wheat", "whisk", "window", "winter", "wolf", "yogurt", "zebra", "zipper",
}
