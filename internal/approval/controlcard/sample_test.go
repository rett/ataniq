package controlcard

import (
	"fmt"
	"strings"
)

// The samples are the cards of the design's section 2.4, with fixed values.
const (
	sampleGate = "3f9a1c00112233445566778899aabbccddeeff00112233445566778899e2e2e2"
	// The challenge's instance is the card's gate.
	sampleInstance = sampleGate
	sampleHome     = "0f0e0d0c0b0a09080706050403020100ffeeddccbbaa99887766554433221100"
)

func hexRun(c string, n int) string { return strings.Repeat(c, n) }

func sampleLead(project string, generation string) Lead {
	return Lead{Authority: sampleHome, Project: project, Role: "lead", Generation: generation, BindingID: "bd-" + project + "-5e21"}
}

func sampleLaunch(epoch, intent string) *Launch {
	return &Launch{RoleEpoch: epoch, Intent: intent + hexRun("0", 32-len(intent))}
}

func sampleConn() *Conn {
	return &Conn{Hash: hexRun("ab", 32), Nonce: hexRun("5c", 16), Opened: "2026-11-28T10:41:55Z", Count: 1}
}

func sampleDesk(conn bool) Desk {
	d := Desk{Account: "ataniq-desk-owner", Principal: "desk:owner"}
	if conn {
		d.Conn = sampleConn()
	}
	return d
}

func sampleWindowBlock() *Window {
	return &Window{
		Targets: []Target{
			{Lead: sampleLead("tools", "4"), Launch: sampleLaunch("12", "a3f09c")},
			{Lead: sampleLead("web", "2"), Launch: sampleLaunch("3", "77c1e0")},
		},
		Ops:             []string{OpStop, OpStart},
		IdleSeconds:     1800,
		AbsoluteSeconds: 8 * 3600,
		ClosesBy:        "2026-11-28T18:42:07Z",
		LastClosed:      &Closed{At: "2026-11-28T09:58:00Z", Reason: "idle"},
		Held:            2,
	}
}

func sampleCommon(kind, id, code string, conn bool) Card {
	return Card{
		Schema: Schema, Kind: kind, ID: id, Code: code,
		Home:      Home{Name: "tools home", Gate: sampleGate},
		Desk:      sampleDesk(conn),
		Requested: "2026-11-28T10:42:07Z",
		SeatKeys:  1,
	}
}

func sampleWindow() Card {
	c := sampleCommon(KindWindow, "cc-20261128-0001", "K7Q-4MZ", true)
	c.Window = sampleWindowBlock()
	return c
}

func sampleRenew() Card {
	c := sampleCommon(KindRenew, "cc-20261128-0002", "B3F-9HT", true)
	c.Window = sampleWindowBlock()
	c.Renew = &Renew{
		Epoch: 3, Opened: "2026-11-28T10:00:00Z", Operations: 7,
		Queued: []Queued{{Lead: sampleLead("tools", "4"), Count: 2}},
	}
	return c
}

func sampleSupersedes() *Supersedes {
	return &Supersedes{RoleEpoch: "12", Intent: sampleLaunch("12", "a3f09c").Intent, Outcome: "stopped"}
}

func sampleStart() Card {
	c := sampleCommon(KindStart, "cc-20261128-0003", "R2D-9XK", true)
	c.Requested = "2026-11-28T10:44:30Z"
	c.Start = &Start{
		WindowOpened:  "2026-11-28T10:43:00Z",
		WindowEpoch:   3,
		Key:           Key{Home: sampleHome, Project: "tools", Role: "lead"},
		Head:          Head{BindingID: "bd-tools-5e21", Generation: "4"},
		Role:          "lead",
		Supersedes:    sampleSupersedes(),
		ProfileDigest: hexRun("d1", 32),
		Definition:    Definition{Revision: "7", SHA256: hexRun("5d", 32)},
		Provider: Provider{Name: "example", Build: "pinned build 1", PermissionMode: "default", Class: "ask",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
		Sandbox:   Sandbox{Profile: "lead-default", Revision: "4", Egress: "provider-only", EgressRevision: "2"},
		Workspace: "tools/workspace",
		Budget:    "provider budget, 40 percent left",
	}
	return c
}

func sampleUnlock() Card {
	c := sampleCommon(KindUnlock, "cc-20261128-0004", "Z0A-1VW", false)
	c.Unlock = &Unlock{LockedAt: "2026-11-28T10:30:00Z", LockedBy: LockedBySeat, Held: 2, BrakeRestored: true}
	return c
}

func sampleKeyAdd() Card {
	c := sampleCommon(KindKeyAdd, "cc-20261128-0006", "P8A-6HJ", false)
	c.Desk = Desk{}
	c.AddKey = &AddKey{
		Principal: "seat-1", ID: hexRun("ab", 8), CredentialSHA256: hexRun("ab", 32), KeySHA256: hexRun("cd", 32),
		Words: []string{"acorn", "bridge", "cedar", "delta", "ember", "falcon", "garden", "harbor"},
		Kind:  "passkey", AAGUID: "00112233-4455-6677-8899-aabbccddeeff", BackupEligible: true,
		Expires: "2026-11-28T10:47:07Z",
	}
	return c
}

func samples() map[string]Card {
	unbound := sampleKeyAdd()
	unbound.AddKey.Principal = ""
	return map[string]Card{
		KindWindow: sampleWindow(), KindRenew: sampleRenew(), KindStart: sampleStart(), KindUnlock: sampleUnlock(),
		KindKeyAdd: sampleKeyAdd(), "key-add-unbound": unbound,
	}
}

func sampleSkills() *Skills {
	packs := make([]SkillPack, MaxSkillRows)
	for i := range packs {
		packs[i] = SkillPack{Name: fmt.Sprintf("pack-%02d", i), SHA256: hexRun("b8", 32)}
	}
	return &Skills{InstructionSHA256: hexRun("a7", 32), Packs: packs, More: 1}
}

// sampleStartSkills is the start sample with the skills pins shown; the golden
// vectors keep the pinless start card.
func sampleStartSkills() Card {
	c := sampleStart()
	c.Start.Skills = sampleSkills()
	return c
}
