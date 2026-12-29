// Package land is the land hook: a Claude Code PreToolUse hook that keeps the
// merge with a human. It reads a shell command and refuses one that merges a
// pull or merge request, arms auto-merge, pushes to the target branch or skips
// the commit and push hooks. It also refuses a commit of a tree that has no
// passing receipt, or no review where the repository asks for one. It stops
// mistakes, not a determined bypass: the README lists the command shapes it does
// not read.
package land

import (
	"context"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/leak"
)

// Why a command is refused, and what to do instead.
const (
	reasonMerge = "it merges a pull or merge request, or arms auto-merge. Here a human merges: " +
		"leave the request open and report its URL"
	reasonNoVerify = "--no-verify (-n on a commit) skips the commit and push hooks. Run it without that flag, " +
		"and if a hook refuses, fix what it names"
	reasonUnread = "this hook cannot read all of it: a variable, an unquoted $(...), an unclosed quote or input from " +
		"another command stands where it decides what git, gh or glab does. Write that part out as plain text. " +
		"If the command only mentions one of them, put that text in a file"
	reasonWhere = "this hook cannot tell which repository it pushes from. Run the push from the work tree, or after " +
		"a plain `cd <dir> &&`"
	reasonAlone = "another part of it may change the branch or the push settings first. Run the push as its own command, " +
		"without git -c"
)

// shellTools are the Claude Code tools that run a shell command.
var shellTools = []string{"Bash", "Monitor"}

