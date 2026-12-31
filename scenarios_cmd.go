package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/protocol"
)

// stopGrace is how long what a command left running gets after SIGTERM before
// SIGKILL.
var stopGrace = 10 * time.Second

// runScenarios is `doneness scenarios <sha>`: are the acceptance scenarios as
// they were at <sha>, and do they pass? Exit status: 0 passed or not used,
// 1 failed, 2 error, 130 interrupted.
func runScenarios(args []string) error {
	fl := newFlags("doneness scenarios", "usage: doneness scenarios [flags] <sha>\n\n"+
		"Checks that the branch left the acceptance scenarios as they were at <sha>, the\n"+
		"commit its implementer started from, then runs them. The scenarios folder, the run\n"+
		"command and the environment they need come from the **"+protocol.Scenarios+":** line of\n"+
		protocol.File+" on the default branch, so a change cannot set its own rules.\n"+
		"Changes that came from merging the default branch do not count.\n"+
		"Prints the result on stdout, and what the commands print on stderr.\n"+
		"Exit status: 0 passed, or there is no such line; 1 failed; 2 error; 130 interrupted.\n\nflags:")
	startTimeout := fl.Duration("start-timeout", 2*time.Minute, "how long the environment's start command may take")
	if done, err := parse(fl, args, 1); done {
		return err
	}
	if fl.NArg() == 0 {
		fl.Usage()
		return exitCode(2)
	}
	if *startTimeout <= 0 {
		fmt.Fprintln(os.Stderr, "scenarios: --start-timeout must be more than 0")
		return exitCode(2)
	}
	ctx, stop := signalContext(0)
	defer stop()
	// Ctrl-\ and a closed terminal must not leave the environment running either.
	more := []os.Signal{syscall.SIGQUIT}
	if !signal.Ignored(syscall.SIGHUP) {
		more = append(more, syscall.SIGHUP)
	}
	ctx, stopMore := signal.NotifyContext(ctx, more...)
	defer stopMore()
	root, err := plainRoot(ctx, "scenarios")
	if err != nil {
		return err
	}
	passed, result, err := checkScenarios(ctx, root, fl.Arg(0), *startTimeout)
	if ctx.Err() != nil {
		fmt.Fprintln(os.Stderr, "scenarios: interrupted")
		return exitCode(130)
	}
	if err == nil {
		_, err = io.WriteString(os.Stdout, "scenarios: "+result)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "scenarios:", err)
		return exitCode(2)
	}
	if !passed {
		return exitCode(1)
	}
	return nil
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// checkScenarios returns the result as text: one line, then any changed files.
func checkScenarios(ctx context.Context, root, sha string, startTimeout time.Duration) (passed bool, result string, err error) {
	// Not a branch or HEAD, which move with the work that is being checked.
	if !shaRe.MatchString(sha) {
		return false, "", fmt.Errorf("%q is not a commit SHA", sha)
	}
	start, err := gitIn(ctx, root, "rev-parse", "--verify", sha+"^{commit}")
	if err != nil {
		if shallow, _ := isShallow(ctx, root); shallow {
			return false, "", fmt.Errorf("this shallow clone does not have %s; run `git fetch --unshallow`", shortTree(sha))
		}
		return false, "", fmt.Errorf("%s: %w", sha, err)
	}
	if !strings.HasPrefix(start, sha) {
		return false, "", fmt.Errorf("%q names a branch or tag, not a commit", sha)
	}
	head, err := gitIn(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return false, "", err
	}
	branch, def, err := defaultCommit(ctx, root)
	if err != nil {
		return false, "", err
	}
	text, err := protocolAt(ctx, root, def)
	if err != nil {
		return false, "", err
	}
	setup, err := protocol.ReadScenarios(text)
	if err != nil {
		return false, "", fmt.Errorf("on %s, %w", branch, err)
	}
	if setup == nil {
		return true, fmt.Sprintf("not used: %s on %s has no **%s:** line; nothing was checked\n", protocol.File, branch, protocol.Scenarios), nil
	}

	if ok, err := isAncestor(ctx, root, start, head); err != nil {
		return false, "", err
	} else if !ok {
		if shallow, err := isShallow(ctx, root); err != nil {
			return false, "", err
		} else if shallow {
			return false, "", fmt.Errorf("this shallow clone does not show whether %s is an ancestor of HEAD; run `git fetch --unshallow`", shortTree(start))
		}
		return false, fmt.Sprintf("failed: %s is not an ancestor of HEAD, so the scenarios cannot be compared; nothing was run\n", shortTree(start)), nil
	}
	if start != head {
		if merged, err := isAncestor(ctx, root, head, def); err != nil {
			return false, "", err
		} else if merged {
			return false, "", fmt.Errorf("%s already holds HEAD, so the branch's changes cannot be told from merged ones; "+
				"if the branch has no commit of its own, as after a fast-forward, run `doneness scenarios %s`", branch, shortTree(head))
		}
	}
	// First, since it is what finds that the branch has an older line.
	changed, err := changedScenarios(ctx, root, setup.Folder, start, head, branch, def)
	if err != nil {
		return false, "", err
	}
	if err := oneLetterCase(ctx, root, head, setup.Folder); err != nil {
		return false, "", err
	}
	if n := len(changed); n > 0 {
		files := "files"
		if n == 1 {
			files = "file"
		}
		return false, fmt.Sprintf("failed: %d %s in `%s` changed since %s; nothing was run\n", n, files, setup.Folder, shortTree(start)) + pathList(changed), nil
	}

	unchanged := fmt.Sprintf("`%s` unchanged since %s, ", setup.Folder, shortTree(start))
	switch mode, err := modeAt(ctx, root, head, setup.Folder); {
	case err != nil:
		return false, "", err
	case mode == "": // none written yet, or the line names the wrong folder
		unchanged = fmt.Sprintf("no files in `%s` to compare, ", setup.Folder)
	case mode != "040000":
		return false, "", fmt.Errorf("`%s` is a file, not a folder", setup.Folder)
	}
	if setup.Environment != "" {
		stop, err := startEnvironment(ctx, root, setup.Environment, startTimeout)
		defer stop()
		if err != nil {
			return false, fmt.Sprintf("failed: %sbut the environment did not start: %v; the scenarios were not run\n", unchanged, err), nil
		}
	}
	if err := runInGroup(ctx, root, setup.Run); err != nil {
		return false, fmt.Sprintf("failed: %sbut `%s` failed: %v\n", unchanged, setup.Run, err), nil
	}
	return true, fmt.Sprintf("passed: %sand `%s` passed\n", unchanged, setup.Run), nil
}

