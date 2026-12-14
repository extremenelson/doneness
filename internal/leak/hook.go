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
	"strings"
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
	// Past the shape's own -C, no flag may move the push elsewhere.
	if len(ledgerFlagRE.FindAllString(command, -1)) > countSet(m[2], m[3]) {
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

func countSet(ss ...string) int {
	n := 0
	for _, s := range ss {
		if s != "" {
			n++
		}
	}
	return n
}

// beadsVarRE is a BEADS_ variable being set, in any position (BEADS_DIR=x
// bd, export BEADS_DIR=x, declare -x BEADS_DIR=x).
var beadsVarRE = regexp.MustCompile(`^BEADS_\w*\+?=`)

// mayCDPATH reports whether a command may redirect a relative cd: by
// setting CDPATH in any form (an assignment, +=, ${CDPATH:=…}, read,
// export, zsh's tied cdpath array), or by turning on bash's cdable_vars or
// zsh's cdablevars, which send `cd name` to $name. Any mention counts,
// since a reading of each form would miss one.
func mayCDPATH(command string) bool {
	c := strings.ToLower(command)
	return strings.Contains(c, "cdpath") || strings.Contains(c, "cdable")
}

// resolveCd is resolve for a cd target. The shell looks a relative target
// that does not start with ./ or ../ up in CDPATH before the working
// directory, so while CDPATH is set, in the hook's environment or by the
// command itself (setByCommand), such a target is not resolved. Nor is a
// flag (-P, -L), which is no directory.
func resolveCd(dir, p string, setByCommand bool) (string, bool) {
	if strings.HasPrefix(p, "-") {
		return "", false
	}
	viaCDPATH := p != "" && p != "." && p != ".." && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") &&
		!strings.HasPrefix(p, "./") && !strings.HasPrefix(p, "../")
	if viaCDPATH && (setByCommand || os.Getenv("CDPATH") != "") {
		return "", false
	}
	return resolve(dir, p)
}

// chdirFlag reports whether a word before bd moves the directory it runs
// in: env -C, sudo -D, --chdir, find -execdir.
func chdirFlag(w string) bool {
	return strings.HasPrefix(w, "-C") || w == "-D" || strings.HasPrefix(w, "--chdir") || w == "-execdir"
}

// LedgerDirs returns every directory whose ledger a command that does not
// publish might write, run from cwd: cwd, each `cd` target in order, and
// each -C or --directory value given to bd, bops or dolt. It returns false
// when the command names a ledger in a form the guard cannot resolve: --db,
// --global, --database, dolt's --data-dir, a BEADS_* variable set anywhere,
// pushd or popd, `cd -`, a `cd` CDPATH may redirect (see resolveCd), a
// wrapper that changes directory (env -C, sudo -D, find -execdir), or a path
// holding a variable, substitution or glob.
func LedgerDirs(command, cwd string) ([]string, bool) {
	dirs, cur := []string{cwd}, cwd
	add := func(d string) {
		for _, x := range dirs {
			if x == d {
				return
			}
		}
		dirs = append(dirs, d)
	}
	cdpath := mayCDPATH(command)
	for _, inv := range invocations(command) {
		for _, w := range inv.words {
			if beadsVarRE.MatchString(w.text) {
				return nil, false
			}
		}
		switch inv.name {
		case "pushd", "popd":
			return nil, false
		case "cd":
			args := inv.args
			for len(args) > 0 && strings.HasPrefix(args[0].text, "-") && args[0].text != "-" {
				args = args[1:] // cd -P, cd -L, cd --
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
			for _, w := range c.before {
				if chdirFlag(w.text) {
					return nil, false
				}
			}
			for j, a := range c.after {
				val, isDir := "", false
				switch t := a.text; {
				case t == "-C" || t == "--directory":
					if j+1 < len(c.after) {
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
	push, err := get("dolt.auto-push")
	if err != nil {
		return true, false, err
	}
	local, err := get("dolt.local-only")
	if err != nil {
		return true, false, err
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
