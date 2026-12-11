// Package drover runs Drover chats: one Claude Code session per chat, on the
// standalone `claude` CLI under Ashvin's own login, with his user settings,
// in the ox checkout. A chat's process stays up while he talks and closes
// after a quiet spell; the next message reopens the same Claude session.
// Anything his settings don't already allow comes back to ox as a
// permission card that he answers in the chat. Drover itself changes things
// only through ox's typed tools (tools.go).
//
// A chat lives in ~/.ox/chats/<id>/: meta.json (title, Claude session id,
// state) and events.jsonl, the append-only log the chat page is drawn from.
package drover

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// State is whose move a chat is.
type State string

const (
	StateWorking State = "working" // a turn is running
	StatePermit  State = "permit"  // a permission card waits on him
	StateYours   State = "yours"   // the turn ended: his move
	StateClosed  State = "closed"  // he closed it
)

// ChatEnv names the chat in every command Drover runs, so a card it
// raises with ox card add comes back to this chat when he answers.
const ChatEnv = "OX_DROVER_CHAT"

// Ask is the home ask a chat was opened from.
type Ask struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Text   string   `json:"text"`
	Where  string   `json:"where,omitempty"`
	Thread string   `json:"thread,omitempty"` // the desktop thread's id, for a thread's question
	Facts  []string `json:"facts,omitempty"`
	Link   string   `json:"link,omitempty"`
}

// Meta is a chat's record.
type Meta struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Session string `json:"session"` // the Claude session id, chosen when the chat is made
	Started bool   `json:"started"` // Claude has the session, so it can be resumed
	State   State  `json:"state"`
	Ask     *Ask   `json:"ask,omitempty"`
	Draft   string `json:"draft,omitempty"` // what the input box starts with
	// A chat that continues a desktop thread: Thread is the thread's id
	// (local_…) and Fork its Claude session, forked on the first message so
	// the thread's own transcript is never written. Dir, Model and Effort
	// are the thread's. Queued is his reply, held until the thread's turn
	// ends.
	Thread string `json:"thread,omitempty"`
	Fork   string `json:"fork,omitempty"`
	Dir    string `json:"dir,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Queued string `json:"queued,omitempty"`
	// ForkUUID and ForkAt are where the fork copied the thread: the
	// desktop transcript's last entry when --fork-session ran. A thread
	// with turns after it has moved on in the app, and his next reply
	// makes a fresh copy (Prev, the copy before; Next, the one after,
	// set once this one is closed; Earlier, what the copy before did,
	// sent with the fresh copy's first message).
	ForkUUID string    `json:"forkUuid,omitempty"`
	ForkAt   time.Time `json:"forkAt,omitzero"`
	Prev     string    `json:"prev,omitempty"`
	Next     string    `json:"next,omitempty"`
	Earlier  string    `json:"earlier,omitempty"`
	// Main marks the one Drover chat docked beside Today: every track's,
	// and where cards Drover raises and the answers to them go.
	Main bool `json:"main,omitempty"`
	// Run is the engine's run he flies in this chat (g3-2): the chat works
	// in the run's worktree, on its Claude session when it has one. Brief
	// goes with his first message to a chat that starts fresh.
	Run   string `json:"run,omitempty"`
	Brief string `json:"brief,omitempty"`
	// Plan is the plan Drover showed him: nothing changes before his Go,
	// and its steps show live once he gives it.
	Plan *Plan `json:"plan,omitempty"`
	// Undid is what he undid since Drover's last message: its next
	// message says so, so Drover doesn't take it as still done.
	Undid []string `json:"undid,omitempty"`
	// Track is the label of the track whose chat this is: one per track,
	// made on the first message on the track's page. A track chat is
	// Drover-class, working for that track only. On the Main chat it's
	// what an earlier ox kept there, and means nothing: read OnTrack.
	Track string `json:"track,omitempty"`
	// Fresh is when the chat's Claude session last started fresh (the
	// morning, or New chat); zero means when the chat was made. Seed goes
	// with the first message of a fresh session: the last words before it.
	Fresh time.Time `json:"fresh,omitzero"`
	Seed  string    `json:"seed,omitempty"`
	// Report is a track chat's line for Drover, set when a turn ends:
	// what ox reads in its goals and cards, then its last words.
	Report   string    `json:"report,omitempty"`
	ReportAt time.Time `json:"reportAt,omitzero"`
	// Handed are messages Drover handed over or asked here whose turn
	// hasn't ended: what this chat puts up goes back to Drover's chat.
	Handed  []Handoff `json:"handed,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Closed  time.Time `json:"closed,omitzero"`
}

