package leak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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

// ErrDoltRelative is the error DoltOnPath returns where PATH finds dolt only
// through a relative entry, which Go will not run (exec.ErrDot).
var ErrDoltRelative = errors.New("dolt is on PATH only through a relative entry (such as . or bin), which the push guard does not run; " +
	"put dolt's directory on PATH as an absolute path")

// DoltOnPath is the dolt CLI the push guard reads the ledger's Dolt refs and
// history with, given look, exec.LookPath in use: a runner of the absolute
// path PATH finds dolt at, so every call runs the dolt that was checked; nil
// where PATH has none; and ErrDoltRelative where it finds dolt only through
// a relative entry, so the push is refused rather than left with its tags
// unchecked. A relative path that look returns without an error (as with
// GODEBUG=execerrdot=0) counts as relative too: run with the scan's working
// directory, it could name a file in the ledger.
func DoltOnPath(look func(string) (string, error)) (DoltRunner, error) {
	path, err := look("dolt")
	switch {
	case err == nil && filepath.IsAbs(path):
		return func(ctx context.Context, dir string, args ...string) ([]byte, error) {
			return run(ctx, dir, path, args...)
		}, nil
	case err == nil || errors.Is(err, exec.ErrDot):
		return nil, ErrDoltRelative
	}
	return nil, nil
}

// pushError is a push-guard refusal whose names (a path, a database name, a
// setting's value, a URL, a line git sent or an error's cause) may be
// denylisted text, apart from its own text, which the push guard wrote. The
// push guard prints one only through Withhold, which can withhold each name
// even before the denylist loads; one with no names is shown as it is. Error
// names everything, for tests and callers that filter it themselves.
type pushError struct {
	render func(name func(string) string) string
}

// PushErr is a pushError whose text is format with each of names in place
// of a verb, every name shown through the stand-in Withhold chooses.
func PushErr(format string, names ...string) error {
	return &pushError{render: func(name func(string) string) string {
		args := make([]any, len(names))
		for i, n := range names {
			args[i] = name(n)
		}
		return fmt.Sprintf(format, args...)
	}}
}

func (e *pushError) Error() string { return e.render(func(s string) string { return s }) }

// Withhold is err as the push guard may print it. A pushError has each name
// the denylist d matches, whole or on any line, replaced by "(withheld)",
// and with d nil every name, since nothing can be checked; text an error
// wraps it in is dropped, as it was never checked. Any other error is
// withheld whole with d nil, for the same reason. With d, the whole text
// must then pass too, whole and line by line, since a pattern can match
// across a name and the text around it. A nil err is nil.
func Withhold(err error, d *Denylist) error {
	if err == nil {
		return nil
	}
	var pe *pushError
	if !errors.As(err, &pe) {
		if d == nil {
			return errors.New("a refusal that cannot be checked against the denylist (withheld)")
		}
		if d.WithholdPath(err.Error()) != err.Error() {
			return errors.New("a refusal whose text matches the denylist (withheld)")
		}
		return err
	}
	text := pe.render(func(s string) string {
		if d == nil || d.WithholdPath(s) != s {
			return "(withheld)"
		}
		return s
	})
	if d == nil {
		return errors.New(text)
	}
	if d.WithholdPath(text) != text {
		return errors.New("a refusal whose text matches the denylist (withheld)")
	}
	return errors.New(text)
}

