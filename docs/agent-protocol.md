# Agent protocol: doneness

Shared conventions: `reference-agent-dispatch.md`, which ships with the `bead-loop` skill and
moves into `docs/` with dn-18g.1. Follow them; this file adds only what is ours. Format `v:3`.

This repository and its ledger are public. Everything an agent writes here (code, commits,
PR text, bead notes and comments) is published, so none of it may name an employer, an
internal project or an internal tracker ID. The pre-push audit below enforces this until the
leak lint (dn-18g.14) replaces it.

- **Gate:** `make check` (format and `go mod tidy` diffs, `golangci-lint run`,
  `go test -race ./...`; read-only). It needs `golangci-lint` v2 on `PATH`, the version
  CI pins in `.github/workflows/ci.yml`.
- **Isolation:** the Agent tool's worktree. Branch pattern `<type>/<slug>-<suffix>`, where
  `<type>` is `feat`, `fix`, `docs`, `test`, `refactor`, `ci` or `chore` and `<suffix>` is
  the bead ID's part after the prefix, dots removed. No per-worktree setup.
- **Landing path:** a branch and a PR that a human merges; no auto-merge. `/land-mr`.
  **Target branch:** `main`.
  **Commit subject:** a conventional-commit subject, as in the existing history, with the
  bead ID in parentheses at the end, e.g. `feat(adopt): write the protocol file (dn-18g.5)`.
  No exemption: every commit names its bead.
  **Open the MR with:** a push and then `gh pr create`.
  **MR body:** the bead ID and title, what changed and why, and how each acceptance
  criterion was verified.
  **Pre-push audit:** `git diff origin/main...HEAD | grep '^+' | grep -ciEf ~/.config/doneness/denylist`,
  which passes with exit code 1 (no added line matches the private denylist). Exit 0 is a
  leak and exit 2 means the denylist is missing; both stop the push.
- **Host:** github
- **Carve-outs:** changes to `.github/workflows/`, `CLAUDE.md`, `docs/agent-protocol.md`,
  `skills/`, `internal/gate/` (the done-gate and its Stop hook) and any Claude Code hook or
  settings file. These are the rules the factory runs by, so the person merging reads them
  in full.
- **Carve-outs block dispatch:** no. Most harness beads touch `skills/`; they are
  dispatched and marked `carve-out y`.
- **Blocking labels:** none
- **Max agents:** none
- **Loop auto-merge:** none
- **Claim tool:** bops
- **GitLab issue sync:** not configured
- **Close contract:** do not close the bead at hand-off. Add a comment with the PR URL,
  `bd comments add <id> "PR: <url> (<short sha>)"`, not a note, then run `bd dolt push`.
  After a human merges, post-merge cleanup (`/bead-loop --cleanup`), started in the user's
  own message, closes it with `bd close <id> --reason "merged via #<n> (<sha>)"`.
