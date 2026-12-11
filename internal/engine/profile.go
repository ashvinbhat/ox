package engine

import (
	"fmt"
	"log"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/crew"
	"github.com/ashvinbhat/ox/internal/goals"
)

// Profiles reads and writes repos' profiles in ox.yaml
// (crew.ConfigProfiles): the test recipe, the pass line, the hosts, the
// commands that are his, the PR title.
type Profiles interface {
	For(repo string) (crew.Profile, bool)
	// Draft is a profile for a repo with none, as YAML, and where it came
	// from.
	Draft(repo string) (draft, from string)
	// Save writes a draft into ox.yaml and returns the copy of the file
	// it made first.
	Save(repo, draft string) (backup string, err error)
}

// What his answers to the profile and ticket cards do.
const (
	optUseProfile = "Use it"
	optStopGoal   = "Stop the goal"
	doesTicket    = "ticket"
)

// profile is the repo's profile, or nil when ox reads no profiles or the
// repo has none.
func (e *Engine) profile(repo string) *crew.Profile {
	if e.cfg.Profiles == nil {
		return nil
	}
	if p, ok := e.cfg.Profiles.For(repo); ok {
		return &p
	}
	return nil
}

// profileWait holds a goal's Start card while its repo has no profile.
// One Call card carries a draft from the repo's AGENTS.md or CLAUDE.md,
// and his Go writes it into ox.yaml; once the repo has a profile, from
// his Go or his own edit, the card goes and the Start card comes. It says
// whether the goal waits, and whether it changed.
func (e *Engine) profileWait(g *goals.Goal, byID map[string]cards.Card, now time.Time) (wait, changed bool) {
	if e.cfg.Profiles == nil || g.Card != "" && g.ProfileCard == "" {
		return false, false // a goal whose Start card came first goes on as before
	}
	if byID == nil && g.ProfileCard != "" {
		byID = map[string]cards.Card{}
		all, _ := cards.Load(e.cfg.Home)
		for _, c := range all {
			byID[c.ID] = c
		}
	}
	c, raised := byID[g.ProfileCard]
	if _, ok := e.cfg.Profiles.For(g.Repo); ok {
		if raised && c.State == cards.Open {
			_, _ = cards.Retire(e.cfg.Home, c.ID, "the repo has a profile in ox.yaml now", now)
			return false, true
		}
		return false, false
	}
	switch {
	case raised && c.State == cards.Open:
		return true, false
	case raised && c.State == cards.Answered && c.Delivered.IsZero():
		return true, false // his answer is on its way
	case raised && c.State == cards.Withdrawn && !c.Auto:
		g.State, g.Why, g.Updated = goals.Stopped, "its profile card was withdrawn: "+c.Why, now.UTC()
		return true, true
	}
	draft, from := e.cfg.Profiles.Draft(g.Repo)
	g.ProfileDraft = draft
	g.ProfileCard = e.raise(g, nil, profileCard(g, draft, from), now)
	g.Updated = now.UTC()
	return true, true
}

// profileCard asks him to take a draft profile for the goal's repo.
func profileCard(g *goals.Goal, draft, from string) cards.Card {
	name := filepath.Base(g.Repo)
	pick := "Use it: it's drawn from " + from + "."
	return cards.Card{Kind: cards.Call,
		Question: fmt.Sprintf("Use this test profile for %s?", name),
		Full: fmt.Sprintf("%s has no profile in ox.yaml, so its goals can't start: no test recipe, and no package hosts for the sandbox. A draft, from %s:\n\n%s\n\nEdit ox.yaml yourself instead and this card goes.",
			name, from, draft),
		Pick:    pick,
		Go:      fmt.Sprintf("Writes the draft under repos.%s in ~/.ox/ox.yaml, after a copy of the file; then the goal's Start card comes.", name),
		Undo:    "Put back the copy, ~/.ox/ox.yaml.before-profile-" + name + "-<time>, or edit the keys.",
		Options: []string{optUseProfile, optStopGoal}}
}

