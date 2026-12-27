// Package metrics reports how a repository's bead loop is doing: how full its
// agent slots are, how long work takes to reach a merge request and a merge,
// and where it comes back or stops. It only reads, from three places: the
// beads (bd), the run-state entries the bead-loop skill writes as comments on
// them, and the merge requests on the git host.
package metrics

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Schema is the version of the report's JSON form. Adding a field keeps it;
// renaming, removing or redefining one raises it.
const Schema = 1

// What each metric is read from, printed with it.
const (
	srcSlots    = "run state (bd comments): settled cap; dispatched to handed back or released, over each run's first to last entry"
	srcClaim    = "run state (bd comments): claimed, mr; host: MR created"
	srcMerge    = "run state (bd comments): mr; host: MR created, merged"
	srcRework   = "run state (bd comments): handed back, review unfinished, released; host: MRs closed without merging"
	srcStranded = "run state (bd comments): needs land, handed back, dispatched, released (branch kept); bd: status, heartbeat (no sign for 4h: lost)"
	srcGates    = "run state (bd comments): handed back, released; only refusals that stopped an agent are recorded, and the gate is read from their text"
)

// lostAfter is how long a dispatched bead goes without an entry or heartbeat
// before its agent counts as lost. The loop heartbeats when it refills a slot
// or polls, not while its agents run, so the bead's lease of minutes says
// nothing; this is meant to outlast a long agent.
const lostAfter = 4 * time.Hour

// Runner runs a command in dir and returns its stdout. Tests replace it.
type Runner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

// Exec is the Runner that runs the command on PATH, its stderr in the error.
func Exec(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Options configures Build.
type Options struct {
	Dir  string    // the repository
	From time.Time // the window's start; an event counts by its own time
	Now  time.Time // the window's end
	Run  Runner    // nil: Exec
}

// Report is the report's JSON form. In every metric, unavailable is empty, or
// says what could not be read, and then the numbers leave that part out.
type Report struct {
	Schema       int       `json:"schema"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	Slots        Slots     `json:"slot_utilization"`
	ClaimToMR    ClaimToMR `json:"claim_to_mr"`
	MRToMerge    MRToMerge `json:"mr_to_merge"`
	Rework       Rework    `json:"rework"`
	Stranded     Stranded  `json:"stranded_handbacks"`
	GateRefusals Gates     `json:"gate_refusals"`
}

// Origin is where a metric comes from and what of it could not be read.
type Origin struct {
	Source      string `json:"source"`
	Unavailable string `json:"unavailable"`
}

// Slots is agent time against the time the runs' caps offered. A ratio is
// null when nothing was offered; runs with no readable cap are left out of it.
type Slots struct {
	Origin
	Utilization *float64 `json:"utilization"`        // busy / offered, over the runs with a cap
	Active      *float64 `json:"active_utilization"` // the same, only while an agent ran
	Busy        float64  `json:"busy_hours"`         // over every run, a cap or not
	Offered     float64  `json:"offered_hours"`
	Runs        []Run    `json:"runs"`
}

// Run is one loop run's share of Slots, clipped to the window.
type Run struct {
	Run         string    `json:"run"`
	Cap         *int      `json:"cap"` // null: no settled entry, or two that differ
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	Busy        float64   `json:"busy_hours"`
	Active      float64   `json:"active_hours"` // time with at least one agent
	Peak        int       `json:"peak_agents"`
	Utilization *float64  `json:"utilization"`
}

// Spread summarizes durations in minutes; null when there is none. P90 is
// the nearest rank.
type Spread struct {
	Median *float64 `json:"median_minutes"`
	P90    *float64 `json:"p90_minutes"`
	Max    *float64 `json:"max_minutes"`
}

// ClaimToMR is the time from a bead's claim to its merge request, for the
// merge requests created in the window. A release, or another run's claim,
// starts it over.
type ClaimToMR struct {
	Origin
	Count      int `json:"count"`
	Unmeasured int `json:"unmeasured"` // no such MR in the host's answer, or no claim before it
	Spread
}

// MRToMerge is the time from creation to merge, for the loop's merge requests
// merged in the window. Open counts those still waiting, whatever their age.
type MRToMerge struct {
	Origin
	Count int `json:"count"`
	Open  int `json:"open"`
	// Unmeasured counts the loop's merge requests, whatever their age, that
	// the host's answer lacks: older than hostLimit, or of a renamed origin.
	Unmeasured int `json:"unmeasured"`
	Spread
}

// Rework is the hand-backs, and why work came back instead of merging.
type Rework struct {
	Origin
	Handbacks int     `json:"handbacks"`
	WithMR    int     `json:"with_mr"`
	Reworked  int     `json:"reworked_beads"` // beads handed back with an MR after a hand-back without one
	Reasons   []Count `json:"reasons"`
	Events    []Event `json:"events"`
}

// Stranded is work an agent left that waits for a human: a needs land entry, a
// release that kept its branch, or a dispatch or hand-back the run never
// followed up. It lists those from the window and every older one not yet
// resolved.
type Stranded struct {
	Origin
	Count  int             `json:"count"` // from the window
	Still  int             `json:"still_stranded"`
	Events []StrandedEvent `json:"events"`
}

// Gates counts the refusals that stopped an agent, by the gate that refused.
type Gates struct {
	Origin
	Count int     `json:"count"`
	Gates []Count `json:"gates"`
}

// Count is how often a name was seen.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Event is one thing that happened to a bead. Detail is the ledger's text.
type Event struct {
	Bead   string    `json:"bead"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	Detail string    `json:"detail"`
}

// StrandedEvent is an Event and whether the bead has moved on since.
type StrandedEvent struct {
	Event
	Resolved bool `json:"resolved"`
}

// Incomplete reports whether some source could not be read.
func (r *Report) Incomplete() bool {
	for _, o := range []Origin{r.Slots.Origin, r.ClaimToMR.Origin, r.MRToMerge.Origin,
		r.Rework.Origin, r.Stranded.Origin, r.GateRefusals.Origin} {
		if o.Unavailable != "" {
			return true
		}
	}
	return false
}

// issue is the part of a bd issue the report reads.
type issue struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Heartbeat time.Time `json:"heartbeat_at"`
	Comments  []struct {
		At   time.Time `json:"created_at"`
		Text string    `json:"text"`
	} `json:"comments"`
}

