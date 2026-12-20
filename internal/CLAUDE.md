# Building ox: reference

What a thread changing ox needs on top of the root CLAUDE.md's "Building ox".
It sits here so threads that aren't about ox don't load it.

## Commands

- `ox` / `ox now` — threads by state and track, yoke tasks, PRs without a thread
- `ox setup` — install the `ox-brief`, `ox hook ask`, `ox hook ready` and
  `ox hook prompt` hooks and check each runs (rolling back `settings.json` if not), write `~/.ox/stops.md`
  once (a stop the default gains later is added once, `stops.AddNew`,
  noted in `~/.ox/stops.offered`), install ox's skills, and retire what earlier versions installed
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
  for a day, a drop until it changes (logged in `~/.ox/logs/asks.jsonl`).
  Every ask he can answer is a card (`syncCards` in `internal/cli/cards.go`),
  a thread's question only past the card gate (`cards.Gate`);
  what `ox asks`, `ox now` and the brief list is the cards and the chats
  waiting on his Allow, from `needs.Of` (`collectAsks`), a sourced card keeping its
  ask's id; `drop`/`snooze` on a card id (`c12`) dismiss (`cards.Dismiss`,
  the same path as Dismiss in ox serve) or snooze it
- `ox card add|list|show|answer|edit|withdraw|snooze` — cards, the one
  record of what needs him (`internal/cards`). A thread raises one with
  `ox card add --kind … --question …` (its pick, Go, undo, a Send's exact
  `--text`, `--option` buttons, `--always prod|money` for a card that asks
  at every level, `--topic` naming its kind for "Didn't need to ask me"); in a Drover chat (`OX_DROVER_CHAT`) it's
  that chat's, and `--text-file` is refused. A question over 20 words is
  refused (`tooLong`); a Do card opens `--link` or a Mac app (`--app`). `answer` records his answer
  (a Send needs `--hash`), always as given on the CLI: only his click in
  ox serve carries a Drover card out (`drover.byHim`)
- `ox hook ask` — PreToolUse on AskUserQuestion and the next-step box: a
  question passes only when it starts with a kind from `~/.ox/stops.md`
  ("Send: …"), else it's sent back with the list and how to raise the stop
  as a card; each one is logged in `~/.ox/logs/stops.jsonl` and the brief
  counts today's
- `ox hook ready` — PreToolUse on Bash (`hookready.go`): `gh pr ready`,
  `gh pr edit --add-label ready-for-review` and a `gh pr create` without
  `--draft` pass only once the PR's tests are in, or its body says why
  none are needed (`readygate.ScopeOf`), as DARS asks. The api-automation
  suite lives in backend's `api-automation/` (the CBX1/api-automation repo
  is locked since 2026-12-19). CBX1/backend (`Backend`): its own diff adds
  or changes a file under `api-automation/src/test/java/com/api/tests/`
  (`readygate.APITest`). python-backend and hermes (`API`): the body links
  a CBX1/backend PR (`github.com/CBX1/backend/pull/<n>` or
  `CBX1/backend#<n>`) that is open or merged, links back and adds such a
  test. A link to CBX1/api-automation is sent back unless the test is
  where it belongs. Otherwise an `## API automation` section (any level
  from `##`, top level or in a folded `<details>`) gives a checked reason:
  a pure refactor, cover by named tests under `api-automation/src/test/java/`
  on backend main (`~/.ox/repos/backend`'s `origin/main`, one fetch on a
  miss, then gh's tree of `main:api-automation/src/test/java`), or what the
  suite can't reach. A promise ("tests to follow", TODO, follow-up), a bare
  N/A, an unfilled `<placeholder>` or a reason under 8 words is refused.
  Frontend's own diff adds or changes a `tests/**/*.spec.ts`, or an `## E2E`
  section gives the reason the same way (named specs on frontend main);
  a change to `app/api/`, `agentic/` or `instrumentation.ts` also needs
  what python-backend does. A new PR opened ready can't pass on a link
  (nothing to link back to yet). A PR of only docs, config, CI and tests
  (`readygate.Plain`, DARS's skip; every file under `api-automation/`
  counts as tests) passes. On any CBX1 repo the label on a draft, or
  `gh pr create --draft` with it, is sent back. Else sent back (exit 2)
  with what to add and the three forms. The repo comes from `-R`,
  `GH_REPO`, a PR URL, or the git remote where it runs (a `cd` before it
  followed); gh failing on an in-scope repo sends it back, an unknown repo
  passes. Every other command passes, parsed with no network
- `ox hook prompt` — UserPromptSubmit (`hookprompt.go`): on his message in a
  desktop thread (found by `CLAUDE_CODE_HOST_SESSION_ID`, else its session),
  one block of context saying what he did for it in ox since it last heard:
  cards of its he answered there or dismissed, what he wrote to ox's copy,
  what that copy last said, the link. Told once (`~/.ox/heard/<thread>.json`);
  the first time, what came before the thread's last reply is marked heard
  unsaid. Silent with nothing to tell, in ox's own chats and crew runs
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
  `~/.ox/logs/work.log`). A session with no Notion token (`noNotionToken`:
  `OX_DROVER_CHAT`, `OX_CREW_RUN`, or secrets.env naming `NOTION_TOKEN`
  and the env lacking it) skips the sync with no attempt or failure
  recorded, logged once a day (`jobs/tickets.skipped`); the work half still
  runs. `--dry-run` runs `yoke sync --dry-run` and prints the work commands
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
- `ox serve [--allow-remote]` — Today in a browser on 127.0.0.1:7400
  (`OX_ADDR`): the Start box, the cards, YOUR MOVE then ALSO WAITING ON
  YOU, the quiet rows (QUIET · NOT COUNTED), the runs, and the Drover dock; the side list filters by track (`/?track=<label>`), with
  + New track, Archive, Levels and Connections. Pages update over SSE. Desktop threads open and continue at `/thread/<id>`. Drover
  chats run in `OX_DROVER_DIR` or the folder ox serve starts in. ⌘K
  searches `/jump?q=`. Goals run in it: their pages at `/goals/<id>`,
  their runs' at `/runs/<g1-2>`, Stop everything on Today. Levels and the
  day run in it too (`internal/levels`, `engine/day.go`). `OX_CLOCK_FILE`
  (a duration in a file, read at every look) moves its clock and
  `OX_NOTIFY=log` keeps pings out of Notification Center, for live checks
