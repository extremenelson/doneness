package leak

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// word is one shell word with its quotes removed.
type word struct {
	text   string
	quoted bool // some part of it was quoted
	dyn    bool // the shell would expand part of it: a variable, a substitution or an escape in $'...'
	assign bool // an assignment, NAME=value, its name unquoted (A=''b is one, 'A=b' is not)
	redir  bool // the input marker, not a word the command was given (see inWord)
	// fd marks a run of digits written against a redirection operator that
	// the shells read differently: zsh passes 10>f's 10 as an argument, bash
	// takes it as the fd. The word is kept, since zsh is the shell here, but
	// a directory read from it would be the wrong one under bash, so a cd or
	// a -C given it is refused instead. zsh's {n}> fd variable is marked the
	// same way: both shells spell it, but a shell without the syntax, dash
	// for one, passes {n} on as an argument.
	fd bool
	// amb marks a command whose redirection the shells lex apart, carried by
	// a marker word appended at its end (see ambWord). No word of such a
	// command can be trusted, so LedgerDirs refuses the whole line.
	amb bool
	// target marks a redirection target kept because the shell expands it.
	target bool
	// writes and wrote are set on the first word of a command, for
	// Command.Writes and Command.Wrote.
	writes, wrote bool
	// live holds the byte offsets in text of each $ and backtick the shell
	// expands inside double quotes, which an escaped one is not.
	live []int
}

// dynWord stands for a command substitution that splits a simple command:
// what it prints becomes words the guard cannot read.
var dynWord = word{text: "$(", dyn: true}

// fdVarRE matches the identifier in zsh's {n}> fd-variable syntax.
var fdVarRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// inWord marks a simple command that reads input the guard cannot see. It is
// appended at the end of the command, never where the operator stood, so a
// leading `<in cd sub` does not read "<" as the command name and lose the cd.
// Its redir flag is what tells a directory check that this is no path: the
// text alone cannot, since `cd '<'` is a real directory named <.
var inWord = word{text: "<", redir: true}

// ambWord marks a simple command whose redirection operator the shells read
// apart. zsh's force suffix written clear of its target (`>! out`) makes out
// the target, while bash, which has no >!, takes the ! as the target and runs
// out as a word of the command. Both readings cannot be kept: dropping the
// word hides the command bash runs, and keeping it moves bd's subcommand
// along by one, hiding a publish. So the reader keeps it, which is what lets
// the guard see a bd there at all, and marks the command for refusal. Like
// inWord it is appended at the end, so it never stands as the command name.
var ambWord = word{text: "!", redir: true, amb: true}

// ambiguous reports whether a simple command carries the marker for a
// redirection the shells lex apart (see ambWord). The word such a command
// keeps may be the filename zsh redirects to, so no reading of its words
// holds -- a name lookup above all, since treating the line as one exempts it
// from the guard entirely rather than merely reading a directory wrong.
func ambiguous(ws []word) bool {
	for _, w := range ws {
		if w.amb {
			return true
		}
	}
	return false
}

// redirOps are the redirection operators the reader knows, longest first so
// that >> is not read as > and then a word, and so that an operator ahead of
// its own prefix wins (>>& before >>). input marks the ones that feed the
// command text the guard cannot see, which the reader marks with inWord. The
// force and combine suffixes zsh allows on the output operators (>! >>| >&|
// &>! and so on) are not listed: redirOp absorbs a trailing ! or | instead,
// and reports a ! that parts the shells so the command can be refused (see
// ambWord). A ! against a # it leaves alone, since there the comment branch
// would eat the line (see redirOp).
var redirOps = []struct {
	op    string
	input bool
}{
	{"&>>", false}, {"&>", false},
	{"<<<", true}, {"<<-", true}, {"<<", true}, {"<>", true}, {"<&", true},
	{">>&", false}, {">>", false},
	{">|", false}, {">&", false},
	{">", false}, {"<", true},
}

