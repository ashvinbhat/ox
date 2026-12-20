# Changelog

All notable changes to this project are documented here.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

Toward 1.0.0. ox becomes what Claude Code desktop threads draw on; the tmux
mission harness is frozen.

### Added
- No PR goes ready without its api-automation test. On a repo
  api-automation can call (CBX1 backend, python-backend and hermes, and
  frontend when the PR touches `app/api/`, `agentic/` or
  `instrumentation.ts`), a PR goes ready for review only once its body
  links its api-automation PR, or says "API automation: not needed.
  Covered by …" for the narrow exception. `ox hook ready`, a PreToolUse
  hook on Bash that `ox setup` installs, sends back `gh pr ready`,
  `gh pr edit --add-label ready-for-review` and a non-draft `gh pr create`
  until then, saying what to add; every other command passes with no
  network. The goal engine opens such PRs as drafts, and the frozen
  harness's `mark_ready` and ready `ship` refuse them. The open-pr skill,
  CLAUDE.md and the harness playbook say the same.
- Open any step. On a chat, a desktop thread or a run, each tool call is a
  fold: open it for the exact input, the output, the diff of an edit and
  why it was allowed (your click on its card, ox's read check, the
  permission mode or allow rule), then a Raw fold with the JSON lines and
  Copy. A step loads when you open it, from Claude's transcript where there
  is one (whole output, up to 256 KB) and ox's log or the run's stream
  where there isn't. A run's page lists what it did, a step a line. A step
  that touches a file the secret rules deny shows only "Hidden"; anything
  shaped like a token is masked on every fold and line.
- The card gate. A thread's question becomes a card only when it opens
  with a stop kind once markdown is stripped ("- **Call:** …" counts) and
  doesn't point at a card already open. Anything else makes no card and
  isn't counted: the thread is a quiet row under the cards, "ended on: …",
  with Reply and Not needed (with Undo). A row whose words point at an open
  card links to that card. The engine's thread cards go through the same
  gate, and withdraw the ones it raised before.
- Do, a seventh stop kind: a step only you can do with your own hands (a
  login, a restart, a click in an app). Its card opens the place (a page,
  or a Mac app with `ox card add --app Terminal`), then Done or Not
  needed. It always asks. `ox setup` adds the Do line to an existing
  `~/.ox/stops.md` once, and never again if you take it out.
- ox and the desktop app stay in step. Carry on in a thread in the app and
  the cards it raised before clear on their own ("you carried on in the
  app"); Merge cards stay. Every card but a goal's or a run's has Dismiss
  next to Snooze, on Today, in the dock and on a thread's pinned card,
  with Undo; no new card comes from that thread until it moves, and
  `ox asks drop` does the same. A reply in ox after the thread moved on
  in the app starts a fresh copy from the thread as it is now, told what
  the old copy did; the old one is closed and kept, linked both ways. And
  your next message in the app thread hears once what you did for it in
  ox (answers, dismissals, what you wrote to ox's copy and its last
  words), through a new UserPromptSubmit hook, `ox hook prompt`, that
  `ox setup` installs.
- A chat per track. On a track's view the dock is that track's own chat:
  its name, New chat, and "What this chat keeps" (the track note) folded
  at the top. It's Drover-class, with Drover's rules and tools, plus its
  track's note, open goals and cards. It plans and starts the track's
  goals, and its cards show on Today "from the Onboarding chat"; your
  answer goes back to it. It's made on your first message there.
- The track note, `~/.ox/tracks/<track>/note.md`: the goals, repos, people
  and decisions the track's chat keeps, written by its `keep_note` tool
  with Undo. It refuses anything shaped like a secret (keys, tokens,
  passwords, a URL with a password, a Slack webhook) and its own tag. The
  dock's fold updates when the chat's turn ends.
- Starting fresh: Drover's chat and each track's open a new Claude session
  with your first message after the start of your hours, seeded with the
  note, open goals and cards, and the last few messages. New chat does it
  any time. The session before is in Archive, read-only (no Undo, its
  cards as lines), with a link from the line the new one opens with.
- Drover above the tracks, docked on all of Today: it hands an ask to a
  track's chat (`hand_to_track`, "→ Handed to the Bugs chat" then what
  that chat put up), asks one a question (`ask_track`, the answer folded
  under "Asked the Onboarding chat"), moves a goal and its cards to another
  track (`move_goal`, with Undo; a moved card waits for your answer
  whatever the new track's level) and reads every track's line (`look`
  "tracks", never in its own rules). It no longer starts crew work itself.
  Only Drover's own chat has these tools. A message it hands over is
  marked as Drover's words, never yours, and can't carry a card's Go.
  Your answer to a track chat's card says it went to that chat.
- Each track's chat keeps a one-line report for Drover when a turn ends:
  its goals and cards as ox counts them, and the first sentence of its last
  words. A working track chat puts a working dot on its track.
- A Start box at the top of Today: one line, "Start something in
  Onboarding…" on a track's view, "Start something…" with a track to pick
  on all of Today. On a track's view Enter hands it to that track's chat;
  on all of Today to Drover, which hands it to the right track's chat (the
  one you picked, if you did). Nothing runs before your Go.
- Levels, per track, on the Levels page: Asks you (every card waits),
  Goes ahead unless you stop it (the card counts down 15 minutes inside
  your hours, then goes with Drover's pick; Stop keeps it for your
  answer), Tells you after (Drover's pick at once, listed in the evening
  note with Undo). The level is one line in `tracks.yaml`, comments kept.
  Sends as you, merges, deletes, anything on prod and spending money ask
  at every level: the card store refuses ox answering them on its own,
  and `ox card add --always prod|money` marks one a thread knows about.
- Earned trust: every card with buttons notes Drover's pick before you
  answer. When you pick the same at least 11 times in 12 over two weeks
  (12 answers or more), a Call card on Levels and Today asks to lower that
  track's level, naming the one miss; Yes sets it, Not yet waits for two
  more weeks of answers.
- "Didn't need to ask me" now acts: that kind of card stops on its track
  (ox goes with Drover's pick and says so in the evening note), listed on
  Levels under "Cards you didn't need" with what happens now, how many it
  skipped, and Undo that. The card you said it on still waits for you.
- Your hours, 8:30 to 22:30 IST unless you change them on Levels. Pings,
  reminders and the day's cards happen only inside them; cards still wait
  on Today outside.
- The day on Today: the morning's "Make these your top 3 today?" (each
  goal with why, the rest folded with why; Go, Reorder, Swap one), whose
  goals' runs start first and cards rank first; the evening's "What I did
  without asking today" (Drover's just-does-it acts, Tells-you-after and
  Goes-ahead answers, rules' answers, cards closed because a PR merged,
  each with Undo; quiet-run restarts folded; Got it folds it away);
  Friday 17:00 "Close these parked goals?" (parked a week, untouched;
  ticks pick which; closing keeps branches and notes, Reopen in Archive).
