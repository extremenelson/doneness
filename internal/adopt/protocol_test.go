package adopt

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/protocol"
)

// protocolOf adopts root and returns the protocol file's text and values: the
// one adopt plans, or root's own once the lines adopt prints are pasted where
// it says. Either is valid, and leaves a second adopt nothing to do.
func protocolOf(t *testing.T, root, org string) (string, protocol.Values) {
	t.Helper()
	o := Options{Root: root, Binary: fakeBin(t)}
	if org != "" {
		o.OrgProtocol = overlay(t, org)
	}
	path := filepath.Join(root, protocol.File)
	old, err := os.ReadFile(path)
	isNew := os.IsNotExist(err)
	p := build(t, o)
	c := change(p, protocol.File)
	var text string
	switch {
	case isNew && (c == nil || len(p.Paste) > 0):
		t.Fatalf("no protocol file planned, but %+v", p.Paste)
	case isNew:
		text = string(c.New)
		defer func() { _ = os.Remove(path) }()
	case c != nil:
		t.Fatalf("adopt edits the repository's own file:\n%s", c.New)
	default:
		text = paste(t, string(old), p.Paste)
		defer files(t, root, map[string]string{protocol.File: string(old)})
	}
	if err := protocol.Check(protocol.File, []byte(text)); err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	files(t, root, map[string]string{protocol.File: text})
	if p := build(t, o); change(p, protocol.File) != nil || len(p.Paste) > 0 {
		t.Errorf("a second adopt wants %+v in:\n%s", p.Paste, text)
	}
	return text, protocol.Parse([]byte(text))
}

var placeRe = regexp.MustCompile(`^(directly above|at the end of the \*\*Landing path:\*\* item that starts on) line ([0-9]+)`)

