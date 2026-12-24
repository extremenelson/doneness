package leak

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// BdRunner runs bd with args in dir and returns its stdout. Tests replace it.
type BdRunner func(ctx context.Context, dir string, args ...string) ([]byte, error)

// RunBd is the BdRunner that runs the bd on PATH. On failure it returns
// bd's stdout too, since bd reports some errors there as JSON.
func RunBd(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return run(ctx, dir, "bd", args...)
}

// Beads scans the beads ledger in dir as a Dolt push would publish it:
// every record `bd export --all` writes (issues with their comments,
// memories and the rest), and every past version of each issue from
// `bd history`, because an edit that removes a leak leaves it in history.
//
// Every string and number value and every key is scanned, whatever its
// field, so a field bd adds later is covered, and so is each version's
// committer. A leak on the same field and line of several versions is
// reported once, at the newest version that holds it.
//
// A scan that may have seen less than the ledger holds is an error, not a
// clean result: an export with fewer issues than `bd count` reports, an
// issue `bd list` shows that the export left out (as export.exclude_owners
// makes it do), a list with fewer distinct issues than the count, or an
// issue whose history has no version (a ledger with uncommitted issues, or a
// bd whose output changed). The findings gathered before such a refusal are
// returned with it.
//
// Wisps are kept out of Dolt's commits, so a push does not carry them: bd
// count leaves them out, and a wisp's missing history is not refused. An
// issue is a wisp only when every export record and every list row of it
// says ephemeral and it has no committed version; bd 1.3.4 lists wisps
// under --include-infra. One with committed versions is a committed issue
// whatever its flag says, and is counted. A wisp's current text is still
// scanned, and one the export leaves out is still refused.
//
// Not covered here: past versions of deleted issues, the history of
// comments, memories, labels and dependencies, bd's other tables, Dolt
// branches other than the checked-out one, Dolt tags and Dolt's commit
// messages. DoltHistory reads the history with the dolt CLI, and the push
// guard runs it; the README lists what is left out where it does not run.
func Beads(ctx context.Context, dir string, d *Denylist, bd BdRunner) ([]Finding, error) {
	return BeadsWithCommitted(ctx, dir, d, bd, nil)
}

// CommittedIDs returns, in one read, the ID of every issue that has a
// committed version: every issue bd history would return a version for.
type CommittedIDs func(ctx context.Context) (map[string]bool, error)

