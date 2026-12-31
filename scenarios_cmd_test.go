package main

import (
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/protocol"
)

func scenariosLine(run, environment string) string {
	if environment != "none" {
		environment = "`" + environment + "`"
	}
	return "- **Scenarios:** folder: `scenarios`; run: `" + run + "`; environment: " + environment + "\n"
}

// scenarioRepo is a repository whose main has line and two scenarios, on a new
// branch, work, whose one commit added a third. start is that commit.
func scenarioRepo(t *testing.T, line string) (repo, start string) {
	t.Helper()
	repo = pinnedRepo(t, "true", pinnedFile(line))
	commitFiles(t, repo, "scenarios/a", "a\n", "scenarios/b", "b\n")
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "scenarios/new", "new\n")
	return repo, gitOut(t, repo, "rev-parse", "HEAD")
}

// scenarios runs `doneness scenarios` in repo and returns its exit status and
// what it printed.
func scenarios(t *testing.T, repo string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Chdir(repo)
	stderr = captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			if err := run(append([]string{"scenarios"}, args...)); err != nil {
				ec := exitCode(0)
				if !errors.As(err, &ec) {
					t.Fatalf("scenarios %v: %v", args, err)
				}
				code = int(ec)
			}
		})
	})
	return code, stdout, stderr
}

// wantScenarios checks the exit status and the whole of stdout.
func wantScenarios(t *testing.T, repo, start string, code int, want string) {
	t.Helper()
	got, stdout, stderr := scenarios(t, repo, start)
	if got != code || stdout != want {
		t.Errorf("exit %d, stdout:\n%s\nwant exit %d:\n%s\nstderr: %s", got, stdout, code, want, stderr)
	}
}

func TestScenariosPass(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("echo ran; test -f scenarios/new", "none"))
	commitFiles(t, repo, "code.go", "x")
	code, stdout, stderr := scenarios(t, repo, start)
	want := "scenarios: passed: `scenarios` unchanged since " + start[:12] + ", and `echo ran; test -f scenarios/new` passed\n"
	if code != 0 || stdout != want || !strings.Contains(stderr, "ran\n") {
		t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, stdout, stderr, want)
	}
	// From a subdirectory, and with a short name for the commit.
	if code, stdout, _ := scenarios(t, filepath.Join(repo, "scenarios"), start[:10]); code != 0 || stdout != want {
		t.Errorf("from a subdirectory: exit %d, %q", code, stdout)
	}
}

func TestScenariosNamesEachChange(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("touch ran", "none"))
	commitFiles(t, repo, "scenarios/a", "changed\n", "scenarios/sub/tab\t", "x", "scenarios-not/x", "x")
	gitOut(t, repo, "rm", "-q", "scenarios/b")
	gitOut(t, repo, "mv", "scenarios/new", "elsewhere")
	gitOut(t, repo, "commit", "-q", "-m", "more")
	wantScenarios(t, repo, start, 1, "scenarios: failed: 4 files in `scenarios` changed since "+start[:12]+"; nothing was run\n"+
		"  scenarios/a\n  scenarios/b\n  scenarios/new\n  \"scenarios/sub/tab\\t\"\n")
	if _, err := os.Stat(filepath.Join(repo, "ran")); err == nil {
		t.Error("the run command ran on changed scenarios")
	}
}

// The run command would see a change that is not committed.
func TestScenariosCountsUncommittedChanges(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	if err := os.WriteFile(filepath.Join(repo, "scenarios/a"), []byte("weaker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "scenarios/untracked"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "mv", "scenarios/b", "scenarios/z") // staged, as a rename
	wantScenarios(t, repo, start, 1, "scenarios: failed: 4 files in `scenarios` changed since "+start[:12]+"; nothing was run\n"+
		"  scenarios/a\n  scenarios/b\n  scenarios/untracked\n  scenarios/z\n")
}

// A folder that became a file, or a link to other scenarios, has changed.
func TestScenariosFolderReplaced(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	gitOut(t, repo, "mv", "scenarios", "other")
	if err := os.Symlink("other", filepath.Join(repo, "scenarios")); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "link")
	if code, stdout, _ := scenarios(t, repo, start); code != 1 || !strings.Contains(stdout, "\n  scenarios\n") || !strings.Contains(stdout, "\n  scenarios/a\n") {
		t.Errorf("exit %d, %s", code, stdout)
	}
}

func TestScenariosFromAMergeOfTheDefaultBranch(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	commitFiles(t, repo, "code.go", "x")
	mergeMain := func(files ...string) {
		t.Helper()
		gitOut(t, repo, "switch", "-q", "main")
		commitFiles(t, repo, files...)
		gitOut(t, repo, "switch", "-q", "work")
		gitOut(t, repo, "merge", "-q", "-m", "merge main", "main")
	}
	passed := "scenarios: passed: `scenarios` unchanged since " + start[:12] + ", and `true` passed\n"
	mergeMain("scenarios/a", "from main\n", "scenarios/c", "c\n", "code.txt", "1")
	wantScenarios(t, repo, start, 0, passed)
	mergeMain("scenarios/a", "from main again\n")
	wantScenarios(t, repo, start, 0, passed)

	// What the branch does to them after the merge still counts.
	commitFiles(t, repo, "scenarios/a", "a\n", "scenarios/c", "weaker\n")
	wantScenarios(t, repo, start, 1, "scenarios: failed: 2 files in `scenarios` changed since "+start[:12]+"; nothing was run\n"+
		"  scenarios/a\n  scenarios/c\n")
}

// A merge commit can hold a change that neither side made.
func TestScenariosChangedInsideAMerge(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, "scenarios/a", "from main\n", "code.txt", "main")
	gitOut(t, repo, "switch", "-q", "work")
	gitOut(t, repo, "merge", "-q", "--no-commit", "main")
	commitFiles(t, repo, "scenarios/b", "weaker\n")
	wantScenarios(t, repo, start, 1, "scenarios: failed: 1 file in `scenarios` changed since "+start[:12]+"; nothing was run\n  scenarios/b\n")
}

