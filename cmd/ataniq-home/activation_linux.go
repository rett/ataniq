package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"ataniq/internal/activation"
	"ataniq/internal/approval/seatpair"
)

// The exit codes of activation show beyond 0 (a valid record), the codes of
// ataniqd activation check.
const (
	exitActivationOff     = 3
	exitActivationInvalid = 4
)

// activationLine is the line ataniqd activation check prints for st, and its
// exit code, so that the owner compares two identical lines. Only a complete
// Valid state prints ok: its sha256 is the hash of the record's file bytes,
// which Encode of the verified record makes again (the reader proved the file
// equal to them). It checks no member against this home: the backend does at
// each bind.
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
			st.Verified.Record.ActivationEpoch, sha256.Sum256(file), words), 0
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

// activationShow is activation show: it reads the installed record once and
// prints the one line ataniqd activation check prints, exit 0, 3 (off) or 4
// (invalid). It writes nothing.
func activationShow(env *managedEnv, _ config, out io.Writer) error {
	line, code := activationLine(env.activation())
	if _, err := fmt.Fprintln(out, line); err != nil {
		return err
	}
	if code != 0 {
		return exitStatus(code)
	}
	return nil
}

func invalidLine(detail string) (string, int) {
	return "activation invalid reason " + safeText(detail), exitActivationInvalid
}

// digestWordCount is the number of words of the digest, as of the seat
// fingerprint.
const digestWordCount = seatpair.FingerprintWords

// digestWords is the activation digest as the owner reads it: the words of
// the seat's word list for the first eight bytes of the digest, lower case,
// one space apart.
func digestWords(digest string) (string, error) {
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != sha256.Size || hex.EncodeToString(b) != digest {
		return "", errors.New("the activation digest is not 64 lower hex")
	}
	list := seatpair.WordList()
	words := make([]string, digestWordCount)
	for i := range words {
		words[i] = strings.ToLower(list[b[i]])
	}
	return strings.Join(words, " "), nil
}

// safeText escapes s as ataniqd escapes a detail: printable ASCII stays, a
// backslash, a control byte, a byte that is not UTF-8 and any other rune
// become escapes, so the line is printable ASCII.
func safeText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r >= 0x20 && r < 0x7f:
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
		i += n
	}
	return b.String()
}
