package drover

import (
	"encoding/json"
	"strings"
)

// Step is one call of a chat's session opened: from the chat's log, and
// whole from Claude's transcript of that session when ox finds it. Why is
// ox's own verdict where ox made one: it proved a read, he answered its
// card, or a deny rule or a secret refused it. evs and session are the
// chat's log and Claude session, or a past session's.
func (m *Manager) Step(meta Meta, evs []Event, session, id string) (Detail, bool) {
	var d Detail
	found := false
	var tool, card string
	var looked bool
	var answer string
	for _, ev := range evs {
		switch {
		case ev.Kind == KindTool && ev.ID == id:
			found, tool = true, ev.Tool
			d.setCall(ev.Tool, ev.Input)
			d.Raw = append(d.Raw, eventLine(ev))
		case ev.Kind == KindResult && ev.ID == id:
			d.setOutput(ev.Text, ev.IsError)
			d.Raw = append(d.Raw, eventLine(ev))
		case ev.Kind == KindLooked && ev.Text == id:
			looked = true
		case ev.Kind == KindPermit && ev.Text == id:
			card = ev.ID
		case ev.Kind == KindDecided && card != "" && ev.ID == card:
			answer = ev.Decision
		}
	}
	if !found || skipTool(tool) && tool != "mcp__ox__"+toolLook {
		return Detail{}, false
	}
	d.RawFrom = FromChatLog
	if path := transcriptOf(m.cfg.Projects, session); path != "" {
		if use, result, err := FindCallIn(path, id); err == nil && use != nil {
			t := FromLines(use, result, id)
			d.Raw, d.RawFrom = t.Raw, FromTranscript
			if t.Done {
				d.Output, d.Cut, d.IsError, d.Done = t.Output, t.Cut, t.IsError, true
			}
			if len(t.Diff) > 0 {
				d.Diff = t.Diff
			}
			d.Why = t.Why
		}
	}
	if why := oxVerdict(looked, answer, d); why != "" {
		d.Why = why
	}
	m.guard(meta).Keep(&d)
	return d, true
}

// oxVerdict is why a chat's call ran, or didn't, as ox decided it.
func oxVerdict(looked bool, answer string, d Detail) string {
	switch {
	case looked:
		return "ox checked it only reads, so it ran without a card."
	case answer == Allow:
		return "You allowed it on its card."
	case answer == Always:
		return "You allowed it on its card, and every chat runs it without asking now."
	case answer == Deny:
		return "You denied it on its card."
	case answer == Why:
		return "It didn't run: you asked Drover why."
	case answer == Wrote:
		return "It didn't run: you wrote instead."
	case answer != "":
		return "It didn't run: the turn ended before you answered."
	case d.IsError && strings.HasPrefix(d.Output, secretRefusal):
		return "ox refused it: " + strings.TrimSuffix(strings.TrimPrefix(d.Output, secretRefusal), ".") + "."
	case d.IsError && refusedText.MatchString(d.Output):
		return "Refused: it's on Drover's deny list."
	}
	return ""
}

// eventLine is a chat log event as ox wrote it.
func eventLine(ev Event) string {
	b, _ := json.Marshal(ev)
	return clipRaw(b)
}