// A conflict in other files is the branch's to resolve, and no change to a
// scenario.
func TestScenariosAfterAConflictElsewhere(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	commitFiles(t, repo, "code.go", "work\n")
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, "code.go", "main\n", "scenarios/a", "from main\n", "deleted.go", "x")
	gitOut(t, repo, "switch", "-q", "work")
	gitOut(t, repo, "merge", "-q", "-s", "ours", "--no-commit", "main")
	gitOut(t, repo, "checkout", "main", "--", "scenarios", "deleted.go")
	commitFiles(t, repo, "code.go", "both\n")
	// The commit it started from has a conflicting code.go too.
	gitOut(t, repo, "switch", "-q", "-c", "late", start)
	commitFiles(t, repo, "code.go", "early\n")
	late := gitOut(t, repo, "rev-parse", "HEAD")
	gitOut(t, repo, "merge", "-q", "-s", "ours", "--no-commit", "main")
	gitOut(t, repo, "checkout", "main", "--", "scenarios")
	commitFiles(t, repo, "code.go", "both\n")
	for branch, start := range map[string]string{"work": start, "late": late} {
		gitOut(t, repo, "switch", "-q", branch)
		wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
	}
}

// The branch merged another one that main merged too, so main's part of the
// branch has two ends.
func TestScenariosWithSeveralMergeBases(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	gitOut(t, repo, "switch", "-q", "-c", "other", "main")
	commitFiles(t, repo, "scenarios/other", "o\n")
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, "scenarios/a", "from main\n")
	gitOut(t, repo, "switch", "-q", "work")
	gitOut(t, repo, "merge", "-q", "-m", "merge main", "main")
	gitOut(t, repo, "merge", "-q", "-m", "merge other", "other")
	gitOut(t, repo, "switch", "-q", "main")
	gitOut(t, repo, "merge", "-q", "-m", "merge other", "other")
	gitOut(t, repo, "switch", "-q", "work")
	if bases := strings.Fields(gitOut(t, repo, "merge-base", "--all", "main", "work")); len(bases) != 2 {
		t.Fatalf("merge bases: %v", bases)
	}
	wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
	// Undoing what one of them brought is a change, though the other lacks it.
	commitFiles(t, repo, "scenarios/a", "a\n", "scenarios/b", "weaker\n")
	wantScenarios(t, repo, start, 1, "scenarios: failed: 2 files in `scenarios` changed since "+start[:12]+"; nothing was run\n  scenarios/a\n  scenarios/b\n")
}

func TestScenariosRunCommandFails(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("exit 7", "none"))
	wantScenarios(t, repo, start, 1, "scenarios: failed: `scenarios` unchanged since "+start[:12]+", but `exit 7` failed: exit status 7\n")
}

func TestScenariosNotAnAncestor(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	gitOut(t, repo, "commit", "-q", "--amend", "-m", "rewritten")
	wantScenarios(t, repo, start, 1, "scenarios: failed: "+start[:12]+" is not an ancestor of HEAD, so the scenarios cannot be compared; nothing was run\n")
}

// The branch cannot choose the folder, the command or whether there is a check.
func TestScenariosReadsTheLineFromTheDefaultBranch(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("exit 7", "none"))
	failed := "scenarios: failed: `scenarios` unchanged since " + start[:12] + ", but `exit 7` failed: exit status 7\n"
	for _, line := range []string{scenariosLine("true", "none"), ""} {
		commitFiles(t, repo, protocol.File, pinnedFile(line))
		wantScenarios(t, repo, start, 1, failed)
	}
	// With an origin, its default branch, whatever the local one says.
	gitOut(t, repo, "remote", "add", "origin", "https://example.invalid/x.git")
	gitOut(t, repo, "update-ref", "refs/remotes/origin/trunk", "main")
	gitOut(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	gitOut(t, repo, "branch", "-f", "main", "work")
	wantScenarios(t, repo, start, 1, failed)
	// A local branch of the same name does not take its place.
	gitOut(t, repo, "branch", "origin/trunk", "work")
	wantScenarios(t, repo, start, 1, failed)
}

