package drover

import (
	"encoding/json"
	"strings"
	"testing"
)

func ev(seq int, k Kind, mods ...func(*Event)) Event {
	e := Event{Seq: seq, Kind: k}
	for _, m := range mods {
		m(&e)
	}
	return e
}

func text(s string) func(*Event)  { return func(e *Event) { e.Text = s } }
func id(s string) func(*Event)    { return func(e *Event) { e.ID = s } }
func tool(s string) func(*Event)  { return func(e *Event) { e.Tool = s } }
func input(s string) func(*Event) { return func(e *Event) { e.Input = json.RawMessage(s) } }
func decision(s string) func(*Event) {
	return func(e *Event) { e.Decision = s }
}

func TestToolCallsFoldIntoOneLine(t *testing.T) {
	evs := []Event{
		ev(1, KindYou, text("what's waiting on me?")),
		ev(2, KindTool, tool("Bash"), id("a"), input(`{"command":"ox asks","description":"List asks"}`)),
		ev(3, KindResult, id("a"), text("Waiting on you (5)")),
		ev(4, KindTool, tool("Read"), id("b"), input(`{"file_path":"/x/CLAUDE.md"}`)),
		ev(5, KindTool, tool("Read"), id("c"), input(`{"file_path":"/x/go.mod"}`)),
		ev(6, KindTool, tool("TodoWrite"), id("d"), input(`{}`)),
		ev(7, KindResult, id("b"), text("…")),
		ev(8, KindResult, id("c"), text("…")),
		ev(9, KindDrover, text("Five things.")),
		ev(10, KindTool, tool("mcp__claude_ai_Slack__slack_read_channel"), id("e"), input(`{"channel":"C1"}`)),
		ev(11, KindResult, id("e"), text("ok")),
		ev(12, KindEnd, text("done")),
	}
	blocks := Blocks(evs, StateYours)
	if len(blocks) != 2 || blocks[0].ID != "y1" || blocks[1].ID != "t1" {
		t.Fatalf("blocks = %+v, want his message then Drover's turn", blocks)
	}
	parts := blocks[1].Turn.Parts
	if len(parts) != 3 {
		t.Fatalf("parts = %+v, want tools, text, tools", parts)
	}
	if got := parts[0].Tools.Summary; got != "Ran ox asks · read 2 files" {
		t.Errorf("first fold = %q", got)
	}
	if n := len(parts[0].Tools.Calls); n != 3 {
		t.Errorf("first fold has %d calls, want 3 (TodoWrite left out)", n)
	}
	if got := parts[2].Tools.Summary; got != "Used Slack" {
		t.Errorf("MCP fold = %q", got)
	}
	if blocks[1].Turn.Working {
		t.Error("a finished turn shows as working")
	}
	if !parts[2].Latest {
		t.Error("the last part isn't marked latest")
	}
}

func TestFoldLineSaysWhatHasntRun(t *testing.T) {
	calls := []*Call{
		{Tool: "Bash", Detail: "ox asks", Done: true},
		{Tool: "Bash", Detail: "touch probe", Waiting: true},
	}
	if got := summarize(calls); got != "Ran ox asks · waiting on you to allow touch probe" {
		t.Errorf("waiting = %q", got)
	}
	calls[1].Waiting, calls[1].Denied = false, true
	if got := summarize(calls); got != "Ran ox asks · didn't run touch probe" {
		t.Errorf("denied = %q", got)
	}
	if got := summarize([]*Call{{Tool: "Bash", Detail: "go test ./..."}}); got != "Running go test ./..." {
		t.Errorf("running = %q", got)
	}
	if got := summarize([]*Call{{Tool: "Bash", Detail: "a", Done: true}, {Tool: "Bash", Detail: "b", Done: true}, {Tool: "Edit", Done: true}, {Tool: "Grep", Done: true}}); got != "Ran 2 commands · edited 1 file · searched once" {
		t.Errorf("mixed = %q", got)
	}
}

