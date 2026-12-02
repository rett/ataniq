package tests

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The control cards' design doc says how a card names its connection. The
// code is the authority: clientapi.ConnID.Hash hashes a domain string, a zero
// byte and the 16 bytes of the id, and an attach ticket binds the same value.
// These tests read the code as text (no import, so the tag closure of this
// package stays as it is) and hold the doc to it.

const controlCardsDocSection = "## The kinds and what a card holds"

var controlCardsDocDomainRef = regexp.MustCompile(`ataniq-desk-conn/[0-9]+`)

// controlCardsDocText joins the lines outside fences with single spaces and
// collapses every run of white space.
func controlCardsDocText(lines []string) string {
	return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
}

// controlCardsDocSectionLines returns the lines of the named section, up to the
// next "## " heading, and whether it was found.
func controlCardsDocSectionLines(lines []string, heading string) ([]string, bool) {
	var out []string
	in, found := false, false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if in && strings.HasPrefix(trimmed, "## ") {
			break
		}
		if !in && trimmed == heading {
			in, found = true, true
			continue
		}
		if in {
			out = append(out, line)
		}
	}
	return out, found
}

// checkControlCardConnHash refuses a control cards doc that does not state the
// connection hash the way the code computes it. doc is the Markdown text and
// domain the code's domain string without its trailing NUL. Only text outside
// fences counts. Every failed rule is named in the error.
func checkControlCardConnHash(doc, domain string) error {
	lines := linesOutsideFences(doc)
	var errs []error
	section, found := controlCardsDocSectionLines(lines, controlCardsDocSection)
	if !found {
		errs = append(errs, fmt.Errorf("rule 1: the section %q is missing", controlCardsDocSection))
	} else {
		text := controlCardsDocText(section)
		if !strings.Contains(text, "`"+domain+"`") {
			errs = append(errs, fmt.Errorf("rule 2: the section does not name `%s` in a code span", domain))
		}
		for _, words := range []string{"zero byte", "16 bytes"} {
			if !strings.Contains(text, words) {
				errs = append(errs, fmt.Errorf("rule 3: the section does not say %q", words))
			}
		}
	}
	whole := controlCardsDocText(lines)
	if strings.Contains(strings.ToLower(whole), "sha-256 of the connection id") {
		errs = append(errs, errors.New(`rule 4: the doc says "SHA-256 of the connection id", the bare hash the code does not compute`))
	}
	for _, ref := range controlCardsDocDomainRef.FindAllString(whole, -1) {
		if ref != domain {
			errs = append(errs, fmt.Errorf("rule 5: the doc names %q, the code's domain is %q", ref, domain))
		}
	}
	return errors.Join(errs...)
}

// controlCardsDocReadDomain reads the domain string of the connection hash from
// the Go source of internal/clientapi/attach_wire.go: the one top-level const
// connHashDomain, a string literal that ends in exactly one NUL. It returns the
// literal without that NUL and fails on anything else.
func controlCardsDocReadDomain(src string) (string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "attach_wire.go", src, 0)
	if err != nil {
		return "", err
	}
	var values []ast.Expr
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if name.Name != "connHashDomain" {
					continue
				}
				if len(vs.Values) != len(vs.Names) {
					return "", errors.New("connHashDomain has no value of its own")
				}
				values = append(values, vs.Values[i])
			}
		}
	}
	switch len(values) {
	case 0:
		return "", errors.New("no top-level const connHashDomain")
	case 1:
	default:
		return "", fmt.Errorf("const connHashDomain is declared %d times", len(values))
	}
	lit, ok := values[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", errors.New("connHashDomain is not a string literal")
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", err
	}
	domain, ok := strings.CutSuffix(value, "\x00")
	if !ok {
		return "", errors.New("connHashDomain does not end in a NUL")
	}
	if strings.Contains(domain, "\x00") {
		return "", errors.New("connHashDomain holds a NUL before its end")
	}
	return domain, nil
}

// controlCardsDocCheckCardCode reads internal/approval/controlcard/types.go
// and requires the doc comment of the field Conn.Hash to name the domain, quoted
// as the comment has it, and clientapi.ConnID.Hash.
func controlCardsDocCheckCardCode(src, domain string) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "types.go", src, parser.ParseComments)
	if err != nil {
		return err
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts := spec.(*ast.TypeSpec)
			st, ok := ts.Type.(*ast.StructType)
			if ts.Name.Name != "Conn" || !ok {
				continue
			}
			for _, field := range st.Fields.List {
				for _, name := range field.Names {
					if name.Name != "Hash" {
						continue
					}
					if field.Doc == nil {
						return errors.New("Conn.Hash has no doc comment")
					}
					text := strings.Join(strings.Fields(field.Doc.Text()), " ")
					for _, want := range []string{`"` + domain + `"`, "clientapi.ConnID.Hash"} {
						if !strings.Contains(text, want) {
							return fmt.Errorf("the doc comment of Conn.Hash does not contain %s", want)
						}
					}
					return nil
				}
			}
			return errors.New("type Conn has no field Hash")
		}
	}
	return errors.New("no type Conn")
}