// redirOp matches the redirection operator at rs[i], which the caller has
// found to start one. It returns its length in runes, whether it reads input,
// and whether the shells lex it apart (see ambWord).
func redirOp(rs []rune, i int) (n int, input, amb bool) {
	for _, r := range redirOps {
		if i+len(r.op) > len(rs) {
			continue
		}
		match := true
		for k := 0; k < len(r.op); k++ {
			if rs[i+k] != rune(r.op[k]) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		n = len(r.op)
		// zsh writes force-clobber and combine as a ! or | against the
		// operator (>! >>| >&| &>! >>&!). Absorbing one keeps the target a
		// target: left as a word it would settle the drop in the target's
		// place, and the real target would become a word of the command --
		// its name, when the redirection leads. Only an operator ending in >
		// or & takes one, so >| is not read as >||.
		if last := r.op[n-1]; last == '>' || last == '&' {
			if i+n < len(rs) && (rs[i+n] == '!' || rs[i+n] == '|') {
				force := rs[i+n]
				// A ! against a # is left alone. Absorbed, it would put the #
				// at the start of a word, where the comment branch eats the
				// rest of the line and the command behind it is never read.
				// bash reads the target word as !#..., # beginning no comment
				// inside a word, and runs that command; zsh parse-errors on
				// the spelling, so following bash loses nothing. Left here,
				// the ! starts the target word, which the caller drops.
				if force == '!' && i+n+1 < len(rs) && rs[i+n+1] == '#' {
					return n, r.input, false
				}
				n++
				// Absorbing a ! picks zsh, which the | suffixes do not need:
				// bash spells >| the same way and rejects the others, so one
				// word is dropped either way. bash has no >! at all and reads
				// the ! itself as the target, running the word behind it --
				// but only where the suffix stands clear of that word.
				// Written against it (>!out) both shells drop exactly one
				// word, so that spelling needs no refusal.
				if force == '!' && (i+n >= len(rs) || strings.ContainsRune(" \t;&|()\n\r", rs[i+n])) {
					amb = true
				}
			}
		}
		return n, r.input, amb
	}
	// Unreachable while the caller admits only > < and &>, each of which
	// matches above. If it ever admits more, reading the operator as
	// unreadable input fails closed rather than mis-lexing the rest of the
	// command.
	return 1, true, false
}

// writesFile reports whether the output redirection op to target may write a
// file: not one to a device or, with >&, to another fd.
func writesFile(op, target string) bool {
	return !strings.HasPrefix(target, "/dev/") && (op != ">&" || target != "-" && !allDigits(target))
}

// expands reports whether the shell would expand a word rather than pass it
// through as written: it holds a variable, a command substitution or a
// backtick. Such a word is never dropped as a redirection target, since what
// a substitution in it runs is a command the guard must still read.
func expands(w word) bool {
	return w.dyn || strings.Contains(w.text, "$(") || strings.Contains(w.text, "`")
}

// fdDigit reports whether s is a digit written against a redirection
// operator, which the shell reads as the fd to redirect (the 2 of 2>). Only
// one digit counts, because the shells disagree past that: zsh reads 2>f as
// fd 2 but 10>f as the argument 10 and then >f, while bash reads both as
// fds. A longer run is kept as a word rather than dropping an argument zsh
// would have passed, and marked word.fd so that no directory or command name
// is read from it. The caller must also have found the digit unquoted and
// unescaped: only a bare digit is an fd, so `'2'>f` and `\2>f` both pass 2
// as an argument.
func fdDigit(s string) bool {
	return len(s) == 1 && allDigits(s)
}

// allDigits reports whether s is a non-empty run of digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// notACommandName reports whether name is one this reader made from a
// redirection it could not fold into the operator, rather than a command the
// shell would run: a bare run of digits is an fd kept as a word because the
// shells disagree on it (10>f, see fdDigit), and {n} is zsh's fd-varid form.
// Either way the command the shell really runs stands further along the
// words, so reading the name as the command would miss a cd behind it.
func notACommandName(name string) bool {
	if name == "" {
		return false
	}
	return fdVarBrace(name) || allDigits(name)
}

// fdVarBrace reports whether s is zsh's {n}> fd-variable form, braces around
// an identifier. Anything else inside braces is some other tool's
// placeholder, xargs -I {} above all, which this must not refuse.
func fdVarBrace(s string) bool {
	if len(s) > 2 && s[0] == '{' && s[len(s)-1] == '}' {
		return fdVarRE.MatchString(s[1 : len(s)-1])
	}
	return false
}

// simpleCommands splits a command line into simple commands at unquoted
// separators (; & | newline ( ) and backticks, except where & or | is part
// of a redirection operator: see redirOps), with quotes and backslash
// escapes removed from each word. A `#` that starts a word comments out the
// rest of the line. It is a reading for the guard, not a shell: it expands
// nothing. A word the shell would expand is marked dyn; an unquoted command
// substitution ends the command it is in with a dynWord, and a quoted one
// stays inside its word (see invocations). A redirection is no part of the
// command's words: its operator, the fd number written against it and its
// target are dropped, wherever in the simple command they stand, so a
// redirect neither hides the command name (>/dev/null cd sub) nor adds a
// word to it (cd sub >/dev/null). A target the shell would expand is kept
// and read, since a substitution in one still runs. An input redirection
// also appends inWord at the end of the command, since it feeds command
// text the guard cannot see.
//
// closed is false when a quote is never closed, so that what follows it was
// read as text and not as commands. joins holds the separators before each
// command, with one more entry for those after the last (see Command.Join).
//
// exact keeps the text of a substitution in double quotes whole, its own
// quotes included, as the shell reads it. Without it, the first " in there
// ends the outer quote, and the rest is read as words and commands.
func simpleCommands(s string, exact bool) (cmds [][]word, joins []string, closed bool) {
	closed = true
	join := ""
	var live []int
	var cur []word
	var b strings.Builder
	started, quoted, dyn, assign := false, false, false, false
	// escaped marks a word holding a backslash escape. The shell treats such
	// a word as quoted, so an escaped digit is an argument, not an fd.
	escaped := false
	// drop marks the next word finished as a redirection target, which is no
	// word of the command.
	drop := false
	// sawInput marks an input redirection in the command being read; endCmd
	// appends inWord for it.
	sawInput := false
	// ambigFd marks the word being finished as a digit run the shells read
	// differently (see word.fd).
	ambigFd := false
	// sawAmb marks a redirection in the command being read that the shells
	// lex apart; endCmd appends ambWord for it.
	sawAmb := false
	// outOp is an output redirection whose target is not read yet. writes
	// says that one in the command being read may write a file, and wrote
	// that one before it did, which had no command of its own.
	outOp, writes, wrote := "", false, false
	// quote marks the word quoted; where its unquoted start is NAME=, it
	// is still an assignment.
	quote := func() {
		if !quoted {
			assign = assignRE.MatchString(b.String())
		}
		started, quoted = true, true
	}
	isAssign := func() bool { return assign || !quoted && assignRE.MatchString(b.String()) }
	endWord := func() {
		if started {
			w := word{text: b.String(), quoted: quoted, dyn: dyn, assign: isAssign(), fd: ambigFd, target: drop, live: live}
			// A redirection target is no word of the command, so it is
			// dropped, unless the shell would expand it: a substitution in a
			// target still runs (`> "$(bd create x)"` runs bd), so such a
			// word is kept and read like any other.
			if !drop || expands(w) {
				cur = append(cur, w)
			}
			if outOp != "" {
				writes, outOp = writes || writesFile(outOp, w.text), ""
			}
			drop = false
		}
		b.Reset()
		started, quoted, dyn, assign, escaped, ambigFd = false, false, false, false, false, false
		live = nil
	}
	endCmd := func() {
		endWord()
		drop = false // a redirection at the end of a command takes no word from the next
		// The marker goes last, so that a redirection leading the command
		// (<in cd sub) leaves the command's own name in front of it.
		if sawInput && len(cur) > 0 {
			cur = append(cur, inWord)
		}
		if sawAmb && len(cur) > 0 {
			cur = append(cur, ambWord)
		}
		sawInput, sawAmb = false, false
		writes = writes || outOp != "" // the target is a substitution
		if len(cur) > 0 {
			cur[0].writes, cur[0].wrote = writes, wrote
			wrote = false
			cmds, joins = append(cmds, cur), append(joins, join)
			join = ""
		} else {
			wrote = wrote || writes
		}
		outOp, writes = "", false
		cur = nil
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\'':
			quote()
			for i++; i < len(rs) && rs[i] != '\''; i++ {
				b.WriteRune(rs[i])
			}
			closed = closed && i < len(rs)
		case c == '$' && i+1 < len(rs) && rs[i+1] == '\'':
			// ANSI-C quoting: $'sync' is sync. An escape in it is read as
			// unknown rather than decoded.
			quote()
			for i += 2; i < len(rs) && rs[i] != '\''; i++ {
				if rs[i] == '\\' {
					dyn = true
					if i+1 < len(rs) {
						b.WriteRune(rs[i])
						i++
					}
				}
				b.WriteRune(rs[i])
			}
			closed = closed && i < len(rs)
		case c == '"':
			quote()
			tick := false // inside backticks, read exactly
			for i++; i < len(rs) && (rs[i] != '"' || tick); i++ {
				if rs[i] == '\\' && i+1 < len(rs) && strings.ContainsRune("$`\"\\\n", rs[i+1]) {
					i++
					if rs[i] == '\n' {
						continue // a line continuation: the shell drops both
					}
				} else if rs[i] == '$' || rs[i] == '`' {
					dyn = true
					live = append(live, b.Len())
					if exact && rs[i] == '`' {
						tick = !tick
					} else if exact && !tick && i+1 < len(rs) && rs[i+1] == '(' {
						end := substEnd(rs, i+2)
						b.WriteString(string(rs[i:min(end+1, len(rs))]))
						i = end
						continue
					}
				}
				b.WriteRune(rs[i])
			}
			closed = closed && i < len(rs)
		case c == '\\':
			if i+1 < len(rs) {
				i++
				if rs[i] == '\n' {
					// A line continuation: the shell deletes both runes, so
					// no word starts here. Starting one would finish an empty
					// word that takes the pending drop in the real target's
					// place, leaving the target a word of the command.
					break
				}
				b.WriteRune(rs[i])
				started, escaped = true, true
			}
		case c == '#' && !started:
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			endCmd()
			join += "\n"
		case c == ' ' || c == '\t':
			endWord()
		case c == '>' || c == '<' || (c == '&' && i+1 < len(rs) && rs[i+1] == '>'):
			n, input, amb := redirOp(rs, i)
			// An fd digit written against the operator (the 2 of 2>) is part
			// of the redirection, not a word; one separated by a space (bd
			// list 2 >f) has been finished as a word already. Quoted or
			// escaped it is an argument, so the shell passes it on.
			if started && !quoted && !dyn && !escaped {
				switch w := b.String(); {
				case fdDigit(w):
					b.Reset()
					started = false
				case allDigits(w) || fdVarBrace(w):
					// A longer digit run is zsh's argument but bash's fd, and
					// {n} is an fd variable to both but a plain argument to a
					// shell without the syntax. Keep the word, but mark it so
					// no directory is ever read from it.
					ambigFd = true
				}
			}
			endWord()
			if input {
				sawInput = true
			}
			if amb {
				sawAmb = true
			}
			if !input {
				outOp = string(rs[i : i+n])
			}
			i += n - 1 // the loop's i++ steps past the operator's last rune
			// An ambiguous force suffix keeps its target, since that is the
			// word bash runs and dropping it would hide a bd the guard must
			// see. ambWord refuses the command instead.
			drop = !amb
		case c == '`' || (c == '$' && i+1 < len(rs) && rs[i+1] == '('):
			// VAR=$(...) runs only what is inside; anywhere else the output
			// becomes words the guard cannot read.
			assigning := started && isAssign()
			endWord()
			if !assigning {
				cur = append(cur, dynWord)
			}
			endCmd()
			if c == '$' {
				i++
			}
			join += string(rs[i]) // ( or a backtick
		case strings.ContainsRune(";&|()\n\r", c):
			endCmd()
			join += string(c)
		case c == '$':
			started, dyn = true, true
			b.WriteRune(c)
		default:
			started = true
			b.WriteRune(c)
		}
	}
	endCmd()
	return cmds, append(joins, join), closed
}

