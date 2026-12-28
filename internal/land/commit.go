package land

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

const (
	reasonCommitWhere = "this hook cannot tell which repository it commits to. Run the commit from the work tree, or " +
		"after a plain `cd <dir> &&`"
	reasonPart = "it names files or parts of them to commit, so it may commit less than was tested. Stage the work " +
		"with git add, and commit without naming any"
	reasonPartial = "only part of the work is staged, so the tree it commits is not the one on disk, which is the one " +
		"that gets tested. Stage the rest with `git add -A`, or take it out of the work tree"
)

var commitOptions = options{
	long: []string{"--message", "--file", "--author", "--date", "--template", "--reuse-message", "--reedit-message",
		"--fixup", "--squash", "--cleanup", "--trailer", "--pathspec-from-file", "--unified", "--inter-hunk-context"},
	plain:  []string{"--no-verify", "--no-verbose", "--all", "--patch", "--interactive", "--include", "--only", "--dry-run"},
	short:  "mFcCtU",
	glued:  "Su",
	abbrev: true,
}

// commit judges one commit. fed is set when it takes more arguments from xargs.
func (h *hook) commit(dir string, args []leak.Word, fed bool) string {
	p := commitOptions.parse(args)
	switch {
	case p.has("--no-verify", "-n"):
		return reasonNoVerify
	case p.unread || slices.ContainsFunc(args, leak.Word.Substitution):
		return reasonUnread
	case p.has("--dry-run", "--help", "-h"):
		return ""
	case dir == "":
		return reasonCommitWhere
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "the directory it commits in does not exist yet. Run the commit as its own command, once it does"
	}
	root := h.root(dir)
	receipt, review, err := h.asks(root)
	if err == nil {
		err = h.ctx.Err() // root may have run out of time
	}
	switch {
	case err != nil:
		return fmt.Sprintf("this hook cannot tell what a commit needs here: %v", err)
	case !receipt && !review:
		return ""
	case h.changed == "" && h.writes:
		h.changed = "a redirection to a file"
	}
	switch {
	case h.changed != "":
		return fmt.Sprintf("%s on the same line may change the files or what is staged, so this hook cannot tell which "+
			"tree it commits. Run the commit as its own command", h.changed)
	case fed || len(p.pos) > 0 || p.has("--pathspec-from-file", "--patch", "-p", "--interactive", "--include", "-i", "--only", "-o"):
		return reasonPart
	}
	if p.has("--all", "-a") {
		h.staged = append(h.staged, gate.Stage{Dir: root, Args: []string{"--update"}})
	}
	return h.proven(root, receipt, review)
}

// asks reports what the repository at root wants before a commit: a receipt
// where it has a gate, and a review where its protocol file names one.
func (h *hook) asks(root string) (receipt, review bool, err error) {
	_, err = os.Lstat(filepath.Join(root, gate.ConfigFile))
	receipt = !errors.Is(err, fs.ErrNotExist)
	text, err := os.ReadFile(filepath.Join(root, protocol.File))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) { // docs may be a file
		return receipt, false, nil
	}
	if err != nil {
		return receipt, false, err
	}
	review, err = protocol.ReviewAsked(text)
	return receipt, review, err
}

// proven refuses a commit in root of a tree that lacks what it needs.
func (h *hook) proven(root string, receipt, review bool) string {
	stages := slices.Clone(h.staged)
	stages = slices.DeleteFunc(stages, func(s gate.Stage) bool { return h.root(s.Dir) != root })
	tree, err := gate.StagedTree(h.ctx, root, stages...)
	if err != nil {
		return fmt.Sprintf("this hook cannot tell which tree it commits: %v", err)
	}
	// missing is reason, or that the tree is not the one on disk.
	missing := func(reason string) string {
		if disk, err := gate.TreeHash(h.ctx, root); err == nil && disk != tree {
			return reasonPartial
		}
		return reason
	}
	if receipt {
		rep, err := gate.Status(h.ctx, gate.StatusOptions{Root: root, Rev: tree})
		if err == nil && rep.Receipt != nil && rep.Receipt.Tree != tree { // a note copied, or not a receipt
			err = fmt.Errorf("the receipt for %s names the tree %q", tree, rep.Receipt.Tree)
		}
		switch {
		case err != nil:
			return fmt.Sprintf("whether the tree it commits passed the check cannot be read: %v. "+
				"`doneness check --no-cache` tests it again and records a new receipt", err)
		case rep.Command == "":
			return missing("the tree it commits has no valid " + gate.ConfigFile + ", so no receipt counts for it. Stage that " +
				"file, with `git add -f` if git ignores it, then run `doneness check`, and commit once it passes")
		case !rep.Proven:
			why := ""
			if rep.Stale != "" {
				why = " (" + rep.Stale + ")"
			}
			return missing("there is no passing receipt for the tree it commits" + why +
				". Run `doneness check`, and commit once it passes")
		}
	}
	if review {
		ok, err := h.reviewed(root, tree)
		switch {
		case err != nil:
			return fmt.Sprintf("this hook cannot read gstack's review log, and %s asks for a review before a commit: %v", protocol.File, err)
		case !ok:
			return missing("there is no converged gstack /review of the tree it commits, and " + protocol.File +
				" asks for one. Stage the finished work with `git add -A`, run /review on it on this branch, and commit once it converges")
		}
	}
	return ""
}

