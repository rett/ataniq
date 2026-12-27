package mailboxconnect

import (
	"bytes"
	"io"
	"slices"

	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/inject/command"
)

// readFile reads the whole file, of 1 to max bytes.
func readFile(path string, max int) ([]byte, mailboxwire.Code) {
	f, err := openPlain(path)
	if err != nil {
		return nil, mailboxwire.CodeFile
	}
	defer f.Close()
	// One byte more than allowed shows that there is more.
	body, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, mailboxwire.CodeFile
	}
	if len(body) == 0 || len(body) > max {
		return nil, mailboxwire.CodeSize
	}
	return body, ""
}

// readLog reads the end of the file, which may be of any size, and escapes it.
func readLog(path string) ([]byte, mailboxwire.Code) {
	f, err := openPlain(path)
	if err != nil {
		return nil, mailboxwire.CodeFile
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, mailboxwire.CodeFile
	}
	// An escaped line is longer than the raw one, so no more than the limit of
	// raw bytes can be of use. The byte before them shows whether they start
	// with a line.
	tail := int64(mailboxwire.MaxBody(mailboxwire.KindLog)) + 1
	start := max(fi.Size()-tail, 0)
	raw, err := io.ReadAll(io.NewSectionReader(f, start, tail))
	if err != nil {
		return nil, mailboxwire.CodeFile
	}
	if start > 0 {
		i := bytes.IndexByte(raw, '\n')
		if i < 0 {
			return nil, mailboxwire.CodeSize
		}
		raw = raw[i+1:]
	}
	return EscapeLog(raw)
}

// holdsMarker reports whether the body holds one of the markers, as it is or as
// a line of a log shows it.
func holdsMarker(body []byte, markers [][]byte) bool {
	return slices.ContainsFunc(markers, func(m []byte) bool {
		return bytes.Contains(body, m) || bytes.Contains(body, []byte(leadtext.Escape(string(m))))
	})
}

// EscapeLog makes a raw log that starts at the start of a line fit for a
// delivery of the kind log. Every line is escaped as leadtext.Escape does it,
// so that what is not printable is seen as text, and gets "| " before it. Of
// the lines the last ones are kept that fit into the limit of the kind, whole.
// A log without a byte, or whose last line alone does not fit, is refused with
// size. One in which the marker word of a message remains, in any of the
// spellings that command.CheckBody knows and also over the end of a line, is
// refused with text.
func EscapeLog(raw []byte) ([]byte, mailboxwire.Code) {
	limit := mailboxwire.MaxBody(mailboxwire.KindLog)
	if len(raw) == 0 {
		return nil, mailboxwire.CodeSize
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	first, size := len(lines), 0
	for first > 0 {
		line := mailboxwire.LogPrefix + leadtext.Escape(string(lines[first-1])) + "\n"
		if size+len(line) > limit {
			break
		}
		first--
		size += len(line)
		lines[first] = []byte(line)
	}
	if first == len(lines) {
		return nil, mailboxwire.CodeSize
	}
	body := bytes.Join(lines[first:], nil)
	if reason, _ := command.CheckBody(string(body)); reason != "" {
		return nil, mailboxwire.CodeText
	}
	return body, ""
}