// defaultCommit is the default branch and its commit.
func defaultCommit(ctx context.Context, root string) (branch, commit string, err error) {
	_, noOrigin := gitIn(ctx, root, "remote", "get-url", "origin")
	if noOrigin != nil {
		if remotes, err := gitIn(ctx, root, "remote"); err != nil {
			return "", "", err
		} else if remotes != "" {
			return "", "", errors.New("no remote here is named origin, so the local default branch may be behind; " +
				"run `git remote rename <remote> origin` for the remote that has the default branch")
		}
	}
	branch, ok := gate.DefaultBranch(ctx, root)
	if !ok && noOrigin != nil {
		return "", "", errors.New("the default branch is not known here; name a local branch with `git config init.defaultBranch <branch>`")
	}
	// Git says remotes/origin/main when there is also a local branch origin/main.
	if !ok || noOrigin == nil && !strings.HasPrefix(strings.TrimPrefix(branch, "remotes/"), "origin/") { // the local one may be behind
		return "", "", errors.New("the default branch is not known here; run `git remote set-head origin --auto`, " +
			"in a single-branch clone after `git remote set-branches origin '*'` and `git fetch origin`")
	}
	commit, err = gitIn(ctx, root, "rev-parse", "--verify", branch+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("the default branch, %s: %w", branch, err)
	}
	return branch, commit, nil
}

