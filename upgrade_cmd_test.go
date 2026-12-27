package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/protocol"
)

// pinnedFile is a valid protocol file whose last line is pinLine.
func pinnedFile(pinLine string) string {
	return "# Agent protocol: x\n\n" +
		"- **Gate:** `true`\n" +
		"- **Landing path:** a branch and a PR. `/land-mr`.\n" +
		"  **Target branch:** `main`.\n" +
		"  **Commit subject:** the bead ID in parentheses at the end.\n" +
		"  **Open the MR with:** a push and then `gh pr create`.\n" +
		"  **MR body:** nothing required.\n" +
		"  **Pre-push audit:** none.\n" +
		"- **Carve-outs:** none.\n" +
		"- **Close contract:** the post-merge sweep closes it.\n" + pinLine
}

// pinnedRepo commits a repository on main with a gate that runs command and the
// given protocol file, or none for "".
func pinnedRepo(t *testing.T, command, file string) string {
	t.Helper()
	isolateGit(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("DONENESS_SLOTS", "1")
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q", "-b", "main")
	if err := gate.WriteConfig(repo, gate.Config{Gate: gate.Gate{Command: command}}); err != nil {
		t.Fatal(err)
	}
	if file != "" {
		writePinned(t, repo, file)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func writePinned(t *testing.T, repo, file string) {
	t.Helper()
	path := filepath.Join(repo, protocol.File)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
}

// captureStderr runs f with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	f()
	os.Stderr = stderr
	_ = w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func setRunning(t *testing.T, version string) {
	t.Helper()
	was := runningVersion
	runningVersion = func() string { return version }
	t.Cleanup(func() { runningVersion = was })
}

// The pin only warns: each gate keeps the exit status it has without one.
func TestCheckWarnsOnPin(t *testing.T) {
	const warning = "doneness: warning: " + protocol.File + " pins doneness "
	for _, tt := range []struct {
		name, running, file, command string
		want                         string // "" for no warning
		code                         int
	}{
		{"pin matches", "v0.5.0", pinnedFile("- **Harness version:** v0.5.0\n"), "true", "", 0},
		{"pin differs", "v0.5.0", pinnedFile("- **Harness version:** v0.4.0\n"), "true", "v0.4.0, but this is v0.5.0", 0},
		{"pin differs, check fails", "v0.5.0", pinnedFile("- **Harness version:** v0.4.0\n"), "false", "v0.4.0, but this is v0.5.0", 1},
		{"local build", "(devel)", pinnedFile("- **Harness version:** v0.5.0\n"), "true", "v0.5.0, which cannot be compared with this one: it is a local build, not a release", 0},
		{"no pin", "(devel)", pinnedFile(""), "true", "", 0},
		{"pin none", "(devel)", pinnedFile("- **Harness version:** none\n"), "true", "", 0},
		{"no protocol file", "(devel)", "", "true", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(pinnedRepo(t, tt.command, tt.file))
			setRunning(t, tt.running)
			for _, run2 := range []string{"first run", "second run"} { // the second pass is cached
				var err error
				out := captureStderr(t, func() { err = run([]string{"check"}) })
				got := 0
				var ec exitCode
				if errors.As(err, &ec) {
					got = int(ec)
				} else if err != nil {
					t.Fatal(err)
				}
				if got != tt.code {
					t.Errorf("%s: exit %d, want %d", run2, got, tt.code)
				}
				if warned := strings.Contains(out, "warning:"); warned != (tt.want != "") || warned && !strings.Contains(out, warning+tt.want) {
					t.Errorf("%s: want warning %q in:\n%s", run2, tt.want, out)
				}
			}
		})
	}
}

// stubRelease answers the latest-release lookup with status and body.
func stubRelease(t *testing.T, status int, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	was := latestReleaseURL
	latestReleaseURL = srv.URL
	t.Cleanup(func() { latestReleaseURL = was; srv.Close() })
}

// upgrade runs `doneness upgrade` and returns its exit status and output.
func upgrade(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var err error
	var stderr string
	stdout := captureStdout(t, func() {
		stderr = captureStderr(t, func() { err = run(append([]string{"upgrade"}, args...)) })
	})
	var ec exitCode
	if err != nil && !errors.As(err, &ec) {
		t.Fatalf("non-exit error: %v", err)
	}
	return int(ec), stdout + stderr
}

// checkoutState is all that upgrade must leave as it was, besides the refs.
func checkoutState(t *testing.T, repo string) string {
	t.Helper()
	return gitOut(t, repo, "status", "--porcelain", "--branch") + "\n" + gitOut(t, repo, "diff", "HEAD") + "\n" +
		gitOut(t, repo, "rev-parse", "HEAD") + "\n" + gitOut(t, repo, "worktree", "list")
}

func TestUpgrade(t *testing.T) {
	const old, pin = "- **Harness version:** v0.4.0, moved on purpose\n", "- **Harness version:** "
	for _, tt := range []struct {
		name, line string
		args       []string
		branch     string
		wantLine   string
	}{
		{"named", old, []string{"--bead", "dn-1.2", "v0.6.0"}, "chore/harness-v0.6.0-12", pin + "v0.6.0, moved on purpose"},
		{"named without the v", old, []string{"--bead", "dn-1.2", "0.6.0"}, "chore/harness-v0.6.0-12", pin + "v0.6.0, moved on purpose"},
		{"latest", old, []string{"--bead", "my-proj-ab1"}, "chore/harness-v0.7.0-ab1", pin + "v0.7.0, moved on purpose"},
		{"named, older", old, []string{"--bead", "dn-1.2", "v0.3.0"}, "chore/harness-v0.3.0-12", pin + "v0.3.0, moved on purpose"},
		{"from none", pin + "none\n", []string{"--bead", "dn-1", "--branch", "pin/x", "v0.6.0"}, "pin/x", pin + "v0.6.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := pinnedRepo(t, "true", pinnedFile(tt.line))
			remote := filepath.Join(t.TempDir(), "remote.git")
			gitOut(t, repo, "init", "-q", "--bare", remote)
			gitOut(t, repo, "remote", "add", "origin", remote)
			gitOut(t, repo, "push", "-q", "origin", "main")
			before := gitOut(t, repo, "ls-remote", "origin")
			// Work on main and on another branch, which it must not carry along.
			gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "unpushed")
			gitOut(t, repo, "switch", "-q", "-c", "feature")
			gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "unrelated")
			// A push without a word would go through these.
			gitOut(t, repo, "config", "push.default", "current")
			stubRelease(t, http.StatusOK, `{"tag_name": "v0.7.0"}`)
			// Uncommitted work, which it must leave alone.
			writePinned(t, repo, pinnedFile(tt.line)+"\nmine\n")
			checkout := checkoutState(t, repo)
			t.Chdir(repo)

			c, out := upgrade(t, tt.args...)
			if c != 0 {
				t.Fatalf("exit %d:\n%s", c, out)
			}
			if got := checkoutState(t, repo); got != checkout {
				t.Errorf("the checkout changed:\n%s\nwas\n%s", got, checkout)
			}
			if !strings.Contains(out, "git switch "+tt.branch+"\n") {
				t.Errorf("does not name the branch to switch to:\n%s", out)
			}
			ref := "refs/heads/" + tt.branch
			if got := gitOut(t, repo, "rev-list", "--count", "origin/main.."+ref); got != "1" {
				t.Errorf("%s commits on the branch, want 1", got)
			}
			if got := gitOut(t, repo, "diff", "--numstat", "origin/main", ref); got != "1\t1\t"+protocol.File {
				t.Errorf("diff = %q, want one changed line of %s", got, protocol.File)
			}
			if got := gitOut(t, repo, "show", ref+":"+protocol.File); !strings.HasSuffix(got, "\n"+tt.wantLine) {
				t.Errorf("no line %q at the end of:\n%s", tt.wantLine, got)
			}
			bead := tt.args[1]
			if got := gitOut(t, repo, "log", "-1", "--format=%s", ref); !strings.HasSuffix(got, " ("+bead+")") {
				t.Errorf("subject %q does not end in the bead", got)
			}
			if after := gitOut(t, repo, "ls-remote", "origin"); after != before {
				t.Errorf("the remote changed:\n%s\nwas\n%s", after, before)
			}
			if got, _ := exec.Command("git", "-C", repo, "config", "--get", "branch."+tt.branch+".merge").Output(); len(got) > 0 {
				t.Errorf("the branch tracks %s, so a bare push could reach it", got)
			}
		})
	}
}