func TestScenariosWithoutALine(t *testing.T) {
	for name, file := range map[string]string{"no line": pinnedFile(""), "no file": ""} {
		repo := pinnedRepo(t, "true", file)
		gitOut(t, repo, "switch", "-q", "-c", "work")
		commitFiles(t, repo, protocol.File, pinnedFile(scenariosLine("exit 7", "none")))
		code, stdout, _ := scenarios(t, repo, gitOut(t, repo, "rev-parse", "HEAD"))
		if want := "scenarios: not used: " + protocol.File + " on main has no **Scenarios:** line; nothing was checked\n"; code != 0 || stdout != want {
			t.Errorf("%s: exit %d, %q; want %q", name, code, stdout, want)
		}
	}
}

// gone waits for the process whose ID is in file to end.
func gone(t *testing.T, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("process %d is still running", pid)
}

// server is a start command that leaves a process running and writes its ID. The
// process must not hold the captured stderr open, or a test would wait for one
// that was never stopped to end, and pass.
const server = "sleep 300 >/dev/null 2>&1 & echo $! > server.pid"

func TestScenariosStopsTheEnvironment(t *testing.T) {
	for _, tt := range []struct {
		name, run string
		code      int
	}{
		{"on success", "kill -0 $(cat server.pid)", 0},
		{"on failure", "kill -0 $(cat server.pid) && exit 7", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, start := scenarioRepo(t, scenariosLine(tt.run, server))
			code, stdout, stderr := scenarios(t, repo, start)
			if code != tt.code || tt.code != 0 && !strings.Contains(stdout, "exit status 7") {
				t.Errorf("exit %d, %q, %q", code, stdout, stderr)
			}
			gone(t, filepath.Join(repo, "server.pid"))
		})
	}
}

// The environment gets to clean up, and one that ignores the request is killed.
func TestScenariosStopsTheEnvironmentGently(t *testing.T) {
	was := stopGrace
	t.Cleanup(func() { stopGrace = was })
	for name, tt := range map[string]struct {
		trap  string
		grace time.Duration
	}{
		"cleans up":           {"touch cleaned; exit", 10 * time.Second},
		"ignores the request": {"", 300 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			stopGrace = tt.grace
			repo, start := scenarioRepo(t, scenariosLine("true", "sh server >/dev/null 2>&1 & until test -s server.pid; do sleep 0.05; done"))
			commitFiles(t, repo, "server", "trap '"+tt.trap+"' TERM\necho $$ > server.pid\nwhile :; do sleep 0.1; done\n")
			if code, stdout, stderr := scenarios(t, repo, start); code != 0 {
				t.Errorf("exit %d, %q, %q", code, stdout, stderr)
			}
			gone(t, filepath.Join(repo, "server.pid"))
			if _, err := os.Stat(filepath.Join(repo, "cleaned")); (err == nil) != (tt.trap != "") {
				t.Errorf("cleaned up: %v", err)
			}
		})
	}
}

func TestScenariosEnvironmentDoesNotStart(t *testing.T) {
	for _, tt := range []struct{ name, environment, why string }{
		{"it fails", server + "; exit 3", "exit status 3"},
		{"it never says it is ready", "exec >/dev/null 2>&1; " + server + "; wait", "it was still starting after 1s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, start := scenarioRepo(t, scenariosLine("touch ran", tt.environment))
			code, stdout, _ := scenarios(t, repo, "--start-timeout", "1s", start)
			want := "scenarios: failed: `scenarios` unchanged since " + start[:12] + ", but the environment did not start: " + tt.why + "; the scenarios were not run\n"
			if code != 1 || stdout != want {
				t.Errorf("exit %d, %q; want %q", code, stdout, want)
			}
			gone(t, filepath.Join(repo, "server.pid"))
			if _, err := os.Stat(filepath.Join(repo, "ran")); err == nil {
				t.Error("the run command ran")
			}
		})
	}
}

func TestScenariosInterrupted(t *testing.T) {
	// The signal comes once the shell has become the sleep: a process that is being
	// forked as the group is told to stop can miss it, and has to be killed.
	interrupted := func(signal string) string {
		return "echo $$ > run.pid; (sleep 0.3; kill -" + signal + " $PPID) & exec sleep 300 >/dev/null 2>&1"
	}
	for _, tt := range []struct{ name, run, environment string }{
		{"while the scenarios run", interrupted("TERM"), server},
		{"by a hangup", interrupted("HUP"), server},
		{"by a quit", interrupted("QUIT"), server},
		{"while the environment starts", "touch ran", server + "; " + interrupted("TERM")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if strings.Contains(tt.run, "-HUP") && signal.Ignored(syscall.SIGHUP) {
				t.Skip("hangups are ignored here, as under nohup")
			}
			repo, start := scenarioRepo(t, scenariosLine(tt.run, tt.environment))
			began := time.Now()
			if code, stdout, stderr := scenarios(t, repo, start); code != 130 || stdout != "" || !strings.Contains(stderr, "interrupted") {
				t.Errorf("exit %d, %q, %q", code, stdout, stderr)
			}
			if took := time.Since(began); took >= stopGrace {
				t.Errorf("took %s, so something was killed and not stopped", took)
			}
			gone(t, filepath.Join(repo, "server.pid"))
			gone(t, filepath.Join(repo, "run.pid"))
			if _, err := os.Stat(filepath.Join(repo, "ran")); err == nil {
				t.Error("the run command ran")
			}
		})
	}
}

