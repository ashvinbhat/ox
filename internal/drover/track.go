package drover

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/goals"
)

// Track chats: each track in tracks.yaml gets its own Drover-class chat,
// made on his first message on the track's page. It plans and starts that
// track's goals, raises its cards, keeps the track note, and tells Drover
// one line when a turn ends. Drover, docked on Today, works above them: it
// hands an ask to a track's chat, asks one a question, moves a goal, and
// never starts work itself.
//
// Each Drover-class chat with a home (Drover's own, a track's) starts
// fresh at the start of his hours: the next message opens a new Claude
// session, seeded with what carries over. "New chat" does it any time.

// TrackInfo is a track from tracks.yaml.
type TrackInfo struct{ Label, Name, Goal string }

// trackChatLabel is a track's label, as a track chat keeps it.
var trackChatLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// tracks are the tracks a chat can belong to.
func (m *Manager) tracks() []TrackInfo {
	if m.cfg.Tracks == nil {
		return nil
	}
	return m.cfg.Tracks()
}

// track is the track a label names.
func (m *Manager) track(label string) (TrackInfo, bool) {
	for _, t := range m.tracks() {
		if t.Label == label {
			return t, true
		}
	}
	return TrackInfo{}, false
}

// findTrack is the track a tool names: its label, or its name in any case.
func (m *Manager) findTrack(s string) (TrackInfo, error) {
	s = strings.TrimSpace(s)
	for _, t := range m.tracks() {
		if t.Label == s || strings.EqualFold(t.Name, s) || strings.EqualFold(t.Label, s) {
			return t, nil
		}
	}
	var names []string
	for _, t := range m.tracks() {
		names = append(names, t.Name+" ("+t.Label+")")
	}
	if len(names) == 0 {
		return TrackInfo{}, fmt.Errorf("there's no track %q, and tracks.yaml has none yet: offer him + New track", s)
	}
	return TrackInfo{}, fmt.Errorf("there's no track %q. The tracks: %s. If none fits, ask him which, or offer + New track", s, strings.Join(names, ", "))
}

// TrackChat is a track's chat, made the first time. Its title is the
// track's name.
func (m *Manager) TrackChat(label string) (Meta, error) {
	tr, ok := m.track(label)
	if !ok || !trackChatLabel.MatchString(label) {
		return Meta{}, fmt.Errorf("there's no track %q", label)
	}
	m.forkMu.Lock()
	defer m.forkMu.Unlock()
	if meta, ok := m.cfg.Store.ForTrack(label); ok {
		return meta, nil
	}
	meta, err := m.cfg.Store.Create(clipRunes(firstLine(tr.Name), 70), nil, "", m.cfg.Now())
	if err != nil {
		return Meta{}, err
	}
	meta, err = m.cfg.Store.Update(meta.ID, m.cfg.Now(), func(c *Meta) { c.Track = label })
	if err == nil {
		m.changed(meta.ID)
	}
	return meta, err
}

// SayTrack sends his message to a track's chat, making it the first time.
// A working chat reads it before its next step, or after the turn.
func (m *Manager) SayTrack(label, text, context string, how How) (Meta, error) {
	if strings.TrimSpace(text) == "" {
		return Meta{}, errors.New("the message is empty")
	}
	meta, err := m.TrackChat(label)
	if err != nil {
		return Meta{}, err
	}
	return meta, m.Tell(meta.ID, text, context, how)
}

// Why a chat started fresh.
const (
	FreshMorning = "the morning"
	FreshNew     = "New chat"
)

// rolls says a chat starts fresh each morning and on New chat: Drover's
// own and each track's.
func rolls(meta Meta) bool {
	return roleOf(meta) == roleDrover && (meta.Main || meta.OnTrack() != "")
}

// DefaultDayStart is the start of his hours until slice 3's hours are
// set: 8:30 in India.
func DefaultDayStart(now time.Time) time.Time {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		loc = time.FixedZone("IST", 5*3600+1800)
	}
	l := now.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 8, 30, 0, 0, loc)
}

// dueFresh says a chat starts fresh with its next message: its session
// began before the start of his hours today, and that start has come.
func (m *Manager) dueFresh(meta Meta, now time.Time) bool {
	if !rolls(meta) || m.cfg.DayStart == nil {
		return false
	}
	start := m.cfg.DayStart(now)
	since := meta.Fresh
	if since.IsZero() {
		since = meta.Created
	}
	return !now.Before(start) && since.Before(start) && m.sent(meta.ID)
}

