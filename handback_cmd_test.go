package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
)

// agentWorktree makes a repository whose main branch is pushed, with a linked
// work tree at .claude/worktrees/agent-<id> for each id, and returns the
// repository's root.
func agentWorktree(t *testing.T, ids ...string) string {
	t.Helper()
	isolateGit(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	gitOut(t, base, "init", "-q", "--bare", "remote.git")
	gitOut(t, base, "init", "-q", "-b", "main", "repo")
	writeIn(t, repo, "tracked.txt", "one\n")
	writeIn(t, repo, ".gitignore", ".claude/worktrees/\nignored.txt\n")
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "init")
	gitOut(t, repo, "remote", "add", "origin", filepath.Join(base, "remote.git"))
	gitOut(t, repo, "push", "-q", "origin", "main")
	for _, id := range ids {
		gitOut(t, repo, "worktree", "add", "-q", "-b", "work-"+id, worktreeOf(repo, id))
	}
	return repo
}

func worktreeOf(repo, id string) string {
	return filepath.Join(repo, ".claude", "worktrees", "agent-"+id)
}

func writeIn(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// stopPayload is a first stop by agent id in cwd.
func stopPayload(cwd, id string) string {
	return fmt.Sprintf(`{"hook_event_name":"SubagentStop","cwd":%q,"agent_id":%q,"stop_hook_active":false}`, cwd, id)
}

// handback runs `doneness handback` with payload on stdin and returns its exit
// status and stderr. Nothing may ever reach stdout.
func handback(t *testing.T, payload string, args ...string) (int, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = stdin; _ = in.Close() }()

	var runErr error
	var stderr string
	stdout := captureStdout(t, func() {
		stderr = captureStderr(t, func() { runErr = run(append([]string{"handback"}, args...)) })
	})
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	var ec exitCode
	switch {
	case runErr == nil:
		return 0, stderr
	case errors.As(runErr, &ec):
		return int(ec), stderr
	}
	t.Fatalf("handback: %v", runErr)
	return 0, ""
}

func wantSilent(t *testing.T, payload string) {
	t.Helper()
	if code, out := handback(t, payload); code != 0 || out != "" {
		t.Errorf("exit %d, stderr %q; want 0 and nothing", code, out)
	}
}

func TestHandbackRefusesUnlandedWork(t *testing.T) {
	tests := map[string]struct {
		change func(t *testing.T, wt string)
		want   []string
		not    []string
	}{
		"modified": {
			change: func(t *testing.T, wt string) { writeIn(t, wt, "tracked.txt", "two\n") },
			want:   []string{"uncommitted changes (1):", "tracked.txt"},
			not:    []string{"untracked", "no remote"},
		},
		"staged": {
			change: func(t *testing.T, wt string) {
				writeIn(t, wt, "staged.txt", "new\n")
				gitOut(t, wt, "add", "staged.txt")
			},
			want: []string{"uncommitted changes (1):", "staged.txt"},
			not:  []string{"untracked", "no remote"},
		},
		"untracked, though git is configured to hide it": {
			change: func(t *testing.T, wt string) {
				gitOut(t, wt, "config", "status.showUntrackedFiles", "no")
				writeIn(t, wt, "new.txt", "new\n")
			},
			want: []string{"untracked files (1):", "new.txt"},
			not:  []string{"uncommitted", "no remote"},
		},
		"unpushed": {
			change: func(t *testing.T, wt string) {
				gitOut(t, wt, "commit", "-q", "--allow-empty", "-m", "feat: local only")
			},
			want: []string{"commits on no remote ref (1):", "feat: local only"},
			not:  []string{"uncommitted", "untracked"},
		},
		"all three, and a long list is cut": {
			change: func(t *testing.T, wt string) {
				gitOut(t, wt, "commit", "-q", "--allow-empty", "-m", "feat: local only")
				writeIn(t, wt, "tracked.txt", "two\n")
				for i := range handbackListed + 2 {
					writeIn(t, wt, fmt.Sprintf("new%02d.txt", i), "new\n")
				}
			},
			want: []string{"feat: local only", "tracked.txt", "untracked files (12):", "new09.txt", "and 2 more"},
			not:  []string{"new10.txt"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wt := worktreeOf(agentWorktree(t, "a1"), "a1")
			tt.change(t, wt)
			code, out := handback(t, stopPayload(wt, "a1"))
			if code != 2 {
				t.Fatalf("exit %d, want 2; stderr:\n%s", code, out)
			}
			for _, want := range append(tt.want, "landing skill", "needs-land", "reason") {
				if !strings.Contains(out, want) {
					t.Errorf("stderr lacks %q:\n%s", want, out)
				}
			}
			for _, not := range tt.not {
				if strings.Contains(out, not) {
					t.Errorf("stderr has %q:\n%s", not, out)
				}
			}
			// Claude Code sets stop_hook_active on the stop after a refusal.
			wantSilent(t, strings.Replace(stopPayload(wt, "a1"), "false", "true", 1))
		})
	}
}