// answerProfile carries out his answer to a goal's profile card.
func (e *Engine) answerProfile(g *goals.Goal, c cards.Card, now time.Time) {
	switch c.Answer {
	case optUseProfile:
		backup, err := e.cfg.Profiles.Save(g.Repo, g.ProfileDraft)
		if err != nil {
			log.Printf("ox engine: save the profile for %s: %v", g.ID, err)
			g.ProfileCard = "" // ask again, with a fresh draft
		} else {
			log.Printf("ox engine: wrote the profile for %s into ox.yaml; the old file is %s", g.Repo, backup)
		}
	case optStopGoal:
		g.State, g.Why = goals.Stopped, "you stopped it at its profile card"
	}
	g.Updated = now.UTC()
}

// cbTicket finds a CB ticket in words: CB-1234.
var cbTicket = regexp.MustCompile(`(?i)\bCB-?(\d{1,7})\b`)

// digits finds a ticket number in his answer: CB-1234 or 1234.
var digits = regexp.MustCompile(`\b(\d{1,7})\b`)

// ticketOf is the ticket his answer names, digits only; "" when it names
// none or only zeros, which isn't a real ticket.
func ticketOf(answer string) string {
	m := cbTicket.FindStringSubmatch(answer)
	if m == nil {
		m = digits.FindStringSubmatch(answer)
	}
	if m == nil || strings.Trim(m[1], "0") == "" {
		return ""
	}
	return m[1]
}

// ticketIn is the CB ticket the goal's own words name, or "".
func ticketIn(g goals.Goal) string {
	words := []string{g.Title, g.EndState, g.Brief}
	for _, r := range g.Runs {
		words = append(words, r.Title, r.Brief)
	}
	for _, w := range words {
		if m := cbTicket.FindStringSubmatch(w); m != nil && strings.Trim(m[1], "0") != "" {
			return m[1]
		}
	}
	return ""
}

// prTitle fills the profile's PR title in: {ticket} and {title}.
func prTitle(template, ticket, title string) string {
	if strings.TrimSpace(template) == "" {
		return title
	}
	return strings.NewReplacer("{ticket}", ticket, "{title}", title).Replace(template)
}

// ticketQuestion is the Fact card's question: which ticket, naming the
// goal in the words left.
func ticketQuestion(g goals.Goal) string {
	words := strings.Fields(g.Title)
	if n := cards.QuestionWords - 6; len(words) > n {
		words = words[:n]
		words[n-1] += "…"
	}
	return fmt.Sprintf("Which CB ticket is %q for?", strings.Join(words, " "))
}

// askTicket raises the Fact card a CBX1 repo's PR needs before it goes
// up: his answer names the goal's ticket.
func (e *Engine) askTicket(g *goals.Goal, r *goals.Run, template string, now time.Time) {
	r.State, r.Wait, r.Does = goals.Waiting, ticketQuestion(*g), doesTicket
	r.Card = e.raise(g, r, ticketCard(*r, template), now)
	r.Logf(now, "asked you for the goal's CB ticket before its PR")
}

func ticketCard(r goals.Run, template string) cards.Card {
	title := prTitle(template, "<n>", r.Title)
	return cards.Card{Kind: cards.Fact, Question: r.Wait,
		Full: "The repo's PRs need a real CB ticket, and the goal names none. Answer with its number, CB-1234 or 1234.",
		Go:   "Puts the PR up as: " + title,
		Undo: "Edit the PR's title on GitHub."}
}

// yours are the commands and tests only he runs, for the PR: the
// profile's, then those its builder and checker named.
func yours(p *crew.Profile, r goals.Run) []string {
	var out []string
	if p != nil {
		out = append(out, p.His...)
	}
	for _, h := range r.His {
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// addHis keeps the commands a report named as his, once each.
func addHis(have, more []string) []string {
	for _, h := range more {
		if h = strings.TrimSpace(h); h != "" && !slices.Contains(have, h) {
			have = append(have, h)
		}
	}
	return have
}
