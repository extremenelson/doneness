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
// Not covered: past versions of deleted issues, the history of comments,
// memories, labels and dependencies, bd's other tables and Dolt's commit
// messages. The README lists these limits.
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
		}
		if t, _ := rec["_type"].(string); t == "issue" || t == "" {
			issues = append(issues, id)
		}
		fs := walk(id, rec, d)
		add(fs, func(f Finding) string { return id + "|" + f.String() })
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
