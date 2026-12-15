package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/leak"
)

// The ledger guard end to end: real bd, dolt and bops, an isolated HOME and
// global git config, and a bare repository standing in for GitHub. After
// `doneness leak install --apply`, a clean ledger publishes through the
// guard, and with a denylisted bead planted every publish path is refused
// and the remote does not move.

const plantedText = "planted zebrafish-42 note"

type ledgerEnv struct {
	t      *testing.T
	env    []string
	bin    string
	remote string
	led    string
}

func newLedgerEnv(t *testing.T) *ledgerEnv {
	t.Helper()
	// About two and a half minutes, most of it Dolt and bops retrying each
	// refused push, so it runs on request: make guard-test.
	if os.Getenv("DONENESS_LEDGER_E2E") != "1" {
		t.Skip("end-to-end ledger test; set DONENESS_LEDGER_E2E=1 (make guard-test) to run it")
	}
	for _, tool := range []string{"bd", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	tmp := t.TempDir()
	e := &ledgerEnv{t: t, bin: filepath.Join(tmp, "bin"), remote: filepath.Join(tmp, "remote.git"), led: filepath.Join(tmp, "led")}
	home := filepath.Join(tmp, "home")
	for _, d := range []string{e.bin, home, e.led} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	deny := filepath.Join(tmp, "denylist")
	if err := os.WriteFile(deny, []byte("zebrafish-[0-9]+\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(e.bin, "doneness"), ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	e.env = []string{
		"HOME=" + home,
		"PATH=" + e.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".state"),
		"DONENESS_DENYLIST=" + deny,
		"TMPDIR=" + tmp,
		"BD_ACTOR=tester",
	}
	if v := os.Getenv("GOCACHE"); v != "" {
		e.env = append(e.env, "GOCACHE="+v)
	}
	e.must(tmp, "git", "config", "--global", "user.name", "Tester")
	e.must(tmp, "git", "config", "--global", "user.email", "tester@example.invalid")
	e.must(tmp, "git", "config", "--global", "init.defaultBranch", "main")

	// The stand-in remote needs a branch before Dolt will push to it.
	e.must(tmp, "git", "init", "-q", "--bare", e.remote)
	seed := filepath.Join(tmp, "seed")
	e.must(tmp, "git", "init", "-q", seed)
	e.must(seed, "git", "commit", "-q", "--allow-empty", "-m", "seed")
	e.must(seed, "git", "push", "-q", e.remote, "HEAD:refs/heads/main")

	e.must(e.led, "git", "init", "-q")
	// As in a real clone, the code and the ledger share one repository: bops
	// keeps its lock there and requires that. The code remote is the plain
	// path, as a code remote is the scp form on GitHub, so its pushes are not
	// the ledger's URL and are not rerouted.
	e.must(e.led, "git", "remote", "add", "origin", e.remote)
	e.must(e.led, "bd", "init", "--prefix", "tt", "--quiet")
	e.must(e.led, "bd", "config", "set", "dolt.auto-push", "false")
	e.must(e.led, "bd", "dolt", "remote", "add", "origin", "git+file://"+e.remote)
	return e
}

func (e *ledgerEnv) run(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = e.env
	timer := time.AfterFunc(4*time.Minute, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (e *ledgerEnv) must(dir, name string, args ...string) string {
	e.t.Helper()
	return e.mustT(e.t, dir, name, args...)
}

// mustT is must failing t, for subtests: a subtest must not fail its parent.
func (e *ledgerEnv) mustT(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	out, err := e.run(dir, name, args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

// refs is the remote's ledger refs, as for-each-ref prints them. Other refs
// (bops's lock) may move on a refused publish.
func (e *ledgerEnv) refs(t *testing.T) string {
	t.Helper()
	return e.mustT(t, e.remote, "git", "for-each-ref", "refs/dolt/", "refs/heads/__dolt_remote_info__")
}

func (e *ledgerEnv) install() {
	e.t.Helper()
	out := e.must(e.led, filepath.Join(e.bin, "doneness"), "leak", "install", "--apply", "--bin", e.bin)
	if !strings.Contains(out, "ADDED") || !strings.Contains(out, "LINKED") {
		e.t.Fatalf("install did not add the rule and the link:\n%s", out)
	}
	e.must(e.led, filepath.Join(e.bin, "doneness"), "leak", "install", "--check", "--bin", e.bin)
}

// refused runs a publish path and checks that the guard refused it and the
// remote did not move.
func (e *ledgerEnv) refused(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	before := e.refs(t)
	out, _ := e.run(dir, name, args...)
	// A refusal for a setup error says "ledger push refused" too; only a
	// finding proves the scan saw the planted bead.
	if !strings.Contains(out, "ledger push refused: 1 finding(s) in the ledger") {
		t.Errorf("the guard did not refuse the push for the planted bead; output:\n%s", out)
	}
	// bd echoes the bead it wrote; the guard's own lines never hold the text.
	for _, line := range strings.Split(out, "\n") {
		if (strings.Contains(line, "denylist") || strings.Contains(line, "doneness")) && strings.Contains(line, "zebrafish") {
			t.Errorf("the guard repeats the denylisted text: %q", line)
		}
	}
	if after := e.refs(t); after != before {
		t.Errorf("the remote moved:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestLedgerGuardEndToEnd(t *testing.T) {
	e := newLedgerEnv(t)
	e.install()

	// A clean ledger publishes through the guard, a wisp in it included:
	// bd keeps wisps out of commits, so the scope check and the scan pass.
	issue := strings.TrimSpace(e.must(e.led, "bd", "create", "a clean issue", "--silent"))
	wisp := strings.TrimSpace(e.must(e.led, "bd", "create", "a clean wisp", "--ephemeral", "--silent"))
	e.must(e.led, "bd", "dolt", "push")
	clean := e.refs(t)
	if !strings.Contains(clean, "refs/dolt/data") {
		t.Fatalf("the clean push did not reach the remote:\n%s", clean)
	}

	// The guard's committed-IDs query, run by the real dolt on a real bd
	// ledger, names the issue and leaves out the wisp, so the guard skips
	// the wisp's history call rather than falling back to every issue's.
	t.Run("committed IDs", func(t *testing.T) {
		if _, err := exec.LookPath("dolt"); err != nil {
			t.Skip("dolt not on PATH")
		}
		db, err := filepath.Glob(filepath.Join(e.led, ".beads", "embeddeddolt", "*", ".dolt"))
		if err != nil || len(db) != 1 {
			t.Fatalf("expected one embedded database, got %v (%v)", db, err)
		}
		dolt := func(ctx context.Context, dir string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, "dolt", args...)
			cmd.Dir = dir
			cmd.Env = e.env
			return cmd.Output()
		}
		ids, err := leak.DoltCommittedIDs(filepath.Dir(db[0]), dolt)(context.Background())
		if err != nil || issue == "" || wisp == "" || !ids[issue] || ids[wisp] {
			t.Errorf("committed IDs = %v, %v; want %q in and %q out", ids, err, issue, wisp)
		}
	})

	// A real Dolt tag, made after the clean push cached its result, is
	// refused for: the tag changes the ledger's key, so the cached clean
	// result does not stand, and the dolt CLI counts it. The scan reads one
	// branch, and a tag can hold commits outside it. The tag goes again after,
	// so the later subtests' refusals are for what they plant.
	t.Run("dolt tag", func(t *testing.T) {
		if _, err := exec.LookPath("dolt"); err != nil {
			t.Skip("dolt not on PATH")
		}
		db, err := filepath.Glob(filepath.Join(e.led, ".beads", "embeddeddolt", "*", ".dolt"))
		if err != nil || len(db) != 1 {
			t.Fatalf("expected one embedded database, got %v (%v)", db, err)
		}
		dir := filepath.Dir(db[0])
		// The ledger's part of the push guard's cache key.
		cached := func() string {
			t.Helper()
			key, err := leak.LedgerKey(e.led)
			if err != nil {
				t.Fatal(err)
			}
			return key
		}
		// dolt tags with the identity in its own global config.
		e.mustT(t, dir, "dolt", "config", "--global", "--add", "user.name", "Tester")
		e.mustT(t, dir, "dolt", "config", "--global", "--add", "user.email", "tester@example.invalid")
		before := cached()
		e.mustT(t, dir, "dolt", "tag", "v1")
		defer e.mustT(t, dir, "dolt", "tag", "-d", "v1")
		if cached() == before {
			t.Error("a Dolt tag did not change the ledger's key, so a cached clean result would let it through")
		}
		// A push with nothing new on the branch never reaches git, so the
		// guard would not run: the branch gains a clean issue too.
		e.mustT(t, e.led, "bd", "create", "another clean issue", "--quiet")
		refsBefore := e.refs(t)
		out, err := e.run(e.led, "bd", "dolt", "push")
		if err == nil || !strings.Contains(out, "ledger push refused") || !strings.Contains(out, "1 tag(s)") || !strings.Contains(out, "dolt tag -d <name>") {
			t.Errorf("a push with a Dolt tag was not refused for it (err %v):\n%s", err, out)
		}
		if after := e.refs(t); after != refsBefore {
			t.Errorf("a push with a Dolt tag moved the remote:\nbefore:\n%s\nafter:\n%s", refsBefore, after)
		}
	})

	id := strings.TrimSpace(e.must(e.led, "bd", "create", plantedText, "--silent"))
	if id == "" {
		t.Fatal("bd create printed no ID")
	}

	t.Run("bd dolt push", func(t *testing.T) { e.refused(t, e.led, "bd", "dolt", "push") })
	t.Run("bd sync", func(t *testing.T) { e.refused(t, e.led, "bd", "sync") })
	t.Run("dolt push", func(t *testing.T) {
		if _, err := exec.LookPath("dolt"); err != nil {
			t.Skip("dolt not on PATH")
		}
		db, err := filepath.Glob(filepath.Join(e.led, ".beads", "embeddeddolt", "*", ".dolt"))
		if err != nil || len(db) != 1 {
			t.Fatalf("expected one embedded database, got %v (%v)", db, err)
		}
		e.refused(t, filepath.Dir(db[0]), "dolt", "push", "origin", "main")
	})
	t.Run("bops sync", func(t *testing.T) {
		// Under its default lock mode a bops claim publishes through the
		// lock ref and leaves the ledger push to the next sync or release.
		if _, err := exec.LookPath("bops"); err != nil {
			t.Skip("bops not on PATH")
		}
		e.refused(t, e.led, "bops", "sync")
	})
	t.Run("bd auto-push", func(t *testing.T) {
		e.mustT(t, e.led, "bd", "config", "set", "dolt.auto-push-interval", "0s")
		e.mustT(t, e.led, "bd", "config", "set", "dolt.auto-push", "true")
		defer e.mustT(t, e.led, "bd", "config", "set", "dolt.auto-push", "false")
		e.refused(t, e.led, "bd", "update", id, "--priority", "1")
	})
	t.Run("helper missing", func(t *testing.T) {
		link := filepath.Join(e.bin, helperName)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Symlink(filepath.Join(e.bin, "doneness"), link); err != nil {
				t.Fatal(err)
			}
		}()
		before := e.refs(t)
		out, err := e.run(e.led, "bd", "dolt", "push")
		if err == nil {
			t.Errorf("a push without the helper succeeded:\n%s", out)
		}
		if after := e.refs(t); after != before {
			t.Errorf("a push without the helper moved the remote")
		}
	})
	// bd imports BEADS_* and BD_* keys from .beads/.env, and this one moves
	// bd 1.3.4 off the embedded database. The scan's copy leaves .env out, so
	// it still reads the database pushing and refuses for the planted bead.
	// dolt pushes it, since bd itself would now look for a server.
	t.Run(".env override", func(t *testing.T) {
		if _, err := exec.LookPath("dolt"); err != nil {
			t.Skip("dolt not on PATH")
		}
		env := filepath.Join(e.led, ".beads", ".env")
		if err := os.WriteFile(env, []byte("BEADS_DOLT_SERVER_MODE=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(env) }()
		db, err := filepath.Glob(filepath.Join(e.led, ".beads", "embeddeddolt", "*", ".dolt"))
		if err != nil || len(db) != 1 {
			t.Fatalf("expected one embedded database, got %v (%v)", db, err)
		}
		e.refused(t, filepath.Dir(db[0]), "dolt", "push", "origin", "main")
	})
	// Deleting the bead leaves its text in the Dolt commits a push publishes,
	// though bd no longer shows it, so the guard still refuses the push.
	t.Run("deleted bead", func(t *testing.T) {
		if _, err := exec.LookPath("dolt"); err != nil {
			t.Skip("dolt not on PATH")
		}
		e.mustT(t, e.led, "bd", "delete", id, "--force")
		if out := e.mustT(t, e.led, "bd", "export", "--all"); strings.Contains(out, "zebrafish") {
			t.Fatalf("the deleted bead is still in bd's export:\n%s", out)
		}
		e.refused(t, e.led, "bd", "dolt", "push")
	})
	// A Dolt commit that holds wisp table data is refused for it, since the
	// scan does not vouch for wisps' history. This is what keeps the push
	// scope query honest if bd renames the wisp tables or Dolt changes what
	// dolt_diff's data_change means: the query would then count 0 and pass.
	// bd 1.3.4 re-seeds its dolt_ignore rules (and commits them) whenever it
	// opens the database, so the wisp is created first, and the rule removed
	// and the wisp committed with dolt before bd runs again. Its later
	// re-seed commit does not take the wisp out of the history, so every
	// later push is refused for it, findings or not: this subtest stays
	// after every one that expects a finding alone, and before only those
	// whose refusal PushScope raises first (another Dolt branch).
	t.Run("committed wisp", func(t *testing.T) {
		if _, err := exec.LookPath("dolt"); err != nil {
			t.Skip("dolt not on PATH")
		}
		db, err := filepath.Glob(filepath.Join(e.led, ".beads", "embeddeddolt", "*", ".dolt"))
		if err != nil || len(db) != 1 {
			t.Fatalf("expected one embedded database, got %v (%v)", db, err)
		}
		dir := filepath.Dir(db[0])
		e.mustT(t, e.led, "bd", "create", "a committed wisp", "--ephemeral", "--quiet")
		e.mustT(t, dir, "dolt", "sql", "-q", "DELETE FROM dolt_ignore WHERE pattern LIKE 'wisp%'")
		e.mustT(t, dir, "dolt", "add", "-A")
		e.mustT(t, dir, "dolt", "commit", "--author", "Tester <tester@example.invalid>", "-m", "commit a wisp")
		// The commit holds the wisps table and its rows, so the refusal
		// below is for a real wisp commit, not a failed setup.
		n := strings.Fields(e.mustT(t, dir, "dolt", "sql", "-r", "csv", "-q", "SELECT COUNT(*) AS n FROM wisps AS OF 'HEAD'"))
		if len(n) != 2 || n[1] == "0" {
			t.Fatalf("the wisp was not committed: %q", n)
		}
		before := e.refs(t)
		out, err := e.run(e.led, "bd", "dolt", "push")
		if err == nil || !strings.Contains(out, "ledger push refused") || !strings.Contains(out, "commit(s) that hold wisp table data") {
			t.Errorf("a push with a committed wisp was not refused for it (err %v):\n%s", err, out)
		}
		if after := e.refs(t); after != before {
			t.Errorf("a push with a committed wisp moved the remote:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
	// Last, since bd cannot delete the branch again: a ledger with a second
	// Dolt branch is refused, because the scan reads only the checked-out
	// branch, whose findings are still reported with the refusal.
	t.Run("other dolt branch", func(t *testing.T) {
		e.mustT(t, e.led, "bd", "branch", "wip")
		before := e.refs(t)
		out, err := e.run(e.led, "bd", "dolt", "push")
		if err == nil || !strings.Contains(out, "branches besides main (wip)") {
			t.Errorf("a push with another Dolt branch was not refused for it (err %v):\n%s", err, out)
		}
		if after := e.refs(t); after != before {
			t.Errorf("a push with another Dolt branch moved the remote")
		}
	})
}
