package land

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/protocol"
)

const (
	noReceipt = "no passing receipt"
	partial   = "only part of the work is staged"
	ownCommit = "Run the commit as its own command"
	noReview  = "no converged gstack /review"
)

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

// gatedRepo is newRepo with a committed gate, whose check always passes, and
// one file changed since.
func gatedRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	write(t, dir, gate.ConfigFile, `{"gate":{"command":"true"}}`)
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "sub/b.txt", "one\n")
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "gate")
	write(t, dir, "a.txt", "two\n")
	return dir
}

// prove records a receipt for the work tree, as doneness check does.
func prove(t *testing.T, dir string) string {
	t.Helper()
	res, err := gate.Run(context.Background(), gate.Options{Root: dir})
	if err != nil || !res.Outcome.Passed() || res.Warning != "" {
		t.Fatalf("check: %+v, %v", res, err)
	}
	return res.Tree
}

func TestCommitNeedsAReceipt(t *testing.T) {
	dir := gatedRepo(t)
	gitRun(t, dir, "add", "-A")
	wantRefused(t, dir, "git commit -m x", noReceipt)
	wantRefused(t, dir, "git commit -m x", "doneness check")
	wantRefused(t, t.TempDir(), "git -C "+dir+" commit -m x", noReceipt)
	wantRefused(t, filepath.Join(dir, "sub"), "git commit -m x", noReceipt)
	wantAllowed(t, dir, "git commit --dry-run")

	prove(t, dir)
	for _, c := range []string{
		"git commit -m x",
		"git commit --amend --no-edit",
		"git commit -F /tmp/msg.txt 2>&1 | tail -3",
		"git commit -m \"$(cat <<'EOF'\nfix: a -> b\nEOF\n)\" && git push -u origin HEAD",
		"cd " + dir + " && git commit -m x",
		"git checkout -b new && git commit -m x",
	} {
		wantAllowed(t, dir, c)
	}

	// The receipt is for another tree now.
	write(t, dir, "a.txt", "three\n")
	gitRun(t, dir, "add", "-A")
	wantRefused(t, dir, "git commit -m x", noReceipt)
}

// The line may stage the work itself: the hook sees the index as it was.
func TestCommitStagedOnTheSameLine(t *testing.T) {
	dir := gatedRepo(t)
	write(t, dir, "new.txt", "new\n")
	all := []string{
		"git add -A && git commit -m x",
		"git add . && git commit -m x",
		"git status --short; git add a.txt new.txt && git commit -m x",
		"git add new.txt && git commit -am x",
		"(cd sub && git add ../new.txt ../a.txt) && git commit -m x",
	}
	for _, c := range all {
		wantRefused(t, dir, c, noReceipt)
	}
	prove(t, dir)
	for _, c := range all {
		wantAllowed(t, dir, c)
	}
	for _, c := range []string{
		"git commit -m x",
		"git add a.txt && git commit -m x",
		"git commit -am x",
		"cd sub && git add . && git commit -m x",
	} {
		wantRefused(t, dir, c, partial)
	}
	other := newRepo(t)
	write(t, other, "other.txt", "one\n")
	wantAllowed(t, dir, "git -C "+other+" add -A && git add -A && git commit -m x")
	// The hook reads the real index and leaves it alone.
	if out, err := exec.Command("git", "-C", dir, "diff", "--cached", "--name-only").Output(); err != nil || len(out) > 0 {
		t.Errorf("the hook staged %q, %v", out, err)
	}
}

func TestCommitOfPartOfTheWork(t *testing.T) {
	dir := gatedRepo(t)
	prove(t, dir)
	gitRun(t, dir, "add", "-A")
	for _, c := range []string{
		"git commit -m x a.txt",
		"git commit -m x -- a.txt",
		"git commit --only a.txt -m x",
		"git commit -p -m x",
		"git commit --pathspec-from-file=list -m x",
		"echo a.txt | xargs git commit -m x",
	} {
		wantRefused(t, dir, c, "names files or parts of them")
	}

	// A tree that was tested may be committed after more edits.
	write(t, dir, "a.txt", "three\n")
	wantAllowed(t, dir, "git commit -m x")
	wantRefused(t, dir, "git commit -am x", noReceipt)
}