func TestUpgradeAlreadyPinned(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.6.0\n"))
	t.Chdir(repo)
	c, out := upgrade(t, "--bead", "dn-1", "v0.6.0")
	if c != 0 || !strings.Contains(out, "already pins v0.6.0") {
		t.Errorf("exit %d:\n%s", c, out)
	}
	if got := gitOut(t, repo, "branch", "--format=%(refname:short)"); got != "main" {
		t.Errorf("branches = %q, want main alone", got)
	}
}

// No origin, and a commit subject that names no bead.
func TestUpgradeWithoutBead(t *testing.T) {
	file := strings.Replace(pinnedFile("- **Harness version:** v0.4.0\n"), "the bead ID in parentheses at the end", "a conventional-commit subject", 1)
	repo := pinnedRepo(t, "true", file)
	t.Chdir(repo)
	if c, out := upgrade(t, "v0.6.0"); c != 0 {
		t.Fatalf("exit %d:\n%s", c, out)
	}
	if got := gitOut(t, repo, "log", "--format=%s", "main..chore/harness-v0.6.0"); got != "chore: pin doneness v0.6.0" {
		t.Errorf("commits = %q", got)
	}
}

// With no target branch in the protocol, the branch starts at the current commit.
func TestUpgradeWithoutTargetBranch(t *testing.T) {
	repo := pinnedRepo(t, "true", "- **Landing path:** `/ship-it`\n- **Harness version:** v0.4.0\n- **Close contract:** x\n")
	gitOut(t, repo, "switch", "-q", "-c", "feature")
	gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
	t.Chdir(repo)
	if c, out := upgrade(t, "v0.6.0"); c != 0 {
		t.Fatalf("exit %d:\n%s", c, out)
	}
	if got, want := gitOut(t, repo, "rev-parse", "chore/harness-v0.6.0~"), gitOut(t, repo, "rev-parse", "feature"); got != want {
		t.Errorf("the branch starts at %s, want feature, %s", got, want)
	}
}