// A stop is refused only while stop_hook_active is false or absent.
func TestHandbackNeverRefusesInALoop(t *testing.T) {
	wt := worktreeOf(agentWorktree(t, "a1"), "a1")
	writeIn(t, wt, "new.txt", "new\n")
	for _, v := range []string{`true`, `"false"`, `null`, `0`, `{}`} {
		wantSilent(t, fmt.Sprintf(`{"cwd":%q,"agent_id":"a1","stop_hook_active":%s}`, wt, v))
	}
	if code, _ := handback(t, fmt.Sprintf(`{"cwd":%q,"agent_id":"a1"}`, wt)); code != 2 {
		t.Errorf("without stop_hook_active: exit %d, want 2", code)
	}
}

func TestHandbackSubdirectory(t *testing.T) {
	wt := worktreeOf(agentWorktree(t, "a1"), "a1")
	writeIn(t, wt, "sub/new.txt", "new\n")
	if code, out := handback(t, stopPayload(filepath.Join(wt, "sub"), "a1")); code != 2 || !strings.Contains(out, "sub/") {
		t.Errorf("exit %d, stderr %q; want 2, naming sub/", code, out)
	}
}

func TestHandbackSilent(t *testing.T) {
	repo := agentWorktree(t, "clean", "pushed", "dirty")
	clean, pushed, dirty := worktreeOf(repo, "clean"), worktreeOf(repo, "pushed"), worktreeOf(repo, "dirty")
	writeIn(t, clean, "ignored.txt", "x\n")
	gitOut(t, pushed, "commit", "-q", "--allow-empty", "-m", "feat: pushed")
	gitOut(t, pushed, "push", "-q", "-u", "origin", "HEAD")
	writeIn(t, dirty, "new.txt", "new\n")
	writeIn(t, repo, "new.txt", "new\n")

	// The right name in the wrong place.
	elsewhere := filepath.Join(filepath.Dir(repo), "agent-x")
	gitOut(t, repo, "worktree", "add", "-q", "--detach", elsewhere)
	writeIn(t, elsewhere, "new.txt", "new\n")

	for name, payload := range map[string]string{
		"clean":                    stopPayload(clean, "clean"),
		"pushed":                   stopPayload(pushed, "pushed"),
		"another agent's worktree": stopPayload(dirty, "clean"),
		"the main checkout":        stopPayload(repo, "dirty"),
		"not under worktrees":      stopPayload(elsewhere, "x"),
	} {
		t.Run(name, func(t *testing.T) { wantSilent(t, payload) })
	}
}

func TestHandbackFailsOpen(t *testing.T) {
	wt := worktreeOf(agentWorktree(t, "a1"), "a1")
	writeIn(t, wt, "new.txt", "new\n")
	wantNote := func(t *testing.T, payload string) {
		t.Helper()
		code, out := handback(t, payload)
		if code != 0 || !strings.HasPrefix(out, "doneness handback: ") || strings.Count(out, "\n") != 1 {
			t.Errorf("exit %d, stderr %q; want 0 and a one-line note", code, out)
		}
	}
	for name, payload := range map[string]string{
		"empty":         "",
		"not JSON":      "nope",
		"wrong type":    `{"cwd":7}`,
		"no cwd":        `{"agent_id":"a1"}`,
		"no agent_id":   fmt.Sprintf(`{"cwd":%q}`, wt),
		"no repository": stopPayload(t.TempDir(), "a1"),
		"no directory":  stopPayload(filepath.Join(wt, "gone"), "a1"),
	} {
		t.Run(name, func(t *testing.T) { wantNote(t, payload) })
	}
	t.Run("no git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		wantNote(t, stopPayload(wt, "a1"))
	})
}

