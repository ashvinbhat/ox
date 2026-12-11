package crew

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Spec is one run for an agent to start.
type Spec struct {
	Brief   Brief
	Workdir string // the git worktree the agent works in
	Dir     string // the run's own folder, for side files; never inside Workdir
	// Prompt is what the agent is sent; empty means the brief's prompt.
	Prompt string
	// Resume is the agent's session to carry on, for an agent that can:
	// his answer to its card, his message, or a fix after a failed check.
	Resume string
}

// prompt is what the agent is sent this turn.
func (s Spec) prompt() string {
	if s.Prompt != "" {
		return s.Prompt
	}
	return s.Brief.Prompt()
}

// Agent starts crew runs on one CLI.
type Agent interface {
	Name() string
	Start(ctx context.Context, s Spec) (*Run, error)
}

// Run is a started agent. Read Events until it closes, then Wait for the
// report. Cancelling the context passed to Start stops the agent.
type Run struct {
	events chan Event
	done   chan struct{}
	report Report
}

// Events streams the run's normalized events; it closes when the agent ends.
func (r *Run) Events() <-chan Event { return r.events }

// Wait returns the agent's report once the run has ended.
func (r *Run) Wait() Report {
	<-r.done
	return r.report
}

// Options configure an adapter.
type Options struct {
	Bin     string            // the CLI to run; empty means the agent's name on PATH
	Model   string            // passed to the CLI when set
	Keys    []string          // names in secrets.env this agent may receive
	Secrets map[string]string // ~/.ox/secrets.env
}

func (o Options) bin(name string) string {
	if o.Bin != "" {
		return o.Bin
	}
	return name
}

// Agents are the adapters ox has.
var Agents = []string{"claude", "codex", "gemini", "opencode"}

// NewAgent returns the adapter for name.
func NewAgent(name string, o Options) (Agent, error) {
	switch name {
	case "claude":
		return claudeAgent{o}, nil
	case "codex":
		return codexAgent{o}, nil
	case "gemini":
		return geminiAgent{o}, nil
	case "opencode":
		return opencodeAgent{o}, nil
	}
	return nil, fmt.Errorf("unknown agent %q: use %s", name, strings.Join(Agents, ", "))
}

// parser turns one CLI's stream into events.
type parser interface {
	line(raw []byte) []Event
	outcome() outcome
}

// outcome is what an agent's stream said by the time it ended.
type outcome struct {
	session  string
	final    string // the agent's last message
	ended    bool   // the stream carried its own done or error event
	failed   bool
	errText  string
	testTail string
	passLine bool     // the last test command's output held the pass line
	ranHis   []string // commands of his it ran
}

// command is one agent process to run.
type command struct {
	name  string
	bin   string
	args  []string
	env   []string
	stdin string
	parse parser
	// proxy is the run's own proxy, closed when the agent ends; its
	// refusals go in the report. Nil when the agent has none.
	proxy *hostProxy
}

// killGrace is how long a stopped agent gets between SIGTERM and SIGKILL.
var killGrace = 10 * time.Second

// start runs c in s.Workdir and streams its events. The agent's stdout is
// kept verbatim in stream.jsonl and its stderr in stderr.log.
func start(ctx context.Context, c command, s Spec) (run *Run, err error) {
	if c.proxy != nil {
		defer func() {
			if err != nil {
				c.proxy.Close()
			}
		}()
	}
	stream, err := os.Create(filepath.Join(s.Dir, "stream.jsonl"))
	if err != nil {
		return nil, err
	}
	stderr, err := os.Create(filepath.Join(s.Dir, "stderr.log"))
	if err != nil {
		stream.Close()
		return nil, err
	}
	errTail := &tailWriter{max: 2048}
	cmd := exec.Command(c.bin, c.args...)
	cmd.Dir = s.Workdir
	cmd.Env = append(c.env, RunEnv+"="+filepath.Base(s.Dir))
	cmd.Stderr = io.MultiWriter(stderr, errTail)
	if c.stdin != "" {
		cmd.Stdin = strings.NewReader(c.stdin)
	}
	// Its own process group, so stopping it reaches every command it ran.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stream.Close()
		stderr.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stream.Close()
		stderr.Close()
		return nil, fmt.Errorf("start %s: %w", c.name, err)
	}

	started := time.Now()
	exited := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(killGrace):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-exited:
		}
	}()

	r := &Run{events: make(chan Event, 64), done: make(chan struct{})}
	go func() {
		defer close(r.done)
		lines := 0
		rd := bufio.NewReaderSize(stdout, 1<<16)
		for {
			b, readErr := rd.ReadBytes('\n')
			if line := bytes.TrimSpace(b); len(line) > 0 {
				lines++
				stream.Write(append(line, '\n'))
				for _, ev := range c.parse.line(line) {
					r.events <- ev
				}
			}
			if readErr != nil {
				break
			}
		}
		waitErr := cmd.Wait()
		close(exited)
		stream.Close()
		stderr.Close()

		o := c.parse.outcome()
		rep := Report{Agent: c.name, Session: o.session, TestTail: o.testTail, PassLine: o.passLine, Started: started, Finished: time.Now()}
		agentFailed := fillFromFinal(&rep, o.final)
		for _, h := range o.ranHis {
			rep.Unsure = append(rep.Unsure, fmt.Sprintf("it ran %s, which is Ashvin's to run", h))
		}
		if c.proxy != nil {
			for _, host := range c.proxy.Close() {
				rep.Unsure = append(rep.Unsure, fmt.Sprintf("the sandbox refused %s: not one of the repo's hosts", host))
				r.events <- Event{Time: time.Now(), Kind: KindBlocked, Text: "network · " + host + ": not one of the repo's hosts"}
			}
		}
		switch {
		case ctx.Err() != nil:
			rep.Status, rep.Error = StatusStopped, "stopped before it finished"
		case o.failed && rep.Ask == nil:
			rep.Status, rep.Error = StatusFailed, o.errText
		case waitErr != nil:
			rep.Status, rep.Error = StatusFailed, strings.TrimSpace(fmt.Sprintf("%s exited: %v\n%s", c.name, waitErr, errTail.String()))
		case lines == 0:
			rep.Status, rep.Error = StatusFailed, strings.TrimSpace(c.name+" wrote nothing\n"+errTail.String())
		case agentFailed:
			rep.Status, rep.Error = StatusFailed, "the agent reported it couldn't meet the goal"
		case rep.Ask != nil:
			rep.Status = StatusAsked
		default:
			rep.Status = StatusDone
		}
		// The stream's own last event stands unless the run ended worse
		// than it said.
		switch {
		case rep.Status == StatusAsked:
			r.events <- Event{Time: time.Now(), Kind: KindAsk, Text: rep.Ask.Question}
		case !o.ended || (rep.Status != StatusDone && !o.failed):
			ev := Event{Time: time.Now(), Kind: KindDone, Text: "finished"}
			if rep.Status != StatusDone {
				ev.Kind, ev.Text = KindError, firstLine(rep.Error)
			}
			r.events <- ev
		}
		close(r.events)
		r.report = rep
	}()
	return r, nil
}

