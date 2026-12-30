package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/extremenelson/doneness/internal/protocol"
)

// runRisk is `doneness risk <range>`: the risk level of a change, from its paths
// and the protocol file's map. It only reads. Exit status: 0 whatever the
// level, 2 error.
func runRisk(args []string) error {
	fl := newFlags("doneness risk", "usage: doneness risk [--json] <base>..<head>\n\n"+
		"Prints the risk level of what <head> changed since it left <base>, such as\n"+
		"origin/main..HEAD, and the files that decided it. The level is the highest that any\n"+
		"changed file matches in the **"+protocol.RiskPaths+":** line of "+protocol.File+",\n"+
		"lowest first: "+strings.Join(protocol.RiskLevels, ", ")+". It is "+protocol.Unclassified+" if a\n"+
		"file matches none, there is no such line, or no file changed. The line is read from\n"+
		"<base>, so a change cannot set its own level. A rename counts under its old and\n"+
		"its new path. Reads the local repository only.\n"+
		"Exit status: 0 whatever the level, 2 error.\n\nflags:")
	asJSON := fl.Bool("json", false, "print JSON instead of text")
	if done, err := parse(fl, args, 1); done {
		return err
	}
	if fl.NArg() == 0 {
		fl.Usage()
		return exitCode(2)
	}
	ctx, stop := signalContext(0)
	defer stop()
	root, err := plainRoot(ctx, "risk")
	if err != nil {
		return err
	}
	r, err := assessRange(ctx, root, fl.Arg(0))
	if err == nil {
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			err = enc.Encode(r)
		} else {
			_, err = io.WriteString(os.Stdout, riskText(r))
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "risk:", err)
		return exitCode(2)
	}
	return nil
}

func assessRange(ctx context.Context, root, revs string) (protocol.Risk, error) {
	var none protocol.Risk
	from, to, ok := strings.Cut(revs, "..")
	if !ok {
		return none, fmt.Errorf("%q is not a revision range such as origin/main..HEAD", revs)
	}
	// Both spellings mean the changes since the two sides parted: the other
	// side's own commits are no part of the change.
	sides := []string{from, strings.TrimPrefix(to, ".")}
	for i, rev := range sides {
		if rev == "" {
			rev = "HEAD"
		}
		commit, err := gitIn(ctx, root, "rev-parse", "--verify", rev+"^{commit}")
		if err != nil {
			return none, fmt.Errorf("%s: %w", rev, err)
		}
		sides[i] = commit
	}
	base, head := sides[0], sides[1]

	text, err := protocolAt(ctx, root, base)
	if err != nil {
		return none, err
	}
	riskMap, err := protocol.ReadRiskMap(text)
	if err != nil {
		return none, fmt.Errorf("at %s, %w", shortTree(base), err)
	}

	// Merges in both directions can leave several places where the sides parted,
	// and a change can show against only one of them, so all of them count.
	parted, err := gitIn(ctx, root, "merge-base", "--all", base, head)
	if err != nil {
		return none, fmt.Errorf("find where %s left its base (a shallow clone may lack it): %w", revs, err)
	}
	var paths []string
	for _, commit := range strings.Fields(parted) {
		// Without rename detection a rename is a deletion and an addition, so both
		// of its paths are listed.
		out, err := gitRaw(ctx, root, "diff-tree", "-r", "-z", "--name-only", "--no-renames", "--ignore-submodules=none", commit, head)
		if err != nil {
			return none, err
		}
		if out != "" {
			paths = append(paths, strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")...)
		}
	}
	slices.Sort(paths)
	return riskMap.Assess(slices.Compact(paths)), nil
}

// protocolAt is the protocol file at commit, empty when it has none.
func protocolAt(ctx context.Context, root, commit string) ([]byte, error) {
	mode, err := modeAt(ctx, root, commit, protocol.File)
	if err != nil || mode == "" {
		return nil, err
	}
	text, err := gitRaw(ctx, root, "show", commit+":"+protocol.File)
	return []byte(text), err
}

// modeAt is git's mode for path at commit, empty when nothing is there. A
// symbolic link or submodule at path or above it is an error, since git shows
// nothing of what is behind one.
func modeAt(ctx context.Context, root, commit, path string) (mode string, err error) {
	for i, c := range path + "/" {
		if c != '/' {
			continue
		}
		entry, err := gitIn(ctx, root, "ls-tree", "--full-tree", commit, "--", path[:i])
		if err != nil || entry == "" {
			return "", err
		}
		mode, _, _ = strings.Cut(entry, " ")
		if kind := map[string]string{"120000": "symbolic link", "160000": "submodule"}[mode]; kind != "" {
			return "", fmt.Errorf("at %s, %s is a %s, which is not followed", shortTree(commit), path[:i], kind)
		}
	}
	return mode, nil
}

// pathList is paths, each on an indented line of its own.
func pathList(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		if q := strconv.QuoteToASCII(p); q != `"`+p+`"` { // it could hold a line break or a terminal escape
			p = q
		}
		b.WriteString("  " + p + "\n")
	}
	return b.String()
}

func riskText(r protocol.Risk) string {
	var b strings.Builder
	list := func(paths []string) { b.WriteString(pathList(paths)) }
	b.WriteString("risk: " + r.Level + "\n\n")
	if r.Level != protocol.Unclassified {
		b.WriteString("decided by:\n")
		list(r.DecidedBy)
		return b.String()
	}
	if len(r.DecidedBy) > 0 {
		b.WriteString("decided by, as no level matches:\n")
		list(r.DecidedBy)
	} else {
		b.WriteString("no files changed\n")
	}
	highest := r.HighestMatched
	if highest == "" {
		highest = "none"
	}
	b.WriteString("\nhighest level matched: " + highest + "\n")
	list(r.HighestMatchedFiles)
	return b.String()
}
