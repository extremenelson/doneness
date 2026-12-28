package leak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Shell context around a command word, for the loose publish regex: the
// word may follow a separator, quote, backtick, backslash or any whitespace
// (so `sh -c 'bd sync'` counts), since a miss there is costly. Binary names
// match in any case, since macOS runs `Bd` as bd.
const (
	cmdStart = `(?:^|[;&|(` + "`" + `'"\\]\s*|\s)`
	cmdEnd   = `(?:\s|$|[;&|)` + "`" + `'"<>])`
	safeWord = `[^\s;&|<>()$` + "`" + `'"\\]+`
	flags    = `(?:-\S+(?:\s+[^-\s]\S*)?\s+)*?`
)

// publishRE is a loose text match for a command that publishes a beads
// ledger: bd dolt push, bd sync, bd backup sync, bd federation sync, bops
// sync, or dolt push, with global flags before the subcommand. It backs up
// the word-level reading in PublishesLedger. sqlPushRE catches a push run
// as SQL.
var (
	publishRE = regexp.MustCompile(cmdStart + `(?:\S*/)?(?:(?i:bd|bops)\s+` + flags +
		`(?:dolt\s+push|sync|backup\s+sync|federation\s+sync)|(?i:dolt)\s+` + flags + `push)` + cmdEnd)
	sqlPushRE = regexp.MustCompile(`(?i)dolt_(?:push|backup)`)
)

// shapeRE is the only form in which the guard lets a publish run: one line,
// alone, optionally after one `cd <dir> &&`, with at most a -C <dir> before
// the subcommand, so the scan sees exactly the ledger the command pushes.
// For bd that is `bd dolt push` or `bd sync`, with no flag after it but
// --force. For bops it is any subcommand, whose arguments are plain words,
// --flags, or quoted text the shell does not expand; guard also scans the
// command's own text, which bops writes before it pushes.
var shapeRE = regexp.MustCompile(`^[ \t]*(?:cd[ \t]+(` + safeWord + `)[ \t]*&&[ \t]*)?(?:[\w./~-]*/)?(?:` +
	`(?i:bd)` + dirFlag + `[ \t]+(?:dolt[ \t]+push|sync)(?:[ \t]+(?:--force|[\w.:@/][\w.=/:@-]*))*` +
	`|(?i:bops)` + dirFlag + `[ \t]+[a-z][\w-]*(?:[ \t]+(?:--[\w-]+(?:=[\w.:@/-]*)?|[\w.:@/][\w.=/:@-]*|` +
	`'[^'\n]*'|"[^"$` + "`" + `\\\n]*"))*` +
	`)(?:[ \t]+2>&1)?[ \t]*$`)

const dirFlag = `(?:[ \t]+(?:-C|--directory)(?:[ \t]+|=)(` + safeWord + `))?`

// ledgerFlagRE finds a flag after the subcommand that would move the push
// to another ledger.
var ledgerFlagRE = regexp.MustCompile(`[ \t]--?(?:directory|db|data-dir|global|database|C)\b`)

// configRE is a lone bd config command that reads config, or turns
// auto-push off. The guard always lets it through, so a user can turn
// auto-push off while it is on.
var configRE = regexp.MustCompile(`^[ \t]*(?:cd[ \t]+` + safeWord + `[ \t]*&&[ \t]*)?(?:[\w./~-]*/)?(?i:bd)[ \t]+config[ \t]+` +
	`(?:(?:get|list)(?:[ \t]+[\w.-]+)?(?:[ \t]+--json)?|set[ \t]+dolt\.(?:auto-push[ \t]+false|local-only[ \t]+true))[ \t]*$`)

// PublishesLedger reports whether a shell command would publish a beads
// ledger, and so must pass the ledger scan first.
//
// Read word by word, it fails closed (see ledgerCall.publishes): any bd,
// bops or dolt command with a push, sync or sync-url word anywhere in its
// arguments counts, whatever flags, quoting or subcommand come between, so
// `bd create sync` counts too, while `bd create "sync docs"` does not; so
// does every bops subcommand that is not a read, and a word the guard
// cannot read where the subcommand goes (bd $S, bd "$(echo sync)").
func PublishesLedger(command string) bool {
	if publishRE.MatchString(command) || sqlPushRE.MatchString(command) {
		return true
	}
	for _, c := range ledgerCalls(command) {
		if c.publishes() {
			return true
		}
	}
	return false
}

