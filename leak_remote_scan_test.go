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
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/leak"
)

// pushFixture is a ledger root with a .beads directory, a denylist and an
// isolated state directory for the scan cache.
type pushFixture struct {
	root, list, state string
}

func newPushFixture(t *testing.T) pushFixture {
	t.Helper()
	tmp := t.TempDir()
	f := pushFixture{
		root:  filepath.Join(tmp, "led"),
		list:  filepath.Join(tmp, "denylist"),
		state: filepath.Join(tmp, "state"),
	}
	for p, c := range map[string]string{
		filepath.Join(f.root, ".beads/embeddeddolt/tt/.dolt/noms/manifest"): "m1",
		filepath.Join(f.root, ".beads/metadata.json"):                       `{"dolt_mode":"embedded","dolt_database":"tt"}`,
		f.list: "zebrafish-[0-9]+\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_STATE_HOME", f.state)
	keepEnv(t)
	noDolt(t)
	return f
}

// noDolt makes the push guard run as on a machine without the dolt CLI, so
// a test never runs the real one; tests that check tags replace it again.
func noDolt(t *testing.T) {
	t.Helper()
	old := pushDolt
	useDolt(nil)
	t.Cleanup(func() { pushDolt = old })
}

// useDolt makes the push guard read the ledger with the fake dolt r (none
// where nil).
func useDolt(r leak.DoltRunner) {
	pushDolt = func() (leak.DoltRunner, error) { return r, nil }
}

// bdPerScan is how many bd calls one scan of a pushBd ledger makes: where,
// branch, export, count, list and one history.
const bdPerScan = 6

// keepEnv restores, after the test, the variables remoteHelper unsets in
// this process. scanForPush puts back what it clears itself.
func keepEnv(t *testing.T) {
	t.Helper()
	for _, k := range leak.LocalRepoEnv {
		if v, ok := os.LookupEnv(k); ok {
			t.Setenv(k, v)
		}
	}
}

// cacheFile is where scanForPush keeps the result for the fixture's current
// ledger state and denylist.
func (f pushFixture) cacheFile(t *testing.T) string {
	t.Helper()
	list, err := os.ReadFile(f.list)
	if err != nil {
		t.Fatal(err)
	}
	dolt, err := pushDolt()
	if err != nil {
		t.Fatal(err)
	}
	key, err := pushCacheKey(f.root, filepath.Join(".beads", "embeddeddolt", "tt"), list, dolt != nil)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(f.state, "doneness", "leak-push", key)
}

// pushBd is a fake bd for one issue on branch main whose notes are given. It
// requires the scan's --sandbox --readonly flags and counts its calls.
func pushBd(notes string, calls *int) leak.BdRunner {
	return pushBdWith(notes, calls, `{"branches":["main"],"current":"main"}`)
}