func TestHandbackWhenGitFailsPartWay(t *testing.T) {
	t.Run("status", func(t *testing.T) {
		wt := worktreeOf(agentWorktree(t, "a1"), "a1")
		index := gitOut(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err := os.WriteFile(index, []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out := handback(t, stopPayload(wt, "a1"))
		if code != 0 || !strings.HasPrefix(out, "doneness handback: stop not checked: git status: ") || strings.Count(out, "\n") != 1 {
			t.Errorf("exit %d, stderr %q; want 0 and a one-line note naming git status", code, out)
		}
	})
	t.Run("log", func(t *testing.T) {
		wt := worktreeOf(agentWorktree(t, "a1"), "a1")
		gitOut(t, wt, "switch", "-q", "--orphan", "unborn")
		code, out := handback(t, stopPayload(wt, "a1"))
		if code != 0 || !strings.HasPrefix(out, "doneness handback: stop not checked: git log: ") || strings.Count(out, "\n") != 1 {
			t.Errorf("exit %d, stderr %q; want 0 and a one-line note naming git log", code, out)
		}
		// What status found still counts.
		writeIn(t, wt, "new.txt", "new\n")
		if code, out := handback(t, stopPayload(wt, "a1")); code != 2 || !strings.Contains(out, "new.txt") || !strings.Contains(out, "\ncommits not checked: git log: ") {
			t.Errorf("exit %d, stderr %q; want 2, naming new.txt and the failure", code, out)
		}
	})
}

// A file named HEAD makes the revision ambiguous to git without a "--".
func TestHandbackFileNamedHEAD(t *testing.T) {
	wt := worktreeOf(agentWorktree(t, "a1"), "a1")
	writeIn(t, wt, "HEAD", "x\n")
	gitOut(t, wt, "add", "HEAD")
	gitOut(t, wt, "commit", "-q", "-m", "feat: local only")
	if code, out := handback(t, stopPayload(wt, "a1")); code != 2 || !strings.Contains(out, "feat: local only") {
		t.Errorf("exit %d, stderr %q; want 2, naming the commit", code, out)
	}
}

// Claude Code ignores a refusal whose stderr has one of these phrases, in any
// letter case: it takes them for a shell that could not find the hook's script.
func TestHandbackRefusalNeverReadsAsAMissingScript(t *testing.T) {
	wt := worktreeOf(agentWorktree(t, "a1"), "a1")
	gitOut(t, wt, "commit", "-q", "--allow-empty", "-m", "fix: say no such FILE, not Can't open")
	writeIn(t, wt, "No such file", "x\n")
	code, out := handback(t, stopPayload(wt, "a1"))
	if code != 2 || !strings.Contains(out, "fix: say no such") {
		t.Fatalf("exit %d, stderr %q; want 2, naming the commit", code, out)
	}
	for _, phrase := range []string{"no such file", "can't open"} {
		if strings.Contains(strings.ToLower(out), phrase) {
			t.Errorf("stderr has %q:\n%s", phrase, out)
		}
	}
}

// Exit 2 refuses the stop, so a hook registered with a bad flag must not use it.
func TestHandbackUsageErrorDoesNotRefuse(t *testing.T) {
	for _, arg := range []string{"--bogus", "extra"} {
		if code, _ := handback(t, "", arg); code != 1 {
			t.Errorf("handback %s: exit %d, want 1", arg, code)
		}
	}
}

func TestHandbackIgnoresInheritedGitVariables(t *testing.T) {
	repo := agentWorktree(t, "a1", "b2")
	writeIn(t, worktreeOf(repo, "a1"), "new.txt", "new\n")
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git", "worktrees", "agent-b2"))
	t.Setenv("GIT_WORK_TREE", worktreeOf(repo, "b2"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "index"))
	if code, out := handback(t, stopPayload(worktreeOf(repo, "a1"), "a1")); code != 2 || !strings.Contains(out, "new.txt") {
		t.Errorf("exit %d, stderr %q; want 2, naming new.txt", code, out)
	}
	wantSilent(t, stopPayload(worktreeOf(repo, "b2"), "b2"))
}

// git status rewrites the index to refresh its stat cache, under a lock that
// can make the agent's own git command fail, unless told not to.
func TestHandbackLeavesTheIndexAlone(t *testing.T) {
	wt := worktreeOf(agentWorktree(t, "a1"), "a1")
	index := gitOut(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "index")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(wt, "tracked.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, index)
	wantSilent(t, stopPayload(wt, "a1"))
	if readFile(t, index) != before {
		t.Error("the hook rewrote the index")
	}
}

// adopt replaces hooks it takes for the done-gate, so the names must not mix.
func TestHandbackIsNotTheGateHook(t *testing.T) {
	for _, cmd := range []string{"doneness handback", "'/opt/bin/doneness' handback"} {
		if gate.IsGateHook(cmd) {
			t.Errorf("IsGateHook(%q) = true", cmd)
		}
	}
}
