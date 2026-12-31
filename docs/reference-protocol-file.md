# Reference: the protocol file

The format of a repo's protocol file, `docs/agent-protocol.md`: the per-repo values an
orchestrator and its agents read, such as the gate, the landing path and the close
contract. The copy the skills read is the one home for the format, and this file is a
published copy of it (below). The shared conventions those values plug into are in
[reference-agent-dispatch.md](reference-agent-dispatch.md), and this repo's own protocol file is
[`docs/agent-protocol.md`](agent-protocol.md).

**This is a published copy.** The skills read their reference files from their own
checkout, never from the repo they run in, so no skill reads this copy yet: an edit here
changes nothing a skill does until a skill is changed to read its references from this
path. The two copies can differ either way. Where this file says a skill treats "this
reference" as winning over it, that is the copy the skill reads, not this one.
Likewise, every instruction below about changing this file (changing it in one commit with
the skills, telling other repos' owners, bumping `v:`) applies to the copy the skills read.
The dates below are when each rule was decided or each format version set.
[reference-agent-dispatch.md](reference-agent-dispatch.md) is a published copy in the same
way.

**Format version: `v:4`** (2026-12-24). [Each key](#each-key-of-v4) specifies the keys this
version holds, and [Version history](#version-history) says what each version changed. No
skill reads the version: it is for a human comparing a repo's file with this one.

---

## Template for a repo's protocol file

A repo's protocol file is committed in that repo and links to `reference-agent-dispatch.md`.
It says only what differs per repo. This repo's is
[`docs/agent-protocol.md`](agent-protocol.md). A repo with no protocol file can still run
`/bead-loop`, on [the default protocol](#the-default-protocol-for-a-repo-with-none): this
template filled in with the most conservative value for each line it holds.

```markdown
# Agent protocol: <repo>

Shared conventions: <link to reference-agent-dispatch.md>. Follow them; this file adds only
what is ours.

- **Gate:** <the command or commands that must pass before commit; the pre-push audit goes
  under Landing path>
- **Isolation:** <worktree command and branch pattern; per-worktree setup, e.g. install;
  if the branch does not end in `-` and the ID's part after the prefix, dots removed, the
  stale-check match, as an extended regular expression over `refs/heads/<branch>`>
- **Landing path:** <branch + MR, auto-merge allowed or not; or direct to the default branch>
  - <the landing skill, named anywhere in this line, that stops at the MR; with none
    named, `/land-mr`; or that agents cannot land here, which stops the loop>
  - For `/land-mr`: **Target branch:** <the MR's target>.
    **Commit subject:** <where the bead ID goes; the exemption for a commit with no bead>.
    **Open the MR with:** <push options, GitLab only; or push and then create, which is
    `glab mr create` on GitLab and `gh pr create` on GitHub>.
    **MR body:** <what it must say, or "nothing required">.
    **Pre-push audit:** <command and its pass exit code, or "none">. Each value needs its
    label: an unlabelled one is missing, and `/land-mr` stops
- **Host:** <`gitlab` or `github`. With no line, origin's URL decides: `gitlab.com` is
  GitLab, `github.com` is GitHub, and any other host stops `/land-mr`, `/bead-loop`
  before claiming, and `/bead-loop --cleanup`>
- **Carve-outs:** <the categories that wait for a human merge, or "none">
- **Carve-outs block dispatch:** <"yes" if `/bead-loop` must skip a bead that plainly is one;
  "no" if it is dispatched and only marked `carve-out y`. With no line, the skill skips>
- **Blocking labels:** <labels beyond the five in the shared filter that keep a bead from
  dispatch, or "none">
- **Max agents:** <a whole number, 1 to 999, that `/bead-loop`'s CPU default never
  exceeds, for a repo whose gate is heavy, such as a full build and integration run; or
  "none". The first word after the label is the value, and prose after it is ignored; a
  range is not a value, and stops the run. `--agents` may exceed it, with a warning. With
  no line, the CPU default stands. Any other line that holds both words, `max` or
  `maximum` and `agent` or `agents`, prose and fenced examples included, also stops the
  run, so reword such a line rather than leave it beside this one. A cap worded without
  both words, such as "at most 2 agents", is not read at all>
- **Loop auto-merge:** <"none", or "routine" with the arm command, holding `<n>` for the MR
  and `<head-sha>` for the sha to pin, e.g. `scripts/arm.sh <n> <head-sha>`.
  With no line, or "none", `/bead-loop` arms nothing, and on GitHub it arms nothing
  whatever this line says. "routine" is a decision about the repo, not a default: the
  orchestrator arms only where every changed file is routine>
- **Routine paths:** <globs, each in backticks, that every file in a diff must match for
  `/bead-loop` to arm it; `*` crosses `/`. Every backticked word on the line is a glob, so
  any prose beside them holds no backticks. Required with "routine": without it, nothing
  is armed>
- **Carve-out paths:** <globs whose presence in a diff stops `/bead-loop` arming it, even
  where a Routine path matches too. Every backticked word on the line is a glob, so any
  prose beside them holds no backticks. Required with "routine": without it, nothing is
  armed>
- **Risk paths:** <for `doneness risk`: each risk level with a colon, then its globs, each in
  backticks, e.g. docs/tests: `docs/*` `*_test.go`; infra: `docs/agent-protocol.md`. The
  levels, lowest first, are docs/tests, internal, schema, auth and infra. The same glob
  rules as Routine paths, all on the label's own line, but no prose. Give the protocol file
  a high level, since it holds this map. With no line, every change is unclassified>
- **Review before commit:** <for `doneness land hook`: "gstack" to refuse a commit until
  gstack's review log holds a converged `/review` of the same tree, or "none". With no line,
  none>
- **Scenarios:** <for `doneness scenarios`: where the acceptance scenarios are, how to run
  them and what starts the environment they need, e.g. folder: `test/scenarios`; run:
  `make scenarios`; environment: `./test/scenarios/start-fake-cloud`. With nothing to
  start, write environment: none. All on the label's own line, with nothing else. Keep the
  folder out of the Gate. With no line, the repo does not use scenarios>
- **Pools:** <only where two machines orchestrate this repo: each pool's name, one marked
  primary, e.g. `laptop` (primary), `studio`. With no line there is one pool>
- **Claim tool:** <"bops" where the ledger's claims go through bops, the command layer over
  `bd` that holds each claim as a lock ref on the remote; or "bd". With no line, "bd">
- **Agent preferences:** <standing text for every agent `/bead-loop` dispatches here, e.g. "Fix
  small review findings in the branch; file follow-ups only for significant work", or
  "none". It can never loosen a fixed rule. With no line, none>
- **GitLab issue sync:** <"configured" if `bd gitlab status` reports a project and beads
  carry GitLab issue refs, otherwise "not configured">
- **Close contract:** <who closes the bead, when, and what the close records>
```

A repo with a Pools line also needs each machine to name its pool, with
`git config bead-loop.pool <name>` in its clone
([Pool labels](reference-agent-dispatch.md#pool-labels)).

It must not repeat the machine budget, the label definitions, the shared rules, or the
report line. If it needs a different value for one of them, it says so and why, in one line.

`/land-mr` carries a copy of the Landing path values above, so change them together with
it, `/bead-loop` and, where a repo has one, its own landing command, in one commit
([The `/land-mr` skill](reference-agent-dispatch.md#the-land-mr-skill)).

**A change to this template reaches no other repo by itself.** Each protocol file is
committed in its own repo, and a line it leaves out takes the behaviour [each key of
`v:4`](#each-key-of-v4) gives for its absence, which is not always the conservative one. So
a line added here is not seen there, and the repo keeps running on its absence. Whoever
changes this template tells the owner of each repo that runs these skills what its protocol
file would change, so the owner can open a merge request there. In a public repo, do that
outside the merge request: its text is published, and another repo's name may not be.

## Each key of `v:4`

What each line of [the template](#template-for-a-repos-protocol-file) means to the skills
that read it, read off the `/bead-loop` and `/bead-prep` skills (each `SKILL.md` and its
`bin/` script), `/land-mr`'s `SKILL.md`, and one repo's own landing command.
This section records what those files said when read, except where a row was changed
later: those changes carry their own date, in the row or in
[Version history](#version-history). `/bead-loop` and `/land-mr` each say the reference
they read wins over them, so a cell in that copy that misreads a skill would be followed in
its place. They differ on what happens next: `/bead-loop` says to fix the skill's own file,
and `/land-mr` says to report the disagreement and edit none of the files. This file adds
no rule of its own for that. Each of the two names both the copy of this file the skills
read and `reference-agent-dispatch.md` as the reference that wins, and neither says which
wins where those two disagree: that waits on the owner.

**The line shape.** Each key is a list item whose label is bold, the colon inside the bold:
`- **<Key>:** <value>`, spelled and capitalised as in the first column below. The value may
run onto indented continuation lines, except for Max agents and Host, whose value is the
first word on the label's own line, Routine paths, Carve-out paths and Risk paths, whose
globs must all sit on the label's own line, and Scenarios, which must sit there whole. The five `/land-mr` values are bold labels,
`**<Label>:** <value>`, inside the Landing path item. In the template the first, Target
branch, follows "For `/land-mr`:" on its line and each of the others starts its own; each
needs its label, and an unlabelled value is missing. **Four keys are matched by a script;
the rest are read by a model.** `bead-loop max-agents` matches Max agents,
`bead-loop host` matches Host, `bead-loop agent-prefs` matches Agent preferences and
`bead-loop scenario-line` matches Scenarios, mechanically, each by rules of its own: see their rows. For the rest, the label as spelled
here is the contract, and no skill's script checks it (`doneness check` does, below); those
keys reach `bin/bead-loop` only as literals the orchestrator passes, such as
`--exclude-label`, `--pool` or `--routine`. Every key in the table is read by at least one
skill, except Risk paths, which only `doneness` reads. That one is not part of `v:4`, and nor
are Review before commit, which only `doneness` and `/write-scenarios` read, and Scenarios,
which those two, `/land-mr` and `/bead-loop` read.

**`/land-mr`'s values, and the `/land-mr` rule.** `/land-mr` step 0 reads Gate, Landing
path, the five Landing path values, Carve-outs and Close contract, and stops on any it finds
missing or unlabelled. It also reads Host, through `bead-loop host detect` and `auth`, as
`/bead-loop` step 0 and `--cleanup` do, except that `/land-mr` reports an `auth=failed` and
goes on where they stop. Host is optional: with no line, origin's URL names the host.
Scenarios is optional too: with no line, `/land-mr` and `/bead-loop` do nothing about scenarios.
`/bead-loop` step 0 adds, of the Landing path: "If it names none, it is `/land-mr`, and the
protocol must label every value `/land-mr` reads (the template in
`reference-protocol-file.md` lists them); a missing or unlabelled one: stop before
claiming." Two things in that sentence are not settled: whether it applies when the Landing path names `/land-mr` itself, and whether
"every value" means `/land-mr`'s whole list or only the five values the template lists
under "For `/land-mr`". A row below that says **stops, by the `/land-mr` rule** means
`/land-mr` stops, and `/bead-loop` step 0 may stop before claiming as well.
**A key is required for a skill that stops when its line is absent**: Landing path for
both, every key that stops by the `/land-mr` rule where `/land-mr` is the landing skill,
and Close contract for `/bead-loop --cleanup`. Every other key, Max agents included, is
optional.

**Missing** says what a skill does when a protocol file has no such line. **Default** is the
key's value in [the default protocol](#the-default-protocol-for-a-repo-with-none), which
applies only to a repo with no file and never fills in a line a file leaves out.
**Portability** says what the key assumes: *portable* means any agent or landing workflow
can act on it; otherwise it names what it assumes, beads (`bd`), GitLab, or `/bead-loop`
itself.

| Key | Missing | Default | Parse shape | Read by | Portability |
|---|---|---|---|---|---|
| `Gate` | stops, by the `/land-mr` rule | none | Prose: the commands that must pass before commit. A review it names is not part of the gate | `/land-mr` step 2 runs it; `/bead-prep` step 1.3 checks each suite it names is a script pair's; dispatched agents read it from the file; `/bead-loop` prints it on the default only | portable |
| `Isolation` | `/bead-loop` step 4 fills in `No per-worktree setup.` and a branch ending `-<suffix>`; no skill states the rest | the Agent tool's worktree; `<type>/<slug>-<suffix>`; no per-worktree setup | Prose holding three values: the branch pattern, the per-worktree setup, and the stale-check match, an extended regular expression over `refs/heads/<branch>` | `/bead-loop` step 0 (a pattern not ending `-<suffix>` with no match stops the run), step 3 (`--pattern`), step 4 (the branch and the prompt's setup) | portable, but the stale-check match assumes `/bead-loop` |
| `Landing path` | `/bead-loop` step 0 and `/land-mr` stop | a branch and an MR a human merges, no auto-merge, `/land-mr` | Prose naming the landing skill anywhere in the line; none named means `/land-mr`; "no landing skill" or "agents cannot land here" stops both | `/bead-loop` step 0; `/land-mr` step 0 (stops on direct-to-branch, or on another skill named) | portable |
| `Target branch` | stops, by the `/land-mr` rule; `/bead-loop`'s arming falls back to the branch the Landing path opens MRs against, else records `not armed` | `<default branch>`, looked up | A bold label in the Landing path item; one branch name | `/land-mr`; `/bead-loop` arming check 5 and `--cleanup` step 1 | portable |
| `Commit subject` | stops, by the `/land-mr` rule | the bead ID in parentheses at the end; no exemption | A bold label in the Landing path item; prose: where the bead ID goes, and the exemption | `/land-mr` step 4 | beads |
| `Open the MR with` | stops, by the `/land-mr` rule | on GitLab `-o merge_request.create -o merge_request.target=<default branch>`; on GitHub a push, then `gh pr create` | A bold label in the Landing path item; push options, GitLab only, or a push then a create, `glab mr create` or `gh pr create`. `/land-mr` makes the create through `bead-loop host open` whichever the line names, and stops on push options on GitHub, or where the line's only create is the other host's; a line naming one value per host, as the default's does, is read for the host `bead-loop host detect` gives | `/land-mr` step 0 and step 6 | GitLab or GitHub |
| `MR body` | stops, by the `/land-mr` rule | nothing required | A bold label in the Landing path item; prose, or "nothing required" | `/land-mr` step 6, only where the MR is opened with a create; push options carry no body. The skill's fixed Evidence section is added whatever this line says, in the body, or in step 7's note where push options opened the MR | portable |
| `Pre-push audit` | stops, by the `/land-mr` rule | none | A bold label in the Landing path item; a command and its pass exit code, or "none" | `/land-mr` step 5 | portable |
| `Carve-outs` | stops, by the `/land-mr` rule; with another landing skill, no skill states what a missing line means for `/bead-loop`'s screen or the report line, though arming check 6 still carves out the protocol file, the arm script and its suite, the skill's own `SKILL.md`, `bin/` and `agents/` and both reference files at the fixed repo-relative paths in the skill's own carve list, which do not name a copy elsewhere such as this one | none | Prose: the categories that wait for a human merge, or "none" | `/land-mr` report line; `/bead-loop` step 2 screen; a repo's own landing command, where it has one, may read `docs/agent-protocol.md` by that fixed path for its report line | portable |
| `Host` | origin's URL decides: `gitlab.com` is GitLab, `github.com` is GitHub, any other host is `did NOT run`: `/land-mr` stops, `/bead-loop` step 0 stops before claiming, and `--cleanup` stops the sweep | no line, so origin's URL | `bead-loop host`: a line starting `**Host:**`, after an optional indent and `-`, `*` or `+` list marker, read whole-line, so one inside a fenced block counts. The value is its first word, backticks and a trailing `.` or `,` dropped: `gitlab` or `github`, lower case. Any other value, or two such lines, is `did NOT run`: `/land-mr` stops, `/bead-loop` step 0 stops before claiming, and `--cleanup` stops the sweep. The adapter's ops other than `detect` also refuse an origin off that host's public site, `gitlab.com` or `github.com`, and a GitHub origin whose path is not `<owner>/<repo>` or a GitLab origin whose path is not `<group>/<project>` | `/land-mr` step 0, through `bead-loop host detect` and `auth`, and every host call after it; `/bead-loop` step 0 and `--cleanup`, through `bead-loop host detect` and `auth`, after which its own reads ask `gh` through the script on GitHub where they ask `glab` on GitLab; `/bead-prep` step 0, through `bead-loop host detect` and `auth`, and step 3's `host text` (added 2026-12-28), where a `did NOT run` skips step 3's close test alone and stops nothing | GitLab or GitHub |
| `Carve-outs block dispatch` | `/bead-loop` skips a plain carve-out, as for `yes` | yes | `yes` or `no`, prose after it | `/bead-loop` step 2 screen | `/bead-loop` |
| `Blocking labels` | none beyond the shared five | none | Label names, each taken exactly as written, case included; prose after the names is not a label; `none`. `/bead-prep` says to drop each name's backticks; `/bead-loop` says only "exactly as written", and whether it drops them is open | `/bead-loop` step 2 (`--exclude-label`), the read-back and arming check 4 (`--blocking`); `/bead-prep` step 1.1 | beads |
| `Max agents` | the CPU default stands, unless another line in the file holds both words below, or the file holds a NUL byte or starts with a UTF-16 byte-order mark, any of which stops the run | none | `bead-loop max-agents`: a line starting `**Max agents:**`, label case exact, after an optional UTF-8 byte-order mark, indent of any depth and `-`, `*` or `+` list marker, so a line indented four or more spaces, an indented code block in markdown, is still read as the cap; the marker may be left out, and a numbered `1.` is not one. The value is the first word after the label on that line, bare (a backticked `` `2` `` is invalid), a trailing `.` or `,` dropped: a whole number 1 to 999, or `none`. Anything else is `invalid` and stops the run. So does any other line, prose included, that holds both words in any case: `max` or `maximum` as a whole word, or run straight on into the other, followed later on the line by `agent` or `agents`, even inside a longer word (`max_agents`, `MaxAgents`, `Max subagents`, `max. agentic`, a `**Max Agents:**` label); or `agent` or `agents` followed by `max` or `maximum` as a whole word, or straight on (`Agents (max)`, `AgentsMax`). `maxed agents`, `maximize agent`, `--maxWorkers` beside `agent`, and `agentic` beside `maximal` do not count. The label inside a fenced block or twice on a line stops it too. `/bead-loop` step 1 and the comment above `cmd_max_agents` still say "1 or more"; the script's own match is the 1 to 999 here | `/bead-loop` step 1, through `bin/bead-loop` | `/bead-loop` |
| `Loop auto-merge` | off | none (and the default never arms) | On GitHub `/bead-loop` arms nothing, whatever the line says. Otherwise `none`, or `routine` with an arm command holding `<n>` and `<head-sha>` once each as words of their own, one simple command: outside those two words no quote, `\|`, `;`, `&`, `>`, `<`, backtick or `$(`, and no `NAME=value` first word. `bead-loop arm` also refuses a first word holding `=` or that is `<n>` or `<head-sha>`, and a word holding a newline or a CR. It runs the words as an argument list, never through a shell, so nothing is expanded: `--mr=<n>` is refused for its `<`, a `~` or `$VAR` as the program word names no program, and one as a later word reaches the arm program as literal text. `/bead-loop` says each fails closed, with nothing armed; for a later word that rests on the arm program refusing it | `/bead-loop` step 0 and step 5's arm | `/bead-loop` and GitLab |
| `Routine paths` | with `routine`, off | no line | Globs, each in backticks and separated from one another by spaces, all on the label's own line: a line that wraps turns loop auto-merge off. Prose may stand beside them, but every backticked word on the line is a glob, so prose there holds no backticks: a file name the prose names goes unbackticked, or a reader passes it as a glob (decided 2026-12-10 by the owner). The globs are shell `case` patterns on the whole repo-relative path, so `*` crosses `/`. The skill passes them with their backticks dropped, and `arm-paths` refuses a glob that still holds a backtick, comma, quote or `$` | `/bead-loop` step 0 and arming check 6 (`arm-paths --routine`) | `/bead-loop` |
| `Carve-out paths` | with `routine`, off | no line | As Routine paths, prose included: every backticked word on the line is a glob, and prose there holds no backticks; a file on both lists is a carve-out, a carve match ignores ASCII letter case, a path named as a case variant of a directory holding a carved file, or lying under a case variant of a carved file, is a carve-out, and a path holding a byte outside printable ASCII is outside both lists. The skill adds the protocol file, the arm script and its suite, its own `SKILL.md`, `bin/` and `agents/` and both reference files, at the fixed repo-relative paths in its own carve list, whatever the line says; a copy of a reference file at another path, such as this one, is carved out only if the line lists it | `/bead-loop` step 0 and arming check 6 (`arm-paths --carve`) | `/bead-loop` |
| `Risk paths` | every change is `unclassified`, which is not an error | no line | One or more levels, each its name and a colon, then its globs: ``docs/tests: `docs/*`; auth: `internal/auth/*` ``. The levels, lowest first: `docs/tests`, `internal`, `schema`, `auth`, `infra`, in lower case, in any order on the line. Globs as in Routine paths: each in backticks, all on the label's own line, shell `case` patterns on the whole repo-relative path, so `*` crosses `/`. A path must match a glob as written, letter case included; it then also counts under any higher level whose glob it matches with letter case ignored, as a carve match does. A path that git would quote (one holding a byte outside printable ASCII, a `"` or a `\`) matches none. Unlike Routine paths, the line holds no prose: only levels and globs, separated by spaces, commas or semicolons, so that a level or a glob written wrongly is refused rather than dropped. `doneness check` refuses anything else on it, an unknown level, one with no glob, a glob before the first level, and a glob that is not a valid pattern, holds a character outside printable ASCII, starts with `/` or `./`, or ends with `/`. It also refuses the label anywhere outside a code block or a comment but at the start of its one list item. `doneness risk` fails, line or no line, while the file has a code block that is never closed, is UTF-16 or holds a NUL byte. The line should give the protocol file a high level, since it holds the map. The change's level is the highest that any changed file matches, or `unclassified` when a file matches none or no file changed (decided 2026-12-27 by the owner) | `doneness risk`, which reads the line from the base of the range, so a change cannot set its own level; `/land-mr` runs it for the MR's Evidence section and risk label | portable |
| `Review before commit` | no review is asked for | no line | `gstack` or `none`, the first word after the label; prose may follow. `doneness check` refuses any other value, a second line, and the label misspelled or anywhere but at the start of its one list item, and the hook then refuses every commit. The hook also refuses every commit, line or no line, while the file has a code block that is never closed, is UTF-16 or holds a NUL byte, since the line may be there unread. With `gstack`, the hook refuses a commit unless the last `review` row that gstack's review log holds for the tree being committed is completed and converged, and its review started and ended on that tree. Findings left open do not count against it. A log that cannot be read refuses the commit too. It applies with or without a `.doneness.json` (decided 2026-12-27 by the owner: a setting, off by default) | `doneness land hook`, from the file in the work tree; the agent that `/write-scenarios` starts, which does the review before its commit | gstack |
| `Scenarios` | the repo does not use acceptance scenarios: `doneness scenarios` says so and exits 0 | no line | ``folder: `<path>`; run: `<command>`; environment: `<start command>` ``, or `environment: none` with no backticks: the three parts in that order, separated by semicolons, all on the label's own line, with no prose. The folder is a path from the repo root, not the root itself and not a glob. The commands run with `sh -c` at the root of the work tree, and hold no backtick. The start command must exit 0 once the environment is ready, leaving it running in the background in the same process group, which `doneness scenarios` stops when the run ends, passed or failed. `/bead-loop` can run it in several work trees at once, so it must be safe to, with a port of its own in each, and, where `timeout` or `gtimeout` is on `PATH`, it stops a run that takes longer than 540 seconds, start and scenarios together, and counts it as failed (`BEAD_LOOP_SCENARIO_CAP` changes that, but its caller gives up at 600). `doneness check` refuses any other shape, a second line, and the label misspelled or anywhere but at the start of its one list item. `doneness scenarios` fails, line or no line, while the file has a code block that is never closed, is UTF-16 or holds a NUL byte. **The folder stays out of the Gate**: new scenarios are committed before the code and fail until it exists, so a gate that ran them could refuse the commit that adds them. The run command also runs for a change with no scenarios of its own, so it must pass even before the repo has any, and it must not reuse a cached result, as `go test` does without `-count=1` (decided 2026-12-29 by the owner: opt-in per repo, by this line) | `doneness scenarios <sha>`, which reads the line from the default branch, `origin`'s where the repo has any remote (it exits 2 if none is named `origin`), so a change cannot alter it (a script that the commands name does come from the change, so keep it in the folder), fails if the branch changed a file in the folder after `<sha>`, the commit its implementer started from, and then runs the scenarios; `/write-scenarios`, which reads the line from `origin`'s default branch, stops without one, and has a separate agent write a bead's scenarios in the folder; `/land-mr`, which runs `doneness scenarios` after the gate and after each later fix when a scenario commit was passed to it or is recorded on the bead, opens no MR unless they pass, and gives the result in the Evidence section; `/bead-loop`, which has `/write-scenarios` run before it dispatches a bead and runs `doneness scenarios` itself at the hand-back | portable |
| `Pools` | one pool | no line | Pool names, as in the template's `` `laptop` (primary), `studio` ``: exactly one marked primary, each name `^[a-z0-9-]+$`, else the run stops before claiming | `/bead-loop` step 0 and the pool filter in step 2 | `/bead-loop` and beads, with `git config bead-loop.pool` per clone |
| `Claim tool` | `bd`: `/bead-loop` claims and releases with raw `bd` writes, as before the key existed | `bd` | `bops` or `bd`, the first word after the label; any other value, or two lines, stops the run before claiming. With `bops`, step 0 also needs `bops version` to answer contract 1 and `bead-loop bops-doctor` to print `doctor=ok`, every `bops doctor` check `ok`, so a `lock.mode` of `none` stops the run. bops's `lock.remote`, `origin` unless set, must name a git remote on the repository that holds the ledger's Dolt remote, so with a `<project>-beads` ledger project add a git remote for it and set `{"lock":{"remote":"<that remote>"}}` in `.bops.json`, or the `dolt_remote` check fails and step 0 stops. bops reads the forge's host from that remote's URL whatever `forge` says, so the remote must name the forge's real host, not an SSH host alias, or `bops land --verify` fails; `forge` only names the forge's kind, for a host whose name lacks gitlab or github. A userless `host:path` remote gives bops no host, so use `git@host:` or `https://`; setting `forge` instead makes bops assume gitlab.com or github.com, which works only on those two. Every clone needs that git remote, and a `lock.remote` in the user's `bops/config.json` or `BOPS_LOCK_REMOTE` overrides the committed one. Each bops call the script makes is capped, as a backstop to bops's own per-command deadline, at `BEAD_LOOP_BOPS_CAP` seconds, 120 by default, where `timeout` or `gtimeout` is on `PATH`. The orchestrator then claims with `bops claim`, from the main checkout because a bops claim belongs to the worktree that made it; excludes bops's `needs-human` and `needs:human` beads from the pick and the read-back; treats bops's `lost`, `refused` and `held` as a lost race and passes over that bead for the rest of the run, and a claim bops reports pending as not confirmed; lands a hand-back's MR with `bops land --verify` and then `bops release --reason done`, before any arming; and gives a bead back with `bops release --reason scope` or `abandoned`, never for a bead whose status is no longer `in_progress` or `open`. The loop still adds its own run label beside bops's `run:` label (decided 2026-11-14 by the owner), and its read-back and its label read after an unknown claim read bops's label. Agents and `/land-mr` never call bops. The post-merge sweep still closes with `bd` | `/bead-loop` step 0, step 2's claim and read-back, step 5's land, and Release a bead; `/bead-prep` step 0, for step 1.5's stale-claim release, which drops a trailing `.` and reads any other value, two lines or a given path that does not exist as `unknown`, withholding only that release | `/bead-loop`, `/bead-prep` and bops |
| `Agent preferences` | none | no line, so none | `bead-loop agent-prefs`: the text after `**Agent preferences:**`, a list item or not, with the lines indented deeper than it. Only a heading, a rule or another `**Label:**` line may follow it. `none` alone is none. It counts only as landed: a line that differs from the one on origin's default branch is `invalid`, an uncommitted or unpushed edit and a checkout that is behind included. So are two lines, another spelling of the label, one in a fenced block or an HTML comment, an empty value, one ending in a colon or holding a comment, and any other line after the value, an unindented list or a second paragraph included. `invalid` stops the run before claiming. The label holds the word `Agent`, so a value holding `max` or `maximum` on the label's line also stops it, under Max agents | `/bead-loop` step 0 and step 4, which puts it in each agent's brief; the agent's fixed rules win over it | `/bead-loop` |
| `GitLab issue sync` | nothing changes: only `configured` is acted on | not configured | `configured` or `not configured`, prose after it | `/bead-loop`: with `configured`, its report says candidates were not reconciled. Nothing reconciles yet | beads and GitLab |
| `Close contract` | stops, by the `/land-mr` rule; `/bead-loop --cleanup` stops too, since only a contract that gives the close to "a post-merge session or cleanup" lets it close | do not close at hand-off; comment the MR URL on the bead; the post-merge sweep closes | Prose: who closes the bead, when, and what the close records | `/land-mr` step 0 and hand-off; `/bead-loop --cleanup` step 1; dispatched agents | beads |

**Close contract is marked beads** because every reader closes or comments on a bead with
`bd`; a repo without beads keeps the key and rewrites its value.

## The default protocol, for a repo with none

`/bead-loop` runs a repo that has no protocol file on the values below, and `/land-mr`
lands its agents' work on them when passed `--protocol default`. Decided 2026-10-11 by the
owner: the loop falls back to built-in values and writes nothing to the repo. No protocol
file is generated and nothing lands for it, so a new repo can be looped before anyone writes
one. The values are conservative, not read from the repo and not asked, because no command
is safe to assume across repos. Two alternatives were rejected: writing a default file that
lands by MR, and shipping a default file beside the skill.

- **When it applies.** Only when no protocol-file path was given and `docs/agent-protocol.md`
  does not exist in the main checkout. If after its fetch `/bead-loop` finds the file on
  `origin/<default branch>`, it stops and says to sync the default branch. A path given as
  an argument that does not exist still stops: that is a typo, not a repo with none. A repo
  with a protocol file uses it exactly as before. The default never fills in a value that
  file leaves out.
- **How it relates to [the template](#template-for-a-repos-protocol-file).** It is the
  template with every line filled in except Host, Routine paths, Carve-out paths, Risk paths,
  Review before commit, Scenarios, Pools, Claim tool and Agent preferences, which it leaves out, so each takes its **Missing** behaviour under
  [Each key](#each-key-of-v4). To change a value, copy the block below to
  `docs/agent-protocol.md`, replace `<default branch>` with the branch, add the link to
  `reference-agent-dispatch.md`, edit what differs, and land it like any other change. From
  the next run on, that file is read and this section is not.
- **The run says it is on the default.** `/bead-loop` step 0 prints
  `protocol: default (no docs/agent-protocol.md)` and then every value below as it supplies
  it, with the default branch it found written in, so a human can see the run is not using a
  reviewed file.

```markdown
# Agent protocol: default (this repo has no protocol file)

- **Gate:** none. No command runs before commit; the landing skill's one `/review` still runs.
- **Isolation:** the Agent tool's worktree. Branch pattern `<type>/<slug>-<suffix>`, where
  `<type>` is `feat`, `fix`, `docs` or `chore` and `<suffix>` is the bead ID's part after
  the prefix, dots removed. No per-worktree setup.
- **Landing path:** a branch and an MR that a human merges; no auto-merge. `/land-mr`.
  **Target branch:** `<default branch>`.
  **Commit subject:** the bead ID in parentheses at the end of each subject. No exemption:
  every commit names its bead.
  **Open the MR with:** on GitLab, push options,
  `-o merge_request.create -o merge_request.target=<default branch>`; on GitHub, which
  ignores push options, a push and then `gh pr create`.
  **MR body:** nothing required.
  **Pre-push audit:** none.
- **Carve-outs:** none.
- **Carve-outs block dispatch:** yes.
- **Blocking labels:** none.
- **Max agents:** none.
- **Loop auto-merge:** none.
- **GitLab issue sync:** not configured.
- **Close contract:** do not close the bead at hand-off. Add a comment with the MR URL,
  `bd comments add <id> "MR: <url> (<short sha>)"`, not a note, then run `bd dolt push`.
  After a human merges, post-merge cleanup (the sweep,
  `/bead-loop --cleanup`), started in the user's own message, closes it with
  `bd close <id> --reason "merged via !<n> (<sha>)"`.
```

There is no Pools line, so there is one pool. There is no Host line, so origin's URL names
the host, and an origin on neither `gitlab.com` nor `github.com` stops `/land-mr`, and
`/bead-loop` before claiming (decided 2026-12-01 by the owner). The block's Open the MR
with names a value for each host, so the default needs no Host line to land.

- **`<default branch>` is looked up, never guessed.** In the main checkout,
  `git symbolic-ref --short refs/remotes/origin/HEAD` prints `origin/<branch>`; the value is
  what follows `origin/`. It is chosen over `glab repo view` because it is local and is the
  read `/land-mr` step 0 makes for `--protocol default`, so the orchestrator and the agent
  cannot disagree about it. If it fails or prints no `origin/` name, stop before claiming,
  and say that `git remote set-head origin --auto` sets it. That is a write to the clone,
  so the user runs it.
- **It never arms auto-merge**, whatever arming
  ([The `/bead-loop` skill](reference-agent-dispatch.md#the-bead-loop-skill)) comes to
  allow for a protocol file. On the default, `/bead-loop` step 0 prints
  `loop auto-merge: off (default protocol)` without reading further: a default has no
  reviewed Routine or Carve-out paths to arm against.
  `/land-mr` never arms on any protocol.
- **Adding `docs/agent-protocol.md` stops `/land-mr` on the default**, as changing the file
  does on a file: the work cannot set the rules the next run lands by. A human lands it.
- **What the conservative list costs**, checked when it was adopted, since the owner took it
  as a list rather than line by line:
  - *Gate none.* The one `/review` is the only check before the MR, and the MR's pipeline,
    if the repo has one, is the next. A repo with tests needs a protocol file to have them
    run before commit.
  - *Carve-outs none.* No MR is marked `carve-out y`, so a diff touching the repo's CI or
    agent instructions reads like any other in the report. It holds because every MR waits
    for a human, but the person merging gets no hint to read more closely.
  - *Carve-outs block dispatch yes.* Moot with no carve-outs. It is kept so a repo that
    copies the block and adds carve-outs starts with the safer value.
  - The rest (no Blocking labels beyond the shared filter, no Max agents, one pool, GitLab
    issue sync not configured, Loop auto-merge none, no Claim tool line, so `bd`) holds as
    written: each is the value the skill already takes when its line is absent.
  - *Close contract, the close in the post-merge sweep.* Unlike the keys in the bullet
    above, this line is required: like Gate, Carve-outs and the Landing path values, a
    missing Close contract stops `/land-mr`, and it stops `/bead-loop --cleanup` whatever
    the landing skill (its row in [Each key](#each-key-of-v4)). The default's value is the
    conservative one, since no agent closes a bead.

## Checking another repo's file

To check a repo's protocol file, compare it with [Each key](#each-key-of-v4), key by key,
at a named commit. A key the file leaves out is not filled in by [the default
protocol](#the-default-protocol-for-a-repo-with-none), so read each omitted key under the
table's **Missing** column, not its Default. A reading changes no rule here. Record a
reading privately, not in this file, and file a mismatch that needs a decision as a bead in
a private ledger, never a public one: in a public repo either would name the other repo.

**`doneness check` does the mechanical part** for the repo it runs in: it fails on a
required key that is missing, on a label that is misspelled or given twice, on a value
outside its key's parse shape, and on a code block that is never closed. It cannot judge
prose, so a Gate or Carve-outs line need only hold something. It reads Host, Max agents and
Agent preferences by the `bead-loop` script's own rules, but does not ask whether the Agent
preferences line has landed on origin, which is a fact about the branch and not the file. A
file need not say which `v:` it is written in; one that says a newer version than doneness
knows fails.

**`doneness adopt` writes the file for a repo with none**: the harness defaults, under an
org's overlay (`--org-protocol <file>`, the same labelled lines, none required). It never
edits a file that exists. There it prints the lines the file lacks, those only the overlay
gives and the required ones, with the place for each, and it does not report READY until a
person has added them. A value the file already has wins over the overlay's. The skills read
only the repo's file, so an overlay reaches an existing file only that way. An overlay's
Host, Max agents and Agent preferences must be list items of their own, not nested in
another, though the script reads a repo's file more loosely. An overlay may write
`<default branch>`, as the default protocol does, where each repo's own branch belongs.

Both accept four lines that are not keys of `v:4`:
`- **Risk paths:**`, `- **Review before commit:**` and `- **Scenarios:**`, in the table above, and
`- **Harness version:**`, a release such as `v1.2.3`, or `none`. Each is optional, and adopt writes it, or asks for it, only where the
overlay gives one.

## Version history

- **Bump `v:` when the format changes**: a key added, removed or renamed, or a change to a
  key's parse shape, its default or what a skill does when its line is missing. Add a row
  below saying what changed. No skill reads a version from a repo's protocol file, so a
  repo checking its file compares it with the whole key table, not with the rows since
  some version.
- **Do not bump it for prose** that leaves every key's meaning alone, such as a reworded
  explanation or a corrected date.

| `v:` | Date | What changed |
|---|---|---|
| `v:1` | 2026-11-04 | First specified: the eighteen keys of `v:1`'s [Each key](#each-key-of-v4), as the template and the default protocol held them on that date, but for the template's Max agents range, tightened from "1 or more" to the 1 to 999 the script enforces, each with what a missing line does, its default, parse shape, readers and portability |
| `v:2` | 2026-12-01 | `Host` added, optional, read through `bead-loop host`, on the owner's decision of that day. `Open the MR with` takes GitHub's create, `gh pr create`, beside GitLab's push options and `glab mr create`, and the default protocol's value is per host. The `Claim tool` row, added after `v:1` with no bump, is part of this version too, so it holds twenty keys |
| `v:3` | 2026-12-11 | `Routine paths` and `Carve-out paths` may hold prose beside their globs: every backticked word on the line is a glob, and prose there holds no backticks (decided 2026-12-10 by the owner). `/bead-loop` arming check 6 says the same; step 0, which prints the path lines, does not. A line of backticked globs alone reads as it did under `v:2`. A word outside the backticks is not a glob, so a glob written without them is not read, and nothing reports it |
| `v:4` | 2026-12-24 | `Agent preferences` added, optional, read through `bead-loop agent-prefs`; a file without it reads as it did under `v:3` |
