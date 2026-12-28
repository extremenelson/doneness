package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makeSkillsTest runs `make skills-test` with args. The caller's own make
// settings are dropped, because `make check` runs these tests.
func makeSkillsTest(t *testing.T, args ...string) (string, error) {
	t.Helper()
	// Only make reads the Makefile otherwise, so go test would reuse a cached
	// pass after an edit to it.
	readFile(t, "Makefile")
	cmd := exec.Command("make", append([]string{"skills-test"}, args...)...)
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
