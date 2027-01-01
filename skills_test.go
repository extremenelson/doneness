package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makeSkillsTest runs `make skills-test` with args.
func makeSkillsTest(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return makeIn(t, "", append([]string{"skills-test"}, args...)...)
}

// makeIn runs make in dir. The caller's own make settings are dropped, because
// `make check` runs these tests.
func makeIn(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	// Only make reads the Makefile otherwise, so go test would reuse a cached
	// pass after an edit to it.
	readFile(t, "Makefile")
	cmd := exec.Command("make", args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "MAKEFLAGS" && name != "MFLAGS" && name != "MAKELEVEL" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// The target runs stand-in suites here; the real ones take minutes.
func TestSkillsTestTarget(t *testing.T) {
	// Each suite waits for the other to start, so a target that runs them one
	// after the other fails.
	const body = `#!/bin/sh
: >"$0.started"
i=0
while [ ! -e '%s.started' ]; do
  i=$((i + 1))
  [ "$i" -lt 100 ] || { echo "the other suite never started"; exit 1; }
  sleep 0.1
done
echo "%s ran"
echo "SKIPPED  a group of %[2]s" >&2
exit %d
`
	for _, tt := range []struct {
		name          string
		first, second int
	}{
		{"both pass", 0, 0},
		{"first fails", 1, 0},
		{"second fails", 0, 1},
		{"both fail", 1, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
			for _, s := range []struct {
				path, other string
				rc          int
			}{{first, second, tt.first}, {second, first, tt.second}} {
				script := fmt.Sprintf(body, s.other, filepath.Base(s.path), s.rc)
				if err := os.WriteFile(s.path, []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			out, err := makeSkillsTest(t, "SKILL_SUITES="+first+" "+second)
			if want := tt.first == 0 && tt.second == 0; (err == nil) != want {
				t.Errorf("err = %v, want pass = %v\n%s", err, want, out)
			}
			for _, want := range []string{
				"== " + first + "\n", "first ran\n", "SKIPPED  a group of first\n",
				"== " + second + "\n", "second ran\n", "SKIPPED  a group of second\n",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
		})
	}
}

// The recipe holds a suite's output, so a signal must not lose it. The suite
// signals the recipe's shell, its parent, which acts once the suite returns.
func TestSkillsTestInterrupted(t *testing.T) {
	suite := filepath.Join(t.TempDir(), "suite")
	script := "#!/bin/sh\necho partial output\nkill -TERM \"$PPID\"\n"
	if err := os.WriteFile(suite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := makeSkillsTest(t, "SKILL_SUITES="+suite)
	if err == nil || !strings.Contains(out, "partial output\n") {
		t.Errorf("err = %v, want a failure that prints the partial output:\n%s", err, out)
	}
}

// `make check` runs the skill suites only for a branch that changes skills/.
// The suite here is a stand-in that runs a script under skills/.
func TestSkillsCheck(t *testing.T) {
	const suite, script = "skills/s/tests/suite", "skills/s/script"
	write := func(t *testing.T, dir, name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(t *testing.T, dir string) {
		t.Helper()
		gitOut(t, dir, "add", "-A")
		gitOut(t, dir, "commit", "-qm", "change")
	}
	const broken = "exit 1\n"
	for _, tt := range []struct {
		name      string
		change    func(t *testing.T, dir string)
		args      []string
		ran, pass bool
	}{
		{name: "no change", change: func(*testing.T, string) {}, pass: true},
		{name: "Go only", change: func(t *testing.T, dir string) {
			write(t, dir, "x.go", "package x\n")
			commit(t, dir)
			write(t, dir, "y.go", "package x\n")
		}, pass: true},
		{name: "committed break", change: func(t *testing.T, dir string) {
			write(t, dir, script, broken)
			commit(t, dir)
		}, ran: true},
		{name: "uncommitted break", change: func(t *testing.T, dir string) {
			write(t, dir, script, broken)
		}, ran: true},
		{name: "staged break", change: func(t *testing.T, dir string) {
			write(t, dir, script, broken)
			gitOut(t, dir, "add", "-A")
		}, ran: true},
		{name: "deleted script", change: func(t *testing.T, dir string) {
			gitOut(t, dir, "rm", "-q", script)
			commit(t, dir)
		}, ran: true},
		{name: "untracked file", change: func(t *testing.T, dir string) {
			write(t, dir, "skills/s/new", "new\n")
		}, ran: true, pass: true},
		{name: "only the base changed skills", change: func(t *testing.T, dir string) {
			gitOut(t, dir, "checkout", "-qb", "ahead")
			write(t, dir, script, broken)
			commit(t, dir)
			gitOut(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
			gitOut(t, dir, "checkout", "-q", "-")
		}, pass: true},
		{name: "base unknown", change: func(t *testing.T, dir string) {
			gitOut(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
		}, ran: true, pass: true},
		{name: "skipped by request", change: func(t *testing.T, dir string) {
			write(t, dir, script, broken)
		}, args: []string{"SKILLS_SKIP=1"}, pass: true},
		{name: "only 1 skips", change: func(t *testing.T, dir string) {
			write(t, dir, script, broken)
		}, args: []string{"SKILLS_SKIP=0"}, ran: true},
		{name: "skip in the environment", change: func(t *testing.T, dir string) {
			t.Setenv("SKILLS_SKIP", "1")
			write(t, dir, script, broken)
		}, ran: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			dir := t.TempDir()
			gitOut(t, dir, "init", "-q")
			write(t, dir, "Makefile", readFile(t, "Makefile"))
			write(t, dir, suite, "#!/bin/sh\necho suite ran\nexec sh "+script+"\n")
			write(t, dir, script, "exit 0\n")
			commit(t, dir)
			gitOut(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
			tt.change(t, dir)
			out, err := makeIn(t, dir, append([]string{"skills-check", "SKILL_SUITES=" + suite}, tt.args...)...)
			if (err == nil) != tt.pass {
				t.Errorf("err = %v, want pass = %v\n%s", err, tt.pass, out)
			}
			if ran := strings.Contains(out, "suite ran\n"); ran != tt.ran {
				t.Errorf("suite ran = %v, want %v\n%s", ran, tt.ran, out)
			}
		})
	}
}

// The gate is `make check`. CI's check job skips the suites, which have a job of
// their own there.
func TestCheckRunsSkillsCheck(t *testing.T) {
	out, err := makeIn(t, "", "-n", "check")
	if err != nil || !strings.Contains(out, "skills-check\n") {
		t.Errorf("err = %v, want make check to run skills-check:\n%s", err, out)
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make check SKILLS_SKIP=1\n") {
		t.Error("ci.yml's check job does not skip the skill suites")
	}
}

func TestSkillsTestRunsBothSuites(t *testing.T) {
	out, err := makeSkillsTest(t, "-n")
	if err != nil {
		t.Fatalf("make -n skills-test: %v\n%s", err, out)
	}
	for _, suite := range []string{
		"skills/bead-loop/tests/bead-loop-tests",
		"skills/bead-prep/tests/bead-prep-tests",
	} {
		if !strings.Contains(out, suite+" >") {
			t.Errorf("make skills-test does not run %s:\n%s", suite, out)
		}
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make skills-test\n") {
		t.Error("ci.yml does not run make skills-test")
	}
}
