package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
	"github.com/ashvinbhat/ox/internal/levels"
)

// A card is answered here, on Today, on a thread's page or in the Drover
// dock; the first answer wins, wherever it was given. The answer then goes
// to whoever asked: the thread that raised it (continued in ox, as a reply
// there does), the Drover chat that raised it, or for a Start from ox's own
// sources (a review, the memory audit, the recap) the docked Drover chat.

// deliverFor is how long an answer keeps trying to reach its asker.
const deliverFor = 24 * time.Hour

// errLater is an asker busy now: the answer goes on the next round.
var errLater = errors.New("busy: next round")

func (s *Server) cardRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /cards/{id}/{action}", s.mutating(s.cardAction))
	mux.HandleFunc("POST /thread/{id}/unneeded", s.mutating(func(w http.ResponseWriter, r *http.Request) { s.threadAside(w, r, true) }))
	mux.HandleFunc("POST /thread/{id}/needed", s.mutating(func(w http.ResponseWriter, r *http.Request) { s.threadAside(w, r, false) }))
	mux.HandleFunc("POST /tracks", s.mutating(s.addTrack))
	if s.Chats != nil {
		mux.HandleFunc("POST /drover/say", s.mutating(s.droverSay))
	}
}

// cardAction answers a card, changes a Send's text, snoozes or dismisses
// it or takes that back, records that he didn't need to be asked (that kind stops on
// its track), stops a countdown, undoes ox's own answer, keeps a card ox
// closed, or changes a day card's list.
func (s *Server) cardAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !cards.ValidID(id) {
		http.Error(w, "There's no such card.", http.StatusNotFound)
		return
	}
	var in struct {
		Answer string   `json:"answer"`
		Hash   string   `json:"hash"`
		Where  string   `json:"where"`
		Text   string   `json:"text"`
		On     bool     `json:"on"`
		Refs   []string `json:"refs"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	now := s.Now()
	var c cards.Card
	var err error
	said := ""
	switch r.PathValue("action") {
	case "answer":
		where := cards.InToday
		if in.Where == cards.InDrover {
			where = cards.InDrover
		}
		c, err = cards.Answer(s.OxHome, id, in.Answer, in.Hash, where, now)
		if err == nil {
			said = "Answered: " + c.Answer + "."
			if s.deliver(c.ID, now) && sentTo(c) != "" {
				said += " " + sentTo(c)
			}
		}
	case "edit":
		c, err = cards.Edit(s.OxHome, id, in.Text, now)
		said = "Text changed. Read it again before you send."
	case "snooze":
		c, err = cards.Snooze(s.OxHome, id, now.Add(cards.SnoozeFor), now)
		said = "Snoozed for a day."
	case "unsnooze":
		c, err = cards.Snooze(s.OxHome, id, now, now)
		said = "Back on Today."
	case "dismiss":
		c, err = cards.Dismiss(s.OxHome, id, cards.Dismissed, now)
		said = dismissed(c)
	case "undismiss":
		c, err = cards.Undismiss(s.OxHome, id, cards.Dismissed, now)
		said = "Back on Today."
	case "unneeded":
		c, err = cards.Unneeded(s.OxHome, id, in.On, now)
		if err == nil {
			said = s.ruleFor(c, in.On, now)
		}
	case "stop":
		c, err = cards.StopAhead(s.OxHome, id, now)
		said = "Stopped. It waits for your answer."
	case "undo":
		said, err = s.undoAuto(id, now)
	case "keep":
		c, err = cards.Keep(s.OxHome, id, now)
		said = "Kept open. ox won't close it again."
	case "items":
		c, err = cards.SetItems(s.OxHome, id, in.Refs, now)
		said = "Changed. Go when it's right."
	case "open":
		c, err = s.openPlace(id)
		said = "Opened " + c.App + ". Answer Done once you've done it."
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		cardErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"said": said, "ver": s.refreshNow(now)})
}

// openPlace opens the Mac app an open Do card names, on his click.
func (s *Server) openPlace(id string) (cards.Card, error) {
	c, err := cards.Get(s.OxHome, id)
	if err != nil {
		return c, err
	}
	if c.Kind != cards.Do || c.State != cards.Open || !cards.ValidApp(c.App) {
		return c, errors.New("this card names no app to open")
	}
	open := s.OpenApp
	if open == nil {
		open = openApp
	}
	if err := open(c.App); err != nil {
		return c, fmt.Errorf("couldn't open %s: %v. Open it yourself", c.App, err)
	}
	return c, nil
}

// openApp opens a Mac app by its name.
func openApp(name string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("opening an app works on a Mac only")
	}
	return exec.Command("open", "-a", name).Run()
}

// threadAside is Not needed on a quiet row, and its Undo: the thread's
// question is set aside until the thread moves, as `ox asks drop` does.
func (s *Server) threadAside(w http.ResponseWriter, r *http.Request, aside bool) {
	id := r.PathValue("id")
	if !threadID.MatchString(id) {
		http.Error(w, "There's no such thread.", http.StatusNotFound)
		return
	}
	var in struct{}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	now := s.Now()
	do, said, undo := asks.DoUndrop, "Back on Today.", ""
	if aside {
		do, said, undo = asks.DoDrop, "Set aside. It comes back when the thread asks again.", "/thread/"+id+"/needed"
	}
	if err := asks.Act(s.OxHome, do, []string{"question:" + id}, "not needed, from Today", now); err != nil {
		http.Error(w, sentence(err.Error()), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"said": said, "undo": undo, "ver": s.refreshNow(now)})
}

// cardErr says why a card action didn't happen.
func cardErr(w http.ResponseWriter, err error) {
	var taken *cards.Taken
	switch {
	case errors.As(err, &taken):
		http.Error(w, sentence(taken.Error())+".", http.StatusConflict)
	case errors.Is(err, cards.ErrNotFound):
		http.Error(w, "There's no such card.", http.StatusNotFound)
	case errors.Is(err, cards.ErrMerge):
		http.Error(w, "ox never merges. Open the PR on GitHub and merge it there.", http.StatusBadRequest)
	case errors.Is(err, cards.ErrTextChanged):
		http.Error(w, "The text changed since you read it. Read it again, then answer.", http.StatusConflict)
	case errors.Is(err, cards.ErrKeepsRunning):
		http.Error(w, "This card is a goal's or a run's. Stop it from its page instead.", http.StatusBadRequest)
	case errors.Is(err, cards.ErrBehind):
		http.Error(w, "Another card on the same goal comes first. Answer that one.", http.StatusConflict)
	default:
		http.Error(w, sentence(err.Error()), http.StatusBadRequest)
	}
}

// dismissed says what his Dismiss did: when the card can come back.
func dismissed(c cards.Card) string {
	switch {
	case c.Thread != "":
		return "Dismissed. No new card from this thread until it moves."
	case strings.HasPrefix(c.Source, cards.SourceAsk):
		return "Dismissed. It comes back if it changes."
	}
	return "Dismissed."
}

// fromChat is the track's chat that raised a card, "the Onboarding chat",
// or "" when no track's chat did.
func fromChat(c cards.Card) string {
	if c.Track == "" || !strings.HasPrefix(c.Source, cards.SourceDrover) || !strings.HasSuffix(c.Where, " chat") {
		return ""
	}
	return c.Where
}

// sentTo says where an answer went.
func sentTo(c cards.Card) string {
	switch {
	case c.Thread != "":
		return "It went to the thread."
	case fromChat(c) != "":
		return "It went to " + fromChat(c) + "."
	case strings.HasPrefix(c.Source, cards.SourceDrover):
		return "It went to the Drover chat that asked."
	case strings.HasPrefix(c.Source, cards.SourceAsk) && c.Kind == cards.Start:
		return "Drover is on it."
	case strings.HasPrefix(c.Source, cards.SourceEngine), strings.HasPrefix(c.Source, cards.SourceDay):
		return "ox carries it on."
	}
	return ""
}

// ruleFor makes or takes back the rule his "Didn't need to ask me" makes:
// that kind stops on the card's track. It says what changed.
func (s *Server) ruleFor(c cards.Card, on bool, now time.Time) string {
	if !on {
		if err := levels.UndoRuleFor(s.OxHome, c.ID, now); err != nil {
			return "Taken back, but the rule stayed: " + err.Error() + "."
		}
		return "Taken back. That kind asks you again."
	}
	sh := s.cached(now)
	track := c.Track
	for _, rc := range sh.in.Cards {
		if rc.ID == c.ID {
			track = rc.Track
		}
	}
	names := trackNames(sh.in.Tracks)
	if _, ok := names[track]; !ok {
		track = ""
	}
	r, err := levels.AddRule(s.OxHome, c, track, names[track], now)
	if err != nil && !errors.Is(err, levels.ErrUnchanged) {
		return "Noted, and this card still waits for you. No rule: " + err.Error() + "."
	}
	return "Noted. From now on " + r.Now + ". This card still waits for you. Levels lists it, with Undo that."
}

// refreshNow rebuilds the pages' data after a change and tells open pages.
func (s *Server) refreshNow(now time.Time) string {
	_, ver := s.view(now)
	s.publish(ver)
	return ver
}

// deliver sends an answered card's answer to whoever asked, once. It says
// whether the answer went now; a busy asker gets it on a later round.
func (s *Server) deliver(id string, now time.Time) bool {
	s.deliverMu.Lock()
	defer s.deliverMu.Unlock()
	c, err := cards.Get(s.OxHome, id)
	if err != nil || c.State != cards.Answered || !c.Delivered.IsZero() || now.Sub(c.AnsweredAt) > deliverFor {
		return false
	}
	err = s.send(c, now)
	if errors.Is(err, errLater) {
		return false
	}
	if err != nil {
		if s.deliverLogged == nil {
			s.deliverLogged = map[string]bool{}
		}
		if !s.deliverLogged[id] {
			s.deliverLogged[id] = true
			log.Printf("ox serve: send the answer to card %s: %v", id, err)
		}
		return false
	}
	if err := cards.Delivered(s.OxHome, id, now); err != nil {
		log.Printf("ox serve: mark card %s sent: %v", id, err)
	}
	s.Changed()
	return true
}

// send is one try at an answer's delivery.
func (s *Server) send(c cards.Card, now time.Time) error {
	reply := c.Reply()
	switch {
	case c.Thread != "":
		if s.Chats == nil || s.Desktop == nil {
			return errors.New("chats don't run here, so the thread can't hear it")
		}
		_, _, err := s.continueThread(c.Thread, reply, true, now)
		return later(err)
	case strings.HasPrefix(c.Source, cards.SourceDrover):
		if s.Chats == nil {
			return errors.New("chats don't run here")
		}
		// ox carries out what the card asked for first (a change on Do it,
		// a stop's call on Go, a plan's Go), once, then Drover hears it.
		return later(s.Chats.SendAnswer(c))
	case strings.HasPrefix(c.Source, cards.SourceAsk) && c.Kind == cards.Start:
		if s.Chats == nil {
			return errors.New("chats don't run here")
		}
		_, err := s.Chats.Say(reply, "")
		return later(err)
	case strings.HasPrefix(c.Source, cards.SourceEngine), strings.HasPrefix(c.Source, cards.SourceDay):
		if s.Engine == nil {
			return errLater // the engine picks it up when it runs
		}
		return s.Engine.Answered(c)
	}
	return nil // asked from a terminal: whoever asked reads it with ox card show
}

func later(err error) error {
	if errors.Is(err, drover.ErrBusy) {
		return errLater
	}
	return err
}

// DeliverPending sends each answer that hasn't reached its asker: one the
// asker was busy for, or one given with `ox card answer`.
func (s *Server) DeliverPending(now time.Time) {
	if s.OxHome == "" {
		return
	}
	all, err := cards.Load(s.OxHome)
	if err != nil {
		return
	}
	for _, c := range all {
		if c.State == cards.Answered && c.Delivered.IsZero() && now.Sub(c.AnsweredAt) <= deliverFor {
			s.deliver(c.ID, now)
		}
	}
}

// continueThread sends text to the chat that continues a desktop thread,
// making it the first time, and a fresh copy once the thread moved on in
// the app since its chat forked it. A thread in the middle of a turn is
// never forked: with hold, the text waits until the turn ends; without,
// it's refused.
func (s *Server) continueThread(id, text string, hold bool, now time.Time) (drover.Meta, bool, error) {
	sess, ok := s.thread(id)
	if !ok {
		return drover.Meta{}, false, os.ErrNotExist
	}
	if sess.CLISessionID == "" {
		return drover.Meta{}, false, errNoSession
	}
	meta, forked := s.fork(id)
	held := false
	td, turns := s.threadView(sess, false, now)
	fresh := forked && drover.MovedOn(meta, sess.CLISessionID, turns)
	if !forked || !meta.Started || fresh {
		if td.Busy && !hold {
			return drover.Meta{}, false, errThreadBusy
		}
		held = td.Busy
	}
	ref := drover.ThreadRef{ID: id, Title: sess.Title, Session: sess.CLISessionID, Dir: sess.Cwd, Model: sess.Model, Effort: sess.Effort, Fresh: fresh}
	meta, err := s.Chats.Continue(ref, text, held)
	return meta, held, err
}

var (
	errNoSession  = errors.New("This chat has no Claude session yet, so there's nothing to continue.")
	errThreadBusy = errors.New("It's still working on its last message. Reply when it stops?")
)

// droverSay sends his message from the dock, or from Today's Start box
// (start): on a track's page (track) to that track's chat, on Today to
// Drover. With a card, the card goes along, so the chat knows what he's
// asking about; pick is the track he picked in Today's Start box.
func (s *Server) droverSay(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text  string `json:"text"`
		Card  string `json:"card"`
		After bool   `json:"after"`
		Track string `json:"track"`
		Pick  string `json:"pick"`
		Start bool   `json:"start"`
	}
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	context := ""
	if in.Card != "" {
		c, err := cards.Get(s.OxHome, in.Card)
		if err != nil || !cards.ValidID(in.Card) {
			http.Error(w, "There's no such card.", http.StatusNotFound)
			return
		}
		context = cardContext(c)
	}
	if stopWords(in.Text) && s.Engine != nil {
		if err := s.Engine.StopEverything("drover"); err != nil {
			http.Error(w, "Couldn't stop everything: "+err.Error(), http.StatusInternalServerError)
			return
		}
		context = strings.TrimSpace(stopContext + "\n\n" + context)
	}
	how := drover.HowNow
	if in.After {
		how = drover.HowAfter
	}
	meta, err := s.sayIn(in.Track, in.Pick, in.Text, context, how, in.Start)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.Changed()
	to := "Drover"
	if name := s.trackName(meta.OnTrack()); name != "" {
		to = "the " + name + " chat"
	}
	writeJSON(w, map[string]string{"chat": meta.ID, "to": to})
}

// cardContext is a card as Drover reads it under his message.
func cardContext(c cards.Card) string {
	var b strings.Builder
	b.WriteString("This message is about a card waiting on me in ox.\n")
	fmt.Fprintf(&b, "- Kind: %s\n- Ask: %s\n", c.Kind, c.Question)
	for _, l := range []struct{ k, v string }{
		{"Your pick", c.Pick}, {"Go does", c.Go}, {"Undo", c.Undo}, {"From", c.Where}, {"Desktop thread", c.Thread}, {"Link", c.Link}, {"Note", c.Note},
	} {
		if l.v != "" {
			fmt.Fprintf(&b, "- %s: %s\n", l.k, l.v)
		}
	}
	if len(c.Options) > 0 {
		fmt.Fprintf(&b, "- Buttons: %s\n", strings.Join(c.Options, " | "))
	}
	if c.Text != "" {
		fmt.Fprintf(&b, "- Exact text:\n%s\n", indentText(c.Text))
	}
	fmt.Fprintf(&b, "- Card: %s (`ox card show %s`). Only my click on the card answers it.", c.ID, c.ID)
	return b.String()
}

func indentText(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}