// entry is one run-state entry: `<run label> <kind>: <text>`.
type entry struct {
	at              time.Time
	run, kind, text string
}

var (
	entryRE  = regexp.MustCompile(`^(loop-run:[0-9]{8}T[0-9]{6}Z-[0-9]+) ([a-z][a-z -]*):(.*)$`)
	idRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	capRE    = regexp.MustCompile(`^cap=([1-9][0-9]{0,3}) limit=`)
	openedRE = regexp.MustCompile(`^(?:MR|PR) [0-9]+ opened\b`)
	mrPathRE = regexp.MustCompile(`^(.+?)(?:/pull|/-/merge_requests)/([0-9]+)$`)
)

// entries returns i's run-state entries, oldest first. Two entries written in
// one second keep bd's order, a claim first.
func (i issue) entries() []entry {
	var es []entry
	for _, c := range i.Comments {
		for _, line := range strings.Split(c.Text, "\n") {
			if m := entryRE.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
				es = append(es, entry{at: c.At, run: m[1], kind: m[2], text: strings.TrimSpace(m[3])})
			}
		}
	}
	slices.SortStableFunc(es, func(a, b entry) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return cmp.Compare(btoi(b.kind == "claimed"), btoi(a.kind == "claimed"))
	})
	return es
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// span is a stretch of time, such as one agent's work.
type span struct{ from, to time.Time }

func (s span) clip(w span) span {
	if s.from.Before(w.from) {
		s.from = w.from
	}
	if s.to.After(w.to) {
		s.to = w.to
	}
	return s
}

func (s span) hours() float64 { return max(s.to.Sub(s.from).Hours(), 0) }

// loopRun is what the entries of one run add up to.
type loopRun struct {
	span
	cap    int
	badCap bool
	agents []span
}

// mrRef is a merge request an entry names for a bead.
type mrRef struct {
	url  string
	at   time.Time // the entry's
	bead int
}

