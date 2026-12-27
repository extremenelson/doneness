package adopt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/protocol"
)

// protocolOf adopts root and returns the planned protocol file's text and
// values, having checked that it is valid.
func protocolOf(t *testing.T, root, org string) (string, protocol.Values) {
	t.Helper()
	o := Options{Root: root, Binary: fakeBin(t)}
	if org != "" {
		o.OrgProtocol = overlay(t, org)
	}
	c := change(build(t, o), protocol.File)
	if c == nil {
		t.Fatal("no protocol file planned")
	}
	if err := protocol.Check(c.Rel, c.New); err != nil {
		t.Fatalf("%v\n%s", err, c.New)
	}
	return string(c.New), protocol.Parse(c.New)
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
	if !strings.HasPrefix(text, "# Ours\n\n- **Max agents:** 2\n- **Carve-outs:** `infra/`\n") || !strings.HasSuffix(text, "\n\nOur prose.\n") {
		t.Errorf("the repo's own text changed:\n%s", text)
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
