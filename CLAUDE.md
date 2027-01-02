## Skill routing

When the user's request matches an available skill, invoke it via the Skill tool. Route only to skills in the session's available-skills list; answer directly for quick questions or small scoped edits.

Key routing rules:
- Product ideas/brainstorming → invoke /office-hours
- Strategy/scope → invoke /plan-ceo-review
- Architecture → invoke /plan-eng-review
- Design system/plan review → invoke /design-consultation or /plan-design-review
- Full review pipeline → invoke /autoplan
- Bugs/errors → invoke /investigate, unless one read-only check confirms the cause and a narrow fix (then fix it and run the focused test)
- QA/testing site behavior → invoke /qa or /qa-only
- Code review/diff check → invoke /review
- Visual polish → invoke /design-review
- Ship/deploy/PR → invoke /ship or /land-and-deploy
- Save progress → invoke /context-save
- Resume context → invoke /context-restore
- Author a backlog-ready spec/issue → invoke /spec

## Working under the leak hook

This repo's PreToolUse hook (`doneness leak hook`) reads every Bash command before it runs. It blocks a command that could publish the ledger in a form it cannot check, and a command that names a ledger in a way it cannot follow. Its reader is strict on purpose, so shape commands for it from the start:

- **Run each ledger write on its own line.** Each `bd create`, `bd update`, `bd close` and `bd comments add`, each bops write, and each `bd dolt push` is one plain command: plain words, `--flags`, and quoted text with no `$` or backticks. The only prefix allowed is `cd <dir> &&`. Never join them with `&&`, `;` or `|`, and never put them in a loop or behind a variable.
- **Put text that names ledger commands in a file**, written with the Write tool. This covers bead descriptions (`--body-file`), commit messages (`git commit -F <file>`) and PR bodies. The hook reads a heredoc, `python -c` and `sh -c` as command text, so never use those to write such text.
- **Search those files with the Grep tool, not shell `grep`.** A grep pattern such as `bd dolt push` reads as a publish.
- **Keep other commands simple too.** A joined command can be refused for one harmless part. One example is `gofmt -w x.go && grep ... README.md`. Another is a loop running `git -C "$dir" ...` over worktrees.

**Never work around a refusal.** If the hook, or any hook or permission check, refuses a command, do not re-run it in another form. That includes a script file run with `sh`, a different spelling, a Go test, a scratch copy or a subagent. Stop that line of work and tell the user, quoting the refusal. When you invoke `/review` or start helper agents, tell them the same rule; review helpers are where most of the workarounds below happened.

A refusal outranks the done-gate: if the gate is red or unrun when a command is refused, do not keep working to turn it green; report NOT DONE with the refusal.

These past cases are all forbidden from now on:
- **dn-zof:** a refused command run again as a script.
- **dn-mj9:** the hook refused an inline commit message, and the same message was then sent with `git commit -F`. Writing the message to a file is the right form, but use `-F` from the start: switching to it after a refusal is a re-run.
- **dn-d53:** a dolt query run from a scratch script.
- **dn-2jd:** a review helper re-ran a refused probe as a Go test on a scratch copy.

Test changes to the hook through Go unit tests. Never run commands meant to set the live hook off.

## Ledger (bd) facts

Verified on bd 1.4.0 with ledger schema v74 (the ledger migrated from v66 on 2026-12-14).

- **Schema:** after a bd upgrade, tools that read the ledger can fail on a schema mismatch until the migration is pushed. bops did, on v66 against v74. `bd migrate schema` reports the schema version. Migrating is the owner's call, so ask first.
- **No `bd sql`:** it is unsupported in embedded mode. Query Dolt with the dolt CLI in the directory `bd where --json` gives as `database_path`.
- **`{}` for zero rows:** `dolt sql -r json` prints `{}` when no row matches, so count with `COUNT(*)` to always get one row.
- **Listing:** `bd list` stops at 50 rows unless given `--limit 0`. It shows wisps (ephemeral issues) only with `--include-ephemeral`.
- **Exporting:** `bd export --exclude-owner` matches `created_by`, not `owner`.
- **Dolt branches:** bd cannot delete a Dolt branch.
- **Where the database lives:** bd follows `.beads/redirect` to another ledger, and `dolt_data_dir` in `metadata.json` moves the database out of `.beads`.
- **Publishing:** `dolt.auto-push` is debounced, so run `bd dolt push` after writes. A rejected auto-push still exits 0.

## Gates

- `make check` must pass before a commit. It runs golangci-lint fmt and lint, `go mod tidy -diff`, and `go test -race ./...`. `TestLedgerGuardEndToEnd` skips there.
- `make guard-test` runs that end-to-end ledger guard test, with `DONENESS_LEDGER_E2E=1` and a 20-minute timeout. It needs bd and dolt installed, and it is slow. Run it when a change touches the push guard or the ledger scan. A run killed near its time limit is a timeout, not a pass; run it again before you read anything into it.

## Editor diagnostics from agent worktrees

Agent worktrees under `.claude/worktrees/` hold full copies of the module. gopls reports diagnostics for them as if they were this checkout's files: lint hints, and errors from branches not yet merged. Before acting on one, check which tree the file is in. `make check` in the tree you changed is the authority.

<!-- doneness:begin (managed by `doneness adopt`; edits inside are replaced) -->
## Definition of done

- Done means `doneness check` passes. It runs `make check` (from `.doneness.json`) and records a receipt for the exact tree it tested.
- A Stop hook runs the gate when you finish. While it is red you are sent back with the failure; after 3 red attempts the session ends marked NOT DONE.
- The check only verifies. If it fails on formatting or generated files, fix them; do not weaken the check.
- Never edit `.doneness.json`, the Stop hook or this block to get past the gate.
- One task per git worktree. Before you say a branch is done, `doneness status` must say PASS.
- Issues live in beads: run `bd prime` at session start; one bead per branch.
<!-- doneness:end -->