func isAncestor(ctx context.Context, root, a, b string) (bool, error) {
	_, err := gitIn(ctx, root, "merge-base", "--is-ancestor", a, b)
	if exitStatus(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

func isShallow(ctx context.Context, root string) (bool, error) {
	out, err := gitIn(ctx, root, "rev-parse", "--is-shallow-repository")
	return out == "true", err
}

// seesMergeBases is an error when the clone is shallow and may lack a merge base
// of a and b. What came from it would look like the branch's own change.
func seesMergeBases(ctx context.Context, root, a, b string) error {
	shallow, err := isShallow(ctx, root)
	if err != nil || !shallow {
		return err
	}
	// Where the history is cut off, a commit has no parents. One that both sides
	// have hides nothing.
	cut, err := gitIn(ctx, root, "rev-list", "--max-parents=0", a+"..."+b)
	if err != nil {
		return err
	}
	if cut != "" {
		return errors.New("this shallow clone lacks the history that the scenarios are compared with; run `git fetch --unshallow`")
	}
	return nil
}

func exitStatus(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 0
}

// oneLetterCase is an error when commit or the index holds a path that is in
// folder only where letter case is ignored. Such a disk puts it among the
// scenarios, and git does not compare it with them. It is an error on every disk,
// so that CI and a Mac agree.
func oneLetterCase(ctx context.Context, root, commit, folder string) error {
	committed, err := gitRaw(ctx, root, "ls-tree", "-r", "-z", "--name-only", "--full-tree", commit)
	if err != nil {
		return err
	}
	staged, err := gitRaw(ctx, root, "ls-files", "-z")
	if err != nil {
		return err
	}
	depth := strings.Count(folder, "/") + 1
	for _, file := range nulFields(committed + staged) {
		parts := strings.Split(file, "/")
		if top := strings.Join(parts[:min(depth, len(parts))], "/"); top != folder && strings.EqualFold(top, folder) {
			return fmt.Errorf("git tracks %q, which a disk that ignores letter case puts in `%s`; rename or remove it", file, folder)
		}
	}
	return nil
}

// changedScenarios lists the files in folder that are not what start holds with
// the changes of branch, the default one at def, merged in as far as head has them.
func changedScenarios(ctx context.Context, root, folder, start, head, branch, def string) ([]string, error) {
	if err := seesMergeBases(ctx, root, head, def); err != nil {
		return nil, err
	}
	bases, err := gitIn(ctx, root, "merge-base", "--all", head, def)
	if err != nil && exitStatus(err) != 1 { // 1: none
		return nil, err
	}
	expected := start
	for _, base := range strings.Fields(bases) {
		// Head may still have the scenarios where base's line says, and a change to
		// them there would go unseen. A line that is not valid named no folder.
		text, err := protocolAt(ctx, root, base)
		if err != nil {
			return nil, fmt.Errorf("%w; merge %s into the branch first", err, branch)
		}
		if old, err := protocol.ReadScenarios(text); err == nil && old != nil && old.Folder != folder {
			return nil, fmt.Errorf("%s now has the scenarios in `%s`, not `%s`; merge %s into the branch first", branch, folder, old.Folder, branch)
		}
		if err := seesMergeBases(ctx, root, expected, base); err != nil {
			return nil, err
		}
		// A conflict leaves its files marked in the tree, so a conflict in folder
		// counts as a change, however the branch resolved it.
		out, err := gitRaw(ctx, root, "merge-tree", "--write-tree", "--allow-unrelated-histories", "--no-messages", expected, base)
		if err != nil && exitStatus(err) != 1 {
			return nil, fmt.Errorf("%w\n(this needs git 2.38 or later)", err)
		}
		tree, _, _ := strings.Cut(out, "\n")
		// The next merge needs a commit to start from. No ref ever names it.
		if expected, err = gitIn(ctx, root, "-c", "user.name=doneness", "-c", "user.email=doneness@localhost",
			"commit-tree", "-p", expected, "-p", base, "-m", "expected scenarios", tree); err != nil {
			return nil, err
		}
	}
	inFolder := ":(literal)" + folder
	out, err := gitRaw(ctx, root, "diff-tree", "-r", "-z", "--name-only", "--no-renames", "--ignore-submodules=none", expected, head, "--", inFolder)
	if err != nil {
		return nil, err
	}
	changed := nulFields(out)

	// The run command reads the work tree, so what is not committed counts too.
	out, err = gitRaw(ctx, root, "status", "--porcelain", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=none", "--", inFolder)
	if err != nil {
		return nil, err
	}
	for _, entry := range nulFields(out) {
		changed = append(changed, entry[3:]) // after "XY "
	}
	if len(changed) > 0 {
		slices.Sort(changed)
		return slices.Compact(changed), nil
	}
	// Status is silent about a file it was told to leave alone, even one that a
	// sparse checkout left out of the work tree.
	out, err = gitRaw(ctx, root, "ls-files", "-v", "-z", "--", inFolder)
	if err != nil {
		return nil, err
	}
	for _, entry := range nulFields(out) {
		if tag, file, _ := strings.Cut(entry, " "); tag != "H" {
			return nil, fmt.Errorf("git does not check %q for changes here; run `git sparse-checkout disable`, or `git update-index --no-assume-unchanged` on the file", file)
		}
	}
	return nil, nil
}

func nulFields(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

// startEnvironment runs command, which exits 0 once what it started is ready.
// stop ends all that it left running, and is never nil.
func startEnvironment(ctx context.Context, root, command string, timeout time.Duration) (stop func(), err error) {
	g, err := startGroup(root, command)
	if err != nil {
		return func() {}, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err = g.wait(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("it was still starting after %s", timeout)
	}
	if syscall.Kill(-g.id, 0) != nil { // nothing left, so the ID may soon be another group's
		return func() {}, err
	}
	return g.stop, err
}

// runInGroup runs command, and ends anything it leaves running.
func runInGroup(ctx context.Context, root, command string) error {
	g, err := startGroup(root, command)
	if err != nil {
		return err
	}
	defer g.stop()
	return g.wait(ctx)
}

// group is a shell command in a process group of its own.
type group struct {
	id   int
	done chan error
}

// startGroup starts command as the gate starts its check: with sh, at the
// repository's root, with CI=1 unless it is set, and with no input.
func startGroup(root, command string) (*group, error) {
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = root
	cmd.Env = os.Environ()
	if _, ok := os.LookupEnv("CI"); !ok {
		cmd.Env = append(cmd.Env, "CI=1")
	}
	// A file and not a pipe, so that what is left running does not hold up Wait.
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	g := &group{id: cmd.Process.Pid, done: make(chan error, 1)}
	go func() { g.done <- cmd.Wait() }()
	return g, nil
}

// wait returns how the command itself ended, or ctx's error if that ends first.
func (g *group) wait(ctx context.Context) error {
	select {
	case err := <-g.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stop ends every process in the group.
func (g *group) stop() {
	_ = syscall.Kill(-g.id, syscall.SIGTERM)
	for deadline := time.Now().Add(stopGrace); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(-g.id, 0) != nil { // none left
			return
		}
	}
	_ = syscall.Kill(-g.id, syscall.SIGKILL)
}
