package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestMain clears CDPATH and BASHOPTS, which a developer's shell may
// export: with either set, the hook may refuse the bare `cd <dir>` some
// tests send it. It also keeps git from the machine's own configuration,
// where doneness.requireDenylist may be on; isolateGit gives a test one of
// its own.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("CDPATH")
	_ = os.Unsetenv("BASHOPTS")
	_ = os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

// leakList is a denylist file: line 2 is "acme".
func leakList(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "denylist")
	if err := os.WriteFile(p, []byte("# private\nacme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func exitOf(err error) int {
	if err == nil {
		return 0
	}
	var ec exitCode
	if errors.As(err, &ec) {
		return int(ec)
	}
	return -1
}

// ledgerBd is a fake bd whose ledger holds a leak in dn-1's notes, with
// auto-push off.
func ledgerBd(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if strings.Join(args, " ") == "export --all" {
		return []byte(`{"_type":"issue","id":"dn-1","notes":"ok\nfiled for Acme"}` + "\n"), nil
	}
	return cleanBd(ctx, dir, args...)
}

func TestLeakHookGuardsLedgerPush(t *testing.T) {
	list := leakList(t)
	payload := func(cmd string) string {
		return fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), cmd)
	}

	// A ledger push with a leak in the ledger is blocked, naming the bead.
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(payload("bd dolt push")), &stderr, ledgerBd)
	if exitOf(err) != 2 {
		t.Fatalf("guarded push: exit %d, want 2 (block)\n%s", exitOf(err), &stderr)
	}
	if !strings.Contains(stderr.String(), "dn-1 notes:2: matches denylist line 2") {
		t.Fatalf("block reason does not name the bead and line:\n%s", &stderr)
	}
	if strings.Contains(strings.ToLower(stderr.String()), "acme") {
		t.Fatalf("block reason prints the matched text:\n%s", &stderr)
	}

	if strings.Contains(stderr.String(), `"bd dolt push"`) {
		t.Fatalf("block reason echoes the command, which may hold the text:\n%s", &stderr)
	}

	// A command that runs no bd passes without reading the denylist at
	// all: a path to a directory would be a setup error if it were read.
	stderr.Reset()
	err = leakMain([]string{"--denylist", t.TempDir(), "hook"}, strings.NewReader(payload("git status")), &stderr, ledgerBd)
	if exitOf(err) != 0 || stderr.Len() != 0 {
		t.Fatalf("unguarded command: exit %d, stderr %q", exitOf(err), &stderr)
	}

	// Other bd commands pass while auto-push is off, without a scan.
	err = leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(payload("bd ready")), &stderr, ledgerBd)
	if exitOf(err) != 0 {
		t.Fatalf("bd ready: exit %d\n%s", exitOf(err), &stderr)
	}

	// A clean ledger lets the push through.
	err = leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(payload("bops sync")), &stderr, cleanBd)
	if exitOf(err) != 0 {
		t.Fatalf("clean ledger: exit %d\n%s", exitOf(err), &stderr)
	}
}

// TestLeakHookScansTheLedgerItPushes: `cd <dir> &&` and -C move the
// ledger, and the scan must follow.
func TestLeakHookScansTheLedgerItPushes(t *testing.T) {
	list := leakList(t)
	cwd, other := t.TempDir(), t.TempDir()
	for _, cmd := range []string{"cd " + other + " && bd dolt push", "bd -C " + other + " dolt push"} {
		var scanned []string
		bd := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
			if args[0] == "export" {
				scanned = append(scanned, dir)
			}
			return cleanBd(ctx, dir, args...)
		}
		p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, cwd, cmd)
		var stderr bytes.Buffer
		if err := leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(p), &stderr, bd); exitOf(err) != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, exitOf(err), &stderr)
		}
		if len(scanned) != 1 || scanned[0] != other {
			t.Fatalf("%s: scanned %q, want %q", cmd, scanned, other)
		}
	}
}

// TestLeakHookAutoPush: while bd auto-pushes, every bd command is blocked,
// except the bd config command that turns it off, and commands outside a
// ledger.
func TestLeakHookAutoPush(t *testing.T) {
	list := leakList(t)
	on := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "config get dolt.auto-push --json" {
			return []byte(`{"value":""}`), nil
		}
		return cleanBd(ctx, dir, args...)
	}
	noLedger := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if args[0] == "where" {
			return []byte(`{"error":"no_beads_directory"}`), errors.New("exit status 1")
		}
		return cleanBd(ctx, dir, args...)
	}
	cases := []struct {
		cmd  string
		bd   func(context.Context, string, ...string) ([]byte, error)
		exit int
	}{
		{`bd create "x" -p 1`, on, 2},
		{"bd dolt push", on, 2},
		{"bd config set dolt.auto-push false", on, 0},
		{"bd ready", noLedger, 0},
		{"bd ready", cleanBd, 0},
	}
	for _, c := range cases {
		p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), c.cmd)
		var stderr bytes.Buffer
		if got := exitOf(leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(p), &stderr, c.bd)); got != c.exit {
			t.Errorf("%s: exit %d, want %d\n%s", c.cmd, got, c.exit, &stderr)
		}
	}
}

