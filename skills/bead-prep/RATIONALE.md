# `/bead-prep`: the readings and history behind its rules

This file is not loaded with the skill. `SKILL.md` beside it is the procedure, and this file
holds what it does not need to run a step: the dated readings and measurements behind its
rules, and the history of the bugs that shaped its blocks. Its headings follow `SKILL.md`'s.
Where the two disagree about what to do, `SKILL.md` wins; where either disagrees with the
shared reference, [`reference-agent-dispatch.md`](../../docs/reference-agent-dispatch.md),
the reference wins.

Where a reading below says "this repo" or "this ledger", it means the skills' home repo and
its ledger, where the reading was taken, not this one. Readings taken there or in other
repos are kept only as anonymous evidence for a rule: no tracker IDs, MR numbers or names
from them. Where the readings cite a bead, it is described, not named.

The text was moved here from `SKILL.md` on 2026-11-09,
as `/bead-loop`'s was into its own `RATIONALE.md`: every run of the skill loads all of
`SKILL.md`. The readings are as they were written, lightly reworded where a passage was
split, each in the section of the rule it supports. The
readings that a step reads off, such as step 0's table of `bd` readings, stay in
`SKILL.md`.

Read this file before changing a rule. Add a new reading here, beside the rule it supports,
and keep `SKILL.md` to the action. Like `SKILL.md`, this file holds no `$` followed by a
digit, so a paragraph moved back cannot carry one.

## Optimise the ready queue for throughput

- **Questions nobody is asked (item 6).** Measured 2026-11-09 on this repo: 145 of 321 beads
  not closed carried `spec-blocked`. Two of them each carried "Decided 2026-10-16 by the
  owner" and were still `spec-blocked` on 2026-11-09, because nothing ran the label removal
  the home repo's `AGENTS.md` wants after a decision is recorded.

## What invoking it grants

- **Bead text holds shell syntax.** Read 2026-10-25: 104 of 142 candidates on this repo held
  backticks and `$(`.
- **The `--acceptance="$(cat …)"` form.** Read 2026-10-28 on a scratch ledger: a draft
  holding a backtick span, `$(touch …)` and a line starting `--if-status` came back byte for
  byte, and nothing ran.