// pushBdWith is pushBd with the output of `bd branch --json` given.
func pushBdWith(notes string, calls *int, branches string) leak.BdRunner {
	return func(_ context.Context, dir string, args ...string) ([]byte, error) {
		*calls++
		if len(args) < 2 || args[0] != "--sandbox" || args[1] != "--readonly" {
			return nil, fmt.Errorf("bd without --sandbox --readonly: %v", args)
		}
		switch strings.Join(args[2:], " ") {
		case "where --json":
			return json.Marshal(map[string]string{"database_path": filepath.Join(dir, ".beads", "embeddeddolt")})
		case "branch --json":
			return []byte(branches), nil
		case "export --all":
			return []byte(`{"_type":"issue","id":"tt-1","notes":"` + notes + `"}` + "\n"), nil
		case "count --json":
			return []byte(`{"count":1}`), nil
		case "list --all --include-infra --include-gates --include-templates --limit 0 --brief --json":
			return []byte(`[{"id":"tt-1"}]`), nil
		case "history tt-1 --json":
			return []byte(`[{"CommitHash":"abc123","Committer":"x","Issue":{"id":"tt-1","notes":"` + notes + `"}}]`), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
}

func (f pushFixture) scan(t *testing.T, bd leak.BdRunner) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	_, err := scanForPush(context.Background(), f.root, filepath.Join(".beads", "embeddeddolt", "tt"), f.list, &stderr, bd)
	return stderr.String(), err
}

func TestScanForPushFindings(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	out, err := f.scan(t, pushBd("planted zebrafish-42", &calls))
	if !errors.Is(err, errFound) || !strings.Contains(out, "1 finding(s) in the ledger") {
		t.Fatalf("scan = %v:\n%s", err, out)
	}
	if strings.Contains(out, "zebrafish") {
		t.Errorf("the refusal repeats the denylisted text:\n%s", out)
	}
	if !strings.Contains(out, "rewritten out of the history") {
		t.Errorf("the refusal does not say the history must be rewritten:\n%s", out)
	}

	// A second push of the same state reuses the result without bd.
	out, err = f.scan(t, pushBd("", &calls))
	if !errors.Is(err, errFound) || calls != bdPerScan || !strings.Contains(out, "1 finding(s)") {
		t.Fatalf("cached scan = %v after %d bd calls:\n%s", err, calls, out)
	}
}

// The push guard warns, by line number, on a '#' line that may be an
// unescaped literal, on a cached push as well as a fresh one.
func TestScanForPushWarnsOnHashLiteral(t *testing.T) {
	f := newPushFixture(t)
	if err := os.WriteFile(f.list, []byte("zebrafish-[0-9]+\n#zchannel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	for i := range 2 {
		out, err := f.scan(t, pushBd("fine", &calls))
		if err != nil || !strings.Contains(out, "warning: denylist") || !strings.Contains(out, "line 2 starts with '#'") {
			t.Fatalf("scan = %v, want a pass that warns on line 2:\n%s", err, out)
		}
		if strings.Contains(out, "zchannel") {
			t.Fatalf("the warning prints the line's text:\n%s", out)
		}
		if i == 1 && calls != bdPerScan {
			t.Fatalf("second push made %d bd calls, want it served from the cache", calls-bdPerScan)
		}
	}

	// A list of only '#' lines is refused for having no patterns, and the
	// warning says why.
	if err := os.WriteFile(f.list, []byte("#zchannel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := f.scan(t, pushBd("fine", &calls))
	if err == nil || !strings.Contains(err.Error(), "no patterns") || !strings.Contains(out, "line 1 starts with '#'") {
		t.Fatalf("scan = %v, want a refusal that warns on line 1:\n%s", err, out)
	}
}

func TestScanForPushCleanIsCached(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	if out, err := f.scan(t, pushBd("fine", &calls)); err != nil {
		t.Fatalf("clean scan = %v:\n%s", err, out)
	}
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil || calls != bdPerScan {
		t.Fatalf("cached clean scan = %v after %d bd calls, want no new calls", err, calls)
	}
}

// Anything in the cache but a complete result is a miss: a write cut short
// (a full disk, a killed push) must never let a later push through unscanned.
func TestScanForPushCorruptCacheIsAMiss(t *testing.T) {
	for name, content := range map[string]string{
		"empty":     "",
		"truncated": "clea",
		"garbage":   "x\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newPushFixture(t)
			cache := f.cacheFile(t)
			if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cache, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := 0
			out, err := f.scan(t, pushBd("planted zebrafish-42", &calls))
			if !errors.Is(err, errFound) || calls == 0 {
				t.Fatalf("scan with a %s cache entry = %v after %d bd calls:\n%s", name, err, calls, out)
			}
		})
	}
}

func TestScanForPushExpiredOrChangedDenylistRescans(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	if _, err := f.scan(t, pushBd("planted zebrafish-42", &calls)); !errors.Is(err, errFound) {
		t.Fatalf("first scan = %v", err)
	}
	old := time.Now().Add(-2 * pushCacheTTL)
	if err := os.Chtimes(f.cacheFile(t), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil || calls != 2*bdPerScan {
		t.Fatalf("scan after the entry expired = %v after %d bd calls, want a rescan", err, calls)
	}

	// A new pattern changes the key, so the clean result is not reused.
	if err := os.WriteFile(f.list, []byte("zebrafish-[0-9]+\nfine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.scan(t, pushBd("fine", &calls)); !errors.Is(err, errFound) || calls != 3*bdPerScan {
		t.Fatalf("scan after the denylist changed = %v after %d bd calls", err, calls)
	}
}

// The push guard is the one place doneness promises nothing leaves unscanned,
// so a denylist it cannot use refuses the push instead of warning.
func TestScanForPushWithoutDenylistRefuses(t *testing.T) {
	for name, content := range map[string]*string{
		"missing": nil,
		"empty":   new(string),
	} {
		t.Run(name, func(t *testing.T) {
			f := newPushFixture(t)
			if content == nil {
				if err := os.Remove(f.list); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(f.list, []byte(*content), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := 0
			out, err := f.scan(t, pushBd("fine", &calls))
			if err == nil || errors.Is(err, errFound) || !strings.Contains(err.Error(), f.list) {
				t.Fatalf("scan with a %s denylist = %v, want a refusal naming %s:\n%s", name, err, f.list, out)
			}
			if entries, _ := os.ReadDir(filepath.Join(f.state, "doneness", "leak-push")); len(entries) != 0 {
				t.Errorf("a refusal without a denylist was cached")
			}
		})
	}
}

// The push guard refuses without a usable denylist whatever
// doneness.requireDenylist says, and names the setting where it is on or
// unreadable.
func TestRemoteHelperWithoutDenylist(t *testing.T) {
	for _, r := range requireDenylistCases {
		for _, list := range []string{"missing", "empty"} {
			t.Run(r.name+", "+list, func(t *testing.T) {
				r.set(t)
				f := newPushFixture(t)
				if err := os.Remove(f.list); err != nil {
					t.Fatal(err)
				}
				if list == "empty" {
					if err := os.WriteFile(f.list, []byte("# nothing yet\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				calls := 0
				stdout, stderr, err := f.push(t, pushBd("fine", &calls))
				if code(err) != 2 || calls != 0 || stdout != "connect\n\n" {
					t.Fatalf("remoteHelper = %v after %d bd calls, stdout %q; want exit 2 before any scan:\n%s", err, calls, stdout, stderr)
				}
				if !strings.Contains(stderr, f.list) {
					t.Errorf("the refusal does not name %s:\n%s", f.list, stderr)
				}
				if strings.Contains(stderr, "zz-not-a-bool") {
					t.Errorf("the refusal quotes the setting's value:\n%s", stderr)
				}
				if got := strings.Contains(stderr, "doneness.requireDenylist"); got != r.on {
					t.Errorf("the refusal names the setting: %v, want %v:\n%s", got, r.on, stderr)
				}
			})
		}
	}
}

// remoteHelper on a finding exits 1 and never tells git the connection is up.
func TestRemoteHelperRefusesFinding(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	stdout, stderr, err := f.push(t, pushBd("planted zebrafish-42", &calls))
	if code(err) != 1 {
		t.Fatalf("remoteHelper = %v, want exit 1:\n%s", err, stderr)
	}
	if stdout != "connect\n\n" {
		t.Errorf("stdout = %q, want only the capabilities reply", stdout)
	}
	if !strings.Contains(stderr, "1 finding(s) in the ledger") {
		t.Errorf("stderr does not report the finding:\n%s", stderr)
	}
}

// push runs remoteHelper as git does for a push from the fixture's ledger,
// and returns what it wrote and its error.
func (f pushFixture) push(t *testing.T, bd leak.BdRunner) (out, errOut string, err error) {
	t.Helper()
	gitDir := filepath.Join(f.root, ".beads/embeddeddolt/tt/.dolt/git-remote-cache/h/repo.git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", gitDir)
	in, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := in.WriteString("capabilities\nconnect git-receive-pack\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()

	var stdout, stderr bytes.Buffer
	err = remoteHelper([]string{"origin", "file://" + filepath.Join(t.TempDir(), "remote.git")}, f.list, in, &stdout, &stderr, bd)
	return stdout.String(), stderr.String(), err
}

// A scan refused part way still reports what it found before it stopped,
// with the advice a finding gets: the text must leave the history.
func TestScanForPushRefusalReportsFindings(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	inner := pushBd("planted zebrafish-42", &calls)
	short := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "--sandbox --readonly count --json" {
			return []byte(`{"count":2}`), nil
		}
		return inner(ctx, dir, args...)
	}
	out, err := f.scan(t, short)
	if err == nil || errors.Is(err, errFound) || !strings.Contains(err.Error(), "bd count reports 2") {
		t.Fatalf("scan = %v, want the count refusal", err)
	}
	for _, s := range []string{"tt-1 notes:1", "rewritten out of the history", "before the scan stopped"} {
		if !strings.Contains(out, s) {
			t.Errorf("the refusal's report lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out+err.Error(), "zebrafish") {
		t.Errorf("the refusal repeats the denylisted text: %v\n%s", err, out)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.state, "doneness", "leak-push")); len(entries) != 0 {
		t.Error("a refused scan was cached")
	}
}

// A scan that fails refuses the push and caches nothing, so the next push
// scans again.
func TestScanForPushBdErrorRefusesUncached(t *testing.T) {
	f := newPushFixture(t)
	failing := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("boom") }
	if _, err := f.scan(t, failing); err == nil || errors.Is(err, errFound) {
		t.Fatalf("scan with a failing bd = %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.state, "doneness", "leak-push")); len(entries) != 0 {
		t.Fatal("a failed scan was cached")
	}
	calls := 0
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil || calls == 0 {
		t.Fatalf("scan after a failure = %v after %d bd calls, want a fresh scan", err, calls)
	}
}

// A ledger whose own path matches the denylist is reported without it.
func TestScanForPushWithholdsPath(t *testing.T) {
	f := newPushFixture(t)
	moved := filepath.Join(filepath.Dir(f.root), "zebrafish-7")
	if err := os.Rename(f.root, moved); err != nil {
		t.Fatal(err)
	}
	f.root = moved
	calls := 0
	out, err := f.scan(t, pushBd("planted zebrafish-42", &calls))
	if !errors.Is(err, errFound) || !strings.Contains(out, "(path withheld)") || strings.Contains(out, "zebrafish") {
		t.Fatalf("scan = %v:\n%s", err, out)
	}
	failing := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("boom") }
	if _, err := f.scan(t, failing); err == nil || strings.Contains(err.Error(), "zebrafish") {
		t.Errorf("scan error = %v, want a refusal without the path", err)
	}
}

// A scan that outlives its budget refuses the push without connecting.
func TestRemoteHelperScanBudget(t *testing.T) {
	f := newPushFixture(t)
	gitDir := filepath.Join(f.root, ".beads/embeddeddolt/tt/.dolt/git-remote-cache/h/repo.git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", gitDir)
	old := pushScanBudget
	pushScanBudget = 50 * time.Millisecond
	t.Cleanup(func() { pushScanBudget = old })
	in, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	if _, err := in.WriteString("capabilities\nconnect git-receive-pack\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	hang := func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var stdout, stderr bytes.Buffer
	err = remoteHelper([]string{"origin", "file://" + filepath.Join(t.TempDir(), "remote.git")}, f.list, in, &stdout, &stderr, hang)
	if code(err) != 2 || !strings.Contains(stderr.String(), "did not finish within") {
		t.Fatalf("remoteHelper = %v:\n%s", err, &stderr)
	}
	if stdout.String() != "connect\n\n" {
		t.Errorf("stdout = %q, want only the capabilities reply", stdout.String())
	}
}

// A scan that runs out of budget part way still reports what it found.
func TestRemoteHelperScanBudgetReportsFindings(t *testing.T) {
	f := newPushFixture(t)
	gitDir := filepath.Join(f.root, ".beads/embeddeddolt/tt/.dolt/git-remote-cache/h/repo.git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", gitDir)
	// History blocks until the budget runs out, so the budget only has to
	// outlast the steps before it, which take milliseconds.
	old := pushScanBudget
	pushScanBudget = time.Second
	t.Cleanup(func() { pushScanBudget = old })
	calls := 0
	inner := pushBd("planted zebrafish-42", &calls)
	slow := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if len(args) > 2 && args[2] == "history" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return inner(ctx, dir, args...)
	}
	var stdout, stderr bytes.Buffer
	err := remoteHelper([]string{"origin", "file://" + filepath.Join(t.TempDir(), "remote.git")}, f.list, helperStdin(t), &stdout, &stderr, slow)
	if code(err) == 0 || !strings.Contains(stderr.String(), "did not finish within") || !strings.Contains(stderr.String(), "tt-1 notes:1") {
		t.Fatalf("remoteHelper = %v, want the budget refusal and the finding:\n%s", err, &stderr)
	}
	if strings.Contains(stderr.String(), "zebrafish") {
		t.Errorf("the refusal repeats the denylisted text:\n%s", &stderr)
	}
}

// A scope refusal is the push's refusal even where the scan that follows it
// runs out of budget: the user is told of the branch to delete, not only of
// the budget, and of what the scan found before it stopped.
func TestRemoteHelperScopeRefusalOutlivesTheBudget(t *testing.T) {
	f := newPushFixture(t)
	gitDir := filepath.Join(f.root, ".beads/embeddeddolt/tt/.dolt/git-remote-cache/h/repo.git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", gitDir)
	old := pushScanBudget
	pushScanBudget = time.Second
	t.Cleanup(func() { pushScanBudget = old })
	calls := 0
	inner := pushBdWith("planted zebrafish-42", &calls, `{"branches":["main","wip"],"current":"main"}`)
	slow := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if len(args) > 2 && args[2] == "history" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return inner(ctx, dir, args...)
	}
	var stdout, stderr bytes.Buffer
	err := remoteHelper([]string{"origin", "file://" + filepath.Join(t.TempDir(), "remote.git")}, f.list, helperStdin(t), &stdout, &stderr, slow)
	if code(err) != 2 || !strings.Contains(stderr.String(), "branches besides main (wip)") || !strings.Contains(stderr.String(), "tt-1 notes:1") {
		t.Fatalf("remoteHelper = %v, want the branch refusal and the finding:\n%s", err, &stderr)
	}
	if strings.Contains(stderr.String(), "zebrafish") {
		t.Errorf("the refusal repeats the denylisted text:\n%s", &stderr)
	}
}

// helperStdin is git's side of a connect session, as a file remoteHelper
// can read.
func helperStdin(t *testing.T) *os.File {
	t.Helper()
	in, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	if _, err := in.WriteString("capabilities\nconnect git-receive-pack\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	return in
}

// A push from a Dolt database other than the one bd reads is refused before
// anything is scanned: the scan would read a different database.
func TestRemoteHelperRefusesOtherDatabase(t *testing.T) {
	f := newPushFixture(t)
	gitDir := filepath.Join(f.root, ".beads/embeddeddolt/other/.dolt/git-remote-cache/h/repo.git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", gitDir)
	var stdout, stderr bytes.Buffer
	calls := 0
	err := remoteHelper([]string{"origin", "file://" + filepath.Join(t.TempDir(), "remote.git")}, f.list, helperStdin(t), &stdout, &stderr, pushBd("fine", &calls))
	if code(err) != 2 || !strings.Contains(stderr.String(), `bd reads "tt"`) {
		t.Fatalf("remoteHelper = %v, want exit 2 naming the database bd reads:\n%s", err, &stderr)
	}
	if calls != 0 || stdout.String() != "connect\n\n" {
		t.Errorf("after %d bd calls, stdout = %q; want no scan and no connection", calls, stdout.String())
	}
}

// remoteHelper checks the live metadata.json, but the scan reads its copy:
// metadata.json changed in between names another database than the one
// pushing, and the scan refuses rather than read that one.
func TestScanForPushRechecksTheCopy(t *testing.T) {
	f := newPushFixture(t)
	meta := filepath.Join(f.root, ".beads", "metadata.json")
	if err := os.WriteFile(meta, []byte(`{"dolt_mode":"embedded","dolt_database":"zz"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err := f.scan(t, pushBd("fine", &calls))
	if err == nil || errors.Is(err, errFound) || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("scan after metadata.json changed = %v, want a refusal", err)
	}
	if calls != 0 {
		t.Errorf("bd ran %d times on a copy that names another database", calls)
	}

	// A copy whose metadata.json cannot be read is refused for that, not
	// with advice to push again, which would not help.
	if err := os.WriteFile(meta, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = f.scan(t, pushBd("fine", &calls))
	if err == nil || !strings.Contains(err.Error(), "cannot tell which Dolt database") || strings.Contains(err.Error(), "push again") {
		t.Fatalf("scan with unreadable metadata.json = %v, want its own cause", err)
	}
}

// The scan checks the copy's metadata.json again, so a dolt_mode there
// that the denylist matches is withheld, with the rest of the refusal kept;
// so is a ledger copy that cannot be made, for a path the denylist matches.
func TestScanForPushWithholdsTheCopysNames(t *testing.T) {
	f := newPushFixture(t)
	meta := filepath.Join(f.root, ".beads", "metadata.json")
	if err := os.WriteFile(meta, []byte(`{"dolt_mode":"zebrafish-6","dolt_database":"tt"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	out, err := f.scan(t, pushBd("fine", &calls))
	if err == nil {
		t.Fatal("a copy whose dolt_mode is not embedded was scanned")
	}
	if got := err.Error(); strings.Contains(got, "zebrafish") || !strings.Contains(got, `has dolt_mode "(withheld)"`) {
		t.Errorf("scan = %q, want the dolt_mode alone withheld", got)
	}
	if strings.Contains(out, "zebrafish") {
		t.Errorf("the scan printed the denylisted dolt_mode:\n%s", out)
	}

	// A file the copy cannot read stops Snapshot, whose error names it.
	f = newPushFixture(t)
	if os.Geteuid() == 0 {
		t.Skip("root reads a file without its read permission")
	}
	secret := filepath.Join(f.root, ".beads", "zebrafish-7")
	if err := os.WriteFile(secret, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	out, err = f.scan(t, pushBd("fine", &calls))
	if err == nil || strings.Contains(err.Error(), "zebrafish") || strings.Contains(out, "zebrafish") {
		t.Fatalf("scan of an uncopyable ledger = %v, printed:\n%s", err, out)
	}
	// Only the cause, which names the file, is withheld: the ledger's path,
	// which the denylist does not match, is still named.
	if want := "copying the ledger at " + f.root + ": (withheld)"; err.Error() != want {
		t.Errorf("scan of an uncopyable ledger = %q, want %q", err, want)
	}
}

// A refusal after a clean scan, such as an ssh program that takes no port,
// is shown through the denylist the scan used: a name it matches is
// withheld, and one it does not is still named.
func TestRemoteHelperWithholdsAfterTheScan(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "/opt/zebrafish-1")
	t.Setenv("GIT_SSH_VARIANT", "simple")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	const url = "ssh://zebrafish-9.example:22/r.git"
	run := func(t *testing.T, list string) string {
		t.Helper()
		f := newPushFixture(t)
		if list != "" {
			if err := os.WriteFile(f.list, []byte(list), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("GIT_DIR", filepath.Join(f.root, ".beads", "embeddeddolt", "tt", ".dolt", "git-remote-cache", "h", "repo.git"))
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.WriteString("capabilities\nconnect git-receive-pack\n")
		_ = w.Close()
		calls := 0
		var out, errb bytes.Buffer
		if err := remoteHelper([]string{"origin", url}, f.list, r, &out, &errb, pushBd("fine", &calls)); code(err) != 2 {
			t.Fatalf("remoteHelper = %v: %s", err, errb.String())
		}
		if calls == 0 {
			t.Fatalf("the push was refused before the scan: %s", errb.String())
		}
		return errb.String()
	}
	if got := run(t, ""); strings.Contains(got, "zebrafish") || !strings.Contains(got, "simple variant") {
		t.Errorf("denylisted: the refusal printed a denylisted name or lost its reason:\n%s", got)
	}
	if got := run(t, "nomatch-[0-9]+\n"); !strings.Contains(got, "zebrafish-9") {
		t.Errorf("clean denylist: the refusal withheld a URL it may print:\n%s", got)
	}
}

// A cached result is for the database that was pushing: the same ledger
// state pushed from another database is checked again, not passed.
func TestScanForPushCacheIsPerDatabase(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	_, err := scanForPush(context.Background(), f.root, filepath.Join(".beads", "embeddeddolt", "other"), f.list, &stderr, pushBd("fine", &calls))
	if err == nil {
		t.Fatal("a clean result for one database was reused for a push from another")
	}
}

// The scan's bd runs with PATH, HOME and TMPDIR only: a BD_* or BEADS_*
// variable in the pushing process (BD_DB moves bd 1.3.4's database) cannot
// point it elsewhere. The environment comes back for the transport after.
func TestScanForPushIsolatesBdEnv(t *testing.T) {
	f := newPushFixture(t)
	for k, v := range map[string]string{
		"BD_DB": "/elsewhere", "BD_DOLT_HOST": "10.0.0.1", "BD_SOCKET": "/x.sock",
		"BEADS_DIR": "/elsewhere/.beads", "SSH_AUTH_SOCK": "/agent.sock",
	} {
		t.Setenv(k, v)
	}
	calls := 0
	inner := pushBd("fine", &calls)
	var seen []string
	spy := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		seen = append(seen, os.Environ()...)
		return inner(ctx, dir, args...)
	}
	if _, err := f.scan(t, spy); err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Fatal("bd never ran")
	}
	for _, kv := range seen {
		k, _, _ := strings.Cut(kv, "=")
		if k != "PATH" && k != "HOME" && k != "TMPDIR" {
			t.Errorf("the scan's bd saw %s", k)
		}
	}
	if os.Getenv("SSH_AUTH_SOCK") != "/agent.sock" {
		t.Error("the environment was not restored after the scan")
	}
}

// A cache hit skips PushScope, so a clean result must stop counting once
// the ledger gains a branch, and once dolt can see tags it could not before.
func TestScanForPushCacheDoesNotOutliveTheScope(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil {
		t.Fatal(err)
	}
	// Creating a branch rewrites the database's manifest.
	m := filepath.Join(f.root, ".beads/embeddeddolt/tt/.dolt/noms/manifest")
	if err := os.WriteFile(m, []byte("m2"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := f.scan(t, pushBdWith("fine", &calls, `{"branches":["main","wip"],"current":"main"}`))
	if err == nil || !strings.Contains(err.Error(), "branches besides") {
		t.Fatalf("scan after a branch appeared = %v", err)
	}

	// Clean and cached with no dolt on PATH, so tags went unchecked.
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil {
		t.Fatal(err)
	}
	useDolt(func(context.Context, string, ...string) ([]byte, error) {
		return []byte(`{"rows": [{"tag_count":1,"wisp_commits":0,"branch_count":1,"active_branch":"main"}]}`), nil
	})
	if _, err := f.scan(t, pushBd("fine", &calls)); err == nil || !strings.Contains(err.Error(), "1 tag(s)") {
		t.Fatalf("scan once dolt is found = %v, want the tag refusal, not the cached result", err)
	}
}

// A ledger with another Dolt branch, or a tag, is refused, and the refusal
// is not cached: once the branch is gone the next push scans again.
func TestScanForPushRefusesOtherRefs(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	_, err := f.scan(t, pushBdWith("fine", &calls, `{"branches":["main","wip"],"current":"main"}`))
	if err == nil || errors.Is(err, errFound) || !strings.Contains(err.Error(), "branches besides main (wip)") {
		t.Fatalf("scan with another branch = %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.state, "doneness", "leak-push")); len(entries) != 0 {
		t.Fatal("a refusal for another branch was cached")
	}

	var doltDir string
	useDolt(func(_ context.Context, dir string, _ ...string) ([]byte, error) {
		doltDir = dir
		return []byte(`{"rows": [{"tag_count":1,"wisp_commits":0,"branch_count":1,"active_branch":"main"}]}`), nil
	})
	if _, err := f.scan(t, pushBd("fine", &calls)); err == nil || !strings.Contains(err.Error(), "1 tag(s)") {
		t.Fatalf("scan with a tag = %v", err)
	}
	// dolt reads the copy's database, never the ledger the pusher holds locked.
	if !strings.HasSuffix(doltDir, filepath.Join(".beads", "embeddeddolt", "tt")) || strings.HasPrefix(doltDir, f.root) {
		t.Errorf("dolt ran in %s, want the snapshot's database", doltDir)
	}

	useDolt(historyDolt(`{}`))
	if out, err := f.scan(t, pushBd("fine", &calls)); err != nil {
		t.Fatalf("scan with one branch and no tags = %v:\n%s", err, out)
	}
}

// scopeDolt is historyDolt for a ledger whose scope query answers row, so a
// tag, a second branch or a wisp commit can be refused while the rest of the
// scan reads the history as usual.
func scopeDolt(row string) leak.DoltRunner {
	inner := historyDolt(`{}`)
	return func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "dolt_tags") {
			return []byte(`{"rows": [` + row + `]}`), nil
		}
		return inner(ctx, dir, args...)
	}
}

// A ledger refused for what a push would carry beyond the branch the scan
// reads (another branch, a tag, a wisp commit) is still scanned, so its
// findings are reported with the refusal rather than after the user has
// cleared it. The refusal is the error, nothing is cached, and a ledger with
// no findings prints no report.
func TestScanForPushScopeRefusalReportsFindings(t *testing.T) {
	cases := []struct {
		name, branches, row, want string
	}{
		{name: "bd branch", branches: `{"branches":["main","wip"],"current":"main"}`, want: "branches besides main (wip)"},
		{name: "dolt branch", row: `{"tag_count":0,"wisp_commits":0,"branch_count":2,"active_branch":"main"}`, want: "counts 2 branch(es)"},
		{name: "tag", row: `{"tag_count":1,"wisp_commits":0,"branch_count":1,"active_branch":"main"}`, want: "1 tag(s)"},
		{name: "wisp commit", row: `{"tag_count":0,"wisp_commits":3,"branch_count":1,"active_branch":"main"}`, want: "3 commit(s) that hold wisp table data"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			branches := c.branches
			if branches == "" {
				branches = `{"branches":["main"],"current":"main"}`
			}
			for _, notes := range []string{"planted zebrafish-42", "fine"} {
				f := newPushFixture(t)
				if c.row != "" {
					useDolt(scopeDolt(c.row))
				}
				calls := 0
				out, err := f.scan(t, pushBdWith(notes, &calls, branches))
				if err == nil || errors.Is(err, errFound) || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("%s: scan = %v, want the refusal %q", notes, err, c.want)
				}
				var scope *leak.ScopeRefusal
				if !errors.As(err, &scope) {
					t.Errorf("%s: the refusal %v is not a ScopeRefusal", notes, err)
				}
				if notes == "fine" {
					if strings.Contains(out, "ledger push refused") {
						t.Errorf("a clean ledger refused for its scope printed a report:\n%s", out)
					}
				} else {
					for _, s := range []string{"1 finding(s)", "tt-1 notes:1: matches denylist line", "before the scan stopped", "rewritten out of the history"} {
						if !strings.Contains(out, s) {
							t.Errorf("the scope refusal's report lacks %q:\n%s", s, out)
						}
					}
				}
				if strings.Contains(out+err.Error(), "zebrafish") {
					t.Errorf("the refusal repeats the denylisted text: %v\n%s", err, out)
				}
				if entries, _ := os.ReadDir(filepath.Join(f.state, "doneness", "leak-push")); len(entries) != 0 {
					t.Error("a scope refusal was cached")
				}
			}
		})
	}
}

// A scope refusal whose scan stops part way says so, without the text the
// stop names, since the ledger may hold more than it reports.
func TestScanForPushScopeRefusalWarnsOfAStoppedScan(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	inner := pushBdWith("fine", &calls, `{"branches":["main","wip"],"current":"main"}`)
	broken := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if len(args) > 2 && args[2] == "history" {
			return nil, errors.New("bd failed on zebrafish-42")
		}
		return inner(ctx, dir, args...)
	}
	out, err := f.scan(t, broken)
	var scope *leak.ScopeRefusal
	if !errors.As(err, &scope) || !strings.Contains(out, "did not finish, so it may hold more") {
		t.Fatalf("scan = %v, want the refusal and the stop warning:\n%s", err, out)
	}
	if strings.Contains(out+err.Error(), "zebrafish") {
		t.Errorf("the warning repeats the denylisted text: %v\n%s", err, out)
	}
}

// bd's branch list refuses before dolt is checked against bd's branch, so
// the scan that follows reads with bd alone, never with that dolt, and says
// the Dolt history went unscanned.
func TestScanForPushBdBranchRefusalScansWithoutDolt(t *testing.T) {
	f := newPushFixture(t)
	useDolt(func(context.Context, string, ...string) ([]byte, error) {
		t.Error("dolt ran after a refusal made before it was checked")
		return nil, errors.New("unchecked dolt")
	})
	calls := 0
	out, err := f.scan(t, pushBdWith("planted zebrafish-42", &calls, `{"branches":["main","wip"],"current":"main"}`))
	var scope *leak.ScopeRefusal
	if !errors.As(err, &scope) || scope.DoltChecked() || !strings.Contains(out, "tt-1 notes:1: matches denylist line") {
		t.Fatalf("scan = %v, want the branch refusal and the finding:\n%s", err, out)
	}
	if !strings.Contains(out, "Dolt history was not scanned") {
		t.Errorf("no warning that the Dolt history went unscanned:\n%s", out)
	}
}

// A refusal that leaves the scan unable to vouch for what it reads, such as
// bd reading another directory than the one pushing, is not a scope refusal:
// the ledger is not scanned and nothing is reported.
func TestScanForPushNoScanWhereTheScopeIsUnknown(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	inner := pushBd("planted zebrafish-42", &calls)
	elsewhere := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "--sandbox --readonly where --json" {
			return json.Marshal(map[string]string{"database_path": t.TempDir()})
		}
		if len(args) > 2 && args[2] == "export" {
			t.Error("the ledger was scanned though bd reads another directory")
		}
		return inner(ctx, dir, args...)
	}
	out, err := f.scan(t, elsewhere)
	var scope *leak.ScopeRefusal
	if err == nil || errors.As(err, &scope) || !strings.Contains(err.Error(), "another directory") {
		t.Fatalf("scan = %v, want the directory refusal", err)
	}
	if strings.Contains(out, "ledger push refused") {
		t.Errorf("a refusal with the scope unknown printed a report:\n%s", out)
	}
}

// A push made with Dolt tags unchecked says so, in one line on stderr, on a
// cached result as well as a fresh scan; with dolt on PATH it says nothing.
// A dolt found only through a relative PATH entry refuses the push rather
// than leave the tags unchecked, even where a dolt that ran left a clean
// result for the same ledger in the cache.
func TestScanForPushNoticesUncheckedTags(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	for range 2 {
		out, err := f.scan(t, pushBd("fine", &calls))
		if err != nil {
			t.Fatalf("scan without dolt = %v:\n%s", err, out)
		}
		if strings.Count(out, "\n") != 1 || !strings.Contains(out, "warning: no usable dolt on PATH") || !strings.Contains(out, "tags") {
			t.Errorf("no one-line notice that tags went unchecked:\n%q", out)
		}
	}
	if calls != bdPerScan {
		t.Fatalf("the second push made %d bd calls, want it served from the cache", calls-bdPerScan)
	}

	useDolt(historyDolt(`{}`))
	if out, err := f.scan(t, pushBd("fine", &calls)); err != nil || strings.Contains(out, "dolt on PATH") {
		t.Errorf("scan with dolt = %v, want a pass with no notice:\n%s", err, out)
	}

	// The clean result just cached was made with dolt; a dolt found only
	// through a relative entry does not get to reuse it.
	pushDolt = func() (leak.DoltRunner, error) {
		return leak.DoltOnPath(func(string) (string, error) { return "dolt", &exec.Error{Name: "dolt", Err: exec.ErrDot} })
	}
	if out, err := f.scan(t, pushBd("fine", &calls)); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("scan with dolt through a relative PATH entry = %v, want a refusal:\n%s", err, out)
	}
}

// historyDolt is a fake dolt for a ledger with no tags or wisp commits whose
// issues table's Dolt history is issues (dolt_diff_issues rows).
func historyDolt(issues string) leak.DoltRunner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		q := args[len(args)-1]
		switch {
		case strings.Contains(q, "dolt_tags"):
			return []byte(`{"rows": [{"tag_count":0,"wisp_commits":0,"branch_count":1,"active_branch":"main"}]}`), nil
		case strings.Contains(q, "DISTINCT table_name"):
			return []byte(`{"rows": [{"table_name":"issues"}]}`), nil
		case strings.Contains(q, "dolt_diff_issues"):
			return []byte(issues), nil
		case strings.Contains(q, "dolt_log"):
			return []byte(`{"rows": [{"commit_hash":"cccccccccccccccc","message":"bd: delete 1 issue(s)"}]}`), nil
		case strings.Contains(q, "dolt_history_issues"):
			return []byte(`{"rows": [{"id":""},{"id":"tt-1"}]}`), nil
		}
		return nil, fmt.Errorf("unexpected dolt %v", args)
	}
}

// With dolt on PATH, the guard reads which issues have a committed version
// in one query, so a wisp, which has none, costs no bd history call: a
// ledger with many wisps would otherwise spend the scan budget on them.
func TestScanForPushSkipsWispHistory(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	useDolt(historyDolt(`{}`))
	inner := pushBd("fine", &calls)
	bd := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if len(args) > 2 {
			switch strings.Join(args[2:], " ") {
			case "export --all":
				return []byte(`{"_type":"issue","id":"tt-1","notes":"fine"}` + "\n" +
					`{"_type":"issue","id":"tt-wisp-1","ephemeral":true,"notes":"planted zebrafish-42"}` + "\n"), nil
			case "list --all --include-infra --include-gates --include-templates --limit 0 --brief --json":
				return []byte(`[{"id":"tt-1"},{"id":"tt-wisp-1","ephemeral":true}]`), nil
			case "history tt-wisp-1 --json":
				t.Error("bd history ran for a wisp the committed IDs leave out")
				return []byte(`null`), nil
			}
		}
		return inner(ctx, dir, args...)
	}
	out, err := f.scan(t, bd)
	if !errors.Is(err, errFound) || !strings.Contains(out, "tt-wisp-1 notes:1: matches denylist line") {
		t.Fatalf("scan with a wisp = %v:\n%s", err, out)
	}
}

// A committed-IDs answer the guard cannot read costs speed, not coverage:
// every issue's history is read, and the guard says why, without the text
// dolt printed.
func TestScanForPushWarnsWhenCommittedIDsUnreadable(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	inner := historyDolt(`{}`)
	failing := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "dolt_history_issues") {
			return nil, errors.New("dolt failed on planted zebrafish-42")
		}
		return inner(ctx, dir, args...)
	}
	useDolt(failing)
	inner2 := pushBd("fine", &calls)
	wispHistory := false
	bd := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if len(args) > 2 {
			switch strings.Join(args[2:], " ") {
			case "export --all":
				return []byte(`{"_type":"issue","id":"tt-1","notes":"fine"}` + "\n" +
					`{"_type":"issue","id":"tt-wisp-1","ephemeral":true,"notes":"fine"}` + "\n"), nil
			case "list --all --include-infra --include-gates --include-templates --limit 0 --brief --json":
				return []byte(`[{"id":"tt-1"},{"id":"tt-wisp-1","ephemeral":true}]`), nil
			case "history tt-wisp-1 --json":
				wispHistory = true
				return []byte(`null`), nil
			}
		}
		return inner2(ctx, dir, args...)
	}
	out, err := f.scan(t, bd)
	if err != nil {
		t.Fatalf("scan with an unreadable committed-IDs answer = %v:\n%s", err, out)
	}
	if !wispHistory {
		t.Error("the wisp's history was not read after the committed IDs could not be")
	}
	if !strings.Contains(out, "warning: could not read which issues have a committed version") {
		t.Errorf("no warning for the unreadable answer:\n%s", out)
	}
	if strings.Contains(out, "zebrafish") {
		t.Errorf("the warning repeats the denylisted text:\n%s", out)
	}

	// A budget that has run out is the budget's refusal, not a committed-IDs
	// warning: the scan stops on it anyway.
	f = newPushFixture(t)
	useDolt(failing)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stderr bytes.Buffer
	_, err = scanForPush(ctx, f.root, filepath.Join(".beads", "embeddeddolt", "tt"), f.list, &stderr, func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if len(args) > 2 && strings.Join(args[2:], " ") == "history tt-wisp-1 --json" {
			return nil, ctx.Err()
		}
		return bd(ctx, dir, args...)
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("scan with a spent budget = %v, want it to stop on the budget", err)
	}
	if strings.Contains(stderr.String(), "could not read which issues have a committed version") {
		t.Errorf("a spent budget warns about the committed IDs:\n%s", stderr.String())
	}
}

// A deleted bead is gone from bd's export and history, but its text is in
// Dolt's commits, which a push publishes: the guard finds it there, and a
// history it cannot read refuses the push.
func TestScanForPushScansDoltHistory(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	useDolt(historyDolt(`{"rows": [{"diff_type":"removed","from_id":"tt-9","from_title":"planted zebrafish-42","from_commit":"cccccccccccccccc","to_commit":"dddddddddddddddd"}]}`))
	out, err := f.scan(t, pushBd("fine", &calls))
	if !errors.Is(err, errFound) || !strings.Contains(out, "dolt issues tt-9 @cccccccccccc title:1: matches denylist line") {
		t.Fatalf("scan with a deleted bead in Dolt history = %v:\n%s", err, out)
	}
	if strings.Contains(out, "zebrafish") {
		t.Errorf("the report repeats the denylisted text:\n%s", out)
	}

	// An unreadable history refuses the push, and still reports what the
	// scan found before it stopped, without the text.
	f = newPushFixture(t)
	useDolt(historyDolt(`not json`))
	out, err = f.scan(t, pushBd("planted zebrafish-42", &calls))
	if err == nil || errors.Is(err, errFound) || !strings.Contains(err.Error(), "Dolt history") {
		t.Fatalf("scan with unreadable Dolt history = %v, want a refusal", err)
	}
	if !strings.Contains(out, "before the scan stopped") || !strings.Contains(out, "tt-1 notes:1: matches denylist line") {
		t.Errorf("the refusal does not report the findings made before it:\n%s", out)
	}
	if strings.Contains(out, "zebrafish") {
		t.Errorf("the report repeats the denylisted text:\n%s", out)
	}
}
