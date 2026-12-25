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
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain clears CDPATH and BASHOPTS, which a developer's shell may
// export: with either set, the guard may refuse the bare `cd sub` many
// tests follow.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("CDPATH")
	_ = os.Unsetenv("BASHOPTS")
	os.Exit(m.Run())
}

// isolate points git at a temp config so tests never read the developer's.
func isolate(t *testing.T) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	body := "[user]\n\tname = leak test\n\temail = test@example.invalid\n[commit]\n\tgpgsign = false\n[init]\n\tdefaultBranch = main\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// denylist writes a denylist and loads it.
func denylist(t *testing.T, body string) *Denylist {
	t.Helper()
	p := filepath.Join(t.TempDir(), "denylist")
	write(t, p, body)
	d, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// testList: line 3 is "acme", line 4 is "proj-[0-9]+".
const testList = "# comment\n\nacme\nproj-[0-9]+\n"

func strs(fs []Finding) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.String()
	}
	return out
}

func equal(t *testing.T, got []Finding, want ...string) {
	t.Helper()
	g := strs(got)
	if strings.Join(g, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings:\n  got  %q\n  want %q", g, want)
	}
}

func TestLoad(t *testing.T) {
	d := denylist(t, testList)
	if d.Len() != 2 {
		t.Fatalf("Len = %d, want 2 (comments and blanks skipped)", d.Len())
	}

	_, err := Load(filepath.Join(t.TempDir(), "absent"))
	if !errors.Is(err, ErrNoDenylist) {
		t.Fatalf("missing file: err = %v, want ErrNoDenylist", err)
	}

	p := filepath.Join(t.TempDir(), "bad")
	write(t, p, "ok\nsecret-(unclosed\n")
	_, err = Load(p)
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("invalid pattern: err = %v, want it to name line 2", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("invalid pattern: error %q prints the pattern", err)
	}
}

// A UTF-8 byte-order mark, as some editors write, must not hide pattern 1.
func TestLoadStripsBOM(t *testing.T) {
	const bom = "\xef\xbb\xbf"
	d := denylist(t, bom+"acme\nproj-[0-9]+\n")
	equal(t, d.Scan("f", "acme corp"), "f:1: matches denylist line 1")
	if len(d.Warnings()) != 0 {
		t.Fatalf("warnings = %q, want none", d.Warnings())
	}
	// A BOM before a comment still leaves a comment.
	d = denylist(t, bom+"# comment\nacme\n")
	if d.Len() != 1 {
		t.Fatalf("Len = %d, want 1", d.Len())
	}
	// Two files joined with cat leave the second one's BOM mid-file.
	d = denylist(t, "acme\n"+bom+"zeta\n")
	equal(t, d.Scan("f", "zeta"), "f:1: matches denylist line 2")
	// A BOM after leading space, or doubled, is dropped too.
	d = denylist(t, "acme\n  "+bom+"zeta\n"+bom+bom+"yak\n")
	equal(t, d.Scan("f", "zeta yak"), "f:1: matches denylist line 2")
	equal(t, d.Scan("f", "yak"), "f:1: matches denylist line 3")
}

// A '#' with no space after it reads as a comment but may be a literal, such
// as a channel name: Load keeps skipping it, and warns by line number only.
func TestLoadWarnsOnHashLiteral(t *testing.T) {
	d := denylist(t, "# a comment\n#\n## heading\n#secret-channel\n\\#other-channel\nacme\n\t#tabbed\n")
	if d.Len() != 2 {
		t.Fatalf("Len = %d, want 2 (\\#other-channel and acme)", d.Len())
	}
	equal(t, d.Scan("f", "join #other-channel"), "f:1: matches denylist line 5")
	w := strings.Join(d.Warnings(), "\n")
	for _, n := range []string{"line 4", "line 7"} {
		if !strings.Contains(w, n) {
			t.Fatalf("warnings %q do not name %s", w, n)
		}
	}
	for _, n := range []string{"line 1 ", "line 2 ", "line 3 "} {
		if strings.Contains(w, n) {
			t.Fatalf("warnings %q name a plain comment, %s", w, n)
		}
	}
	if strings.Contains(w, "secret") || strings.Contains(w, "tabbed") {
		t.Fatalf("warnings %q print the line's text", w)
	}
	if len(d.Warnings()) != 2 {
		t.Fatalf("warnings = %q, want 2", d.Warnings())
	}
	// The caller gets a copy, not the Denylist's own slice.
	d.Warnings()[0] = "changed"
	if d.Warnings()[0] == "changed" {
		t.Fatal("Warnings returned the internal slice")
	}
}