- Reminders: a card waiting 3 hours pings again, only inside your hours
  and only when something new happened on it, and rises to the top of
  Today. Pings are macOS notifications and lines in
  `~/.ox/logs/pings.jsonl`; nothing leaves the machine (`OX_NOTIFY=log`:
  the log only).
- Sends are checked: after a Send's `gh pr|issue comment` goes out on
  your Go, ox looks for the comment on GitHub; if it isn't there after
  three looks, or Drover never made the call within the hour, the card
  comes back saying so, and your next Go lets the call through again.
- `OX_CLOCK_FILE` moves ox serve's clock by the duration in a file, for
  live checks of the day.
- Drover and thread chats ask only when you're needed. Reads never ask: ox
  parses each Bash command with a real shell parser (bash and zsh) and lets
  it run with no card when every part is a known read with safe flags
  (`gh pr view|list|checks|diff`, `gh api` GETs, `git show|log|diff|…`,
  `cat`, `grep`, `jq`, ox and yoke reads; pipelines, `;`, `&&`, `||`, `cd`,
  variables, loops and `$(…)` of reads). It folds into the turn's
  "Looked at" line. A redirect to a file, `tee`, a writing flag, an
  unknown command, `python -c`, `eval` or anything ox can't parse still
  asks. Reads of secret files are refused, not asked: every path is
  resolved (`cd`, `~`, `$HOME`, symlinks, globs, `grep -r` walks) against
  the secret denies (which cover ox's home wherever `OX_HOME` puts it),
  and reads outside the working folder, ox's home, `~/.claude/projects`
  and `skills`, and temp ask. gh stays on github.com: a URL to another
  host, `-R host/owner/repo` or `--hostname` asks. A send you allowed
  isn't asked again within the hour: the same command, PR and words, and
  the same file contents for `--file`, with any pipe tail. ox and yoke bookkeeping (`yoke add|done|note`,
  `ox journal add`, `ox review record|ask`) just runs and shows as ✓ lines
  with Undo, read from yoke's log, the journal and the review ledger: Undo
  marks an added task dropped, puts a status back, takes a journal entry
  out, or puts a ledger file back if nobody changed it since.
- What runs is what ox checked: each read runs as `command cat`,
  `builtin cd ./x`, `git -c safe.bareRepository=explicit`, past his
  aliases, functions, `$CDPATH` and a bare repo's config. Flags are
  allowlists per tool, matched exactly; loops are followed until their
  state settles; symlinks and `..` are resolved the way the system opens
  them. More plain reads run: `sed -n 'N,Mp'`, grep's flags after a file
  name, `ox …|yoke … --help`, and a `cd` into a folder that exists keeps
  the variables set after it.
- Work chats (a thread's fork, a flown run) take your message any time.
  While one works, your message reaches it before its next step, as in
  Drover's chat. While a permission card waits, writing is your answer:
  the call doesn't run, the card closes, and Claude reads your words as
  why. The send box is never disabled while the chat is alive.
- Always allow on a permission card. It shows when the call has no stop
  in it (no send as you, merge, delete or prod) and every part ox didn't
  know is one it can learn. It allows the call and remembers each part,
  a program and its subcommand (`gh run watch`) or an MCP tool's full
  name, in `~/.ox/drover/allowed.json`. From then on that part runs with
  no card in every chat; the words after it don't widen it, and a learned
  part still never reads a secret or writes into ox's or Claude's
  settings, a dotfile or a folder on PATH. It never learns a program that
  runs other code (python, node, a shell, `eval`, `xargs`, `env`, `find`,
  awk, sed, build tools), installs or runs code through a subcommand
  (`brew install`, `mise run`, anywhere in the call, so `brew -v install`
  too), changes the system, or deletes. Each part is a
  ✓ line with Undo, which forgets it.
- Connector reads run with no card: an MCP tool named for a read (read,
  get, list, search, fetch, view, query, or the app's name and then one,
  as `slack_read_channel`), on the app's own server, with no URL in its
  input. In a checkout ox made (`~/.ox/worktrees/<repo>/<name>`), `git
  checkout`, `switch` and `fetch` run with no card as a ✓ line, hooks off,
  a checkout as `git checkout <rev> --`; push, reset and anything outside
  still ask. `ox review start <PR URL>` is bookkeeping, a ✓ line with no
  Undo. Drover and work chats are told to read with jq, cat, grep and
  git, not a python one-liner.
- Drover's typed tools, in the dock and a Drover chat's page. Drover
  changes things only through ox's tools, and each tool writes its own
  card from what it does. A change on this machine (memory files, skills,
  `drover/settings.json`, `tracks.yaml`, `stops.md`) is a Needs-your-OK
  card: why, what Do it changes, the exact diff under Details, and Undo.
  Snoozing or dropping an ask, adding a yoke task, logging a decision and
  saving a memory just happen, each a ✓ line in the chat with Undo, which
  puts back exactly what was there and only if nobody changed it since
  (`drover.memory_saves: ask` in ox.yaml makes a memory save ask first).
  Crew work is a goal's Start card with Change the brief. Send, Delete,
  Merge, Call and Fact are their cards, headed by what the call does;
  Drover's own words are marked as Drover's. Go on a Send or Delete lets
  through the one exact call you read, once, within the hour; a Bash send
  is only a `gh` comment and a Bash delete one plain command. Only your
  click on Today or in a Drover chat carries a card out: `ox card answer`
  and Drover's run messages never do. Drover can't snooze or drop a run's
  card or a Merge card. Message a run, stop a run, and Stop everything are
  tools; turning it back on is your click only. Drover hears what you
  undid in its next message. Every act goes in `~/.ox/drover/acts.json`
  for the evening note.
- Plan first: an ask that takes more than one change shows as a plan, a
  Start card on Today and pinned in the chat, with Go and Change the plan.
  Nothing changes before Go; then each step shows working, done or skipped
  as Drover goes, and Stop marks the one it was on.
- Talk to Drover while it works: a message lands after its current tool
  call and before its next step ("Drover read this before its next step"),
  or After it's done holds it until the turn ends, with Take it back.
- Long output goes to a file: `look` (ox now, a PR's diff or checks, a
  run's log, the journal) keeps the full text in the chat's folder and
  gives Drover the last 40 lines and the path; the chat shows one folded
  line (#587).
- Drover's explorer subagent for wide reads: Read, Grep and Glob only,
  under Drover's secret denies; no other subagent or skill runs for
  Drover (#590). A chat's MCP token moves to `~/.ox/drover-mcp/`, where
  no read rule of Drover's reaches, since Claude's `grep -r` reads past
  deny rules wherever reads are allowed.
- Goals and runs in `ox serve`: a goal is one end state (its title, what's
  true when it's done, how you'll know, and the brief), reached by runs,
  each in its own worktree on Claude or Codex. A goal starts as a Start
  card holding its brief, which Change the brief edits before your Go. Its
  page shows the end state, the brief folded, its one open card with how
  many wait behind it, and its runs; Add a run, Park the goal, Stop it. A
  run's page shows what it does and which run of the goal it is, its steps
  (done with what each found, the cards you answered, now, next), the fresh
  check and the PR, Message it and Stop it, the engine's log and what it
  touched, folded. Goals show on Today, under their track in the side list
  and in ⌘K. `ox goal add|list|show` writes and reads them.
- The engine, inside `ox serve` and with no model, moves runs along: every
  start is a Start card; a quiet run restarts at its step with its brief
  twice, then asks you; every wait has a card, a desktop thread waiting on
  you included; before a run closes, a fresh check (Codex on your ChatGPT
  sign-in, else a fresh Claude) runs the whole test suite and a live check
  from the run's steps, the goal's brief and the diff alone, never the
  builder's notes, and a failure goes back to the builder twice before it
  asks you; it ends with the PR up and
  a Merge card that opens GitHub. ox never merges. A goal's yoke task
  finishing withdraws its cards. It picks runs up where they were after ox
  serve restarts.
- You fly: take a run's controls in its own chat, in its worktree, carrying
  its Claude session on and talking in plain words; the engine and Drover
  leave it alone until you hand it back with Autopilot.
- Stop everything, on Today, a goal's page and a run's, or the words "stop
  everything" to Drover (`ox goal stop-everything` from a thread): every run
  pauses at its next step and nothing new starts; your cards stay. Today
  says it's on, and only your click turns it back on.
- Crew runs on Codex (`--agent codex`), on your ChatGPT sign-in only, never
  an API key.
- Cards: one record for each thing that needs you, of six kinds (Start,
  Call, Send, Fact, Merge, Delete), shown wherever you look: Today, the
  Drover dock, a thread's page, `ox asks` and the brief. The first answer
  wins, wherever it's given; a second one says where the first was given
  and changes nothing. One goal has one open card; the rest wait behind it.
  Go on a Send covers the exact text you read (its hash); an edit after Go
  takes the Go back. A Merge card opens the PR on GitHub: ox never merges.
  Every ask in `ox asks` is now a card, and an ask that resolved, was
  dropped, or whose PR merged or thread was archived withdraws its card.
  Threads and Drover raise their own with `ox card add`, and your answer
  goes back to whoever asked: the thread (continued in ox), the Drover chat,
  or the docked Drover for a review to start. `ox hook ask` now shows how to
  raise a stop as a card; `/review-pr` puts its review text up as a Send.
- Today replaces home in `ox serve`: YOUR MOVE (the card on top in full:
  Drover's pick, what Go does, the undo, a Send's exact text, the buttons),
  ALSO WAITING ON YOU (a row each, opening to the same card; ⋯ holds
  "Didn't need to ask me", Snooze and Ask Drover), and RUNS (threads,
  Drover chats, crew runs and PRs no thread holds; what finished today
  folded). The Drover dock beside it is one chat for every track, with the
  cards waiting on you on top.
- The side list replaces the chat rail: Today with its count, then each
  track with its count and a dot while work runs in it; a click filters
  Today to that track, and a track with nothing in it says so. + New track
  appends a track to tracks.yaml, keeping the file as it was. Archive lists
  the cards you answered and those ox withdrew; Connections shows ox's
  background jobs and how to fix a broken one; Levels says what's coming,
  with a way back. ⌘K finds cards, chats, runs and tracks.
- A rail beside every chat in `ox serve`, so opening one no longer hides
  everything else. NEEDS YOU lists home's "your move" and "also needs you",
  the same items in the same order; CHATS lists the open chats, Drover's and
  the desktop app's alike, each with a dot (orange: waiting on you, blue:
  working, ring: answered) and a muted state ("1 card", "working"). They go
  by whose move it is, then newest started, so a line moves only when its
  state does. The chat you're on is marked. A click opens the line's chat,
  or a new chat about an ask with none (one already open about it opens
  instead); a click never snoozes or drops. Home, Past chats (home's Done
  today for now) and New chat sit on the rail too. It follows home live over
  the chat's own event stream, with no second connection. ⌘\ or « hides it
  for a full-width chat, and the browser remembers. At phone width it's a
  drawer behind the ox mark, with 44px lines. Chats keep running while
  you're elsewhere; text you typed and didn't send waits in that chat for
  when you come back.
- ⌘K, on home and every chat: jump to a chat or an ask by title, ranked by
  how well it matches (start of the title, start of a word, inside a word)
  and then by how recent it is. Enter opens it the way home's Open would;
  Esc closes. It's a dialog with a combobox and listbox, so a screen reader
  follows the selection. PRs and memory come later.
- A permission card you answered folds into the turn's quiet tool line, like
  "Ran 3 commands · read 6 files · 3 you allowed"; expanding it shows each
  command and what you said. Only a card still waiting stays open, with
  Allow once, Deny and the new Ask Drover why, which sends "Why do you want
  to run that?" as your message. Claude can't speak while its call waits on
  the card, so the card closes with your question as its answer (the call
  doesn't run), and Drover explains and asks again with a fresh card.
- Desktop threads open and continue in `ox serve`, so nothing in ox sends
  you to the Claude app. A thread opens at `/thread/<id>` as a chat, with its
  own title: each turn shows your message and the reply's last words as
  markdown, and everything in between folds into one quiet line ("Worked 4
  min · ran 12 commands · edited 3 files"). System reminders, hook output,
  tool output, task-list calls and side chains never show. A sub-thread's
  report shows whole, read from the sub-thread's own transcript; a brief and
  another session's message fold to one line. The decision waiting on you is
  pinned on top with Not needed and Snooze. Long threads show their last 10
  turns, with Show earlier. While a thread runs, new turns stream in from
  its growing transcript. Your first reply forks the thread's Claude session
  into a Drover chat (`claude -p --resume <session> --fork-session`, with
  the thread's model and effort, in its folder, under Drover's own
  settings like any chat), so the thread's own transcript is never written;
  later replies resume the fork. A thread
  mid-turn is never forked: the page says so and offers Reply when it stops,
  which holds the reply until the turn ends. From then on home lists that
  one chat in the thread's place, never both, and its page keeps the
  thread's history above the new turns. Home's main action on every item is
  Open: an item with a conversation opens it in ox, and one without (a
  review, the memory check, a PR to merge) opens a new Drover chat about it.
  Every link to a thread goes through one helper, and the `claude://` deep
  link is gone.
- Drover runs read-only commands without a card: `ox now`, `ox asks`,
  `ox journal`, `ox reviews`, `ox version` and `ox memory recall` reads,
  `yoke ready|show|list|context`, `gh pr view|list|checks|diff`,
  `gh issue view`, `gh run view|list`, and reads in the `~/.ox` folders that
  hold no secrets (journal, asks, reviews, parked, chats, memory, logs), plus
  memory and skills under `~/.claude`. git's reads already run without one.
  The list is Drover's own, in `~/.ox/drover/settings.json`: written with the
  defaults when missing, never rewritten, so your edits stay, and your user
  settings and desktop threads don't change. Every write under an allowed
  command (`ox asks drop|snooze|refresh`, `ox journal add|own-it|recap`,
  `ox now --mention`, `git log|diff|show --output`) always shows a card.
  Secrets are refused, not asked: `~/.ox/secrets.env*`, `~/.ox/ox.yaml*`,
  `.env` files, `~/.ssh`, `~/.aws`, rclone, gh, gcloud and kube config, and
  files named like credentials or tokens. ox adds those denies back, turns
  bypass mode off and drops any API key from the file each time a chat's
  claude starts. Commands with writing subcommands are allowed in exact forms
  only: Claude matches rules on the command's text, and `ox asks dr""op`
  would slip past an ask rule. A quiet fold under the chat's input says
  "Drover runs read-only commands without asking. Edit the list" and opens
  the file; a refused read shows as "refused to read secrets.env: it's on
  Drover's deny list"; a settings file ox can't read stops the chat with the
  file named and Open the file, then Try again.
- Drover chats in `ox serve`: talk to Drover in the browser instead of the
  desktop app. New chat, the box under the queue, and Talk to Drover on each
  ask (a chat seeded with the ask's text, kind and thread) start one. Each
  chat is one `claude -p` stream-json process on your own Claude login and
  settings (CLAUDE.md, memory, skills, MCP servers, hooks), in the folder
  `ox serve` starts in (`OX_DROVER_DIR` changes it). Drover's text streams in
  as it's written; tool calls fold into one quiet line ("Ran ox asks · read 2
  files") that opens on click. Anything your settings don't allow comes back
  through `--permission-prompt-tool` to ox's permit tool and shows as a card
  with the exact input, Allow once and Deny; a card nobody answers keeps the
  turn waiting. Stop interrupts the turn; Close chat moves it to Done today.
  A chat's process closes after 15 quiet minutes, and the next message
  resumes the same Claude session, across `ox serve` restarts too. Home shows
  chats by whose move it is: a waiting card on top, a chat at work under
  "Drover is on it", one waiting on your reply under "Also needs you", each
  with Open chat as its first action; Talk to Drover comes last on each ask.
  Signed out or no `claude` on PATH shows the step that fixes it, then Try
  again. Chats live in `~/.ox/chats/<id>/` (meta.json, events.jsonl). Never
  `--dangerously-skip-permissions` or bypass mode, and no `ANTHROPIC_*`,
  `CLAUDE*` or `secrets.env` name reaches Drover. Every request that changes
  something needs the page's token and ox serve's own Origin.
- `ox crew run|list|show`: the next ox's first engine piece. One crew member
  (claude, gemini or opencode, headless) works from a typed JSON brief in its
  own worktree (`~/.ox/runs/<id>/worktree`, branch `crew/<id>`), streams
  normalized events to `events.jsonl` and ends with a typed `report.json`;
  ox commits its changes once it reports done. Claude runs with its sandbox
  on and permission prompts refused. Gemini runs only on repos whose every
  remote is under `crew.gemini_orgs` (default CBX1); opencode once
  `crew.opencode.model` is set. Agents never get `ANTHROPIC_*` or `CLAUDE*`
  variables, nor a `secrets.env` key but their own.
- `ox now`: every desktop thread by state (needs you, in review, working,
  stuck, done) and track, plus yoke tasks and open PRs that no thread owns.
  `--brief` for thread start, `--json` for agents, `--track` to filter,
  `--all` to include archived threads.
- Tracks: `~/.ox/tracks.yaml` names your workstreams; terms match at a word start.
- `ox-brief` SessionStart hook: every new thread starts with `ox now --brief`.
- `ox worktrees prune`: removes worktrees (and local branches) whose PR merged,
  keeping any with uncommitted files, local-only commits, or an open thread in
  them. The `ox-brief` hook runs it in the background at most hourly; removals
  go to `~/.ox/logs/worktrees.log`.

- Review desk. Reviews start only from an explicit ask; team review requests
  are never pulled in.
  - `/review-asks` skill: finds review asks in Slack DMs, group DMs and
    @-mentions (Slack connector) and records them with `ox review ask`.
  - `/review-pr` skill: reviews against the whole codebase at the PR head
    (callers, siblings, consumers, duplication, tests, conventions), grades
    open findings on a re-review, and posts only the text the user approved.
  - `ox reviews`: the queue (to review, re-review, waiting on author),
    refreshed from GitHub; merged and closed PRs are never re-checked.
  - `ox review start`: full checkout at the PR head, the diff, and on a
    re-review the interdiff since the last reviewed head plus open findings.
  - `ox review post --confirm` / `ox review record`: save a round, posted or not.
  - Ledger (`~/.ox/reviews/`): asks per PR, base SHA per round, verdicts per
    round; finding refs continue across rounds (F4 after F1–F3), and "open"
    means every finding not yet marked addressed.
  - `ox now` shows reviews to do; the brief reads the ledger without network.
- `ox setup`: installs the `ox-brief` hook and ox's skills in one step;
  re-run after every upgrade. A skill folder you wrote yourself is left alone.
- `ox worktrees prune` also removes `review/pr-<n>` checkouts once that PR
  merges or closes.

- Memory check. Claude Code's auto-memory is the one store.
  - `ox memory audit`: flags `~/` paths, code names, source files and
    `ox` commands a memory mentions that no longer exist; MEMORY.md links
    to missing files, files it misses, and length past 200 lines; project
    memories untouched for 30 days; memories stranded in other projects'
    stores. Code is searched in every checkout, then at the default branch
    tip, so a stale checkout doesn't make live code look gone.
  - Citations: `metadata.cites` (`repo:path`, `repo:Symbol`, `~/path`) are
    checked exactly; `metadata.verified` resets the stale clock.
  - `--keep <id>` marks a suggestion fine as is, for good.
  - The `ox-brief` hook runs the audit weekly in the background; the brief
    shows "Memory: N suggestions" and `ox now` a MEMORY section.
  - `/memory-check` skill: checks each suggestion, proposes edit, delete,
    merge, move, verify or keep in batches of five, and applies only what
    you approve.

- Learning loop.
  - Decision journal: `ox journal add --decided … --over … --why …` appends
    to `~/.ox/journal/YYYY-MM-DD.md`, with the time, thread title and track
    taken from the desktop thread it runs in. `ox journal [--days N]
    [--track x]` reads it; CLAUDE.md asks every thread to log real choices.
  - `/own-it` skill: Ashvin predicts the approach (where, shape, risk), Claude
    builds, then compares and explains each gap; graded match, partial or
    miss and logged with `ox journal own-it`. Tracks with `own: true` in
    `tracks.yaml` get offered a round, at most 2 a day.
  - `/recap` skill: three concepts from the week, one explain-it-back prompt
    each, gaps filled, logged with `ox journal recap`. The brief shows
    "Recap due" Friday through Monday until it's done; `ox now` has a JOURNAL
    section.
  - `ox journal status`: today's decisions and own-it rounds, the week's
    own-it score, whether a recap is due, and this thread's track.

- Asks queue.
  - `ox asks`: one ranked queue of what only you can do: thread questions,
    review asks, your PRs ready to merge (approved or in your own repo, CI
    green), memory suggestions, a due recap. Oldest first within each; a
    thread question older than 3 days is marked "still needed?". Rough
    minutes per ask.
  - PR conflicts, failing CI and requested changes are listed apart as
    "Threads can fix", with the thread that owns the PR.
  - `ox asks drop <id>` hides an ask until it changes.
  - PR state is fetched with gh, cached in `~/.ox/asks/prs.json`, and
    refreshed in the background by the `ox-brief` hook and the board once
    it's 10 minutes old. A claim file lets one refresh run at a time.
  - The brief's "Needs you", reviews, memory and recap lines become one
    "Waiting on you" list (top three) plus a "Threads can fix" line; `ox now`
    opens with the full queue.
  - Plain chat: CLAUDE.md maps what Ashvin says ("what's waiting on me?",
    "recap", "clean up my threads") to the command or skill a thread runs;
    threads never tell him to run commands. `ox now --brief --mention` (the
    hook) adds a "Mention once" line to the first brief of the day for a due
    recap or memory suggestions, which the thread offers in words.
  - `/tidy` skill: proposes archiving finished threads, renaming threads that
    share a title, a sidebar group per track, and what to do with stale
    questions; applies what you approve with the app's session tools.

- Board panel. `ox setup` installs `ox-board`, a Claude Code plugin, into
  `~/.claude/skills/ox-board`. Beside every desktop thread it lists only the
  threads that need you, each with one line on what it's waiting on: a
  question you haven't dropped, a PR ready to merge, or a turn that went
  quiet. No buttons; it reads like a chat reply (Markdown). Every open panel
  rereads `ox now --brief --json` every 15 seconds, so a change in one
  thread shows in the others; terminal and headless sessions never poll.
- Board: a small × beside each item drops that one, and Clear all under the
  list drops every item shown, for every panel. Each comes back when its thread asks something new or, for a stuck
  thread, does anything again. `ox asks drop stuck:<thread id>` hides a stuck
  thread; `ox now --json` marks it `dropped`.
- `ox now --json` lists the tracks by name, and each ask carries its track
  and the id of the thread it belongs to.

- Parking. `/park` skill: when you leave a thread on purpose, it writes a
  resumption note as the thread's last message (goal, done, next, open,
  state) and runs `ox park --next "…"`, which records the next step in
  `~/.ox/parked/`. `ox now` shows the thread as "parked" with that step until
  it is active again; a parked thread is never an ask, never archivable, and
  `/tidy` leaves it alone. The brief counts parked threads.
- Memory check, three more checks.
  - `changed`: a cited file (or, for a cited symbol, the file named after it)
    has commits on the default branch since the memory was last confirmed or
    edited; a cited `~/` file was edited since.
  - `duplicate`: two memories whose words overlap enough (TF-IDF cosine
    0.4+) that one may restate the other.
  - `frontmatter`: YAML that doesn't parse, which made the audit read the
    memory as having no type, verified date or cites.
- `/open-pr` skill: formats, starts the targeted tests in the background,
  opens the PR as an unlabelled draft while they run, and once they pass
  locally marks it ready for review and adds `ready-for-review` on CBX1
  repos. A red run keeps it a draft. It's ox's own, so repos' shared PR
  skills stay as they are.
- Board cleanup. "Clean up the board" runs `/tidy` on the board's items only.
  For each thread question it offers drop, archive, or passing on the answer
  you give in chat, word for word. It recommends dropping a question that
  only repeats another thread's. A thread marked stuck whose last turn
  finished gets archived; one that stopped mid-work can be told to carry on.
- Background jobs (worktree prune, memory audit, PR refresh) keep a status in
  `~/.ox/jobs/`. Each runs at most once per interval, retries a failure after
  5 minutes, and is killed past its time limit. Its lock names the holder's
  pid, so a crashed run never blocks the next. Two failures in a row put a
  line in the brief and on the board, such as "PR state is 2h old: gh auth
  login", until the job succeeds again.
- `ox setup` runs the start hook the way a thread would, with a bare PATH,
  and puts `settings.json` back as it was if the hook fails.
- Word budget: `ox memory audit` adds up what every thread loads at start
  (the user and project CLAUDE.md files, and MEMORY.md's first 200 lines).
  Past 3,000 words it flags a `budget` suggestion naming the largest
  sections, and `/memory-check` proposes cuts that move rules rather than
  drop them.
- Tests can't reach live paths. Every lookup of the home folder, `OX_HOME`
  and `CLAUDE_CONFIG_DIR` goes through `internal/livepath`, which panics
  under `go test` for a path outside the temp dir. Three tests that read the
  real home now use a temp one.
- `make mutate` (and CI) runs `tools/mutate/mutations.yaml`: each entry
  turns one rule off in a copy of the repo, and its package's tests must
  fail. A survivor, a mutation that doesn't compile, or an entry whose code
  is gone fails the run. It starts with 14 rules from the last five PRs.
- A thread's question asked before its PR merged is marked "ox#35 merged
  since; still needed?" in `ox asks`, the brief and the board. The PR
  refresh also reads your PRs merged in the last two weeks. `/tidy`
  recommends archive when the merge answered the question, else drop.
- Fix ladder. A feedback memory is written when Ashvin states a rule or
  corrects the same thing twice; a one-off goes in the journal. Each time a
  covered rule is broken again, its day goes in `metadata.misses`, and
  `ox memory audit` flags it `missed` until the rule moves up a rung: a
  line in the skill whose step it governs, then a check in code
  (`metadata.rung`, `metadata.promoted`). `/memory-check` proposes the move.
- Work list (`docs/work-list.md`). `ox work refresh` runs `yoke sync`
  hourly, which brings in your current-sprint Notion tickets. Every 10
  minutes it also keeps a yoke task for each thread with a PR. The task is
  keyed by the thread and its PRs, filed under the ticket a PR names,
  started while a PR is open and done once its PRs merged, with their titles
  as the outcome. A PR belongs to the thread that opened it. The start hook
  runs it, and the brief shows "Tickets: N open · Findings: N waiting for
  your go" plus the thread's own key and work. CLAUDE.md gains two rules:
  lasting work gets a task, and anything noticed and not done, or promised
  for later, is a finding in the same reply.
- Board findings line: one line per ticket with findings waiting for your
  go ("CB-18304 Video transcription · 3 findings"), filed under the ticket
  their work is under, else their track. × hides a line until a newer
  finding arrives under it.
- The board's title is "🐂 ox".
- Work is found by the thread's key alone, and a PR key stays with the work
  that first held it. The app drops a thread's old PRs from its list, so a
  PR could show up on a thread that only looked at it and join the two
  threads' work.
- Stops. A thread asks Ashvin only for a stop in `~/.ox/stops.md`: Send,
  Delete, Merge, Call or Fact, named first ("Send: post this reply?").
  Everything else it does, then says how to undo it. `ox hook ask`, a
  PreToolUse hook on AskUserQuestion and the next-step box, sends any other
  question back with the list, and logs each one. The brief says "Stops
  today: N asked, M sent back". `ox setup` installs the hook, checks it, and
  writes the default list once. CLAUDE.md and the skills lose their own
  stops: no own-it offers, findings don't wait for his go, design calls are
  made and logged, tidy acts and reports.
- The board, rebuilt: Needs you (threads stopped on him, with the stop's
  kind and its words), a section each for Working, Went quiet, In review and
  Parked (threads grouped under their ticket, with PRs and age) and Landed
  today (PRs merged).
  Clicking an item opens its thread in the Claude app. `ox now --json`
  carries the `board` it draws.
- Board reload. `ox setup` sets `CLAUDE_CODE_PLUGIN_DIR_WATCH=1` in
  `~/.claude/settings.json`'s env, so a desktop thread reloads the board when
  `ox setup` changes it, with no restart. It applies to threads started after
  the setting; a value you set yourself stays, and setup says it's off.
- Discussion threads and sub-threads. Ashvin starts a thread per task and
  talks there; each piece of work goes to a sub-thread it starts, which
  reports back to it. The brief gives each thread a role line, found from
  its Claude Code session id (current or earlier) or the thread id the app
  sets, and the app's `spawnedFrom`:
  - A thread another thread started: "Role: sub-thread of "<its title>". Do
    the work here and own its PR; report back to that thread by ending your
    turn." A side chat he forked off a thread is not a sub-thread.
  - Any other thread: "Role: discussion thread. Talk and decide here; …",
    its open sub-threads with state and PRs, and "Sign off:" for the ones
    whose work is done (thread done, or every PR merged or closed) and that
    aren't running, waiting or parked.
  `ox now --thread <local_…>` prints the brief for that thread; it defaults
  to the thread ox runs in. `ox now --json` carries the `role`.
- `ox serve`: home in a browser, the your-move queue. The top ask sits alone
  with its kind chip (Send shows the text to post); every other ask is one
  line in words, its age, PR state and actions behind a peek; then the
  threads at work and a "Done today" fold. No dead ends: every card and row
  has an action, the first one on Enter. A question opens its thread in the
  desktop app (`claude://code/continue?session=<id>`); a review or merge
  opens on GitHub; "Not needed" (with an optional reason, kept in
  `~/.ox/logs/asks.jsonl`) and "Snooze for a day" put an ask away, with an
  Undo toast; running and finished threads open their thread or PR. Actions
  are POSTs that need the page's per-start token and a same-origin loopback
  request. Data is the asks queue over the cached PR state, never a GitHub
  call per page; the PR refresh job starts when due, and open pages update
  over Server-Sent Events. Listens on 127.0.0.1:7400 (`OX_ADDR` to change);
  a non-loopback address needs `--allow-remote`, and a request for another
  host name is refused. The header and favicon carry the A1 mark.
- `ox asks drop --reason "…"` keeps why an ask wasn't needed.
- `ox backup`: hourly encrypted backups of yoke.db, memory.db, learnings.db,
  the journal, tracks.yaml and ox.yaml to your personal Google Drive, through
  an rclone crypt remote (`ox-backup:`). Databases are snapshot in use with
  `VACUUM INTO`; copies older than 30 days are deleted. Secret files never go
  up, and ox.yaml's webhook and password go up blank. `run [--dry-run]`,
  `status`, `restore --latest|--at <time> --to <dir> [--replace]` (keeps a
  `.bak` of each live file it replaces), and `setup`, which checks rclone and
  prints the one-time Google steps. The start hook runs it hourly; a failing
  backup is an "ox problem:" line.

### Fixed
- A card shows its kind once. A thread that raised a card with its kind in
  the question too (`ox card add --kind Call --question "Call: …"`) showed
  "Call: Call: …" in `ox asks`, the brief, Today and the dock. A leading
  kind that matches the card's own, markdown and all, now comes off when
  the card is raised and when a stored card is read, so cards from before
  show it once too. A question opening with another kind keeps it, and the
  20-word limit no longer counts the kind.
- The goal engine no longer trips itself on a PR. A brief whose step, end
  state or done-when asks for a commit, a push or a PR ("Open a PR", "a PR
  is open") is refused with what to write instead: ox does those itself
  once the fresh check passes. A track chat's crew tool and rules say so
  up front. The fresh check judges the code against done when, skips any
  PR step an older goal still holds, and never fails a change for a
  missing PR; a builder skips such a step without asking.
- A PR that won't go up tries twice more, 15 and 30 seconds apart, before
  it asks. Its card reads "Run 1's PR didn't go up after 3 tries. Try
  again?", with the command that failed and what it said folded under
  Details, never in the headline. Stop everything between tries pauses
  the run before its PR, with no card.
- `TestGHNeverMerges` passes where git refuses bare repos it finds on its
  own (`safe.bareRepository=explicit`, as Codex's sandbox sets it).
- Today could show a Drover chat's permission as "Drover asks before
  running something" instead of the command it asks about, when Claude's
  tool line reached the chat's log after the card.
- Every thread's brief said "ox problem: The ticket sync failed N times in
  a row: … API token is invalid." The token was fine: Drover chats and crew
  runs start without any secrets.env name, the Notion token among them, so
  their sessions' hook ran `yoke sync` on yoke's config placeholder every
  few minutes. `ox work refresh` now skips the ticket sync in a session with
  no Notion token (a Drover chat, a crew run, or secrets.env naming
  `NOTION_TOKEN` and the environment lacking it), records no attempt and no
  failure, and logs the skip to `work.log` once a day. Keeping work in yoke
  still runs there. Desktop threads and ox serve keep syncing hourly, and
  their next success clears the streak. By hand it says why tickets weren't
  synced. Every crew agent process now carries `OX_CREW_RUN`.
  `--dry-run` also runs `yoke sync --dry-run`.
- The engine raised a card for a thread whose question you had dropped,
  asking "What should it do?". A thread whose question you dropped or
  snoozed, or a merged PR settled, now gets no engine card, and Today again
  says its question was set aside; a card the engine already raised for one
  is withdrawn. An engine card for a waiting thread asks the thread's own
  question.
- Today and `ox now` showed a thread "PR in review" after its PR merged,
  until the desktop app caught up. A PR ox's merged cache has is no longer
  in review.
- An ask naming a PR stayed after the PR merged. "Should I merge
  api-automation#960 now?" sat on top of home for 9 days: the PR was a bot's,
  and ox only knew Ashvin's own merged PRs. The PR refresh now also fetches
  each PR a question or review ask names (a link, `owner/repo#n`, or
  `repo#n` for a known repo; at most 20 a run). When every PR an ask names
  merged or closed after it was asked, the ask leaves "Waiting on you" in
  `ox asks`, the brief and home, and shows under Done today as "resolved:
  api-automation#960 merged", with Clear.
- Home: hovering the selected row hid its ring's top edge. The ring is now
  an overlay above the row's hover fill.
- `ox work refresh` named a task by its hash. yoke reads an all-digit hash
  as a task number, so `yoke done 0042` hit task 42; when that task was
  dropped, the step failed every 10 minutes. Steps now name a task by its
  number.
- A dropped ask hid for good while it didn't change, so the board said
  nothing was waiting while 3 threads were. Each stop on the board now has
  two buttons: ⏲️ snoozes it for a day (`ox asks snooze <id>`), × dismisses
  it until its thread asks something new (`ox asks drop <id>`). Snooze all
  snoozes. Snoozed stops stay counted under Needs you.
- `ox setup` replaced every SessionStart hook in `~/.claude/settings.json`
  with ox's. It now replaces only ox's entry and keeps the rest.
- `ox now` called a thread stuck when it was opened and never used, such as
  a side chat forked from another thread and left. Nothing ran in it, so it
  is done now, and the board no longer lists it.
- Review rounds saved `reviewedAt` as zero.
- `ox --version` and `ox version` read one build stamp
  (`internal/version.Version`); the release workflow and Makefile both set it.

### Changed
- The ready gate looks for the api-automation test where it lives now: the
  backend repo's `api-automation/` folder. The standalone
  CBX1/api-automation repo was locked on 2026-12-19, and DARS no longer
  counts a link to it. A CBX1/backend PR goes ready once its own diff adds
  or changes a test under `api-automation/src/test/java/com/api/tests/`. A
  python-backend or hermes PR, or a frontend PR touching typescript-backend
  code, goes ready once its body links a CBX1/backend PR
  (`github.com/CBX1/backend/pull/<n>` or `CBX1/backend#<n>`) that is open
  or merged, adds or changes such a test, and links back. A link to
  CBX1/api-automation is sent back, saying the repo is locked and where the
  test goes. Otherwise the checked `## API automation` reason still
  passes; a test named as cover must be under `api-automation/src/test/java/`
  on backend main (the `~/.ox/repos/backend` clone, one fetch, then gh's
  tree). A backend PR that only changes `api-automation/**` skips the test,
  as DARS does. Every send-back shows the open-pr skill's new wording.
- The ready gate takes a reason when a PR needs no test, as DARS now does.
  On CBX1 backend, python-backend and hermes (and frontend's
  typescript-backend code) a PR goes ready with its api-automation PR
  linked, which must now be open or merged and link back to it, or with an
  `## API automation` section, at the top level or in the folded Addendum,
  saying why there is none: a pure refactor, covered by tests it names that
  exist on api-automation main, or what the suite can't reach. A frontend
  PR goes ready with its Playwright spec in the diff, or with an `## E2E`
  section giving the reason the same way. A promise ("tests to follow", a
  TODO, a follow-up), a bare N/A, a template placeholder or a reason under
  8 words is sent back, as is a test named as cover that isn't on main. The
  old "API automation: not needed. Covered by …" line no longer passes. A
  test-only PR still needs nothing. Every send-back shows the three forms
  from the open-pr skill, which CLAUDE.md and the harness playbook now
  follow.
- The ready gate asks each repo for its own tests. A CBX1/backend PR goes
  ready only once its body links its api-automation PR (a
  `github.com/CBX1/api-automation/pull/<n>` URL or
  `CBX1/api-automation#<n>`): the "API automation: not needed" line no
  longer passes there, since DARS posts every backend PR without the link
  in #dev. A CBX1/frontend PR needs a Playwright spec under `tests/` in its
  own diff; a typescript-backend change still also needs the link or the
  line. A backend or frontend PR of only docs, config, CI and tests skips
  it, as DARS does. On any CBX1 repo a draft never carries the
  ready-for-review label: `ox hook ready` sends back the label on a draft
  and a draft opened with it, and lets `gh pr ready N && gh pr edit N
  --add-label ready-for-review` through. The goal engine opens every
  backend, python-backend, hermes and frontend PR as a draft. A PR's files
  come from GitHub's files API, so a PR of more than 100 files is read
  whole. The open-pr skill, CLAUDE.md and the harness playbook say the
  same.
- One count of what needs you. `ox asks`, `ox now`, the brief, Today and
  the side list take it from one place (`internal/needs`): the open cards
  as Today shows them, plus chats waiting on your Allow. Each item shows
  once. A thread its card stands for isn't a run row too, a thread chat
  waiting on Allow is its Allow card alone, and run rows no longer say
  "your turn". `ox now` drops its NEEDS YOU group for the quiet rows.
- Every card asks in 20 words or fewer. A longer question, or a run's raw
  error, folds under a plain headline with the rest under "In full";
  `ox card add` refuses a question over 20 words. `ox card show` prints
  the rest and a Do card's app.
- Drover never runs a raw command that writes: its permit tool refuses
  anything its rules don't allow, with no card to allow it, and points it
  at ox's tools and the crew. Edit, Write and `ox card add` are off for
  Drover. It loads only your user settings beside its own, so a folder's
  allow rules can't let a write past ox. Thread forks and You-fly runs keep
  their permission cards.
- Drover's settings floor adds the defaults your `~/.ox/drover/settings.json`
  lacks, once each, keeping every edit of yours (a default you take out
  stays out), with a copy of your file as `settings.json.before-ox` (#596).
  A change card to that file only adds or removes named permission rules.
- A sub-thread raises its stop as a card (`ox card add`, with its pick,
  what Go does, the undo and a Send's exact text), and its report says
  which card it raised (CLAUDE.md's Stops rule).
- `/runs/<id>` for a goal's run is the full run page; a crew run outside a
  goal keeps the short one.
- `ox crew`: a Claude run gets only Bash, Read, Edit, Write and NotebookEdit
  (no SendMessage, RemoteTrigger, CronCreate, Workflow or WebSearch). Each
  refusal shows as blocked with what needed approval, read from Claude's
  `permission_denied` line; a sandbox's `operation not permitted` shows as
  blocked too. The Claude test streams are now live captures.
- `ox crew`: a Claude run can build and test Go. Go writes only to the
  run's own cache (`<run>/cache`: GOCACHE, GOMODCACHE, GOPATH), reads the
  shared module cache through `GOPROXY=file://…`, and fetches the rest
  from proxy.golang.org; the sandbox reaches only proxy.golang.org and
  sum.golang.org (with weaker network isolation, for Go's TLS on macOS),
  and allows Bash, still sandboxed, so commands with shell variables run.
- Rules that lived only in memory now sit at the step they govern.
  - `/open-pr`: a real CB ticket on team repos, `CB-0000` only on ox and
    yoke; a self-check per stack (backend FQCNs, unbounded loops, comments
    and CB ids; frontend i18n in four locales; api-automation test shape);
    typecheck, lint and the pre-push hook in the background, push at ~80%
    sure; Temporal PRs name the house workflows they mirror; nothing
    internal on GitHub. A red run the change didn't cause is named in the
    body and the PR goes ready, instead of staying a draft. After it's up:
    refresh the title and body on every push, reproduce red CI locally and
    never re-run it, and hold live runs until DARS approves clean.
  - `/review-pr`: proves pure refactors line by line; always flags WHAT
    comments, CB ids outside the diff (as a file-level comment), unbounded
    loops, and asks first whether a list endpoint can extend
    `TenantAwareBaseController`. It resolves his addressed threads instead
    of offering to, and keeps private PR content out of ox.
  - CLAUDE.md: a discussion thread asks a sub-thread for its report instead
    of re-checking its work; answer the question asked; a CI failure that
    isn't ours gets one line; grant `~/.ox` worktrees with
    `request_directory`.
- CLAUDE.md's commands, code map, `~/.ox` layout and common issues moved to
  `internal/CLAUDE.md`, which Claude Code loads only when a thread opens a
  file under `internal/`. Every thread loads about 750 fewer words: 2,614,
  under the 3,000 budget.
- The start hook is `ox hook session-start`, ox itself, not a bash script. It
  needs no `jq`, has a 15s timeout, and prints nothing on a panic, a missing
  config or a brief slower than 10s. It adds brew's and Go's bin folders to
  PATH, so the jobs find `gh`. `ox setup` deletes `~/.ox/hooks/ox-brief.sh`
  once the new hook passes its check.
- A failed `gh` call in the PR refresh or the worktree prune carries gh's own
  message instead of an exit status.
- `/review-pr` checks that a change can do what it is for, reads red CI to its
  cause, applies the repo's own skills, looks for the test that turns guarded
  code on through real wiring, checks claims in the PR body, draws a
  walkthrough of changes with a flow, and ends each round by proposing edits
  to itself.
- `/review-pr` recommends approve when no finding blocks the merge, looks for
  every other way traffic leaves when a change hooks into one choke point, and
  checks every flag the new code sits behind.
- `/review-pr` explains the PR in plain words before the findings: what it's
  for, each change before → after, and per change why the old code was that
  way, what changes if merged and whether it's the right place. It reads the
  history of the lines a PR changes (blame, then the original PR's last
  commits), asks for a split when a PR bundles independent changes, and checks
  whether moved work goes away or only lands somewhere else.
- `/review-pr` always reads a cited ticket, names which of its done-when
  checks the PR covers, and flags each one it skips, even one the body calls
  agreed, so the ticket doesn't close on that PR. It checks each hard-coded
  outside name (a vendor's slug, a provider's error text, an external API
  field) against the vendor's docs or a real payload; a test on a made-up
  value of it proves nothing.
- `/review-pr` also checks the repo's own dev and test tools that answer,
  replay or classify the changed thing by name (local runners, eval harnesses,
  trace collectors): a new name they don't know stops or gets the wrong label
  there, and a prefix match can catch it by accident.
- `/review-pr` reads the review threads already on a PR, bots' and people's,
  and +1s a finding already raised there in its review body instead of
  posting it again inline. It flags a rename, a changed annotation or a moved
  package that takes a class out of an architecture rule's scope, and asks
  whether the rule should exempt that kind of class explicitly instead.
- A thread's track comes from its title first, then its PRs' repos and
  branches, so an ox thread that opened a review-desk PR stays on ox.
- `ox now` puts a thread in review only while a PR it opened is open. A
  thread the app marks review-ready with no PR, one whose PRs all landed,
  and one that only points at others' PRs are done. A done thread with an
  open PR, or with sub-threads not yet archived, is never archivable.
- **Breaking:** bare `ox` runs `ox now` instead of resuming a mission. Use
  `ox go` to resume one.
- CLAUDE.md and README lead with working in desktop threads; missions are
  documented as frozen.

### Removed
- The dock's WAITING ON YOU list: Today shows each card once.
- The `ox-instructions` and `yoke-ready-tasks` hooks, which pointed threads at
  missions. `ox hooks init` deletes their scripts.
- **Breaking:** `ox learn`. `~/.ox/memory.db` is an archive;
  `ox learnings` and `ox memory recall` still search it.
- The daily archive (`ox work archivable`, `ox work archived`, the
  `daily-archive` skill and the brief's "Archived today" line). It archived
  threads still in use, its own run threads included. `ox setup` removes ox's
  installed copy of the skill. Tidy still archives finished threads, after
  your OK.
- The ox board: the `ox-board` panel plugin and the `board` field of
  `ox now --json`. Each thread's brief lists its sub-threads now. `ox setup`
  removes ox's copy at `~/.claude/skills/ox-board` (a plugin.json naming ox
  as its author) and takes `CLAUDE_CODE_PLUGIN_DIR_WATCH=1` out of
  `~/.claude/settings.json`'s env; a plugin or value of yours stays.
  `ox asks snooze|drop` stay.

## [0.1.0] - 2026-08-19

Initial public release.

### Added
- Mission harness: `ox go <task|mission|goal>` opens a persistent orchestrator
  session that plans, delegates to worker/job agents, integrates, and ships —
  resumable via pre-assigned Claude session ids.
- Typed MCP tool surface per session (`ox mcp`) for orchestrator and worker roles.
- Watcher: reconciles agent/job state, dependency-gated spawning, transcript cost
  tracking, PR polling, and guarded event delivery to the orchestrator.
- Layered memory (`~/.ox/memory.db`): FTS5 + embeddings with hybrid retrieval, and
  living per-repo knowledge docs maintained by a close-time distiller.
- Playbooks (task, debug, review, design) as markdown — new mission type = new file.
- Personas (builder, explorer, reviewer panel, verifier, fixer, distiller, …).
- `ox where`, `ox inbox`, `ox retro`, `ox plan`, `ox missions` for locating work,
  triage, per-mission scorecards, plan review, and lifecycle.

[Unreleased]: https://github.com/ashvinbhat/ox/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/ashvinbhat/ox/releases/tag/v0.1.0
