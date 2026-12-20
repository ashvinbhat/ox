---
name: open-pr
description: Open a PR for the change in this thread. Format, start the targeted tests in the background, open the PR as a draft while they run, and mark it ready for review on its own once they pass locally and its api-automation or e2e test is in, or its body says why none is needed. Use when Ashvin says "open the PR", "raise a PR", "put it up", "ship it", or a change built in this thread is ready to go out.
metadata:
  owner: ox
---

# Open a PR

Ashvin wants the PR up early so he can start reading, and out of draft only
once the tests this change wrote or touched pass locally and its
api-automation test is in (backend `api-automation/`), its e2e spec is in the diff, or its body
says why none is needed. On CBX1 repos CI
runs off the `ready-for-review` label and skips drafts, so it starts when the
PR goes ready and gets the label.

## 1. Title

`CB-XXXXX: <what changes, in plain words>`. Take the ticket id from the thread
or ask him. Never guess a number.

- Team repos (backend, frontend, python-backend, …) always take a real CB
  ticket: their CI checks it in Notion.
- `CB-0000` only on ox and yoke PRs. ox PRs (ashvinbhat/ox) also get an entry
  under `[Unreleased]` in CHANGELOG.md.

## 2. Check, format, then start the tests

Check the diff against his rules for the stack:

- **Backend:** no inline FQCNs; no `while (true)`, `for (;;)` or
  deadline-only loops (bound each by a count from the data); no new comments
  and no CB ids in code.
- **Frontend:** `npx i18n-check -s en --locales messages/` passes, so every
  key is in en, es, fr and de.
- **api-automation (backend `api-automation/`):** Given/When/Then the repo's way, at most 2 test methods,
  exact assertions with a control where a check could pass vacuously.

Format, the repo's way: backend
`./mvnw spotless:apply -pl <touched modules>`, ox `gofmt`. Never reformat
files the change didn't touch.

Then start the targeted tests in the background (`run_in_background`), log
to a file in the scratchpad: the classes this change added or changed, and
the ones that construct what it changed. Backend:

```bash
./mvnw -pl <module> -am -Dsurefire.failIfNoSpecifiedTests=false \
  -Dtest='<ClassA>,<ClassB>' test > "$LOG" 2>&1
```

Typecheck, lint and the pre-push hook run in the background with the tests.
Push once you're ~80% sure; don't hold the push or the turn on any of them.

One build per checkout: no formatter or second build while it compiles.

## 3. Open the draft while they run

- Stage by path, check `git diff --cached --name-status`, commit, push.
- `gh pr create --draft --base main --title … --body-file …`, with no
  labels. `ready-for-review` goes on only when the PR goes ready.
- Body: the problem first, then what changes, what's not covered, and
  testing ("local run in progress", the api-automation test class, or the
  backend PR that adds it). A new or changed Temporal workflow
  names the 2–3 house workflows it mirrors.
- Nothing internal on GitHub: no yoke or ox ids, task numbers, thread
  references or AI-authorship trailers in commits, the title, the body or
  comments.
- Bind it to the thread: `get_status`, then `bind_pr` if it isn't bound.

## Before ready: the tests, or why none

No PR goes ready until its tests are in, or its body says why none are
needed. DARS reviews a PR when it gets the `ready-for-review` label and on
every push after that, so a draft never carries the label. Where a test
belongs: the [Automated test guide](https://app.notion.com/p/cbx1/Automated-test-guide-3dfb8ace64ab811e94dbe18cf4e3f0c6).
It asks one question: where does the truth live? Anything outside one
service (a real token, another service, an async job, deployed config)
needs api-automation.

**Backend, python-backend, hermes and the frontend's typescript-backend
routes: api-automation.** The suite lives in the backend repo, under
`api-automation/`. The standalone CBX1/api-automation repo has been locked
since 2026-12-19, and a link to it no longer counts.

1. Compare the whole diff with the base. Can the API suite see a new,
   changed or fixed result: a response, an error, saved state, an async
   effect? Then the test goes in:
   - **CBX1/backend:** add or change it under
     `api-automation/src/test/java/com/api/tests/` in the same PR. It's one
     PR, not a companion.
   - **python-backend, hermes, frontend typescript-backend routes:** add it
     in a CBX1/backend PR on the same ticket, and link the two PRs both ways
     (`API automation: https://github.com/CBX1/backend/pull/<n>`). That PR
     says it merges after the change reaches QA. This thread opens and owns
     it, the one exception to one PR per sub-thread.

   No explanation excuses such a change. DARS calls it Blocking ("No
   api-automation test") and posts the author's name in #dev.
2. Otherwise add an `## API automation` section saying why there is no
   test, in one of three forms:
   - `Not needed: pure refactor. <What stays the same>; no result the
     suite can see changes.`
   - `Not needed: covered by <TestClass>, <TestClass> under backend
     api-automation/ on main; the results they assert don't change.`
   - `Not needed: the suite can't reach it. <What blocks it>.`
3. Skip both when every changed file is tests, docs, config or CI. That
   includes a backend PR that only changes `api-automation/**`, or only
   adds tests.

"Tests to follow", a TODO or a branch name is no reason. DARS and the hook
both refuse it.

Write the test in the house shape step 2 gives (`api-automation/AGENTS.md`
and `docs/custom-bdd-guidelines.md`). Check that it compiles:
`./mvnw -f api-automation/pom.xml test-compile`.

**CBX1/frontend: e2e.** The PR's own diff adds or changes its Playwright
spec under `tests/`. Otherwise an `## E2E` section says why, in the same
three forms: a refactor with no visible change, covered by
`tests/<name>.spec.ts` on main and unchanged, or what stops e2e reaching
it. The same skip applies.

`ox hook ready` checks all this before `gh pr ready` and the label:
- a backend diff must touch `api-automation/src/test/java/com/api/tests/`
- elsewhere, the link must point at an open or merged backend PR that does,
  and links back
- every test named as cover must exist on main

## 4. When the tests finish

Read the log (`Tests run:`, `BUILD SUCCESS`), not the exit code alone.

- **Green:** update the body's testing section with the classes and counts.
  If "Before ready" isn't met yet, it stays a draft until it is. Then `gh pr ready <number>` and, on CBX1 repos,
  `gh pr edit <number> --add-label ready-for-review` (CI and Auto-fix key off
  it). Tell him in one line.
- **Red from this change:** fix, push, run again. It stays a draft until a
  run is green.
- **Red from something else** (it fails before the changed code runs, or in
  code the change didn't touch): name the failure in the body's testing
  section and go ready as on green, once "Before ready" is met.

## 5. After it's up

- After every push, refresh the title and body so they describe the branch
  as it is now, including what was reverted and what's left for follow-ups.
- CI red from this change: reproduce it locally and fix it. Never trigger or
  re-run CI.
- A live run, or screenshots on the PR, waits until DARS has approved with no
  open comments and the code is final.

## Rules

- Never mark ready on a partial run, a skipped run or an assumption.
- Never mark ready until "Before ready" is met: the test linked, or the
  section saying why none is needed.
- Never label a draft.
- The wider suite (whole module, full reactor) is his to start: name it in
  the report, don't run it or ask about it.
- One logical change per PR. Merging is his.
