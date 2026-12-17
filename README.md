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
| `doneness status [<rev>]` | Is the working tree (or `<rev>`) proven? Never runs the check. |
| `doneness hook` | The Claude Code Stop hook (installed by `adopt` and `new`; you don't run it by hand). |
| `doneness new [flags] <name>` | Scaffold a new Go project with the gate already wired in. |
| `doneness leak <mode>` | Find text a private denylist forbids before it is published (see below). |

### Exit status

| Command | 0 | 1 | 2 | 3 | 4 | 130 |
|---|---|---|---|---|---|---|
| `check` | pass (or cached pass) | check failed | config error, incl. command not found | the check changed the tree | timed out | interrupted |
| `status` | proven | not proven | error | | | |
| `adopt` | plan shown, or READY | NOT READY (files written, gate red) | error | | | |
| `leak` | clean, or no denylist (warns) | found | usage or setup error; in `hook` mode, block | | | |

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
- **The Stop hook**: by default in your personal
  `.claude/settings.local.json` in the main checkout (Claude Code reads that
  file for every worktree), pinned to this binary's absolute path, and added to
  `.git/info/exclude` if git doesn't already ignore it. With `--shared` it goes
  in the committed `.claude/settings.json` instead, as a minimal edit that
  keeps the file's formatting, looking `doneness` up on `PATH`. If the binary is
  missing, the hook lets the stop through with a visible warning rather than
  trapping the agent.
- **A rules block** in `CLAUDE.md` (else `AGENTS.md`, else a new `CLAUDE.md`)
  between `<!-- doneness:begin ... -->` and `<!-- doneness:end -->` markers. A
  re-run replaces it.

It never moves the repository, commits, pushes or touches CI files. Running the
gate records a receipt in `refs/notes/doneness` (git notes are not pushed
by default) and keeps state under `$XDG_STATE_HOME/doneness`
(`~/.local/state/doneness` by default).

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

A public repository and a public beads ledger are good evidence that a
project works, but work done in a private context leaks into them easily: an
employer's name, an internal project, a ticket ID. `doneness leak` checks for
that text before it is published, against a denylist that stays private.

The denylist lives outside the repository: `$DONENESS_DENYLIST`, else
`$XDG_CONFIG_HOME/doneness/denylist`, else `~/.config/doneness/denylist`, or
`--denylist <path>`. Each line is a case-insensitive regular expression (Go
RE2 syntax); blank lines and lines starting with `#` are ignored, so a
pattern that begins with a literal `#`, such as a channel name, is written
`\#`. A `#` line with no space after its `#`s warns, by line number, that it
may be such a pattern left unescaped. A UTF-8 byte-order mark at the start of
a line is ignored. With no
denylist, or one with no patterns, every mode warns once and passes.

| Mode | Scans |
|---|---|
| `files` | the path and text of every tracked file in the working tree (binary files' text and symlinks skipped) |
| `commits <revs>...` | the raw commit object (every header, `mergetag` and other extra headers included, and the whole message, past any NUL), paths and added lines of the commits `git rev-list` selects, e.g. `origin/main..HEAD`; every file's bytes are read as text, without textconv. A pattern sees each header line with its keyword (`author Name <email>`, `tree `), but not the object names or timestamps, so a short hex or numeric pattern does not match them at random. A commit with an `encoding` header is scanned again as `git log` re-encodes its people and message to UTF-8 |
| `beads` | every record of `bd export --all` (comments and memories included), keys and values, and every past version of each current issue from `bd history`, with its committer. Number values are scanned as bd wrote their digits, so a loose digit pattern such as `\d{4}` can match a number such as an estimate and make the hook and the publish-time guard refuse the push |
| `pre-push <remote> [<url>]` | git's pre-push hook: what the push would publish: the pushed ref names, annotated tags' text and the commits the remote does not hold yet (read from the URL with `git ls-remote`; without a URL, or where that fails, every commit the pushed refs reach that the remote does not hold at a ref pushed, the failure with a warning); a ref at a tree or blob is refused |
| `install [--apply \| --check] [--bin <dir>]` | sets up the publish-time ledger guard for the ledger in the current directory (see "At publish time" below) |
| `hook` | Claude Code PreToolUse hook for Bash and Monitor, an early warning and not a guarantee: blocks any `bd`, `bops` or `dolt` command it sees while bd auto-push is on, and lets a ledger publish it sees run only on its own and only after a clean `beads` scan |

A `beads` scan, and so the hook and the publish-time guard, refuses with an
error rather than a clean result when it may have seen less than the ledger
holds: when `bd export` writes fewer distinct issues than `bd count` reports,
when it leaves out an issue `bd list` shows (as `export.exclude_owners` in
`.beads/config.yaml` makes it do), or when an issue has no committed version, as a new issue does under
`dolt.auto-commit` `batch` or `off` until the next commit. A commit is
permanent, so remove any denylisted text from the uncommitted issues first,
then commit (`bd vc commit`) and scan again. Wisps (ephemeral issues) are
the exception: bd keeps them out of Dolt's commits, so a push does not carry
them, `bd count` leaves them out, and a wisp with no committed version is not
refused. An issue is a wisp only when both `bd export` and `bd list` mark it
ephemeral and it has no committed version. Its text is still scanned, and one
the export leaves out is still refused. With `dolt` on `PATH`, the
publish-time guard reads which issues have a committed version in one query,
so a wisp costs it no `bd history` call; the `beads` mode, and the guard
without `dolt`, run one per issue (see the timing below). If that query
cannot be read, the guard warns and reads every issue's history. A
refusal also lists any findings the scan made before it stopped; the `beads`
mode then exits 1, as for any finding.

A finding names the place (`file:line`, a short commit and file, or a bead
and field) and the denylist line that matched. It never prints the pattern or
the matched text, so a report is safe in a public CI log. A path, key or ID
that itself matches is withheld, and named by its position instead.

**Wiring it in.** The pre-push hook is per clone, unless `core.hooksPath` is
set globally, when the one hooks directory serves every repository on the
machine and the lint would refuse pushes where the denylisted names belong.
`git rev-parse --git-path hooks` names the directory git really runs hooks
from, in a linked worktree and under `core.hooksPath` too:

```sh
hd=$(git rev-parse --git-path hooks) || exit
h="$hd/pre-push"
mkdir -p "$hd"
if [ -e "$h" ] || [ -L "$h" ]; then echo "a pre-push hook is already there: chain it by hand" >&2
else printf '#!/bin/sh\nexec doneness leak pre-push "$@"\n' > "$h"; chmod +x "$h"; fi
```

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

`git lfs install --force` rewrites this hook and drops the doneness line, so
check it after reinstalling git-lfs. `doneness leak pre-push` warns when its
stdin is empty: expected on a push with nothing to send, and otherwise the sign
that something else read it first.

**At publish time.** `bd dolt push` does not run git's hooks, so the ledger
needs its own check. bd keeps the ledger in an embedded Dolt database and
publishes it to a git remote (`git+ssh://…`) by running `git push` from a
cache repository inside the ledger
(`.beads/embeddeddolt/<db>/.dolt/git-remote-cache/…`), with git's client
hooks skipped. `bd dolt push`, `bd sync`, bd's auto-push, bops's ledger
pushes and `dolt push` all end in that push, whatever started them, so the
guard sits in git's transport. From the ledger's directory:

```sh
doneness leak install           # show what it would change
doneness leak install --apply   # change it
doneness leak install --check   # exit 1 unless the guard is in place
```

Install's report names each remote and the paths it links, so a remote name,
URL or path the denylist matches is printed as `(name withheld)`,
`(URL withheld)` or `(path withheld)` (git's own output as
`(output withheld)`), and `--check` is safe in a public CI
log. A line that matches only as a whole keeps its status word and reads
`(line withheld: it matches the denylist)`, and an error that matches is
withheld whole and says so. With no denylist, or one with no patterns, they print as they are;
a denylist that exists but does not load withholds every name, URL and path.

For each git remote of the ledger, `--apply` adds a rule to the global git
config:

```ini
[url "doneness::ssh://git@github.com/you/repo.git"]
	pushInsteadOf = ssh://git@github.com/you/repo.git
```

and links `git-remote-doneness` to the doneness binary, in the directory of
the path it links unless `--bin <dir>` says otherwise. The link names the `doneness`
on `PATH` when that is the same binary, else the path doneness was run as,
with symlinks left unresolved. Where the package manager puts a symlink on
`PATH` (Homebrew, say), the link names that symlink, not the versioned
directory the next upgrade deletes; a link an earlier install left there is
replaced. A shim or wrapper on `PATH` is not the same binary, so there the
link may still name a versioned path, and install must run again after an
upgrade. From then on git hands every
push to that URL, from any program and any clone on the machine, to
`git-remote-doneness`, a git remote helper. The helper finds the ledger that
owns the push from the cache repository's path, scans a copy of it as
`doneness leak beads` does (a copy, because the pushing process holds the
ledger locked), and only on a clean scan connects git to the remote's
`git-receive-pack`. A finding fails the push with the same report as
`beads`, and the remote does not move. Where `dolt` is on `PATH`, the
helper also scans the Dolt history itself: every version of every row that
a commit on the checked-out branch holds, in every table (deleted issues,
past comments, labels, dependencies, events and bd's other tables
included), and each commit's message, author and committer. A finding there
reads `dolt <table> <row> @<commit> <column>`, and one that repeats a
current issue's finding is not listed twice. Editing or deleting the bead
does not clear a finding, because a push publishes the ledger's whole
history: the scan still finds an edited bead's old versions and a deleted
bead's text. The text has to be rewritten out of the history (see
"Limits"). A result is reused for ten minutes while the ledger and the denylist stay
unchanged, since one ledger push is several git pushes.

The guard fails closed. If `git-remote-doneness` is not on `PATH`, git cannot
push to the ledger's URL at all. Unlike every other mode, it refuses the push
when the denylist is missing, empty or unreadable; it reads the denylist from
the pushing process's environment (`DONENESS_DENYLIST`, `XDG_CONFIG_HOME`,
`HOME`), and `install --check` reports one it cannot find. It refuses too when
the scan takes over ten minutes (the ledger stays locked while it runs), and
when `.beads` holds a symlink, which it does not follow.