// NewChat starts a chat fresh now: "New chat" on a track's page or the
// dock. The chat before goes to Archive.
func (m *Manager) NewChat(id string) (Meta, error) {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	meta, err := m.cfg.Store.Get(id)
	if err != nil {
		return Meta{}, err
	}
	if !rolls(meta) {
		return Meta{}, errors.New("only Drover's chat and a track's chat start fresh")
	}
	if meta.State == StateWorking || meta.State == StatePermit {
		return Meta{}, ErrBusy
	}
	return m.startFresh(meta, FreshNew)
}

// startFresh ends the chat's session and starts a new one. Its process
// closes first; a turn still running refuses it. Holds sendMu.
func (m *Manager) startFresh(meta Meta, why string) (Meta, error) {
	now := m.cfg.Now()
	m.mu.Lock()
	p := m.live[meta.ID]
	if p != nil && p.busy {
		m.mu.Unlock()
		return Meta{}, ErrBusy
	}
	if p != nil {
		delete(m.live, meta.ID)
		delete(m.tokens, p.token)
	}
	m.mu.Unlock()
	if p != nil {
		m.quit(p)
	}
	evs, _ := m.cfg.Store.Events(meta.ID)
	out, _, err := m.cfg.Store.rotate(meta.ID, now, why, m.freshLine(meta, why, now), m.seedFor(meta, evs, why))
	if err != nil {
		return Meta{}, err
	}
	m.changed(meta.ID)
	return out, nil
}

// freshLine is the line at the top of a fresh session.
func (m *Manager) freshLine(meta Meta, why string, now time.Time) string {
	from := ""
	if meta.OnTrack() != "" {
		from = " from the track note"
	}
	if why == FreshMorning && m.cfg.DayStart != nil {
		at := strings.TrimPrefix(m.cfg.DayStart(now).Format("15:04"), "0")
		return "Started fresh at " + at + from
	}
	return "Started fresh" + from
}

// seedMessages is how many of the last messages a fresh session carries.
const seedMessages = 6

// seedFor is what a fresh session's first message carries: why it's
// fresh, where the rest is, and the last few messages before.
func (m *Manager) seedFor(meta Meta, evs []Event, why string) string {
	var b strings.Builder
	when := "at the start of his hours"
	if why == FreshNew {
		when = "because he asked for a new chat"
	}
	fmt.Fprintf(&b, "(ox started this chat fresh %s: a new session. The chat before is in Archive.", when)
	if meta.OnTrack() != "" {
		b.WriteString(" The track note, this track's open goals and its cards are in your instructions.)")
	} else {
		b.WriteString(" Each track's last line is in your instructions; look with what \"tracks\" reads them live.)")
	}
	var lines []string
	for _, ev := range evs {
		switch {
		case ev.Kind == KindYou && ev.From == FromDrover:
			lines = append(lines, "- Drover: "+clipRunes(oneLine(ev.Text), 400))
		case ev.Kind == KindYou:
			lines = append(lines, "- Ashvin: "+clipRunes(oneLine(ev.Text), 400))
		case ev.Kind == KindDrover:
			lines = append(lines, "- You: "+clipRunes(oneLine(ev.Text), 400))
		}
	}
	if len(lines) > seedMessages {
		lines = lines[len(lines)-seedMessages:]
	}
	if len(lines) > 0 {
		b.WriteString("\nThe last messages before:\n")
		b.WriteString(strings.Join(lines, "\n"))
	}
	return b.String()
}

// ---- the track note ----

// noteMax keeps a track note short enough to ride in every turn.
const noteMax = 6000

// NotePath is a track's note: ~/.ox/tracks/<label>/note.md.
func NotePath(oxHome, label string) string {
	return filepath.Join(oxHome, "tracks", label, "note.md")
}

// ReadNote is a track's note and when it last changed; "" before the
// track chat first writes it.
func ReadNote(oxHome, label string) (string, time.Time) {
	if !trackChatLabel.MatchString(label) {
		return "", time.Time{}
	}
	p := NotePath(oxHome, label)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", time.Time{}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", time.Time{}
	}
	return string(b), fi.ModTime()
}

// ---- what each chat is told ----

// rulesFor is what a Drover-class chat's claude is told on top of Claude
// Code's own: ox's rules, the same for every one of them, then its place:
// Drover above the tracks, or one track's chat with that track's note,
// goals and cards as they stand when its process starts.
func (m *Manager) rulesFor(meta Meta) string {
	if meta.OnTrack() != "" {
		if tr, ok := m.track(meta.OnTrack()); ok {
			return DroverRules + "\n\n" + m.trackRules(tr)
		}
		tr := TrackInfo{Label: meta.OnTrack(), Name: meta.Title}
		return DroverRules + "\n\n" + m.trackRules(tr)
	}
	return DroverRules + "\n\n" + m.aboveRules()
}

