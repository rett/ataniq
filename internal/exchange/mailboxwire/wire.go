package mailboxwire

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/exchange/wireline"
)

// MaxLine is the most bytes of one line, its newline included. A hello with
// two names of the longest length the name rule allows fits.
const MaxLine = 256

// The lengths of the hex words of a hello.
const (
	NonceLen  = 32
	SHA256Len = 64
)

// MaxNumber is the highest number of a file: the highest of 8 digits.
const MaxNumber = 99_999_999

// ErrLine is the error for a line outside the forms of this package.
var ErrLine = errors.New("mailboxwire: not a line of the protocol")

// ErrVersion is the error for a line that starts as a line of the protocol
// but carries another protocol number.
var ErrVersion = errors.New("mailboxwire: another protocol number")

// ErrTooLong is the error of [ReadLine] when [MaxLine] bytes came without a
// newline.
var ErrTooLong = errors.New("mailboxwire: no newline within the line limit")

// form is the frame of every line.
var form = wireline.Form{
	Magic: "ataniq-mail", Version: "1", Max: MaxLine,
	ErrLine: ErrLine, ErrVersion: ErrVersion, ErrTooLong: ErrTooLong,
}

// Kind is what a delivery is.
type Kind string

// The kinds of a delivery.
const (
	// KindResult is what became of one push, in the form of [Result].
	KindResult Kind = "result"
	// KindLog is the end of a log, escaped by the caller.
	KindLog Kind = "log"
	// KindLetter is a text of the coordinating lead.
	KindLetter Kind = "letter"
)

var maxBody = map[Kind]int{KindResult: 4 << 10, KindLog: 16 << 10, KindLetter: 64 << 10}

// ValidKind reports whether k is one of the kinds.
func ValidKind(k Kind) bool { return maxBody[k] > 0 }

// MaxBody is the most bytes of a body of the kind k, and 0 for a word that is
// no kind.
func MaxBody(k Kind) int { return maxBody[k] }

// LogPrefix stands before every line of a log, so that no line of it can pass
// for one that somebody wrote to the reader. The calling side writes it and the
// serving side takes no log without it.
const LogPrefix = "| "

// Code is a word of one of the closed lists.
type Code string

// The serving codes, in the order of the checks of the serving side.
const (
	CodeAccount   Code = "account"
	CodeListener  Code = "listener"
	CodeHello     Code = "hello"
	CodeVersion   Code = "version"
	CodeProject   Code = "project"
	CodeView      Code = "view"
	CodeNetwork   Code = "network"
	CodeSize      Code = "size"
	CodeBody      Code = "body"
	CodeHash      Code = "hash"
	CodeText      Code = "text"
	CodeResult    Code = "result"
	CodeBusy      Code = "busy"
	CodeOddFolder Code = "odd-folder"
	CodeNonceUsed Code = "nonce-used"
	CodeFull      Code = "full"
	CodeWrite     Code = "write"
	CodeInternal  Code = "internal"
)

// The caller codes.
const (
	CodeFile     Code = "file"
	CodeSecret   Code = "secret"
	CodeSocket   Code = "socket"
	CodeConnect  Code = "connect"
	CodePeer     Code = "peer"
	CodeNoAnswer Code = "no-answer"
	CodeReply    Code = "reply"
)

var serveCodes = []Code{
	CodeAccount, CodeListener, CodeHello, CodeVersion, CodeProject, CodeView, CodeNetwork,
	CodeSize, CodeBody, CodeHash, CodeText, CodeResult, CodeBusy, CodeOddFolder,
	CodeNonceUsed, CodeFull, CodeWrite, CodeInternal,
}

var callerCodes = []Code{CodeFile, CodeSecret, CodeSocket, CodeConnect, CodePeer, CodeNoAnswer, CodeReply}

// ServeCodes returns the closed list of the serving codes.
func ServeCodes() []Code { return slices.Clone(serveCodes) }

// CallerCodes returns the closed list of the caller codes.
func CallerCodes() []Code { return slices.Clone(callerCodes) }

