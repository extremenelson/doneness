// doneness makes repositories safe for parallel Claude Code agents: an
// enforced definition of done. `doneness adopt` retrofits a repository,
// `doneness check` runs its check, `doneness status` reports whether a tree
// is proven, `doneness hook` is the Claude Code Stop hook, `doneness handback`
// is a SubagentStop hook that refuses once to leave work unlanded, `doneness
// leak` finds text a private denylist forbids before it is published, `doneness
// land hook` refuses a command that would merge without a human, `doneness new`
// scaffolds a Go project with the gate wired in, `doneness metrics` reports how
// a repository's bead loop is doing, `doneness risk` rates a change by the paths
// it touches, `doneness scenarios` checks that a branch left the acceptance
// scenarios alone and that they pass, and `doneness upgrade` moves the doneness
// version a repository pins.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/extremenelson/doneness/internal/gate"
)

func main() {
	args := os.Args[1:]
	if filepath.Base(os.Args[0]) == helperName {
		// git runs the remote helper as git-remote-doneness <remote> <url>.
		args = append([]string{"leak", "remote-helper"}, args...)
	}
	if err := run(args); err != nil {
		var ec exitCode
		if errors.As(err, &ec) {
			os.Exit(int(ec))
		}
		fmt.Fprintln(os.Stderr, "doneness:", err)
		os.Exit(1)
	}
}

// exitCode is an error that carries a specific process exit status; the
// command has already reported what happened.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

const usage = `usage: doneness <command> [flags]

commands:
  adopt          add the done-gate to this repository (dry run unless --apply)
  check          run this repository's check and record a receipt when it passes
  status [<rev>] is the tree proven, and which hooks are registered? never runs the check
  hook           the Claude Code Stop hook (adopt and new install all three hooks)
  handback       the SubagentStop hook: refuse once a stop that leaves work unlanded
  leak <mode>    find text a private denylist forbids, before it is published
  land hook      the PreToolUse hook that leaves merging to a human
  intake         open or update a bead from an alarm, failed deploy or error spike
  new <name>     scaffold a new Go project with the gate wired in
  metrics        report how this repository's bead loop is doing
  risk <range>   print the risk level of a change, from the paths it touches
  scenarios      are the acceptance scenarios unchanged since a commit, and do they pass?
  upgrade        move the doneness version this repository pins, on a new branch
  version        print this binary's version

Run doneness <command> -h for a command's flags.
`

// run routes to a subcommand.
func run(args []string) error {
	if len(args) == 0 {
		_, _ = io.WriteString(os.Stderr, usage)
		return exitCode(2)
	}
	switch args[0] {
	case "adopt":
		return runAdopt(args[1:])
	case "check":
		return runCheck(args[1:])
	case "status":
		return runStatus(args[1:])
	case "hook":
		return runHook(args[1:])
	case "handback":
		return runHandback(args[1:])
	case "new":
		return runNew(args[1:])
	case "leak":
		return runLeak(args[1:])
	case "land":
		return runLand(args[1:])
	case "intake":
		return runIntake(args[1:])
	case "metrics":
		return runMetrics(args[1:])
	case "risk":
		return runRisk(args[1:])
	case "scenarios":
		return runScenarios(args[1:])
	case "upgrade":
		return runUpgrade(args[1:])
	case "version", "--version":
		fmt.Println(gate.Version())
		return nil
	case "help", "-h", "-help", "--help":
		_, _ = io.WriteString(os.Stdout, usage)
		return nil
	}
	_, _ = fmt.Fprintf(os.Stderr, "doneness: unknown command %q\n\n%s", args[0], usage)
	return exitCode(2)
}