// Kind is what an event in a chat's log is.
type Kind string

const (
	KindYou     Kind = "you"     // his message
	KindDrover  Kind = "drover"  // Drover's text
	KindTool    Kind = "tool"    // a tool call
	KindResult  Kind = "result"  // a tool call's result
	KindPermit  Kind = "permit"  // a permission card
	KindDecided Kind = "decided" // his answer to a card, or the card ending unanswered
	KindEnd     Kind = "end"     // a turn ended
	KindError   Kind = "error"   // a turn failed; Fix says what he can do
	KindProc    Kind = "proc"    // the process started or closed; not drawn
	KindAct     Kind = "act"     // something a tool did: a ✓ line, with Undo when ID names an act
	KindUndone  Kind = "undone"  // he undid the act ID names
	KindCard    Kind = "card"    // a card a tool raised (ID): it shows in the chat
	KindPlan    Kind = "plan"    // a plan's card (ID)
	KindRead    Kind = "read"    // Drover read the message he sent mid-turn (ID: its seq)
	KindLooked  Kind = "looked"  // ox proved a call (Text: its tool_use id) only reads: it ran with no card
	KindFresh   Kind = "fresh"   // the chat started fresh: Text says when, Context links the chat before
	KindHand    Kind = "hand"    // Drover handed his ask to a track's chat (ID), or asked it (Tool "ask")
	KindHeard   Kind = "heard"   // what that track's chat (ID) put up, or its answer (Context)
)

// FromDrover marks a message in a track's chat that Drover handed over or
// asked: Drover's words, never his.
const FromDrover = "drover"

// Handoff is a message Drover sent a track's chat, waiting on that chat's
// turn to end.
type Handoff struct {
	ID     string `json:"id"`
	Seq    int    `json:"seq"`    // the message in this chat
	Drover string `json:"drover"` // the Drover chat it came from
	Ask    bool   `json:"ask,omitempty"`
}

// Fixes an error can offer, beyond Try again.
const (
	FixSignIn   = "signin"   // claude is signed out
	FixInstall  = "install"  // there's no claude to run
	FixSettings = "settings" // Drover's settings file can't be read
)

// Decisions on a permission card.
const (
	Allow = "allow"
	Deny  = "deny"
	Why   = "why"   // he asked Drover why it wants the call; it doesn't run
	Ended = "ended" // the turn ended first: stopped, or ox restarted
	Wrote = "wrote" // he wrote in the chat instead: the call doesn't run, his words say why
)

// WhyText is his message when he asks Drover why it wants a call.
const WhyText = "Why do you want to run that?"

// Event is one line of a chat's log.
type Event struct {
	Seq      int             `json:"seq"`
	Time     time.Time       `json:"time"`
	Kind     Kind            `json:"kind"`
	Text     string          `json:"text,omitempty"`
	Context  string          `json:"context,omitempty"` // you: what went to Claude after his words
	Tool     string          `json:"tool,omitempty"`
	ID       string          `json:"id,omitempty"` // tool_use id, or a card's id
	Input    json.RawMessage `json:"input,omitempty"`
	IsError  bool            `json:"is_error,omitempty"`
	Decision string          `json:"decision,omitempty"`
	Fix      string          `json:"fix,omitempty"`
	Steer    bool            `json:"steer,omitempty"` // you: sent while Drover worked, read before its next step
	Learn    []string        `json:"learn,omitempty"` // a card: what its Always allow would remember
	// From marks a message as Drover's (FromDrover), handed over or asked
	// in a track's chat; Track is the track a hand or heard line names.
	From  string `json:"from,omitempty"`
	Track string `json:"track,omitempty"`
	// Cost is what the turn an end line closes cost, in USD, from Claude's
	// total_cost_usd; none when Claude printed none or it can't be known.
	Cost float64 `json:"cost,omitempty"`
}

// Store keeps chats under Dir (~/.ox/chats).
type Store struct {
	Dir string

	mu  sync.Mutex     // one writer per process; chats aren't shared between servers
	seq map[string]int // each chat's last event number, once read
}

