# Building ox: reference

What a thread changing ox needs on top of the root CLAUDE.md's "Building ox".
It sits here so threads that aren't about ox don't load it.

## Commands

- `ox` / `ox now` — threads by state and track, yoke tasks, PRs without a thread
- `ox setup` — install the `ox-brief` and `ox hook ask` hooks and check
  each runs (rolling back `settings.json` if not), write `~/.ox/stops.md`
  once, install ox's skills, and retire what earlier versions installed
  (the `daily-archive` skill, the `ox-board` plugin and its
  `CLAUDE_CODE_PLUGIN_DIR_WATCH=1`), printing each removal; re-run after
  `make install`
- `ox reviews`, `ox review ask|start|post|record` — the review desk the
  `/review-pr` and `/review-asks` skills drive
- `ox worktrees prune [--dry-run]` — remove worktrees whose PR merged (the
  hook runs it hourly in the background; log in `~/.ox/logs/worktrees.log`)
- `ox memory audit [--json] [--keep <id>]` — gone paths, code and ox commands,
  cited files changed since the memory was confirmed, near-duplicate
  memories, broken frontmatter, MEMORY.md drift, stale project memories,
  memories stranded in other projects' stores, always-loaded text over 3,000
  words (the hook runs it weekly; the
  result is in `~/.ox/memory-check/last.json`)
- `ox asks [--json] [--offline]`, `ox asks snooze|drop <id> [--reason]`,
  `ox asks refresh` — the queue of what waits on Ashvin; PR state is cached
  in `~/.ox/asks/` and refreshed by the hook once it's 10 minutes old,
  including each PR an ask names; an ask whose named PRs all merged or
  closed since it was asked is resolved, not waiting; a snooze hides an ask
  for a day, a drop until it changes (logged in `~/.ox/logs/asks.jsonl`)
- `ox hook ask` — PreToolUse on AskUserQuestion and the next-step box: a
  question passes only when it starts with a kind from `~/.ox/stops.md`
  ("Send: …"), else it's sent back with the list; each one is logged in
  `~/.ox/logs/stops.jsonl` and the brief counts today's
- Roles: the brief finds its own thread (the hook's session id against
  `cliSessionId`, `lastAssistantCliSessionId`, `priorCliSessionIds`, else
  `CLAUDE_CODE_HOST_SESSION_ID`) and prints its role from `spawnedFrom`
  (`internal/cli/threadrole.go`). A thread another thread started is its
  sub-thread; a side chat he forked (`userFork` or `btw`) is not. Every
  other thread is a discussion thread, listing its open sub-threads and
  "Sign off:". `ox now --thread <id>` prints it for another thread;
  `--json` carries `role`
- `ox journal [--days N] [--track x]`, `ox journal add|own-it|recap|status` —
  the decision journal the CLAUDE.md rules, `/own-it` and `/recap` write and read
- `ox work refresh [--if-due] [--dry-run]` — `yoke sync` (hourly), then a
  yoke task for every thread with a PR: found by its `thread:<id>` key,
  holding a `pr:<repo>-<n>` key per PR no other task holds, under the
  ticket a PR names, started while a PR is
  open, done once its PRs merged (every 10 minutes; log in
  `~/.ox/logs/work.log`)
- `ox backup run [--dry-run]`, `ox backup status|setup`, `ox backup restore
  --latest|--at <time> --to <dir> [--replace]` — hourly snapshots of yoke.db,
  memory.db, learnings.db, `backup.databases`, the journal, tracks.yaml and
  ox.yaml, packed and sent with rclone to a crypt remote (`ox-backup:`) over
  Ashvin's personal Drive; 30 days kept (the hook runs it hourly; log in
  `~/.ox/logs/backup.log`)
- `ox park --next "…"` — mark this thread parked; `/park` runs it after the
  resumption note. `ox now` shows it as parked with that step until the thread
  is active again; it's never an ask or archivable
- `ox repo add/list`, `ox personas`, `ox learnings` / `ox memory recall` (the
  memory.db archive)
- `ox opencode [dir]` — opencode with ox provider keys wired in
- `ox serve [--allow-remote]` — home in a browser, the your-move queue, on
  127.0.0.1:7400 (`OX_ADDR`); pages update over SSE; every item has an
  action (Open its conversation or a new chat, its PR, snooze, not needed,
  undo) via `POST /act`. Desktop threads open and continue at
  `/thread/<id>`. Drover chats run there: `/chats/new`, `/chats/<id>`, Open
  on an ask with no conversation, in `OX_DROVER_DIR` or the folder ox serve
  starts in. Every chat page has the rail (`/rail?here=<path>`); ⌘K on home
  and chats searches `/jump?q=`
