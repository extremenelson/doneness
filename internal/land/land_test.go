package land

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The hook only reads its payload: no test runs a command it is given. The
// gh and glab on PATH are stubs that leave a mark, so a test fails if the hook
// ever calls a host.
func stubHosts(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	mark := filepath.Join(t.TempDir(), "called")
	for _, name := range []string{"gh", "glab"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n: > '"+mark+"'\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		if _, err := os.Stat(mark); err == nil {
			t.Error("the hook called gh or glab")
		}
	})
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

// newRepo is a repository on branch feat whose origin has the default branch
// main. The remote's URL leads nowhere.
func newRepo(t *testing.T) string {
	t.Helper()
	stubHosts(t)
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = t\n\temail = t@example.invalid\n[commit]\n\tgpgsign = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	gitRun(t, dir, "remote", "add", "origin", filepath.Join(dir, "absent.git"))
	gitRun(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitRun(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	gitRun(t, dir, "checkout", "-q", "-b", "feat")
	return dir
}

func check(t *testing.T, dir, command string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": dir, "tool_input": map[string]string{"command": command}})
	if err != nil {
		t.Fatal(err)
	}
	return Check(context.Background(), strings.NewReader(string(b)))
}

func wantRefused(t *testing.T, dir, command, reason string) {
	t.Helper()
	if got := check(t, dir, command); !strings.Contains(got, reason) || got == "" {
		t.Errorf("%s\n got  %q\n want a refusal holding %q", command, got, reason)
	}
}

func wantAllowed(t *testing.T, dir, command string) {
	t.Helper()
	if got := check(t, dir, command); got != "" {
		t.Errorf("%s\n got  %q\n want it to pass", command, got)
	}
}

const (
	merges   = "a human merges"
	pushes   = "open a merge request"
	noVerify = "skips the commit and push hooks"
	unread   = "cannot read"
)

func TestRefusesMerges(t *testing.T) {
	dir := newRepo(t)
	for _, c := range []string{
		"gh pr merge 5",
		"gh pr merge 5 --auto --squash",
		"gh pr -R o/r merge 5",
		"gh pr merge",
		"cd /tmp && gh pr merge 5 --merge",
		"GH_TOKEN=x gh pr merge 5",
		"sudo -u me gh pr merge 5",
		"echo 5 | xargs gh pr merge",
		"bash -c 'gh pr merge 5'",
		`echo "$(gh pr merge 5)"`,
		"bash <<'EOF'\ngh pr merge 5\nEOF",
		`"gh" pr "merge" 5`,
		"gh api -X PUT repos/o/r/pulls/5/merge",
		"gh api --method=put /repos/{owner}/{repo}/pulls/5/merge",
		`gh api "repos/$R/pulls/$N/merge" -XPUT`,
		"gh api repos/o/r/pulls/5/merge -f merge_method=squash",
		"gh api repos/o/r/merges -f base=main -f head=feat",
		"gh api graphql -f query='mutation { mergePullRequest(input: {pullRequestId: \"x\"}) { clientMutationId } }'",
		"gh api graphql -f query='mutation($id: ID!) { enablePullRequestAutoMerge(input: {pullRequestId: $id}) { clientMutationId } }' -f id=x",
		"gh api graphql -f query='mutation { enqueuePullRequest(input: {pullRequestId: \"x\"}) { clientMutationId } }'",
		"glab mr merge 5",
		"glab mr merge 5 --auto-merge --yes",
		"glab mr accept 5",
		"glab -R g/p mr merge 5",
		"glab mr create --fill --auto-merge",
		"glab mr create --fill --auto-merge=true",
		"glab mr note 5 -m /merge",
		"glab mr note 5 -m 'done\n/merge'",
		`glab mr note 5 -m $'done\n/merge'`,
		"gh pr comment 5 --body \"`gh pr merge 5`\"",
		"glab api -X PUT projects/:id/merge_requests/5/merge",
		"glab api --method PUT projects/g%2Fp/merge_requests/5/merge -F merge_when_pipeline_succeeds=true",
		"glab api -X POST projects/:id/merge_trains/merge_requests/5",
		"glab api graphql -f query='mutation { mergeRequestAccept(input: {iid: \"5\"}) { errors } }'",
	} {
		wantRefused(t, dir, c, merges)
	}
}

func TestRefusesMergingPushOptions(t *testing.T) {
	dir := newRepo(t)
	for _, c := range []string{
		"git push -o merge_request.create -o merge_request.merge_when_pipeline_succeeds -u origin feat",
		"git push -omerge_request.merge_when_pipeline_succeeds origin feat",
		"git push --push-option=merge_request.auto_merge origin feat",
		"git push --push-option merge_request.auto_merge=true origin feat",
		"git push --push-opt merge_request.auto_merge origin feat",
	} {
		wantRefused(t, dir, c, merges)
	}
	wantRefused(t, dir, `git push -o "$OPT" origin feat`, unread)
}

func TestRefusesNoVerify(t *testing.T) {
	dir := newRepo(t)
	for _, c := range []string{
		"git commit --no-verify -m x",
		"git commit --no-verif -m x",
		"git commit -n -m x",
		"git commit -anm x",
		"git commit -m x -n",
		"git -C /elsewhere commit -m x --no-verify",
		"git add -A && git commit -m 'x' --no-verify",
		"git push --no-verify -u origin feat",
		"git push origin feat --no-verify",
	} {
		wantRefused(t, dir, c, noVerify)
	}
}

func TestRefusesPushToTarget(t *testing.T) {
	dir := newRepo(t)
	for _, c := range []string{
		"git push origin main",
		"git push origin HEAD:main",
		"git push origin feat:refs/heads/main",
		"git push origin +feat:main",
		"git push origin feat main",
		"git push origin feat:HEAD",
		"git push origin :main",
		"git push origin --delete main",
		"git push --force-with-lease origin HEAD:main",
		"git -c user.name=x push origin HEAD:main",
		"git push git@example.invalid:o/r.git feat:main",
		"git push --all origin",
		"git push --mirror",
		"git push origin :",
		"git push origin 'refs/heads/*:refs/heads/*'",
		"git push origin HEAD:main 2>&1 | tail -3",
		"timeout -s KILL 60 git push origin main",
		"if true; then git push origin main; fi",
		`"$(command -v git)" push origin main`,
	} {
		wantRefused(t, dir, c, pushes)
	}
}

// The branch or its upstream decides where these go.
func TestRefusesImpliedPushToTarget(t *testing.T) {
	bare := []string{"git push", "git push origin", "git push -u origin HEAD", "git push origin @", "git push --force", "git push --follow-tags"}

	t.Run("on the default branch", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "checkout", "-q", "main")
		for _, c := range bare {
			wantRefused(t, dir, c, pushes)
			wantRefused(t, t.TempDir(), "cd "+dir+" && "+c, pushes)
			wantRefused(t, t.TempDir(), strings.Replace(c, "git", "git -C "+dir, 1), pushes)
		}
	})
	t.Run("switched there on the same line", func(t *testing.T) {
		dir := newRepo(t)
		for _, c := range []string{"git checkout main && git push", "git switch main; git push origin HEAD"} {
			wantRefused(t, dir, c, pushes)
		}
		wantRefused(t, dir, "git checkout - && git push", "own command")
		wantRefused(t, dir, "git branch -u origin/main && git push", "own command")
		wantRefused(t, dir, "git checkout - && git push origin HEAD", "own command")
		wantRefused(t, dir, "gh pr checkout 5 && git push", "own command")
	})
	// The switch may fail, and leave the push to run on the default branch.
	t.Run("after a switch that may fail", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "checkout", "-q", "main")
		for _, c := range []string{
			"git checkout feat; git push",
			"git checkout feat\ngit push origin HEAD",
			"git checkout -b new || true && git push -u origin HEAD",
			"git checkout feat | tail -1 && git push",
			"git checkout feat && make check; git push",
			"git checkout feat # mine\ngit push",
			"(git checkout feat; true) && git push",
			"(git checkout feat && make check) | tail -1 && git push",
			"git checkout feat && make check || true; git push",
		} {
			wantRefused(t, dir, c, "if the branch switch before it fails")
		}
		for _, c := range []string{
			"git checkout feat && git push",
			"git checkout feat &&\n git push",
			"git checkout -b new && git commit -m \"$(cat msg)\" && git push -u origin HEAD",
			"git checkout -b new && (git add -A; git commit -m x) && git push -u origin HEAD",
			"git checkout -b new && git commit -m \"$(cat <<'EOF'\nfix: don't\n\nmore; text | here\nEOF\n)\" && git push -u origin HEAD",
			"git checkout -b new && git commit -m \"$(cat msg | head -1)\" && git push -u origin HEAD",
			"git checkout -b new && make check 2>&1 | tail -5 && git push -u origin HEAD",
			"git checkout -b new && D=`date; true` && git push -u origin HEAD",
			"(git checkout feat) && (make check; git push)",
		} {
			wantAllowed(t, dir, c)
		}
		gitRun(t, dir, "checkout", "-q", "feat")
		wantAllowed(t, dir, "git checkout -b new; git push -u origin HEAD")
		wantRefused(t, dir, "git checkout main; git checkout feat; git push", "if the branch switch before it fails")
	})
	// A cd in a subshell ends with it.
	t.Run("after a subshell", func(t *testing.T) {
		other, dir := newRepo(t), newRepo(t)
		gitRun(t, dir, "checkout", "-q", "main")
		for _, c := range []string{
			"(cd " + other + " && git status); git push",
			"(cd " + other + "); (git push)",
			"echo \"$(cd " + other + " && pwd)\"; git push",
			"X=$(cd " + other + " && pwd); git push",
			"X=`cd " + other + "`; git push",
			"bash -c 'cd " + other + "'; git push",
		} {
			wantRefused(t, dir, c, pushes)
		}
		wantRefused(t, other, "(cd "+dir+" && git push)", pushes)
		wantAllowed(t, other, "(cd "+dir+" && git status); git push")
	})
	t.Run("through the upstream", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "branch", "-q", "-u", "origin/main")
		wantRefused(t, dir, "git push", pushes)
		gitRun(t, dir, "config", "push.default", "upstream")
		// With push.default upstream, naming the branch does not help: git
		// maps it to its upstream.
		for _, c := range []string{"git push", "git push origin feat", "git push origin HEAD"} {
			wantRefused(t, dir, c, pushes)
		}
		wantAllowed(t, dir, "git push origin feat:feat")
		gitRun(t, dir, "config", "push.default", "current")
		wantAllowed(t, dir, "git push")
	})
	t.Run("through an upstream set on the same line", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "config", "push.default", "upstream")
		wantRefused(t, dir, "git checkout -b new origin/main && git push", pushes)
		wantAllowed(t, dir, "git checkout --no-track -b new origin/main && git push -u origin HEAD")
	})
	t.Run("through config", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "config", "remote.origin.push", "refs/heads/feat:refs/heads/main")
		wantRefused(t, dir, "git push", pushes)
		wantRefused(t, dir, "git push origin feat", pushes)
		gitRun(t, dir, "config", "remote.origin.push", "HEAD")
		wantAllowed(t, dir, "git push")
		gitRun(t, dir, "config", "--unset", "remote.origin.push")
		gitRun(t, dir, "config", "push.default", "matching")
		wantRefused(t, dir, "git push", pushes)
		wantRefused(t, dir, "git -c push.default=upstream push origin feat", "own command")
		gitRun(t, dir, "config", "--unset", "push.default")
		wantAllowed(t, dir, "git push")
		wantRefused(t, dir, "git config push.default upstream && git push", "own command")
		wantRefused(t, dir, "git config --unset remote.origin.push; git push origin feat", "own command")
		gitRun(t, dir, "config", "remote.origin.push", "refs/heads/fe*:refs/heads/ma*")
		wantAllowed(t, dir, "git push origin feat") // to maat
		gitRun(t, dir, "config", "remote.origin.push", "refs/heads/*at:refs/heads/*")
		gitRun(t, dir, "branch", "mainat")
		wantRefused(t, dir, "git push origin mainat", pushes)
		gitRun(t, dir, "config", "--unset", "remote.origin.push")
		gitRun(t, dir, "config", "remote.origin.mirror", "true")
		wantRefused(t, dir, "git push", pushes)
	})
}