// BeadsWithCommitted is Beads, told by committed which issues have a
// committed version, so a wisp without one costs no bd history call: one
// call per wisp can spend the push guard's budget on a ledger with many. An
// ID committed names still has its history read. With committed nil, or an
// answer it cannot give, every issue's history is read, as Beads does.
//
// A wisp is trusted to the answer, so a caller passing committed must also
// run DoltHistory on the same database: should the answer leave out an ID
// bd history has versions for, those versions are then still scanned there.
func BeadsWithCommitted(ctx context.Context, dir string, d *Denylist, bd BdRunner, committed CommittedIDs) ([]Finding, error) {
	out, err := bd(ctx, dir, "export", "--all")
	if err != nil {
		return nil, d.SafeErr(err)
	}
	seen := map[string]bool{}
	var findings []Finding
	add := func(fs []Finding, key func(Finding) string) {
		for _, f := range fs {
			k := key(f)
			if !seen[k] {
				seen[k] = true
				findings = append(findings, f)
			}
		}
	}

	var issues []string
	isIssue := map[string]bool{}
	ephemeral := map[string]bool{}
	for _, line := range bytes.Split(out, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec map[string]any
		if err := unmarshalNumbers(line, &rec); err != nil {
			return findings, d.SafeErr(fmt.Errorf("reading bd export: %w", err))
		}
		id, _ := rec["id"].(string)
		// Only an issue record stands for an issue: a memory or other record
		// whose ID equals a left-out issue's must not hide it from the list
		// check below. Distinct IDs only, so a repeated record cannot make
		// up for a missing one. An issue is a wisp only if every record of
		// it says so, whatever their order.
		if t, _ := rec["_type"].(string); id != "" && (t == "issue" || t == "") {
			e, _ := rec["ephemeral"].(bool)
			switch {
			case !isIssue[id]:
				isIssue[id] = true
				issues = append(issues, id)
				ephemeral[id] = e
			case !e:
				ephemeral[id] = false
			}
		}
		if id == "" {
			id = "(record without id)"
		}
		fs := walk(id, rec, d)
		add(fs, func(f Finding) string { return id + "|" + f.String() })
	}

	cout, err := bd(ctx, dir, "count", "--json")
	if err != nil {
		return findings, d.SafeErr(err)
	}
	var count struct{ Count *int }
	if err := json.Unmarshal(cout, &count); err != nil || count.Count == nil {
		return findings, d.SafeErr(fmt.Errorf("reading bd count: no count in its output"))
	}
	// Excluding wisps below only lowers the export's total, so a short
	// export is refused now, before a history call per issue.
	if len(issues) < *count.Count {
		return findings, fmt.Errorf("bd export wrote %d issue(s) but bd count reports %d, so the scan would miss some", len(issues), *count.Count)
	}
	// The export also writes records the count may leave out, so they could
	// make up for issues the export dropped (export.exclude_owners drops
	// some by design). Every issue bd lists, in every tier, must be one the
	// export wrote. bd 1.3.4's count covers templates and gates but not
	// wisps, so the list's distinct non-wisp issues must reach it: repeated
	// rows and wisps cannot make up for a missing one. An ephemeral issue
	// with committed versions still counts as listed.
	lout, err := bd(ctx, dir, "list", "--all", "--include-infra", "--include-gates", "--include-templates", "--limit", "0", "--brief", "--json")
	if err != nil {
		return findings, d.SafeErr(err)
	}
	var listed []struct {
		ID        *string `json:"id"`
		Ephemeral bool    `json:"ephemeral"`
	}
	if err := json.Unmarshal(lout, &listed); err != nil {
		return findings, fmt.Errorf("reading bd list: no issue list in its output")
	}
	// Rows without an ID are counted one by one; they cannot be told apart.
	// listEphemeral holds, for each listed ID, whether every row of it says
	// ephemeral.
	missing, listEphemeral := map[string]bool{}, map[string]bool{}
	noID := 0
	for _, l := range listed {
		if l.ID == nil {
			noID++
			continue
		}
		if !isIssue[*l.ID] {
			missing[*l.ID] = true
		}
		e, seen := listEphemeral[*l.ID]
		listEphemeral[*l.ID] = l.Ephemeral && (e || !seen)
	}
	if n := len(missing) + noID; n > 0 {
		return findings, fmt.Errorf("bd export left out %d of the %d issue(s) bd list shows (is export.exclude_owners set?), so the scan would miss them", n, len(listEphemeral)+noID)
	}
	// A wisp only if the export and the list agree and it has no committed
	// version; an ID the list leaves out is not one.
	for id := range ephemeral {
		ephemeral[id] = ephemeral[id] && listEphemeral[id]
	}
	wisp := map[string]bool{}
	// Only a wisp's history call can be skipped, so the committed IDs are
	// read only where there is one. An answer that cannot be read skips
	// nothing.
	var known map[string]bool
	for _, e := range ephemeral {
		if e && committed != nil {
			if ids, err := committed(ctx); err == nil {
				known = ids
			}
			break
		}
	}

	for _, id := range issues {
		if ephemeral[id] && known != nil && !known[id] {
			wisp[id] = true
			continue
		}
		hout, err := bd(ctx, dir, "history", id, "--json")
		if err != nil {
			return findings, d.SafeErr(err)
		}
		var versions []struct {
			CommitHash string
			Committer  string
			Issue      json.RawMessage
		}
		if err := unmarshalNumbers(hout, &versions); err != nil {
			return findings, d.SafeErr(fmt.Errorf("reading bd history %s: %w", id, err))
		}
		if len(versions) == 0 && ephemeral[id] {
			wisp[id] = true
			continue
		}
		if len(versions) == 0 {
			// A commit is permanent, so the advice puts removing leaks first.
			return findings, d.SafeErr(fmt.Errorf("bd history %s has no committed version, so its history cannot be scanned; "+
				"remove any denylisted text from the uncommitted issues, then commit (bd vc commit) and try again", d.name(id)))
		}
		// bd history has a version for every commit of the ledger since the
		// issue was made, most of them the same issue again. One whose bytes
		// a newer version had can only repeat its findings, so just its
		// committer is scanned.
		scanned := map[[sha256.Size]byte]bool{}
		for _, v := range versions {
			var fs []Finding
			if sum := sha256.Sum256(v.Issue); !scanned[sum] {
				var issue map[string]any
				if len(v.Issue) > 0 {
					if err := unmarshalNumbers(v.Issue, &issue); err != nil {
						return findings, d.SafeErr(fmt.Errorf("reading bd history %s: %w", id, err))
					}
				}
				if issue == nil {
					// A renamed field would otherwise scan nothing, silently.
					return findings, d.SafeErr(fmt.Errorf("reading bd history %s: a version without its issue", id))
				}
				fs = walk(id, issue, d)
				scanned[sum] = true
			}
			short := v.CommitHash[:min(12, len(v.CommitHash))]
			fs = append(fs, d.Scan(d.name(id)+" committer", v.Committer)...)
			label := d.name(id) + " "
			for i := range fs {
				fs[i].Where = strings.Replace(fs[i].Where, label, label+"@"+short+" ", 1)
			}
			// The key ignores the version, so a leak already reported (in
			// the current text or a newer version) is not repeated.
			add(fs, func(f Finding) string {
				return id + "|" + strings.Replace(f.String(), " @"+short, "", 1)
			})
		}
	}

	if n := len(issues) - len(wisp); n < *count.Count {
		return findings, fmt.Errorf("bd export wrote %d issue(s) but bd count reports %d, so the scan would miss some", n, *count.Count)
	}
	shown := 0
	for id := range listEphemeral {
		if !wisp[id] {
			shown++
		}
	}
	if n := shown + noID; n < *count.Count {
		return findings, fmt.Errorf("bd list shows %d issue(s) but bd count reports %d, so the scan cannot tell what the export left out", n, *count.Count)
	}
	return findings, nil
}

