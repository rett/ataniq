package clientapi

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const deskLineOwner = "1001 ataniq-desk-owner desk:owner owner\n"

// deskLines is n entries with distinct UIDs, accounts and names.
func deskLines(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%d desk_acct%d desk:d%d owner\n", 2000+i, i, i)
	}
	return b.String()
}

// testDeskMapGrammar is the DeskMapGrammarStrict case of TestN4.
func testDeskMapGrammar(t *testing.T) {
	t.Run("accepts comments blanks and two entries", func(t *testing.T) {
		text := "# the desks of this host\n\n" + deskLineOwner + "# second desk\n1002 key3_account desk:key3 owner\n\n"
		m, err := ParseDeskMap([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		want := []DeskEntry{
			{UID: 1001, Account: "ataniq-desk-owner", Name: "owner", Role: "owner"},
			{UID: 1002, Account: "key3_account", Name: "key3", Role: "owner"},
		}
		got := m.Entries()
		if len(got) != 2 || got[0] != want[0] || got[1] != want[1] || m.Len() != 2 {
			t.Fatalf("entries = %+v", got)
		}
		if e, ok := m.Lookup(1002); !ok || e != want[1] || e.ClientID() != "desk:key3" {
			t.Fatalf("Lookup(1002) = %+v, %v", e, ok)
		}
		if _, ok := m.Lookup(1003); ok {
			t.Fatal("Lookup found a UID that is not in the map")
		}
		if e, ok := m.ByClientID("desk:owner"); !ok || e.Account != "ataniq-desk-owner" {
			t.Fatalf("ByClientID(desk:owner) = %+v, %v", e, ok)
		}
		for _, id := range []string{"owner", "desk:", "desk:other", "Desk:owner"} {
			if _, ok := m.ByClientID(id); ok {
				t.Fatalf("ByClientID(%q) found an entry", id)
			}
		}
		// The zero map answers nothing.
		var zero DeskMap
		if _, ok := zero.Lookup(1001); ok || zero.Len() != 0 {
			t.Fatal("the zero map is not empty")
		}
	})

	t.Run("limits that are accepted", func(t *testing.T) {
		if m, err := ParseDeskMap([]byte(deskLines(maxDeskEntries))); err != nil || m.Len() != maxDeskEntries {
			t.Fatalf("64 entries: %d, %v", m.Len(), err)
		}
		if _, err := ParseDeskMap([]byte("1 _a desk:a owner\n4294967294 a-1_ desk:a1 owner\n")); err != nil {
			t.Fatalf("the extreme UIDs and account bytes: %v", err)
		}
		longName := strings.Repeat("a", 32)
		if _, err := ParseDeskMap([]byte("5 " + longName + " desk:" + longName + " owner\n")); err != nil {
			t.Fatalf("32-byte names: %v", err)
		}
		pad := strings.Repeat("a", maxDeskMapBytes-len(deskLineOwner)-2)
		if _, err := ParseDeskMap([]byte("#" + pad + "\n" + deskLineOwner)); err != nil {
			t.Fatalf("a file of exactly 16 KiB: %v", err)
		}
	})

	bad := []struct{ name, text string }{
		{"tab", "1001\tataniq-desk-owner desk:owner owner\n"},
		{"tab between fields", "1001 ataniq-desk-owner desk:owner\towner\n"},
		{"CR", "1001 ataniq-desk-owner desk:owner owner\r\n"},
		{"NUL", "1001 ataniq-desk-owner desk:owner owner\n# a\x00b\n"},
		{"byte over 0x7e", "# caf\xc3\xa9\n" + deskLineOwner},
		{"DEL", "# a\x7fb\n" + deskLineOwner},
		{"leading space", " " + deskLineOwner},
		{"trailing space", "1001 ataniq-desk-owner desk:owner owner \n"},
		{"double space", "1001  ataniq-desk-owner desk:owner owner\n"},
		{"space-only line", " \n" + deskLineOwner},
		{"indented comment", " # x\n" + deskLineOwner},
		{"fifth field", "1001 ataniq-desk-owner desk:owner owner " + strings.Repeat("a", 64) + "\n"},
		{"fifth field that names an issuer", "1001 ataniq-desk-owner desk:owner owner issuer=" + strings.Repeat("a", 64) + "\n"},
		{"three fields", "1001 ataniq-desk-owner desk:owner\n"},
		{"upper-case account", "1001 Ataniq desk:owner owner\n"},
		{"upper-case name", "1001 acct desk:Owner owner\n"},
		{"upper-case prefix", "1001 acct DESK:owner owner\n"},
		{"upper-case role", "1001 acct desk:owner Owner\n"},
		{"unknown role", "1001 acct desk:owner admin\n"},
		{"empty role", "1001 acct desk:owner \n"},
		{"UID 0", "0 acct desk:owner owner\n"},
		{"UID 4294967295", "4294967295 acct desk:owner owner\n"},
		{"UID too large", "4294967296 acct desk:owner owner\n"},
		{"UID with a leading zero", "01001 acct desk:owner owner\n"},
		{"UID with a plus", "+1001 acct desk:owner owner\n"},
		{"UID with a minus", "-1 acct desk:owner owner\n"},
		{"UID with a letter", "10a1 acct desk:owner owner\n"},
		{"UID too long to parse", "00000000001 acct desk:owner owner\n"},
		{"account starts with a digit", "1001 1acct desk:owner owner\n"},
		{"account starts with a dash", "1001 -acct desk:owner owner\n"},
		{"account with a dot", "1001 ac.ct desk:owner owner\n"},
		{"account of 33 bytes", "1001 " + strings.Repeat("a", 33) + " desk:owner owner\n"},
		{"name of 33 bytes", "1001 acct desk:" + strings.Repeat("a", 33) + " owner\n"},
		{"empty name", "1001 acct desk: owner\n"},
		{"name starts with a dash", "1001 acct desk:-a owner\n"},
		{"name ends with a dash", "1001 acct desk:a- owner\n"},
		{"name with an underscore", "1001 acct desk:a_b owner\n"},
		{"name with a colon", "1001 acct desk:a:b owner\n"},
		{"no desk prefix", "1001 acct owner owner\n"},
		{"duplicate UID", deskLineOwner + "1001 other desk:other owner\n"},
		{"duplicate account", deskLineOwner + "1002 ataniq-desk-owner desk:other owner\n"},
		{"duplicate name", deskLineOwner + "1002 other desk:owner owner\n"},
		{"missing final LF", "# note\n" + strings.TrimSuffix(deskLineOwner, "\n")},
		{"comment without a final LF", deskLineOwner + "# note"},
		{"65 entries", deskLines(maxDeskEntries + 1)},
		{"over 16 KiB", "#" + strings.Repeat("a", maxDeskMapBytes-1) + "\n"},
		{"over 16 KiB with a valid entry first", deskLineOwner + "#" + strings.Repeat("a", maxDeskMapBytes) + "\n"},
	}
	for _, tc := range bad {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			m, err := ParseDeskMap([]byte(tc.text))
			if !errors.Is(err, ErrDeskMap) || m.Len() != 0 {
				t.Fatalf("ParseDeskMap = %d entries, %v; want ErrDeskMap and no entry", m.Len(), err)
			}
			if errors.Is(err, ErrNoDesks) {
				t.Fatalf("a refused file is not the no-desk file: %v", err)
			}
		})
	}

	t.Run("a file with no entry is ErrNoDesks", func(t *testing.T) {
		for name, text := range map[string]string{
			"empty":        "",
			"one LF":       "\n",
			"comment only": "# nobody yet\n",
			"blanks":       "\n\n# x\n\n",
		} {
			if _, err := ParseDeskMap([]byte(text)); !errors.Is(err, ErrNoDesks) || errors.Is(err, ErrDeskMap) {
				t.Fatalf("%s: err = %v, want ErrNoDesks", name, err)
			}
		}
	})
}