// mergeRequest is one merge request as the host reports it.
type mergeRequest struct {
	created, merged, closed time.Time
	open                    bool
}

// builder gathers the report from the beads, one at a time.
type builder struct {
	window  span
	runs    map[string]*loopRun
	refs    []mrRef
	reasons map[string]int
	gates   map[string]int
	rep     *Report
}

// Build reads the ledger and the host and returns the report. A ledger that
// cannot be read in full is an error; a host that cannot be read is said on
// the metrics that needed it.
func Build(ctx context.Context, o Options) (*Report, error) {
	if o.Run == nil {
		o.Run = Exec
	}
	issues, err := readIssues(ctx, o)
	if err != nil {
		return nil, err
	}
	b := &builder{
		window: span{o.From, o.Now}, runs: map[string]*loopRun{},
		reasons: map[string]int{}, gates: map[string]int{},
		rep: &Report{
			Schema: Schema, From: o.From, To: o.Now,
			Slots:        Slots{Origin: Origin{Source: srcSlots}, Runs: []Run{}},
			ClaimToMR:    ClaimToMR{Origin: Origin{Source: srcClaim}},
			MRToMerge:    MRToMerge{Origin: Origin{Source: srcMerge}},
			Rework:       Rework{Origin: Origin{Source: srcRework}, Events: []Event{}},
			Stranded:     Stranded{Origin: Origin{Source: srcStranded}, Events: []StrandedEvent{}},
			GateRefusals: Gates{Origin: Origin{Source: srcGates}},
		},
	}
	all := make([][]entry, len(issues))
	for i, is := range issues {
		all[i] = is.entries()
		b.bead(i, is, all[i])
	}
	b.slots()
	b.host(ctx, o, issues, all)

	r := b.rep
	r.Rework.Reasons, r.GateRefusals.Gates = counts(b.reasons), counts(b.gates)
	slices.SortStableFunc(r.Rework.Events, compareEvents)
	slices.SortStableFunc(r.Stranded.Events, func(a, b StrandedEvent) int { return compareEvents(a.Event, b.Event) })
	return r, nil
}

func compareEvents(a, b Event) int {
	return cmp.Or(a.At.Compare(b.At), strings.Compare(a.Bead, b.Bead))
}

// readIssues reads every bead a loop run has claimed, with its comments.
func readIssues(ctx context.Context, o Options) ([]issue, error) {
	out, err := o.Run(ctx, o.Dir, "bd", "--readonly", "list", "--all", "--limit", "0", "--label-pattern", "loop-run:*", "--json")
	if err != nil {
		return nil, err
	}
	var listed []issue
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, fmt.Errorf("reading bd list: %w", err)
	}
	want := map[string]bool{}
	var ids []string
	for _, i := range listed {
		// An ID is passed to bd show, so it must not read as a flag.
		if !idRE.MatchString(i.ID) || want[i.ID] {
			return nil, fmt.Errorf("reading bd list: %q is a repeated ID or not a bead's", i.ID)
		}
		want[i.ID] = true
		ids = append(ids, i.ID)
	}
	var issues []issue
	for chunk := range slices.Chunk(ids, 100) {
		out, err := o.Run(ctx, o.Dir, "bd", append([]string{"--readonly", "show", "--include-comments", "--json"}, chunk...)...)
		if err != nil {
			return nil, err
		}
		var shown []issue
		if err := json.Unmarshal(out, &shown); err != nil {
			return nil, fmt.Errorf("reading bd show: %w", err)
		}
		for _, i := range shown {
			if !want[i.ID] {
				return nil, fmt.Errorf("reading bd show: %q was not asked for, or came twice", i.ID)
			}
			delete(want, i.ID)
		}
		issues = append(issues, shown...)
	}
	if len(want) > 0 {
		return nil, fmt.Errorf("reading bd show: %d of %d beads are missing", len(want), len(ids))
	}
	return issues, nil
}