// A tag with the target branch's name is not where the new branch starts.
func TestUpgradeWithTagNamedAsTarget(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	gitOut(t, repo, "tag", "main")
	gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "newer")
	t.Chdir(repo)
	if c, out := upgrade(t, "--bead", "dn-1", "v0.6.0"); c != 0 {
		t.Fatalf("exit %d:\n%s", c, out)
	}
	if got, want := gitOut(t, repo, "rev-parse", "chore/harness-v0.6.0-1~"), gitOut(t, repo, "rev-parse", "HEAD"); got != want {
		t.Errorf("the branch starts at %s, want the branch main, %s", got, want)
	}
}

// Git succeeded, though a process its hook left running holds the output open.
func TestUpgradeWithBackgroundHook(t *testing.T) {
	was := gitWait
	gitWait = 50 * time.Millisecond
	t.Cleanup(func() { gitWait = was })
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	ended := filepath.Join(t.TempDir(), "ended")
	writeHook(t, repo, "post-commit", "(sleep 8; : > '"+ended+"') &")
	t.Chdir(repo)
	if c, out := upgrade(t, "--bead", "dn-1", "v0.6.0"); c != 0 {
		t.Errorf("exit %d:\n%s", c, out)
	}
	if _, err := os.Stat(ended); err == nil {
		t.Error("it waited for the process that the hook left running")
	}
}

// Git sets these for an alias or a rebase --exec, and they would aim the commit
// at the user's own branch or index.
func TestUpgradeIgnoresInheritedRepository(t *testing.T) {
	for name, file := range map[string]string{"GIT_DIR": ".git", "GIT_INDEX_FILE": ".git/index"} {
		t.Run(name, func(t *testing.T) {
			repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
			before := checkoutState(t, repo)
			t.Chdir(repo)
			t.Setenv(name, filepath.Join(repo, file))
			c, out := upgrade(t, "--bead", "dn-1", "v0.6.0")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
			if c != 0 {
				t.Errorf("exit %d:\n%s", c, out)
			}
			if after := checkoutState(t, repo); after != before {
				t.Errorf("the checkout changed:\n%s\nwas\n%s", after, before)
			}
			if got := gitOut(t, repo, "rev-list", "--count", "main..chore/harness-v0.6.0-1"); got != "1" {
				t.Errorf("%s commits on the branch, want 1", got)
			}
		})
	}
}

// With both set, the work tree need not be the repository around the directory.
func TestUpgradeRefusesAnotherRepositorysWorkTree(t *testing.T) {
	pinned := pinnedFile("- **Harness version:** v0.4.0\n")
	other, around := pinnedRepo(t, "true", pinned), pinnedRepo(t, "true", pinned)
	inner := filepath.Join(around, "inner")
	writePinned(t, inner, pinned)
	t.Chdir(inner)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", inner)
	c, out := upgrade(t, "--bead", "dn-1", "v0.6.0")
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if c != 2 || !strings.Contains(out, "GIT_DIR") {
		t.Errorf("exit %d:\n%s", c, out)
	}
	for _, repo := range []string{other, around} {
		if got := gitOut(t, repo, "branch", "--format=%(refname:short)"); got != "main" {
			t.Errorf("branches = %q, want main alone", got)
		}
	}
}

