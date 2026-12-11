package drover

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/usage"
)

// IdleAfter is how long a chat's process stays up with nothing to do.
const IdleAfter = 15 * time.Minute

// stopGrace is how long Stop waits for Claude to end the turn on its own
// before it ends the process.
var stopGrace = 10 * time.Second

// Errors the web layer maps to answers.
var (
	ErrBusy = errors.New("Drover is still on the last message")
	ErrGone = errors.New("that card was already answered")
)

// Config is what a Manager runs chats with.
type Config struct {
	Store     *Store
	Bin       string   // claude; empty means claude on PATH
	Dir       string   // where Drover works: the ox checkout
	Env       []string // already cleaned of keys and secrets
	PermitURL string   // ox serve's MCP endpoint for the permit tool
	Settings  string   // Drover's settings file; empty means drover/settings.json beside the chats
	Idle      time.Duration
	Now       func() time.Time
	OnChange  func() // a chat's state changed, so home did too
	// For Drover's typed tools: Claude's folder (~/.claude) for memory and
	// skills, yoke for tasks, whether a memory save asks first, and how a
	// look runs ox and gh.
	Claude    string
	Tasks     Tasks
	MemoryAsk bool
	Ox        string                                                                // the ox binary; empty means ox on PATH
	Run       func(ctx context.Context, bin string, args ...string) ([]byte, error) // empty means exec
	// Home is his home folder, for ~ and $HOME in a command ox checks;
	// empty means the real one. Yoke is yoke's event log, for the ✓
	// lines of bookkeeping a command did.
	Home string
	Yoke Yoke
	// Projects is Claude's transcripts folder (~/.claude/projects), where a
	// fork's point is read; empty means a fork counts from its chat's start.
	Projects string
	// Tracks are the tracks a chat can belong to (tracks.yaml), read
	// when needed. DayStart is the start of his hours on a day: Drover's
	// chat and each track's start fresh with the first message after it.
	// Nil means no fresh start each morning.
	Tracks   func() []TrackInfo
	DayStart func(now time.Time) time.Time
	// Usage keeps what each chat's Claude prints about his plan: the
	// windows' readings and each turn's cost. No Dir keeps nothing.
	Usage usage.Store
}

// Manager runs each open chat's claude process and the permission cards
// between them and the page.
type Manager struct {
	cfg Config

	mu      sync.Mutex
	live    map[string]*proc   // chat id → its running claude
	tokens  map[string]string  // permit token → chat id
	permits map[string]*permit // card id → the call waiting on it
	subs    map[string]map[chan struct{}]struct{}
	closing bool
	engine  Engine
	readers sync.WaitGroup        // each process's reader, to its last write
	expects map[string]*expected  // tool_use id → bookkeeping waiting on its result
	gos     []sendGo              // sends he allowed in a thread's chat
	heard   map[string]chan heard // a hand-over's id → its wait

	sendMu sync.Mutex // one message at a time: the busy check and the send
	forkMu sync.Mutex // one chat per desktop thread
}

type proc struct {
	chat     string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	token    string
	exited   chan struct{}
	spawned  time.Time
	ready    bool // Claude said init
	busy     bool // a turn is running
	stopping bool // Stop asked it to end the turn
	quitting bool // closing on purpose: idle, Close, or shutdown
	last     time.Time
	errTail  *tail
	draft    string // Drover's text so far, until the whole message is logged
	meter    *usage.Meter
}

type permit struct {
	chat   string
	answer chan string
	said   string   // what he wrote, when his message closed the card
	learn  []string // what Always allow on it remembers; none: no Always
}

