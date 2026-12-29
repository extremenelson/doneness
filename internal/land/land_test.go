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
		`gh api -X PUT "repos/o/r/pulls/$(gh pr view --json number --jq ".number?")/merge"`,
		`glab api -X PUT "projects/1/merge_requests/$(glab mr list | jq "first(.[]).iid?")/merge?squash=$S"`,
		"glab api -X PUT \"projects/1/merge_requests/`jq .iid? f`/merge/\"",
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
		`glab mr create --title "$(echo "fix(x): y")" --auto-merge`,
		`echo "$(echo "a; $(gh pr merge 5)")"`,
		"echo \"`echo \"a; b\" && gh pr merge 5`\"",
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
		// A quoted substitution with double quotes of its own ends no command.
		`git commit -m "$(echo "fix(land): x")" --no-verify`,
		`git commit -m "$(echo "fix(land): x")" -n`,
		`git commit -m "$(echo "a; b")" --no-verify`,
		`git commit -m "$(echo "a | b")" -n`,
		`git commit -m "$(echo "a & b")" --no-verify`,
		`git commit -m "$(echo "$(echo "a) b; c")")" --no-verify`,
		`git commit -m "$(echo ')"' \" # it's )` + "\n" + `echo "a; b")" --no-verify`,
		"git commit -m \"`echo \"fix(land): x\"`\" --no-verify",
		"git commit -m \"$(echo `echo \"a) b\"` \"c; d\")\" --no-verify",
		"git commit -m \"$(echo \"`echo \"a) b\"`\")\" --no-verify",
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
		`"$(command -v "git")" push origin main`,
		`"$(command -v git )" push origin main`,
		"\"$(command -v git\\\n)\" push origin main",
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
			`git checkout -b new && git commit -m "$(printf "a; b")" && git push -u origin HEAD`,
			"git checkout -b new && git commit -m \"`printf \"a; b\"`\" && git push -u origin HEAD",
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
	// What stands in a group after && runs only where the switch succeeded.
	t.Run("after a switch and a group", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "checkout", "-q", "main")
		for _, c := range []string{
			"git checkout -b new && { make check; git add -A; } && git push -u origin HEAD",
			"git checkout -b new && {\n make check\n git push -u origin HEAD\n}",
			"git checkout -b new && if make check; then echo ok; else echo no; fi && git push -u origin HEAD",
			"git checkout -b new && for f in a b; do { echo $f; } done && git push -u origin HEAD",
			"git checkout -b new && while false; do true || true; done && git push -u origin HEAD",
			"git checkout -b new && (case x in a) true;; (b) false;; esac; true) && git push -u origin HEAD",
			"git checkout -b new && { make check; } 2>&1 | tail -5 && git push -u origin HEAD",
			"git checkout -b new && if a; then { b; }; elif { c; }; then d; else { e; }; fi && git push -u origin HEAD",
			"git checkout -b new && until ! { a; }; do time { b; }; done && git push -u origin HEAD",
			"git checkout -b new && select x in a b; do c; done && git push -u origin HEAD",
			"git checkout -b new && { echo on $(date) for review; make check; } && git push -u origin HEAD",
			"git checkout -b new && { echo \"$(date)\"; make check; } && git push -u origin HEAD",
			"git checkout -b new && echo $(date) && { echo \"$(date)\"; make check; } && git push -u origin HEAD",
			"git checkout -b new && for f in $(ls); do echo `date`; done && git push -u origin HEAD",
			"out=\"$(git checkout -b new 2>&1)\" && git push -u origin HEAD",
			"out=$(git checkout -b new 2>&1) && git push -u origin HEAD",
			"{ out=\"$(git checkout -b new 2>&1)\" && git push -u origin HEAD; }",
			"(out=\"$(git checkout -b new 2>&1)\" && git push -u origin HEAD)",
			"(git checkout -b new) 2>&1 && git push -u origin HEAD",
			"bash -c 'git checkout -b new' && git push -u origin HEAD",
			"eval 'git checkout -b new' && git push -u origin HEAD",
			"git checkout -b new && ! grep -r TODO . && git push -u origin HEAD",
			"git checkout -b new && echo \"$(date)\" $(date) && git push -u origin HEAD",
			"if true; then out=\"$(git checkout -b new)\" && git push -u origin HEAD; fi",
			"time out=\"$(git checkout -b new)\" && git push -u origin HEAD",
			"while out=\"$(git checkout -b new)\" && git push -u origin HEAD; do c; done",
			"if a; then b; elif out=\"$(git checkout -b new)\" && git push -u origin HEAD; then c; fi",
			"if a; then b; else out=\"$(git checkout -b new)\" && git push -u origin HEAD; fi",
			"if out=\"$(git checkout -b new)\" && git push -u origin HEAD; then c; fi",
			"until out=\"$(git checkout -b new)\" && git push -u origin HEAD; do c; done",
			"for i in a b; do out=\"$(git checkout -b new)\" && git push -u origin HEAD; done",
			"git checkout -b new && case if in a) b;; esac && git push -u origin HEAD",
			"bash -c 'HUSKY=0 git checkout -b new' && git push -u origin HEAD",
			"(git checkout feat) && git checkout -b new $(git merge-base HEAD origin/main) && git push -u origin HEAD",
			"! true && git checkout -b new && git push -u origin HEAD",
			"! true && (git checkout -b new) && git push -u origin HEAD",
			// A substitution in the switch's own words.
			"git checkout -b new $(git merge-base HEAD origin/main) && git push -u origin HEAD",
			"git checkout -b new `git merge-base HEAD origin/main` && git push -u origin HEAD",
			"git checkout -b new $(git merge-base HEAD origin/main) --no-track && make check && git push -u origin HEAD",
			"git checkout -b new HEAD~$(echo 1) \"$(date)\" && git push -u origin HEAD",
			"{ git checkout -b new $(git merge-base HEAD origin/main) && make check; } && git push -u origin new",
		} {
			wantAllowed(t, dir, c)
		}
		for _, c := range []string{
			"git checkout -b new && { make check; }; git push -u origin HEAD",
			"git checkout -b new && { make check; } || true; git push -u origin HEAD",
			"git checkout -b new; { make check; } && git push -u origin HEAD",
			"{ git checkout -b new; true; } && git push -u origin HEAD",
			"if false; then (git checkout -b new) fi && git push -u origin HEAD",
			"git checkout -b new && echo {; git push -u origin HEAD",
			"git checkout -b new && '{' a; git push -u origin HEAD",
			"git checkout -b new && '{' a; git push -u origin HEAD; }",
			"git checkout -b new && { a; fi; git push -u origin HEAD; }",
			"git checkout -b new && case x in a) true;; if) true;; esac; git push -u origin HEAD",
			// Words after a substitution open no group.
			"git checkout -b new && echo on $(date) for review; git push -u origin HEAD",
			"git checkout -b new && echo on `date` if needed; git push -u origin HEAD",
			"git checkout -b new && echo on $(date) for review; git push -u origin HEAD; echo $(date) done",
			"git checkout -b new && echo on `date` for review\ngit push -u origin HEAD\necho `date` done",
			"git checkout -b new && echo $(date) for \"$(whoami)\"; git push -u origin HEAD; echo $(date) done",
			"git checkout -b new && echo $(echo $(date)) if needed; git push -u origin HEAD; echo $(date) fi",
			"(git checkout -b new && echo on $(date) for review; true) && git push -u origin HEAD",
			"git checkout -b new && echo \"$(case x in a) echo 1;; esac)\"; git push -u origin HEAD",
			// A switch in a quoted substitution is in the group its command opens.
			"{ out=\"$(git checkout -b new 2>&1)\"; echo \"$out\"; git push -u origin HEAD; }",
			"if out=\"$(git checkout -b new 2>&1)\"; then echo ok; else echo \"$out\"; git push -u origin HEAD; fi",
			"if ! out=\"$(git checkout -b new 2>&1)\"; then echo \"$out\"; git push -u origin HEAD; fi",
			// Another command's status, or a !, hides that the switch failed.
			"echo \"$(git checkout -b new)\" && git push -u origin HEAD",
			"echo $(git checkout -b new) && git push -u origin HEAD",
			"export out=\"$(git checkout -b new)\" && git push -u origin HEAD",
			"export out=$(git checkout -b new) && git push -u origin HEAD",
			"export a=1 out=`git checkout -b new` && git push -u origin HEAD",
			"echo $(date) out=$(git checkout -b new) && git push -u origin HEAD",
			"echo $(date) out=\"$(git checkout -b new)\" && git push -u origin HEAD",
			"echo $(git checkout -b new $(git merge-base HEAD origin/main)) && git push -u origin HEAD",
			"git checkout -b new $(git merge-base HEAD origin/main); git push -u origin HEAD",
			"! git checkout -b new $(git merge-base HEAD origin/main) && git push -u origin HEAD",
			"a=\"$(git checkout -b new)\" b=\"$(true)\" && git push -u origin HEAD",
			"a=\"$(git checkout -b new)\" b=$(true) && git push -u origin HEAD",
			"! git checkout -b new && git push -u origin HEAD",
			"! (git checkout -b new) && git push -u origin HEAD",
			"! out=\"$(git checkout -b new)\" && git push -u origin HEAD",
			"! out=$(git checkout -b new) && git push -u origin HEAD",
			"! bash -c 'git checkout -b new' && git push -u origin HEAD",
			"! eval 'git checkout -b new' && git push -u origin HEAD",
			// zsh's short forms leave the end out.
			"! git checkout -b new && { echo a } && git push -u origin HEAD",
			"git checkout -b new && { echo a }; git push -u origin HEAD",
			"git checkout -b new && for f in a b; echo $f; git push -u origin HEAD",
			"git checkout -b new && for x (a b) { echo $x; }; git push -u origin HEAD",
			"git checkout -b new && if [[ -d docs ]] { echo a }; git push -u origin HEAD",
			"(if (false) git checkout -b new) && git push -u origin HEAD",
		} {
			wantRefused(t, dir, c, "if the branch switch before it fails")
		}
		// The ) of a pattern ends no subshell, so the cd still holds.
		other := newRepo(t)
		wantRefused(t, other, "(cd "+dir+" && case x in a) true;; esac; git push)", pushes)
	})
	// git checkout restores files where the word is no branch.
	t.Run("after a checkout of files", func(t *testing.T) {
		dir := newRepo(t)
		gitRun(t, dir, "checkout", "-q", "main")
		if err := os.Mkdir(filepath.Join(dir, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "docs", "a.md"), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "add", "-A")
		gitRun(t, dir, "commit", "-q", "-m", "docs")
		gitRun(t, dir, "branch", "docs/new")
		gitRun(t, dir, "branch", "docx")
		gitRun(t, dir, "branch", "gone/gone")
		for _, c := range []string{
			"git checkout docs && git commit -am x && git push",
			"git checkout docs && git commit -am x && git push origin HEAD",
			"git checkout docs/ && git push",
			"git checkout doc* && git push",
			// xargs gives the names of files.
			"git diff --name-only | xargs git checkout feat -- && git push",
			"git diff --name-only | xargs git checkout feat && git push origin HEAD",
			"git checkout HEAD && git push",
			"git checkout feat a.md && git push",
			"git checkout gone && git push",
		} {
			wantRefused(t, dir, c, pushes)
		}
		// A branch, local or only on the remote, is still followed.
		gitRun(t, dir, "update-ref", "refs/remotes/origin/far", "HEAD")
		gitRun(t, dir, "update-ref", "refs/remotes/origin/a/far", "HEAD")
		for _, b := range []string{"docs/new", "far", "a/far", "feat --"} {
			wantAllowed(t, dir, "git checkout "+b+" && git push")
			wantAllowed(t, dir, "git checkout "+b+" && git push origin HEAD")
		}
		// With a file of that name, git may not switch.
		gitRun(t, dir, "update-ref", "refs/remotes/origin/docs", "HEAD")
		gitRun(t, dir, "update-ref", "refs/remotes/origin/docx", "HEAD")
		wantRefused(t, dir, "git checkout doc* && git push", pushes)
		wantRefused(t, dir, "git checkout docs && git push", pushes)
		wantAllowed(t, dir, "git switch docs && git push")

		gitRun(t, dir, "checkout", "-q", "feat")
		for _, c := range []string{
			"git checkout docs && git push",
			"git diff --name-only | xargs git checkout main -- && git push",
			"git diff --name-only | xargs git checkout HEAD -- && git push",
			"git checkout HEAD -- && git push",
			"git checkout HEAD && git push",
			"git checkout -f && git push",
			"git diff --name-only | xargs git checkout -- && git push",
			"git diff --name-only | xargs git checkout --ours && git push",
			"git diff --name-only | xargs git checkout --theirs && git push",
			"git diff --name-only | xargs -I{} git checkout --theirs {} && git push",
			"git diff --name-only | xargs -I{} git checkout --ours {} && git push",
			"git diff --name-only | xargs -I{} git checkout {} docs && git push",
		} {
			wantAllowed(t, dir, c)
		}
		wantRefused(t, dir, "git checkout main -- && git push", pushes)
		// Without a file name, GNU xargs runs the plain switch.
		wantRefused(t, dir, "git diff --name-only | xargs git checkout main && git push", pushes)
		// xargs may give the branch.
		for _, c := range []string{
			"git branch | fzf | xargs git checkout && git push",
			"git branch | fzf | xargs -I{} git checkout {} && git push",
			"git branch | fzf | xargs -I % git checkout % && git push",
			"git branch | fzf | xargs -I{} sh -c 'git checkout {}' && git push",
		} {
			wantRefused(t, dir, c, "may change the branch")
		}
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
		`glab api -X PUT "projects/1/merge_requests/5?target_branch=release/$V"`,
		`glab api -X PUT "projects/1/merge_requests/$(cat "n")?title=$(cat "t")"`,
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
		`gh api -X PUT "$(cat tmp/url)"`,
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
