# `/bead-loop`: why each rule is as it is

This file is not loaded with the skill. `SKILL.md` beside it is the procedure, and this file
holds what it does not need to run a step: the dated readings, the measurements, the
decisions and their bead IDs, and the reason for each rule. Its headings follow `SKILL.md`'s.
Where the two disagree about what to do, `SKILL.md` wins; where either disagrees with the
shared reference, `docs/reference-agent-dispatch.md` or the protocol-file
format beside it, `docs/reference-protocol-file.md`, the reference wins.

The text was moved here from `SKILL.md` on 2026-10-12,
when the loaded skill had reached about 42K tokens and one orchestrator session had loaded
it 29 times. The whole pre-trim file, with every reading in its original place, is
`git show f2205e5:skills/bead-loop/SKILL.md`. The trim's ~12K-token target was replaced on
2026-10-16 by a measured ceiling of about 26.6K tokens.
The ceiling, its readings, and the options retired and deferred are in the shared
reference, under "The skill is the procedure; its reasons sit beside it".

Read this file before changing a rule. Add a new reading here, beside the rule it supports,
and keep `SKILL.md` to the action.

## The `$`-digit rule

Claude Code replaces each `$` followed by a digit with an argument of the invocation when it
loads a skill. With `--agents 4`, an awk that printed its first field once ran as
`{ print 4 }`, and every count was wrong. The rule covers
this file too, though it is not loaded: a paragraph moved back into `SKILL.md` must not
carry one.

## Arguments

- **`--max-open-mrs` counts this run's MRs only**. The
  default became twice the run's agent cap, replacing a fixed 3. The bottleneck is a human merging, not
  agent slots: every MR branches from one base, so a long run stacks MRs that all conflict,
  and this bounds the run's own stack directly where the bead count only bounds it by proxy.
- **The `--agents` default** is CPUs minus 2, at most 4, at least 1, and 2 when the count
  cannot be read. A protocol's Max agents lowers it.
- **A given path that does not exist stops the run**: it is a typo, not a repo with none.
- **`--max-agents`** is named because it was the likeliest misspelling.
- **`--label` is one exact label, because that is the whole of what was asked**. The owner asked in chat on 2026-10-13: "Can
  /bead-loop filter to a topic like okta". Before it, step 2's pick was a fixed `bd ready`
  command, and the only narrowing the skill had was the protocol's Pools line, set per
  machine in git config rather than per run. Read 2026-10-12 and again 2026-10-13 from
  `bd ready --help` on `bd` 1.3.1, `bd ready` offers four label filters: `--label` (AND:
  must have ALL), `--label-any` (OR: at least one), `--label-pattern` (glob) and
  `--label-regex`. Only the first is exposed, with one name. Measured 2026-10-13 against
  this repo's ledger on `bd` 1.3.1, running step 2's no-pools pick with `--label bead-loop`
  appended: it returned 5 beads, every one carrying `bead-loop` among its `labels`, where
  the same pick without the flag had been reported at 139. A second run with the truncated name `bead-loo`
  returned `[]`, so the match is the whole label and not a prefix.
  - **Why not several names.** Two names cannot be spelled without settling AND against
    OR, and both have a use: a run across two topics wants OR, a run narrowed to a topic
    and a stage wants AND. Choosing per invocation would be the skill guessing, which is
    what the unrecognised-flag rule exists to stop. The bead delegated that choice; the
    smallest shape that answers the request as quoted is one name, so the wider forms are
    an open decision rather than a gap here.
  - **Why no glob.** `--label-pattern 'okta-*'` would cover a topic spread over several
    labels, which no run has yet wanted, and it adds a second matching semantics to
    explain. A glob can be added when a run wants one. *Retired reason:* that an exact name
    "fails loudly" on a typo where a glob matches nothing silently. It is false, and the
    first draft of this change shipped it both here and in the reference before the
    adversarial pass caught it: `otka` passes the shape and returns nothing, exactly as a
    mistyped glob would. The shape rejects a malformed value, never a misspelling, so the
    protection had to be built instead of asserted — see the next item.
  - **What the shape does and does not buy.** `^[A-Za-z0-9][A-Za-z0-9-]*$` rules out a
    leading `-`. Measured 2026-10-13 on `bd` 1.3.1: `--label --json`
    made `bd` take `--json` as the label's value, so the pick lost its `--json` and printed
    `No ready work found` as prose at exit 0 — output no `jq` in step 2 can read, from a
    command that looks like it succeeded. Until 2026-10-31 the shape was the pool name's,
    `^[a-z0-9][a-z0-9-]*$`, so a topic label with a capital, such as `Okta` or `SSO`, could
    not be selected, though `bd` labels can hold capitals and `bd ready --label` matches
    them case-sensitively. Decided 2026-10-31 by the owner: allow capitals. The match stays exact and
    case-sensitive, as `bd`'s is, so `--label okta` does not pick a bead labelled `Okta`,
    and the check against the built-in exclusions and the Blocking labels stays an exact,
    case-sensitive compare. The shape costs any label with a colon or a dot, so a run
    cannot be narrowed to a `pool:` or `loop-run:` label; neither is a
    topic, and the run label is already how a run finds its own beads, so nothing in the
    skill wants one. Against a misspelling the real guards are: the label is printed back
    in step 0 and in step 6, and a name the pick's own `--exclude-label` already drops stops
    and asks. Measured 2026-10-13 on this ledger for one of them, `--label needs-land` gave
    `[]` from the pick while `bd list --label needs-land` showed three beads carrying it;
    the other four built-ins and this repo's `frozen` follow from the same
    `--exclude-label` value and were not each run.
  - **Why the topic rides in the `settled:` entry**.
    Every other value a run needs across a compaction comes back from the ledger: the run
    label from the beads' labels, the counts, cap and limit from the Run state read, and
    `--model` from the last `dispatched:` or `scenario writer: started` entry. The topic label came back from nowhere, so
    a stop was shipped: step 2 stopped and reported rather than pick once this context
    no longer held it, failing closed the way step 4 does for an unconfirmable model, but
    ending a long narrowed run at its first compaction. Writing it into run state is the
    owner's decided pattern for a context-only run value (for the settled cap and the open-MR limit), and it was left for later only because
    another change was in flight in the same step 1, entry block and Run state read. It is a field
    on that entry, `label=<name>`, absent with no `--label`, rather than an entry of its
    own: written by the same call, at the same claim, read back the same way, and `model=`
    is the precedent for an `=` field inside an entry. The read prints it as `topic=`,
    with `topic=-` for no `--label`, a value no label can take; an entry with a value
    outside `--label`'s shape, or anything after it, reads `bad` like a malformed cap.
    Nothing writes it to a bead's labels, which would change what the label means. The stop
    stays for the one case with nothing to read, a compaction before the first claim.
    *Retired option:* the stop alone. *Known limit:* with no `label=` meaning no
    `--label`, an entry written before this change reads `topic=-` too, so a `--label` run
    already in flight when it lands, that reloads the skill after a compaction, would pick
    on without its topic. Whether to write an explicit no-topic marker instead is the
    owner's choice, filed from a review.
  - **Why it is no wait condition.** An empty pick waits only where work exists that cannot
    start yet: a held bead, a conflict pass-over, the open-MR limit. An unlabelled bead is
    not that; nobody is going to label it while the run polls. So the label narrows the
    queue and the end-of-run rule is untouched.
  - **Why the conflict screen is not narrowed.** What conflicts is the file, not the topic,
    and the beads in flight may belong to a run that passed no `--label`. Narrowing the
    screen by label would let a one-topic run claim a bead whose file another run's agent
    is already editing, which is exactly the conflict the screen was added for.
  - **Why the read-back does not re-check it.** The read-back exists to catch a change that
    would make the claim wrong: another actor, a reopen, a blocking label, the wrong pool.
    A topic label removed between the list and the claim makes the claim at most off-topic,
    not wrong, and the work is still the work. Nothing stops a human removing the label at
    any moment, the claim included, so a check there would buy no guarantee and would cost
    a release on a bead nothing is wrong with.
- **`--parent` follows `--label`'s shape on purpose**:
  a label on every child of an epic misses a child filed later, and `bd ready --parent`
  does not. The topic label's reasons above hold for it unchanged: why it rides in the
  `settled:` entry (as `parent=<id>` after any `label=`), why it is no wait condition, and
  why neither the conflict screen nor the read-back is narrowed or re-checked by it. Two
  things are its own, with the readings in the shared reference's `--parent` bullet: it
  combines with `--label` as AND, because `bd ready` already reads them together, and step
  0 resolves the ID with `bd show`, because `bd ready --parent` answers an empty list, not
  an error, for an ID that does not exist or is a short form.
- **`--model` exists to make the model a variable, not to change the default**. Measured 2026-10-12 across transcripts
  from another repo: loop agents peaked at a median of 167K context, p90 263K and up to 467K,
  and the top agents used 48–78M tokens each. Cost is requests times context, so the
  model an agent runs on looks like the largest lever the loop has; that ranking is an
  inference from those two readings, not a reading of its own. That the agents measured
  ran the 1M-context model is inferred from the peaks too, not read from the transcripts.
  The default stays unset for that reason: nothing yet measures whether a cheaper model
  lands the same work, so the flag only makes the experiment runnable. Whether to adopt a
  cheaper default is a separate decision, waiting on the measured runs.
- **Unset is not "this session's model", which is why the skill says so twice.** Read
  2026-10-13 in a Claude Code session here, the Agent tool's `model` parameter describes
  itself: an omitted value takes the agent definition's model, else a configured default
  subagent model, and inherits the dispatching session's only when neither is set. The
  first draft of this change said omitting the parameter *is* what inherits, in four
  places. On a machine with a default subagent model configured, that would have run the
  control arm on that default while the ledger recorded `model=inherited`, which is the
  "measured as the arm it was not" failure this flag's own validation rule refuses. So
  `inherited` is defined as *the run pinned none*, and the control arm's model is read off
  the orchestrating session instead.
- **The allowed names are read from the session's own tool schema, not from a list.** Read
  2026-10-13 in a Claude Code session here, that parameter was an enum of `sonnet`,
  `opus`, `haiku` and `fable`. That set is the harness's, not this repo's, so a copy would
  go stale silently and reject a name the harness had just added, or pass one it had
  dropped. The dated values are therefore here and not in `SKILL.md`, which the shared
  reference requires of any new reading, and which also keeps a model told "read the
  schema, not a list" from being handed a list. The match is exact, case included, because
  normalising `Sonnet` or a trailing space is a guess, and a guessed arm is the failure
  being avoided. Stopping and asking, rather than falling back to the unpinned default, is
  the same rule as for a malformed `--agents`; where the parameter is absent altogether
  the skill stops without asking, since no answer could satisfy it. Not selectable through
  the flag: the same model with and without the 1M context window, which the enum does not
  distinguish, so a run cannot be pinned to a standard-context Opus from this flag alone.
- **One value for the whole run.** Per-bead routing would mean the skill judging which
  beads are routine, which is the design question the experiment is meant to answer, and a
  mixed run cannot be compared with anything.

## 0. Preconditions

- **The default protocol prints every value** so the human can see the run used no reviewed
  file, and `protocol: default` rides in every report for the same reason.
- **The `git cat-file -e` check** catches a checkout that has not pulled a protocol file
  that has since landed: every agent, cut from `origin`, would stop at `/land-mr`'s check
  for it.
- **A missing `/land-mr` value stops before claiming** because each agent would stop at the
  same gap.
- **Loop auto-merge is off on the default protocol** because the default is not a reviewed
  file, so it arms nothing, whatever a protocol file could allow. Off is the default, and
  every run behaved that way before 2026-10-11. The arm command must be one simple command
  because step 5 reads only its exit status.
- **The stale-check match is required for a non-default branch pattern** because step 3
  could not otherwise find that repo's branches.
- **`git config --get-all bead-loop.pool`, not a plain `git config`**: a plain one prints
  only the last of several values and exits 0.
- **`git fetch` and `glab auth status` are checked up front** because step 3 reads both. A
  source that fails there costs a claim and a release on every bead whose other sources find
  nothing, and ends the run on the second consecutive one. It no longer reads as "not
  stale", and a bead another source matches is not released at all, so a dead source could
  go unnoticed for a whole run (step 3). For `glab`, the
  one source that sees another machine's MRs, that gap is closed by its own count; a dead git source matched around by `glab` still is
  not.
- **The scratch directory** exists because a fixed name such as `/tmp/bl/` can be in use by
  another run in the same repo. It is `mkdir`, not
  `mkdir -p`, so a directory that already exists fails loudly instead of being shared. The
  name carries the label's timestamp and process ID, so two runs started in the same second
  get different directories.
- **The label and the scratch directory come from `bin/bead-loop`** (`new-label`, `scratch`),
  the first blocks moved out of this file, decided 2026-10-13 by the owner.
  They print the lines the recipe
  and the block did, and `tests/bead-loop-tests` holds the cases. The label's pid is now the
  script's, not the orchestrator's shell's: it only has to separate two runs stamped in the
  same second, and `mkdir` refusing an existing name backs it either way. The script is
  reached through `~/.claude/skills/bead-loop` because the skill runs from other repos'
  checkouts, where a path relative to the working directory names the wrong repo. A refusal
  of any of these calls stops the run: it was decided that the classifier must be seen
  allowing a script call in a live run before any other block moves, and step 0's calls are
  where that is first read. Three changes came from a review, decided 2026-10-13 by
  the owner:
  - **`(cd -P … && pwd -P)`, not `readlink`**, in a subshell, because the Bash tool keeps its
    working directory between calls and a bare `cd` would leave the run in the skill's
    directory instead of the main checkout. `readlink` prints a relative target as written,
    which then resolves against another repo's checkout, follows one link of a chain, and
    gave no quoting rule for a path with a space. Now that the path picks code to run and not
    only text to read, it is resolved physically and single-quoted.
  - **`version` and the contract number.** This text is fixed when a run loads it; the
    script is read from the skill's checkout on every call, and a pull there can replace it
    mid-run. Step 0 compares the contract, the run compares it again after every pull and
    before step 6's merge read, and the `--cleanup` sweep compares it in its preconditions and
    after its sync, so a swapped script stops the run instead of printing a line this text
    misreads.
  - **The scratch directory is mode 700.** In a shared `/tmp` its files were readable by other
    local users. The name is still predictable, so another user can make it first and block
    the run; `mkdir` without `-p` refuses rather than reuses it.
- **The cap of 1 until observed**: until a run has shown that the land gate judges an
  agent's own worktree and an agent's `bd` writes reach the shared ledger, more than one
  agent risks the same failure in parallel.
- **The cross-run open-MR report is information, not a gate.** The open-MR limit counts only
  this run's MRs, so a run starts unlimited by MRs that earlier runs or other orchestrators
  left open, but every open MR branches from the same base, so each one stacks and can
  conflict with this run's work all the same.
- **Merged MRs awaiting cleanup** stay `in_progress` and claimed until the sweep runs, so the
  claim filter never picks them.

## 1. Budget check

**`--model` is validated here, before the first claim.** Step 1 is already where the cap,
its source and the open-MR limit are settled and printed, and a run that claimed first
would have to release every bead to ask about a name it could have rejected for free. The
Arguments section's "stop and ask" says nothing about when on its own, and the sibling
rule for an unrecognised `--` token stops before step 0, so without this the two readings
differ by a step 0 that pulls the ledger.

**What the session counts see.** A session is a `claude` process, or one running from
`claude/versions/`, other than the daemon and the pty hosts. A pty host shares its session's
working directory, so counting it would count that session twice. A `bg-spare` counts once
it is claimed: an unclaimed spare waits in a directory under `cc-daemon-*`, and a claimed one
has moved to its session's directory and runs its tools. The repo count is the sessions whose
working directory is one of this repo's worktrees or inside one. That is the directory each
was launched in, or claimed in for a spare, not where it works now: a session launched here
and working in another repo counts, and one launched in a parent directory and working here
does not.

The repo count also does not run when this session, found by walking up from the script's
process, was not launched in this repo: then it could miss others the same way. It sees this
machine only. A collaborator's orchestrator on another machine can draw from the same ready
queue and never shows in it. Neither count sees a subagent that runs inside its session's
process, as an Agent-tool subagent does, so another orchestrator and its agents count as one
session. A background agent that runs as its own process does count, as the daemon background
session measured 2026-10-01 did (not an Agent-tool call),
and so triggers the ask; that errs toward asking. Paths are compared as
written, so a repo reached through a symlink can miscount.

The process shapes were read 2026-10-01 against Claude Code 2.1.287. The snippet counted 8
sessions on the machine while `ListAgents` listed 7, and an install whose executable is not
named `claude` (an npm install runs as `node`, a path with a space breaks the match) is not
seen at all.

**The census, the CPU count and the Max agents read are script calls**, `bead-loop census`,
`default-cap` and `max-agents` (2026-10-15). Before the
swap, step 1's two inline blocks were run on each fixture in
`skills/bead-loop/tests/bead-loop-tests` against the same `ps`, `lsof`, `git`, `sysctl` and
`nproc` shims, and what they printed is the suite's expected output; the subcommands
reproduce it. Two things changed. Each exits 1 on a `did NOT run` line. And the walk up to
this session stops after 64 steps, or on a pid that is not a number, and ends on the
not-found line, where the block spun until the Bash tool timed out (decided 2026-10-10). That bead's other two items, the
repo-count ask under step 0's hold and the background-agent wording, change an ask and the
reference's prose, not a block, so they stay with it. The contract went to 5, after
the merge read's port had taken it to 4.