// NewManager is a Manager over cfg.
func NewManager(cfg Config) *Manager {
	if cfg.Bin == "" {
		cfg.Bin = "claude"
	}
	if cfg.Idle == 0 {
		cfg.Idle = IdleAfter
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Settings == "" && cfg.Store != nil {
		cfg.Settings = SettingsPath(filepath.Dir(cfg.Store.Dir))
	}
	if cfg.Ox == "" {
		cfg.Ox = "ox"
	}
	if cfg.Run == nil {
		cfg.Run = runOut
	}
	return &Manager{cfg: cfg, live: map[string]*proc{}, tokens: map[string]string{}, permits: map[string]*permit{}, subs: map[string]map[chan struct{}]struct{}{}, expects: map[string]*expected{}}
}

// Store is the chats' store.
func (m *Manager) Store() *Store { return m.cfg.Store }

// SettingsPath is Drover's settings file: what it runs without a card.
func (m *Manager) SettingsPath() string { return m.cfg.Settings }

// Start makes a chat and sends its first message.
func (m *Manager) Start(text string, ask *Ask) (Meta, error) {
	title := clipRunes(firstLine(text), 70)
	if ask != nil {
		title = clipRunes(firstLine(ask.Text), 70)
	}
	meta, err := m.cfg.Store.Create(title, ask, "", m.cfg.Now())
	if err != nil {
		return Meta{}, err
	}
	if strings.TrimSpace(text) == "" {
		return meta, nil
	}
	return meta, m.Send(meta.ID, text)
}

// Open makes a chat about an ask without sending anything: the input box
// starts with draft, and his first message carries the ask.
func (m *Manager) Open(ask Ask, draft string) (Meta, error) {
	meta, err := m.cfg.Store.Create(clipRunes(firstLine(ask.Text), 70), &ask, draft, m.cfg.Now())
	if err == nil {
		m.changed(meta.ID)
	}
	return meta, err
}

// ThreadRef is a desktop thread a chat continues: its id (local_…), title,
// Claude session, folder, model and effort. Fresh says the thread moved on
// in the app since its chat forked it (MovedOn): a new copy takes over.
type ThreadRef struct {
	ID, Title, Session, Dir, Model, Effort string
	Fresh                                  bool
}

var (
	threadRef = regexp.MustCompile(`^local_[A-Za-z0-9-]{1,64}$`)
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\[\]-]{0,63}$`)
	efforts   = []string{"low", "medium", "high", "xhigh", "max"}
)

// Continue sends his message to the chat that continues a desktop thread,
// making the chat on his first reply, and a fresh one when the thread moved
// on in the app (t.Fresh): the old copy closes, and its gist goes with his
// first message to the new one. queue holds the reply until SendQueued,
// for a thread still in the middle of a turn.
func (m *Manager) Continue(t ThreadRef, text string, queue bool) (Meta, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Meta{}, errors.New("the message is empty")
	}
	if !threadRef.MatchString(t.ID) || !sessionID.MatchString(t.Session) {
		return Meta{}, fmt.Errorf("can't continue %q: it has no Claude session yet", t.ID)
	}
	m.forkMu.Lock()
	meta, ok := m.cfg.Store.ForThread(t.ID)
	prev := ""
	if ok && t.Fresh && meta.State != StateWorking && meta.State != StatePermit {
		prev, ok = meta.ID, false
	}
	if !ok {
		earlier := ""
		if prev != "" {
			evs, _ := m.cfg.Store.Events(prev)
			earlier = CopyNote(evs)
		}
		var err error
		meta, err = m.cfg.Store.Create(clipRunes(firstLine(t.Title), 70), nil, "", m.cfg.Now())
		if err == nil {
			meta, err = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) {
				c.Thread, c.Fork, c.Dir, c.Prev, c.Earlier = t.ID, t.Session, t.Dir, prev, earlier
				if modelName.MatchString(t.Model) {
					c.Model = t.Model
				}
				if slices.Contains(efforts, t.Effort) {
					c.Effort = t.Effort
				}
			})
		}
		if err == nil && prev != "" {
			err = m.retire(prev, meta.ID)
		}
		if err != nil {
			m.forkMu.Unlock()
			return Meta{}, err
		}
	}
	m.forkMu.Unlock()
	if queue {
		meta, err := m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) {
			if c.Queued != "" {
				text = c.Queued + "\n\n" + text
			}
			c.Queued, c.Draft = text, ""
		})
		m.changed(meta.ID)
		return meta, err
	}
	return meta, m.Send(meta.ID, text)
}

// retire closes the copy a fresh one took over from: it stays in ox's
// history, read-only, pointing at the copy after it.
func (m *Manager) retire(old, next string) error {
	if err := m.Close(old); err != nil {
		return err
	}
	_, err := m.cfg.Store.Update(old, m.cfg.Now(), func(c *Meta) { c.Next = next })
	m.changed(old)
	return err
}

// SendQueued sends the reply a chat held for its thread's turn, or its
// own, to end. A chat still working keeps it until its turn ends.
func (m *Manager) SendQueued(id string) error {
	meta, err := m.cfg.Store.Get(id)
	if err != nil || meta.Queued == "" || meta.State == StateWorking || meta.State == StatePermit {
		return err
	}
	if _, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) { c.Queued = "" }); err != nil {
		return err
	}
	return m.Send(id, meta.Queued)
}

// Unqueue takes back a held reply: it goes back in the input box.
func (m *Manager) Unqueue(id string) error {
	_, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
		if c.Queued != "" {
			c.Draft, c.Queued = c.Queued, ""
		}
	})
	m.changed(id)
	return err
}

func isDir(p string) bool {
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Send writes his message to the chat's claude, starting it if it isn't up.
// The chat's first message carries the ask it was opened from.
func (m *Manager) Send(id, text string) error { return m.send(id, text, "") }

// SendContext is Send with context Claude reads after his words: what ox
// did on them, say.
func (m *Manager) SendContext(id, text, context string) error { return m.send(id, text, context) }

// MainTitle is the docked chat's title.
const MainTitle = "Drover"

// Main is the docked Drover chat, if it was ever started.
func (m *Manager) Main() (Meta, bool) {
	metas, _ := m.cfg.Store.List()
	var out Meta
	found := false
	for _, c := range metas {
		if c.Main && (!found || c.Created.After(out.Created)) {
			out, found = c, true
		}
	}
	return out, found
}

// Say sends his message to the docked chat, making it the first time and
// reopening it if he closed it. context goes to Claude after his words: the
// card he asked about, say.
func (m *Manager) Say(text, context string) (Meta, error) {
	if strings.TrimSpace(text) == "" {
		return Meta{}, errors.New("the message is empty")
	}
	meta, err := m.mainChat()
	if err != nil {
		return Meta{}, err
	}
	return meta, m.send(meta.ID, text, context)
}

// mainChat is the docked chat, made the first time.
func (m *Manager) mainChat() (Meta, error) {
	m.forkMu.Lock()
	defer m.forkMu.Unlock()
	if meta, ok := m.Main(); ok {
		return meta, nil
	}
	meta, err := m.cfg.Store.Create(MainTitle, nil, "", m.cfg.Now())
	if err != nil {
		return Meta{}, err
	}
	return m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) { c.Main = true })
}

func (m *Manager) send(id, text, context string) error {
	_, err := m.sendAs(id, Event{Text: text, Context: context}, nil)
	return err
}

// sendAs sends a message: his, or Drover's words in a track's chat (From).
// A chat due to start fresh does so first. logged runs once the message is
// in the log, before Claude has it.
func (m *Manager) sendAs(id string, you Event, logged func(Event) error) (Event, error) {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	you.Text = strings.TrimSpace(you.Text)
	if you.Text == "" {
		return Event{}, errors.New("the message is empty")
	}
	meta, err := m.cfg.Store.Get(id)
	if err != nil {
		return Event{}, err
	}
	if meta.State == StateWorking || meta.State == StatePermit {
		return Event{}, ErrBusy
	}
	if m.dueFresh(meta, m.cfg.Now()) {
		if meta, err = m.startFresh(meta, FreshMorning); err != nil {
			return Event{}, err
		}
	}
	you.Time, you.Kind, you.Context = m.cfg.Now(), KindYou, strings.TrimSpace(you.Context)
	first := !m.sent(id)
	switch {
	case !first:
	case meta.Ask != nil && !meta.Started:
		you.Context = AskContext(*meta.Ask)
	case meta.Run != "":
		you.Context = strings.TrimSpace(FlyNote + "\n\n" + meta.Brief)
	case meta.Brief != "" && !meta.Started:
		you.Context = meta.Brief
	case meta.Earlier != "" && !meta.Started:
		you.Context = meta.Earlier
	}
	if first && meta.Seed != "" && !meta.Started {
		you.Context = strings.TrimSpace(you.Context + "\n\n" + meta.Seed)
	}
	if note := undidNote(meta.Undid); note != "" {
		you.Context = strings.TrimSpace(you.Context + "\n\n" + note)
	}
	evs, err := m.cfg.Store.Append(id, you)
	if err != nil {
		return Event{}, err
	}
	you = evs[0]
	if len(meta.Undid) > 0 {
		if _, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) { c.Undid = c.Undid[min(len(meta.Undid), len(c.Undid)):] }); err != nil {
			return Event{}, err
		}
	}
	if logged != nil {
		if err := logged(you); err != nil {
			return Event{}, err
		}
	}
	return you, m.deliver(id, content(you))
}

// Retry sends his last message again, after a turn that failed.
func (m *Manager) Retry(id string) error {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	meta, err := m.cfg.Store.Get(id)
	if err != nil {
		return err
	}
	if meta.State == StateWorking || meta.State == StatePermit {
		return ErrBusy
	}
	evs, err := m.cfg.Store.Events(id)
	if err != nil {
		return err
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == KindYou {
			return m.deliver(id, content(evs[i]))
		}
	}
	return errors.New("there's no message to send again")
}

// content is what a message of his sends Claude: his words, then the ask
// it carries. Drover's words in a track's chat come after what says they're
// Drover's.
func content(you Event) string {
	if you.From == FromDrover {
		return strings.TrimSpace(you.Context + "\n\nDrover's words:\n" + you.Text)
	}
	if you.Context == "" {
		return you.Text
	}
	return you.Text + "\n\n" + you.Context
}

// deliver starts a turn: the chat is working, its claude is up, and the
// message is on its way.
func (m *Manager) deliver(id, text string) error {
	meta, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
		c.State, c.Draft, c.Closed = StateWorking, "", time.Time{}
	})
	if err != nil {
		return err
	}
	m.changed(id)

	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.ensure(meta)
	if err != nil {
		m.failLocked(id, "Drover couldn't start: "+err.Error(), fixFor(err))
		return nil
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
	if _, err := p.stdin.Write(append(line, '\n')); err != nil {
		p.quitting = true
		killGroup(p)
		m.failLocked(id, "Drover's process closed before it took the message", "")
		return nil
	}
	p.busy, p.last = true, m.cfg.Now()
	return nil
}

// sent reports a chat that already has one of his messages.
func (m *Manager) sent(id string) bool {
	evs, _ := m.cfg.Store.Events(id)
	for _, ev := range evs {
		if ev.Kind == KindYou {
			return true
		}
	}
	return false
}

// ensure returns the chat's running claude, starting one. Holds m.mu.
func (m *Manager) ensure(meta Meta) (*proc, error) {
	if p := m.live[meta.ID]; p != nil {
		return p, nil
	}
	if m.closing {
		return nil, errors.New("ox serve is shutting down")
	}
	token := randHex(16)
	cfgJSON, err := mcpConfig(m.cfg.PermitURL, token)
	if err != nil {
		return nil, err
	}
	cfgPath := m.cfg.Store.TokenPath(meta.ID)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(cfgPath, cfgJSON, 0o600); err != nil {
		return nil, err
	}
	_ = os.Remove(m.cfg.Store.Path(meta.ID, "mcp.json"))
	// His Drover settings plus the floor, read fresh for every process: an
	// edit reaches a chat the next time its claude starts.
	r := roleOf(meta)
	settings, err := chatSettings(m.cfg.Settings, r)
	if err != nil {
		return nil, err
	}
	setPath := m.cfg.Store.Path(meta.ID, "settings.json")
	if err := os.WriteFile(setPath, settings, 0o600); err != nil {
		return nil, err
	}
	args := Args(meta, cfgPath, setPath)
	if r == roleDrover {
		agents := m.cfg.Store.Path(meta.ID, "agents.json")
		if err := os.WriteFile(agents, explorerJSON(), 0o600); err != nil {
			return nil, err
		}
		args = droverArgs(args, agents, m.rulesFor(meta))
	} else {
		args = append(args, "--append-system-prompt", WorkRules)
	}
	if err := checkArgs(args); err != nil {
		return nil, err
	}
	if err := checkFork(meta, args); err != nil {
		return nil, err
	}
	if slices.Contains(args, "--fork-session") {
		m.recordFork(meta)
	}
	stderr, err := os.OpenFile(m.cfg.Store.Path(meta.ID, "stderr.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	p := &proc{chat: meta.ID, token: token, exited: make(chan struct{}), spawned: m.cfg.Now(), errTail: &tail{max: 2048}}
	p.meter = m.cfg.Usage.Meter(usage.KindChat, meta.ID, p.spawned)
	cmd := exec.Command(m.cfg.Bin, args...)
	cmd.Dir = m.cfg.Dir
	if isDir(meta.Dir) {
		// A desktop thread's chat works where the thread did. Once its
		// worktree is gone it works in Drover's folder: Claude finds the
		// session from any folder.
		cmd.Dir = meta.Dir
	}
	// No Anthropic key or token, and none of a desktop thread's Claude
	// variables: Drover runs on the CLI's own login only.
	cmd.Env = append(crew.CleanEnv(m.cfg.Env, nil), ChatEnv+"="+meta.ID)
	cmd.Stderr = io.MultiWriter(stderr, p.errTail)
	// Its own process group: Ctrl-C in ox serve's terminal doesn't reach
	// it, and ending it reaches every command it ran.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stderr.Close()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stderr.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stderr.Close()
		return nil, err
	}
	p.cmd, p.stdin = cmd, stdin
	m.live[meta.ID] = p
	m.tokens[token] = meta.ID
	m.readers.Add(1)
	go m.read(p, stdout, stderr)
	return p, nil
}

// read turns the process's stream into the chat's events until it ends.
func (m *Manager) read(p *proc, stdout io.Reader, stderr io.Closer) {
	defer m.readers.Done()
	rd := bufio.NewReaderSize(stdout, 1<<16)
	for {
		b, err := rd.ReadBytes('\n')
		if line := bytes.TrimSpace(b); len(line) > 0 {
			m.take(p, parse(line))
		}
		if err != nil {
			break
		}
	}
	_ = p.cmd.Wait()
	stderr.Close()
	close(p.exited)
	m.exited(p)
}

// take applies one parsed line to the chat. Once ox serve is shutting
// down, nothing more is logged: Recover ends the turn at the next start.
func (m *Manager) take(p *proc, got parsed) {
	m.mu.Lock()
	closing := m.closing
	m.mu.Unlock()
	if closing {
		return
	}
	now := m.cfg.Now()
	if got.init {
		m.mu.Lock()
		first := !p.ready
		p.ready = true
		m.mu.Unlock()
		if first {
			m.log(p.chat, Event{Kind: KindProc, Text: fmt.Sprintf("ready in %.1fs", now.Sub(p.spawned).Seconds())})
		}
		if got.session != "" {
			_, _ = m.cfg.Store.Update(p.chat, now, func(c *Meta) { c.Started, c.Session = true, got.session })
		}
	}
	if got.replay != "" {
		m.markRead(p.chat, got.replay)
	}
	if got.limits != nil {
		_ = m.cfg.Usage.Seen(usage.ClaudeWindows(got.limits, now), now)
	}
	var cost float64
	if got.result != nil {
		cost, _ = p.meter.Result(got.result, now)
	}
	m.mu.Lock()
	if got.reset {
		p.draft = ""
	}
	p.draft += got.delta
	if got.turnEnd {
		p.draft = ""
	}
	m.mu.Unlock()
	if got.delta != "" {
		m.notify(p.chat)
	}
	m.mu.Lock()
	stopping := p.stopping
	// Claude can start a turn of its own, when a background task it
	// started finishes: the chat is working until that turn ends.
	woke := !p.busy && !got.turnEnd && len(got.events) > 0
	if woke {
		p.busy = true
	}
	m.mu.Unlock()
	if woke {
		m.settle(p.chat)
	}
	var results []string
	for _, ev := range got.events {
		if got.turnEnd && stopping {
			// The turn ended because he stopped it: say so, not the error.
			ev = Event{Kind: KindEnd, Text: "stopped"}
		}
		if got.turnEnd && (ev.Kind == KindEnd || ev.Kind == KindError) {
			ev.Cost = cost
		}
		ev.Time = now
		m.log(p.chat, ev)
		if ev.Kind == KindResult {
			results = append(results, ev.ID)
		}
	}
	if len(results) > 0 || got.turnEnd {
		m.landed(p.chat, results, got.turnEnd)
	}
	if !got.turnEnd {
		return
	}
	m.mu.Lock()
	p.busy, p.stopping, p.last = false, false, now
	m.endPermitsLocked(p.chat)
	m.mu.Unlock()
	m.turnEnded(p.chat) // its line is kept before it reads as idle
	m.settle(p.chat)
	go m.sendAfter(p.chat)
}

// exited cleans up after a process ends. A turn it left running ends with
// an error, unless it was stopped or ox is shutting down.
func (m *Manager) exited(p *proc) {
	m.mu.Lock()
	if m.live[p.chat] == p {
		delete(m.live, p.chat)
	}
	delete(m.tokens, p.token)
	m.endPermitsLocked(p.chat)
	busy, stopping, quitting, ready, closing := p.busy, p.stopping, p.quitting, p.ready, m.closing
	m.mu.Unlock()
	if closing {
		return
	}
	now := m.cfg.Now()
	m.log(p.chat, Event{Time: now, Kind: KindProc, Text: "closed"})
	m.landed(p.chat, nil, true)
	switch {
	case busy && stopping:
		m.log(p.chat, Event{Time: now, Kind: KindEnd, Text: "stopped"})
	case busy:
		why := p.errTail.String()
		if strings.Contains(why, "No conversation found") {
			// Claude lost the session: the next message starts a new one.
			_, _ = m.cfg.Store.Update(p.chat, now, func(c *Meta) { c.Started, c.Session = false, uuid.NewString() })
			m.log(p.chat, Event{Time: now, Kind: KindError, Text: "Claude no longer has this chat's session, so Drover starts a fresh one when you try again."})
			break
		}
		text := "Drover's process ended before it answered"
		if line := firstLine(why); line != "" {
			text += ": " + line
		}
		fix := ""
		if signedOut(why) {
			fix = FixSignIn
		}
		if !ready && why == "" {
			text = "Drover's process ended before it started"
		}
		m.log(p.chat, Event{Time: now, Kind: KindError, Text: text, Fix: fix})
	case !quitting:
		// It closed between turns on its own; the next message reopens it.
	}
	if busy {
		m.turnEnded(p.chat)
	}
	m.settle(p.chat)
}

// settle sets the chat's state from its process: working while a turn runs,
// permit while a card waits, his move otherwise. A closed chat stays closed.
func (m *Manager) settle(id string) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	state := StateYours
	if p := m.live[id]; p != nil && p.busy {
		state = StateWorking
	}
	for _, pm := range m.permits {
		if pm.chat == id {
			state = StatePermit
		}
	}
	m.mu.Unlock()
	_, _ = m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
		if c.State != StateClosed || state != StateYours {
			c.State = state
		}
	})
	m.changed(id)
}

// failLocked ends a turn that never reached Claude. Holds m.mu.
func (m *Manager) failLocked(id, text, fix string) {
	now := m.cfg.Now()
	go func() {
		m.log(id, Event{Time: now, Kind: KindError, Text: text, Fix: fix})
		m.settle(id)
	}()
}

func fixFor(err error) string {
	var bad *SettingsError
	switch {
	case errors.As(err, &bad):
		return FixSettings
	case errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist):
		return FixInstall
	}
	return ""
}

// Stop ends the running turn: any card waiting is withdrawn and Claude is
// asked to interrupt. If it hasn't ended the turn in stopGrace, its process
// is ended; the next message resumes the session.
func (m *Manager) Stop(id string) error {
	m.endSteps(id)
	m.holdAfter(id)
	m.mu.Lock()
	p := m.live[id]
	if p == nil || !p.busy {
		m.mu.Unlock()
		m.settle(id)
		return nil
	}
	p.stopping = true
	m.endPermitsLocked(id)
	req, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": "stop-" + randHex(4), "request": map[string]any{"subtype": "interrupt"}})
	_, werr := p.stdin.Write(append(req, '\n'))
	m.mu.Unlock()
	if werr != nil {
		killGroup(p)
		return nil
	}
	grace := stopGrace
	go func() {
		select {
		case <-p.exited:
		case <-time.After(grace):
			m.mu.Lock()
			still := p.busy
			if still {
				p.quitting = true
			}
			m.mu.Unlock()
			if still {
				killGroup(p)
			}
		}
	}()
	return nil
}

// Close ends a chat: its process closes and it moves to Done today.
func (m *Manager) Close(id string) error {
	if _, err := m.cfg.Store.Get(id); err != nil {
		return err
	}
	m.mu.Lock()
	p := m.live[id]
	m.endPermitsLocked(id)
	m.mu.Unlock()
	if p != nil {
		m.quit(p)
	}
	_, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) { c.State, c.Closed = StateClosed, m.cfg.Now() })
	m.changed(id)
	return err
}

// Reopen brings a closed chat back: his move.
func (m *Manager) Reopen(id string) error {
	_, err := m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
		if c.State == StateClosed {
			c.State, c.Closed = StateYours, time.Time{}
		}
	})
	m.changed(id)
	return err
}

// quit closes a process on purpose: stdin closes so Claude exits on its
// own, and after stopGrace the process group is ended.
func (m *Manager) quit(p *proc) {
	m.mu.Lock()
	p.quitting = true
	m.mu.Unlock()
	_ = p.stdin.Close()
	grace := stopGrace
	go func() {
		select {
		case <-p.exited:
		case <-time.After(grace):
			killGroup(p)
		}
	}()
}

// Sweep closes processes that have had nothing to do for the idle time.
func (m *Manager) Sweep(now time.Time) {
	m.mu.Lock()
	var idle []*proc
	for id, p := range m.live {
		if p.busy || p.quitting || m.hasPermitLocked(id) {
			continue
		}
		if now.Sub(p.last) >= m.cfg.Idle {
			idle = append(idle, p)
		}
	}
	m.mu.Unlock()
	for _, p := range idle {
		m.quit(p)
	}
}

// Draft is the text Drover is writing in the chat right now, before the
// whole message is in the log.
func (m *Manager) Draft(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.live[id]; p != nil && p.busy {
		return p.draft
	}
	return ""
}

// Live reports whether a chat's process is up.
func (m *Manager) Live(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live[id] != nil
}

// Recover runs when ox serve starts. A chat that was mid-turn lost its
// process with the old server: its cards end and its turn ends, saying so.
func (m *Manager) Recover() {
	chats, _ := m.cfg.Store.List()
	now := m.cfg.Now()
	for _, c := range chats {
		if c.State != StateWorking && c.State != StatePermit {
			continue
		}
		evs, _ := m.cfg.Store.Events(c.ID)
		var out []Event
		for _, id := range openCards(evs) {
			out = append(out, Event{Time: now, Kind: KindDecided, ID: id, Decision: Ended})
		}
		out = append(out, Event{Time: now, Kind: KindEnd, Text: "restarted"})
		_, _ = m.cfg.Store.Append(c.ID, out...)
		_, _ = m.cfg.Store.Update(c.ID, now, func(c *Meta) { c.State = StateYours })
	}
}

// Shutdown closes every process: a quiet one by closing its input, one
// mid-turn by ending it. Chats left mid-turn keep their state, and Recover
// ends their turn at the next start.
func (m *Manager) Shutdown(wait time.Duration) {
	m.mu.Lock()
	m.closing = true
	var ps []*proc
	for _, p := range m.live {
		p.quitting = true
		ps = append(ps, p)
		if p.busy {
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		}
	}
	for id, pm := range m.permits {
		delete(m.permits, id)
		pm.answer <- Ended
	}
	m.mu.Unlock()
	for _, p := range ps {
		_ = p.stdin.Close()
	}
	end := time.Now().Add(wait)
	for _, p := range ps {
		select {
		case <-p.exited:
		case <-time.After(time.Until(end)):
			killGroup(p)
		}
	}
	// A process that already ended may still be writing its close.
	read := make(chan struct{})
	go func() { m.readers.Wait(); close(read) }()
	select {
	case <-read:
	case <-time.After(time.Until(end)):
	}
}

// openCards are the cards in a log nobody answered.
func openCards(evs []Event) []string {
	open := map[string]bool{}
	var order []string
	for _, ev := range evs {
		switch ev.Kind {
		case KindPermit:
			open[ev.ID] = true
			order = append(order, ev.ID)
		case KindDecided:
			delete(open, ev.ID)
		}
	}
	var out []string
	for _, id := range order {
		if open[id] {
			out = append(out, id)
		}
	}
	return out
}

func (m *Manager) log(id string, ev Event) {
	if ev.Time.IsZero() {
		ev.Time = m.cfg.Now()
	}
	_, _ = m.cfg.Store.Append(id, ev)
	m.notify(id)
}

// Subscribe returns a channel that gets a value whenever the chat changes.
func (m *Manager) Subscribe(id string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	if m.subs[id] == nil {
		m.subs[id] = map[chan struct{}]struct{}{}
	}
	m.subs[id][ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.subs[id], ch)
		m.mu.Unlock()
	}
}

func (m *Manager) notify(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.subs[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// changed tells the chat's page and home.
func (m *Manager) changed(id string) {
	m.notify(id)
	if m.cfg.OnChange != nil {
		m.cfg.OnChange()
	}
}

func killGroup(p *proc) {
	if p.cmd != nil && p.cmd.Process != nil {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}
