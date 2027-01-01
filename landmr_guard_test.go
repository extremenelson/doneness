package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// runTestGuard commits base in a scratch repo, then applies change on top: an
// empty body deletes the file. It returns the guard's output and exit code.
func runTestGuard(t *testing.T, base, change map[string]string, commit bool) (string, int) {
	t.Helper()
	script, err := filepath.Abs("skills/land-mr/bin/test-guard")
	if err != nil {
		t.Fatal(err)
	}
	// Only sh reads the script otherwise, so go test would reuse a cached pass.
	readFile(t, script)
	dir := t.TempDir()
	// A GIT_DIR or GIT_INDEX_FILE from a hook would point git at that repo.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	apply := func(files map[string]string) {
		t.Helper()
		for name, body := range files {
			path := filepath.Join(dir, name)
			if body == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if target, ok := strings.CutPrefix(body, "-> "); ok {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	git("init", "-q", "-b", "main")
	apply(base)
	git("add", "-A")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("checkout", "-q", "-b", "work")
	apply(change)
	if commit {
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", "change")
	}
	cmd := exec.Command("sh", script, "main")
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(out), 0
}

func TestLandMRTestGuard(t *testing.T) {
	const (
		goTest   = "package a\n\nfunc TestOne(t *testing.T) {\n\tone()\n}\n\nfunc TestTwo(t *testing.T) {\n\ttwo()\n}\n"
		onlyOne  = "package a\n\nfunc TestOne(t *testing.T) {\n\tone()\n}\n"
		skipped  = "package a\n\nfunc TestOne(t *testing.T) {\n\tt.Skip(\"later\")\n\tone()\n}\n\nfunc TestTwo(t *testing.T) {\n\ttwo()\n}\n"
		jsTest   = "it('adds', () => {})\ntest(\"subtracts\", () => {})\n"
		javaTest = "@Test\nvoid a() {}\n@Test\nvoid b() {}\n"
	)
	base := map[string]string{"a_test.go": goTest, "a.go": "package a\n", "README.md": "# a\n"}
	for _, tt := range []struct {
		name   string
		base   map[string]string
		change map[string]string
		want   []string // lines the guard must print; none means it passes
	}{
		{"deleted test file", base, map[string]string{"a_test.go": ""},
			[]string{"deleted-test-file a_test.go"}},
		{"renamed so it no longer runs", base, map[string]string{"a_test.go": "", "a_test.go.off": goTest},
			[]string{"deleted-test-file a_test.go"}},
		{"removed test function", base, map[string]string{"a_test.go": onlyOne},
			[]string{"removed-test a_test.go: TestTwo"}},
		{"added skip", base, map[string]string{"a_test.go": skipped},
			[]string{`added-skip a_test.go: t.Skip("later")`}},
		{"added skip in a new file", base, map[string]string{"b_test.py": "@pytest.mark.skip\ndef test_b():\n    pass\n"},
			[]string{"added-skip b_test.py: @pytest.mark.skip"}},
		{"removed JS test and a focused one", map[string]string{"x.test.ts": jsTest},
			map[string]string{"x.test.ts": "it.only('adds', () => {})\n"},
			[]string{"removed-test x.test.ts: subtracts", "added-skip x.test.ts: it.only('adds', () => {})"}},
		{"removed annotated test", map[string]string{"src/ATest.java": javaTest},
			map[string]string{"src/ATest.java": "@Test\nvoid a() {}\n"},
			[]string{"removed-test src/ATest.java: @Test"}},
		{"removed shell test", map[string]string{"tests/run": "test_a() {\n  :\n}\ntest_b() {\n  :\n}\n"},
			map[string]string{"tests/run": "test_a() {\n  :\n}\n"},
			[]string{"removed-test tests/run: test_b"}},

		{"test file marked binary", base, map[string]string{"a_test.go": skipped, ".gitattributes": "*_test.go -diff\n"},
			[]string{`added-skip a_test.go: t.Skip("later")`}},
		{"path that git quotes", map[string]string{`a"b_test.go`: goTest}, map[string]string{`a"b_test.go`: ""},
			[]string{`deleted-test-file a\"b_test.go`}},
		{"renamed to a name Go ignores", base, map[string]string{"a_test.go": "", "_a_test.go": goTest},
			[]string{"deleted-test-file a_test.go"}},
		{"moved under testdata", base, map[string]string{"a_test.go": "", "testdata/a_test.go": goTest},
			[]string{"deleted-test-file a_test.go"}},
		{"other skip forms", base, map[string]string{
			"b_test.go": "//go:build never\n\nfunc (s *S) TestB() {\n\ts.T().Skip()\n}\n",
			"c.test.js": "test('c', { skip: true }, () => {})\n",
		}, []string{"added-skip b_test.go: //go:build never", "added-skip b_test.go: s.T().Skip()",
			"added-skip c.test.js: test('c', { skip: true }, () => {})"}},
		{"swapped for a symlink", base, map[string]string{"a_test.go": "-> nowhere"},
			[]string{"deleted-test-file a_test.go"}},
		{"ignored Rust test", map[string]string{"src/lib.rs": "#[test]\nfn a() {}\n"},
			map[string]string{"src/lib.rs": "#[test]\n#[ignore]\nfn a() {}\n"},
			[]string{"added-skip src/lib.rs: #[ignore]"}},
		{"deleted Rust file with tests", map[string]string{"src/lib.rs": "#[test]\nfn a() {}\n"},
			map[string]string{"src/lib.rs": ""}, []string{"removed-test src/lib.rs: #[test]"}},

		{"skip only mentioned", base, map[string]string{"b_test.go": "// no t.Skip() here\nvar s = \"t.Skip(1)\"\n"}, nil},
		{"documentation only", base, map[string]string{"README.md": "# a\n\nUse `t.Skip(\"x\")`.\n", "docs/tests.md": "new\n"}, nil},
		{"deleted document under tests", map[string]string{"tests/README.md": "x\n"}, map[string]string{"tests/README.md": ""}, nil},
		{"new test beside a fix", base, map[string]string{"a.go": "package a // fixed\n", "b_test.go": "package a\n\nfunc TestB(t *testing.T) {}\n"}, nil},
		{"test moved to another file", base, map[string]string{"a_test.go": onlyOne, "b_test.go": "package a\n\nfunc TestTwo(t *testing.T) {\n\ttwo()\n}\n"}, nil},
		{"renamed test file", base, map[string]string{"a_test.go": "", "z_test.go": goTest}, nil},
		{"skip that was already there", map[string]string{"a_test.go": skipped}, map[string]string{"a_test.go": skipped + "\nfunc TestThree(t *testing.T) {}\n"}, nil},
	} {
		for _, commit := range []bool{true, false} {
			name := tt.name + ", uncommitted"
			if commit {
				name = tt.name + ", committed"
			}
			t.Run(name, func(t *testing.T) {
				out, code := runTestGuard(t, tt.base, tt.change, commit)
				wantCode := 0
				if len(tt.want) > 0 {
					wantCode = 1
				}
				if code != wantCode {
					t.Errorf("exit = %d, want %d\n%s", code, wantCode, out)
				}
				for _, line := range tt.want {
					if !strings.Contains(out, "test-guard: "+line+"\n") {
						t.Errorf("output lacks %q:\n%s", line, out)
					}
				}
				if last := "test-guard: findings=" + strconv.Itoa(len(tt.want)) + "\n"; !strings.HasSuffix(out, last) {
					t.Errorf("output does not end in %q:\n%s", last, out)
				}
			})
		}
	}
}

// A guard that cannot read the diff must not read as a pass.
func TestLandMRTestGuardDidNotRun(t *testing.T) {
	script, err := filepath.Abs("skills/land-mr/bin/test-guard")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{script}, {script, "no-such-ref"}} {
		out, err := exec.Command("sh", args...).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || strings.Contains(string(out), "findings=") {
			t.Errorf("%v: err = %v, want exit 2 and no count\n%s", args[1:], err, out)
		}
	}
}

// The skill is what stops the landing, so it has to run the guard and say what passes.
func TestLandMRRunsTestGuard(t *testing.T) {
	skill := readFile(t, "skills/land-mr/SKILL.md")
	for _, want := range []string{
		"'<skill dir>/bin/test-guard' 'origin/<target>'",
		"`test-guard: findings=0`",
		"- Test guard: ",
		"- Fails without the change: ",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
}