// bead walks one bead's entries.
func (b *builder) bead(n int, is issue, es []entry) {
	var (
		agent    *entry                   // the dispatch not yet handed back
		stranded *StrandedEvent           // not yet resolved
		pending  *entry                   // a hand-back that nothing has followed
		last     string                   // the last hand-back's text since the dispatch
		worked   bool                     // dispatched since the last release or hand-back
		sentBack bool                     // handed back without an MR, and not with one since
		reworked bool                     // counted in Reworked
		holder   string                   // the run that last claimed or dispatched
		seen     = map[string]time.Time{} // each run's last entry here
	)
	// alive is the last sign of run on this bead up to until. bd keeps only
	// the latest heartbeat, which is the holder's.
	alive := func(run string, until time.Time) time.Time {
		if run != holder || is.Heartbeat.After(until) {
			return seen[run]
		}
		return maxTime(seen[run], is.Heartbeat)
	}
	strand := func(e entry, reason string) {
		if stranded == nil {
			stranded = &StrandedEvent{Event: Event{Bead: is.ID, At: e.at, Reason: reason, Detail: e.text}}
		}
	}
	resolve := func(done bool) {
		if stranded != nil {
			stranded.Resolved = done
			in := b.in(stranded.At)
			if in || !done {
				b.rep.Stranded.Events = append(b.rep.Stranded.Events, *stranded)
			}
			b.rep.Stranded.Count += btoi(in)
			b.rep.Stranded.Still += btoi(!done)
			stranded = nil
		}
	}
	stop := func(at time.Time) {
		if agent != nil {
			r := b.runs[agent.run]
			r.agents = append(r.agents, span{agent.at, at})
			agent = nil
		}
	}
	// judge counts the pending hand-back once the next entry says how it went:
	// an mr entry outranks the status the agent wrote, and a release's note
	// can name the gate that status left out.
	judge := func(mr bool, note string) {
		if pending == nil {
			return
		}
		e := *pending
		pending = nil
		if b.in(e.at) {
			b.rep.Rework.Handbacks++
			b.rep.Rework.WithMR += btoi(mr)
			if mr && sentBack && !reworked {
				b.rep.Rework.Reworked++
				reworked = true
			}
		}
		sentBack = !mr
		if mr {
			return
		}
		status := handbackStatus(e.text)
		gate := gateOf(status)
		if named := gateOf(note); gate == "" || gate == unnamedGate && named != "" {
			gate = named
		}
		b.refused(e.at, gate)
		b.rework(Event{is.ID, e.at, handbackReason(status, gate), status})
	}

	for _, e := range es {
		run := b.runs[e.run]
		if run == nil {
			run = &loopRun{span: span{e.at, e.at}}
			b.runs[e.run] = run
		}
		// A human releases a dead run's bead under that run's label, perhaps
		// days later: the run ended at its last sign, not at the release.
		end := e.at
		if _, ok := seen[e.run]; ok && e.kind == "released" {
			if a := alive(e.run, e.at); e.at.Sub(a) > lostAfter {
				end = a
				if agent != nil {
					strand(*agent, "no hand-back")
				}
			}
		}
		run.from, run.to = minTime(run.from, e.at), maxTime(run.to, end)
		var agentEnd time.Time
		if agent != nil {
			agentEnd = seen[agent.run]
		}
		seen[e.run] = e.at

		switch e.kind {
		case "settled":
			c := 0
			if m := capRE.FindStringSubmatch(e.text); m != nil {
				c, _ = strconv.Atoi(m[1])
			}
			run.badCap = run.badCap || c == 0 || run.cap != 0 && run.cap != c
			run.cap = c
		case "claimed", "dispatched":
			judge(false, "")
			if agent != nil {
				// Taken over with no hand-back or release, by hand.
				strand(*agent, "no hand-back")
				stop(agentEnd)
			}
			resolve(true)
			holder, worked = e.run, false
			if e.kind == "dispatched" {
				last, worked = "", true
				agent = &e
			}
		case "handed back":
			stop(e.at)
			if e.text == last {
				continue // recorded twice
			}
			last, worked = e.text, false
			judge(false, "")
			pending = &e
			if openedRE.MatchString(handbackStatus(e.text)) {
				judge(true, "")
				resolve(true)
			}
		case "review unfinished":
			b.rework(Event{is.ID, e.at, "review unfinished", e.text})
		case "needs land":
			judge(false, "")
			strand(e, "needs land")
		case "mr":
			judge(true, "")
			resolve(true)
			ref, _, _ := strings.Cut(e.text, " ")
			b.refs = append(b.refs, mrRef{ref, e.at, n})
		case "released":
			judge(false, e.text)
			stop(end)
			// A release after a hand-back repeats that hand-back's reason.
			if worked {
				b.refused(e.at, gateOf(e.text))
				b.rework(Event{is.ID, e.at, "released before a hand-back", e.text})
			}
			worked = false
			if strings.Contains(e.text, "branch kept:") {
				strand(e, "needs land")
			} else {
				resolve(true)
			}
		}
	}

	if agent != nil {
		run, end := b.runs[agent.run], alive(agent.run, b.window.to)
		if is.Heartbeat.After(b.window.to) {
			end = b.window.to // written while this ran, or by a fast clock
		}
		if is.Status == "in_progress" && b.window.to.Sub(end) <= lostAfter {
			end = b.window.to // still running, as far as anyone can tell
		} else {
			strand(*agent, "no hand-back")
		}
		run.to = maxTime(run.to, end)
		stop(end)
	}
	if pending != nil && is.Status == "in_progress" {
		strand(*pending, "handed back without an MR")
	}
	judge(false, "")
	resolve(is.Status == "closed")
}

