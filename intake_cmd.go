package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/intake"
	"github.com/extremenelson/doneness/internal/leak"
)

const intakeUsage = `usage: doneness intake [--acceptance <text>] < signal.json

Records production signals (alarms, failed deploys, error spikes) as beads in
the current directory's ledger. Reads one or more JSON objects on stdin. The
first signal with a given source and key creates a bead; a repeat adds a comment
to it while it is open. The payload and recipes are in docs/signal-intake.md.

The kind "correction" is for the bead loop's sweep: a merge request a person
rejected or changed. It files one question for the owner. A repeat prints
"exists" and adds nothing, unless the open bead has lost its evidence.

Lines that match the leak denylist are withheld. The ledger is not pushed.

Exit status: 0 all recorded, 1 some not recorded (stderr numbers them, or says
"nothing recorded"; send those again), 2 a bad payload or a setup error, with
nothing recorded.

flags:`

// intakeBudget bounds the wait for another run's lock, and then the work.
const intakeBudget = 5 * time.Minute

// runIntake is `doneness intake`.
func runIntake(args []string) error {
	return intakeMain(args, os.Stdin, os.Stdout, os.Stderr, leak.RunBd)
}

// intakeMain is runIntake with its I/O and bd injectable, for tests.
func intakeMain(args []string, stdin io.Reader, stdout, stderr io.Writer, bd leak.BdRunner) error {
	fl := newFlags("doneness intake", intakeUsage)
	fl.SetOutput(stderr)
	acceptance := fl.String("acceptance", "", "acceptance criteria for a bead this run creates; without them the readiness lint holds it")
	if done, err := parse(fl, args, 0); done {
		return err
	}
	// doneness.requireDenylist covers the leak modes, not intake, which
	// records a signal without a denylist rather than lose it, and never
	// pushes the ledger itself.
	d, err := loadDenylist("", stderr, nil)
	if err != nil {
		return err
	}
	deny := func(line string) bool { return d != nil && len(d.Scan("", line)) > 0 }
	// report prints err, less any denylisted text a bd error or a payload
	// quotes in it.
	report := func(what string, err error) {
		if d != nil {
			err = d.SafeErr(err)
		}
		_, _ = fmt.Fprintf(stderr, "doneness intake: %s%v\n", what, err)
	}
	setupErr := func(err error) error {
		report("", err)
		return exitCode(gate.ConfigError.ExitCode())
	}

	signals, err := intake.Read(stdin)
	if err != nil {
		return setupErr(err)
	}
	criteria := strings.TrimSpace(intake.Clean(*acceptance, deny))
	if strings.Contains(criteria, intake.Withheld) {
		// The stand-in text would pass the readiness lint as criteria.
		return setupErr(errors.New("--acceptance matches the leak denylist"))
	}
	dir, err := os.Getwd()
	if err != nil {
		return setupErr(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return setupErr(err)
	}

	// One run at a time on this machine, so two deliveries of one alarm
	// cannot both find no bead and create one each.
	waitCtx, stopWait := signalContext(intakeBudget)
	defer stopWait()
	lock, err := gate.AcquireSlot(waitCtx, filepath.Join(cache, "doneness", "intake"), 1, nil)
	if err != nil {
		if waitCtx.Err() == nil {
			return setupErr(err)
		}
		report("nothing recorded, stopped while waiting for another intake: ", err)
		return exitCode(1)
	}
	defer func() { _ = lock.Release() }()

	ctx, stop := signalContext(intakeBudget)
	defer stop()
	failed := false
	for i, s := range signals {
		id, did, err := intake.Record(ctx, dir, s, criteria, deny, bd)
		if err != nil {
			failed = true
			where := ""
			if did == intake.Created {
				where = " (created " + id + " without its evidence)"
			}
			report(fmt.Sprintf("signal %d not recorded%s: ", i+1, where), err)
			continue
		}
		_, _ = fmt.Fprintln(stdout, did, id)
	}
	if failed {
		return exitCode(1)
	}
	return nil
}