// What an earlier command on the line does to the files or the index is not
// known when the hook runs.
func TestCommitAfterAChangeOnTheSameLine(t *testing.T) {
	dir := gatedRepo(t)
	prove(t, dir)
	gitRun(t, dir, "add", "-A")
	for _, c := range []string{
		"make fix && git commit -am x",
		"doneness check && git commit -m x",
		"echo x > a.txt && git commit -am x",
		"cat > a.txt <<'EOF'\nx\nEOF\ngit commit -am x",
		"git reset a.txt && git commit -m x",
		"git checkout main && git commit -m x",
		"git add *.txt && git commit -m x",
		`git add "$F" && git commit -m x`,
		"git add -p && git commit -m x",
		"ls | xargs git add; git commit -m x",
		`git commit -m "$(./message.sh)"`,
		// An apostrophe in a here-document or a comment opens no quote.
		"cat > a.txt <<'EOF'\nIt doesn't\nEOF\ngit commit -am 'x'",
		"cat > a.txt <<EOF\nIt's\nEOF\ngit commit -am \"$(cat <<'EOF'\nx\nEOF\n)\"",
		"# don't\necho x >> a.txt\ngit commit -am 'x'",
		"echo x > a.txt && git \\\n commit -am x",
		"> a.txt; git commit -am x",
		"(echo x) > a.txt && git commit -am x",
		"{ echo x; } > a.txt && git commit -am x",
		`echo x > "$F" && git commit -am x`,
		// A path that ends in a tool's name is not the tool.
		"gofmt -w internal/git && git commit -am x",
		"rm -f vendor/git -v && git commit -am x",
		"brew bundle dump --force && git commit -am x",
		"git checkout -b new main && git commit -m x",
		"gh pr checkout 5 && git commit -m x",
		// Settings that change what git stages.
		"git -c core.autocrlf=input commit -am x",
		"git -c core.autocrlf=input add a.txt && git commit -m x",
		"git config core.autocrlf input && git commit -am x",
		"git config -f .gitmodules submodule.lib.branch main && git commit -am x",
		"MSG=x make fix && git commit -am x",
	} {
		wantRefused(t, dir, c, ownCommit)
	}
	for _, c := range []string{
		"git diff --stat && git commit -m x",
		"git diff --quiet 2>/dev/null; git commit -m x",
		"git commit -m x; make fix",
		"git commit -m x > log.txt",
		"git commit -F - <<'EOF'\ndon't: a -> b, then git add and git commit\nEOF",
		"echo 'a > b' >&2; git status 2>&1 >/dev/null && git commit -m x",
		"git config user.name x && git -c user.email=x@example.com commit -m x",
		"git config --get core.autocrlf; git commit -m x",
		"git --version && git commit -m x",
		`MSG='fix: x'; git commit -m "$MSG"`,
		"[[ -f a.txt ]] && git commit -m x",
		"if [ -f a.txt ]; then\n  git commit -m x\nfi",
		"if [ -f b.txt ]; then\n  echo b\nelse\n  git commit -m x\nfi",
		"while true; do\n  git commit -m x\ndone",
	} {
		wantAllowed(t, dir, c)
	}
	wantRefused(t, dir, "cd $DIR && git commit -m x", "which repository")
	wantRefused(t, dir, "GIT_INDEX_FILE=/tmp/i git commit -m x", "which repository")
	wantRefused(t, dir, "git worktree add ../wt && cd ../wt && git commit -m x", "does not exist yet")
}

func TestUnreadableReceipt(t *testing.T) {
	dir := gatedRepo(t)
	tree := prove(t, dir)
	gitRun(t, dir, "add", "-A")
	wantAllowed(t, dir, "git commit -m x")
	note := func(text string) {
		gitRun(t, dir, "notes", "--ref="+gate.NotesRef, "add", "-f", "-m", text, tree)
	}
	note("not a receipt")
	wantRefused(t, dir, "git commit -m x", "cannot be read")
	note(`{"command":"true"}`)
	wantRefused(t, dir, "git commit -m x", "cannot be read")

	// A receipt copied from another tree.
	write(t, dir, "a.txt", "three\n")
	other := prove(t, dir)
	gitRun(t, dir, "notes", "--ref="+gate.NotesRef, "copy", "-f", other, tree)
	wantRefused(t, dir, "git commit -m x", "cannot be read")

	// One made under another check.
	write(t, dir, gate.ConfigFile, `{"gate":{"command":"true "}}`)
	gitRun(t, dir, "add", "-A")
	tree = prove(t, dir)
	out, err := exec.Command("git", "-C", dir, "notes", "--ref="+gate.NotesRef, "show", tree).Output()
	if err != nil {
		t.Fatal(err)
	}
	note(strings.Replace(string(out), `"true "`, `"false"`, 1))
	wantRefused(t, dir, "git commit -m x", noReceipt)
}

// A config that git ignores is on disk, but not in the tree to commit.
func TestCommitWithoutTheConfig(t *testing.T) {
	dir := gatedRepo(t)
	gitRun(t, dir, "rm", "-q", "--cached", gate.ConfigFile)
	write(t, dir, ".git/info/exclude", gate.ConfigFile+"\n")
	gitRun(t, dir, "add", "-A")
	prove(t, dir)
	wantRefused(t, dir, "git commit -m x", "has no valid .doneness.json")
}

func TestNoConfigNeedsNoReceipt(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "one\n")
	for _, c := range []string{"git commit -am x", "make fix && git add -A && git commit -m x", "git commit -m x a.txt"} {
		wantAllowed(t, dir, c)
	}
	wantAllowed(t, t.TempDir(), "git init && git add -A && git commit -m x")
}

// stubReviews installs a gstack whose gstack-review-read runs script.
func stubReviews(t *testing.T, script string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	write(t, home, reviewReader, "#!/bin/sh\n"+script)
}