It also refuses when the push could carry what the scan did not read. bd
reads one Dolt database, the one `.beads/metadata.json` names (`beads`
when it names none, as bd does), and one branch, the one checked out. So
the guard refuses a push from any other database, and a push when the
database has another branch or a tag. It checks the name again in the copy
it scans, and refuses if `metadata.json` changed in between. A
merged branch still counts, and bd cannot delete one: delete it with the
`dolt` CLI (`dolt branch -d <name>`, or `-D` for an unmerged branch, run
in `.beads/embeddeddolt/<db>`). It refuses a ledger with a
`.beads/redirect`, one whose `metadata.json` sets `dolt_data_dir`, and
any whose `bd where` names another database directory than the one
pushing, since bd then reads a different database. Settings elsewhere
cannot move the scan: it runs bd with only `PATH`, `HOME` and `TMPDIR` from
the environment, so no `BEADS_*` or `BD_*` variable reaches it, and its copy
leaves out `.beads/.env`, whose `BEADS_*` and `BD_*` keys bd imports, and
every other database in `.beads/embeddeddolt`. On bd 1.3.4, an embedded
ledger's database does not move for `config.yaml`'s `dolt.mode`,
`dolt.data-dir`, `dolt.host` or `dolt.database`. It
refuses a ledger whose Dolt history has a commit that holds wisp tables,
which bd keeps out of commits and the scan does not vouch for; the hook
on `bd dolt push` leaves that check to this guard. It reads
tags and those commits with the `dolt` CLI, and checks them only where
`dolt` is on `PATH`; every push made without it prints a one-line warning
saying so. A `dolt` found only through a relative `PATH` entry is not run,
and refuses the push. Delete a tag with `dolt tag -d <name>`, run in
`.beads/embeddeddolt/<db>`. With `dolt`, the guard also counts the
branches itself, not only through bd, and refuses when `dolt` has another
branch checked out than bd, since a `dolt` of another version than bd's
embedded Dolt may then not read the database as bd does. A push refused
for another branch, a tag or a wisp commit still has the branch bd reads
scanned, and any findings are printed with the refusal, so they are not
learned of only once the refusal is cleared. It verifies only
an embedded-mode ledger (`dolt_mode` `embedded` or
unset in `metadata.json`), and refuses a push from any other. Like every
`beads` scan, it also refuses when the scan may have seen less than the
ledger holds (see the `beads` mode above).