// invocation is a simple command with its leading assignments and wrapper
// words (env, sudo, timeout 60, then, and so on) set aside.
type invocation struct {
	words []word // the whole simple command
	at    int    // the index of the command name in words
	name  string // the command name's base name, lower case
	args  []word
	// lookup marks a name lookup (command -v or -V, type, which, hash),
	// which runs none of its arguments.
	lookup bool
	// shell is the index in words of the shell this command starts: the
	// command name, or, after a wrapper's flag whose value this reader
	// took for the name (env -u X bash, sudo -u me zsh), the first shell
	// word after it and before any bd, bops or dolt word; -1 for none.
	shell int
	// deferred marks a command read from a trap action or an alias value,
	// which runs later, not where it stands on the line.
	deferred      bool
	join          string // see Command.Join
	writes, wrote bool   // see Command
}

// deferredAll marks invs as read from code that runs later (see
// invocation.deferred).
func deferredAll(invs []invocation) []invocation {
	for k := range invs {
		invs[k].deferred = true
	}
	return invs
}

// cFlagScript returns the index in args of the word after the first flag
// cluster holding c, read as a script whatever flags come before it. It
// backs shellScript up where a shell's flags differ from what that models
// (bash --rcfile F, zsh's valueless -O): reading a word too many fails
// closed. It returns -1 when there is none.
func cFlagScript(args []word) int {
	for j, a := range args {
		if strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") &&
			strings.Contains(a.text, "c") && j+1 < len(args) {
			return j + 1
		}
	}
	return -1
}