- `ox crew run --agent claude|gemini|opencode --repo <path> --brief <file>`,
  `ox crew list`, `ox crew show <id> [--events]` — the next ox's first
  engine piece: one headless crew member works from a JSON brief in its own
  worktree and ends with a report (`--json` on list and show)
- Frozen mission harness: `ox go`, `ox watch`, `ox missions`, `ox where`,
  `ox inbox`, `ox retro`, `ox plan`, `ox mcp`

## Code map

- `internal/desktop` — reads the desktop app's per-thread state files under
  `~/Library/Application Support/Claude/claude-code-sessions/`. The format is
  internal to the app: every field is optional, unparseable files are skipped.
- `internal/tracks` — `tracks.yaml` loading; a term matches at a word start.
- `internal/yokecli` — the ONLY bridge to yoke: shells out to the yoke binary
  (`~/go/bin/yoke` fallback) and decodes `--json`. No yoke library import.
- `internal/ghreview` — the review ledger `~/.ox/reviews/<owner>-<repo>-<pr>.json`
  (asks, rounds with head/base SHA, findings, verdicts), prepare/submit/queue
  in `desk.go`, diff files in `~/.ox/reviews/work/` (outside the checkout).
- `internal/claudeskills` — ox's skills (`*/SKILL.md`, embedded), installed
  by `ox setup` into `~/.claude/skills`. `owner: ox` in a SKILL.md marks a
  skill as ox's; a retired plugin is ox's when its plugin.json's author name
  is "ox".