func TestPermitCardShowsTheExactInput(t *testing.T) {
	evs := []Event{
		ev(1, KindYou, text("make a file")),
		ev(2, KindTool, tool("Bash"), id("a"), input(`{"command":"touch /tmp/x","description":"Make the file"}`)),
		ev(3, KindPermit, tool("Bash"), id("card1"), text("a"), input(`{"command":"touch /tmp/x","description":"Make the file"}`)),
	}
	blocks := Blocks(evs, StatePermit)
	turn := blocks[1].Turn
	if turn.Working {
		t.Error("a turn waiting on a card shows as working")
	}
	card := turn.Parts[1].Card
	if card == nil || card.Question != "Run this command?" || card.Show != "touch /tmp/x" || card.Why != "Make the file" {
		t.Fatalf("card = %+v", card)
	}
	if !strings.Contains(card.Input, `"command": "touch /tmp/x"`) {
		t.Errorf("card input = %q, want the exact input", card.Input)
	}
	if !turn.Parts[0].Tools.Calls[0].Waiting {
		t.Error("the call behind the card isn't marked waiting")
	}

	decided := append(evs, ev(4, KindDecided, id("card1"), decision(Deny)))
	turn = Blocks(decided, StateWorking)[1].Turn
	if len(turn.Parts) != 1 || turn.Parts[0].Tools == nil {
		t.Fatalf("after Deny the card should fold into the tool line: %+v", turn.Parts)
	}
	if c := turn.Parts[0].Tools.Calls[0]; !c.Denied || c.Answer != Deny {
		t.Errorf("after Deny the call = %+v", c)
	}
	if !turn.Working {
		t.Error("after the card the turn runs on")
	}
}

func TestWorkingTurnShowsBeforeClaudeSaysAnything(t *testing.T) {
	blocks := Blocks([]Event{ev(1, KindYou, text("hi"))}, StateWorking)
	if len(blocks) != 2 || blocks[1].ID != "t1" || !blocks[1].Turn.Working {
		t.Fatalf("blocks = %+v, want a working turn after his message", blocks)
	}
	later := Blocks([]Event{ev(1, KindYou, text("hi")), ev(3, KindDrover, text("hello"))}, StateWorking)
	if later[1].ID != "t1" {
		t.Errorf("the turn's id changed from t1 to %s once Claude spoke: the page would draw it twice", later[1].ID)
	}
}

func TestSummarizeForHome(t *testing.T) {
	meta := Meta{ID: "c1", Title: "what's waiting", State: StatePermit}
	evs := []Event{
		ev(1, KindYou, text("what's waiting")),
		ev(2, KindTool, tool("Bash"), id("a"), input(`{"command":"ox asks"}`)),
		ev(3, KindPermit, tool("Bash"), id("k"), text("a"), input(`{"command":"ox asks"}`)),
	}
	if s := Summarize(meta, evs); s.Card != "Run this command: ox asks" || s.Status != s.Card {
		t.Errorf("card summary = %+v", s)
	}
	meta.State = StateYours
	evs = append(evs, ev(4, KindDecided, id("k"), decision(Allow)), ev(5, KindResult, id("a"), text("ok")),
		ev(6, KindDrover, text("**Five** things wait on you:\n\n1. a review")), ev(7, KindEnd, text("done")))
	if s := Summarize(meta, evs); s.Status != "Five things wait on you:" || s.Failed {
		t.Errorf("answered summary = %+v", s)
	}
}

func TestTheWaitingCardLeadsEvenWhenTheToolLineLogsAfterIt(t *testing.T) {
	meta := Meta{ID: "c1", Title: "make the probe", State: StatePermit}
	evs := []Event{
		ev(1, KindYou, text("make the probe")),
		ev(2, KindPermit, tool("Bash"), id("k"), text("a"), input(`{"command":"touch probe"}`)),
		ev(3, KindTool, tool("Bash"), id("a"), input(`{"command":"touch probe"}`)),
	}
	if s := Summarize(meta, evs); s.Card != "Run this command: touch probe" || s.Status != s.Card {
		t.Errorf("summary = %+v, want the card's line", s)
	}
}

