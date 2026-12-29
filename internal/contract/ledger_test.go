package contract

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/extremenelson/doneness/internal/intake"
	"github.com/extremenelson/doneness/internal/leak"
	"github.com/extremenelson/doneness/internal/metrics"
)

const (
	loopRun = "loop-run:20260102T030405Z-1"
	ulid    = `[0-9A-HJKMNP-TV-Z]{26}`
)

// ledger makes a repository with a bd ledger in it. The remote of both is a
// bare repository in the same temporary directory.
func (e *env) ledger() string {
	e.Helper()
	remote, dir := filepath.Join(e.tmp, "remote.git"), filepath.Join(e.tmp, "led")
	e.must(e.tmp, "git", "init", "-q", "--bare", remote)
	e.must(e.tmp, "git", "init", "-q", dir)
	e.must(dir, "git", "remote", "add", "origin", remote)
	e.must(dir, "git", "commit", "-q", "--allow-empty", "-m", "start")
	e.must(dir, "git", "push", "-q", "-u", "origin", "HEAD")
	e.must(dir, "bd", "init", "--prefix", "ct", "--quiet")
	e.must(dir, "bd", "config", "set", "dolt.auto-push", "false")
	e.must(dir, "bd", "dolt", "remote", "add", "origin", "git+file://"+remote)
	return dir
}

// create makes a bead with acceptance criteria and returns its ID.
func (e *env) create(dir, title string, args ...string) string {
	e.Helper()
	c := e.must(dir, "bd", append([]string{"create", title, "--silent", "--acceptance", "It is done."}, args...)...)
	id := strings.TrimSpace(string(c.out))
	e.holds(c.line, map[string]any{"id": id}, field{"id", matches(`^ct-[A-Za-z0-9._-]+$`)})
	return id
}

// The Go code that reads a tool takes a function that runs it. These run it
// here, so what is checked is the output of the commands the code really runs.

func (e *env) runner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	c := e.run(dir, name, args...)
	if c.code != 0 {
		return c.out, fmt.Errorf("%s", c)
	}
	return c.out, ctx.Err()
}

func (e *env) bd(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return e.runner(ctx, dir, "bd", args...)
}

// guarded runs bd as the push guard does.
func (e *env) guarded(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return e.bd(ctx, dir, append([]string{"--sandbox", "--readonly"}, args...)...)
}

func (e *env) dolt(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return e.runner(ctx, dir, "dolt", args...)
}

func (e *env) denylist() *leak.Denylist {
	e.Helper()
	d, err := leak.Load(e.write("denylist", "zebrafish-[0-9]+\n"))
	if err != nil {
		e.Fatal(err)
	}
	return d
}

