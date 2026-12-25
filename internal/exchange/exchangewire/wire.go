package exchangewire

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/exchange/sandboxplan"
)

// MaxLine is the most bytes of one line, its newline included. A hello with
// two names of the longest length the name rule allows fits.
const MaxLine = 160

// MaxSizeDigits is the most digits of the number of a size line: the most
// that the collecting side's measure parser reads.
const MaxSizeDigits = sandboxplan.MaxMeasureDigits

// magic is the first word of every line, and version the second.
const (
	magic   = "ataniq-exchange"
	version = "1"
)

// ErrLine is the error for a line outside the forms of this package.
var ErrLine = errors.New("exchangewire: not a line of the protocol")

// ErrVersion is the error for a line that starts as a line of the protocol
// but carries another protocol number.
var ErrVersion = errors.New("exchangewire: another protocol number")

// ErrTooLong is the error of [ReadLine] when [MaxLine] bytes came without a
// newline.
var ErrTooLong = errors.New("exchangewire: no newline within the line limit")

// Mode is what a hello asks for.
type Mode string

// The modes of a hello.
const (
	// Measure asks for the size of the clone's object folder.
	Measure Mode = "measure"
	// Pack asks for git's stream.
	Pack Mode = "pack"
)

// Code is a word of one of the closed lists.
type Code string

// The serving codes, in the order of the checks of the serving side.
const (
	CodeVersion     Code = "version"
	CodeHello       Code = "hello"
	CodeProject     Code = "project"
	CodeAccount     Code = "account"
	CodeListener    Code = "listener"
	CodeView        Code = "view"
	CodeNetwork     Code = "network"
	CodeHostileTree Code = "hostile-tree"
	CodeSourceSize  Code = "source-size"
	CodeGit         Code = "git"
	CodeInternal    Code = "internal"
)

// The launcher codes.
const (
	CodeSocket   Code = "socket"
	CodeConnect  Code = "connect"
	CodePeer     Code = "peer"
	CodeNoAnswer Code = "no-answer"
	CodeReply    Code = "reply"
	CodeIdle     Code = "idle"
)

var serveCodes = []Code{
	CodeVersion, CodeHello, CodeProject, CodeAccount, CodeListener, CodeView,
	CodeNetwork, CodeHostileTree, CodeSourceSize, CodeGit, CodeInternal,
}

var launcherCodes = []Code{CodeSocket, CodeConnect, CodePeer, CodeNoAnswer, CodeReply, CodeIdle}

// ServeCodes returns the closed list of the serving codes.
func ServeCodes() []Code { return slices.Clone(serveCodes) }

// LauncherCodes returns the closed list of the launcher codes.
func LauncherCodes() []Code { return slices.Clone(launcherCodes) }

// IsServeCode reports whether c is a serving code.
func IsServeCode(c Code) bool { return slices.Contains(serveCodes, c) }

// IsLauncherCode reports whether c is a launcher code.
func IsLauncherCode(c Code) bool { return slices.Contains(launcherCodes, c) }

// Hello is the line the launcher sends.
type Hello struct {
	Mode    Mode
	Project string
	Role    string
}

// Kind is the form of an answer.
type Kind uint8

// The forms of an answer. The zero Kind is none of them.
const (
	KindOK Kind = 1 + iota
	KindSize
	KindRefused
)

// Answer is the line the serving side sends. Size is set for [KindSize]
// only and Code for [KindRefused] only.
type Answer struct {
	Kind Kind
	Size int64
	Code Code
}

// FormatHello returns the line of h. It refuses a mode outside the list, a
// name that does not pass the name rule, and a line longer than [MaxLine].
func FormatHello(h Hello) ([]byte, error) {
	if (h.Mode != Measure && h.Mode != Pack) || !sandboxplan.ValidName(h.Project) || !sandboxplan.ValidName(h.Role) {
		return nil, ErrLine
	}
	return finish(string(h.Mode), h.Project, h.Role)
}

