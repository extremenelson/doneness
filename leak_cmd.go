package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/leak"
)

const leakUsage = `usage: doneness leak [--denylist <path>] <mode> [args]

Finds text that must not be published, using a private denylist kept outside
the repository (default: $DONENESS_DENYLIST, else
$XDG_CONFIG_HOME/doneness/denylist, else ~/.config/doneness/denylist). One
case-insensitive regular expression per line; '#' starts a comment, so write
\# for a pattern that begins with a literal '#'.

Findings name the place and the denylist line that matched, never the
pattern or the matched text, so a report is safe in a public log.

modes:
  files               every tracked file in the working tree
  commits <revs>...   messages and added lines of the commits git rev-list
                      selects, e.g. origin/main..HEAD
  beads               the beads ledger: every record of bd export --all, and
                      every past version of each current issue (see the
                      README for what a Dolt push publishes beyond that)
  pre-push <remote> [<url>]
                      git's pre-push hook: reads the refs on stdin and scans
                      the ref names, annotated tags and commits the push
                      would publish, less what git ls-remote says the remote
                      holds; refuses a ref at a tree or a blob. With no refs
                      on stdin it scans every local branch and tag, and HEAD
  install [--apply | --check] [--bin <dir>]
                      guard the ledger's git remotes at publish time: route
                      every push to them through git-remote-doneness, which
                      scans the ledger first (see doneness leak install -h)
  remote-helper <remote> <url>
                      git-remote-doneness, the remote helper git runs for a
                      doneness:: URL; not run by hand
  hook                Claude Code PreToolUse hook for Bash and Monitor, an
                      early warning and not a guarantee (see the README's
                      limits). Blocks any bd, bops or dolt command it sees
                      while bd auto-push is on; lets a ledger publish it
                      sees (bd dolt push, bd sync, a bops write) run only on
                      its own, and only after a clean ledger scan

A missing denylist, or one with no patterns, warns and passes, except in
remote-helper, which refuses the push. On a machine that must have one, run
git config --global doneness.requireDenylist true: every scanning mode then
refuses without it. A value git cannot read as a boolean counts as true.

Exit status: 0 clean (or no denylist or an empty one, with a warning), 1 found,
2 usage or setup error, or no denylist where one is required. The hook mode
exits 2 to block, as Claude Code expects.

flags:`

// runLeak is `doneness leak`.
func runLeak(args []string) error {
	return leakMain(args, os.Stdin, os.Stderr, leak.RunBd)
}

