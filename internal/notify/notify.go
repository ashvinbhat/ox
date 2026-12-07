// Package notify pings him. Until the phone comes (slice 4), a ping is a
// local macOS notification: nothing leaves the machine. Slice 4 adds the
// phone and the Slack DM as more Notifiers behind the same interface.
package notify

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Ping is one thing to tell him.
type Ping struct {
	Title string
	Body  string
	Card  string // the card it's about, if any
	// Reminder marks a card waiting a while with news; it's raised on Today.
	Reminder bool
	At       time.Time // when ox sent it
}

// Notifier tells him.
type Notifier interface {
	Notify(p Ping) error
}

// Mac shows a notification in macOS's Notification Center with
// osascript. The words go in as arguments, never into the script.
type Mac struct{}

func (Mac) Notify(p Ping) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "osascript",
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		clip(p.Title, 80), clip(p.Body, 240)).Run()
}

// Log keeps every ping in a JSON-lines file, so "why did ox ping me?"
// has an answer, and a live check can see what went out.
type Log struct {
	Path string
	mu   *sync.Mutex
}

// NewLog is a Log at path.
func NewLog(path string) Log { return Log{Path: path, mu: &sync.Mutex{}} }

func (l Log) Notify(p Ping) error {
	if l.mu != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
	}
	if p.At.IsZero() {
		p.At = time.Now()
	}
	b, err := json.Marshal(struct {
		At       time.Time `json:"at"`
		Title    string    `json:"title"`
		Body     string    `json:"body"`
		Card     string    `json:"card,omitempty"`
		Reminder bool      `json:"reminder,omitempty"`
	}{p.At.UTC(), p.Title, p.Body, p.Card, p.Reminder})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(l.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Many tells every notifier, and returns the first error.
type Many []Notifier

func (m Many) Notify(p Ping) error {
	var first error
	for _, n := range m {
		if err := n.Notify(p); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
