package cards

import (
	"errors"
	"testing"
	"time"

	"github.com/ashvinbhat/ox/internal/asks"
)

// Dismiss puts a card away until its source moves, and Undo opens it
// again: a thread's card stays away while the thread hasn't moved, an
// ask's card while the ask hasn't changed. A goal's or run's card is
// refused: the engine would stop the work.
func TestDismissPutsACardAwayUntilItsSourceMoves(t *testing.T) {
	home := t.TempDir()
	raised := mustAdd(t, home, Card{Kind: Call, Question: "Each page or highest?", Options: []string{"Each page", "Highest"}, Thread: "local_a"}, now)
	if !raised.Dismissable() {
		t.Fatal("a thread's card offers no Dismiss")
	}
	got, err := Dismiss(home, raised.ID, Dismissed, now.Add(time.Minute))
	if err != nil || got.State != Withdrawn || got.Why != Dismissed || got.Auto {
		t.Fatalf("Dismiss = %+v, %v", got, err)
	}
	// The thread's question, asked before he dismissed its card, makes no
	// new card: the dismissed one stands for it until the thread moves.
	_ = Sync(home, sources(question("local_a", "Call: each page or highest?", now)), now.Add(2*time.Minute))
	if all, _ := Load(home); len(all) != 1 {
		t.Fatalf("a dismissed thread card came back as the queue's: %+v", all)
	}
	moved := question("local_a", "Call: ship it today?", now.Add(3*time.Minute))
	_ = Sync(home, sources(moved), now.Add(3*time.Minute))
	if all, _ := Load(home); len(all) != 2 || all[1].State != Open {
		t.Fatalf("the thread moved and asked again, but no card: %+v", all)
	}
	if back, err := Undismiss(home, raised.ID, Dismissed, now.Add(4*time.Minute)); err != nil || back.State != Open {
		t.Fatalf("Undo = %+v, %v", back, err)
	}

	// An ask's card drops its ask too, so the queue doesn't raise it again.
	home = t.TempDir()
	review := asks.Ask{ID: "review:ox#9", Kind: asks.KindReview, What: "Review ox#9", Link: "https://github.com/ashvinbhat/ox/pull/9", Since: now}
	_ = Sync(home, sources(review), now)
	all, _ := Load(home)
	if len(all) != 1 {
		t.Fatalf("cards = %+v", all)
	}
	if _, err := Dismiss(home, all[0].ID, Dismissed, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if dropped, _ := asks.LoadDropped(home); dropped["review:ox#9"].IsZero() {
		t.Fatalf("the ask wasn't dropped: %v", dropped)
	}
	if all, _ := Load(home); len(all) != 1 || all[0].State != Withdrawn {
		t.Fatalf("after the dismiss: %+v", all)
	}
	if _, err := Undismiss(home, all[0].ID, Dismissed, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if dropped, _ := asks.LoadDropped(home); !dropped["review:ox#9"].IsZero() {
		t.Error("Undo left the ask dropped")
	}

	// A goal's or a run's card: the engine reads a dismiss as stop.
	run := mustAdd(t, home, Card{Kind: Start, Question: "Start run 2?", Options: []string{"Start"}, Goal: "goal:g3", Source: SourceEngine + "g3-2"}, now)
	if run.Dismissable() {
		t.Error("a run's card offers Dismiss")
	}
	if _, err := Dismiss(home, run.ID, Dismissed, now); !errors.Is(err, ErrKeepsRunning) {
		t.Errorf("Dismiss on a run's card = %v, want ErrKeepsRunning", err)
	}
	if got, _ := Get(home, run.ID); got.State != Open {
		t.Errorf("a refused Dismiss changed the card: %s", got.State)
	}
}