func TestARefusedReadSaysSoInPlainWords(t *testing.T) {
	failed := func(e *Event) { e.IsError = true }
	evs := []Event{
		ev(1, KindYou, text("read ~/.ox/secrets.env")),
		ev(2, KindTool, tool("Read"), id("a"), input(`{"file_path":"/Users/a/.ox/secrets.env"}`)),
		ev(3, KindResult, id("a"), failed, text("<tool_use_error>File is in a directory that is denied by your permission settings.</tool_use_error>")),
		ev(4, KindTool, tool("Bash"), id("b"), input(`{"command":"cat ~/.ox/secrets.env"}`)),
		ev(5, KindResult, id("b"), failed, text("Permission to use Bash with command cat ~/.ox/secrets.env has been denied.")),
		ev(6, KindTool, tool("Bash"), id("c"), input(`{"command":"false"}`)),
		ev(7, KindResult, id("c"), failed, text("Exit code 1")),
		ev(8, KindDrover, text("I can't read that file: it's on my deny list.")),
		ev(9, KindEnd, text("done")),
	}
	parts := Blocks(evs, StateYours)[1].Turn.Parts
	calls := parts[0].Tools.Calls
	if !calls[0].Refused || !calls[1].Refused || calls[2].Refused {
		t.Errorf("refused = %v %v %v, want the two denied reads only", calls[0].Refused, calls[1].Refused, calls[2].Refused)
	}
	want := "Ran false · refused to read secrets.env: it's on Drover's deny list · refused cat ~/.ox/secrets.env: it's on Drover's deny list"
	if got := parts[0].Tools.Summary; got != want {
		t.Errorf("fold = %q\nwant %q", got, want)
	}
}

func TestADeniedCardIsntARefusal(t *testing.T) {
	evs := []Event{
		ev(1, KindYou, text("snooze it")),
		ev(2, KindTool, tool("Bash"), id("a"), input(`{"command":"ox asks snooze a1"}`)),
		ev(3, KindPermit, id("k"), tool("Bash"), input(`{"command":"ox asks snooze a1"}`), text("a")),
		ev(4, KindDecided, id("k"), decision(Deny)),
		ev(5, KindResult, id("a"), func(e *Event) { e.IsError = true }, text("Permission to use Bash with command ox asks snooze a1 has been denied.")),
	}
	c := Blocks(evs, StateWorking)[1].Turn.Parts[0].Tools.Calls[0]
	if !c.Denied || c.Refused {
		t.Errorf("call = denied %v, refused %v; want his Deny, not the deny list", c.Denied, c.Refused)
	}
}

// bashCall is a Bash call with a card for it, and his answer when given.
func bashCall(seq int, call, card, command, answer string) []Event {
	in := `{"command":"` + command + `"}`
	evs := []Event{
		ev(seq, KindTool, tool("Bash"), id(call), input(in)),
		ev(seq+1, KindPermit, tool("Bash"), id(card), text(call), input(in)),
	}
	if answer != "" {
		evs = append(evs, ev(seq+2, KindDecided, id(card), decision(answer)))
		if answer == Allow || answer == Always {
			evs = append(evs, ev(seq+3, KindResult, id(call), text("ok")))
		}
	}
	return evs
}

func TestAnsweredCardsFoldIntoTheToolLine(t *testing.T) {
	evs := []Event{ev(1, KindYou, text("what are the suggestions?"))}
	evs = append(evs, bashCall(10, "a", "k1", "ox memory audit --json", Allow)...)
	evs = append(evs, ev(20, KindTool, tool("Read"), id("r1"), input(`{"file_path":"/x/a.md"}`)), ev(21, KindResult, id("r1"), text("…")))
	evs = append(evs, bashCall(30, "b", "k2", "python3 summarise.py", Allow)...)
	evs = append(evs, bashCall(40, "c", "k3", "cat notes.md", Allow)...)
	evs = append(evs, ev(50, KindDrover, text("Four groups.")), ev(51, KindEnd, text("done")))

	turn := Blocks(evs, StateYours)[1].Turn
	if len(turn.Parts) != 2 || turn.Parts[0].Tools == nil || turn.Parts[1].Text != "Four groups." {
		t.Fatalf("parts = %+v, want one tool line then the text: answered cards don't stand alone or split the line", turn.Parts)
	}
	g := turn.Parts[0].Tools
	if g.Summary != "Ran 3 commands · read 1 file" || g.Yours != "3 you allowed" {
		t.Errorf("fold = %q · %q", g.Summary, g.Yours)
	}
	if g.Line() != "Ran 3 commands · read 1 file · 3 you allowed" {
		t.Errorf("line = %q", g.Line())
	}
	for _, c := range g.Calls {
		if c.Tool == "Bash" && c.Answer != Allow {
			t.Errorf("%s answer = %q, want allow: expanding shows each command he allowed", c.Detail, c.Answer)
		}
	}
	if s := Summarize(Meta{State: StateYours}, evs); s.Cards != 0 || s.Status != "Four groups." {
		t.Errorf("summary = %+v", s)
	}
}

