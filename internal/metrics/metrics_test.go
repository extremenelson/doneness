package metrics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	runA = "loop-run:20261202T100000Z-11"
	runB = "loop-run:20261120T090000Z-7"
	runC = "loop-run:20261202T100000Z-12"
	repo = "https://github.com/o/r"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// bead is a ledger row; each comment is "<time> <text>", the time either
// whole or HH:MM on 2026-12-02.
func bead(id, status string, comments ...string) map[string]any {
	cs := []map[string]any{}
	for _, c := range comments {
		when, text, _ := strings.Cut(c, " ")
		if len(when) == len("15:04") {
			when = "2026-12-02T" + when + ":00Z"
		}
		cs = append(cs, map[string]any{"created_at": when, "text": text})
	}
	return map[string]any{"id": id, "status": status, "comments": cs}
}

// week is seven days of loop history with one bead for each outcome.
func week() []map[string]any {
	lost := bead("t-5", "in_progress",
		"13:00 "+runA+" claimed: b5",
		"13:00 "+runA+" dispatched: b5 model=inherited")
	lost["heartbeat_at"] = "2026-12-02T13:30:00Z"
	lost["lease_expires_at"] = "2026-12-02T13:35:00Z"
	return []map[string]any{
		// Before the window, and still waiting for a human.
		bead("t-0", "in_progress",
			"2026-11-20T09:00:00Z "+runB+" claimed: b0",
			"2026-11-20T09:00:00Z "+runB+" dispatched: b0 model=inherited",
			"2026-11-20T10:00:00Z "+runB+" handed back: t-0 | review not converged | n | n | /review (not converged) | 0 | none",
			"2026-11-20T10:01:00Z "+runB+" needs land: b0 at wt0"),
		bead("t-1", "closed",
			"10:00 "+runA+" settled: cap=4 limit=8 parent=t",
			"10:00 "+runA+" claimed: b1",
			"10:00 "+runA+" dispatched: b1 model=inherited",
			"11:00 "+runA+" handed back: t-1 | MR 1 opened | n | n | /review (converged) | 3 | none",
			"11:00 "+runA+" mr: "+repo+"/pull/1"),
		// Sent back once, then landed; its first hand-back was recorded twice.
		bead("t-2", "in_progress",
			"10:00 "+runA+" claimed: b2",
			"10:00 "+runA+" dispatched: b2 model=inherited",
			"10:30 "+runA+" handed back: t-2 | review not converged | n | n | /review (not converged) | 0 | none",
			"10:31 "+runA+" needs land: b2 at wt2",
			"10:40 "+runA+" handed back: t-2 | review not converged | n | n | /review (not converged) | 0 | none",
			"12:00 "+runA+" dispatched: b2 model=inherited",
			"13:00 "+runA+" handed back: t-2 | PR 2 opened | y | n | /review (converged) | 1 | none",
			"13:00 "+runA+" mr: "+repo+"/pull/2"),
		// One refusal, named by the hand-back and again by the release.
		bead("t-3", "open",
			"11:00 "+runA+" claimed: b3",
			"11:00 "+runA+" dispatched: b3 model=inherited",
			"11:30 "+runA+" handed back: t-3 | stopped: leak hook refused a read | n | n | none | 0 | none",
			"11:31 "+runA+" released: refused: leak hook, agent-chosen command"),
		bead("t-4", "open",
			"13:00 "+runA+" claimed: b4",
			"13:00 "+runA+" dispatched: b4 model=inherited",
			"13:10 "+runA+" released: dispatch refused by the auto-mode classifier; no agent ran"),
		lost,
		bead("t-6", "in_progress",
			"13:00 "+runA+" claimed: b6",
			"13:00 "+runA+" dispatched: b6 model=inherited",
			"13:20 "+runA+" handed back: t-6 | MR 3 opened | n | n | /review (converged) | 0 | none",
			"13:20 "+runA+" mr: "+repo+"/pull/3"),
	}
}