// TestLeakHookFailureModes: a malformed payload passes (it must not block
// every Bash call); a ledger that cannot be scanned blocks; no denylist
// warns once and passes; an empty denylist warns and passes.
func TestLeakHookFailureModes(t *testing.T) {
	push := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":"bd dolt push"}}`, t.TempDir())
	broken := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if args[0] == "export" {
			return nil, errors.New("bd export: database is broken")
		}
		return cleanBd(ctx, dir, args...)
	}
	empty := filepath.Join(t.TempDir(), "denylist")
	if err := os.WriteFile(empty, []byte("# nothing yet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, list, payload string
		bd                  func(context.Context, string, ...string) ([]byte, error)
		exit                int
		stderr              string
	}{
		{"malformed payload", leakList(t), "{", cleanBd, 0, "reading hook payload"},
		{"bd fails", leakList(t), push, broken, 2, "could not scan the ledger"},
		{"no denylist", filepath.Join(t.TempDir(), "absent"), push, ledgerBd, 0, "warning: no denylist"},
		{"empty denylist", empty, push, ledgerBd, 0, "has no patterns"},
	}
	for _, c := range cases {
		var stderr bytes.Buffer
		got := exitOf(leakMain([]string{"--denylist", c.list, "hook"}, strings.NewReader(c.payload), &stderr, c.bd))
		if got != c.exit || !strings.Contains(stderr.String(), c.stderr) {
			t.Errorf("%s: exit %d, want %d; stderr must hold %q:\n%s", c.name, got, c.exit, c.stderr, &stderr)
		}
		if n := strings.Count(stderr.String(), "warning:"); n > 1 {
			t.Errorf("%s: %d warnings, want at most one", c.name, n)
		}
	}
}

// TestLeakRefusedScanReportsFindings: the beads mode and the hook report
// what a refused scan found before it stopped, and why it stopped. The beads
// mode exits 1, as for any finding; the hook blocks with 2.
func TestLeakRefusedScanReportsFindings(t *testing.T) {
	short := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "count --json" {
			return []byte(`{"count":2}`), nil
		}
		return ledgerBd(ctx, dir, args...)
	}
	cmd := "bd dolt " + "push"
	payload := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), cmd)
	for _, mode := range []string{"beads", "hook"} {
		var stderr bytes.Buffer
		err := leakMain([]string{"--denylist", leakList(t), mode}, strings.NewReader(payload), &stderr, short)
		want := map[string]int{"beads": 1, "hook": 2}[mode]
		if exitOf(err) != want || !strings.Contains(stderr.String(), "dn-1 notes:2: matches denylist line 2") ||
			!strings.Contains(stderr.String(), "bd count reports 2") {
			t.Errorf("%s: exit %d, want %d and a refusal naming the finding and its reason:\n%s", mode, exitOf(err), want, &stderr)
		}
	}
}

// requireDenylist is a value for doneness.requireDenylist in a test's git
// config, and whether it makes a denylist required. An unset value is absent.
type requireDenylist struct {
	name, value string
	unset, on   bool
}

var requireDenylistCases = []requireDenylist{
	{name: "absent", unset: true},
	{name: "off", value: "false"},
	{name: "on", value: "true", on: true},
	{name: "on, as git also spells it", value: "yes", on: true},
	{name: "invalid", value: "zz-not-a-bool", on: true},
}

// set writes the value to the global git config isolateGit made.
func (r requireDenylist) set(t *testing.T) {
	t.Helper()
	isolateGit(t)
	if !r.unset {
		gitOut(t, t.TempDir(), "config", "--global", "doneness.requireDenylist", r.value)
	}
}

// Without a denylist, or with one that has no patterns, every scanning mode
// warns once and passes, even over a repository and ledger that hold a leak,
// unless doneness.requireDenylist is on or unreadable: then each refuses,
// naming the setting and the denylist's path. (The push guard always
// refuses: TestRemoteHelperWithoutDenylist.)
func TestLeakWithoutDenylist(t *testing.T) {
	for _, r := range requireDenylistCases {
		t.Run(r.name, func(t *testing.T) { testLeakWithoutDenylist(t, r) })
	}
}

