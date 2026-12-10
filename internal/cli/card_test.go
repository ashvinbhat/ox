package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ashvinbhat/ox/internal/cards"
	"github.com/ashvinbhat/ox/internal/drover"
)

// An answer given where its asker runs is heard already; any other goes on
// through ox serve.
func TestAnAnswerIsHeardWhereItsAskerRuns(t *testing.T) {
	thread := cards.Card{Source: cards.SourceThread + "local_a", Thread: "local_a"}
	mine := cards.Card{Source: cards.SourceDrover + "chat-a"}
	review := cards.Card{Source: cards.SourceAsk + "review:backend#7090", Kind: cards.Start}
	for _, tc := range []struct {
		name         string
		c            cards.Card
		chat, thread string
		want         bool
	}{
		{"its own thread", thread, "", "local_a", true},
		{"another thread", thread, "", "local_b", false},
		{"a Drover chat, for a thread's card", thread, "chat-a", "", false},
		{"the Drover chat that asked", mine, "chat-a", "", true},
		{"another Drover chat", mine, "chat-b", "", false},
		{"a terminal, for a Drover chat's card", mine, "", "", false},
		{"a Drover chat, for a review", review, "chat-a", "", true},
		{"a terminal, for a review", review, "", "", true},
	} {
		if got := heardBy(tc.c, tc.chat, tc.thread); got != tc.want {
			t.Errorf("%s: heard = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// In a Drover chat, a card's text never comes from a file: Drover raises
// cards without a permission card, and the card would show the file back.
func TestDroverCantPutAFileOnACard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.env")
	if err := os.WriteFile(path, []byte("TOKEN=x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(drover.ChatEnv, "")
	if text, err := cardText(path); err != nil || text != "TOKEN=x" {
		t.Fatalf("from a terminal: %q, %v", text, err)
	}
	t.Setenv(drover.ChatEnv, "chat-a")
	if text, err := cardText(path); err == nil || text != "" {
		t.Errorf("in a Drover chat: %q, %v; want it refused", text, err)
	}
}

// ox card add refuses a question over 20 words and says how to fix it.
func TestCardAddWantsTwentyWords(t *testing.T) {
	if err := tooLong("Log in to AWS SSO on the default profile?"); err != nil {
		t.Errorf("a short question refused: %v", err)
	}
	if err := tooLong(strings.Repeat("word ", 20)); err != nil {
		t.Errorf("20 words refused: %v", err)
	}
	if err := tooLong(strings.Repeat("word ", 21)); err == nil || !strings.Contains(err.Error(), "has 21 words: ask it in 20 or fewer") {
		t.Errorf("21 words: %v", err)
	}
}
