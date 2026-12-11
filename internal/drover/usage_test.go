package drover

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/usage"
)

func TestChatKeepsItsPlansReadingAndCostAndRaisesNoCard(t *testing.T) {
	use := usage.Store{Dir: filepath.Join(t.TempDir(), "usage")}
	r := newRigWith(t, func(c *Config) { c.Usage = use })
	meta, err := r.m.Start("meter", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(meta.ID, StateYours)

	f, err := use.Load()
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := f.Window(usage.Claude, "five_hour"); !ok || w.Used != 0.95 || w.Seen.IsZero() {
		t.Errorf("five_hour = %+v, want the 95%% reading the chat saw", w)
	}
	if w, ok := f.Window(usage.Claude, "seven_day"); !ok || w.Used != 0.43 {
		t.Errorf("seven_day = %+v, want 43%%", w)
	}
	end := r.waitFor(meta.ID, func(ev Event) bool { return ev.Kind == KindEnd })
	if math.Abs(end.Cost-0.42) > 1e-9 {
		t.Errorf("the turn's end line costs %v, want 0.42", end.Cost)
	}
	spends := f.On(usage.Day(time.Now()))
	if len(spends) != 1 || spends[0].Kind != usage.KindChat || spends[0].ID != meta.ID || math.Abs(spends[0].USD-0.42) > 1e-9 {
		t.Errorf("today's spends = %+v, want this chat's 0.42", spends)
	}

	// A window at 95% is a quiet line on Today, never a card.
	all, err := cards.Load(r.m.Home())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Errorf("cards = %+v, want none: capacity never asks him", all)
	}
}