func TestTargetBranch(t *testing.T) {
	dir := newRepo(t)
	file := filepath.Join(dir, "docs", "agent-protocol.md")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("- **Landing path:** a branch.\n  **Target branch:** `develop`.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The protocol's target and the remote's default are both protected.
	wantRefused(t, dir, "git push origin develop", pushes)
	wantRefused(t, dir, "git push origin main", pushes)
	wantAllowed(t, dir, "git push origin feat")

	// With the remote's default unknown, main and master stand in for it.
	gitRun(t, dir, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	wantRefused(t, dir, "git push origin master", pushes)
	wantAllowed(t, dir, "git push origin feat")

	// With neither known, no push can be judged.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, dir, "git push origin feat", "git remote set-head origin --auto")
	wantRefused(t, t.TempDir(), "git push origin feat", "which repository")
}

func TestAllowsOrdinaryCommands(t *testing.T) {
	dir := newRepo(t)
	for _, c := range []string{
		"ls -la",
		"make check",
		"git status && git diff --stat",
		"git merge origin/main",
		"git stash push -m x",
		"git fetch origin main",
		"git commit -m 'fix: x'",
		"git commit -am 'never pass --no-verify'",
		"git commit -m --no-verify",
		"git commit -mnew",
		"git commit --amend --no-edit",
		"git commit -F /tmp/msg.txt",
		"git commit -m 'do not `git push origin main`'",
		"git commit -m \"don't break $(date)\"",
		"git commit -m \"$(cat <<'EOF'\nfix: don't run \"gh pr merge\"\n\ngit push origin main\nEOF\n)\"",
		"git commit -F - <<'EOF'\nit's done\ngh pr merge 5\nEOF",
		"cat > notes.md <<EOF\ngit push origin main\nEOF",
		"git push",
		"git push -u origin HEAD",
		"git push -u origin feat 2>&1 | tail -3",
		"git push --force-with-lease origin feat",
		"git push origin main:feat",
		"git push origin v1.2.3",
		"git push origin tag main-1",
		"git push --tags",
		"git push origin --delete old",
		"git push -o merge_request.create -o merge_request.target=main -u origin feat",
		"git push -o merge_request.title='auto_merge docs' origin feat",
		"git checkout -b new && git push -u origin HEAD",
		"git switch -c new main && git commit -m x && git push -u origin HEAD",
		"git checkout -- main && git push",
		"git config --get remote.origin.url && git push",
		"cd " + dir + " && git push -u origin HEAD",
		"gh pr create --base main --title x --body-file /tmp/b.md",
		"gh pr create --title x --body \"$(cat <<'EOF'\nRun `gh pr merge` yourself.\nEOF\n)\"",
		"gh pr view 5 --json mergeable,autoMergeRequest",
		"gh pr merge --help",
		"gh pr checks 5 --watch",
		"gh pr comment 5 --body 'ready to merge'",
		"gh pr list --search merge",
		"gh api repos/o/r/pulls/5",
		"gh api repos/o/r/pulls/5/merge",
		"gh api -X GET repos/o/r/pulls/5/merge -f x=y",
		"gh api repos/o/r/pulls/5/comments -f body=x",
		`gh api -X PATCH "repos/$R/issues/$N" -f state=closed`,
		"gh api repos/$(gh repo view --json nameWithOwner --jq .nameWithOwner)/pulls",
		"gh api graphql -f query='query($n: Int!) { repository(owner: \"o\", name: \"r\") { pullRequest(number: $n) { autoMergeRequest { enabledAt } } } }' -F n=5",
		"glab mr create --fill --yes --target-branch main",
		"glab mr create --fill --auto-merge=false",
		"glab mr view 5 -F json",
		"glab mr list --merged",
		"glab mr note 5 -m 'see /merge docs'",
		"glab api projects/:id/merge_requests/5",
		"glab api -X POST projects/:id/merge_requests/5/notes -f body=ok",
		"glab ci status",
		"echo git push origin main",
		"command -v git gh glab",
		"grep -rn git push docs",
		"gh pr create --title x --body \"$VERSION: run \\`gh pr merge\\` and \\$(git push origin main) yourself\"",
		`gh api -X POST "$PR_URL/comments" -f body=x`,
		`git push -u origin feat > "$LOG" 2>&1`,
		`git commit -m x 2>"$TMPDIR/err"`,
		`>$LOG git push origin feat`,
		"bash scripts/test.sh && git commit -m \"$(cat <<'EOF'\ndon't run gh pr merge 5\nEOF\n)\"",
		`cd "$(git rev-parse --show-toplevel)" && git push -u origin feat`,
		`cd $(git rev-parse --show-toplevel) && git push -u origin feat`,
	} {
		wantAllowed(t, dir, c)
	}
}

func TestRefusesWhatItCannotRead(t *testing.T) {
	dir := newRepo(t)
	for _, c := range []string{
		"git push origin 'feat",
		"git push origin $BRANCH",
		`git push origin "HEAD:$BRANCH"`,
		"git push origin $(git branch --show-current)",
		"echo main | xargs git push origin",
		"git $CMD origin main",
		"git commit $FLAGS -m x",
		"git commit -m $(cat msg) --no-verify",
		"gh pr $ACTION 5",
		"gh $A",
		`gh api -X PUT "$URL"`,
		`gh api -X PUT "$PR_URL/merge"`,
		`gh api -X POST "$REPO/merges" -f base=main`,
		`gh api -X PUT "repos/o/r/pulls/5/$ACTION"`,
		"gh api repos/o/r/pulls/$(cat n)/merge -X PUT",
		`gh api graphql -f query="$Q"`,
		"gh api graphql -F query=@q.graphql",
		"gh api graphql --input body.json",
		"glab mr create -d $(cat d) --auto-merge",
		"bash -c \"bash -c 'eval \\\"eval \\\\\\\"eval eval eval git push\\\\\\\"\\\"'\"",
	} {
		wantRefused(t, dir, c, unread)
	}
	// Where the push would run from is not known.
	for _, c := range []string{
		"cd $DIR && git push origin feat",
		"cd - && git push",
		"git --git-dir=/x/.git push origin feat",
		"GIT_DIR=/x/.git git push origin feat",
	} {
		wantRefused(t, dir, c, "which repository")
	}
	wantRefused(t, dir, "git worktree add -b new ../wt && cd ../wt && git push -u origin new", "does not exist yet")
	// A here-document that reaches a shell is a script.
	for _, c := range []string{
		"cat <<'EOF' | bash\ngh pr merge 5\nEOF",
		"echo x; bash 2>&1 <<'EOF'\ngh pr merge 5\nEOF",
		"{ echo x; bash; } <<'EOF'\ngh pr merge 5\nEOF",
		"(bash; echo x) <<'EOF'\ngh pr merge 5\nEOF",
		"bash -c \"$(cat <<'EOF'\ngh pr merge 5\nEOF\n)\"",
		"cd /tmp && eval \"$(cat <<'EOF'\ngh pr merge 5\nEOF\n)\"",
	} {
		wantRefused(t, dir, c, merges)
	}
	// A command that names none of the tools passes, however it reads.
	wantAllowed(t, dir, "echo 'never closed")
	wantAllowed(t, dir, "$TOOL $ARGS")
}

func TestPayload(t *testing.T) {
	stubHosts(t)
	for payload, refused := range map[string]bool{
		"":                     true,
		"{":                    true,
		"[]":                   true,
		"{}":                   true,
		`{"tool_name":"Bash"}`: true,
		`{"tool_name":"Bash","tool_input":{"command":5}}`:                   true,
		`{"tool_name":"Bash","tool_input":{"command":"ls"}}`:                false,
		`{"tool_name":"Monitor","tool_input":{"command":"gh pr merge 5"}}`:  true,
		`{"tool_name":"Monitor","tool_input":{}}`:                           true,
		`{"tool_name":"Monitor","tool_input":{"ws":{"url":"wss://x"}}}`:     false,
		`{"tool_name":"Write","tool_input":{"content":"gh pr merge 5"}}`:    false,
		`{"tool_name":"Read","tool_input":{"file_path":"/x"},"cwd":"/x/y"}`: false,
	} {
		if got := Check(context.Background(), strings.NewReader(payload)); (got != "") != refused {
			t.Errorf("payload %s: reason %q, want refused %v", payload, got, refused)
		}
	}
}