// checkBd checks what doneness, bead-loop and bead-prep read from bd.
func checkBd(e *env) {
	e.needs("bd", "git")
	e.setUp()
	e.version()
	dir := e.ledger()
	ctx := context.Background()
	pick := []string{"ready", "--json", "--unassigned", "--exclude-type", "epic,decision", "--limit", "0", "--exclude-label", "needs-spec"}
	// bead-loop takes only a list for an answer, where there is no bead too.
	for _, args := range [][]string{pick, {"list", "--limit", "0", "--json"}} {
		c := e.must(dir, "bd", args...)
		e.holds(c.line, map[string]any{"answer": e.fields(c)}, field{"answer", empty})
	}
	show := func(id string) (call, any) {
		c := e.must(dir, "bd", "show", id, "--include-comments", "--json")
		return c, e.row(e.fields(c, field{"[].id", is(id)}), id)
	}

	// doneness intake: open a bead, then find it again.
	sig := intake.Signal{Source: "ci", Kind: "alarm", Key: "k", Title: "An alarm", Summary: "zebrafish-1"}
	id, did, err := intake.Record(ctx, dir, sig, "It is quiet.", func(string) bool { return false }, e.bd)
	if err != nil || did != intake.Created {
		e.Fatalf("bd: doneness intake opened no bead (%q): %v", did, err)
	}
	again, did, err := intake.Record(ctx, dir, sig, "", func(string) bool { return false }, e.bd)
	if err != nil || did != intake.Appended || again != id {
		e.Errorf("bd: a repeated signal went to %q (%q, %v), not to %q", again, did, err, id)
	}
	e.fields(e.said("bd list --external-ref"), field{"[].id", is(id)}, field{"[].status", is("open")}, field{"[].created_at", stamp}, field{"[].comment_count", number})

	head := e.create(dir, "the head", "--labels", "topic")
	waits := e.create(dir, "the dependent")
	wisp := e.create(dir, "a wisp", "--ephemeral")
	e.must(dir, "bd", "dep", "add", waits, head)
	e.create(dir, "not work: an epic", "--type", "epic")
	e.create(dir, "not work: a decision", "--type", "decision")
	e.create(dir, "not work: thin", "--labels", "needs-spec")
	held := e.create(dir, "held", "--assignee", "Other")

	// bead-loop's pick, and its claim, whose exit statuses it reads.
	c := e.must(dir, "bd", pick...)
	ready := e.fields(c, field{"[].id", text}, field{"[].title", matches("^(An alarm|the head)$")}, field{"[].priority", number})
	e.holds(c.line, e.row(ready, head), field{"labels[]", is("topic")})
	e.row(ready, id)
	e.must(dir, "bd", "update", held, "--status", "open", "--assignee", "")
	e.row(e.fields(e.must(dir, "bd", pick...)), held)
	e.must(dir, "bd", "--actor", "Tester", "update", id, "--assignee", "Tester", "--add-label", loopRun, "--if-assignee", "")
	e.exits(13, dir, "bd", "--actor", "Other", "update", id, "--assignee", "Other", "--if-assignee", "")
	e.must(dir, "bd", "--actor", "Tester", "update", id, "--claim")
	e.must(dir, "bd", "--actor", "Tester", "heartbeat", id)
	e.must(dir, "bd", "--actor", "Tester", "comments", "add", id, loopRun+" claimed: feat/contract")
	e.must(dir, "bd", "update", id, "--append-notes", "a note", "--design", "a design")

	c, v := show(id)
	e.holds(c.line, v,
		field{"status", is("in_progress")},
		field{"assignee", is("Tester")},
		field{"issue_type", is("bug")},
		field{"title", is("An alarm")},
		field{"description", text},
		field{"acceptance_criteria", is("It is quiet.")},
		field{"notes", is("a note")},
		field{"design", is("a design")},
		field{"priority", number},
		field{"comments[].author", is("Tester")},
		field{"labels[]", matches("^(signal|" + loopRun + ")$")},
		field{"comments[].text", text},
		field{"comments[].created_at", utcStamp},
		field{"heartbeat_at", stamp},
	)
	c, v = show(waits)
	e.holds(c.line, v,
		field{"comment_count", is(0.0)},
		field{"dependencies[].id", is(head)},
		field{"dependencies[].dependency_type", is("blocks")},
		field{"dependencies[].status", is("open")},
	)
	// bead-prep reads a dependency from the list, where it has other names.
	c = e.must(dir, "bd", "list", "--limit", "0", "--json")
	e.holds(c.line, e.row(e.fields(c), waits),
		field{"dependencies[].type", is("blocks")},
		field{"dependencies[].issue_id", is(waits)},
		field{"dependencies[].depends_on_id", is(head)},
	)
	c = e.must(dir, "bd", "list", "--label-pattern", "loop-run:*", "--status", "in_progress", "--assignee", "Tester", "--limit", "0", "--json")
	e.fields(c, field{"[].id", is(id)}, field{"[].labels[]", text})
	e.must(dir, "bd", "close", head, "--reason", "merged")
	c, v = show(head)
	e.holds(c.line, v, field{"status", is("closed")}, field{"close_reason", is("merged")})

	// doneness metrics.
	rep, err := metrics.Build(ctx, metrics.Options{Dir: dir, From: time.Now().Add(-time.Hour), Now: time.Now().Add(time.Hour), Run: e.runner})
	if err != nil {
		e.Errorf("bd: doneness metrics does not read the ledger: %v", err)
	} else if len(rep.Slots.Runs) != 1 {
		e.Errorf("bd: doneness metrics finds %d loop runs in the comments, not 1", len(rep.Slots.Runs))
	}

	// doneness leak: the ledger scan, the push guard and install --check.
	d := e.denylist()
	for _, bd := range []leak.BdRunner{e.bd, e.guarded} {
		found, err := leak.Beads(ctx, dir, d, bd)
		if err != nil || len(found) == 0 {
			e.Errorf("bd: doneness leak finds %d places with the planted text: %v", len(found), err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(e.said("export --all").out)), "\n") {
			c := call{line: "bd export --all", out: []byte(line)}
			e.fields(c, field{"_type", text})
			if strings.Contains(line, `"a wisp"`) {
				e.fields(c, field{"id", is(wisp)}, field{"ephemeral", is(true)})
			}
		}
		e.fields(e.said("count --json"), field{"count", is(7.0)})
		c = e.said("list --all", "--include-infra", "--brief")
		e.holds(c.line, e.row(e.fields(c, field{"[].id", text}), wisp), field{"ephemeral", is(true)})
		e.fields(e.said("history "+head), field{"[].CommitHash", text}, field{"[].Committer", text}, field{"[].Issue.id", is(head)})
	}

	db := e.database(dir)
	if err := leak.PushScope(ctx, dir, db, d, e.guarded, nil); err != nil {
		e.Errorf("bd: the push guard does not read the ledger: %v", err)
	}
	e.fields(e.said("branch --json"), field{"branches[]", is("main")}, field{"current", is("main")})
	e.fields(e.must(dir, "bd", "dolt", "remote", "list", "--json"),
		field{"[].name", is("origin")}, field{"[].url", matches(`^git\+file://.*/remote\.git$`)})

	// Only a ledger with a backup names one.
	e.fields(e.must(dir, "bd", "--sandbox", "--readonly", "backup", "status", "--json"), field{"dolt.configured", is(false)})
	backup := filepath.Join(e.tmp, "backup")
	if err := os.Mkdir(backup, 0o755); err != nil {
		e.Fatal(err)
	}
	e.must(dir, "bd", "backup", "init", backup)
	e.fields(e.must(dir, "bd", "--sandbox", "--readonly", "backup", "status", "--json"),
		field{"dolt.configured", is(true)}, field{"dolt.backup_url", matches("^file:///")})
}

