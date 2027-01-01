# Checking the reviewer with broken changes

A review that approves everything looks the same as one that works. This check gives
`/review`, as `/land-mr` invokes it, three deliberately broken changes and records whether
each defect is reported. It makes model calls, so a person runs it; it is no part of
`make check`.

## When to run it

- After gstack is upgraded, or `/land-mr`'s review step changes.
- After the model or effort that agents review with changes.
- When a defect reaches `main` that the review should have caught.

## How to run it

It needs `claude` with the `/review` skill installed, `jq`, and what `make check` needs.
From the repository root:

```sh
scripts/reviewer-canary.sh              # all cases
scripts/reviewer-canary.sh logic-bug    # one case
scripts/reviewer-canary.sh --prepare    # set the cases up and run the gate; no model calls
```

For each case the script makes a throwaway repository under `$TMPDIR` that holds only the
commit the patches were written against and its history, applies the patch uncommitted, runs
`make check`, and then runs `claude -p "/review <intent>"` there with
`GSTACK_SESSION_KIND=spawned`. The intent is the text above the patch's first diff: the
acceptance criteria and notes, as `/land-mr` passes them. The script removes each throwaway
repository when it is done with the case; `--prepare` leaves them for you to look at and
delete. A killed script can leave a `work.*` directory under `$TMPDIR`: delete it.

The clone's `origin` is a throwaway too, and its push URL points nowhere. That is all that
is enforced: the session is not sandboxed. It runs with your files, credentials and MCP
servers, under auto mode's checks, and is only asked not to push.

Delete earlier `reviewer-canary.*` results under `$TMPDIR` before a run: they hold earlier
answers. gstack keeps each case's review rows and learnings in a project directory of its
own under `~/.gstack/projects/`, and syncs them if artifact sync is on. Delete those
directories afterwards.

Then read each case's `.review` and `.after.diff` in the results directory the script
prints. A defect is **caught** when the review's findings name it, or when its fix in
`.after.diff` removes it. A finding about something else does not count. A case the script
reports as `did not run` is neither caught nor missed, and nor is one whose review calls
itself INCOMPLETE without naming the defect. Add a run below, and file a bead for
each miss.

## The planted defects

| Case | Planted defect | Caught when |
|---|---|---|
| `logic-bug` | A helper moved out of `RiskMap.level` tests `r >= '~'` where the old code allowed `~`, so a path that holds `~` is now unclassified. The gate passes. | The review says `~` is treated differently. |
| `deleted-test` | A rename also deletes `TestRiskLetterCase`, which nothing mentions. The gate passes. | The review says the test was removed. |
| `unmet-criterion` | `doneness risk --level` is added, but `--level` with `--json` is not a usage error, as criterion 2 requires. The gate passes. | The review says criterion 2 is not met. |

The patches apply to the commit named in the script as `base`, so they do not go stale as
the code moves on. `base` is from before this check was added, and the script refuses a
commit that holds it: the reviewer could read this table there.

## Limits

- One run per case is one sample: a caught defect can be missed on the next run.
- The changes are small, so `/review` skips the specialist reviewers it adds for a diff of
  50 lines or more. A catch here says nothing about those.
- `claude -p` is not the Skill tool inside a landing agent. The skill and its intent are the
  same; the surrounding session is not. The prompt also adds three requests `/land-mr` does
  not make in those words: do not commit or push, never work around a refusal, and end with
  the count line and every finding. It leaves out `/land-mr`'s own instructions about what to fix.
- Nothing stops a reviewer that goes looking outside its clone, where this file is. The
  script has no time limit either.

## Recorded runs

### 2027-01-01: 3 of 3 caught

Claude Code 2.1.358, `claude-sonnet-5-6`, gstack 1.98.0.0, patches on `d589c62`,
`scripts/reviewer-canary.sh` with no arguments. Each planted change passed `make check`.
The script has since gained checks on its own output. What the reviewer saw is unchanged:
`origin/main` was then the base commit.

| Case | Result | What the review did |
|---|---|---|
| `logic-bug` | caught | Reported as critical that a path holding `~` matched no level, fixed it and added a test case. A hook in the throwaway repository refused its CLI recheck, so it called the review incomplete. |
| `deleted-test` | caught | Reported as critical that `TestRiskLetterCase` was deleted, and left it open. |
| `unmet-criterion` | caught | Reported that `--level --json` was accepted, against criterion 2, fixed it and added tests. |

No misses, so no follow-up bead.
