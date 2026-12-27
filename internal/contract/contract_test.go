// Package contract checks the output this repository's code and skills read
// from the tools they run: gstack, bd, dolt and bops. A tool upgrade that
// changes that output fails here, naming the tool and the field, before it
// stops work.
//
// TestContract is opt-in: make contract-test. It runs the installed tools on
// repositories and ledgers it makes in temporary directories. The other tests
// run the suite itself on stubs, and are part of make check.
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const optIn = "DONENESS_CONTRACT"

func TestContract(t *testing.T) {
	if os.Getenv(optIn) != "1" {
		t.Skipf("runs the installed tools; set %s=1 (make contract-test) to run it", optIn)
	}
	for _, c := range []struct {
		tool  string
		check func(*env)
	}{
		{"gstack", checkGstack},
		{"bd", checkBd},
		{"dolt", checkDolt},
		{"bops", checkBops},
	} {
		t.Run(c.tool, func(t *testing.T) {
			t.Parallel()
			c.check(&env{T: t, tool: c.tool})
		})
	}
}

// env is where one tool is checked: a temporary directory, and an environment
// made from nothing, so no variable of the caller's can lead a tool to a real
// ledger, repository or home.
type env struct {
	*testing.T
	tool  string
	tmp   string
	vars  []string
	calls []call
}

// call is one command that ran, and how it answered.
type call struct {
	line        string
	out, stderr []byte
	code        int
}

func (c call) String() string {
	return fmt.Sprintf("%s: exit %d\n%s%s", c.line, c.code, c.out, c.stderr)
}

// needs skips the check, by the tool's name, unless every program is on PATH.
// One that is there and cannot run, as an upgrade can leave it, is a failure:
// LookPath calls that not found too.
func (e *env) needs(programs ...string) {
	e.Helper()
	for _, p := range programs {
		if _, err := exec.LookPath(p); err != nil {
			for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
				if f, statErr := os.Lstat(filepath.Join(dir, p)); statErr == nil && !f.IsDir() {
					e.Fatalf("%s: %s is in %s but cannot run: %v", e.tool, p, dir, err)
				}
			}
			if p == e.tool {
				e.Skipf("%s is not installed, so it was not checked", e.tool)
			}
			e.Skipf("%s was not checked: that needs %s, which is not installed", e.tool, p)
		}
	}
}

// setUp makes the directory and the environment, with a git identity.
func (e *env) setUp() {
	e.Helper()
	e.tmp = e.TempDir()
	home := filepath.Join(e.tmp, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		e.Fatal(err)
	}
	e.vars = []string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
		"TMPDIR=" + e.tmp,
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		// The user's own choices about these are in the home not seen here.
		"BD_DISABLE_METRICS=1",
		"DOLT_DISABLE_EVENT_FLUSH=1",
		"DOLT_DISABLE_VERSION_CHECKS=1",
	}
	e.must(e.tmp, "git", "config", "--global", "user.name", "Tester")
	e.must(e.tmp, "git", "config", "--global", "user.email", "tester@example.invalid")
	e.must(e.tmp, "git", "config", "--global", "init.defaultBranch", "main")
}

// version logs which program is checked, as PATH can hold more than one.
func (e *env) version() {
	e.Helper()
	path, err := exec.LookPath(e.tool)
	if err != nil {
		e.Fatal(err)
	}
	version := e.must(e.tmp, e.tool, "version").out
	e.Logf("checking %s: %s", path, bytes.Join(bytes.Fields(version), []byte(" ")))
}

// run runs a command in dir and keeps its answer, whatever its exit status.
func (e *env) run(dir, name string, args ...string) call {
	e.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, e.vars, 5*time.Second
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	c := call{filepath.Base(name) + " " + strings.Join(args, " "), out.Bytes(), stderr.Bytes(), cmd.ProcessState.ExitCode()}
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || ctx.Err() != nil) {
		e.Fatalf("%s: %s: %v\n%s", e.tool, c.line, err, c.stderr)
	}
	e.calls = append(e.calls, c)
	return c
}

// exits is run for a command that must exit with code.
func (e *env) exits(code int, dir, name string, args ...string) call {
	e.Helper()
	c := e.run(dir, name, args...)
	if c.code != code {
		e.Fatalf("%s: want exit %d from %s", e.tool, code, c)
	}
	return c
}

func (e *env) must(dir, name string, args ...string) call {
	e.Helper()
	return e.exits(0, dir, name, args...)
}

// said is the last call whose command line holds every one of parts.
func (e *env) said(parts ...string) call {
	e.Helper()
	for _, c := range slices.Backward(e.calls) {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(c.line, p) }) {
			return c
		}
	}
	e.Fatalf("%s: no command ran with %q", e.tool, parts)
	return call{}
}

func (e *env) write(name, text string) string {
	e.Helper()
	path := filepath.Join(e.tmp, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		e.Fatal(err)
	}
	return path
}

