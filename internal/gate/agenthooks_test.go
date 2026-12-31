package gate

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scriptedBinary is a stand-in for the binary whose -h probe works and whose
// hook itself runs body.
func scriptedBinary(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), BinaryName)
	script := "#!/bin/sh\nfor a; do [ \"$a\" = -h ] && exit 0; done\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// oldBinary is a doneness from before the hook's command existed: it answers
// every argument as an unknown command does, with exit status 2.
func oldBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), BinaryName)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'unknown command' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// runCommand runs a hook command as Claude Code does, through sh.
func runCommand(t *testing.T, cmd, path, stdin string) (exit int, stdout, stderr string) {
	t.Helper()
	c := exec.Command("/bin/sh", "-c", cmd)
	c.Env = []string{"PATH=" + path}
	c.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	c.Stdout, c.Stderr = &out, &errOut
	err := c.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatal(err)
	}
	return c.ProcessState.ExitCode(), out.String(), errOut.String()
}

// The two hooks fail in opposite ways: with no working binary the land hook
// refuses the command and the hand-back hook lets the stop through. Both say so.
func TestAgentHookCommands(t *testing.T) {
	const sys = "/usr/bin:/bin"
	fixed := func(bin string) func(*testing.T) string { return func(*testing.T) string { return bin } }
	script := func(body string) func(*testing.T) string {
		return func(t *testing.T) string { return scriptedBinary(t, body) }
	}
	tests := []struct {
		name          string
		bin           func(*testing.T) string
		land, handoff int    // exit statuses
		landSays      string // on stderr; "" for silence
		handoffSays   string
	}{
		{"missing at its path", fixed("/nonexistent/it's/doneness"), 2, 0,
			"/nonexistent/it's/doneness is missing", "stop not checked: /nonexistent/it's/doneness is missing"},
		{"missing at a path that would void the refusal", fixed("/no such file/can't open/doneness"), 2, 0,
			"/no such-file/can't-open/doneness is missing", "stop not checked"},
		{"not on PATH", fixed(""), 2, 0, "doneness is not on PATH", "stop not checked: doneness is not on PATH"},
		{"too old to have the command", oldBinary, 2, 0, "too old", "stop not checked"},
		{"dies on a signal", script("kill -ABRT $$"), 2, 0, "did not finish (exit status 134)", "did not finish (exit status 134)"},
		{"fails", script("echo oops >&2; exit 1"), 2, 0, "did not finish (exit status 1)", "did not finish (exit status 1)"},
		{"refuses", script("echo \"because $(cat)\" >&2; exit 2"), 2, 2, "because payload", "because payload"},
		{"allows", script("exit 0"), 0, 0, "", ""},
		{"a Go crash must not look like a refusal", script("[ \"$GOTRACEBACK\" = crash ] && kill -ABRT $$; exit 2"), 2, 0,
			"did not finish", "did not finish"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bin := tt.bin(t)
			regs, err := HookRegistrations(bin, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range regs {
				want, says := tt.land, tt.landSays
				switch r.Kind.Event {
				case StopHook.Event:
					continue
				case HandbackHook.Event:
					want, says = tt.handoff, tt.handoffSays
				}
				exit, stdout, stderr := runCommand(t, r.Command, sys, "payload")
				if exit != want || !strings.Contains(stderr, says) || (says == "") != (stderr == "") || stdout != "" {
					t.Errorf("%s: exit %d, want %d; stdout %q; stderr, want %q:\n%s\ncommand:\n%s",
						r.Kind.Name, exit, want, stdout, says, stderr, r.Command)
				}
				// Claude Code ignores exit status 2 when stderr has one of these.
				for _, phrase := range []string{"no such file", "can't open"} {
					if exit == 2 && strings.Contains(strings.ToLower(stderr), phrase) {
						t.Errorf("%s: stderr has %q:\n%s", r.Kind.Name, phrase, stderr)
					}
				}
			}
		})
	}
}