func TestScenariosStopsWhatTheRunCommandLeaves(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine(server, "none"))
	if code, stdout, stderr := scenarios(t, repo, start); code != 0 {
		t.Errorf("exit %d, %q, %q", code, stdout, stderr)
	}
	gone(t, filepath.Join(repo, "server.pid"))
}

// Someone chose what the scenario says now, and it was not its writer.
func TestScenariosConflictInTheFolder(t *testing.T) {
	repo, _ := scenarioRepo(t, scenariosLine("true", "none"))
	commitFiles(t, repo, "scenarios/a", "from the writer\n")
	start := gitOut(t, repo, "rev-parse", "HEAD")
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, "scenarios/a", "from main\n")
	gitOut(t, repo, "switch", "-q", "work")
	gitOut(t, repo, "merge", "-q", "-s", "ours", "-m", "merge main", "main")
	wantScenarios(t, repo, start, 1, "scenarios: failed: 1 file in `scenarios` changed since "+start[:12]+"; nothing was run\n  scenarios/a\n")
}

// A line that names the wrong folder must not read as a check that was made.
func TestScenariosWithoutFiles(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(scenariosLine("true", "none")))
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "code.go", "x")
	wantScenarios(t, repo, gitOut(t, repo, "rev-parse", "HEAD"), 0, "scenarios: passed: no files in `scenarios` to compare, and `true` passed\n")
}

// Git shows no change behind a link, and the commands would follow it.
func TestScenariosFolderIsNotAFolder(t *testing.T) {
	for _, tt := range []struct{ name, folder, link, want string }{
		{"a link", "scenarios", "scenarios", "scenarios is a symbolic link, which is not followed"},
		{"below a link", "test/scenarios", "test", "test is a symbolic link, which is not followed"},
		{"a file", "other/scenarios/a", "unused", "`other/scenarios/a` is a file, not a folder"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			line := strings.Replace(scenariosLine("true", "none"), "`scenarios`", "`"+tt.folder+"`", 1)
			repo := pinnedRepo(t, "true", pinnedFile(line))
			if err := os.Symlink("other", filepath.Join(repo, tt.link)); err != nil {
				t.Fatal(err)
			}
			commitFiles(t, repo, "other/scenarios/a", "a")
			gitOut(t, repo, "switch", "-q", "-c", "work")
			if code, stdout, stderr := scenarios(t, repo, gitOut(t, repo, "rev-parse", "HEAD")); code != 2 || !strings.Contains(stderr, tt.want) {
				t.Errorf("exit %d, %q, %q", code, stdout, stderr)
			}
		})
	}
}

func TestScenariosFolderBelowASubmodule(t *testing.T) {
	line := strings.Replace(scenariosLine("true", "none"), "`scenarios`", "`test/scenarios`", 1)
	repo := pinnedRepo(t, "true", pinnedFile(line))
	gitOut(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+gitOut(t, repo, "rev-parse", "HEAD")+",test")
	gitOut(t, repo, "commit", "-q", "-m", "submodule")
	gitOut(t, repo, "switch", "-q", "-c", "work")
	if code, stdout, stderr := scenarios(t, repo, gitOut(t, repo, "rev-parse", "HEAD")); code != 2 || !strings.Contains(stderr, "test is a submodule") {
		t.Errorf("exit %d, %q, %q", code, stdout, stderr)
	}
}

