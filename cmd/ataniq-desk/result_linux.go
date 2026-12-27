package main

import (
	"strconv"
	"strings"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
)

// commandLead is the lead of a command and the launch the command was for. The
// launch is empty where a new launch does not make the result another one's: a
// start makes one itself.
type commandLead struct{ target, launch string }

func (p pendingCommand) lead() commandLead {
	if p.Op == clientapi.OpLeadStart {
		return commandLead{target: p.target}
	}
	return commandLead{p.target, p.Command.Launch}
}

// commandResult is the last result of a command that became the note, with the
// lead it belongs to. It counts only while the note still is its text, so any
// other note belongs to no lead.
type commandResult struct {
	text string
	lead commandLead
	// uncertain: the result does not say what happened, so it comes back after
	// a reconnect even when j or k took it off the screen.
	uncertain bool
}

// setResult makes text the note, also for the screens after a reconnect.
func (s *deskState) setResult(outcome *string, text string, lead commandLead, uncertain bool) {
	s.note, *outcome = text, text
	s.result = commandResult{text, lead, uncertain}
}

// noteLead is the lead that the note belongs to, if any.
func (s *deskState) noteLead() commandLead {
	if s.note == "" || s.note != s.result.text {
		return commandLead{}
	}
	return s.result.lead
}

// forgetResult is for a move of the selection, which ends the note: a certain
// result then does not come back after a reconnect.
func (s *deskState) forgetResult(outcome *string) {
	if *outcome == s.result.text && !s.result.uncertain {
		*outcome = ""
	}
}

// unsentPrompt is a confirmation that was open when the connection was lost and
// at which the desk had taken no key, so nothing of it was sent.
type unsentPrompt struct {
	open bool
	op   string
	lead commandLead // none for a close or a lock, which are for the connection
}

// unsentWords name what a confirmation asked for, in the words of its line.
var unsentWords = map[string]string{
	clientapi.OpLeadStart: "Start", clientapi.OpLeadStop: "Stop", clientapi.OpBrakeStop: "Brake-stop",
	clientapi.OpLeadSend: "Message", clientapi.OpLeadInterrupt: "Interrupt",
	clientapi.OpWindowClose: "Window close", clientapi.OpDeskLock: "Desk lock",
}

// unsentRow says on one row of cols columns that a confirmation went away with
// its connection: what was not sent, then its lead where another one is selected,
// and the reason last, which a narrow screen cuts first. A y may have been typed
// that the desk had not taken yet, so the row does not speak of the user.
//
// below is for the row under another result, which can be an uncertain one of the
// same operation. "Later" then keeps the row from being read as its answer.
func (s *deskState) unsentRow(cols int, below bool) string {
	text := unsentWords[s.unsent.op]
	if text == "" {
		text = "Command"
	}
	if below {
		text = "Later " + strings.ToLower(text)
	}
	text += " not sent"
	if name := s.otherLead(s.unsent.lead); name != "" {
		text += " for " + name
	}
	return cutText(text+": the connection was lost before the confirmation.", cols)
}

// openPrompt is the confirmation on the screen, with its generation, which is nil
// without one.
func (s *deskState) openPrompt() (unsentPrompt, *confirmationGeneration) {
	if !s.promptLive() {
		return unsentPrompt{}, nil
	}
	p := unsentPrompt{open: true, op: s.confirm.Op}
	switch c := s.confirm; {
	case revocation(c.Op):
	case c.Op == clientapi.OpLeadStart:
		p.lead = commandLead{target: c.Target}
	default:
		p.lead = commandLead{c.Target, c.Launch}
	}
	return p, s.generation
}

// otherLead names lead where the selected row is not it, and is empty where it
// is or where there is no lead.
func (s *deskState) otherLead(lead commandLead) string {
	row := s.row()
	switch {
	case lead.target == "":
		return ""
	case lead.target != row.Target:
		name := s.leadName(lead.target)
		switch name {
		case "":
			return "another lead"
		case row.LeadRole: // of another project or home
			return "another " + name
		}
		return name
	case lead.launch == "" || row.Launch != nil && row.Launch.ID() == lead.launch:
		return ""
	}
	if l, ok := clientapi.ParseDirectoryLaunchID(lead.launch); ok {
		return "launch " + strconv.FormatUint(l.Epoch, 10)
	}
	return "another launch"
}

// leadName is the role of target, from the directory or, while its row is
// missing, from the target itself (see clientapi.DirectoryTarget.ID).
func (s *deskState) leadName(target string) string {
	for _, row := range s.rows {
		if row.Target == target {
			return row.LeadRole
		}
	}
	rest, ok := strings.CutPrefix(target, "lead2/")
	field := ""
	for range 3 { // authority, project, role
		size, after, found := strings.Cut(rest, ":")
		n, err := strconv.Atoi(size)
		if !ok || !found || err != nil || n < 0 || n > len(after) {
			return ""
		}
		field, rest = after[:n], after[n:]
	}
	return field
}

// nameRoom is the least room beside a command ID in which a long name is cut
// rather than put on a row of its own.
const nameRoom = 20

// resultRows are the rows of note on a screen of cols columns, with the name of
// its lead where another one is selected. The words and the command ID stay
// whole where they are without the name, and there are at most three rows.
func (s *deskState) resultRows(note string, lead commandLead, cols int) []string {
	rows := noteRows(note, cols)
	name := s.otherLead(lead)
	if name == "" {
		return rows
	}
	name = "for " + name
	room := func() int { return cols - deskgrid.TextWidth(rows[len(rows)-1]) - 2 }
	if len(rows) == 1 && deskgrid.TextWidth(name) > room() {
		// On a row of its own the ID leaves room for most names.
		if split := splitNote(note, cols); split != nil {
			rows = split
		}
	}
	if left := room(); deskgrid.TextWidth(name) > left && left < nameRoom && len(rows) < 3 {
		return append(rows, cutText(name, cols))
	}
	rows[len(rows)-1] += "  " + cutText(name, room())
	return rows
}

// cutText is s on at most cols cells, with a mark where it is cut.
func cutText(s string, cols int) string {
	if deskgrid.TextWidth(s) <= cols {
		return s
	}
	var b strings.Builder
	used := 1 // the mark
	for _, r := range deskgrid.FilterText(s) {
		if used += deskgrid.RuneWidth(r); used > cols {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + "…"
}