// reviewReader prints gstack's review log for the branch checked out, then a
// line ---CONFIG--- and more. It is under the home directory, where the skills
// run gstack from.
const reviewReader = ".claude/skills/gstack/bin/gstack-review-read"

// reviewed reports whether the last review logged for tree converged. Its
// findings may be open: a review converges when it has no more to fix. A row
// that cannot be read may be a later review, so it undoes those before it; one
// that is not JSON, gstack's own reader leaves out.
func (h *hook) reviewed(root, tree string) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	cmd := exec.CommandContext(h.ctx, filepath.Join(home, reviewReader))
	cmd.Dir = root
	// It is a script. What it starts is killed with it, and is not waited for.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("%w %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	log, _, whole := strings.Cut("\n"+string(out), "\n---CONFIG---")
	if !whole {
		return false, errors.New("gstack-review-read printed no ---CONFIG--- line")
	}
	ok := false
	for _, line := range strings.Split(log, "\n") {
		if line == "" || line == "NO_REVIEWS" {
			continue
		}
		var kind struct {
			Skill string `json:"skill"`
		}
		if err := json.Unmarshal([]byte(line), &kind); err != nil {
			ok = false
			continue
		}
		if kind.Skill != "review" {
			continue
		}
		var row struct {
			Completed bool `json:"completed"`
			Converged bool `json:"converged"`
			Binding   struct {
				State string `json:"state"`
				Start string `json:"start_wtree"`
				End   string `json:"end_wtree"`
			} `json:"review_binding"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			ok = false
		} else if row.Binding.End == tree {
			ok = row.Completed && row.Converged && row.Binding.State == "verified" && row.Binding.Start == tree
		}
	}
	return ok, nil
}

// quiet are commands that leave the files and the index as they are. cd and the
// like are not here, since command returns before it looks.
var quiet = map[string]bool{
	"echo": true, "printf": true, "cat": true, "head": true, "tail": true, "wc": true, "ls": true, "pwd": true,
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "date": true, "sleep": true, "true": true, "false": true,
	"test": true, "[": true, ":": true, "export": true, "set": true, "man": true,
	"exit": true, "fi": true, "done": true, "}": true, "[[": true, "then": true, "do": true, "else": true,
}

// setsRE is a variable the shell sets for itself, where no command follows.
var setsRE = regexp.MustCompile(`^[A-Za-z_]\w*=`)

// quietGit are the git commands that do, but for those that git has a case for.
var quietGit = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "rev-parse": true, "fetch": true,
	"ls-files": true, "blame": true, "describe": true, "remote": true, "tag": true,
	"symbolic-ref": true, "merge-base": true, "rev-list": true,
}

// stagingKeyRE is a git setting that changes what git add makes of a file.
var stagingKeyRE = regexp.MustCompile(`(?i)^(?:(?:filter|include|includeif)\.|core\.(?:autocrlf|eol|safecrlf|filemode|` +
	`symlinks|ignorecase|precomposeunicode|attributesfile|excludesfile|worktree|sparsecheckout\w*)\b)`)

// changes records a command that may change the files or the index.
func (h *hook) changes(name string) {
	if h.changed == "" {
		h.changed = "`" + name + "`"
	}
}

var addOptions = options{
	plain: []string{"--all", "--update", "--verbose", "--force", "--no-ignore-removal", "--patch", "--interactive",
		"--edit", "--intent-to-add", "--dry-run", "--renormalize", "--refresh", "--ignore-errors", "--ignore-missing",
		"--ignore-removal", "--pathspec-from-file", "--pathspec-file-nul", "--chmod", "--sparse", "--no-all"},
	abbrev: true,
}

// add records what a git add stages, to work out what a commit after it takes.
func (h *hook) add(dir string, args []leak.Word, fed bool) {
	p := addOptions.parse(args)
	plain := func(o option) bool {
		return slices.Contains([]string{"--all", "-A", "--update", "-u", "--verbose", "-v", "--force", "-f"}, o.name)
	}
	built := func(w leak.Word) bool { // the shell makes other words of it
		return w.Dyn || !w.Quoted && (strings.ContainsAny(w.Text, "*?[{") || strings.HasPrefix(w.Text, "~"))
	}
	if dir == "" || fed || slices.ContainsFunc(p.opts, func(o option) bool { return !plain(o) }) || slices.ContainsFunc(args, built) {
		h.changes("git add")
		return
	}
	s := gate.Stage{Dir: dir}
	for _, w := range args {
		s.Args = append(s.Args, w.Text)
	}
	h.staged = append(h.staged, s)
}