// PushDatabase checks that gitDir, the Dolt git-remote cache a push runs
// from, belongs to the database bd reads in the ledger at root, and returns
// that database's directory relative to root. It runs before the denylist is
// loaded, so an error that names anything is shown through Withhold.
func PushDatabase(root, gitDir string) (string, error) {
	abs, err := filepath.Abs(gitDir)
	if err != nil {
		return "", err
	}
	i := strings.LastIndex(abs+string(filepath.Separator), remoteCacheDir)
	if i < 0 {
		return "", PushErr("GIT_DIR is not a Dolt git-remote cache")
	}
	// The errors below name only paths relative to the ledger, never its
	// own path.
	dbDir := abs[:i]
	rel, err := filepath.Rel(root, dbDir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", PushErr("the pushing Dolt database is outside the ledger")
	}
	want, err := LedgerDatabase(root)
	if err != nil {
		return "", err
	}
	if rel != want {
		return "", PushErr("the push comes from the Dolt database at %s, but bd reads %q (dolt_database in "+filepath.Join(".beads", "metadata.json")+
			", or \""+defaultDoltDatabase+"\" where it names none), so the scan would read a different database than the push publishes", rel, filepath.Base(want))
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
	// One that cannot be checked refuses too. The Lstat error is unwrapped
	// so the message does not name the ledger's path.
	redirect := filepath.Join(".beads", "redirect")
	switch _, err := os.Lstat(filepath.Join(root, redirect)); {
	case err == nil:
		return "", PushErr("the ledger has " + redirect + ", so bd reads another ledger than the one pushing; push from the ledger it names")
	case !errors.Is(err, fs.ErrNotExist):
		return "", PushErr("the ledger's "+redirect+" could not be checked (%s); bd follows one to another ledger than the one pushing, "+
			"so the push guard refuses what it cannot check", causeOf(err))
	}
	meta := filepath.Join(".beads", "metadata.json")
	b, err := os.ReadFile(filepath.Join(root, meta))
	if err != nil {
		return "", PushErr("cannot tell which Dolt database bd reads: "+meta+": %s", causeOf(err))
	}
	var m struct {
		DoltDatabase string `json:"dolt_database"`
		DoltMode     string `json:"dolt_mode"`
		DoltDataDir  string `json:"dolt_data_dir"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		// json's message can quote the file's text.
		return "", PushErr("cannot tell which Dolt database bd reads: "+meta+": %s", err.Error())
	}
	if m.DoltDatabase == "" {
		m.DoltDatabase = defaultDoltDatabase
	}
	// A name that is not one directory would put the database elsewhere.
	if m.DoltDatabase != filepath.Base(m.DoltDatabase) || m.DoltDatabase == "." || m.DoltDatabase == ".." {
		return "", PushErr(meta + " names a dolt_database that is not a plain name")
	}
	// Only the embedded layout ties a database directory to the one bd reads;
	// in another mode bd may read a server while an old embedded copy of the
	// same name pushes, so the guard refuses what it cannot verify.
	if m.DoltMode != "" && m.DoltMode != "embedded" {
		return "", PushErr(meta+" has dolt_mode %q; the push guard verifies only embedded-mode ledgers", m.DoltMode)
	}
	// A data-dir moves the database bd reads out of the ledger, so a push
	// from the copy left in embeddeddolt/ would be scanned as the other one.
	if m.DoltDataDir != "" {
		return "", PushErr(meta + " sets dolt_data_dir, so bd reads a database outside the ledger; the push guard verifies only the database in .beads/embeddeddolt")
	}
	return filepath.Join(".beads", "embeddeddolt", m.DoltDatabase), nil
}

// causeOf is the text of the error a *PathError wraps, which names no path,
// or of err itself where it wraps none; either is a name for Withhold.
func causeOf(err error) string {
	if u := errors.Unwrap(err); u != nil {
		return u.Error()
	}
	return err.Error()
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

// ScopeRefusal is a PushScope refusal of what a push would carry beyond the
// branch the scan reads: another branch, a tag, or a commit that holds wisp
// data. bd still reads the database the push publishes, so the push guard
// scans it anyway and reports its findings with the refusal. Any other
// PushScope error (bd reading another directory, a dolt CLI that reads the
// database differently, output that cannot be read) leaves the scan unable
// to vouch for what it reads, and is not one. Its text has been through
// SafeErr where it names anything.
type ScopeRefusal struct {
	err error
	// doltUnchecked: the refusal came before the dolt CLI was checked
	// against bd's branch, so the scan must not read with it.
	doltUnchecked bool
}

func (e *ScopeRefusal) Error() string { return e.err.Error() }
func (e *ScopeRefusal) Unwrap() error { return e.err }

// DoltChecked reports whether PushScope checked, before refusing, that the
// dolt CLI has bd's branch checked out, so the scan may read Dolt with it.
func (e *ScopeRefusal) DoltChecked() bool { return !e.doltUnchecked }

// PushScope refuses a ledger whose Dolt database holds anything a push could
// publish besides the branch bd has checked out: another branch, a tag, or a
// commit that holds wisp tables. The scan does not vouch for wisps' history,
// because bd keeps them out of commits with dolt_ignore; a ledger whose rule
// was removed would publish them. dir is the ledger root bd runs in and
// dbDir its Dolt database directory. Branches are listed with bd; tags, wisp
// commits and a second count of the branches are read with the dolt CLI,
// which must have bd's branch checked out. With dolt nil (no dolt on PATH)
// only bd's list is checked; the caller says so, and the README lists that
// limit.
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
		return &ScopeRefusal{err: d.SafeErr(fmt.Errorf("the ledger's Dolt database has branches besides %s (%s), and a push can publish them unscanned; "+
			"delete them first with the dolt CLI (dolt branch -d <name>, or -D for an unmerged branch, run in the ledger's .beads/embeddeddolt/%s)", d.name(*br.Current), strings.Join(others, ", "), d.name(filepath.Base(dbDir)))),
			doltUnchecked: true}
	}
	if dolt == nil {
		return nil
	}
	// A count always comes back as one row, so output dolt changed cannot
	// read as "none" (dolt prints {} for a query with no rows). dolt_diff
	// lists the uncommitted changes as WORKING and STAGED; only commits are
	// published. A schema-only change (a table created) carries no text.
	// dolt counts the branches itself, so the branch check does not rest on
	// bd alone, and names the branch it has checked out, which must be bd's.
	// That catches a dolt CLI that opened another database, or reads this
	// one differently from bd's embedded Dolt, only where the branch differs;
	// bd reports no commit hash to compare.
	out, err = dolt(ctx, dbDir, "sql", "-r", "json", "-q",
		"SELECT (SELECT COUNT(*) FROM dolt_tags) AS tag_count, "+
			"(SELECT COUNT(*) FROM dolt_branches) AS branch_count, "+
			"active_branch() AS active_branch, "+
			"(SELECT COUNT(DISTINCT commit_hash) FROM dolt_diff WHERE table_name LIKE 'wisp%' AND data_change AND commit_hash NOT IN ('WORKING','STAGED')) AS wisp_commits")
	if err != nil {
		// A dolt older than bd's embedded Dolt fails here on a storage
		// format it cannot read.
		return d.SafeErr(fmt.Errorf("reading the ledger's Dolt tags, branches and commits with the dolt CLI: %w", err))
	}
	var refs struct {
		Rows []struct {
			TagCount     *int    `json:"tag_count"`
			BranchCount  *int    `json:"branch_count"`
			ActiveBranch *string `json:"active_branch"`
			WispCommits  *int    `json:"wisp_commits"`
		}
	}
	if err := json.Unmarshal(out, &refs); err != nil || len(refs.Rows) != 1 || refs.Rows[0].TagCount == nil ||
		refs.Rows[0].BranchCount == nil || refs.Rows[0].ActiveBranch == nil || refs.Rows[0].WispCommits == nil {
		return errors.New("reading the ledger's Dolt tags, branches and commits: no tag count, branch count, active branch or wisp count in dolt's output")
	}
	row := refs.Rows[0]
	db := d.name(filepath.Base(dbDir))
	if *row.ActiveBranch != *br.Current {
		return d.SafeErr(fmt.Errorf("the dolt CLI has %s checked out where bd has %s, so the two may not read the same database "+
			"(a dolt CLI of another version than bd's embedded Dolt can read it differently); "+
			"use a dolt of the version bd embeds", d.name(*row.ActiveBranch), d.name(*br.Current)))
	}
	if n := *row.BranchCount; n < 1 {
		return fmt.Errorf("the dolt CLI counts %d branch(es) in the ledger's Dolt database where bd has one checked out, so the two do not read it alike; "+
			"use a dolt of the version bd embeds", n)
	} else if n > 1 {
		return &ScopeRefusal{err: d.SafeErr(fmt.Errorf("the dolt CLI counts %d branch(es) in the ledger's Dolt database where bd lists only %s, so a push can publish what the scan did not read; "+
			"delete every other branch with the dolt CLI (dolt branch -d <name>, or -D for an unmerged branch, run in the ledger's .beads/embeddeddolt/%s)", n, d.name(*br.Current), db))}
	}
	if n := *row.TagCount; n > 0 {
		return &ScopeRefusal{err: d.SafeErr(fmt.Errorf("the ledger's Dolt database has %d tag(s), and a push can publish them unscanned; "+
			"delete them first with the dolt CLI (dolt tag -d <name>, run in the ledger's .beads/embeddeddolt/%s)", n, db))}
	}
	if n := *row.WispCommits; n > 0 {
		return &ScopeRefusal{err: fmt.Errorf("the ledger's Dolt history has %d commit(s) that hold wisp table data, which bd keeps out of commits "+
			"(dolt_ignore), and a push would publish them unscanned; the history must be rewritten before a push (see 'Limits' in the doneness README)", n)}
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
