package pushrequest

import (
	"encoding/json"
	"io"
	"strings"
	"time"
)

// With no complete line to bind the journal, require the compact spelling
// of a first entry for this destination. Only a refusal or a push intent
// can come first. Even the newline after the closing brace can be lost.
func firstLinePrefix(s Settings, data []byte) bool {
	if len(data) >= maxLine {
		return false
	}
	header, err := json.Marshal(entry{Version: 1, Project: s.Project, Role: s.Role, Remote: s.Remote})
	if err != nil {
		return false
	}
	p := linePrefix(string(data))
	identity, _, _ := strings.Cut(string(header), `,"time":`)
	if !p.take(identity+`,"time":"`) || !p.timestamp() || !p.take(`","event":"`) {
		return false
	}
	refused := p.take(evRefused)
	if !refused && !p.take(evPushIntent) {
		return false
	}
	if !p.take(`","nonce":"`) {
		return false
	}
	nonce := string(p[:min(32, len(p))])
	if !p.hex(32) || !p.take(`","blob":"`) || !p.hex(40) || !p.take(`","kind":"`) {
		return false
	}
	if !p.request() || (refused && !p.refusal()) {
		return false
	}
	if p.take(`,"develop":"`) && (!p.hex(40) || !p.take(`","develop_read_at":"`) || !p.timestamp() || !p.take(`"`)) {
		return false
	}
	if refused {
		p.take(`,"result_for":"` + nonce + `"`)
	}
	return p.take("}") && p == ""
}

func (p *linePrefix) request() bool {
	feature := p.take(KindFeature)
	if feature {
		if !p.take(`","branch":"`) || !p.feature() {
			return false
		}
	} else if !p.take(KindDevelop + `","branch":"develop`) {
		return false
	}
	if !p.take(`","old":"`) || !p.commit(feature) || !p.take(`","new":"`) || !p.hex(40) || !p.take(`"`) {
		return false
	}
	if !feature {
		if !p.take(`,"head":"`) || !p.hex(40) || !p.take(`","feature":"`) || !p.feature() || !p.take(`"`) {
			return false
		}
		if p.take(`,"members":["`) {
			if !p.hex(40) || (p.take(`","`) && !p.hex(40)) || !p.take(`"]`) {
				return false
			}
		}
	}

	return true
}

func (p *linePrefix) refusal() bool {
	if !p.take(`,"word":"`) {
		return false
	}
	for word, details := range map[Word][]string{
		TipMoved:    {"collected"},
		ShapeWrong:  {"request-branch", "request-path", "path-twice", "parents", "head-behind", "tree", "member"},
		NotForward:  {"old-unknown", "old", "develop"},
		ScanRefused: {scanSecret, scanName, scanEncoding, scanTooMuch, scanSecretBroke, scanNameBroke},
		OriginMoved: {"branch"},
		OwnerFirst:  {"content"},
		NoRun:       {"not-pushed"},
		DevelopOpen: {"merge"},
	} {
		if !p.take(string(word) + `","detail":"`) {
			continue
		}
		for _, detail := range details {
			if !p.take(detail + `"`) {
				continue
			}
			if word == OwnerFirst || word == OriginMoved || detail == "develop" {
				if !p.take(`,"origin":"`) || !p.commit(word == OriginMoved) || !p.take(`"`) {
					return false
				}
			}
			if word == OwnerFirst && !p.paths() {
				return false
			}
			r := refusal{word: word, detail: detail}
			return !r.closes() || p.take(`,"closed":true`)
		}
		return false
	}
	return false
}

func (p *linePrefix) paths() bool {
	if !p.take(`,"paths":[`) {
		return false
	}
	for *p != "" {
		if (*p)[0] != '"' {
			return false
		}
		var path string
		dec := json.NewDecoder(strings.NewReader(string(*p)))
		if err := dec.Decode(&path); err != nil {
			if err != io.ErrUnexpectedEOF {
				return false
			}
			*p = ""
			return true
		}
		encoded, _ := json.Marshal(path)
		if path == "" || !p.take(string(encoded)) {
			return false
		}
		if p.take("]") {
			return true
		}
		if !p.take(",") {
			return false
		}
	}
	return true
}

// An empty remainder matches every subsequent field.
type linePrefix string

func (p *linePrefix) take(v string) bool {
	n := min(len(*p), len(v))
	if string((*p)[:n]) != v[:n] {
		return false
	}
	*p = (*p)[n:]
	return true
}

func (p *linePrefix) commit(allowNone bool) bool { return allowNone && p.take(noneID) || p.hex(40) }

func (p *linePrefix) hex(size int) bool {
	digits := string((*p)[:min(len(*p), size)])
	return strings.Trim(digits, "0123456789abcdef") == "" && p.take(digits)
}

func (p *linePrefix) timestamp() bool {
	const fill = "2000-01-01T00:00:00Z"
	v := string((*p)[:min(len(*p), len(fill))])
	suffix := fill[len(v):]
	// A month can have a thirtieth without a thirty-first.
	if len(v) == 9 && v[8] == '3' {
		suffix = "0" + suffix[1:]
	}
	t, err := time.Parse(time.RFC3339, v+suffix)
	return err == nil && p.take(stamp(t))
}

func (p *linePrefix) feature() bool {
	v, _, whole := strings.Cut(string(*p), `"`)
	if !whole {
		if strings.HasPrefix("feature/", v) {
			*p = ""
			return true
		}
		if featureFault(v+"x") == "" {
			*p = ""
			return true
		}
	}
	return featureFault(v) == "" && p.take(v)
}
