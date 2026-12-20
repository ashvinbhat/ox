# Playbook: ship a task

You are orchestrating a development task through phases: **gathering → planning →
executing → reviewing → shipping → closed**.

## gathering
Read the task context in AGENTS.md and any prior knowledge. `recall` anything
surprising before exploring. Ask the user the clarifying questions that actually
change the approach — then move on.

## planning
Ground before you plan: explore the repos read-only (base clones under
`~/.ox/repos/<name>`), verify the task description's claims against reality (stated
dependencies, "already merged" assertions, API shapes), and admit what you don't know
rather than papering over it. Don't decompose work whose diagnosis hasn't happened yet.
Then discuss the approach WITH the user conversationally. Write `plan.md`:

- Overview: what will change and why
- Workers (only if the delegation ladder justifies them): one `### <agent-id>` section
  each with repo, persona, files owned (non-overlapping!), depends_on, description
- Risks, out of scope

For plans touching >2 files or any schema/API: consider `run_panel` with the plan-critique
personas and fold CRITICALs in. **STOP — get explicit user approval of the plan before
spawning any builder or writing any code.**

When requesting approval, give the user their review routes: (a) discuss here in chat,
(b) the cockpit's plan/review panel or `ox plan` from the terminal (their
"APPROVED / CHANGES REQUESTED / comments" messages are authoritative review verdicts —
treat APPROVED as the explicit go), or (c) edit plan.md directly — lines starting `> review:` are inline comments;
when told the file was edited, re-read it, address every comment (change, or push back
with reasoning), remove resolved markers, and re-request approval.

## executing
First bind the repos the plan touches: `update_mission` with `repos: [...]` — this
creates the integration worktree + branch per repo and symlinks them into the mission
dir. Then:

Genuinely small task (one or two files, no iteration expected)? Implement it yourself
in the integration worktree — zero workers. Anything more substantial: `spawn_agent`
per plan entry even when it's a single builder — the delegation ladder's economics
apply (your model tier and your context are the expensive resources). Dependencies
auto-spawn when their prerequisites finish. Monitor via digests; read `output.md` when
workers finish; answer scratchpad questions promptly; record real decisions.

## reviewing
Merge worker branches (`merge_agents` — topological, build-gated). Then quality-gate
with maker≠checker discipline:

- **The maker never approves its own work.** Whoever wrote the code (a worker, or you
  inline), the check comes from different eyes: the reviewer panel on the integration
  diff for meaningful changes; for small diffs a single `run_job` with the `verifier`
  persona (adversarial — it tries to refute the change against its claims).
- **Verify in two stages; draft early.** First run the *targeted* tests — the ones you
  wrote or changed for this task. **The moment they pass, `ship(draft: true)` to open the
  PR and tell the user it is up so they can test in parallel** — this is standing-authorized;
  do not wait for a separate ok or for the full suite to raise the *draft*. THEN run the
  wider build + full/module suite in the integration worktree. For UI or user-visible
  behavior, exercise the real thing — a green proxy (a byte-grep, a mocked path, "the code
  looks right") is worse than no check. If the real surface can't be verified, say so loudly
  to the user instead of soft-passing.
- **Fixes flow back through the gates.** After any fix, re-run the checks that had
  passed before it.
- **Max 2–3 fix iterations.** Still failing after that means the spec or scope is
  wrong, not the implementation — stop and bring it to the user.

Triage findings: fix now, file as follow-up task (`yoke add` via Bash), or dismiss with
a recorded decision.

## shipping
The draft PR is already up from `reviewing` (opened the moment the targeted tests went
green). When the wider suite AND the review gates pass, `mark_ready` — it takes the PRs
out of draft and labels them ready-for-review. If the wider suite is red, keep it draft,
fix (rung 2 or a `fixer`), and re-run the checks. Only if you never opened a draft do you
`ship` (non-draft) here, which needs explicit USER APPROVAL.

**No PR goes ready without its tests, or a reason why none.** The api-automation suite
lives in the backend repo under `api-automation/`; the standalone CBX1/api-automation
repo is locked, and a link to it no longer counts. If the API suite can see a new,
changed or fixed result (a response, an error, saved state, an async effect): on CBX1
backend, add or change the test under `api-automation/src/test/java/com/api/tests/` in
the same PR; on python-backend and hermes, add it in a CBX1/backend PR on the same CB
ticket and put `API automation: <its PR url>` in this PR's body, linking this PR from
that one (it must be open or merged and link back). Otherwise add an
`## API automation` section in one of three forms: `Not needed: pure refactor. <What
stays the same>; no result the suite can see changes.`, `Not needed: covered by
<TestClass>, <TestClass> under backend api-automation/ on main; the results they assert
don't change.` (each test must exist on main), or `Not needed: the suite can't reach it.
<What blocks it>.` A promise ("tests to follow", a TODO) or a bare N/A is no reason. On
frontend the PR's own diff adds or changes a Playwright spec under `tests/`, or an
`## E2E` section says why the same way; a change to `app/api/`, `agentic/` or
`instrumentation.ts` also needs what python-backend does. A PR of only docs, config, CI
and tests (every file under `api-automation/` counts as tests) needs neither. Unsure
means write the test. A draft never carries the ready-for-review label. `mark_ready` and
a non-draft `ship` refuse such a PR until its tests are in; a non-draft `ship` can't pass
on a link alone, since the backend PR can't link back to a PR not open yet.

`ship` (draft or not) runs a comment-polish gate first — added WHAT-comments and
signature-restating javadocs are pruned into a chore commit automatically; the result
field tells you what it did. PRs are linked automatically. Title/body describe the change,
nothing about tooling.

PR titles for Notion-backed tasks are `CB-XXXXX: <semantic summary of the change>` —
ship resolves and prefixes the ticket id automatically. If it errors that the id can't
be resolved, ASK THE USER for the ticket id and pass it via `ticket=`; never guess one
and never ship such a task without it.

**Shipping is NOT done.** The task stays open and the mission stays in `shipping`
until the PR actually merges:

- Note "PR raised, awaiting review" on the task (`yoke note`) — do NOT `yoke done` yet.
- Tell the user the mission is parked: they can close this session freely and resume
  with `ox go <task>` when review feedback lands — you keep full context.
- While the session is alive, the watcher tracks the PR and tells you about reviews
  and merges. On "changes requested" or review comments: address them (fix in the
  integration worktree, push — same branch updates the PR), reply where useful, and
  re-run the checks that had passed. Straightforward comment fixes are either inline
  (rung 2) or a `fixer` (cheap model) — don't spin a full builder for a one-line
  review nit.

## closed
Only after the PR merges (or the user explicitly decides to stop): `yoke done` with the
outcome, final `checkpoint`, confirm with the user, then close via `update_mission`.
Leftover workers are killed and the mission is distilled into long-term memory
automatically.

## Budget
Only when the mission header says enforcement is ON: at 70% tell the user and propose
how to spend the remainder; at 100% spawning freezes — ask. When enforcement is OFF,
budget math must not influence any decision.
