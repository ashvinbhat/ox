package drover

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
)

// A send is checked: after Drover's one `gh pr|issue comment` goes out on
// his Go, ox looks for the comment on GitHub. If it isn't there after a
// few looks, or Drover never made the call within the hour, the card
// comes back, saying so; his next Go lets the call through again.

// checkAt are how long after the send ox looks, each time.
var checkAt = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute}

// checkGiveUp is how long gh may fail to answer before ox stops looking.
const checkGiveUp = 30 * time.Minute

// GHRunner runs gh in dir and returns what it printed.
type GHRunner func(ctx context.Context, dir string, args ...string) ([]byte, error)

// RunGH is gh on PATH.
func RunGH(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	return cmd.Output()
}

// SendCheck looks for each send where it went. Dir is where Drover runs
// gh, for a send that names no repo.
type SendCheck struct {
	Home string
	Dir  string
	GH   GHRunner
}

// ghComment is one comment as gh prints it.
type ghComment struct {
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

// Check looks at every send that's due a look, and says whether a card
// came back.
func (s SendCheck) Check(now time.Time) bool {
	acts, err := LoadActs(s.Home)
	if err != nil {
		return false
	}
	back := false
	for _, a := range acts {
		if a.Kind != ActSend || a.Call == nil || a.Call.Tool != "Bash" || !a.Landed.IsZero() {
			continue
		}
		switch a.State {
		case ActGo:
			c, err := cards.Get(s.Home, a.Card)
			if err == nil && c.State == cards.Answered && now.Sub(c.AnsweredAt) > goFor {
				if s.comeBack(a, "Drover didn't make the call within the hour after your Go, so nothing was sent. Go lets it through again.", now) {
					back = true
				}
			}
		case ActUsed:
			if a.Err != "" || a.Checks >= len(checkAt) || now.Before(a.Done.Add(checkAt[a.Checks])) || now.Sub(a.CheckedAt) < 30*time.Second {
				continue
			}
			if s.look(a, now) {
				back = true
			}
		}
	}
	return back
}

// look runs one check of a send.
func (s SendCheck) look(a Act, now time.Time) bool {
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(a.Call.Input, &in)
	g := bashSend.FindStringSubmatch(strings.TrimSpace(in.Command))
	if g == nil {
		return false
	}
	kind, n, repo, text := g[1], g[2], g[4], g[5]
	where := kind + " " + n
	args := []string{kind, "view", n, "--json", "comments"}
	if repo != "" {
		args = append(args, "--repo", repo)
		where = repo + "#" + n
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	out, err := s.GH(ctx, s.Dir, args...)
	cancel()
	if err != nil {
		_, _ = updateAct(s.Home, a.ID, now, func(x *Act) error {
			x.CheckedAt = now.UTC()
			if now.Sub(a.Done) > checkGiveUp {
				x.Err = "ox couldn't look for the comment: gh didn't answer for 30 minutes"
			}
			return nil
		})
		return false
	}
	var got struct {
		Comments []ghComment `json:"comments"`
	}
	if json.Unmarshal(out, &got) != nil {
		return false
	}
	want := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	for _, c := range got.Comments {
		body := strings.TrimSpace(strings.ReplaceAll(c.Body, "\r\n", "\n"))
		if body == want && !c.CreatedAt.Before(a.Done.Add(-2*time.Minute)) {
			_, _ = updateAct(s.Home, a.ID, now, func(x *Act) error { x.Landed, x.CheckedAt = now.UTC(), now.UTC(); return nil })
			return false
		}
	}
	a, _ = updateAct(s.Home, a.ID, now, func(x *Act) error { x.Checks++; x.CheckedAt = now.UTC(); return nil })
	if a.Checks < len(checkAt) {
		return false
	}
	return s.comeBack(a, fmt.Sprintf("ox looked for your comment on %s and didn't find it: the send didn't land. Go sends it again.", where), now)
}

// comeBack reopens a send's card, saying why, and arms its act for the
// next Go.
func (s SendCheck) comeBack(a Act, why string, now time.Time) bool {
	if _, err := cards.Reopen(s.Home, a.Card, why, true, now); err != nil {
		return false
	}
	_, _ = updateAct(s.Home, a.ID, now, func(x *Act) error {
		x.State, x.Err, x.Checks, x.Done = ActPending, "", 0, time.Time{}
		return nil
	})
	return true
}
