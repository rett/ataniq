package tests

import (
	"os"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
)

func TestDeskWindowBindingOnWire(t *testing.T) {
	wire, err := os.ReadFile("../internal/approval/controlcard/testdata/window.json")
	if err != nil {
		t.Fatal(err)
	}
	card, err := controlcard.Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	card.Window.Targets[0].Lead.BindingID = strings.Repeat("b", 128)
	if _, err := controlcard.Encode(card); err != nil {
		t.Fatal(err)
	}
	for _, binding := range []string{"a b", "雪", strings.Repeat("b", 129)} {
		card.Window.Targets[0].Lead.BindingID = binding
		if _, err := controlcard.Encode(card); err == nil || !strings.Contains(err.Error(), "window.targets.lead.binding_id") {
			t.Errorf("binding %q: want window binding refusal, got %v", binding, err)
		}
	}
}
