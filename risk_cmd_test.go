package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/extremenelson/doneness/internal/protocol"
)

const riskLine = "- **Risk paths:** docs/tests: `docs/*`; internal: `internal/*`; auth: `auth/*`; infra: `.doneness.json`\n"

// commitFiles writes and commits files, given as path and text in turn.
func commitFiles(t *testing.T, repo string, files ...string) {
	t.Helper()
	for i := 0; i < len(files); i += 2 {
		path := filepath.Join(repo, files[i])
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(files[i+1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "change")
}

// risk runs `doneness risk` in repo and wants it to succeed.
func risk(t *testing.T, repo string, args ...string) string {
	t.Helper()
	t.Chdir(repo)
	return captureStdout(t, func() {
		if err := run(append([]string{"risk"}, args...)); err != nil {
			t.Errorf("risk %v: %v", args, err)
		}
	})
}

func TestRiskText(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "docs/a.md", "a", "auth/x.go", "x", "auth/y.go", "y")
	if got, want := risk(t, repo, "main..HEAD"), "risk: auth\n\ndecided by:\n  auth/x.go\n  auth/y.go\n"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	commitFiles(t, repo, "other.go", "o", "tab\tname", "o")
	want := "risk: unclassified\n\ndecided by, as no level matches:\n  other.go\n  \"tab\\tname\"\n\n" +
		"highest level matched: auth\n  auth/x.go\n  auth/y.go\n"
	if got := risk(t, repo, "main..HEAD"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got, want := risk(t, repo, "HEAD..HEAD"), "risk: unclassified\n\nno files changed\n\nhighest level matched: none\n"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRiskJSON(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "other.go", "o")
	var got map[string]any
	if err := json.Unmarshal([]byte(risk(t, repo, "--json", "main..")), &got); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if want := `{"decided_by":["other.go"],"highest_matched":"","highest_matched_files":[],"level":"unclassified"}`; string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func riskJSON(t *testing.T, repo, revs string) protocol.Risk {
	t.Helper()
	var r protocol.Risk
	if err := json.Unmarshal([]byte(risk(t, repo, "--json", revs)), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRiskCountsARenameUnderBothPaths(t *testing.T) {
	for _, tt := range []struct{ from, to, level, by string }{
		{"auth/x.go", "docs/x.go", "auth", "auth/x.go"},
		{"docs/x.go", "auth/x.go", "auth", "auth/x.go"},
		{"other.go", "docs/x.go", protocol.Unclassified, "other.go"},
	} {
		repo := pinnedRepo(t, "true", pinnedFile(riskLine))
		gitOut(t, repo, "config", "diff.renames", "copies")
		commitFiles(t, repo, tt.from, "the same text\n")
		gitOut(t, repo, "switch", "-q", "-c", "work")
		if err := os.MkdirAll(filepath.Join(repo, filepath.Dir(tt.to)), 0o755); err != nil {
			t.Fatal(err)
		}
		gitOut(t, repo, "mv", tt.from, tt.to)
		gitOut(t, repo, "commit", "-q", "-m", "move")
		if r := riskJSON(t, repo, "main..HEAD"); r.Level != tt.level || !slices.Equal(r.DecidedBy, []string{tt.by}) {
			t.Errorf("%s -> %s: %+v", tt.from, tt.to, r)
		}
	}
}

func TestRiskWithoutAMap(t *testing.T) {
	for name, file := range map[string]string{"no line": pinnedFile(""), "no file": ""} {
		repo := pinnedRepo(t, "true", file)
		gitOut(t, repo, "switch", "-q", "-c", "work")
		commitFiles(t, repo, "docs/a.md", "a")
		if r := riskJSON(t, repo, "main..HEAD"); r.Level != protocol.Unclassified || r.HighestMatched != "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// The range's changes are those made since its two sides parted, with either
// spelling, from a subdirectory too, and whatever is checked out.
func TestRiskRange(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "docs/a.md", "a", "internal/x.go", "x")
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, "auth/x.go", "x")
	for _, revs := range []string{"main..work", "main...work", "..work"} {
		if r := riskJSON(t, repo, revs); r.Level != "internal" {
			t.Errorf("%s: %+v", revs, r)
		}
	}
	gitOut(t, repo, "switch", "-q", "work")
	if r := riskJSON(t, filepath.Join(repo, "docs"), "main.."); r.Level != "internal" {
		t.Errorf("from a subdirectory: %+v", r)
	}
}

// A change cannot lower its own level by editing the map.
func TestRiskReadsTheMapFromTheBase(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "auth/x.go", "x", protocol.File, pinnedFile("- **Risk paths:** docs/tests: `*`\n"))
	if r := riskJSON(t, repo, "main..HEAD"); r.Level != "auth" || !slices.Equal(r.DecidedBy, []string{"auth/x.go"}) {
		t.Errorf("%+v", r)
	}
	// The base's own map, not the older one where the branch began.
	gitOut(t, repo, "switch", "-q", "main")
	commitFiles(t, repo, protocol.File, pinnedFile("- **Risk paths:** docs/tests: `docs/*`; infra: `auth/*`\n"))
	if r := riskJSON(t, repo, "main..work"); r.Level != "infra" {
		t.Errorf("after main changed its map: %+v", r)
	}
}

// main and work have merged each other, so they parted in two places, and only
// one of them shows that work put the file back.
func TestRiskCountsEveryMergeBase(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	commitFiles(t, repo, "auth/x.go", "1")
	gitOut(t, repo, "switch", "-q", "-c", "work")
	commitFiles(t, repo, "docs/a.md", "a")
	gitOut(t, repo, "branch", "before")
	gitOut(t, repo, "switch", "-q", "main")
	// The older of the two, so that git alone would pick the other.
	t.Setenv("GIT_COMMITTER_DATE", "2001-01-01T00:00:00Z")
	commitFiles(t, repo, "auth/x.go", "2")
	t.Setenv("GIT_COMMITTER_DATE", "2030-01-01T00:00:00Z")
	gitOut(t, repo, "switch", "-q", "work")
	gitOut(t, repo, "merge", "-q", "-s", "ours", "-m", "merge main", "main")
	gitOut(t, repo, "switch", "-q", "main")
	gitOut(t, repo, "merge", "-q", "-m", "merge work", "before")
	if bases := strings.Fields(gitOut(t, repo, "merge-base", "--all", "main", "work")); len(bases) != 2 {
		t.Fatalf("merge bases: %v", bases)
	}
	if r := riskJSON(t, repo, "main..work"); r.Level != "auth" || !slices.Equal(r.DecidedBy, []string{"auth/x.go"}) {
		t.Errorf("%+v", r)
	}
}

// A submodule may ask git to leave its changes out of a diff.
func TestRiskCountsAnIgnoredSubmodule(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	commitFiles(t, repo, ".gitmodules", "[submodule \"s\"]\n\tpath = auth/s\n\turl = ./s\n\tignore = all\n")
	gitlink := func(commit string) {
		gitOut(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat(commit, 40)+",auth/s")
		gitOut(t, repo, "commit", "-q", "-m", "submodule")
	}
	gitlink("1")
	gitOut(t, repo, "switch", "-q", "-c", "work")
	gitlink("2")
	if r := riskJSON(t, repo, "main..work"); !slices.Equal(r.DecidedBy, []string{"auth/s"}) {
		t.Errorf("%+v", r)
	}
}

func TestRiskRefusesALinkedProtocolFile(t *testing.T) {
	repo := pinnedRepo(t, "true", "")
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../other.md", filepath.Join(repo, protocol.File)); err != nil {
		t.Fatal(err)
	}
	commitFiles(t, repo, "other.md", pinnedFile(riskLine))
	t.Chdir(repo)
	var err error
	out := captureStderr(t, func() { err = run([]string{"risk", "HEAD..HEAD"}) })
	if ec := exitCode(0); !errors.As(err, &ec) || ec != 2 || !strings.Contains(out, "is a symbolic link") {
		t.Errorf("%v, %q", err, out)
	}
}

// With GIT_DIR set, git takes a subdirectory for the top level.
func TestRiskRefusesGitDir(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile(riskLine))
	t.Chdir(filepath.Join(repo, "docs"))
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	var err error
	out := captureStderr(t, func() { err = run([]string{"risk", "HEAD..HEAD"}) })
	if ec := exitCode(0); !errors.As(err, &ec) || ec != 2 || !strings.Contains(out, "risk: GIT_DIR or GIT_WORK_TREE") {
		t.Errorf("%v, %q", err, out)
	}
}

func TestRiskErrors(t *testing.T) {
	repo := pinnedRepo(t, "true", pinnedFile("- **Risk paths:** high: `*`\n"))
	t.Chdir(repo)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{nil, "usage: doneness risk"},
		{[]string{"HEAD"}, `"HEAD" is not a revision range such as origin/main..HEAD`},
		{[]string{"nowhere..HEAD"}, "nowhere"},
		{[]string{"HEAD..HEAD"}, `"high" is not a risk level`},
	} {
		var err error
		out := captureStderr(t, func() { err = run(append([]string{"risk"}, tt.args...)) })
		if ec := exitCode(0); !errors.As(err, &ec) || ec != 2 || !strings.Contains(out, tt.want) {
			t.Errorf("risk %v: %v, %q; want exit 2 and %q", tt.args, err, out, tt.want)
		}
	}
}
