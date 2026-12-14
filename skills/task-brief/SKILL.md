---
name: task-brief
description: Turn a vague coding request into an agent-ready brief (goal, scope fences, reference code, verification, commit rules), then run explore → plan → implement → verify. Use at the start of any non-trivial coding task, or when the user says "brief this", "scope this" or "plan this out".
---

# Task brief

Turns a request into a brief an agent can execute unattended and a reviewer can check. This
synthesizes Anthropic's Claude Code best practices (explore → plan → implement → commit),
Simon Willison's research-spike prompts, and gstack's "every error has a name" rigor.

**Use gstack instead when it already covers the step:** `/office-hours` or `/plan-ceo-review` for
product scope, `/review` before landing (a landing skill that runs its own review counts), and `/qa`
for behaviour. This skill fills the gap between "I have an idea" and "the agent is coding".

**To land:** in a repo that has `docs/agent-protocol.md`, use the landing skill that file names, or
`/land-mr` if it names none (`/land-mr` stops at an MR a human merges), and do not use `/ship`
there. In a repo with a beads ledger (`bd ready` answers without an error) but no protocol file,
land with `/land-mr --protocol default`, as `/bead-loop` does there; it also stops at an MR. The
default protocol has no commit exemption: every commit names its bead. So work with no bead yet
must be filed as one first (section 6) and committed under that ID, even when section 1 skips the
brief; never invent an ID, and never land there without one. Only in a repo with neither, use
gstack `/ship`.

## 1. Skip the brief when it isn't needed

If the change can be described in one sentence and touches one file, do it directly and run the
tests. Everything else gets a brief.

## 2. Explore before planning (read-only)

- Read the files involved. Never speculate about code you have not opened.
- Find the existing pattern to copy, for example "how existing widgets are built; X is a good
  example".
- Run the existing tests first (`uv run pytest`, `npm test`, `clojure -X:test`, …). This tells you
  whether tests exist and matter here, and puts the session in a testing mindset.
- Check git history for the area when the *why* matters.

## 3. Write the brief

Write it to the session plan, or to a file in the session scratchpad when there is no plan mode,
never to a file in the repo, so the brief adds no untracked file to the working tree. Use exactly
these sections:

```markdown
## Goal
One sentence: the outcome, not the activity.

## Done means
Observable, checkable conditions. Include the command that proves each one.

## Scope fences
- Files/dirs that may change: …
- Must NOT change: … (anything outside the fence = stop and ask)
- Out of scope (write it down; deferred work that isn't written down is lost): …

## Reference
- Pattern to follow: <file/function>
- Reference repo or docs to read (clone to /tmp if external): …

## Approach
2–3 options when non-trivial (one minimal, one ideal) with effort/risk; the pick and why.

## Failure modes
Name each one: trigger → what catches it → what the user sees. Cover nil, empty and upstream-error
paths, not just the happy path.

## Verification
How the agent proves it works *by executing it*: tests (red/green), a dev server + curl, a
screenshot compared to the design. "Looks done" is not verification.

## Commit rules
Commit early and often; one logical change per commit; tests pass before each commit.
```

## 4. Completeness vs. minimalism

These two rules can pull in opposite directions. Apply each at its own scope:

- **Complete** on tests, edge cases, error paths and observability *for the feature in scope*.
  With an agent writing the code they're cheap.
- **Minimal** on abstractions, configurability and features nobody asked for. No helpers for one-off
  operations, no design for hypothetical requirements, no refactoring beyond the fence.

## 5. Get approval

Show the brief and get a yes on scope and approach before writing code or filing anything.

## 6. File it as a bead (required on the default protocol, otherwise offered)

Once the brief is approved, if the repo has a beads ledger (`bd ready` answers without an error):

- **It will land with `/land-mr --protocol default`** (no `docs/agent-protocol.md`): filing is
  required, not offered, because every commit there names its bead. Skip it only when the user or
  the dispatcher gave this work's bead ID and `bd show <id>` says it is open or claimed by you; then
  use that ID and file nothing. If an ID was given and `bd show <id>` says anything else (in
  progress under someone else, blocked, deferred or closed, or no such bead), stop before step 7
  and report what it says; never file a second bead for work the ledger already tracks. Never pick
  an ID by searching the ledger. When no ID was given, tell the user why, and ask only whether to
  implement now or leave the bead for `/bead-loop`. File it as below either way. To implement now,
  claim the bead, given or new, with `bd update <id> --claim`, then `bd dolt push`, before step 7,
  so `/bead-loop` does not dispatch it too and its post-merge sweep, which reads only `in_progress`
  beads, closes it; for `/bead-loop`, leave it unclaimed and stop. If that `bd dolt push` fails,
  the claim is still made locally: report the error with the bead's ID. If the user declines to
  file one, stop before step 7 and say why. On section 1's skip path, title the bead with the
  one-sentence change, make the one file's path its description, and use the test command as its
  acceptance criteria.
- **Otherwise:** offer to file it instead of implementing now, so `/bead-loop` can pick it up. If
  the user says yes, file it and stop; otherwise go on to step 7.

- **Title:** the Goal sentence.
- **Description:** the Scope fences, with their file paths, then Reference and Approach. The paths
  must be in the bead's text so `/bead-loop`'s conflict screen sees the files and keeps two agents
  off them.
- **Acceptance criteria:** the "Done means" section. `/bead-loop` hands these to the landing
  skill's review as what the diff is for.

Never type the description or the acceptance criteria inline. Write each to its own file in the
session scratchpad with the Write tool, then pass the files:

```sh
bd create --title '<Goal sentence>' --type task --priority 2 \
  --body-file '<description file>' --acceptance="$(cat '<acceptance file>')"
bd dolt push
```

The title sits in single quotes, so write a single quote inside it as `'\''`. Once `bd create`
succeeds, remove the two files and give the user the new bead's ID, taken from its output. If
`bd create` fails, stop and report it; never go on under an ID it did not print. If `bd dolt push`
fails, the bead is still filed locally: report the error with the bead's ID.

## 7. Implement

Implement against the approved brief, run the verification, and report evidence (commands and
output), not assertions.

If two correction attempts fail, stop. Summarize what was learned, clear context, and restart with
a better brief.

## 8. Hand-off line

End with one line covering what changed, how it was verified, and what was deliberately left out.