func testLeakWithoutDenylist(t *testing.T, r requireDenylist) {
	r.set(t)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte("for ACME\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "leak")
	head := gitOut(t, repo, "rev-parse", "HEAD")
	t.Chdir(repo)

	empty := filepath.Join(t.TempDir(), "denylist")
	if err := os.WriteFile(empty, []byte("# nothing yet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lists := map[string]struct{ path, warning string }{
		"no denylist":    {filepath.Join(t.TempDir(), "absent"), "warning: no denylist"},
		"empty denylist": {empty, "has no patterns"},
	}
	pushLine := fmt.Sprintf("refs/heads/x %s refs/heads/x %s\n", head, strings.Repeat("0", 40))
	hookPush := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":"bd dolt push"}}`, repo)
	modes := []struct {
		args  []string
		stdin string
	}{
		{[]string{"files"}, ""},
		{[]string{"commits", "HEAD"}, ""},
		{[]string{"pre-push", "origin"}, pushLine},
		{[]string{"beads"}, ""},
		{[]string{"hook"}, hookPush},
	}
	for name, l := range lists {
		for _, m := range modes {
			var stderr bytes.Buffer
			args := append([]string{"--denylist", l.path}, m.args...)
			err := leakMain(args, strings.NewReader(m.stdin), &stderr, ledgerBd)
			if r.on {
				if exitOf(err) != 2 {
					t.Errorf("%s, %s: exit %d, want 2:\n%s", name, m.args[0], exitOf(err), &stderr)
				}
				for _, want := range []string{"doneness.requireDenylist", l.path} {
					if !strings.Contains(stderr.String(), want) {
						t.Errorf("%s, %s: the refusal does not name %s:\n%s", name, m.args[0], want, &stderr)
					}
				}
				if strings.Contains(stderr.String(), "zz-not-a-bool") {
					t.Errorf("%s, %s: the refusal quotes the setting's value:\n%s", name, m.args[0], &stderr)
				}
				if strings.Contains(stderr.String(), "warning:") {
					t.Errorf("%s, %s: the refusal also warns that it passes:\n%s", name, m.args[0], &stderr)
				}
				continue
			}
			if exitOf(err) != 0 {
				t.Errorf("%s, %s: exit %d, want 0:\n%s", name, m.args[0], exitOf(err), &stderr)
			}
			if n := strings.Count(stderr.String(), "warning:"); n != 1 || !strings.Contains(stderr.String(), l.warning) {
				t.Errorf("%s, %s: want exactly one warning holding %q, got %d:\n%s", name, m.args[0], l.warning, n, &stderr)
			}
		}
	}
}

// A directory git can read no config from, one that is gone or a worktree
// whose repository is, leaves the decision to the machine's own setting; a
// value only the repository holds still counts, and a git that cannot run at
// all refuses.
func TestLeakRequireDenylistWhereGitFails(t *testing.T) {
	orphan := t.TempDir()
	if err := os.WriteFile(filepath.Join(orphan, ".git"), []byte("gitdir: "+filepath.Join(orphan, "gone")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hook := func(t *testing.T, dir string) int {
		t.Helper()
		p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":"bd ready"}}`, dir)
		var stderr bytes.Buffer
		err := leakMain([]string{"--denylist", filepath.Join(t.TempDir(), "absent"), "hook"}, strings.NewReader(p), &stderr, cleanBd)
		t.Logf("%s", &stderr)
		return exitOf(err)
	}
	for _, r := range requireDenylistCases {
		want := 0
		if r.on {
			want = 2
		}
		for name, dir := range map[string]string{"gone": filepath.Join(orphan, "none"), "orphaned worktree": orphan} {
			t.Run(r.name+", "+name, func(t *testing.T) {
				r.set(t)
				if got := hook(t, dir); got != want {
					t.Errorf("exit %d, want %d", got, want)
				}
			})
		}
	}
	t.Run("invalid in the repository only", func(t *testing.T) {
		isolateGit(t)
		repo := t.TempDir()
		gitOut(t, repo, "init", "-q")
		gitOut(t, repo, "config", "doneness.requireDenylist", "zz-not-a-bool")
		if got := hook(t, repo); got != 2 {
			t.Errorf("exit %d, want 2", got)
		}
	})
	t.Run("no git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if got := hook(t, orphan); got != 2 {
			t.Errorf("exit %d, want 2", got)
		}
	})
}

// A required denylist that is missing blocks only the commands the hook
// guards, not every command on the machine.
func TestLeakRequireDenylistLeavesUnguardedCommands(t *testing.T) {
	requireDenylist{value: "true"}.set(t)
	p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":"ls"}}`, t.TempDir())
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", filepath.Join(t.TempDir(), "absent"), "hook"}, strings.NewReader(p), &stderr, cleanBd)
	if err != nil || stderr.Len() != 0 {
		t.Errorf("%v, want a silent pass:\n%s", err, &stderr)
	}
}

// A denylist with patterns is all the setting asks for, so its value, even
// one git cannot read, changes nothing then.
func TestLeakRequireDenylistWithOne(t *testing.T) {
	for _, r := range requireDenylistCases {
		t.Run(r.name, func(t *testing.T) {
			r.set(t)
			var stderr bytes.Buffer
			if err := leakMain([]string{"--denylist", leakList(t), "beads"}, strings.NewReader(""), &stderr, cleanBd); err != nil || stderr.Len() != 0 {
				t.Errorf("clean ledger: %v, want a silent pass:\n%s", err, &stderr)
			}
		})
	}
}

// A '#' line that may be an unescaped literal warns by line number, and the
// scan still runs on the other patterns.
func TestLeakWarnsOnHashLiteral(t *testing.T) {
	p := filepath.Join(t.TempDir(), "denylist")
	if err := os.WriteFile(p, []byte("#zchannel\nacme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", p, "beads"}, strings.NewReader(""), &stderr, ledgerBd)
	if exitOf(err) != 1 || !strings.Contains(stderr.String(), "dn-1 notes:2: matches denylist line 2") {
		t.Fatalf("exit %d, want 1 and the finding:\n%s", exitOf(err), &stderr)
	}
	if !strings.Contains(stderr.String(), "warning: denylist "+p+" line 1 starts with '#'") {
		t.Fatalf("no warning naming line 1:\n%s", &stderr)
	}
	if strings.Contains(stderr.String(), "zchannel") {
		t.Fatalf("the warning prints the line's text:\n%s", &stderr)
	}
}

func TestLeakUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"files", "x"}, {"commits"}, {"pre-push"}} {
		var stderr bytes.Buffer
		if got := exitOf(leakMain(args, strings.NewReader(""), &stderr, ledgerBd)); got != 2 {
			t.Errorf("leak %q: exit %d, want 2", args, got)
		}
	}
}

func TestLeakPrePushEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the doneness binary")
	}
	isolateGit(t)
	list := leakList(t)
	bin := filepath.Join(t.TempDir(), "doneness")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	remote := filepath.Join(t.TempDir(), "remote.git")
	gitOut(t, t.TempDir(), "init", "-q", "--bare", remote)
	repo, _ := filepath.EvalSymlinks(t.TempDir())
	gitOut(t, repo, "init", "-q", "-b", "main")
	gitOut(t, repo, "remote", "add", "origin", remote)
	hook := fmt.Sprintf("#!/bin/sh\nexec %q leak --denylist %q pre-push \"$@\"\n", bin, list)
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-push"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	push := func() (string, error) {
		out, err := exec.Command("git", "-C", repo, "push", "-q", "origin", "main").CombinedOutput()
		return string(out), err
	}

	write("README.md", "hello\n")
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "init")
	if out, err := push(); err != nil {
		t.Fatalf("clean push refused: %v\n%s", err, out)
	}

	write("notes.md", "one\nfor ACME\n")
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "add notes")
	out, err := push()
	if err == nil {
		t.Fatalf("push with a leak was allowed:\n%s", out)
	}
	if !strings.Contains(out, "notes.md:2: matches denylist line 2") {
		t.Fatalf("refusal does not name the file and line:\n%s", out)
	}

	// Removing the leak in a later commit does not help: the push would
	// still publish the commit that added it.
	write("notes.md", "one\n")
	gitOut(t, repo, "commit", "-q", "-am", "remove it")
	if out, err := push(); err == nil {
		t.Fatalf("push of history holding a leak was allowed:\n%s", out)
	}

	// Once the leak is public anyway (pushed past the hook), a new branch on
	// top of it is scanned only for what the remote does not hold yet.
	gitOut(t, repo, "push", "-q", "--no-verify", "origin", "main")
	gitOut(t, repo, "checkout", "-q", "-b", "feature")
	write("more.md", "clean\n")
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "more")
	if out, err := exec.Command("git", "-C", repo, "push", "-q", "origin", "feature").CombinedOutput(); err != nil {
		t.Fatalf("new branch over already-published history refused: %v\n%s", err, out)
	}

	// Another program in a chained hook that reads git's stdin first does not
	// open the push: a no-op push still passes, and an unpushed leak blocks.
	hook = fmt.Sprintf("#!/bin/sh\ncat >/dev/null\nexec %q leak --denylist %q pre-push \"$@\"\n", bin, list)
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-push"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := push(); err != nil || out != "" {
		t.Fatalf("no-op push: %v, want it to pass in silence\n%s", err, out)
	}
	gitOut(t, repo, "checkout", "-q", "main")
	write("late.md", "for ACME\n")
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "late")
	if out, err := push(); err == nil || !strings.Contains(out, "late.md:1: matches denylist line 2") {
		t.Fatalf("push of a leak past a swallowed stdin: %v, want it refused\n%s", err, out)
	}
}

// TestLeakHookChainedWriteIsBlocked: a write chained before the push would
// land after the scan, so the push must run on its own.
func TestLeakHookChainedWriteIsBlocked(t *testing.T) {
	list := leakList(t)
	cmd := `bd update dn-1 --notes "x" && bd dolt push`
	p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), cmd)
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(p), &stderr, cleanBd)
	if exitOf(err) != 2 {
		t.Fatalf("chained push: exit %d, want 2 (block)\n%s", exitOf(err), &stderr)
	}
	if !strings.Contains(stderr.String(), "on its own") {
		t.Fatalf("block reason does not say to run the push on its own:\n%s", &stderr)
	}
}

