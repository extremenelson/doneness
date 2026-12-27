package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/extremenelson/doneness/internal/metrics"
)

// runMetrics is `doneness metrics`: how the repository's bead loop did over
// the last days. It only reads. Exit status: 0 complete, 1 printed but the
// host could not be read, 2 error.
func runMetrics(args []string) error {
	fl := newFlags("doneness metrics", "usage: doneness metrics [flags]\n\n"+
		"Reports how this repository's bead loop did: slot utilization, claim-to-MR and\n"+
		"MR-to-merge times, rework reasons, stranded hand-backs and gate refusals, each\n"+
		"with its source. Reads the ledger (bd) and the git host (gh or glab); writes nothing.\n"+
		"Exit status: 0 complete, 1 printed without the host's data, 2 error.\n\nflags:")
	days := fl.Int("days", 7, "how many days back to report")
	asJSON := fl.Bool("json", false, "print JSON instead of the summary")
	if done, err := parse(fl, args, 0); done {
		return err
	}
	// The upper bound keeps the window's start a sensible date.
	if *days < 1 || *days > 36500 {
		fmt.Fprintln(os.Stderr, "doneness: --days must be from 1 to 36500")
		return exitCode(2)
	}
	ctx, stop := signalContext(5 * time.Minute) // for a host that never answers
	defer stop()
	root, err := repoRoot(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	rep, err := metrics.Build(ctx, metrics.Options{Dir: root, From: now.AddDate(0, 0, -*days), Now: now})
	if err != nil {
		fmt.Fprintln(os.Stderr, "doneness:", err)
		return exitCode(2)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(rep)
	} else {
		err = rep.WriteText(os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "doneness: writing the report:", err)
		return exitCode(2)
	}
	if rep.Incomplete() {
		return exitCode(1)
	}
	return nil
}