// MentionsBd reports whether a shell command may run bd, bops or dolt: a
// word naming one anywhere in a simple command (after env, timeout -s KILL
// 60, xargs -I {}, find -exec), inside sh -c or eval, or in a command
// substitution, or a command name the shell would expand.
func MentionsBd(command string) bool {
	return len(ledgerCalls(command)) > 0
}

// IsConfig reports whether a shell command is a lone bd config command that
// reads config or turns auto-push off.
func IsConfig(command string) bool {
	return !multiLine(command) && configRE.MatchString(command)
}

func multiLine(command string) bool {
	return strings.ContainsAny(command, "\n\r")
}

// PublishTarget returns the directory whose ledger a publishing command
// pushes, run from cwd, and false unless the command has the one shape the
// guard accepts (see shapeRE).
func PublishTarget(command, cwd string) (string, bool) {
	if multiLine(command) || sqlPushRE.MatchString(command) {
		return "", false
	}
	m := shapeRE.FindStringSubmatch(command)
	if m == nil {
		return "", false
	}
	// Past the shape's own -C (bd's or bops's, never both), no flag may move
	// the push elsewhere.
	allowed := 0
	if m[2] != "" || m[3] != "" {
		allowed = 1
	}
	if len(ledgerFlagRE.FindAllString(command, -1)) > allowed {
		return "", false
	}
	dir := cwd
	for i, p := range m[1:] {
		if p == "" {
			continue
		}
		var next string
		var ok bool
		if i == 0 { // the cd target; the shape leaves no room to set CDPATH
			next, ok = resolveCd(dir, p, false)
		} else {
			next, ok = resolve(dir, p)
		}
		if !ok {
			return "", false
		}
		dir = next
	}
	return dir, true
}

// beadsVarRE is a BEADS_ variable being set, in any position (BEADS_DIR=x
// bd, export BEADS_DIR=x, declare -x BEADS_DIR=x).
var beadsVarRE = regexp.MustCompile(`^BEADS_\w*\+?=`)

// mayCDPATH reports whether a command may redirect a relative cd. It does
// when the command runs any command that sets shell options (see
// setsOptions), or mentions anywhere, in its text or its words with quotes
// removed (C'D'PATH reads as CDPATH): CDPATH or zsh's cdpath in any form (an assignment,
// +=, ${CDPATH:=…}, read, export), cdable_vars, BASHOPTS or SHELLOPTS,
// which set a child bash's options, or BASH_ENV or ZDOTDIR, which choose
// the start-up file a child shell reads. Shell options have many
// spellings (CD_ABLE_VARS, -T, setopt -m patterns), so the guard does not
// read which option is set.
func mayCDPATH(command string) bool {
	if setsOptions(command) {
		return true
	}
	var b strings.Builder
	b.WriteString(command)
	for _, inv := range invocations(command) {
		for _, w := range inv.words {
			b.WriteString(" " + w.text)
		}
	}
	c := strings.ToLower(b.String())
	for _, s := range []string{"cdpath", "cdable", "bashopts", "shellopts", "bash_env", "zdotdir"} {
		if strings.Contains(c, s) {
			return true
		}
	}
	return false
}

// optionCmds set shell options.
var optionCmds = map[string]bool{"set": true, "setopt": true, "unsetopt": true, "shopt": true, "emulate": true}

// setsOptions reports whether a command may set shell options, whatever
// the options: it runs set, setopt, unsetopt, shopt or emulate (also from
// a trap or alias body, which invocations reads), or a command whose name
// the shell expands ($s, $(...)), which may be any of them, or a word
// assigns zsh's options or functions array (options[name]=on,
// ${options[name]::=on}, options=(…), functions[f]=…).
func setsOptions(command string) bool {
	for _, inv := range invocations(command) {
		if optionCmds[inv.name] || inv.name != "" && inv.words[inv.at].dyn {
			return true
		}
		for _, w := range inv.words {
			if strings.Contains(w.text, "options[") || strings.Contains(w.text, "functions[") ||
				strings.HasPrefix(w.text, "options=") || strings.HasPrefix(w.text, "options+=") {
				return true
			}
		}
	}
	return false
}