// cleanBd is a fake bd for a clean ledger with auto-push off.
func cleanBd(_ context.Context, _ string, args ...string) ([]byte, error) {
	switch strings.Join(args, " ") {
	case "export --all":
		return []byte(`{"_type":"issue","id":"dn-1","notes":"fine"}` + "\n"), nil
	case "count --json":
		return []byte(`{"count":1}`), nil
	case "list --all --include-infra --include-gates --include-templates --limit 0 --brief --json":
		return []byte(`[{"id":"dn-1"}]`), nil
	case "history dn-1 --json":
		return []byte(`[{"CommitHash":"abc123","Committer":"x","Issue":{"id":"dn-1","notes":"fine"}}]`), nil
	case "where --json":
		return []byte(`{"path":"/x/.beads"}`), nil
	case "config get dolt.auto-push --json":
		return []byte(`{"key":"dolt.auto-push","value":"false"}`), nil
	case "config get dolt.local-only --json":
		return []byte(`{"key":"dolt.local-only","value":""}`), nil
	}
	return nil, fmt.Errorf("unexpected bd %v", args)
}

// TestSettingsHookSkipsAnOldDoneness: the committed PreToolUse command runs
// on every Bash call, so a doneness without the leak command, or none at
// all, must not block anything.
func TestSettingsHookSkipsAnOldDoneness(t *testing.T) {
	raw, err := os.ReadFile(".claude/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct {
					Command string
					Timeout int
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	h := s.Hooks.PreToolUse[0].Hooks[0]
	// The Monitor tool runs a shell command as Bash does. The matcher is a
	// regular expression over the tool name.
	for _, tool := range []string{"Bash", "Monitor"} {
		if !regexp.MustCompile("^(?:" + s.Hooks.PreToolUse[0].Matcher + ")$").MatchString(tool) {
			t.Errorf("hook matcher %q does not cover %s", s.Hooks.PreToolUse[0].Matcher, tool)
		}
	}
	// The hook blocks when its own budget runs out; Claude Code must not kill
	// it first, which would let the command run.
	if time.Duration(h.Timeout)*time.Second < hookBudget+30*time.Second {
		t.Errorf("hook timeout %d s does not leave room past hookBudget %v: a slow scan would be killed and the push let through", h.Timeout, hookBudget)
	}

	// A hook killed mid-scan (SIGKILL, an out-of-memory kill) exits with
	// neither 0 nor 2, which Claude Code reads as a non-blocking error and
	// runs the command: the settings command must turn that into a block.
	killed := t.TempDir()
	selfKill := "#!/bin/sh\n[ \"$2\" = -h ] && exit 0\nkill -9 $$\n"
	if err := os.WriteFile(filepath.Join(killed, "doneness"), []byte(selfKill), 0o755); err != nil {
		t.Fatal(err)
	}
	kc := exec.Command("/bin/sh", "-c", h.Command)
	kc.Env = append(os.Environ(), "PATH="+killed+":/usr/bin:/bin")
	kc.Stdin = strings.NewReader(`{"tool_name":"Bash","cwd":"/tmp","tool_input":{"command":"bd dolt push"}}`)
	out, err := kc.CombinedOutput()
	if kc.ProcessState.ExitCode() != 2 {
		t.Errorf("killed hook: exit %d (%v), want 2: the command would run unscanned\n%s", kc.ProcessState.ExitCode(), err, out)
	}
	// The block says why, so the agent does not retry blind.
	const why = "doneness leak hook did not finish, so this command is blocked; try it once more, and if it is blocked again, stop and tell the user"
	if !strings.Contains(string(out), why) {
		t.Errorf("killed hook: block gives no reason, want %q\n%s", why, out)
	}

	stub := t.TempDir()
	old := "#!/bin/sh\necho 'doneness: unknown command' >&2\nexit 2\n"
	if err := os.WriteFile(filepath.Join(stub, "doneness"), []byte(old), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"old doneness": stub + ":/usr/bin:/bin", "no doneness": "/usr/bin:/bin"} {
		cmd := exec.Command("/bin/sh", "-c", h.Command)
		cmd.Env = append(os.Environ(), "PATH="+path)
		cmd.Stdin = strings.NewReader(`{"tool_name":"Bash","cwd":"/tmp","tool_input":{"command":"ls"}}`)
		out, err := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != 0 {
			t.Errorf("%s: exit %d (%v), want 0: it would block every Bash call\n%s", name, code, err, out)
		}
	}
	if testing.Short() {
		return
	}
	// A current doneness runs the hook itself, which reads the payload from
	// the same stdin and blocks a push of a leaking ledger.
	bin := t.TempDir()
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, "doneness"), ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	fakeBd := `#!/bin/sh
case "$*" in
  "where --json") echo '{"path":"x"}' ;;
  "config get dolt.auto-push --json") echo '{"value":"false"}' ;;
  "config get dolt.local-only --json") echo '{"value":""}' ;;
  "export --all") printf '%s\n' '{"_type":"issue","id":"dn-1","notes":"ok\nfor Acme"}' ;;
  "count --json") echo '{"count":1}' ;;
  "list --all --include-infra --include-gates --include-templates --limit 0 --brief --json") echo '[{"id":"dn-1"}]' ;;
  "history dn-1 --json") echo '[{"CommitHash":"abc123","Issue":{"id":"dn-1"}}]' ;;
  *) echo "unexpected bd $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "bd"), []byte(fakeBd), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", h.Command)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin", "DONENESS_DENYLIST="+leakList(t))
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":"bd dolt push"}}`, t.TempDir()))
	out, _ = cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(string(out), "dn-1 notes:2: matches denylist line 2") {
		t.Fatalf("current doneness: exit %d, want 2 naming dn-1 notes:2\n%s", code, out)
	}
	if strings.Contains(string(out), why) {
		t.Fatalf("current doneness: a hook that finished and blocked is reported as not finishing\n%s", out)
	}
}

