package leak

import (
	"regexp"
	"strings"
)

// Word is one word of a Command, with its quotes removed.
type Word struct {
	Text   string
	Quoted bool // some part of it was quoted
	Dyn    bool // the shell expands part of it, so Text is not what the command gets
}

// Substitution reports whether w stands for an unquoted $(...) or backticks.
// The reader ends the command there, so any words after it are lost to it.
func (w Word) Substitution() bool { return w.Dyn && !w.Quoted && w.Text == dynWord.text }

// Command is one simple command of a shell command line.
type Command struct {
	Words  []Word
	At     int  // the index in Words of the command name, past assignments and wrappers
	Lookup bool // it only looks a name up (command -v, type, which)
	// Join is every separator between the command before and this one, such as
	// "&&", ";" or ")&&(", newlines included. A ( or a backtick starts a shell
	// of its own and a ) or the next backtick ends it, those of a quoted
	// substitution and of sh -c too.
	Join string
	// Writes says that a redirection may send its output to a file, and Wrote
	// that one between the command before and this one does, with no command of
	// its own: "> file", or one after a ).
	Writes, Wrote bool
}

// ReadCommands reads every command a shell command line would run, scripts
// given to sh -c and eval and substitutions included. It is the reading the
// ledger guard uses, with two differences that keep text from being read as
// commands: of a quoted word only the substitutions it runs are read, and a
// here-document is left out unless it may reach a shell. ok is false when
// part of the line could not be read.
func ReadCommands(line string) (cmds []Command, ok bool) {
	r := &reading{exact: true}
	for _, inv := range r.invocations(dropHeredocs(line), 0) {
		c := Command{At: inv.at, Lookup: inv.lookup, Join: inv.join, Writes: inv.writes, Wrote: inv.wrote}
		for _, w := range inv.words {
			if w.amb {
				r.unread = true
			}
			if !w.redir { // the reader's own markers, always last
				c.Words = append(c.Words, Word{Text: w.text, Quoted: w.quoted, Dyn: w.dyn})
			}
		}
		cmds = append(cmds, c)
	}
	return cmds, !r.unread
}

// substitutions returns the commands inside each $(...) and backtick pair of
// w that the shell runs. One that never ends runs to the end of the text.
func substitutions(w word) []string {
	text := w.text
	var out []string
	done := 0 // the end of the last one read
	for k, i := range w.live {
		switch {
		case i < done:
		case text[i] == '`':
			end := len(text)
			for _, j := range w.live[k+1:] {
				if text[j] == '`' {
					end = j
					break
				}
			}
			out = append(out, text[i+1:end])
			done = end + 1
		case strings.HasPrefix(text[i:], "$("):
			start := i + 2
			depth, quote := 1, byte(0)
			for i = start; i < len(text); i++ {
				switch c := text[i]; {
				case c == '\\' && quote != '\'':
					i++
				case quote != 0:
					if c == quote {
						quote = 0
					}
				case c == '\'' || c == '"':
					quote = c
				case c == '(':
					depth++
				case c == ')':
					depth--
				}
				if depth == 0 {
					break
				}
			}
			done = min(i, len(text))
			out = append(out, text[start:done])
		}
	}
	return out
}

var (
	heredocRE = regexp.MustCompile(`<<(-?)[ \t]*(?:'([^'\n]+)'|"([^"\n]+)"|\\?([A-Za-z_][\w.-]*))`)
	shellRE   = regexp.MustCompile(`(?:^|[^\w.-])(?:ba|z|da|k|a|c|tc|fi)?sh(?:$|[^\w.-])`)
	// startRE ends the text before the command a here-document is given to.
	// The | of >| is part of a redirection.
	startRE = regexp.MustCompile(`[;(]|&&|(?:^|[^>])\|`)
	// compoundRE is the end of a compound command, which hands its
	// here-document to the commands inside it.
	compoundRE = regexp.MustCompile(`^\s*(?:\}|done|fi|esac)|\)`)
	// scriptRE is text up to a substitution whose output a shell runs:
	// bash -c "$(, eval "$(.
	scriptRE = regexp.MustCompile(`(?:(?:^|[\s;&|(])eval|(?:^|[^\w.-])(?:ba|z|da|k|a|c|tc|fi)?sh(?:\s+-\S+)*\s+-\w*c\w*)\s+"?\$\($`)
)

// feedsShell reports whether the here-document whose operator is at line[at:]
// may reach a shell: the command it is given to names one, or a shell runs that
// command's output.
func feedsShell(line string, at int) bool {
	start := 0
	for _, m := range startRE.FindAllStringIndex(line[:at], -1) {
		start = m[1]
	}
	if compoundRE.MatchString(line[start:at]) {
		start = 0
	}
	rest, _, _ := strings.Cut(line[at:], ";")
	rest, _, _ = strings.Cut(rest, "&&")
	return shellRE.MatchString(line[start:at]+rest) || scriptRE.MatchString(line[:start])
}

// dropHeredocs removes the body and closing line of every here-document that
// feeds a command as text. One that may reach a shell is a script, and is left
// to be read as commands.
func dropHeredocs(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)
		for _, m := range heredocRE.FindAllStringSubmatchIndex(line, -1) {
			if m[0] > 0 && line[m[0]-1] == '<' {
				continue // a here-string, <<<
			}
			if feedsShell(line, m[0]) {
				break
			}
			delim := ""
			for g := 4; g < len(m); g += 2 {
				if m[g] >= 0 {
					delim = line[m[g]:m[g+1]]
				}
			}
			for j := i + 1; j < len(lines); j++ {
				end := lines[j]
				if m[3] > m[2] { // <<- strips leading tabs
					end = strings.TrimLeft(end, "\t")
				}
				if end == delim {
					i = j
					break
				}
			}
		}
	}
	return strings.Join(out, "\n")
}
