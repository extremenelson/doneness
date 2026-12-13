package leak

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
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
// Every string value and every key is scanned, whatever its field, so a
// field bd adds later is covered, and so is each version's committer. A
// leak on the same field and line of several versions is reported once, at
// the newest version that holds it.
//
// A scan that may have seen less than the ledger holds is an error, not a
// clean result: an export with fewer issues than `bd count` reports, an
// issue `bd list` shows that the export left out (as export.exclude_owners
// makes it do), a list shorter than the count, or an issue whose history
// has no version (a ledger with uncommitted issues, or a bd whose output
// changed).
//
// Not covered: past versions of deleted issues, the history of comments,
// memories, labels and dependencies, bd's other tables, Dolt branches other
// than the checked-out one, Dolt tags and Dolt's commit messages. The README
// lists these limits.
func Beads(ctx context.Context, dir string, d *Denylist, bd BdRunner) ([]Finding, error) {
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
	exported := map[string]bool{}
	for _, line := range bytes.Split(out, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, d.SafeErr(fmt.Errorf("reading bd export: %w", err))
		}
		id, _ := rec["id"].(string)
		if id == "" {
			id = "(record without id)"
		} else {
			exported[id] = true
		}
		// Distinct IDs only: a repeated record must not make up for a
		// missing one in the count check below.
		if t, _ := rec["_type"].(string); (t == "issue" || t == "") && !isIssue[id] {
			isIssue[id] = true
			issues = append(issues, id)
		}
		fs := walk(id, rec, d)
		add(fs, func(f Finding) string { return id + "|" + f.String() })
	}

	cout, err := bd(ctx, dir, "count", "--json")
	if err != nil {
		return nil, d.SafeErr(err)
	}
	var count struct{ Count *int }
	if err := json.Unmarshal(cout, &count); err != nil || count.Count == nil {
		return nil, d.SafeErr(fmt.Errorf("reading bd count: no count in its output"))
	}
	if len(issues) < *count.Count {
		return nil, fmt.Errorf("bd export wrote %d issue(s) but bd count reports %d, so the scan would miss some", len(issues), *count.Count)
	}
	// The export also writes infra, template and gate records, which the
	// count leaves out, so they could make up for issues the export dropped
	// (export.exclude_owners drops some by design). Every issue bd lists,
	// templates included, must be one the export wrote. Wisps are not listed:
	// they are never committed, so a push cannot carry them.
	lout, err := bd(ctx, dir, "list", "--all", "--include-infra", "--include-gates", "--include-templates", "--limit", "0", "--brief", "--json")
	if err != nil {
		return nil, d.SafeErr(err)
	}
	var listed []struct {
		ID *string `json:"id"`
	}
	if err := json.Unmarshal(lout, &listed); err != nil {
		return nil, fmt.Errorf("reading bd list: no issue list in its output")
	}
	if len(listed) < *count.Count {
		return nil, fmt.Errorf("bd list shows %d issue(s) but bd count reports %d, so the scan cannot tell what the export left out", len(listed), *count.Count)
	}
	missing := 0
	for _, l := range listed {
		if l.ID == nil || !exported[*l.ID] {
			missing++
		}
	}
	if missing > 0 {
		return nil, fmt.Errorf("bd export left out %d of the %d issue(s) bd list shows (is export.exclude_owners set?), so the scan would miss them", missing, len(listed))
	}

	for _, id := range issues {
		hout, err := bd(ctx, dir, "history", id, "--json")
		if err != nil {
			return nil, d.SafeErr(err)
		}
		var versions []struct {
			CommitHash string
			Committer  string
			Issue      map[string]any
		}
		if err := json.Unmarshal(hout, &versions); err != nil {
			return nil, d.SafeErr(fmt.Errorf("reading bd history %s: %w", id, err))
		}
		if len(versions) == 0 {
			// A commit is permanent, so the advice puts removing leaks first.
			return nil, d.SafeErr(fmt.Errorf("bd history %s has no committed version, so its history cannot be scanned; "+
				"remove any denylisted text from the uncommitted issues, then commit (bd vc commit) and try again", d.name(id)))
		}
		for _, v := range versions {
			if v.Issue == nil {
				// A renamed field would otherwise scan nothing, silently.
				return nil, d.SafeErr(fmt.Errorf("reading bd history %s: a version without its issue", id))
			}
			short := v.CommitHash[:min(12, len(v.CommitHash))]
			fs := walk(id, v.Issue, d)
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
	return findings, nil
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