// TestLeakHookFollowsTheLedgerABdCommandWrites: a bd write in another
// directory is checked for auto-push there, not in the hook's cwd.
func TestLeakHookFollowsTheLedgerABdCommandWrites(t *testing.T) {
	list := leakList(t)
	cwd, other := t.TempDir(), t.TempDir()
	bd := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if dir == other && strings.Join(args, " ") == "config get dolt.auto-push --json" {
			return []byte(`{"value":""}`), nil // auto-push on over there
		}
		return cleanBd(ctx, dir, args...)
	}
	for _, cmd := range []string{"cd " + other + " && bd create x", "bd -C " + other + " update dn-1 --notes y", "bd --db /x/db create y"} {
		p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, cwd, cmd)
		var stderr bytes.Buffer
		if got := exitOf(leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(p), &stderr, bd)); got != 2 {
			t.Errorf("%s: exit %d, want 2\n%s", cmd, got, &stderr)
		}
	}
}

// TestLeakHookCDPATHRemedy: under CDPATH a bare `cd <dir>` is refused, and
// the refusal names the form that passes; it never echoes the directory,
// which may be denylisted text.
func TestLeakHookCDPATHRemedy(t *testing.T) {
	t.Setenv("CDPATH", "/elsewhere")
	for cmd, remedy := range map[string]string{
		"cd acme && bd create y": "`cd <dir>` while CDPATH is set, BASHOPTS holds cdable_vars, or the command " +
			"mentions CDPATH, cdable_vars, BASHOPTS, SHELLOPTS, BASH_ENV or ZDOTDIR, assigns zsh's options " +
			"or functions array or runs set, setopt, unsetopt, shopt, emulate or a command whose name the " +
			"shell expands, in a trap or alias body too, whatever the option (write `cd ./<dir>`)",
		"sudo -i bd create y":                   "sudo -i or --login or another wrapper that changes directory",
		"bash -i -c 'cd ./acme && bd create y'": "a shell started with any option flag",
		"csh -c 'bd create y'":                  "csh, tcsh or fish",
		"cd -e ./acme && bd create y":           "`cd -word` other than -L, -P, -q or -s (`cd -e`)",
		"cd acme && bd dolt push": "While CDPATH is set or BASHOPTS holds cdable_vars, write the cd as " +
			"`cd ./<dir>` or with an absolute path.",
		"cd ./acme ./b && bd create y":  "a `cd` with two directories (zsh's `cd old new`)",
		"cd acme && bd create 'cdable'": "If the command only mentions one of these in text, put that text in a file",
		"cd ./acme && bd create y":      "",
	} {
		p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), cmd)
		var stderr bytes.Buffer
		got := exitOf(leakMain([]string{"--denylist", leakList(t), "hook"}, strings.NewReader(p), &stderr, cleanBd))
		if remedy == "" {
			if got != 0 {
				t.Errorf("%s: exit %d, want 0\n%s", cmd, got, &stderr)
			}
			continue
		}
		if got != 2 || !strings.Contains(stderr.String(), remedy) {
			t.Errorf("%s: exit %d, want 2 naming %q\n%s", cmd, got, remedy, &stderr)
		}
		if strings.Contains(strings.ToLower(stderr.String()), "acme") {
			t.Errorf("%s: block message echoes the command:\n%s", cmd, &stderr)
		}
	}
}

// TestLeakHookNeverEchoesTheCommand: the command may hold the very text
// the denylist forbids.
func TestLeakHookNeverEchoesTheCommand(t *testing.T) {
	cmd := `bd update dn-1 --notes "for Acme" && bd dolt push`
	p := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), cmd)
	var stderr bytes.Buffer
	if got := exitOf(leakMain([]string{"--denylist", leakList(t), "hook"}, strings.NewReader(p), &stderr, cleanBd)); got != 2 {
		t.Fatalf("exit %d, want 2", got)
	}
	if strings.Contains(strings.ToLower(stderr.String()), "acme") {
		t.Fatalf("block message echoes the command:\n%s", &stderr)
	}
}

