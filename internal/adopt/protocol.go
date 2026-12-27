package adopt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/extremenelson/doneness/internal/gate"
	"github.com/extremenelson/doneness/internal/protocol"
)

// addProtocol plans the agent protocol file. Its values come from three
// layers, later ones winning: the harness defaults (with this repository's
// host and default branch detected), the org's overlay, and what the file
// already says. A file that exists is never changed: what it lacks goes in
// p.Paste, for a person to add. The skills read only this file, so the layers
// are resolved into it here.
func (p *Plan) addProtocol(ctx context.Context, opts Options) error {
	path := filepath.Join(opts.Root, filepath.FromSlash(protocol.File))
	old, err := readOptional(path)
	if err != nil {
		return err
	}
	isNew := old == nil
	org := protocol.Values{}
	if opts.OrgProtocol != "" {
		b, err := os.ReadFile(opts.OrgProtocol)
		if err != nil {
			return fmt.Errorf("--org-protocol: %w", err)
		}
		if err := protocol.CheckOverlay(opts.OrgProtocol, b); err != nil {
			return fmt.Errorf("--org-protocol: %w", err)
		}
		org = protocol.Parse(b)
	}

	// Before anything else: a label that is there but cannot be read must not
	// get a second value beside it.
	if err := protocol.CheckPresent(protocol.File, old); err != nil {
		return fmt.Errorf("%w\nfix the file, then run adopt again", err)
	}

	stated := protocol.Layer(org, protocol.Parse(old))
	host, name := origin(ctx, opts.Root)
	if h := stated.HostName(); h != "" {
		if host != "" && h != host {
			p.Warnings = append(p.Warnings, fmt.Sprintf("the protocol's Host is %s, but origin is on %s", h, host))
		}
		host = h
	}
	missing := protocol.Missing(old)
	branch := stated.Branch()
	if branch == protocol.DefaultBranchMark {
		branch = ""
	}
	if branch == "" && needsBranch(old, missing, org) {
		var guess bool
		if branch, guess, err = targetBranch(ctx, opts.Root); err != nil {
			return err
		}
		if guess {
			p.Warnings = append(p.Warnings, fmt.Sprintf("the protocol's Target branch is a guess, %s: origin's default branch is not known here; check it, or run `git remote set-head origin --auto` first", branch))
		}
	}
	defaults := protocolDefaults(host, branch)
	fillBranch(org, branch)

	var text []byte
	var want protocol.Values
	if isNew {
		want = protocol.Layer(defaults, org)
		text = protocol.Render(protocolHeader(name), want)
	} else {
		// A line the file leaves out has a meaning of its own, so ask only for
		// what the org states and what the skills cannot do without.
		add := protocol.Layer(org)
		for _, k := range missing {
			if _, ok := add[k]; !ok {
				add[k] = defaults[k]
			}
		}
		p.Paste, text = protocol.Pastes(old, add)
		want = protocol.Layer(add, protocol.Parse(old))
	}
	// The file must say what the layers do, whatever shape their text has.
	if k := protocol.Changed(text, want); k != "" {
		return fmt.Errorf("%s: cannot add the missing values without changing how **%s:** reads; add them by hand, or simplify its text", protocol.File, k)
	}
	if err := protocol.Check(protocol.File, text); err != nil {
		if !isNew {
			return fmt.Errorf("the missing values do not fit: %w\nlines are counted with the missing ones added; change the overlay or add your own line for that key, then run adopt again", err)
		}
		return fmt.Errorf("cannot write a valid protocol file: %w", err)
	}
	if !isNew {
		text = old
	}
	p.add(Change{Path: path, Rel: protocol.File, Old: old, New: text})
	return nil
}

// protocolDefaults is the default protocol for a repository on host ("" when
// unknown) whose merge requests target branch.
func protocolDefaults(host, branch string) protocol.Values {
	v := protocol.Defaults()
	v[protocol.Gate] = "`doneness check`, which runs the command in `" + gate.ConfigFile + "`."
	switch host {
	case "github":
		v[protocol.Host] = host
		v[protocol.OpenMR] = "a push and then `gh pr create`."
	case "gitlab":
		v[protocol.Host] = host
		v[protocol.OpenMR] = "push options,\n`-o merge_request.create -o merge_request.target=" + protocol.DefaultBranchMark + "`."
	}
	fillBranch(v, branch)
	return v
}

