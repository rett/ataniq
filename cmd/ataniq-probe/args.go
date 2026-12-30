package main

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/leadsandbox/assert"
)

// Exit statuses of the command itself. An agent's own status is its own once
// it is executed; the probe's 95, 96, 97 and 98 mean nothing was started,
// except that the waiting parent of a new session passes the agent's status
// on.
const (
	// exitNotReleased: the inside mode was given a release descriptor, and it
	// reached end-of-file, broke off or did not match before a complete
	// release frame, or could not be read. Nothing was executed. It is a
	// status of its own so that a holder can tell a start it cancelled from a
	// failure to set the probe up.
	exitNotReleased = 95
	// exitWalk: the pass-through mode refused a bind source: the folder a
	// walk starts from could not be opened without following a link, or the
	// path beneath it is a link, is missing, is not what the walk names, lies
	// at a mount point or could not be walked by handle. Nothing was executed.
	// It is a status of its own so that a holder can tell a source that is not
	// what the plan binds from a failure to set the step up.
	exitWalk = 96
	// exitFailed: the inside checks did not pass; the agent is not started.
	exitFailed = 97
	// exitSetup: a usage error or any failure to do what the command is for
	// (read the spec, write the report, open a file, get the terminal,
	// execute the program). Nothing was executed.
	exitSetup = 98
)

// The command line.
const (
	// modePassFDs is the first argument of the pass-through mode. Anything
	// else is the inside mode.
	modePassFDs = "pass-fds"

	optSpec     = "--spec"
	optReportFD = "--report-fd"
	optRead     = "--read"
	optWrite    = "--write"
	optWalkDir  = "--walk-dir"
	optWalkFile = "--walk-file"
	optConnect  = "--connect"
	optEnd      = "--"

	// The managed modes' mode words are the first argument, like modePassFDs;
	// they are options so that no other mode accepts one by mistake.
	optManagedStart   = "--managed-start"
	optManagedPrepare = "--managed-prepare"
	optHookDir        = "--hook-dir"
	optInputs         = "--inputs"
	// optRecordings names the host layout's recordings folder, the start
	// mode's one optional option.
	optRecordings = "--recordings"

	// optReleaseFD is the optional release descriptor of the inside mode.
	optReleaseFD = "--release-fd"
	// optReleaseExpect is the binding the managed form of the release wait
	// expects, EPOCH:INTENT:DIGEST, only with --release-fd.
	optReleaseExpect = "--release-expect"
	// optStrictDeliveryV2 selects delivery before the bound release wait.
	optStrictDeliveryV2 = "--strict-delivery-v2"

	// minFD and maxFD bound every descriptor number given: 0 to 2 are the
	// standard streams, and the plan refuses a number above 1023.
	minFD = 3
	maxFD = 1023
	// maxPassFDs is the most descriptors the pass-through mode places, of
	// every kind together, and a hard cap. The launch plan asks for one per
	// bind row Ataniq supplies (23 in the bind table of the profile today),
	// one per extra placeholder of the tree (the profile allows 64), the
	// seccomp file and the report channel: 89 at most. 128 is the next power
	// of two, which leaves 39 for rows the table gains before the number has
	// to be looked at again, and stays far below the 1024 descriptors a
	// process usually may have open (the step holds two per walk for a
	// moment, and one per folder the walks start from).
	maxPassFDs = 128
	// maxWalkPath bounds how much of a walk's folder or path a message
	// repeats.
	maxWalkPath = 150
	// maxConnectPath bounds the path of the socket --connect names: PATH_MAX
	// is 4096 with its NUL byte.
	maxConnectPath = 4095
)

// usageError is a refused command line. Its text is one line, without the
// command name.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// quote shows an argument in a message, clipped.
func quote(s string) string { return quoteN(s, 60) }

// quoteN shows an argument in a message, clipped to n bytes.
func quoteN(s string, n int) string {
	if len(s) > n {
		s = s[:n] + "..."
	}
	return strconv.Quote(s)
}