Fetches and pulls are untouched: the rule
rewrites pushes only. The code remote is unaffected as long as it uses a
different URL spelling; GitHub's usual `git@github.com:you/repo.git` (scp
form) differs from Dolt's `ssh://` form. A code push to the `ssh://` form is
refused, because it is not a ledger push.

`make guard-test` proves it end to end with real bd, dolt and bops: a clean
ledger publishes through the guard, then with a denylisted bead planted,
`bd dolt push`, `bd sync`, `dolt push`, `bops sync` and bd's auto-push are
each refused and the remote's ledger refs do not move, and a push without the
helper on `PATH` fails. With `dolt` on `PATH`, it also commits a wisp with
its `dolt_ignore` rule removed and shows the push refused for the wisp
commit, so the test fails if bd's `wisps` table is renamed or `dolt_diff`
stops reporting its data changes. A new ephemeral table whose name does not
start with `wisp` is not caught.

With the guard in place, bd's auto-push is scanned like any other push. The
Claude Code hook below still asks for it to be off:

```sh
bd config set dolt.auto-push false
```

For agents, add the PreToolUse hook to `.claude/settings.json` (this
repository does). It is an **early warning, not a guarantee**: it reads the
text of each Bash command, and a shell offers more ways to reach the ledger
than any reading of that text follows (see Limits). The `if` skips the hook where doneness is missing or older
than `leak`, which would otherwise block every Bash call; the timeout leaves
room for a large ledger's scan, since a hook that times out lets the command
run:

