package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The weekly digest a person reads (docs/merge-review.md).
func TestWeeklyDigest(t *testing.T) {
	isolateGit(t)
	script, err := filepath.Abs("scripts/weekly-digest.sh")
	if err != nil {
		t.Fatal(err)
	}
	upstream := t.TempDir()
	gitOut(t, upstream, "init", "-q", "-b", "main")
	clone := filepath.Join(t.TempDir(), "clone")

	at := func(when string) {
		t.Setenv("GIT_COMMITTER_DATE", when)
		t.Setenv("GIT_AUTHOR_DATE", when)
	}
	commit := func(file, subject string) {
		if err := os.WriteFile(filepath.Join(upstream, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOut(t, upstream, "add", "-A")
		gitOut(t, upstream, "commit", "-q", "-m", subject)
	}
	// merge lands one PR as GitHub does and returns the merge commit's ID.
	merge := func(pr int, title, when string) string {
		branch := "pr" + strconv.Itoa(pr)
		at(when)
		gitOut(t, upstream, "switch", "-q", "-c", branch)
		commit(branch, "work on "+branch)
		gitOut(t, upstream, "switch", "-q", "main")
		gitOut(t, upstream, "merge", "-q", "--no-ff", "-m",
			fmt.Sprintf("Merge pull request #%d from o/%s", pr, branch), "-m", title, branch)
		return gitOut(t, upstream, "rev-parse", "HEAD")
	}

	at("2026-12-01T00:00:00Z")
	commit("base", "base")
	merge(1, "the week before", "2026-12-20T23:59:59Z")
	gitOut(t, ".", "clone", "-q", upstream, clone)
	// None of the reader's own settings may change what is digested: a narrow
	// fetch refspec, a tag that shadows origin/main, or a "-diff" attribute.
	gitOut(t, clone, "config", "remote.origin.fetch", "+refs/heads/other:refs/remotes/origin/other")
	gitOut(t, clone, "tag", "origin/main")
	if err := os.WriteFile(filepath.Join(clone, ".git", "info", "attributes"), []byte("* -diff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LC_ALL", "en_US.UTF-8")

	// Everything below reaches the clone only if the script fetches.
	type pr struct {
		sha    string
		number int
	}
	var week []pr
	week = append(week, pr{merge(2, "first second of the week", "2026-12-21T00:00:00Z"), 2})
	// An escape and a right-to-left override.
	for n := 3; n <= 11; n++ {
		week = append(week, pr{merge(n, fmt.Sprintf("change %d \x1b[31mred \u202e", n), "2026-12-23T12:00:00Z"), n})
	}
	at("2026-12-24T12:00:00Z")
	if err := os.Remove(filepath.Join(upstream, "base")); err != nil {
		t.Fatal(err)
	}
	commit("squashed", "squashed change (#12)")
	week = append(week, pr{gitOut(t, upstream, "rev-parse", "HEAD"), 12})
	commit("direct", "pushed straight to main")
	merge(13, "first second of the next week", "2026-12-28T00:00:00Z")
	for n := 14; n <= 23; n++ {
		merge(n, "one of exactly ten", "2026-12-09T12:00:00Z")
	}

	run := func(args ...string) (string, error) {
		cmd := exec.Command("sh", append([]string{script}, args...)...)
		cmd.Dir = clone
		// Friday 2027-01-01T12:00:00Z.
		cmd.Env = append(cmd.Environ(), "DIGEST_NOW="+strconv.FormatInt(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC).Unix(), 10))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run()
	if err != nil {
		t.Fatalf("digest: %v\n%s", err, out)
	}
	list, picked, found := strings.Cut(out, "Deep review by a person")
	if !found {
		t.Fatalf("no review picks:\n%s", out)
	}
	for _, want := range []string{
		"2026-12-21 to 2026-12-27 (UTC): 12 merges, 11 of them pull requests",
		"#2  +1 -0  first second of the week",
		"#3  +1 -0  change 3 ?[31mred ???",
		"#12  +1 -1  squashed change (#12)",
		"pushed straight to main",
	} {
		if !strings.Contains(list, want) {
			t.Errorf("the list lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"the week before", "next week", "\x1b"} {
		if strings.Contains(out, bad) {
			t.Errorf("the digest holds %q:\n%s", bad, out)
		}
	}

	// 11 pull requests, 1 in 10 rounded up: the two lowest merge commit IDs.
	slices.SortFunc(week, func(a, b pr) int { return strings.Compare(a.sha, b.sha) })
	var got []string
	for _, line := range strings.Split(picked, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 && strings.HasPrefix(fields[0], "#") {
			got = append(got, fields[0])
		}
	}
	want := []string{fmt.Sprintf("#%d", week[0].number), fmt.Sprintf("#%d", week[1].number)}
	if !slices.Equal(got, want) {
		t.Errorf("picked %q, want %q:\n%s", got, want, out)
	}

	// The running week is listed, but not picked from: a later merge could
	// change the picks.
	out, err = run("0")
	if err != nil || !strings.Contains(out, "first second of the next week") ||
		!strings.Contains(out, "No picks: the week has not ended.") {
		t.Errorf("digest 0: %v\n%s", err, out)
	}

	out, err = run("9")
	if err != nil || !strings.Contains(out, "0 merges, 0 of them pull requests") ||
		!strings.HasSuffix(out, "(1 in 10, rounded up):\n  No pull requests to pick from.\n") {
		t.Errorf("an empty week: %v\n%s", err, out)
	}

	out, err = run("3")
	_, picked, _ = strings.Cut(out, "Deep review by a person")
	if err != nil || !strings.Contains(out, "10 of them pull requests") || strings.Count(picked, "\n  #") != 1 {
		t.Errorf("ten pull requests get one pick: %v\n%s", err, out)
	}

	// A shallow clone lacks merges, so its list would be short without saying so.
	full := clone
	clone = filepath.Join(t.TempDir(), "shallow")
	gitOut(t, ".", "clone", "-q", "--depth", "1", "file://"+upstream, clone)
	if out, err := run(); err == nil || !strings.Contains(out, "shallow") || strings.Contains(out, "merges,") {
		t.Errorf("a shallow clone: err = %v, want a refusal and no list:\n%s", err, out)
	}
	clone = full

	for _, bad := range [][]string{{"x"}, {"-1"}, {"08"}, {"1", "2"}} {
		if out, err := run(bad...); err == nil || !strings.Contains(out, "usage:") {
			t.Errorf("digest %q: err = %v, want a usage error:\n%s", bad, err, out)
		}
	}

	// A change git cannot read is not listed as an empty one.
	blob := gitOut(t, clone, "rev-parse", "refs/remotes/origin/main:squashed")
	if err := os.Remove(filepath.Join(clone, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || strings.Contains(out, "merges,") {
		t.Errorf("with a missing object: err = %v, want a failure and no list:\n%s", err, out)
	}

	// Outside a repository the failure is git's, not advice about a shallow one.
	full, clone = clone, t.TempDir()
	if out, err := run(); err == nil || strings.Contains(out, "shallow") {
		t.Errorf("outside a repository: err = %v:\n%s", err, out)
	}
	clone = full

	// A list that could be out of date is not printed as the week's.
	gitOut(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if out, err := run(); err == nil || strings.Contains(out, "merges") {
		t.Errorf("with no origin to fetch: err = %v, want a failure and no list:\n%s", err, out)
	}
}