// DoltCommittedIDs reads the IDs of the issues with a committed version in
// the Dolt database at dbDir with one dolt query: those in the history of
// the issues table or of the wisps table on the checked-out branch, the
// tables bd history reads (bd 1.3.4 moves an issue made ephemeral into
// wisps, and its committed versions stay in the issues table's history).
func DoltCommittedIDs(dbDir string, dolt DoltRunner) CommittedIDs {
	return func(ctx context.Context) (map[string]bool, error) {
		// The '' row is always returned, so output dolt changed, or its {}
		// for no rows, cannot read as "nothing committed".
		out, err := dolt(ctx, dbDir, "sql", "-r", "json", "-q",
			"SELECT '' AS id UNION SELECT id FROM dolt_history_issues UNION SELECT id FROM dolt_history_wisps")
		if err != nil {
			return nil, err
		}
		var res struct {
			Rows []struct {
				ID *string `json:"id"`
			}
		}
		if err := json.Unmarshal(out, &res); err != nil {
			return nil, err
		}
		ids := map[string]bool{}
		for _, r := range res.Rows {
			if r.ID == nil {
				return nil, errors.New("reading the committed issue IDs: a row without its id")
			}
			ids[*r.ID] = true
		}
		if !ids[""] {
			return nil, errors.New("reading the committed issue IDs: dolt's output is not the query's")
		}
		delete(ids, "")
		return ids, nil
	}
}