```json
{"hooks": {"PreToolUse": [{"matcher": "Bash|Monitor", "hooks": [{"type": "command",
  "command": "if doneness leak -h >/dev/null 2>&1; then doneness leak hook; s=$?; if [ $s -ne 0 ] && [ $s -ne 2 ]; then echo 'doneness leak hook did not finish, so this command is blocked; try it once more, and if it is blocked again, stop and tell the user' >&2; s=2; fi; exit $s; fi",
  "timeout": 600}]}]}}
```

The matcher covers the Monitor tool, which runs a shell command as Bash
does, so a Monitor watch loop that runs `bd` is blocked while auto-push is
on, as a Bash command is. The exit-status check blocks the command, and
says why, when the hook itself dies (a SIGKILL, an out-of-memory kill),
which Claude Code would otherwise read as a non-blocking error. A timeout
that kills the shell as well still lets the command run.

The hook blocks a publish that is not one line on its own, optionally after
`cd <dir> &&` or with `-C <dir>` before the subcommand, so that nothing writes
to the ledger between the scan and the push, and the scan reads the ledger the
command pushes. For bd that is `bd dolt push` or `bd sync`, with no flag after
it but `--force`. Every bops subcommand except the reads (`next`, `status`,
`stale`, `lint`, `gates`, `deps`, `version`, `manifest`, `guard`, `gen`,
`help`)
pushes the ledger, so `bops claim <id>`, `bops land <id> …` and the rest are
publishes too; their arguments may be plain words, `--flags`, or quoted text
without `$` or backticks, and the hook scans the command's own text as well.
It does not read the text bops takes from a file or stdin (`bops note`,
`bops release --file`), or writes on its own.

