package gate

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// HookKind is one of the Claude Code hooks that adopt and new register.
type HookKind struct {
	Name       string // for people, e.g. "land hook"
	Event      string // the Claude Code event it is registered under
	Matcher    string // the tools it runs for; "" where the event takes none
	subcommand string
	command    *regexp.Regexp
}

// The three hooks, each recognized by the subcommand it runs.
var (
	StopHook     = newHookKind("Stop hook", "Stop", "", "hook")
	LandHook     = newHookKind("land hook", "PreToolUse", "Bash|Monitor", "land hook")
	HandbackHook = newHookKind("hand-back hook", "SubagentStop", "", "handback")
)

var hookKinds = []HookKind{StopHook, LandHook, HandbackHook}

// newHookKind compiles the pattern for a run of the binary's subcommand at the
// start of a shell command or after a command separator, past words such as
// `then` and variable assignments. The pattern captures the binary: BinaryName on
// PATH, or any path (quoted or bare) whose last element is BinaryName.
func newHookKind(name, event, matcher, subcommand string) HookKind {
	return HookKind{Name: name, Event: event, Matcher: matcher, subcommand: subcommand, command: regexp.MustCompile(
		`(?:^|[;&|({\n]\s*)(?:(?:if|then|else|elif|exec|!)\s+)*(?:[A-Za-z_]\w*=[^\s;&|()]*\s+)*` +
			`('(?:[^']|'\\'')*/` + BinaryName + `'|"[^"]*/` + BinaryName + `"|(?:(?:[^\s;&|()"']|"[^"]*")*/)?` + BinaryName + `)\s+` +
			strings.ReplaceAll(subcommand, " ", `\s+`) + `(?:[\s;&|)]|$)`)}
}

// Binary returns the binary with which cmd runs this hook: a path, or "" when it
// looks BinaryName up on PATH. ok is false when cmd does not run this hook, or
// only names it in text, such as a message.
func (k HookKind) Binary(cmd string) (path string, ok bool) {
	cmd = strings.TrimSpace(cmd)
	masked, scripts := maskText(cmd)
	m := k.command.FindStringSubmatchIndex(masked)
	if m == nil {
		for _, s := range scripts {
			if path, ok := k.Binary(s); ok {
				return path, true
			}
		}
		return "", false
	}
	bin := cmd[m[2]:m[3]]
	if bin[0] == '\'' {
		bin = strings.ReplaceAll(bin[1:len(bin)-1], `'\''`, "'")
	} else {
		bin = strings.ReplaceAll(bin, `"`, "") // "$HOME"/bin/doneness, or all of it quoted
		bin = escapedRE.ReplaceAllString(bin, "$1")
	}
	if bin == BinaryName {
		return "", true
	}
	return bin, true
}

var (
	escapedRE = regexp.MustCompile(`\\(.)`)
	// scriptRE matches up to the script that `sh -c` runs.
	scriptRE = regexp.MustCompile(`(?:(?:^|[\s;&|(/])(?:ba|da|k|z)?sh|\$\{?SHELL\}?"?)(?:\s+--?[\w-]+(?:\s+\w+)?)*\s+-\w*c\s+$`)
	// hereDocRE matches the start of a here-document and captures its last line,
	// in one of three groups.
	hereDocRE = regexp.MustCompile(`^<<-?[ \t]*(?:'([^'\n]+)'|"([^"\n]+)"|\\?([A-Za-z_][^\s;&|()<>]*))`)
)

// shellWord returns the word that s starts with as the shell passes it on,
// unquoted but with nothing expanded, and its length in s.
func shellWord(s string) (word string, length int) {
	var w strings.Builder
	quote, i := byte(0), 0
	for ; i < len(s); i++ {
		switch c := s[i]; {
		case quote == 0 && strings.IndexByte(" \t\n;&|()<>", c) >= 0:
			return w.String(), i
		case c == '\\' && quote != '\'' && i+1 < len(s):
			i++
			if quote != 0 && strings.IndexByte("$`\"\\\n", s[i]) < 0 {
				w.WriteByte(c)
			}
			if s[i] != '\n' {
				w.WriteByte(s[i])
			}
		case c == quote:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		default:
			w.WriteByte(c)
		}
	}
	return w.String(), i
}