// shellScript returns the index in args (the words after a shell's name)
// of the script it runs with -c, found as the shell finds it: the first
// word after the -c cluster that is not --, a flag or the value of -o or
// -O. It returns -1 when there is no -c.
func shellScript(args []word) int {
	c := false
	for j := 0; j < len(args); j++ {
		t := args[j].text
		switch {
		case t == "--":
			if !c {
				return -1
			}
		case len(t) > 1 && (t[0] == '-' || t[0] == '+') && !strings.HasPrefix(t, "--"):
			if t[0] == '-' && strings.Contains(t, "c") {
				c = true
			}
			if last := t[len(t)-1]; last == 'o' || last == 'O' {
				j++ // the option name -o takes
			}
		case strings.HasPrefix(t, "--"):
			// a long option (--login), which takes no value
		default:
			if c {
				return j
			}
			return -1
		}
	}
	return -1
}

// nameLookups are the commands that only look names up and never run them.
var nameLookups = map[string]bool{"type": true, "which": true, "hash": true}

// lookupFlag reports whether a flag given to command makes it a lookup:
// -v or -V, alone or with -p (-pv). command takes no other flag.
func lookupFlag(f string) bool {
	if len(f) < 2 || f[0] != '-' || strings.Trim(f[1:], "pvV") != "" {
		return false
	}
	return strings.ContainsAny(f, "vV")
}

var assignRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// wrappers run the command that follows them. Their flags are skipped, and
// so is a leading number (timeout 60, nice 5), except after command, which
// takes no number. command -v or -V is a name lookup that runs nothing (see
// invocation.lookup). noglob, nocorrect and - are zsh's precommand
// modifiers.
var wrappers = map[string]bool{
	"env": true, "time": true, "nohup": true, "exec": true, "command": true, "builtin": true,
	"sudo": true, "xargs": true, "timeout": true, "nice": true, "caffeinate": true,
	"then": true, "do": true, "else": true, "elif": true, "if": true, "while": true, "until": true,
	"!": true, "{": true, "}": true, "noglob": true, "nocorrect": true, "-": true,
}

var shells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true, "mksh": true,
	"yash": true, "posh": true, "csh": true, "tcsh": true, "fish": true,
}

// invocations reads every command a shell command line would run: each
// simple command, the script of `sh -c` and `eval`, and command
// substitutions inside quoted words, to a fixed depth.
func invocations(s string) []invocation {
	return new(reading).invocations(s, 0)
}

// reading is one reading of a command line.
type reading struct {
	// exact reads only the substitutions a quoted word really runs, each of
	// them whole where it holds quotes (see simpleCommands). Without
	// it, a quoted word that holds one anywhere is read whole as commands,
	// single-quoted text included, which finds more than the shell would run.
	exact bool
	// unread is set when some of the line was not read: a quote that never
	// closes, or a script nested past the fixed depth.
	unread bool
	join   string // the separators read since the last invocation
}