The hook reads commands word by word and fails closed. Any other `bd`, `bops`
or `dolt` command with a `push`, `sync` or `sync-url` word among its arguments
is blocked, whatever flags or quoting surround it (`bd backup sync`,
`bd --actor "A B" sync`, `dolt backup sync`, even `bd create sync`), and so
is a `dolt_push` in SQL, a word the guard cannot read where bd takes its
subcommand (`bd $S`, `bd "$(echo sync)"`), any such word given to `dolt`,
`bd sql` reading its query from a variable, a file (`-f`, `--file`) or a `<`
redirect, and a command that only mentions a publish, such as a commit
message: write that text to a file and use `git commit -F`. A `bd`, `bops`
or `dolt` word counts wherever it stands, so `xargs -I {} bd …`,
`sudo -u me bd …` and `find -exec bd …` are seen; so is a command name the
shell would expand (`$BD`). A plain mention such as `rg dolt README.md`
costs only the auto-push check below.

While auto-push is on (an unset `dolt.auto-push` counts as on), the hook
blocks every `bd`, `bops` or `dolt` command except the `bd config` command
that turns it off. It checks each ledger the command may write, following
`cd <dir>` and `-C <dir>`; a directory that does not exist yet has no ledger.
It blocks a command that names a ledger in a way it cannot follow: `--db`,
`--global`, `--database`, `--data-dir`, a `BEADS_` variable set anywhere
(`export BEADS_DIR=…` included), `pushd`, `cd -`, zsh's `cd +N`, `cd -N`
and `cd old new` (any `cd` given two directories), a `cd` word starting with `-`
other than `-L`, `-P`, or zsh's `-q` and `-s`, such as bash's `cd -e`
(zsh reads `cd -x` as a directory), a `cd` or a relative `-C` in the
body of a `trap` or an `alias`, which runs later, a shell started with
any option flag (`bash -i`, `bash -l`, `zsh -o name`, `zsh -c -o name`, a
flag in a variable, or a login shell through `exec -l`; `-c` alone is
fine) or after a wrapper given a flag (`sudo -u me bash`,
`nice -n 5 sh`), any `csh`, `tcsh` or `fish`, whose start-up files and
option syntax the hook does not model, or a wrapper that changes
directory (`env -C`, `sudo -D`, `sudo -i` or `--login` in any cluster
or abbreviation, `find -execdir`). It reads `chdir` as `cd`, and zsh's
`noglob`, `nocorrect` and `-` as wrappers.

A redirection is no part of the command it stands in, so when the hook reads
a `cd` it drops the operator, the fd digit written against it (the `2` of
`2>`) and its target, wherever in the command they stand. It knows `>`, `>>`,
`>|`, `>&`, `>>&`, `&>`, `&>>`, `<`, `<>`, `<<`, `<<-`, `<<<` and `<&`, plus
zsh's combine suffixes on any output form (`>>|`, `>&|`, `&>|` and so on),
which bash either spells the same way or rejects outright. So
`>/dev/null cd sub && bd create x` is checked in `sub` rather than in the
directory it was run from, and `cd sub >/dev/null` is followed as `cd sub`
rather than refused as two directories. This is how the hook follows a
directory; a command that publishes is held to the stricter shape above,
where only a trailing `2>&1` is allowed.

zsh's force suffix is the one spelling where the hook will not pick a shell.
Written against its target (`>!out`) both shells drop exactly one word, so it
is read like any other redirect. Written clear of it (`>! out`) only zsh takes
`out` as the target: bash, which has no `>!`, redirects to a file named `!`
and runs `out` as a word of the command. The hook keeps that word, so a `bd`
standing behind the suffix is still seen, and refuses the command rather than
follow one shell's directory while the other writes somewhere else. Because
the word is kept, a command that reads as nothing but a name lookup is refused
too where such a suffix stands in it (`command >! -v bd create x`): the `-v`
the hook reads as a lookup flag is the filename zsh redirects to, and zsh runs
the `bd` behind it.

Against a `#` the suffix is read as bash reads it, since zsh rejects the
spelling outright. `>!#foo` redirects to a file named `!#foo` — inside a word
a `#` starts no comment — and the command behind it runs.