- `ox goal add|list|show|stop-everything` — goals: one end state each,
  reached by runs ox serve's engine moves along. `add` writes the goal and
  ox serve raises its Start card (the brief, for his Go);
  `stop-everything` turns the off switch on, and only his click on a page
  turns it off
- `ox crew run --agent claude|codex|gemini|opencode --repo <path> --brief <file>`,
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
- `internal/stops` — the stop list (`~/.ox/stops.md`, embedded default),
  `AddNew` (a stop the default gained, added to his list once: `newer`,
  `~/.ox/stops.offered`) and the log of every question the ask hook saw.
- `internal/needs` — the one answer to what needs him (`Of`): the active
  cards, then the chats waiting on his Allow; `Count` is the number every
  page shows (`ox asks`, `ox now`, the brief, Today, the side list). A
  thread that ended waiting on him with no card standing for it
  (`standsFor`) is a `Quiet` row, out of the count, linked to the open
  card its words point at. `internal/web` (`needsOf`) and `internal/cli`
  (`collectAsks`, `permitChats`, `waitingThreads`) fill it.
- `internal/journal` — the decision journal: day files in `~/.ox/journal/`
  (`### HH:MM · track · thread` then `- Key: value` lines; the first key
  names the kind), parsing, and the status the brief shows (recap due,
  own-it rounds today).
- `internal/memory` — `~/.ox/memory.db`, the archive (FTS5 + embeddings).
- `internal/hooks` — registers the start hook (`ox hook session-start`, in
  `internal/cli/hook.go`) and any custom scripts in `~/.ox/hooks/` in
  `~/.claude/settings.json`, and runs setup's check with rollback.
- `internal/readygate` — Ashvin's 2026-12-11 rule, smart since 2026-12-14,
  on backend's in-repo `api-automation/` since 2026-12-20: no PR goes ready
  for review until its tests are in, or its body says why none are needed.
  `ScopeOf` (Backend: backend, its test in its own diff, `APITest`; API:
  python-backend, hermes, a linked backend PR; Frontend: an e2e spec, plus
  what API needs for `Server` code), `Plain` (docs, config, CI, tests, all
  of `api-automation/`: the skip; text under `src/main/` or `agentic/` is
  runtime, `service/test/` and `app/api/test/` are code), `Spec`. `Env` is
  what a check reaches: gh, and `Clones` (`Live`: `~/.ox/repos`).
  `reason.go`: `links` (the first 3 PRs a body links, `backendLink` or
  `lockedLink`, comments skipped), `backendWhy` (`APITest`, else a locked
  link refused, else the reason), `apiWhy` and `linkWhy` (each backend PR
  read with `gh pr view --json state,body` and its files: one that's OPEN
  or MERGED, links back and adds a test under `APITests` passes; else a
  locked link is refused; else the reason), `Sections` (`## API
  automation` / `## E2E`, any level from `##`, to the next heading of its
  level or higher or `</details>`, fences and comments skipped),
  `reasonWhy` (placeholder, bare, promise, 8 words, then the kind: covered,
  checked first, names tests that `notOnMain` finds under the test's `dir`;
  refactor; unreachable). `Check` (an open PR: `gh pr view --json
  url,isDraft,body`, then the files from `gh api …/files --paginate`, since
  `--json files` stops at 100; a label on a CBX1 draft is refused),
  `MayOpenReady` (a new PR, its files from `git diff --name-status`),
  `Moves` (the ready moves in a Bash command, mvdan.cc/sh; `Readied` when a
  `gh pr ready` of the same PR comes first) and `Judge`. The ready hook,
  the engine's `GH.Publish` (`--draft` on every in-scope repo) and the
  harness's `ghReady`/`CreatePR` all use it.
