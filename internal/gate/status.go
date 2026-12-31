package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/extremenelson/doneness/internal/protocol"
)

// StatusOptions configures Status.
type StatusOptions struct {
	Root     string // work tree top level
	Rev      string // "" for the working tree, else a commit-ish
	StateDir string // "": the default state dir
	Version  string // "": Version()
}

// StatusReport answers "is this tree proven, and can I trust the setup
// that proved it?" without running the check.
type StatusReport struct {
	Tree     string
	Target   string   // "working tree" or the rev
	Command  string   // the gate command for this tree ("" if no config)
	Receipt  *Receipt // the PASS receipt for Tree, if any
	Proven   bool     // Receipt satisfies this tree's config, version and platform
	Stale    string   // why an existing receipt does not count
	LastRed  *LastRed // latest local failure for Tree, when not proven
	Hooks    []HookStatus
	Problems []string // integrity warnings: config, hook
}

// Status reports whether opts.Rev (or the working tree) has a receipt that
// proves it and where each hook is registered, plus integrity problems: an
// uncommitted or drifted gate config, a missing Stop hook, and any hook whose
// binary is gone or whose matcher leaves tools out. It never runs the check.
func Status(ctx context.Context, opts StatusOptions) (StatusReport, error) {
	version := opts.Version
	if version == "" {
		version = Version()
	}
	state := opts.StateDir
	if state == "" {
		var err error
		if state, err = stateDir(); err != nil {
			return StatusReport{}, err
		}
	}

	rep := StatusReport{Target: "working tree"}
	var cfg Config
	var cfgErr, protoErr error
	if opts.Rev == "" {
		tree, err := TreeHash(ctx, opts.Root)
		if err != nil {
			return rep, err
		}
		rep.Tree = tree
		cfg, cfgErr = LoadConfig(opts.Root)
		protoErr = protocol.CheckFile(opts.Root)
	} else {
		rep.Target = opts.Rev
		tree, err := git(ctx, opts.Root, nil, nil, "rev-parse", "--verify", "--quiet", opts.Rev+"^{tree}")
		if err != nil {
			return rep, fmt.Errorf("%s does not name a commit or tree", opts.Rev)
		}
		rep.Tree = tree
		cfg, cfgErr = configAt(ctx, opts.Root, opts.Rev)
		protoErr = protocolAt(ctx, opts.Root, tree)
	}
	if cfgErr != nil {
		rep.Problems = append(rep.Problems, "gate config: "+cfgErr.Error())
	} else {
		rep.Command = cfg.Gate.Command
	}
	if protoErr != nil {
		rep.Problems = append(rep.Problems, "protocol file: "+protoErr.Error())
	}

	r, err := ReadReceipt(ctx, opts.Root, rep.Tree)
	if err != nil {
		return rep, err
	}
	rep.Receipt = r
	switch {
	case r == nil:
	case cfgErr != nil:
		rep.Stale = "this tree has no valid gate config"
	case protoErr != nil:
		rep.Stale = "this tree's " + protocol.File + " is not valid"
	case r.Command != cfg.Gate.Command || r.ConfigHash != cfg.Hash():
		rep.Stale = "config drift: the receipt was made with a different gate config"
	case r.Version != version:
		rep.Stale = fmt.Sprintf("made by doneness %s, this is %s", r.Version, version)
	case !r.satisfies(cfg, version):
		rep.Stale = fmt.Sprintf("made on %s/%s", r.GOOS, r.GOARCH)
	default:
		rep.Proven = true
	}
	if !rep.Proven {
		if rep.LastRed, err = ReadLastRed(state, rep.Tree); err != nil {
			return rep, err
		}
	}

	if opts.Rev == "" && cfgErr == nil {
		if p, err := uncommittedConfig(ctx, opts.Root); err != nil {
			return rep, err
		} else if p != "" {
			rep.Problems = append(rep.Problems, p)
		}
	}
	if p, err := configDrift(ctx, opts.Root, opts.Rev); err != nil {
		return rep, err
	} else if p != "" {
		rep.Problems = append(rep.Problems, p)
	}
	hooks, hookProblems := hookStatus(ctx, opts.Root)
	rep.Hooks = hooks
	rep.Problems = append(rep.Problems, hookProblems...)
	return rep, nil
}

// configAt parses ConfigFile as stored in rev.
func configAt(ctx context.Context, root, rev string) (Config, error) {
	out, err := git(ctx, root, nil, nil, "show", rev+":"+ConfigFile)
	if err != nil {
		return Config{}, ErrNoConfig
	}
	return ParseConfig([]byte(out))
}

// uncommittedConfig reports a ConfigFile that differs from HEAD (or is
// untracked): worktrees created from the branch would not get it.
func uncommittedConfig(ctx context.Context, root string) (string, error) {
	out, err := git(ctx, root, nil, nil, "status", "--porcelain", "--", ConfigFile)
	if err != nil {
		return "", err
	}
	if out != "" {
		return "uncommitted config: commit " + ConfigFile + " so new worktrees inherit the gate", nil
	}
	return "", nil
}