An fd digit separated by a space is still an argument (`bd list 2 >f` passes
`2` to bd), and so is one the shell quotes or escapes (`'2'>f`, `\2>f`). A
longer run is an argument in zsh, which reads `2>f` as fd 2 but `10>f` as
`10` and then `>f`, while bash reads both as fds. The hook keeps such a run
as a word, but refuses the command rather than pick a shell wherever the two
readings part: a `cd` or a `-C` whose directory would come from the run
(`cd 10>f`), a `cd` that already has one, which then reads as two
(`cd sub 10>f`), and a run standing in place of the command name
(`10>f cd sub`). zsh's `{n}>f` names an fd variable, which bash spells too but
a shell without the syntax passes on as an argument, so it is refused in all
three shapes the same way. A directory really named `10` or `{n}` is
untouched: only a run written against an operator is ambiguous.

An input redirect still counts as command text the hook cannot see, so
`dolt sql < query.sql` is blocked as before, and a heredoc body is still read
as commands. Since that text is unseen, a `cd` or a `-C` that would take its
directory from it is refused. A target the shell would expand is not dropped:
a substitution in one runs (`> "$(bd create x)"` runs bd), so it is read like
any other word.

Shell options can send a relative `cd` elsewhere (`cdable_vars` sends
`cd name` to `$name`), and they have too many spellings to read one by
one. So the hook does not try: it refuses a relative `cd <dir>` (one not
starting with `/`, `~`, `./` or `../`) whenever the same command runs
any command that sets options, whatever the option: `set` (even
`set -e`), `setopt`, `unsetopt`, `shopt` or `emulate`, a command whose
name the shell expands (`$s`, `$(…)`), which may be any of them, or an
assignment to zsh's `options` or `functions` array (`options[name]=on`,
`functions[f]=…`); it reads the body of a `trap` or an `alias` as a
command too. It does the same while `CDPATH` is set in the hook's
environment or an exported `BASHOPTS` there holds
`cdable_vars`, and when the command mentions `CDPATH`, zsh's `cdpath`,
`cdable_vars`, `BASHOPTS`, `SHELLOPTS`, `BASH_ENV` or `ZDOTDIR`
anywhere. Write `cd ./<dir>` or an absolute path instead. A command that
only mentions one of these in text, such as a bead's title, is blocked
too: put that text in a file.

Without the publish-time guard, people pushing the ledger by hand run
`doneness leak beads && bd dolt push`.

**Limits.** A leak removed in a later commit or bead edit is still caught,
because the commits and the ledger history it lives in would be published; the
only fix is to rewrite that history before the first push. Text pushed before
the guard was in place is already public. What the checks do not see:

- A Dolt push publishes every table's whole history. `beads` and the hook
  read the current records and each current issue's past versions, but not
  past versions of deleted issues, the history of comments, memories, labels
  or dependencies, bd's other tables, or Dolt's commit messages. Only the
  publish-time guard reads those, and only where `dolt` is on `PATH`; without
  it they are published unscanned. It reads each table's history through
  Dolt's `dolt_diff_<table>`, which shows the table's current columns, so
  text in a column a later schema change dropped or renamed is not seen; a
  table that no longer exists makes the scan refuse.
- The hook reads the command text, so it misses whatever reaches the ledger
  some other way. Known misses: text bops reads from a file or stdin
  (`bops note`, `bops release --file`) and text bops writes on its own (claim
  and release events, branch and merge request names); arguments fed through
  stdin or `find` (`echo sync | xargs bd`); SQL that builds its push at run
  time (split quotes, `PREPARE`, a query piped in); a script on stdin
  (`bash <<<`, `| sh`) or an alias set outside the command; a quoted
  `"bd"` behind a wrapper's flag value; a glob or brace expansion forming
  a word; `env -S`; a `BEADS_DIR`
  set in the shell's profile, or a `CDPATH` set there but not in the
  hook's environment, or `cdable_vars` turned on there (zsh reads
  `.zshenv` on every run, `-c` included, and bash reads an inherited
  `BASH_ENV`); a login shell started through zsh's `ARGV0=-bash`; `..`
  resolved through a symlink under `set -P`, `cd -P` or zsh's
  `chase_dots`, which the hook reads as text; `bd init` in the
  same command; another tool, a script or Makefile the command runs, a
  file it sources (`. ./env.sh`, which can set `CDPATH`), or a second
  agent between the scan and the push. A `-C` path through a symlink is
  read as text, not followed. zsh's `AUTO_CD` set in a profile is not a
  miss: zsh applies it only to commands read from standard input, not
  under `zsh -c` as Claude Code runs them (zshoptions(1), and checked).
  bash applies `autocd` only in an interactive shell, which takes a
  flag (`bash -i`) the hook refuses. The publish-time guard does not
  depend on the command text and covers all of these.