// maskText returns cmd, at the same length, with an x for each blank and
// separator that is only text to the shell: escaped, in quotes, in a comment or
// in a here-document. What is left of them ends a word or a command. A command
// substitution runs, so it is read as commands even in double quotes; there the
// lone ")" of a `case` pattern passes for its end. The quoted scripts that `sh -c`
// runs are masked too, and returned as that shell reads them.
func maskText(cmd string) (masked string, scripts []string) {
	b := []byte(cmd)
	var hereDocs []string // the last lines of those that start after this line
	mask := func(from, to int) {
		for i := from; i < to; i++ {
			if strings.IndexByte(" \t\r\n;&|(){}", b[i]) >= 0 {
				b[i] = 'x'
			}
		}
	}
	// Both read from i to an unquoted end, and return its index or len(cmd).
	var commands, doubleQuoted func(i int, end byte) int
	commands = func(i int, end byte) int {
		for depth := 0; i < len(cmd); i++ {
			switch c := cmd[i]; {
			case c == end && depth <= 0:
				return i
			case c == '(':
				depth++
			case c == ')':
				depth--
			case c == '\\' && i+1 < len(cmd):
				if i++; cmd[i] == '\n' { // the command goes on in the next line
					b[i-1], b[i] = ' ', ' '
				} else {
					mask(i, i+1)
				}
			case (c == '\'' || c == '"') && scriptRE.MatchString(cmd[:i]):
				script, n := shellWord(cmd[i:])
				scripts = append(scripts, script)
				mask(i, i+n)
				i += n - 1
			case strings.HasPrefix(cmd[i:], "$'"): // a backslash escapes in this one
				from := i
				for i += 2; i < len(cmd) && cmd[i] != '\''; i++ {
					if cmd[i] == '\\' {
						i++
					}
				}
				mask(from, min(i, len(cmd)))
			case c == '\'':
				n := strings.IndexByte(cmd[i+1:], c)
				if n < 0 { // no command at all
					n = len(cmd) - i - 1
				}
				mask(i+1, i+1+n)
				i += 1 + n
			case c == '"':
				i = doubleQuoted(i+1, c)
			case c == '`':
				i = commands(i+1, c)
			case strings.HasPrefix(cmd[i:], "<<<"): // a word, not a here-document
				i += 2
			case c == '<':
				if m := hereDocRE.FindStringSubmatch(cmd[i:]); m != nil {
					hereDocs = append(hereDocs, m[1]+m[2]+m[3])
					i++
				}
			case c == '\n' && len(hereDocs) > 0:
				for _, last := range hereDocs {
					for line := ""; i < len(cmd) && strings.TrimLeft(line, "\t") != last; {
						line, _, _ = strings.Cut(cmd[i+1:], "\n")
						mask(i+1, i+1+len(line))
						i += 1 + len(line)
					}
				}
				hereDocs = nil
				i-- // back to before the line break that ends the last one
			case c == '#' && (i == 0 || strings.IndexByte(" \t\n;&|()", cmd[i-1]) >= 0):
				stop := "\n"
				if end == '`' { // ends the substitution in a comment too
					stop += "`"
				}
				n := strings.IndexAny(cmd[i:], stop)
				if n < 0 {
					n = len(cmd) - i
				}
				mask(i, i+n)
				i += n - 1
			}
		}
		return i
	}
	doubleQuoted = func(i int, end byte) int {
		for ; i < len(cmd); i++ {
			switch c := cmd[i]; {
			case c == end:
				return i
			case c == '\\' && i+1 < len(cmd):
				b[i], b[i+1] = 'x', 'x'
				i++
			case c == '`':
				i = commands(i+1, c)
			case strings.HasPrefix(cmd[i:], "$("):
				i = commands(i+2, ')')
			default:
				mask(i, i+1)
			}
		}
		return i
	}
	commands(0, 0)
	return string(b), scripts
}

var (
	// quotedRE is a quoted shell word that runs nothing: a double-quoted one
	// may expand variables, but not a command. Its last alternative takes any
	// other double quote, so that no match starts inside a word it cannot read.
	quotedRE   = regexp.MustCompile("'(?:[^']|'\\\\'')*'|\"(?:[^\"$`\\\\]|\\$\\w+|\\$\\{\\w+\\})*\"|\"")
	discardRE  = regexp.MustCompile(`\d*>(?:&\d|\s*/dev/null)`)
	ownVarRE   = regexp.MustCompile(`^(?:GOTRACEBACK|r|s)=`)
	shellWords = []string{"if", "then", "else", "elif", "fi", "exec", "!"}
	// harmlessRE is what the guard around a hook is made of, quoted words
	// replaced. Any other test is a condition of the user's own.
	harmlessRE = regexp.MustCompile(`^(?:(?:echo|exit|printf|true)(?: |$)|command -v ` + BinaryName + `$|\[ (?:-x (?:\S*/)?` + BinaryName + `|\$s -\w+ \d|-n \$r) \]$)`)
)