// database is the directory of the ledger's Dolt database, by both of the
// ways the code finds it: bd where, and the ledger's own metadata.json.
func (e *env) database(dir string) string {
	e.Helper()
	where, _ := e.fields(e.must(dir, "bd", "where", "--json"), field{"database_path", matches("^/")}).(map[string]any)
	path, _ := where["database_path"].(string)
	dbs, err := filepath.Glob(filepath.Join(path, "[^.]*"))
	if err != nil || len(dbs) != 1 {
		e.Errorf("bd: field database_path: bead-loop wants one entry in %s, not %q: %v", path, dbs, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".beads", "metadata.json"))
	if err != nil {
		e.Fatalf("bd: the ledger has no metadata.json: %v", err)
	}
	e.fields(call{line: ".beads/metadata.json", out: b}, field{"dolt_database", text}, field{"dolt_mode", is("embedded")})
	db, err := leak.LedgerDatabase(dir)
	if err != nil {
		e.Fatalf("bd: the push guard does not find the ledger's database: %v", err)
	}
	return filepath.Join(dir, db)
}

// checkDolt checks what the push guard and bead-loop read from the dolt CLI
// in a ledger's database.
func checkDolt(e *env) {
	e.needs("dolt", "bd", "git")
	e.setUp()
	e.version()
	dir := e.ledger()
	ctx := context.Background()
	id := e.create(dir, "a bead with zebrafish-1")
	e.must(dir, "bd", "update", id, "--title", "a bead")
	db := e.database(dir)
	d := e.denylist()

	if err := leak.PushScope(ctx, dir, db, d, e.guarded, e.dolt); err != nil {
		e.Errorf("dolt: the push guard does not read the ledger's refs: %v", err)
	}
	e.fields(e.said("dolt sql", "tag_count"),
		field{"rows[].tag_count", is(0.0)}, field{"rows[].branch_count", is(1.0)},
		field{"rows[].active_branch", is("main")}, field{"rows[].wisp_commits", is(0.0)})

	ids, err := leak.DoltCommittedIDs(db, e.dolt)(ctx)
	if err != nil || !ids[id] {
		e.Errorf("dolt: the committed IDs are %v, without %s: %v", ids, id, err)
	}
	e.fields(e.said("dolt sql", "dolt_history_wisps"), field{"rows[].id", kind{"a string", func(v any) bool { _, ok := v.(string); return ok }}})

	found, err := leak.DoltHistory(ctx, db, d, e.dolt, nil)
	if err != nil || len(found) == 0 {
		e.Errorf("dolt: the history scan finds %d places with the planted text: %v", len(found), err)
	}
	e.fields(e.said("dolt sql", "DISTINCT table_name"), field{"rows[].table_name", text})
	e.fields(e.said("dolt sql", "dolt_diff_issues"),
		field{"rows[].to_commit", text}, field{"rows[].from_commit", text}, field{"rows[].to_id", is(id)}, field{"rows[].to_title", text})
	e.fields(e.said("dolt sql", "SELECT * FROM dolt_log"), field{"rows[].commit_hash", text}, field{"rows[].message", text})

	// dolt answers {} for no rows, which the history scan reads as none.
	if c := e.must(db, "dolt", "sql", "-r", "json", "-q", "SELECT id FROM issues WHERE id = ''"); strings.TrimSpace(string(c.out)) != "{}" {
		e.Errorf("dolt: want {} for no rows, got %s", c)
	}

	// bead-loop's unpublished count, before and after a write.
	e.must(dir, "bd", "dolt", "push")
	count := func() string {
		c := e.must(dir, "dolt", "-C", db, "sql", "-r", "csv", "-q", "select count(*) as unpublished from dolt_log('origin/main..HEAD')")
		lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(c.out), "\r", "")), "\n")
		if len(lines) != 2 || lines[0] != "unpublished" {
			e.Fatalf("dolt: want the line unpublished and then a count from %s", c)
		}
		e.holds(c.line, map[string]any{"unpublished": lines[1]}, field{"unpublished", matches("^[0-9]+$")})
		return lines[1]
	}
	if n := count(); n != "0" {
		e.Errorf("dolt: field unpublished: %q after a push, not 0", n)
	}
	e.must(dir, "bd", "comments", "add", id, "one more")
	if n := count(); n == "0" {
		e.Errorf("dolt: field unpublished: 0 after a write that was not pushed")
	}

	// Another machine pushes first. bead-loop pulls and tries again only where
	// the refusal has this word in it.
	e.must(e.tmp, "dolt", "config", "--global", "--add", "user.name", "Tester")
	e.must(e.tmp, "dolt", "config", "--global", "--add", "user.email", "tester@example.invalid")
	other := filepath.Join(e.tmp, "other")
	e.must(e.tmp, "dolt", "clone", "git+file://"+filepath.Join(e.tmp, "remote.git"), other)
	e.must(other, "dolt", "commit", "--allow-empty", "-m", "from another machine")
	e.must(other, "dolt", "push", "origin", "main")
	if c := e.run(dir, "bd", "dolt", "push"); c.code == 0 || !strings.Contains(c.String(), "non-fast-forward") {
		e.Errorf("dolt: want a push refused as non-fast-forward, got %s", c)
	}
}