// IsServeCode reports whether c is a serving code.
func IsServeCode(c Code) bool { return slices.Contains(serveCodes, c) }

// Hello is the line the calling side sends.
type Hello struct {
	Project string
	Role    string
	Kind    Kind
	Nonce   string
	Size    int64
	SHA256  string
}

// maxSizeDigits is the most digits of the size in a hello.
const maxSizeDigits = 7

func (h Hello) valid() bool {
	return sandboxplan.ValidName(h.Project) && sandboxplan.ValidName(h.Role) && ValidKind(h.Kind) &&
		ValidNonce(h.Nonce) && h.Size >= 0 && lowerHex(h.SHA256, SHA256Len)
}

// FormatHello returns the line of h. It refuses a value outside the form.
func FormatHello(h Hello) ([]byte, error) {
	size := strconv.FormatInt(h.Size, 10)
	if !h.valid() || len(size) > maxSizeDigits {
		return nil, ErrLine
	}
	return form.Join(h.Project, h.Role, string(h.Kind), h.Nonce, size, h.SHA256)
}

// ParseHello reads one hello line. It returns [ErrVersion] for a line of
// another protocol number and [ErrLine] for every other line outside the
// form.
func ParseHello(line []byte) (Hello, error) {
	f, err := form.Split(line)
	if err != nil {
		return Hello{}, err
	}
	if len(f) != 6 || !wireline.IsNumber(f[4], maxSizeDigits) {
		return Hello{}, ErrLine
	}
	size, err := strconv.ParseInt(f[4], 10, 64)
	if err != nil {
		return Hello{}, ErrLine
	}
	h := Hello{Project: f[0], Role: f[1], Kind: Kind(f[2]), Nonce: f[3], Size: size, SHA256: f[5]}
	if !h.valid() {
		return Hello{}, ErrLine
	}
	return h, nil
}

// Answer is the line the serving side sends: Number for a delivery, from 1 to
// [MaxNumber], or Code for a refusal, and never both.
type Answer struct {
	Number int
	Code   Code
}

// FormatNumber writes a file number as it stands in the answer, in the output
// of the caller and in the name of the file.
func FormatNumber(n int) string { return fmt.Sprintf("%08d", n) }

// ParseNumber reads a number that [FormatNumber] wrote, from 1 to [MaxNumber].
func ParseNumber(s string) (int, bool) {
	if len(s) != 8 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}

// FormatAnswer returns the line of a. It refuses a number outside 1 to
// [MaxNumber], a code that is not a serving code, and both or neither.
func FormatAnswer(a Answer) ([]byte, error) {
	switch {
	case a.Code == "" && a.Number >= 1 && a.Number <= MaxNumber:
		return form.Join("delivered", FormatNumber(a.Number))
	case a.Number == 0 && IsServeCode(a.Code):
		return form.Join("refused", string(a.Code))
	}
	return nil, ErrLine
}

// ParseAnswer reads one answer line. It returns [ErrVersion] for a line of
// another protocol number and [ErrLine] for every other line outside the
// forms, a refusal with a code outside the serving codes included.
func ParseAnswer(line []byte) (Answer, error) {
	f, err := form.Split(line)
	if err != nil {
		return Answer{}, err
	}
	if len(f) == 2 && f[0] == "delivered" {
		if n, ok := ParseNumber(f[1]); ok {
			return Answer{Number: n}, nil
		}
	}
	if len(f) == 2 && f[0] == "refused" && IsServeCode(Code(f[1])) {
		return Answer{Code: Code(f[1])}, nil
	}
	return Answer{}, ErrLine
}

// ReadLine reads one line from r, one byte per read, so that no byte after
// the newline is taken. Without a newline within [MaxLine] bytes it returns
// the bytes read and [ErrTooLong]; when r fails first it returns the bytes
// read and r's error (io.EOF when r ended).
func ReadLine(r io.Reader) ([]byte, error) { return form.Read(r) }

// ValidNonce reports whether s is a nonce: 32 lower-case hex digits.
func ValidNonce(s string) bool { return lowerHex(s, NonceLen) }

// lowerHex reports whether s is n lower-case hex digits.
func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}