// A warning names the denylist by path, unless the path itself matches a
// pattern of that list: then a stand-in prints, and the line number still
// does.
func TestHashWarningWithholdsMatchingPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "zebrafish")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "denylist")
	write(t, p, "zebrafish\n#x\n")
	d, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	w := strings.Join(d.Warnings(), "\n")
	if strings.Contains(w, p) || strings.Contains(w, "zebrafish") {
		t.Fatalf("warnings %q print a path that matches the list", w)
	}
	if !strings.Contains(w, "denylist (path withheld) line 2 starts with '#'") {
		t.Fatalf("warnings %q lack the stand-in and line 2", w)
	}
	// A path that matches nothing still prints.
	q := filepath.Join(t.TempDir(), "denylist")
	write(t, q, "zebrafish\n#x\n")
	if d, err = Load(q); err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(d.Warnings(), "\n"); !strings.Contains(w, "denylist "+q+" line 2 ") {
		t.Fatalf("warnings %q do not name %s", w, q)
	}
	// A path holding a newline is checked line by line too, as Scan does, so
	// an anchored pattern that matches one of its lines still withholds it.
	nl := filepath.Join(t.TempDir(), "a\nzebrafish")
	if err := os.Mkdir(nl, 0o755); err != nil {
		t.Skip("the filesystem refuses a newline in a name:", err)
	}
	r := filepath.Join(nl, "denylist")
	write(t, r, "^zebrafish\n#x\n")
	if d, err = Load(r); err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(d.Warnings(), "\n"); strings.Contains(w, "zebrafish") || !strings.Contains(w, "(path withheld) line 2 ") {
		t.Fatalf("warnings %q print a path one of whose lines matches", w)
	}
	// And whole, so a pattern that matches only across the newline withholds
	// it too.
	write(t, r, "(?s)a.zebrafish\n#x\n")
	if d, err = Load(r); err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(d.Warnings(), "\n"); strings.Contains(w, "zebrafish") || !strings.Contains(w, "(path withheld) line 2 ") {
		t.Fatalf("warnings %q print a path that matches only as a whole", w)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv(PathEnv, "/x/list")
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	if p, _ := DefaultPath(); p != "/x/list" {
		t.Fatalf("with %s: %q", PathEnv, p)
	}
	t.Setenv(PathEnv, "")
	if p, _ := DefaultPath(); p != "/cfg/doneness/denylist" {
		t.Fatalf("with XDG_CONFIG_HOME: %q", p)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/u")
	if p, _ := DefaultPath(); p != "/home/u/.config/doneness/denylist" {
		t.Fatalf("default: %q", p)
	}
}

func TestScanNeverPrintsTheMatch(t *testing.T) {
	d := denylist(t, testList)
	got := d.Scan("notes.md", "fine\nWorks at ACME corp\nsee proj-12 and acme\n")
	equal(t, got,
		"notes.md:2: matches denylist line 3",
		"notes.md:3: matches denylist line 3") // one finding per line, first pattern wins
	for _, s := range strs(got) {
		if strings.Contains(strings.ToLower(s), "acme") || strings.Contains(s, "proj-") {
			t.Fatalf("finding %q prints the matched text or pattern", s)
		}
	}
}

func newRepo(t *testing.T) string {
	t.Helper()
	isolate(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	gitIn(t, root, "init", "-q")
	write(t, filepath.Join(root, "README.md"), "hello\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "init")
	return root
}

func TestFiles(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	write(t, filepath.Join(root, "docs/a.md"), "one\ntwo proj-7\n")
	write(t, filepath.Join(root, "bin.dat"), "acme\x00binary")
	write(t, filepath.Join(root, "untracked.md"), "acme\n")
	gitIn(t, root, "add", "docs/a.md", "bin.dat")

	got, err := Files(context.Background(), root, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, "docs/a.md:2: matches denylist line 4")
}

func TestCommits(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	base := gitIn(t, root, "rev-parse", "HEAD")

	write(t, filepath.Join(root, "a.txt"), "x\ny\nfor ACME\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "add a\n\nfiled from proj-99")
	add := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	write(t, filepath.Join(root, "a.txt"), "x\ny\n")
	gitIn(t, root, "commit", "-q", "-am", "remove it")
	removal := gitIn(t, root, "rev-parse", "HEAD")

	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		add+" (commit message):3: matches denylist line 4",
		add+" a.txt:3: matches denylist line 3")

	// Removed lines are not scanned: the removal alone passes.
	got, err = Commits(context.Background(), root, []string{removal + "^.." + removal}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got)
}

// equalSorted is equal for findings whose order git does not fix, such as
// commits made in the same second.
func equalSorted(t *testing.T, got []Finding, want ...string) {
	t.Helper()
	g := strs(got)
	sort.Strings(g)
	w := append([]string(nil), want...)
	sort.Strings(w)
	if strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("findings:\n  got  %q\n  want %q", g, w)
	}
}

// mergeRepo builds base, then a side branch adding side.txt and main adding
// main.txt, each with a leak, and a merge of side into main whose resolution
// adds evil.txt, a leak in neither parent. It returns the base and the merge
// as full shas, and the short shas the findings name.
func mergeRepo(t *testing.T) (root, base, merge, sideShort, mainShort, mergeShort string) {
	t.Helper()
	root = newRepo(t)
	base = gitIn(t, root, "rev-parse", "HEAD")
	gitIn(t, root, "checkout", "-q", "-b", "side")
	write(t, filepath.Join(root, "side.txt"), "for ACME\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "side")
	sideShort = gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	gitIn(t, root, "checkout", "-q", "main")
	write(t, filepath.Join(root, "main.txt"), "one\nproj-1\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "main")
	mainShort = gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	gitIn(t, root, "merge", "-q", "--no-ff", "--no-commit", "side")
	write(t, filepath.Join(root, "evil.txt"), "acme in the resolution\n")
	gitIn(t, root, "add", "evil.txt")
	gitIn(t, root, "commit", "-q", "-m", "merge side")
	merge = gitIn(t, root, "rev-parse", "HEAD")
	return root, base, merge, sideShort, mainShort, merge[:12]
}

// A merge publishes both parents' work: a range scan reads each side's
// commits, and the merge's own diff, against its first parent, carries what
// the second parent brought in and what the resolution added.
func TestCommitsMerges(t *testing.T) {
	root, base, merge, side, main, m := mergeRepo(t)
	d := denylist(t, testList)
	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equalSorted(t, got,
		side+" side.txt:1: matches denylist line 3",
		main+" main.txt:2: matches denylist line 4",
		m+" evil.txt:1: matches denylist line 3",
		m+" side.txt:1: matches denylist line 3")

	// The merge alone still carries the second parent's lines.
	got, err = Commits(context.Background(), root, []string{merge + "^!"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equalSorted(t, got,
		m+" evil.txt:1: matches denylist line 3",
		m+" side.txt:1: matches denylist line 3")
}

// A pushed merge publishes both parents' commits the remote does not hold.
func TestPrePushScanMerges(t *testing.T) {
	root, base, merge, side, main, m := mergeRepo(t)
	d := denylist(t, testList)
	in := []byte(fmt.Sprintf("refs/heads/main %s refs/heads/main %s\n", merge, base))
	got, err := PrePushScan(context.Background(), root, in, nil, d)
	if err != nil {
		t.Fatal(err)
	}
	equalSorted(t, got,
		side+" side.txt:1: matches denylist line 3",
		main+" main.txt:2: matches denylist line 4",
		m+" evil.txt:1: matches denylist line 3",
		m+" side.txt:1: matches denylist line 3")
}

// A symlink's target text is what a commit publishes for it, so it is
// scanned as an added line; the file it points at is not. A commit that
// deletes a file publishes neither its lines nor its path.
func TestCommitsSymlinksAndDeletions(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	outside := filepath.Join(t.TempDir(), "notes.md")
	write(t, outside, "for ACME\n")
	write(t, filepath.Join(root, "proj-8.md"), "proj-8 notes\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "a file to delete")
	base := gitIn(t, root, "rev-parse", "HEAD")

	if err := os.Symlink("../acme/notes", filepath.Join(root, "named")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "pointer")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "links")
	links := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	gitIn(t, root, "rm", "-q", "proj-8.md", "named")
	gitIn(t, root, "commit", "-q", "-m", "delete")

	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, links+" named:1: matches denylist line 3")
}

// A path with no hunk (an empty file) is still reported, whether another
// file follows it or it ends the diff, and a file replaced by a symlink at a
// matching path is reported though git writes the change as a deletion and
// an addition.
func TestCommitsHunklessAndTypeChangedPaths(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	base := gitIn(t, root, "rev-parse", "HEAD")
	write(t, filepath.Join(root, "proj-9.md"), "")
	write(t, filepath.Join(root, "z.txt"), "ok\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "empty, then clean")
	first := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	write(t, filepath.Join(root, "proj-7.md"), "")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "empty, last")
	last := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	if err := os.Remove(filepath.Join(root, "proj-9.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(root, "proj-9.md")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "type change")
	typ := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equalSorted(t, got,
		first+" (path withheld: file 1 of the commit): matches denylist line 4",
		last+" (path withheld: file 1 of the commit): matches denylist line 4",
		typ+" (path withheld: file 2 of the commit): matches denylist line 4")
}

// The diff is read the same whatever the user's or the repository's diff
// settings: no prefix setting hides a path from an anchored pattern, no
// submodule format or ignore setting (even one a commit's .gitmodules sets)
// hides a gitlink's path, and merged hunks do not shift line numbers.
func TestCommitsIgnoresDiffConfig(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, "^secret\\.md$\n^vendor-[0-9]+$\nacme\n")
	write(t, filepath.Join(root, "notes.txt"), "a\nb\nc\nd\ne\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "notes")
	base := gitIn(t, root, "rev-parse", "HEAD")
	for _, kv := range [][2]string{{"diff.noprefix", "true"}, {"diff.submodule", "log"}, {"diff.mnemonicPrefix", "true"},
		{"diff.ignoreSubmodules", "all"}, {"diff.interHunkContext", "10"}} {
		gitIn(t, root, "config", kv[0], kv[1])
	}
	write(t, filepath.Join(root, "secret.md"), "fine\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "a named file")
	named := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	write(t, filepath.Join(root, ".gitmodules"), "[submodule \"v\"]\n\tpath = vendor-1\n\turl = ./v\n\tignore = all\n")
	gitIn(t, root, "add", ".gitmodules")
	gitIn(t, root, "update-index", "--add", "--cacheinfo", "160000,"+base+",vendor-1")
	gitIn(t, root, "commit", "-q", "-m", "a gitlink")
	link := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	write(t, filepath.Join(root, "notes.txt"), "a\nB\nc\nfor acme\ne\n")
	gitIn(t, root, "commit", "-q", "-am", "two close edits")
	edits := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equalSorted(t, got,
		named+" (path withheld: file 1 of the commit): matches denylist line 1",
		link+" (path withheld: file 2 of the commit): matches denylist line 2",
		edits+" notes.txt:4: matches denylist line 3")
}

// Files reads the working tree: a symlink is not followed, though its path
// is scanned, and a file deleted from the tree has no text to scan, though
// its path, still in the index, is.
func TestFilesSymlinksAndDeletions(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	outside := filepath.Join(t.TempDir(), "notes.md")
	write(t, outside, "for ACME\n")
	if err := os.Symlink(outside, filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "proj-5-link")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "gone.md"), "acme\n")
	write(t, filepath.Join(root, "proj-6.md"), "acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "links and files")
	for _, f := range []string{"gone.md", "proj-6.md"} {
		if err := os.Remove(filepath.Join(root, f)); err != nil {
			t.Fatal(err)
		}
	}

	// git ls-files: README.md, gone.md, link.md, proj-5-link, proj-6.md.
	got, err := Files(context.Background(), root, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"(path withheld: git ls-files entry 4): matches denylist line 4",
		"(path withheld: git ls-files entry 5): matches denylist line 4")
}

func TestPrePushRevs(t *testing.T) {
	z := strings.Repeat("0", 40)
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		// No line starts with "-": git before 2.42 rejects options on
		// rev-list's stdin, so exclusions are "^<sha>", never "--not".
		{fmt.Sprintf("refs/heads/x %s refs/heads/x %s\n", a, z), a},
		{fmt.Sprintf("refs/heads/x %s refs/heads/x %s\n", a, b), a + " ^" + b},
		{fmt.Sprintf("(delete) %s refs/heads/x %s\n", z, b), ""},
	}
	for _, tt := range tests {
		revs, err := PrePushRevs([]byte(tt.in), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(revs, " "); got != tt.want {
			t.Errorf("PrePushRevs(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	for _, bad := range []string{
		"garbage\n",
		fmt.Sprintf("refs/heads/x --all refs/heads/x %s\n", z),
		fmt.Sprintf("refs/heads/x %s refs/heads/x --branches\n", a),
	} {
		if _, err := PrePushRevs([]byte(bad), nil); err == nil {
			t.Errorf("malformed line %q: want an error", bad)
		}
	}

	// What the remote holds at a branch or tag is excluded too, so a new branch
	// (zero remote sha) does not rescan history already published.
	c := strings.Repeat("c", 40)
	revs, err := PrePushRevs([]byte(fmt.Sprintf("refs/heads/x %s refs/heads/x %s\n", a, z)), []string{c, b})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(revs, " "), a+" ^"+c+" ^"+b; got != want {
		t.Errorf("with held shas: %q, want %q", got, want)
	}

	// A force push over remote work this clone never fetched names a remote
	// sha that is not here: the push is still scanned, not refused.
	root := newRepo(t)
	head := gitIn(t, root, "rev-parse", "HEAD")
	line := []byte(fmt.Sprintf("refs/heads/main %s refs/heads/main %s\n", head, b))
	if _, err := PrePushScan(context.Background(), root, line, nil, denylist(t, testList)); err != nil {
		t.Fatalf("unknown remote sha: %v", err)
	}
}

// TestHeadersSkipObjectNamesAndTimes: a short pattern of hex letters or
// digits must not match the object names and timestamps git writes.
func TestHeadersSkipObjectNamesAndTimes(t *testing.T) {
	root := newRepo(t)
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	head := gitIn(t, root, "rev-parse", "HEAD")
	d := denylist(t, "[0-9a-f]{6}\n")
	got, err := Commits(context.Background(), root, []string{"HEAD~1..HEAD"}, d)
	if err != nil || len(got) != 0 {
		t.Fatalf("commit headers: %v, %v", strs(got), err)
	}
	gitIn(t, root, "tag", "-a", "v1", "-m", "release")
	tag := gitIn(t, root, "rev-parse", "v1")
	got, err = PrePushScan(context.Background(), root, []byte(fmt.Sprintf("refs/tags/v1 %s refs/tags/v1 %s\n", tag, head)), nil, d)
	if err != nil || len(got) != 0 {
		t.Fatalf("tag headers: %v, %v", strs(got), err)
	}
}

func TestScrubHeadersMergetag(t *testing.T) {
	sha := strings.Repeat("ab", 20)
	in := "tree " + sha + "\nmergetag object " + sha + "\n type commit\n tagger T <t@x> 1700000000 +0000\nauthor A <a@x> 1700000000 +0000"
	want := "tree \nmergetag object \n type commit\n tagger T <t@x>\nauthor A <a@x>"
	if got := scrubHeaders(in); got != want {
		t.Errorf("scrubHeaders = %q, want %q", got, want)
	}
}

// listOf is what bd list prints for a ledger whose export is export: every
// issue record with an ID (bd lists no memories).
func listOf(export string) []byte {
	var ids []string
	for _, line := range strings.Split(export, "\n") {
		var rec struct {
			ID   string
			Type string `json:"_type"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.ID != "" && (rec.Type == "issue" || rec.Type == "") {
			ids = append(ids, `{"id":"`+rec.ID+`"}`)
		}
	}
	return []byte("[" + strings.Join(ids, ",") + "]")
}

// fakeBd serves canned bd output.
func fakeBd(export string, history map[string]string) BdRunner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch {
		case len(args) == 2 && args[0] == "export" && args[1] == "--all":
			return []byte(export), nil
		case len(args) == 2 && args[0] == "count" && args[1] == "--json":
			return []byte(fmt.Sprintf(`{"count":%d}`, strings.Count(export, `"_type":"issue"`))), nil
		case args[0] == "list":
			return listOf(export), nil
		case len(args) == 3 && args[0] == "history" && args[2] == "--json":
			if h, ok := history[args[1]]; ok {
				return []byte(h), nil
			}
			return []byte("[]"), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
}

func TestBeads(t *testing.T) {
	d := denylist(t, testList)
	export := `{"_type":"issue","id":"dn-1","title":"clean","description":"line one\nfixes proj-3","comments":[{"text":"ok"},{"text":"from Acme"}],"metadata":{"acme_ref":"x"}}
{"_type":"memory","id":"mem-1","content":"acme notes"}
{"_type":"memory","id":"proj-9","content":"fine"}
`
	history := map[string]string{
		// The newest version repeats the current leak (reported once); an
		// older one held a leak since edited away (reported, with its commit).
		"dn-1": `[{"CommitHash":"bbbbbbbbbbbbbbbb","Issue":{"id":"dn-1","description":"line one\nfixes proj-3"}},
		          {"CommitHash":"aaaaaaaaaaaaaaaa","Committer":"acme bot","Issue":{"id":"dn-1","title":"for ACME"}}]`,
	}
	got, err := Beads(context.Background(), "", d, fakeBd(export, history))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"dn-1 comments[1].text:1: matches denylist line 3",
		"dn-1 description:2: matches denylist line 4",
		"dn-1 metadata.(name withheld) (key): matches denylist line 3",
		"mem-1 content:1: matches denylist line 3",
		"(name withheld) id:1: matches denylist line 4",
		"dn-1 @aaaaaaaaaaaa title:1: matches denylist line 3",
		"dn-1 @aaaaaaaaaaaa committer:1: matches denylist line 3")
}

// fakeDolt serves canned dolt sql output: the table list, each table's
// dolt_diff_<table> rows by name, and the commit log.
func fakeDolt(tables string, diffs map[string]string, log string) DoltRunner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) != 5 || args[0] != "sql" || args[1] != "-r" || args[2] != "json" || args[3] != "-q" {
			return nil, fmt.Errorf("unexpected dolt %v", args)
		}
		q := args[4]
		switch {
		case strings.Contains(q, "DISTINCT table_name FROM dolt_diff "):
			return []byte(tables), nil
		case strings.Contains(q, "FROM dolt_log"):
			return []byte(log), nil
		}
		for t, out := range diffs {
			if strings.Contains(q, "FROM `dolt_diff_"+t+"` ") {
				return []byte(out), nil
			}
		}
		return nil, fmt.Errorf("unexpected query %q", q)
	}
}

// TestDoltHistory: a deleted bead's text, an edited-away version and a
// comment's text are found in Dolt's commits, each once, at the newest
// commit that holds it; so is a commit message.
func TestDoltHistory(t *testing.T) {
	d := denylist(t, testList)
	tables := `{"rows": [{"table_name":"issues"},{"table_name":"comments"},{"table_name":"labels"}]}`
	diffs := map[string]string{
		// Newest first: tt-2 deleted at c (its old text in from_, held by
		// b), then created at a with the same text; tt-1 edited away from a
		// leak at b (the leak held by a). A comment with a numeric id and no
		// issue is named by its id, as the integer it is.
		"issues": `{"rows": [
			{"diff_type":"removed","from_id":"tt-2","from_title":"for ACME","from_metadata":{"k":"proj-1"},"from_commit":"bbbbbbbbbbbbbbbb","to_commit":"cccccccccccccccc"},
			{"diff_type":"modified","from_id":"tt-1","from_description":"a\nfixes proj-3","to_id":"tt-1","to_description":"a","from_commit":"aaaaaaaaaaaaaaaa","to_commit":"bbbbbbbbbbbbbbbb"},
			{"diff_type":"added","to_id":"tt-2","to_title":"for ACME","to_metadata":{"k":"proj-1"},"to_commit":"aaaaaaaaaaaaaaaa"}]}`,
		"comments": `{"rows": [{"diff_type":"added","to_id":"c-uuid","to_issue_id":"tt-1","to_text":"acme says hi","to_commit":"bbbbbbbbbbbbbbbb"},
			{"diff_type":"added","to_id":12345678,"to_text":"acme again","to_commit":"bbbbbbbbbbbbbbbb"}]}`,
		"labels": `{}`,
	}
	log := `{"rows": [{"commit_hash":"cccccccccccccccc","committer":"beads","message":"bd: delete 1 issue(s)"},
		{"commit_hash":"aaaaaaaaaaaaaaaa","committer":"beads","message":"import from proj-12"}]}`
	dolt := fakeDolt(tables, diffs, log)
	got, err := DoltHistory(context.Background(), "", d, dolt, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"dolt issues tt-2 @bbbbbbbbbbbb metadata.k:1: matches denylist line 4",
		"dolt issues tt-2 @bbbbbbbbbbbb title:1: matches denylist line 3",
		"dolt issues tt-1 @aaaaaaaaaaaa description:2: matches denylist line 4",
		"dolt comments tt-1 @bbbbbbbbbbbb text:1: matches denylist line 3",
		"dolt comments 12345678 @bbbbbbbbbbbb text:1: matches denylist line 3",
		"dolt commit @aaaaaaaaaaaa message:1: matches denylist line 4")

	// What Beads already reported of a current issue, from its current text
	// or its bd history, is not repeated; other tables' findings are.
	reported := []Finding{
		{Where: "tt-1 @aaaaaaaaaaaa description", Line: 2, Pattern: 4},
		{Where: "tt-2 title", Line: 1, Pattern: 3},
		{Where: "tt-1 comments[0].text", Line: 1, Pattern: 3},
	}
	got, err = DoltHistory(context.Background(), "", d, dolt, reported)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"dolt issues tt-2 @bbbbbbbbbbbb metadata.k:1: matches denylist line 4",
		"dolt comments tt-1 @bbbbbbbbbbbb text:1: matches denylist line 3",
		"dolt comments 12345678 @bbbbbbbbbbbb text:1: matches denylist line 3",
		"dolt commit @aaaaaaaaaaaa message:1: matches denylist line 4")
}

// TestDoltHistoryWithholdsRowNames: a row name or table name that matches
// only on its own, as an anchored pattern does, is still withheld, and the
// finding keeps its table and commit. A line break in a name is quoted.
func TestDoltHistoryWithholdsRowNames(t *testing.T) {
	d := denylist(t, "^tt-9$\n^secret_tbl$\nacme\n^hidden\tx$\n^99887766$\n")
	tables := `{"rows": [{"table_name":"issues"},{"table_name":"secret_tbl"},{"table_name":"labels"}]}`
	diffs := map[string]string{
		"issues":     `{"rows": [{"to_id":"tt-9","to_title":"for acme","to_commit":"aaaaaaaaaaaaaaaa"}]}`,
		"secret_tbl": `{"rows": [{"to_id":"x","to_v":"acme","to_commit":"aaaaaaaaaaaaaaaa"}]}`,
		// A name matched only on its second line, by a pattern quoting
		// would hide (\t), is withheld; a number's digits are scanned.
		"labels": `{"rows": [{"to_name":"a\nb","to_v":"acme","to_commit":"aaaaaaaaaaaaaaaa"},
			{"to_name":"y\nhidden\tx","to_n":99887766,"to_commit":"aaaaaaaaaaaaaaaa"}]}`,
	}
	log := `{"rows": [{"commit_hash":"aaaaaaaaaaaaaaaa","message":"fine"}]}`
	got, err := DoltHistory(context.Background(), "", d, fakeDolt(tables, diffs, log), nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"dolt issues (name withheld) @aaaaaaaaaaaa id:1: matches denylist line 1",
		"dolt issues (name withheld) @aaaaaaaaaaaa title:1: matches denylist line 3",
		"dolt (name withheld) x @aaaaaaaaaaaa v:1: matches denylist line 3",
		`dolt labels "a\nb" @aaaaaaaaaaaa v:1: matches denylist line 3`,
		"dolt labels (name withheld) @aaaaaaaaaaaa n:1: matches denylist line 5",
		"dolt labels (name withheld) @aaaaaaaaaaaa name:2: matches denylist line 4")
}

// TestDoltHistoryReturnsFindingsBeforeAnError: a scan that stops returns
// what it found before, so the refusal can report it.
func TestDoltHistoryReturnsFindingsBeforeAnError(t *testing.T) {
	d := denylist(t, testList)
	tables := `{"rows": [{"table_name":"issues"}]}`
	diffs := map[string]string{"issues": `{"rows": [{"to_id":"tt-1","to_title":"acme","to_commit":"aaaaaaaaaaaaaaaa"}]}`}
	got, err := DoltHistory(context.Background(), "", d, fakeDolt(tables, diffs, `{}`), nil)
	if err == nil {
		t.Fatal("no error for an empty commit log")
	}
	equal(t, got, "dolt issues tt-1 @aaaaaaaaaaaa title:1: matches denylist line 3")
}

// TestDoltHistorySkipsWhatBeadsReported pins the two label formats together:
// what Beads reports of a current issue, from its current text or from bd
// history, is not reported again from the issues table's Dolt history.
func TestDoltHistorySkipsWhatBeadsReported(t *testing.T) {
	d := denylist(t, testList)
	export := `{"_type":"issue","id":"dn-1","title":"clean","description":"line one\nfixes proj-3"}` + "\n"
	history := map[string]string{
		"dn-1": `[{"CommitHash":"bbbbbbbbbbbbbbbb","Issue":{"id":"dn-1","description":"line one\nfixes proj-3"}},
		          {"CommitHash":"aaaaaaaaaaaaaaaa","Issue":{"id":"dn-1","title":"for ACME"}}]`,
	}
	reported, err := Beads(context.Background(), "", d, fakeBd(export, history))
	if err != nil || len(reported) != 2 {
		t.Fatalf("Beads = %v, %v; want 2 findings", strs(reported), err)
	}
	tables := `{"rows": [{"table_name":"issues"}]}`
	diffs := map[string]string{"issues": `{"rows": [
		{"to_id":"dn-1","to_title":"clean","to_description":"line one\nfixes proj-3","from_id":"dn-1","from_title":"for ACME","from_commit":"aaaaaaaaaaaaaaaa","to_commit":"bbbbbbbbbbbbbbbb"}]}`}
	log := `{"rows": [{"commit_hash":"bbbbbbbbbbbbbbbb","message":"fine"}]}`
	got, err := DoltHistory(context.Background(), "", d, fakeDolt(tables, diffs, log), reported)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got)
}

// TestDoltHistoryFailsClosed: output the scan cannot read, or a table it
// cannot name safely, is an error, not a clean result.
func TestDoltHistoryFailsClosed(t *testing.T) {
	d := denylist(t, testList)
	ok := `{"rows": [{"table_name":"issues"}]}`
	diff := map[string]string{"issues": `{}`}
	log := `{"rows": [{"commit_hash":"aaaaaaaaaaaaaaaa","message":"fine"}]}`
	cases := map[string]DoltRunner{
		"no table list":    fakeDolt(`{"tables":[]}`, diff, log),
		"no tables at all": fakeDolt(`{}`, diff, log),
		"odd table name":   fakeDolt(`{"rows": [{"table_name":"is`+"`"+`sues"}]}`, diff, log),
		"unreadable diff":  fakeDolt(ok, map[string]string{"issues": `not json`}, log),
		"unreadable diff of a denylisted table": fakeDolt(`{"rows": [{"table_name":"proj-4tbl"}]}`,
			map[string]string{"proj-4tbl": `not json`}, log),
		"no rows key":       fakeDolt(ok, map[string]string{"issues": `{"tables":[]}`}, log),
		"no commit log":     fakeDolt(ok, diff, `{}`),
		"commit without id": fakeDolt(ok, diff, `{"rows": [{"message":"fine"}]}`),
		"dolt fails": func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("dolt broke on proj-4")
		},
	}
	for name, dolt := range cases {
		_, err := DoltHistory(context.Background(), "", d, dolt, nil)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(err.Error(), "proj-4") {
			t.Errorf("%s: the error repeats denylisted text: %v", name, err)
		}
	}
}

func TestPublishesLedger(t *testing.T) {
	yes := []string{
		"bd dolt push",
		"bd sync",
		"bops sync",
		"cd repo && bd dolt push",
		"bd -C /some/dir dolt push",
		"bd --actor me sync",
		"/usr/local/bin/bd dolt push --yes",
		"env BD_X=1 bd sync",
		"(bops sync)",
		"sh -c 'bd dolt push'",
		`bash -c "bd sync"`,
		"echo `bd sync`",
		`\\bd sync`,
		"bd sync>log",
		"bd backup sync",
		"bd federation sync",
		"dolt push origin main",
		`bd sql "CALL DOLT_PUSH('origin','main')"`,
		`dolt sql -q "call dolt_push()"`,
		"Bd sync",
		"BD dolt push",
		"dolt --data-dir x push",
		"bd backup --json sync",
		"bd -q backup sync",
		"bd federation --json sync",
		`bd --actor "Jane Doe" sync`,
		"bd -q --actor 'x y' sync",
		`bd "dolt" push`,
		"dolt backup sync origin",
		"dolt backup sync-url https://example.invalid/x",
		`echo "$(bd sync)"`,
		"bd create sync -p 1", // a bare sync or push word counts: fail closed
	}
	no := []string{
		"bd ready",
		"bd dolt pull",
		`bd comments add dn-1 "the sync step"`,
		`bd create "sync docs" -p 1`,
		`bd comments add dn-1 "push the fix"`,
		"git push",
		"bops status", // bops claim pushes the ledger: see TestReadingFailsClosed
		"abd sync",
	}
	for _, c := range yes {
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true", c)
		}
	}
	for _, c := range no {
		if PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = true, want false", c)
		}
	}
}

// TestCommitsHardCases covers commit text that a naive diff reader misses.
func TestCommitsHardCases(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	base := gitIn(t, root, "rev-parse", "HEAD")

	// An added line whose text starts with "++ " shows as "+++ ..." in the
	// diff, like a file header.
	write(t, filepath.Join(root, "plus.txt"), "ok\n++ acme\n")
	// git treats a file holding a NUL as binary and would print no lines.
	write(t, filepath.Join(root, "blob.dat"), "\x00\nacme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "tricky lines")
	tricky := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	// A forbidden word in a path, or in the author, is published too.
	write(t, filepath.Join(root, "proj-4.md"), "clean\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "-c", "user.email=dev@acme.invalid", "commit", "-q", "-m", "named file")
	named := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		named+" (commit headers):3: matches denylist line 3",
		named+" (commit headers):4: matches denylist line 3",
		named+" (path withheld: file 1 of the commit): matches denylist line 4",
		tricky+" blob.dat:2: matches denylist line 3",
		tricky+" plus.txt:2: matches denylist line 3")
}

func TestFilesScansPaths(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	write(t, filepath.Join(root, "acme.md"), "clean\nproj-1\n")
	gitIn(t, root, "add", "-A")

	got, err := Files(context.Background(), root, d)
	if err != nil {
		t.Fatal(err)
	}
	// README.md is entry 1 of git ls-files; acme.md is entry 2.
	equal(t, got,
		"(path withheld: git ls-files entry 2): matches denylist line 3",
		"(path withheld: git ls-files entry 2):2: matches denylist line 4")
}

func TestPublishTarget(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	ok := map[string]string{
		"bd dolt push":                  "/cwd",
		"  bops sync  ":                 "/cwd",
		"bd dolt push --force 2>&1":     "/cwd",
		"/usr/local/bin/bd dolt push":   "/cwd",
		"cd /r && bd dolt push":         "/r",
		"cd sub && bd -C x sync":        "/cwd/sub/x",
		"bd --directory=/r dolt push":   "/r",
		"cd ~/r && bd dolt push origin": filepath.Join(home, "r"),
	}
	for cmd, want := range ok {
		if got, good := PublishTarget(cmd, "/cwd"); !good || got != want {
			t.Errorf("PublishTarget(%q) = %q, %v; want %q", cmd, got, good, want)
		}
	}
	for _, cmd := range []string{
		`bd update dn-1 -d "x" && bd dolt push`,
		"bd dolt push; bd create x",
		"sh -c 'bd dolt push'",
		"cd /a && cd /b && bd sync",
		"bd --db /x dolt push",
		`cd "/with space" && bd sync`,
		"cd $HOME && bd sync",
		"cd ~other && bd sync",
		`git commit -m "run bd sync after"`,
		"echo;/usr/bin/bd sync",
		"bd sync\nbd update dn-1 --notes=x\nbd dolt push",
		"bd dolt push\nrm x",
		"bd dolt push\r\nrm x",
		"bd dolt push -C /other",
		"bd sync --directory=/o",
		"bd dolt push --db /o/x",
	} {
		if got, good := PublishTarget(cmd, "/cwd"); good {
			t.Errorf("PublishTarget(%q) = %q, true; want refused", cmd, got)
		}
	}
}

func TestIsConfig(t *testing.T) {
	for cmd, want := range map[string]bool{
		"bd config set dolt.auto-push false":           true,
		"cd /r && bd config get dolt.auto-push --json": true,
		"bd config set x y && bd dolt push":            false,
		"bd create x":                                  false,
		"bd config set x y\nbd dolt push":              false,
		"bd config get k\nbd sync":                     false,
		"bd config set a b c d":                        false,
	} {
		if got := IsConfig(cmd); got != want {
			t.Errorf("IsConfig(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestMentionsBd(t *testing.T) {
	for cmd, want := range map[string]bool{
		"bd ready":                       true,
		"cd x && bd ready":               true,
		"X=1 bd ready":                   true,
		"env A=b bd ready":               true,
		"sh -c 'bd ready'":               true,
		"/opt/bin/bd ready":              true,
		"git status; dolt log":           true,
		"Bd ready":                       true,
		"echo hi\nbd create x":           true,
		"if true; then bd create x; fi":  true,
		"{ bd create x; }":               true,
		"timeout 60 bd create x":         true,
		"xargs -n1 bd close":             true,
		`bash -lc "bd ready"`:            true,
		`grep "bd" file`:                 false,
		"rg 'dolt|bd'":                   false,
		`git log --grep="bd"`:            false,
		`git commit -m "fix bd parsing"`: false,
		// Fail closed: an unquoted bd, bops or dolt word anywhere counts,
		// which costs these an auto-push check.
		"ls .beads/dolt":    true,
		"rg dolt README.md": true,
	} {
		if got := MentionsBd(cmd); got != want {
			t.Errorf("MentionsBd(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// TestNameLookups: a builtin that only looks a name up (command -v or -V,
// type, which, hash) runs none of its arguments, so a command line made only
// of lookups has no ledger call. command without -v or -V runs its argument,
// and still counts, as does any line that also does something else.
func TestNameLookups(t *testing.T) {
	lookups := []string{
		"command -v dolt bd bops golangci-lint",
		"command -V bd",
		"command -pv bops",
		"command -p -v bd",
		"which bd",
		"which -a bd bops",
		"type bops",
		"type -a dolt",
		"hash bd",
		"sudo command -v bd",
		"env which bops",
		"which bd; type bops && command -v dolt",
	}
	for _, c := range lookups {
		if MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = true, want false", c)
		}
		if PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = true, want false", c)
		}
	}
	publishes := []string{
		"command bd dolt push",
		"command -p bd dolt push",
		"command bops claim dn-1",
		"command -p bops claim dn-1",
		"command -- -v bd dolt push", // -- ends the flags: -v is the command name
		"which bd; bd dolt push",
		"command -v bd && bops claim dn-1",
		`which "$(bd dolt push)"`,
		"which $(bops claim dn-1)",
		// A wrapper option's value is not a command name, so a lookup word
		// there exempts nothing.
		"env -u which bops claim dn-1",
		"exec -a type bops claim dn-1",
		"sudo -u which bops claim dn-1",
		"timeout -s hash 5 bops claim dn-1",
		"echo x | xargs -I hash bops claim dn-1",
		"env -u command -v bops claim dn-1",
		// Only the bare builtin names are lookups: a path may be any binary.
		"/tmp/x/which bops claim dn-1",
		"./type bops claim dn-1",
		// command takes only -p, -v and -V.
		"command -xv bops claim dn-1",
		// A word after command that is no flag is the command it runs, even
		// one that reads as a number: its -v is that command's own flag.
		`command sh -v -c '"$0" "$@"' bops claim dn-1`,
		`command sh -v -c 'exec "$@"' x bops land dn-1`,
		// A line that can rebind a lookup name gets no exemption: hash -p
		// and zsh's hash name=path bind a name to a binary, a function or
		// alias shadows the builtin, and PATH= picks another which.
		"hash -p /tmp/x/bops w; w claim dn-1",
		"hash -p /tmp/x/bops w",
		`which() { "$@"; }; which bops claim dn-1`,
		`type() { "$@"; }; type bops claim dn-1`,
		`command() { shift; "$@"; }; command -v bops claim dn-1`,
		"alias which=command\nwhich bops claim dn-1",
		"PATH=/tmp/x which bops claim dn-1",
		"export PATH=/tmp/x; which bops claim dn-1",
	}
	for _, c := range publishes {
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true", c)
		}
	}
	// Still guarded, as before the exemption: zsh's hash NAME=PATH binds, not
	// looks up, so the bops in its argument counts.
	for _, c := range []string{"command bd ready", "command -p bd ready", "cd x && command -v bd bops", "hash w=/tmp/x/bops; w claim dn-1", "command 5 -v bd create x"} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want true", c)
		}
	}
	// A hash argument the shell builds when it runs (a variable, a brace or
	// glob word, a quoted word) may turn out to be -p or NAME=PATH, so that
	// hash may bind and is no lookup.
	for _, c := range []string{
		"hash ${P:--p} /tmp/x/bops which; which claim dn-1",
		"hash {-p,/tmp/x/bops,which}; which claim dn-1",
		`hash "-p" /tmp/x/bops which; which claim dn-1`,
		"hash ?p /tmp/x/bops which; which claim dn-1",
	} {
		if inv := invocations(c)[0]; inv.lookup {
			t.Errorf("invocations(%q)[0].lookup = true, want false", c)
		}
	}
	if !PublishesLedger("hash ${P:--p} /tmp/x/bops which; which claim dn-1") {
		t.Error("PublishesLedger(hash ${P:--p} ...) = false, want true")
	}
}

func TestLedgerDirs(t *testing.T) {
	ok := map[string][]string{
		"bd ready":                                 {"/cwd"},
		"cd /r && bd create x":                     {"/cwd", "/r"},
		"cd sub && bd -C x update dn-1":            {"/cwd", "/cwd/sub", "/cwd/sub/x"},
		"bd --directory=/o show dn-1":              {"/cwd", "/o"},
		"git -C /g status && bd ready":             {"/cwd"},
		`bd create "then cd into it"`:              {"/cwd"},
		`bd update x --notes "run cd build first"`: {"/cwd"},
		`bd create --title "Use -C dir"`:           {"/cwd"},
		"mkdir -p n && cd n && bd init":            {"/cwd", "/cwd/n"},
		`cd "/a b" && bd ready`:                    {"/cwd", "/a b"},
	}
	for cmd, want := range ok {
		got, good := LedgerDirs(cmd, "/cwd")
		if !good || strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %q", cmd, got, good, want)
		}
	}
	for _, cmd := range []string{
		"bd --db /x/.beads/db create y",
		"BEADS_DIR=/x bd create y",
		`cd "$REPO" && bd create y`,
		"cd - && bd create y",
		"bd --db=/x create y",
		"pushd /x && bd ready",
		"dolt --data-dir /x sql",
	} {
		if got, good := LedgerDirs(cmd, "/cwd"); good {
			t.Errorf("LedgerDirs(%q) = %q, true; want refused", cmd, got)
		}
	}
}

func TestAutoPush(t *testing.T) {
	cfg := func(push, local string, fail bool) BdRunner {
		return func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "where --json":
				return []byte(`{}`), nil
			case "config get dolt.auto-push --json":
				if fail {
					return nil, errors.New("bd broke")
				}
				return []byte(`{"value":"` + push + `"}`), nil
			case "config get dolt.local-only --json":
				return []byte(`{"value":"` + local + `"}`), nil
			}
			return nil, fmt.Errorf("unexpected bd %v", args)
		}
	}
	cases := []struct {
		push, local string
		off         bool
	}{
		{"", "", false}, {"true", "", false}, {"false", "", true}, {"OFF", "", true},
		{"0", "", true}, {"", "true", true}, {"", "yes", true}, {"true", "no", false},
	}
	for _, c := range cases {
		ledger, off, err := AutoPush(context.Background(), "/", cfg(c.push, c.local, false))
		if err != nil || !ledger || off != c.off {
			t.Errorf("auto-push %q local-only %q: ledger %v off %v err %v; want off %v", c.push, c.local, ledger, off, err, c.off)
		}
	}
	if _, _, err := AutoPush(context.Background(), "/", cfg("", "", true)); err == nil {
		t.Error("config get failing: want an error")
	}
	localFails := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "config" && args[2] == "dolt.local-only" {
			return nil, errors.New("bd broke")
		}
		return []byte(`{"value":"true"}`), nil
	}
	if ledger, _, err := AutoPush(context.Background(), "/", localFails); !ledger || err == nil {
		t.Errorf("only local-only failing: ledger %v err %v; want an error", ledger, err)
	}
	bad := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "where" {
			return []byte(`{}`), nil
		}
		return []byte("not json"), nil
	}
	if _, _, err := AutoPush(context.Background(), "/", bad); err == nil {
		t.Error("malformed config output: want an error")
	}
	// A directory that does not exist holds no ledger (bd init may be about
	// to create it), whatever bd would say.
	if ledger, _, err := AutoPush(context.Background(), filepath.Join(t.TempDir(), "absent"), cfg("", "", true)); ledger || err != nil {
		t.Errorf("missing directory: ledger %v err %v", ledger, err)
	}
	// bd may type a value as a JSON boolean.
	typed := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "where":
			return []byte(`{}`), nil
		}
		if args[2] == "dolt.auto-push" {
			return []byte(`{"value":false}`), nil
		}
		return []byte(`{"value":null}`), nil
	}
	if _, off, err := AutoPush(context.Background(), "/", typed); err != nil || !off {
		t.Errorf("boolean auto-push false: off %v err %v", off, err)
	}
	none := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte(`{"error":"no_beads_directory"}`), errors.New("exit status 1")
	}
	if ledger, _, err := AutoPush(context.Background(), "/", none); ledger || err != nil {
		t.Errorf("no ledger: ledger %v err %v", ledger, err)
	}
	// Any other failure (bd missing, a lock, an old bd) is not "no ledger".
	broken := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, errors.New("bd: not found")
	}
	if _, _, err := AutoPush(context.Background(), "/", broken); err == nil {
		t.Error("bd where failing for another reason: want an error")
	}
}

// TestCommitsIgnoresTextconv: a textconv driver could rewrite what the
// diff shows; the scan reads the real text.
func TestCommitsIgnoresTextconv(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	base := gitIn(t, root, "rev-parse", "HEAD")
	gitIn(t, root, "config", "diff.hide.textconv", "true")
	write(t, filepath.Join(root, ".gitattributes"), "*.txt diff=hide\n")
	write(t, filepath.Join(root, "x.txt"), "acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "hidden")
	short := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, short+" x.txt:1: matches denylist line 3")
}

func TestSafeErr(t *testing.T) {
	d := denylist(t, testList)
	if got := d.SafeErr(errors.New("bd history proj-12: not found")).Error(); strings.Contains(got, "proj-") {
		t.Fatalf("SafeErr kept the matching text: %q", got)
	}
	if got := d.SafeErr(errors.New("bd: locked")).Error(); got != "bd: locked" {
		t.Fatalf("SafeErr changed a clean error: %q", got)
	}
}

// TestRunBdDoesNotWaitForOrphans: a bd that leaves a child holding its
// output must not hold the hook past its deadline.
func TestRunBdDoesNotWaitForOrphans(t *testing.T) {
	bin := t.TempDir()
	stub := "#!/bin/sh\nsleep 30 &\necho '{}'\n"
	if err := os.WriteFile(filepath.Join(bin, "bd"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	start := time.Now()
	out, err := RunBd(context.Background(), t.TempDir(), "where", "--json")
	if err != nil || strings.TrimSpace(string(out)) != "{}" {
		t.Fatalf("RunBd: %q, %v", out, err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("RunBd waited %v for an orphaned child", d)
	}
}

// TestReadingFailsClosed: bd behind a wrapper's flag value, a word the
// guard cannot read, a bops write and a ledger named by an unhandled flag
// all count, so none of them runs unchecked.
func TestReadingFailsClosed(t *testing.T) {
	for _, c := range []string{
		`ls | xargs -I {} bd update {} --notes x`,
		`sudo -u me bd create t`,
		`env -u X bd create t`,
		`timeout -s KILL 60 bd create t`,
		`find . -name x -exec bd create t \;`,
		`BD=bd; $BD create`,
		`"$(command -v bd)" create t`,
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want true", c)
		}
	}
	for _, c := range []string{`git status`, `cat bd.go`, `git commit -m "fix bd"`} {
		if MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = true, want false", c)
		}
	}

	for _, c := range []string{
		`bd $'sync'`,
		`S=sync; bd $S`,
		`bd "$(echo sync)"`,
		"bd `echo sync`",
		`bd $(echo dolt) push`,
		`bd dolt "$P"`,
		`bd backup --json $X`,
		`bops claim dn-1`,
		`bops land dn-1`,
		`bops renew dn-1`,
		`bops note dn-1 'where I am'`,
		`bops "$C" dn-1`,
		`$B claim dn-1`,
		`$B sync`,
		`bd sql "$Q"`,
		`bd sql < push.sql`,
		`dolt sql -q "$Q"`,
	} {
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true", c)
		}
	}
	for _, c := range []string{
		`bops status`,
		`bops next --json`,
		`bd ready`,
		`bd create t --body-file f`,
		`bd update dn-1 --notes "$(cat f)"`,
		`bd comments add dn-1 "$MSG"`,
		`bd sql "select 1"`,
		`$PYTHON script.py`,
		`bd $'ready'`,
	} {
		if PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = true, want false", c)
		}
	}

	refused := []string{
		`bd --global create t`,
		`bd --database other update dn-1`,
		`bd --database=other update dn-1`,
		`export BEADS_DIR=/x; bd create t`,
		`declare -x BEADS_DIR=/x && bd create t`,
		`env -C /o bd create t`,
		`sudo -D /o bd create t`,
		`find . -execdir bd create t \;`,
	}
	for _, c := range refused {
		if dirs, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %v, want refused", c, dirs)
		}
	}
	for c, want := range map[string][]string{
		`bd -C/x create t`:                  {"/cwd", "/x"},
		`bd -C=/x create t`:                 {"/cwd", "/x"},
		`cd -P /x && bd create t`:           {"/cwd", "/x"},
		`cd -- /x && bd create t`:           {"/cwd", "/x"},
		`ls | xargs -I {} bd close {}`:      {"/cwd"},
		`timeout -s KILL 60 bd -C /y ready`: {"/cwd", "/y"},
	} {
		got, ok := LedgerDirs(c, "/cwd")
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("LedgerDirs(%q) = %v, %v; want %v", c, got, ok, want)
		}
	}
}

// TestPublishTargetTakesBopsWrites: a bops write publishes, so it has an
// accepted shape, with plain or simply quoted arguments.
func TestPublishTargetTakesBopsWrites(t *testing.T) {
	for c, want := range map[string]string{
		`bops claim dn-1`:                    "/cwd",
		`bops renew dn-18g.14`:               "/cwd",
		`bops note dn-1 'where I am'`:        "/cwd",
		`bops land dn-1 --json`:              "/cwd",
		`cd /x && bops claim dn-1`:           "/x",
		`bops -C /y release dn-1 "done now"`: "/y",
	} {
		got, ok := PublishTarget(c, "/cwd")
		if !ok || got != want {
			t.Errorf("PublishTarget(%q) = %q, %v; want %q", c, got, ok, want)
		}
	}
	for _, c := range []string{
		`bops note dn-1 "$(cat f)"`,
		`bops claim dn-1 --directory=/z`,
		`bops claim dn-1 --db /z`,
		`bd sync --global`,
		`bops claim dn-1; bd create x`,
	} {
		if got, ok := PublishTarget(c, "/cwd"); ok {
			t.Errorf("PublishTarget(%q) = %q, want refused", c, got)
		}
	}
}

// TestBeadsRefusesAScanThatSawLess: a bd whose export or history output
// changed must not let an unscanned ledger pass as clean.
func TestBeadsRefusesAScanThatSawLess(t *testing.T) {
	d := denylist(t, "acme\n")
	issue := `{"_type":"issue","id":"dn-1","notes":"fine"}` + "\n"
	version := `[{"CommitHash":"abc123","Issue":{"id":"dn-1"}}]`
	infra := `{"_type":"issue","id":"dn-a1","issue_type":"agent"}` + "\n"
	wisp := `{"_type":"issue","id":"dn-w","ephemeral":true}` + "\n"
	both := `[{"id":"dn-1"},{"id":"dn-2"}]`
	for _, c := range []struct {
		name, export, count, list, history, want string
	}{
		{"empty export, issues counted", "", `{"count":3}`, "", version, "wrote 0 issue(s) but bd count reports 3"},
		{"short export", issue, `{"count":2}`, "", version, "wrote 1 issue(s) but bd count reports 2"},
		{"no count", issue, `{"schema_version":1}`, "", version, "no count"},
		{"repeated record", issue + issue, `{"count":2}`, "", version, "wrote 1 issue(s) but bd count reports 2"},
		{"bd count fails", issue, "", "", version, "(withheld)"},
		// An infra record makes up the count for an issue the export left
		// out (export.exclude_owners does that); the listed IDs catch it.
		{"padded export", issue + infra, `{"count":2}`, both, version, "left out 1 of the 2 issue(s)"},
		{"short list", issue, `{"count":1}`, `[]`, version, "bd list shows 0 issue(s) but bd count reports 1"},
		{"no list", issue, `{"count":1}`, `{"issues":[]}`, version, "no issue list"},
		// A renamed id field leaves every listed issue without an ID; each
		// counts as left out, so the scan refuses rather than passing.
		{"list without ids", issue, `{"count":1}`, `[{"issue_id":"dn-1"}]`, version, "left out 1 of the 1 issue(s)"},
		{"bd list fails", issue, `{"count":1}`, "fail", version, "(withheld)"},
		// A repeated or ephemeral list row must not stand in for an issue
		// the list left out, as the padded export would then pass.
		{"list repeats a row", issue + infra, `{"count":2}`, `[{"id":"dn-1"},{"id":"dn-1"}]`, version, "bd list shows 1 issue(s) but bd count reports 2"},
		{"list padded with a wisp", issue + infra + wisp, `{"count":2}`, `[{"id":"dn-1"},{"id":"dn-w","ephemeral":true}]`, version, "bd list shows 1 issue(s) but bd count reports 2"},
		// bd count leaves wisps out, so a wisp cannot make up the count.
		{"export padded with a wisp", issue + wisp, `{"count":2}`, `[{"id":"dn-1"},{"id":"dn-w","ephemeral":true}]`, version, "wrote 1 issue(s) but bd count reports 2"},
		// A memory whose ID is a left-out issue's is not that issue.
		{"memory stands in", issue + infra + `{"_type":"memory","id":"dn-2","value":"x"}` + "\n", `{"count":2}`, both, version, "left out 1 of the 2 issue(s)"},
		// The refusal counts each left-out issue once, against the distinct
		// issues listed.
		{"list repeats a left-out row", issue + infra, `{"count":2}`, `[{"id":"dn-1"},{"id":"dn-2"},{"id":"dn-2"}]`, version, "left out 1 of the 2 issue(s)"},
		{"empty history", issue, `{"count":1}`, "", `[]`, "no committed version"},
		{"null history", issue, `{"count":1}`, "", `null`, "no committed version"},
		// An issue is a wisp only if every record of it says so: one
		// ephemeral record ahead of a committed one must not excuse its
		// missing history.
		{"export disagrees on ephemeral", `{"_type":"issue","id":"dn-1","ephemeral":true}` + "\n" + issue, `{"count":0}`, "", `[]`, "no committed version"},
		// The list must agree too: a wisp the list calls committed needs
		// its history.
		{"list disagrees on ephemeral", `{"_type":"issue","id":"dn-1","ephemeral":true}` + "\n", `{"count":0}`, `[{"id":"dn-1"}]`, `[]`, "no committed version"},
		// The list must show a wisp: one it leaves out needs its history.
		{"wisp not listed", wisp, `{"count":0}`, `[]`, version, "no committed version"},
		// Every list row must agree: a repeated row that calls it committed
		// makes it an issue that needs its history.
		{"list rows disagree", wisp, `{"count":0}`, `[{"id":"dn-w","ephemeral":true},{"id":"dn-w"}]`, version, "no committed version"},
	} {
		t.Run(c.name, func(t *testing.T) {
			bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
				switch args[0] {
				case "export":
					return []byte(c.export), nil
				case "count":
					if c.count == "" {
						return nil, errors.New("bd count failed for Acme")
					}
					return []byte(c.count), nil
				case "list":
					switch c.list {
					case "":
						return listOf(c.export), nil
					case "fail":
						return nil, errors.New("bd list failed for Acme")
					}
					return []byte(c.list), nil
				case "history":
					if args[1] == "dn-w" {
						return []byte(`null`), nil // bd 1.3.4 has no history for a wisp
					}
					return []byte(c.history), nil
				}
				return nil, fmt.Errorf("unexpected bd %v", args)
			}
			_, err := Beads(context.Background(), t.TempDir(), d, bd)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Beads = %v, want an error containing %q", err, c.want)
			}
			if strings.Contains(strings.ToLower(err.Error()), "acme") {
				t.Errorf("the error repeats denylisted text: %v", err)
			}
		})
	}
}

