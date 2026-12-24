package leak

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// These tests hold the scans' shortcuts to what a scan without them reports:
// each would fail if the faster path missed something.

// gitPath is the git on PATH, for a stub to run.
func gitPath(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// countGit puts a git on PATH that logs each call, and returns a function
// that counts the calls so far.
func countGit(t *testing.T) func() int {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	stub := fmt.Sprintf("#!/bin/sh\necho call >>'%s'\nexec '%s' \"$@\"\n", log, gitPath(t))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		b, err := os.ReadFile(log)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return bytes.Count(b, []byte("\n"))
	}
}

// TestCommitsInOneStream: many commits cost no more git processes than one,
// and each finding still names its own commit: a leak later reverted, one in
// the last commit, and one in a commit between clean and empty ones.
func TestCommitsInOneStream(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	base := gitIn(t, root, "rev-parse", "HEAD")
	commit := func(file, body, msg string) string {
		write(t, filepath.Join(root, file), body)
		gitIn(t, root, "add", "-A")
		gitIn(t, root, "commit", "-q", "-m", msg)
		return gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	}
	commit("a.txt", "fine\n", "clean")
	leaked := commit("a.txt", "fine\nfor acme\n", "leak")
	gitIn(t, root, "revert", "--no-edit", "HEAD")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "empty")
	message := commit("b.txt", "fine\n", "see proj-1")
	commit("c.txt", "fine\n", "clean again")
	last := commit("d.txt", "one\ntwo\nproj-2\n", "last")

	calls := countGit(t)
	got, err := Commits(context.Background(), root, []string{"--topo-order", base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		last+" d.txt:3: matches denylist line 4",
		message+" (commit message):1: matches denylist line 4",
		leaked+" a.txt:2: matches denylist line 3")
	if n := calls(); n != 3 {
		t.Errorf("%d git processes for 7 commits, want 3 (rev-list, cat-file, log)", n)
	}
	// No commit selected is no finding: git log must not fall back to HEAD.
	if got, err := Commits(context.Background(), root, []string{"HEAD..HEAD"}, denylist(t, "last\n")); err != nil || len(got) != 0 {
		t.Errorf("empty range: %v, %v; want nothing", strs(got), err)
	}
}