// Configuration from the caller, as git -c passes it to an alias, applies.
func TestUpgradeKeepsCallersConfig(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	t.Chdir(repo)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.commentChar")
	t.Setenv("GIT_CONFIG_VALUE_0", "%")
	writeHook(t, repo, "pre-commit", `test "$(git config core.commentChar)" = %`)
	if c, out := upgrade(t, "--bead", "dn-1", "v0.6.0"); c != 0 {
		t.Errorf("exit %d:\n%s", c, out)
	}
}

// Git expands @{-1} to the previous branch, and the output must name that one.
func TestUpgradeNamesExpandedBranch(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	gitOut(t, repo, "switch", "-q", "-c", "gone")
	gitOut(t, repo, "switch", "-q", "main")
	gitOut(t, repo, "branch", "-q", "-D", "gone")
	t.Chdir(repo)
	c, out := upgrade(t, "--bead", "dn-1", "--branch", "@{-1}", "v0.6.0")
	if c != 0 || !strings.Contains(out, "git switch gone\n") {
		t.Errorf("exit %d:\n%s", c, out)
	}
}

// A branch made while the hooks run is not overwritten.
func TestUpgradeKeepsBranchMadeMeanwhile(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	writeHook(t, repo, "pre-commit", "git branch chore/harness-v0.6.0-1")
	t.Chdir(repo)
	if c, out := upgrade(t, "--bead", "dn-1", "v0.6.0"); c != 2 || !strings.Contains(out, "already exists") {
		t.Errorf("exit %d:\n%s", c, out)
	}
	if got, want := gitOut(t, repo, "rev-parse", "chore/harness-v0.6.0-1"), gitOut(t, repo, "rev-parse", "main"); got != want {
		t.Errorf("the branch moved to %s from %s", got, want)
	}
}

// A sparse checkout can leave the committed protocol file off the disk.
func TestUpgradeInSparseCheckout(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	gitOut(t, repo, "sparse-checkout", "set", "sub")
	t.Chdir(repo)
	c, out := upgrade(t, "--bead", "dn-1", "v0.6.0")
	if c != 2 || !strings.Contains(out, "sparse") || strings.Contains(out, "adopt") {
		t.Errorf("exit %d:\n%s", c, out)
	}
}