// A call he always allows ran: it folds in as run and allowed, never as
// "didn't run".
func TestAlwaysAllowedCallRan(t *testing.T) {
	evs := []Event{ev(1, KindYou, text("which jq?"))}
	evs = append(evs, bashCall(10, "a", "k1", "brew list --versions jq", Always)...)
	evs = append(evs, ev(20, KindDrover, text("None.")), ev(21, KindEnd, text("done")))
	g := Blocks(evs, StateYours)[1].Turn.Parts[0].Tools
	if g.Calls[0].Denied || g.Line() != "Ran brew list --versions jq · 1 you allowed" {
		t.Errorf("line = %q, denied %v", g.Line(), g.Calls[0].Denied)
	}
}

// A card still waiting on him never folds: it stays open with its buttons,
// after the tool line that counts what he already allowed.
func TestWaitingCardStaysOpen(t *testing.T) {
	evs := []Event{ev(1, KindYou, text("tidy up"))}
	evs = append(evs, bashCall(10, "a", "k1", "ox worktrees prune --dry-run", Allow)...)
	evs = append(evs, bashCall(20, "b", "k2", "ox worktrees prune", "")...)

	turn := Blocks(evs, StatePermit)[1].Turn
	if len(turn.Parts) != 2 || turn.Parts[1].Card == nil || turn.Parts[1].Card.ID != "k2" {
		t.Fatalf("parts = %+v, want the tool line then the waiting card", turn.Parts)
	}
	g := turn.Parts[0].Tools
	if g.Yours != "1 you allowed" || !g.Calls[1].Waiting {
		t.Errorf("fold = %+v, want the allowed call counted and the waiting one marked", g)
	}
	if turn.Working {
		t.Error("a turn waiting on a card shows as working")
	}
	if s := Summarize(Meta{State: StatePermit}, evs); s.Cards != 1 || s.Card != "Run this command: ox worktrees prune" {
		t.Errorf("summary = %+v, want one card waiting", s)
	}
}

func TestAskDroverWhyFoldsTheCardAndShowsHisQuestion(t *testing.T) {
	evs := []Event{ev(1, KindYou, text("make a file"))}
	evs = append(evs, bashCall(10, "a", "k1", "touch probe", Why)...)
	evs = append(evs, ev(13, KindYou, text(WhyText)))

	blocks := Blocks(evs, StateWorking)
	if len(blocks) != 4 || blocks[2].You == nil || blocks[2].You.Text != WhyText || !blocks[3].Turn.Working {
		t.Fatalf("blocks = %+v, want his message, the folded turn, his question, Drover working on it", blocks)
	}
	g := blocks[1].Turn.Parts[0].Tools
	if len(blocks[1].Turn.Parts) != 1 || g.Summary != "Didn't run touch probe yet: you asked why" {
		t.Errorf("first turn = %+v, want only the tool line saying he asked why", blocks[1].Turn.Parts)
	}
	if c := g.Calls[0]; !c.Denied || c.Answer != Why {
		t.Errorf("call = %+v, want not run, answered why", c)
	}
}

func TestACardWithoutItsCallStillFolds(t *testing.T) {
	// No tool_use id: the card finds the latest call of its tool.
	evs := []Event{
		ev(1, KindYou, text("go")),
		ev(2, KindTool, tool("Bash"), id("a"), input(`{"command":"ox asks"}`)),
		ev(3, KindPermit, tool("Bash"), id("k1"), input(`{"command":"ox asks"}`)),
		ev(4, KindDecided, id("k1"), decision(Allow)),
		ev(5, KindResult, id("a"), text("ok")),
		// No call at all: the card stands in for one.
		ev(6, KindPermit, tool("WebFetch"), id("k2"), input(`{"url":"https://example.com"}`)),
		ev(7, KindDecided, id("k2"), decision(Allow)),
	}
	turn := Blocks(evs, StateYours)[1].Turn
	if len(turn.Parts) != 1 {
		t.Fatalf("parts = %+v, want one tool line", turn.Parts)
	}
	g := turn.Parts[0].Tools
	if len(g.Calls) != 2 || g.Yours != "2 you allowed" || g.Summary != "Ran ox asks · looked up 1 page" {
		t.Errorf("fold = %q · %q with %d calls", g.Summary, g.Yours, len(g.Calls))
	}
}