// rcShells read start-up files on every run, -c included, that can set
// cdpath or options unseen.
var rcShells = map[string]bool{"csh": true, "tcsh": true, "fish": true}

// shellWithOptions reports whether a command starts a shell (bash, zsh, sh
// and the rest) the guard cannot read the options of: one given an option
// flag other than a bare -c (bash -i, bash -l, zsh -o name, sh -e,
// zsh -c -o name), a flag the guard cannot read ($F), a flag given to a
// wrapper that starts it (exec -l, exec -a -zsh, which make a login shell;
// env -u X, sudo -u me), or csh, tcsh or fish, which always read start-up
// files. Such a shell's options and start-up files are unseen, and an
// interactive bash's autocd changes directory on a bare directory name,
// with no cd word for the guard to follow. The script after -c may hold a
// variable: it is read as any other command.
func shellWithOptions(command string) bool {
	for _, inv := range invocations(command) {
		if inv.shell < 0 {
			continue
		}
		if rcShells[strings.ToLower(filepath.Base(inv.words[inv.shell].text))] {
			return true
		}
		for _, w := range inv.words[:inv.shell] {
			if strings.HasPrefix(w.text, "-") {
				return true
			}
		}
		args := inv.words[inv.shell+1:]
		script := shellScript(args)
		for j, a := range args {
			if j == script {
				break
			}
			t := a.text
			if a.dyn {
				return true
			}
			if t == "-c" || t == "--" {
				continue
			}
			if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+") {
				return true
			}
			break // a file the shell runs
		}
	}
	return false
}

// cdFlagRE is a cluster of the flags cd takes in both bash and zsh (-L,
// -P) and zsh's -q and -s, which bash refuses, so its cd fails. zsh reads
// any other word starting with - as a directory, or as the -N stack form,
// so any other cd flag (bash's -e and -@ included) is refused.
var cdFlagRE = regexp.MustCompile(`^-[LPqs]+$`)

// resolveCd is resolve for a cd target. The shell looks a relative target
// that does not start with ./ or ../ up in CDPATH before the working
// directory, so while CDPATH is set, in the hook's environment or by the
// command itself (setByCommand), such a target is not resolved; nor while
// an exported BASHOPTS turns on cdable_vars in a child bash. Nor is a flag
// (-P, -L) or zsh's directory-stack form (+N, -N), which is no directory.
func resolveCd(dir, p string, setByCommand bool) (string, bool) {
	if strings.HasPrefix(p, "-") || strings.HasPrefix(p, "+") {
		return "", false
	}
	viaCDPATH := p != "" && p != "." && p != ".." && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") &&
		!strings.HasPrefix(p, "./") && !strings.HasPrefix(p, "../")
	if viaCDPATH && (setByCommand || os.Getenv("CDPATH") != "" || bashoptsCdable()) {
		return "", false
	}
	return resolve(dir, p)
}

// bashoptsCdable reports whether the hook's environment exports a BASHOPTS
// that holds cdable_vars, which a child bash would turn on.
func bashoptsCdable() bool {
	return strings.Contains(os.Getenv("BASHOPTS"), "cdable_vars")
}

// sudoDirCluster is a sudo flag cluster that holds -i or -D among its
// letters, before any attached value (-Hi, -iu, -HD/x, -iuroot1).
var sudoDirCluster = regexp.MustCompile(`^-[A-Za-z]*[iD]`)

// chdirFlag reports whether a word before bd moves the directory it runs
// in: env -C, sudo -D, --chdir, find -execdir, and, after a sudo word
// (afterSudo), a cluster holding sudo's -i (the target user's home) or
// -D (sudoDirCluster), or --login in any abbreviation (--logi). Elsewhere
// an -i cluster is no directory change (rg -i, env -i), so it counts only
// after sudo.
func chdirFlag(w string, afterSudo bool) bool {
	if strings.HasPrefix(w, "-C") || w == "-D" || strings.HasPrefix(w, "--chdir") || w == "-execdir" {
		return true
	}
	return afterSudo && (sudoDirCluster.MatchString(w) || len(w) > 3 && strings.HasPrefix("--login", w))
}

