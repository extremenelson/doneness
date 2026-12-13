package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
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
	return f
}

// keepEnv restores, after the test, the variables scanForPush and
// remoteHelper unset in this process.
func keepEnv(t *testing.T) {
	t.Helper()
	keys := append([]string{}, leak.LocalRepoEnv...)
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "BEADS_") {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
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
	key, err := leak.LedgerKey(f.root, list, selfStamp())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(f.state, "doneness", "leak-push", key)
}

// pushBd is a fake bd for one issue whose notes are given. It requires the
// scan's --sandbox --readonly flags and counts its calls.
func pushBd(notes string, calls *int) leak.BdRunner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		*calls++
		if len(args) < 2 || args[0] != "--sandbox" || args[1] != "--readonly" {
			return nil, fmt.Errorf("bd without --sandbox --readonly: %v", args)
		}
		switch strings.Join(args[2:], " ") {
		case "export --all":
			return []byte(`{"_type":"issue","id":"tt-1","notes":"` + notes + `"}` + "\n"), nil
		case "history tt-1 --json":
			return []byte(`[]`), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
}

func (f pushFixture) scan(t *testing.T, bd leak.BdRunner) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := scanForPush(context.Background(), f.root, f.list, &stderr, bd)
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
	if !errors.Is(err, errFound) || calls != 2 || !strings.Contains(out, "1 finding(s)") {
		t.Fatalf("cached scan = %v after %d bd calls:\n%s", err, calls, out)
	}
}

func TestScanForPushCleanIsCached(t *testing.T) {
	f := newPushFixture(t)
	calls := 0
	if out, err := f.scan(t, pushBd("fine", &calls)); err != nil {
		t.Fatalf("clean scan = %v:\n%s", err, out)
	}
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil || calls != 2 {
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
	if _, err := f.scan(t, pushBd("fine", &calls)); err != nil || calls != 4 {
		t.Fatalf("scan after the entry expired = %v after %d bd calls, want a rescan", err, calls)
	}

	// A new pattern changes the key, so the clean result is not reused.
	if err := os.WriteFile(f.list, []byte("zebrafish-[0-9]+\nfine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.scan(t, pushBd("fine", &calls)); !errors.Is(err, errFound) || calls != 6 {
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

// remoteHelper on a finding exits 1 and never tells git the connection is up.
func TestRemoteHelperRefusesFinding(t *testing.T) {
	f := newPushFixture(t)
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
	calls := 0
	err = remoteHelper([]string{"origin", "file://" + filepath.Join(t.TempDir(), "remote.git")}, f.list, in, &stdout, &stderr, pushBd("planted zebrafish-42", &calls))
	if code(err) != 1 {
		t.Fatalf("remoteHelper = %v, want exit 1:\n%s", err, &stderr)
	}
	if stdout.String() != "connect\n\n" {
		t.Errorf("stdout = %q, want only the capabilities reply", stdout.String())
	}
	if !strings.Contains(stderr.String(), "1 finding(s) in the ledger") {
		t.Errorf("stderr does not report the finding:\n%s", &stderr)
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