// On a disk that ignores letter case, a file in SC is among the scenarios in sc.
// Only the index gets it, so that the test does not depend on the disk.
func TestScenariosFolderInAnotherLetterCase(t *testing.T) {
	for _, tt := range []struct {
		name, folder, mode, path string
		refused                  bool
	}{
		{"the folder", "sc", "100644", "SC/b", true},
		{"deeper", "sc", "100644", "SC/x/b", true},
		{"the parent", "test/sc", "100644", "Test/sc/b", true},
		{"a submodule", "sc", "160000", "SC", true},
		{"a longer name", "sc", "100644", "scx/b", false},
		{"a longer name in another case", "sc", "100644", "SCX/b", false},
		{"below another folder", "sc", "100644", "x/SC/b", false},
		{"beside a nested folder", "test/sc", "100644", "Test/b", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			line := strings.Replace(scenariosLine("true", "none"), "`scenarios`", "`"+tt.folder+"`", 1)
			repo := pinnedRepo(t, "true", pinnedFile(line))
			commitFiles(t, repo, tt.folder+"/a", "a\n")
			gitOut(t, repo, "switch", "-q", "-c", "work")
			start := gitOut(t, repo, "rev-parse", "HEAD")
			object := start
			if tt.mode != "160000" {
				object = gitOut(t, repo, "rev-parse", "HEAD:"+tt.folder+"/a")
			}
			check := func(when string) {
				t.Helper()
				if !tt.refused {
					wantScenarios(t, repo, start, 0, "scenarios: passed: `"+tt.folder+"` unchanged since "+start[:12]+", and `true` passed\n")
					return
				}
				want := `git tracks "` + tt.path + `", which a disk that ignores letter case puts in ` + "`" + tt.folder + "`"
				if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, want) {
					t.Errorf("%s: exit %d, %q, %q; want exit 2 and %q", when, code, stdout, stderr, want)
				}
			}
			gitOut(t, repo, "update-index", "--add", "--cacheinfo", tt.mode+","+object+","+tt.path)
			check("staged")
			gitOut(t, repo, "commit", "-q", "-m", "change")
			check("committed")
			gitOut(t, repo, "update-index", "--force-remove", tt.path)
			check("committed, with its removal staged")
			if tt.refused { // and not reported as a changed scenario, exit 1
				gitOut(t, repo, "update-index", "--force-remove", tt.folder+"/a")
				check("with a scenario removed too")
			}
		})
	}
}

// Renaming the branch's scenarios by hand would be the wrong advice.
func TestScenariosFolderChangedLetterCaseOnTheDefaultBranch(t *testing.T) {
	line := scenariosLine("true", "none")
	repo, start := scenarioRepo(t, line)
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, protocol.File, pinnedFile(strings.Replace(line, "`scenarios`", "`Scenarios`", 1)))
	gitOut(t, repo, "switch", "-q", "work")
	want := "main now has the scenarios in `Scenarios`, not `scenarios`; merge main into the branch first"
	if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, want) {
		t.Errorf("exit %d, %q, %q; want exit 2 and %q", code, stdout, stderr, want)
	}
}

// These change how git reads a path, and git sets them for an alias.
func TestScenariosIgnoresPathspecVariables(t *testing.T) {
	for _, name := range []string{"GIT_LITERAL_PATHSPECS", "GIT_ICASE_PATHSPECS", "GIT_GLOB_PATHSPECS"} {
		t.Run(name, func(t *testing.T) {
			repo, start := scenarioRepo(t, scenariosLine("true", "none"))
			commitFiles(t, repo, "scenarios/a", "weaker\n")
			t.Setenv(name, "1")
			wantScenarios(t, repo, start, 1, "scenarios: failed: 1 file in `scenarios` changed since "+start[:12]+"; nothing was run\n  scenarios/a\n")
		})
	}
}

// The commits that hold the expected scenarios need an author, and a CI machine
// may have none configured.
func TestScenariosWithoutAGitIdentity(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[user]\n\tuseConfigOnly = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
}

// A shallow clone may lack the commit where the branch and main last met. What
// main brought must not then be blamed on the branch.
func TestScenariosInAShallowClone(t *testing.T) {
	for _, tt := range []struct {
		name  string
		later int    // commits on main since the branch merged it
		depth string // the branch has two commits, that merge, then the given commit
		want  string // empty for a pass
	}{
		{"the given commit is not there", 3, "2", "does not have"},
		{"the given commit is not joined to HEAD", 3, "3", "does not show whether"},
		{"HEAD is not joined to main", 4, "4", "lacks the history"},
		{"the given commit is not joined to main", 3, "4", "lacks the history"},
		{"all is there", 3, "5", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, start := scenarioRepo(t, scenariosLine("true", "none"))
			gitOut(t, repo, "switch", "-q", "main")
			commitFiles(t, repo, "scenarios/a", "from main\n")
			gitOut(t, repo, "switch", "-q", "work")
			gitOut(t, repo, "merge", "-q", "-m", "merge main", "main")
			commitFiles(t, repo, "code.go", "1")
			commitFiles(t, repo, "code.go", "2")
			gitOut(t, repo, "switch", "-q", "main")
			for i := range tt.later {
				commitFiles(t, repo, "code.txt", strconv.Itoa(i))
			}
			gitOut(t, repo, "switch", "-q", "work")

			clone := filepath.Join(t.TempDir(), "clone")
			gitOut(t, repo, "clone", "-q", "--no-single-branch", "--depth", tt.depth, "file://"+repo, clone)
			gitOut(t, clone, "remote", "set-head", "origin", "main")
			if tt.depth == "3" { // the clone does not have it yet
				gitOut(t, clone, "fetch", "-q", "--depth", "1", "origin", start)
			}
			if gitOut(t, clone, "rev-parse", "--is-shallow-repository") != "true" {
				t.Fatal("the clone is not shallow")
			}
			if tt.want != "" {
				if code, stdout, stderr := scenarios(t, clone, start); code != 2 || stdout != "" || !strings.Contains(stderr, tt.want) || !strings.Contains(stderr, "`git fetch --unshallow`") {
					t.Errorf("exit %d, %q, %q", code, stdout, stderr)
				}
				gitOut(t, clone, "fetch", "-q", "--unshallow")
			}
			wantScenarios(t, clone, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
		})
	}
}