// paste does by hand what adopt asks for.
func paste(t *testing.T, text string, pastes []protocol.Paste) string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	added := map[int][]string{} // by the index of the line they go above
	for _, p := range pastes {
		m := placeRe.FindStringSubmatch(p.Where)
		if m == nil {
			if !strings.HasPrefix(p.Where, "at the end of the file") {
				t.Fatalf("where is %q?", p.Where)
			}
			added[len(lines)] = append([]string{""}, p.Lines...)
			continue
		}
		at, err := strconv.Atoi(m[2])
		if err != nil {
			t.Fatal(err)
		}
		at--
		if m[1] != "directly above" {
			start, code := lines[at], false
			pad := len(start) - len(strings.TrimLeft(start, " "))
			for at++; at < len(lines); at++ {
				l := lines[at]
				fence := strings.HasPrefix(l, "```")
				if !code && !fence && len(l)-len(strings.TrimLeft(l, " ")) <= pad {
					break
				}
				code = code != fence
			}
		}
		added[at] = append(slices.Clone(p.Lines), added[at]...)
	}
	var out []string
	for i := 0; i <= len(lines); i++ {
		out = append(out, added[i]...)
		if i < len(lines) {
			out = append(out, lines[i])
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func overlay(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "org.md")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProtocolDetectsHostAndBranch(t *testing.T) {
	isolate(t)
	tests := []struct {
		origin, host, title, open string
	}{
		{"git@github.com:acme/widget.git", "github", "# Agent protocol: widget\n", "gh pr create"},
		{"https://user:token@gitlab.com/a/b/widget.git", "gitlab", "# Agent protocol: widget\n", "merge_request.target=main"},
		{"ssh://git@GitHub.com:22/acme/widget", "github", "# Agent protocol: widget\n", "gh pr create"},
		{"https://git.example.com/acme/widget", "", "# Agent protocol: widget\n", "on GitHub, which"},
		{"git@github.com:acme/max-tools.git", "github", "# Agent protocol\n", "gh pr create"}, // "agent" beside "max" would read as a cap
		{"", "", "# Agent protocol: ", "on GitLab, push options"},
	}
	for _, tt := range tests {
		t.Run(tt.origin, func(t *testing.T) {
			root := repo(t, makeRepo)
			if tt.origin != "" {
				git(t, root, "remote", "add", "origin", tt.origin)
			}
			text, v := protocolOf(t, root, "")
			if !strings.HasPrefix(text, tt.title) || strings.Contains(text, "token") {
				t.Errorf("header:\n%s", text)
			}
			if v[protocol.Host] != tt.host || v.Branch() != "main" || !strings.Contains(v[protocol.OpenMR], tt.open) {
				t.Errorf("host %q, branch %q, open %q", v[protocol.Host], v.Branch(), v[protocol.OpenMR])
			}
			if !strings.HasPrefix(v[protocol.Gate], "`doneness check`") || strings.Contains(text, protocol.DefaultBranchMark) {
				t.Errorf("gate or default branch not filled in:\n%s", text)
			}
		})
	}
}

func TestProtocolTargetBranch(t *testing.T) {
	isolate(t)
	root := repo(t, makeRepo)
	git(t, root, "branch", "-m", "trunk")
	if _, v := protocolOf(t, root, ""); v.Branch() != "trunk" {
		t.Errorf("only branch: %q", v.Branch())
	}
	git(t, root, "branch", "other")
	_, err := Build(context.Background(), Options{Root: root, HookTimeout: time.Hour, Binary: fakeBin(t)})
	if err == nil || !strings.Contains(err.Error(), "cannot tell the default branch") {
		t.Errorf("two branches: err = %v", err)
	}
	git(t, root, "update-ref", "refs/remotes/origin/develop", "HEAD")
	git(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	if _, v := protocolOf(t, root, ""); v.Branch() != "develop" {
		t.Errorf("origin/HEAD: %q", v.Branch())
	}

	root = repo(t, makeRepo)
	git(t, root, "branch", "-m", "master")
	git(t, root, "branch", "other")
	if _, v := protocolOf(t, root, ""); v.Branch() != "master" {
		t.Errorf("master among several: %q", v.Branch())
	}

	root = t.TempDir()
	git(t, root, "init", "-q")
	git(t, root, "symbolic-ref", "HEAD", "refs/heads/first")
	files(t, root, makeRepo)
	if _, v := protocolOf(t, root, ""); v.Branch() != "first" {
		t.Errorf("no commit yet: %q", v.Branch())
	}
}

// With an origin whose default branch is not known here, the only local branch
// may be a feature branch, and a local main may not be the default.
func TestProtocolTargetBranchWithUnknownOriginHead(t *testing.T) {
	isolate(t)
	root := repo(t, makeRepo)
	git(t, root, "remote", "add", "origin", "git@gitlab.com:acme/widget.git")
	p := build(t, Options{Root: root, Binary: fakeBin(t)})
	if !strings.Contains(strings.Join(p.Warnings, "\n"), "Target branch is a guess, main") {
		t.Errorf("a guessed main is not reported: %q", p.Warnings)
	}
	git(t, root, "branch", "-m", "feat/x")
	o := Options{Root: root, HookTimeout: time.Hour, Binary: fakeBin(t)}
	if _, err := Build(context.Background(), o); err == nil || !strings.Contains(err.Error(), "git remote set-head origin --auto") {
		t.Errorf("a lone feature branch: err = %v", err)
	}
	// A repository that needs no branch filled in is not stopped by that.
	files(t, root, map[string]string{protocol.File: "- **Landing path:** `/ship-it`\n"})
	if _, v := protocolOf(t, root, ""); v[protocol.CloseContract] == "" {
		t.Error("the Close contract was not filled in")
	}
}

// An overlay may leave each repository's branch to adopt.
func TestProtocolOverlayBranchMark(t *testing.T) {
	isolate(t)
	const push = "- **Landing path:** a branch. `/land-mr`\n  **Open the MR with:** `-o merge_request.create -o merge_request.target="
	root := repo(t, makeRepo)
	git(t, root, "branch", "-m", "trunk")
	_, v := protocolOf(t, root, push+protocol.DefaultBranchMark+"`\n")
	if !strings.Contains(v[protocol.OpenMR], "merge_request.target=trunk`") {
		t.Errorf("open = %q", v[protocol.OpenMR])
	}
	_, v = protocolOf(t, root, push+protocol.DefaultBranchMark+"`\n  **Target branch:** `"+protocol.DefaultBranchMark+"`.\n")
	if v[protocol.TargetBranch] != "`trunk`." || !strings.Contains(v[protocol.OpenMR], "merge_request.target=trunk`") {
		t.Errorf("target = %q, open = %q", v[protocol.TargetBranch], v[protocol.OpenMR])
	}
	o := Options{Root: root, HookTimeout: time.Hour, Binary: fakeBin(t), OrgProtocol: overlay(t, push+"main`\n")}
	if _, err := Build(context.Background(), o); err == nil || !strings.Contains(err.Error(), `targets "main", but Target branch is "trunk"`) {
		t.Errorf("two targets: err = %v", err)
	}
}

// defaults < org overlay < repo file.
func TestProtocolLayers(t *testing.T) {
	isolate(t)
	const org = "- **Max agents:** 3\n- **Blocking labels:** `frozen`\n- **Target branch:** `develop`\n"
	root := repo(t, makeRepo)
	git(t, root, "remote", "add", "origin", "git@gitlab.com:acme/widget.git")

	_, v := protocolOf(t, root, org)
	if v[protocol.MaxAgents] != "3" || v[protocol.BlockingLabels] != "`frozen`" || v[protocol.CarveOuts] != "none." {
		t.Errorf("a fresh file: %q", v)
	}
	if !strings.Contains(v[protocol.OpenMR], "merge_request.target=develop") {
		t.Errorf("the default for %s ignores the org's target branch: %q", protocol.OpenMR, v[protocol.OpenMR])
	}

	const own = "# Ours\n\n- **Max agents:** 2\n- **Carve-outs:** `infra/`\n\nOur prose.\n"
	files(t, root, map[string]string{protocol.File: own})
	text, v := protocolOf(t, root, org)
	if v[protocol.MaxAgents] != "2" {
		t.Errorf("the org's Max agents beat the repo's: %q", v[protocol.MaxAgents])
	}
	if v[protocol.BlockingLabels] != "`frozen`" || v.Branch() != "develop" {
		t.Errorf("the org's values are not in the file: %q", v)
	}
	if n := strings.Count(text, "**Max agents:**"); n != 1 {
		t.Errorf("Max agents appears %d times:\n%s", n, text)
	}
	// An optional key nobody set keeps the meaning of its absence.
	if _, ok := v[protocol.Isolation]; ok {
		t.Error("an optional default was added to an existing file")
	}
}

// What an overlay may say reaches the file, new or not, and the file is valid
// (protocolOf checks it).
func TestProtocolOverlayRoundTrips(t *testing.T) {
	isolate(t)
	const org = "- **Max agents:** 3. The CI has few runners.\n- **Agent preferences:** Fix small findings;\n  file the rest.\n- **Routine paths:** 1. `docs/*`\n"
	for _, own := range []string{"", "- **Close contract:** x\n- **Landing path:** `/ship-it`\n\nThe shared conventions are elsewhere.\n"} {
		root := repo(t, makeRepo)
		if own != "" {
			files(t, root, map[string]string{protocol.File: own})
		}
		text, _ := protocolOf(t, root, org)
		for _, line := range strings.SplitAfter(org, "\n- ") {
			if line = strings.TrimSuffix(line, "\n- "); !strings.Contains(text, line) {
				t.Errorf("%q is not in:\n%s", line, text)
			}
		}
	}
}

// adopt never writes to a protocol file that exists. It prints what the file
// lacks and where that goes (protocolOf checks that it fits there).
func TestProtocolNeverEditsAnExistingFile(t *testing.T) {
	isolate(t)
	const complete = "- **Gate:** `true`\n- **Landing path:** `/ship-it`\n- **Close contract:** x\n"
	const org = "- **Pools:** `a` (primary)\n"
	tests := []struct {
		name, own, org string
		want           []string // what adopt prints; none when nothing is missing
	}{
		{"partial", "# Ours\n\n- **Gate:** `true`\n- **Landing path:** a branch. `/land-mr`\n  **MR body:** x\n\nProse.\n", "",
			[]string{"directly above line 4:\n\n- **Carve-outs:** none.\n- **Close contract:** ", "at the end of the **Landing path:** item that starts on line 4:\n\n  **Target branch:** `main`"}},
		{"unindented code block below a label", "- **Landing path:** `/ship-it`\n- **Gate:** run this before every commit:\n```sh\nmake check\n```\n", "",
			[]string{"directly above line 2:\n\n- **Close contract:** "}},
		{"only the overlay has it", complete, org, []string{"directly above line 3:\n\n" + org}},
		{"the file wins", complete + "- **Pools:** `b` (primary)\n", org, nil},
		{"complete", complete, "", nil},
		{"no labelled line", "# Ours\n", "", []string{"at the end of the file, after a blank line:\n\n- **Gate:** "}},
		{"empty", "", "", []string{"at the end of the file, after a blank line:\n\n- **Gate:** "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := repo(t, makeRepo)
			files(t, root, map[string]string{protocol.File: tt.own})
			protocolOf(t, root, tt.org)
			p := build(t, Options{Root: root, Binary: fakeBin(t), OrgProtocol: overlay(t, tt.org)})
			var out strings.Builder
			if err := p.Write(context.Background(), &out); err != nil {
				t.Fatal(err)
			}
			for _, want := range tt.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("no %q in:\n%s", want, out.String())
				}
			}
			if printed := strings.Contains(out.String(), "add these lines"); printed != (tt.want != nil) {
				t.Errorf("asks for lines: %v:\n%s", printed, out.String())
			}
			if err := p.Apply(); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(root, protocol.File)); err != nil || string(got) != tt.own {
				t.Errorf("the file is now %q, %v", got, err)
			}
		})
	}
}