func TestControlCardsDoc(t *testing.T) {
	read := func(t *testing.T, rel ...string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(append([]string{root(t)}, rel...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	domainOf := func(t *testing.T) string {
		t.Helper()
		domain, err := controlCardsDocReadDomain(read(t, "internal", "clientapi", "attach_wire.go"))
		if err != nil {
			t.Fatal(err)
		}
		return domain
	}
	const domain = "ataniq-desk-conn/1"
	// fixture is a small valid doc; the placeholders are replaced per case.
	fixture := func(section string, extra string) string {
		return "# Control cards\n\nIntro.\n\n" + controlCardsDocSection + "\n\n" + section + "\n\n## Next\n\n" + extra + "\n"
	}
	valid := "A card carries its connection hash: the SHA-256 of the domain string `" + domain +
		"`, a zero byte and the 16 bytes of the connection id."
	refused := func(t *testing.T, doc string, rule string) {
		t.Helper()
		err := checkControlCardConnHash(doc, domain)
		if err == nil {
			t.Fatalf("the doc was accepted, want %s refused", rule)
		}
		if !strings.Contains(err.Error(), rule) {
			t.Fatalf("error %q does not name %s", err, rule)
		}
	}

	t.Run("RepositoryDocNamesDomain", func(t *testing.T) {
		if err := checkControlCardConnHash(read(t, "docs", "design", "control-cards.md"), domainOf(t)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("DomainReadFromCode", func(t *testing.T) {
		if got := domainOf(t); got != domain {
			t.Fatalf("domain read from attach_wire.go is %q, want %q", got, domain)
		}
	})
	t.Run("CardCodeDocAgrees", func(t *testing.T) {
		if err := controlCardsDocCheckCardCode(read(t, "internal", "approval", "controlcard", "types.go"), domainOf(t)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("RefusesBareHash", func(t *testing.T) {
		if err := checkControlCardConnHash(fixture(valid, ""), domain); err != nil {
			t.Fatalf("the valid fixture is refused: %v", err)
		}
		sentence := regexp.MustCompile(`(?s)its connection hash \(.*?in clear\)`)
		doc := read(t, "docs", "design", "control-cards.md")
		if !sentence.MatchString(doc) {
			t.Fatal("the real doc no longer has the corrected sentence this fixture swaps back")
		}
		refused(t, sentence.ReplaceAllString(doc, "the SHA-256 of the connection id"), "rule 4")
		refused(t, fixture(valid, "It is the SHA-256\nof the connection ID."), "rule 4")
	})
	t.Run("RefusesMissingDomain", func(t *testing.T) {
		refused(t, fixture("A card carries its connection hash: a zero byte and the 16 bytes of the id.", ""), "rule 2")
		refused(t, fixture("The hash of `ataniq-desk-conn` with a zero byte and 16 bytes.", ""), "rule 2")
		refused(t, fixture("The hash of ataniq-desk-conn/1 (no code span), a zero byte and 16 bytes.", ""), "rule 2")
		// The domain outside the section does not count.
		refused(t, fixture("A zero byte and 16 bytes.", "`"+domain+"`"), "rule 2")
	})
	t.Run("RefusesOtherDomain", func(t *testing.T) {
		refused(t, fixture(valid, "An older form was `ataniq-desk-conn/2`."), "rule 5")
		refused(t, fixture(valid+" Also `ataniq-desk-conn/12`.", ""), "rule 5")
	})
	t.Run("RefusesMissingFraming", func(t *testing.T) {
		refused(t, fixture("The hash of `"+domain+"` and 16 bytes of the id.", ""), "rule 3")
		refused(t, fixture("The hash of `"+domain+"`, a zero byte and the id.", ""), "rule 3")
	})
	t.Run("RefusesMissingSection", func(t *testing.T) {
		doc := "# Control cards\n\n## Another section\n\n" + valid + "\n"
		refused(t, doc, "rule 1")
		refused(t, strings.Replace(fixture(valid, ""), controlCardsDocSection, "## The kinds", 1), "rule 1")
	})
	t.Run("IgnoresFencedText", func(t *testing.T) {
		fenced := "```\n`" + domain + "`, a zero byte, 16 bytes\n```\nNothing else here."
		refused(t, fixture(fenced, ""), "rule 2")
		if err := checkControlCardConnHash(fixture(valid+"\n\n```\nthe SHA-256 of the connection id\n```", ""), domain); err != nil {
			t.Fatalf("stale wording inside a fence is refused: %v", err)
		}
		if err := checkControlCardConnHash(fixture(valid, "```\n`ataniq-desk-conn/2`\n```"), domain); err != nil {
			t.Fatalf("another domain inside a fence is refused: %v", err)
		}
	})
	t.Run("DomainReaderFailsClosed", func(t *testing.T) {
		if got, err := controlCardsDocReadDomain("package p\n\nconst connHashDomain = \"d/1\\x00\"\n"); err != nil || got != "d/1" {
			t.Fatalf("a good source gives %q, %v", got, err)
		}
		for name, src := range map[string]string{
			"no const":        "package p\n\nconst other = \"d/1\\x00\"\n",
			"two consts":      "package p\n\nconst connHashDomain = \"d/1\\x00\"\n\nconst (\n\tconnHashDomain = \"d/2\\x00\"\n)\n",
			"not a literal":   "package p\n\nconst base = \"d/1\\x00\"\n\nconst connHashDomain = base\n",
			"concatenation":   "package p\n\nconst connHashDomain = \"d/\" + \"1\\x00\"\n",
			"no trailing NUL": "package p\n\nconst connHashDomain = \"d/1\"\n",
			"NUL in middle":   "package p\n\nconst connHashDomain = \"d\\x00/1\\x00\"\n",
			"two final NULs":  "package p\n\nconst connHashDomain = \"d/1\\x00\\x00\"\n",
			"in a function":   "package p\n\nfunc f() {\n\tconst connHashDomain = \"d/1\\x00\"\n}\n",
			"not Go":          "this is not Go",
		} {
			if got, err := controlCardsDocReadDomain(src); err == nil {
				t.Errorf("%s: the reader accepted the source and gave %q", name, got)
			}
		}
	})
}