// RunsOnly reports whether a command that runs this hook runs nothing else that
// replacing it would lose: another program, another doneness hook, a variable it
// sets, a file it writes. In doubt it says false.
func (k HookKind) RunsOnly(cmd string) bool {
	cmd = quotedRE.ReplaceAllStringFunc(cmd, func(q string) string {
		switch {
		case q == `"`:
			return q
		case q == `"$r"`: // the generated commands test it
			return "$r"
		case strings.HasSuffix(q[:len(q)-1], "/"+BinaryName):
			return BinaryName
		}
		return "quoted"
	})
	cmd = discardRE.ReplaceAllString(cmd, " ")
	if strings.ContainsAny(cmd, `<>"'\#`) { // a file, a comment or quoting it cannot read
		return false
	}
	first, _, _ := strings.Cut(k.subcommand, " ")
	for part := range strings.FieldsFuncSeq(cmd, func(r rune) bool { return strings.ContainsRune(";&|(){}`\n", r) }) {
		words := strings.Fields(part)
		for len(words) > 0 && (slices.Contains(shellWords, words[0]) || ownVarRE.MatchString(words[0])) {
			words = words[1:]
		}
		switch {
		case len(words) == 0 || harmlessRE.MatchString(strings.Join(words, " ")):
		case words[0] != BinaryName && !strings.HasSuffix(words[0], "/"+BinaryName),
			len(words) < 2 || words[1] != first:
			return false
		}
	}
	return true
}

// agentHookTimeout is the "timeout" of the land and hand-back hooks. Both give
// up on their own well before it, after 20 seconds.
const agentHookTimeout = 60 * time.Second

// HookRegistration is a hook as it goes into a settings file.
type HookRegistration struct {
	Kind    HookKind
	Command string
	Timeout time.Duration
}

// HookRegistrations returns every hook a repository gets. bin is as for
// HookCommand, and stopTimeout is the Stop hook's timeout.
func HookRegistrations(bin string, stopTimeout time.Duration) ([]HookRegistration, error) {
	stop, err := HookCommand(bin, stopTimeout)
	if err != nil {
		return nil, err
	}
	return []HookRegistration{
		{Kind: StopHook, Command: stop, Timeout: stopTimeout},
		{Kind: LandHook, Command: landHookCommand(bin), Timeout: agentHookTimeout},
		{Kind: HandbackHook, Command: handbackHookCommand(bin), Timeout: agentHookTimeout},
	}, nil
}

// landHookCommand fails closed: unless the hook ran and allowed the command, it
// exits 2, which refuses it, with the reason on stderr. The -h probe tells a
// binary that is missing or too old from one that refuses. GOTRACEBACK=crash
// makes a Go panic die on a signal, not exit with the 2 of a refusal.
func landHookCommand(bin string) string {
	invoke, missing := invocation(bin)
	fix := "install doneness from a terminal"
	if bin != "" {
		fix += " and run `doneness adopt --apply` there" // an install elsewhere leaves bin missing
	}
	return fmt.Sprintf(`if %[1]s land -h >/dev/null 2>&1; then r=$(GOTRACEBACK=crash %[1]s land hook 2>&1); s=$?; `+
		`if [ $s -eq 0 ]; then exit 0; fi; `+
		`if [ $s -ne 2 ]; then r="doneness land hook did not finish (exit status $s), so this command is refused. `+
		`Try it once more; if it is refused again, stop and tell the user."; fi; `+
		`else r=%[2]s; fi; printf '%%s\n' "$r" >&2; exit 2`,
		invoke, shellQuote(RefusalText("doneness land hook cannot run, so this command is refused: "+missing+". Stop and tell the user, who can "+
			fix+", or remove the hook from this repository's Claude Code settings.")))
}

// handbackHookCommand fails open: it refuses a stop (exit 2) only when the hook
// ran and refused it. Anything else lets the stop through with a note, since a
// refusal that nothing can clear would trap the agent.
func handbackHookCommand(bin string) string {
	invoke, missing := invocation(bin)
	return fmt.Sprintf(`if %[1]s handback -h >/dev/null 2>&1; then r=$(GOTRACEBACK=crash %[1]s handback 2>&1); s=$?; `+
		`if [ $s -ne 0 ] && [ $s -ne 2 ]; then r="doneness handback: stop not checked: the hook did not finish (exit status $s)"; s=0; fi; `+
		`else r=%[2]s; s=0; fi; if [ -n "$r" ]; then printf '%%s\n' "$r" >&2; fi; exit $s`,
		invoke, shellQuote("doneness handback: stop not checked: "+missing))
}