// insideArgs is the command line of the inside mode.
type insideArgs struct {
	// Spec is the absolute path of the spec file.
	Spec string
	// ReportFD is the descriptor the report line is written to.
	ReportFD int
	// Agent is the argument vector of the agent: Agent[0] is an absolute
	// path and is executed.
	Agent []string
	// ReleaseFD is the descriptor the release frame is read from, or 0 when
	// none is given (0 is never a valid number here): then the agent is
	// started at once after a report that passes.
	ReleaseFD int
	// Expect is the binding --release-expect gave, or nil when it was not
	// given: then the release descriptor is a pipe or a FIFO and the frame is
	// version 1. With it the release descriptor is the gate connection and the
	// frame is the bound one. The spec supplies none of it.
	Expect *assert.ReleaseBinding
	// StrictDeliveryV2 requires delivery on the bound gate before release.
	StrictDeliveryV2 bool
}

// parseInside reads the arguments after the program name:
//
//	--spec PATH --report-fd N [--release-fd M [--release-expect EPOCH:INTENT:DIGEST [--strict-delivery-v2]]] -- AGENT ARGV...
//
// strictly. --spec and --report-fd are required once, --release-fd is
// optional and given at most once, --release-expect is optional, given at
// most once and only with --release-fd (its value is read by
// assert.ParseReleaseBinding). --strict-delivery-v2 is allowed once with
// --release-expect. The options come in any order. The
// spec path is absolute, N and M are 3 to 1023 (decimal digits only, no
// leading zero), M differs from N, the agent argument vector is not empty and
// its first element is an absolute path. An unknown option, a missing value,
// a missing "--" and anything else is a *usageError.
func parseInside(args []string) (insideArgs, error) {
	var a insideArgs
	var haveSpec, haveFD, haveRelease, haveExpect bool
	end := -1
	for i := 0; i < len(args) && end < 0; i++ {
		switch args[i] {
		case optEnd:
			end = i
		case optStrictDeliveryV2:
			if a.StrictDeliveryV2 {
				return a, usagef("%s is given twice", optStrictDeliveryV2)
			}
			a.StrictDeliveryV2 = true
		case optSpec, optReportFD, optReleaseFD, optReleaseExpect:
			opt := args[i]
			if i+1 >= len(args) || args[i+1] == optEnd {
				return a, usagef("%s needs a value", opt)
			}
			i++
			val := args[i]
			if opt == optSpec {
				if haveSpec {
					return a, usagef("%s is given twice", opt)
				}
				if !absolute(val) {
					return a, usagef("%s must be an absolute path, not %s", opt, quote(val))
				}
				a.Spec, haveSpec = val, true
				continue
			}
			if opt == optReleaseExpect {
				if haveExpect {
					return a, usagef("%s is given twice", opt)
				}
				b, err := assert.ParseReleaseBinding(val)
				if err != nil {
					return a, usagef("%s %s: %v", opt, quote(val), err)
				}
				a.Expect, haveExpect = &b, true
				continue
			}
			if opt == optReleaseFD {
				if haveRelease {
					return a, usagef("%s is given twice", opt)
				}
				n, err := parseFD(val)
				if err != nil {
					return a, usagef("%s %s: %v", opt, quote(val), err)
				}
				a.ReleaseFD, haveRelease = n, true
				continue
			}
			if haveFD {
				return a, usagef("%s is given twice", opt)
			}
			n, err := parseFD(val)
			if err != nil {
				return a, usagef("%s %s: %v", opt, quote(val), err)
			}
			a.ReportFD, haveFD = n, true
		default:
			if strings.HasPrefix(args[i], "-") {
				return a, usagef("unknown option %s", quote(args[i]))
			}
			return a, usagef("unexpected argument %s before %s", quote(args[i]), optEnd)
		}
	}
	switch {
	case !haveSpec:
		return a, usagef("%s is required", optSpec)
	case !haveFD:
		return a, usagef("%s is required", optReportFD)
	case end < 0:
		return a, usagef("%s and the agent command are required after the options", optEnd)
	case haveExpect && !haveRelease:
		return a, usagef("%s needs %s", optReleaseExpect, optReleaseFD)
	case a.StrictDeliveryV2 && !haveExpect:
		return a, usagef("%s needs %s", optStrictDeliveryV2, optReleaseExpect)
	case haveRelease && a.ReleaseFD == a.ReportFD:
		return a, usagef("the release descriptor must differ from the report descriptor")
	}
	agent := args[end+1:]
	if err := checkProgram("agent", agent); err != nil {
		return a, err
	}
	a.Agent = append([]string(nil), agent...)
	return a, nil
}

