---
name: prove-it
description: Prove agent-written code works before calling it done, using red/green TDD, executed edge-case checks, a running dev server or CLI, and evidence in the hand-off. Use when implementing or fixing anything testable, when the user says "verify", "prove it", "are you sure it works", or before any commit an agent made.
---

# Prove it

The rule: **"Your job is to deliver code you have proven to work."** (Simon Willison)
Never assume LLM-generated code works until it has been executed. This skill is the
verification layer you add to every task prompt. gstack `/qa` is the heavier, browser-level pass
before shipping.

## 1. Start from a known state

Run the existing test suite before touching anything and record the result. If tests already fail,
say so. Don't "fix" unrelated failures without asking.

## 2. Red/green TDD for new behaviour

1. Write the test first, using the spec's own examples as cases.
2. Run it and **watch it fail for the right reason** (red).
3. Implement.
4. Run it and watch it pass (green).
5. **Revert check:** the test must fail if the implementation is reverted. A test that passes
   either way proves nothing. Run it on a copy, never in the live tree:
   - Make a fresh directory of your own with `mktemp -d "${TMPDIR:-/tmp}/prove-it.XXXXXX"` (on
     macOS a bare `mktemp -d` ignores `TMPDIR`), so parallel agents cannot collide, and put the
     copy there. Use the path it prints; if it fails, stop and say so. Either copy the working tree into it
     without its `.git` entry, which keeps your uncommitted changes and installed
     dependencies, or, where you are allowed to, add a scratch worktree there
     (`git worktree add --detach <dir> HEAD`), copy every changed and untracked file into it,
     and delete there each file deleted or renamed away in the live tree (`git status
     --porcelain` lists them all). A single implementation file copied on its own only
     works for a standalone script the test runs by path; a test that imports from the
     project still loads the live file. So can a dependency installed in editable or linked
     mode, or one that names an absolute path: check that the test in the copy loads the
     copy's file (print the module's path, for example), or report it under "not verified".
   - In the copy, run the test once and confirm it passes. Then revert the implementation
     there only: write the base version over it (`git show <base>:<path>`, run in the live
     tree with its output redirected into the copy). If the file is new, replace it in the
     copy with the stub it was at step 2: the names the test imports, none of the
     behaviour. `<base>` is the commit your change started from: `HEAD` if nothing is
     committed yet, otherwise the merge base with the target branch.
   - Run the test in the copy again. It must fail with the same failure as step 2, not an
     import, compile or setup error.
   - Never edit, revert or set aside the live file to do this, and never use a git command
     that saves uncommitted changes aside to restore later. Remove the copy afterwards; a
     scratch worktree is dirty by then, so it needs `git worktree remove --force <dir>`.
   - Report the result in the evidence block (section 6). If the copy could not be made or
     run, say so under "not verified" rather than skipping it silently.

For bugs, write a failing test that reproduces the report *before* changing code. Address the root
cause, and never suppress the error.

## 3. Don't game the tests

Implement the general solution for all valid inputs. Never hard-code expected values, special-case
test inputs, or edit or delete tests to make them pass. If a test looks wrong, or the task seems
infeasible, say so instead of working around it. Tests verify correctness; they don't define the
solution.

## 4. Exercise it for real (agentic manual testing)

Unit tests aren't enough. Run the thing:

- Functions: `python -c`, a REPL, or a scratch file that hits edge cases (empty, nil, huge,
  unicode, concurrent). Put the file in a fresh directory of your own, made with
  `mktemp -d "${TMPDIR:-/tmp}/prove-it.XXXXXX"` as in section 2, and remove that directory
  afterwards.
- APIs: start the dev server and hit it with `curl`, covering the happy path plus one error path.
- UI: take a screenshot and compare it to the design or expectation; list the differences and fix
  them.
- CLIs and infra: run the command against a disposable target (CDK `synth`/`diff`, `--dry-run`,
  a sandbox account) before anything real.

## 5. Security self-check

Ask of every output, endpoint or log line you added: *is there anything potentially sensitive in
this output?* Hostnames, environment variables, keys, PII, account IDs.

## 6. Evidence, not assertions

The hand-off includes the actual commands run and their trimmed output: tests red then green, the
curl response, the screenshot diff. If something couldn't be verified, say exactly what and why.

Give it in this fixed block, fields in this order, so a landing skill's review or an MR body can
quote it as-is. Write "none" or "n/a, <reason>" in a field rather than dropping it:

```text
Evidence
- Command run: <the exact test command, and the directory it ran in>
- Red output (trimmed): <the failing run, showing it failed for the right reason>
- Green output (trimmed): <the passing run after the implementation>
- Revert-check result: <where the copy was (copied tree or scratch worktree under
  ${TMPDIR:-/tmp}), and the trimmed failure there with the implementation reverted>
- Not verified: <what was not verified, and why; "none" if everything above ran>
```

Evidence from section 4 (curl responses, screenshots, CLI runs) goes below the block, not in
place of it.

## Model note

Opus 5-class models already check their own work. **Don't add extra "verify your answer"
instructions in system prompts for them**, because it causes over-verification. This skill is
about executing the code, which is still required.