// checkBops checks what bead-loop reads from bops, by claiming, giving back
// and landing beads.
func checkBops(e *env) {
	e.needs("bops", "bd", "git")
	e.setUp()
	e.version()
	dir := e.ledger()
	// bops answers one command on a bead with one object. bead-loop trusts its
	// outcome only beside the exit status that goes with it.
	answer := func(code int, outcome, in, command, id string, args []string, want ...field) {
		e.Helper()
		c := e.exits(code, in, "bops", append(append([]string{command, id}, args...), "--json")...)
		e.fields(c, append(want, field{"id", is(id)}, field{"outcome", is(outcome)})...)
	}
	run := field{"run", matches("^" + ulid + "$")}
	labels := func(id string) (call, any) {
		c := e.must(dir, "bd", "show", id, "--json")
		return c, e.row(e.fields(c), id)
	}

	e.fields(e.must(dir, "bops", "doctor", "--json"),
		field{"checks[].id", matches("^[a-z_]+$")}, field{"checks[].status", is("ok")}, field{"checks[].detail", text}, field{"failed", list})

	thin := strings.TrimSpace(string(e.must(dir, "bd", "create", "no criteria", "--silent").out))
	e.fields(e.must(dir, "bops", "lint", thin, "--json"),
		field{"id", is(thin)}, field{"workable", is(false)},
		field{"fails[].id", is("W01")}, field{"fails[].rule", text},
		field{"warns[].id", matches(`^W[0-9]+[a-z]?$`)}, field{"warns[].rule", text})
	id := e.create(dir, "a bead")
	e.fields(e.must(dir, "bops", "lint", id, "--json"), field{"workable", is(true)}, field{"fails", empty}, field{"warns", list})

	// A claim, the same run's second one, and another worktree's, which loses.
	answer(0, "claimed", dir, "claim", id, nil, run)
	c, v := labels(id)
	e.holds(c.line, v, field{"labels[]", matches("^run:" + ulid + "$")})
	answer(0, "held", dir, "claim", id, nil, run)
	other := filepath.Join(e.tmp, "other")
	e.must(dir, "git", "worktree", "add", "-q", other)
	answer(3, "lost", other, "claim", id, nil,
		field{"holder.actor", is("Tester")}, field{"holder.run", run.is}, field{"holder.age_minutes", number})

	note := []string{"--file", e.write("note", "NEXT: still working\n")}
	answer(0, "noted", dir, "note", id, note)
	// bead-loop deletes the saved copy only where it is right in TMPDIR, which
	// can have another spelling up to its last two names.
	tmp := filepath.Join(filepath.Base(filepath.Dir(e.tmp)), filepath.Base(e.tmp))
	answer(3, "refused", other, "note", id, note, field{"saved_to", matches("/" + regexp.QuoteMeta(tmp) + `/bops-note-[^/]*$`)})
	stale := func(want ...field) {
		e.Helper()
		e.fields(e.must(dir, "bops", "stale", "--older-than", "1ms", "--all-machines=true", "--json"),
			append(want, field{"stale[].id", is(id)}, field{"stale[].same_machine", is(true)}, field{"orphans", list})...)
	}
	stale()

	// Done is refused until the bead is landed. bead-loop lands a merge
	// request with --verify, which asks its host; a commit asks nobody.
	answer(3, "refused", dir, "release", id, []string{"--reason", "done"}, field{"detail", text})
	sha := strings.TrimSpace(string(e.must(dir, "git", "rev-parse", "HEAD").out))
	answer(0, "landed", dir, "land", id, []string{"--forge", "none", "--ref", sha, "--sha", sha})
	answer(0, "released", dir, "release", id, []string{"--reason", "done"})
	c, v = labels(id)
	e.holds(c.line, v, field{"labels[]", is("bops:landing")})

	// A claim whose bead was given back without bops.
	lost := e.create(dir, "given back by hand")
	answer(0, "claimed", dir, "claim", lost, nil, run)
	e.must(dir, "bd", "update", lost, "--status", "open", "--assignee", "")
	e.fields(e.must(dir, "bops", "stale", "--older-than", "1ms", "--all-machines=true", "--json"),
		field{"orphans[].id", is(lost)}, field{"orphans[].same_machine", is(true)})

	// With the lock's remote away. bead-loop matches the start of the two
	// warnings.
	id = e.create(dir, "another bead")
	answer(0, "claimed", dir, "claim", id, nil, run)
	remote, away := filepath.Join(e.tmp, "remote.git"), filepath.Join(e.tmp, "away.git")
	if err := os.Rename(remote, away); err != nil {
		e.Fatal(err)
	}
	stale(field{"warnings[]", matches("^claim refs are as of the last sync")})
	answer(0, "noted", dir, "note", id, note, field{"warnings[]", matches("^claim not refreshed")})
	answer(1, "unreachable", dir, "claim", thin, nil, field{"error", text})
	if err := os.Rename(away, remote); err != nil {
		e.Fatal(err)
	}

	// With only the ledger's remote away, so bops gives back the lock and
	// cannot publish that. bead-loop reads a ref_pending as well, which has no
	// such simple cause and is not checked.
	e.must(dir, "bd", "dolt", "remote", "remove", "origin")
	e.must(dir, "bd", "dolt", "remote", "add", "origin", "git+file://"+away)
	answer(0, "released", dir, "release", id, append([]string{"--reason", "abandoned"}, note...), field{"ledger_pending", is(true)})
}
