package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/leak"
	"github.com/extremenelson/doneness/internal/protocol"
)

// Tests replace these.
var (
	runningVersion   = gate.Version
	latestReleaseURL = "https://api.github.com/repos/extremenelson/doneness/releases/latest"
	gitWait          = 5 * time.Second // for git to stop when told to, and then for its output to end
)

// warnPin warns when the protocol file at root pins another doneness than this
// one. It never changes the result: the pin is a declaration, not a gate.
func warnPin(root string) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(protocol.File)))
	if err != nil {
		return // no file pins nothing, and the gate reports one it cannot read
	}
	if w := protocol.PinWarning(b, runningVersion()); w != "" {
		fmt.Fprintln(os.Stderr, "doneness: warning:", w)
	}
}

// runUpgrade is `doneness upgrade`: move this repository's harness pin on a new
// branch, in one local commit. Exit status: 0 done or already pinned, 2 refused
// or failed, with the repository as it was.
func runUpgrade(args []string) error {
	fl := newFlags("doneness upgrade", "usage: doneness upgrade [flags] [<version>]\n\n"+
		"Changes the **"+protocol.HarnessVersion+":** line of "+protocol.File+" to <version>, or to\n"+
		"the latest GitHub release, in one commit on a new branch. The branch starts at the\n"+
		"protocol's target branch (origin's copy as last fetched, else the local one), or at\n"+
		"the current commit if the protocol names none. It is not checked out, and nothing\n"+
		"is pushed or installed. Flags go before the version.\n"+
		"Exit status: 0 committed or already pinned, 2 error, with nothing changed.\n\nflags:")
	bead := fl.String("bead", "", "bead ID for the commit subject; required where the protocol's commit subject names a bead")
	branch := fl.String("branch", "", "name of the new branch (default: chore/harness-<version>, then the bead ID's suffix)")
	if done, err := parse(fl, args, 1); done {
		return err
	}
	ctx, stop := signalContext(0)
	defer stop()
	root, err := plainRoot(ctx, "upgrade")
	if err != nil {
		return err
	}
	if fl.NArg() == 1 && fl.Arg(0) == "" { // an unset shell variable, not a wish for the latest
		fmt.Fprintln(os.Stderr, `upgrade: "" is not a release such as v1.2.3`)
		return exitCode(2)
	}
	if err := upgradePin(ctx, root, fl.Arg(0), *bead, *branch); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade:", err)
		return exitCode(2)
	}
	return nil
}

// plainRoot is repoRoot for a command that runs git with gitIn, which drops
// GIT_DIR and GIT_WORK_TREE. repoRoot heeds them, so the two must agree.
func plainRoot(ctx context.Context, command string) (string, error) {
	root, err := repoRoot(ctx)
	if err != nil {
		return "", err
	}
	if top, err := gitIn(ctx, root, "rev-parse", "--path-format=absolute", "--show-toplevel"); err != nil || top != root {
		fmt.Fprintf(os.Stderr, "%s: GIT_DIR or GIT_WORK_TREE makes %s a work tree that git does not find from there; unset them\n", command, root)
		return "", exitCode(2)
	}
	return root, nil
}

var beadRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*-([A-Za-z0-9]+(?:\.[A-Za-z0-9]+)*)$`)

func upgradePin(ctx context.Context, root, version, bead, branch string) error {
	suffix := ""
	if bead != "" {
		m := beadRe.FindStringSubmatch(bead)
		if m == nil {
			return fmt.Errorf("%q is not a bead ID", bead)
		}
		suffix = "-" + strings.ReplaceAll(m[1], ".", "")
	}

	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(protocol.File)))
	if err != nil {
		if _, herr := gitIn(ctx, root, "cat-file", "-e", "HEAD:"+protocol.File); herr == nil {
			return fmt.Errorf("%w; it is committed, so restore it, or add it to the sparse checkout", err)
		}
		return fmt.Errorf("%w; `doneness adopt` writes the protocol file", err)
	}
	base, err := upgradeBase(ctx, root, protocol.Parse(b).Branch())
	if err != nil {
		return err
	}
	if entry, err := gitIn(ctx, root, "ls-tree", base.commit, "--", protocol.File); err != nil {
		return err
	} else if strings.HasPrefix(entry, "120000 ") {
		return fmt.Errorf("on %s, %s is a symbolic link; change the pin by hand in the file it names", base.name, protocol.File)
	}
	text, err := gitRaw(ctx, root, "show", base.commit+":"+protocol.File)
	if err != nil {
		return err
	}
	if err := protocol.Check(protocol.File, []byte(text)); err != nil {
		return fmt.Errorf("on %s, %w", base.name, err)
	}
	values := protocol.Parse([]byte(text))
	if subject := values[protocol.CommitSubject]; bead == "" && strings.Contains(strings.ToLower(subject), "bead") {
		return fmt.Errorf("pass --bead <id>: the protocol's commit subject names a bead (%q)", subject)
	}

	named := version != ""
	if !named {
		if version, err = latestRelease(ctx); err != nil {
			return err
		}
	}
	if !protocol.IsRelease(version) {
		return fmt.Errorf("%q is not a release such as v1.2.3", version)
	}
	version = "v" + strings.TrimPrefix(version, "v")
	old := values.Pin()
	switch {
	case old == "":
		return fmt.Errorf("%s on %s has no pin to move; add this line to it:\n- **%s:** %s", protocol.File, base.name, protocol.HarnessVersion, version)
	case protocol.SameVersion(old, version):
		fmt.Printf("%s on %s already pins %s; nothing to do.\n", protocol.File, base.name, version)
		return nil
	case !named && protocol.Older(version, old):
		return fmt.Errorf("the latest release, %s, is older than the pin, %s; name it to move back", version, old)
	}
	want, err := protocol.SetPin([]byte(text), version)
	if err != nil {
		return err
	}

	subject := "chore: pin doneness " + version
	if bead != "" {
		subject += " (" + bead + ")"
	}
	if branch == "" {
		branch = "chore/harness-" + version + suffix
	}
	// Prints the name, with @{-1} expanded.
	if branch, err = gitIn(ctx, root, "check-ref-format", "--branch", branch); err != nil {
		return err
	}
	message := fmt.Sprintf("%s\n\nMoves the harness pin in %s from %s to %s.\n", subject, protocol.File, old, version)
	if err := commitPin(ctx, root, branch, base.commit, version, string(want), message); err != nil {
		return err
	}
	fmt.Printf("%s: %s -> %s, committed on the new branch %s, from %s. Nothing was pushed.\n\n"+
		"To check the branch out:\n  git switch %s\n"+
		"To install that version:\n  go install github.com/extremenelson/doneness@%s\n"+
		"For the plugin, see \"Upgrade\" and \"Pin\" in the doneness README.\n",
		protocol.File, old, version, branch, base.name, branch, version)
	return nil
}

type baseCommit struct{ name, commit string }

// upgradeBase is where the new branch starts: the target branch, so that the
// pin change lands without the work of whatever branch is checked out. Without
// a target branch it is the current commit.
func upgradeBase(ctx context.Context, root, target string) (baseCommit, error) {
	if target != "" {
		for _, b := range []struct{ name, ref string }{
			{"origin/" + target, "refs/remotes/origin/" + target}, {target, "refs/heads/" + target},
		} {
			if commit, err := gitIn(ctx, root, "rev-parse", "--verify", "--quiet", b.ref+"^{commit}"); err == nil {
				return baseCommit{b.name, commit}, nil
			}
		}
		return baseCommit{}, fmt.Errorf("the protocol's target branch %q is neither on origin, as last fetched, nor local", target)
	}
	commit, err := gitIn(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
	return baseCommit{"HEAD", commit}, err
}

// commitPin makes the new branch, with one commit on base: the new pin. want is
// the protocol file that commit must hold. It commits in a temporary work tree,
// where the repository's own commit hooks run, and makes the branch last, so no
// failure or hook can disturb the user's checkout or leave a branch behind.
func commitPin(ctx context.Context, root, branch, base, version, want, message string) error {
	// Known before the hooks run; `git branch` below is what enforces it.
	if _, err := gitIn(ctx, root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return fmt.Errorf("the branch %s already exists", branch)
	}

	tmp, err := os.MkdirTemp("", "doneness-upgrade-")
	if err != nil {
		return err
	}
	tree := filepath.Join(tmp, "tree")
	defer func() {
		// Ctrl-C may be why it failed. Forced twice, since git locks a work tree
		// it has not finished making; the error is no news if git never made it.
		_, gitErr := gitIn(context.WithoutCancel(ctx), root, "worktree", "remove", "--force", "--force", tree)
		_, statErr := os.Stat(tree)
		if err := os.RemoveAll(tmp); err != nil || gitErr != nil && statErr == nil {
			fmt.Fprintf(os.Stderr, "upgrade: warning: could not clean up the temporary work tree %s; `git worktree prune` forgets it once it is deleted\n", tree)
		}
	}()
	if _, err := gitIn(ctx, root, "worktree", "add", "--quiet", "--detach", tree, base); err != nil {
		return err
	}

	path := filepath.Join(tree, filepath.FromSlash(protocol.File))
	// The file as checked out, whose line endings may not be the commit's.
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if b, err = protocol.SetPin(b, version); err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	if _, err := gitIn(ctx, tree, "commit", "--quiet", "--message", message, "--", protocol.File); err != nil {
		return err
	}
	commit, err := gitIn(ctx, tree, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// A commit hook can add files, rewrite this one or its mode, or commit again.
	changes, err := gitIn(ctx, root, "diff", "--raw", "--ignore-submodules=none", base, commit)
	if err != nil {
		return err
	}
	got, err := gitRaw(ctx, root, "show", commit+":"+protocol.File)
	if err != nil {
		return err
	}
	parent, err := gitIn(ctx, root, "rev-parse", commit+"^")
	if err != nil {
		return err
	}
	// One line, ":<old mode> <new mode> <old blob> <new blob> M\t<path>".
	f := strings.Fields(changes)
	onlyFile := len(f) == 6 && f[0] == ":"+f[1] && f[5] == protocol.File
	if !onlyFile || got != want || parent != base {
		return fmt.Errorf("the commit changed more than the pin, through a commit hook, or line endings that .gitattributes changes; it holds:\n%s", changes)
	}
	// No tracking, so that a bare push cannot take the target branch as its
	// destination. Cancelling no longer stops it here, where it could leave both
	// an error and a branch.
	_, err = gitIn(context.WithoutCancel(ctx), root, "branch", "--no-track", branch, commit)
	return err
}

// gitIn is gitRaw without the output's final newline.
func gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitRaw(ctx, dir, args...)
	return strings.TrimSuffix(out, "\n"), err
}

// gitRaw runs git in dir, whatever repository the environment names, and returns
// its output, on an error too. An error holds what git, or a hook it ran, printed.
func gitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// Git sets GIT_DIR for an alias or a rebase --exec, and a commit would go
	// there. The caller's configuration, as from git -c, still holds. The
	// GIT_*_PATHSPECS variables, as from git --literal-pathspecs, would change
	// what a path in args matches.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(leak.LocalRepoEnv, name) && !strings.HasPrefix(name, "GIT_CONFIG") ||
			strings.HasPrefix(name, "GIT_") && strings.HasSuffix(name, "_PATHSPECS")
	})
	// A killed git leaves its index lock behind; a terminated one removes it.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = gitWait
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// ErrWaitDelay: git succeeded, but a process that a hook left running still
	// holds the output open.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return stdout.String(), fmt.Errorf("git %s: %w\n%s", args[0], err, strings.TrimSpace(stdout.String()+stderr.String()))
	}
	return stdout.String(), nil
}

// latestRelease asks GitHub for the tag of doneness's latest release, which is
// never a prerelease.
func latestRelease(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "doneness")
	const named = "name a version instead: doneness upgrade [flags] <version>"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("look up the latest release: %w; %s", err, named)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return "", fmt.Errorf("GitHub lists no release of doneness yet; %s", named)
	default:
		return "", fmt.Errorf("look up the latest release: GitHub answered %s; %s", resp.Status, named)
	}
	var release struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
		return "", fmt.Errorf("read the latest release: %w; %s", err, named)
	}
	return release.TagName, nil
}
