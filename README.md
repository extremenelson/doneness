# doneness

Make a repository safe for parallel Claude Code agents: one command gives it
an **enforced definition of done**. A Claude Code Stop hook runs the repo's own
check before an agent may finish, the check is only allowed to verify (never
rewrite files), checks share a machine-wide concurrency cap, and every pass
leaves a receipt tied to the exact tree that was tested. It is built against
mistakes, not adversaries: [What the guarantee covers](#what-the-guarantee-covers)
says what that does and does not promise.

```sh
go install github.com/extremenelson/doneness@latest

cd your-repo
doneness adopt            # dry run: shows the detected check and every file it would change
doneness adopt --apply    # write them, run the gate once: READY / NOT READY
```

## Commands

| Command | What it does |
|---|---|
| `doneness adopt [--apply]` | Retrofit the current repository (see below). Dry run by default. |
| `doneness check` | Run the check from `.doneness.json` and record a receipt when it passes. |
| `doneness status [<rev>]` | Is the working tree (or `<rev>`) proven, and which hooks are registered? Never runs the check. |
| `doneness hook` | The Claude Code Stop hook (installed by `adopt` and `new`; you don't run it by hand). |
| `doneness handback` | The Claude Code SubagentStop hook, installed the same way: refuses, once, a stop that leaves work unlanded ([Hand-back hook](#hand-back-hook)). |
| `doneness new [flags] <name>` | Scaffold a new Go project with the gate already wired in. |
| `doneness leak <mode>` | Find text a private denylist forbids before it is published (see below). |
| `doneness land hook` | The Claude Code PreToolUse hook, installed the same way: leaves merging to a human ([below](#doneness-land-hook)). |
| `doneness intake` | Open a bead from an alarm, failed deploy or error spike, or add a repeat to it ([`docs/signal-intake.md`](docs/signal-intake.md)). The bead loop's sweep also files through it a question about each merge request a person rejected or changed. |
| `doneness metrics [--days N] [--json]` | How this repository's bead loop did (default 7 days): slot use, claim-to-MR and MR-to-merge times, rework, stranded hand-backs, gate refusals, each with its source. Needs bd, and gh or glab. Exits 0 when complete, 1 when printed without the host's data, 2 on an error. |
| `doneness risk [--json] <base>..<head>` | The risk level of a change, from the paths it touches ([Rating a change](#rating-a-change)). Reads the local repository only. |
| `doneness scenarios [--start-timeout <time>] <sha>` | Checks that the acceptance scenarios are unchanged since commit `<sha>`, then runs them ([Acceptance scenarios](#acceptance-scenarios)). |
| `doneness upgrade [--bead <id>] [<version>]` | Move the doneness version this repository pins, in one commit on a new branch ([Pinning a version](#pinning-a-version)). |
| `doneness version` | Print this binary's version: the tag, for a released build. |

### Exit status

| Command | 0 | 1 | 2 | 3 | 4 | 130 |
|---|---|---|---|---|---|---|
| `check` | pass (or cached pass) | check failed | config error, incl. command not found or an invalid protocol file | the check changed the tree | timed out | interrupted |
| `status` | proven | not proven | error | | | |
| `adopt` | plan shown, or READY | NOT READY (files written, but the gate is red or your protocol file lacks lines) | error | | | |
| `leak` | clean, or no denylist (warns) | found | usage or setup error, incl. no denylist where [one is required](#doneness-leak); in `hook` mode, block | | | |
| `land hook` | the command may run | | refused, with the reason on stderr; or a usage error | | | |
| `intake` | all recorded | some not recorded | bad payload or setup error | | | |
| `risk` | level printed, whatever it is | | error, incl. an invalid **Risk paths** line | | | |
| `scenarios` | passed, or no **Scenarios** line | a scenario changed or failed, the environment did not start, or `<sha>` is not an ancestor of `HEAD` | error, incl. an invalid **Scenarios** line | | | interrupted |
| `upgrade` | committed, or already pinned | | error; nothing changed | | | |

"Command not found" is detected from the shell's exit 127 on a best-effort
basis: a tool missing inside `make` or later in an `&&` chain shows up as an
ordinary failure.

## `doneness adopt`

Adopt detects the repository's own check command, in this order:

1. **Makefile / justfile:** an aggregate target (`check`, `ci`, `verify`), else
   the existing format-check (`fmt`, `format`, `fmt-check`, `format:check`, ...),
   `lint`, `vet`, `typecheck` and `test` targets joined with `&&`. If the repo's
   own `test` target is missing or excluded, the language's test runner
   (`go test ./...`, `cargo test`) takes its place.
2. **package.json:** the same rule for scripts, run with the package manager
   its lockfile names (pnpm, yarn, bun, else npm).
3. **Toolchain defaults:** `go vet ./... && go test ./...` for Go;
   `cargo test` for Cargo, preceded by `cargo fmt --all --check` and clippy only
   when the repo's CI runs them (keeping its `-D warnings` choice), so the gate
   is never stricter than the project's own standard.

Targets and scripts that rewrite files are excluded, including through
prerequisites, and the plan says why: `--fix`, `--write`, `-w`, a formatter or
`tidy` without a check flag, `go get`, `go generate`, `go mod vendor`,
`cargo update`, and package-manager installs without a frozen-lockfile flag
(`npm ci` is fine). Pass `--cmd "<command>"` to choose the command yourself;
a re-run keeps the command already in `.doneness.json`.

With `--apply` it writes:

- **`.doneness.json`**: `{"gate": {"command": "..."}}`. Commit it, so new
  worktrees inherit the gate.
- **Three Claude Code hooks** ([below](#the-hooks-adopt-registers)): by default in
  your personal `.claude/settings.local.json` in the main checkout (Claude Code
  reads that file for every worktree), pinned to this binary's absolute path, and
  added to `.git/info/exclude` if git doesn't already ignore it. With `--shared`
  they go in the committed `.claude/settings.json` instead, as a minimal edit that
  keeps the file's formatting, looking `doneness` up on `PATH`. Every other setting
  and hook stays.
- **A rules block** in `CLAUDE.md` (else `AGENTS.md`, else a new `CLAUDE.md`)
  between `<!-- doneness:begin ... -->` and `<!-- doneness:end -->` markers. A
  re-run replaces it.
- **The agent protocol file**, `docs/agent-protocol.md`: the per-repo values the
  landing and loop skills read, in the format
  [`docs/reference-protocol-file.md`](docs/reference-protocol-file.md) specifies.
  Its values are defaults, with the host and default branch detected from git,
  under your organization's overlay, a file of the same labelled lines passed as
  `--org-protocol <file>`. Adopt writes the file only when there is none, and
  never edits one that exists. There it prints the lines still missing, from the
  defaults and the overlay, and where each goes. You add them, and adopt says
  NOT READY until they are in; what the file already says wins over both.
  `doneness check` fails (exit 2) while the file lacks a value the skills need or
  holds an invalid one. A repository without the file passes.

It never moves the repository, commits, pushes or touches CI files. Running the
gate records a receipt in `refs/notes/doneness` (git notes are not pushed
by default) and keeps state under `$XDG_STATE_HOME/doneness`
(`~/.local/state/doneness` by default).

### The hooks adopt registers

| Hook | Event | What it does | If `doneness` is missing, too old or crashes |
|---|---|---|---|
| Stop hook | `Stop` | Runs the check before an agent may finish ([In Claude Code](#in-claude-code)). | Missing: the stop goes through, with a warning. |
| Land hook | `PreToolUse`, matcher `Bash\|Monitor` | Leaves merging to a human ([`doneness land hook`](#doneness-land-hook)). | **Every shell command is refused**, and the refusal says why. |
| Hand-back hook | `SubagentStop` | Refuses, once, a dispatched agent's stop that leaves work unlanded ([Hand-back hook](#hand-back-hook)). | The stop goes through, with a note on stderr. |

With `--shared`, and in a project from `doneness new`, that holds for everyone who
opens the repository in Claude Code: without a current `doneness` on their `PATH`,
the land hook refuses every shell command they or their agents ask Claude for. Have
them install it before you commit the file. `doneness status` shows which file
registers each hook.

**A repository you adopted before the land and hand-back hooks existed** gets them
when you adopt it again. Upgrade `doneness`, then in the repository run
`doneness adopt` to see the change and `doneness adopt --apply` to make it, with the
flags you used the first time (`--shared` above all: without it the hooks go in your
personal file as well). A copy of one of these hooks that is already there, even one
written by hand, is replaced where it is, never doubled, and keeps its group's
matcher; adopt and `status` warn if that matcher leaves out shell commands (land
hook) or agent types (hand-back hook). A command that only mentions a hook, in a
message or a comment, is not a copy: it stays, and the hook is added beside it. A
replaced copy loses the keys that would stop it from working: `async`,
`asyncRewake`, `if`, `args` and `shell`. If the copy's command does more than run
doneness, such as `./guard.sh && doneness land hook`, adopt leaves it as it is and
warns: move the rest to a hook of its own and adopt again.
A project from `doneness new` is updated the same way, with `--shared`.

**To remove a hook**, delete its entry from the settings file `doneness status` names:
the group under `hooks` whose `command` runs `doneness hook`, `doneness land hook` or
`doneness handback`. The three are independent. Adopting again puts it back.

## Pinning a version

A new doneness can change what a repository's gate does. To say which release a
repository expects, add a line to its `docs/agent-protocol.md`:

```markdown
- **Harness version:** v1.2.3
```

`doneness check` then warns when it is another version. It also warns when it is a
local build, not a release, because such a build cannot be compared with a pin. The pin is a declaration only: it never changes the exit status, and doneness
never looks for, downloads or runs another version. With no such line, or `none`,
there is no warning.

`doneness upgrade` moves the pin to the latest GitHub release, or to the version
you name. It changes that one line, in one commit on a new branch. Your checkout
stays as it is, uncommitted work included; `git switch` to the branch when you
want it:

```sh
git fetch origin
doneness upgrade --bead proj-12          # the latest release
doneness upgrade --bead proj-12 v1.3.0   # a named one, not looked up
```

- The branch starts at `origin/<target branch>`, as last fetched, else at the local
  target branch. The target comes from the protocol file; with none there, it is the
  current commit. `--branch` replaces the default name,
  `chore/harness-<version>-<bead suffix>`.
- The bead ID goes in parentheses at the end of the commit subject. `--bead` is
  required when the protocol's **Commit subject** mentions a bead.
- It commits in a temporary work tree, and your commit hooks run there, on a
  detached HEAD and without your ignored files, such as `node_modules`. If one
  refuses or adds to the commit, or anything else fails, there is no new branch.
  Hooks do not run at all if `core.hooksPath` is a relative path to an ignored
  directory.
- It refuses to move the pin back to a latest release that is older; name the
  version to do that.
- It does not add a missing line: write the first pin yourself.
- It stops at the commit. It pushes nothing, opens no pull request, and installs
  neither the binary nor the plugin; it prints how to install the binary.

## Rating a change

`doneness risk origin/main..HEAD` prints how risky a change is, worked out from its
paths alone, and the files that decided it. The levels, lowest first, are docs/tests,
internal, schema, auth and infra. Which paths have which level is a line you add to
`docs/agent-protocol.md`:

```markdown
- **Risk paths:** docs/tests: `docs/*` `*_test.go`; internal: `internal/*`; infra: `.github/*` `docs/agent-protocol.md`
```

Give `docs/agent-protocol.md` a high level, as here: it holds this map and the rules
agents work by.

- The change's level is the highest that any of its files matches.
- If any file matches no level, the change is `unclassified`, so a gap in the map
  shows. The highest level that did match is printed too. With no such line, every
  change is unclassified, as is a range that changes no file.
- The change is what the range's right side did since it left the left side. A rename
  counts under its old and its new path.
- The line is read from the left side, so a change cannot set its own level.

`--json` prints `level`, `decided_by`, `highest_matched` (empty when nothing matched)
and `highest_matched_files`.
[The format reference](docs/reference-protocol-file.md#each-key-of-v4) has the rules for
the globs, and `doneness check` fails on a line that breaks them.

## Acceptance scenarios

An agent that writes both the code and its tests can get both wrong in the same way.
Acceptance scenarios are tests that someone else, such as a second agent, commits
before the code is written. `doneness scenarios <sha>` checks that the implementer
left them alone and that they pass. `<sha>` is the commit the implementer started
from. The [`write-scenarios`](skills/write-scenarios/SKILL.md) skill has a separate
agent write and commit them. To use both, add a line to `docs/agent-protocol.md`:

```markdown
- **Scenarios:** folder: `test/scenarios`; run: `go test -count=1 -tags scenarios ./test/scenarios/...`; environment: `./test/scenarios/start-fake-cloud`
```

The environment is a command that starts what the scenarios run against, or `none`,
without backticks. The run command must not reuse an earlier result: `-count=1` is
there because Go would otherwise report a cached pass even after the code behind the
fake cloud broke. `doneness scenarios`:

1. Reads the line from the default branch, as last fetched, so a branch cannot change
   it. With no line there, it says the scenarios are not used and exits 0. In a
   repository that has remotes, one must be named `origin`, or it exits 2; with no
   remote, it reads the local default branch.
2. Fails unless `<sha>` is an ancestor of `HEAD`.
3. Fails if a file in the folder was added, changed or deleted since `<sha>`, and
   names each one. Uncommitted changes count, but ignored files do not. Neither do
   changes that came from merging the default branch, unless they conflicted with the
   scenarios at `<sha>`.
4. Starts the environment, runs the run command, and stops the environment, whether
   the scenarios passed or not.

Only the folder is compared. A script or Makefile target that the commands name comes
from the branch, so keep the scripts in the folder, as the start script is above.

The result is one line on stdout, with any changed files listed under it. If it says
there are no files in the folder to compare, either no scenario is committed yet or the
line names the wrong folder. If the line on the default branch names another folder than
it did when the branch started from or last merged that branch, the command exits 2 and
says to merge it first. It also exits 2, on every platform, if a committed or staged
file's folder differs from the scenarios folder only in letter case, such as
`Test/scenarios/a`: macOS would put that file among the scenarios, where it is not
compared. What the commands print goes to stderr.

**The start command** must exit 0 once the environment is ready, and leave it running
in the background:

```sh
#!/bin/sh
if curl -s localhost:8099 >/dev/null; then echo "port 8099 is taken" >&2; exit 1; fi
./fake-cloud --port 8099 &
until curl -fs localhost:8099/health; do
  kill -0 $! || exit 1   # it ended before it was ready
  sleep 0.2
done
kill -0 $!               # or another server answered
```

Without these checks, a server that another worktree left on the port could answer in its
place. They can still miss one that starts at the same moment, so worktrees that run
scenarios at the same time need a port each.

The start command has two minutes, or `--start-timeout`. Afterwards everything it left in
its process group gets SIGTERM, then SIGKILL ten seconds later. Something it starts
elsewhere, such as a detached container, is not stopped: run `docker compose up &`, not
`docker compose up -d`. Inside a container that has no init process, stopping can take
the whole ten seconds; `docker run --init` gives it one.

**Keep the folder out of the normal gate**, the command in `.doneness.json`. New
scenarios fail until the code exists, so a gate that ran them would refuse the commit
that adds them. In Go, for example, give them a build tag that only the run command
sets, as above. For a branch with no new scenarios, `<sha>` is the commit it started
from, so the existing ones are still protected. The run command runs then too, so it
must pass even before the repository has any scenarios. Both commands above fail while
the folder is missing, so commit it with the line, holding only the start script and a
`doc.go` without the build tag.

The [`land-mr`](skills/land-mr/SKILL.md) skill runs this check before it opens a pull
request, and puts the result in the Evidence section. It does so only when a scenario commit
is passed to it or recorded on the bead. For any other branch, run the command yourself with
the commit the branch started from. If the protocol file has a **Risk paths** line, give the
folder a level there, or every pull request that adds scenarios is `unclassified`.

In a repository with the line, the [`bead-loop`](skills/bead-loop/SKILL.md) skill does all of
this for each bead: it has the scenarios written before it starts the implementer, and runs
them itself when the implementer hands back.

Like the gate, this catches mistakes and does not stop a determined bypass. It needs
git 2.38 or later. In a shallow clone that lacks the history it compares, it exits 2 and
says to run `git fetch --unshallow`.

## How the gate works

1. **Tree hash.** The gate hashes the work tree as it is on disk (tracked,
   modified and untracked-but-not-ignored files) through a temporary copy of
   the index; the real index is never touched.
2. **Cache.** If a receipt for that tree matches the command, the config, the
   doneness version and the OS/arch, it is a cached pass: nothing reruns.
3. **Slot.** Checks share a machine-wide cap across every repository and
   worktree: `$DONENESS_SLOTS`, else `{"slots": N}` in
   `~/.config/doneness/config.json`, else a quarter of the CPUs.
4. **Run.** `sh -c <command>` at the repository's top level, in its own process
   group, with `CI=1` (unless already set) and an empty stdin, so tools take
   their non-interactive, non-writing path. On a timeout or Ctrl-C the whole
   process group is stopped; leftover background processes are killed too.
5. **Guard.** If the tree changed while the check ran, the gate fails
   (exit 3): a gate must only verify.
6. **Receipt.** A pass is recorded as a git note on the tree. Failures are kept
   locally, so `--status` can say `unproven (last attempt RED: failed)`.

### In Claude Code

The Stop hook runs the gate on every stop. While it is red, the agent is sent
back with the failure, the files the check changed, and the last 60 lines of
output. After 3 red attempts in a session the stop is allowed but reported as
**NOT DONE**, so a gate that cannot go green never traps the agent.

### Hand-back hook

`doneness handback` is a separate hook, for the SubagentStop event, which `adopt`
and `new` [register](#the-hooks-adopt-registers). It refuses a dispatched agent's stop
(exit status 2, with what is left on stderr) when the agent's own worktree,
`.claude/worktrees/agent-<agent_id>`, has uncommitted or untracked files, or
commits that are on no remote ref. It says nothing in any other directory. It is a
nudge, not a gate: the next stop goes through, and so does one it cannot check,
with a one-line note.

It looks only at the commits `HEAD` reaches, so it misses those on a branch the agent
switched away from. It cannot tell who made a commit: a worktree cut from unpushed
commits, or in a repository with no remote, is refused once for those too.

### What the guarantee covers

- **Claude Code only.** The Stop hook is a Claude Code feature. Other agents
  get the rules block, which is advisory.
- **Mistakes, not adversaries.** The gate stops an agent from finishing early
  or over a red check. An agent with a shell could still edit `.doneness.json`,
  remove the hook or write a fake note; `doneness status` makes that visible
  (config drift since the default branch, a missing hook) rather than
  impossible. Receipts are local and advisory.

### What the cache does not see

A receipt is keyed to the tree, the command and config, the doneness version and
the OS/arch. It does not cover environment variables, tool versions, ignored
files (`.env`, `node_modules`, build output) or the working trees of
submodules (recorded only as their commit). If any of those matter, run
`doneness check --no-cache`. Rebuilding doneness changes its version, so receipts
from an earlier build stop counting.

Every gate run stores the hashed files as loose git objects; a repository with
large untracked, unignored files grows `.git/objects` until git's own garbage
collection runs.

## `doneness leak`

A public repository is good evidence that a project works, but work done in a
private context leaks into it easily: an employer's name, an internal project,
a ticket ID. `doneness leak` checks for that text before it is published,
against a denylist that stays private.

The denylist lives outside the repository: `$DONENESS_DENYLIST`, else
`$XDG_CONFIG_HOME/doneness/denylist`, else `~/.config/doneness/denylist`, or
`--denylist <path>`. Each line is a case-insensitive regular expression (Go
RE2 syntax); blank lines and lines starting with `#` are ignored, so a
pattern that begins with a literal `#`, such as a channel name, is written
`\#`. A `#` line with no space after its `#`s warns, by line number, that it
may be such a pattern left unescaped. A UTF-8 byte-order mark at the start of
a line is ignored. With no
denylist, or one with no patterns, every mode that scans warns once and
passes, except the ledger's publish-time guard, which refuses the push.

On a machine that must have a denylist, turn the warning into a refusal, so
that losing the file does not pass unnoticed:

```sh
git config --global doneness.requireDenylist true
```

Without a denylist that has patterns, `files`, `commits`, `pre-push`, `beads`
and `hook` then exit 2, naming the setting and the path where they expected
the denylist. They read the setting with
`git config --type=bool --get doneness.requireDenylist`, and only when there is
no usable denylist; a value git cannot read as a boolean, or a git that cannot
be run, refuses too. `doneness intake` does not read the setting: it still
warns and records the signal.

The setting follows git's own rules, which leaves two gaps. A repository's
local config overrides the global one, so `false` there turns it off; `hook`
reads it from the session's working directory, not from a repository the
command names with `cd` or `-C`. And a
process with another `HOME` (`sudo`, cron, a container) finds neither the
denylist nor the global setting; where that matters, set it with
`git config --system`.

| Mode | Scans |
|---|---|
| `files` | the path and text of every tracked file in the working tree (binary files' text and symlinks skipped) |
| `commits <revs>...` | the raw commit object (every header, `mergetag` and other extra headers included, and the whole message, past any NUL), paths and added lines of the commits `git rev-list` selects, e.g. `origin/main..HEAD`; every file's bytes are read as text, without textconv. A pattern sees each header line with its keyword (`author Name <email>`, `tree `), but not the object names or timestamps, so a short hex or numeric pattern does not match them at random. A commit with an `encoding` header is scanned again as `git log` re-encodes its people and message to UTF-8 |
| `pre-push <remote> [<url>]` | git's pre-push hook: what the push would publish: the pushed ref names, annotated tags' text and the commits the remote does not hold yet (read from the URL with `git ls-remote`; without a URL, or where that fails, every commit the pushed refs reach that the remote does not hold at a ref pushed, the failure with a warning); a ref at a tree or blob is refused. With no refs on stdin it scans every local branch and tag, and `HEAD`, instead (below) |

Three further modes — `beads`, `install` and `hook` — guard a beads ledger
published from the same workspace. They need bd, Dolt and bops on `PATH`, and
they are the author's own tooling rather than part of the gate:
[`docs/leak-ledger.md`](docs/leak-ledger.md) documents them, what they do
and do not promise, and bd's other ways to publish a ledger (backups, exports,
tracker syncs) with how to turn each off.

A finding names the place (`file:line`, a short commit and file, or a bead
and field) and the denylist line that matched. It never prints the pattern or
the matched text, so a report is safe in a public CI log. A path, key or ID
that itself matches is withheld, and named by its position instead.

**Wiring it in.** The pre-push hook is per clone. Paste this in a working tree
of the repository, the outer parentheses included: they keep a refusal from
closing your shell. `git rev-parse --git-path hooks` names the directory git
really runs hooks from, in a linked worktree and under `core.hooksPath` too:

```sh
(
no() { echo "pre-push hook not installed: $1" >&2; exit 1; }
top=$(git rev-parse --show-toplevel) && cd "$top" || exit
hd=$(git rev-parse --git-path hooks) || exit
scope=$(git config --show-scope --get core.hooksPath) || [ $? -eq 1 ] || exit
case $scope in
''|local*|worktree*) ;;
*) no "core.hooksPath is not set by this repository, so $hd may serve others too" ;;
esac
d=$hd
until [ -d "$d" ]; do d=$(dirname "$d"); done
[ "$(git -C "$d" rev-parse --is-inside-work-tree 2>/dev/null)" != true ] ||
no "$hd is inside a working tree, where a commit or branch switch can change it"
h="$hd/pre-push"
if [ -e "$h" ] || [ -L "$h" ]; then no "$h is already there: chain it by hand"; fi
mkdir -p "$hd" && printf '#!/bin/sh\nexec doneness leak pre-push "$@"\n' > "$h" && chmod +x "$h"
)
```

It installs nothing in three cases, and says which:

- **`core.hooksPath` comes from global or system config.** That one directory
  serves every repository on the machine, and the lint would refuse pushes
  where the denylisted names belong. To wire in this repository alone, give it
  its own directory and paste the snippet again:
  `git config --local core.hooksPath "$(git rev-parse --path-format=absolute --git-common-dir)/hooks"`.
  The global hooks then no longer run here. The path is absolute, so set it
  again if you move the repository, or its hooks stop running without a
  warning. A `.git/hooks` that is a symlink to a shared directory has the same
  machine-wide effect, and the snippet does not check for one.
- **The hooks directory is inside a working tree**, as with a tracked
  `.githooks`. The hook could be committed, or replaced by a branch switch. If
  you accept that, chain it by hand: put `doneness leak pre-push "$@" || exit`
  in that directory's `pre-push`, after the `#!/bin/sh` line, and make the file
  executable. If the hook already runs something that reads stdin, use the form
  below instead. If a hook manager generates the directory, as husky does
  `.husky/_`, edit the manager's own hook file (`.husky/pre-push`), because it
  rewrites the generated one. Once committed, the hook needs `doneness` on the
  `PATH` of everyone who uses it.
- **A `pre-push` hook is already there.** Chain it as below.

Git hands the hook its ref list on stdin once, and whichever program reads it
first leaves nothing for the next. So where a pre-push hook is already there
(git-lfs installs one), do not just add a line to it: give each program its
own copy. For git-lfs's hook that is:

```sh
#!/bin/sh
command -v git-lfs >/dev/null 2>&1 || { echo "git-lfs is not on PATH" >&2; exit 2; }
in=$(cat)
printf '%s\n' "$in" | doneness leak pre-push "$@" || exit
printf '%s\n' "$in" | git lfs pre-push "$@"
```

`git lfs install --force` and `git lfs update --force` each rewrite this hook
and drop the doneness line without a warning, so check the hook after running
either.

Git also sends an empty list on a push with nothing to send (all up to date,
or refused as a non-fast-forward), and `doneness leak pre-push` cannot tell
that from a list something else read first. So on an empty stdin it scans the
clone's own refs instead: the names of all local branches and tags, and the
annotated tags' text and the commits reachable from a branch, a tag or `HEAD`
that the remote does not hold. Where the remote cannot be listed, or the hook
passes no URL, it warns and scans everything those refs reach.

This costs one listing of the remote, and a private local branch or tag that
holds a listed term blocks even a push with nothing to send. So does a listed
term in the name of any local branch or tag, one the remote already holds
included, and a local tag at a tree or blob that the remote does not hold. A
clean scan says nothing, so it is no sign that the hook is chained right; the
limits below say what it misses.

**Limits.** A leak removed in a later commit is still caught, because the
commits it lives in would be published; the only fix is to rewrite that
history before the first push. Text pushed before the hook was in place is
already public. What these modes do not see:

- `files` reads the working tree, not what is staged, so it skips a path that
  sparse checkout or skip-worktree leaves out of it; `commits` and `pre-push`
  cover what is committed, those paths included. A tag's name and text are
  scanned only when `pre-push` sees it pushed, or gets an empty stdin. The
  base64 lines of a signature (the block that ends a signed tag's text or the
  tag a `mergetag` header embeds, or a `gpgsig` header) are not scanned, to
  spare false positives; other text there, and an armor block anywhere else,
  still is. Notes are not scanned. Text in an encoding other than ASCII-compatible bytes (UTF-16) or in
  a compressed file (docx, pdf, gz) is not matched, and Git LFS content is
  not scanned.
- `pre-push` skips the commits the remote already holds at a branch or tag,
  as `git ls-remote` on the URL git passes reports them (a `doneness::` URL
  at the URL it wraps), taking those as public already; local
  remote-tracking refs and other remote refs (pull requests, review changes)
  are not trusted. On a host where a branch or tag the pusher can list is not
  public (per-branch read rules), a leak held only there is not scanned
  again. The listing is a second connection before the push. It turns off
  git's terminal prompt and runs OpenSSH with `BatchMode=yes` (a `GIT_SSH`
  program or a non-OpenSSH command is left as is), but a credential helper,
  askpass program or hardware key you set up can still ask, once more than
  the push itself. It is not used where git's `insteadOf` rules would
  send it to another server than the push, or when run with no URL. There,
  or where it fails or takes over 30 seconds (offline, or credentials only a
  prompt would give), a new branch's whole history is scanned, and one leak
  already public blocks it. A branch or tag the remote holds at a commit this
  clone has not fetched excludes nothing either, so commits only it covers
  are scanned again: run `git fetch` if a leak already public blocks a push.
- `pre-push` with an empty stdin (another program in the hook read the ref
  list) does not see what the push names. A push of a bare commit that no
  branch, tag or `HEAD` reaches is then not scanned, nor is one only another
  kind of ref reaches, such as `refs/notes`, nor a new name the push gives a
  ref on the remote.

## `doneness land hook`

An agent may open a merge request; a human merges it. This Claude Code
PreToolUse hook holds that line whatever the agent was told. It reads each shell
command (the Bash and Monitor tools) before it runs, and refuses with exit 2 and
a reason:

- **A merge, or arming auto-merge**, on GitHub or GitLab: `gh pr merge`,
  `glab mr merge` and `accept`, `glab mr create --auto-merge`, GitLab's `/merge`
  quick action, and the same through `gh api` or `glab api`, REST and GraphQL.
- **A push option that does either**, such as
  `git push -o merge_request.auto_merge`.
- **A push to the target branch or the default branch**, spelled out
  (`git push origin HEAD:main`) or implied: a plain `git push` on that branch, or
  one that your upstream, `push.default` or `remote.<name>.push` sends there. A
  dry run counts as a push. So does a push of every branch (`--all`, `--mirror`).
- **`--no-verify`** on a commit or a push, and `-n` on a commit.
- **A commit of a tree that has not passed the check**, in a repository with a
  `.doneness.json`. The receipt that `doneness check` records must be for the
  very tree the commit takes, so a commit of part of the work is refused too: run
  `git add -A`, then `doneness check`, then commit.
- **A commit of a tree that has not been reviewed**, where
  `docs/agent-protocol.md` has the line `- **Review before commit:** gstack`.
  gstack's review log must hold a converged `/review` of that same tree. Run
  `git add -A` before the review: gstack leaves a new top-level dot-directory out
  of the tree it reviews until git tracks it. Without the line, or with `none`, no
  review is asked for. A protocol file that cannot be read whole, such as one with
  a code block that is never closed, refuses every commit until it is fixed.

For a commit, the hook only looks results up; it never runs the check or a
review. It works out what a `git add` earlier on the line stages. After any other
command that may change files (`make fix && git commit -am x`), it asks you to
run the commit on its own. A receipt or review log that it cannot read counts as
none.

The target branch is the **Target branch** in `docs/agent-protocol.md`, and the
default branch is what `origin/HEAD` names in your clone. With only the first
known, `main` and `master` are refused too. With neither, every push is refused
until you run `git remote set-head origin --auto`.

It fails closed. A payload it cannot read is refused, and so is a command that
names `git`, `gh` or `glab` with a part it cannot read where that part decides
the outcome: `git push origin $BRANCH`, `gh pr $ACTION`, an unclosed quote. Write
that part out. Any other command passes. The hook contacts no host and changes
neither your files nor your index. It runs `git`, and gstack's
`gstack-review-read` where a review is asked for.

`doneness adopt` and `doneness new` [register it](#the-hooks-adopt-registers), in a
form that also refuses the command when the binary is missing, is too old to have
the hook, or crashes. A plain `doneness land hook` in your settings does not: Claude
Code runs the command anyway if the hook cannot start.

**Limits.** It stops mistakes, not a determined bypass; branch protection on the
host is what enforces the rule. It does not read:

- What another program runs: a script file, a `make` target, a git, gh or glab
  alias, a shell function or alias from your start-up files, an MCP tool, or a
  here-document given to anything but a shell.
- A command name held in a variable (`$TOOL pr merge 5`), when nothing on the
  line names the tool.
- Calls to a host's API made without gh or glab, such as with `curl`, and API
  calls that change a branch without merging a request, such as an update to a
  git ref.
- Other ways to update a remote branch, such as `git send-pack` or
  `git subtree push`, and other ways to skip git's hooks, such as
  `git -c core.hooksPath=...`.
- Push options set in git config (`push.pushOption`).
- A `/merge` quick action read from a file.
- Commits made by another git command, such as `merge`, `rebase`, `cherry-pick`
  or `revert`, and changes that a pre-commit hook makes to what is committed.
- A `.doneness.json` that is no longer in the work tree: a commit that removes the
  gate needs no receipt.
- Whether a `cd` succeeds, or whether a branch of `if`, `||` or `case` runs: it
  takes every `cd` and branch switch on the line as run, from left to right. It
  reads the body of a loop once.
- Whether a branch switch in `<(...)`, or in a list of commands given to
  `! eval`, succeeds: it takes it as done.
- A branch that `xargs -I` puts in place of a word other than `{}` or `%`.
- What follows a `)` without a `(` in a quoted `"$(...)"`, as in a `case` pattern
  or `${x%)}`: it takes it as the end of the substitution. There, and in a quoted
  `"${VAR:-...}"`, it takes the first double quote as the end of the outer one.

It also refuses a few harmless commands. A branch switch can fail, so on the
target branch `git checkout feat; git push` is refused; join the two with `&&`.
What `xargs git checkout` is given may be a branch, so a push after it is refused
unless it names the branch; for files, write `xargs git checkout --`.
A commit in a directory it cannot read (`cd "$REPO" && git commit`) is refused in
any repository, since that one may have a check; write the path out. gstack keeps
one review log per branch, so a commit on another branch than the one you reviewed
on needs a review there.
Text in a command that it takes for a git, gh or glab command can be refused too;
put such text in a file.

## `doneness new`

```sh
doneness new -prefix github.com/you demo     # container layout: demo/.bare + demo/main
doneness new -flat demo                      # an ordinary single checkout
```

The module path prefix comes from `-prefix`, else `$DONENESS_PREFIX`, else
`github.com/<git config github.user>`. The project gets a Makefile whose
`check` only verifies (`make fix` rewrites formatting and `go.mod`),
golangci-lint config, CI, agent rules, `.doneness.json` and the
[three hooks](#the-hooks-adopt-registers) in its committed `.claude/settings.json`.
The container layout needs git 2.42+.

## Claude Code plugin

This repository is also a Claude Code plugin marketplace with one plugin,
`doneness`:

```sh
claude plugin marketplace add extremenelson/doneness
claude plugin install doneness@doneness
claude plugin details doneness     # the installed version and what it provides
```

| Provides | What it does |
|---|---|
| `/doneness:prove-it` | Prove code works before calling it done. |
| `/doneness:task-brief` | Turn a vague request into a brief an agent can execute. |
| `/doneness:land-mr` | Land a branch through a merge request and stop there. |
| `/doneness:bead-loop` | Run a repo's ready beads through subagents. |
| `/doneness:bead-prep` | Get a repo's ready beads into shape for the loop. |
| `/doneness:write-scenarios` | Have a separate agent write a bead's [acceptance scenarios](#acceptance-scenarios) before its code. |
| `/doneness:check` | Run `doneness check`, or say how to install the binary. |

**Four skills install but do not run from the plugin yet.** `land-mr`,
`bead-loop`, `bead-prep` and `write-scenarios` look for themselves under
`~/.claude/skills/`, and `bead-loop` also requires that copy to be in a git checkout.
With only the plugin installed, `land-mr`, `bead-loop` and `write-scenarios` stop at
their first step; `bead-prep` stops while it reads the queue, after it has pulled the
ledger. Where those links exist, the plugin's copies use the files of the linked
checkout, not the plugin's own. Until that changes, link all four from one clone's
`skills/` directory. `bead-loop` and `write-scenarios` each start an agent whose
definition is in the skill's `agents/` directory. Link those files into
`~/.claude/agents/` too; without the link, the skill pastes the same rules into each
agent's prompt.
`prove-it` and `check` need no link. `task-brief` writes a brief without one, but
in a repo with a protocol file or a beads ledger it hands off to `land-mr` or
`bead-loop`, which do.

**The binary.** The plugin does not include `doneness`; it looks it up on `PATH`,
as the shared hooks do. Bundling it would mean shipping a build for every
platform, and it could differ from the one your hooks and terminal run. If it is
missing, `/doneness:check` stops and prints the `go install` line above.

**No hooks.** The plugin registers none. `doneness adopt` and `doneness new`
write the hooks into a repository's own settings, and Claude Code would run a
plugin's copy as well, so the gate would run twice on each stop, and in every
repository where the plugin is on.

**Upgrade.** Refresh the marketplace first: `plugin update` alone compares against
the copy it already has. Then restart Claude Code or run `/reload-plugins`.

```sh
claude plugin marketplace update doneness
claude plugin update doneness@doneness
```

An upgrade arrives only when `version` in
`plugins/doneness/.claude-plugin/plugin.json` changes, so a change to anything the
plugin ships needs a version bump in the same pull request.

**Pin.** Add the marketplace at a tag or a full commit SHA, and updates stay there.
A SHA needs Claude Code 2.1.324 or later. To move the pin, remove the marketplace
(which uninstalls the plugin), then add it at the new one and install again.

```sh
claude plugin marketplace add extremenelson/doneness#<tag-or-full-sha>
```

**Install check, 2026-12-24**, Claude Code 2.1.358 on macOS: in a new, empty
`CLAUDE_CONFIG_DIR`, installing from a git clone of this tree gave version 0.1.0
with all five skills and the `check` command. Upgrading to a test 0.1.1 worked, and
an install pinned to the first commit's SHA stayed at 0.1.0. This was an isolated
config directory on the author's Mac, not a clean machine. The clone was a local
repository standing in for GitHub, and no skill was run.

## Requirements

macOS or Linux, git 2.42+ for the container layout and 2.38+ for `doneness
scenarios`, and `sh`. Claude Code for the hooks.

## Helper scripts

`bin/` holds the author's worktree helpers (`wt-new`, `wt-done`,
`repo-adopt`, ...). `make install-scripts` copies them to `~/bin`. They are not
needed to use the gate.

## Development

```sh
make check   # read-only: format diff, go.mod diff, lint, tests with -race, skill suites if skills/ changed
make fix     # rewrite formatting and go.mod/go.sum
make guard-test  # the ledger guard and signal intake end to end, with real bd, dolt and bops (slow)
make skills-test # the bead-loop and bead-prep suites, side by side (slow on macOS)
```

`make check` runs `make skills-test` when the branch changes a file under
`skills/`, committed or not, since it left `origin/main`, and when git cannot
tell. `make check SKILLS_SKIP=1` leaves the suites out, as CI's `check` job
does: a CI job of its own runs them on every pull request and push to `main`.
The suites need `jq` and git, and no ledger, login or network. Each suite's
output appears when that suite ends. A group it could not run is reported as
`SKIPPED`, with the reason, and was not tested.

Each week a person reads the digest of what was merged and reviews 1 pull
request in 10 in depth: run `sh scripts/weekly-digest.sh`
([`docs/merge-review.md`](docs/merge-review.md)).

Design and review notes: [`docs/designs/agent-ready-gate.md`](docs/designs/agent-ready-gate.md).

### After a tool upgrade

```sh
make contract-test
```

Run this after you upgrade gstack, bd, dolt or bops. It checks the output that
the code and skills here read from each installed tool, and a failure names the
tool and the field that changed. A tool that is not installed is reported as
`SKIP` by name: it was not checked. `make check` does not run this suite.

It works only on repositories and ledgers it makes in temporary directories, so
a pass says nothing about a ledger that still needs a schema migration. It does
not cover gh or glab, which need a login, or the message for a locked ledger.

### Releasing

**The version rule.** The plugin and the binary share one version, the `version`
in `plugins/doneness/.claude-plugin/plugin.json`, and one tag covers both: `v`
plus that version. It never goes backwards. The first tag is whatever that file
holds when it is cut.

1. If the version in `plugin.json` is already tagged, raise it in a pull request
   and merge that. A release that changes only the binary needs this too.
2. Optionally, try the build. This needs
   [goreleaser](https://goreleaser.com) v2, publishes nothing, and leaves the
   archives and `checksums.txt` in `dist/`:

   ```sh
   goreleaser release --snapshot --clean
   ```

3. Tag the merged commit on `main`, once its CI is green, and push the tag:

   ```sh
   git switch main
   git pull --ff-only
   version=$(jq -r .version plugins/doneness/.claude-plugin/plugin.json)
   git tag "v$version"
   git push origin "v$version"
   ```

The tag starts [`.github/workflows/release.yml`](.github/workflows/release.yml).
It fails before building if the tag is not `v` plus the version in `plugin.json`,
or if the tagged commit is not on `main`. Otherwise it publishes a GitHub release
with darwin and linux archives, for amd64 and arm64, and their checksums.
`doneness version` in a released binary prints the tag. If a run fails while it
uploads, delete the draft release it left before you run it again.

## License

MIT. See [`LICENSE`](LICENSE).
