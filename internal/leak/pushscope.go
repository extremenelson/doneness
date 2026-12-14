package leak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// What a ledger push can publish, against what the scan reads.
//
// The scan reads the ledger through bd, so it sees one Dolt database, the
// one .beads/metadata.json names, and in it one branch, the one checked out.
// A push carries more than that when it comes from another database, or
// when the database holds other branches or tags: Dolt's git remote keeps
// every ref it was ever sent, and a push of one branch publishes the chunks
// of that branch, whichever it is. It carries wisps' history too if a commit
// ever held wisp data, which bd's dolt_ignore rules normally prevent. The
// push guard refuses those cases instead of publishing what it never read.

// DoltRunner runs the dolt CLI with args in dir and returns its stdout.
// Tests replace it.
type DoltRunner func(ctx context.Context, dir string, args ...string) ([]byte, error)

// RunDolt is the DoltRunner that runs the dolt on PATH.
func RunDolt(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return run(ctx, dir, "dolt", args...)
}

// PushDatabase checks that gitDir, the Dolt git-remote cache a push runs
// from, belongs to the database bd reads in the ledger at root, and returns
// that database's directory relative to root.
func PushDatabase(root, gitDir string) (string, error) {
	abs, err := filepath.Abs(gitDir)
	if err != nil {
		return "", err
	}
	i := strings.LastIndex(abs+string(filepath.Separator), remoteCacheDir)
	if i < 0 {
		return "", errors.New("GIT_DIR is not a Dolt git-remote cache")
	}
	// This function's errors name only paths relative to the ledger: it
	// runs before the denylist is loaded, so the ledger's path cannot be
	// checked here.
	dbDir := abs[:i]
	rel, err := filepath.Rel(root, dbDir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("the pushing Dolt database is outside the ledger")
	}
	want, err := LedgerDatabase(root)
	if err != nil {
		return "", err
	}
	if rel != want {
		return "", fmt.Errorf("the push comes from the Dolt database at %s, but bd reads %q (dolt_database in %s, or %q where it names none), "+
			"so the scan would read a different database than the push publishes", rel, filepath.Base(want), filepath.Join(".beads", "metadata.json"), defaultDoltDatabase)
	}
	return rel, nil
}

// defaultDoltDatabase is the database bd 1.3.4 opens in embeddeddolt/ when
// metadata.json's dolt_database is unset or empty.
const defaultDoltDatabase = "beads"