// aboveRules place Drover above the track chats.
func (m *Manager) aboveRules() string {
	var b strings.Builder
	b.WriteString(DroverAbove)
	ts := m.tracks()
	if len(ts) == 0 {
		b.WriteString("\n\nThere are no tracks yet: offer him + New track.")
		return b.String()
	}
	b.WriteString("\n\nThe tracks, each with its chat's last line when it has one:")
	chats, _ := m.cfg.Store.List()
	for _, t := range ts {
		fmt.Fprintf(&b, "\n- %s (%s)", t.Name, t.Label)
		if t.Goal != "" {
			fmt.Fprintf(&b, ": %s", clipRunes(oneLine(t.Goal), 160))
		}
		for _, c := range chats {
			if c.OnTrack() == t.Label && c.Report != "" {
				fmt.Fprintf(&b, ". Last line: %s", c.Report)
				break
			}
		}
	}
	return b.String()
}

// trackRules place a chat on its track: its name, its note, its open
// goals and cards.
func (m *Manager) trackRules(tr TrackInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, TrackRules, tr.Name, tr.Label)
	if tr.Goal != "" {
		fmt.Fprintf(&b, "\n\nThe track's goal: %s", oneLine(tr.Goal))
	}
	note, _ := ReadNote(m.Home(), tr.Label)
	if strings.TrimSpace(note) == "" {
		b.WriteString("\n\nThe track note is empty: start it with mcp__ox__keep_note once you know the goals, repos, people or decisions.")
	} else {
		b.WriteString("\n\nThe track note, as you last kept it:\n<track-note>\n" + clipRunes(note, noteMax) + "\n</track-note>")
	}
	if f, err := goals.Load(m.Home()); err == nil {
		var lines []string
		for _, g := range f.Goals {
			if g.Track != tr.Label || (g.State != goals.Active && g.State != goals.Parked) {
				continue
			}
			lines = append(lines, fmt.Sprintf("- %s: %s (%s)", g.ID, clipRunes(oneLine(g.Title), 120), goalWords(g)))
		}
		if len(lines) > 20 {
			lines = lines[:20]
		}
		if len(lines) > 0 {
			b.WriteString("\n\nThis track's open goals:\n" + strings.Join(lines, "\n"))
		}
	}
	if all, err := cards.Load(m.Home()); err == nil {
		var lines []string
		for _, c := range all {
			if c.Track == tr.Label && c.State == cards.Open {
				lines = append(lines, fmt.Sprintf("- %s %s: %s", c.ID, c.Kind, clipRunes(oneLine(c.Question), 160)))
			}
		}
		if len(lines) > 20 {
			lines = lines[:20]
		}
		if len(lines) > 0 {
			b.WriteString("\n\nThis track's cards waiting on him:\n" + strings.Join(lines, "\n"))
		}
	}
	return b.String()
}

// goalWords is a goal's state in a few words.
func goalWords(g goals.Goal) string {
	if g.State == goals.Parked {
		return "parked"
	}
	if g.Approved.IsZero() {
		return "its Start card waits on him"
	}
	for _, r := range g.Runs {
		switch r.State {
		case goals.Working, goals.Checking, goals.Flying:
			return "moving"
		case goals.Waiting:
			return "waits on his card"
		case goals.Review:
			return "its PR is in review"
		}
	}
	return "active"
}

// ---- reporting up ----

// turnEnded runs when a track chat's turn ends: it keeps the chat's line
// for Drover, and sends what the turn put up back to the Drover chat that
// handed it something.
func (m *Manager) turnEnded(id string) {
	meta, err := m.cfg.Store.Get(id)
	if err != nil || meta.OnTrack() == "" || roleOf(meta) != roleDrover {
		return
	}
	evs, _ := m.cfg.Store.Events(id)
	end := 0
	for _, ev := range evs {
		if ev.Kind == KindEnd || ev.Kind == KindError {
			end = ev.Seq
		}
	}
	line := m.reportLine(meta, evs)
	var done []Handoff
	_, _ = m.cfg.Store.Update(id, m.cfg.Now(), func(c *Meta) {
		c.Report, c.ReportAt = line, m.cfg.Now()
		var keep []Handoff
		for _, h := range c.Handed {
			if h.Seq < end {
				done = append(done, h)
			} else {
				keep = append(keep, h)
			}
		}
		c.Handed = keep
	})
	name := meta.Title
	if tr, ok := m.track(meta.OnTrack()); ok {
		name = tr.Name
	}
	for _, h := range done {
		line, answer := outcome(name, evs, h, m.Home())
		m.log(h.Drover, Event{Kind: KindHeard, ID: id, Track: meta.OnTrack(), Text: line, Context: answer, Tool: handTool(h.Ask)})
		m.heardDone(h.ID, line, answer)
	}
	m.changed(id)
}