// HEAD holds all of main here, so only the join between the given commit and main
// is cut off: main merged a long branch that the given commit left early.
func TestScenariosInAShallowCloneOfALongBranch(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(scenariosLine("true", "none")))
	commitFiles(t, repo, "scenarios/a", "a\n")
	gitOut(t, repo, "switch", "-q", "-c", "long")
	commitFiles(t, repo, "scenarios/a", "0")
	gitOut(t, repo, "branch", "work")
	for i := range 5 {
		commitFiles(t, repo, "scenarios/a", strconv.Itoa(i+1))
	}
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, "code.txt", "main")
	gitOut(t, repo, "merge", "-q", "-m", "merge long", "long")
	gitOut(t, repo, "switch", "-q", "work")
	commitFiles(t, repo, "scenarios/new", "new\n")
	start := gitOut(t, repo, "rev-parse", "HEAD")
	gitOut(t, repo, "merge", "-q", "-m", "merge main", "main")

	clone := filepath.Join(t.TempDir(), "clone")
	gitOut(t, repo, "clone", "-q", "--no-single-branch", "--depth", "5", "file://"+repo, clone)
	gitOut(t, clone, "remote", "set-head", "origin", "main")
	if code, stdout, stderr := scenarios(t, clone, start); code != 2 || stdout != "" || !strings.Contains(stderr, "lacks the history") {
		t.Errorf("exit %d, %q, %q", code, stdout, stderr)
	}
	gitOut(t, clone, "fetch", "-q", "--unshallow")
	wantScenarios(t, clone, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
}

// The line is main's, so it can name a folder other than the one that holds the
// scenarios on the branch.
func TestScenariosFolderMovedOnTheDefaultBranch(t *testing.T) {
	for _, tt := range []struct{ name, file string }{
		{"to a new one", "code.go"},
		{"to one the branch has too", "moved/readme"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			line := scenariosLine("true", "none")
			repo, _ := scenarioRepo(t, line)
			commitFiles(t, repo, tt.file, "x")
			start := gitOut(t, repo, "rev-parse", "HEAD")
			commitFiles(t, repo, "scenarios/a", "weaker\n")
			gitOut(t, repo, "switch", "-q", "main")
			gitOut(t, repo, "mv", "scenarios", "moved")
			commitFiles(t, repo, protocol.File, pinnedFile(strings.Replace(line, "`scenarios`", "`moved`", 1)))
			gitOut(t, repo, "switch", "-q", "work")
			want := "main now has the scenarios in `moved`, not `scenarios`; merge main into the branch first"
			if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, want) {
				t.Errorf("exit %d, %q, %q", code, stdout, stderr)
			}
			// The branch's own copy of the line does not count.
			gitOut(t, repo, "switch", "-q", "-c", "own-line")
			commitFiles(t, repo, protocol.File, pinnedFile(strings.Replace(line, "`scenarios`", "`moved`", 1)))
			if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, want) {
				t.Errorf("with its own line: exit %d, %q, %q", code, stdout, stderr)
			}
			gitOut(t, repo, "switch", "-q", "work")
			gitOut(t, repo, "-c", "merge.directoryRenames=true", "merge", "-q", "-m", "merge main", "main")
			wantScenarios(t, repo, start, 1, "scenarios: failed: 1 file in `moved` changed since "+start[:12]+"; nothing was run\n  moved/a\n")
		})
	}
}

// The branch started before main had a line that could be read.
func TestScenariosAdoptedWhileTheBranchWasOpen(t *testing.T) {
	for name, before := range map[string]string{"no line": "", "not valid": "- **Scenarios:** in `scenarios`\n"} {
		t.Run(name, func(t *testing.T) {
			repo, start := scenarioRepo(t, before)
			gitOut(t, repo, "switch", "-q", "main")
			commitFiles(t, repo, protocol.File, pinnedFile(scenariosLine("true", "none")))
			gitOut(t, repo, "switch", "-q", "work")
			wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
		})
	}
	// A link may have led to a line.
	t.Run("behind a link", func(t *testing.T) {
		line := scenariosLine("true", "none")
		repo := pinnedRepo(t, "true", "")
		if err := os.Symlink("other", filepath.Join(repo, "docs")); err != nil {
			t.Fatal(err)
		}
		commitFiles(t, repo, "other/agent-protocol.md", pinnedFile(line), "scenarios/a", "a\n")
		gitOut(t, repo, "switch", "-q", "-c", "work")
		commitFiles(t, repo, "code.go", "x")
		start := gitOut(t, repo, "rev-parse", "HEAD")
		gitOut(t, repo, "switch", "-q", "main")
		gitOut(t, repo, "rm", "-q", "docs")
		commitFiles(t, repo, protocol.File, pinnedFile(line))
		gitOut(t, repo, "switch", "-q", "work")
		if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, "docs is a symbolic link, which is not followed; merge main into the branch first") {
			t.Errorf("exit %d, %q, %q", code, stdout, stderr)
		}
		gitOut(t, repo, "merge", "-q", "-m", "merge main", "main")
		wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
	})
}