// subshell reads commands that run in a shell of their own, so that a cd in
// them ends with them.
func (r *reading) subshell(s string, depth int) []invocation {
	r.join += "("
	out := r.invocations(s, depth)
	r.join += ")"
	return out
}

func (r *reading) invocations(s string, depth int) []invocation {
	if depth > 4 {
		r.unread = true
		return nil
	}
	var out []invocation
	cmds, joins, closed := simpleCommands(s, r.exact)
	r.unread = r.unread || !closed
	for k, ws := range cmds {
		r.join += joins[k]
		for _, w := range ws {
			switch {
			case !w.quoted:
			case r.exact:
				for _, sub := range substitutions(w) {
					out = append(out, r.subshell(sub, depth+1)...)
				}
			case strings.Contains(w.text, "$(") || strings.Contains(w.text, "`"):
				out = append(out, r.subshell(w.text, depth+1)...)
			}
		}
		inv := invocation{join: r.join, writes: ws[0].writes, wrote: ws[0].wrote}
		if r.exact { // what a redirection target runs is read; it is no argument
			ws = slices.DeleteFunc(ws, func(w word) bool { return w.target })
		}
		inv.words = ws
		r.join = ""
		// optioned is set once a wrapper other than command has taken a
		// flag or a number. Such a flag may take a value (env -u NAME, sudo
		// -u USER, exec -a NAME, xargs -I STR) that this reader takes for
		// the command name, so past it no name is trusted to be a lookup.
		// An assignment before the name (PATH=dir which) may change what
		// the name runs, so it counts the same way.
		optioned := false
		wrapped := false // a wrapper took a flag, whose value may be read as the name
		inv.shell = -1
		i := 0
		for ; i < len(ws); i++ {
			w := ws[i]
			if w.assign {
				optioned = true
				continue // an assignment before the command name
			}
			if !w.quoted && wrappers[w.text] {
				flagsEnded := false
				// command takes no number: a word after it that is no flag
				// is the command it runs (command sh -v).
				for i+1 < len(ws) && (strings.HasPrefix(ws[i+1].text, "-") ||
					(w.text != "command" && isNumberish(ws[i+1].text))) {
					i++
					f := ws[i]
					if w.text != "command" {
						optioned = true
						wrapped = wrapped || strings.HasPrefix(f.text, "-")
						continue
					}
					if f.text == "--" {
						flagsEnded = true
					}
					// command -v and -V print what a name is, and run nothing.
					if !optioned && !flagsEnded && !f.quoted && !f.dyn && lookupFlag(f.text) {
						inv.lookup = true
					}
				}
				continue
			}
			break
		}
		if i >= len(ws) {
			out = append(out, inv)
			continue
		}
		inv.at = i
		inv.name = strings.ToLower(path.Base(ws[i].text))
		inv.args = ws[i+1:]
		// Only the bare builtin name: a path may name any binary.
		if !optioned && !ws[i].quoted && !ws[i].dyn && nameLookups[ws[i].text] && !binds(inv) {
			inv.lookup = true
		}
		if shells[inv.name] {
			inv.shell = i
		} else if wrapped && !isLedgerTool(inv.name) {
			for k := i + 1; k < len(ws); k++ {
				b := strings.ToLower(path.Base(ws[k].text))
				if isLedgerTool(b) {
					break // a shell name past bd is bd's argument (bd create fish)
				}
				if shells[b] {
					inv.shell = k
					break
				}
			}
		}
		out = append(out, inv)
		switch {
		case inv.name == "eval":
			var parts []string
			for _, a := range inv.args {
				parts = append(parts, a.text)
			}
			out = append(out, r.invocations(strings.Join(parts, " "), depth+1)...)
		case inv.name == "trap":
			// trap's action runs later in this shell.
			for _, a := range inv.args {
				if !strings.HasPrefix(a.text, "-") {
					out = append(out, deferredAll(r.subshell(a.text, depth+1))...)
					break
				}
			}
		case inv.name == "alias":
			// An alias's value runs wherever its name is used later.
			for _, a := range inv.args {
				if _, v, ok := strings.Cut(a.text, "="); ok {
					out = append(out, deferredAll(r.subshell(v, depth+1))...)
				}
			}
		case inv.shell >= 0:
			sargs := ws[inv.shell+1:]
			s, c := shellScript(sargs), cFlagScript(sargs)
			if s >= 0 {
				out = append(out, r.subshell(sargs[s].text, depth+1)...)
			}
			if c >= 0 && c != s {
				out = append(out, r.subshell(sargs[c].text, depth+1)...)
			}
		}
	}
	r.join += joins[len(cmds)]
	return out
}