// DoltHistory scans every committed row of every table in the Dolt database
// at dbDir, as a Dolt push publishes it: each version of each row that any
// commit on the checked-out branch holds, deleted issues and bd's other
// tables included, and each commit's message, author and committer. It reads
// dolt_diff_<table> for every table dolt_diff names, so a version is seen in
// the commit that wrote it (to_ columns) and the one that replaced or
// removed it (from_ columns). Uncommitted changes are left to Beads.
//
// A finding reads "dolt <table> <row> @<commit> <column>", where <row> is
// the row's issue_id, id or name, and is reported once per table, row,
// column, line and pattern, at the newest commit that holds it, so two leaks
// alike in all of those show as one. A leak in an issue that reported, the
// findings Beads made, already names is not repeated. Output the scan cannot
// read is an error, not a clean result.
func DoltHistory(ctx context.Context, dbDir string, d *Denylist, dolt DoltRunner, reported []Finding) ([]Finding, error) {
	query := func(what, q string) ([]map[string]any, error) {
		out, err := dolt(ctx, dbDir, "sql", "-r", "json", "-q", q)
		if err != nil {
			return nil, d.SafeErr(fmt.Errorf("reading the ledger's Dolt history (%s): %w", what, err))
		}
		// dolt prints {} for a query with no rows.
		if string(bytes.TrimSpace(out)) == "{}" {
			return nil, nil
		}
		// Numbers stay as dolt wrote them, so a row's numeric id reads as
		// the integer it is, not in float notation.
		var res struct{ Rows []map[string]any }
		dec := json.NewDecoder(bytes.NewReader(out))
		dec.UseNumber()
		if err := dec.Decode(&res); err != nil {
			return nil, d.SafeErr(fmt.Errorf("reading the ledger's Dolt history (%s): dolt's output is not JSON: %w", what, err))
		}
		if res.Rows == nil {
			return nil, d.SafeErr(fmt.Errorf("reading the ledger's Dolt history (%s): no rows in dolt's output", what))
		}
		return res.Rows, nil
	}

	rows, err := query("tables", "SELECT DISTINCT table_name FROM dolt_diff WHERE commit_hash NOT IN ('WORKING','STAGED') ORDER BY table_name")
	if err != nil {
		return nil, err
	}
	// Every bd ledger commits its tables at init, so none means dolt's
	// output is not what the scan expects.
	if len(rows) == 0 {
		return nil, errors.New("reading the ledger's Dolt history (tables): dolt_diff names no table")
	}
	var tables []string
	for _, r := range rows {
		t, _ := r["table_name"].(string)
		// The name goes into a query, so it must be one that needs no quoting
		// beyond the backticks.
		if !plainTable.MatchString(t) {
			return nil, errors.New("reading the ledger's Dolt history: dolt_diff names a table the scan cannot query")
		}
		tables = append(tables, t)
	}

	// Beads labels an issue's finding "<id> [@<commit> ]<field>"; without
	// the commit it is the issues table's label here, less "dolt issues ".
	byBeads := map[string]bool{}
	for _, f := range reported {
		if id, rest, ok := strings.Cut(f.Where, " @"); ok {
			if _, field, ok := strings.Cut(rest, " "); ok {
				f.Where = id + " " + field
			}
		}
		byBeads[f.String()] = true
	}
	seen := map[string]bool{}
	var findings []Finding
	// add records fs, found in a version at commit, once per place: the
	// key leaves the commit out, so only the newest version is reported.
	add := func(label, commit string, fs []Finding) {
		short := commit[:min(12, len(commit))]
		for _, f := range fs {
			k := f.String()
			issue, isIssue := strings.CutPrefix(k, "dolt issues ")
			if seen[k] || isIssue && byBeads[issue] {
				continue
			}
			seen[k] = true
			if short != "" {
				f.Where = strings.Replace(f.Where, label, label+" @"+short, 1)
			}
			findings = append(findings, f)
		}
	}
	for _, t := range tables {
		rows, err := query(t, "SELECT * FROM `dolt_diff_"+t+"` WHERE to_commit NOT IN ('WORKING','STAGED') ORDER BY to_commit_date DESC")
		if err != nil {
			return findings, err
		}
		for _, r := range rows {
			// A row's to_ and from_ columns are two versions of it, each
			// held by its own commit.
			toCommit, _ := r["to_commit"].(string)
			fromCommit, _ := r["from_commit"].(string)
			from, to := map[string]any{}, map[string]any{}
			for k, v := range r {
				if c, ok := strings.CutPrefix(k, "to_"); ok && c != "commit" && c != "commit_date" {
					to[c] = v
				} else if c, ok := strings.CutPrefix(k, "from_"); ok && c != "commit" && c != "commit_date" {
					from[c] = v
				}
			}
			// Each part is withheld on its own: a pattern anchored to a
			// bare ID or table name would not match the joined label.
			label := "dolt " + d.name(t)
			if row := rowName(to, from); row != "" {
				label += " " + safeRowName(d, row)
			}
			add(label, toCommit, walk(label, to, d))
			add(label, fromCommit, walk(label, from, d))
		}
	}

	// dolt_log lists the checked-out branch's commits, newest first.
	rows, err = query("commits", "SELECT * FROM dolt_log")
	if err != nil {
		return findings, err
	}
	if len(rows) == 0 {
		return findings, errors.New("reading the ledger's Dolt history (commits): dolt_log has no commit")
	}
	for _, r := range rows {
		commit, _ := r["commit_hash"].(string)
		if commit == "" {
			return findings, errors.New("reading the ledger's Dolt history (commits): a commit without its hash")
		}
		delete(r, "commit_hash")
		add("dolt commit", commit, walk("dolt commit", r, d))
	}
	return findings, nil
}