// fillBranch puts branch where v leaves the default branch to adopt.
func fillBranch(v protocol.Values, branch string) {
	for k, text := range v {
		v[k] = strings.ReplaceAll(text, protocol.DefaultBranchMark, branch)
	}
}

// needsBranch reports whether adopt will state a value that names the default
// branch, so that a repository that needs none is not stopped for want of it.
func needsBranch(old []byte, missing []string, org protocol.Values) bool {
	if len(old) == 0 || slices.Contains(missing, protocol.TargetBranch) || slices.Contains(missing, protocol.OpenMR) {
		return true
	}
	for _, text := range org {
		if strings.Contains(text, protocol.DefaultBranchMark) {
			return true
		}
	}
	return false
}

// maxWord finds a repository name that would put "max" beside "agent" in the
// title, which /bead-loop would read as a second Max agents line.
var maxWord = regexp.MustCompile(`(?i)max`)

func protocolHeader(name string) string {
	title := "# Agent protocol"
	if name != "" && !maxWord.MatchString(name) {
		title += ": " + name
	}
	return title + fmt.Sprintf(`

The values the landing and loop skills read for this repository. Format `+"`v:%d`"+`.
Written once by `+"`doneness adopt`"+`, which does not edit it again; `+"`doneness check`"+`
fails while a value is missing or invalid.
`, protocol.Version)
}

var (
	schemeURL = regexp.MustCompile(`^[a-z+]+://(?:[^/@]*@)?([^/:]+)(?::[0-9]+)?/(.*)$`)
	scpURL    = regexp.MustCompile(`^(?:[^/@:]*@)?([^/:]+):(.*)$`)
	repoName  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// origin reads the host and the repository's name off origin's URL. host is
// "" unless it is one the skills support on its public site; name falls back
// to the main checkout's directory.
func origin(ctx context.Context, root string) (host, name string) {
	if url, err := gitOut(ctx, root, "remote", "get-url", "origin"); err == nil {
		m := schemeURL.FindStringSubmatch(url)
		if m == nil {
			m = scpURL.FindStringSubmatch(url)
		}
		if m != nil {
			switch strings.ToLower(m[1]) {
			case "github.com":
				host = "github"
			case "gitlab.com":
				host = "gitlab"
			}
			path := strings.TrimSuffix(strings.TrimRight(m[2], "/"), ".git")
			name = path[strings.LastIndex(path, "/")+1:]
		}
	}
	if !repoName.MatchString(name) {
		name = ""
		if main, err := gate.MainCheckout(ctx, root); err == nil && repoName.MatchString(filepath.Base(main)) {
			name = filepath.Base(main)
		}
	}
	return host, name
}

// targetBranch is the branch merge requests should target: origin's default
// branch, else a local init.defaultBranch, main or master. guess is true when
// there is an origin but its default branch is not known here. Only without an
// origin does the one branch there is count, whatever its name: with one, it
// may be a feature branch.
func targetBranch(ctx context.Context, root string) (branch string, guess bool, err error) {
	_, noOrigin := gitOut(ctx, root, "remote", "get-url", "origin")
	hasOrigin := noOrigin == nil
	if ref, ok := gate.DefaultBranch(ctx, root); ok {
		b, known := strings.CutPrefix(ref, "origin/")
		return b, hasOrigin && !known, nil
	}
	out, err := gitOut(ctx, root, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return "", false, err
	}
	branches := strings.Fields(out)
	if slices.Contains(branches, "master") {
		return "master", hasOrigin, nil
	}
	if len(branches) == 1 && !hasOrigin {
		return branches[0], false, nil
	}
	if len(branches) == 0 { // no commit yet
		if b, err := gitOut(ctx, root, "symbolic-ref", "--short", "HEAD"); err == nil {
			return b, hasOrigin, nil
		}
	}
	return "", false, errors.New("cannot tell the default branch for " + protocol.File +
		": run `git remote set-head origin --auto`, or give a **Target branch:** in an --org-protocol file")
}
