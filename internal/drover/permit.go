package drover

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ashvinbhat/ox/internal/livepath"
)

// permitIn is what Claude Code sends the permission prompt tool: the tool
// it wants to run and that tool's exact input.
type permitIn struct {
	ToolName  string         `json:"tool_name" jsonschema:"the tool Claude wants to use"`
	Input     map[string]any `json:"input" jsonschema:"the tool's input"`
	ToolUseID string         `json:"tool_use_id,omitempty" jsonschema:"the tool call's id"`
}

// PermitHandler serves the "ox" MCP server Claude reaches through the chat's
// --mcp-config. A request without the token of a running chat's process is
// refused; Claude Code hides the permit tool from the model itself.
//
// Drover itself gets ox's typed tools, and its permit tool refuses
// anything its rules don't allow, but the one exact call a Send or Delete
// card's Go covers. A chat that continues a desktop thread or flies a run
// gets only the permit tool, which shows the call as a card and answers
// once Ashvin does.
func (m *Manager) PermitHandler() http.Handler {
	work := mcp.NewServer(&mcp.Implementation{Name: "ox", Version: "1"}, nil)
	m.addPermit(work)
	drover := mcp.NewServer(&mcp.Implementation{Name: "ox", Version: "1"}, nil)
	m.addPermit(drover)
	m.addTools(drover)
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if chat, ok := m.chatFor(r.Header); ok {
			if meta, err := m.cfg.Store.Get(chat); err == nil && roleOf(meta) == roleDrover {
				return drover
			}
		}
		return work
	}, &mcp.StreamableHTTPOptions{Stateless: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := m.chatFor(r.Header); !ok {
			http.Error(w, "unknown chat", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (m *Manager) addPermit(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "permit",
		Description: "Ox's permission prompt: shows the tool call to Ashvin in the chat and returns his answer.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in permitIn) (*mcp.CallToolResult, any, error) {
		var hdr http.Header
		if req.Extra != nil {
			hdr = req.Extra.Header
		}
		chat, ok := m.chatFor(hdr)
		if !ok {
			return answer(Deny, nil), nil, nil
		}
		meta, err := m.cfg.Store.Get(chat)
		if err != nil {
			return answer(Deny, nil), nil, nil
		}
		res, v := m.before(meta, in)
		if res != nil {
			return res, nil, nil
		}
		if roleOf(meta) == roleDrover {
			if ok, why := m.gate(chat, in.ToolName, in.Input); !ok {
				return refuse(why), nil, nil
			}
			return answer(Allow, in.Input), nil, nil
		}
		input, _ := json.Marshal(in.Input)
		decision, said := m.ask(ctx, chat, in.ToolName, in.ToolUseID, input, v.Learn)
		if decision == Wrote {
			return refuse(wroteReason(said)), nil, nil
		}
		if decision == Always {
			m.learn(chat, v.Learn)
			decision = Allow
		}
		if decision == Allow && v.Kind == kindSend {
			// His Allow covers this send again within the hour, with its
			// file as it was when the card went up.
			m.rememberGo(chat, v.Send)
		}
		return answer(decision, in.Input), nil, nil
	})
}

// sendGo is a send he allowed on a card in a thread's chat: the same send
// runs again within the hour with no second card.
type sendGo struct {
	chat string
	key  string
	at   time.Time
}

// bashKeys are what a Bash call may carry for ox to judge it: a call in
// the background ends before its command does.
var bashKeys = []string{"command", "description", "timeout"}

// prove judges a Bash or Read call from what it does.
func (m *Manager) prove(meta Meta, in permitIn) (shellVerdict, bool) {
	switch in.ToolName {
	case "Bash":
		for k := range in.Input {
			if !slices.Contains(bashKeys, k) {
				return shellVerdict{Kind: kindAsk, Why: "the call carries " + k}, true
			}
		}
		cmd, _ := in.Input["command"].(string)
		return classifyBash(cmd, m.policy(meta)), true
	case "Read":
		for k := range in.Input {
			if k != "file_path" && k != "offset" && k != "limit" {
				return shellVerdict{Kind: kindAsk}, true
			}
		}
		path, _ := in.Input["file_path"].(string)
		return classifyRead(path, m.policy(meta)), true
	}
	if _, _, ok := mcpName(in.ToolName); ok {
		return m.toolVerdict(in.ToolName, in.Input), true
	}
	return shellVerdict{Kind: kindAsk}, false
}

// before is what ox decides before any card. A read runs and folds into
// the turn's "Looked at" line; a secret is refused, not asked;
// bookkeeping runs and shows as ✓ lines once its result is back; a send he
// already allowed in this chat runs again. A nil result goes on to his
// card (a thread's chat) or Drover's gate.
func (m *Manager) before(meta Meta, in permitIn) (*mcp.CallToolResult, shellVerdict) {
	v, ok := m.prove(meta, in)
	if !ok {
		return nil, v
	}
	switch v.Kind {
	case kindRefuse:
		return refuse(secretRefusal + v.Why + "."), v
	case kindRead:
		if len(v.Local) == 0 && (in.ToolName == "Bash" || strings.HasPrefix(in.ToolName, "mcp__")) {
			m.log(meta.ID, Event{Kind: KindLooked, Text: in.ToolUseID})
		}
		for _, l := range v.Local {
			m.log(meta.ID, Event{Kind: KindAct, Text: l})
		}
		return answer(Allow, rewritten(in.Input, v)), v
	case kindBook:
		m.expect(meta.ID, in.ToolUseID, v.Books)
		return answer(Allow, rewritten(in.Input, v)), v
	case kindSend:
		if roleOf(meta) != roleDrover && m.goCovers(meta.ID, v.Send) {
			m.log(meta.ID, Event{Kind: KindAct, Text: "Ran again under your Allow this hour: " + clipRunes(v.Send.Line, 160)})
			return answer(Allow, rewritten(in.Input, v)), v
		}
	}
	return nil, v
}

// rewritten is a Bash call's input with the command ox checked, as it
// runs: past any alias or function in his shell. A call he allows on a
// card runs as he read it.
func rewritten(input map[string]any, v shellVerdict) map[string]any {
	if v.Run == "" {
		return input
	}
	out := make(map[string]any, len(input))
	for k, x := range input {
		out[k] = x
	}
	out["command"] = v.Run
	return out
}

// secretRefusal starts what Claude reads when ox refuses a secret read.
const secretRefusal = "ox refused this read: "

// policy is where a chat's commands run and what their reads may touch.
func (m *Manager) policy(meta Meta) shellPolicy {
	dir := m.cfg.Dir
	if roleOf(meta) != roleDrover && isDir(meta.Dir) {
		dir = meta.Dir
	}
	home := m.cfg.Home
	if home == "" {
		home, _ = livepath.Home()
	}
	p := readPolicy(home, m.Home(), dir)
	p.Learned = m.allowedFor()
	return p
}

// goCovers says he allowed the same send in this chat within the hour.
func (m *Manager) goCovers(chat string, s *sendCall) bool {
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.gos {
		if g.chat == chat && g.key == s.Key && now.Sub(g.at) <= goFor {
			return true
		}
	}
	return false
}

// rememberGo keeps his Allow of a send for the hour, dropping stale ones.
func (m *Manager) rememberGo(chat string, s *sendCall) {
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.gos[:0]
	for _, g := range m.gos {
		if now.Sub(g.at) <= goFor {
			kept = append(kept, g)
		}
	}
	m.gos = append(kept, sendGo{chat: chat, key: s.Key, at: now})
}

// refuse is the permit tool's no, with why.
func refuse(why string) *mcp.CallToolResult {
	b, _ := json.Marshal(map[string]any{"behavior": "deny", "message": why})
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// answer is the permit tool's reply in the shape Claude Code reads: allow
// with the input unchanged, or deny with why.
func answer(decision string, input map[string]any) *mcp.CallToolResult {
	var out map[string]any
	switch decision {
	case Allow:
		if input == nil {
			input = map[string]any{}
		}
		out = map[string]any{"behavior": "allow", "updatedInput": input}
	case Ended:
		out = map[string]any{"behavior": "deny", "message": "Ashvin stopped this turn before answering. Don't retry it."}
	case Why:
		out = map[string]any{"behavior": "deny", "message": "Ashvin hasn't said no. He asks: " + WhyText + " Answer him in a sentence or two, then make the same call again so he can allow it."}
	default:
		out = map[string]any{"behavior": "deny", "message": "Ashvin denied this in the ox chat. Don't retry it; say what you'd do instead, or ask him."}
	}
	b, _ := json.Marshal(out)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// chatFor finds the chat whose process holds the request's bearer token.
func (m *Manager) chatFor(h http.Header) (string, bool) {
	token, ok := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for t, chat := range m.tokens {
		if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			return chat, true
		}
	}
	return "", false
}

// wroteReason is what Claude reads when his message closed its card: the
// call didn't run, and his words say what to do instead.
func wroteReason(said string) string {
	return "Ashvin didn't answer the card: he wrote to you instead, so this call didn't run. His message:\n\n" + said + "\n\nRead it and adjust before your next step."
}

// ask puts a card in the chat and waits for his answer, the turn ending,
// or Claude giving up on the call. said is his message when he wrote in
// the chat instead.
func (m *Manager) ask(ctx context.Context, chat, tool, toolUseID string, input json.RawMessage, learn []string) (decision, said string) {
	card := randHex(8)
	pm := &permit{chat: chat, answer: make(chan string, 1), learn: learn}
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return Ended, ""
	}
	m.permits[card] = pm
	m.mu.Unlock()
	m.log(chat, Event{Kind: KindPermit, ID: card, Tool: tool, Input: input, Text: toolUseID, Learn: learn})
	m.settle(chat)

	select {
	case decision = <-pm.answer:
	case <-ctx.Done():
		m.mu.Lock()
		delete(m.permits, card)
		m.mu.Unlock()
		decision = Ended
	}
	m.mu.Lock()
	closing := m.closing
	m.mu.Unlock()
	if closing {
		return Ended, ""
	}
	if decision == Ended {
		m.log(chat, Event{Kind: KindDecided, ID: card, Decision: Ended})
	}
	m.settle(chat)
	if decision == Wrote {
		m.mu.Lock()
		said = pm.said
		m.mu.Unlock()
	}
	return decision, said
}

// Decide answers a card: Allow once, Always allow (only on a card that
// offers it), Deny, or Ask Drover why. Why doesn't run the call: Claude
// can't speak while its call waits on the card, so the card closes with
// his question, and Drover answers and asks again.
func (m *Manager) Decide(chat, card, decision string) error {
	if decision != Allow && decision != Always && decision != Deny && decision != Why {
		return ErrGone
	}
	m.mu.Lock()
	pm := m.permits[card]
	if pm == nil || pm.chat != chat || (decision == Always && len(pm.learn) == 0) {
		m.mu.Unlock()
		return ErrGone
	}
	delete(m.permits, card)
	m.mu.Unlock()
	m.log(chat, Event{Time: m.cfg.Now(), Kind: KindDecided, ID: card, Decision: decision})
	if decision == Why {
		m.log(chat, Event{Time: m.cfg.Now(), Kind: KindYou, Text: WhyText})
	}
	pm.answer <- decision
	return nil
}

// endPermitsLocked withdraws a chat's open cards. Holds m.mu.
func (m *Manager) endPermitsLocked(chat string) {
	for id, pm := range m.permits {
		if pm.chat == chat {
			delete(m.permits, id)
			pm.answer <- Ended
		}
	}
}

func (m *Manager) hasPermitLocked(chat string) bool {
	for _, pm := range m.permits {
		if pm.chat == chat {
			return true
		}
	}
	return false
}

// AskContext is what a chat opened from an ask sends Claude after his
// first message: the ask as home shows it.
func AskContext(a Ask) string {
	var b strings.Builder
	b.WriteString("This chat is about an ask on my ox home.\n")
	b.WriteString("- Kind: " + a.Kind + "\n")
	b.WriteString("- Ask: " + a.Text + "\n")
	if a.Where != "" {
		b.WriteString("- From: " + a.Where + "\n")
	}
	if a.Thread != "" {
		b.WriteString("- Desktop thread: " + a.Thread + "\n")
	}
	for _, f := range a.Facts {
		b.WriteString("- " + f + "\n")
	}
	if a.Link != "" {
		b.WriteString("- Link: " + a.Link + "\n")
	}
	b.WriteString("- Ask id in `ox asks`: " + a.ID)
	return b.String()
}