// TestBeadsWispWithoutHistory: a wisp is never committed, so it has no
// history and a push does not carry it; that is not a refusal, and its
// current text is still scanned. bd 1.3.4 lists it under --include-infra.
func TestBeadsWispWithoutHistory(t *testing.T) {
	d := denylist(t, "acme\n")
	export := `{"_type":"issue","id":"dn-1","notes":"fine"}
{"_type":"issue","id":"dn-wisp-1","ephemeral":true,"title":"for Acme"}
`
	bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "export":
			return []byte(export), nil
		case "count":
			return []byte(`{"count":1}`), nil
		case "list":
			return []byte(`[{"id":"dn-1"},{"id":"dn-wisp-1","ephemeral":true}]`), nil
		case "history":
			if args[1] == "dn-1" {
				return []byte(`[{"CommitHash":"abc123","Issue":{"id":"dn-1"}}]`), nil
			}
			return []byte(`null`), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
	got, err := Beads(context.Background(), t.TempDir(), d, bd)
	if err != nil {
		t.Fatalf("a ledger with a wisp was refused: %v", err)
	}
	equal(t, got, "dn-wisp-1 title:1: matches denylist line 1")
}

// TestBeadsWispHistoryScanned: a wisp that does have committed versions (an
// issue made ephemeral after it was committed) has them scanned, each
// finding labelled with its commit.
func TestBeadsWispHistoryScanned(t *testing.T) {
	d := denylist(t, "acme\n")
	bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "export":
			return []byte(`{"_type":"issue","id":"dn-w","ephemeral":true,"title":"fine"}` + "\n"), nil
		case "count":
			return []byte(`{"count":1}`), nil
		case "list":
			return []byte(`[{"id":"dn-w","ephemeral":true}]`), nil
		case "history":
			return []byte(`[{"CommitHash":"abc123","Issue":{"id":"dn-w","title":"for Acme"}}]`), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
	got, err := Beads(context.Background(), t.TempDir(), d, bd)
	if err != nil {
		t.Fatalf("Beads = %v", err)
	}
	equal(t, got, "dn-w @abc123 title:1: matches denylist line 1")
}