- The publish-time guard covers the remotes `install` found, in the global
  git config. It does not cover a Dolt remote added later (run `install`
  again; `--check` notices), a remote that is not a git remote (DoltHub,
  cloud storage), a `git+https://` remote (`install` reports both as
  unguarded), or a push run with the global config bypassed
  (`GIT_CONFIG_GLOBAL`, another `HOME`) or with a rewritten push URL.
  There, only the hook's scan runs, which neither checks Dolt tags nor
  commits that hold wisp table data. `--check` reads the global rules; it
  does not ask git what a push from Dolt's cache repository resolves to,
  so a `pushurl` or a longer matching rule in another config goes
  unnoticed. git matches `pushInsteadOf` as a
  prefix, so the rule also catches pushes to a URL that starts with the
  ledger's (`…/repo.git-old`), and the helper refuses those. It
  guards against mistakes, not against someone removing the rule. It scans
  the checked-out branch as it is on disk, so an uncommitted leak blocks a
  push as well. Where `dolt` is not on `PATH` it cannot see Dolt tags,
  commits that hold wisp tables or the Dolt history, and a tag pointing at
  commits outside that branch, a committed wisp's history or a deleted
  issue's text is published unscanned.
- bd's auto-backup (`backup.enabled`) can also copy the ledger to a remote
  destination; the hook does not check it, so keep it off or local.
- bops's claim lock pushes its own git refs with `--no-verify`, so the
  pre-push hook never sees them. They hold the actor, the machine's host name
  and the git author.
- `files` reads the working tree, not what is staged, so it skips a path that
  sparse checkout or skip-worktree leaves out of it; `commits` and `pre-push`
  cover what is committed, those paths included. A tag's name and text are
  scanned only when `pre-push` sees it pushed. The base64 lines of a
  signature (the block that ends a signed tag's text or the tag a `mergetag`
  header embeds, or a `gpgsig` header) are not scanned, to spare false
  positives; other text there, and an armor block anywhere else, still is.
  Notes are not scanned. Text in an encoding other than ASCII-compatible bytes (UTF-16) or in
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
  already public blocks it.

Each `beads` scan calls `bd history` once per issue, about 0.15 to 0.2 seconds
each, so a ledger of a few hundred issues takes about a minute. The
publish-time guard with `dolt` on `PATH` makes no such call for a wisp.

## `doneness new`

```sh
doneness new -prefix github.com/you demo     # container layout: demo/.bare + demo/main
doneness new -flat demo                      # an ordinary single checkout
```

The module path prefix comes from `-prefix`, else `$DONENESS_PREFIX`, else
`github.com/<git config github.user>`. The project gets a Makefile whose
`check` only verifies (`make fix` rewrites formatting and `go.mod`),
golangci-lint config, CI, agent rules, `.doneness.json` and the Stop hook in
its committed `.claude/settings.json`. The container layout needs git 2.42+.

## Requirements

macOS or Linux, git 2.42+ for the container layout, and `sh`. Claude Code for
the Stop hook.

## Helper scripts

`bin/` holds the author's worktree helpers (`wt-new`, `wt-done`,
`repo-adopt`, ...). `make install-scripts` copies them to `~/bin`. They are not
needed to use the gate.

## Development

```sh
make check   # read-only: format diff, go.mod diff, lint, tests with -race
make fix     # rewrite formatting and go.mod/go.sum
make guard-test  # the ledger guard end to end, with real bd, dolt and bops (slow)
```

Design and review notes: [`docs/designs/agent-ready-gate.md`](docs/designs/agent-ready-gate.md).

## License

MIT. See [`LICENSE`](LICENSE).
