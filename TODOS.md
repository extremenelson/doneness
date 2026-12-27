# TODOS

## Product

_No open product items._

## Gate

### Off-machine receipt verification (push notes + CI check)

**What:** Push `refs/notes/doneness` and add a GitHub Action that accepts a PR only when a PASS receipt matches its tree, OS and arch.
**Why:** v1 receipts are local and advisory, so an agent with a shell could forge one. Verifying them in CI turns "done" into a guarantee that holds beyond one laptop (Approach B).
**Pros:** Closes the main caveat in the design's guarantee section; CI can skip work already proven locally.
**Cons:** Sizable (human ~1 week / CC ~3h); notes don't push by default, so this needs a choice between pushed notes and a commit trailer.
**Context:** /plan-eng-review D20. D18 already put GOOS/GOARCH in the cache key and receipt so a cross-platform PASS can't satisfy CI. D14 made notes PASS-only. See docs/designs/agent-ready-gate.md Open Question 1.
**Depends on / blocked by:** v1 gate; D18 receipt format.
**Priority:** P2

## Infrastructure

### Homebrew tap (second half of the release pipeline)

**What:** Publish a Homebrew tap from the release workflow. The first half is done: `.goreleaser.yaml` and `.github/workflows/release.yml` publish darwin/linux amd64/arm64 binaries for a tag.
**Why:** Homebrew users could install and upgrade doneness without Go or a manual download.
**Pros:** Widens the audience past Go developers.
**Cons:** A second repository to maintain, and a token that can write to it.
**Context:** /plan-eng-review D1 deferred the pipeline out of v1; D19 tracked it. The plugin and the binary share one version, so the first tag is `v` plus the version `plugin.json` holds when it is cut (see "Releasing" in the README).
**Depends on / blocked by:** The first tagged release.
**Priority:** P2

## Workflow

### Port wt-* and repo-adopt as a thin `doneness wt` layer

**What:** Port the bin/ helpers into an optional `doneness wt` subcommand: `wt done` calls `doneness check` and refuses without a PASS receipt, and `--container` reuses repo-adopt's logic.
**Why:** One binary for strangers (premise #4), and `wt done` is the natural place to require a receipt.
**Pros:** The author's own loop gets a receipt-gated `wt done`; the bash helpers go away.
**Cons:** Work that strangers using gtr may never touch (human ~2 days / CC ~1h).
**Context:** /plan-eng-review D21. Premise #3 says don't compete with gtr, so keep it thin. bin/wt-new:13-20 already detects container vs `.wt` layouts. Gate exit codes from D8 make `wt done` a few lines.
**Depends on / blocked by:** v1 gate exit codes (D8).
**Priority:** P3

## Completed

### Decide the public name before the first tag

**What:** Pick the public name (module path, binary, repo) for the tool before the first tag.
**Why:** "newproj" describes the old scaffolder, not an enforced done-gate for agents. Every adopted repo's hook command names the binary, so renaming later breaks them.
**Pros:** Settles install paths and hook commands before they spread to other repos.
**Cons:** A product decision, not code; it needs a short naming session (human ~1h).
**Context:** /plan-eng-review D22 (2026-11-07). D15 writes the absolute binary path into local settings, so a rename after release forces `adopt --apply` again everywhere. See docs/designs/agent-ready-gate.md Open Question 6.
**Depends on / blocked by:** Nothing. Must land before the first tag.
**Priority:** P1
**Completed:** 2026-11-09. Named **doneness** after two research rounds (donegate, notdone, doneproof and proofgate are taken by existing definition-of-done tools for agents; doneness was free on Homebrew, npm, crates, PyPI, GitHub and .dev). Commands flattened at the same time: `check`, `status`, `hook`, `adopt`, `new`.