// TestBeadsCommittedSkipsWispHistory: with the issues that have a committed
// version read in one go, a wisp without one costs no bd history call, while
// an issue made ephemeral after it was committed still has its history
// scanned. An answer that cannot be read leaves every issue to bd history.
func TestBeadsCommittedSkipsWispHistory(t *testing.T) {
	d := denylist(t, "acme\n")
	export := `{"_type":"issue","id":"dn-1","notes":"fine"}
{"_type":"issue","id":"dn-wisp-1","ephemeral":true,"title":"for Acme"}
{"_type":"issue","id":"dn-w2","ephemeral":true,"title":"fine"}
`
	var asked []string
	bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "export":
			return []byte(export), nil
		case "count":
			return []byte(`{"count":1}`), nil
		case "list":
			return []byte(`[{"id":"dn-1"},{"id":"dn-wisp-1","ephemeral":true},{"id":"dn-w2","ephemeral":true}]`), nil
		case "history":
			asked = append(asked, args[1])
			switch args[1] {
			case "dn-1":
				return []byte(`[{"CommitHash":"abc123","Issue":{"id":"dn-1"}}]`), nil
			case "dn-w2":
				return []byte(`[{"CommitHash":"abc123","Issue":{"id":"dn-w2","title":"for Acme"}}]`), nil
			}
			return []byte(`null`), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
	for name, c := range map[string]struct {
		committed CommittedIDs
		want      []string
	}{
		"committed IDs read": {
			func(context.Context) (map[string]bool, error) {
				return map[string]bool{"dn-1": true, "dn-w2": true}, nil
			},
			[]string{"dn-1", "dn-w2"},
		},
		"committed IDs unreadable": {
			func(context.Context) (map[string]bool, error) { return nil, errors.New("no rows") },
			[]string{"dn-1", "dn-wisp-1", "dn-w2"},
		},
		"no committed IDs": {nil, []string{"dn-1", "dn-wisp-1", "dn-w2"}},
	} {
		asked = nil
		got, err := BeadsWithCommitted(context.Background(), t.TempDir(), d, bd, c.committed)
		if err != nil {
			t.Fatalf("%s: Beads = %v", name, err)
		}
		equal(t, got, "dn-wisp-1 title:1: matches denylist line 1", "dn-w2 @abc123 title:1: matches denylist line 1")
		if strings.Join(asked, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: bd history ran for %v, want %v", name, asked, c.want)
		}
	}
}

// TestBeadsCommittedReadOnceOnlyForWisps: the committed IDs are read once a
// scan, and not at all for a ledger with no wisp, whose scan they cannot
// shorten.
func TestBeadsCommittedReadOnceOnlyForWisps(t *testing.T) {
	d := denylist(t, "acme\n")
	for name, c := range map[string]struct {
		export, list string
		want         int
	}{
		"two wisps": {`{"_type":"issue","id":"dn-1"}` + "\n" + `{"_type":"issue","id":"dn-w1","ephemeral":true}` + "\n" + `{"_type":"issue","id":"dn-w2","ephemeral":true}` + "\n",
			`[{"id":"dn-1"},{"id":"dn-w1","ephemeral":true},{"id":"dn-w2","ephemeral":true}]`, 1},
		"no wisp":                  {`{"_type":"issue","id":"dn-1"}` + "\n", `[{"id":"dn-1"}]`, 0},
		"ephemeral in export only": {`{"_type":"issue","id":"dn-1","ephemeral":true}` + "\n", `[{"id":"dn-1"}]`, 0},
	} {
		bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch args[0] {
			case "export":
				return []byte(c.export), nil
			case "count":
				return []byte(`{"count":1}`), nil
			case "list":
				return []byte(c.list), nil
			case "history":
				return []byte(`[{"CommitHash":"abc123","Issue":{"id":"` + args[1] + `"}}]`), nil
			}
			return nil, fmt.Errorf("unexpected bd %v", args)
		}
		n := 0
		committed := func(context.Context) (map[string]bool, error) {
			n++
			return map[string]bool{"dn-1": true}, nil
		}
		if _, err := BeadsWithCommitted(context.Background(), t.TempDir(), d, bd, committed); err != nil {
			t.Fatalf("%s: Beads = %v", name, err)
		}
		if n != c.want {
			t.Errorf("%s: the committed IDs were read %d time(s), want %d", name, n, c.want)
		}
	}
}

// TestBeadsCommittedKeepsNonWispRefusal: committed IDs that leave out an
// issue skip only a wisp's history. An issue the export or the list does not
// call ephemeral still has its history read, and none is still refused.
func TestBeadsCommittedKeepsNonWispRefusal(t *testing.T) {
	d := denylist(t, "acme\n")
	for name, export := range map[string]string{
		"not ephemeral":            `{"_type":"issue","id":"dn-1","notes":"fine"}` + "\n",
		"ephemeral in export only": `{"_type":"issue","id":"dn-1","ephemeral":true,"notes":"fine"}` + "\n",
	} {
		asked := false
		bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch args[0] {
			case "export":
				return []byte(export), nil
			case "count":
				return []byte(`{"count":1}`), nil
			case "list":
				return []byte(`[{"id":"dn-1"}]`), nil
			case "history":
				asked = true
				return []byte(`null`), nil
			}
			return nil, fmt.Errorf("unexpected bd %v", args)
		}
		none := func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }
		_, err := BeadsWithCommitted(context.Background(), t.TempDir(), d, bd, none)
		if !asked || err == nil || !strings.Contains(err.Error(), "no committed version") {
			t.Errorf("%s: history read %v, err %v; want the no-committed-version refusal", name, asked, err)
		}
	}
}

