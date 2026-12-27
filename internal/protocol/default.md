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