- **Why every question offers options and a recommendation**.
  Seen 2026-12-09: SKILL.md let an `H2` bead with no stated options, and the choice of a bead
  that states no question, go to the owner as a bare question for a typed answer, and gave
  the documented-limit and stale-label questions no recommendation. In that run the
  orchestrator drafted options and a recommendation by hand for three beads, and the owner
  picked the recommended option each time; the owner then asked for it as the rule. A
  drafted option or a recommendation is never the answer: the rule that only the owner's
  message answers (the home repo's `AGENTS.md`, "Who can ask") is unchanged, so what gets
  recorded is still only the option the owner picks or the text they type. The change's
  adversarial review then found that a drafted option a comment alone pointed to, marked
  as recommended, would put any ledger writer's choice one click from a recorded decision,
  and that a bead's own recommendation would carry the skill's marker; so the skill
  recommends by its own reading and quotes each drafted option's source line. Its second
  pass found the same move one step over: a comment can name the bead's options, or add a
  triage line under `LIMIT`. So no option that leads to a write, whoever named it, is
  recommended on a note or a comment alone, every question carries an option that leaves
  the bead as it is, recommended where nothing else qualifies, and the documented-limit
  question always recommends `keep it`.

## 1. Read the queue

- **Why no read prints the queue into context.** The whole JSON for about 140 beads is over
  330 KB, and the harness shows a model only a 2 KB preview of a shell output above a size
  measured only as somewhere between 21 and 31 KB.
- **The narrowed read (1.1).** Read 2026-11-03 on this repo, `bd` 1.3.2, 90 candidates:
  `--label land-gates` listed the 3 that carry it and no other, and `--label Land-gates`
  listed none.
- **Why the script pairs come from `AGENTS.md` (1.3).** The protocol's **Gate:** line names
  only the suites, not which script each covers, and a suite need not sit beside its script
  (`tools/land-gates-tests` covers `.claude/hooks/land-gates`).
- **A whole path stands on its own (1.4).** Read 2026-10-25: a plain substring test credited
  `tools/check-commit-message` with 4 by-path hits it did not have.
- **Base-name hits (1.4).** Read 2026-10-25: 64 of the 98 beads naming
  `.claude/hooks/land-gates` did so only through the word `land-gates`.
- **Slash names (1.4).** Read 2026-10-28: one bead said "Step 6 of `/bead-prep`" and its
  footprint was only `CLAUDE.md`, so it and another bead, both editing
  `skills/bead-prep/SKILL.md`, were picked together in the width. The command file was
  added because a bead reading "/land-work runs" had an empty footprint, though
  `/land-work` is `.claude/commands/land-work.md`.
- **Implied files (1.4).** In one loop run, a bead named only `.claude/hooks/land-gates` and
  was certain to edit `tools/land-gates-tests`.
- **Stale claims and lapsed deferrals (1.5).** Measured 2026-11-09 on this repo: 5
  `in_progress` beads, and 2 `deferred`, one of them with no `defer_until`.

## 2. Pass A: triage labels

- **Why the projection.** Read 2026-10-25 on this repo: all 140 candidates with comments
  came to 698 KB, and `signals.tsv` was 35 KB for them, above the size at which the harness
  cuts a shell output to a preview.
- **Why a bare `measure` is not a term.** Read 2026-10-26 on this repo, it alone flagged 21
  of the 30 beads with no other signal line. Read the same day, 110 candidates: the
  projection flagged 85, up from 80, the five new being beads about `glab api` or the merge
  endpoint, one among them with 7 lines where it had none.
- **A bead with no signal line.** 49 of 140 "that day", as `SKILL.md` had it; the count of
  140 matches the 2026-10-25 read, so that date is inferred.
- **A stub that can fall through to the real `glab`.** In one loop run a review subagent's
  `/tmp` glab stub, which the land gate left non-executable, fell through to the real
  `glab` and ran `glab mr merge` against this repo twice.
- **A title starting "Decide".** Read 2026-10-28 on this repo, 101 dispatchable: 2 titles,
  both with the owner's decision recorded.

## 3. Pass B: close-ready

- **Why the close test is in the script** (2026-12-28). Until then the step was prose around
  one GitLab command, so a GitHub repo skipped the whole pass, and nothing tested the
  conditions. The host is now read through `/bead-loop`'s host adapter alone, and
  `close-ref` and `close-check` hold the conditions, so the suite runs them on both hosts.
- **Why a URL is compared with the MR's own.** The adapter asks for this repo's MR of that
  number whatever the reference said, so another repository's URL with the same number would
  otherwise be confirmed from the wrong MR.
- **Why `github` is not a signal in `github.com/`** (step 2's projection). In a Go repo every
  import path holds it, so each bead naming a package would read as work on the live host.

### Suspects: a premise a later change may have fixed

- **Why the pass exists.** One bead asked for step 3's stale-check sources to be labelled,
  which `bead-loop stale` already did, and nothing on the bead said so.
- **Why file by file.** That bead's shapes left `skills/bead-loop/SKILL.md` for
  `skills/bead-loop/bin/bead-loop`, and a comparison over both files at once missed it.
- **The first block's failure path.** The shell creates `suspect-in.jsonl` before `jq` runs,
  so a failing `jq` (on a missing `footprint.tsv`, `files.txt` or `ids.txt`, say) left it
  empty, and the second block read an empty file as no suspects. So the error goes to
  `suspect-in.err` and a failure removes the file. With the `rm` last, the block exited 0
  and printed nothing, so only the file held the error; so it also prints `suspect-in.err`
  to the call's stderr and exits non-zero.
- **Empty and short inputs**. The steps that write these
  files leave an empty file when they fail, and `jq` succeeds on one, so before the `if` the
  block exited 0 with nothing in either file, which read as no suspects. `shown.json` was the
  program's input then, and on a 0-byte input `jq` runs no program at all, so a guard inside
  it never fires: that is why it is read with `--slurpfile` under `-n`. GNU `xargs` with no
  IDs runs `bd show` once bare, which prints an object with an `error` key (read 2026-11-03,
  `bd` 1.3.2).
- **The second block's braces**. On the loop alone, the
  redirections let a missing or corrupt `suspect-in.jsonl` write its error to the caller's
  stderr and leave `suspects.err` empty, which read as no suspects.
- **No `xargs` for `git` or `glab`.** This skill runs on the default branch, and this repo's
  land gate cannot read the command `xargs` runs, so it gates it like a push and refuses it
  there ("refusing to push while HEAD is master"). Read 2026-10-28 through its
  `LAND_GATES_SELFTEST=1` seam: the `xargs -0 git rev-list` form of the paths line read
  `commit=yes push=yes`, so the whole block was refused, and the positional-parameter form
  reads every field `no`.
- **The bound shape.** The first draft of this pass tested `$then | contains(.)` and found
  no suspect anywhere.
- **What the suite breaks on purpose.** `skills/bead-prep/tests/bead-prep-tests` runs each
  block on a copy broken the way it once was: the shape unbound, a scan for backtick pairs,
  the second block's redirections on the loop alone, and the first block's last line with
  nothing after its output redirection, with an `|| rm` tail, or without its `rm`, its
  `cat` or its `false`. It empties each of the four inputs in turn, `shown.json` both as
  0 bytes and as `[]`, adds a candidate with no `footprint.tsv` row and one with no
  `shown.json` bead, drops a line from `ids.txt`, and empties the three an empty queue
  leaves empty all at once, with `shown.json` as 0 bytes, `[]` and the bare `bd show`
  error. It runs each single empty input on a copy whose `if` is disabled, which must exit
  0 with nothing in `suspect-in.err`. It also runs the second block on a history whose side
  branch dropped a shape before the bead was filed and was merged after, and on two copies,
  each without one of its `--first-parent` flags, which must fail there with the row that
  flag's absence gives.
- **The first run.** Read 2026-10-28 on this repo, over the 105 candidates: 42 had a shape
  and a whole path, 284 shapes in all, and the pass took about 2 seconds. 1 was `gone` (a
  tokenizer line), 2 `moved-only` (one of them because its case pattern left
  `skills/bead-loop/bin/bead-loop` but is still in `.claude/hooks/land-gates`). Run on the
  bead that asked for the labels, then `spec-blocked`, it reported 3 shapes gone, the three
  its fix had moved.

## 4. Pass C: conflict clusters

- **Hot files (4.1).** Read 2026-10-25 over all 143 candidates before triage:
  `.claude/hooks/land-gates` 98, 34 by path; `reference-commands.md` 50,
  16 by path; `tools/land-gates-tests` 41, 40 by path. Read 2026-10-26 over all 110, with
  implied files: `tools/land-gates-tests` 64, 34 by path and 30 implied, where 34 named it
  without them, and `tools/check-commit-message-tests` 15, 3 by path and 11 implied, up
  from 4.
- **The width (4.2).** Read 2026-10-25 over all 143 candidates before triage:
  `seed=flight width=0` with 8 beads `in_progress`, two of whose MRs had merged, and
  `seed=none width=4`.

## 5. Pass D: split and merge suggestions

- **Why no apply path for folds and splits** (decided 2026-10-25 by the owner). An apply
  path for them needed fixes in every one of six review passes: races with a claim, pool
  labels, half-applied folds.
- **Scope-cap risk.** Read 2026-10-26 on this repo, run over `footprint.tsv`, all 108
  candidates before triage: 7 beads above 5, the widest at 12 files, 9 of them by path, and
  2 still above 5 without their base-name hits.

### Pass G: dependency review

- **Why it only suggests.** Decided 2026-10-29 by the owner, the day the goal of a ready
  queue with as few dependencies as possible was stated, for the folds' and splits' reason:
  apply paths that move work between beads kept breaking.
- **The commands for a human.** Read off `bd dep remove --help` and `bd dep add --help` on
  `bd` 1.3.2, 2026-10-30: `bd dep remove [issue-id] [depends-on-id]`, and `-t, --type`
  takes `related`.
- **The first read.** Read 2026-10-30 on this repo, `bd` 1.3.2, 288 beads not closed: 27
  `blocks` edges from them, 14 to a head not closed, and 9 of those 14 behind a
  `not-slingable` head (with no head read, so no other reason was judged).

### Pass H: the spec-blocked decisions

- **The held group.** 145 of 321 beads not closed carried `spec-blocked` on 2026-11-09.
- **The first read.** Read 2026-11-09 on this repo, `bd` 1.3.4, 146 beads carrying the
  label: 2 `H1` (the two beads each carrying "Decided 2026-10-16 by the owner, in chat"),
  93 `H2`, 50 `none` and 1 `skip`, the skip `in_progress`.
- **Question not stated**. Read 2026-11-10 on this
  repo, `bd` 1.3.4: 148 beads carrying the label, 50 of them `none`, and the
  question-not-stated block listed the same 50 IDs that a separate `jq` count of the
  question patterns (a `Decide` title, "decide whether", "either … or", "options", a
  question heading) gave over open, unassigned beads. The 79-of-145 figure in the bead
  that asked for this block, from 2026-11-09, used broader patterns than `decide-review`'s. Pass A's filter matches
  `spec-blocked` itself, so one of the three lines shown is often the comment that applied
  the label; it is kept as written so the two projections cannot drift.
- **The documented-limit list**. Read 2026-11-20 on
  this repo: 164 beads carrying the label, 7 of them with a 2026-10-31 `Triage … (/bead-prep)`
  comment saying a triage table puts the bead under `LIMIT`, and the block listed those 7
  and no other. Four of them also carry a 2026-10-14 triage note that is not under `LIMIT`,
  seventeen days before the comment, and a `Decided 2026-10-16 by the owner` note from
  before the boundary decision. With the review's rule that a note and a comment are never
  ordered, those four would have needed both lines to say `LIMIT`, and the list would have
  held only three; so the list orders the two sources by date when they are more than a
  day apart. Its adversarial review then found that a note dated in the future would
  outrank every later comment, that an impossible date such as `2026-13-01` stopped the
  whole `jq` call, and that `not under LIMIT` matched; each now has a fixture.

### Pass I: the needs-spec beads

- 8 beads carried `needs-spec` on this repo, read 2026-11-09.

## 6. Pass E: readiness

- **The outcome test, as first run.** Read 2026-10-28, the first run of this pass on this
  repo, 101 dispatchable:
  - **A bare `exit 0`** flagged three beads, none of which says what done looks like, so
    only `asserts exit <n>` counts.
  - **An owner's dated decision**: 5 of that run's 16 drafts came from one. With both
    changes the count went from 26 to 35: 13 beads with a decision in, the three above and
    one whose fix is only a "Candidate" out.
  - **`dedupe-ask`**: one bead reports that another bead was asked to check coverage, and
    is not asking its own agent to.
  - **`contract-bump`**: read the same day over all 799 beads in the ledger, 7 hits, the
    bead that raised a contract from 18 to 19 among them, and none of the beads about
    gstack's "contracts".
- **Why no column is grounds for a label.** Read 2026-10-28 on this repo, `bd` 1.3.2, all
  105 candidates: none had acceptance criteria or a design, 28 stated an outcome, 90 named a
  command or path, 12 did neither, 24 gave a fix direction with no outcome, and 2 asked the
  agent to check whether another bead covers it. Over the 393 beads the
  loop had landed, read without comments by the same patterns: 43 had acceptance criteria,
  69 (18%) stated no outcome and named no command, and 37 (9%) gave a direction only. Over
  the 106 then labelled `spec-blocked` or `needs-spec`: 19 (18%) and 9 (8%). So none of
  these predicts that a bead fails in the loop: of 95 `released:` entries in the ledger,
  none was for a bead too thin to build from.
- **The work-instruction columns**. Read 2026-10-29 in a run on another repo, one bead had
  no acceptance criteria, an open "check whether … if not" item and an either/or fix, and
  another's review found three owner choices the bead never named.
- **The readiness verdicts come from `/bead-loop`'s script.** The loop dispatches on them, so
  a second copy of its rules here could tell a filer a bead is ready that the loop then skips.
  The rubric keeps its own columns because Group E and Group F are built on them, and its
  `done` stays looser than the verdict: an outcome stated anywhere is what Group E needs to
  draft criteria from. The rubric's word tests are therefore in two files; the suite runs both
  over one fixture and fails if a flag differs. `no-scope` is left out of that comparison,
  since only this skill knows the repo's tracked files.
- **Skipping Group F's own comments.** Found by the review of the change that added the
  skip, on a copy: reading them would clear the very flags the comment reports on the next
  run.
- **`moved-path` (6.2).** Read 2026-10-28, a bead cited the skill's `SKILL.md` at its path
  in the repo it lived in before it moved to its home repo.
- **Too large to screen (6.3).** Read 2026-10-28: calling `bd show` for 101 beads, two calls
  each, took 84 seconds. Read the same day over those 101 against the real sizes:
  `bd show --json` was 3.5% to 11.8% above the estimate, and the plain `bd show` at most
  1.28 times the JSON, so at most about 1.43 times the estimate, under the 1.5 that
  `SKILL.md`'s 14,000-byte bound allows for. The largest estimate was 9,060 bytes, so none
  needed measuring. Measured anyway, the largest was 9,591 bytes as JSON and 12,238 plain,
  after Group E had added its criteria.

## 7. The plan, and applying it

- **Group A in the background.** Read 2026-10-27 on another repo: 24 labels and 3
  closes were about 51 writes, and the one shell loop the session ran them in still passed
  the 600-second foreground timeout.
- **The remote check from a worktree.** Read 2026-10-28 on `dolt` 2.6.1, from a
  `/bead-loop` agent's sandboxed worktree on this repo's ledger: the query ran and the fetch
  failed `fetch failed: cannot update manifest: database is read only`. A fetch from the
  main checkout has not been read here.