// TestDoltCommittedIDs: the IDs come from one query, and output that lacks
// the row the query always returns is not read as "nothing committed".
func TestDoltCommittedIDs(t *testing.T) {
	for out, want := range map[string]string{
		`{"rows": [{"id":""},{"id":"dn-1"},{"id":"dn-w2"}]}`: "dn-1 dn-w2",
		`{"rows": [{"id":""}]}`:                              "",
		`{}`:                                                 "error",
		`{"rows": [{"id":"dn-1"}]}`:                          "error",
		`{"rows": [{"id":""},{"issue_id":"dn-1"}]}`:          "error",
		`not json`:                                           "error",
	} {
		calls := 0
		dolt := func(_ context.Context, dir string, args ...string) ([]byte, error) {
			calls++
			if dir != "/db" || len(args) != 5 || args[0] != "sql" || !strings.Contains(args[4], "dolt_history_issues") || !strings.Contains(args[4], "dolt_history_wisps") {
				return nil, fmt.Errorf("unexpected dolt in %s: %v", dir, args)
			}
			return []byte(out), nil
		}
		ids, err := DoltCommittedIDs("/db", dolt)(context.Background())
		var got []string
		for id := range ids {
			got = append(got, id)
		}
		sort.Strings(got)
		g := strings.Join(got, " ")
		if err != nil {
			g = "error"
		}
		if g != want || calls != 1 {
			t.Errorf("%s: got %q (%v) in %d call(s), want %q in 1", out, g, err, calls, want)
		}
	}
}

// TestBeadsEphemeralWithHistoryIsAnIssue: an issue flagged ephemeral that
// has committed versions is a committed issue, not a wisp: bd count counts
// it (a row in the issues table with its flag set, as an import or direct
// SQL leaves it), and its history is scanned. A row only the list calls
// ephemeral is the same.
func TestBeadsEphemeralWithHistoryIsAnIssue(t *testing.T) {
	d := denylist(t, "acme\n")
	for name, c := range map[string]struct{ export, list string }{
		"flagged in both":          {`{"_type":"issue","id":"dn-1","ephemeral":true,"title":"fine"}` + "\n", `[{"id":"dn-1","ephemeral":true}]`},
		"flagged in the list only": {`{"_type":"issue","id":"dn-1","title":"fine"}` + "\n", `[{"id":"dn-1","ephemeral":true}]`},
	} {
		bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch args[0] {
			case "export":
				return []byte(c.export), nil
			case "count":
				return []byte(`{"count":1}`), nil
			case "list":
				return []byte(c.list), nil
			case "history":
				return []byte(`[{"CommitHash":"abc123","Issue":{"id":"dn-1","title":"for Acme"}}]`), nil
			}
			return nil, fmt.Errorf("unexpected bd %v", args)
		}
		got, err := Beads(context.Background(), t.TempDir(), d, bd)
		if err != nil {
			t.Fatalf("%s: Beads = %v", name, err)
		}
		equal(t, got, "dn-1 @abc123 title:1: matches denylist line 1")
	}
}

// TestBeadsReportsFindingsBeforeRefusing: a refusal still returns what the
// scan found before it, so the user hears about it now.
func TestBeadsReportsFindingsBeforeRefusing(t *testing.T) {
	d := denylist(t, "acme\n")
	export := `{"_type":"issue","id":"dn-1","notes":"for Acme"}` + "\n"
	version := `[{"CommitHash":"abc123","Issue":{"id":"dn-1"}}]`
	for name, c := range map[string]struct{ count, history, want string }{
		"count":   {`{"count":2}`, version, "bd count reports 2"},
		"history": {`{"count":1}`, `[]`, "no committed version"},
	} {
		bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch args[0] {
			case "export":
				return []byte(export), nil
			case "count":
				return []byte(c.count), nil
			case "list":
				return listOf(export), nil
			case "history":
				return []byte(c.history), nil
			}
			return nil, fmt.Errorf("unexpected bd %v", args)
		}
		got, err := Beads(context.Background(), t.TempDir(), d, bd)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: Beads = %v, want a refusal naming %q", name, err, c.want)
		}
		equal(t, got, "dn-1 notes:1: matches denylist line 1")
	}
}

// TestBeadsShortExportRefusedBeforeHistory: an export with fewer issues than
// bd count is refused before any history call, so a large ledger gets the
// actionable reason rather than running out of the push guard's budget.
func TestBeadsShortExportRefusedBeforeHistory(t *testing.T) {
	export := `{"_type":"issue","id":"dn-1","notes":"fine"}` + "\n"
	bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "export":
			return []byte(export), nil
		case "count":
			return []byte(`{"count":2}`), nil
		case "list":
			return listOf(export), nil
		}
		return nil, fmt.Errorf("unexpected bd %v", args)
	}
	_, err := Beads(context.Background(), t.TempDir(), denylist(t, "acme\n"), bd)
	if err == nil || !strings.Contains(err.Error(), "wrote 1 issue(s) but bd count reports 2") {
		t.Fatalf("Beads = %v, want the count refusal before any history call", err)
	}
}

// An empty ledger, with nothing to count, is clean.
func TestBeadsEmptyLedger(t *testing.T) {
	got, err := Beads(context.Background(), t.TempDir(), denylist(t, "acme\n"), fakeBd("", nil))
	if err != nil || len(got) != 0 {
		t.Fatalf("Beads = %v, %v", got, err)
	}
}

// TestBeadsRefusesHistoryWithoutIssue: a history record bd renamed would
// otherwise scan nothing and pass.
func TestBeadsRefusesHistoryWithoutIssue(t *testing.T) {
	d := denylist(t, "acme\n")
	bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "export":
			return []byte(`{"_type":"issue","id":"dn-1","notes":"fine"}` + "\n"), nil
		case "count":
			return []byte(`{"count":1}`), nil
		case "list":
			return []byte(`[{"id":"dn-1"}]`), nil
		}
		return []byte(`[{"CommitHash":"abc123","Committer":"x","Snapshot":{"notes":"filed for Acme"}}]`), nil
	}
	if _, err := Beads(context.Background(), t.TempDir(), d, bd); err == nil {
		t.Fatal("a history version without its issue was taken as clean")
	}
}

// TestAssignedSubstitutionIsNotACommand: VAR=$(...) runs what is inside,
// not an unknown command, so it is not taken for bd.
func TestAssignedSubstitutionIsNotACommand(t *testing.T) {
	for c, want := range map[string]bool{
		`x=$(git rev-parse HEAD)`:       false,
		"V=`git log -1`":                false,
		`x=$(git rev-parse HEAD) && ls`: false,
		`X=$(bd ready)`:                 true,
		`x=$(date) bd create t`:         true,
	} {
		if got := MentionsBd(c); got != want {
			t.Errorf("MentionsBd(%q) = %v, want %v", c, got, want)
		}
	}
}

// TestAutoPushWithoutBd: where bd is not installed there is no ledger it
// could write.
func TestAutoPushWithoutBd(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ledger, _, err := AutoPush(context.Background(), t.TempDir(), RunBd)
	if err != nil || ledger {
		t.Fatalf("AutoPush without bd = ledger %v, err %v; want no ledger, no error", ledger, err)
	}
}

// TestCommitsRootWithShowRootOff: log.showRoot=false hides a root commit's
// diff from git log; the scan must not depend on it.
func TestCommitsRootWithShowRootOff(t *testing.T) {
	isolate(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "config", "log.showRoot", "false")
	write(t, filepath.Join(root, "a.md"), "filed for acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "init")
	got, err := Commits(context.Background(), root, []string{"HEAD"}, denylist(t, testList))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strs(got), "\n"), "a.md:1") {
		t.Fatalf("root commit's added line not scanned: %v", strs(got))
	}
}

// TestCommitsIgnoresReplaceRefs: a push sends the real objects, whatever a
// local git replace ref shows.
func TestCommitsIgnoresReplaceRefs(t *testing.T) {
	root := newRepo(t)
	write(t, filepath.Join(root, "b.md"), "filed for acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "leak")
	leak := gitIn(t, root, "rev-parse", "HEAD")
	write(t, filepath.Join(root, "b.md"), "fine\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "--amend", "-m", "leak")
	clean := gitIn(t, root, "rev-parse", "HEAD")
	gitIn(t, root, "replace", leak, clean)
	got, err := Commits(context.Background(), root, []string{leak}, denylist(t, testList))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strs(got), "\n"), "b.md:1") {
		t.Fatalf("replace ref hid the pushed leak: %v", strs(got))
	}
}

// TestPrePushScanRefsAndTags: a push publishes its ref names and annotated
// tags too, and a ref at a blob or tree is not something the lint reads.
func TestPrePushScanRefsAndTags(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	head := gitIn(t, root, "rev-parse", "HEAD")
	zero := strings.Repeat("0", 40)
	ctx := context.Background()

	got, err := PrePushScan(ctx, root, []byte(fmt.Sprintf("refs/heads/acme-fix %s refs/heads/acme-fix %s\n", head, zero)), nil, d)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Join(strs(got), "\n")
	if !strings.Contains(s, "pre-push line 1") || strings.Contains(strings.ToLower(s), "acme") {
		t.Fatalf("ref name: want a finding naming the line, never the name: %q", s)
	}

	gitIn(t, root, "tag", "-a", "v1", "-m", "release for acme")
	tag := gitIn(t, root, "rev-parse", "v1")
	got, err = PrePushScan(ctx, root, []byte(fmt.Sprintf("refs/tags/v1 %s refs/tags/v1 %s\n", tag, zero)), nil, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("annotated tag message not scanned")
	}

	write(t, filepath.Join(root, "blob.txt"), "fine\n")
	blob := gitIn(t, root, "hash-object", "-w", "blob.txt")
	if _, err := PrePushScan(ctx, root, []byte(fmt.Sprintf("refs/tags/b %s refs/tags/b %s\n", blob, zero)), nil, d); err == nil {
		t.Fatal("a ref at a blob was passed unread")
	}

	got, err = PrePushScan(ctx, root, []byte(fmt.Sprintf("refs/heads/main %s refs/heads/main %s\n", head, zero)), nil, d)
	if err != nil || len(got) != 0 {
		t.Fatalf("clean push: %v, %v", strs(got), err)
	}
}

// TestPrePushScanNestedTags: tags of tags are read down to the commit, each
// named by 12 digits, and a chain of ten or more is refused, not passed.
func TestPrePushScanNestedTags(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	zero := strings.Repeat("0", 40)
	target := "HEAD"
	push := func(n int) ([]Finding, string, error) {
		name := fmt.Sprintf("n%d", n)
		gitIn(t, root, "tag", "-a", name, "-m", "release for acme", target)
		target = name
		sha := gitIn(t, root, "rev-parse", name)
		got, err := PrePushScan(context.Background(), root, []byte(fmt.Sprintf("refs/tags/v %s refs/tags/v %s\n", sha, zero)), nil, d)
		return got, sha, err
	}
	for n := 1; n <= 9; n++ {
		got, sha, err := push(n)
		if err != nil || len(got) != n {
			t.Fatalf("%d nested tag(s): %v, %v; want a finding in each", n, strs(got), err)
		}
		if want := "tag " + sha[:12]; got[0].Where != want {
			t.Errorf("finding at %q, want %q", got[0].Where, want)
		}
	}
	if got, _, err := push(10); err == nil {
		t.Fatalf("10 nested tags passed: %v", strs(got))
	}
}

// TestPrePushScanSkipsWhatTheRemoteHolds: a leak the remote already holds is
// public, so a new branch on top of it is scanned only for its own commits.
// Without the remote's shas every ancestor is scanned again.
func TestPrePushScanSkipsWhatTheRemoteHolds(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	ctx := context.Background()
	zero := strings.Repeat("0", 40)

	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, root, "init", "-q", "--bare", remote)
	write(t, filepath.Join(root, "old.md"), "for acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "old leak")
	gitIn(t, root, "push", "-q", remote, "main")

	gitIn(t, root, "checkout", "-q", "-b", "feature")
	write(t, filepath.Join(root, "new.md"), "clean\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "new work")
	head := gitIn(t, root, "rev-parse", "HEAD")
	line := []byte(fmt.Sprintf("refs/heads/feature %s refs/heads/feature %s\n", head, zero))

	got, err := PrePushScan(ctx, root, line, nil, d)
	if err != nil || len(got) == 0 {
		t.Fatalf("without the remote's shas the old leak must be found: %v, %v", strs(got), err)
	}

	held, err := RemoteHeads(ctx, root, remote)
	if err != nil {
		t.Fatal(err)
	}
	// A sha the remote holds but this clone lacks is ignored, not an error.
	held = append(held, strings.Repeat("e", 40))
	got, err = PrePushScan(ctx, root, line, held, d)
	if err != nil || len(got) != 0 {
		t.Fatalf("with the remote's shas: %v, %v", strs(got), err)
	}

	if _, err := RemoteHeads(ctx, root, "-uhack"); err == nil {
		t.Fatal("a remote that reads as an option must be refused")
	}
	// A doneness:: URL is listed at the URL it wraps.
	if got, err := RemoteHeads(ctx, root, HelperURL(remote)); err != nil || len(got) == 0 {
		t.Fatalf("doneness:: URL: %v, %v", got, err)
	}
	// Only branches and tags count: another ref may be visible only to the
	// pusher.
	review := filepath.Join(t.TempDir(), "review.git")
	gitIn(t, root, "init", "-q", "--bare", review)
	gitIn(t, root, "push", "-q", review, "main:refs/changes/01/1/1")
	if got, err := RemoteHeads(ctx, root, review); err != nil || len(got) != 0 {
		t.Fatalf("a review ref was counted as public: %v, %v", got, err)
	}
	// An insteadOf rule would send the listing to another server: refused.
	other := filepath.Join(t.TempDir(), "mirror.git")
	gitIn(t, root, "config", "url."+other+".insteadOf", remote)
	if _, err := RemoteHeads(ctx, root, remote); err == nil {
		t.Fatal("a listing rewritten to another server was trusted")
	}
	// A failed listing never names the URL, which can hold credentials.
	secret := "https://user:s3cret-token@127.0.0.1:1/x.git"
	if _, err := RemoteHeads(ctx, root, secret); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("failed listing: want an error without the URL, got %v", err)
	}
	// A listing out of time says so.
	past, cancel := context.WithDeadline(ctx, time.Now())
	defer cancel()
	if _, err := RemoteHeads(past, root, review); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("deadline passed: want a timed-out error, got %v", err)
	}
}

// TestRemoteHeadsCountsTags: history the remote holds only at an annotated
// tag is public too, and is not scanned again.
func TestRemoteHeadsCountsTags(t *testing.T) {
	root := newRepo(t)
	ctx := context.Background()
	d := denylist(t, testList)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, root, "init", "-q", "--bare", remote)
	write(t, filepath.Join(root, "old.md"), "for acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "old leak")
	gitIn(t, root, "tag", "-a", "v1", "-m", "rel")
	gitIn(t, root, "push", "-q", remote, "refs/tags/v1")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "new")
	head := gitIn(t, root, "rev-parse", "HEAD")
	line := []byte(fmt.Sprintf("refs/heads/f %s refs/heads/f %s\n", head, strings.Repeat("0", 40)))
	if got, err := PrePushScan(ctx, root, line, nil, d); err != nil || len(got) == 0 {
		t.Fatalf("without the listing the old leak must be found: %v, %v", strs(got), err)
	}
	held, err := RemoteHeads(ctx, root, remote)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := PrePushScan(ctx, root, line, held, d); err != nil || len(got) != 0 {
		t.Fatalf("history held at a tag was rescanned: %v, %v", strs(got), err)
	}
}