func writeHook(t *testing.T, repo, name, script string) {
	t.Helper()
	hook := filepath.Join(repo, ".git", "hooks", name)
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// cancelledBy is a context that ends once the file exists.
func cancelledBy(t *testing.T, file string) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(file); err == nil {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return ctx
}

// Stopped while git makes the branch, it finishes: no error with a branch left.
func TestUpgradeInterruptedAtTheBranch(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	started := filepath.Join(t.TempDir(), "started")
	writeHook(t, repo, "reference-transaction", `[ "$1" = committed ] || exit 0
while read -r _ _ ref; do
	case $ref in refs/heads/chore/*) touch '`+started+`'; sleep 1 ;; esac
done`)
	if err := upgradePin(cancelledBy(t, started), repo, "v0.6.0", "dn-1", ""); err != nil {
		t.Error(err)
	}
	gitOut(t, repo, "rev-parse", "--verify", "refs/heads/chore/harness-v0.6.0-1")
}

// Stopped while a commit hook runs, it still leaves nothing behind.
func TestUpgradeInterrupted(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Harness version:** v0.4.0\n"))
	started := filepath.Join(t.TempDir(), "started")
	writeHook(t, repo, "pre-commit", "touch '"+started+"'; exec sleep 3")
	ctx := cancelledBy(t, started)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	before := checkoutState(t, repo)
	if err := upgradePin(ctx, repo, "v0.6.0", "dn-1", ""); err == nil {
		t.Error("no error")
	}
	if after := checkoutState(t, repo); after != before {
		t.Errorf("the checkout changed:\n%s\nwas\n%s", after, before)
	}
	if got := gitOut(t, repo, "branch", "--format=%(refname:short)"); got != "main" {
		t.Errorf("branches = %q, want main alone", got)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) > 0 {
		t.Errorf("left in the temporary directory: %v, %v", left, err)
	}
}

// Every refusal leaves the checkout, the branches and the work trees alone.
func TestUpgradeRefuses(t *testing.T) {
	pinned := pinnedFile("- **Harness version:** v0.4.0\n")
	named := []string{"--bead", "dn-1", "v0.6.0"}
	for _, tt := range []struct {
		name, file string
		args       []string
		setup      func(t *testing.T, repo string)
		want       string
	}{
		{"no bead", pinned, []string{"v0.6.0"}, nil, "--bead"},
		{"bad bead", pinned, []string{"--bead", "x y", "v0.6.0"}, nil, "not a bead ID"},
		{"bad version", pinned, []string{"--bead", "dn-1", "newest"}, nil, "not a release"},
		{"pseudo-version", pinned, []string{"--bead", "dn-1", "v0.0.0-20261227101112-0123456789ab"}, nil, "not a release"},
		{"no protocol file", "", named, nil, protocol.File},
		{"no pin line", pinnedFile(""), named, nil, "- **Harness version:** v0.6.0"},
		{"invalid file", pinned + "- **Claim tool:** git\n", named, nil, "must be bops or bd"},
		{"no release yet", pinned, []string{"--bead", "dn-1"}, func(t *testing.T, _ string) {
			stubRelease(t, http.StatusNotFound, `{"message": "Not Found"}`)
		}, "no release"},
		{"lookup fails", pinned, []string{"--bead", "dn-1"}, func(t *testing.T, _ string) {
			stubRelease(t, http.StatusForbidden, `{}`)
		}, "403"},
		{"lookup without a tag", pinned, []string{"--bead", "dn-1"}, func(t *testing.T, _ string) {
			stubRelease(t, http.StatusOK, `{}`)
		}, "not a release"},
		{"empty version", pinned, []string{"--bead", "dn-1", ""}, nil, "not a release"},
		{"bad branch", pinned, []string{"--bead", "dn-1", "--branch", "a..b", "v0.6.0"}, nil, "not a valid branch name"},
		{"branch like a flag", pinned, []string{"--bead", "dn-1", "--branch=-f", "v0.6.0"}, nil, "not a valid branch name"},
		{"a hook commits again", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "post-commit", `[ -n "$AGAIN" ] || AGAIN=1 git commit -q --allow-empty -m more`)
		}, "more than the pin"},
		{"branch exists", pinned, named, func(t *testing.T, repo string) {
			gitOut(t, repo, "branch", "chore/harness-v0.6.0-1")
		}, "already exists"},
		{"a hook refuses the commit", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "commit-msg", "echo no such bead >&2; exit 1")
		}, "no such bead"},
		{"a hook changes files and refuses", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "pre-commit", "echo x >> .doneness.json; echo x > new; echo reformatted >&2; exit 1")
		}, "reformatted"},
		{"post-checkout hook fails", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "post-checkout", "echo no checkout >&2; exit 1")
		}, "no checkout"},
		{"a hook adds to the commit", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "pre-commit", "echo x >> .doneness.json; git add .doneness.json")
		}, "more than the pin"},
		{"a hook rewrites the protocol file", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "pre-commit", "echo x >> "+protocol.File+"; git add "+protocol.File)
		}, "more than the pin"},
		{"a hook changes the file's mode", pinned, named, func(t *testing.T, repo string) {
			writeHook(t, repo, "pre-commit", "chmod +x "+protocol.File+"; git add "+protocol.File)
		}, "more than the pin"},
		{"a hook adds the final newline", pinned + "- **Host:** github", named, func(t *testing.T, repo string) {
			writeHook(t, repo, "pre-commit", "echo >> "+protocol.File+"; git add "+protocol.File)
		}, "more than the pin"},
		{"symbolic link", pinned, named, func(t *testing.T, repo string) {
			gitOut(t, repo, "mv", protocol.File, "real.md")
			if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../real.md", filepath.Join(repo, protocol.File)); err != nil {
				t.Fatal(err)
			}
			gitOut(t, repo, "add", "-A")
			gitOut(t, repo, "commit", "-q", "-m", "link")
		}, "symbolic link"},
		{"no target branch", strings.Replace(pinned, "`main`", "`trunk`", 1), named, nil, "neither on origin"},
		{"latest is older", strings.Replace(pinned, "v0.4.0", "v0.10.0-rc.1", 1), []string{"--bead", "dn-1"}, func(t *testing.T, _ string) {
			stubRelease(t, http.StatusOK, `{"tag_name": "v0.9.0"}`)
		}, "older than the pin"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := pinnedRepo(t, "true", tt.file)
			if tt.setup != nil {
				tt.setup(t, repo)
			}
			t.Chdir(repo)
			state := func() string {
				return checkoutState(t, repo) + "\n" + gitOut(t, repo, "for-each-ref")
			}
			before := state()
			c, out := upgrade(t, tt.args...)
			if c != 2 || !strings.Contains(out, tt.want) {
				t.Errorf("exit %d, want 2 and %q in:\n%s", c, tt.want, out)
			}
			if after := state(); after != before {
				t.Errorf("the repository changed:\n%s\nwas\n%s", after, before)
			}
		})
	}
}