const pulls = `[
 {"number":3,"state":"CLOSED","createdAt":"2026-12-02T13:20:00Z","mergedAt":null,"closedAt":"2026-12-02T14:00:00Z"},
 {"number":2,"state":"OPEN","createdAt":"2026-12-02T12:50:00Z","mergedAt":null,"closedAt":null},
 {"number":1,"state":"MERGED","createdAt":"2026-12-02T10:50:00Z","mergedAt":"2026-12-02T12:50:00Z","closedAt":"2026-12-02T12:50:00Z"}]`

// fake answers the commands Build runs from beads and the host's answer.
func fake(t *testing.T, beads []map[string]any, origin, host string, hostErr error) Runner {
	return func(_ context.Context, _, name string, args ...string) ([]byte, error) {
		switch {
		case name == "bd" && strings.Join(args, " ") == "--readonly list --all --limit 0 --label-pattern loop-run:* --json":
			return json.Marshal(beads)
		case name == "bd" && strings.HasPrefix(strings.Join(args, " "), "--readonly show --include-comments --json "):
			var out []map[string]any
			for _, b := range beads {
				if slices.Contains(args, b["id"].(string)) {
					out = append(out, b)
				}
			}
			return json.Marshal(out)
		case name == "git":
			return []byte(origin + "\n"), nil
		case name == "gh" || name == "glab":
			return []byte(host), hostErr
		}
		t.Errorf("unexpected command: %s %v", name, args)
		return nil, errors.New("unexpected")
	}
}