- `internal/backup` — `ox backup`: the plan (which files, secrets left out,
  YAML secret keys blanked), `VACUUM INTO` snapshots, tar.gz, rclone (crypt
  remotes only), restore with `.bak`. Tests drive `testdata/rclone`, a fake;
  one runs real rclone over a local crypt remote when it's installed.
- `internal/jobs` — background job status and locks in `~/.ox/jobs/`: two
  clocks (last success sets the cadence, last attempt paces retries), a pid
  lock with stale takeover, a time limit; `Failing` feeds "ox problem:".
- `internal/cards` — cards, the one record of what needs him: kinds Start,
  Call, Send, Fact, Merge, Delete, Do (a step only his hands can do: its
  card opens `Link` or `App`, then Done or Not needed). `gate.go` is the
  card gate: a thread's question is a card only when it opens with a stop
  kind once markdown is stripped (`StripMarkdown`) and doesn't point at an
  open card (`Points`); every question is `QuestionWords` (20) words or
  fewer, a longer one or a raw error folded under a `Headline` with the
  rest in `Full` (`fold`, on every `check`). A question shows its kind
  once: `Unkind` takes a leading kind matching the card's own off it, in
  `check` and on every `read`. One file, `~/.ox/cards/cards.json`,
  changed under `filelock.With`. The rules live in `store.go`: one open
  card per goal (`Behind`: the rest wait), the first answer wins (`Answer`
  refuses a card that isn't open with `*Taken`, saying where it was
  answered), Go on a Send covers the hash of the text he read
  (`ErrTextChanged`; `Edit` after Go takes the Go back), a Merge card is
  never answered (`ErrMerge`). `dismiss.go`: `Dismiss` withdraws a card
  ("you dismissed it", `ox asks drop` with its own words) and drops an
  ask's card's ask; `Undismiss` is its Undo (`Restore`); a goal's or run's
  engine card is refused (`ErrKeepsRunning`): the engine reads a dismiss
  there as stop. A thread's card he put away stands for the thread's
  question (`raisedFor`) until the thread moves. `source.go` makes a card of each ask
  (`FromAsk`) and `Sync`s the store with the queue: an ask gone, or its PR
  merged or thread archived, withdraws its card (`Auto`, so it comes back
  if the ask does), unless he kept it (`Keep`, `Kept`). `Active` is the
  order he sees. `levels.go` is what a level lets ox do: `AlwaysAsks`
  (Send, Merge, Delete, Fact, Do, `Always` prod or money, prod or money words
  anywhere on the card, no buttons, Drover's plan or settings, the day's
  cards, a run's trouble) is refused by `GoWithPick` whatever asked;
  `GoAhead`/`StopAhead` are the 15-minute countdown and his Stop;
  `GoWithPick` answers with the first button `InAhead`, `InAfter` or
  `InRule` (`ByOx`; `Answer` refuses those), `Reopen` is his Undo (and a
  send that didn't land), `Undid` marks an engine start undone,
  `SetItems` the morning's reorder and swap and Friday's ticks. `add`
  notes Drover's pick (`Noted`) before he answers, for earned trust.
- `internal/web` — `ox serve`: Today built from `Inputs` (cards, tracks,
  threads, cached PRs, crew runs, chats, connections) by `BuildToday`
  (`home.go`, from `needs.Of`): the card on top, the rest as rows, the
  quiet rows, the runs (none for a thread a card, quiet row or Allow
  stands for, `buildRuns`); `BuildSide`
  (`side.go`) the side list's counts and working dots. `html/template`
  pages and embedded assets (`templates/page.html`: page, today, cardfull,
  dock, archive, levels, connections, run, goal, goalrun, offbanner, side;
  `static/cards.js` answers and acts on a card anywhere (Change the brief on
  a goal's Start card), `pages.js` the goal, run and off-switch buttons and
  their pages' redraws, `app.js` Today's rows and redraws, `dock.js`
  the dock, `rail.js` the side list, `jump.js` ⌘K, `steps.js` a step's
  fold, fetched when opened). The loopback and Host
  guards, `mutating` in `guard.go` (every POST: per-start token from the
  page's `<meta name="ox-token">` in `X-Ox-Token`, same-origin loopback
  Origin, JSON). `cards.go`: `POST /cards/{id}/answer|edit|snooze|unsnooze|
  unneeded|stop|undo|keep|items|open` (`open`: a Do card's Mac app,
  `Server.OpenApp`), `POST /thread/{id}/unneeded|needed` (a quiet row's
  Not needed and its Undo, `asks.Act` on `question:<id>`), `POST /tracks`,
  `POST /drover/say`, and
  delivery: an answer
  goes to the thread (`continueThread`, as a reply does), the Drover chat
  that raised it, or the docked chat for a sourced Start; a busy asker gets
  it from `DeliverPending` on a later tick, for a day; an engine card's
  answer goes to `Engine.Answered`. `pages.go`: archive (finished threads
  and every chat's past sessions, `buildArchive`), levels, connections,
  `/runs/<id>`, which lists what the run did. `steps.go`: a step opens
  from its fold (`data-step`) at `GET /runs/{id}/steps/{n}`,
  `/chats/{id}/steps/{call}`, `/chats/{id}/past/{stamp}/steps/{call}` and
  `/thread/{id}/steps/{call}`, as the "step" fragment: input, output, diff,
  why it ran, Raw. A run's step reads Claude's transcript (by the start
  event's session), then the event's raw line, then `stream.jsonl`;
  `stepLinks` gives each call in a chat's blocks its URL.
  `goals.go`: a goal's page `/goals/<id>` and a
  goal run's (`/runs/<g1-2>`), with `POST /goals/{id}/brief|runs|park|
  unpark|stop`, `POST /runs/{id}/message|stop|fly|autopilot` and `POST
  /engine/stop|on` (registered only when `Server.Engine` is set); "stop
  everything" said to Drover (`stopWords`) turns the off switch on.
  `dock.go`: the dock. On Today it's Drover's chat (`Manager.Main`); on a
  track's page that track's chat (`ForTrack`), its note folded as "What
  this chat keeps" (`ReadNote`); it lists no cards, Today has each once.
  Its plan pinned, a
  held message, New chat. `sayIn(track, pick, …)` is the one way his
  words reach a chat from a page (the dock and Today's Start box,
  `startOf`): a track's page goes to its chat (`Manager.SayIn` →
  `SayTrack`); Today goes to Drover with the track he picked, if any
  (`trackContext`), and Drover hands it over (`hand_to_track`), asks him
  (a Fact card) or offers + New track. `POST /drover/say` answers with
  the chat and its name ("Sent to the Bugs chat").
  `drover.go`: `POST /drover/acts/{id}/undo` (a ✓ line's Undo), the cards
  a tool raised shown in its chat (`fillRaised`) and the plan pin
  (`pinOf`). `POST /chats/{id}/send` with `after` and `/unqueue` steer a
  working Drover. Every link goes through `isLink`
  (`pagePath`, `threadURL`, `chatPath`, https); `TestNoDeadEnds` opens
  every step's fold and walks every
  page's links, buttons, forms and cards. A desktop thread opens in ox at
  `/thread/<local_id>` (`thread.go`; never `claude://`): its turns from the
  transcript, its card pinned, live over SSE. The first reply forks it into
  a Drover chat and withdraws the cards it raised; a thread mid-turn
  refuses it or holds it (`Queued`). A thread with a chat shows once, as a
  run with its chat's state. A chat at `/chats/<id>`; New chat is `POST
  /chats/{id}/fresh`, and its stream sends `reset` when the session
  changes, so the page and the dock redraw from the new one; the dock
  swaps in its fragment (`GET /dock`: the note's fold) when
  a turn ends. A past session reads at `/chats/<id>/past/<stamp>`: no
  Undo, its raised cards as lines, no cards.js.
  A track chat shows in the runs only while it works or waits on a
  permit, as "The X chat". A page's own SSE
  stream carries Today's `version`, so the side list swaps in from `/side`
  without a second connection. One build (`shot`: Today, the side list,
  inputs, version) is cached for actions, the side list and ⌘K.
  Dismiss sits beside Snooze on every card (`CardView.Dismiss`, `POST
  /cards/{id}/dismiss|undismiss`), a ✓ toast and on a pinned card a line
  with Undo. `Server.Moved` is when a thread last had a turn in the app his
  words or another session's message opened (not a sub-thread's report),
  from its transcript: the engine's `Config.Moved`. A reply or card answer
  after the thread moved on since its chat forked it (`drover.MovedOn`)
  goes to a fresh copy (`ThreadRef.Fresh`); the thread's page links the
  earlier copy, whose own page stays readable (`Meta.Next`) and links back.
  `internal/cli/serve.go` fills `Inputs` from `~/.ox` and the desktop app
  (`todayInputs`, which syncs the cards first).
  `levels.go`: the Levels page (tracks' levels as a three-way switch, his
  hours, the off switch, earned trust's card, "Cards you didn't need"
  with Undo that) and `POST /levels/tracks/{label}|hours`, `POST
  /levels/rules/{id}/undo`, `POST /day/{day}/seen` (the evening note's
  Got it), and `undoAuto` (an engine start → `Engine.UndoAuto`; any other
  card reopened, its asker told). `TestNoDeadEnds` and
  `TestNoDeadEndsInLevelsAndTheDay` check every `data-post` against the
  real mux (`routes`).
- `internal/drover` — Drover chats: `Store` (`~/.ox/chats/<id>/` meta.json
  and events.jsonl), `Manager` (one `claude -p` stream-json process per open
  chat; `--session-id` then `--resume`; idle close after 15 minutes; Stop is
  Claude's interrupt, then a kill), and `View`/`Summarize` (blocks for the
  chat page, a line for home). Two roles (`roleOf`): Drover-class chats
  (no thread, no run: Drover's own chat, `Meta.Main`, and one chat per
  track) and work chats (a desktop thread's fork, a You-fly run).
  - Track chats (`track.go`, `across.go`, `past.go`). `Meta.OnTrack()` is
    the track a chat belongs to, "" for Drover's own chat (`Meta.Main`
    wins over a legacy `Meta.Track`). `TrackChat`/`SayTrack` make one on
    its first message. A track chat gets Drover's rules plus its track
    (`trackRules`): the note (its own `<track-note>` tag defused,
    `noteTag`), its open goals and cards. Drover's own gets `aboveRules`:
    the tracks as tracks.yaml names them, never a chat's words; it reads
    each track's line as a tool result (look "tracks", `trackLines`).
    Any other chat gets `DroverRules` alone. `allowedFor` splits the
    tools: `hand_to_track`, `ask_track` and `move_goal` (`aboveOnly`)
    need `Meta.Main`; `crew` and `keep_note` (`trackOnly`) a track chat.
    `hiddenTools` takes what a chat can't call off its process.
    A hand-over logs `KindHand` in Drover's chat and sends to the track
    chat with `From: FromDrover` and `handFrame`, shown as "Drover's
    words:", never his; it can't carry a card's Go. At each turn end
    (`turnEnded`) the track chat keeps a one-line `Report` (`reportLine`:
    goals moving, waiting, parked, open cards, then its last words), and
    whatever Drover handed it comes back as `KindHeard`. `ask_track` waits
    for that answer (`waitHeard`). `move_goal` is `Engine.MoveGoal`, which
    moves the goal's cards too (`cards.Retrack`), with Undo; a moved card
    is stopped, so it waits for his answer whatever the new track's level. `keep_note`
    writes `~/.ox/tracks/<label>/note.md` (`NotePath`, `AreaNote`)
    through the just-does-it path (`resolve`: no `..`, no symlink out;
    `checkContent`), refusing text shaped like a secret (`noSecrets`,
    `secretShapes`, after stripping characters that show as nothing) and
    the note's own tag, with Undo.
    A track chat's plan, goals and cards go under its own track
    (`trackFor`) and say where they came from (`whereOf`: "from the
    Onboarding chat").
  - Starting fresh (`rolls`: Drover's chat and track chats). `dueFresh`:
    the session began before the start of his hours today
    (`Config.DayStart`, from levels' hours) and that start has come; then
    the next message starts a new session in place (`startFresh`), as New
    chat does now (`NewChat`). `Store.rotate` keeps the chat id, moves the
    old log to `chats/<id>/past/<stamp>.jsonl` (`Pasts`, `Past.URL`), logs
    `KindFresh` and seeds the new session's first message (`seedFor`: the
    note, goals and cards, the last messages).
  - Work chats keep the permit tool (`PermitHandler`, an MCP server at
    `/drover/mcp`): each permission prompt is a card, Allow once, Always
    allow (when offered), Deny or Ask Drover why; an answered card folds
    into its call's tool line, "3 you allowed". They load his user,
    project and local settings, and get `WorkRules` as an appended system
    prompt.
  - Before any card or gate, `before` (`permit.go`) judges Bash and Read
    calls from what they do: `classifyBash` (`shell.go`) parses the command
    with mvdan.cc/sh as bash and as zsh and walks it with the folders it may
    be in and its variables; `shellcmds.go` lists each known command and
    its safe flags. A proven read runs and logs `KindLooked` (the fold's
    "looked at"). A secret read is refused, never asked (`readpath.go`:
    the `secrets` denies as regexps over resolved paths, reads only inside
    `shellPolicy.Roots`, bounded walks for `grep -r`, `ls -R` and globs).
    Bookkeeping (`yoke add|done|note`, `ox journal add`, `ox review
    record|ask`) runs; `books.go` notes what it may change (`expect`) and,
    once its result is back (`landed`), records what it did as ✓ acts with
    Undo from yoke's log (`Config.Yoke`), the journal day file and the
    ledger file (`ActStatus`, `ActNote`, `ActLedger`). A send (`gh
    pr|issue comment`, `ox review post`) is keyed on what it sends, each
    `--file` with its hash; a thread chat's Allow covers that key for
    `goFor` (`goCovers`). What runs is the command rewritten past his
    aliases (`shellVerdict.Run`: `command x`, `builtin cd ./x`, git's
    `-c safe.bareRepository=explicit`). In a checkout ox made
    (`oxWorktree`: `~/.ox/worktrees/<repo>/<name>` whose `.git` links to
    `~/.ox/repos`), `git checkout|switch|fetch` run (`oxCheckout`, hooks
    off, `checkout <rev> --`) as ✓ lines (`shellVerdict.Local`). `ox
    review start` is bookkeeping (`ActReview`, no Undo). An MCP tool
    named for a read on its app's server runs (`connectorRead`). Anything
    else asks. `Config.Home` is $HOME (tests set it).
  - Always allow (`allowed.go`): an ask whose only unknowns are parts ox
    may learn (`unknownCmd`, `learnable`: a program and its subcommand
    words, gh's and git's non-reads by name) carries `shellVerdict.Learn`;
    a stop anywhere (`a.stop`: a send, merge or delete, `prodWord`) or a
    part in `neverLearn` (interpreters, shells, build tools, system
    changes, deletes) leaves it empty, as does a `runsCode` word
    (install, run, exec…) anywhere in the call or a `neverLearn` name as
    its first plain word (`brew -v sh`). The card shows the button only then
    (`Event.Learn`, `permit.learn`; `Decide` refuses `Always` otherwise).
    His Always writes each part to `~/.ox/drover/allowed.json` (`learn`,
    an `ActAllow` with Undo, `forget`) and `shellPolicy.Learned` makes it a
    read in every chat, each word still checked (`guarded`: never ox's
    home but its checkouts, a dotfile, ~/Library, PATH; secrets refused).
  - Drover gets ox's typed tools on the same MCP server (`tools.go`,
    `look.go`; `ToolNames`), and its permit tool refuses every call its
    rules don't allow (`gate`) except the one call a Send or Delete card's
    Go covers, exactly as the card showed it, once, within `goFor` (a Bash
    send again, as the same send, `sameBashSend`, within that hour)
    (`stillGo` re-reads the card and wants his click, `byHim`). A Bash send
    is only `gh pr|issue comment` (`bashSend`), a Bash delete one plain
    allowlisted command (`bashDelete`); the card's headline is the call
    (`callDetail`), Drover's words marked as its. Its floor denies Edit,
    Write, MultiEdit, NotebookEdit, `ox card add`, `Skill` and the built-in
    subagents (`otherAgents`), allows the tools and `Agent(explorer)`; `droverArgs`
    adds its rules (`rulesFor`: `DroverRules`, plus `aboveRules` or a
    track's `trackRules`), the
    read-only explorer (`--agents`, `ExplorerTools`) and `--setting-sources
    user`. Each tool takes its chat from the bearer token, checks its input,
    and writes its card from what it does (`askChange`, `describe`,
    `detailOf`), never from Drover's words: those go in "Why:". `change`
    touches only a memory store, a skill's text file or three settings
    files (`paths.go`: `resolve`, no `..`, no secret names, no symlink out,
    `checkDroverSettings` takes only named allow/ask/deny rules,
    `checkSkillFront` refuses allowed-tools and hooks); `save_memory`, `snooze_ask`, `drop_ask`,
    `add_task`, `log_decision` just do it (`drover.memory_saves: ask`
    makes a save a change card). Every act is in `~/.ox/drover/acts.json`
    (`acts.go`, under `filelock`): files before and after, so `Undo`
    re-resolves each path and writes only when the file still holds what
    ox wrote; what he undid reaches Drover in its next message
    (`Meta.Undid`, `undidNote`). `sendcheck.go` looks for each Bash send
    on GitHub (`gh <pr|issue> view N --json comments`) 30s, 2m and 5m
    after it ran; not found, or no call within the hour after Go, the card
    comes back (`cards.Reopen`, pinging him) and the act is pending again. `snooze_ask` and `drop_ask` refuse a run's
    card and a Merge card (`hideable`). `crew` (a track chat's only) is `Engine.NewGoal` (repo under `~/.ox/repos` or a
    git folder); `message_run` is `Engine.DroverNote` (a note in the run,
    never his answer to a card), `stop_run` and `stop_everything` go to the
    engine, which Drover's `Engine` interface can't turn back on. `plan`
    is a Start card labelled Plan (`Meta.Plan`); while it waits on Go only
    `beforeGo` tools run; `plan_step` marks steps; Stop marks the working
    one stopped. `look` runs a read (`ox now`, `gh pr diff|checks`, a run's
    log, the journal), keeps long output in `chats/<id>/out/` and returns
    the tail and the path.
  - Steer (`steer.go`): `Tell` writes his message to any working chat's
    stdin (Drover's or a work chat's), logged as a steer; Claude's replay
    of it (`--replay-user-messages`, every chat) marks it read.
    `HowAfter` holds it in `Meta.Queued` until the turn ends (`sendAfter`).
    While a work chat's card waits, `Tell` closes it instead (`wrote`):
    the call is denied with his words (`Wrote`, `wroteReason`).
  `Args` and `checkArgs` keep the permit tool on, Drover's `--settings`
  passed and every skip-permissions flag off. `settings.go` is Drover's own
  Claude settings, `~/.ox/drover/settings.json`: what runs without a card,
  what always asks, the secret denies; written once, then his, with each
  new default added once (`addDefaults`, `drover/offered.json`; his file
  copied to `settings.json.before-ox` first); each process gets it plus
  the floor (bypass off, the denies, no API key) as
  `chats/<id>/settings.json`. Claude matches rules on the command's text,
  so a command with writing subcommands is allowed in exact forms only;
  `internal/cli`'s `TestDroverAllowsNoOxWrite` checks the rules against
  ox's command tree. `Meta.Main`
  marks the one chat the dock talks to on Today; `Say` makes it on first
  use and sends a card's context with his message; `SayIn` routes to a
  track's chat when given one. `Continue` makes the one chat that continues a desktop
  thread (`Meta.Thread`, `Meta.Fork`): `--resume <thread session>
  --fork-session` on the first turn, `checkFork` refusing anything else,
  then `--resume` of the fork. At each fork the chat keeps the fork point
  (`Meta.ForkUUID`, `ForkAt`: the transcript's last entry, `LastEntry`,
  read from `Config.Projects`); with `ThreadRef.Fresh` `Continue` makes a
  new copy (`Prev`), closes the old one (`retire`, `Next`) and sends the old
  copy's gist (`CopyNote`: his messages and its last words, clipped) with
  the first message (`Meta.Earlier`); `ForThread` is the copy without
  `Next`. `HistoryLog` (`history.go`) reads a session's transcript under
  `~/.claude/projects` incrementally into turns: opening (his words, a
  brief, sub-thread reports, another session's message), folded steps, last
  words; harness noise is dropped. A step (`Step.ID`, its tool_use id)
  opens to a `Detail` (`step.go`): the call and its result from the
  transcript (`TranscriptStep`, output to 256 KB, `structuredPatch` or the
  edit's input as the diff, `permissionDecision` as why it ran; only
  assistant and user lines are a call's, never `api-request-blob`, and
  `ownLine` cuts a line to the call's block), else
  ox's log (`Manager.Step`, `stepchat.go`, ox's own verdict first). Every
  Detail goes through `Guard.Keep` (`stepguard.go`): a step whose input,
  command or command words name a path the `secrets` rules deny shows
  only Hidden; everything else is masked by `secretShapes`, as the fold's
  line is (`detail`). Tests drive `testdata/fakeclaude`, a
  shell fake that replays a scrubbed live turn, forks on `--fork-session`,
  calls the permit tool with curl, and takes a steer mid-turn; tools tests
  call ox's tools over HTTP with the chat's token (`tools_test.go`).
- `internal/crew` — crew runs: `Brief`, `Event`, `Report`; one adapter per
  CLI (claude, codex, gemini, opencode) mapping its stream onto the event
  kinds; `Policy` (codex only on his ChatGPT sign-in, `codex login status`
  saying "using ChatGPT", never an API key; gemini only on
  `crew.gemini_orgs` repos, opencode once a model is set); a brief's
  `Steps` and the `<ox-step n>` and `<ox-ask>` lines an agent prints to
  mark a step done or ask him (`KindStep`, `StatusAsked`); `Prepare` and
  `Attempt` for the engine's turns on one worktree (`Resume` carries a
  session on); `Execute` checks policy, cuts the worktree, runs the agent, and
  commits its changes (hooks off) once it reports done. `childEnv` strips
  every `ANTHROPIC_*`/`CLAUDE*` variable and every `secrets.env` name but
  the agent's own key, and every agent process gets `OX_CREW_RUN=<id>`
  (`RunEnv`); claude gets only the shell and file tools, builds
  Go from `<run>/cache` and reaches only proxy.golang.org and
  sum.golang.org. Tests
  replay recorded streams (Claude's are scrubbed live captures) through
  `testdata/fakeagent`.
- `internal/levels` — levels and the day, in `~/.ox/levels/levels.json`
  under `filelock` (`Change`): his `Hours` (8:30–22:30 Asia/Kolkata by
  default, both ends counted, `In`, `StartOn`, `EndOn`, `Week`), his
  "Didn't need to ask me" `Rules` (`rules.go`: `TopicOf` masks refs,
  numbers and quoted words so a rule matches the next card of that kind on
  its track; `Match` never matches the card he said it on or one that
  always asks; `Skipped` counts), earned trust (`trust.go`: `Count` his
  answers against `Noted` over 14 days, `Next` at 12+ answers and 11 of 12,
  `Ask` the Call card), and the day (`day.go`: `Top` and `MorningCard`,
  `Parked` and `FridayCard`, `BuildEvening` from Drover's acts, ox's own
  answers, undone ones, cards closed when a PR merged, and quiet-run
  restarts). Day cards carry `day:morning-<date>`, `day:friday-<week>`,
  `day:trust-<track>` sources; their answers go to `Engine.Answered`.
- `internal/notify` — pings: `Notifier`, `Mac` (osascript, words as argv),
  `Log` (`~/.ox/logs/pings.jsonl`), `Many`. Slice 4 adds the phone and
  Slack behind the same interface.
- `internal/goals` — goals and their runs: one file,
  `~/.ox/goals/goals.json`, changed under `filelock.With` (`Change`;
  `ErrUnchanged` writes nothing), with the off switch (`File.Off`). Goal
  ids `g3`, run ids `g3-2`; a goal's cards carry the key `goal:g3`, so one
  is open at a time. A goal starts unapproved; `ChangeBrief` works until
  his Go. A step, end state or done-when that asks for a commit, push or
  PR is refused (`AsksForPR`, `noPR`): ox does those after the check. Run states: queued, working, waiting, checking, paused, flying,
  review, done, stopped; modes autopilot and fly.
- `internal/engine` — moves goals' runs along inside ox serve (`New`,
  `Run`, `Tick` every 5s), with no model. The rules: every start is a Start
  card (`raiseStart`, `waitCard`); a quiet run (`Quiet`, 20 minutes)
  (`OX_ENGINE_QUIET` changes it for a live check) restarts fresh at its
  step with its brief at most `MaxRestarts` (2)
  times, then raises a card; every wait has a card (`ensureCard`, and
  `ThreadCards` for desktop threads waiting on him, asking the thread's own
  question past the card gate, and withdrawing its own card for a wait the
  gate stops (`cards.Retire`, `Auto`); never one whose question he set aside: `asks.Queue.Aside`;
  `CarriedOn` withdraws every open card a thread raised, a Merge card aside,
  once the thread had a turn in the app after it, `Config.Moved`: "you
  carried on in the app"); before a run closes a
  fresh check runs on Codex when `Policy.CodexReady`, else a fresh Claude,
  from `CheckPrompt`, which gets only the run's steps and brief, the goal
  as background and the diff's base, never the builder's notes, and runs
  the whole suite; it judges the code against done when, never a PR
  (`codeSteps` drops an older goal's PR step); a failed check goes back
  to the builder `MaxFixes` (2) times, then a card; it ends with the PR up
  (`GH`, which runs only `gh pr view|create`: `neverMerges`) and a Merge
  card that opens GitHub. A PR step that fails tries `PublishTries` (3)
  times, `RetryAfter` apart and doubling (the off switch holds it between
  tries), then raises a card with a plain headline and the failed command
  (`CmdError`) under Details. The off switch pauses each run at its next
  `<ox-step>` or turn end and starts nothing. Restart-safe: a turn cut by
  ox serve stopping records nothing and is picked up again without
  counting as a restart. You fly hands the run to a Drover chat in its
  worktree (`Flyer`, `drover.Manager.Fly`, resuming its Claude session
  without a fork; his first message carries `drover.FlyNote`: plain words,
  no ox blocks); Autopilot lands it. A run starts from `origin/<base>`
  fetched fresh (`freshBase`). `slowChecks` (every 3 minutes)
  follows PRs to merged or closed and yoke tasks to done (withdrawing the
  goal's cards; `task:<n>` cards too). `api.go` is the Go API pages and
  Drover's tools call: `NewGoal`, `ChangeBrief`, `StartRun`,
  `Message`, `DroverNote`, `StopRun`, `StopGoal`, `Park`, `Unpark`, `StopEverything`,
  `TurnOn` (his click only), `Fly`, `Autopilot`, `Answered`, `UndoAuto`
  (stops what ox started on its own), `Reopen` (a goal closed on Friday,
  with its cards). `day.go` runs after the goals each tick: `applyLevels`
  (rule, then the track's level; a countdown starts only inside his
  hours; a card Today hasn't filed yet, `TrackOf` false, waits), `dayCards` (morning within `MorningFor` of his start, evening at
  his end with a ping, Friday from 17:00; `sweepDay` withdraws stale
  ones), `trust` (on slow ticks, inside hours), `pings` (a new card once,
  batched; a reminder after `levels.RemindAfter` with `news`; cards from
  before ox serve started never ping). His top 3 tick first (`topFirst`).
  `CheckSends` runs `Config.Sends` (`drover.SendCheck`) outside the lock. Tests replay
  recorded streams through `crew/testdata/fakeagent` (sequence mode:
  `N.jsonl`, `N.edit`, `N.sleep`, `N.hold`) and a fake gh.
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
├── cards/           # cards.json: every card, open, answered or withdrawn
├── jobs/            # Background job status and locks
├── backups/         # Backup staging and the last upload (last.json)
├── parked/          # Threads left on purpose, with the next step
├── stops.md         # What a thread stops and asks Ashvin for
├── stops.offered    # New default stops setup already added once
├── memory-check/    # Last memory audit and kept suggestions
├── memory.db        # Memory archive from before 1.0
├── memory/repos/    # Per-repo knowledge docs
├── hooks/           # Claude Code hook scripts
├── goals/           # goals.json: every goal, its runs, and the off switch
├── runs/            # Crew runs: brief, events, report, worktree/ per run
├── chats/           # Drover chats: meta.json, events.jsonl, settings.json, past/ sessions per chat
├── tracks/          # <label>/note.md: what each track's chat keeps
├── drover-mcp/      # each chat's MCP config with its token, where no read rule of Drover's reaches
├── drover/          # settings.json (his to edit), offered.json, acts.json: what Drover did, for Undo; allowed.json: what he always allows
├── levels/          # levels.json: his hours, rules, trust suggestions, the day's cards
├── heard/           # <thread>.json: what ox hook prompt already told each thread
├── missions/        # Frozen mission harness state
└── worktrees/       # Mission worktrees
```

## Common issues

1. **"unknown command"** — the binary is stale: `make install`.
2. **Config not found** — run `ox init`.
3. **`ox now` shows no threads** — the desktop app's state dir moved or changed
   format; check `internal/desktop.DefaultDir`.