// unmarshalNumbers is json.Unmarshal with each number kept as the
// json.Number bd wrote, so walk scans its digits: a denylisted account or
// phone number can be a number, and float64 would drop it from the scan and
// lose digits past 2^53. Text after the value is an error, as Unmarshal's.
func unmarshalNumbers(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("invalid character after top-level value")
	}
	return nil
}

// plainTable matches a table name that is safe inside backticks in a query.
var plainTable = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// rowName names a dolt_diff row by its issue_id, id or name, from either
// version, or "" when it has none.
func rowName(versions ...map[string]any) string {
	for _, k := range []string{"issue_id", "id", "name"} {
		for _, v := range versions {
			if s := fmt.Sprint(v[k]); v[k] != nil && s != "" {
				return s
			}
		}
	}
	return ""
}

// safeRowName is row as a report may print it: withheld when the whole name
// or any line of it matches, since a row name is free text, and quoted when
// it holds a line break, so it cannot split a report line. The raw name is
// checked before quoting, which would hide a match.
func safeRowName(d *Denylist, row string) string {
	if _, ok := d.match(row); ok || len(d.Scan("", row)) > 0 {
		return "(name withheld)"
	}
	if strings.ContainsAny(row, "\r\n") {
		return strconv.Quote(row)
	}
	return row
}

// walk scans every string and key in v, labelling each finding "<id> <field
// path>"; an ID or key that matches is withheld from the label. Map keys
// are visited in sorted order so output is stable.
func walk(id string, v any, d *Denylist) []Finding {
	id = d.name(id)
	var out []Finding
	var visit func(path string, v any)
	visit = func(path string, v any) {
		switch x := v.(type) {
		case string:
			out = append(out, d.Scan(id+" "+path, x)...)
		case json.Number:
			// A number decoded with UseNumber keeps its digits, which a
			// denylisted account or phone number can match.
			out = append(out, d.Scan(id+" "+path, string(x))...)
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				p := d.name(k)
				if path != "" {
					p = path + "." + p
				}
				if n, ok := d.match(k); ok {
					out = append(out, Finding{Where: id + " " + p + " (key)", Pattern: n})
				}
				visit(p, x[k])
			}
		case []any:
			for i, e := range x {
				visit(fmt.Sprintf("%s[%d]", path, i), e)
			}
		}
	}
	visit("", v)
	return out
}