func TestScenariosSetsCI(t *testing.T) {
	for _, tt := range []struct {
		name, ci, want string
		set            bool
	}{
		{"unset", "", "1", false},
		{"set", "woodpecker", "woodpecker", true},
		{"set and empty", "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CI", tt.ci) // also puts it back after the test
			if !tt.set {
				if err := os.Unsetenv("CI"); err != nil {
					t.Fatal(err)
				}
			}
			// For the start command as well as the run command.
			check := `test "${CI-unset}" = "` + tt.want + `"`
			repo, start := scenarioRepo(t, scenariosLine(check, check))
			if code, stdout, stderr := scenarios(t, repo, start); code != 0 {
				t.Errorf("exit %d, %q, %q", code, stdout, stderr)
			}
		})
	}
}

// Not "no line": the file is there for whoever follows the link.
func TestScenariosProtocolFileBelowALink(t *testing.T) {
	repo, _ := scenarioRepo(t, scenariosLine("exit 7", "none"))
	gitOut(t, repo, "switch", "-q", "main")
	gitOut(t, repo, "mv", "docs", "other")
	if err := os.Symlink("other", filepath.Join(repo, "docs")); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "link")
	if code, stdout, stderr := scenarios(t, repo, gitOut(t, repo, "rev-parse", "HEAD")); code != 2 || !strings.Contains(stderr, "docs is a symbolic link") {
		t.Errorf("exit %d, %q, %q", code, stdout, stderr)
	}
}

// Git can be told not to look at a file, and then reports no change to it.
func TestScenariosGitDoesNotCheck(t *testing.T) {
	for _, tt := range []struct {
		name         string
		hide, unhide []string
	}{
		{"left out by a sparse checkout", []string{"sparse-checkout", "set", "docs"}, []string{"sparse-checkout", "disable"}},
		{"assumed unchanged", []string{"update-index", "--assume-unchanged", "scenarios/a"}, []string{"update-index", "--no-assume-unchanged", "scenarios/a"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, start := scenarioRepo(t, scenariosLine("true", "none"))
			gitOut(t, repo, tt.hide...)
			code, stdout, stderr := scenarios(t, repo, start)
			if remedy := "`git " + strings.Join(tt.unhide[:2], " ") + "`"; code != 2 || !strings.Contains(stderr, `"scenarios/a"`) || !strings.Contains(stderr, remedy) {
				t.Errorf("exit %d, %q, %q; want exit 2 and %s", code, stdout, stderr, remedy)
			}
			gitOut(t, repo, tt.unhide...)
			wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
		})
	}
}

// Git takes a branch's name before a short SHA, and a branch can move.
func TestScenariosRefusesABranchNamedLikeASHA(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	name := "abcdef1"
	if strings.HasPrefix(start, name) {
		name = "abcdef2"
	}
	gitOut(t, repo, "branch", name)
	if code, _, stderr := scenarios(t, repo, name); code != 2 || !strings.Contains(stderr, "names a branch or tag, not a commit") {
		t.Errorf("exit %d, %q", code, stderr)
	}
}

func TestScenariosErrors(t *testing.T) {
	repo, start := scenarioRepo(t, "- **Scenarios:** in `scenarios`\n")
	for _, tt := range []struct {
		args []string
		want string
	}{
		{nil, "usage: doneness scenarios"},
		{[]string{start, start}, "usage: doneness scenarios"},
		{[]string{"--start-timeout", "0s", start}, "--start-timeout must be more than 0"},
		{[]string{"HEAD"}, `"HEAD" is not a commit SHA`},
		{[]string{strings.Repeat("0", 40)}, strings.Repeat("0", 40)},
		{[]string{start}, "**Scenarios:** must be folder: "},
	} {
		if code, stdout, stderr := scenarios(t, repo, tt.args...); code != 2 || stdout != "" || !strings.Contains(stderr, tt.want) {
			t.Errorf("scenarios %v: exit %d, %q, %q; want exit 2 and %q", tt.args, code, stdout, stderr, tt.want)
		}
	}
}

// Without its default branch, an origin's own line cannot be read, and the
// local branch may be behind.
func TestScenariosNeedsTheDefaultBranch(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	gitOut(t, repo, "remote", "add", "origin", "https://example.invalid/x.git")
	if code, _, stderr := scenarios(t, repo, start); code != 2 || !strings.Contains(stderr, "git remote set-head origin --auto") {
		t.Errorf("exit %d, %q", code, stderr)
	}
}