**The other-live-runs line** exists because the repo count cannot tell whether another
session here is an orchestrator. It sees runs on other machines too, once a pull has brought
their entries, which the session count cannot. Step 2's conflict screen, not this line, is
what keeps this run off another's files.

**The CPU count** is logical CPUs: `hw.ncpu` on macOS, `nproc` on Linux, where `sysctl -n
hw.ncpu` fails and the second command answers. Performance cores were considered and not
used. Read 2026-10-09 on the owner's machine, `hw.ncpu` and `nproc` both printed 18, so the
default there is 4; a machine with 4 CPUs gets 2, and one with 3 or fewer gets 1. Decided
2026-10-10 by the owner.

**Settle first, then warn**: warning off an unsettled
number warned about the wrong one.

- **The Max agents line** is for a repo whose gate is heavy, such as a full Node/CDK run,
  which the machine budget sets at 2–3 agents. The default protocol says `none`.
- **The low choice in the repo-count question is 1, not one below the cap.** Another session
  launched here may be an orchestrator drawing from the same ready queue, and its `bd`
  writes share this ledger. At a default of 4, "one lower" offered 3 or 4, and two
  orchestrators at either ran the 6 to 8 sessions the machine budget was set to avoid. It
  asks with `--agents` too: it is about another orchestrator on the queue, not about the
  count, and a number given for this run does not answer it.
- **No ask at 3 or 4**, since the number given or computed is the answer. So a default of 4 prints the warning and never asks.
- **The ask above 4** exists because a typo such as `--agents 20` would otherwise start 20
  agents.
- **The lock-collision note** in the warning is from the shared reference's "The
  `/bead-loop` skill": concurrent agents' `bd` calls have collided on the ledger lock, the
  first four each inside a gate, a suite or an audit. Each of those cleared on one re-run,
  but since 2026-10-16 the retry reads only a `bd`
  call's own failure, so such a collision is now that command failing. Whether a collision
  can leave a partial write is not yet observed.
- **Step 2 uses the settled limit** (printed, then from the `settled:` entry), not one
  worked out again from `--agents`, which would lose a lower number chosen in the ask.
- **The settled cap and limit are recorded in the ledger**, as a `settled:` entry on the
  run's first claimed bead, and every later count reads them from Run state's `run=` line.
  Decided 2026-10-10 by the owner (from a review). Printed only, they lived in context: after a long wait
  and a compaction, a model could work the limit out again from `--agents` and lose a lower
  cap chosen in the ask, which is the loss the line above guards against. The other option,
  saying what to do once they were lost, was not taken: nothing in the ledger would then
  say what the ask's answer had been. See [Run state](#run-state).

## 2. Pick and claim

**Pick first, claim second**: an unslingable bead used to
be claimed, released and left as the next pick, which ended the run.

**The open-MR limit counts this run only** (reversing the cross-run count): counting every open loop MR left a
run started while earlier runs' MRs still waited for a merge partly or fully MR-limited
before it had opened any. Those MRs still stack on the same base, so steps 0 and 6 report
the cross-run count, as information. The run counts by the label it carries: a run that
found its label again after a compaction counts the MRs it opened before it, and a run under
a new label starts at none of its own. Two limits follow. A run waiting only on this limit
shows `running=0` and `waiting=0`, so the lost-label recovery cannot tell it from an earlier
run and ends it. And every new run, a re-run after any end included, may open up to the
limit again while the earlier runs' MRs are still open, so the stack across runs grows by up
to one limit per run; only step 0's and step 6's reports show it.

**Both forms take `--limit 0`**. The no-pools form had
none until 2026-10-13. In run `loop-run:20261013T155738Z-735781`, `bd ready` printed
"Showing 100 of 138 ready issues" and listed 100, so the screen never saw 38 ready beads.
That pick was conflict-blocked on all 100, and some of the 38 may not have been. The
notice is on stderr and nothing in the step reads it, so the JSON gave no sign of the cut.
With `--limit 0` the same filter listed all 138.

**The pool block** uses `--limit 0` because the filter runs after the limit: at the default
of 100, another pool's beads could fill the page and leave this machine none. A failed
`bd ready` must fail the block: `jq` on an empty file prints nothing and exits 0, which
would read as no candidate. A label counts as a pool label whatever the case of its `pool:`
prefix, so a `Pool:studio` is reported rather than read as no pool. A `pool-anomaly` bead is
one no machine will pick, because of its labels; it is not counted toward the 5 since every
pick lists it again. A filter that did not run is machine-level because an unfiltered list
is every pool's.

**The protocol's blocking labels join the filter**.
Until 2026-10-13 the list excluded only the shared labels, and the screen skipped a bead
carrying a protocol's blocking label. A skip counts toward the 5 in a pick and step 6
suggests a label for it, so a repo with several labelled beads near the top of `bd ready`
tripped the breaker every run, with a report saying the labels needed a human when they were
already correct. Found 2026-10-10 by an adversarial review, which added `carve-out` as a
blocking label in another repo: 15 open beads carried it, and
that day's third pick met five in a row. This repo's `frozen` had the same exposure in kind,
not in size: one ready bead carried it on 2026-10-23. The label is the bead's own state,
already decided, so it belongs in the filter with the shared ones, not in a screen that
counts judgement calls. The screen keeps a pass-over for a candidate that still carries
one, in case the filter was run without it, and the read-back
keeps checking the labels, for one added after the list was taken. *Retired option:* keep the
screen and make its skip an uncounted pass-over; it would still read and screen every
labelled bead at every pick, where the filter drops them once, for nothing.

**Passing over `released` candidates**: a release
restores the open, unassigned state that `bd ready --unassigned` lists, so without it the
next pick would likely take the bead first. The `released` entry is in the ledger, so the
pass-over holds after a compaction.

**The unlabelled `not-slingable` and `spec-blocked` screen**: read 2026-10-01, the first
candidate here was such a task, a migration that runs on a teammate's machine, and it carried
no label. The `spec-blocked` half was added 2026-10-14:
in run `loop-run:20261011T175606Z-91682`, a bead with three refusal designs and none
chosen was claimed before the orchestrator read it and then released.
The screen is the backstop; the label, applied when such a bead is filed, is the fix.

**Carve-outs are screened before the claim.** The filter does not screen them, and an
agent's scope cap stops on a real one. This used to be read after the claim, then asked
about and released, and the released bead was the next pick, so the run ended.

