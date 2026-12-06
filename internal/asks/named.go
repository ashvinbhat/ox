package asks

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PR states GitHub reports.
const (
	StateOpen   = "OPEN"
	StateMerged = "MERGED"
	StateClosed = "CLOSED"
)

// PRRef is a PR an ask names. Owner is empty for a bare "repo#n".
type PRRef struct {
	Owner, Repo string
	Number      int
}

// Short is the form ox keys PRs by: "api-automation#960".
func (r PRRef) Short() string { return fmt.Sprintf("%s#%d", r.Repo, r.Number) }

// PRStatus is where a PR an ask names stands, fetched by the refresh job.
type PRStatus struct {
	Repo     string    `json:"repo"` // owner/name
	Number   int       `json:"number"`
	State    string    `json:"state"` // OPEN, MERGED or CLOSED
	ClosedAt time.Time `json:"closedAt,omitzero"`
	Title    string    `json:"title,omitempty"`
	URL      string    `json:"url,omitempty"`
}

var (
	prLink  = regexp.MustCompile(`https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/([0-9]+)`)
	prFull  = regexp.MustCompile(`([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([0-9]+)`)
	prShort = regexp.MustCompile(`(^|[^A-Za-z0-9_./#-])([A-Za-z][A-Za-z0-9_.-]*)#([0-9]+)`)
)

// NamedPRs finds the PRs a piece of text names: GitHub PR links,
// "owner/repo#n" and "repo#n", each PR once, in the order they appear.
func NamedPRs(text string) []PRRef {
	var out []PRRef
	seen := map[string]bool{}
	add := func(owner, repo, num string) {
		n, err := strconv.Atoi(num)
		if err != nil || n <= 0 {
			return
		}
		r := PRRef{Owner: owner, Repo: repo, Number: n}
		if seen[r.Short()] {
			if owner != "" {
				for i := range out {
					if out[i].Short() == r.Short() && out[i].Owner == "" {
						out[i].Owner = owner
					}
				}
			}
			return
		}
		seen[r.Short()] = true
		out = append(out, r)
	}
	// Each form is blanked once read, so a link isn't read again as a bare ref.
	blank := func(s string, loc []int) string {
		return s[:loc[0]] + strings.Repeat(" ", loc[1]-loc[0]) + s[loc[1]:]
	}
	for _, re := range []*regexp.Regexp{prLink, prFull} {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			add(text[m[2]:m[3]], text[m[4]:m[5]], text[m[6]:m[7]])
		}
		for _, m := range re.FindAllStringIndex(text, -1) {
			text = blank(text, m)
		}
	}
	for _, m := range prShort.FindAllStringSubmatchIndex(text, -1) {
		add("", strings.TrimRight(text[m[4]:m[5]], "."), text[m[6]:m[7]])
	}
	return out
}

// Closed says whether a PR is merged or closed, and when, from the cache.
func Closed(ref string, in Inputs) (state string, at time.Time, known bool) { return closed(ref, in) }

// closed says whether a PR is merged or closed, and when, from what the
// cache holds: Ashvin's open PRs, his merged ones, and the PRs asks name.
func closed(ref string, in Inputs) (state string, at time.Time, known bool) {
	for _, p := range in.PRs {
		if p.Ref() == ref {
			return StateOpen, time.Time{}, true
		}
	}
	if at, ok := in.Merged[ref]; ok {
		return StateMerged, at, true
	}
	if s, ok := in.Named[ref]; ok && s.State != "" {
		return s.State, s.ClosedAt, true
	}
	return "", time.Time{}, false
}

// resolvedBy names what settled an ask: every PR it names merged or closed,
// after it was asked when after is set. Empty while any is open or unknown.
func resolvedBy(refs []PRRef, in Inputs, after time.Time) string {
	if len(refs) == 0 {
		return ""
	}
	var parts []string
	for _, r := range refs {
		state, at, known := closed(r.Short(), in)
		if !known || state == StateOpen {
			return ""
		}
		if !after.IsZero() && !at.After(after) {
			return ""
		}
		parts = append(parts, r.Short()+" "+strings.ToLower(state))
	}
	return strings.Join(parts, ", ")
}

// ToFetch is the PRs named in texts whose state the cache can't settle yet:
// not open among Ashvin's PRs, not among his merged ones, and not already
// seen merged or closed. A bare "repo#n" needs its owner from repos (short
// name → owner/name); one with no known owner is skipped.
func ToFetch(texts []string, repos map[string]string, in Inputs) []PRRef {
	open := map[string]bool{}
	for _, p := range in.PRs {
		open[p.Ref()] = true
	}
	seen := map[string]bool{}
	var out []PRRef
	for _, t := range texts {
		for _, r := range NamedPRs(t) {
			ref := r.Short()
			if seen[ref] || open[ref] {
				continue
			}
			if _, ok := in.Merged[ref]; ok {
				continue
			}
			if s, ok := in.Named[ref]; ok && (s.State == StateMerged || s.State == StateClosed) {
				continue
			}
			if r.Owner == "" {
				full, ok := repos[r.Repo]
				if !ok {
					continue
				}
				r.Owner, _, _ = strings.Cut(full, "/")
			}
			seen[ref] = true
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Short() < out[j].Short() })
	return out
}

// MaxNamed caps the gh calls one refresh makes for named PRs.
const MaxNamed = 20

// FetchNamed reads the state of each PR, at most MaxNamed of them. A PR gh
// can't read is left out; the next refresh tries again.
func FetchNamed(ctx context.Context, refs []PRRef) map[string]PRStatus {
	if len(refs) > MaxNamed {
		refs = refs[:MaxNamed]
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = map[string]PRStatus{}
	)
	for _, r := range refs {
		wg.Add(1)
		go func(r PRRef) {
			defer wg.Done()
			repo := r.Owner + "/" + r.Repo
			raw, err := gh(ctx, "pr", "view", strconv.Itoa(r.Number), "-R", repo, "--json", "state,mergedAt,closedAt,title,url")
			if err != nil {
				return
			}
			s, err := parseNamed(raw)
			if err != nil {
				return
			}
			s.Repo, s.Number = repo, r.Number
			mu.Lock()
			out[r.Short()] = s
			mu.Unlock()
		}(r)
	}
	wg.Wait()
	return out
}

func parseNamed(raw string) (PRStatus, error) {
	var v struct {
		State    string    `json:"state"`
		MergedAt time.Time `json:"mergedAt"`
		ClosedAt time.Time `json:"closedAt"`
		Title    string    `json:"title"`
		URL      string    `json:"url"`
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return PRStatus{}, err
	}
	s := PRStatus{State: v.State, Title: v.Title, URL: v.URL, ClosedAt: v.ClosedAt}
	if v.State == StateMerged && !v.MergedAt.IsZero() {
		s.ClosedAt = v.MergedAt
	}
	return s, nil
}

// RepoOf is "CBX1/backend" for a GitHub remote URL in either form, or "".
func RepoOf(remote string) string {
	s := strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	for _, p := range []string{"git@github.com:", "https://github.com/", "ssh://git@github.com/"} {
		if rest, ok := strings.CutPrefix(s, p); ok {
			if owner, name, ok := strings.Cut(rest, "/"); ok && owner != "" && name != "" && !strings.Contains(name, "/") {
				return owner + "/" + name
			}
		}
	}
	return ""
}