// checkProgram says argv can be executed: not empty, and a first element that
// is an absolute path (the probe never looks a program up in PATH).
func checkProgram(what string, argv []string) error {
	if len(argv) == 0 {
		return usagef("the %s command is empty", what)
	}
	if !absolute(argv[0]) {
		return usagef("the %s path must be absolute, not %s", what, quote(argv[0]))
	}
	return nil
}

func absolute(p string) bool { return strings.HasPrefix(p, "/") }

// parseFD reads a descriptor number: decimal digits only (no sign, no space,
// no leading "+", no leading zero), 3 to 1023.
func parseFD(s string) (int, error) {
	if s == "" || len(s) > 4 || (len(s) > 1 && s[0] == '0') {
		return 0, fmt.Errorf("is not a descriptor number from %d to %d", minFD, maxFD)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("is not a descriptor number from %d to %d", minFD, maxFD)
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < minFD || n > maxFD {
		return 0, fmt.Errorf("is not a descriptor number from %d to %d", minFD, maxFD)
	}
	return n, nil
}

// fdFile is one file the pass-through mode opens: --read or --write FD=PATH.
type fdFile struct {
	FD    int
	Path  string
	Write bool
}

// fdWalk is one bind source the pass-through mode walks by handle:
// --walk-dir or --walk-file FD ROOT REL.
type fdWalk struct {
	FD int
	// Root is the folder the walk starts from, opened by name: absolute and
	// clean.
	Root string
	// Rel is the path of the source beneath Root: relative and clean, without
	// "..", and "." only for a folder that is Root itself.
	Rel string
	// Dir says the source must be a folder; else it must be a regular file.
	Dir bool
}

// option is the option that names the walk.
func (w fdWalk) option() string {
	if w.Dir {
		return optWalkDir
	}
	return optWalkFile
}

// fdConnect is the gate connection the pass-through mode makes:
// --connect FD,FD2 DEV:INO PATH. The connection is placed at FD and at FD2.
type fdConnect struct {
	FD, FD2 int
	// Dev and Ino are the device and inode, in the decimal form of st_dev and
	// st_ino, that the socket at Path must have.
	Dev, Ino uint64
	// Path is the socket's path: absolute and clean, and not "/", so that its
	// last element is one plain name.
	Path string
}

// passArgs is the command line of the pass-through mode.
type passArgs struct {
	Files []fdFile
	Walks []fdWalk
	// Connect is the gate connection, or nil when none is asked for.
	Connect *fdConnect
	// Command is the argument vector executed: Command[0] is an absolute
	// path.
	Command []string
}

// count is how many descriptors the command line asks for, the two of the
// gate connection included.
func (a passArgs) count() int {
	n := len(a.Walks) + len(a.Files)
	if a.Connect != nil {
		n += 2
	}
	return n
}

// targets are the descriptor numbers the command line asks for, the walks
// first, as they are opened, then the files, then the two of the gate
// connection.
func (a passArgs) targets() []int {
	out := make([]int, 0, a.count())
	for _, w := range a.Walks {
		out = append(out, w.FD)
	}
	for _, f := range a.Files {
		out = append(out, f.FD)
	}
	if a.Connect != nil {
		out = append(out, a.Connect.FD, a.Connect.FD2)
	}
	return out
}

// parsePassFDs reads the arguments after "pass-fds":
//
//	[--read FD=PATH]... [--write FD=PATH]... [--walk-dir FD ROOT REL]... [--walk-file FD ROOT REL]... [--connect FD,FD2 DEV:INO PATH] -- COMMAND ARGV...
//
// strictly. Options may come in any order. FD is 3 to 1023 and each at most
// once, whatever the option; PATH is absolute; ROOT is absolute and clean; REL
// is relative and clean, without "..", and "." only with --walk-dir; --connect
// is given at most once and counts two descriptors, its FD and FD2; there are
// at most 128 descriptors in all; COMMAND is an absolute path. Anything else
// is a *usageError.
func parsePassFDs(args []string) (passArgs, error) {
	var a passArgs
	seen := map[int]bool{}
	end := -1
	for i := 0; i < len(args) && end < 0; i++ {
		switch args[i] {
		case optEnd:
			end = i
		case optWalkDir, optWalkFile:
			opt := args[i]
			if i+3 >= len(args) || args[i+1] == optEnd || args[i+2] == optEnd || args[i+3] == optEnd {
				return a, usagef("%s needs three values: FD ROOT REL", opt)
			}
			w, err := parseWalk(opt, args[i+1], args[i+2], args[i+3])
			if err != nil {
				return a, err
			}
			i += 3
			if seen[w.FD] {
				return a, usagef("descriptor %d is given twice", w.FD)
			}
			if a.count() >= maxPassFDs {
				return a, usagef("more than %d descriptors", maxPassFDs)
			}
			seen[w.FD] = true
			a.Walks = append(a.Walks, w)
		case optRead, optWrite:
			opt := args[i]
			if i+1 >= len(args) || args[i+1] == optEnd {
				return a, usagef("%s needs a value of the form FD=PATH", opt)
			}
			i++
			f, err := parseFDFile(opt, args[i])
			if err != nil {
				return a, err
			}
			if seen[f.FD] {
				return a, usagef("descriptor %d is given twice", f.FD)
			}
			if a.count() >= maxPassFDs {
				return a, usagef("more than %d descriptors", maxPassFDs)
			}
			seen[f.FD] = true
			a.Files = append(a.Files, f)
		case optConnect:
			if a.Connect != nil {
				return a, usagef("%s is given twice", optConnect)
			}
			if i+3 >= len(args) || args[i+1] == optEnd || args[i+2] == optEnd || args[i+3] == optEnd {
				return a, usagef("%s needs three values: FD,FD2 DEV:INO PATH", optConnect)
			}
			c, err := parseConnect(args[i+1], args[i+2], args[i+3])
			if err != nil {
				return a, err
			}
			i += 3
			for _, fd := range []int{c.FD, c.FD2} {
				if seen[fd] {
					return a, usagef("descriptor %d is given twice", fd)
				}
			}
			if a.count()+2 > maxPassFDs {
				return a, usagef("more than %d descriptors", maxPassFDs)
			}
			seen[c.FD], seen[c.FD2] = true, true
			a.Connect = &c
		default:
			if strings.HasPrefix(args[i], "-") {
				return a, usagef("unknown option %s", quote(args[i]))
			}
			return a, usagef("unexpected argument %s before %s", quote(args[i]), optEnd)
		}
	}
	if end < 0 {
		return a, usagef("%s and the command are required after the options", optEnd)
	}
	cmd := args[end+1:]
	if err := checkProgram("command", cmd); err != nil {
		return a, err
	}
	a.Command = append([]string(nil), cmd...)
	return a, nil
}

func parseFDFile(opt, val string) (fdFile, error) {
	num, path, ok := strings.Cut(val, "=")
	if !ok {
		return fdFile{}, usagef("%s %s: the form is FD=PATH", opt, quote(val))
	}
	fd, err := parseFD(num)
	if err != nil {
		return fdFile{}, usagef("%s %s: the descriptor %v", opt, quote(val), err)
	}
	if !absolute(path) {
		return fdFile{}, usagef("%s %s: the path must be absolute", opt, quote(val))
	}
	return fdFile{FD: fd, Path: path, Write: opt == optWrite}, nil
}

// parseConnect reads the three values of --connect. The path is checked as
// text only: what it names is looked at when the connection is made.
func parseConnect(nums, id, sock string) (fdConnect, error) {
	if strings.Count(nums, ",") != 1 {
		return fdConnect{}, usagef("%s %s: the descriptors have the form FD,FD2", optConnect, quote(nums))
	}
	n1, n2, _ := strings.Cut(nums, ",")
	var c fdConnect
	var err1, err2 error
	c.FD, err1 = parseFD(n1)
	c.FD2, err2 = parseFD(n2)
	if err1 != nil {
		return fdConnect{}, usagef("%s %s: the first descriptor %v", optConnect, quote(nums), err1)
	}
	if err2 != nil {
		return fdConnect{}, usagef("%s %s: the second descriptor %v", optConnect, quote(nums), err2)
	}
	if c.FD == c.FD2 {
		return fdConnect{}, usagef("%s %s: the two descriptors must differ", optConnect, quote(nums))
	}
	dev, ino, ok := strings.Cut(id, ":")
	if !ok || strings.Contains(ino, ":") {
		return fdConnect{}, usagef("%s %s: the identity has the form DEV:INO", optConnect, quote(id))
	}
	if c.Dev, ok = parseDecimal64(dev, true); !ok {
		return fdConnect{}, usagef("%s %s: the device is not a decimal number of 64 bits without a leading zero", optConnect, quote(id))
	}
	if c.Ino, ok = parseDecimal64(ino, false); !ok {
		return fdConnect{}, usagef("%s %s: the inode is not a decimal number of 64 bits, above 0, without a leading zero", optConnect, quote(id))
	}
	if !absolute(sock) || path.Clean(sock) != sock || sock == "/" || len(sock) > maxConnectPath {
		return fdConnect{}, usagef("%s %s: the path must be absolute and clean, not \"/\", and at most %d bytes", optConnect, quote(sock), maxConnectPath)
	}
	c.Path = sock
	return c, nil
}

// parseDecimal64 reads a number of 64 bits: decimal digits only (strconv
// refuses a sign and a space), at most 20, no leading zero except the single
// digit 0, which only zeroOK allows.
func parseDecimal64(s string, zeroOK bool) (uint64, bool) {
	if s == "" || len(s) > 20 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil && (n != 0 || zeroOK)
}

// parseWalk reads the three values of --walk-dir or --walk-file. The paths are
// checked as text only: what they name is looked at when the walk is made.
func parseWalk(opt, num, root, rel string) (fdWalk, error) {
	fd, err := parseFD(num)
	if err != nil {
		return fdWalk{}, usagef("%s %s: the descriptor %v", opt, quote(num), err)
	}
	w := fdWalk{FD: fd, Root: root, Rel: rel, Dir: opt == optWalkDir}
	if !absolute(root) || path.Clean(root) != root {
		return fdWalk{}, usagef("%s %d: the folder %s must be an absolute, clean path", opt, fd, quote(root))
	}
	switch {
	case rel == "" || absolute(rel):
		return fdWalk{}, usagef("%s %d: the path %s must be relative to the folder", opt, fd, quote(rel))
	case rel == ".":
		if !w.Dir {
			return fdWalk{}, usagef("%s %d: the path \".\" names the folder, not a file", opt, fd)
		}
	case path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../"):
		// A clean relative path holds ".." only at its start.
		return fdWalk{}, usagef("%s %d: the path %s must be clean and must not leave the folder", opt, fd, quote(rel))
	}
	return w, nil
}

// managedStartArgs is the command line of the start mode.
type managedStartArgs struct {
	// HookDir is the hook folder of the launch: absolute and clean. Whether
	// its last element is a stem under a folder named hook is judged by
	// sandboxstart.LaunchFolderOf, which the mode asks next.
	HookDir string
	// Inputs is the path of root's inputs file: absolute and clean, ending in
	// <project>/<name>.json. The project and the name are judged by the
	// sequence.
	Inputs string
	// Recordings is the host layout's folder of the leads' recordings, a
	// holder path of the start (WorkloadConfig.RecordingsDir): absolute and
	// clean, or "" when the command line does not name one.
	Recordings string
}

// managedPrepareArgs is the command line of the prepare mode.
type managedPrepareArgs struct {
	Inputs string
}

// parseManagedStart reads the arguments after the program name:
//
//	--managed-start --hook-dir HOOKDIR [--recordings DIR] --inputs INPUTS
//
// strictly: the options come in any order, each once, and nothing else
// follows (no "--", no positional argument, no other option, no second mode
// word). A value that is missing, or starts with "--", is refused. Every path
// is absolute and clean and not "/", and INPUTS ends in
// <project>/<name>.json below a folder. Anything else is a *usageError.
//
// --recordings is optional here, and absent means no folder: the parser does
// not need to require it, because the holder names the folder from its own
// layout and refuses a start whose starter's holder paths are not its own, so
// a start in which only one half names the folder is refused by that
// comparison before the workload runs. The launcher always names it.
func parseManagedStart(args []string) (managedStartArgs, error) {
	var a managedStartArgs
	vals, err := parseManagedOptions(args, optManagedStart, []string{optRecordings}, optHookDir, optRecordings, optInputs)
	if err != nil {
		return a, err
	}
	a.HookDir, a.Inputs, a.Recordings = vals[optHookDir], vals[optInputs], vals[optRecordings]
	return a, nil
}

// parseManagedPrepare reads the arguments after the program name:
//
//	--managed-prepare --inputs INPUTS
//
// with the same rules as parseManagedStart; --hook-dir and --recordings are
// refused here.
func parseManagedPrepare(args []string) (managedPrepareArgs, error) {
	vals, err := parseManagedOptions(args, optManagedPrepare, nil, optInputs)
	return managedPrepareArgs{Inputs: vals[optInputs]}, err
}

// parseManagedOptions reads mode and then each of the options once, each with
// one value, and checks the values as text. Every option of opts is required
// but those in optional, which may be absent.
func parseManagedOptions(args []string, mode string, optional []string, opts ...string) (map[string]string, error) {
	if len(args) == 0 || args[0] != mode {
		return nil, usagef("the first argument must be %s", mode)
	}
	vals := map[string]string{}
	for i := 1; i < len(args); i++ {
		opt := args[i]
		if !slices.Contains(opts, opt) {
			if strings.HasPrefix(opt, "-") {
				return nil, usagef("unknown option %s", quote(opt))
			}
			return nil, usagef("unexpected argument %s", quote(opt))
		}
		if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
			return nil, usagef("%s needs a value", opt)
		}
		i++
		if _, dup := vals[opt]; dup {
			return nil, usagef("%s is given twice", opt)
		}
		vals[opt] = args[i]
	}
	for _, opt := range opts {
		v, ok := vals[opt]
		switch {
		case !ok && slices.Contains(optional, opt):
			continue
		case !ok:
			return nil, usagef("%s is required", opt)
		case !absolute(v) || path.Clean(v) != v || v == "/":
			return nil, usagef("%s must be an absolute, clean path other than \"/\", not %s", opt, quote(v))
		case opt == optInputs && !inputsShape(v):
			return nil, usagef("%s must end in PROJECT/NAME.json below a folder, not %s", opt, quote(v))
		}
	}
	return vals, nil
}

// inputsShape says p, absolute and clean, has a folder, then a project and a
// name that ends in .json with something before it. That is the text only:
// the project's grammar and the lead role are the sequence's to judge.
func inputsShape(p string) bool {
	elems := strings.Split(p[1:], "/")
	if len(elems) < 3 {
		return false
	}
	name := elems[len(elems)-1]
	return len(name) > len(".json") && strings.HasSuffix(name, ".json")
}