func (b *builder) in(t time.Time) bool { return !t.Before(b.window.from) && !t.After(b.window.to) }

func (b *builder) rework(e Event) {
	if b.in(e.At) {
		b.reasons[e.Reason]++
		b.rep.Rework.Events = append(b.rep.Rework.Events, e)
	}
}

func (b *builder) refused(at time.Time, gate string) {
	if gate != "" && b.in(at) {
		b.gates[gate]++
		b.rep.GateRefusals.Count++
	}
}

// handbackStatus is the status field of a report line, `<id> | <status> | …`,
// or the whole text where it is not one.
func handbackStatus(text string) string {
	if f := strings.Split(text, "|"); len(f) > 1 {
		return strings.TrimSpace(f[1])
	}
	return text
}

func handbackReason(status, gate string) string {
	switch {
	case strings.HasPrefix(status, "review not converged"):
		return "review not converged"
	case gate != "":
		return "refused by a gate"
	case strings.HasPrefix(status, "stopped: scope cap"):
		return "scope cap"
	case strings.HasPrefix(status, "stopped"):
		return "agent stopped"
	case status == "<no report line>":
		return "no report line"
	}
	return "handed back without an MR"
}

var (
	refusedRE = regexp.MustCompile(`(?i)\b(?:refus(?:ed|al)|denied|vetoed)\b`)
	blockedRE = regexp.MustCompile(`(?i)\bblocked by\b`) // by a gate, or by another bead
)

const unnamedGate = "gate not named"

// gates are the gates an agent meets and the words a report names each with.
var gates = []struct {
	name string
	re   *regexp.Regexp
}{
	{"leak hook", regexp.MustCompile(`(?i)\bleak[ -]hook\b`)},
	{"auto-mode classifier", regexp.MustCompile(`(?i)\bauto[ -]mode\b|\bclassifier\b`)},
	{"land gate", regexp.MustCompile(`(?i)\bland[ -]gates?\b`)},
	{"worktree check", regexp.MustCompile(`(?i)\bworktree check\b|\bcommand shape\b`)},
	{"pre-push audit", regexp.MustCompile(`(?i)\bpre-push\b|\bpush (?:audit|guard)\b`)},
	{"commit gate", regexp.MustCompile(`(?i)\bpre-commit\b|\bcommit (?:gate|hook)\b`)},
	{"permission check", regexp.MustCompile(`(?i)\bpermissions?\b`)},
}

// gateOf names the gate text says refused something, unnamedGate for a
// refusal that names none, and "" for text that reports no refusal.
func gateOf(text string) string {
	refused := refusedRE.MatchString(text)
	if !refused && !blockedRE.MatchString(text) {
		return ""
	}
	for _, g := range gates {
		if g.re.MatchString(text) {
			return g.name
		}
	}
	if refused {
		return unnamedGate
	}
	return ""
}