// ParseHello reads one hello line. It returns [ErrVersion] for a line of
// another protocol number and [ErrLine] for every other line outside the
// form.
func ParseHello(line []byte) (Hello, error) {
	f, err := split(line)
	if err != nil {
		return Hello{}, err
	}
	if len(f) != 3 {
		return Hello{}, ErrLine
	}
	h := Hello{Mode: Mode(f[0]), Project: f[1], Role: f[2]}
	if (h.Mode != Measure && h.Mode != Pack) || !sandboxplan.ValidName(h.Project) || !sandboxplan.ValidName(h.Role) {
		return Hello{}, ErrLine
	}
	return h, nil
}

// FormatAnswer returns the line of a. It refuses a kind outside the list, a
// field set that the kind does not carry, a negative size or one of more than
// [MaxSizeDigits] digits, and a code that is not a serving code.
func FormatAnswer(a Answer) ([]byte, error) {
	switch {
	case a.Kind == KindOK && a.Size == 0 && a.Code == "":
		return finish("ok")
	case a.Kind == KindSize && a.Size >= 0 && a.Code == "" && len(strconv.FormatInt(a.Size, 10)) <= MaxSizeDigits:
		return finish("size", strconv.FormatInt(a.Size, 10))
	case a.Kind == KindRefused && a.Size == 0 && IsServeCode(a.Code):
		return finish("refused", string(a.Code))
	}
	return nil, ErrLine
}

// ParseAnswer reads one answer line. It returns [ErrVersion] for a line of
// another protocol number and [ErrLine] for every other line outside the
// forms, a refusal with a code outside the serving codes included.
func ParseAnswer(line []byte) (Answer, error) {
	f, err := split(line)
	if err != nil {
		return Answer{}, err
	}
	switch {
	case len(f) == 1 && f[0] == "ok":
		return Answer{Kind: KindOK}, nil
	case len(f) == 2 && f[0] == "size":
		n, ok := parseSize(f[1])
		if ok {
			return Answer{Kind: KindSize, Size: n}, nil
		}
	case len(f) == 2 && f[0] == "refused" && IsServeCode(Code(f[1])):
		return Answer{Kind: KindRefused, Code: Code(f[1])}, nil
	}
	return Answer{}, ErrLine
}

// ReadLine reads one line from r, one byte per read, so that no byte after
// the newline is taken. It returns the line with its newline. Without a
// newline within [MaxLine] bytes it returns the bytes read and
// [ErrTooLong]; when r fails first it returns the bytes read and r's error
// (io.EOF when r ended).
func ReadLine(r io.Reader) ([]byte, error) {
	line := make([]byte, 0, MaxLine)
	var b [1]byte
	empty := 0
	for len(line) < MaxLine {
		n, err := r.Read(b[:])
		if n == 1 {
			line = append(line, b[0])
			if b[0] == '\n' {
				return line, nil
			}
			empty = 0
		} else if empty++; empty > 100 {
			return line, io.ErrNoProgress
		}
		if err != nil {
			return line, err
		}
	}
	return line, ErrTooLong
}

// finish joins the words after the protocol number into a line and checks
// its length.
func finish(words ...string) ([]byte, error) {
	line := magic + " " + version + " " + strings.Join(words, " ") + "\n"
	if len(line) > MaxLine {
		return nil, ErrLine
	}
	return []byte(line), nil
}

// split checks the frame of a line (its length, its one newline at the end,
// the first word and the protocol number) and returns the words after the
// protocol number.
func split(line []byte) ([]string, error) {
	if len(line) == 0 || len(line) > MaxLine || line[len(line)-1] != '\n' || bytes.IndexByte(line, '\n') != len(line)-1 {
		return nil, ErrLine
	}
	f := strings.Split(string(line[:len(line)-1]), " ")
	if len(f) < 2 || f[0] != magic {
		return nil, ErrLine
	}
	if f[1] != version {
		if isNumber(f[1], 9) {
			return nil, ErrVersion
		}
		return nil, ErrLine
	}
	return f[2:], nil
}

// isNumber reports whether s is a decimal number of at most max digits, with
// no sign and no leading zero except for "0" itself.
func isNumber(s string, max int) bool {
	if s == "" || len(s) > max || (s[0] == '0' && len(s) > 1) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseSize reads the number of a size line.
func parseSize(s string) (int64, bool) {
	if !isNumber(s, MaxSizeDigits) {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}