// LedgerDatabase returns the directory, relative to root, of the Dolt
// database bd reads in the ledger at root, or an error where the guard cannot
// tell. The push guard runs it on the live ledger and again on the copy it
// scans, which is read later and may differ.
//
// Only .beads/metadata.json names the database: on bd 1.3.4, an embedded
// ledger's database did not move for config.yaml's dolt.mode, dolt.data-dir,
// dolt.host or dolt.database, nor for BD_DOLT_HOST or BD_SOCKET. What did
// move it, BEADS_* and BD_* variables and the same keys in .beads/.env, the
// scan keeps away from bd (IsolateSnapshot and the scan's environment).
func LedgerDatabase(root string) (string, error) {
	// bd follows a redirect to another ledger's .beads, so the scan would
	// read that ledger's database, not the one pushing.
	redirect := filepath.Join(".beads", "redirect")
	if _, err := os.Lstat(filepath.Join(root, redirect)); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the ledger has %s, so bd reads another ledger than the one pushing; push from the ledger it names", redirect)
	}
	meta := filepath.Join(".beads", "metadata.json")
	b, err := os.ReadFile(filepath.Join(root, meta))
	if err != nil {
		return "", fmt.Errorf("cannot tell which Dolt database bd reads: %s: %w", meta, errors.Unwrap(err))
	}
	var m struct {
		DoltDatabase string `json:"dolt_database"`
		DoltMode     string `json:"dolt_mode"`
		DoltDataDir  string `json:"dolt_data_dir"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return "", fmt.Errorf("cannot tell which Dolt database bd reads: %s: %w", meta, err)
	}
	if m.DoltDatabase == "" {
		m.DoltDatabase = defaultDoltDatabase
	}
	// A name that is not one directory would put the database elsewhere.
	if m.DoltDatabase != filepath.Base(m.DoltDatabase) || m.DoltDatabase == "." || m.DoltDatabase == ".." {
		return "", fmt.Errorf("%s names a dolt_database that is not a plain name", meta)
	}
	// Only the embedded layout ties a database directory to the one bd reads;
	// in another mode bd may read a server while an old embedded copy of the
	// same name pushes, so the guard refuses what it cannot verify.
	if m.DoltMode != "" && m.DoltMode != "embedded" {
		return "", fmt.Errorf("%s has dolt_mode %q; the push guard verifies only embedded-mode ledgers", meta, m.DoltMode)
	}
	// A data-dir moves the database bd reads out of the ledger, so a push
	// from the copy left in embeddeddolt/ would be scanned as the other one.
	if m.DoltDataDir != "" {
		return "", fmt.Errorf("%s sets dolt_data_dir, so bd reads a database outside the ledger; the push guard verifies only the database in .beads/embeddeddolt", meta)
	}
	return filepath.Join(".beads", "embeddeddolt", m.DoltDatabase), nil
}

// IsolateSnapshot strips the ledger copy at snap down to what a scan of the
// database at db (relative to snap) reads: it removes .beads/.env, whose
// BEADS_* and BD_* keys bd 1.3.4 imports and which can move the database bd
// reads, and every other database directory (one holding .dolt) in db's
// parent, so bd in the copy can read db or nothing. db is kept by identity,
// not by name, since a case-insensitive file system opens it under any
// casing; a copy without db is an error, so the scan never reads nothing.
func IsolateSnapshot(snap, db string) error {
	if err := os.Remove(filepath.Join(snap, ".beads", ".env")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	keep, err := os.Stat(filepath.Join(snap, db, ".dolt"))
	if err != nil || !keep.IsDir() {
		return fmt.Errorf("the ledger copy has no Dolt database at %s", db)
	}
	parent := filepath.Join(snap, filepath.Dir(db))
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, e := range entries {
		dolt, err := os.Stat(filepath.Join(parent, e.Name(), ".dolt"))
		if err != nil || !dolt.IsDir() || os.SameFile(dolt, keep) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(parent, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// PushScope refuses a ledger whose Dolt database holds anything a push could
// publish besides the branch bd has checked out: another branch, a tag, or a
// commit that holds wisp tables. The scan does not vouch for wisps' history,
// because bd keeps them out of commits with dolt_ignore; a ledger whose rule
// was removed would publish them. dir is the ledger root bd runs in and
// dbDir its Dolt database directory. Tags and wisp commits are read with the
// dolt CLI; with dolt nil (no dolt on PATH) they are not checked, and the
// README lists that limit.
func PushScope(ctx context.Context, dir, dbDir string, d *Denylist, bd BdRunner, dolt DoltRunner) error {
	// Ask bd where it reads, a backstop for a setting LedgerDatabase does
	// not know of. bd where names only the directory of databases, not the
	// one bd opens in it; IsolateSnapshot leaves that directory holding the
	// pushing database alone, so the directory settles the database too.
	out, err := bd(ctx, dir, "where", "--json")
	if err != nil {
		return d.SafeErr(err)
	}
	var where struct {
		DatabasePath string `json:"database_path"`
	}
	if err := json.Unmarshal(out, &where); err != nil || where.DatabasePath == "" {
		return errors.New("reading bd where: no database_path in its output")
	}
	if !samePath(where.DatabasePath, filepath.Dir(dbDir)) {
		return errors.New("bd reads its Dolt databases from another directory than the one pushing, so the scan would read a different database than the push publishes")
	}
	out, err = bd(ctx, dir, "branch", "--json")
	if err != nil {
		return d.SafeErr(err)
	}
	var br struct {
		Branches []string
		Current  *string
	}
	if err := json.Unmarshal(out, &br); err != nil || br.Current == nil || len(br.Branches) == 0 {
		return errors.New("reading bd branch: no branch list in its output")
	}
	var others []string
	for _, b := range br.Branches {
		if b != *br.Current {
			others = append(others, d.name(b))
		}
	}
	if len(others) > 0 {
		// A merged branch still exists, and bd cannot delete one, so the
		// way out is the dolt CLI.
		// SafeErr too: a pattern can match across the joined names.
		return d.SafeErr(fmt.Errorf("the ledger's Dolt database has branches besides %s (%s), and a push can publish them unscanned; "+
			"delete them first with the dolt CLI (dolt branch -d <name>, or -D for an unmerged branch, run in the ledger's .beads/embeddeddolt/%s)", d.name(*br.Current), strings.Join(others, ", "), d.name(filepath.Base(dbDir))))
	}
	if dolt == nil {
		return nil
	}
	// A count always comes back as one row, so output dolt changed cannot
	// read as "none" (dolt prints {} for a query with no rows). dolt_diff
	// lists the uncommitted changes as WORKING and STAGED; only commits are
	// published. A schema-only change (a table created) carries no text.
	out, err = dolt(ctx, dbDir, "sql", "-r", "json", "-q",
		"SELECT (SELECT COUNT(*) FROM dolt_tags) AS tag_count, "+
			"(SELECT COUNT(DISTINCT commit_hash) FROM dolt_diff WHERE table_name LIKE 'wisp%' AND data_change AND commit_hash NOT IN ('WORKING','STAGED')) AS wisp_commits")
	if err != nil {
		return d.SafeErr(fmt.Errorf("reading the ledger's Dolt tags and commits: %w", err))
	}
	var refs struct {
		Rows []struct {
			TagCount    *int `json:"tag_count"`
			WispCommits *int `json:"wisp_commits"`
		}
	}
	if err := json.Unmarshal(out, &refs); err != nil || len(refs.Rows) != 1 || refs.Rows[0].TagCount == nil || refs.Rows[0].WispCommits == nil {
		return errors.New("reading the ledger's Dolt tags and commits: no tag or wisp count in dolt's output")
	}
	if n := *refs.Rows[0].TagCount; n > 0 {
		return fmt.Errorf("the ledger's Dolt database has %d tag(s), and a push can publish them unscanned; delete them first", n)
	}
	if n := *refs.Rows[0].WispCommits; n > 0 {
		return fmt.Errorf("the ledger's Dolt history has %d commit(s) that hold wisp table data, which bd keeps out of commits "+
			"(dolt_ignore), and a push would publish them unscanned; the history must be rewritten before a push (see 'Limits' in the doneness README)", n)
	}
	return nil
}

// samePath reports whether a and b name the same directory, after symlinks
// (a temporary directory is often reached through one, as /tmp on macOS).
func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