// TestLeakHookScansABopsWrite: a bops write publishes, so it is scanned,
// and its own text too, which bops writes before it pushes.
func TestLeakHookScansABopsWrite(t *testing.T) {
	list := leakList(t)
	payload := func(cmd string) string {
		return fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, t.TempDir(), cmd)
	}
	var stderr bytes.Buffer
	if err := leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(payload("bops claim dn-1")), &stderr, ledgerBd); exitOf(err) != 2 {
		t.Fatalf("bops claim over a leaking ledger: exit %d, want 2\n%s", exitOf(err), &stderr)
	}
	stderr.Reset()
	err := leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(payload("bops note dn-1 'filed for Acme'")), &stderr, cleanBd)
	if exitOf(err) != 2 || !strings.Contains(stderr.String(), "(the command)") {
		t.Fatalf("bops note holding a leak: exit %d, want 2 naming the command\n%s", exitOf(err), &stderr)
	}
	if strings.Contains(strings.ToLower(stderr.String()), "acme") {
		t.Fatalf("block reason prints the matched text:\n%s", &stderr)
	}
	stderr.Reset()
	if err := leakMain([]string{"--denylist", list, "hook"}, strings.NewReader(payload("bops claim dn-1")), &stderr, cleanBd); exitOf(err) != 0 {
		t.Fatalf("bops claim over a clean ledger: exit %d, want 0\n%s", exitOf(err), &stderr)
	}
}

// An empty ref list means either a push with nothing to send or another
// program in a chained hook that read git's stdin first. pre-push cannot tell
// them apart, so it scans everything local that the remote lacks.
func TestLeakPrePushEmptyStdinScansWhatTheRemoteLacks(t *testing.T) {
	isolateGit(t)
	list := leakList(t)
	const unlisted = "could not list what the remote holds"
	commit := func(t *testing.T, repo, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOut(t, repo, "add", "-A")
		gitOut(t, repo, "commit", "-q", "-m", "work")
	}
	// Each case starts on main, whose history holds a leak the remote
	// already has: only a scan that ignores the remote finds it.
	tests := []struct {
		name  string
		setup func(t *testing.T, repo, remote string)
		noURL bool
		gone  bool // the remote cannot be read
		exit  int
		want  []string // in stderr; none means stderr must be empty
	}{
		{name: "no-op push", setup: func(*testing.T, string, string) {}},
		{name: "leak in an unpushed commit", setup: func(t *testing.T, repo, _ string) {
			commit(t, repo, "one\nAcme again\n")
		}, exit: 1, want: []string{"a.md:2: matches denylist line 2"}},
		{name: "leak on a branch not checked out", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "checkout", "-q", "-b", "side")
			commit(t, repo, "one\nAcme again\n")
			gitOut(t, repo, "checkout", "-q", "main")
		}, exit: 1, want: []string{"a.md:2: matches denylist line 2"}},
		{name: "leak only a lightweight tag reaches", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "checkout", "-q", "--detach")
			commit(t, repo, "one\nAcme again\n")
			gitOut(t, repo, "tag", "v1")
			gitOut(t, repo, "checkout", "-q", "main")
		}, exit: 1, want: []string{"a.md:2: matches denylist line 2"}},
		{name: "leak only an annotated tag reaches", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "checkout", "-q", "--detach")
			commit(t, repo, "one\nAcme again\n")
			gitOut(t, repo, "tag", "-a", "v1", "-m", "release")
			gitOut(t, repo, "checkout", "-q", "main")
		}, exit: 1, want: []string{"a.md:2: matches denylist line 2"}},
		{name: "ref name holding a Unicode space", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "branch", "a\u3000b")
		}},
		{name: "leak only a detached HEAD reaches", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "checkout", "-q", "--detach")
			commit(t, repo, "one\nAcme again\n")
		}, exit: 1, want: []string{"a.md:2: matches denylist line 2"}},
		{name: "clean detached HEAD", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "checkout", "-q", "--detach")
			commit(t, repo, "clean\n")
		}},
		{name: "unborn HEAD", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "checkout", "-q", "--orphan", "fresh")
		}},
		{name: "branch name", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "branch", "acme-fix")
		}, exit: 1, want: []string{"git for-each-ref refs/heads refs/tags entry 1)"}},
		{name: "tag name", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "tag", "acme-v1")
		}, exit: 1, want: []string{"git for-each-ref refs/heads refs/tags entry 2)"}},
		{name: "annotated tag text", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "tag", "-a", "v1", "-m", "release for acme")
		}, exit: 1, want: []string{"tag "}},
		{name: "annotated tag the remote holds", setup: func(t *testing.T, repo, remote string) {
			gitOut(t, repo, "tag", "-a", "v1", "-m", "release for acme")
			gitOut(t, repo, "push", "-q", remote, "v1")
		}},
		{name: "tag at a tree", setup: func(t *testing.T, repo, _ string) {
			gitOut(t, repo, "tag", "tree", "HEAD^{tree}")
		}, exit: 2, want: []string{"entry 2)", "a ref points at a tree, which the lint does not read"}},
		{name: "tag at a tree the remote holds", setup: func(t *testing.T, repo, remote string) {
			gitOut(t, repo, "tag", "tree", "HEAD^{tree}")
			gitOut(t, repo, "push", "-q", remote, "refs/tags/tree")
		}},
		{name: "unreachable remote", setup: func(*testing.T, string, string) {}, gone: true,
			exit: 1, want: []string{unlisted, "a.md:1: matches denylist line 2"}},
		{name: "no URL", setup: func(*testing.T, string, string) {}, noURL: true,
			exit: 1, want: []string{unlisted, "a.md:1: matches denylist line 2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remote := filepath.Join(t.TempDir(), "remote.git")
			gitOut(t, t.TempDir(), "init", "-q", "--bare", remote)
			repo := t.TempDir()
			gitOut(t, repo, "init", "-q", "-b", "main")
			commit(t, repo, "for ACME\n")
			commit(t, repo, "one\n")
			gitOut(t, repo, "push", "-q", remote, "main")
			tt.setup(t, repo, remote)
			t.Chdir(repo)

			args := []string{"--denylist", list, "pre-push", "origin"}
			switch {
			case tt.gone:
				args = append(args, filepath.Join(t.TempDir(), "absent.git"))
			case !tt.noURL:
				args = append(args, remote)
			}
			var stderr bytes.Buffer
			if got := exitOf(leakMain(args, strings.NewReader(""), &stderr, ledgerBd)); got != tt.exit {
				t.Fatalf("exit %d, want %d:\n%s", got, tt.exit, &stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("no %q in:\n%s", want, &stderr)
				}
			}
			if len(tt.want) == 0 && stderr.Len() != 0 {
				t.Errorf("a clean scan was not silent:\n%s", &stderr)
			}
			if strings.Contains(strings.ToLower(stderr.String()), "acme") {
				t.Errorf("the report prints the matched text:\n%s", &stderr)
			}
		})
	}
}