// NewStore is the chat store under oxHome.
func NewStore(oxHome string) *Store { return &Store{Dir: filepath.Join(oxHome, "chats")} }

// Create makes a chat. Its id sorts by time.
func (s *Store) Create(title string, ask *Ask, draft string, now time.Time) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := Meta{
		ID:      now.UTC().Format("20060102-150405") + "-" + randHex(3),
		Title:   title,
		Session: uuid.NewString(),
		State:   StateYours,
		Ask:     ask,
		Draft:   draft,
		Created: now,
		Updated: now,
	}
	if err := os.MkdirAll(s.dir(m.ID), 0o700); err != nil {
		return Meta{}, err
	}
	return m, s.writeMeta(m)
}

// ForThread is the chat that continues a desktop thread now, if there is
// one: the newest copy, not one a fresh copy took over from.
func (s *Store) ForThread(thread string) (Meta, bool) {
	if thread == "" {
		return Meta{}, false
	}
	chats, _ := s.List()
	for _, c := range chats {
		if c.Thread == thread && c.Next == "" {
			return c, true
		}
	}
	return Meta{}, false
}

// ForTrack is a track's chat, if it has one yet.
func (s *Store) ForTrack(label string) (Meta, bool) {
	if label == "" {
		return Meta{}, false
	}
	chats, _ := s.List()
	for _, c := range chats {
		if c.OnTrack() == label {
			return c, true
		}
	}
	return Meta{}, false
}

// OnTrack is the track whose chat this is; "" for Drover's own chat and
// every other.
func (m Meta) OnTrack() string {
	if m.Main {
		return ""
	}
	return m.Track
}

// Get reads a chat's record.
func (s *Store) Get(id string) (Meta, error) {
	if !validID(id) {
		return Meta{}, os.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(s.dir(id), "meta.json"))
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return Meta{}, fmt.Errorf("chat %s: %w", id, err)
	}
	return m, nil
}

// Update changes a chat's record under the store's lock.
func (s *Store) Update(id string, now time.Time, change func(*Meta)) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.Get(id)
	if err != nil {
		return Meta{}, err
	}
	change(&m)
	m.Updated = now
	return m, s.writeMeta(m)
}

// List is every chat, newest first. Unreadable ones are skipped.
func (s *Store) List() ([]Meta, error) {
	ents, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if m, err := s.Get(e.Name()); err == nil {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// Append adds events to a chat's log, numbering them after the last one.
func (s *Store) Append(id string, evs ...Event) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, err := s.lastSeq(id)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir(id), "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buf bytes.Buffer
	for i := range evs {
		last++
		evs[i].Seq = last
		b, err := json.Marshal(evs[i])
		if err != nil {
			return nil, err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		return nil, err
	}
	s.seq[id] = last
	return evs, nil
}

// Events reads a chat's log. A line that doesn't parse is skipped.
func (s *Store) Events(id string) ([]Event, error) {
	if !validID(id) {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(filepath.Join(s.dir(id), "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 16<<20)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out, sc.Err()
}

// Path is a file in a chat's folder.
func (s *Store) Path(id, name string) string { return filepath.Join(s.dir(id), name) }

// TokenPath is a chat's MCP config, which holds its bearer token:
// ~/.ox/drover-mcp/<id>.json, outside the chats folder Drover may read,
// since Claude's grep -r reads past deny rules wherever reads are allowed.
func (s *Store) TokenPath(id string) string {
	return filepath.Join(filepath.Dir(s.Dir), "drover-mcp", id+".json")
}

func (s *Store) lastSeq(id string) (int, error) {
	if s.seq == nil {
		s.seq = map[string]int{}
	}
	if n, ok := s.seq[id]; ok {
		return n, nil
	}
	evs, err := s.Events(id)
	if err != nil {
		return 0, err
	}
	if len(evs) == 0 {
		return 0, nil
	}
	return evs[len(evs)-1].Seq, nil
}

func (s *Store) dir(id string) string { return filepath.Join(s.Dir, id) }

func (s *Store) writeMeta(m Meta) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir(m.ID), "meta.json.tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir(m.ID), "meta.json"))
}

// validID keeps an id from a URL to one folder name under the store.
func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r == '-') {
			return false
		}
	}
	return !strings.HasPrefix(id, "-")
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