// agentReport is the <ox-report> block the prompt asks every agent to end with.
type agentReport struct {
	Status  string   `json:"status"`
	Summary string   `json:"summary"`
	Unsure  []string `json:"unsure"`
	His     []string `json:"his"`
}

// fillFromFinal takes the summary and unsure list from the agent's last
// message, and says whether the agent reported it failed. Without a block,
// the summary is the message's first paragraph. An <ox-ask> block there is
// the agent stopping to ask him: it fills rep.Ask.
func fillFromFinal(rep *Report, final string) (failed bool) {
	rep.Unsure = []string{}
	if ask := askBlock(final); ask != nil {
		rep.Ask = ask
		para, _, _ := strings.Cut(strings.TrimSpace(final[:strings.LastIndex(final, "<ox-ask>")]), "\n\n")
		rep.Summary = clip(para, 500)
		return false
	}
	i, j := strings.LastIndex(final, "<ox-report>"), strings.LastIndex(final, "</ox-report>")
	if i >= 0 && j > i {
		body := strings.TrimSpace(final[i+len("<ox-report>") : j])
		body = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(body, "```json"), "```"), "```")
		var ar agentReport
		if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &ar); err == nil {
			rep.Summary = ar.Summary
			for _, u := range ar.Unsure {
				if u = strings.TrimSpace(u); u != "" {
					rep.Unsure = append(rep.Unsure, u)
				}
			}
			rep.His = clean(ar.His)
			return ar.Status == string(StatusFailed)
		}
	}
	para, _, _ := strings.Cut(strings.TrimSpace(final), "\n\n")
	rep.Summary = clip(para, 500)
	if final != "" {
		rep.Unsure = append(rep.Unsure, "the agent ended without a readable <ox-report> block")
	}
	return false
}

// askBlock reads the <ox-ask> block an agent ends with when it stops to
// ask him, or nil when there's none or it doesn't read.
func askBlock(final string) *Ask {
	i, j := strings.LastIndex(final, "<ox-ask>"), strings.LastIndex(final, "</ox-ask>")
	if i < 0 || j < i {
		return nil
	}
	body := strings.TrimSpace(final[i+len("<ox-ask>") : j])
	body = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(body, "```json"), "```"), "```"))
	var a Ask
	if json.Unmarshal([]byte(body), &a) != nil {
		return nil
	}
	a.Question = clip(strings.Join(strings.Fields(a.Question), " "), 480)
	a.Pick = clip(strings.Join(strings.Fields(a.Pick), " "), 580)
	if a.Question == "" {
		return nil
	}
	switch strings.ToLower(a.Kind) {
	case "fact":
		a.Kind = "Fact"
	default:
		a.Kind = "Call"
	}
	var opts []string
	for _, o := range a.Options {
		if o = clip(strings.Join(strings.Fields(o), " "), 58); o != "" && len(opts) < 6 {
			opts = append(opts, o)
		}
	}
	a.Options = opts
	return &a
}

// tailWriter keeps the last max bytes written to it.
type tailWriter struct {
	max int
	buf []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailWriter) String() string { return strings.TrimSpace(string(t.buf)) }