// Check reads a PreToolUse payload and returns why its command is refused, or
// "" to let it run. It fails closed: a payload it cannot read is refused, and
// so is a command it cannot read that names git, gh or glab.
func Check(ctx context.Context, payload io.Reader) string {
	call, err := leak.ReadToolCall(payload)
	if err != nil || call.ToolName == "" {
		return "this hook cannot read the payload Claude Code sent it. Stop and tell the user"
	}
	if !slices.Contains(shellTools, call.ToolName) {
		return ""
	}
	line := call.ToolInput.Command
	if line == "" && call.ToolInput.WS.URL != "" {
		return "" // a Monitor call that opens a WebSocket and runs nothing
	}
	if line == "" {
		return "the payload holds no command, so this hook cannot read what would run. Stop and tell the user"
	}
	plain := strings.NewReplacer("\\\n", "", `\`, "", `'`, "", `"`, "").Replace(line)
	if !toolRE.MatchString(plain) {
		return ""
	}
	cmds, ok := leak.ReadCommands(line)
	if !ok {
		return reasonUnread
	}
	h := &hook{ctx: ctx, dir: call.Cwd, heads: map[string]*heads{}, mergeText: mergeTextRE.MatchString(plain), uneven: uneven(cmds)}
	for i, c := range cmds {
		h.join(c.Join)
		h.status(c)
		if !h.uneven {
			h.group(c.Words)
		}
		h.toplevelNext = i+1 < len(cmds) && slices.EqualFunc(cmds[i+1].Words, strings.Fields(toplevel),
			func(w leak.Word, want string) bool { return w.Text == want })
		h.writes = h.writes || c.Wrote
		if reason := h.command(c); reason != "" {
			return reason
		}
		h.writes = h.writes || c.Writes
	}
	return ""
}

var (
	toolRE = regexp.MustCompile(`(?i)(?:^|[^\w.-])(?:git|gh|glab)(?:$|[^\w-])`)
	// builtNameRE is a command name the shell builds from a tool's own name:
	// "$(command -v git)".
	builtNameRE = regexp.MustCompile("(git|gh|glab)[)`}'\"\\\\\\s]*$")
	// movesRepoRE is a variable that points git at another repository or config.
	movesRepoRE = regexp.MustCompile(`^GIT_(?:DIR|WORK_TREE|COMMON_DIR|INDEX_FILE|NAMESPACE|CONFIG\w*)=`)
	// mergeTextRE is text that merges when it stands in a host command. It is
	// looked for in the whole line where the reader lost part of one.
	mergeTextRE = regexp.MustCompile(`/merges?\b|merge_trains|--auto-merge`)
)

// hook is the state of one command line as it is read from left to right.
type hook struct {
	ctx context.Context
	dir string // where the next command runs, "" when not known
	// heads holds what earlier commands on the line did to the checked-out
	// branch, by work tree: git itself still reports the old one.
	heads       map[string]*heads
	groups      []group // those the next command runs in, innermost last
	uneven      bool    // some group does not end as it began, so only subshells are counted
	split       bool    // an unquoted substitution cuts the last command short
	resumes     bool    // the next command is the rest of one cut short
	negated     bool    // a ! turns the command's status around
	configMoved bool    // an earlier command wrote push settings
	mergeText   bool    // the line holds mergeTextRE
	// toplevelNext says that the next command prints the work tree's root.
	toplevelNext bool
	// What the line does to the tree a commit takes, before it.
	changed string       // the first command that may change the files or the index, "" for none
	writes  bool         // some output went to a file
	staged  []gate.Stage // what each git add stages
}

// group is an open subshell, brace group, loop, if or case.
type group struct {
	open    string // the (, backtick or word that opened it
	dir     string // where to go back to after a subshell
	splits  bool   // it is a substitution, with the rest of a command after it
	negated bool   // a ! stands before it
}

// groupWords are the words that open a group, by the one that ends it.
var groupWords = map[string][]string{
	"}": {"{"}, "fi": {"if"}, "done": {"for", "while", "until", "select"}, "esac": {"case"},
}

// leadRE is a word that may stand before a command and passes its status on.
var leadRE = regexp.MustCompile(`^(?:[{}]|if|while|until|then|do|else|elif|time)$`)

// sepRE is one separator, with the newlines that may follow it and mean nothing.
var sepRE = regexp.MustCompile("&&\n*|\\|[|&]?\n*|[^&|]|&")

// join takes in the separators before the next command. Each may let what
// follows run although a branch switch before it failed.
func (h *hook) join(seps string) {
	h.resumes = false
	for i, sep := range sepRE.FindAllString(seps, -1) {
		n, splits := len(h.groups), h.resumes || i == 0 && h.split
		h.resumes = false
		switch {
		case sep == ")" && n > 0 && h.groups[n-1].open == "case": // it ends a pattern
		case sep == ")", sep == "`" && n > 0 && h.groups[n-1].open == "`":
			for i := n - 1; i >= 0; i-- {
				if g := h.groups[i]; g.open == "(" || g.open == "`" {
					h.dir, h.resumes = g.dir, g.splits
					h.uneven = h.uneven || i != n-1
					h.leave(i, !h.uneven && !g.splits && !g.negated)
					break
				}
			}
		case sep == "(", sep == "`":
			for _, at := range h.pending() { // a="$(git checkout x)" b="$(true)"
				at.sure = false
			}
			h.groups = append(h.groups, group{sep, h.dir, splits, i == 0 && h.negated})
		default:
			for _, at := range h.heads {
				at.separate(strings.TrimRight(sep, "\n"), n)
			}
		}
	}
}

// pending are the switches in a substitution of the command being read. The
// reader gives a quoted one before that command, so no separator follows yet.
// In git checkout -b x $(git merge-base a b) the switch is the command itself.
func (h *hook) pending() []*heads {
	var out []*heads
	for _, at := range h.heads {
		if at.sure && !at.chained && at.nested && at.depth == len(h.groups) {
			out = append(out, at)
		}
	}
	return out
}

// status takes in how c passes on the status of a switch in it. In
// out="$(git checkout x)" the switch decides it. A ! before it turns it around,
// and in echo "$(git checkout x)" the status is that of echo.
func (h *hook) status(c leak.Command) {
	negated, bare := lead(c.Words)
	h.negated = negated || h.negated && c.Join == "" // ! eval "git checkout x"
	if bare && !h.negated {
		return
	}
	for _, at := range h.pending() {
		at.sure = false
	}
}

// lead reads the words before a command's name: whether a ! is one, and
// whether there is no name, so that the status is that of a substitution.
func lead(words []leak.Word) (negated, bare bool) {
	for _, w := range words {
		if !w.Quoted && w.Text == "!" {
			negated = true
		} else if !setsRE.MatchString(w.Text) && (w.Quoted || !leadRE.MatchString(w.Text)) {
			return negated, false
		}
	}
	return negated, true
}

// enter opens a group. A switch in { out="$(git checkout x)" is moved into it.
func (h *hook) enter(word string) {
	for _, at := range h.pending() {
		at.depth++
	}
	h.groups = append(h.groups, group{open: word})
}

// leave ends the group at i and any still open in it. passes says that the
// group's status is that of what ran in it, so a switch in it still counts.
func (h *hook) leave(i int, passes bool) {
	h.groups = h.groups[:i]
	for _, at := range h.heads {
		if at.depth > i {
			at.depth, at.nested, at.chained, at.sure = i, true, false, at.sure && passes
		}
	}
}

// uneven reports whether some group in cmds does not end as it began. Then
// zsh's short forms leave the end out, or a word was taken for one that opens a
// group, and what follows is not in that group.
func uneven(cmds []leak.Command) bool {
	h := &hook{}
	for _, c := range cmds {
		h.join(c.Join)
		h.group(c.Words)
	}
	// The ) that ends the line stands before no command.
	return h.uneven || slices.ContainsFunc(h.groups, func(g group) bool { return g.open != "(" && g.open != "`" })
}

// group takes in the words at the start of a command that open or end a group.
func (h *hook) group(words []leak.Word) {
	h.split = false
	if n := len(words); n > 0 { // the reader marks no NAME=$(...), here an argument: export a=$(date)
		_, bare := lead(words)
		last := words[n-1]
		h.split = last.Substitution() || !last.Quoted && setsRE.MatchString(last.Text) && (h.resumes || !bare)
	}
	if h.resumes { // its words are arguments: echo $(date) for review
		return
	}
	for _, w := range words {
		ends, last := groupWords[w.Text], len(h.groups)-1
		switch {
		case w.Quoted:
			return
		case w.Text == "{" || w.Text == "if" || w.Text == "while" || w.Text == "until":
			h.enter(w.Text)
		case w.Text == "for" || w.Text == "select" || w.Text == "case":
			h.enter(w.Text)
			return // a name or a word follows
		case ends != nil && last >= 0 && slices.Contains(ends, h.groups[last].open):
			h.leave(last, false)
		case ends != nil:
			h.uneven = true
		case !slices.Contains([]string{"then", "do", "else", "elif", "!", "time"}, w.Text):
			return
		}
	}
}

// mentions are commands whose arguments are text, not a command to run.
var mentions = map[string]bool{
	"echo": true, "printf": true, "grep": true, "egrep": true, "fgrep": true, "rg": true, "man": true, "brew": true,
}

func isTool(name string) bool { return name == "git" || name == "gh" || name == "glab" }

func base(w leak.Word) string { return strings.ToLower(path.Base(w.Text)) }

func (h *hook) command(c leak.Command) string {
	if c.Lookup || c.At >= len(c.Words) {
		return ""
	}
	for _, w := range c.Words {
		if movesRepoRE.MatchString(w.Text) {
			h.dir = ""
		}
	}
	name, args := base(c.Words[c.At]), c.Words[c.At+1:]
	switch {
	case name == "cd" || name == "chdir" || name == "pushd":
		h.dir = h.cd(args)
		return ""
	case name == "popd":
		h.dir = ""
		return ""
	case mentions[name]:
		if !quiet[name] {
			h.changes(name)
		}
		return ""
	}
	// The tool may stand behind a wrapper this reader does not know the flags
	// of (sudo -u me git, find -exec git), so any plain word naming one counts.
	at := c.At
	if m := builtNameRE.FindStringSubmatch(name); c.Words[at].Dyn && m != nil {
		name = m[1]
	}
	first := name
	for !isTool(name) {
		if at++; at >= len(c.Words) {
			if !quiet[first] && slices.ContainsFunc(c.Words, func(w leak.Word) bool { return !setsRE.MatchString(w.Text) }) {
				h.changes(first)
			}
			return ""
		}
		if !c.Words[at].Quoted {
			name = base(c.Words[at])
		}
	}
	args = c.Words[at+1:]
	if at > c.At && !quiet[first] && !slices.ContainsFunc(args, func(w leak.Word) bool { return !strings.HasPrefix(w.Text, "-") }) {
		h.changes(first) // no subcommand follows, so it is a path such as internal/git
	}
	switch name {
	case "gh", "glab":
		h.changes(name) // it may check out or merge a branch
		return h.host(name, args)
	}
	fed := slices.ContainsFunc(c.Words[:at], func(w leak.Word) bool { return base(w) == "xargs" })
	return h.git(args, fed)
}

// options says how a command reads its flags.
type options struct {
	long   []string // long options that take a value from the next word
	plain  []string // long options without one, listed where an abbreviation matters
	short  string   // short options that take a value, attached or from the next word
	glued  string   // short options whose value can only be attached
	abbrev bool     // git's rule: a long option may be cut to any unique prefix
}

type option struct {
	name string // --long or -s
	val  leak.Word
}

type parsed struct {
	opts   []option
	pos    []leak.Word
	ended  bool // a -- was given
	unread bool // a word the shell builds stands where an option could
}

func (o options) parse(args []leak.Word) parsed {
	var p parsed
	for i := 0; i < len(args); i++ {
		w := args[i]
		next := func() leak.Word {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return leak.Word{}
		}
		switch t := w.Text; {
		case p.ended || t == "-" || !strings.HasPrefix(t, "-"):
			if !p.ended && w.Dyn && (strings.HasPrefix(t, "$") || strings.HasPrefix(t, "`")) || w.Substitution() {
				p.unread = true
			}
			p.pos = append(p.pos, w)
		case t == "--":
			p.ended = true
		case strings.HasPrefix(t, "--"):
			name, val, attached := strings.Cut(t, "=")
			p.unread = p.unread || w.Dyn && strings.ContainsAny(name, "$`")
			name = o.full(name)
			v := leak.Word{Text: val, Quoted: w.Quoted, Dyn: w.Dyn}
			if !attached && slices.Contains(o.long, name) {
				v = next()
			}
			p.opts = append(p.opts, option{name, v})
		default:
			for k := 1; k < len(t); k++ {
				c, rest := t[k], leak.Word{Text: t[k+1:], Quoted: w.Quoted, Dyn: w.Dyn}
				if c == '$' || c == '`' {
					p.unread = true
					break
				}
				takes := strings.IndexByte(o.short, c) >= 0
				if takes && rest.Text == "" {
					rest = next()
				} else if !takes && strings.IndexByte(o.glued, c) < 0 {
					p.opts = append(p.opts, option{name: "-" + string(c)})
					continue
				}
				p.opts = append(p.opts, option{"-" + string(c), rest})
				break
			}
		}
	}
	return p
}

// full returns the long option that name abbreviates, or name itself.
func (o options) full(name string) string {
	if !o.abbrev || slices.Contains(o.long, name) || slices.Contains(o.plain, name) {
		return name
	}
	found := name
	for _, l := range slices.Concat(o.long, o.plain) {
		if strings.HasPrefix(l, name) {
			if found != name {
				return name // ambiguous: git refuses it
			}
			found = l
		}
	}
	return found
}

func (p parsed) has(names ...string) bool {
	return slices.ContainsFunc(p.opts, func(o option) bool { return slices.Contains(names, o.name) })
}

// values returns the values given to any of names.
func (p parsed) values(names ...string) []leak.Word {
	var out []leak.Word
	for _, o := range p.opts {
		if slices.Contains(names, o.name) {
			out = append(out, o.val)
		}
	}
	return out
}

// hostOptions covers gh and glab, whose flags do not clash where it matters.
var hostOptions = options{
	long: []string{"--repo", "--method", "--field", "--raw-field", "--header", "--input", "--hostname", "--jq",
		"--template", "--cache", "--preview", "--form", "--output", "--placeholder"},
	short: "RXFfHqtp",
}

// rootOptions are read up to the subcommand, whose own flags may differ.
var rootOptions = options{long: []string{"--repo", "--hostname"}, short: "R"}

// quickMergeRE is GitLab's /merge quick action on a line of a comment or
// description, which merges or arms auto-merge.
var quickMergeRE = regexp.MustCompile(`(?m)(?:^|=)[ \t]*/merge[ \t]*$`)

func quickMerge(w leak.Word) bool {
	text := w.Text
	if w.Dyn { // the reader keeps an escape in $'...' as written
		text = strings.ReplaceAll(text, `\n`, "\n")
	}
	return quickMergeRE.MatchString(text)
}

func (h *hook) host(tool string, args []leak.Word) string {
	p := rootOptions.parse(args)
	if len(p.pos) == 0 {
		return ""
	}
	// An unquoted $(...) ends what the reader sees of the command. Where the
	// line holds text that merges, it may belong to the part that was lost.
	lost := h.mergeText && slices.ContainsFunc(args, leak.Word.Substitution)
	if p.pos[0].Dyn || lost {
		return reasonUnread
	}
	if tool == "glab" && slices.ContainsFunc(args, quickMerge) {
		return reasonMerge
	}
	switch p.pos[0].Text {
	case "api":
		return api(args)
	case "pr", "mr":
		if len(p.pos) < 2 {
			return ""
		}
		if p.pos[1].Dyn {
			return reasonUnread
		}
		if sub := p.pos[1].Text; sub == "merge" || sub == "accept" {
			if len(p.pos) == 2 && len(p.opts) == 1 && p.has("--help") {
				return ""
			}
			return reasonMerge
		}
		for _, v := range p.values("--auto-merge") {
			if v.Text != "false" {
				return reasonMerge
			}
		}
		if p.pos[1].Text == "checkout" {
			h.setHead(h.dir, head{unknown: true})
		}
	}
	return ""
}

var (
	// mergePathRE is a REST endpoint that merges when it is written to: a pull
	// request's or merge request's merge, a merge train, a branch merge.
	mergePathRE = regexp.MustCompile(`(?:/pulls/[^/]+/merge|/merge_requests/[^/]+/merge|/merge_trains/merge_requests/[^/]+|(?:^|/)repos/.+/merges)$`)
	// maybeMergeRE is an endpoint the shell builds in part that may be one of
	// those: it ends in the merge, or in a variable where the merge would stand.
	maybeMergeRE = regexp.MustCompile("/merges?$|/merge_trains/|/(?:pulls|merge_requests)/[^/]+/[$`]")
	// substitutionRE is a substitution in an endpoint. A ? or / in it is no part
	// of the URL: pulls/$(gh pr view --jq ".number?")/merge.
	substitutionRE = regexp.MustCompile("\\$\\((?:[^()]|\\([^()]*\\))*\\)|`[^`]*`")
	// mergeMutationRE is a GraphQL mutation that merges, queues or arms.
	mergeMutationRE = regexp.MustCompile(`\b(?:mergePullRequest|enablePullRequestAutoMerge|enqueuePullRequest|mergeBranch|mergeRequestAccept)\b`)
)

// built reports whether the shell builds w from its start, so that nothing of
// it can be read.
func built(w leak.Word) bool {
	t := strings.TrimSpace(w.Text)
	return w.Dyn && (strings.HasPrefix(t, "$") || strings.HasPrefix(t, "`"))
}

func api(args []leak.Word) string {
	p := hostOptions.parse(args)
	if len(p.pos) < 2 {
		return ""
	}
	endpoint := p.pos[1]
	url := strings.ToLower(endpoint.Text)
	if endpoint.Dyn {
		url = substitutionRE.ReplaceAllLiteralString(url, "$")
	}
	url, _, _ = strings.Cut(url, "?")
	url = "/" + strings.Trim(url, "/")
	if strings.HasSuffix(url, "/graphql") {
		if p.has("--input") {
			return reasonUnread
		}
		for _, f := range p.values("--field", "-F", "--raw-field", "-f") {
			query, ok := strings.CutPrefix(f.Text, "query=")
			switch {
			case !ok:
				if built(f) {
					return reasonUnread
				}
			case mergeMutationRE.MatchString(query):
				return reasonMerge
			case strings.HasPrefix(query, "@") || built(leak.Word{Text: query, Dyn: f.Dyn}):
				return reasonUnread
			}
		}
		return ""
	}
	writes := p.has("--field", "-F", "--raw-field", "-f", "--input", "--form")
	for _, m := range p.values("--method", "-X") {
		writes = !strings.EqualFold(m.Text, "GET")
	}
	switch {
	case !writes:
		return ""
	case mergePathRE.MatchString(url):
		return reasonMerge
	case built(endpoint) && !strings.Contains(url[1:], "/"), endpoint.Dyn && maybeMergeRE.MatchString(url):
		return reasonUnread
	}
	return ""
}
