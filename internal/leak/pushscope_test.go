package leak

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeMeta(t *testing.T, root, meta string) {
	t.Helper()
	p := filepath.Join(root, ".beads", "metadata.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
}

func cacheIn(root, db string) string {
	return filepath.Join(root, ".beads", "embeddeddolt", db, ".dolt", "git-remote-cache", "h", "repo.git")
}

func TestPushDatabase(t *testing.T) {
	embedded := `{"dolt_mode":"embedded","dolt_database":"dn"}`
	for _, c := range []struct {
		name, meta, db string
		ok             bool
		want           string // in the error
	}{
		{"the database bd reads", embedded, "dn", true, ""},
		{"another database", embedded, "other", false, `bd reads "dn"`},
		// bd 1.3.4 opens embeddeddolt/beads when dolt_database is unset or
		// empty, so the guard takes that default rather than refusing.
		{"no dolt_database", `{"dolt_mode":"embedded"}`, "beads", true, ""},
		{"empty dolt_database", `{"dolt_mode":"embedded","dolt_database":""}`, "beads", true, ""},
		{"no dolt_database, another database", `{"dolt_mode":"embedded"}`, "dn", false, `bd reads "beads"`},
		{"dolt_database with a path", `{"dolt_database":"x/dn"}`, "dn", false, "not a plain name"},
		{"dolt_database dot", `{"dolt_database":"."}`, "dn", false, "not a plain name"},
		{"dolt_database dot-dot", `{"dolt_database":".."}`, "dn", false, "not a plain name"},
		{"unreadable metadata", `{`, "dn", false, "cannot tell which Dolt database"},
		{"no metadata", "", "dn", false, "cannot tell which Dolt database"},
		{"mode unset, embedded layout", `{"dolt_database":"dn"}`, "dn", true, ""},
		// Only the embedded layout is one the guard can verify: elsewhere a
		// stale embeddeddolt/<name> would pass while bd reads the server.
		{"server mode, same name", `{"dolt_mode":"server","dolt_database":"dn"}`, "dn", false, `dolt_mode "server"`},
		{"mode in another case", `{"dolt_mode":"Embedded","dolt_database":"dn"}`, "dn", false, `dolt_mode "Embedded"`},
		// A data-dir moves bd's database out of the ledger.
		{"data-dir set", `{"dolt_mode":"embedded","dolt_database":"dn","dolt_data_dir":"/data/dn"}`, "dn", false, "sets dolt_data_dir"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if c.meta != "" {
				writeMeta(t, root, c.meta)
			}
			rel, err := PushDatabase(root, cacheIn(root, c.db))
			if c.ok {
				if err != nil || rel != filepath.Join(".beads", "embeddeddolt", c.db) {
					t.Fatalf("PushDatabase = %q, %v", rel, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("PushDatabase = %q, %v; want an error containing %q", rel, err, c.want)
			}
			// It runs before the denylist loads, so it must not print the
			// ledger's path, which may itself be denylisted.
			if strings.Contains(err.Error(), root) {
				t.Errorf("the error names the ledger's path: %v", err)
			}
		})
	}
}

// A database directory elsewhere in the ledger with the right name is still
// not the one bd reads in embedded mode.
func TestPushDatabaseEmbeddedNeedsThePath(t *testing.T) {
	root := t.TempDir()
	writeMeta(t, root, `{"dolt_mode":"embedded","dolt_database":"dn"}`)
	gitDir := filepath.Join(root, ".beads", "elsewhere", "dn", ".dolt", "git-remote-cache", "h", "repo.git")
	if _, err := PushDatabase(root, gitDir); err == nil {
		t.Fatal("a database outside embeddeddolt/ was taken for bd's")
	}
}

// bd follows .beads/redirect to another ledger, so with one in place the scan
// could read a database other than the one pushing.
func TestPushDatabaseRefusesARedirect(t *testing.T) {
	root := t.TempDir()
	writeMeta(t, root, `{"dolt_mode":"embedded","dolt_database":"dn"}`)
	if err := os.WriteFile(filepath.Join(root, ".beads", "redirect"), []byte("/elsewhere/.beads\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := PushDatabase(root, cacheIn(root, "dn"))
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("PushDatabase = %v, want a refusal naming the redirect", err)
	}
	if strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "elsewhere") {
		t.Errorf("the error names a path: %v", err)
	}
}

// LedgerDatabase is the check PushDatabase makes of the ledger itself, which
// the push guard repeats on its copy: the database bd reads there.
func TestLedgerDatabase(t *testing.T) {
	root := t.TempDir()
	writeMeta(t, root, `{"dolt_mode":"embedded","dolt_database":"dn"}`)
	if rel, err := LedgerDatabase(root); err != nil || rel != filepath.Join(".beads", "embeddeddolt", "dn") {
		t.Fatalf("LedgerDatabase = %q, %v", rel, err)
	}
	writeMeta(t, root, `{"dolt_mode":"server","dolt_database":"dn"}`)
	if _, err := LedgerDatabase(root); err == nil {
		t.Fatal("a server-mode ledger was given a database")
	}
}

// IsolateSnapshot leaves the copy only what the scan of the pushing database
// needs: bd imports BEADS_* and BD_* keys from .beads/.env (bd 1.3.4), which
// could point it elsewhere, and with no other database in embeddeddolt/ bd
// can read only the one pushing.
func TestIsolateSnapshot(t *testing.T) {
	snap := t.TempDir()
	beads := filepath.Join(snap, ".beads")
	for _, p := range []string{
		"embeddeddolt/dn/.dolt/noms/manifest",
		"embeddeddolt/other/.dolt/noms/manifest",
		"embeddeddolt/.doltcfg/privileges.db",
		"embeddeddolt/.keep",
		".env",
		"metadata.json",
		"config.yaml",
	} {
		full := filepath.Join(beads, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := IsolateSnapshot(snap, filepath.Join(".beads", "embeddeddolt", "dn")); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{
		"embeddeddolt/dn/.dolt/noms/manifest": true,
		"embeddeddolt/other":                  false,
		"embeddeddolt/.doltcfg":               true, // not a database
		"embeddeddolt/.keep":                  true,
		".env":                                false,
		"metadata.json":                       true,
		"config.yaml":                         true,
	} {
		_, err := os.Lstat(filepath.Join(beads, p))
		if got := err == nil; got != want {
			t.Errorf("%s present = %v, want %v", p, got, want)
		}
	}
}

// IsolateSnapshot never leaves the copy without the database it keeps: a
// name spelled in another case than the directory (which a case-insensitive
// file system, macOS's default, opens all the same) keeps that directory or
// fails, and a database missing from the copy fails, so bd is never left to
// scan nothing.
func TestIsolateSnapshotKeepsOrFails(t *testing.T) {
	snap := t.TempDir()
	manifest := filepath.Join(snap, ".beads", "embeddeddolt", "dn", ".dolt", "noms", "manifest")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := IsolateSnapshot(snap, filepath.Join(".beads", "embeddeddolt", "DN"))
	if _, statErr := os.Stat(manifest); err == nil && statErr != nil {
		t.Fatal("IsolateSnapshot removed the database it was told to keep, and reported success")
	}
	if err := IsolateSnapshot(snap, filepath.Join(".beads", "embeddeddolt", "gone")); err == nil {
		t.Fatal("IsolateSnapshot passed a copy without the database to scan")
	}
}

func branchBd(out string) BdRunner {
	return whereBranchBd("", out)
}

// whereBranchBd answers bd where with where, or with the directory bd runs
// in when where is "" (its databases are then in the ledger it runs in, as
// the tests' dbDir "x/db" has them), and bd branch with out.
func whereBranchBd(where, out string) BdRunner {
	return func(_ context.Context, dir string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "where --json" {
			switch where {
			case "":
				return []byte(`{"database_path":"` + dir + `"}`), nil
			case "fail":
				return nil, errors.New("bd where failed in acme-x")
			}
			return []byte(where), nil
		}
		if strings.Join(args, " ") == "branch --json" {
			if out == "" {
				return nil, errors.New("bd failed: no branch acme-x")
			}
			return []byte(out), nil
		}
		return nil, errors.New("unexpected bd " + strings.Join(args, " "))
	}
}

func tagDolt(out string, err error) DoltRunner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] != "sql" {
			return nil, errors.New("unexpected dolt " + strings.Join(args, " "))
		}
		return []byte(out), err
	}
}

func TestPushScope(t *testing.T) {
	d := denylist(t, "acme\n")
	one := `{"branches":["main"],"current":"main","schema_version":1}`
	noTags := tagDolt(`{"rows": [{"tag_count":0,"wisp_commits":0}]}`, nil)
	for _, c := range []struct {
		name     string
		branches string
		dolt     DoltRunner
		want     string // in the error; "" for none
		where    string // bd where's output; "" for the ledger's own
	}{
		{"one branch, no tags", one, noTags, "", ""},
		{"one branch, no dolt", one, nil, "", ""},
		{"another branch", `{"branches":["main","wip"],"current":"main"}`, noTags, "branches besides main (wip)", ""},
		{"checked out elsewhere", `{"branches":["main"],"current":"wip"}`, noTags, "branches besides wip (main)", ""},
		{"branch name withheld", `{"branches":["main","acme-x"],"current":"main"}`, noTags, "(name withheld)", ""},
		{"no branch list", `{"schema_version":1}`, noTags, "no branch list", ""},
		// A failing bd refuses, and its denylisted text is withheld.
		{"bd branch fails", "", noTags, "(withheld)", ""},
		{"tags", one, tagDolt(`{"rows": [{"tag_count":2,"wisp_commits":0}]}`, nil), "2 tag(s)", ""},
		// A commit that holds wisp tables (their dolt_ignore rule removed)
		// publishes wisps, which the scan does not vouch for.
		{"wisp commits", one, tagDolt(`{"rows": [{"tag_count":0,"wisp_commits":3}]}`, nil), "3 commit(s) that hold wisp table data", ""},
		{"no wisp count", one, tagDolt(`{"rows": [{"tag_count":0}]}`, nil), "no tag or wisp count", ""},
		{"no rows", one, tagDolt(`{}`, nil), "no tag or wisp count", ""},
		{"dolt fails", one, tagDolt("", errors.New("boom")), "reading the ledger's Dolt tags", ""},
		// dolt's error can quote a denylisted name; it is withheld.
		{"dolt fails with denylisted text", one, tagDolt("", errors.New("dolt: database acme-x locked")), "(withheld)", ""},
		// bd reads its databases elsewhere (a data-dir or config override).
		{"bd reads elsewhere", one, noTags, "another directory", `{"database_path":"/elsewhere/embeddeddolt"}`},
		{"no database_path", one, noTags, "no database_path", `{"schema_version":1}`},
		{"bd where fails", one, noTags, "(withheld)", "fail"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := PushScope(context.Background(), "x", "x/db", d, whereBranchBd(c.where, c.branches), c.dolt)
			if c.want == "" {
				if err != nil {
					t.Fatalf("PushScope = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("PushScope = %v, want an error containing %q", err, c.want)
			}
			if strings.Contains(strings.ToLower(err.Error()), "acme") {
				t.Errorf("the error repeats denylisted text: %v", err)
			}
			// The branch refusal says how to get out: bd cannot delete a
			// branch, so it names the dolt command and where to run it.
			if strings.Contains(c.want, "branches besides") {
				for _, s := range []string{"dolt branch -d <name>", "-D for an unmerged branch", ".beads/embeddeddolt/db"} {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("the refusal lacks %q: %v", s, err)
					}
				}
			}
		})
	}
}

// A pattern can match across the joined branch names, which no single name
// matches; the refusal is withheld then too.
func TestPushScopeWithholdsJoinedNames(t *testing.T) {
	d := denylist(t, "wip, zed\n")
	err := PushScope(context.Background(), "x", "x/db", d, branchBd(`{"branches":["main","wip","zed"],"current":"main"}`), nil)
	if err == nil || !strings.Contains(err.Error(), "(withheld)") {
		t.Fatalf("PushScope = %v, want a withheld refusal", err)
	}
}

// samePath sees through a symlink, as bd where reports a temporary ledger
// by its resolved path (on macOS /var is a link to /private/var); a
// different directory is still different.
func TestSamePath(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if !samePath(link, real) {
		t.Error("a symlink and its target were taken for different directories")
	}
	other := filepath.Join(dir, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if samePath(other, real) {
		t.Error("two different directories were taken for the same one")
	}
}
