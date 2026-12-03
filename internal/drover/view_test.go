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
	if turn.Parts[1].Card.Decision != Deny || !turn.Parts[0].Tools.Calls[0].Denied {
		t.Errorf("after Deny: %+v", turn.Parts)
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
