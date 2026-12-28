package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	handbackBudget = 20 * time.Second
	handbackListed = 10 // how many entries of each kind a refusal names
)

// runHandback is `doneness handback`: the Claude Code SubagentStop hook that
// refuses, once, a stop that leaves work unlanded in the agent's own work tree.
// Exit status 2 refuses the stop and gives stderr to the agent. It is a nudge,
// not a gate: whatever goes wrong lets the stop through with a note.
func runHandback(args []string) error {
	fl := newFlags("doneness handback", "usage: doneness handback\n\n"+
		"Claude Code SubagentStop hook. Reads hook JSON on stdin and refuses the stop\n"+
		"(exit status 2, the reason on stderr) when the agent's own work tree,\n"+
		".claude/worktrees/agent-<agent_id>, has uncommitted or untracked files, or\n"+
		"HEAD has commits on no remote ref. It never refuses twice in a row.")
	if done, err := parse(fl, args, 0); done {
		if err != nil {
			return exitCode(1) // 2 would refuse the stop, every time
		}
		return nil
	}
	left, err := unlanded(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "doneness handback: stop not checked:", oneLine(err))
		return nil
	}
	if left == "" {
		return nil
	}
	fmt.Fprint(os.Stderr, "This work tree holds work that has not landed.\n\n"+
		missingScript.ReplaceAllString(left, "$1$3-$2$4")+"\n"+
		"Finish it through this repository's landing skill. If you cannot, add the\n"+
		"needs-land label to your bead, with the reason, and then stop.\n")
	return exitCode(2)
}

// missingScript matches what makes Claude Code ignore exit status 2: with either
// phrase on stderr, it takes the hook for a script that a shell could not find.
// A path or a commit subject can hold one.
var missingScript = regexp.MustCompile(`(?i)(no such) (file)|(can't) (open)`)

func oneLine(err error) string { return strings.Join(strings.Fields(err.Error()), " ") }

// unlanded describes the work that the stop in the hook payload would leave
// behind. It is "" when there is none, or when the stop is not one to refuse.
func unlanded(payload io.Reader) (string, error) {
	var in struct {
		Cwd            string          `json:"cwd"`
		AgentID        string          `json:"agent_id"`
		StopHookActive json.RawMessage `json:"stop_hook_active"`
	}
	if err := json.NewDecoder(payload).Decode(&in); err != nil {
		return "", fmt.Errorf("read the hook payload: %w", err)
	}
	if v := string(in.StopHookActive); v != "" && v != "false" {
		return "", nil
	}
	if in.Cwd == "" || in.AgentID == "" {
		return "", errors.New("the hook payload has no cwd or no agent_id")
	}

	// Only from here: a signal must still end a read that never does.
	ctx, stop := signalContext(handbackBudget)
	defer stop()
	top, err := gitIn(ctx, in.Cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// A helper agent can inherit its parent's directory, and must not be told
	// to land its parent's work.
	own := filepath.Join(".claude", "worktrees", "agent-"+in.AgentID)
	if !strings.HasSuffix(top, string(filepath.Separator)+own) {
		return "", nil
	}

	// No optional locks: status would take one to refresh the index, and could
	// make a git command that is still running there fail.
	status, err := gitIn(ctx, top, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	unchecked := ""
	commits, err := gitIn(ctx, top, "log", "--no-show-signature", "--no-color", "--format=%h %s", "HEAD", "--not", "--remotes", "--")
	if err != nil {
		if status == "" {
			return "", err
		}
		unchecked = "commits not checked: " + oneLine(err) + "\n"
	}
	var changed, untracked []string
	for _, line := range splitLines(status) {
		if path, ok := strings.CutPrefix(line, "?? "); ok {
			untracked = append(untracked, path)
		} else {
			changed = append(changed, line)
		}
	}
	return listLeft("uncommitted changes", changed) +
		listLeft("untracked files", untracked) +
		listLeft("commits on no remote ref", splitLines(commits)) + unchecked, nil
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// listLeft is a heading with the number of items and the first of them, or ""
// for none.
func listLeft(what string, items []string) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%d):\n", what, len(items))
	for _, item := range items[:min(len(items), handbackListed)] {
		fmt.Fprintf(&b, "  %s\n", item)
	}
	if more := len(items) - handbackListed; more > 0 {
		fmt.Fprintf(&b, "  and %d more\n", more)
	}
	return b.String()
}
