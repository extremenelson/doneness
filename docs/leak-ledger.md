# `doneness leak`: the ledger modes

`doneness leak` has three modes beyond the ones [the README](../README.md#doneness-leak)
documents: `beads`, `install` and `hook`. They guard a beads ledger that is
published from the same workspace as the repository, and they need bd, Dolt
and bops on `PATH` along with a ledger to guard.

These are the author's own tooling. They are built for one workflow — a public
repository and a public ledger, written by parallel agents — and they are
maintained at that pace rather than as part of the gate. The `hook` mode in
particular is an early warning and not a guarantee: it decides what a command
would do by reading its text with a hand-written shell reader, and the limits
at the end of this file list what that reader does not see.

Everything the README says about where the denylist lives, how a finding is
reported, and what a report withholds applies to these modes too.

| Mode | Scans |
|---|---|
| `beads` | every record of `bd export --all` (comments and memories included), keys and values, and every past version of each current issue from `bd history`, with its committer. Number values are scanned as bd wrote their digits, so a loose digit pattern such as `\d{4}` can match a number such as an estimate and make the hook and the publish-time guard refuse the push |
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
upgrade. A `doneness` on `PATH` that is itself a symlink to
`git-remote-doneness` is never linked, since the two would point at each
other: the link stays in that `doneness`'s directory but names the path
doneness was run as, or, where that goes through the link too, install
reports a `CONFLICT`. From then on git hands every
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
push to the ledger's URL at all. It always refuses the push when the denylist
is missing, empty or unreadable. The other scanning modes refuse an
unreadable one too, but pass with a warning on a missing or empty one unless git's
`doneness.requireDenylist` is on (see
[the README](../README.md#doneness-leak)); with it on, the guard's refusal
names the setting too. The guard reads the denylist from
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

bd has other ways to send ledger text off the machine, and the publish-time
guard sees only the first two rows here. This list was read from bd 1.3.4's
documentation and source, not found by running each one, so check a newer
bd's release notes for more. The backup rows are the same in bd 1.4.2.

| Channel | What leaves, and when | Turn it off |
|---|---|---|
| `dolt.auto-push` | the whole ledger, to its Dolt remote, after a write | `bd config set dolt.auto-push false` |
| `bd federation sync` | the whole ledger, to every Dolt remote but `origin`, when run. A peer is a Dolt remote, so `install` reports one the guard cannot cover | `bd federation remove-peer <name>` |
| `bd backup sync` | the whole ledger, to the destination `bd backup init` set, when run. `install` and `install --check` report a destination that is not a local directory (`UNGUARDED backup`) and exit 1 | `bd backup remove` |
| `backup.enabled`, bd's automatic backup | nothing by itself: after a command, bd copies the ledger to `.beads/backup/`, or to `backup/` inside the git repository `backup.git-repo` names. Unset, it is on for an embedded ledger with a git remote. bd does not commit or push the copy (it reads no `backup.git-push`), but if you do, the code modes cannot match text in it, since Dolt compresses its files | `bd config set backup.enabled false`, or leave `backup.git-repo` unset |
| `export.auto`, `export.git-add` | `.beads/issues.jsonl`, rewritten after writes and staged, so it leaves with a code push. `files`, `commits` and `pre-push` scan it as text. Both are off by default | `bd config set export.auto false` |
| `audit.enabled` | `.beads/interactions.jsonl`, prompts and responses included, if you commit it; scanned as above. Off by default | `bd config set audit.enabled false`, and unset `BD_AUDIT_ENABLED`, which overrides it |
| `bd jira`, `linear`, `github`, `gitlab`, `ado` and `notion` | issue text, to that tracker, when you run its `sync` or `push` | configure no token |
| `bd find-duplicates --method ai`, `bd admin compact --auto` | issue text, to the AI provider, when run | set no `ANTHROPIC_API_KEY`, `MINIMAX_API_KEY` or `ai.api_key` |
| `bd serve` | every issue, to whoever can reach its address: this machine only, unless started with `--allow-non-loopback` | do not run it |
| `.beads/hooks/on_create`, `on_update`, `on_close` | whatever those scripts send, after a write | remove the scripts |
| `bd metrics` | command names, bd's version, the platform and an ID derived from the machine; no issue text, by bd's account. On by default | `bd metrics off` |
| `BD_OTEL_ENABLED`, `BD_OTEL_METRICS_URL` | counts and timings, to the OpenTelemetry endpoint you set. They carry some ledger text: search text, labels, issue IDs, actor names and commit messages. Off by default | unset every `BD_OTEL_*` variable, or set `OTEL_SDK_DISABLED=true` |

The Claude Code hook refuses the commands above that take a `sync` or `push`
word, and asks for auto-push to be off. It does not look for the rest.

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

**Limits.** A leak removed in a later bead edit is still caught, because the
ledger history it lives in would be published; the only fix is to rewrite that
history before the first push. Text pushed before the guard was in place is
already public. What the checks do not see:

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
- bd's other channels, listed under "At publish time" with how to turn each
  off, are not scanned. `install --check` exits 1 for a `bd backup init`
  destination that is not a `file:///` URL, whatever `backup.enabled` says,
  and when `bd backup status` fails or cannot be parsed. (A ledger with no
  Dolt remote exits 2, with the same line.) Nothing refuses the backup
  itself, but for the hook on `bd backup sync`. Two cases pass unseen: a
  local directory that is a synced folder or a network mount, and a
  destination missing from `.beads/dolt-backup.json`, or different there. bd
  reports only that file, and reports no backup when it is damaged, while the
  sync goes where Dolt's own backup list says.
- bops's claim lock pushes its own git refs with `--no-verify`, so the
  pre-push hook never sees them. They hold the actor, the machine's host name
  and the git author.

Each `beads` scan calls `bd history` once per issue, about 0.15 to 0.2 seconds
each, so a ledger of a few hundred issues takes about a minute. The
publish-time guard with `dolt` on `PATH` makes no such call for a wisp.