// A repository with no commit and no ref has nothing to scan.
func TestLeakPrePushEmptyStdinEmptyRepository(t *testing.T) {
	isolateGit(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitOut(t, t.TempDir(), "init", "-q", "--bare", remote)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	t.Chdir(repo)
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", leakList(t), "pre-push", "origin", remote}, strings.NewReader(""), &stderr, ledgerBd)
	if got := exitOf(err); got != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, want 0 and no output:\n%s", got, &stderr)
	}
}

// Without the URL git pushes to, pre-push does not list the remote by name
// (that would read its fetch URL): a leak only the remote holds still blocks.
func TestLeakPrePushWithoutURLScansAll(t *testing.T) {
	isolateGit(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitOut(t, t.TempDir(), "init", "-q", "--bare", remote)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	gitOut(t, repo, "remote", "add", "origin", remote)
	if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte("for ACME\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "leak")
	gitOut(t, repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "clean")
	head := gitOut(t, repo, "rev-parse", "HEAD")
	t.Chdir(repo)
	in := fmt.Sprintf("refs/heads/x %s refs/heads/x %s\n", head, strings.Repeat("0", 40))
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", leakList(t), "pre-push", "origin"}, strings.NewReader(in), &stderr, ledgerBd)
	if got := exitOf(err); got != 1 {
		t.Fatalf("exit %d, want 1 (full scan):\n%s", got, &stderr)
	}
}

// A remote that cannot be listed costs only the exclusion: pre-push warns and
// scans every commit the pushed refs reach, so a reachable leak still blocks.
func TestLeakPrePushScansAllWhenTheRemoteCannotBeListed(t *testing.T) {
	isolateGit(t)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte("for ACME\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "leak")
	head := gitOut(t, repo, "rev-parse", "HEAD")
	t.Chdir(repo)
	in := fmt.Sprintf("refs/heads/x %s refs/heads/x %s\n", head, strings.Repeat("0", 40))
	missing := filepath.Join(t.TempDir(), "absent.git")
	var stderr bytes.Buffer
	err := leakMain([]string{"--denylist", leakList(t), "pre-push", "origin", missing}, strings.NewReader(in), &stderr, ledgerBd)
	if got := exitOf(err); got != 1 {
		t.Fatalf("exit %d, want 1:\n%s", got, &stderr)
	}
	if !strings.Contains(stderr.String(), "could not list what the remote holds") {
		t.Fatalf("no warning for an unlisted remote:\n%s", &stderr)
	}

	// A push of only deletions publishes no commit: the remote is not
	// listed at all, so there is nothing to warn about.
	stderr.Reset()
	del := fmt.Sprintf("(delete) %s refs/heads/x %s\n", strings.Repeat("0", 40), head)
	err = leakMain([]string{"--denylist", leakList(t), "pre-push", "origin", missing}, strings.NewReader(del), &stderr, ledgerBd)
	if got := exitOf(err); got != 0 {
		t.Fatalf("deletion push: exit %d, want 0:\n%s", got, &stderr)
	}
	if strings.Contains(stderr.String(), "could not list") {
		t.Fatalf("deletion push listed the remote:\n%s", &stderr)
	}
}