// TestRemoteHeadsSSHBatchMode: the listing runs ssh with BatchMode=yes, so a
// passphrase or keyboard-interactive prompt fails at once instead of
// stopping the hook until the timeout. The user's own ssh command keeps its
// options; a GIT_SSH program (maybe not OpenSSH) is left alone.
func TestRemoteHeadsSSHBatchMode(t *testing.T) {
	root := newRepo(t)
	ctx := context.Background()
	bin := t.TempDir()
	log := filepath.Join(bin, "args")
	// Each fake ssh logs its arguments; all but ssh itself log a tag first,
	// so a row can tell which program ran. Two have names sh reads otherwise
	// than strings.Fields: one in a directory named "ssh dir", and one whose
	// name holds a no-break space.
	spaced := filepath.Join(bin, "ssh dir")
	if err := os.Mkdir(spaced, 0o755); err != nil {
		t.Fatal(err)
	}
	nbsp := filepath.Join(bin, "ssh"+string(rune(0xa0))+"nb")
	for path, tag := range map[string]string{
		filepath.Join(bin, "ssh"):    "",
		filepath.Join(bin, "myssh"):  "myssh ",
		filepath.Join(spaced, "ssh"): "spaced ",
		nbsp:                         "nbsp ",
	} {
		s := "#!/bin/sh\necho \"" + tag + "$*\" >> " + log + "\nexit 1\n"
		if err := os.WriteFile(path, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	// git runs a set but empty GIT_SSH_COMMAND as the command: unset them.
	unset := func(k string) {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	unset("GIT_SSH")
	unset("GIT_SSH_COMMAND")
	url := "ssh://git@host.invalid/x.git"
	args := func() string {
		t.Helper()
		_ = os.Remove(log)
		if _, err := RemoteHeads(ctx, root, url); err == nil {
			t.Fatal("the fake ssh fails: want an error")
		}
		b, err := os.ReadFile(log)
		if errors.Is(err, fs.ErrNotExist) {
			return "(no ssh ran)"
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	if got := args(); !strings.Contains(got, "-o BatchMode=yes") {
		t.Errorf("plain ssh: %q, want BatchMode=yes", got)
	}
	t.Setenv("GIT_SSH_COMMAND", "ssh -o Port=2222")
	if got := args(); !strings.Contains(got, "Port=2222") || !strings.Contains(got, "BatchMode=yes") {
		t.Errorf("GIT_SSH_COMMAND: %q, want its options and BatchMode=yes", got)
	}
	unset("GIT_SSH_COMMAND")
	gitIn(t, root, "config", "core.sshCommand", "ssh -o Port=2223")
	if got := args(); !strings.Contains(got, "Port=2223") || !strings.Contains(got, "BatchMode=yes") {
		t.Errorf("core.sshCommand: %q, want its options and BatchMode=yes", got)
	}
	gitIn(t, root, "config", "--unset", "core.sshCommand")
	// ssh keeps the first value of an option, and a trailing comment would
	// swallow anything appended: BatchMode goes right after the program.
	t.Setenv("GIT_SSH_COMMAND", "ssh -o BatchMode=no # note")
	if got := args(); !strings.HasPrefix(got, "-o BatchMode=yes -o BatchMode=no") {
		t.Errorf("user's BatchMode=no: %q, want BatchMode=yes first", got)
	}
	// Leading whitespace of any kind, a newline included, keeps one command.
	t.Setenv("GIT_SSH_COMMAND", "\nssh -o Port=2224")
	if got := args(); !strings.HasPrefix(got, "-o BatchMode=yes -o Port=2224") {
		t.Errorf("newline-led GIT_SSH_COMMAND: %q, want BatchMode=yes then its options", got)
	}
	// A command that is not OpenSSH's ssh is left alone.
	t.Setenv("GIT_SSH_COMMAND", filepath.Join(bin, "myssh")+" -v")
	if got := args(); !strings.HasPrefix(got, "myssh -v ") || strings.Contains(got, "BatchMode") {
		t.Errorf("non-OpenSSH GIT_SSH_COMMAND: %q, want myssh run as written", got)
	}
	unset("GIT_SSH_COMMAND")
	t.Setenv("GIT_SSH", filepath.Join(bin, "myssh"))
	if got := args(); !strings.HasPrefix(got, "myssh ") || strings.Contains(got, "BatchMode") {
		t.Errorf("GIT_SSH program: %q, want myssh run as written", got)
	}
	unset("GIT_SSH")

	// Commands strings.Fields splits otherwise than sh. Each is left alone,
	// so sh runs it as the user wrote it, without BatchMode.
	for _, row := range []struct{ name, cmd, want string }{
		// An assignment-prefixed command: an option after the assignment
		// would be the command sh runs.
		{"assignment prefix", "X=" + filepath.Join(bin, "ssh") + " ssh -o Port=2225", "-o Port=2225 "},
		// A quoted program: its first field is not the program sh runs.
		{"quoted program", `"` + filepath.Join(spaced, "ssh") + `" -o Port=2226`, "spaced -o Port=2226 "},
		// A no-break space is part of a word to sh, not a separator.
		{"no-break space", nbsp + " -o Port=2227", "nbsp -o Port=2227 "},
	} {
		t.Setenv("GIT_SSH_COMMAND", row.cmd)
		if got := args(); !strings.HasPrefix(got, row.want) || strings.Contains(got, "BatchMode") {
			t.Errorf("%s: %q, want it run as written: %q, no BatchMode", row.name, got, row.want)
		}
	}
	// git runs a set but empty GIT_SSH_COMMAND as the command, not
	// core.sshCommand, so the environment is left alone; the same for a set
	// but empty core.sshCommand rather than plain ssh.
	gitIn(t, root, "config", "core.sshCommand", "ssh -o Port=2228")
	t.Setenv("GIT_SSH_COMMAND", "")
	if got := batchSSH(ctx, root); got != "" {
		t.Errorf("empty GIT_SSH_COMMAND: batchSSH = %q, want \"\"", got)
	}
	unset("GIT_SSH_COMMAND")
	gitIn(t, root, "config", "core.sshCommand", "")
	if got := batchSSH(ctx, root); got != "" {
		t.Errorf("empty core.sshCommand: batchSSH = %q, want \"\"", got)
	}
	gitIn(t, root, "config", "--unset", "core.sshCommand")
	// The same for a set but empty GIT_SSH, which git runs rather than ssh.
	t.Setenv("GIT_SSH", "")
	if got := batchSSH(ctx, root); got != "" {
		t.Errorf("empty GIT_SSH: batchSSH = %q, want \"\"", got)
	}
	unset("GIT_SSH")

	// A configuration git cannot read may hold the user's sshCommand: the
	// environment is left alone rather than replaced with plain ssh.
	broken := filepath.Join(t.TempDir(), "gitconfig")
	write(t, broken, "[core\n")
	t.Setenv("GIT_CONFIG_GLOBAL", broken)
	if got := batchSSH(ctx, root); got != "" {
		t.Errorf("unreadable config: batchSSH = %q, want \"\"", got)
	}
}

// TestCommitsReencodes: a commit in another encoding is also scanned as git
// log re-encodes it, so a UTF-8 pattern still matches.
func TestCommitsReencodes(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, "müller\n")
	// A clone that writes Latin-1 commits sets this, and git log would then
	// print Latin-1 too unless told otherwise.
	gitIn(t, root, "config", "i18n.commitEncoding", "ISO-8859-1")
	tree := gitIn(t, root, "rev-parse", "HEAD^{tree}")
	parent := gitIn(t, root, "rev-parse", "HEAD")
	who := "J M\xfcller <j@example.invalid> 1700000000 +0000" // ISO-8859-1
	raw := "tree " + tree + "\nparent " + parent + "\nauthor " + who + "\ncommitter " + who + "\nencoding ISO-8859-1\n\nfix\n"
	sha := hashObject(t, root, "commit", raw)
	// A plain commit after it, so it is not the first one read.
	plain := "A <a@example.invalid> 1700000001 +0000"
	next := hashObject(t, root, "commit", "tree "+tree+"\nparent "+sha+"\nauthor "+plain+"\ncommitter "+plain+"\n\nplain\n")
	got, err := Commits(context.Background(), root, []string{"--topo-order", parent + ".." + next}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		sha[:12]+" (people and message, re-encoded):1: matches denylist line 1",
		sha[:12]+" (people and message, re-encoded):2: matches denylist line 1")
}

// hashObject writes raw as a loose object of type typ, unchecked, so a test
// can build headers and bytes git's porcelain will not write.
func hashObject(t *testing.T, root, typ, raw string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "obj")
	write(t, p, raw)
	return gitIn(t, root, "hash-object", "-t", typ, "-w", "--literally", p)
}

// TestCommitsScansTheRawObject: extra headers (mergetag and others) and text
// after a NUL in the message are published, so they are scanned. A base64
// line inside a signature block is not, to spare false positives.
func TestCommitsScansTheRawObject(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	tree := gitIn(t, root, "rev-parse", "HEAD^{tree}")
	parent := gitIn(t, root, "rev-parse", "HEAD")
	who := "leak test <test@example.invalid> 1700000000 +0000"
	raw := "tree " + tree + "\nparent " + parent + "\nauthor " + who + "\ncommitter " + who + "\n" +
		"mergetag object " + parent + "\n type commit\n tag v1\n tagger " + who + "\n \n merged for acme\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n iQEzBAABCAAdFiEEacme0123+/abc==\n =acme\n -----END PGP SIGNATURE-----\n" +
		"\nsubject\n\x00hidden proj-5\n"
	sha := hashObject(t, root, "commit", raw)
	got, err := Commits(context.Background(), root, []string{parent + ".." + sha}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		sha[:12]+" (commit headers):10: matches denylist line 3",
		sha[:12]+" (commit message):2: matches denylist line 4")
}

func TestStripSignatures(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"a\n-----BEGIN PGP SIGNATURE-----\n\nQUNNRQ==\n=acme\n-----END PGP SIGNATURE-----\nb",
			"a\n-----BEGIN PGP SIGNATURE-----\n\n\n\n-----END PGP SIGNATURE-----\nb"},
		// Continuation lines of a header, and the SSH and x509 forms.
		{"gpgsig -----BEGIN SSH SIGNATURE-----\n acme\n -----END SSH SIGNATURE-----",
			"gpgsig -----BEGIN SSH SIGNATURE-----\n\n -----END SSH SIGNATURE-----"},
		{"-----BEGIN SIGNED MESSAGE-----\nacme\n-----END SIGNED MESSAGE-----",
			"-----BEGIN SIGNED MESSAGE-----\n\n-----END SIGNED MESSAGE-----"},
		{"gpgsig-sha256 -----BEGIN PGP SIGNATURE-----\n acme\n -----END PGP SIGNATURE-----",
			"gpgsig-sha256 -----BEGIN PGP SIGNATURE-----\n\n -----END PGP SIGNATURE-----"},
		// A mergetag's own signature, as continuation lines.
		{"mergetag object x\n tag v1\n -----BEGIN PGP SIGNATURE-----\n acme\n -----END PGP SIGNATURE-----",
			"mergetag object x\n tag v1\n -----BEGIN PGP SIGNATURE-----\n\n -----END PGP SIGNATURE-----"},
		// An armor block inside the embedded tag's message, not at its end.
		{"mergetag object x\n -----BEGIN PGP SIGNATURE-----\n acme\n -----END PGP SIGNATURE-----\n more text",
			"mergetag object x\n -----BEGIN PGP SIGNATURE-----\n acme\n -----END PGP SIGNATURE-----\n more text"},
		// Text that is not base64 inside a block is kept and scanned.
		{"-----BEGIN PGP SIGNATURE-----\nfor acme corp\n-----END PGP SIGNATURE-----",
			"-----BEGIN PGP SIGNATURE-----\nfor acme corp\n-----END PGP SIGNATURE-----"},
		// A block with no end is not a signature: nothing is dropped.
		{"-----BEGIN PGP SIGNATURE-----\nacme\n", "-----BEGIN PGP SIGNATURE-----\nacme\n"},
	} {
		if got := stripSignatures(tt.in); got != tt.want {
			t.Errorf("stripSignatures(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestTagsSkipSignatures: a signed tag's base64 signature is not scanned,
// its message is.
func TestTagsSkipSignatures(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	head := gitIn(t, root, "rev-parse", "HEAD")
	zero := strings.Repeat("0", 40)
	raw := "object " + head + "\ntype commit\ntag v1\ntagger leak test <t@example.invalid> 1700000000 +0000\n\n" +
		"release\n-----BEGIN PGP SIGNATURE-----\n\niQEzACME+/xyz==\n=acme\n-----END PGP SIGNATURE-----\n"
	tag := hashObject(t, root, "tag", raw)
	got, err := PrePushScan(context.Background(), root, []byte(fmt.Sprintf("refs/tags/v1 %s refs/tags/v1 %s\n", tag, zero)), nil, d)
	if err != nil || len(got) != 0 {
		t.Fatalf("signed tag: %v, %v", strs(got), err)
	}

	// An armor block typed into the message, not at its end, is scanned.
	raw = "object " + head + "\ntype commit\ntag v2\ntagger leak test <t@example.invalid> 1700000000 +0000\n\n" +
		"-----BEGIN PGP SIGNATURE-----\nacme\n-----END PGP SIGNATURE-----\nmore text\n"
	tag = hashObject(t, root, "tag", raw)
	got, err = PrePushScan(context.Background(), root, []byte(fmt.Sprintf("refs/tags/v2 %s refs/tags/v2 %s\n", tag, zero)), nil, d)
	if err != nil || len(got) != 1 {
		t.Fatalf("armor in a tag message: want one finding: %v, %v", strs(got), err)
	}
}

// TestCommitMessageArmorIsScanned: git never puts a commit's signature in
// its message, so an armor block there is scanned in full.
func TestCommitMessageArmorIsScanned(t *testing.T) {
	root := newRepo(t)
	base := gitIn(t, root, "rev-parse", "HEAD")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "x\n\n-----BEGIN PGP SIGNATURE-----\nacme\n-----END PGP SIGNATURE-----")
	got, err := Commits(context.Background(), root, []string{base + "..HEAD"}, denylist(t, testList))
	if err != nil || len(got) != 1 {
		t.Fatalf("want one finding: %v, %v", strs(got), err)
	}
}

func TestStripTrailingSignature(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"msg\n-----BEGIN PGP SIGNATURE-----\nQUJD\n-----END PGP SIGNATURE-----\n",
			"msg\n-----BEGIN PGP SIGNATURE-----\n\n-----END PGP SIGNATURE-----\n"},
		// Only the last block, when it ends the text.
		{"-----BEGIN PGP SIGNATURE-----\nacme\n-----END PGP SIGNATURE-----\nmore",
			"-----BEGIN PGP SIGNATURE-----\nacme\n-----END PGP SIGNATURE-----\nmore"},
		{"-----BEGIN PGP SIGNATURE-----\nacme\n-----END PGP SIGNATURE-----\n-----END PGP SIGNATURE-----",
			"-----BEGIN PGP SIGNATURE-----\nacme\n-----END PGP SIGNATURE-----\n-----END PGP SIGNATURE-----"},
		{"no signature\n", "no signature\n"},
	} {
		if got := stripTrailingSignature(tt.in); got != tt.want {
			t.Errorf("stripTrailingSignature(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestFilesSkipsAFileDeletedWhileRead: a file gone between Lstat and
// ReadFile is deleted from the work tree, not a setup error.
func TestFilesSkipsAFileDeletedWhileRead(t *testing.T) {
	root := newRepo(t)
	old := readFile
	t.Cleanup(func() { readFile = old })
	for _, gone := range []error{fs.ErrNotExist, syscall.ENOTDIR, errNotRegular} {
		readFile = func(string) ([]byte, error) { return nil, gone }
		if _, err := Files(context.Background(), root, denylist(t, testList)); err != nil {
			t.Fatal(err)
		}
	}
	// A path swapped for a symlink or a FIFO after the Lstat is skipped, not
	// followed or blocked on.
	readFile = old
	dir := t.TempDir()
	link, fifo := filepath.Join(dir, "link"), filepath.Join(dir, "fifo")
	if err := os.Symlink(filepath.Join(root, "README.md"), link); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, fifo} {
		if _, err := readRegular(p); !errors.Is(err, errNotRegular) {
			t.Fatalf("readRegular(%s): want errNotRegular, got %v", filepath.Base(p), err)
		}
	}
	// Any other read error still fails the scan.
	readFile = func(string) ([]byte, error) { return nil, fs.ErrPermission }
	if _, err := Files(context.Background(), root, denylist(t, testList)); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unreadable file: want a permission error, got %v", err)
	}
}

// TestScanAndSafeErrPerLine: an anchored pattern matches a CRLF line, and a
// line inside a longer error.
func TestScanAndSafeErrPerLine(t *testing.T) {
	d := denylist(t, "^acme$\n")
	if got := d.Scan("x", "fine\r\nacme\r\n"); len(got) != 1 {
		t.Fatalf("CRLF line not matched: %v", strs(got))
	}
	if err := d.SafeErr(errors.New("bd where: exit status 1:\nacme")); strings.Contains(err.Error(), "acme") {
		t.Fatalf("SafeErr printed the text: %v", err)
	}
}

// TestSafeErrAndWithholdAcrossNewline: a pattern whose match spans a line
// break in a multi-line error matches no one line, only the whole text, and
// SafeErr and Withhold both still withhold it.
func TestSafeErrAndWithholdAcrossNewline(t *testing.T) {
	d := denylist(t, `acme\s+corp`+"\n")
	err := errors.New("bd history: exit status 1:\nfiled for acme\ncorp by someone")
	if got := d.SafeErr(err).Error(); strings.Contains(got, "acme") || !strings.Contains(got, "denylist line 1") {
		t.Errorf("SafeErr printed a match spanning a newline: %q", got)
	}
	if got := Withhold(err, d).Error(); strings.Contains(got, "acme") || !strings.Contains(got, "(withheld)") {
		t.Errorf("Withhold printed a match spanning a newline: %q", got)
	}
	if got := Withhold(PushErr("ledger at %s", "q/acme\ncorp/x"), d).Error(); strings.Contains(got, "acme") {
		t.Errorf("Withhold printed a name whose match spans a newline: %q", got)
	}
}

// TestFilesReportsUnreadablePaths: only a file deleted from the work tree is
// skipped; a path that cannot be read is an error, not a clean pass.
func TestFilesReportsUnreadablePaths(t *testing.T) {
	root := newRepo(t)
	dir := filepath.Join(root, "sub")
	write(t, filepath.Join(dir, "a.md"), "filed for acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "sub")
	if err := os.Chmod(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	got, err := Files(context.Background(), root, denylist(t, testList))
	if err == nil {
		t.Fatalf("unreadable tracked file passed as clean: %v", strs(got))
	}
}

// A tracked file whose parent directory became a file is gone from the work
// tree, as a deleted file is: Lstat says ENOTDIR, not ErrNotExist.
func TestFilesSkipsPathUnderReplacedDir(t *testing.T) {
	root := newRepo(t)
	write(t, filepath.Join(root, "sub", "a.md"), "fine\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "sub")
	if err := os.RemoveAll(filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "sub"), "x\n")
	if _, err := Files(context.Background(), root, denylist(t, testList)); err != nil {
		t.Fatal(err)
	}
}

// TestBeadsScansNumbers: a number in the export or a past version is
// scanned with every digit it was written with, since a denylisted account
// or phone number can be one, and float notation would lose digits.
func TestBeadsScansNumbers(t *testing.T) {
	d := denylist(t, "# c\n\nacme\n12345678901234567\n")
	export := `{"_type":"issue","id":"dn-1","metadata":{"account":12345678901234567}}` + "\n"
	history := map[string]string{
		"dn-1": `[{"CommitHash":"bbbbbbbbbbbbbbbb","Issue":{"id":"dn-1","metadata":{"account":12345678901234567}}},
		          {"CommitHash":"aaaaaaaaaaaaaaaa","Issue":{"id":"dn-1","estimate":12345678901234567}}]`,
	}
	got, err := Beads(context.Background(), "", d, fakeBd(export, history))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"dn-1 metadata.account:1: matches denylist line 4",
		"dn-1 @aaaaaaaaaaaa estimate:1: matches denylist line 4")
}

// TestUnmarshalNumbersRejectsTrailingText: anything after the value is an
// error, as json.Unmarshal makes it, a stray closing bracket included.
func TestUnmarshalNumbersRejectsTrailingText(t *testing.T) {
	for _, in := range []string{`{"a":1} x`, `{"a":1}}`, `[1]]`, `{"a":1}{}`} {
		var v any
		if err := unmarshalNumbers([]byte(in), &v); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
	var v any
	if err := unmarshalNumbers([]byte("{\"a\":1}\n "), &v); err != nil {
		t.Errorf("trailing whitespace: %v", err)
	}
	// Where the decoder has an error of its own, that error is returned.
	var syn *json.SyntaxError
	if err := unmarshalNumbers([]byte(`{"a":1} x`), &v); !errors.As(err, &syn) {
		t.Errorf("trailing x: %v, want the decoder's *json.SyntaxError", err)
	}
}

// TestGuardedCoversMonitor: the Monitor tool runs a shell command as Bash
// does, so the guard reads it too.
func TestGuardedCoversMonitor(t *testing.T) {
	tc, err := ReadToolCall(strings.NewReader(`{"tool_name":"Monitor","cwd":"/x","tool_input":{"command":"bd dolt push","description":"d","timeout_ms":1000}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !tc.Guarded() {
		t.Error("a Monitor command that pushes the ledger is not guarded")
	}
	tc.ToolName = "Read"
	if tc.Guarded() {
		t.Error("a Read call is guarded")
	}
}

// TestCdUnderCDPATH: with CDPATH set, the shell resolves `cd sub` against
// CDPATH before the working directory, so the guard cannot tell which
// ledger the command reaches and refuses; ./sub, ../sub and absolute paths
// skip CDPATH and are followed. CDPATH set by the command itself counts too.
func TestCdUnderCDPATH(t *testing.T) {
	t.Setenv("CDPATH", "/elsewhere")
	for _, c := range []string{"cd sub && bd ready", "cd sub/x && bd create y", "cd .hidden && bd ready"} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("CDPATH set: LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	if got, ok := PublishTarget("cd sub && bd dolt push", "/cwd"); ok {
		t.Errorf("CDPATH set: PublishTarget = %q, want refused", got)
	}
	t.Setenv("HOME", "/h")
	follow := map[string][]string{
		"cd ./sub && bd ready": {"/cwd", "/cwd/sub"},
		"cd ../o && bd ready":  {"/cwd", "/o"},
		"cd /r && bd ready":    {"/cwd", "/r"},
		"cd ~/r && bd ready":   {"/cwd", "/h/r"}, // home, not CDPATH
		"cd && bd ready":       {"/cwd", "/h"},
		"cd . && bd ready":     {"/cwd"},
		"cd .. && bd ready":    {"/cwd", "/"},
	}
	for c, want := range follow {
		got, ok := LedgerDirs(c, "/cwd")
		if !ok || strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("CDPATH set: LedgerDirs(%q) = %q, %v; want %q", c, got, ok, want)
		}
	}
	if got, ok := PublishTarget("cd ./sub && bd dolt push", "/cwd"); !ok || got != "/cwd/sub" {
		t.Errorf("CDPATH set: PublishTarget(cd ./sub) = %q, %v", got, ok)
	}

	t.Setenv("CDPATH", "")
	for _, c := range []string{
		"CDPATH=/x; cd sub && bd ready",
		"export CDPATH=/x && cd sub && bd ready",
		"CDPATH+=/x; cd sub && bd ready",
		"cdpath=(/x); cd sub && bd ready",
		": ${CDPATH:=/x}; cd sub && bd ready",
		"read CDPATH < f; cd sub && bd ready",
		"shopt -s cdable_vars; cd sub && bd ready",
		"setopt cdablevars; cd sub && bd ready",
		"BEADS_DIR+=/x; bd create y",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	// A cd flag is not a directory the push could be read from.
	if got, ok := PublishTarget("cd -P && bd dolt push", "/cwd"); ok {
		t.Errorf("PublishTarget(cd -P) = %q, want refused", got)
	}
	if got, ok := LedgerDirs("cd sub && bd ready", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/sub" {
		t.Errorf("CDPATH unset: LedgerDirs = %q, %v", got, ok)
	}
}

// TestCdRedirectForms: forms that send a cd somewhere other than its first
// argument are refused. zsh's `cd old new` replaces old with new in $PWD,
// `cd +N` and `cd -N` pick from the directory stack, zsh reads any other
// dash word that is no cd flag as a directory, and after `--` a word
// starting with - is a directory, not a flag.
func TestCdRedirectForms(t *testing.T) {
	for _, c := range []string{
		"cd projA projB && bd create x",
		"cd -P projA projB && bd create x",
		"cd -- a b && bd ready",
		"cd +1 && bd ready",
		"cd -- -x && bd ready",
		"cd -- +1 && bd ready",
		"cd -1 && bd ready",
		"cd -P -0 && bd ready",
		"chdir +1 && bd create x", // zsh's chdir is cd
		"cd -x && bd create x",
		"cd -1a && bd ready",
		"cd -e && bd ready", // zsh's cd takes only -q, -s, -L and -P
		"cd -P -x && bd ready",
		"CD''PATH=/x; cd sub && bd ready", // quotes do not hide CDPATH
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	if got, ok := PublishTarget("cd +1 && bd dolt push", "/cwd"); ok {
		t.Errorf("PublishTarget(cd +1) = %q, want refused", got)
	}
	for c, want := range map[string]string{
		"cd -- /x && bd ready":     "/cwd /x",
		"chdir sub && bd create x": "/cwd /cwd/sub",
		"cd -q /x && bd ready":     "/cwd /x",
		"cd -LP /x && bd ready":    "/cwd /x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
}

// TestRedirectionsAreNotWords: a redirection's operator and its target are
// not words of the command. Before this, a redirect before a command hid the
// command's name (so a cd was not followed and the guard checked the wrong
// directory), a redirect after a cd was read as a second directory, and an fd
// number written against the operator (2>) was left as a word of its own.
func TestRedirectionsAreNotWords(t *testing.T) {
	for c, want := range map[string]string{
		// A redirect before the command no longer hides `cd`.
		">/dev/null cd sub && bd create x":  "/cwd /cwd/sub",
		"2>/dev/null cd sub && bd create x": "/cwd /cwd/sub",
		"&>/dev/null cd sub && bd create x": "/cwd /cwd/sub",
		"> /dev/null cd sub && bd create x": "/cwd /cwd/sub",
		// A redirect after it is not a second directory (zsh's `cd old new`).
		"cd sub >/dev/null && bd create x":   "/cwd /cwd/sub",
		"cd sub >>log 2>&1 && bd create x":   "/cwd /cwd/sub",
		"cd sub 2>&1 >/dev/null && bd ready": "/cwd /cwd/sub",
		"cd sub >|clobber && bd ready":       "/cwd /cwd/sub",
		"cd sub >&2 && bd ready":             "/cwd /cwd/sub",
		"bd ready >out.txt":                  "/cwd",
		// An fd number against the operator belongs to the redirection; one
		// separated by a space is still an argument.
		"bd list 2>/dev/null":              "/cwd",
		"bd list 2 >/dev/null":             "/cwd",
		"cd -- sub >/dev/null && bd ready": "/cwd /cwd/sub",
		// Only one digit is an fd: zsh reads 10>f as the argument 10 and
		// then >f, so the 10 is kept as a word rather than dropped.
		"bd list 10>/dev/null": "/cwd",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
	// A `cd` whose only following word is a redirect target goes home, not to
	// that target. Only this case needs the home directory, so only it is
	// conditional: the rest of the suite runs without one.
	if home, err := os.UserHomeDir(); err == nil {
		c, want := "cd >/tmp/x && bd ready", "/cwd "+home
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
	// A multi-digit run before the operator is kept, so a cd given one is
	// refused as two directories rather than sent somewhere unchecked.
	for _, c := range []string{
		"cd sub 10>log && bd ready",
		"cd sub 50>log && bd create x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	// A publish still counts when a redirect stands before it.
	for _, c := range []string{
		"make check; 2>/dev/null bd dolt push",
		">/dev/null bd dolt push",
		"2>&1 bd sync",
	} {
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true", c)
		}
	}
	// An input redirection still feeds text the guard cannot read, so it
	// keeps failing closed even though its target is no longer a word.
	for _, c := range []string{
		"dolt sql < query.sql",
		"dolt sql <query.sql",
		"dolt sql 0< query.sql",
		"dolt sql <<< 'select 1'",
	} {
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true (unreadable input)", c)
		}
	}
	// Dropping the target must not hide a command the guard reads: a heredoc
	// body and a process substitution are still read, and a target the shell
	// expands is kept, since a substitution in one runs.
	for _, c := range []string{
		"cat <<EOF\nbd dolt push\nEOF",
		"diff <(bd list) old.txt",
		"diff >(bd create x) old.txt",
		"echo hi >\"$(bd -C /other create x)\"",
		"echo hi >$(bd create x)",
		"echo hi >`bd create x`",
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want the inner command read", c)
		}
	}
	if !PublishesLedger("cat <<EOF\nbd dolt push\nEOF") {
		t.Error("PublishesLedger(heredoc holding a push) = false, want true")
	}
}

// TestRedirectionShapesFailClosed covers the spellings the first reading of
// redirections got wrong, each of which let a cd go unseen and so sent the
// guard at the wrong ledger. The rule they share: a redirection must leave
// no word of its own where a command name or a directory is read, and a word
// the shell quotes or deletes must never be folded into the redirection.
func TestRedirectionShapesFailClosed(t *testing.T) {
	// zsh writes force-clobber and combine against the operator. Left
	// unknown, the trailing | took the drop and the real target became the
	// command name, hiding the cd behind it. bash spells >| the same way and
	// rejects the other combine forms outright, so one word is dropped under
	// both shells and the reader goes on reading. The ! spellings part the
	// shells and are refused instead, below.
	for c, want := range map[string]string{
		">>| out cd sub && bd create x":  "/cwd /cwd/sub",
		">>& out cd sub && bd create x":  "/cwd /cwd/sub",
		">&| out cd sub && bd create x":  "/cwd /cwd/sub",
		"&>| out cd sub && bd create x":  "/cwd /cwd/sub",
		"&>>| out cd sub && bd create x": "/cwd /cwd/sub",
		"cd sub >>&1 && bd ready":        "/cwd /cwd/sub",
		// The testing pass found &>> listed but unexercised.
		"cd sub &>>log && bd create x": "/cwd /cwd/sub",
		// Dropping the target must not displace a flag's value: the shell
		// strips `<f` and hands bd `-C create x`, so create is the directory.
		"bd -C <f create x": "/cwd /cwd/create",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
	// The ! spellings are zsh's alone: bash reads the ! as the target and
	// runs the word behind it, so following either shell's reading would miss
	// what the other does. See TestFdVarAndForceSuffixFailClosed for the bd
	// the guard must still see in them.
	for _, c := range []string{
		">! out cd sub && bd create x",
		">>! out cd sub && bd create x",
		">&! out cd sub && bd create x",
		"&>! out cd sub && bd create x",
		"cd sub >! out && bd ready",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (only zsh spells >!)", c, got)
		}
	}
	// A line continuation is deleted by the shell, so it starts no word. An
	// empty one used to finish in the real target's place, taking the drop
	// and leaving the target a word of the command, which shifted bd's
	// positionals and hid an unreadable sql query file.
	for _, c := range []string{
		"bd > \\\n out sql -f q.sql",
		"bd \\\n sql -f q.sql",
	} {
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true (an unreadable sql query)", c)
		}
	}
	if got, ok := LedgerDirs("cd sub \\\n && bd ready", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/sub" {
		t.Errorf("LedgerDirs(cd over a continuation) = %q, %v; want /cwd /cwd/sub", got, ok)
	}
	// An input redirection feeds text the guard cannot read, so the reader
	// marks the command. The marker is no path and no command name: it goes
	// at the end, and a cd or -C given it is refused rather than resolved.
	for _, c := range []string{
		"<in cd sub && bd create x",
		"<<<x cd sub && bd create x",
		"<>rw cd sub && bd create x",
		"cd </dev/null && bd create x",
		"cd -P <f && bd ready",
		"bd -C <f",
		// `<>` opens stdin read-write, so it is unreadable input too. The
		// shell does cd here, so refusing is the fail-closed over-refusal.
		"cd sub <>rw && bd ready",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (input the guard cannot read)", c, got)
		}
	}
	if !PublishesLedger("dolt sql <>q.sql") {
		t.Error("PublishesLedger(dolt sql <>q.sql) = false, want true (unreadable input)")
	}
	// A digit the shell quotes is an argument, not an fd, so it stays a word
	// of the command. Escaped it used to be dropped, which sent a cd
	// somewhere the guard never checked.
	for c, want := range map[string]string{
		`cd \2>/dev/null && bd ready`:  "/cwd /cwd/2",
		`cd '2'>/dev/null && bd ready`: "/cwd /cwd/2",
		`bd -C '2'>log ready`:          "/cwd /cwd/2",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
	// Kept as a word, such a digit makes a cd that already has a directory
	// read as zsh's `cd old new`, which is refused.
	for _, c := range []string{
		`cd sub \2>log && bd ready`,
		`cd sub '2'>log && bd ready`,
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (a quoted digit is an argument)", c, got)
		}
	}
	// A multi-digit run is kept as a word because the shells disagree on it.
	// In command position that word is no command, so the guard must refuse
	// rather than read it as the name and miss the cd behind it.
	for _, c := range []string{
		"10>out cd sub && bd create x",
		"{n}>out cd sub && bd create x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (an fd stands where the command name should)", c, got)
		}
	}
	// A directory must never be read from such a run either: zsh would cd to
	// /cwd/10 and bash would go home, so the hook refuses rather than check
	// a ledger the shell may not be writing in.
	for _, c := range []string{
		"cd 10>out && bd create x",
		"bd -C 10>out create x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (zsh and bash read the run differently)", c, got)
		}
	}
	// A plain directory named 10 is unaffected: only a run written against
	// an operator is ambiguous.
	if got, ok := LedgerDirs("cd 10 && bd create x", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/10" {
		t.Errorf("LedgerDirs(cd 10) = %q, %v; want /cwd /cwd/10, true", got, ok)
	}
	// Only an fd variable's braces hold an identifier. Another tool's
	// placeholder must still be read, xargs -I {} above all.
	if got, ok := LedgerDirs("ls | xargs -I {} bd close {}", "/cwd"); !ok || strings.Join(got, " ") != "/cwd" {
		t.Errorf("LedgerDirs(xargs placeholder) = %q, %v; want /cwd, true", got, ok)
	}
	// The reader follows a redirect around a cd, but a publish carrying one
	// still fails the shape check: only a trailing 2>&1 is allowed through.
	if got, ok := PublishTarget("cd sub >/dev/null && bd dolt push", "/cwd"); ok {
		t.Errorf("PublishTarget(a publish behind a redirect) = %q, want refused", got)
	}
	if got, ok := PublishTarget("bd dolt push 2>&1", "/cwd"); !ok || got != "/cwd" {
		t.Errorf("PublishTarget(bd dolt push 2>&1) = %q, %v; want /cwd, true", got, ok)
	}
}

// TestFdVarAndForceSuffixFailClosed: two shapes the reader's first pass at
// redirections got half right. zsh's {n}> names an fd variable, which the
// reader folded away only where the command name stands; in a directory's
// place the braces survived as a word, so `cd {n}>f` resolved to /cwd/{n}, a
// directory neither shell visits -- both read {n}> as the operator and run cd
// with no argument, which goes home. And zsh's force suffix written clear of
// its target (`>! out`) parts the shells: zsh reads out as the target, while
// bash, which has no >!, takes the ! as the target and runs out as a word of
// the command. Neither reading can be kept -- dropping the word hides bash's
// command, keeping it moves bd's subcommand along by one and hides a publish
// -- so the reader keeps the word, which is what lets the guard see a bd at
// all, and refuses the command whole.
func TestFdVarAndForceSuffixFailClosed(t *testing.T) {
	// An fd variable is no directory, wherever in the command it stands.
	for _, c := range []string{
		"cd {n}>f && bd create x",
		"cd sub {n}>f && bd create x",
		"bd -C {n}>f create x",
		"bd --directory {n}>f create x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (an fd variable is no directory)", c, got)
		}
	}
	// Quoted, the braces are a real directory and must still resolve.
	if got, ok := LedgerDirs("cd '{n}'>f && bd ready", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/{n}" {
		t.Errorf("LedgerDirs(quoted braces) = %q, %v; want /cwd /cwd/{n}, true", got, ok)
	}
	// A quoted or escaped digit against an operator is an argument in both
	// shells, so it stands where the command name should: the guard refuses
	// rather than read it as the name and miss the cd behind it.
	for _, c := range []string{`'2'>out cd sub && bd create x`, `\2>out cd sub && bd create x`} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (a quoted digit is no command name)", c, got)
		}
	}
	// A force suffix clear of its target: bash runs the word zsh redirects to,
	// so the guard must still see a bd behind it, and must refuse rather than
	// resolve one shell's directory.
	for _, c := range []string{
		">! bd create x",
		">! cd sub && bd create x",
		">>! bd create x",
		"&>! bd create x",
		">&! bd create x",
		"bd >! out sql -f q.sql",
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false; bash runs bd here", c)
		}
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (the shells part over the target)", c, got)
		}
	}
	// Written against its target the suffix is exact: both shells drop one
	// word, so the reader goes on following the command.
	if got, ok := LedgerDirs("cd sub >!out && bd create x", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/sub" {
		t.Errorf("LedgerDirs(cd sub >!out) = %q, %v; want /cwd /cwd/sub, true", got, ok)
	}
	// The combine suffixes do not part the shells: bash spells >| the same way
	// and rejects the others outright, so their target is dropped under both.
	if got, ok := LedgerDirs("cd sub >| out && bd create x", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/sub" {
		t.Errorf("LedgerDirs(cd sub >| out) = %q, %v; want /cwd /cwd/sub, true", got, ok)
	}
	// A publish carrying such a suffix still fails the shape check.
	if got, ok := PublishTarget(">! bd dolt push", "/cwd"); ok {
		t.Errorf("PublishTarget(>! bd dolt push) = %q, want refused", got)
	}
}

// TestForceSuffixBeforeHashFailsClosed: a ! force suffix written against a #
// is no comment start. bash has no >! operator, so it reads >!#foo as > with
// the target word !#foo -- # begins no comment inside a word -- and runs the
// rest of the line; zsh parse-errors on the spelling. Absorbing the ! left the
// # at the start of a word, where the reader's comment branch ate the whole
// line, command and all, so the guard never saw the bd behind it.
func TestForceSuffixBeforeHashFailsClosed(t *testing.T) {
	for _, c := range []string{
		">!#foo bd create x",
		">>!#foo bd create x",
		"2>!#foo bd create x",
		"&>!#foo bops claim dn-1",
		">!#foo bd -C other create x",
		"cd sub >!#foo && bd create x",
		"bash -c '>!#foo bd create x'",
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want true: bash runs the command behind the suffix", c)
		}
	}
	// The directory must be the one bash reaches, or refused -- never a silent
	// cwd that hides the cd.
	if got, ok := LedgerDirs("cd sub >!#foo && bd create x", "/cwd"); ok {
		want := []string{"/cwd", "/cwd/sub"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("LedgerDirs(cd sub >!#foo && bd create x) = %q, want %q or a refusal", got, want)
		}
	}
}

// TestAmbiguousRedirectIsNoLookup: a force suffix clear of its target can
// leave a lookup flag standing where zsh reads the filename. To the reader
// `command >! -v bd create x` is a name lookup, which ledgerCalls exempts
// whole-line -- but zsh redirects to -v and runs bd. The exemption turns both
// MentionsBd and PublishesLedger false, so guarded() never calls the guard and
// LedgerDirs' own amb refusal is never reached.
func TestAmbiguousRedirectIsNoLookup(t *testing.T) {
	for _, c := range []string{
		"command >! -v bd create x",
		"command >! -V bd create x",
		"command >! -pv bd create x",
		"command >! -v bops claim dn-1",
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false; zsh runs bd here, so the guard must look", c)
		}
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused (the shells part over the target)", c, got)
		}
	}
	// A plain lookup with no ambiguous redirection is still exempt.
	if MentionsBd("command -v bd create x") {
		t.Error("MentionsBd(command -v bd create x) = true; a lookup runs nothing")
	}
}

// TestOptionSettingRefusesRelativeCd: shell options can send a relative cd
// elsewhere (cdable_vars, spelt many ways), so a command that runs any
// option-setting command (set, setopt, unsetopt, shopt, emulate, or a
// BASHOPTS or SHELLOPTS assignment) has its relative cd refused, whatever
// the option. A cd to ./<dir>, ../<dir> or an absolute path is still
// followed. A shell started with option flags (bash -i, zsh -o name) is
// refused outright: its options and start-up files are unseen, and an
// interactive bash's autocd changes directory with no cd word.
func TestOptionSettingRefusesRelativeCd(t *testing.T) {
	for _, c := range []string{
		"set -e; cd sub && bd ready",
		"set -euo pipefail; cd sub && bd ready",
		"t=/x; setopt CD_ABLE_VARS; cd t && bd create x",
		"set -T; cd proj && bd create x",
		"unsetopt +T; cd proj && bd create x",
		"setopt -m 'cd?ble*'; cd proj && bd create x",
		"setopt cd${x}vars; cd proj && bd create x",
		"shopt -s cd''able_vars; cd proj && bd create x",
		"emulate zsh -o cdablevars; cd proj && bd create x",
		"BASHOPTS=cd''able_vars bash -c 'cd proj && bd create x'",
		"builtin set -o posix; cd proj && bd ready",
		"zsh -c 'setopt foo; cd proj && bd ready'",
		// Options set with no option command the guard can name: zsh's
		// precommand modifiers, its options array, a command name the
		// shell expands, a backslash-newline the shell drops.
		"noglob setopt cd_able_vars; cd proj && bd create x",
		"nocorrect setopt cd_able_vars; cd proj && bd create x",
		"- setopt cd_able_vars; cd proj && bd create x",
		"options[cd_able_vars]=on; cd proj && bd create x",
		"options=(cd_able_vars on); cd proj && bd create x",
		"s=setopt; $s cd_able_vars; cd proj && bd create x",
		"$(echo setopt) cd_able_vars; cd proj && bd create x",
		"\"set\\\nopt\" cd_able_vars; cd proj && bd create x",
		// BASHOPTS, SHELLOPTS and the start-up files a child shell reads.
		"BASHOPTS=$v bash -c 'cd proj && bd create x'",
		"SHELLOPTS=x bash -c 'cd proj && bd create x'",
		"BASH_ENV=./e bash -c 'cd proj && bd create x'",
		"ZDOTDIR=./z zsh -c 'cd proj && bd create x'",
		// A shell with option flags is refused whatever its cd.
		"bash -i -c 'shopt -s autocd; sub; bd create x'",
		"bash -lc 'cd /x && bd ready'",
		"zsh -T -c 'cd /x && bd create x'",
		"zsh --cdablevars -c 'cd /x && bd create x'",
		"zsh -o cdablevars -c 'cd /x && bd create x'",
		"sh -ec 'cd /x && bd ready'",
		"zsh +o nocdablevars -c 'cd /x && bd create x'",
		"F=-i; bash $F -c 'cd /x && bd create x'",
		"exec -l bash -c 'cd /x && bd create x'",
		"exec -a -zsh zsh -c 'cd /x && bd create x'",
		"mksh -i -c 'cd /x && bd create x'",
		"tcsh -f -c 'cd /x && bd create x'",
		// sudo -i runs the command in the target user's home.
		"sudo -i bd create x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	for c, want := range map[string]string{
		"set -e; cd ./sub && bd ready":           "/cwd /cwd/sub",
		"set -e; cd ../sub && bd ready":          "/cwd /sub",
		"set -e; cd /x && bd ready":              "/cwd /x",
		"setopt cdablevars; cd . && bd ready":    "/cwd",
		"zsh -c 'cd sub && bd ready'":            "/cwd /cwd/sub",
		"bash -c 'cd /x && bd ready'":            "/cwd /x",
		"timeout 60 bash -c 'cd /x && bd ready'": "/cwd /x",
		// zsh applies AUTO_CD only to commands read from standard input,
		// and bash autocd only in an interactive shell, so under `zsh -c`
		// or `bash -c` a bare name runs no cd.
		"setopt autocd; sub; bd ready": "/cwd",
		"cd sub && bd create 'set -e'": "/cwd /cwd/sub",
		// A partly quoted assignment is still an assignment, so the shell
		// after it and its script are read.
		"A=''b bash -c 'cd /x && bd create y'": "/cwd /x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
}

// TestShellScriptsAndStoredCode: the script a shell runs is found as the
// shell finds it (past --, flags and -o values), also after a wrapper's
// flag value (env -u X bash -c); code stored for later (trap, alias,
// zsh's functions array) is read or counts as option-setting.
func TestShellScriptsAndStoredCode(t *testing.T) {
	for _, c := range []string{
		"zsh -c -o x 'bd create y'",
		"bash -c -- 'bd create y'",
		"env -u X bash -c 'bd create y'",
		"trap 'bd create y' EXIT",
		"alias b='bd create y'",
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want the script read", c)
		}
	}
	for _, c := range []string{
		"zsh -c -o x 'cd /x && bd create y'",
		"env -u X bash -c 'cd /x && bd create y'",
		"sudo -u me bash -c 'cd /x && bd create y'",
		"csh -c 'cd /x && bd create y'", // csh and fish always read rc files
		"fish -c 'cd /x; bd create y'",
		"trap 'setopt cd_able_vars' DEBUG; cd proj && bd create x",
		"alias s='setopt cd_able_vars'; cd proj && bd create x",
		"functions[f]=x; cd proj && bd create x",
		": ${options[cd_able_vars]::=on}; cd proj && bd create x",
		"sudo -Hi bd create x",
		"sudo -iu root bd create x",
		"sudo --logi bd create x",
		"sudo -D/x bd create x",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	for c, want := range map[string]string{
		"bash -c -- 'cd /x && bd ready'":    "/cwd /x",
		"bash -c \"cd /x && bd create $T\"": "/cwd /x", // a script with a variable is still read
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != want {
			t.Errorf("LedgerDirs(%q) = %q, %v; want %s", c, got, ok, want)
		}
	}
}

// TestShellReaderReviewRegressions: forms the dn-2jd rules first misread.
// A shell script is still read when the shell's flags are not the ones
// shellScript models (bash --rcfile F, zsh's valueless -O); a cd in a trap
// or alias body runs later, so it is refused rather than followed; and an
// -i or -D cluster or --login moves the directory only after sudo, so a
// search such as rg -i is followed, as is a bd argument named like a shell.
func TestShellReaderReviewRegressions(t *testing.T) {
	for _, c := range []string{
		"bash --rcfile /dev/null -c 'bd create y'",
		"bash --init-file f -c 'bd create y'",
		"zsh -O -c 'bd create y'",
		"zsh -cO 'bd create y'",
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want the script read", c)
		}
	}
	for _, c := range []string{
		"trap 'cd /tmp' EXIT; cd ledger && bd create x",
		"alias a='cd /tmp'; cd ledger && bd create x",
		"sudo -u me -E bash -c 'cd /x && bd create y'",
		"find . -execdir bd ready ;",
		"/usr/bin/sudo -Hi bd create x",
		"sudo -HD/x bd create t",                    // -D with its value attached in a cluster
		"sudo -iuroot1 bd create t",                 // -i, then -u with an attached user
		"SUDO -i bd create t",                       // a case-insensitive file system runs sudo
		"trap 'bd -C sub create x' EXIT; cd /other", // runs later, from elsewhere
		"sudo -g grp -u me bash -c 'cd /x && bd create y'",
		"env -u A FOO=1 bash -c 'cd /x && bd create y'",
		"timeout -s KILL 60 bash -c 'cd /x && bd create y'",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); ok {
			t.Errorf("LedgerDirs(%q) = %q, want refused", c, got)
		}
	}
	for _, c := range []string{
		"rg -i dolt README.md",
		"grep -rni bd .",
		"docker run -it dolthub/dolt",
		"env -i bd ready",
		"timeout -s KILL 60 bd create fish",
		"nice -n 5 bd list --label sh",
	} {
		if got, ok := LedgerDirs(c, "/cwd"); !ok || strings.Join(got, " ") != "/cwd" {
			t.Errorf("LedgerDirs(%q) = %q, %v; want /cwd", c, got, ok)
		}
	}
}

// TestCdUnderBASHOPTS: an exported BASHOPTS holding cdable_vars turns the
// option on in a child bash, so a relative cd is refused as under CDPATH.
func TestCdUnderBASHOPTS(t *testing.T) {
	t.Setenv("BASHOPTS", "checkwinsize:cdable_vars:cmdhist")
	if got, ok := LedgerDirs("cd sub && bd ready", "/cwd"); ok {
		t.Errorf("BASHOPTS cdable_vars: LedgerDirs = %q, want refused", got)
	}
	if got, ok := PublishTarget("cd sub && bd dolt push", "/cwd"); ok {
		t.Errorf("BASHOPTS cdable_vars: PublishTarget = %q, want refused", got)
	}
	if got, ok := LedgerDirs("cd ./sub && bd ready", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/sub" {
		t.Errorf("BASHOPTS cdable_vars: LedgerDirs(cd ./sub) = %q, %v", got, ok)
	}
	t.Setenv("BASHOPTS", "checkwinsize:cmdhist")
	if got, ok := LedgerDirs("cd sub && bd ready", "/cwd"); !ok || strings.Join(got, " ") != "/cwd /cwd/sub" {
		t.Errorf("BASHOPTS without cdable_vars: LedgerDirs = %q, %v", got, ok)
	}
}

// TestRunKillsTheGroupAtTheDeadline: when the context ends, run kills the
// command and every process it started, and returns within the pipe grace.
func TestRunKillsTheGroupAtTheDeadline(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := run(ctx, t.TempDir(), "/bin/sh", "-c", `sleep 30 & echo $! > "$0.tmp" && mv "$0.tmp" "$0"; wait`, pidFile)
		done <- err
	}()
	// The deadline is the cancel, made once the child exists, so a slow
	// start on a loaded machine cannot fail the test.
	var pid int
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if _, err := fmt.Sscan(string(raw), &pid); err != nil || pid <= 0 {
				t.Fatalf("pid file %q", raw)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("the command never started its child")
		}
	}
	start := time.Now()
	cancel()
	if err := <-done; err == nil {
		t.Fatal("run past its deadline returned no error")
	}
	if d := time.Since(start); d > pipeGrace+5*time.Second {
		t.Fatalf("run took %v after its context ended", d)
	}
	// The orphan is reaped by init once killed; allow it a moment.
	for end := time.Now().Add(5 * time.Second); ; {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(end) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the command's child %d outlived the deadline", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
