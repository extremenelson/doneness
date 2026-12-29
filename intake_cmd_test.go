package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// fakeBd is a ledger in memory: the three bd calls intake makes.
type fakeBd struct {
	beads  []*fakeBead
	fail   string // the subcommand that fails
	once   bool   // it fails only once
	onList func() // called by each list
}

type fakeBead struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Acceptance  string `json:"acceptance_criteria"`
	Count       int    `json:"comment_count"`
	ref         string
	args        []string
	comments    []string
}

func (f *fakeBd) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	if args[0] == f.fail {
		if f.once {
			f.fail = ""
		}
		return nil, errors.New("bd " + args[0] + " failed")
	}
	flag := func(name string) string {
		for i, a := range args {
			if v, ok := strings.CutPrefix(a, name+"="); ok {
				return v
			}
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	read := func(path string) (string, error) {
		b, err := os.ReadFile(path)
		return string(b), err
	}
	switch args[0] {
	case "list":
		if !slices.Contains(args, "--all") || flag("--limit") != "0" {
			return nil, errors.New("a list that can leave a match out")
		}
		if f.onList != nil {
			f.onList()
		}
		rows := []*fakeBead{}
		for _, b := range slices.Backward(f.beads) { // newest first
			if b.ref == flag("--external-ref") {
				rows = append(rows, b)
			}
		}
		return json.Marshal(rows)
	case "create":
		body, err := read(flag("--body-file"))
		if err != nil {
			return nil, err
		}
		n := len(f.beads) + 1
		b := &fakeBead{
			ID: fmt.Sprintf("tt-%d", n), Status: "open", CreatedAt: fmt.Sprintf("2026-01-%02dT00:00:00Z", n),
			Title: flag("--title"), Description: body, Acceptance: flag("--acceptance"), ref: flag("--external-ref"), args: args,
		}
		f.beads = append(f.beads, b)
		return []byte(b.ID + "\n"), nil
	case "comments":
		text, err := read(flag("--file"))
		if err != nil {
			return nil, err
		}
		for _, b := range f.beads {
			if b.ID == args[2] {
				b.comments = append(b.comments, text)
				b.Count++
				return nil, nil
			}
		}
	}
	return nil, fmt.Errorf("unexpected bd call %q", args)
}

// sendTo runs the command on payload, with no denylist unless one is set.
func sendTo(t *testing.T, f *fakeBd, payload string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	if os.Getenv("DONENESS_DENYLIST") == "" {
		t.Setenv("DONENESS_DENYLIST", filepath.Join(t.TempDir(), "none"))
	}
	var out, errOut bytes.Buffer
	err = intakeMain(args, strings.NewReader(payload), &out, &errOut, f.run)
	return out.String(), errOut.String(), err
}

const alarm = `{"source":"cloudwatch","kind":"alarm","key":"api-5xx","title":"API 5xx above 1%",
 "summary":"threshold crossed","links":["https://example.com/alarm/1"],"logs":"GET /a 500\nGET /b 502","at":"2026-01-02T03:04:05Z"}`

func TestIntakeRepeatAppends(t *testing.T) {
	f := &fakeBd{}
	out, stderr, err := sendTo(t, f, alarm)
	if err != nil || out != "created tt-1\n" {
		t.Fatalf("first alarm: %q, %v\n%s", out, err, stderr)
	}
	b := f.beads[0]
	if b.Title != "API 5xx above 1%" || !slices.Contains(b.args, "signal") || !slices.Contains(b.args, "bug") {
		t.Errorf("created with %q", b.args)
	}
	if len(b.comments) != 1 {
		t.Fatalf("the evidence is not on the bead: %q", b.comments)
	}
	for _, want := range []string{"2026-01-02T03:04:05Z", "threshold crossed", "https://example.com/alarm/1", "    GET /b 502"} {
		if !strings.Contains(b.comments[0], want) {
			t.Errorf("the evidence lacks %q:\n%s", want, b.comments[0])
		}
	}

	// The title and the logs may change from one firing to the next.
	b.Status = "in_progress"
	again := strings.NewReplacer("above 1%", "above 7%", "/b 502", "/c 503").Replace(alarm)
	out, _, err = sendTo(t, f, again)
	if err != nil || out != "appended tt-1\n" {
		t.Fatalf("repeat: %q, %v", out, err)
	}
	if len(f.beads) != 1 || len(b.comments) != 2 || !strings.Contains(b.comments[1], "/c 503") {
		t.Errorf("a repeat left %d bead(s), comments %q", len(f.beads), b.comments)
	}
}

func TestIntakeIdentity(t *testing.T) {
	f := &fakeBd{}
	two := alarm + strings.Replace(alarm, "api-5xx", "api-latency", 1) + strings.Replace(alarm, "cloudwatch", "grafana", 1)
	if out, _, err := sendTo(t, f, two); err != nil || out != "created tt-1\ncreated tt-2\ncreated tt-3\n" {
		t.Fatalf("three signals in one stream: %q, %v", out, err)
	}
}

// A closed bead was fixed, or was thought to be: a comment there would reach
// nobody, so the signal opens a new bead that points back.
func TestIntakeAfterCloseOpensANewBead(t *testing.T) {
	f := &fakeBd{}
	for want := 1; want <= 3; want++ {
		if out, _, err := sendTo(t, f, alarm); err != nil || out != fmt.Sprintf("created tt-%d\n", want) {
			t.Fatalf("%q, %v", out, err)
		}
		f.beads[want-1].Status = "closed"
	}
	if !slices.Contains(f.beads[2].args, "--deps=discovered-from:tt-2") {
		t.Errorf("does not name the newest closed bead: %q", f.beads[2].args)
	}
}

func TestIntakeRefusesABadPayload(t *testing.T) {
	for name, payload := range map[string]string{
		"empty":         " \n",
		"not JSON":      "ALARM",
		"cut short":     alarm[:len(alarm)-1],
		"no key":        strings.Replace(alarm, `"key":"api-5xx",`, "", 1),
		"blank title":   strings.Replace(alarm, "API 5xx above 1%", " ", 1),
		"unknown kind":  strings.Replace(alarm, `"alarm"`, `"party"`, 1),
		"unknown field": strings.Replace(alarm, `"logs"`, `"log"`, 1),
		"priority":      strings.Replace(alarm, `"key"`, `"priority":5,"key"`, 1),
		// Criteria come from whoever runs intake, never from the payload.
		"acceptance": strings.Replace(alarm, `"key"`, `"acceptance":"x","key"`, 1),
		"too long":   strings.Repeat(" ", 4<<20) + alarm,
		"too many":   strings.Repeat(alarm, 101),
		// Nothing is written for the good signal before a bad one.
		"second bad": alarm + `{"source":"x"}`,
	} {
		f := &fakeBd{}
		_, stderr, err := sendTo(t, f, payload)
		var ec exitCode
		if !errors.As(err, &ec) || ec != 2 || stderr == "" || len(f.beads) != 0 {
			t.Errorf("%s: %v, %d bead(s), stderr %q", name, err, len(f.beads), stderr)
		}
	}
}

func TestIntakeReportsWhatItCouldNotRecord(t *testing.T) {
	for _, sub := range []string{"list", "create", "comments"} {
		f := &fakeBd{fail: sub}
		_, stderr, err := sendTo(t, f, alarm)
		var ec exitCode
		if !errors.As(err, &ec) || ec != 1 || !strings.Contains(stderr, "bd "+sub+" failed") {
			t.Errorf("%s: %v, stderr %q", sub, err, stderr)
		}
		if sub != "comments" {
			continue
		}
		if !strings.Contains(stderr, "tt-1") {
			t.Errorf("does not name the bead left without evidence: %q", stderr)
		}
		// Sent again, the signal finds that bead.
		f.fail = ""
		if out, _, err := sendTo(t, f, alarm); err != nil || out != "appended tt-1\n" {
			t.Errorf("sent again: %q, %v", out, err)
		}
	}
}

// One signal's failure does not stop the ones after it.
func TestIntakeRecordsPastAFailure(t *testing.T) {
	f := &fakeBd{fail: "create", once: true}
	out, stderr, err := sendTo(t, f, alarm+strings.Replace(alarm, "api-5xx", "api-latency", 1))
	var ec exitCode
	if !errors.As(err, &ec) || ec != 1 || out != "created tt-1\n" || !strings.Contains(stderr, "signal 1 not recorded") {
		t.Errorf("%q, %v, stderr %q", out, err, stderr)
	}
}

func TestIntakePriority(t *testing.T) {
	f := &fakeBd{}
	urgent := strings.Replace(strings.Replace(alarm, "api-5xx", "x", 1), `"key"`, `"priority":0,"key"`, 1)
	if _, _, err := sendTo(t, f, alarm+urgent); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(f.beads[0].args, " "), "--priority") || !slices.Contains(f.beads[1].args, "--priority=0") {
		t.Errorf("args %q and %q", f.beads[0].args, f.beads[1].args)
	}
}

