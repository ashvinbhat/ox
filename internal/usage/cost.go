package usage

import (
	"encoding/json"
	"time"
)

// Result is what a Claude result line says about cost.
type Result struct {
	Session string
	Total   float64 // total_cost_usd: the process's running total
	Out     int     // usage.output_tokens: this turn's own
	AllOut  int     // modelUsage's outputTokens summed: what the running total holds
	APIms   float64 // duration_api_ms, which a carried-over total carries too
}

// ClaudeResult reads a result line's cost; ok is false on any other line
// or one without a cost.
func ClaudeResult(raw []byte) (Result, bool) {
	var l struct {
		Type    string   `json:"type"`
		Session string   `json:"session_id"`
		Total   *float64 `json:"total_cost_usd"`
		APIms   float64  `json:"duration_api_ms"`
		Usage   struct {
			Out int `json:"output_tokens"`
		} `json:"usage"`
		Models map[string]struct {
			Out int `json:"outputTokens"`
		} `json:"modelUsage"`
	}
	if json.Unmarshal(raw, &l) != nil || l.Type != "result" || l.Total == nil || l.Session == "" {
		return Result{}, false
	}
	r := Result{Session: l.Session, Total: *l.Total, Out: l.Usage.Out, APIms: l.APIms}
	for _, m := range l.Models {
		r.AllOut += m.Out
	}
	return r, true
}

// carrySlack is how far a result's API time may run past its process's
// own life before ox reads it as carried over: clocks and startup.
const carrySlack = 5 * time.Second

// Meter follows one claude process's running cost for a run or a chat.
//
// Claude prints total_cost_usd on each result line: the process's running
// total. A --resume can start that total where the session's last process
// left it (Claude carries a session's cost over when the project's last
// session was the same one), or from nothing. So a turn's cost is the rise
// since the process's last result; the first result of a process counts
// from the session's last total only when Claude carried it over. Claude
// carried it when the running total holds more output tokens than the turn
// wrote: at least the session's last count, or an API time longer than the
// process has lived. Carried over from a session ox never saw (a fork of a
// desktop thread), the turn's cost is unknown and isn't counted.
type Meter struct {
	store   Store
	kind    string
	id      string
	started time.Time
	counted bool
	last    float64
}

// Meter starts following a process for a run or chat that started at
// started. A Store with no Dir keeps nothing but still prices each turn.
func (s Store) Meter(kind, id string, started time.Time) *Meter {
	return &Meter{store: s, kind: kind, id: id, started: started}
}

// Result takes a result line: it records the session's running total and
// the turn's cost against the run or chat today, and returns that cost.
// ok is false when the line carries no cost or the turn's cost can't be
// known.
func (m *Meter) Result(raw []byte, now time.Time) (float64, bool) {
	r, ok := ClaudeResult(raw)
	if m == nil || !ok {
		return 0, false
	}
	var cost float64
	if m.store.Dir == "" {
		cost, ok = m.turn(r, Session{}, false, now)
	} else {
		_ = m.store.change(now, func(f *File) {
			prev, known := f.Sessions[r.Session]
			cost, ok = m.turn(r, prev, known, now)
			if f.Sessions == nil {
				f.Sessions = map[string]Session{}
			}
			f.Sessions[r.Session] = Session{Total: r.Total, Out: r.AllOut, Seen: now}
			if ok && cost > 0 {
				f.add(Day(now), m.kind, m.id, cost)
			}
		})
	}
	m.counted, m.last = true, r.Total
	return cost, ok
}

// turn is what this result's turn cost, given where its session stood.
func (m *Meter) turn(r Result, prev Session, known bool, now time.Time) (float64, bool) {
	if m.counted {
		if r.Total >= m.last {
			return r.Total - m.last, true
		}
		return r.Total, true
	}
	extra := r.AllOut - r.Out
	lived := float64((now.Sub(m.started) + carrySlack).Milliseconds())
	carried := extra > 0 && (known && extra >= prev.Out || r.APIms > lived)
	switch {
	case !carried:
		return r.Total, true
	case known && r.Total >= prev.Total:
		return r.Total - prev.Total, true
	}
	return 0, false
}

func (f *File) add(day, kind, id string, usd float64) {
	for i, sp := range f.Spends {
		if sp.Day == day && sp.Kind == kind && sp.ID == id {
			f.Spends[i].USD += usd
			return
		}
	}
	f.Spends = append(f.Spends, Spend{Day: day, Kind: kind, ID: id, USD: usd})
}