// leakMain is runLeak with its I/O and bd injectable, for tests.
func leakMain(args []string, stdin io.Reader, stderr io.Writer, bd leak.BdRunner) error {
	fl := newFlags("doneness leak", leakUsage)
	fl.SetOutput(stderr)
	listPath := fl.String("denylist", "", "denylist file (overrides the default location)")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitCode(gate.ConfigError.ExitCode())
	}
	if fl.NArg() == 0 {
		fl.Usage()
		return exitCode(gate.ConfigError.ExitCode())
	}
	mode, rest := fl.Arg(0), fl.Args()[1:]
	switch mode {
	case "install":
		return leakInstall(rest, *listPath, os.Stdout, stderr, bd)
	case "remote-helper":
		return remoteHelper(rest, *listPath, os.Stdin, os.Stdout, stderr, bd)
	}

	usageErr := func(msg string) error {
		_, _ = fmt.Fprintf(stderr, "doneness leak: %s\n", msg)
		return exitCode(gate.ConfigError.ExitCode())
	}
	switch mode {
	case "files", "beads", "hook":
		if len(rest) != 0 {
			return usageErr(mode + " takes no arguments")
		}
	case "commits":
		if len(rest) == 0 {
			return usageErr("commits needs a revision range, e.g. origin/main..HEAD")
		}
	case "pre-push":
		if len(rest) < 1 || len(rest) > 2 {
			return usageErr("pre-push takes <remote> [<url>], as git passes them")
		}
	default:
		return usageErr(fmt.Sprintf("unknown mode %q", mode))
	}

	// A hook that outlives Claude Code's timeout is killed and the command
	// runs, so the hook gives up first and blocks (see hookBudget).
	budget := time.Duration(0)
	if mode == "hook" {
		budget = hookBudget
	}
	ctx, stop := signalContext(budget)
	defer stop()

	// The hook reads its payload first: a command it does not guard must
	// pass without loading anything.
	dir := ""
	var command string
	if mode == "hook" {
		c, err := leak.ReadToolCall(stdin)
		if err != nil {
			// A malformed payload must not block every Bash call.
			_, _ = fmt.Fprintln(stderr, "doneness leak hook:", err)
			return nil
		}
		if !c.Guarded() {
			return nil
		}
		command, dir = c.ToolInput.Command, c.Cwd
	}

	d, err := loadDenylist(*listPath, stderr, func() error { return leak.DenylistRequired(ctx, dir) })
	if err != nil {
		return err
	}
	if d == nil {
		return nil // no denylist: warned, nothing to look for
	}

	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			if mode == "hook" {
				return blockHook(stderr, "no working directory to scan from: "+err.Error(), nil)
			}
			return usageErr(err.Error())
		}
		dir = wd
	}
	if mode == "hook" {
		return guard(ctx, command, dir, d, bd, stderr)
	}

	var findings []leak.Finding
	switch mode {
	case "files", "commits", "pre-push":
		root, err := gate.TopLevel(ctx, dir)
		if err != nil {
			return usageErr(d.SafeErr(err).Error())
		}
		switch mode {
		case "files":
			findings, err = leak.Files(ctx, root, d)
		case "commits":
			findings, err = leak.Commits(ctx, root, rest, d)
		case "pre-push":
			findings, err = prePush(ctx, root, rest, stdin, stderr, d)
		}
		if err != nil {
			return usageErr(d.SafeErr(err).Error())
		}
	case "beads":
		findings, err = leak.Beads(ctx, dir, d, bd)
		if err != nil {
			// A refused scan still reports what it found before refusing,
			// and a finding outranks the refusal: it exits 1, as any does.
			if len(findings) == 0 {
				return usageErr(err.Error())
			}
			_, _ = fmt.Fprintf(stderr, "doneness leak: %s\n", err)
			_, _ = io.WriteString(stderr, findingsReport(findings, "beads, before the scan stopped"))
			return exitCode(1)
		}
	}

	if len(findings) == 0 {
		return nil
	}
	_, _ = io.WriteString(stderr, findingsReport(findings, mode))
	return exitCode(1)
}

// findingsReport is the report of findings in where, or "" for none.
func findingsReport(findings []leak.Finding, where string) string {
	if len(findings) == 0 {
		return ""
	}
	report := fmt.Sprintf("doneness leak: %d finding(s) in %s; remove them before publishing:\n", len(findings), where)
	for _, f := range findings {
		report += "  " + f.String() + "\n"
	}
	return report
}

// loadDenylist loads the denylist from path, or the default location. For a
// missing file, or one with no patterns, it asks required, where given, why
// this machine must have a denylist: an answer refuses, and nil, or no
// required, warns once and returns nil, nil.
func loadDenylist(path string, stderr io.Writer, required func() error) (*leak.Denylist, error) {
	unusable := func(what string) (*leak.Denylist, error) {
		if required != nil {
			if why := required(); why != nil {
				_, _ = fmt.Fprintf(stderr, "doneness leak: refused: %s, and %v. The user must restore the denylist; "+
					"an agent must stop and tell them, not write one or change the setting.\n", what, why)
				return nil, exitCode(gate.ConfigError.ExitCode())
			}
		}
		_, _ = fmt.Fprintf(stderr, "doneness leak: warning: %s; nothing to check\n", what)
		return nil, nil
	}
	if path == "" {
		p, err := leak.DefaultPath()
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "doneness leak:", err)
			return nil, exitCode(gate.ConfigError.ExitCode())
		}
		path = p
	}
	d, err := leak.Load(path)
	if errors.Is(err, leak.ErrNoDenylist) {
		return unusable(err.Error())
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "doneness leak:", err)
		return nil, exitCode(gate.ConfigError.ExitCode())
	}
	for _, w := range d.Warnings() {
		_, _ = fmt.Fprintln(stderr, "doneness leak: warning:", w)
	}
	if d.Len() == 0 {
		return unusable(fmt.Sprintf("the denylist at %s has no patterns", path))
	}
	return d, nil
}