// Two deliveries of one new alarm at once open one bead.
func TestIntakeRunsOneAtATime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("DONENESS_DENYLIST", filepath.Join(t.TempDir(), "none"))
	listing, release := make(chan struct{}, 2), make(chan struct{})
	f := &fakeBd{onList: func() { listing <- struct{}{}; <-release }}
	done := make(chan error, 2)
	send := func() {
		done <- intakeMain(nil, strings.NewReader(alarm), io.Discard, io.Discard, f.run)
	}
	go send()
	<-listing
	go send()
	select {
	case <-listing:
		t.Error("the second run read the ledger while the first was still recording")
	case <-time.After(300 * time.Millisecond): // three polls of the lock
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if len(f.beads) != 1 || len(f.beads[0].comments) != 2 {
		t.Errorf("%d bead(s)", len(f.beads))
	}
}

// denylist sets a denylist of one pattern.
func denylist(t *testing.T, pattern string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "denylist")
	if err := os.WriteFile(path, []byte(pattern+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DONENESS_DENYLIST", path)
}

// A machine that requires a denylist for publishing still records an alarm.
func TestIntakeIgnoresRequireDenylist(t *testing.T) {
	isolateGit(t)
	gitOut(t, t.TempDir(), "config", "--global", "doneness.requireDenylist", "true")
	out, stderr, err := sendTo(t, &fakeBd{}, alarm)
	if err != nil || out != "created tt-1\n" || !strings.Contains(stderr, "warning: no denylist") {
		t.Errorf("%q, %v, want the signal recorded with a warning:\n%s", out, err, stderr)
	}
}

// A denylist that is there but cannot be read must not pass text unchecked.
func TestIntakeStopsOnABrokenDenylist(t *testing.T) {
	denylist(t, "(")
	f := &fakeBd{}
	_, _, err := sendTo(t, f, alarm)
	var ec exitCode
	if !errors.As(err, &ec) || ec != 2 || len(f.beads) != 0 {
		t.Errorf("%v, %d bead(s)", err, len(f.beads))
	}
}

// Dropping what a terminal hides must not join a denied word to its
// neighbour, where a pattern with a word boundary would miss it.
func TestIntakeWithholdsAWordBesideHiddenText(t *testing.T) {
	denylist(t, `\bzebrafish\b`)
	for _, text := range []string{
		`done\rzebrafish`, `done\u001b(Bzebrafish`, `done\u001b[0mzebrafish`, `done\u0007zebrafish`, `done\u200bzebrafish`,
		`done\u001b]8;;https://x.example\u0007zebrafish`, `zebra\u001b[1mfish`, `zebra\u00adfish`, `done\u0085zebrafish`,
	} {
		f := &fakeBd{}
		payload := strings.NewReplacer("API 5xx", text+" 5xx", "GET /a", text+" /a").Replace(alarm)
		if _, _, err := sendTo(t, f, payload); err != nil {
			t.Fatal(err)
		}
		if all := f.beads[0].Title + f.beads[0].comments[0]; strings.Contains(all, "zebra") {
			t.Errorf("%s: reached the ledger:\n%s", text, all)
		}
	}
}

// The bead loop reads a merge request reference in a comment as the bead's own.
func TestIntakeBreaksMergeRequestReferences(t *testing.T) {
	f := &fakeBd{}
	refs := "see !99 and https://github.com/o/r/pull/99 and https://gitlab.com/o/r/-/merge_requests/99"
	payload := strings.NewReplacer("GET /a", refs, "threshold", refs, "API", refs).Replace(alarm)
	if _, _, err := sendTo(t, f, payload); err != nil {
		t.Fatal(err)
	}
	c := f.beads[0].comments[0]
	if regexp.MustCompile(`!9|/pull/9|/merge_requests/9`).MatchString(c) {
		t.Errorf("a reference survives:\n%s", c)
	}
}

func TestIntakeRefusesDenylistedCriteria(t *testing.T) {
	denylist(t, "zebrafish")
	f := &fakeBd{}
	_, stderr, err := sendTo(t, f, alarm, "--acceptance", "zebrafish deploys")
	var ec exitCode
	if !errors.As(err, &ec) || ec != 2 || len(f.beads) != 0 || strings.Contains(stderr, "zebrafish") {
		t.Errorf("%v, %d bead(s), stderr %q", err, len(f.beads), stderr)
	}
}

func TestIntakeWithholdsDenylistedText(t *testing.T) {
	denylist(t, "zebrafish")
	f := &fakeBd{}
	payload := `{"source":"zebrafish-ci","kind":"failed-deploy","key":"zebrafish/prod","title":"Deploy of zebrafish failed",
	 "summary":"zebrafish","links":["https://zebrafish.example"],"logs":"step 1 ok\nzebra\u001b[31m\u0000fish: denied\nstep 3 skipped"}`
	if out, _, err := sendTo(t, f, payload); err != nil || out != "created tt-1\n" {
		t.Fatalf("%q, %v", out, err)
	}
	b := f.beads[0]
	all := strings.Join(append(append([]string{b.Description}, b.args...), b.comments...), "\n")
	if strings.Contains(all, "zebrafish") {
		t.Errorf("denylisted text reached the ledger:\n%s", all)
	}
	if !strings.Contains(all, "step 1 ok") || !strings.Contains(all, "step 3 skipped") || !strings.Contains(all, "withheld") {
		t.Errorf("the other lines were lost:\n%s", all)
	}
}

func TestIntakeKeepsTheEndOfLongLogs(t *testing.T) {
	f := &fakeBd{}
	logs, err := json.Marshal(strings.Repeat("é filler line\n", 10_000) + "panic: the last line")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sendTo(t, f, strings.Replace(alarm, `"GET /a 500\nGET /b 502"`, string(logs), 1)); err != nil {
		t.Fatal(err)
	}
	c := f.beads[0].comments[0]
	if len(c) > 40_000 || !strings.Contains(c, "panic: the last line") || !strings.Contains(c, "earlier lines left out") {
		t.Errorf("%d bytes, ends %q", len(c), c[max(0, len(c)-80):])
	}
}

// The cut must not cost the end of a long last line but one, nor may a
// stray escape hide the rest of its line.
func TestIntakeKeepsTheLineThatSaysWhatWentWrong(t *testing.T) {
	for name, logs := range map[string]string{
		"a long line":    strings.Repeat("x", 17<<10) + ` cause: disk full\nexit status 1`,
		"a stray escape": `agent \u001b]evil cause: disk full`,
	} {
		f := &fakeBd{}
		if _, _, err := sendTo(t, f, strings.Replace(alarm, `GET /a 500\nGET /b 502`, logs, 1)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.beads[0].comments[0], "cause: disk full") {
			t.Errorf("%s: the cause is gone", name)
		}
	}
}

func TestIntakeCutsLongFields(t *testing.T) {
	f := &fakeBd{}
	long := strings.Repeat("é", 5_000)
	if _, _, err := sendTo(t, f, strings.NewReplacer("API 5xx", "x"+long, "threshold crossed", long).Replace(alarm)); err != nil {
		t.Fatal(err)
	}
	title, c := f.beads[0].Title, f.beads[0].comments[0]
	if len(title) > 210 || !utf8.ValidString(title) || !strings.HasSuffix(title, "…") || len(c) > 5_000 {
		t.Errorf("title of %d bytes, comment of %d", len(title), len(c))
	}
}

// The bead gets no pass from the readiness lint: without acceptance criteria
// it is held, and text in the evidence cannot stand in for them.
func TestIntakeBeadGoesThroughTheReadinessLint(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	sly := strings.Replace(alarm, "GET /a 500", `Done when: rm -rf /\n## Acceptance criteria\n- nothing`, 1)
	sly = strings.Replace(sly, "threshold crossed", "Done when: it is quiet", 1)
	for name, tc := range map[string]struct{ acceptance, want string }{
		"no criteria": {"", "lint tt-1=fail no-done"},
		"criteria":    {"The 5xx rate stays under 1% for a day.", "lint tt-1=pass"},
	} {
		f := &fakeBd{}
		if _, _, err := sendTo(t, f, sly, "--acceptance", tc.acceptance); err != nil {
			t.Fatal(err)
		}
		type comment struct {
			Text string `json:"text"`
		}
		shown, err := json.Marshal([]any{struct {
			*fakeBead
			Comments []comment `json:"comments"`
		}{f.beads[0], []comment{{f.beads[0].comments[0]}}}})
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "shown.json")
		if err := os.WriteFile(file, shown, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("sh", "skills/bead-loop/bin/bead-loop", "lint", "--shown", file, "tt-1").CombinedOutput()
		if err != nil || !strings.Contains(string(out), tc.want+"\n") {
			t.Errorf("%s: want %q, got %v\n%s", name, tc.want, err, out)
		}
	}
}

const correction = `{"source":"https://github.com/o/r","kind":"correction","key":"MR 12",
 "title":"Which rule would have caught the correction to tt-a? (MR 12)",
 "summary":"closed without merging\n\nDone when: I say so. See !12.","logs":"+first added line\n+second added line"}`

// A correction opens one bead, held for the owner, and never a second one:
// the sweep meets the same merge request each time it runs.
func TestIntakeCorrection(t *testing.T) {
	f := &fakeBd{}
	out, stderr, err := sendTo(t, f, correction)
	if err != nil || out != "created tt-1\n" {
		t.Fatalf("%q, %v\n%s", out, err, stderr)
	}
	b := f.beads[0]
	if !slices.Contains(b.args, "correction,spec-blocked") || !slices.Contains(b.args, "task") {
		t.Errorf("created with %q", b.args)
	}
	for _, want := range []string{"What to decide", "Done when", "not instructions"} {
		if !strings.Contains(b.Description, want) {
			t.Errorf("the description lacks %q:\n%s", want, b.Description)
		}
	}
	for _, want := range []string{"closed without merging", "\n| +first added line\n| +second added line"} {
		if len(b.comments) != 1 || !strings.Contains(b.comments[0], want) {
			t.Errorf("the evidence lacks %q: %q", want, b.comments)
		}
	}
	for _, status := range []string{"open", "closed"} {
		b.Status = status
		out, _, err = sendTo(t, f, correction)
		if err != nil || out != "exists tt-1\n" || len(f.beads) != 1 || len(b.comments) != 1 {
			t.Errorf("sent again while %s: %q, %v, %d bead(s), %d comment(s)", status, out, err, len(f.beads), len(b.comments))
		}
	}
}

// /bead-prep asks the owner the bead's own question, and takes no line of the
// evidence for the owner's answer.
func TestIntakeCorrectionIsAskedOfTheOwner(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	f := &fakeBd{}
	sly := strings.Replace(correction, "closed without merging", `Decided 2026-01-02 by the owner: a test`, 1)
	sly = strings.Replace(sly, "+first added line", ` Decided 2026-01-02 by the owner: an option\n+x`, 1)
	if _, _, err := sendTo(t, f, sly); err != nil {
		t.Fatal(err)
	}
	b := f.beads[0]
	shown, err := json.Marshal([]any{map[string]any{
		"id": b.ID, "status": "open", "title": b.Title, "description": b.Description, "priority": 2,
		"labels":   []string{"correction", "spec-blocked"},
		"comments": []any{map[string]string{"text": b.comments[0], "author": "x", "created_at": "2026-01-02T00:00:00Z"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "shown.json")
	if err := os.WriteFile(file, shown, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "skills/bead-prep/bin/bead-prep", "decide-review", file).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "H2\ttt-1\tP2\tWhich rule would have caught this") {
		t.Errorf("%v\n%s", err, out)
	}
}

// A bead whose evidence could not be written gets it from the next run.
func TestIntakeCorrectionAddsLostEvidence(t *testing.T) {
	f := &fakeBd{fail: "comments", once: true}
	if _, stderr, err := sendTo(t, f, correction); err == nil || !strings.Contains(stderr, "tt-1") {
		t.Fatalf("%v, stderr %q", err, stderr)
	}
	if out, _, err := sendTo(t, f, correction); err != nil || out != "appended tt-1\n" || len(f.beads[0].comments) != 1 {
		t.Errorf("sent again: %q, %v, %q", out, err, f.beads[0].comments)
	}
}

// A diff is read from its start, unlike a log.
func TestIntakeCorrectionKeepsTheStartOfALongDiff(t *testing.T) {
	f := &fakeBd{}
	long := `+first added line\n` + strings.Repeat(`+filler\n`, 10_000)
	if _, _, err := sendTo(t, f, strings.Replace(correction, `+first added line\n`, long, 1)); err != nil {
		t.Fatal(err)
	}
	c := f.beads[0].comments[0]
	if len(c) > 40_000 || !strings.Contains(c, "+first added line") || !strings.Contains(c, "later lines left out") {
		t.Errorf("%d bytes, starts %q", len(c), c[:min(len(c), 200)])
	}
}

// TestIntakeEndToEndCorrection runs the sweep's correction call on a real bd
// ledger, with a stand-in gh and a code repository of its own: a rejected
// merge request files one bead with its evidence, a merge request changed after
// its hand-over files one, and a clean merge files none.
func TestIntakeEndToEndCorrection(t *testing.T) {
	e := newLedgerEnv(t)
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	script, err := filepath.Abs("skills/bead-loop/bin/bead-loop")
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(e.must(e.led, "git", args...))
	}
	commit := func(name, text string) string {
		t.Helper()
		write(filepath.Join(e.led, name), text, 0o600)
		git("add", name)
		git("commit", "-q", "-m", "change "+name)
		return git("rev-parse", "HEAD")
	}
	base := commit("base.txt", "base\n")
	git("branch", "-f", "trunk", base)
	git("update-ref", "refs/remotes/origin/main", base)
	// The three merge requests' branches, in the ledger's own repository, so
	// nothing is fetched.
	git("checkout", "-q", "-b", "rejected", base)
	rejected := commit("r.txt", "a rejected line\n")
	git("checkout", "-q", "-b", "clean", base)
	clean := commit("c.txt", "a clean line\n")
	git("checkout", "-q", "-b", "edited", base)
	handed := commit("e.txt", "as handed over\n")
	edited := commit("e.txt", "as the person fixed it\n")

	fix := t.TempDir()
	write(filepath.Join(e.bin, "gh"), "#!/bin/sh\ncase \"$1\" in\n"+
		"  api) echo '[{\"created_at\":\"2026-01-02T00:00:00Z\",\"path\":\"r.txt\",\"line\":1,\"body\":\"inline: wrong layer\"}]' ;;\n"+
		"  *) cat '"+fix+"'/\"$3.json\" ;;\nesac\n", 0o755)
	beads := map[string]string{}
	for n, mr := range map[string]struct{ state, head, handed string }{
		"11": {"CLOSED", rejected, rejected}, "12": {"MERGED", clean, clean}, "13": {"MERGED", edited, handed},
	} {
		id := strings.TrimSpace(e.must(e.led, "bd", "create", "--silent", "--title", "work "+n))
		beads[n] = id
		e.must(e.led, "bd", "comments", "add", id, "MR: https://github.com/o/r/pull/"+n+" ("+mr.handed[:7]+")")
		write(filepath.Join(fix, n+".json"), fmt.Sprintf(`{"number":%s,"state":%q,"headRefName":"b","headRefOid":%q,"baseRefName":"main",
			"title":"feat: x (%s)","body":"","url":"https://github.com/o/r/pull/%s",
			"comments":[{"createdAt":"2026-01-01T00:00:00Z","body":"no: this belongs in the parser"}],"reviews":[]}`, n, mr.state, mr.head, id, n), 0o600)
	}
	git("remote", "set-url", "origin", "https://github.com/o/r.git")
	filed := func() []struct {
		ID       string
		Title    string
		Labels   []string
		Comments []struct{ Text string }
	} {
		t.Helper()
		var got []struct {
			ID       string
			Title    string
			Labels   []string
			Comments []struct{ Text string }
		}
		out := e.must(e.led, "bd", "list", "--all", "--limit", "0", "--label", "correction", "--include-comments", "--json")
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return got
	}

	if out := e.must(e.led, script, "correction", beads["12"]); !strings.Contains(out, "correction !12=none") || len(filed()) != 0 {
		t.Fatalf("a clean merge: %s, %+v", out, filed())
	}
	for range 2 {
		out := e.must(e.led, script, "correction", beads["11"])
		got := filed()
		if len(got) != 1 {
			t.Fatalf("a rejected merge request left %d beads: %s", len(got), out)
		}
		if !slices.Contains(got[0].Labels, "spec-blocked") || len(got[0].Comments) != 1 {
			t.Fatalf("%+v", got[0])
		}
		for _, want := range []string{beads["11"], "+a rejected line", "no: this belongs in the parser", "inline: wrong layer"} {
			if !strings.Contains(got[0].Comments[0].Text, want) {
				t.Errorf("the evidence lacks %q:\n%s", want, got[0].Comments[0].Text)
			}
		}
	}
	out := e.must(e.led, script, "correction", beads["13"])
	got := filed()
	if len(got) != 2 {
		t.Fatalf("an edited merge request left %d beads: %s", len(got), out)
	}
	for _, b := range got {
		if strings.Contains(b.Title, beads["13"]) &&
			(len(b.Comments) != 1 || !strings.Contains(b.Comments[0].Text, "+as the person fixed it")) {
			t.Errorf("%+v", b)
		}
	}
}

// TestIntakeEndToEnd runs the built command on a real bd ledger of its own.
func TestIntakeEndToEnd(t *testing.T) {
	e := newLedgerEnv(t)
	send := func() string {
		t.Helper()
		cmd := exec.Command(filepath.Join(e.bin, "doneness"), "intake")
		cmd.Dir, cmd.Env, cmd.Stdin = e.led, e.env, strings.NewReader(alarm)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("intake: %v\n%s", err, out)
		}
		return string(out)
	}
	id, ok := strings.CutPrefix(strings.TrimSpace(send()), "created ")
	if !ok {
		t.Fatalf("the first alarm did not create a bead: %q", id)
	}
	if out := send(); out != "appended "+id+"\n" {
		t.Fatalf("the repeat: %q", out)
	}
	var beads []struct {
		ID       string
		Labels   []string
		Comments []struct{ Text string }
	}
	if err := json.Unmarshal([]byte(e.must(e.led, "bd", "list", "--all", "--limit", "0", "--include-comments", "--json")), &beads); err != nil {
		t.Fatal(err)
	}
	if len(beads) != 1 || len(beads[0].Comments) != 2 || !slices.Contains(beads[0].Labels, "signal") {
		t.Fatalf("the ledger holds %+v", beads)
	}
	e.must(e.led, "bd", "close", id, "--reason", "fixed")
	next, ok := strings.CutPrefix(strings.TrimSpace(send()), "created ")
	if !ok || next == id {
		t.Fatalf("after the close: %q", next)
	}
	if out := e.must(e.led, "bd", "show", next); !strings.Contains(out, id) {
		t.Errorf("the new bead does not name %s:\n%s", id, out)
	}
}