// plainArg is a hash argument the shell passes as written: no quote,
// variable, brace, glob or = that could turn it into -p or NAME=PATH.
var plainArg = regexp.MustCompile(`^[A-Za-z0-9_.+-]+$`)

// binds reports whether a hash call may bind a name rather than look it up:
// bash's hash -p PATH NAME, zsh's hash NAME=PATH, or any argument the shell
// builds when it runs (${P:--p}, {-p,PATH,NAME}), which may become either.
func binds(inv invocation) bool {
	if inv.name != "hash" {
		return false
	}
	for _, a := range inv.args {
		if a.quoted || a.dyn || !plainArg.MatchString(a.text) ||
			(strings.HasPrefix(a.text, "-") && strings.Contains(a.text, "p")) {
			return true
		}
	}
	return false
}

// numberRE is a number or duration a wrapper takes (timeout 60, nice 5,
// timeout 1.5, timeout .5, timeout 10s). It needs a digit, so a command name
// made of the same letters, such as sh, is never read as one.
var numberRE = regexp.MustCompile(`^([0-9]+(\.[0-9]*)?|\.[0-9]+)[smhd]?$`)

func isNumberish(s string) bool {
	return numberRE.MatchString(s)
}

// isLedgerTool reports whether a command name is bd, bops or dolt.
func isLedgerTool(name string) bool {
	return name == "bd" || name == "bops" || name == "dolt"
}

// ledgerCall is one place a simple command may run bd, bops or dolt: the
// tool ("?" for a command name the guard cannot read), the words before it
// and its arguments.
type ledgerCall struct {
	tool          string
	before, after []word
}

// ledgerCalls finds every place a command line may run bd, bops or dolt.
// It fails closed: an unquoted bd word anywhere in a simple command counts,
// not only in command position (xargs -I {} bd, sudo -u me bd, find -exec
// bd), and so does a command name the shell would expand ($BD,
// "$(command -v bd)"). A line made only of name lookups (command -v or -V,
// type, which, hash) runs none of their words, so it has none. Anything else
// on the line, such as a function, an alias, hash -p or cd, could change what
// a lookup name runs, so then every word counts as before.
func ledgerCalls(command string) []ledgerCall {
	invs := invocations(command)
	onlyLookups := len(invs) > 0
	for _, inv := range invs {
		onlyLookups = onlyLookups && inv.lookup && !ambiguous(inv.words)
	}
	if onlyLookups {
		return nil // their words are names they print, not commands they run
	}
	var out []ledgerCall
	for _, inv := range invs {
		out = append(out, inv.ledgerCalls()...)
	}
	return out
}

