package mcpserver

import (
	"context"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ashvinbhat/ox/internal/harness"
)

type mergeAgentsIn struct {
	Only    []string `json:"only,omitempty" jsonschema:"merge only these workers"`
	Skip    []string `json:"skip,omitempty" jsonschema:"skip these workers"`
	Confirm bool     `json:"confirm" jsonschema:"must be true — merging rewrites the integration branch"`
}
type mergeAgentsOut struct {
	Results []harness.MergeResult `json:"results"`
}

type shipIn struct {
	Repos   []string `json:"repos,omitempty" jsonschema:"default: all bound repos"`
	Draft   bool     `json:"draft,omitempty"`
	Title   string   `json:"title,omitempty" jsonschema:"PR title — semantic summary of the change, never the tooling. Notion-backed tasks get their ticket id prefixed automatically"`
	Body    string   `json:"body,omitempty" jsonschema:"PR body markdown — same rule"`
	Ticket  string   `json:"ticket,omitempty" jsonschema:"external ticket id like CB-14817 — pass it when ship reports it cannot resolve one; ask the user, never guess"`
	Confirm bool     `json:"confirm" jsonschema:"must be true — this pushes and opens PRs. Requires explicit user approval first."`
}
type shipOut struct {
	Results []harness.ShipResult `json:"results"`
}

type markReadyIn struct {
	Repos []string `json:"repos,omitempty" jsonschema:"default: all bound repos"`
}

type linkPRIn struct {
	Repo string `json:"repo"`
	URL  string `json:"url"`
}

func (s *Server) registerIntegrateTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "merge_agents",
		Description: "Merge done workers' branches into the integration branch in dependency order, build-gated per repo. Stops a repo's pipeline on conflict or build failure.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in mergeAgentsIn) (*mcp.CallToolResult, mergeAgentsOut, error) {
		if !in.Confirm {
			return nil, mergeAgentsOut{}, fmt.Errorf("set confirm=true to merge")
		}
		m, err := s.openMission()
		if err != nil {
			return nil, mergeAgentsOut{}, err
		}
		results, err := harness.MergeWorkers(s.cfg, m, in.Only, in.Skip)
		if err != nil {
			return nil, mergeAgentsOut{}, err
		}
		return nil, mergeAgentsOut{Results: results}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ship",
		Description: "Push integration branches and open PRs. Open a DRAFT (draft=true) the moment the task's targeted tests pass — that is standing-authorized so the user can test in parallel; opening a NON-draft (ready) PR still needs the user's explicit approval, and on CBX1 backend it is refused until its diff adds or changes a test under api-automation/src/test/java/com/api/tests/, and on python-backend and hermes until it links a CBX1/backend PR that adds one, or until an \"## API automation\" section gives a checked reason why no test is needed (a pure refactor, covered by named tests under backend api-automation/ on main, or what the suite can't reach): a link alone can't pass a PR not open yet, so open a draft and link both ways instead; on frontend until its diff adds or changes a Playwright spec under tests/ or an \"## E2E\" section gives the reason (and, touching app/api/, agentic/ or instrumentation.ts, what python-backend needs). Phase-gated to reviewing/shipping. Runs a blocking comment-polish gate per repo first (removes WHAT-comments and redundant javadocs the branch added; may add a chore commit and take a few minutes).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in shipIn) (*mcp.CallToolResult, shipOut, error) {
		if !in.Confirm {
			return nil, shipOut{}, fmt.Errorf("set confirm=true after the user approves shipping")
		}
		m, err := s.openMission()
		if err != nil {
			return nil, shipOut{}, err
		}
		if !slices.Contains([]string{"reviewing", "shipping"}, m.Phase) {
			return nil, shipOut{}, fmt.Errorf("ship is phase-gated: current phase %q — move to reviewing/shipping first (update_mission)", m.Phase)
		}
		results, err := harness.Ship(s.cfg, m, in.Repos, in.Draft, in.Title, in.Body, in.Ticket)
		if err != nil {
			return nil, shipOut{}, err
		}
		return nil, shipOut{Results: results}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "mark_ready",
		Description: "Take the mission's draft PRs out of draft and label them ready-for-review. Call this once the WIDER/full test suite and the review gates pass, after ship(draft:true) opened the PR early for parallel manual testing. A PR is refused until its tests are in, or its body says why none: on CBX1 backend, python-backend and hermes its body links its api-automation PR (https://github.com/CBX1/api-automation/pull/<n>, open or merged, linking back), or an \"## API automation\" section gives a checked reason (a pure refactor, covered by named tests on api-automation main, or what the suite can't reach); on frontend a Playwright spec under tests/ in its own diff, or an \"## E2E\" section giving the reason (and, touching app/api/, agentic/ or instrumentation.ts, what python-backend needs).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in markReadyIn) (*mcp.CallToolResult, shipOut, error) {
		m, err := s.openMission()
		if err != nil {
			return nil, shipOut{}, err
		}
		return nil, shipOut{Results: harness.MarkReady(m, in.Repos)}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "link_pr",
		Description: "Record a PR created outside ship (gh, web UI) on the mission and its task.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in linkPRIn) (*mcp.CallToolResult, emptyOut, error) {
		if in.URL == "" {
			return nil, emptyOut{}, fmt.Errorf("url required")
		}
		m, err := s.openMission()
		if err != nil {
			return nil, emptyOut{}, err
		}
		harness.LinkPR(m, in.Repo, in.URL)
		return nil, emptyOut{OK: true}, nil
	})
}