// protocolAt checks the protocol file in tree; a tree without one is fine.
func protocolAt(ctx context.Context, root, tree string) error {
	name, err := git(ctx, root, nil, nil, "ls-tree", "--full-tree", "--name-only", tree, "--", protocol.File)
	if err != nil || name == "" {
		return err
	}
	text, err := git(ctx, root, nil, nil, "cat-file", "blob", tree+":"+protocol.File)
	if err != nil {
		return err
	}
	return protocol.Check(protocol.File, []byte(text))
}

// DefaultBranch resolves the repository's default branch: origin/HEAD,
// else init.defaultBranch, else main. ok is false when none exists.
func DefaultBranch(ctx context.Context, root string) (ref string, ok bool) {
	if out, err := git(ctx, root, nil, nil, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return out, true
	}
	candidates := []string{}
	if out, err := git(ctx, root, nil, nil, "config", "--get", "init.defaultBranch"); err == nil && out != "" {
		candidates = append(candidates, out)
	}
	candidates = append(candidates, "main")
	for _, b := range candidates {
		if _, err := git(ctx, root, nil, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
			return b, true
		}
	}
	return "", false
}

// configDrift reports a ConfigFile at rev (HEAD for the working tree) that
// differs from the merge base with the default branch: someone changed what
// "done" means on this branch.
func configDrift(ctx context.Context, root, rev string) (string, error) {
	if rev == "" {
		rev = "HEAD"
	}
	if _, err := git(ctx, root, nil, nil, "rev-parse", "--verify", "--quiet", rev+"^{commit}"); err != nil {
		return "", nil // no commits yet, or a bare tree: nothing to compare
	}
	base, ok := DefaultBranch(ctx, root)
	if !ok {
		return "", nil
	}
	mb, err := git(ctx, root, nil, nil, "merge-base", rev, base)
	if err != nil {
		return "", nil // unrelated histories
	}
	_, err = git(ctx, root, nil, nil, "diff", "--quiet", mb, rev, "--", ConfigFile)
	if err == nil {
		return "", nil
	}
	var ge *gitError
	if errors.As(err, &ge) && strings.TrimSpace(ge.stderr) == "" {
		return fmt.Sprintf("config drift: %s changed since %s (merge base %s)", ConfigFile, base, short(mb)), nil
	}
	return "", err
}

// HookStatus says which settings files register a hook.
type HookStatus struct {
	Name  string
	Files []string // none: not registered
}

// hookStatus finds each hook in the settings files Claude Code reads for this
// repository. It warns when no Stop hook runs the gate, when a hook pinned to an
// absolute binary path no longer points at an executable, and when a matcher
// leaves out a tool or an agent type the hook is for.
func hookStatus(ctx context.Context, root string) (hooks []HookStatus, problems []string) {
	files := []string{
		filepath.Join(root, ".claude", "settings.json"),
		filepath.Join(root, ".claude", "settings.local.json"),
	}
	if main, err := MainCheckout(ctx, root); err == nil && main != root {
		// Claude Code reads a worktree's local settings from the main checkout.
		files = append(files, filepath.Join(main, ".claude", "settings.local.json"))
	}

	for _, k := range hookKinds {
		hooks = append(hooks, HookStatus{Name: k.Name})
	}
	warn := func(p string) {
		if !slices.Contains(problems, p) { // hooks in one file share a binary
			problems = append(problems, p)
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var found []RegisteredHook
		if err == nil {
			found, err = ReadHooks(b)
		}
		if err != nil {
			warn(fmt.Sprintf("hook settings unreadable: %s: %v", f, err))
			continue
		}
		for _, p := range MatcherProblems(found) {
			warn(p + " in " + f)
		}
		for _, r := range found {
			h := &hooks[slices.IndexFunc(hooks, func(h HookStatus) bool { return h.Name == r.Kind.Name })]
			if !slices.Contains(h.Files, f) {
				h.Files = append(h.Files, f)
			}
			if filepath.IsAbs(r.Binary) {
				if fi, err := os.Stat(r.Binary); err != nil || fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
					warn(fmt.Sprintf("hook binary missing: %s (in %s); re-run `doneness adopt --apply`", r.Binary, f))
				}
			}
		}
	}
	if len(hooks[0].Files) == 0 { // the Stop hook is first in hookKinds
		warn("hook missing: no `doneness hook` Stop hook in .claude/settings.json or settings.local.json; run `doneness adopt --apply`")
	}
	return hooks, problems
}

// MainCheckout is the repository's main working tree (the first entry of
// `git worktree list`), or root when the repository is bare. Claude Code
// reads a linked worktree's .claude/settings.local.json from there.
func MainCheckout(ctx context.Context, root string) (string, error) {
	out, err := git(ctx, root, nil, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	lines := strings.Split(out, "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "worktree ") {
		return root, nil
	}
	if len(lines) > 1 && lines[1] == "bare" {
		return root, nil
	}
	return strings.TrimPrefix(lines[0], "worktree "), nil
}