// slots fills in the slot metric from the runs.
func (b *builder) slots() {
	s := &b.rep.Slots
	var busy, offered, offeredActive float64
	for label, r := range b.runs {
		w := r.clip(b.window)
		if w.to.Before(w.from) {
			continue
		}
		run := Run{Run: label, From: w.from, To: w.to}
		var agents []span
		var agentHours float64
		for _, a := range r.agents {
			if a = a.clip(b.window); a.from.Before(a.to) {
				agents = append(agents, a)
				agentHours += a.hours()
			}
		}
		active, peak := overlap(agents)
		run.Peak = peak
		s.Busy += agentHours
		if r.cap != 0 && !r.badCap {
			run.Cap = &r.cap
			offer := float64(r.cap) * w.hours()
			run.Utilization = ratio(agentHours, offer)
			busy += agentHours
			offered += offer
			offeredActive += float64(r.cap) * active
		}
		run.Busy, run.Active = round(agentHours, 2), round(active, 2)
		s.Runs = append(s.Runs, run)
	}
	slices.SortFunc(s.Runs, func(a, b Run) int { return strings.Compare(a.Run, b.Run) })
	s.Utilization, s.Active = ratio(busy, offered), ratio(busy, offeredActive)
	s.Busy, s.Offered = round(s.Busy, 2), round(offered, 2)
}

// overlap returns the hours at least one span covers, and the most spans at
// one time. A span that ends as another starts does not overlap it.
func overlap(spans []span) (hours float64, peak int) {
	type edge struct {
		at time.Time
		d  int
	}
	var edges []edge
	for _, s := range spans {
		edges = append(edges, edge{s.from, 1}, edge{s.to, -1})
	}
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.d, b.d)) })
	n := 0
	for i, e := range edges {
		if n > 0 {
			hours += e.at.Sub(edges[i-1].at).Hours()
		}
		n += e.d
		peak = max(peak, n)
	}
	return hours, peak
}