// TestCommitsStreamKeepsWhatWorked: settings and rev-list options a scan of
// one commit at a time took still scan every commit, each once.
func TestCommitsStreamKeepsWhatWorked(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	write(t, filepath.Join(root, "a.txt"), "acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "a")
	leaked := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "b")
	gitIn(t, root, "reset", "-q", "--hard", "HEAD^") // the reflog names a's commit twice
	want := leaked + " a.txt:1: matches denylist line 3"
	for _, revs := range [][]string{
		{"-g", "HEAD"}, {"--parents", "HEAD"}, {"--abbrev-commit", "HEAD"}, {"--abbrev-commit", "HEAD", "--", "a.txt"},
		{"--end-of-options", "HEAD"}, {"HEAD", "a.txt"},
	} {
		got, err := Commits(context.Background(), root, revs, d)
		if err != nil {
			t.Errorf("%v: %v", revs, err)
			continue
		}
		equal(t, got, want)
	}
	// An encoding that is not a superset of ASCII would garble the marks.
	gitIn(t, root, "config", "i18n.logOutputEncoding", "UTF-16")
	got, err := Commits(context.Background(), root, []string{"HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, want)
}

// TestCommitsStreamMarksInText: file text, a path or a message that reads
// like the marks between commits and files does not move a finding to
// another commit or file, or hide one.
func TestCommitsStreamMarksInText(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	base := gitIn(t, root, "rev-parse", "HEAD")
	mark := commitMark + base
	write(t, filepath.Join(root, "marks.txt"), mark+"\ndiff --git a/x b/x\ndeleted file mode 100644\n@@ -0,0 +1 @@\nacme\n")
	write(t, filepath.Join(root, "p\n"+mark), "proj-1\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "marks\n\n"+mark+"\n"+base+" commit 5\nacme")
	first := gitIn(t, root, "rev-parse", "--short=12", "HEAD")
	write(t, filepath.Join(root, "z.txt"), "acme\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "after")
	second := gitIn(t, root, "rev-parse", "--short=12", "HEAD")

	got, err := Commits(context.Background(), root, []string{"--topo-order", base + "..HEAD"}, d)
	if err != nil {
		t.Fatal(err)
	}
	quoted := `"p\n` + mark + `"`
	equal(t, got,
		second+" z.txt:1: matches denylist line 3",
		first+" (commit message):5: matches denylist line 3",
		first+" marks.txt:5: matches denylist line 3",
		first+` "a/`+quoted[1:]+` "b/`+quoted[1:]+":1: matches denylist line 4")
}

// TestCommitsStreamFailsClosed: git failing part way, and output that is not
// the commits asked for, are errors, never a clean scan of what was read.
func TestCommitsStreamFailsClosed(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	write(t, filepath.Join(root, "a.txt"), "one\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "a")
	blob := gitIn(t, root, "rev-parse", "HEAD:a.txt")
	write(t, filepath.Join(root, "b.txt"), "two\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "b")
	if err := os.Remove(filepath.Join(root, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	if got, err := Commits(context.Background(), root, []string{"HEAD"}, d); err == nil {
		t.Errorf("a missing blob passed: %v", strs(got))
	}

	// A git that says it succeeded but gives fewer commits than asked for.
	path, git := os.Getenv("PATH"), gitPath(t)
	for _, silent := range []string{"cat-file --batch", "log --no-walk"} {
		bin := t.TempDir()
		stub := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *'%s'*) exit 0 ;; esac\nexec '%s' \"$@\"\n", silent, git)
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
		if got, err := Commits(context.Background(), root, []string{"HEAD^!"}, d); err == nil || !strings.Contains(err.Error(), "0 of 1 commits") {
			t.Errorf("git %s giving nothing: %v, %v; want an error", silent, strs(got), err)
		}
	}
	t.Setenv("PATH", path)

	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for name, in := range map[string]string{
		"another commit":     commitMark + b + "\n",
		"out of order":       commitMark + b + "\n" + commitMark + a + "\n",
		"one too many":       commitMark + a + "\n" + commitMark + b + "\n" + commitMark + a + "\n",
		"diff before a mark": "diff --git a/x b/x\n",
	} {
		if _, err := scanAdded(strings.NewReader(in), []string{a, b}, d, make([][]Finding, 2)); err == nil {
			t.Errorf("diffs, %s: want an error", name)
		}
	}
	if n, err := scanAdded(strings.NewReader(commitMark+a+"\n"), []string{a, b}, d, make([][]Finding, 2)); n != 1 || err != nil {
		t.Errorf("diffs cut short: read %d, %v; want 1, so the caller sees one missing", n, err)
	}
	for name, in := range map[string]string{
		"missing":      a + " missing\n",
		"not a commit": a + " blob 1\nx\n",
		"another":      b + " commit 1\nx\n",
		"negative":     a + " commit -1\n",
		"cut short":    a + " commit 9\nx\n",
		"one too many": a + " commit 1\nx\n" + b + " commit 1\nx\n",
	} {
		if err := eachCommitObject(strings.NewReader(in), []string{a}, func(int, string) {}); err == nil {
			t.Errorf("objects, %s: want an error", name)
		}
	}
}

// TestRunStream: a failing command is an error though its output was read,
// the reader's own error stops the command, and so does the context.
func TestRunStream(t *testing.T) {
	drain := func(r io.Reader) error { _, err := io.Copy(io.Discard, r); return err }
	ctx := context.Background()
	err := runStream(ctx, "", nil, drain, "sh", "-c", "echo out; echo why >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "why") {
		t.Errorf("failing command: %v, want its stderr", err)
	}
	stop := errors.New("stop")
	start := time.Now()
	if err := runStream(ctx, "", nil, func(io.Reader) error { return stop }, "sh", "-c", "sleep 30"); !errors.Is(err, stop) {
		t.Errorf("reader's error: got %v", err)
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := runStream(short, "", nil, drain, "sh", "-c", "echo out; sleep 30"); err == nil {
		t.Error("deadline: want an error")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("a stopped command was waited for: %v", d)
	}
	// A command stopped part way is reported as stopped, with the reader's
	// view of the cut output left out; a reader's error carries stderr.
	cut := errors.New("cut short")
	half := func(r io.Reader) error { _, _ = io.Copy(io.Discard, r); return cut }
	stopped, cancel2 := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel2()
	if err := runStream(stopped, "", nil, half, "sh", "-c", "sleep 30"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("stopped part way: got %v, want the deadline", err)
	}
	if err := runStream(ctx, "", nil, half, "sh", "-c", "echo why >&2; exit 3"); !errors.Is(err, cut) || !strings.Contains(err.Error(), "why") {
		t.Errorf("reader's error: got %v, want it with stderr", err)
	}
	// A reader slower than pipeGrace still gets all of the output.
	var got []byte
	slow := func(r io.Reader) (err error) {
		time.Sleep(pipeGrace + 500*time.Millisecond)
		got, err = io.ReadAll(r)
		return err
	}
	if err := runStream(ctx, "", nil, slow, "sh", "-c", "echo out"); err != nil || string(got) != "out\n" {
		t.Errorf("slow reader: %q, %v", got, err)
	}
}

// TestRunStreamEscapedChild: the context ends a read even when a child that
// left the process group, which the group's kill misses, holds stdout open.
func TestRunStreamEscapedChild(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("needs perl to leave the process group")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	drain := func(r io.Reader) error { _, err := io.Copy(io.Discard, r); return err }
	err := runStream(ctx, "", nil, drain, "perl", "-e", "if (!fork) { setpgrp(0, 0); sleep 15 }")
	if err == nil { // which error depends on whether perl itself had ended
		t.Error("deadline: want an error")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the read outlived its context: %v", d)
	}
}

// TestFilesBinaryPrefix: a binary file is read no further than the check
// needs, and a file the check calls text is read whole, a NUL just past the
// prefix or a leak far past it included.
func TestFilesBinaryPrefix(t *testing.T) {
	root := newRepo(t)
	d := denylist(t, testList)
	pad := strings.Repeat("x", binarySniff-1)
	long := strings.Repeat("fine\n", binarySniff)
	write(t, filepath.Join(root, "bin-last.dat"), pad+"\x00\nacme\n"+long)
	write(t, filepath.Join(root, "exact.txt"), strings.Repeat("x", binarySniff-5)+"\nacme")
	write(t, filepath.Join(root, "long.txt"), long+"acme\n")
	write(t, filepath.Join(root, "nul-after.dat"), pad+"\n\x00\nacme\n")
	write(t, filepath.Join(root, "split.txt"), strings.Repeat("x", binarySniff-2)+"acme\n")
	gitIn(t, root, "add", "-A")

	got, err := Files(context.Background(), root, d)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"exact.txt:2: matches denylist line 3",
		fmt.Sprintf("long.txt:%d: matches denylist line 3", binarySniff+1),
		"nul-after.dat:3: matches denylist line 3",
		"split.txt:1: matches denylist line 3")

	for name, want := range map[string]int{"bin-last.dat": binarySniff, "long.txt": len(long) + 5, "README.md": 6} {
		if b, err := readRegular(filepath.Join(root, name)); err != nil || len(b) != want {
			t.Errorf("readRegular(%s) = %d bytes, %v; want %d", name, len(b), err, want)
		}
	}
}

// TestBeadsUnchangedVersions: a version whose issue a newer one repeats is
// not scanned twice, but nothing else is passed over: a leak only in an old
// version among unchanged ones is found, at the newest version that holds
// it, and so is a committer of an unchanged version. A version without its
// issue is refused wherever it stands.
func TestBeadsUnchangedVersions(t *testing.T) {
	d := denylist(t, testList)
	const export = `{"_type":"issue","id":"dn-1","title":"now"}` + "\n"
	version := func(commit, committer, issue string) string {
		return fmt.Sprintf(`{"CommitHash":%q,"Committer":%q,"Issue":%s}`, strings.Repeat(commit, 16), committer, issue)
	}
	clean, leaked := `{"id":"dn-1","title":"now"}`, `{"id":"dn-1","title":"for acme"}`
	scan := func(versions ...string) ([]Finding, error) {
		return Beads(context.Background(), "", d, fakeBd(export, map[string]string{"dn-1": "[" + strings.Join(versions, ",") + "]"}))
	}
	got, err := scan(
		version("7", "x", clean), version("6", "x", clean),
		version("5", "x", leaked), version("4", "x", leaked),
		version("3", "x", clean), version("2", "proj-1 bot", clean),
		version("1", "x", `{"id":"dn-1","title":"now","notes":"proj-2"}`))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got,
		"dn-1 @555555555555 title:1: matches denylist line 3",
		"dn-1 @222222222222 committer:1: matches denylist line 4",
		"dn-1 @111111111111 notes:1: matches denylist line 4")

	for name, bad := range map[string]string{
		"null":    version("1", "x", "null"),
		"text":    version("1", "x", `"now"`),
		"missing": `{"CommitHash":"1111","Committer":"x"}`,
	} {
		if got, err := scan(version("3", "x", leaked), version("2", "x", clean), bad); err == nil || len(got) != 1 {
			t.Errorf("%s issue in the last version: %v, %v; want an error and the leak before it", name, strs(got), err)
		}
	}
}

// TestAutoPushReadsAtOnce: the two settings are read at once, only where
// there is a ledger, and neither read is running when AutoPush returns.
func TestAutoPushReadsAtOnce(t *testing.T) {
	for _, ledger := range []bool{true, false} {
		var begun, ended atomic.Int32
		both := make(chan struct{})
		bd := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if args[0] == "where" {
				if !ledger {
					return []byte(`{"error":"no_beads_directory"}`), errors.New("exit status 1")
				}
				return []byte(`{}`), nil
			}
			defer ended.Add(1)
			if begun.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-time.After(10 * time.Second):
				return nil, errors.New("the two reads did not overlap")
			}
			return []byte(`{"value":"false"}`), nil
		}
		got, off, err := AutoPush(context.Background(), "/", bd)
		if err != nil || got != ledger || off != ledger {
			t.Errorf("ledger %v: got ledger %v off %v err %v", ledger, got, off, err)
		}
		want := int32(0)
		if ledger {
			want = 2
		}
		if b, e := begun.Load(), ended.Load(); b != want || e != want {
			t.Errorf("ledger %v: %d config reads begun, %d ended; want %d", ledger, b, e, want)
		}
	}
}