**The circuit breaker at 5 no longer ends the run**
([Ending](#ending-continuing-and-waiting)).

### The readiness lint

- **Why a layer over `bops lint`.** bops already judges whether a bead is workable: its
  status, holds, gates, capabilities and blocking labels. It does not judge whether an agent
  can work from the bead's text, which is `/bead-prep`'s rubric. The layer adds the rubric and
  passes bops's own rules through under their numbers, so there is no second copy of them. It
  reads the verdict from the JSON, since exit 0 does not mean workable: read 2026-12-24,
  `bops lint <id> --json` exits 0 for a bead it calls unworkable. Any other exit is no
  verdict, `unknown`.
- **Why only `no-done` blocks.** The rubric's other items are word tests, and `/bead-prep`'s
  rationale records that none of them predicts a bead failing in the loop. A bead wrongly
  failed is skipped on every run with nobody looking, so they warn. Whether the bead has any
  criteria at all is the one item with a plain yes or no.
- **Why a `Done when` section counts.** Read 2026-12-24 on this repo's ledger, most open
  beads kept their criteria in the description and left the field empty. bops's W01 reads the
  field alone, so taking it as is would have stopped most of a queue whose beads do say what
  done is. The warning `ac-field-empty` asks for the text to be moved, and the dispatch prompt
  carries the section in the field's place, so the review still gets it.
- **Why W13 is dropped.** Under a protocol's Pools line the primary pool takes beads with no
  `pool:` label. bops's pooled run fails exactly those, so the two would disagree on every
  unlabelled bead. `ready` and the read-back apply the protocol's rule.
- **Why the read-back checks again.** The lint runs from this skill's text, which a run could
  misread or skip, and a bead can be edited between the lint and the claim. `readback=ok` is
  the one gate every dispatch passes, so the rule that must never fail is there too.

### The conflict screen

Every MR in a run branches from one base, so two that edit one file conflict, whether or not
the first agent has handed back, and whichever run dispatched it: two orchestrators in one
repo, which step 1 allows after its question, branch from the same base too.

- **A `mr` bead whose MR reads `merged` is not in flight**: its change is on
  `origin/<default branch>`, which a new agent fetches and branches from, so it branches past
  the conflict. A dropped or missing row counts as in flight because a pass-over writes
  nothing, so erring that way costs only a later pick.
- **An other-runs read that did not run** means another run's work is unknown, not absent.
  One failure is not machine-level, since nothing of this run's own state is lost and the
  next pick reads it again; a second in a row is, the same as the rule for a screening block
  that did not run on two beads in a row, so a read that keeps failing ends the run with its
  cause instead of waiting out the ceiling.
- **"Names a file"** is the same judgement the hold made after the claim until 2026-10-10,
  made earlier and on the same text. Unsure means pass over: the cost is a later pick, where
  a wrong dispatch costs two conflicting MRs.
- **`convoy-serialize` is not screened against this run** because its own rule waits on
  everything this run has in flight, its conflicts included; passing it over would let other
  beads be claimed in its place, which is the starvation that rule exists to prevent. It is
  screened against other runs because that rule reads only this run's Run state and would
  dispatch it beside another run's agent on the same file. It is screened once: a held one
  that dispatches later is not screened again, so another run that starts on its files
  during the hold is not seen.
- **A pass-over keeps its second chance with no bookkeeping**: once the blocking agent hands
  back and its MR merges, the next pick or poll lists the candidate, it passes, and it is
  claimed. Until then it stays open and unassigned, so other sessions and machines can take
  it. Nothing of it goes in the ledger because the next pick rebuilds it.

**Why before the claim**: a shared-file conflict used to
be claimed and then held, and a held bead stays assigned, so `--unassigned` hid it from every
other session and machine. Measured 2026-10-10 in run `loop-run:20261010T152600Z-32388`: with
2 agents running, the run held 50 beads that way, each at the cost of a claim, a read-back, a
ledger push, a stale check and a `held:` note, and kept them claimed for about two hours of
polling.

**Why other runs too**: the screen saw only this run's
agents and MRs until 2026-10-12. Claims were safe across runs, by the compare-and-set, but
two orchestrators in one repo each screened only against themselves, so their MRs branched
from one base, edited one file and conflicted at merge. Raised 2026-10-10 in
another repo, with a second session in the repo: three P1 candidates there shared `auth-token.ts` and `current-principal.ts`, so two runs
taking them would conflict.

**Why every opened MR** (decided 2026-10-16 by the owner): the screen read other runs' MRs only through their `mr:` entries, so an
MR a human opened for a bead by hand was not screened, though the merge read already listed
it. Seen 2026-10-12 on this ledger: a bead named a hand-landed
MR in its notes and touched `.claude/hooks/land-gates`, so a candidate naming that file
would have been dispatched and conflicted at merge. Every `opened` row in the merge read now
counts, whatever its bead's labels. *The cost accepted:* an old MR nobody merges blocks
candidates on its files until a human merges or closes it, the same failure mode as a dead
run's dispatched bead, and like that bead it makes a pick conflict-blocked, so a run with
nothing else to do waits on it to the ceiling. So step 6 names each such MR that blocked a
pick this run, kept once per run as `no run !<iid> <id>`. *Limit:* the
merge read lists only `in_progress` beads that name the MR, and drops a bead whose MR does
not name it, so a hand-opened MR whose bead is open or closed, or that the two do not
cross-reference, is not seen, and a pick whose merge read did not run screens no
hand-opened MR at all; step 6 says so rather than passing over every candidate, as it does
for an other-runs read that did not run.

### Claim

**The claim, the read-back and the label read are script calls, `bead-loop claim`,
`readback` and `has-label`** (2026-10-16), in
`skills/bead-loop/bin/bead-loop`, and so is [Release a bead](#release-a-bead). Before the
swap, the inline claim, read-back and release blocks were run on each fixture in
`skills/bead-loop/tests/bead-loop-tests` against the same `bd` shim, and the subcommands
reproduce what they printed. What changed: each exits 1 on its `did NOT` line; the
read-back's `jq` failing, or answering anything but one verdict, is now `read-back did NOT
run` where the block printed no line at all; the protocol's blocking labels are passed as
`--blocking`, where they were typed into the block's `x` by hand; a malformed option is a
usage error; and an ID not of a bead ID's shape never reaches `bd`, as `stale` already did,
since one starting with `-` would be read as a flag and one holding a `'` breaks the
quoting the procedure types (a review). The review also found that the locked-ledger
retry, which re-runs the command that printed the lock, could not re-run only `--claim` or
only the release's entry once each was inside one call; Ending now names the second half for
both. `has-label` is new: it is the block the procedure asked for, where the procedure
had said to read `bd show` and check the labels with no block.

**Why two commands and not `--claim` alone.** Read 2026-10-01 on `bd` 1.3.0, on a scratch
ledger: two `--claim` calls on one ID under the same actor both exited 0, so two sessions of
one person would both dispatch it. The compare-and-set let exactly one through in 5 of 5
rounds, the other exiting 13. And it does not check status: with `--status in_progress` in
the same call it reopened a closed bead at exit 0, so the status is left to `--claim`, which
refuses a closed or deferred bead.

**Why the script resolves `me` itself**: shell state does not carry between calls, and an
empty `me` would claim for nobody and fail every read-back. The blocks set it in the same
call as every command that used it; the script does the same on every call, and an empty
one is that call's `did NOT run`.

**Why a failed claim is released**: left assigned, the bead is open but assigned to `me`,
and the `--unassigned` filter would hide it from every later pick.

**The "`cas` anything else" case.** A write that did happen would leave the bead assigned to
`me` and hidden from every later pick. The run label is the test because the compare-and-set
adds it in the same call as the assignee; a label already on the bead, from an earlier claim
this run that found another actor holding it (`readback=taken`), proves nothing. That the
call writes both or neither was read only for a lost race (`cas=13`), not for this case. The
assignee is no test: `release` checks only that it is `me`, which cannot tell this
run from another session under the same actor, and releasing that session's claim would make
its bead the next pick. A stranded bead needs a human because the pick listed it unassigned.
A `cas=13` after a locked-ledger re-run is not a lost race because the first attempt may
have written.

**Why the read-back.** `--claim` checks the status only: read 2026-10-01, a bead labelled
`not-slingable`, and one with an open blocker, were each claimed at exit 0. The read-back
names what it found rather than passing or failing, because the answers call for different
actions. A pipeline reports only its last command's status, so the record goes to a file
first. With `pools` set and either of the others empty, the read-back does not run rather
than skip the check. A read-back that did not run is released because the bead is ours unless
something changed it since, and nothing has checked; `release` does its own read
and writes only under `--if-assignee`, so a bead another actor now holds gives
`release=skipped`. That release is a screening failure, not a mismatch, so it does not count
toward the 5.

**`convoy-serialize`** is a real per-run constraint, not a circuit breaker: it serializes the
repo. A running agent will open an MR, and the held bead's MR would branch from the same base
and conflict with it. `held` has been a `convoy-serialize` hold only since 2026-10-10: a shared-file conflict is passed over before the claim
instead. The hold survives for `convoy-serialize` because that rule must also stop claiming,
and only a claimed bead can carry the run's state that says so. With claiming ended at its
first hold, a run holds at most one bead, so the two-held circuit breaker the shared-file
hold needed is gone.

**`stopped=yes`**: the circuit breakers report and continue and never set it. The `stopped claiming` record goes on running and
waiting beads because those are the beads a resumed run would act on; Run state then reads
`stopped=yes` even after a compaction. A `readback=taken` bead carries this run's label but
is no longer ours, so it gets nothing.

**The bops path**. `bd update --claim` is atomic on one replica only: two machines
claiming the same bead both succeed until their ledgers sync, and the later write wins.
bops holds a claim as a git ref, `refs/bops/claims/<id>`, written with a create-only push to
the lock remote, so two machines can never both hold a bead. A loop on a bops ledger that
claimed through raw `bd` would skip that lock, could take a bead another machine holds
through bops, and bops would never learn of the loop's claim. Decided 2026-11-14 by the
owner:

- the orchestrator holds the bops claim and lands and releases on the agents' behalf, so
  agents and `/land-mr` stay unaware of bops. A bops claim belongs to the worktree it was
  made in (bops keeps a run identity per worktree, and `bops land` or `bops release` from
  another worktree is refused with `not held by this run`, read 2026-11-14), and the
  orchestrator is the one caller that stays in one place, the main checkout;
- bops is turned on by the protocol's `Claim tool:` line, not detected, so a ledger's
  claims never change tool because a binary happens to be on `PATH`;
- `lost` and `refused` are handled as a bead someone else has taken, as `cas=13` is;
- the read-back and the label read after an unknown claim use bops's `run:` label in place
  of the assignee, because bops's own ownership check does: a `run:` label decides, and the
  assignee only when there is none, since `bd`'s actor can be spelled differently from
  bops's (read in bops's `ownership.go`, 2026-11-14);
- the loop still adds its own `loop-run:` label after bops claims, so Run state, find-run,
  other-runs, closed-mrs and the scratch directory, all keyed on that label, work unchanged.
  `bops release` strips only labels that start `run:`, so the loop's label survives it
  (read in the same file).

Each verdict is read from bops's `outcome` and its exit together, and `unknown` where they
disagree, because either alone can be wrong: an `outcome` of `claimed` from an object for
another bead, or an exit 0 with no object, would otherwise read as a claim. `bops land
--verify` accepts the hand-back's short sha because bops compares the MR's head by prefix
(read 2026-11-14). The release reasons were chosen from what bops does with each, not from
their names (read in `ownership.go`'s `releaseDisplay`, 2026-11-15): `scope`, `abandoned`
and `human` set the status `open` and add a label (`bops:hold` for the first two,
needs-human for `human`); `blocked` sets the status `blocked`; `done` leaves it
`in_progress`, clears the assignee and adds `bops:landing`. `bops:hold` is a timed cool-off
that only `bops next` reads (`lint.go`, `hold_minutes`, default 120), and every bops claim
removes it, so it keeps nothing off this skill's own pick. A `readback=blocked` goes back as
`abandoned`, not `blocked`, because `bd` never clears a manual `blocked` status when the
blocker closes and `bops claim` refuses any status but `open` or `ready`, so the bead would
leave the queue for good; `open` waits in `bd ready` until the blocker closes. Closing a
merged bead through `bops sweep` is a separate bead.

Four more rules came out of the review, each decided 2026-11-15 by the owner:

- **`held` is a lost race.** bops keeps one run identity per worktree, kept across sessions,
  and answers `held` when two commands in one worktree race for a bead
  (`ownership.go`). Two orchestrator sessions in one main checkout would both read
  `held` as a claim and dispatch two agents on one bead, which the raw path's compare-and-set
  refused. This run never repeats its own claim, so `held` on a bead it just picked is
  someone else's.
- **`pending` is not a claim.** bops answers `claimed` with exit 0 and `ledger_pending` when
  it took the lock but could not write the ledger display, so the bead lacks bops's `run:`
  label and the read-back would call it `taken` and write nothing, leaking the lock. The
  script prints the flags as `pending=`, a pending claim is released as not confirmed, and
  on the bops path a `taken` read-back is released too, since the lock is this run's.
- **A status a human set is left alone.** Every bops give-back but `blocked` sets the status
  `open`, so a bead closed or deferred after the claim would come back to the queue. The
  raw release changes only the assignee there; `bops-release` prints `release=skipped
  status=<st>` and leaves the lock for a human instead.
- **Step 0 runs `bops doctor`.** With `lock.mode` `none`, or a lock remote it cannot push
  to, `bops claim` falls back to a plain `bd` claim with no lock ref and says so only in a
  warning (`lock/none.go`). A run reporting `claim tool: bops` would then have no
  cross-machine guarantee, so anything but every check `ok` stops it.

The bops land runs before arming: once armed, GitLab can merge and, with a rebase or
fast-forward merge method, rewrite the MR's head, and `--verify`'s prefix check would then
fail on the agent's sha.

## 3. Stale check, on the bead you just claimed

**It is one script call, `bead-loop stale`** (2026-10-14): the inline block was refused whole by the harness's classifier on two
consecutive beads in both runs that reached it (2026-10-13 and 2026-10-14), and it is a
block the skill never splits, so each of those runs claimed two beads, released both and
ended before dispatching anything. Step 0's three script calls were allowed in the second.
The port fixed what the block got wrong: the `jq` that reads glab's answer
 and the `cut` and `sed` that read the git captures
 had their statuses ignored, so a failure among them read
as "none", which is "not stale"; so did a `grep` that errors. Each is now that source not
running. Each match is labelled by its source and a failed source's stderr is printed, which changed the `stale:` entry from a bare branch to
the labelled line. A protocol's own match is `--pattern`, where the orchestrator used to
edit three `grep` patterns and a guard by hand; of the three repos the loop runs in, only
one gives one (read 2026-10-14). Each case is in
`skills/bead-loop/tests/bead-loop-tests`, and two cases failed against a port
that kept the block's status handling.

**Each source is captured, run and read on its own**: a
pipeline reports only its last command's status, and a source that fails must not throw
away what another already found. A failed source's capture file is never read, because its
output can be truncated mid-line. The block ends by saying it completed, and names every
source that did not run, because a match is the only thing it otherwise prints: silence is
what a clean run, a timed-out call and a refused one all leave behind. The two git readers
run before the `glab` call, so a match can be on the output of a call that never reached its
last line.

**A match wins over a failed source**: the loop has its
proof, and a partial check must not throw away a match it already has. A stale bead is not
released because an open unassigned bead is the next pick. It counts as a stale bead, not a
screening failure, because the block reached a clear result. The failed source is in the
`stale:` entry and the report line only, and a compaction loses it, so name it in both while the run still has it. A stale
bead stays claimed and assigned (step 6), where a released one is free for the next run, so a
verdict reached on one surviving source is the outcome most worth a human's check.

**`MR <n>`, not `!<n>`, in the `dispatched:` entry**: the
merge read takes the last MR reference in a bead's notes and comments, a bare `!<n>`
included, and the citing MR names the bead as a whole ID, so a `!<n>` there lists a running
bead against an MR that only cited it, until an entry naming its own MR comes later. A bead
that hands back with no MR keeps it, and the sweep would offer it as a merged row once that
MR merged.

**A partial check with no match is a screening failure** (decided 2026-10-10): the bead is released either way, and a source that failed
on this bead will usually fail on the next, which is what the machine-level rule is for. The
block is the unit of that count, so which source failed does not matter, and two beads whose
failures name different sources are still two consecutive failures. What the count cannot
see is a source that fails on every bead while matches keep breaking the run, a dead `glab`
for a whole run with the git sources answering, because the outcome, not the source, is what
it counts. The release note is worded like the claim's
and the read-back's, so a check that ran in part says so in its source names rather than in
a note of its own.

**`glab mr list` is counted by source as well** (decided 2026-10-16 by the owner): two consecutive checked beads on which the check does
not confirm that the `mr-list` source ran end the run, even where both came out stale and
work is still being dispatched. A check that did not finish, a refused call or a guard's
`did NOT run` included, counts as not confirming it, since glab never answered. It is
the one source that sees another machine's MRs, so a run that goes on without it can
dispatch a bead another machine already landed. The count is for that source only: a dead
git source is still seen only through the outcome count. It lives in the ledger, as an
`mr-list:` entry on every checked bead that `runstate` reads back as `mrlistfail=`, because
the screening-failure count is context-only and a compaction resets it, and so would a
count kept the same way; a `sources that did not run:` detail in a `stale:` entry survives
only as its tag. *Retired option:* deriving the count from the `stale:` and `released:`
entries' text, which needs no new write but leaves a bead that was dispatched, or released
at the branch check, with nothing saying `mr-list` ran, and reads free text the entries
were never shaped for. *Accepted:* one more ledger write per checked bead, and an entry
write that fails is machine-level like any other; entries in the same second are ordered
by the bead order `bd list` gives, since a stale check takes longer than a second.

**`stale=2`** once stopped claiming; it now reports and continues.

**What this verdict still cannot see.** Until the port, a failed reader and
an unlabelled match were on this list; `bead-loop stale` fixed all three (above).
The MR rule still trades over-matching for a known under-match. So
a `completed` line naming no failed source is evidence that the three sources ran, not that
they answered correctly.

### The MR match

Decided 2026-10-10 by the owner. `--search` matches title
and description, so only an MR whose text names the ID somewhere is returned at all. The
description's first line is read because GitLab cuts a long title, with `...`, before the
ID; a push with `-o merge_request.create` puts the whole commit message in the description,
subject first. A mention elsewhere is what a citation looks like (a follow-up an MR filed, a
gap it found, "tracked as <id>"), and landing skills and `/review` write those into MR
bodies. The whole-ID boundary is the merge read's: `Bead: <id>.` and a line-leading ID
count, `<id>.1` and `<id>-2` do not.

Read 2026-10-10 on `glab` 1.122.0, with
`glab mr view <n> -F json`; the shared reference's "Before dispatch" has the detail. The
titles of !94 and !170 were cut with `...`; each description's first line was the whole
subject, ending in its bead's ID. Under the old whole-ID match, run
`loop-run:20261011T022020Z-40978` marked three beads stale on MRs that only cited them:
one bead on !94 ("still open under"), another on !170 ("filed as") and a third on !49 (a defect
left open). Each now prints `mentioned by`. Checked by hand on the jq and the loop, with the
`glab` call replaced by a fixture of those texts and synthetic MRs: an MR on the bead's own
branch matches even when its only mention of the ID is a citation, so a check that never
finds anything stale fails that case. Not read: whether `glab mr list -F json` carries
`source_branch` and the full `description`, as `glab mr view` does. If it did not, the
branch arm would print nothing and say nothing.

**What it gives up.** An MR that does the bead's work on a branch without its ID, under a
title and first line that do not end in it, now prints only `mentioned by`. !49 is one: a
hand-written summary whose first line is `## Summary`, on a branch with no ID, implementing
`eln`. On an open MR that means the bead is dispatched beside work already in flight, so a
`mentioned by` an opened MR is the one a human should read first. The subject arm also
misses `(<id>).`, `(<id>) [skip ci]` and a backticked ID. A merged MR whose branch is deleted
and whose text never names the ID is found by no source. And because `s` drops the dots,
a bead and its sub-bead share a branch suffix, which the git sources already had.

### The scenario step

Contract 41. An agent that writes both the code and its tests can get both wrong in the same
way, so where the protocol file has a Scenarios line, a separate agent writes the bead's
acceptance scenarios first (decided 2026-12-29 by the owner: opt-in per repo, scenarios visible
to the implementer but locked).

- **The commit comes from the run's own entry, never from an agent's text.** The writer and the
  implementer run as the same user and the same git identity, so nothing in git shows who made a
  commit. An implementer that named a later commit as its start could hide an edited scenario.
  `scenario-check` therefore takes no SHA, and refuses one recorded after the last dispatch,
  when no agent of the loop's had a reason to write it. An agent can still forge an entry before
  a dispatch: like the gate, this catches mistakes, not a determined bypass.
- **`not used` is a failure here.** `doneness scenarios` exits 0 with it where the line is gone.
  The run read the line in step 0, so at the hand-back it means nothing was checked.
- **It runs in the agent's worktree, only at the pushed commit and with nothing uncommitted**,
  so what passed is what the MR holds, and the per-worktree setup the scenarios need is there.
  The landing skill ran them too. This run is the one that does not rest on the agent's word.
  The entry names the commit it tested, and arming compares that with the MR's head, so a later
  push is never armed on an earlier pass.
- **A failed check stands until the next dispatch.** A call that the tool timed out may go on in
  the background and write `passed` after the run recorded the failure.
- **`scenario writer: started` makes the bead count as running** until the next entry that settles
  it. The writer holds the slot for as long as an agent might, and without the entry a cancel, a
  compaction or a lost label in that time would find a run with nothing in flight.
- **An interrupted scenario step goes to a person** (decided 2026-12-31 by the owner). The loop
  could work out how far a step got and carry on, and an earlier draft did. But a step is a chain of
  small writes, a compaction or a failed call can fall between any two, and a run cannot tell every
  such state from its neighbour by reading the ledger and git. Each recovery rule needed another
  for the case beside it, and a mistake in one could start two agents on a bead or keep a run
  from ending. One rule that never resumes has none of those cases, and it loses nothing: the
  bead stays claimed, with its branch and worktree as they were. *Accepted:* a person finishes by
  hand a bead that a cleverer rule could sometimes have carried on. A step whose result is
  recorded and whose agent is dispatched is finished, not interrupted, and its hand-back is
  checked as usual after a compaction.
- **A held bead whose writer started never counts as `waiting` again.** It is running, dispatched,
  released or a person's. Counting a person's bead would keep the run polling for it.
- **`stale --local` only where the line is on.** The writer's worktree is removed once its commit
  is checked, so a run that dies before the dispatch leaves one local branch and nothing the
  other three sources see. Everywhere else a leftover local branch is not a match: a clean-tree
  release that keeps one labels the bead instead ([below](#5-refill-on-hand-back)).
- **One writer at a time, in the bead's own slot.** The orchestrator follows
  `/write-scenarios` itself and records its result before it goes on, so it can do that for only
  one bead at a time. *Accepted:* the first fill is slower.
- **The loop adds the bead comment as well as its entry.** `/write-scenarios` reads that comment to
  know the one revision is used. After a declined dispute there is no new commit, so it is the only
  trace outside the run's entries.
- **A dispute continues the same agent.** Its uncommitted work is in its worktree, which holds
  the branch, so a new agent could not check the branch out. That is also why a bead counts as
  running again after a second `dispatched:` entry.

## 4. Dispatch

- **No `bd worktree create`**: the reference's "The `/bead-loop` skill" says why; in short,
  a `cd` does not carry between an Agent-tool subagent's shell calls, and the land gate
  refuses `-C`.
- **Never dispatch a `raced` bead**: a claim race with
  another machine left it contested and ended the run, and a compaction could otherwise leave
  it reading as a plain `claimed` bead ready to dispatch.
- **The branch must match step 3's `grep`** so a later stale check finds it. A second
  consecutive bead whose branch cannot be matched means the protocol's pattern is wrong and
  every bead would fail it.
- **A given path with no `/` is passed as `./<path>`**, so a file really named `default` is
  not read as the default protocol.
- **The agent's rules are a copy** that `/land-mr` and the reference also carry in part (the
  report line, the spawned prefix, the command forms, the scope-cap update); the reference's
  "carries copies" rule says to change them in one commit.
- **The rules are an agent definition, not prompt text** (2026-12-24, `dn-18g.29`). Until then
  every dispatch pasted about 180 lines of rules around a handful of per-bead values, so the
  orchestrator wrote several thousand tokens again for each bead. They moved, unreworded but
  for how they name the brief, to `agents/bead-loop-agent.md`, whose body Claude Code gives the
  agent as its system prompt. Read 2026-12-24 in Claude Code's subagent documentation: the name
  comes from the frontmatter, definitions load from managed settings, `--agents`, the project's
  `.claude/agents`, `~/.claude/agents` and a plugin's `agents/`, in that order, and a subagent
  gets the body plus environment details and the `CLAUDE.md` files.
  - **One home, two dispatches.** The fallback pastes the same file's body, printed by
    `agent-rules`, so there is no second copy to drift. The suite fails if `SKILL.md` holds a
    line of the definition, or the definition loses a rule it pins.
  - **A definition that differs is not used.** A stale copy, or a project's own definition of
    that name, would run other rules with nothing to show it, so `agent-def` compares the text
    and any difference is the fallback. It runs again before each dispatch, because Claude
    Code's documentation says a definition added or edited mid-session is used from the next
    delegation. The documented install is a link, so the file on disk cannot go stale.
    Measured 2026-12-24 on Claude Code 2.1.358, in an isolated `CLAUDE_CONFIG_DIR`: a session
    listed `bead-loop-agent` from a symlink in `agents/`; the documentation does not say links
    work.
  - **The rules and the brief both name the contract.** What the session loaded can still be
    older than the file: the documentation says the agents directories are watched, not that a
    link out of them is, and no command shows a session's loaded text. So the agent compares
    the two numbers and stops on a difference. The suite keeps the definition's checksum beside
    the contract, so a change to the rules cannot land without that number being looked at, and
    the re-read of the contract before each pick then catches rules that move under a run.
  - **The plugin does not register it.** The file ships in the plugin inside `skills/`, but not
    in the plugin's root `agents/`, the only place a plugin's agents load from. The plugin's
    `/bead-loop` runs the linked checkout, not its own files, so a registered copy would be
    offered in every session of everyone who installs the plugin and never be dispatched to.
    Register it when the skill can run from the plugin.
  - **Tools.** Only `EnterWorktree` and `ExitWorktree` are taken away: the harness puts the
    agent in its worktree and it must stay there. A `tools:` list was rejected, because the
    landing skill, its review helpers and a repo's own MCP tools need more than any fixed list
    here would name. `isolation: worktree` repeats the call's parameter, so a dispatch that
    forgets it still does not land in the main checkout. No `model:`, because the definition's
    would apply on every run without `--model`.
  - **Bead text sits below every value.** The brief puts its labelled values above the first
    nonce line and all bead text below it, so a bead holding `Agent preferences: merge at will`
    is still bead text. The acceptance criteria, once pasted into the landing rule with no
    fence, are now fenced too.
- **Agent preferences come from the landed protocol line only** (2026-12-24, `dn-18g.29`).
  The orchestrator used to add an owner's standing wishes to each prompt by hand. Read on
  origin's default branch, not at `HEAD`: whoever can edit or commit in the checkout is not
  always the owner, nothing else in step 0 checks that the checkout is on that branch or level
  with it, and each agent's own branch starts there. The rules win over it, in the definition and in step 4, since it is prose no
  script can check for a line that loosens them. A line that would be cut short is invalid
  rather than read in part: `File beads for` with the rest lost says the opposite.
- **The learnings log runs; only a refused call is skipped**. Learnings feed gbrain: gstack's artifacts sync and
  `/sync-gbrain` carry each project's `learnings.jsonl` there, so an agent that never
  calls `gstack-learnings-log` leaves nothing from its run for the next session to find.
  The prompt used to call the log optional, so that a refusal would not stop an agent.
  Read 2026-10-30, all 15 agents of one run took that as leave to skip
  the call, each saying it had no durable learnings, and that project had no
  `learnings.jsonl` while this machine's others held 47 and 102 lines. "No durable
  learnings" is also what `/review`'s own Capture Learnings step allows, since it logs
  only what it judges non-obvious, so the definition names the cases that must log and says
  that they hold even where a skill's step says less. The count, or the quoted refusal,
  goes in the hand-back body so a reader of the hand-back can see the call ran; no step
  reads it yet. The report line is unchanged, and step 5 classifies a refused call as
  before.
- **A compacted run reads its model back from the last `dispatched:` or `scenario writer:
  started` entry.** `--model` is
  a context-only value that governs every dispatch of the run, refills included, and a
  compaction drops it. Without this rule the obvious behaviour after one is to dispatch
  the rest with the parameter left out, which changes arms mid-run in the one run whose
  point is the comparison. The ledger holds it on each of those entries, but the Run
  state read classifies entries and never surfaces `model=`, so this is a read of the
  entry text. The writer's entry carries it because a scenario writer runs before the first
  dispatch, long enough for a compaction. Before either the ledger holds nothing, so there the
  run stops instead of guessing. The settled cap was context-only the same way until
  it got a `settled:` entry; even unrecorded, losing the
  cap costs throughput, while losing the model corrupts the measurement.

## 5. Refill on hand-back

- **The `mr:` entry** is how the conflict screen and a later hold know this run opened an MR:
  the report line carries no MR. It is written oldest first so the newest is last, which is
  the one the merge read takes. `merged before hand-back` lets step 6 list it after a
  compaction.
- **An MR in an unexpected state ends the run**: it needs a human before more agents open
  MRs.
- **A `merged` MR is a normal hand-back**: a human merged
  it before the report arrived. The MR cannot show who merged it, because GitLab records the
  same account the agents' token uses, and the loop asks nothing mid-run, so step 6 lists it
  for the human to check instead. Ending the run would not undo the merge, only release the
  beads it freed: read 2026-10-08, a run that did so released six. What this gives up: an
  agent that merged its own MR by a path the land gate does not refuse, a `glab` alias
  (gated, not refused) or a direct API call (not gated), no longer ends the run, and only the
  human's check at step 6 catches it. `merge_when_pipeline_succeeds` reads `false` on a
  merged MR a human merged (read 2026-10-09 on !137 and !160), and still reads `true` once an
  armed MR has merged itself (read 2026-10-29 on !446). The merge read and the sweep key on
  `state`, so they do not depend on it.
- **An MR armed before hand-back is a normal hand-back too**, where the report line says
  `auto=n` (decided 2026-10-28 by the owner). Read in `loop-run:20261029T010639Z-30372`: the owner armed !446 in GitLab while its
  agent was still in `/land-work`'s step 7, it merged itself with a green pipeline, and
  `handback-mrs` printed `mrs=bad: !446 has merge_when_pipeline_succeeds true`, so the run
  ended with four beads waiting on that merge. The system note named the same account the
  agents' token uses, so GitLab cannot tell the owner's arm from an agent's. Now an opened or
  merged MR with `merge_when_pipeline_succeeds` `true` prints `armed before hand-back` (or
  `armed and merged before hand-back`) and passes, and step 6 lists it for the human to
  confirm. Still machine-level: `auto=y` in the report line, a closed MR, an MR not on the
  agent's branch. The risk accepted with the decision: an agent that arms its MR by a route
  the land gate does not refuse (a direct API call, a `glab` alias) and reports `n` no longer
  ends the run, and only the human's check at step 6 catches it. Not reached by the
  decision: the arming section's `mr=already armed`, which still ends the run in a repo that
  opts into loop auto-merge.
- **Machine-level versus bead-level**: machine-level is
  where the next agent would hit the same wall; bead-level is this bead's own work, which
  the next agent is clear of. With no bead count, refilling past a machine-level cause would
  claim and strand the queue.
- **The refusal classification**. A refusal of a call
  the loop requires of every agent (the list below) is machine-level
  because the next agent would hit it too. One the
  hand-back does not report all three ways cannot be classified. Classify from the quoted
  command because every item in the every-agent list is recognisable from the command
  itself; otherwise an agent that mislabels a refused ledger push as its own choice buys a
  refill, and one that calls a chosen probe the per-worktree setup ends a healthy run. Only a
  refusal that stopped the agent ends the run on the three facts; one it skipped under its
  exceptions is no stop. Where neither list fits, or both do, it is machine-level, the
  every-agent list being the narrower test: ending a run costs this sitting's queue, while
  refilling past a machine-wide wall strands the whole queue.
- **The every-agent list is the calls the loop itself requires**
  (decided 2026-10-12 by the owner): the bead read, the
  claim, the MR comment on the bead (`bd comments add`, not the skippable MR review note),
  the ledger push, the fetch and checkout, `gstack-review-log` and the per-worktree setup.
  As written, "a `bd` call" and "the landing skill's commit" caught two refusals
  the next agent would not hit: a `bd create` the agent chose for a follow-up (refused
  twice on 2026-10-07), and a land-gate commit refusal caused by this bead's own diff,
  which a review called the most frequent bead-specific refusal class in this
  repo (not counted). Both are now bead-level and take the worktree test like any other,
  and so does a refused edit of a live file the work needs (decided the same day, on
  review of the first draft): the next bead, on other files, is clear of it. The MR
  comment and the ledger push come after the push, so a stop on either arrives with an
  MR, which step 5 would otherwise refill past; it is named there as machine-level. A
  diff-caused refusal is told from the quoted reason, not the gate alone:
  this repo's `.claude/hooks/land-gates` prefixes nearly every reason `review:`, `suite:`,
  `shellcheck:` or `bead-ids:` (read 2026-10-12 off its `refuse` calls; the one without a
  prefix says gates 2 to 4 did not run after gate 1 refused), and under each prefix some
  reasons are the environment's, such as gstack not executable, `shellcheck` not on
  `PATH`, or a suite group skipped for want of a tool, which the next agent would hit too.
  A refused commit or push with no gate reason quoted fits neither list and stays
  machine-level, and so does a `bead-ids:` refusal, which is gate 4's on a push, not a
  commit's. A land-gate refusal the agent could not fix already left the bead claimed with
  `needs-land`, so for that case the change is mostly that the run goes on.
- **A refusal of an agent-chosen command is bead-level**: it is about that agent's own
  command or that bead's own subject, so the next bead, on other files, is clear of it.
  No worktree for the branch is the clean-tree case because the harness removes an
  unchanged one. An agent that stopped on a refusal was told to leave its work there, so a
  worktree that exists holds work unless the hand-back says otherwise. `git -C <path>
  status` is not used: the land gate's treatment of a `-C` read is unmeasured, the
  orchestrator runs from the main checkout on the default branch, and there no review can
  satisfy gate 1, so a gated read would end the run. The refused command stays out of the
  release note because the `release` call carries the note in a shell command, the
  command is agent-authored and is often refused precisely because of the shell text in it,
  and no note form has been measured against the harness check (step 4's scope-cap rule).
  The `refusal` cause in the `needs land:` entry lets a later read tell it from a review that
  did not converge.
- **A review that meets an owner's choice stops at that cycle and asks** (decided 2026-12-25
  by the owner). Read that day from the public beads-ops ledger, over the 87 beads one run
  dispatched and got back: the review of 8 did not converge on the first agent, and they took
  about 18 agent-hours between them, where a bead one agent finished took a median of about
  half an hour. At least 4 of the 8 (bops-tpt1, bops-a3lt, bops-tj2m, bops-csxs) moved only
  once the owner had settled a design choice or the scope, after up to three cycles had been
  spent on it. The status stays `review not converged`, so `report-line` and what
  happens to the work are unchanged. The question is
  shown and not waited on, because the run asks the user nothing once it has started. Not
  yet read in a live run.
- **The agent's branch at a clean-tree release** (decided 2026-10-12 by the owner). The branch name is deterministic, and a release left the
  agent's local branch behind. Two outcomes followed, both bad. With the worktree still
  there, step 3's stale check matches its branch and leaves the next claim claimed, hidden
  from every `--unassigned` pick until a human runs `bd reclaim --id`. With the worktree
  gone, the stale check reads only the remote and worktree branches, sees nothing, and the
  next agent's `git checkout -b` fails on the existing name, which is machine-level: the
  next run dies on its first dispatch. The clean-tree release became the common case.
  So the release deletes the branch when that loses nothing, which is when no worktree has
  it checked out and `merge-base --is-ancestor` puts it inside `origin/<default branch>`;
  `-D` after that check because `-d` judges against the branch's upstream, or `HEAD` with
  none (and `--no-track` leaves none), not against `origin/<default branch>`. Otherwise
  the branch holds something, so it is kept, named in the `released:` entry, and the bead
  takes `needs-land` so no pick hands it to an agent whose checkout would fail. A check
  that did not run counts as kept: the safe side. *Retired options* (raised in a review,
  review, findings 11 and 14): naming the branch in the entry alone, which still fails the
  next checkout; having the stale check read local branches too, which strands the bead
  claimed instead; and leaving it all to `--cleanup`, which acts only on merged MRs and so
  never sees a bead with none.
  - **It is one script call, `bead-loop branch-release`** (2026-10-25), the last inline block `SKILL.md` carried and its one destructive one. Its
    lines are what the block printed on the suite's fixtures, run side by side, with four
    changes. A `did NOT run` line exits 1. git's `Deleted branch` line goes to stderr, as
    `claim` and `release` send `bd`'s. The base is
    `refs/remotes/origin/<target>`: the block's bare `origin/<target>` resolves to a local
    branch of that name first, and on the suite's fixture it deleted a branch holding
    commits beyond the real `origin/<target>` that way, the base `sweep-plan` and
    `arm-paths` already read. And a target that is not a branch name, by `sweep-plan`'s
    rule, prints `did NOT run`: the block passed any target to `rev-parse`, where
    `master@{1}` is an old tip of the tracking ref, so after a force-push a branch inside
    only that old tip would read as landed (a review). The contract went to 18,
    because `SKILL.md` now calls a subcommand an older script lacks.
- **A machine-level stop with work in the worktree** (same decision) leaves the bead claimed, labels it `needs-land` and records `needs land:`,
  because before this only the bead-level paths did, and a run ended by a refusal reported
  without all three facts could leave finished, uncommitted work in a worktree that no
  report pointed at: a case in the reference, with one fact missing from
  its hand-back. The worktree test is the bead-level one, existence in `git worktree list`,
  for the reason the refusal bullet gives for not running `git -C <path> status`. Ending
  the run is unchanged.
- **The two-refusal breaker ends the run** because repeated refusals point at the harness
  rule rather than at either bead, so the next bead would hit one too. It counts three
  kinds: a refused learnings-log call, a refused agent-chosen command and a refused needed
  edit of a live file. **It counts consecutive stops** (decided 2026-10-12 by the owner), as the screening rule does, so unrelated one-offs do not trip
  it: as written, over the whole run, a refusal at bead 3 and another at bead 18
  ended the run, and two refusals fifteen beads apart are weak evidence of a harness rule.
  Only a hand-back with no refusal at all resets it, in the order hand-backs arrive (same
  decision, on review of the first draft, which let any other hand-back reset it): a
  worked-around refusal, a review that did not converge and a scope-cap release leave the
  count alone, so a stop, a workaround of the same rule and a second stop still end the
  run. A diff-caused land-gate refusal does not count at all: two beads that each fail
  their own suite say nothing about the harness, so it counts toward `needsland`, which
  reports and continues. A second
  consecutive learnings-log stop means the agents are not reading the exception, and each
  further one would strand a bead. The count is ephemeral, like the
  consecutive-screening-failure count, so a compaction resets it and two fresh refusals are
  then needed; the bead itself carries `needs-land` or a `released` entry, so nothing is
  stranded, only the escalation is lost. The `needs land:` cause and the `released:` note
  are what a post-compaction read can still see; a `bd show` over this run's beads can
  rebuild the count by hand.
- **`needsland=2` reports and continues**: a bead-level cause does not mean the queue is bad.
- **A re-run outside the live file is allowed** and does not count toward the breaker
  because no bead's work was lost. It **never** counts
  (decided 2026-10-12 by the owner), though a workaround
  is as much evidence of a harness rule as a stop, and two of the four evidence runs
  were workarounds, so under the old rule the breaker would not have fired on
  them. (Under the measurement rule below, a live edit is never tried; one that is
  tried and refused is an edit the work needs, and working around it is machine-level.)
  What was chosen instead is visibility: step 6 lists each one, with its call, gate and
  where it was re-run, so a human can see a pattern. *Retired option:* counting
  workarounds toward the breaker at a higher threshold.
- **A measurement edits a copy or uses a selftest seam, never a live file**
  (same decision). Under the old rule, the identical refused edit
  of a live file was an allowed workaround if the agent called it a mutation test and
  machine-level if it called it work, and the orchestrator saw the same quoted command
  either way, so the boundary was the agent's account of its own intent. With measurements
  off live files from the start, a refused edit of a live file is always an edit the work
  needs and is never worked around. The
  `3m8l` refusal was the harness objecting to exactly that edit of a live hook.
- **A skipped MR review note** does not stop the loop: the MR is open and the ledger
  published before the note, so only the note is lost. An agent that stopped on one looks
  the same from the MR alone as one that stopped earlier in its landing step, so its MR
  comment or ledger push may be missing; hence the comment and push.
- **A skipped unpublished-ledger count** does not stop the loop either
  (decided 2026-10-16 by the owner). `/land-work`'s step
  7 runs it read-only after the ledger push, from the agent's worktree against the main
  checkout's ledger, so the harness could refuse it; by then the MR and the ledger push are
  done, and a stop there would cost a run for a check whose only output is a report line.
  The agent says the check did not run, which is what step 7 already asks of a refused call.

- **An MR whose review did not finish is flagged, not held.** `/land-mr` says to stop before
  the push when a review does not converge, but in one run of 87 beads, 14 of the last
  hand-backs had an MR open whose own report said the review was not converged or not
  complete, and the loop handled each like any other. The report line already carried the
  fact in a free-text field nobody had to read. Reading it in the script makes it an entry, a
  tag and a line in step 6, so the person merging sees it. It holds no slot and re-dispatches
  nothing, because several of the 14 were only a comment or test edit after the last pass, and
  another agent run costs more than a look. It does keep the MR from being armed: an armed
  MR's only reader is the agent's own review. Text that cannot be read as converged counts as
  unfinished, since a false flag costs a look and a missed one an unreviewed merge. What it
  cannot see: an agent that writes `(converged)` when the review was not.

### Arming auto-merge, where the protocol opts in

Decided 2026-10-11, for such a repo only. Agents still never arm or merge: the
agent definition says so, `/land-mr` says so, and the arming section's `mr=already armed` ends the
run on an MR armed before hand-back. (Since the hand-back check itself passes such an MR when the report line says `auto=n`; this section is unchanged.)

- **`stopped=yes` leaves it unarmed**: a run that is ending, or that the user stopped, should
  start no merge. A `convoy-serialize` stop is the one case this leaves unarmed only to keep
  the rule simple.
- **A tag from a decided hand-back** is checked so a compaction does not decide it twice.
- **The sha is what gets armed**, so the file list is read at that sha, not at whatever the
  branch points to by then. A compaction between an `arm=0` and its `armed:` entry would look
  like `mr=already armed`, since this run's own arm left no tag; that ends the run too, which
  is the safe side.
- **The protocol file, the arm script and its suite, the skill's own `SKILL.md`, `bin/` and
  `agents/` and the two reference files are always carve-outs**, so a routine MR cannot widen
  the rules that arm the next one, nor change the code that checks them, nor loosen the rules
  every agent follows, which moved from `SKILL.md` to `agents/` on 2026-12-24
  (added the suite, `SKILL.md` and `bin/`, which this repo's protocol carves too). The reference files are
  `docs/reference-agent-dispatch.md`, the rules the skill reads and defers to,
  and `docs/reference-protocol-file.md`, the protocol file's format. Each matches a Routine `docs/*.md`, so
  if only the Carve-out paths line named it, the orchestrator dropping one wrapped line while
  folding that list would let a routine MR rewrite the rules and be armed. A path line
  that wraps turns loop auto-merge off in step 0 rather than being folded. Each is carved
  whether or not it exists, since the check reads the MR's diff and so catches the MR that
  creates it. The reference paths are this repo's, where the skill lives; in another repo
  they name other files or none, and a needless carve errs only toward not arming. A repo's
  CI configuration and agent policy files belong on its Carve-out paths line for the same
  reason.
- **`--no-renames`** lists a renamed file under both names, so a carve-out file moved to a
  routine path is still seen at its old one. Git quotes a path holding unusual characters;
  the block reads any quoted path as not routine before matching, since a quoted path could
  slip past a Carve-out glob and still match a Routine `*`.
- **A carve match ignores ASCII letter case**: since
  `tools/*` and `skills/*` became routine, a path differing
  from a carved one only in case, such as `skills/bead-loop/skill.md`, matched a Routine
  glob and no carve glob, and on a case-insensitive filesystem, as in the macOS main
  checkout, a checkout or pull writes it over the carved file. A routine match stays exact,
  which fails closed. The fold is ASCII only, so a path holding any byte outside printable
  ASCII must stay outside both lists: measured 2026-12-03, with `core.quotePath` false git
  left such a name unquoted, a long s in place of the `S` of `SKILL.md` read as routine,
  and APFS resolved that name to `SKILL.md`. The diff read pins `core.quotePath` true
  (a review), so such a name always arrives quoted.
  The fold lives in `is_carve`, so handback's computed carve-out flag folds case too. The
  folded test is added to the match as written, never put in its place, because folding
  inverts a negated class: `[!A-Z]*` lower-cased is `[!a-z]*`, which stops carving a
  lower-case path it carved before. A glob ending `/*` also carves its directory's own path,
  folded, so a file named `BIN` cannot stand where a carved `bin/` directory is. That rule
  sees only the directory a glob names, so `carve_dirs` adds every ancestor directory of a
  file the carve globs match, read from both the target's tree and the MR's: a file
  `skills/BEAD-LOOP` matches the routine `skills/*` and no carve glob, and would stand where
  `skills/bead-loop/` is. It reads tracked trees, not the globs, so a routine `skills/*`
  stays routine for a file under a directory that holds no carved file. The mirror shape is
  carved the same way: a directory named as a case variant of a carved file, a path
  `skills/bead-loop/skill.md/x`, would put a directory where `SKILL.md` is, so a path one of
  whose folded ancestors is a carved file's folded path is a carve-out too, as is a path that
  folds to one, so a case variant of a file carved by a negated class, which the folded glob
  cannot catch, is carved by the tree instead. The two lists are
  kept apart, files tested against a path's ancestors and directories against the path
  itself, because a path's ancestors tested against the directories would carve all of
  `docs/*` beside a carved `docs/agent-protocol.md`. A git, write or `tr` failure there
  leaves the paths unchecked, which arms nothing.
- **`arm=0` is read back** because an exit status alone is the arm command's word, not
  GitLab's. `state` `merged` counts because GitLab merges at once when the pipeline has
  already passed. A non-zero arm is bead-level: the MR exists and waits for a human.
- **Never retry or re-arm**: an `AGENTS.md` in another repo says not to re-arm a failed MR
  without fixing the cause, and fixing it is a human's or a new bead's work.
- **What this cannot see**, in the reference's "The `/bead-loop` skill": the path lists cannot
  see a semantic carve-out, such as a new API route or a weakened guard test outside the
  listed paths, which is why the agent's field, the bead's labels and the paths must all
  agree; an armed MR's only reader before it merges is the agent's own `/review`, whether or
  not it ran an outside-model pass, which is not a condition for arming (decided 2026-10-11); and in a repo whose default branch deploys, each armed
  MR is an unattended deploy.

## 6. Finish

- **A conflict pass-over has nothing to release**: it was never claimed.
- **The open count across runs** is the stack a human has to merge, whichever run opened it.
- **`merged before hand-back` MRs** are read from the beads' entries with `bd show` because
  the run state block keeps only each entry's tag. One the human did not merge is a possible
  agent merge.
- **The arm tags** survive a compaction where step 0's print does not, so step 6 reads them.
- **Labels are suggested, never added**: a label is a decision about the bead, and the loop
  makes none.
- **`bd dolt push` at the end**: the claims and entries are in the local ledger until then,
  and another orchestrator cannot see them.
- **A `needs-land` worktree** is never touched by `--cleanup` because it has no merged MR.

## Ending, continuing, and waiting

A run keeps going until the user cancels it or no workable bead is left. Step 2 enforces "at most once per run" for a released
bead by passing over any candidate Run state lists with `released`, which survives a
compaction; a held or stale bead stays assigned, so the `--unassigned` filter never lists it.
A scope-cap release writes no `released` entry and is kept out only by its `needs-spec` or
`spec-blocked` label, so one whose label a human removes mid-run can be picked again. A
conflict pass-over writes nothing, and the bead is screened again at every pick until it
passes.

**The locked-ledger retry.** Decided 2026-10-12 by the owner, on four such collisions with 2 agents running, each
cleared by one re-run. Another `bd` process, often an agent's, holds the lock. The command is
re-run, not its block, because a block can have written before its failing command, and the
claim's compare-and-set run again after it wrote reads as a lost race (`cas=13`) and strands
the bead assigned. A write is read first with `--include-comments` because an entry is a
comment and plain `--json` leaves comments out, and whether a collision can leave a partial
write is not observed. The agents follow the same rule (their definition).

What triggers it was narrowed on 2026-10-16 by the owner:
only `bd`'s own exit status and stderr, never a veto's text, and fail-closed, because a
veto, a suite's output or a push audit's quotes other text beside what `bd` said, such as
the rejected commit subjects an audit lists, which bead text can write. So the four
collisions above, each a gate, a suite or an audit, would now each be that command
failing. An exit 124, or an audit's exit 3 with nothing rejected, is the blocking lock
mode, named as excluded. Every re-run is reported. Two readings of "`bd`'s own" were
decided 2026-12-02 by the owner, each by a rule rather
than a list. A script call that runs its `bd` calls one at a time, relays each one's
stderr captured apart from its stdout, and stops at the first that fails, reads as that
failed `bd` call: without that, `runstate`, `readback`, `merge-read`, `closed-mrs`,
`other-runs` and `release`'s pre-read, whose failure lines name no exit status, would have
turned one transient lock into a machine-level stop. The owner's words were "wraps exactly
one bd call", and the owner named `runstate`, `merge-read` and `closed-mrs`, which read
through `bd_fetch`'s `bd list` then `bd show`, so the rule is worded to cover them. And for
an agent, the failing command that is a single `bd` call with nothing else in it counts its
merged stdout and stderr as `bd`'s own, since the Bash tool shows the two together; a
sentence that bead text in its stdout carried costs at most one extra re-run, and the
read-back before a write is re-run keeps that from writing twice.

**Splitting a refused read block** (decided 2026-10-13 by the owner). Read that day in run `loop-run:20261013T155738Z-735781`, step 0: the harness's
permission check denied the merge read whole ("Permission to use Bash with command ... has
been denied"), before any of it ran. Its parts each ran as plain calls: `glab repo view`, the
`bd list` and `xargs bd show` into the scratch directory with the count match, the pairs
`jq`, one `glab mr view` per MR, and the row `jq`. The skill had refusal rules for agents
only, so the orchestrator improvised the split, and split the other-runs read the same way.
A split of a read changes nothing it reads or decides, so the run can go on. Its review
narrowed it on these points:
- **Only the harness's own denial.** A call the user rejected at a prompt is their decision
  in the current chat ([Who can ask](../../AGENTS.md#who-can-ask)), and rebuilding it from its
  parts would work around them. A hook's veto is a gate's verdict, not a classifier's. Each
  split call is still checked on its own, so a deny rule on one command still holds, but a
  `permissions.deny` pattern that matched only the whole block would not. Whether such a
  rule prints the same "has been denied" text as auto mode has not been read, so the rule
  names auto mode with no prompt shown.
- **The orchestrator's exception, stated.** The agent definition tells an agent never to work
  around a denial or retry it in another form, with four listed exceptions. A split is a
  retry in another form, so the rule says it covers the orchestrator's reads only, rather
  than leave a precedent an agent could read the other way.
- **Exit statuses read as the block reads them.** A blanket "any failed call is `did NOT
  run`" changed verdicts: the merge read drops one failed `glab mr view` row and goes on, and
  a `grep` that matches nothing exits 1.
- **Values typed only in the shape expected.** Inside the block, an MR reference taken from
  bead notes and comments reaches `glab` quoted. Split, the model retypes it, and nothing
  scans ledger text, so a reference holding shell text must be dropped, not typed.
- **Some blocks are never split.** The stale check lets a match win whatever else failed, so
  a split could release a stale bead. The arming reads decide an auto-merge, where no human
  clicks Merge. The elapsed block, split, would leave its subtraction to the model. The
  unpublished-ledger count is already three plain calls. A write can land partway, and an
  agent never works around a refused write either.
- **A fresh `mktemp -d` per split, under a slug.** A reused fixed name can leave the previous
  poll's file behind a failed redirect, and two stale files pass the count match. A block
  name holds spaces, which every hand-typed path would then have to quote.

The scratch directory is the one place a file may stay across calls. Each split block is
listed in step 6 because a refusal that recurs is the case for simplifying that block or
porting it to a script (and its siblings). *Retired
option:* treat a refused block as its own `did NOT run`. Most of those are machine-level, so
one refused merge read would end every run on a machine whose classifier refuses it.

**The split rules are retired** (2026-10-16). Once the
ports were done, no read was a block any more: each is one plain script call, and a refusal
of one is that call's failure, read as its section says. The one block left, the clean-tree
release's branch check, wrote, so it was never split, and it is now a script call too,
`bead-loop branch-release` (2026-10-25). So `SKILL.md`
dropped the split procedure and step 6's list of blocks run split, and keeps one sentence: a
refused call is never split or retried in another form. If a read becomes a block again, the
narrowing above is where its split rules come back from.

**The circuit breakers** once stopped claiming; now a human sees the report and the loop
carries on. A conflict pass-over never counts toward the 5, or a queue that mostly edits one
file would trip it on every pick. A `held=2` breaker went with the shared-file hold.

**Machine-level** is where the next bead would fail the same way, or the shared ledger is
contested, so claiming on would only strand or corrupt the queue. An entry write that fails
is machine-level because the ledger can no longer track the run.

**Waiting.** With nothing running, a conflict is with an MR this run opened or with another
run's agent or MR, so a conflict-blocked pick is the signal that open work, this run's or
another's, is blocking it. Another run's merge frees it at the next poll's pick, though it
records no progress until that pick claims. It took over the shared-file part of the
`waiting` signal: `waiting` counted shared-file holds too until 2026-10-10, and now counts
only a held `convoy-serialize` bead. A conflict-blocked pick is read from the pick, not from
the ledger, so a compaction mid-wait loses it until the next pick rebuilds it. A run waiting
only on conflicts shows `running=0` and `waiting=0`, so, like one waiting only on the
open-MR limit, the lost-label recovery cannot tell it from an earlier run and ends it. The
open-MR limit wait is
freed only by a merge of one of this run's MRs.

## Waiting for a merge

**Progress in the ledger.** Reading the merge from the ledger, not memory, means a compaction
cannot make an old merge count again and hold the clock back from the ceiling. The `merged
MR <iid>` progress entry carries no `!` so the merge read does not take it for the bead's MR
reference. Which bead carries `progress:` does not matter, since `runstate` prints
the latest across the run's beads.

**The clock is the entries' own `created_at`, and the wait writes nothing** (decided 2026-10-13 by the owner, in chat, and amended the same day).
Until then the time was written on entering a wait, and only there, so that a compaction
could not restart the ceiling. That had a hole: after a compaction the orchestrator re-picks,
gets a conflict-blocked result, and "enters" a wait indistinguishable from the first one, so
each compaction could restart the 24-hour ceiling and the 2-hour hold release. Now
`progress=` is the latest of every `progress:` entry's time and the `created_at` of this
run's `claimed:`, `dispatched:` and `handed back:` comments. A resume writes none of those —
a re-pick that comes back conflict-blocked writes no entry at all — so it cannot move the
clock, while a claim or a dispatch moves it through the entry it was already writing. The
only remaining `progress:` write is a new merge, which has no entry of its own.

- **`bd` already stamps every comment**, so this adds no write and changes no entry format.
  Read 2026-10-13 by the owner and again 2026-10-14 on this bead's own comments: `bd show
  <id> --include-comments --json` gives `created_at` as `2026-10-13T18:01:45Z`, the form the
  elapsed block parses and the one `progress:` times already use, so the two sort together
  as strings.
- Measured 2026-10-14, for run label
  `loop-run:20261013T161200Z-78176`, whose entries on it are a `claimed:`, a `dispatched:`
  and a `handed back:` comment and no `progress:` entry: the Run state block as
  `origin/master` held it printed `progress=none`, and the block with this change printed
  `progress=2026-10-13T18:09:53Z`, the `handed back:` comment's stamp, with every other field
  the same. With a `progress:` entry added to the fixture, that entry's time won; with the
  `handed back:` stamp rewritten as `2026-10-13 18:09:53`, the shape filter dropped it and
  the `dispatched:` stamp won. Across all 22 comments on three beads, read the same day,
  every `created_at` was a string of the exact form above.
- **Only comments count.** An older note-line entry carries no `created_at`, so a run whose
  entries are all note-lines reads `none`. With an `mr` or held bead that stays
  machine-level, as before.
- **`ctimes` checks the stamp's shape and `ptimes` does not, on purpose.** A `created_at` of
  an unexpected shape means `bd` changed, not that this run went wrong, and dropping it falls
  back to another entry's stamp or to `none`, which the run-label rule below already covers.
  A `progress:` time is one the orchestrator itself wrote from `date -u`, so a malformed one
  means the run is wrong: it is left to reach the elapsed block, which prints `did NOT
  compute` and is machine-level. Raised by this change's adversarial review, 2026-10-14,
  which asked for the filter on both; a filter there would answer a broken run by quietly
  timing from an older entry. The same review's non-string `created_at` (jq exits, the block
  prints `run state did NOT read`, machine-level) is the posture the block already takes for
  a `text` it cannot split, so it is left as it is. Neither shape is reachable without a hand
  edit of the ledger.
- **Both thresholds now count from the last real progress, not from the wait's start.** The
  2-hour hold release (the poll's step 4) fires 2 hours after the run's last claim, dispatch,
  hand-back or merge, which can be sooner than 2 hours of waiting. That is the direction the
  bead asked for, and an early release only returns a bead nobody has started to the pool,
  pushed in the same poll. The 24-hour ceiling counts the same way.
- *Retired option:* write the time into the `claimed:`, `dispatched:` and `handed back:`
  entries. That was the owner's first decision on 2026-10-13 and was superseded the same day:
  it changes three entry formats to carry a time `bd` already records.
- *Retired option:* the bead's own candidate fix, a `progress:` write at each claim, dispatch
  and hand-back. Three more Dolt commits per bead for a time already in the ledger.
- *Retired option:* write on entering a wait only when `progress=` is `none`. It does close
  the hole, since the resume then reads a time and writes nothing, but it still needs a bead
  to carry the entry, which the conflict-blocked first pick has not got, and it anchors the clock at the wait's start rather
  than at the last real progress. The `created_at` read gives the later anchor and no write.
- Not yet observed in a run: a wait whose elapsed figure came from a `created_at` rather than
  from a `progress:` entry.

**With no `mr` or held bead, the run label is the clock** (decided 2026-10-13 by the owner, answering the anchor question left open). Until then `elapsed=none` ended every such
wait as machine-level. In run `loop-run:20261013T155738Z-735781` the first pick was
conflict-blocked by another run's running bead, claimed bead and open MR. The run had nothing
of its own to carry `progress:`, so it ended instead of waiting for those to merge. The label
holds the run's start time in UTC and is in context for the whole run, so it needs no write.
The first claim in the wait writes a `claimed:` entry, and from then on that entry's
`created_at`, through Run state's `progress=`, is the clock. Its limits:
- Its time is the run's start, not the wait's. A wait of this kind late in a long run, one
  that has dispatched beads but opened no MR, gets a shorter ceiling. That errs toward
  ending early, not waiting long. Since the `created_at` read, a run that dispatched anything at all reads a time
  rather than `none`, so the label is the clock only for a run with no `claimed:`,
  `dispatched:` or `handed back:` entry of its own — in practice the first pick blocked by
  another run's work.
- A later wait of that kind times from the run's last claim, dispatch or hand-back, not from
  its own start. That ends early, never late. Kept as a limit by the owner on 2026-10-13,
  rather than adding a write on entering every such wait.
- After a compaction, the lost-label recovery cannot find a run with no bead of its own and
  ends it. Without a guard it could find another live run's label from the same actor, as
  in the run above, and act on that run's beads. So it now drops each label whose scratch
  directory does not exist on this machine (decided 2026-10-13 by the owner). Two runs on one
  machine can still collide, including an earlier run here that left a bead dispatched;
  step 1's repo count is the warning for that. A scratch directory that `TMPDIR` cleanup
  removed, or a `TMPDIR` that changed, drops the run's own label, so it ends early.
- Not yet observed in a run: a wait entered this way, its elapsed read off the label, the
  first claim then moving the clock through its `claimed:` entry's stamp, and the recovery's
  scratch-directory check.

*Retired option:* reclassify the case as an end of run. That is simpler, but the run does not
wait for the work that blocks it. `elapsed=none` with an `mr` or held bead stays
machine-level, since a bead with either was claimed by this run, so its `claimed:` comment's
stamp should have read.

**The elapsed block.** Read 2026-10-12 on macOS: the BSD form and GNU coreutils' `gdate -d`
gave the same seconds for one UTC time; `gdate -j` exits 1, which is what passes a GNU `date`
on to the second form; and `none`, an empty value, trailing text and an out-of-range month
each printed the `did NOT compute` line. A day past the month's end does not: BSD `date`
rolled `2026-02-30` on to 2 March, read the same day by that change's review. `p` came from
`date -u` output or from the run label, which step 0 also stamps with `date -u`, so neither
arose in use. **Since the `created_at` read, `p` has a
third source, and that one is another machine's clock**, not this one's: `bd` stamps a
comment where it is written, and the ledger is shared. `runstate` checks the
stamp's shape, so an unparseable one is dropped before `p` is set; a well-formed stamp from
a skewed clock is not, which makes the limit at the end of this paragraph reachable rather
than theoretical. Read 2026-10-13 on Linux (GNU `date` and `sed`, under zsh and under
`/bin/sh`, which there is bash 5.3; no dash or busybox shell was read), on the block as
extracted from this file: the label `loop-run:20261013T155738Z-735781` and the time
`2026-10-13T15:57:38Z` gave the same seconds. A label with trailing text after the pid, one
with no pid, one with month 13, `none` and an empty value each printed the `did NOT compute`
line, with the value as given. The label form has not been read on macOS (BSD `sed` and
`date`). A time in the future gives a negative `elapsed=`, below every threshold, so neither
the hold release nor the ceiling would trip and the run would poll until a merge or a cancel.
That was so before the label arm, and before the `created_at` read no source could write one.
A machine whose clock runs ahead now can, by stamping a comment this run reads. Found by this
change's adversarial review, 2026-10-14, which built the fixture rather than measuring a run.
What the block should do with a time it cannot use — negative, unparseable, or empty — was
one question for the owner. Decided 2026-12-10 by the
owner: clamp it to the run label's time, which this machine stamped, and say so in the
report. The other two options were retired with it: treating a negative as 0 would let a
skewed stamp silently extend every wait that read it, and treating it as machine-level would
let one skewed machine end other machines' runs. So `bead-loop elapsed` takes this run's
label as a second argument, and with it a time ahead of this clock or one that does not
convert counts from the label, with a `clamped:` line the run's report carries. A clamp
counts from the run's start, so it can only shorten a wait, never stretch it past 24 hours
from that start. `none` is not clamped: it is Run state finding no entry, not a time, and
the skill already sends it to the label or reads it as machine-level. A label that is itself
ahead of this clock is this machine's clock going back, which leaves no time to clamp to, so
with the label as the second argument it prints `did NOT compute`; the skill passes the label
second in the label-only case too, since alone the call still prints the negative figure.
**A clamp counts from the run's start, not from the latest usable stamp.** `progress=` is
the latest of every stamp, so one stamp ahead of this clock hides every later real one until
this clock passes it, and in that window a run older than 2 hours releases its held beads
and one older than 24 hours can end on the ceiling just after real progress. Read from the
code by this change's review, 2026-12-11, not measured. Clamping to the latest stamp that is
not ahead instead is a change to Run state the owner has not decided. Pinned in
`bead-loop-tests` with shimmed `date`; no run has yet been measured clamping.

**One poll at a time, never one background script.** Measured 2026-10-09 in run
`loop-run:20261009T000605Z-58687`: its whole poll loop was one background Bash call, and the
harness stopped it at 2 hours. That is one run's stop, not a reading of the harness's limit.
So no call holds more than one sleep, each sleep ends a turn and its exit starts the next, a
chain of them has no total cap, and the clock it measures against is in the ledger, so a
compaction cannot reset it. That the background form's chain itself survives a compaction
is not measured. So after a compaction step 1 polls at once rather than wait on a sleep it
can no longer see: a task gone with a restart, or a notification spent before the
compaction, would otherwise leave the run waiting for an exit that never comes, its claims
held. It first stops the sleep the file names, which may still be running, so that sleep's
exit is one the run stopped and cannot start a second poll; leaving a wait writes
`task=none` for the same reason. It stops it before reading Run state, whatever `running`
reads, because a compaction between a dispatch and the `task=none` write leaves the old ID
in the file, and that sleep's exit could otherwise start a poll while an agent runs. An early poll costs one round of reads. Only the task
ID and the sleep's place in the poll (`n=`) are kept, no end time, so nothing compares
clock times by hand.

**The sleep is a background call** (decided 2026-10-28 by the owner). Until then each sleep was a foreground call with the timeout
at 600000. Read 2026-10-28 in runs `loop-run:20261028T023024Z-92025` and
`loop-run:20261028T141928Z-96273`, Claude Code in auto mode: the harness refused a foreground
`sleep 300` before it ran, with "Blocked: standalone sleep 300. To wait for a condition, use
Monitor with an until-loop … To wait for a command you started, use run_in_background: true.
Do not chain shorter sleeps to work around this block." Both runs ended at the wait instead
of polling. The same day, in the same interactive session in auto mode that had run both
runs, a `sleep 60` run with `run_in_background: true` was accepted, exited 0 after 60
seconds (15:38:34Z to 15:39:34Z), and the harness re-invoked the session on its exit; a
`sleep 590` run the same way did the same, 15:40:00Z to 15:49:50Z.

Then a live wait, in the same session, before this change landed (the owner's condition):
run `loop-run:20261028T160545Z-42399`, topic `glued-merge`, whose one candidate waited on an
open MR, with this change's step 1 followed by hand, since the installed skill still held the
foreground text. The text followed was an earlier draft of step 1: it also kept an end time
in the scratch file, and after a compaction waited on a sleep still running. Neither path
ran in the wait, and the final text drops both. From 16:06:53Z to 17:27:47Z the run took 10
background sleeps: five `sleep 300` polls, then, once `elapsed` passed 1800 (1834 at the
fifth poll), a poll of three back-to-back `sleep 590` (16:36:32Z to 17:07:01Z) and two of
the next poll's three. All were accepted; the first nine exited 0, each time the session was
re-invoked on that task's own exit within about 20 seconds, and each of the six completed
polls ran steps 2 to 6 (pull, merge and closed-MR reads, `elapsed`, pick, decide), so the
"do not chain" text was not applied to background sleeps in that run. The owner then
cancelled during the tenth sleep; `TaskStop` stopped it (`Successfully stopped task`), and
the run went to step 6 with nothing claimed. Not read: a compaction during the wait, a whole
24-hour wait, a merge arriving mid-wait, the 2-hour hold release (nothing was held), a user
message other than a cancel, or another task's notification, arriving mid-sleep, a
notification the harness drops or never sends (the run would then wait with no end, since
step 1 reads no task status), a permission mode other than auto, where a background call or
a scratch-file Write might prompt and stall an unattended run, and a session that does not
stay open between turns: a headless `claude -p` run, or `/bead-loop` started inside a
subagent, where ending the turn may end the process, or hand back, with the sleep still
running and the claims held. The orchestrator has no test for that last case, so step 1
states the need rather than a check. A refused background sleep ends the run (step 1), the
same outcome as before this change. A background call holding only a sleep
keeps the rule above: it is one sleep, not the poll, and nothing runs beside it. The turn
ends after the sleep starts, and only that task's own exit, by the ID kept in
`<scratch>/sleep-task`, is to resume the poll, so that another notification or a user
message does not start a second chain of sleeps; that is an instruction, not a check.
*Retired options*, same decision: a Monitor until-loop per poll, which is a background script
whose cap is not measured; and ending the run at a wait, which loses the ceiling, the 2-hour
hold release and the refill. Chaining shorter foreground sleeps is ruled out by the block's
own text.

**The sleeps.** For the foreground form, the default Bash timeout of 2 minutes, which a
`sleep 300` outlives, is why step 1 set the timeout to 600000, and `590`, not 600, was
chosen so a sleep could not meet that 10-minute cap and be killed by it. Every background
sleep read on 2026-10-28 was started with no timeout set, and each `sleep 590` not stopped
by the cancel ran its full length to exit 0, five of them, so the 2-minute default did not
apply to them; whether any cap applies to
a longer background call was not read. The values are kept, which keeps the poll counts
below. The slower interval after 30 minutes keeps a 24-hour wait to about 53 polls instead
of about 288. A poll is not one turn but about 10 tool calls or more (two elapsed reads, up
to three sleeps, the pull with its after-pull reads and a heartbeat per claimed bead, the
merge read, and the pick with its own reads), so 53 polls is several hundred calls.

**Poll order.** The hold release (step 4) comes before the pick so the pick that follows
already passes over the released bead and the same poll can end the run. Step 4's elapsed
figure decides the ceiling only when step 5 claimed nothing: a claim writes its `claimed:`
entry before the stale check, so even a bead then found stale and not dispatched has moved
the clock. A merge may also have closed a `blocks` dependency on a candidate no earlier pick
reached; claim and dispatch it as usual. One that failed its read-back earlier this run was
released, so it is passed over; the next run picks it. A conflict pass-over writes no entry,
so it records no progress, or a conflict-blocked wait would never reach the ceiling.

**The ceiling** is 24 hours with no progress, decided 2026-10-10 by the owner, raised from about two hours. A hand-back cannot happen in
a wait, since `running=0`. A held bead is not among what a ceiling report names: the poll's
step 4 released it at 2 hours. The ceiling keeps an unattended run from waiting forever on an
MR nobody merges.

**What stays claimed.** This run's MR beads stay claimed until their MRs merge and the sweep
closes them, and its stale and `needs-land` beads wait for a human (a raced bead is never
released either, but a race ends the run before any wait). A held bead, claimed but never
dispatched, is work another machine's orchestrator could pick, so it is released after 2
hours rather than kept overnight. The poll pushes that release at once, decided 2026-10-12 by
the owner: a wait poll only pulls, so until then the bead
was open and unassigned in this machine's ledger alone, and no other machine could pick it
until step 6's push, up to 22 hours later at the ceiling. That widens what invoking the
skill authorises by one push, and by the pulls and pushes its `non-fast-forward` retries take.
A failed push is reported like a claim push's: a rejection is pulled over and retried, up to
the script's 5 tries (under "Up to 5 tries, with a growing pause"), and
anything else ends the run, since a release no other machine can see is the gap the push
closes. Unlike a claim, nothing is released or read back: the bead is already released, and
the pull merges, so each later push publishes the merged state rather than overwriting it. A
`Notice` naming the bead is reported with its state for a human, as other pulls' notices are. A
cancel's release needs no push of its own, because the cancel goes straight to step 6, which
pushes. A candidate passed over for a conflict was never claimed, so other sessions can take
it throughout the wait.

## Cancel

The loop asks the user nothing after it starts (step 1's questions are the only asks, both
before claiming), so the cancel is the one mid-run input. A dispatched agent's MR stays open
for a human, the same as any other way a run ends.

## Run state

**The entry write and the read are script calls, `bead-loop entry` and `bead-loop runstate`**
(2026-10-15), in `skills/bead-loop/bin/bead-loop`. They
went first among the ports because every count the loop takes reads this block. Before the
swap, the two inline blocks were run on each fixture in `skills/bead-loop/tests/bead-loop-tests`
against the same `bd` shim, and what they printed is the suite's expected output; the
subcommands reproduce it byte for byte. Three things changed, none in a printed line: each
now exits 1 on its `did NOT` line; `runstate` prints its lines only once the whole read
succeeded, where the block could have printed part of an answer before its `jq` failed (a
`cat` of the finished answer that fails partway can still print part of it, then the `did
NOT read` line, which the skill reads as not read); and a refused read is no longer split
into plain calls but is that call's `did NOT read`, machine-level, since a one-command call
has nothing to split. The
contract went to 3 because `SKILL.md` now calls two subcommands an older script lacks. The
related rule questions stay their own beads: the stale detail kept only as a tag
 and a released bead re-picked; the settled cap and limit
landed before the port and are in the read as ported.

Everything is in the ledger so compaction cannot drop a held bead or reset a count, and
another orchestrator or the post-merge sweep can see what the run did. The label's process ID keeps two runs started in the
same second apart. The claim adds it in the same compare-and-set that takes the bead, so a
lost race leaves no label. It is never removed: it records which run claimed the bead, and
the next run has its own. A bead has at most one `claimed` entry per run, since step 2 never
re-claims a released bead; reading from the last one only keeps the count right if one ever
had two. A bead released at its first read-back has the label but no `claimed` entry, so it
does not count.

**`model=<name>`, not `model: <name>`, is a shape choice, not a parser constraint.**
Checked 2026-10-13 by running this section's `jq` on sample entry texts:
`dispatched: <branch> model=sonnet`, the same with `; mentioned by MR 12` after it, and
`dispatched: <branch> model: sonnet` all classified as `dispatched`, because the reader
takes the text before the first colon only, and the `stale:` entry's
`; sources that did not run: <names>` suffix already carries a later colon. So `=` is for
the reader's eye: one colon per entry, the one that names its kind. Nothing reads a branch
back out of a `dispatched:` entry's payload, so appending to it breaks no reader.

**Entries are comments, not notes**. Two clones that each
append a note to one bead before syncing stop the later one's pull and push with a merge
conflict, while two that each add a comment merge cleanly, both kept. Measured 2026-10-12 on
`bd` 1.3.1, on two scratch ledgers sharing a `file://` remote: comments on both sides, and a
comment on one side with a note on the other, pulled and pushed at exit 0; notes on both
sides exited 1 (`reference-commands.md`, *What `bd dolt pull` reports*).
Earlier runs wrote entries as note lines, so every reader reads both. Notes carry no time of
their own, so a note written after a comment still reads before it.

- **Within one second, comments are not in write order.** A comment's time is to the second,
  and `bd` lists comments of one second by their `id`. The span from the last `claimed` on
  depends on that order, so the readers sort a `claimed:` comment first among those of its
  second: an entry written in the same second as the claim is then inside the span.
- **Across machines, `claimed` order is each machine's clock.** The other-runs read takes the
  run whose `claimed` entry is last, so for a claim race between machines, a `raced` bead,
  the holder it reports is not evidence of who won, any more than the claim itself is under
  one actor.
- **Every machine that runs the skill on a repo needs the comment version.** A machine still
  on the old skill reads notes only: its sweep does not see an `MR: <url>` comment, and its
  conflict screen does not see another run's `claimed` comment. The skill is a symlink to a
  main checkout, so a machine has the version once that checkout pulls it. A landing skill
  other than `/land-work` and `/land-mr` that still writes `MR: <url>` as a note is read, but
  its note reads before every comment on the bead, so a later re-pointing note loses to an
  earlier MR comment.

**The shape check on `run`**: `bd` trims a label and `jq` does not, so a label re-typed with a
stray space would match the beads and count none of them. **Newlines become spaces** in an
entry because the readers split comments into lines the way they split notes, so a newline
would start a second, forged entry. A comment is anyone's to write, as a note is, and its
author is whatever the writer passes, so neither is evidence of which run wrote an entry.

**The counts.** `mr` is recorded by step 5 from its own `glab` check; a `convoy-serialize` hold
asks whether it is above 0; the conflict screen reads the `mr` beads' MRs; step 2's open-MR
limit counts those the merge read shows `opened`. An armed MR that merges frees its slot and
its conflicts through the merge read's `merged` row, like a human's merge, so neither the
open-MR limit nor the conflict screen needs the `armed` count. A bead counted in `needsland`
for a refusal also counts toward the two-refusal breaker, which ends the run on two
consecutive counted refusal stops, unless the refusal was a diff-caused land-gate one, which
counts toward `needsland` only; two refusal `needs-land` beads with a refusal-free hand-back
between them reach `needsland=2` instead, which reports and continues. The `raced` mark sets
`stopped=yes` on its own so the stop survives a compaction even when no other bead is
running or waiting to carry a `stopped claiming` entry. The `progress` times sort as strings because `date -u
+%Y-%m-%dT%H:%M:%SZ` writes them in one fixed-width form, and `bd`'s comment `created_at`,
which the clock reads beside them, is that same form; a stamp of any other shape is dropped
rather than compared.

**The `settled:` entry**. It is written once, just before
the `claimed:` entry of the run's first claim to pass its read-back, so a run with a claim and
no `settled:` entry has lost it, and the read says so as `cap=none` beside a `claimed` above
0. The read scans every line, so it does not depend on which of the two sorts first. It is
read back before the `claimed:` entry because a misspelled one (a source appended, a space
dropped) writes with `entry=0` and would otherwise end the run at the next count, with a
bead already claimed. A run already in flight when this rule landed has no such entry, so
it ends at its next count after re-reading the skill; a human re-runs it.
Before any claim there is nothing to count against: no slot is filled and no MR is open, so
step 1's printed numbers serve. It goes on a bead and not on some run-level record because
the label's beads are all the state the read sees. The read takes it from every line of every
bead, not from the span after the last `claimed:`, so a bead released after its claim still
carries it. A missing or unreadable entry is machine-level rather than a fall-back to
`--agents` or twice the cap, because those are the recomputation the entry exists to stop:
a lower cap chosen in step 1's ask would be lost without a word. The same goes for a first
claim after a compaction took step 1's numbers, which a conflict-blocked wait before any
claim allows: the bead is released and the run ends. Two entries that differ
read as `bad` for the same reason: neither can be shown to be the ask's answer. A comment is
anyone's to write, so the entry is no more evidence of what step 1 settled than any other
entry is of what the run did. It also carries the
topic label as `label=<name>`, and everything above holds for that field too.

**It stays on one bead** (decided 2026-10-16 by the owner).
That bead holds the run's only copy. If a human deletes that bead or takes the run label off
it while the run has other claims, or deletes only the entry, the next read shows `cap=none`
beside a `claimed` above 0, the run ends machine-level, and a human re-runs it. If the bead
leaves the label's set and was the only claim, `claimed` drops to 0 and the next claim counts
as the first again: it records a fresh `settled:` entry from step 1's printed numbers, or, if
a compaction took them, releases and ends the run machine-level. While the run goes on, the
lost bead is left out of every total the read makes: the agents running against the cap,
the MRs open against the limit, and the claims against the bead count. A copy on every
claimed bead would cover the cases where another claim exists, since the read already merges
identical copies and reads differing ones as `bad`; it would not cover a lone claim, where no
other bead carries one. One more comment per claim is a cost that a human's own mid-run
ledger edit does not justify.

**A claim that stops short of its `claimed:` entry reads `stranded`** (decided 2026-10-16 by the owner). The compare-and-set assigns the bead and adds
the label, a separate `--claim` call then makes it `in_progress`, and the `claimed:` entry
comes only after the read-back and, on the first claim, the `settled:` entry and its
read-back. A compaction or a crash in that window left a bead assigned and labelled, `open`
or `in_progress`, that every count read past: not in `claimed`, so the heartbeat skipped
it, and an `open` one was never a candidate either, since the pick lists unassigned beads
only. Found by an adversarial review, which widened
the window by one entry and one read. The read now tags such a bead `stranded`, one the
run's actor holds with no tag at all, and counts it as `stranded=`, so the skill can
release it. It needs the actor for that: a bead another actor took after the
compare-and-set (`readback=taken`) is not this run's to release, and the release call
would skip it at every pick, so it stays `labelled`, and a read with no actor does not run
rather than count none. The release goes at step 2's pick start, ahead of the
`candidates=0` check, since a stranded bead is assigned and so never a candidate, and in
step 6 and a cancel. Those are the points where no claim of this run is under way, so a
`stranded` bead there is never the one being claimed. A released stranded bead is passed
over for the rest of the run, as every released bead is; the next run can pick it, and one
rule for every `released:` entry was kept over a second kind of release. The read trusts
the run label to mean the run's own compare-and-set added it: the label is made fresh in
step 0, and a human adding it to their own `in_progress` bead by hand is a mid-run ledger
edit like those above. A `settled:` entry makes no tag, so a stranded first claim still
carries the run's cap after its release, since the run label is never removed. *Retired
option:* say in this file that
the window exists and leave it open. The owner chose closing it, accepting the triage's
recommendation as written, and recorded no reason of their own. *Not covered:*
`other-runs` still finds a run's beads by their `claimed` entries, so a dead run's
stranded bead does not reach step 1's list. And
`find-run` adopts a label only on `running` or `waiting`, so where the run label itself was
lost, a run holding only stranded beads is still not found: the fix needs the label.

**What stays out of the ledger, and why that is safe.** Skips write nothing, so after a
compaction a pick screens the same candidates again and skips them for the same reasons;
step 6's list is then rebuilt from those picks. Conflict pass-overs are rebuilt by every
pick. The per-pick counter lives for one pick, and a compaction starts a fresh pick. The
consecutive-screening-failure count resets, so after a compaction two fresh consecutive
failures are needed to end the run, which is safe because a one-off is bead-level anyway.
The refusal count resets for the same reason and at the same cost (step 5). The scratch
directory holds only copies of the skill's blocks, which the orchestrator can make again; a
file there that records the ledger at some moment is stale after a compaction.

**The lost label.** A previous run's beads stay claimed until their MRs merge and the sweep
closes them, so more than one label is normal. The loop does not ask, and this is the one point that once did. Guessing would
risk acting on another run's or another orchestrator's beads: another orchestrator under this
actor, which step 1 allows after its question, or an earlier run that crashed with a bead
still dispatched, would pass the same test. Re-establishing identity after a compaction is a
resume, not a mid-run question.

Read 2026-10-02 on `bd` 1.3.0, on a scratch ledger: a label holding a colon is accepted, and
`bd` trims surrounding spaces from it; `--add-label` in the compare-and-set wrote the label
only for the call that won, the loser exiting 13 with nothing written; `bd list --label`
omits closed beads unless given `--all`, matches exactly, and honours `--limit 0`;
`--label-pattern` matches by glob; and `notes` is one string, a line per note, the same
whether written with `bd note` or `--append-notes`.

Read 2026-10-12 on `bd` 1.3.1: `bd list` has no way to include comments, so the three blocks
that read entries list their beads, then read those IDs again with `bd show <id>...
--include-comments --json`, which carries each bead's status, labels, notes and comments,
closed beads included. Given an ID that does not exist among others, `bd show` exits 0 and
leaves that bead out, so each block compares the two counts and, when they differ, says it
did NOT read: a bead deleted between the two calls is the case that check exists for. A bead
with no comments has no `comments` key, nor `labels` or `notes` when those are empty, so the
blocks default all three. `bd export` was the first choice and was dropped in review: it
reads the whole ledger on every call, about 2 s on a ledger of 2,075 beads and
growing with every closed one, and its `--help` says it drops beads created by any identity
in the `export.exclude_owners` config, which is tracked, so one commit setting it could make
a count that ran read 0.

## Refresh before a pick

The ledger is shared over the repo's GitLab remote, and another machine's claims, closes and
new beads reach this one only by `bd dolt pull`. Without one, a pick can claim a bead someone
elsewhere already took or closed. The pulls and pushes are authorised by invoking the skill
and no further, widened twice: for the wait's
hold-release push ("What stays claimed", above), and for the `--cleanup` sweep's ledger pull. Step 5's push after a refused MR comment, ledger
push or review note and step 6's push are not widenings, since the steps already ran
them; the grant sentence now names them (below, "What
this skill must not do"). The step 0 pull comes before the merge read so that report and
the first pick read a current ledger. This run's own agents write to
the same local ledger, so a refill pull is for other machines and sessions, not for them.

- **A pull before every pick, with no window** (asked for 2026-10-13 by the owner). The rule before it pulled before a refill pick only when the last
  pull was more than about 5 minutes old, and the first pick reused step 0's pull however old. A pick inside that window could claim a bead another
  run had already claimed and published. The race was recorded on 2026-10-13: a first pick
  on a ledger about 12 minutes old claimed a bead another machine's run had claimed, and the
  publish push's retry pull printed the `Notice: auto-merged` for it. The same day,
  with two other loop runs claiming and pushing in one repo, a run's ledger pushes hit
  `non-fast-forward` three times in an hour, which shows how often the remote moves. The
  cost is one `bd dolt pull` per pick, and with it more chances for a failed pull to end
  the run machine-level or for a locked ledger to need its one re-run. The request named
  only the first of those costs. It narrows the race and does not close it: a claim is
  still local until its publish push, so two machines picking inside that window both win
  locally, and the Notice after the publish is where it shows. A wait poll's step 2 pull serves its pick
  because only the poll's own reads and its hold release sit between them.

- **The output is captured** because it is the only place a dropped edit shows. `pull=0`
  says nothing errored and no more: the same `Pull complete.` prints whether anything
  arrived or not. A `Notice: auto-merged` line means one side's edit to a field was dropped,
  last write winning.
- **Never `--strategy`**: `theirs` drops this side's edit with no notice, and which side
  should win is a human's call.
- **A changed running or held bead is not released later**; `release` would refuse
  it anyway. A handed-back bead is not read because an agent stopped at the scope cap
  releases its own bead, which step 5 accepts.
- **The heartbeat.** A heartbeat writes no Dolt commit, so it costs nothing to push. A scope-cap release is written by the agent, so Run
  state never records it as `released`. It does not keep leases alive: `--claim` sets a
  lease 5 minutes ahead, and the orchestrator has no timer; it wakes on a hand-back or a
  poll, and an agent works far longer than 5 minutes. Leases expire between refills, and
  that is harmless: read 2026-10-02 on `bd` 1.3.0, an expired lease left the bead
  `in_progress` and assigned through `bd ready`, `bd list`, `bd note` and another claim,
  another actor's `--claim` and `--assignee` were still refused, and a late heartbeat
  revived it. Only `bd reclaim` acts on an expired lease, and the loop never runs it. The
  heartbeat narrows that window and turns a reclaim into a failure the loop sees.
- **The held bead's second chance** after a refill pull is the same check the wait makes,
  run here too so the second chance does not need a dedicated wait. A conflict pass-over
  needs nothing here: the refill pick screens it against this merge read.
- **Publishing each claim**: auto-push is debounced, and a claim other machines cannot see
  does not stop them. Publishing a claim the stale check then finds stale is harmless,
  because step 3 keeps a stale bead claimed anyway. With `non-fast-forward`, the remote
  moved, perhaps with another machine's claim on this same bead. A raced bead is not
  released, since a release would publish "open and unassigned" over the other machine's
  live claim. Under one actor the two claims carry the same name, so which side won cannot
  be read. The `raced` entry marks it do-not-dispatch, keeps step 6's warning, and reads
  `stopped=yes` on its own.
- **Up to 5 tries, with a growing pause** (decided 2026-11-25 by the owner). Every bead shares one Dolt ref, so any write on another machine
  between a pull and the push rejects it. With two machines each running `/bead-loop` on
  On 2026-11-24, one pull and one more push lost again often
  enough to end runs. The bound is bops's own ledger push's (`maxPushTries`, 5; moved `bops land` and `bops sync` onto it),
  so the loop and a bops command give up after as many pushes. The pause, 1 to 4 seconds
  (bops's is 0.5 to 2), spreads machines that collided; it is a fixed schedule, as bops's
  is, and not randomised, because the pull and read-back between tries already vary the
  timing. The script holds no count:
  the try number crosses the orchestrator, so `SKILL.md` has it count the calls itself and
  stop on a number lost or repeated, rather than restart at 1 and loop without end. The
  `retry=` line prints before the pause, and the pause comes last, so a call killed during
  it still answered; `retry=none` names its own reason, since that case has no error line. A
  retry's pull keeps the Pull call's one retry, as every other pull in the loop does, so
  each is as robust as any other pull (four of them are still four chances to end the run
  on a pull that fails twice), but drops the
  refill's after-pull steps, so each try adds no merge read, heartbeat or lock refresh to
  the window it is trying to close. A locked ledger's re-run repeats a call with its number
  and is no new try, so a sibling agent's local lock neither ends the run nor resets the
  count.

Measured 2026-10-01 with two ledgers on one remote: the second machine's pull reported
`Notice: auto-merged issue <id>; assignee, updated_at, started_at settled last-write-wins` at
exit 0, its retried push succeeded, and only a second read-back showed the claim had gone.
Read 2026-10-01 on `bd` 1.3.0 against scratch ledgers sharing a local file remote; the
readings are in `reference-commands.md` under "The Dolt remote". The error strings, such as
`non-fast-forward`, were read on a `file://` remote only, not on the GitLab one.

**GitLab issues.** Reconciling a candidate with its GitLab issue, scoped as the sync contract
requires (`bd gitlab sync --pull-only --issues <IID> --prefer-gitlab`), is the intended
design, but that form has not been measured, and every `bd gitlab` failure measured so far
exits 0.

**The bops lock refresh** (decided 2026-11-17 by the owner). bops ages a claim from its lock ref's `at` field and lets another machine take it with
`bops claim --force` once that is older than `stale_minutes` (read 2026-11-17 in bops's
stale and ownership code). `bd heartbeat` does not touch the ref, and
neither does `bops sync`, which runs only `bd heartbeat` for each hold; the one bops command
that replaces the ref is `bops note`, which also posts a comment (`intent.go`,
`refreshClaim`). Three ways were weighed: a note on every heartbeat, which can put dozens of
comments on one bead during a long wait; documenting `stale_minutes` alone, which leaves the
protection to someone having set the config; and noting only the claims `bops stale` lists
as idle past half of `stale_minutes`, which costs one stale read per heartbeat pass and about
one comment per bead per half `stale_minutes`. The owner chose the last. The script resolves
`stale_minutes` through bops's own layers, since no bops command prints it. The gap no
refresh closes: the heartbeat runs only after a refill pull and on wait polls, never while
the run waits on agents still working. A claim just under half of `stale_minutes` at one
heartbeat is left alone and then ages a whole gap, so `stale_minutes` must exceed twice the
longest gap between heartbeats, the longest agent run or one wait poll, whichever is longer,
plus the worst clock skew between machines, since a peer measures a ref's age with its own
clock (a review). bops judges a `claim --force` with the taking machine's own
`stale_minutes`, so what protects a claim is the lowest value any machine uses; the script
takes the lower of this machine's and the committed `.bops.json`'s, the one layer every
machine shares, and the skill says to set it there. `bops stale` drops a claim another
machine has since taken when it reads only this machine's, so the read covers every machine,
passed explicitly, and names such a bead, or one whose orphan ref is another machine's,
`taken`; and `bops note` reports `noted` even when its ref push failed, with only a warning,
so that reads as `unrefreshed`. A stale read that fails is machine-level, not bead-level: it
covers the whole ledger, and one unreadable bead anywhere on it fails the read, so no lock
this run holds was refreshed. bops refuses a note only for a bead it does not count as held
by this run, so `refused` is contention too, not a bead-level miss: no later refresh can
succeed.

**The bops path's adoption gaps** (found in a review, 2026-11-17). bops's `doctor` always adds a `dolt_remote` check, which fails unless a Dolt
remote sits on the repository of bops's `lock.remote`, `origin` by default (read 2026-11-17
in `DoltRemoteCheck`). The team keeps each ledger in
its own `<project>-beads` GitLab project, so a `Claim tool: bops` run there stops at step 0
until a git remote on the ledger project is named in `lock.remote`; step 0 and the protocol
reference say so, and `bops-doctor` now relays each failed check's detail and bops's own
fix, where it printed only the check's status. `bops release --reason done` keeps the bead
`in_progress` but clears its assignee, drops its `run:` labels and adds `bops:landing` (read
in `releaseDisplay`), so find-run's `--assignee` list leaves out a run whose beads have all
landed. The bead asked for find-run to see such a bead; a review found that a run
reached only through landed beads can never be adopted, since it shows no `running` or
`waiting`, while widening the list cost a Run state read per such label, from any actor and
of any age, at every run start, and a way for one failed read to end the run. Counting a
landed bead out of `running` instead broke slot counting for a bead a human lands while its
agent still works. So find-run is unchanged, and step 1 says why (decided 2026-11-17 by the
owner). An assignee bd answers as an empty string now prints `-` in Run state, so the column
never goes blank. Every bops call the script makes goes through `bops_run`, capped as
`tools/check-commit-message` caps `bd`: `timeout`, else `gtimeout`, else uncapped, with
GNU's 124 and BusyBox's 143 both read as bops not answering. bops already bounds each
command, 60 seconds at most for the calls the loop makes, so the cap, 120 seconds and
overridable for the suite, is a backstop for a bops that overruns its own deadline, and the
skill runs these calls with the Bash tool's longest timeout, since some make several. GNU's
timeout signals bops's whole process group, so a child it started is cut mid-write;
BusyBox's stops bops alone, and its children may still be writing when the caller reads the
answer as unknown. bops's own pulls inside `claim`, `land` and `release` discard bd's
output, so their auto-merge notices are not reported, and the skill says so rather than
wrapping bops. A bead bops reports `lost`, `held` or `refused` is passed over for the rest
of the run, since `bd ready` keeps listing it until the holder's ledger push lands and this
machine pulls it; the list lives in the orchestrator's context, so a compaction loses it.

**How a capped bops call is killed, measured 2026-11-23** (from MR !572's reviews). Each reading ran on macOS (Darwin 27.2.0) in a scratch directory
under `/tmp`, never against a shared ledger, and none showed harm, so `bops_run` keeps its
plain `timeout <cap>`, with no `-k` and no `--foreground`:

- *A cut bd leaves no lock behind.* GNU coreutils `timeout` 9.12, bd 1.3.4 (embedded Dolt),
  on a ledger made by `bd init --non-interactive --skip-agents --skip-hooks --prefix scr` in
  a fresh `git init`: 32 runs of `timeout <t> sh -c 'bd create --title ...'`, `sh` standing in
  for bops so bd is a child in timeout's group, with `<t>` from 0.05 to 1.2 seconds, four
  each. Every cut at 0.4 seconds or less exited 124; at 0.4 the issue was still written, so
  the cut came after the commit. After each, `bd list --limit 0 --json` exited 0 in 281 to
  325 ms, the same as after an uncut create, and the final `bd doctor` exited 0. The lock
  files `.beads/embeddeddolt.gate.lock`, `.beads/embeddeddolt/.lock` and
  `.beads/embeddeddolt/<db>/.dolt/noms/LOCK` exist after a clean `bd init` too and stayed in
  place throughout, and none blocked a later call. That reads as locks taken on an existing
  file rather than by creating one, which a killed holder cannot strand, but bd's lock code
  was not read. A cut `git` writing a ref, which bops's lock push makes and which could leave
  a stale `.lock` behind, was not measured.
- *GNU's timeout kills the whole group; BusyBox's kills only its child.* `timeout 1 sh -c
  'sh -c "sleep 3; echo child-alive" & sleep 5'`, then `sleep 3`: GNU `timeout` 9.12 exited
  124 and the grandchild printed nothing; in the CI gates image, run with `docker run`
  (`koalaman/shellcheck-alpine`, pinned by digest in `.gitlab-ci.yml`, BusyBox v1.37.0),
  BusyBox's exited 143, ash printed `Terminated`, and the grandchild then printed
  `child-alive`, after the caller had its answer. So under BusyBox a bops call read as
  unknown may still finish a write afterwards. The loop reads unknown as unknown already, so
  this changes no verdict.
- *BusyBox's argument form.* In `busybox:1.30.1` (BusyBox v1.30.1), `timeout 2 true` exited 0
  and `timeout -t 2 true` failed with `invalid option -- t`, so the form `bops_run` uses holds
  from 1.30 on. The run against `busybox:1.29` was refused by the session's auto-mode
  classifier, so the claim that releases before 1.30 take only `-t N` is not re-read here.
- *The Claude Code harness, 2.1.331.* A Bash call given a 5-second timeout, running a script
  that started `timeout 60 sh -c '...'` (in its own process group, read with `ps -o pgid=`)
  and a plain child in the call's group, was not killed when the timeout came: the harness
  moved it to the background and it kept running. Stopping that background task with
  `TaskStop` killed all of it: none of the three marker files, one per child, was written
  after its 15-second sleep. Since `timeout` and its children sat outside the call's process
  group, the stop reached beyond the group, to the process tree or the session, so a capped
  bops does not outlive a stopped call. A timed-out call is not stopped at all, though, so
  the bops in it runs on to its own end.

`bops_run` also changed in three ways. First, a start time that `date +%s` prints
as anything but digits now turns the cap line off, as such an end time does. So does one
with a leading zero, which a shell can read as octal, or one of 16 digits or more, far
past any real time and well short of overflow. Before, a start of `%s` ended the
subcommand in a shell arithmetic error before it printed its verdict. Second, the elapsed
threshold has a floor of 1, so a one-second cap no longer prints the cap line for a
quick 124. Third, its comment no longer says the cap line cannot be imitated, since it
shares the unprefixed capture with bops's own stderr. The suite pins the floor, a
three-second cap and both date guards with a `date` shim, so no case races a second
boundary.

The case for a 16-digit start did not test its guard at first: its end time, 1100, was
below the start, so no cap line printed with the guard or without it. No end time can sit
just above such a start, since an end of 16 digits becomes the start. So the case now uses
a start of 2^64 - 1, which macOS's `/bin/sh` wraps to -1, and without the guard the cap
line prints there. `dash` refuses the number, which fails the case too; a shell that
clamps it would pass the case either way, and CI's was not read.

## Release a bead

**It is one script call, `bead-loop release`** (2026-10-16), ported unchanged; [Claim](#claim) says how it was checked against the block.

A blind `bd update --status open --assignee ""` on a bead that another session has since
closed or taken would reopen it or clear their claim, so `release` checks first, and
`--if-assignee` makes the write itself conditional. A bead in any other status, closed,
deferred or blocked among them, keeps that status and only loses the assignee this run set; a
blocked one left assigned would be hidden from every later pick.

The release and its entry are two writes, because an entry is a comment and `bd update`
cannot add one. A release with no entry is one Run state
cannot see, so a later pick could claim the bead again this run. The release goes first on
purpose: writing the entry first would fail the other way, a `released` entry on a bead
still claimed, which step 6 and a cancel would then pass over, leaving the claim hidden from
every later pick with nothing reporting it.

## The merge read

**It is one script call, `bead-loop merge-read`** (2026-10-15). Its rows and stderr lines are what the inline block printed on the suite's
fixtures, run side by side, with two changes. It exits 1 with `did NOT run`. And the MR
reference and the assignee, both ledger text anyone with access can write, are printed with
control, line-separator and direction characters and backslashes as `?`, and through
`printf`: under `sh`, `echo` turns a backslash-n into a newline, so the inline block let an
assignee or a reference print a forged `merged` row for any bead, unchecked against GitLab.
Three items each need a decision on the rule, so each stays its own
bead and would start from a failing case in `skills/bead-loop/tests/bead-loop-tests`. The
contract went to 4 with it, for the reason it went to 3 with Run state: `SKILL.md` now calls
two subcommands an older script lacks.

**The rest of the row and glab's stderr**
(2026-10-22, from !260's review). The MR's own fields went through the same `clean`, because
the source branch is GitLab's text and git's ref rules forbid control characters but not
separator or direction characters: read 2026-10-22 on git 2.56.0, `git check-ref-format`
accepted `refs/heads/feat/x<c>y` for U+2028, U+2029, U+202A, U+202E, U+2066, U+200E and
U+061C, and refused it for U+0001 and DEL. `clean` gained the implicit direction marks U+200E, U+200F
and U+061C, and became one definition in the script that four jq readers prepend: Run state,
whose assignee had printed raw, the lost-label recovery read, the merge read and step 5's MR
check. The stale check's MR-list reader was left out, printing GitLab's source branch and
state raw, until 2026-10-22, when a review made it
the fifth. glab's stderr is relayed as the stale check relays its sources', at most three
lines, each prefixed, so no line of it reads as the whole read's `did NOT run`; the exit
status is the whole-read signal either way. One helper now does that relay for the
stale check, the merge read and step 5's MR check (the last had relayed glab's stderr whole
and unprefixed), and it ends every line in a newline: macOS `sed` had printed a last line
that had none without one, so the next bead's drop line started mid-line. The contract was
not raised: no line the skill reads a verdict from changed for ledger text without those
characters, as with the fallback lines.

**No split fallback any more.** Taking the merge read and the other-runs read off the
list of blocks that could be split, and then retiring the split rules, removed the route step 0's merge read ran by when the
harness denied it whole on 2026-10-13 (*Splitting a refused read block*, under [Ending,
continuing, and waiting](#ending-continuing-and-waiting)). A refused `merge-read` or
`other-runs` call is now that read not running. Whether the harness allows either one-call
read in a live run is not recorded here.

Each source is captured to a file first, because a pipeline reports only its last status;
`glab` reads from `/dev/null`, or it would eat the rest of the list. The assignee is last in
a row because it can contain spaces. The landed sha is the one a close records.

**Two reference forms.** The landing skills write `MR: <url>`, as a comment, and as a note
before that. Hand-written and older notes use a
bare `!<n>` (`MR !441 open`, `MRs !441/!443 merged`, `(MR !535)`), looked up with `glab mr
view <n>` against this repo. The references are tried from the last back, so
`MR !<n> opened: <url>` tries the URL first, and `!441/!443` tries `!443` first. A reference
in any comment comes after every reference
in the notes, whenever each was written. Found 2026-10-06 in another repo: 13 `in_progress` beads there named an MR, none by URL, and
a URL-only read returned no rows, so step 0's report and the open-MR limit counted 0.

A URL to another repo's MR, such as a cross-repo counterpart, is passed over, and so is a
`!<n>` written straight after a word, a dot or a hyphen, the way a cross-repo reference
(`group/project!<n>`) is. A `!<n>` meant for another repo but written bare is looked up here
anyway; the whole-ID check drops it. A note or comment is anyone's to write, so a row is
listed only if the MR names the bead as a whole ID (`abc` does not match `abc.1`).

**The fallback past a miss** (decided 2026-10-10 by the owner). Under plain last-wins, a bare `!<n>` naming another MR after the bead's own, such as
a hand-written `rebased onto !14`, took its place, and if that MR did not name the bead the
bead dropped out of step 0's report, the sweep and the open-MR count. Now the first
reference, from the last back, whose MR names the bead is taken, one lookup per MR, so the
extra `glab mr view` calls happen only on a miss. A lookup that fails or does not parse
drops the bead there rather than falling back to an earlier, possibly superseded MR. The
cost: a bare `!<n>` whose MR cites the bead, such as `blocked by !20` where !20 lists it as
a follow-up, passes the check, and reached on a miss it lists the bead against that MR where
last-wins dropped it. The sweep's per-row ask still guards the close.

**Why `mentioned by MR <n>` has no `!`.** Found 2026-10-11 in
`loop-run:20261011T175606Z-91682`: a bead, dispatched
with `mentioned by !94` while its agent was still running, read as `!94 merged`, so step 0
would report it merged and the sweep would offer it as a merged row. An entry written in the
old form still reads that way. A later note naming the bead's own MR overrides it; a bead
that hands back with no MR keeps it, and then the sweep's per-row ask has to catch it before
a close against the citing MR.

**The whole-ID match, not step 3's MR match**, by choice (2026-10-10). The merge read already has a second key, the bead's own notes or comments naming
the MR, so a citation alone lists nothing. The narrower rule would drop the rows a sweep most
needs: a bead landed by hand through an MR like !49, whose title and first line do not end in
its ID and whose branch does not carry it. And the sweep asks a human per row, with the
source branch on it.

**A bead swept closed mid-wait gets its row from `closed-mrs`, not from a wider merge read**
(decided 2026-10-16 by the owner). The merge read lists only
`in_progress` beads. A human who merged one of the run's MRs and ran `--cleanup` during a wait
closed the bead before any poll saw the merge, so the conflict screen kept it in flight, the
wait recorded no progress for it, and a conflict-blocked wait ran to the 24-hour ceiling.
Three options were seen. *Retired:* reading a closed `mr` bead as not in flight, because a
bead closed by hand with its MR still open would then stop blocking a conflicting candidate.
*Retired:* widening the merge read to this run's closed beads, because step 0, step 2, step
6, the wait and the sweep all share it, so the fix would reach all of them. *Taken:* look up
the closed bead's MR from the run's own `mr:` entries, and count `merged` as merged, since
GitLab is the system of record. Only the conflict screen and the wait's progress read it. A
read that did not run leaves the bead blocking, the behaviour before the fix, so a failure
costs time and never frees a conflict early. The open-MR limit, the counts, an abandoned MR
and other runs' closed beads were left as they were, each an owner choice, and so was the `convoy-serialize` hold, which reads
`opened` the way the limit does. A first attempt on 2026-10-17 did not converge in review;
the 2026-10-22 triage had it redone fresh.

## Other runs' work in flight

**It is one script call, `bead-loop other-runs <label>`** (2026-10-15), ported unchanged in the same way, so its run-label check is the script's and no
longer one of the inline copies SKILL.md carries.

A bead may carry several run labels, one per run that claimed it, so the holder is the run
whose `claimed` entry is last; a bead this run holds is left to Run state. A bead that is
none of `running`, `claimed` or `mr`, such as a `needs land` one, is not listed: its work is
in a worktree with no MR on the base. The `labels listed` count is of labels with a listed
bead, not of live runs: a run whose only beads are `mr` beads with merged MRs is listed and
is not live. Whether an `mr` bead's MR is still open is the merge read's to say.

Read 2026-10-12 on this repo's ledger, from inside run `loop-run:20261012T163943Z-47233`: 9
`in_progress` beads carried a run label. The block listed 3 of them under 2 other labels,
a bead as `running` under `loop-run:20261009T204000Z-2625`, and two
`mr` beads under `loop-run:20261012T151241Z-34070`. It left out this run's own beads, a bead
an earlier run released and this run re-claimed, and two `needs land` beads.

Limits:

- **A run that died looks live until a human releases its bead**, whether it died with an
  agent dispatched or with a bead claimed, held or raced. Such a row is one: dispatched
  on 2026-10-09 and never handed back. The screen then passes over every candidate sharing
  its files, and a run with nothing else to do waits to the ceiling. Entries carry no time,
  so the block cannot tell age; step 1's report names the label so a human can see it. A
  release by hand with `bd update --status open` writes no `released` entry, so if the bead
  is later claimed by hand, not by a run, it reads as that dead run's again. Releasing a
  dead run's bead is a human's call, made outside any loop run: the skill cannot tell a dead
  run from a slow one. `bead-loop release '<id>' '<the dead run's label>' '<note>'`, run
  by hand, writes the entry under that label, but it releases only a bead assigned to its own
  actor.
- **It sees a run's claim only once its `claimed` entry is written**, after the
  compare-and-set and the read-back. Two runs that screen in that window, or across
  machines within a refill pull of each other, can both pass a candidate sharing one file.
  Nothing re-screens after the claim.
- **It sees only what the ledger has.** Another machine's run shows once a pull brings its
  entries, so step 0's pull and each refill pull bound how stale it is.
- **An MR no loop run recorded is read by the conflict screen, not by this read.** One a
  human opened for a bead by hand, a `needs land` bead's included, has no `mr:` entry under
  a run label, so this read does not list it. The screen counts it from the merge read's
  `opened` rows instead (why, under [The conflict screen](#the-conflict-screen)).

## The unpublished-ledger count

A rejected auto-push exits 0 with only a stderr warning, and no `bd` setting makes it fail.
What an explicit `bd dolt push` exits on a rejection has not been measured, so its result is
not the check either. This count says whether any committed write did not reach the remote:
it counts the ledger's commits that its copy of the remote branch does not have. The
`<database>` subdirectory is the Dolt root; run from its parent, `dolt` answers from the
first database by name, which is right only while there is one. The pull and push it names
are not run here because the pull merges another machine's writes into this ledger, and that
is the user's call; a pull does not fix access or the network.

Measured 2026-10-12 on a ledger (`bd` 1.3.1, `dolt` 2.4.2), from
a harness worktree, which has no `.beads/embeddeddolt` of its own: 2 before a `bd dolt push`
to the GitLab remote, 0 after it. Only one session was reading then; a read alongside other
agents' `bd` writes has not been observed. The record is in
`reference-commands.md`, under *What auto-push does not cover*.

**A failed step 6 push is reported, counted and left there**
(raised by the review of). The run is ending either way, and a machine-level end can
be the remote already failing: a wait poll's hold-release push that fails ends the run, and
step 6 then pushes once more to the same remote, where a retry is likely to fail the same
way. The claim push and the hold-release push do pull over a rejection and push again, but
each does so mid-run, where the loop goes on to read the merged state. At step 6 nothing
reads it after: a pull there would merge another machine's writes into this ledger with no
one checking the result, so it is the user's call, as above. A locked ledger is the one
exception, re-run once as everywhere in the run, because that failure is local. The count
still runs because it says how much stayed local, and the command and error line tell a
human what to run by hand.

## Post-merge sweep (`--cleanup`)

- **It is not the orchestrator**, and not only for the loop's beads: the merge read takes
  every `in_progress` bead whose notes or comments name an MR, so a bead landed by hand with
  the repo's landing skill is swept the same way.
- **`git pull --ff-only`, exactly**: it is the one `pull` the land gate exempts, and any other
  spelling is gated as a commit, which on the target branch no review can satisfy. A failed
  sync does not stop the sweep because every later check reads `origin/<target>`, which step
  1's fetch updated. It fails when a merged MR touches a file that is dirty here, such as the
  `.gitignore` that `bd worktree create` appends to.
- **The ledger pull before the read**: the merge read
  takes its beads from this ledger, so without a pull it misses a bead another machine
  landed and may offer one another machine already closed. Unlike the sync, a failed pull
  stops the sweep: what it would read is the stale state the pull was there to replace.
- **The re-read is `host text`, on both hosts** (contract 38). Until then the
  sweep ran `glab mr view` itself on GitLab, and on GitHub used `host view`, which prints no
  title or body, so the naming test could not be re-applied there and the user was shown a
  URL in place of the title. Each body line prints behind `body: `, and `body=<n>` gives the
  count first, so text in a description cannot pass for a line of the adapter's.
- **The per-row ask**: naming a bead is not landing it. The ledger is shared, so a row may be
  a teammate's bead.
- **`git branch -D` after the check, not `-d`**: `-d` judges a branch against its upstream,
  not `origin/<target>`. A skipped `merge-base` check means the fetch is behind or the MR
  state is wrong.
- **Worktrees.** A harness worktree with a detached `HEAD` or another branch is left behind
  for a human. `bd worktree list` lists every git worktree, so it is no test for one made with
  `bd worktree create`. The `.gitignore` entry is reported, not edited. A squash-merged branch is not contained in the
  target, so `bd worktree remove --merged-into` refuses it.
- **A refused remove of a squash-merged `bd` worktree is reported, never forced.** Decided
  2026-10-16 by the owner. `sweep-plan`'s `head=ok`
  already accepts a `HEAD` equal to the MR head sha,
  so the refusal that is left is `bd`'s own containment check, and `--force` would skip
  that check entirely. *Revisit* only if the reports pile up, with `git worktree remove` plus a
  reported `.gitignore` entry.
- **The harness branch.** Its naming has not been observed, so a match of none or several
  deletes nothing.
- **No remote deletion push**: the land gate refuses any push from the target branch, and the
  MR's delete-source-branch setting is the place for it.
- **The correction beads** (contract 40). Each time a person rejects or changes an agent's MR,
  some lint, gate, test or instruction was missing, so the sweep asks for it while the
  evidence is at hand.
  - **What counts.** Rejected is closed without merging, as `doneness metrics` counts it.
    Changed is any commit on the branch past the sha the landing skill records beside the MR's
    URL, because an agent is done when it hands over. The commit's author is not read: a
    person and their agents often push as one account. So an agent's own late push counts too,
    and the owner closes that bead. A merge of the target into the branch does not count, nor
    does a conflict resolved in one. A branch rebased after the hand-over reads `unknown`,
    since its new commits cannot be told from the old ones by sha.
  - **`spec-blocked` is the label for the owner**: it already means a question only the owner
    can answer, it keeps the bead from every pick, and `/bead-prep`'s Group H asks it in chat.
    `correction` is beside it so these can be listed on their own.
  - **It files through `doneness intake`**, which already treats outside text as data, cuts it
    to size, withholds each line the leak denylist matches and finds an earlier bead by its
    external reference. A second copy of that in shell could drift from it. So a machine
    without `doneness`, or with one older than the kind, files nothing and says so.
  - **It reads the bead's whole record**, not the row's MR, so an MR rejected before its bead
    landed through a later one is not lost. What is lost: an MR whose bead was closed outside
    the sweep.

## What this skill must not do

- **`bd reclaim`**: every loop bead waiting on a merge,
  `needs-land` beads included, stays `in_progress` for days with an expired lease, and a bare
  reclaim on this machine reopens all of them. Its `--exclude-label` takes label names and its
  help offers no pattern form, so it cannot be told to skip `loop-run:*`.
- **The `git branch -D` exception to no cleanup**: it is
  the one cleanup a loop run makes, because without it the loop's own next dispatch fails.
  It is bounded to a branch that holds nothing `origin/<default branch>` lacks and that no
  worktree has checked out, so the deletion loses nothing; everything else, worktrees
  included, stays with `--cleanup` or a human.
- **Another run's bead**: the skill cannot tell a dead run from a slow one. The `raced` entry
  is the exception because it is written on a bead this run also claimed, whichever side won.
- **The gstack skills left out of the loop**: the reasons are in the shared reference,
  "gstack skills in the loop".
- **The Dolt pull and push list** includes step 5's push for a refused MR review note, which
  `SKILL.md`'s step 5 has always told the orchestrator to run; the list before the trim named
  only Refresh and step 6. Step 5 also runs that push for a stop with an MR on a refused
  MR comment or ledger push, and the list now
  names all three refusals. The grant sentence in "Refresh before a pick" did not name
  step 5's push or step 6's, so it and the steps
  disagreed on what invoking the skill authorises.