func build(t *testing.T, run Runner) *Report {
	t.Helper()
	r, err := Build(context.Background(), Options{
		From: at("2026-12-01T00:00:00Z"), Now: at("2026-12-08T00:00:00Z"), Run: run,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The JSON form is an interface: a change that breaks this test needs a new
// Schema number unless it only adds a field.
const wantJSON = `{
  "schema": 1,
  "from": "2026-12-01T00:00:00Z",
  "to": "2026-12-08T00:00:00Z",
  "slot_utilization": {
    "source": "SRC_SLOTS",
    "unavailable": "",
    "utilization": 0.286,
    "active_utilization": 0.333,
    "busy_hours": 4,
    "offered_hours": 14,
    "runs": [
      {
        "run": "loop-run:20261202T100000Z-11",
        "cap": 4,
        "from": "2026-12-02T10:00:00Z",
        "to": "2026-12-02T13:30:00Z",
        "busy_hours": 4,
        "active_hours": 3,
        "peak_agents": 3,
        "utilization": 0.286
      }
    ]
  },
  "claim_to_mr": {
    "source": "SRC_CLAIM",
    "unavailable": "",
    "count": 3,
    "unmeasured": 0,
    "median_minutes": 50,
    "p90_minutes": 170,
    "max_minutes": 170
  },
  "mr_to_merge": {
    "source": "SRC_MERGE",
    "unavailable": "",
    "count": 1,
    "open": 1,
    "unmeasured": 0,
    "median_minutes": 120,
    "p90_minutes": 120,
    "max_minutes": 120
  },
  "rework": {
    "source": "SRC_REWORK",
    "unavailable": "",
    "handbacks": 5,
    "with_mr": 3,
    "reworked_beads": 1,
    "reasons": [
      {
        "name": "MR closed without merging",
        "count": 1
      },
      {
        "name": "refused by a gate",
        "count": 1
      },
      {
        "name": "released before a hand-back",
        "count": 1
      },
      {
        "name": "review not converged",
        "count": 1
      }
    ],
    "events": [
      {
        "bead": "t-2",
        "at": "2026-12-02T10:30:00Z",
        "reason": "review not converged",
        "detail": "review not converged"
      },
      {
        "bead": "t-3",
        "at": "2026-12-02T11:30:00Z",
        "reason": "refused by a gate",
        "detail": "stopped: leak hook refused a read"
      },
      {
        "bead": "t-4",
        "at": "2026-12-02T13:10:00Z",
        "reason": "released before a hand-back",
        "detail": "dispatch refused by the auto-mode classifier; no agent ran"
      },
      {
        "bead": "t-6",
        "at": "2026-12-02T14:00:00Z",
        "reason": "MR closed without merging",
        "detail": "https://github.com/o/r/pull/3"
      }
    ]
  },
  "stranded_handbacks": {
    "source": "SRC_STRANDED",
    "unavailable": "",
    "count": 2,
    "still_stranded": 2,
    "events": [
      {
        "bead": "t-0",
        "at": "2026-11-20T10:01:00Z",
        "reason": "needs land",
        "detail": "b0 at wt0",
        "resolved": false
      },
      {
        "bead": "t-2",
        "at": "2026-12-02T10:31:00Z",
        "reason": "needs land",
        "detail": "b2 at wt2",
        "resolved": true
      },
      {
        "bead": "t-5",
        "at": "2026-12-02T13:00:00Z",
        "reason": "no hand-back",
        "detail": "b5 model=inherited",
        "resolved": false
      }
    ]
  },
  "gate_refusals": {
    "source": "SRC_GATES",
    "unavailable": "",
    "count": 2,
    "gates": [
      {
        "name": "auto-mode classifier",
        "count": 1
      },
      {
        "name": "leak hook",
        "count": 1
      }
    ]
  }
}`

func TestReportJSON(t *testing.T) {
	r := build(t, fake(t, week(), "git@github.com:o/r.git", pulls, nil))
	got, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("SRC_SLOTS", srcSlots, "SRC_CLAIM", srcClaim, "SRC_MERGE", srcMerge,
		"SRC_REWORK", srcRework, "SRC_STRANDED", srcStranded, "SRC_GATES", srcGates).Replace(wantJSON)
	if string(got) != want {
		g, w := strings.Split(string(got), "\n"), strings.Split(want, "\n")
		for i := range min(len(g), len(w)) {
			if g[i] != w[i] {
				t.Fatalf("line %d:\n got %s\nwant %s\n\nwhole:\n%s", i+1, g[i], w[i], got)
			}
		}
		t.Fatalf("got %d lines, want %d:\n%s", len(g), len(w), got)
	}
}

func TestTextNamesEveryMetricAndSource(t *testing.T) {
	beads := week()
	beads[0]["comments"].([]map[string]any)[3]["text"] = runB + " needs land: b0 at \x1b[2Jwt\u202e"
	r := build(t, fake(t, beads, "git@github.com:o/r.git", pulls, nil))
	var b bytes.Buffer
	if err := r.WriteText(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Slot utilization: 29%", "Claim to MR: median 50m, p90 2h50m", "MR to merge: median 2h0m",
		"Rejection and rework:", "Stranded hand-backs:", "Gate refusals: 2",
		srcSlots, srcClaim, srcMerge, srcRework, srcStranded, srcGates,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in:\n%s", want, b.String())
		}
	}
	if strings.ContainsAny(b.String(), "\x1b\u202e") {
		t.Errorf("ledger text reached the terminal raw:\n%q", b.String())
	}
}

// A host that cannot be read leaves the ledger's metrics standing, and says
// so on each metric that needed it.
func TestHostUnavailable(t *testing.T) {
	for name, run := range map[string]Runner{
		"gh fails":   fake(t, week(), "git@github.com:o/r.git", "", errors.New("gh: not logged in")),
		"not JSON":   fake(t, week(), "git@github.com:o/r.git", "oops", nil),
		"odd origin": fake(t, week(), "/srv/git/r.git", pulls, nil),
	} {
		t.Run(name, func(t *testing.T) {
			r := build(t, run)
			for _, why := range []string{r.ClaimToMR.Unavailable, r.MRToMerge.Unavailable, r.Rework.Unavailable} {
				if why == "" {
					t.Error("a host metric does not say it is unavailable")
				}
			}
			if !r.Incomplete() || r.ClaimToMR.Median != nil || r.GateRefusals.Count != 2 || r.Slots.Busy != 4 {
				t.Errorf("got %+v", r)
			}
		})
	}
}

func TestGitLab(t *testing.T) {
	beads := []map[string]any{bead("t-1", "closed",
		"10:00 "+runA+" claimed: b1",
		"11:00 "+runA+" mr: https://gitlab.example.com/g/s/r/-/merge_requests/7",
		"11:01 "+runA+" mr: https://gitlab.example.com/other/r/-/merge_requests/8")}
	r := build(t, fake(t, beads, "ssh://git@gitlab.example.com:22/g/s/r.git",
		`[{"iid":7,"state":"merged","created_at":"2026-12-02T10:30:00.123Z","merged_at":"2026-12-02T11:30:00.123Z","closed_at":null}]`, nil))
	if c := r.ClaimToMR; c.Count != 1 || *c.Median != 30 || c.Unmeasured != 1 {
		t.Errorf("claim to MR = %+v", c)
	}
	if m := r.MRToMerge; m.Count != 1 || *m.Median != 60 {
		t.Errorf("MR to merge = %+v", m)
	}
}

// A live agent counts to now; a claim released with no work done is not part
// of the next claim's cycle time.
func TestLiveAgentAndReclaim(t *testing.T) {
	b := bead("t-1", "in_progress",
		"2026-12-03T00:00:00Z "+runA+" settled: cap=2 limit=4",
		"2026-12-03T00:00:00Z "+runA+" claimed: b",
		"2026-12-03T01:00:00Z "+runA+" released: stale match cleared",
		"2026-12-07T22:00:00Z "+runA+" claimed: b",
		"2026-12-07T22:00:00Z "+runA+" dispatched: b model=inherited",
		"2026-12-07T23:00:00Z "+runA+" mr: "+repo+"/pull/1")
	b["lease_expires_at"] = "2026-12-08T00:04:00Z"
	r := build(t, fake(t, []map[string]any{b}, repo+".git",
		`[{"number":1,"state":"OPEN","createdAt":"2026-12-07T22:45:00Z"}]`, nil))
	if r.Slots.Busy != 2 || len(r.Stranded.Events) != 0 {
		t.Errorf("busy = %v, stranded = %+v", r.Slots.Busy, r.Stranded.Events)
	}
	if *r.ClaimToMR.Median != 45 {
		t.Errorf("claim to MR = %v", *r.ClaimToMR.Median)
	}
}

// The loop heartbeats between agents, not while they run, so a lease that ran
// out does not make an agent lost; hours without a sign of it do.
func TestQuietAgent(t *testing.T) {
	b := bead("t-1", "in_progress",
		"2026-12-07T22:00:00Z "+runA+" settled: cap=2 limit=4",
		"2026-12-07T22:00:00Z "+runA+" claimed: b",
		"2026-12-07T22:00:00Z "+runA+" dispatched: b model=inherited")
	b["heartbeat_at"] = "2026-12-07T22:00:00Z"
	b["lease_expires_at"] = "2026-12-07T22:05:00Z"
	r := build(t, fake(t, []map[string]any{b}, "", "", nil))
	if r.Slots.Busy != 2 || len(r.Stranded.Events) != 0 {
		t.Errorf("busy = %v, stranded = %+v", r.Slots.Busy, r.Stranded.Events)
	}
}

// A human releases a dead run's bead days later under the run's own label.
func TestLateRelease(t *testing.T) {
	r := build(t, fake(t, []map[string]any{bead("t-1", "open",
		"10:00 "+runA+" settled: cap=2 limit=4",
		"10:00 "+runA+" claimed: b",
		"10:00 "+runA+" dispatched: b model=inherited",
		"11:00 "+runA+" progress: still working",
		"2026-12-05T10:00:00Z "+runA+" released: dead run")}, "", "", nil))
	if s := r.Slots; s.Busy != 1 || s.Offered != 2 {
		t.Errorf("slots = %+v", s)
	}
	if s := r.Stranded; s.Count != 1 || s.Still != 0 || s.Events[0].Reason != "no hand-back" {
		t.Errorf("stranded = %+v", s)
	}
}

// A dead run's bead reclaimed by hand has no release: the next run's claim
// ends the lost agent, and that run's time and heartbeats are not its own.
func TestTakenOver(t *testing.T) {
	for name, after := range map[string][]string{
		"held":                         nil,
		"released":                     {"2026-12-07T23:00:00Z " + runC + " released: blocked again"},
		"dispatched":                   {"2026-12-07T22:00:01Z " + runC + " dispatched: b", "2026-12-07T22:00:01Z " + runC + " handed back: t-1 | MR 1 opened"},
		"late release of the dead run": {"2026-12-07T23:30:00Z " + runA + " released: dead run"},
	} {
		t.Run(name, func(t *testing.T) {
			b := bead("t-1", "in_progress", append([]string{
				"10:00 " + runA + " settled: cap=2 limit=4",
				"10:00 " + runA + " claimed: b",
				"10:00 " + runA + " dispatched: b",
				"11:00 " + runA + " progress: still working",
				"2026-12-07T22:00:00Z " + runC + " claimed: b"}, after...)...)
			b["heartbeat_at"] = "2026-12-07T22:00:00Z"
			r := build(t, fake(t, []map[string]any{b}, repo, "[]", nil))
			if s := r.Slots; s.Busy != 1 || s.Offered != 2 {
				t.Errorf("slots = %+v", s)
			}
			if s := r.Stranded; s.Count != 1 || s.Still != 0 || len(r.Rework.Events) != 0 {
				t.Errorf("stranded = %+v, rework = %+v", s, r.Rework.Events)
			}
		})
	}
}

// A heartbeat written after the report's clock was read is a sign of life.
func TestHeartbeatAfterNow(t *testing.T) {
	b := bead("t-1", "in_progress", "2026-12-07T14:00:00Z "+runA+" claimed: b", "2026-12-07T14:00:00Z "+runA+" dispatched: b")
	b["heartbeat_at"] = "2026-12-08T00:00:01Z"
	r := build(t, fake(t, []map[string]any{b}, "", "", nil))
	if r.Slots.Busy != 10 || len(r.Stranded.Events) != 0 {
		t.Errorf("busy = %v, stranded = %+v", r.Slots.Busy, r.Stranded.Events)
	}
}

// What each sequence of entries after a dispatch adds up to.
func TestOutcomes(t *testing.T) {
	const back = " handed back: t-1 | "
	for name, c := range map[string]struct {
		status           string
		after            []string
		withMR, reworked int
		reasons, gates   string
		stranded         string // "<reason> <resolved>"
	}{
		"mr entry corrects an odd status": {"in_progress",
			[]string{"11:00 " + runA + back + "MR !1 opened | n", "11:01 " + runA + " mr: " + repo + "/pull/1"}, 1, 0, "", "", ""},
		"mr entry corrects a missing report line": {"in_progress",
			[]string{"11:00 " + runA + " handed back: <no report line>", "11:01 " + runA + " mr: " + repo + "/pull/1"}, 1, 0, "", "", ""},
		"nothing followed": {"in_progress",
			[]string{"11:00 " + runA + back + "stopped: no disk | n"}, 0, 0, "agent stopped", "", "handed back without an MR false"},
		"release names the gate": {"open",
			[]string{"11:00 " + runA + back + "stopped | n", "11:01 " + runA + " released: refused: leak hook, agent-chosen command"},
			0, 0, "refused by a gate", "leak hook", ""},
		"release keeps the branch": {"open",
			[]string{"11:00 " + runA + back + "stopped | n", "11:01 " + runA + " released: spent; branch kept: b"},
			0, 0, "agent stopped", "", "needs land false"},
		"review unfinished": {"in_progress",
			[]string{"11:00 " + runA + " review unfinished: no row"}, 0, 0, "review unfinished", "", "no hand-back false"},
		"sent back twice is one bead": {"in_progress",
			[]string{
				"11:00 " + runA + back + "review not converged | n", "11:01 " + runA + " dispatched: b",
				"12:00 " + runA + back + "MR 1 opened | n", "12:01 " + runA + " dispatched: b",
				"13:00 " + runA + back + "review not converged | n", "13:01 " + runA + " dispatched: b",
				"14:00 " + runA + back + "MR 1 opened | n"},
			2, 1, "review not converged,review not converged", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := bead("t-1", c.status, append([]string{"10:00 " + runA + " claimed: b", "10:00 " + runA + " dispatched: b"}, c.after...)...)
			r := build(t, fake(t, []map[string]any{b}, repo, "[]", nil))
			var reasons, gates, stranded []string
			for _, e := range r.Rework.Events {
				reasons = append(reasons, e.Reason)
			}
			for _, g := range r.GateRefusals.Gates {
				gates = append(gates, g.Name)
			}
			for _, e := range r.Stranded.Events {
				stranded = append(stranded, fmt.Sprintf("%s %t", e.Reason, e.Resolved))
			}
			got := fmt.Sprintf("%d %d [%s] [%s] [%s]", r.Rework.WithMR, r.Rework.Reworked,
				strings.Join(reasons, ","), strings.Join(gates, ","), strings.Join(stranded, ","))
			if want := fmt.Sprintf("%d %d [%s] [%s] [%s]", c.withMR, c.reworked, c.reasons, c.gates, c.stranded); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}

// A run whose cap cannot be told counts its agents' hours but no ratio.
func TestUnknownCap(t *testing.T) {
	r := build(t, fake(t, []map[string]any{
		bead("t-1", "open", "10:00 "+runA+" settled: cap=2 limit=4", "10:00 "+runA+" dispatched: b", "11:00 "+runA+" handed back: x"),
		bead("t-2", "open", "10:00 "+runC+" settled: cap=4 limit=8", "10:00 "+runC+" settled: cap=2 limit=8",
			"10:00 "+runC+" dispatched: b", "11:00 "+runC+" handed back: x"),
	}, "", "", nil))
	s := r.Slots
	if s.Busy != 2 || s.Offered != 2 || *s.Utilization != 0.5 || s.Runs[1].Cap != nil || s.Runs[1].Utilization != nil {
		t.Errorf("slots = %+v", s)
	}
}

// Another run's claim starts the clock again, and a merge request the host
// does not list is counted once, on both metrics.
func TestReclaimedByAnotherRunAndMissingMR(t *testing.T) {
	r := build(t, fake(t, []map[string]any{bead("t-1", "in_progress",
		"2026-12-01T10:00:00Z "+runA+" claimed: b",
		"2026-12-01T11:00:00Z "+runA+" handed back: t-1 | stopped: scope cap (needs-spec) | n",
		"2026-12-05T10:00:00Z "+runC+" claimed: b",
		"2026-12-05T11:00:00Z "+runC+" mr: "+repo+"/pull/1",
		"2026-12-05T12:00:00Z "+runC+" mr: "+repo+"/pull/9",
		"2026-12-05T13:00:00Z "+runC+" mr: "+repo+"/pull/9")}, repo,
		`[{"number":1,"state":"OPEN","createdAt":"2026-12-05T10:50:00Z"}]`, nil))
	if c := r.ClaimToMR; *c.Median != 50 || c.Unmeasured != 1 {
		t.Errorf("claim to MR = %+v, median %v", c, *c.Median)
	}
	if m := r.MRToMerge; m.Open != 1 || m.Unmeasured != 1 {
		t.Errorf("MR to merge = %+v", m)
	}
}

func TestGitLabPages(t *testing.T) {
	pages := 0
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name != "glab" {
			return fake(t, []map[string]any{bead("t-1", "closed", "10:00 "+runA+" claimed: b1",
				"11:00 "+runA+" mr: https://gitlab.com/g/r/-/merge_requests/7")}, "git@gitlab.com:g/r.git", "", nil)(ctx, dir, name, args...)
		}
		pages++
		if args[len(args)-1] == "2" {
			return []byte(`[{"iid":7,"state":"opened","created_at":"2026-12-02T10:30:00Z"}]`), nil
		}
		rows := make([]string, pageSize)
		for i := range rows {
			rows[i] = fmt.Sprintf(`{"iid":%d,"state":"closed","created_at":"2026-12-03T10:30:00Z"}`, 1000+i)
		}
		return []byte("[" + strings.Join(rows, ",") + "]"), nil
	}
	if r := build(t, run); r.ClaimToMR.Count != 1 || pages != 2 {
		t.Errorf("claim to MR = %+v after %d pages", r.ClaimToMR, pages)
	}
}

func TestEmptyLedger(t *testing.T) {
	r := build(t, fake(t, []map[string]any{}, "git@github.com:o/r.git", "[]", nil))
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte(`"runs":null`)) || !bytes.Contains(out, []byte(`"utilization":null`)) || r.Incomplete() {
		t.Errorf("got %s", out)
	}
	if err := r.WriteText(&bytes.Buffer{}); err != nil {
		t.Error(err)
	}
}

// A ledger that cannot be read in full is an error, not a report of zeros.
func TestLedgerErrors(t *testing.T) {
	list := `[{"id":"t-1"},{"id":"t-2"}]`
	for name, c := range map[string]struct {
		list, show string
		err        error
	}{
		"bd fails":     {err: errors.New("no ledger")},
		"list garbled": {list: "x"},
		"flag as id":   {list: `[{"id":"--db"}]`, show: `[{"id":"--db"}]`},
		"bead missing": {list: list, show: `[{"id":"t-1"}]`},
		"bead twice":   {list: list, show: `[{"id":"t-1"},{"id":"t-1"},{"id":"t-2"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Build(context.Background(), Options{Now: at("2026-12-08T00:00:00Z"),
				Run: func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
					if slices.Contains(args, "list") {
						return []byte(c.list), c.err
					}
					return []byte(c.show), nil
				}})
			if err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestHandbackReason(t *testing.T) {
	for text, want := range map[string]string{
		"t-1 | review not converged | n | n | x | 0 | none":          "review not converged",
		"t-1 | stopped: scope cap (spec-blocked) | n | n | x | 0 |":  "scope cap",
		"t-1 | stopped: leak hook refused a read | n | n | x | 0 |":  "refused by a gate",
		"t-1 | stopped: node 22, .nvmrc wants 24 | n | n | x | 0 | ": "agent stopped",
		"<no report line>": "no report line",
		"t-1 | nothing to do | n | n | none | 0 | none": "handed back without an MR",
	} {
		status := handbackStatus(text)
		if got := handbackReason(status, gateOf(status)); got != want {
			t.Errorf("reason of %q = %q, want %q", text, got, want)
		}
	}
}

func TestGateOf(t *testing.T) {
	for text, want := range map[string]string{
		"stopped: leak hook refused an inline edit script":              "leak hook",
		"dispatch refused by the auto-mode classifier; no agent ran":    "auto-mode classifier",
		"stopped: land gate refused the push":                           "land gate",
		"stopped: worktree check denied a command":                      "worktree check",
		"stopped: learnings-log refused":                                "gate not named",
		"stopped: blocked by the leak hook":                             "leak hook",
		"stopped: blocked by t-9":                                       "",
		"stopped: scope cap":                                            "",
		"rescoped on owner triage; hook false positive filed elsewhere": "",
	} {
		if got := gateOf(text); got != want {
			t.Errorf("gateOf(%q) = %q, want %q", text, got, want)
		}
	}
}