// The advice has to work where it is needed.
func TestScenariosAdviceToFindTheDefaultBranch(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		setUp      func(t *testing.T, repo string) string
		advice     [][]string
	}{
		{
			"in a single-branch clone",
			"run `git remote set-head origin --auto`, in a single-branch clone after `git remote set-branches origin '*'` and `git fetch origin`",
			func(t *testing.T, repo string) string {
				gitOut(t, repo, "switch", "-q", "main") // origin's default branch
				clone := filepath.Join(t.TempDir(), "clone")
				gitOut(t, repo, "clone", "-q", "--single-branch", "--branch", "work", "file://"+repo, clone)
				return clone
			},
			[][]string{{"remote", "set-branches", "origin", "*"}, {"fetch", "-q", "origin"}, {"remote", "set-head", "origin", "--auto"}},
		},
		{
			"without an origin",
			"name a local branch with `git config init.defaultBranch <branch>`",
			func(t *testing.T, repo string) string {
				gitOut(t, repo, "branch", "-m", "main", "trunk")
				return repo
			},
			[][]string{{"config", "init.defaultBranch", "trunk"}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, start := scenarioRepo(t, scenariosLine("true", "none"))
			repo = tt.setUp(t, repo)
			if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("exit %d, %q, %q; want %q", code, stdout, stderr, tt.want)
			}
			for _, args := range tt.advice {
				gitOut(t, repo, args...)
			}
			wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
		})
	}
}

// Beside a remote with another name, the local default branch may be behind, and
// its old line, or its lack of one, would let a changed scenario pass.
func TestScenariosNeedsARemoteNamedOrigin(t *testing.T) {
	line := scenariosLine("true", "none")
	moved := pinnedFile(strings.Replace(line, "`scenarios`", "`specs`", 1))
	for _, tt := range []struct {
		name, before string
		clone        []string // further arguments
		main         []string // files main gets, which the branch then merges
		weaker       string   // a scenario that the branch then changes
		folder       string
	}{
		{name: "with a local main", before: line},
		{name: "in a single-branch clone", before: line, clone: []string{"--single-branch", "--branch", "work"}},
		{"after the folder moved", line, nil, []string{protocol.File, moved, "specs/a", "a\n"}, "specs/a", "specs"},
		{"after the line was added", "", nil, []string{protocol.File, pinnedFile(line)}, "scenarios/a", "scenarios"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upstream, start := scenarioRepo(t, tt.before)
			gitOut(t, upstream, "switch", "-q", "main")
			repo := filepath.Join(t.TempDir(), "clone")
			gitOut(t, upstream, slices.Concat([]string{"clone", "-q", "--origin", "upstream"}, tt.clone, []string{"file://" + upstream, repo})...)
			gitOut(t, repo, "switch", "-q", "work")
			if tt.main != nil {
				commitFiles(t, upstream, tt.main...)
				gitOut(t, repo, "pull", "-q", "--no-rebase", "--no-edit", "upstream", "main")
				commitFiles(t, repo, tt.weaker, "weaker\n")
			}
			want := "no remote here is named origin, so the local default branch may be behind; " +
				"run `git remote rename <remote> origin` for the remote that has the default branch"
			if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, want) {
				t.Errorf("exit %d, %q, %q; want %q", code, stdout, stderr, want)
			}

			gitOut(t, repo, "remote", "rename", "upstream", "origin")
			if tt.clone != nil {
				if code, stdout, stderr := scenarios(t, repo, start); code != 2 || stdout != "" || !strings.Contains(stderr, "in a single-branch clone after") {
					t.Errorf("renamed: exit %d, %q, %q", code, stdout, stderr)
				}
				gitOut(t, repo, "remote", "set-branches", "origin", "*")
				gitOut(t, repo, "fetch", "-q", "origin")
				gitOut(t, repo, "remote", "set-head", "origin", "--auto")
			}
			if tt.main != nil {
				wantScenarios(t, repo, start, 1, "scenarios: failed: 1 file in `"+tt.folder+"` changed since "+start[:12]+"; nothing was run\n  "+tt.weaker+"\n")
				return
			}
			wantScenarios(t, repo, start, 0, "scenarios: passed: `scenarios` unchanged since "+start[:12]+", and `true` passed\n")
		})
	}
}

// Once the default branch holds HEAD, every change looks like a merged one.
func TestScenariosOnTheDefaultBranch(t *testing.T) {
	repo, start := scenarioRepo(t, scenariosLine("true", "none"))
	commitFiles(t, repo, "scenarios/a", "weaker\n")
	gitOut(t, repo, "branch", "-f", "main", "work")
	head := gitOut(t, repo, "rev-parse", "HEAD")
	want := "main already holds HEAD, so the branch's changes cannot be told from merged ones; " +
		"if the branch has no commit of its own, as after a fast-forward, run `doneness scenarios " + head[:12] + "`"
	if code, _, stderr := scenarios(t, repo, start); code != 2 || !strings.Contains(stderr, want) {
		t.Errorf("exit %d, %q; want %q", code, stderr, want)
	}
	wantScenarios(t, repo, head[:12], 0, "scenarios: passed: `scenarios` unchanged since "+head[:12]+", and `true` passed\n")
}