// prePush scans what a push would publish (ref names, annotated tags and
// commits), from the ref lines git passes the pre-push hook on stdin. args
// are the hook's <remote> [<url>]: commits the remote already holds at a
// branch or tag, read from the URL with git ls-remote, are public already and
// are not scanned again. Without a URL, or where that listing fails (with a
// warning), every commit the pushed refs reach is scanned less what the
// remote holds at the refs pushed. A push of no commit is not listed.
//
// Stdin is empty on a push with nothing to send (all up to date, or refused
// as a non-fast-forward), and also when another program in a chained hook
// read it first. The two look the same, so every local branch and tag, and
// HEAD, is scanned less what the remote holds; it warns when the remote
// cannot be listed, for want of a URL too, and then scans all they reach.
func prePush(ctx context.Context, root string, args []string, stdin io.Reader, stderr io.Writer, d *leak.Denylist) ([]leak.Finding, error) {
	in, err := io.ReadAll(stdin)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(in)) == 0 {
		// Read before the listing, which can take a while: git has already
		// chosen what it pushes, and a branch can move meanwhile.
		refs, err := leak.ReadLocalRefs(ctx, root)
		if err != nil {
			return nil, err
		}
		url := "" // which RemoteHeads refuses, so the warning covers it
		if len(args) == 2 {
			url = args[1]
		}
		held, err := leak.RemoteHeads(ctx, root, url)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "doneness leak: warning: no refs on stdin, and could not list what the remote holds (%v); "+
				"scanning every commit a local branch, a tag or HEAD reaches\n", d.SafeErr(err))
			held = nil
		}
		return leak.LocalScan(ctx, root, refs, held, d)
	}
	// Without the URL git pushes to, a remote's name would be listed at its
	// fetch URL, which can be another server: scan everything.
	// A push of only deletions sends no commit: no second connection for it.
	// A malformed line is PrePushScan's to report.
	var held []string
	if revs, rerr := leak.PrePushRevs(in, nil); len(args) == 2 && rerr == nil && revs != nil {
		if held, err = leak.RemoteHeads(ctx, root, args[1]); err != nil {
			_, _ = fmt.Fprintf(stderr, "doneness leak: warning: could not list what the remote holds (%v); "+
				"scanning every commit the push sends that the remote's pushed refs do not hold\n", d.SafeErr(err))
			held = nil
		}
	}
	return leak.PrePushScan(ctx, root, in, held, d)
}

// hookBudget is how long the hook may take before it blocks unfinished. It
// must end well inside the hook's timeout in .claude/settings.json, which
// TestSettingsHookSkipsAnOldDoneness checks; raise the two together.
const hookBudget = 540 * time.Second

