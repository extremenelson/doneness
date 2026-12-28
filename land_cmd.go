package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/land"
)

const landUsage = `usage: doneness land hook

A Claude Code PreToolUse hook for Bash and Monitor that keeps the merge with a
human. It reads the tool call on stdin and refuses a git, gh or glab command that

  merges a pull or merge request, or arms auto-merge
  pushes to the target branch or the default branch
  skips the commit and push hooks with --no-verify

or that names one of those tools and that it cannot read. It stops mistakes, not
a determined bypass: the README lists what it does not read.

Exit status: 0 the command may run, 2 refused, with the reason on stderr.`

// landBudget bounds the hook's git reads. When it runs out they fail, and the
// push they were judging is refused.
const landBudget = 20 * time.Second

// runLand is `doneness land`.
func runLand(args []string) error {
	return landMain(args, os.Stdin, os.Stderr)
}

// landMain is runLand with its I/O injectable, for tests.
func landMain(args []string, stdin io.Reader, stderr io.Writer) error {
	fl := newFlags("doneness land", landUsage)
	fl.SetOutput(stderr)
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitCode(gate.ConfigError.ExitCode())
	}
	if fl.NArg() != 1 || fl.Arg(0) != "hook" {
		fl.Usage()
		return exitCode(gate.ConfigError.ExitCode())
	}
	ctx, stop := signalContext(landBudget)
	defer stop()
	if reason := land.Check(ctx, stdin); reason != "" {
		_, _ = fmt.Fprintf(stderr, "doneness land hook: refused this command: %s.\n", reason)
		return exitCode(2)
	}
	return nil
}