- `internal/memcheck` — the memory audit: frontmatter parsing, the checks,
  and the code search (ripgrep over checkouts, then `git grep` at the default
  branch for what's still missing). Keeps and the last report are in
  `~/.ox/memory-check/`.
- `internal/park` — parked threads, one record each in `~/.ox/parked/`.
- `internal/work` — plans the yoke commands that keep each thread's work:
  keys, notes per PR, start, done. `internal/cli/work.go` decides which
  thread a PR belongs to (the one that opened it) and runs the plan.
- `internal/asks` — the asks queue: sources in, ranked asks and thread fixes
  out (`Build`), PR state from gh (`FetchPRs`, cached), the PRs asks name
  (`NamedPRs`, `FetchNamed`) that resolve them, snoozes (a day) and drops
  (until the ask changes) through `Act`.
- `internal/stops` — the stop list (`~/.ox/stops.md`, embedded default) and
  the log of every question the ask hook saw.
- `internal/journal` — the decision journal: day files in `~/.ox/journal/`
  (`### HH:MM · track · thread` then `- Key: value` lines; the first key
  names the kind), parsing, and the status the brief shows (recap due,
  own-it rounds today).
- `internal/memory` — `~/.ox/memory.db`, the archive (FTS5 + embeddings).
- `internal/hooks` — registers the start hook (`ox hook session-start`, in
  `internal/cli/hook.go`) and any custom scripts in `~/.ox/hooks/` in
  `~/.claude/settings.json`, and runs setup's check with rollback.
- `internal/backup` — `ox backup`: the plan (which files, secrets left out,
  YAML secret keys blanked), `VACUUM INTO` snapshots, tar.gz, rclone (crypt
  remotes only), restore with `.bak`. Tests drive `testdata/rclone`, a fake;
  one runs real rclone over a local crypt remote when it's installed.
- `internal/jobs` — background job status and locks in `~/.ox/jobs/`: two
  clocks (last success sets the cadence, last attempt paces retries), a pid
  lock with stale takeover, a time limit; `Failing` feeds "ox problem:".
- `internal/web` — `ox serve`: the home view built from `Inputs` (asks queue,
  threads, cached PRs, chats), each item with its actions, `html/template`
  pages and embedded assets, the loopback and Host guards, `mutating` in
  `guard.go` (every POST: per-start token from the page's
  `<meta name="ox-token">` in `X-Ox-Token`, same-origin loopback Origin,
  JSON), `POST /act` (only an action the item offers), the SSE version
  stream, and the chat pages (`chat.go`: each chat streams its blocks over
  SSE, swapped in by id; a new chat about an ask only on an item that
  offers it).
  `internal/cli/serve.go` fills `Inputs` from `~/.ox` and the desktop app,
  read-only; actions go through `asks.Act`. Every item's main action is
  Open: its conversation, or a new Drover chat (`Action.Talk`) for an ask
  with none. A desktop thread opens in ox at `/thread/<local_id>`
  (`thread.go`; every link goes through `threadURL`, never `claude://`):
  its turns from the transcript, the pinned decision, live over SSE as the
  transcript grows. The first reply forks it into a Drover chat; a thread
  mid-turn refuses it or holds it (`Queued`) until the turn ends. A thread
  with a chat shows only as that chat on home. A chat at `/chats/<id>`.
  The rail beside each chat and thread page (`rail.go`,
  `templates/rail.html`, `static/rail.js`) is home's NEEDS YOU in home's
  order, then open chats, Drover's and the desktop app's alike; a line goes
  where home's Open goes (`goTo`) and is marked when it opens the page he's
  on. A page's own SSE stream carries home's `version`, so the rail swaps
  in from `/rail` without a second connection. `jump.go` ranks ⌘K over
  chats and asks; `static/jump.js` is the dialog. One build (`shot`: home,
  rail, threads, version) is cached for actions, the rail and ⌘K.
- `internal/drover` — Drover chats: `Store` (`~/.ox/chats/<id>/` meta.json
  and events.jsonl), `Manager` (one `claude -p` stream-json process per open
  chat, with his user settings; `--session-id` then `--resume`; idle close
  after 15 minutes; Stop is Claude's interrupt, then a kill), the permit
  tool (`PermitHandler`, an MCP server at `/drover/mcp` that turns each
  permission prompt into a card and waits for Allow once, Deny or Ask
  Drover why, which denies with his question so Drover explains and asks
  again), and `View`/`Summarize` (blocks for the chat page, a line for
  home; an answered card folds into its call's tool line, "3 you allowed",
  and only a waiting card is a part of its own). `Args`
  and `checkArgs` keep the permit tool on, Drover's `--settings` passed and
  every skip-permissions flag off. `settings.go` is Drover's own Claude
  settings, `~/.ox/drover/settings.json`: what runs without a card, what
  always asks, the secret denies; written once, then his; each process gets
  it plus the floor (bypass off, the denies, no API key) as
  `chats/<id>/settings.json`. Claude matches rules on the command's text,
  so a command with writing subcommands is allowed in exact forms only;
  `internal/cli`'s `TestDroverAllowsNoOxWrite` checks the rules against
  ox's command tree. `Continue` makes the one chat that continues a desktop
  thread (`Meta.Thread`, `Meta.Fork`): `--resume <thread session>
  --fork-session` on the first turn, `checkFork` refusing anything else,
  then `--resume` of the fork; a fork gets the same Drover settings as any
  chat. `HistoryLog` (`history.go`) reads a session's transcript under
  `~/.claude/projects` incrementally into turns: opening (his words, a
  brief, sub-thread reports, another session's message), folded steps, last
  words; harness noise is dropped. Tests drive `testdata/fakeclaude`, a
  shell fake that replays a scrubbed live turn, forks on `--fork-session`,
  and calls the permit tool with curl.
- `internal/crew` — crew runs: `Brief`, `Event`, `Report`; one adapter per
  CLI (claude, gemini, opencode) mapping its stream onto the event kinds;
  `Policy` (gemini only on `crew.gemini_orgs` repos, opencode once a model
  is set); `Execute` checks policy, cuts the worktree, runs the agent, and
  commits its changes (hooks off) once it reports done. `childEnv` strips
  every `ANTHROPIC_*`/`CLAUDE*` variable and every `secrets.env` name but
  the agent's own key; claude gets only the shell and file tools, builds
  Go from `<run>/cache` and reaches only proxy.golang.org and
  sum.golang.org. Tests
  replay recorded streams (Claude's are scrubbed live captures) through
  `testdata/fakeagent`.
- Frozen harness: `internal/{harness,mission,watcher,job,mcpserver}`. A mission
  is `~/.ox/missions/m<seq>-<slug>/` (mission.yaml, plan.md, events.jsonl,
  ledger.jsonl, agents.json, jobs.json); files are truth, every process is
  stateless; `ox mcp` serves the typed tool surface per claude session.

```
~/.ox/
├── ox.yaml          # Config (repos, model tiers, memory.embeddings)
├── tracks.yaml      # Workstreams for ox now
├── repos/           # Cloned repos
├── reviews/         # Review rounds per PR
├── journal/         # Decision journal, one file a day
├── asks/            # PR state cache, snoozed and dropped asks
├── jobs/            # Background job status and locks
├── backups/         # Backup staging and the last upload (last.json)
├── parked/          # Threads left on purpose, with the next step
├── stops.md         # What a thread stops and asks Ashvin for
├── memory-check/    # Last memory audit and kept suggestions
├── memory.db        # Memory archive from before 1.0
├── memory/repos/    # Per-repo knowledge docs
├── hooks/           # Claude Code hook scripts
├── runs/            # Crew runs: brief, events, report, worktree/ per run
├── chats/           # Drover chats: meta.json, events.jsonl, mcp.json, settings.json per chat
├── drover/          # settings.json: what Drover runs without a card (his to edit)
├── missions/        # Frozen mission harness state
└── worktrees/       # Mission worktrees
```

## Common issues

1. **"unknown command"** — the binary is stale: `make install`.
2. **Config not found** — run `ox init`.
3. **`ox now` shows no threads** — the desktop app's state dir moved or changed
   format; check `internal/desktop.DefaultDir`.