// A block an overlay nests under a landing value arrives whole, and the file
// is valid (protocolOf checks it).
func TestProtocolNestedBlocks(t *testing.T) {
	isolate(t)
	const partial = "# Ours\n\n- **Gate:** `true`\n- **Carve-outs:** none.\n- **Close contract:** x\n- **Landing path:** a branch. `/land-mr`\n- **Blocking labels:** `frozen`\n"
	blocks := map[string][]string{
		"code block": {"```", "Summary", "  Test plan", "```"},
		"list":       {"- a summary", "  that wraps", "- a test plan"},
	}
	for name, block := range blocks {
		for _, marker := range []string{"  ", "    "} { // where the nested bullet starts
			for _, own := range []string{"", partial} {
				t.Run(name+marker+own[:min(6, len(own))], func(t *testing.T) {
					pad := "\n" + marker + "  "
					org := "- **Landing path:** a branch. `/land-mr`\n" + marker + "- **MR body:**" + pad + strings.Join(block, pad) + "\n- **Host:** github\n- **Claim tool:** bd\n"
					root := repo(t, makeRepo)
					if own != "" {
						files(t, root, map[string]string{protocol.File: own})
					}
					text, v := protocolOf(t, root, org)
					if want := "\n" + strings.Join(block, "\n"); v[protocol.MRBody] != want {
						t.Errorf("MR body = %q, want %q", v[protocol.MRBody], want)
					}
					if want := "  **MR body:**\n  " + strings.Join(block, "\n  ") + "\n"; !strings.Contains(text, want) {
						t.Errorf("no\n%s\nin:\n%s", want, text)
					}
					if own != "" && v[protocol.BlockingLabels] != "`frozen`" {
						t.Errorf("the repo's Blocking labels = %q", v[protocol.BlockingLabels])
					}
				})
			}
		}
	}
}