// reportLine is a track chat's line for Drover: what ox reads in the
// track's goals and cards, then the first sentence of the chat's last
// words.
func (m *Manager) reportLine(meta Meta, evs []Event) string {
	var parts []string
	if f, err := goals.Load(m.Home()); err == nil {
		moving, waiting, parked := 0, 0, 0
		for _, g := range f.Goals {
			if g.Track != meta.OnTrack() {
				continue
			}
			switch {
			case g.State == goals.Parked:
				parked++
			case g.State != goals.Active:
			case goalWords(g) == "moving":
				moving++
			default:
				waiting++
			}
		}
		parts = appendCount(parts, moving, "goal moving", "goals moving")
		parts = appendCount(parts, waiting, "goal waiting", "goals waiting")
		parts = appendCount(parts, parked, "goal parked", "goals parked")
	}
	if all, err := cards.Load(m.Home()); err == nil {
		n := 0
		for _, c := range all {
			if c.Track == meta.OnTrack() && c.State == cards.Open {
				n++
			}
		}
		parts = appendCount(parts, n, "card waits on him", "cards wait on him")
	}
	head := "quiet"
	if len(parts) > 0 {
		head = strings.Join(parts, ", ")
	}
	if last := lastWords(evs); last != "" {
		return head + ". Last: " + last
	}
	return head + "."
}

func appendCount(parts []string, n int, one, many string) []string {
	switch n {
	case 0:
		return parts
	case 1:
		return append(parts, "1 "+one)
	}
	return append(parts, fmt.Sprintf("%d %s", n, many))
}

// lastWords is the first sentence of the chat's last words, clipped.
func lastWords(evs []Event) string {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == KindYou {
			return ""
		}
		if evs[i].Kind == KindDrover && strings.TrimSpace(evs[i].Text) != "" {
			return clipRunes(firstSentence(evs[i].Text), 140)
		}
	}
	return ""
}

// firstSentence is a text's first sentence, as one line.
func firstSentence(s string) string {
	s = oneLine(stripMarks(s))
	for i, r := range s {
		if (r == '.' || r == '?' || r == '!') && (i+1 == len(s) || s[i+1] == ' ') {
			return s[:i+1]
		}
	}
	return s
}

// stripMarks drops markdown's emphasis and heading marks from a line.
func stripMarks(s string) string {
	return strings.NewReplacer("**", "", "__", "", "`", "", "# ", "").Replace(s)
}

// trackLines are every track as Drover reads it: the live count of its
// goals and cards, then its chat's last line and when it said it.
func (m *Manager) trackLines() string {
	ts := m.tracks()
	if len(ts) == 0 {
		return "There are no tracks yet."
	}
	chats, _ := m.cfg.Store.List()
	now := m.cfg.Now()
	var b strings.Builder
	for _, t := range ts {
		meta := Meta{Track: t.Label}
		var chat *Meta
		for i := range chats {
			if chats[i].OnTrack() == t.Label {
				chat = &chats[i]
				break
			}
		}
		live := m.reportLine(meta, nil)
		fmt.Fprintf(&b, "- %s (%s): now %s", t.Name, t.Label, strings.TrimSuffix(live, "."))
		switch {
		case chat == nil:
			b.WriteString(". Its chat hasn't started yet.")
		case chat.Report == "":
			b.WriteString(". Its chat hasn't ended a turn yet.")
		default:
			fmt.Fprintf(&b, ". Its chat's last line, %s: %s", ago(now.Sub(chat.ReportAt)), chat.Report)
		}
		if chat != nil && (chat.State == StateWorking || chat.State == StatePermit) {
			b.WriteString(" It's working now.")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ago is a duration in words.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// chatName is a Drover-class chat as a card's From names it: "the
// Onboarding chat", or Drover.
func (m *Manager) chatName(chat Meta) string {
	if chat.OnTrack() == "" {
		return "Drover"
	}
	if tr, ok := m.track(chat.OnTrack()); ok {
		return "the " + tr.Name + " chat"
	}
	return "the " + chat.Title + " chat"
}

// whereOf is where a track chat's card says it's from; "" for Drover's.
func (m *Manager) whereOf(chat Meta) string {
	if chat.OnTrack() == "" {
		return ""
	}
	return m.chatName(chat)
}
