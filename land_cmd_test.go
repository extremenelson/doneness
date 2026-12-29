package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// The hook's verdict is its exit status: 2 blocks the tool call and gives
// Claude Code the reason on stderr, 0 lets it run and says nothing.
func TestLandHookExitStatus(t *testing.T) {
	for _, c := range []struct {
		args   []string
		stdin  string
		exit   int
		stderr string
	}{
		{[]string{"hook"}, `{"tool_name":"Bash","tool_input":{"command":"gh pr merge 5"}}`, 2, "refused this command: it merges"},
		{[]string{"hook"}, `{"tool_name":"Bash","tool_input":{"command":"glab mr merge 5"}}`, 2, "refused this command: it merges"},
		{[]string{"hook"}, "not json", 2, "cannot read the payload"},
		{[]string{"hook"}, `{"tool_name":"Bash","tool_input":{"command":"gh pr view 5"}}`, 0, ""},
		{[]string{"-h"}, "", 0, "usage: doneness land hook"},
		{nil, "", 2, "usage: doneness land hook"},
		{[]string{"nope"}, "", 2, "usage: doneness land hook"},
	} {
		var stderr bytes.Buffer
		got := exitOf(landMain(c.args, strings.NewReader(c.stdin), &stderr))
		if got != c.exit || !strings.Contains(stderr.String(), c.stderr) || c.stderr == "" && stderr.Len() > 0 {
			t.Errorf("land %q on %q: exit %d, want %d; stderr, want %q:\n%s", c.args, c.stdin, got, c.exit, c.stderr, &stderr)
		}
	}
}

// As for the hand-back hook, Claude Code ignores a refusal whose stderr has this
// phrase, and a reason can quote it from git.
func TestLandRefusalNeverReadsAsAMissingScript(t *testing.T) {
	isolateGit(t)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	writeIn(t, repo, ".doneness.json", `{"gate":{"command":"true"}}`)
	in := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":"git add 'no such file' && git commit -m x"}}`, repo)
	var stderr bytes.Buffer
	if got := exitOf(landMain([]string{"hook"}, strings.NewReader(in), &stderr)); got != 2 || !strings.Contains(stderr.String(), "no such-file") {
		t.Errorf("exit %d, want 2; stderr, want the phrase broken up:\n%s", got, &stderr)
	}
}