// ledgerCalls finds the places one simple command may run bd, bops or dolt.
// It reads a lookup like any other command: the whole-line rule above is the
// only exemption.
func (inv invocation) ledgerCalls() []ledgerCall {
	var out []ledgerCall
	ws := inv.words
	if inv.at < len(ws) && ws[inv.at].dyn {
		out = append(out, ledgerCall{tool: "?", before: ws[:inv.at], after: ws[inv.at+1:]})
	}
	for k, w := range ws {
		// Past the command name, a quoted word is taken as data: grep "bd".
		if k != inv.at && w.quoted {
			continue
		}
		if t := strings.ToLower(path.Base(w.text)); isLedgerTool(t) {
			out = append(out, ledgerCall{tool: t, before: ws[:k], after: ws[k+1:]})
		}
	}
	return out
}

// bopsReads are the bops subcommands that only read. Every other one may
// push the ledger (claim, note, renew, land, release, gc, sync and the rest).
var bopsReads = map[string]bool{
	"next": true, "stale": true, "status": true, "lint": true, "gates": true, "deps": true,
	"version": true, "manifest": true, "guard": true, "gen": true, "help": true,
}

// bdGroups are bd words whose subcommand may publish (bd dolt push, bd
// backup sync, bd federation sync).
var bdGroups = map[string]bool{"dolt": true, "backup": true, "federation": true}

// positionals returns a call's words that are not flags, skipping the
// directory after -C or --directory.
func positionals(ws []word) []word {
	var out []word
	for j := 0; j < len(ws); j++ {
		w := ws[j]
		if w.text == "-C" || w.text == "--directory" {
			j++
			continue
		}
		if strings.HasPrefix(w.text, "-") {
			continue
		}
		out = append(out, w)
	}
	return out
}

// publishes reports whether the call may publish a ledger. It fails
// closed: a publish word anywhere counts; so does a word the guard cannot
// read where bd or bops takes its subcommand, any such word given to dolt,
// a bops write, and bd sql with a query it cannot read.
func (c ledgerCall) publishes() bool {
	for _, w := range c.after {
		if publishWords[w.text] {
			return true
		}
	}
	if c.tool == "dolt" {
		for _, w := range c.after {
			if w.dyn || w.text == "<" {
				return true
			}
		}
	}
	pos := positionals(c.after)
	if (c.tool == "bops" || c.tool == "?") && len(pos) > 0 {
		switch {
		case pos[0].dyn:
			return true
		case c.tool == "bops":
			return !bopsReads[pos[0].text]
		case bopsWrites[pos[0].text]:
			return true
		}
	}
	if c.tool == "bops" {
		return false
	}
	for _, p := range pos {
		if p.dyn {
			return true
		}
		if bdGroups[p.text] {
			continue
		}
		if p.text == "sql" {
			for _, w := range c.after {
				if w.dyn || w.text == "<" || w.text == "-f" || strings.HasPrefix(w.text, "--file") {
					return true
				}
			}
		}
		break
	}
	return false
}

// bopsWrites are bops subcommands that push the ledger, for a command
// name the guard cannot read.
var bopsWrites = map[string]bool{
	"claim": true, "note": true, "renew": true, "release": true, "land": true, "sweep": true,
	"reap": true, "gc": true, "sync": true, "session-start": true, "doctor": true, "serve-mcp": true,
}

// publishWords are the subcommand words that publish: bd dolt push, bd sync,
// bd backup sync, bops sync, dolt push, dolt backup sync and sync-url.
var publishWords = map[string]bool{"push": true, "sync": true, "sync-url": true}