// LedgerDirs returns every directory whose ledger a command that does not
// publish might write, run from cwd: cwd, each `cd` target in order, and
// each -C or --directory value given to bd, bops or dolt. It returns false
// when the command names a ledger in a form the guard cannot resolve: --db,
// --global, --database, dolt's --data-dir, a BEADS_* variable set anywhere,
// pushd or popd, `cd -`, zsh's `cd +N` and `cd -N`, a `cd` word starting
// with - that is no flag, a `cd` with two directories (zsh's `cd old
// new`), a `cd` in a trap or alias body, which runs later, a relative
// `cd` that CDPATH or a shell option may redirect (see
// resolveCd and mayCDPATH), a shell started with option flags (see
// shellWithOptions), a wrapper that changes directory (env -C, sudo -D,
// sudo -i or --login, find -execdir; see chdirFlag), or a path holding a
// variable, substitution or glob.
// zsh's chdir is read as cd.
func LedgerDirs(command, cwd string) ([]string, bool) {
	dirs, cur := []string{cwd}, cwd
	add := func(d string) {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if shellWithOptions(command) {
		return nil, false
	}
	cdpath := mayCDPATH(command)
	for _, inv := range invocations(command) {
		for _, w := range inv.words {
			if beadsVarRE.MatchString(w.text) {
				return nil, false
			}
			if w.amb {
				return nil, false // the shells lex this redirection apart, so no word of the command holds
			}
		}
		if notACommandName(inv.name) {
			return nil, false // an fd this reader kept as a word stands where the command name should be
		}
		switch inv.name {
		case "pushd", "popd":
			return nil, false
		case "cd", "chdir": // zsh's chdir is cd
			if inv.deferred {
				return nil, false // a cd in a trap or alias runs later, at a point the guard does not track
			}
			args := inv.args
			for len(args) > 0 && strings.HasPrefix(args[0].text, "-") && args[0].text != "-" {
				if args[0].text == "--" {
					args = args[1:]
					break // after --, a word starting with - is the target
				}
				if !cdFlagRE.MatchString(args[0].text) {
					return nil, false // zsh's cd -N, or a directory named -x
				}
				args = args[1:] // cd -P, cd -L
			}
			if len(args) > 1 {
				return nil, false // zsh's cd old new replaces old with new in $PWD
			}
			// The input marker is no path: `cd <f` runs cd with no target at
			// all and goes home. An ambiguous fd run is no reliable one:
			// `cd 10>f` is /cwd/10 in zsh and home in bash. Refuse either
			// rather than resolve the wrong directory. Two words are already
			// refused above, so the one left is the only one to check.
			if len(args) == 1 && (args[0].redir || args[0].fd) {
				return nil, false
			}
			target := "~"
			if len(args) > 0 {
				target = args[0].text
			}
			next, ok := resolveCd(cur, target, cdpath)
			if !ok {
				return nil, false
			}
			cur = next
			add(cur)
		}
		for _, c := range inv.ledgerCalls() {
			afterSudo := false
			for _, w := range c.before {
				afterSudo = afterSudo || strings.ToLower(filepath.Base(w.text)) == "sudo"
				if chdirFlag(w.text, afterSudo) {
					return nil, false
				}
			}
			for j, a := range c.after {
				val, isDir := "", false
				switch t := a.text; {
				case t == "-C" || t == "--directory":
					if j+1 < len(c.after) {
						if v := c.after[j+1]; v.redir || v.fd {
							return nil, false // neither the input marker nor an ambiguous fd run is a directory
						}
						val, isDir = c.after[j+1].text, true
					}
				case strings.HasPrefix(t, "--directory="):
					val, isDir = strings.TrimPrefix(t, "--directory="), true
				case strings.HasPrefix(t, "-C") && !strings.HasPrefix(t, "--"):
					val, isDir = strings.TrimPrefix(t[2:], "="), true
				case t == "--db" || strings.HasPrefix(t, "--db="),
					t == "--data-dir" || strings.HasPrefix(t, "--data-dir="),
					t == "--global" || t == "--database" || strings.HasPrefix(t, "--database="):
					return nil, false
				}
				if isDir {
					if inv.deferred && !strings.HasPrefix(val, "/") {
						return nil, false // a trap or alias runs from a directory the guard does not track
					}
					next, ok := resolve(cur, val)
					if !ok {
						return nil, false
					}
					add(next)
				}
			}
		}
	}
	return dirs, true
}

// resolve returns path p, as a shell would read it unquoted, from dir: ~
// and ~/ are the home directory, a relative path is joined to dir. A path
// with a variable, substitution or glob, an empty path, ~user and - are not
// resolved.
func resolve(dir, p string) (string, bool) {
	if p == "" || p == "-" || strings.ContainsAny(p, "$`*?[") {
		return "", false
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	} else if strings.HasPrefix(p, "~") {
		return "", false // another user's home
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p), true
}

// AutoPush reports whether dir is in a beads ledger, and if so whether bd's
// auto-push is off there (dolt.auto-push false, or dolt.local-only true).
// While it is on, any bd write can publish the ledger with no push command
// for the guard to see. A directory that does not exist (fs.ErrNotExist),
// one with no beads ledger, and a machine without bd all report ledger=false
// and no error; any other failure is an error, and the guard blocks.
//
// The two settings are read at once, since the hook reads them before every
// bd command, but only where there is a ledger. Both reads are left to end,
// and their answers are judged in a fixed order, so which one ends first
// changes nothing.
func AutoPush(ctx context.Context, dir string, bd BdRunner) (ledger, off bool, err error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return false, false, nil // nothing there yet: no ledger to push
	}
	if out, err := bd(ctx, dir, "where", "--json"); err != nil {
		if bytes.Contains(out, []byte("no_beads_directory")) {
			return false, false, nil // no ledger here: nothing to push
		}
		if errors.Is(err, exec.ErrNotFound) {
			return false, false, nil // no bd installed: nothing to write the ledger
		}
		return false, false, fmt.Errorf("finding the ledger: %w", err)
	}
	get := func(key string) (string, error) {
		out, err := bd(ctx, dir, "config", "get", key, "--json")
		if err != nil {
			return "", err
		}
		// bd gives most values as strings, some as JSON booleans.
		var v struct{ Value json.RawMessage }
		if err := json.Unmarshal(out, &v); err != nil {
			return "", fmt.Errorf("reading bd config %s: %w", key, err)
		}
		var str string
		var b bool
		switch {
		case len(v.Value) == 0 || string(v.Value) == "null":
		case json.Unmarshal(v.Value, &str) == nil:
		case json.Unmarshal(v.Value, &b) == nil:
			str = fmt.Sprint(b)
		default:
			return "", fmt.Errorf("reading bd config %s: unexpected value %s", key, v.Value)
		}
		return strings.ToLower(strings.TrimSpace(str)), nil
	}
	var local string
	var localErr error
	var reading sync.WaitGroup
	reading.Add(1)
	go func() {
		defer reading.Done()
		local, localErr = get("dolt.local-only")
	}()
	push, err := get("dolt.auto-push")
	reading.Wait()
	if err != nil {
		return true, false, err
	}
	if localErr != nil {
		return true, false, localErr
	}
	off = push == "false" || push == "0" || push == "no" || push == "off" ||
		local == "true" || local == "1" || local == "yes" || local == "on"
	return true, off, nil
}

// ToolCall is the part of a Claude Code PreToolUse hook payload the guard
// reads.
type ToolCall struct {
	ToolName  string `json:"tool_name"`
	Cwd       string `json:"cwd"`
	ToolInput struct {
		Command string `json:"command"`
		// WS is the WebSocket a Monitor call opens in place of a command.
		WS struct {
			URL string `json:"url"`
		} `json:"ws"`
	} `json:"tool_input"`
}

// ReadToolCall decodes a PreToolUse payload.
func ReadToolCall(r io.Reader) (ToolCall, error) {
	var tc ToolCall
	if err := json.NewDecoder(r).Decode(&tc); err != nil {
		return tc, fmt.Errorf("reading hook payload: %w", err)
	}
	return tc, nil
}

// Guarded reports whether the tool call is one the guard must look at: a
// shell command, run by the Bash or the Monitor tool, that may run bd, bops
// or dolt, or publish a ledger.
func (tc ToolCall) Guarded() bool {
	c := tc.ToolInput.Command
	return (tc.ToolName == "Bash" || tc.ToolName == "Monitor") && (MentionsBd(c) || PublishesLedger(c))
}