// A complete file needs nothing, whatever code blocks stand around its lines.
func TestProtocolCompleteFileNeedsNothing(t *testing.T) {
	isolate(t)
	const step = "1. ```sh\n   npm ci\n   ```\n"
	const own = "- **Gate:** `true`\n- **Landing path:** a branch. `/land-mr`\n  **Target branch:** `release`.\n  **Commit subject:** x\n" +
		"  **Open the MR with:** a push and then `gh pr create`.\n  **MR body:** x\n  **Pre-push audit:** none.\n- **Carve-outs:** migrations\n- **Close contract:** x\n"
	for _, text := range []string{own, step + "\n" + own, step + "\n" + own + step, own + step} {
		root := repo(t, makeRepo)
		files(t, root, map[string]string{protocol.File: text})
		if p := build(t, Options{Root: root, Binary: fakeBin(t)}); change(p, protocol.File) != nil || len(p.Paste) > 0 {
			t.Errorf("%q needs %+v", text, p.Paste)
		}
	}
}

// adopt asks for no line that would not read as it is meant where it goes.
func TestProtocolStopsWhenAValueWouldChange(t *testing.T) {
	isolate(t)
	root := repo(t, makeRepo)
	files(t, root, map[string]string{protocol.File: "# Ours\n\n<!-- never closed\n"})
	_, err := Build(context.Background(), Options{Root: root, HookTimeout: time.Hour, Binary: fakeBin(t)})
	if err == nil || !strings.Contains(err.Error(), "without changing how **Gate:** reads") {
		t.Errorf("err = %v", err)
	}
}