// host fills in what the merge requests add.
func (b *builder) host(ctx context.Context, o Options, issues []issue, all [][]entry) {
	if len(b.refs) == 0 {
		return
	}
	r := b.rep
	base, mrs, err := readHost(ctx, o)
	if err != nil {
		why := "the host's merge requests could not be read: " + err.Error()
		r.ClaimToMR.Unavailable, r.MRToMerge.Unavailable, r.Rework.Unavailable = why, why, why
		return
	}
	var toMR, toMerge []float64
	type beadMR struct{ bead, mr int }
	seenBead, seen, missing := map[beadMR]bool{}, map[int]bool{}, map[string]bool{}
	for _, ref := range b.refs {
		n := mrNumber(base, ref.url)
		mr, ok := mrs[n]
		if !ok {
			if !missing[ref.url] {
				missing[ref.url] = true
				r.ClaimToMR.Unmeasured += btoi(b.in(ref.at))
				r.MRToMerge.Unmeasured++
			}
			continue
		}
		if k := (beadMR{ref.bead, n}); !seenBead[k] && b.in(mr.created) {
			seenBead[k] = true
			if claim, ok := claimBefore(all[ref.bead], mr.created); ok {
				toMR = append(toMR, mr.created.Sub(claim).Minutes())
			} else {
				r.ClaimToMR.Unmeasured++
			}
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		switch {
		case !mr.merged.IsZero():
			if b.in(mr.merged) {
				toMerge = append(toMerge, mr.merged.Sub(mr.created).Minutes())
			}
		case mr.open:
			r.MRToMerge.Open++
		default:
			b.rework(Event{issues[ref.bead].ID, mr.closed, "MR closed without merging", ref.url})
		}
	}
	r.ClaimToMR.Count, r.ClaimToMR.Spread = len(toMR), spread(toMR)
	r.MRToMerge.Count, r.MRToMerge.Spread = len(toMerge), spread(toMerge)
}

// claimBefore is when the claim that led to a merge request created at t was
// made: the claiming run's first since the last release before t.
func claimBefore(es []entry, t time.Time) (claim time.Time, ok bool) {
	run := ""
	for _, e := range es {
		switch {
		case e.at.After(t):
			return claim, ok
		case e.kind == "claimed" && (!ok || e.run != run):
			claim, run, ok = e.at, e.run, true
		case e.kind == "released":
			ok = false
		}
	}
	return claim, ok
}

const (
	hostLimit = 1000 // the newest merge requests read; an older one is unmeasured
	pageSize  = 100  // GitLab's largest page
)

// readHost reads origin's newest merge requests, by number, and origin's web
// address. github.com is asked with gh, any other host as GitLab with glab.
func readHost(ctx context.Context, o Options) (base string, mrs map[int]mergeRequest, err error) {
	out, err := o.Run(ctx, o.Dir, "git", "remote", "get-url", "origin")
	if err != nil {
		return "", nil, err
	}
	base, ok := webBase(strings.TrimSpace(string(out)))
	if !ok {
		return "", nil, errors.New("origin is not a repository on a git host")
	}
	mrs = map[int]mergeRequest{}
	if repo, ok := strings.CutPrefix(base, "https://github.com/"); ok {
		out, err := o.Run(ctx, o.Dir, "gh", "pr", "list", "--repo", "github.com/"+repo, "--state", "all",
			"--limit", strconv.Itoa(hostLimit), "--json", "number,state,createdAt,mergedAt,closedAt")
		if err != nil {
			return "", nil, err
		}
		_, err = addMRs(mrs, out)
		return base, mrs, err
	}
	for page := 1; page <= hostLimit/pageSize; page++ {
		out, err := o.Run(ctx, o.Dir, "glab", "mr", "list", "--repo", base, "--all", "--output", "json",
			"--per-page", strconv.Itoa(pageSize), "--page", strconv.Itoa(page))
		if err != nil {
			return "", nil, err
		}
		n, err := addMRs(mrs, out)
		if err != nil {
			return "", nil, err
		}
		if n < pageSize {
			break
		}
	}
	return base, mrs, nil
}

// addMRs adds the merge requests in gh's or glab's answer and counts them.
// The two name the fields differently; both sets are decoded.
func addMRs(mrs map[int]mergeRequest, out []byte) (int, error) {
	var rows []struct {
		Number     int       `json:"number"`
		IID        int       `json:"iid"`
		State      string    `json:"state"`
		CreatedAt  time.Time `json:"createdAt"`
		MergedAt   time.Time `json:"mergedAt"`
		ClosedAt   time.Time `json:"closedAt"`
		CreatedAt2 time.Time `json:"created_at"`
		MergedAt2  time.Time `json:"merged_at"`
		ClosedAt2  time.Time `json:"closed_at"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return 0, fmt.Errorf("its answer is not a list of merge requests: %w", err)
	}
	for _, r := range rows {
		n := cmp.Or(r.Number, r.IID)
		mr := mergeRequest{
			created: maxTime(r.CreatedAt, r.CreatedAt2),
			merged:  maxTime(r.MergedAt, r.MergedAt2),
			closed:  maxTime(r.ClosedAt, r.ClosedAt2),
			open:    slices.Contains([]string{"OPEN", "opened", "locked"}, r.State),
		}
		if n == 0 || mr.created.IsZero() {
			return 0, errors.New("its answer has a merge request with no number or creation time")
		}
		mrs[n] = mr
	}
	return len(rows), nil
}

// webBase turns a git remote URL (https, ssh or host:path) into the
// repository's web address.
func webBase(remote string) (string, bool) {
	host, path := "", ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if h, p, ok := strings.Cut(remote, ":"); ok && !strings.Contains(h, "/") {
		host, path = h[strings.LastIndex(h, "@")+1:], p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || path == "" {
		return "", false
	}
	return "https://" + strings.ToLower(host) + "/" + path, true
}

// mrNumber is the number in a merge request's URL, or 0 when the URL is not
// one of base's.
func mrNumber(base, ref string) int {
	m := mrPathRE.FindStringSubmatch(ref)
	if m == nil || !strings.EqualFold(m[1], base) {
		return 0
	}
	n, _ := strconv.Atoi(m[2])
	return n
}

func counts(m map[string]int) []Count {
	cs := []Count{}
	for name, n := range m {
		cs = append(cs, Count{name, n})
	}
	slices.SortFunc(cs, func(a, b Count) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name))
	})
	return cs
}

func spread(v []float64) Spread {
	if len(v) == 0 {
		return Spread{}
	}
	slices.Sort(v)
	n := len(v)
	at := func(x float64) *float64 { x = round(x, 1); return &x }
	return Spread{
		Median: at((v[(n-1)/2] + v[n/2]) / 2),
		P90:    at(v[int(math.Ceil(0.9*float64(n)))-1]),
		Max:    at(v[n-1]),
	}
}

func ratio(a, b float64) *float64 {
	if b <= 0 {
		return nil
	}
	x := round(a/b, 3)
	return &x
}

func round(x float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(x*p) / p
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// WriteText writes the readable summary: every metric with its source.
func (r *Report) WriteText(w io.Writer) error {
	var b strings.Builder
	line := func(format string, args ...any) { b.WriteString(printable(fmt.Sprintf(format, args...)) + "\n") }
	origin := func(o Origin) {
		if o.Unavailable != "" {
			line("  incomplete: %s", o.Unavailable)
		}
		line("  source: %s", o.Source)
	}
	const stamp = "2006-01-02 15:04"
	line("Loop metrics, %s to %s UTC", r.From.UTC().Format(stamp), r.To.UTC().Format(stamp))

	s := r.Slots
	line("\nSlot utilization: %s of the slots offered, %s while an agent ran", percent(s.Utilization), percent(s.Active))
	line("  %.1f agent-hours; %.1f slot-hours offered; %d runs", s.Busy, s.Offered, len(s.Runs))
	for _, run := range s.Runs {
		limit := "cap unknown"
		if run.Cap != nil {
			limit = fmt.Sprintf("cap %d", *run.Cap)
		}
		line("  %s  %s, peak %d, %s, %.1f agent-hours", run.Run, limit, run.Peak, percent(run.Utilization), run.Busy)
	}
	origin(s.Origin)

	c := r.ClaimToMR
	line("\nClaim to MR: %s (%d MRs, %d not measured)", c.Spread, c.Count, c.Unmeasured)
	origin(c.Origin)

	m := r.MRToMerge
	line("\nMR to merge: %s (%d merged, %d still open, %d from any time not measured)", m.Spread, m.Count, m.Open, m.Unmeasured)
	origin(m.Origin)

	k := r.Rework
	line("\nRejection and rework: %d of %d hand-backs had no MR; %d beads landed an MR after one", k.Handbacks-k.WithMR, k.Handbacks, k.Reworked)
	for _, n := range k.Reasons {
		line("  %3d  %s", n.Count, n.Name)
	}
	origin(k.Origin)

	t := r.Stranded
	line("\nStranded hand-backs: %d, and %d still stranded from any time", t.Count, t.Still)
	for _, e := range t.Events {
		if !e.Resolved {
			line("  %s  %s since %s: %s", e.Bead, e.Reason, e.At.UTC().Format(stamp), e.Detail)
		}
	}
	origin(t.Origin)

	g := r.GateRefusals
	line("\nGate refusals: %d", g.Count)
	for _, n := range g.Gates {
		line("  %3d  %s", n.Count, n.Name)
	}
	origin(g.Origin)

	_, err := io.WriteString(w, b.String())
	return err
}

func (s Spread) String() string {
	if s.Median == nil {
		return "none"
	}
	return fmt.Sprintf("median %s, p90 %s, max %s", minutes(*s.Median), minutes(*s.P90), minutes(*s.Max))
}

func minutes(m float64) string {
	n := int(math.Round(m))
	if n < 60 {
		return fmt.Sprintf("%dm", n)
	}
	return fmt.Sprintf("%dh%dm", n/60, n%60)
}

func percent(x *float64) string {
	if x == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.0f%%", *x*100)
}

// printable replaces what could move the cursor or reorder a terminal line:
// ledger text is written by anyone with access to the ledger.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}
