package crew

import (
	"encoding/json"
	"time"
)

// Kind is what an event is about. Every agent's stream maps onto these.
type Kind string

const (
	KindStart   Kind = "start"   // the agent session began
	KindRead    Kind = "read"    // it read, listed or searched files or the web
	KindRun     Kind = "run"     // it ran a command
	KindEdit    Kind = "edit"    // it changed a file
	KindBlocked Kind = "blocked" // a step was refused: permissions, sandbox or policy
	KindTests   Kind = "tests"   // it ran tests, or a test run finished
	KindNote    Kind = "note"    // it said something, or ox did
	KindDone    Kind = "done"    // the agent finished
	KindError   Kind = "error"   // the run failed
	KindStep    Kind = "step"    // it finished a step of the brief: "N: what it found"
	KindAsk     Kind = "ask"     // it stopped to ask him
)

// Event is one normalized step of a run. Raw is the agent's stream line it
// came from; ox's own events have none.
type Event struct {
	Time time.Time       `json:"time"`
	Kind Kind            `json:"kind"`
	Text string          `json:"text"`
	Raw  json.RawMessage `json:"raw,omitempty"`
}

// Status is how a run ended.
type Status string

const (
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
	StatusStopped Status = "stopped"
	// StatusAsked is a run that stopped to ask him: its Ask says what.
	// Nothing is committed; the next turn carries on in the same worktree.
	StatusAsked Status = "asked"
)

// Ask is what an agent stopped to ask him, from its <ox-ask> block.
type Ask struct {
	Kind     string   `json:"kind"`
	Question string   `json:"question"`
	Pick     string   `json:"pick,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// Report is what a run ends with. The agent supplies Summary and Unsure in
// its <ox-report> block; ox fills the rest from what it saw: the test output,
// the files changed against the base, and the commit it made.
type Report struct {
	Status   Status   `json:"status"`
	Summary  string   `json:"summary"`
	Changed  []string `json:"changed_files"`
	TestTail string   `json:"test_tail,omitempty"`
	// PassLine says the last test command's output held the profile's
	// pass line: with one set, only that proves the tests passed.
	PassLine bool     `json:"pass_line,omitempty"`
	Unsure   []string `json:"unsure"`
	// His are commands and tests only Ashvin can run, as the agent named
	// them: a full build, a test that needs .env.
	His      []string  `json:"his,omitempty"`
	Agent    string    `json:"agent"`
	Session  string    `json:"session,omitempty"`
	Commit   string    `json:"commit,omitempty"`
	Error    string    `json:"error,omitempty"`
	Ask      *Ask      `json:"ask,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
}