// invocation is the shell word that runs the binary, and what to say when it
// does not have the hook's command.
func invocation(bin string) (word, missing string) {
	if bin == "" {
		return BinaryName, BinaryName + " is not on PATH, or is too old to have this hook"
	}
	return shellQuote(bin), bin + " is missing, or is too old to have this hook"
}

// missingScript matches what makes Claude Code ignore exit status 2: with either
// phrase on stderr, it takes the hook for a script that a shell could not find.
var missingScript = regexp.MustCompile(`(?i)(no such) (file)|(can't) (open)`)

// RefusalText is s in a form that Claude Code accepts as the reason of a hook's
// refusal. A path, a commit subject or git's own words can hold a phrase that
// would make it ignore the refusal.
func RefusalText(s string) string {
	return missingScript.ReplaceAllString(s, "$1$3-$2$4")
}

// RegisteredHook is one of the hooks, found in a settings file.
type RegisteredHook struct {
	Kind    HookKind
	Matcher string
	Command string
	Binary  string // the path it runs, or "" for a PATH lookup
}

// ReadHooks returns the hooks that a Claude Code settings file registers.
func ReadHooks(settings []byte) ([]RegisteredHook, error) {
	var s struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(settings, &s); err != nil {
		return nil, err
	}
	var found []RegisteredHook
	for _, k := range hookKinds {
		raw, ok := s.Hooks[k.Event]
		if !ok {
			continue
		}
		var groups []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal(raw, &groups); err != nil {
			return nil, fmt.Errorf("%s hooks: %w", k.Event, err)
		}
		for _, g := range groups {
			for _, h := range g.Hooks {
				if h.Type != "command" {
					continue
				}
				if bin, ok := k.Binary(h.Command); ok {
					found = append(found, RegisteredHook{Kind: k, Matcher: g.Matcher, Command: h.Command, Binary: bin})
				}
			}
		}
	}
	return found, nil
}

var plainMatcher = regexp.MustCompile(`^[\w\s,|-]+$`)

// matches reports whether Claude Code runs a hook with this matcher for name, a
// tool or an agent type: a matcher of plain characters is a list of exact names,
// and any other an unanchored regular expression. That is JavaScript's, which can
// hold what Go's cannot: then err is not nil.
func matches(matcher, name string) (bool, error) {
	if matcher == "" || matcher == "*" {
		return true, nil
	}
	if plainMatcher.MatchString(matcher) {
		for listed := range strings.FieldsFuncSeq(matcher, func(r rune) bool { return r == '|' || r == ',' }) {
			if strings.TrimSpace(listed) == name {
				return true, nil
			}
		}
		return false, nil
	}
	return regexp.MatchString(matcher, name)
}

// agentTypes stand for every agent type there is. Anyone can define more, so
// beside Claude Code's own they hold names of other shapes, which only a matcher
// that takes any name matches.
var agentTypes = []string{"general-purpose", "Explore", "Plan", "a", "Z", "0", "my-plugin:reviewer"}

// MatcherProblems says what the land and hand-back hooks' matchers in one
// settings file leave out, those of one hook taken together.
func MatcherProblems(hooks []RegisteredHook) (problems []string) {
	if matchers, says, missing := uncovered(hooks, LandHook, strings.Split(LandHook.Matcher, "|")); len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("land hook matcher %s %s %s commands; make it %q", matchers, says, strings.Join(missing, " or "), LandHook.Matcher))
	}
	if matchers, says, missing := uncovered(hooks, HandbackHook, agentTypes); len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("hand-back hook matcher %s %s every agent type; remove the matcher", matchers, says))
	}
	return problems
}

// uncovered returns the names that no matcher of the hook k in hooks matches,
// with those matchers and a verb for the report. A hook that is not there leaves
// nothing out.
func uncovered(hooks []RegisteredHook, k HookKind, names []string) (matchers, says string, missing []string) {
	var list []string
	covered := map[string]bool{}
	says = "does not cover"
	for _, h := range hooks {
		if h.Kind.Name != k.Name {
			continue
		}
		list = append(list, fmt.Sprintf("%q", h.Matcher))
		for _, name := range names {
			ok, err := matches(h.Matcher, name)
			covered[name] = covered[name] || ok
			if err != nil {
				says = "may not cover"
			}
		}
	}
	if len(list) == 0 {
		return "", "", nil
	}
	for _, name := range names {
		if !covered[name] {
			missing = append(missing, name)
		}
	}
	return strings.Join(list, ", "), says, missing
}