// reviewLog is a script that prints a review log with rows, as gstack does.
func reviewLog(rows ...string) string {
	return "cat <<'EOF'\n" + strings.Join(append(rows, "---CONFIG---", "false", "---HEAD---", "abc"), "\n") + "\nEOF\n"
}

func row(tree string, edits ...string) string {
	r := fmt.Sprintf(`{"skill":"review","status":"issues_open","completed":true,"converged":true,`+
		`"review_binding":{"state":"verified","start_wtree":"%s","end_wtree":"%s"}}`, tree, tree)
	return strings.NewReplacer(edits...).Replace(r)
}

func TestReviewBeforeCommit(t *testing.T) {
	const commit = "git add -A && git commit -m x"
	dir := gatedRepo(t)
	key := func(value string) string { // and returns the tree
		write(t, dir, protocol.File, "- **Landing path:** direct, with `/ship-it`.\n- **Close contract:** x\n"+value)
		return prove(t, dir)
	}
	stubReviews(t, "echo called >&2; exit 1\n")
	key("")
	wantAllowed(t, dir, commit)
	key("- **Review before commit:** none.\n")
	wantAllowed(t, dir, commit)

	tree := key("- **Review before commit:** gstack\n")
	wantRefused(t, dir, commit, "cannot read gstack's review log")
	other := strings.Repeat("0", len(tree))
	for name, log := range map[string]string{
		"no log":             "NO_REVIEWS",
		"another tree":       row(other),
		"not converged":      row(tree, `"converged":true`, `"converged":false`, "verified", "incomplete"),
		"not completed":      row(tree, `"completed":true`, `"completed":false`),
		"another skill":      row(tree, `"skill":"review"`, `"skill":"adversarial-review"`),
		"no start":           row(tree, "verified", "uncaptured"),
		"another start":      row(tree, `"start_wtree":"`+tree, `"start_wtree":"`+other),
		"a later one is not": row(tree) + "\n" + row(tree, `"converged":true`, `"converged":false`),
		"a later one is bad": row(tree) + "\n" + row(tree, `"completed":true`, `"completed":"true"`),
		"a later one is cut": row(tree) + "\n{",
	} {
		t.Run(name, func(t *testing.T) {
			stubReviews(t, reviewLog(log))
			wantRefused(t, dir, commit, noReview)
		})
	}
	for name, script := range map[string]string{
		"output cut short": "echo '" + row(tree) + "'\n",
		"failed":           reviewLog(row(tree)) + "exit 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			stubReviews(t, script)
			wantRefused(t, dir, commit, "cannot read gstack's review log")
		})
	}
	// A bad row does not hide a good one after it, and another skill's is not read.
	stubReviews(t, reviewLog("{", `{"skill":"review","completed":"true"}`, row(other), row(tree), row(other),
		`{"skill":"qa","completed":"true"}`))
	wantAllowed(t, dir, commit)
	write(t, dir, "a.txt", "three\n")
	wantRefused(t, dir, commit, noReceipt) // a review does not stand in for one
	prove(t, dir)
	wantRefused(t, dir, commit, noReview)

	t.Run("without a gate", func(t *testing.T) {
		dir := newRepo(t)
		write(t, dir, protocol.File, "- **Review before commit:** gstack\n")
		tree, err := gate.TreeHash(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		stubReviews(t, reviewLog("NO_REVIEWS"))
		wantRefused(t, dir, commit, noReview)
		wantRefused(t, dir, "git commit --allow-empty -m x", partial)
		stubReviews(t, reviewLog(row(tree)))
		wantAllowed(t, dir, commit)
		for _, value := range []string{"always", "", "<gstack or none>"} {
			write(t, dir, protocol.File, "- **Review before commit:** "+value+"\n")
			wantRefused(t, dir, commit, "**"+protocol.ReviewBeforeCommit+":**")
		}
		// A line that is not read as the setting does not switch it off.
		for _, line := range []string{
			"- **Review Before Commit:** gstack",
			"- **Review before commit**: gstack",
			"- **Gate:** x\n  - **Review before commit:** gstack",
			"- **Review before commit:** none\n- **Review before commit:** gstack",
		} {
			write(t, dir, protocol.File, line+"\n")
			wantRefused(t, dir, commit, protocol.ReviewBeforeCommit)
		}
		// Nor does a file whose lines cannot all be read.
		write(t, dir, protocol.File, "```sh\nmake check\n\n- **Review before commit:** gstack\n")
		wantRefused(t, dir, commit, "never closed")
		write(t, dir, protocol.File, "\xff\xfe-\x00")
		wantRefused(t, dir, commit, "UTF-16")
	})
}

// The review log's reader may leave a process behind that holds its output open.
func TestReviewReaderIsBounded(t *testing.T) {
	stubReviews(t, "sleep 30 &\nsleep 30\n")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	h := &hook{ctx: ctx}
	if _, err := h.reviewed(t.TempDir(), "x"); err == nil {
		t.Error("a reader that ran out of time was believed")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("it held the hook for %v", d)
	}
}