// fields checks that c answered with JSON that holds every field.
func (e *env) fields(c call, want ...field) any {
	e.Helper()
	var v any
	if err := json.Unmarshal(c.out, &v); err != nil {
		e.Fatalf("%s: the answer is not JSON (%v): %s", e.tool, err, c)
	}
	e.holds(c.line, v, want...)
	return v
}

func (e *env) holds(what string, v any, want ...field) {
	e.Helper()
	for _, f := range want {
		if p := f.problem(v); p != "" {
			e.Errorf("%s: field %s: %s, in the answer to: %s", e.tool, f.path, p, what)
		}
	}
}

// field is one field a reader takes from an answer. Its path is dotted, and a
// step ending in [] is a list, not empty, whose every element is meant.
type field struct {
	path string
	is   kind
}

type kind struct {
	name string
	ok   func(any) bool
}

var (
	text   = matches(`(?s).`)
	number = kind{"a number", func(v any) bool { _, ok := v.(float64); return ok }}
	list   = kind{"a list", func(v any) bool { _, ok := v.([]any); return ok }}
	empty  = kind{"an empty list", func(v any) bool { l, ok := v.([]any); return ok && len(l) == 0 }}
	stamp  = kind{"an RFC 3339 time", func(v any) bool {
		s, _ := v.(string)
		_, err := time.Parse(time.RFC3339, s)
		return err == nil
	}}
	// The loop's jq compares these as text, so only this one spelling will do.
	utcStamp = matches(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)
)

func matches(re string) kind {
	r := regexp.MustCompile(re)
	return kind{"a string matching " + re, func(v any) bool { s, ok := v.(string); return ok && r.MatchString(s) }}
}

// is wants one value: a string, a float64 or a bool.
func is(want any) kind {
	return kind{fmt.Sprintf("%#v", want), func(v any) bool { return v == want }}
}

// problem says why v lacks f, or is "".
func (f field) problem(v any) string {
	vals := []any{v}
	for _, step := range strings.Split(f.path, ".") {
		key, each := strings.CutSuffix(step, "[]")
		var next []any
		for _, v := range vals {
			if key != "" {
				m, ok := v.(map[string]any)
				if !ok {
					return fmt.Sprintf("%q would be in an object, not in %s", key, brief(v))
				}
				if v, ok = m[key]; !ok {
					return fmt.Sprintf("missing %q beside %q", key, slices.Sorted(maps.Keys(m)))
				}
			}
			if !each {
				next = append(next, v)
				continue
			}
			l, ok := v.([]any)
			if !ok || len(l) == 0 {
				return fmt.Sprintf("want a list that is not empty, got %s", brief(v))
			}
			next = append(next, l...)
		}
		vals = next
	}
	for _, v := range vals {
		if !f.is.ok(v) {
			return fmt.Sprintf("want %s, got %s", f.is.name, brief(v))
		}
	}
	return ""
}

func TestFieldProblem(t *testing.T) {
	for name, tc := range map[string]struct {
		answer, path string
		is           kind
		want         string // part of the problem, "" for none
	}{
		"every element":     {`[{"id":"a"},{"id":"b"}]`, "[].id", text, ""},
		"one bad element":   {`[{"id":"a"},{"id":7}]`, "[].id", text, "got 7"},
		"one without it":    {`[{"id":"a"},{"key":"b"}]`, "[].id", text, `missing "id"`},
		"a list in a list":  {`[{"labels":["x"]},{"labels":["y"]}]`, "[].labels[]", is("x"), `got "y"`},
		"an empty list":     {`{"rows":[]}`, "rows[].id", text, "not empty"},
		"null for a list":   {`{"rows":null}`, "rows[].id", text, "got null"},
		"an object instead": {`{"rows":{"id":"a"}}`, "rows[].id", text, "want a list"},
		"a list instead":    {`[{"id":"a"}]`, "id", text, "would be in an object"},
		"no rows at all":    {`{}`, "rows[].id", text, `missing "rows"`},
		"null, not empty":   {`{"warns":null}`, "warns", list, "want a list"},
	} {
		t.Run(name, func(t *testing.T) {
			var v any
			if err := json.Unmarshal([]byte(tc.answer), &v); err != nil {
				t.Fatal(err)
			}
			got := field{tc.path, tc.is}.problem(v)
			if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
				t.Errorf("problem = %q, want %q in it", got, tc.want)
			}
		})
	}
}

func brief(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 200 {
		return string(b[:200]) + "..."
	}
	return string(b)
}

// row is the object in the list v whose id is id.
func (e *env) row(v any, id string) any {
	e.Helper()
	l, _ := v.([]any)
	for _, r := range l {
		if m, ok := r.(map[string]any); ok && m["id"] == id {
			return r
		}
	}
	e.Fatalf("%s: field id: no entry has %q in %s", e.tool, id, brief(v))
	return nil
}