// guard is the hook's decision for a shell command (Bash or Monitor tool)
// that may run bd, bops or dolt, run from dir. A lone bd config command
// always passes, so auto-push can be turned off. Otherwise, while auto-push
// is on in the ledger the command touches, it is blocked: any write could
// publish unscanned. A command that publishes the ledger must have the one
// shape the guard accepts, and passes only if the ledger it pushes scans
// clean.
func guard(ctx context.Context, command, dir string, d *leak.Denylist, bd leak.BdRunner, stderr io.Writer) error {
	if leak.IsConfig(command) {
		return nil
	}
	publishes := leak.PublishesLedger(command)
	var dirs []string
	if publishes {
		target, ok := leak.PublishTarget(command, dir)
		if !ok {
			return blockHook(stderr, "a command that publishes the ledger must be one line on its own, as `bd dolt push`, "+
				"`bd sync` or a bops write such as `bops claim <id>` (plain words, --flags or quoted text without $ "+
				"or backticks), optionally after `cd <dir> &&` or with `-C <dir>` before the subcommand, so the scan "+
				"sees exactly what it pushes. A word the guard cannot read where bd takes its subcommand ($VAR, "+
				"$(...)) counts as a publish too. While CDPATH is set or BASHOPTS holds cdable_vars, write the cd "+
				"as `cd ./<dir>` or with an absolute path. If the command only mentions one in text, such as a "+
				"commit message, put that text in a file", nil)
		}
		// bops writes the command's own text (a note, a reason) before it
		// pushes, where the ledger scan cannot see it yet.
		if fs := d.Scan("(the command)", command); len(fs) > 0 {
			return blockHook(stderr, "the command itself holds text the denylist forbids", fs)
		}
		dirs = []string{target}
	} else {
		var ok bool
		if dirs, ok = leak.LedgerDirs(command, dir); !ok {
			return blockHook(stderr, "this command names its ledger in a form the guard cannot follow (--db, --global, "+
				"--database, --data-dir, a BEADS_ variable, pushd or popd, `cd -`, `cd +N`, `cd -N` or another "+
				"`cd -word` other than -L, -P, -q or -s (`cd -e`), a `cd` with two directories (zsh's `cd old new`), "+
				"a `cd` or a relative -C in a trap or alias body, "+
				"`cd <dir>` while CDPATH is set, BASHOPTS holds cdable_vars, or the command mentions CDPATH, "+
				"cdable_vars, BASHOPTS, SHELLOPTS, BASH_ENV or ZDOTDIR, assigns zsh's options or functions "+
				"array or runs set, setopt, unsetopt, shopt, emulate or a command whose name the shell expands, "+
				"in a trap or alias body too, whatever the option (write `cd ./<dir>`), a shell started with "+
				"any option flag (`bash -i`, `zsh -o name`, `zsh -c -o name`, `exec -l bash`; `-c` alone is "+
				"fine) or after a wrapper given a flag (`sudo -u me bash`), csh, tcsh or fish, ~user, env -C, sudo -i or --login or another wrapper that changes "+
				"directory, or a path holding $, a backtick or a glob); run it from the ledger's directory, or "+
				"after a plain `cd <dir> &&`. If the command only mentions one of these in text, put that text "+
				"in a file", nil)
		}
	}
	for _, dd := range dirs {
		ledger, off, err := leak.AutoPush(ctx, dd, bd)
		if err != nil {
			return blockHook(stderr, "could not read the ledger's auto-push setting: "+d.SafeErr(err).Error(), nil)
		}
		if ledger && !off {
			return blockHook(stderr, "bd auto-pushes a ledger this command may write, where this guard cannot see "+
				"it. Ask the user to turn it off with `bd config set dolt.auto-push false`", nil)
		}
	}
	if !publishes {
		return nil
	}
	findings, err := leak.Beads(ctx, dirs[0], d, bd)
	if err != nil {
		return blockHook(stderr, "could not scan the ledger: "+d.SafeErr(err).Error(), findings)
	}
	if len(findings) > 0 {
		return blockHook(stderr, "the ledger holds text the denylist forbids", findings)
	}
	return nil
}

// blockHook tells Claude Code to refuse the tool call: the reason goes to
// stderr, which Claude reads, and exit status 2 blocks the call. It does
// not echo the command, which may itself hold the forbidden text.
func blockHook(stderr io.Writer, reason string, findings []leak.Finding) error {
	var b strings.Builder
	fmt.Fprintf(&b, "doneness leak: blocked this command: %s.\n", reason)
	for _, f := range findings {
		b.WriteString("  " + f.String() + "\n")
	}
	if len(findings) > 0 {
		b.WriteString("Stop and give these findings to the user. Do not open the denylist: that copies the forbidden " +
			"text into this session. A past version that holds it stays in Dolt history, which only rebuilding " +
			"the ledger before its first push removes.\n")
	}
	_, _ = io.WriteString(stderr, b.String())
	return exitCode(2)
}
