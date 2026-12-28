package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// checkGstack logs two reviews as the land-mr skill has an agent log them,
// and reads the rows back as its step 7 does.
func checkGstack(e *env) {
	home, err := os.UserHomeDir()
	if err != nil {
		e.Fatal(err)
	}
	// The skills run gstack from here, not from PATH.
	root := filepath.Join(home, ".claude", "skills", "gstack")
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		e.Skip("gstack is not installed, so it was not checked")
	}
	bin := filepath.Join(root, "bin")
	e.needs("git", "bun")
	e.setUp()
	e.vars = append(e.vars, "GSTACK_SESSION_KIND=spawned")
	version, _ := os.ReadFile(filepath.Join(root, "VERSION"))
	e.Logf("checking %s: %s", root, bytes.TrimSpace(version))
	for _, p := range []string{"gstack-slug", "gstack-wtree", "gstack-review-log", "gstack-review-read"} {
		if _, err := os.Stat(filepath.Join(bin, p)); err != nil {
			e.Fatalf("gstack: it no longer has the program bin/%s: %v", p, err)
		}
	}

	repo := filepath.Join(e.tmp, "repo")
	e.must(e.tmp, "git", "init", "-q", repo)
	e.must(repo, "git", "remote", "add", "origin", "https://example.invalid/acme/contract.git")
	e.must(repo, "git", "commit", "-q", "--allow-empty", "-m", "start")
	e.must(repo, "git", "checkout", "-q", "-b", "feat/contract")
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("reviewed\n"), 0o600); err != nil {
		e.Fatal(err)
	}

	names := map[string]any{}
	slug := e.must(repo, filepath.Join(bin, "gstack-slug"))
	for _, l := range strings.Split(string(slug.out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			names[k] = v
		}
	}
	e.holds(slug.line, names, field{"SLUG", matches(`^[\w.-]+$`)}, field{"BRANCH", is("feat-contract")})
	tree := e.must(repo, filepath.Join(bin, "gstack-wtree"))
	wtree := strings.TrimSpace(string(tree.out))
	e.holds(tree.line, map[string]any{"fingerprint": wtree}, field{"fingerprint", matches(`^[0-9a-f]{40,64}$`)})
	if e.Failed() {
		return // the log is found by these names
	}

	for i, findings := range []string{
		`{"fingerprint":"a","severity":"CRITICAL","action":"auto-fixed"}` + "\n" +
			`{"fingerprint":"b","severity":"INFORMATIONAL","action":"open"}` + "\n",
		"",
	} {
		log := filepath.Join(bin, "gstack-review-log")
		start := e.must(repo, log, "--start", "review")
		token := strings.TrimSpace(string(start.out))
		e.holds(start.line, map[string]any{"token": token}, field{"token", matches(`^\S+$`)})
		record := e.must(repo, log, `{"skill":"review","timestamp":"2026-01-02T03:04:05Z","completed":true,"converged":true,"cycles":1}`,
			"--finish", token, "--findings", e.write("findings.jsonl", findings))

		rows, err := os.ReadFile(filepath.Join(e.tmp, "home", ".gstack", "projects",
			names["SLUG"].(string), names["BRANCH"].(string)+"-reviews.jsonl"))
		if err != nil {
			e.Fatalf("gstack: the review log is not at ~/.gstack/projects/<SLUG>/<BRANCH>-reviews.jsonl: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(rows)), "\n")
		if len(lines) != i+1 {
			e.Fatalf("gstack: the review log has %d lines after %d reviews:\n%s", len(lines), i+1, rows)
		}
		want := []field{
			{"skill", is("review")},
			{"completed", is(true)},
			{"converged", is(true)},
			{"cycles", is(1.0)},
			{"review_binding.end_wtree", is(wtree)},
			{"status", is("clean")},
			{"issues_found", is(0.0)},
			{"unresolved", is(0.0)},
			{"critical_gaps", is(0.0)},
		}
		if findings != "" {
			want[5].is, want[6].is, want[7].is = is("issues_open"), is(2.0), is(1.0)
		}
		e.fields(call{line: "the review log's row, from " + record.line, out: []byte(lines[i])}, want...)
	}

	// The land hook reads the log through this program.
	read := e.must(repo, filepath.Join(bin, "gstack-review-read"))
	log, _, ok := strings.Cut(string(read.out), "\n---CONFIG---")
	rows := strings.Split(log, "\n")
	if !ok || len(rows) != 2 {
		e.Fatalf("gstack: gstack-review-read does not print the log's 2 rows and then ---CONFIG---:\n%s", read.out)
	}
	e.fields(call{line: "the last row of " + read.line, out: []byte(rows[1])},
		field{"skill", is("review")},
		field{"completed", is(true)},
		field{"converged", is(true)},
		field{"review_binding.state", is("verified")},
		field{"review_binding.start_wtree", is(wtree)},
		field{"review_binding.end_wtree", is(wtree)})
}

// suite runs the tests that match run in a process of its own, where home and
// path are all it has, and returns its output and whether it passed.
func suite(t *testing.T, run, home, path string, vars ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run="+run, "-test.v")
	cmd.Env = append([]string{"HOME=" + home, "PATH=" + path, "TMPDIR=" + t.TempDir()}, vars...)
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func TestSuiteIsOptIn(t *testing.T) {
	out, _ := suite(t, "^TestContract$", t.TempDir(), t.TempDir())
	if !strings.Contains(out, "--- SKIP: TestContract ") || strings.Contains(out, "TestContract/") {
		t.Errorf("the suite ran without %s:\n%s", optIn, out)
	}
}

func TestSuiteNamesAMissingTool(t *testing.T) {
	out, _ := suite(t, "^TestContract$", t.TempDir(), t.TempDir(), optIn+"=1")
	for _, tool := range []string{"gstack", "bd", "dolt", "bops"} {
		if !strings.Contains(out, "--- SKIP: TestContract/"+tool+" ") || !strings.Contains(out, tool+" is not installed") {
			t.Errorf("%s is not reported as skipped:\n%s", tool, out)
		}
	}
}

func TestSuiteFailsOnABrokenTool(t *testing.T) {
	bin := t.TempDir()
	if err := os.Symlink(filepath.Join(bin, "gone"), filepath.Join(bin, "bd")); err != nil {
		t.Fatal(err)
	}
	out, passed := suite(t, "^TestContract$/^bd$", t.TempDir(), bin, optIn+"=1")
	if passed || !strings.Contains(out, "bd: bd is in "+bin+" but cannot run") {
		t.Errorf("the suite does not fail on a bd that cannot run:\n%s", out)
	}
}

// A gstack that moved its programs is installed, and changed.
func TestSuiteNamesAMovedProgram(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills", "gstack", "programs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"bun", "git"} {
		if err := os.WriteFile(filepath.Join(bin, p), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out, passed := suite(t, "^TestContract$/^gstack$", home, bin, optIn+"=1")
	if passed || !strings.Contains(out, "gstack: it no longer has the program bin/gstack-slug") {
		t.Errorf("the suite does not fail on a gstack without its bin:\n%s", out)
	}
}

// stubGstack installs a gstack of shell scripts in home, whose output is
// today's gstack's with edit applied to it.
func stubGstack(t *testing.T, home string, edit func(string) string) {
	t.Helper()
	bin := filepath.Join(home, ".claude", "skills", "gstack", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	const wtree = "0123456789abcdef0123456789abcdef01234567"
	row := func(status string, found, open int) string {
		b, err := json.Marshal(map[string]any{
			"skill": "review", "completed": true, "converged": true, "cycles": 1, "status": status,
			"issues_found": found, "unresolved": open, "critical_gaps": 0,
			"review_binding": map[string]any{"state": "verified", "start_wtree": wtree, "end_wtree": wtree},
		})
		if err != nil {
			t.Fatal(err)
		}
		return edit(string(b))
	}
	for name, script := range map[string]string{
		"gstack-slug":  "echo '" + edit("SLUG=acme-contract") + "'\necho '" + edit("BRANCH=feat-contract") + "'\n",
		"gstack-wtree": "echo " + wtree + "\n",
		"gstack-review-log": `if [ "$1" = --start ]; then echo a-token; exit; fi
mkdir -p "$HOME/.gstack/projects/acme-contract"
if [ -s "$5" ]; then row='` + row("issues_open", 2, 1) + `'; else row='` + row("clean", 0, 0) + `'; fi
echo "$row" >>"$HOME/.gstack/projects/acme-contract/feat-contract-reviews.jsonl"
`,
		"gstack-review-read": `cat "$HOME/.gstack/projects/acme-contract/feat-contract-reviews.jsonl"
echo "---CONFIG---"
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSuiteNamesAChangedField(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	for name, tc := range map[string]struct{ old, new, field string }{
		"unchanged":          {},
		"a renamed field":    {`"converged"`, `"has_converged"`, "converged"},
		"a renamed fork":     {`"end_wtree"`, `"end_tree"`, "review_binding.end_wtree"},
		"a moved field":      {`"review_binding"`, `"binding"`, "review_binding.end_wtree"},
		"another type":       {`"converged":true`, `"converged":"yes"`, "converged"},
		"another value":      {`"issues_open"`, `"open"`, "status"},
		"a renamed start":    {`"start_wtree"`, `"start_tree"`, "review_binding.start_wtree"},
		"a renamed variable": {"BRANCH=", "REF=", "BRANCH"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, bin := t.TempDir(), t.TempDir()
			stubGstack(t, home, func(s string) string { return strings.ReplaceAll(s, tc.old, tc.new) })
			// The suite wants bun, which the real gstack runs on.
			if err := os.WriteFile(filepath.Join(bin, "bun"), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			// Only the gstack part, so that no real tool runs in make check.
			out, passed := suite(t, "^TestContract$/^gstack$", home, bin+":"+os.Getenv("PATH"), optIn+"=1")
			if tc.field == "" {
				if !passed || !strings.Contains(out, "--- PASS: TestContract/gstack ") {
					t.Errorf("the suite does not pass on an unchanged gstack:\n%s", out)
				}
				return
			}
			if passed || !strings.Contains(out, "gstack: field "+tc.field+": ") {
				t.Errorf("the suite does not name gstack and %s:\n%s", tc.field, out)
			}
		})
	}
}