// An overlay's value may contradict the file: the file is not what to blame.
func TestProtocolOverlayConflictsWithTheFile(t *testing.T) {
	isolate(t)
	root := repo(t, makeRepo)
	files(t, root, map[string]string{protocol.File: "- **Landing path:** `/ship-it`\n  **Target branch:** `develop`\n- **Close contract:** x\n"})
	org := overlay(t, "- **Landing path:** `/ship-it`\n  **Open the MR with:** `-o merge_request.create -o merge_request.target=main`\n")
	_, err := Build(context.Background(), Options{Root: root, HookTimeout: time.Hour, Binary: fakeBin(t), OrgProtocol: org})
	if err == nil || !strings.Contains(err.Error(), `targets "main", but Target branch is "develop"`) || !strings.Contains(err.Error(), "lines are counted with the missing ones added") || !strings.Contains(err.Error(), "change the overlay") {
		t.Errorf("err = %v", err)
	}
}

// The script reads these at any depth, so there too the repo's value wins.
func TestProtocolKeepsNestedValues(t *testing.T) {
	isolate(t)
	const nested = "- **Loop:** settings\n  - **Max agents:** 2\n  - **Host:** gitlab\n  - **Agent preferences:** Be brief.\n"
	root := repo(t, makeRepo)
	files(t, root, map[string]string{protocol.File: nested})
	text, v := protocolOf(t, root, "- **Max agents:** 3\n- **Host:** github\n- **Agent preferences:** Be kind.\n")
	if !strings.HasPrefix(text, nested) {
		t.Errorf("the repo's own text changed:\n%s", text)
	}
	for _, label := range []string{"**Max agents:**", "**Host:**", "**Agent preferences:**"} {
		if n := strings.Count(text, label); n != 1 {
			t.Errorf("%s appears %d times:\n%s", label, n, text)
		}
	}
	if !strings.Contains(v[protocol.OpenMR], "merge_request.create") {
		t.Errorf("the default for %s ignores the nested Host: %q", protocol.OpenMR, v[protocol.OpenMR])
	}
}

func TestProtocolErrors(t *testing.T) {
	isolate(t)
	ctx := context.Background()
	root := repo(t, makeRepo)
	o := Options{Root: root, HookTimeout: time.Hour, Binary: fakeBin(t)}

	o.OrgProtocol = overlay(t, "- **Max agents:** many\n")
	if _, err := Build(ctx, o); err == nil || !strings.Contains(err.Error(), "org.md: line 1: **Max agents:** must be") {
		t.Errorf("invalid overlay: %v", err)
	}
	o.OrgProtocol = filepath.Join(root, "absent.md")
	if _, err := Build(ctx, o); err == nil || !strings.Contains(err.Error(), "--org-protocol") {
		t.Errorf("missing overlay: %v", err)
	}
	o.OrgProtocol = ""
	files(t, root, map[string]string{protocol.File: "- **Claim tool:** git\n"})
	if _, err := Build(ctx, o); err == nil || !strings.Contains(err.Error(), "must be bops or bd") {
		t.Errorf("invalid file: %v", err)
	}
	// A label adopt cannot read is not a missing value to fill in beside it.
	for _, label := range []string{"**Target Branch:**", "**Target branch**:"} {
		files(t, root, map[string]string{protocol.File: "- **Landing path:** a branch. `/land-mr`\n  " + label + " develop\n"})
		if _, err := Build(ctx, o); err == nil || !strings.Contains(err.Error(), "write the label exactly as **Target branch:**") {
			t.Errorf("%s: %v", label, err)
		}
	}
	files(t, root, map[string]string{protocol.File: "1. **Gate:** `make check`\n"})
	if _, err := Build(ctx, o); err == nil || !strings.Contains(err.Error(), "**Gate:** is not read here") {
		t.Errorf("a numbered Gate: %v", err)
	}
}

func TestProtocolHostWarning(t *testing.T) {
	isolate(t)
	root := repo(t, makeRepo)
	git(t, root, "remote", "add", "origin", "git@github.com:acme/widget.git")
	p := build(t, Options{Root: root, Binary: fakeBin(t), OrgProtocol: overlay(t, "- **Host:** gitlab\n")})
	if !strings.Contains(strings.Join(p.Warnings, "\n"), "Host is gitlab, but origin is on github") {
		t.Errorf("warnings = %q", p.Warnings)
	}
}