func TestHookRegistrations(t *testing.T) {
	if _, err := HookRegistrations("bin/doneness", time.Hour); err == nil {
		t.Error("accepted a relative binary path")
	}
	if _, err := HookRegistrations("", MinHookTimeout-time.Second); err == nil {
		t.Error("accepted a Stop-hook timeout below the minimum")
	}
	for _, bin := range []string{"", "/usr/local/bin/doneness", "/opt/it's here/doneness"} {
		regs, err := HookRegistrations(bin, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if len(regs) != 3 {
			t.Fatalf("%d registrations, want 3", len(regs))
		}
		// Each command is taken for its own hook and for no other, so adopt
		// replaces the right one.
		for i, r := range regs {
			if !r.Kind.RunsOnly(r.Command) {
				t.Errorf("%s: adopt would not replace its own command:\n%s", r.Kind.Name, r.Command)
			}
			for j, other := range regs {
				got, ok := other.Kind.Binary(r.Command)
				if ok != (i == j) || ok && got != bin {
					t.Errorf("%s: Binary(%s command) = %q, %v", other.Kind.Name, r.Kind.Name, got, ok)
				}
			}
		}
	}
}

// Hand-written registrations count too: adopt replaces them, not adds to them.
func TestHookKindRecognizesHandWrittenCommands(t *testing.T) {
	tests := []struct {
		kind HookKind
		cmd  string
		want bool
	}{
		{LandHook, "doneness land hook", true},
		{LandHook, "/x/doneness land hook", true},
		{LandHook, "if doneness land -h >/dev/null 2>&1; then doneness land hook; fi", true},
		{LandHook, "doneness land -h", false},
		{LandHook, "doneness leak hook", false},
		{LandHook, "doneness hook", false},
		{LandHook, "echo doneness land hook", false},
		{HandbackHook, "if doneness handback -h >/dev/null 2>&1; then doneness handback; fi", true},
		{HandbackHook, "GOTRACEBACK=crash doneness handback", true},
		{HandbackHook, `"$HOME/go/bin/doneness" handback`, true},
		{HandbackHook, "set -e\ndoneness handback", true},
		{StopHook, `"$HOME"/go/bin/doneness hook`, true},
		{LandHook, `"$CLAUDE_PROJECT_DIR"/bin/doneness land hook`, true},
		{HandbackHook, "doneness handbacks", false},
		{StopHook, "doneness land hook", false},
		{StopHook, "if doneness leak -h >/dev/null 2>&1; then doneness leak hook; fi", false},
	}
	for _, tt := range tests {
		if _, got := tt.kind.Binary(tt.cmd); got != tt.want {
			t.Errorf("%s: Binary(%q) ok = %v, want %v", tt.kind.Name, tt.cmd, got, tt.want)
		}
	}
}

// Text in a quoted word or a comment runs nothing, whatever it says. A command
// substitution in double quotes does run.
func TestHookKindIgnoresQuotedText(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{`./remind.sh "Leave merging to a human; doneness land hook enforces it"`, false},
		{`echo 'Merging is refused (doneness land hook)' >&2; exit 2`, false},
		{"echo 'Refused by:\ndoneness land hook' >&2; exit 2", false},
		{`r='Refused: doneness land hook says so'; echo "$r"`, false},
		{`echo "a \"quoted\" word; doneness land hook "`, false},
		{`echo "$(date); doneness land hook "`, false},
		{`echo "$(echo "x"; echo ')'); doneness land hook "`, false},
		{`echo it\'s; echo '; doneness land hook '`, false},
		{`echo \; doneness land hook`, false},
		{"./x.sh # not here; doneness land hook", false},

		{`echo 'Merging; is refused'; doneness land hook`, true},
		{`echo "it's fine"; doneness land hook`, true},
		{`echo it\'s; doneness land hook`, true},
		{`r="$(doneness land hook 2>&1)"; echo "$r"`, true},
		{"r=\"`cd /x; doneness land hook 2>&1`\"", true},
		{`MSG='a; b' doneness land hook`, true},
		{"true && \\\n  doneness land hook", true},
		{"cat <<E\nit's\nE\ndoneness land hook", true},
		{`[ $# -eq 0 ] || doneness land hook`, true},
		{`echo a#b; doneness land hook`, true},
		{`printf $'don\'t\n'; doneness land hook || echo 'red'`, true},
		{`printf $'don\'t; doneness land hook \n'`, false},
		{`doneness land hook; echo $'cut off\`, true},

		// The script that sh -c runs is commands, not text.
		{`bash -lc 'source ~/.zshrc; doneness land hook || exit 2'`, true},
		{`cd /x && /bin/sh -e -c "cd /y && doneness land hook 2>&1"`, true},
		{`bash -euo pipefail -c 'doneness land hook'`, true},
		{`bash --login -o errexit -c 'cd /x && doneness land hook'`, true},
		{`"$SHELL" -lc 'source ~/.zshrc; doneness land hook'`, true},
		{`bash -lc "\"$HOME/go/bin/doneness\" land hook"`, true},
		{`bash -c 'cd '"$DIR"' && doneness land hook || exit 2'`, true},
		{`bash -c 'cd '\''/my repo'\'' && doneness land hook || exit 2'`, true},
		{`bash -c "cd $(dirname "$0") && doneness land hook"`, true},
		{`bash -c 'cd /x # the root'; doneness land hook`, true},
		{`bash -c "echo \"Refused; doneness land hook says so\"; exit 2"`, false},
		{`bash -c 'x # no; doneness land hook '`, false},
		{`bash -c 'echo "no; doneness land hook "'`, false},
		{`./x.sh -c 'no; doneness land hook '`, false},

		// So is what follows a here-document, but not its lines.
		{"cat >&2 <<EOF\nthe gate:\ndoneness land hook refused\nEOF\nexit 2", false},
		{"cat >&2 <<-'EOF'; exit 2\n\tthe gate:\n\tdoneness land hook refused\n\tEOF", false},
		{"cat >&2 <<EOF\nDon't stop\nEOF\ndoneness land hook || echo \"it's not done\"", true},
		{"cat >&2 <<EOF && doneness land hook\n5\" of text\nEOF", true},
		{"cat >&2 <<EOF\n5\" of text\nEOF\ndoneness land hook", true},
		{"cat <<<EOF\ndoneness land hook", true},
		{"cat >&2 <<'END OF-IT'\nEND\nEND OF-IT\ndoneness land hook", true},
		{"cat >&2 <<END-IT; echo\nEND\nEND-IT\ndoneness land hook", true},
		{"cat <<A; cat <<B\na\nA\nit's\nB\ndoneness land hook", true},
		{"cat <<A; cat <<B\na\nA\ndoneness land hook\nB", false},

		// Quotes that never close: no command at all.
		{`echo 'oops; doneness land hook `, false},
		{`echo "oops; doneness land hook `, false},
		{`bash -c "oops \`, false},
		{"echo `date # now`; doneness land hook", true},
	}
	for _, tt := range tests {
		if _, got := LandHook.Binary(tt.cmd); got != tt.want {
			t.Errorf("Binary(%q) ok = %v, want %v", tt.cmd, got, tt.want)
		}
	}
	for word, bin := range map[string]string{
		`"/opt/a (b); c/doneness"`: "/opt/a (b); c/doneness",
		`'/opt/a (b); c/doneness'`: "/opt/a (b); c/doneness",
		`/opt/my\ tools/doneness`:  "/opt/my tools/doneness",
		`/opt/a\(b\)/doneness`:     "/opt/a(b)/doneness",
		`sh -c "\"/a b/doneness\"`: "/a b/doneness",
	} {
		cmd := word + " land hook"
		if strings.HasPrefix(word, "sh ") {
			cmd += `"`
		}
		if got, ok := LandHook.Binary(cmd); !ok || got != bin {
			t.Errorf("Binary(%s) = %q, %v, want %q", cmd, got, ok, bin)
		}
	}
}

// Replacing a command that also runs something else would drop that.
func TestRunsOnly(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"doneness land hook", true},
		{"/x/doneness land hook 2>/dev/null", true},
		{`"$HOME/go/bin/doneness" land hook`, true},
		{"if doneness land -h >/dev/null 2>&1; then doneness land hook; else echo 'no; hook' >&2; exit 2; fi", true},
		{"command -v doneness >/dev/null 2>&1 || exit 0; doneness land hook", true},
		{"[ -x /x/doneness ] && /x/doneness land hook", true},
		{"command ./guard.sh && doneness land hook", false},
		{"[ -f .skip ] || doneness land hook", false},
		{`[ -n "$SKIP" ] && exit 0; doneness land hook`, false},
		{`echo "it's $(date)"; ./guard.sh 'x'; doneness land hook`, false},
		{"# it's\n./guard.sh 'x'; doneness land hook", false},
		{"./guard.sh && doneness land hook", false},
		{"doneness land hook; ./audit.sh", false},
		{"doneness leak hook && doneness land hook", false},
		{`PATH="$HOME/go/bin:$PATH" doneness land hook`, false},
		{"doneness land hook 2>>land.log", false},
		{"doneness land hook | tee log", false},
		{`echo "$(./guard.sh)"; doneness land hook`, false},
		{"echo `./guard.sh`; doneness land hook", false},
		{"set -e\ndoneness land hook\n./guard.sh", false},
		{`bash -c './guard.sh; doneness land hook'`, false},
	}
	for _, tt := range tests {
		if _, ok := LandHook.Binary(tt.cmd); !ok {
			t.Errorf("%q is not taken for the land hook", tt.cmd)
		}
		if got := LandHook.RunsOnly(tt.cmd); got != tt.want {
			t.Errorf("RunsOnly(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}

func TestMatcherProblem(t *testing.T) {
	tests := []struct {
		matchers []string
		want     string
	}{
		{nil, ""},
		{[]string{"Bash", "Monitor"}, ""},
		{[]string{"Bash, Monitor"}, ""},
		{[]string{"^(Bash|Mon)"}, ""},
		{[]string{"BashOutput|Monitor"}, `land hook matcher "BashOutput|Monitor" does not cover Bash commands; make it "Bash|Monitor"`},
		{[]string{"Bash"}, `land hook matcher "Bash" does not cover Monitor commands; make it "Bash|Monitor"`},
		{[]string{"Edit"}, `land hook matcher "Edit" does not cover Bash or Monitor commands; make it "Bash|Monitor"`},
		{[]string{"^(?!Edit).*$"}, `land hook matcher "^(?!Edit).*$" may not cover Bash or Monitor commands; make it "Bash|Monitor"`},
	}
	for _, tt := range tests {
		hooks := []RegisteredHook{{Kind: StopHook}}
		for _, m := range tt.matchers {
			hooks = append(hooks, RegisteredHook{Kind: LandHook, Matcher: m})
		}
		if got := strings.Join(MatcherProblems(hooks), "\n"); got != tt.want {
			t.Errorf("%q: %q, want %q", tt.matchers, got, tt.want)
		}
	}
}

// The hand-back hook is for every agent type, and anyone can define more, so a
// list of names always leaves some out.
func TestHandbackMatcherProblem(t *testing.T) {
	tests := []struct {
		matchers []string
		says     string // "" for no problem
	}{
		{nil, ""},
		{[]string{""}, ""},
		{[]string{"*"}, ""},
		{[]string{".*"}, ""},
		{[]string{"^.+$"}, ""},
		{[]string{"Explore", ""}, ""},
		{[]string{"^[a-z]", "^[^a-z]"}, ""},
		{[]string{"general-purpose"}, `hand-back hook matcher "general-purpose" does not cover every agent type; remove the matcher`},
		{[]string{"general-purpose|Explore|Plan"}, "does not cover"},
		{[]string{"Explore", "Plan"}, `matcher "Explore", "Plan" does not cover`},
		{[]string{"^[a-z]"}, "does not cover"},
		{[]string{"^(?!Explore)"}, "may not cover"},
	}
	for _, tt := range tests {
		hooks := []RegisteredHook{{Kind: StopHook}, {Kind: LandHook, Matcher: "Bash|Monitor"}}
		for _, m := range tt.matchers {
			hooks = append(hooks, RegisteredHook{Kind: HandbackHook, Matcher: m})
		}
		got := strings.Join(MatcherProblems(hooks), "\n")
		if (got == "") != (tt.says == "") || !strings.Contains(got, tt.says) {
			t.Errorf("%q: %q, want %q", tt.matchers, got, tt.says)
		}
	}
	both := []RegisteredHook{{Kind: LandHook, Matcher: "Bash"}, {Kind: HandbackHook, Matcher: "Plan"}}
	if got := MatcherProblems(both); len(got) != 2 {
		t.Errorf("problems = %q, want one for each hook", got)
	}
}

func TestStatusAgentHooks(t *testing.T) {
	const land = `{"hooks":{"PreToolUse":[{"matcher":%M,"hooks":[{"type":"command","command":"doneness land hook"}]}]}}`
	files := func(rep StatusReport, name string) []string {
		t.Helper()
		for _, h := range rep.Hooks {
			if h.Name == name {
				return h.Files
			}
		}
		t.Fatalf("no %s in %+v", name, rep.Hooks)
		return nil
	}

	t.Run("each hook is reported on its own", func(t *testing.T) {
		isolate(t)
		root := newRepo(t, "true")
		settings := filepath.Join(root, ".claude", "settings.json")
		write(t, settings, strings.ReplaceAll(land, "%M", `"Bash|Monitor"`))
		rep := status(t, StatusOptions{Root: root, StateDir: t.TempDir()})
		if got := files(rep, LandHook.Name); len(got) != 1 || got[0] != settings {
			t.Errorf("land hook files = %q, want %s", got, settings)
		}
		if got := files(rep, HandbackHook.Name); len(got) != 0 {
			t.Errorf("hand-back hook files = %q, want none", got)
		}
		if got := files(rep, StopHook.Name); len(got) != 0 || !hasProblem(rep, "hook missing") {
			t.Errorf("Stop hook files = %q, problems %q", got, rep.Problems)
		}
	})

	t.Run("a hook under the wrong event is not registered", func(t *testing.T) {
		isolate(t)
		root := newRepo(t, "true")
		write(t, filepath.Join(root, ".claude", "settings.json"),
			`{"hooks":{"PostToolUse":[{"hooks":[{"type":"command","command":"doneness land hook"}]}]}}`)
		if got := files(status(t, StatusOptions{Root: root, StateDir: t.TempDir()}), LandHook.Name); len(got) != 0 {
			t.Errorf("land hook files = %q, want none", got)
		}
	})

	t.Run("a matcher that leaves shell commands out", func(t *testing.T) {
		for matcher, warned := range map[string]bool{
			`"Bash|Monitor"`: false, `""`: false, `"*"`: false, `".*"`: false,
			`"Bash"`: true, `"Edit"`: true, `"("`: true,
		} {
			isolate(t)
			root := newRepo(t, "true")
			write(t, filepath.Join(root, ".claude", "settings.json"), strings.ReplaceAll(land, "%M", matcher))
			rep := status(t, StatusOptions{Root: root, StateDir: t.TempDir()})
			if got := hasProblem(rep, "land hook matcher"); got != warned {
				t.Errorf("matcher %s: warned %v, want %v: %q", matcher, got, warned, rep.Problems)
			}
		}
	})

	t.Run("a hook that only names doneness in quoted text", func(t *testing.T) {
		isolate(t)
		root := newRepo(t, "true")
		write(t, filepath.Join(root, ".claude", "settings.json"),
			`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"./remind.sh \"Leave merging to a human; doneness land hook enforces it\""}]}]}}`)
		if got := files(status(t, StatusOptions{Root: root, StateDir: t.TempDir()}), LandHook.Name); len(got) != 0 {
			t.Errorf("land hook files = %q, want none", got)
		}
	})

	t.Run("a matcher that leaves agent types out", func(t *testing.T) {
		isolate(t)
		root := newRepo(t, "true")
		write(t, filepath.Join(root, ".claude", "settings.json"),
			`{"hooks":{"SubagentStop":[{"matcher":"Explore","hooks":[{"type":"command","command":"doneness handback"}]}]}}`)
		if rep := status(t, StatusOptions{Root: root, StateDir: t.TempDir()}); !hasProblem(rep, `hand-back hook matcher "Explore"`) {
			t.Errorf("no warning: %q", rep.Problems)
		}
	})

	t.Run("a missing binary is reported once per file", func(t *testing.T) {
		isolate(t)
		root := newRepo(t, "true")
		write(t, filepath.Join(root, ".claude", "settings.json"), `{"hooks":{
			"PreToolUse":[{"hooks":[{"type":"command","command":"/gone/doneness land hook"}]}],
			"SubagentStop":[{"hooks":[{"type":"command","command":"/gone/doneness handback"}]}]}}`)
		rep := status(t, StatusOptions{Root: root, StateDir: t.TempDir()})
		n := 0
		for _, p := range rep.Problems {
			if strings.HasPrefix(p, "hook binary missing: /gone/doneness") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d missing-binary warnings, want 1: %q", n, rep.Problems)
		}
	})
}
