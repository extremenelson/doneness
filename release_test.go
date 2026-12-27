package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func pluginVersion(t *testing.T) string {
	t.Helper()
	version, _ := readJSON(t, pluginRoot+"/.claude-plugin/plugin.json")["version"].(string)
	if version == "" {
		t.Fatal("plugin.json has no version")
	}
	return version
}

// The release workflow runs this script before it publishes anything.
func TestReleaseTagCheck(t *testing.T) {
	version := pluginVersion(t)
	for _, tt := range []struct {
		name, tag string
		ok        bool
	}{
		{"matching", "v" + version, true},
		{"another version", "v" + version + "1", false},
		{"no v", version, false},
		{"empty", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := exec.Command("sh", "scripts/check-release-tag.sh", tt.tag).CombinedOutput()
			if (err == nil) != tt.ok {
				t.Errorf("tag %q: err = %v, want ok = %v\n%s", tt.tag, err, tt.ok, out)
			}
			if !tt.ok && !strings.Contains(string(out), "v"+version) {
				t.Errorf("tag %q: the failure does not name the expected tag v%s:\n%s", tt.tag, version, out)
			}
		})
	}
}

// The checks only protect a release if they run before goreleaser publishes it.
func TestReleaseWorkflowChecksFirst(t *testing.T) {
	workflow := readFile(t, ".github/workflows/release.yml")
	publish := strings.Index(workflow, "uses: goreleaser/goreleaser-action@")
	if publish < 0 {
		t.Fatal("release.yml does not run goreleaser")
	}
	for _, check := range []string{
		`run: sh scripts/check-release-tag.sh "$GITHUB_REF_NAME"`,
		`run: git merge-base --is-ancestor "$GITHUB_SHA" origin/main`,
		`test "$version" = "$GITHUB_REF_NAME"`,
	} {
		if i := strings.Index(workflow, check); i < 0 || i > publish {
			t.Errorf("release.yml does not run %q before goreleaser", check)
		}
	}
}

// A binary built from a tagged commit reports the tag as its version. The tag
// is made in a repository of its own, never in this one. It is the next
// release's tag, because Go does not stamp every tag: from v2 on, it ignores
// one unless the module path ends in /v2, so a bump to 2.0.0 fails here first.
func TestTaggedBuildReportsTag(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the doneness binary")
	}
	isolateGit(t)
	tag := "v" + pluginVersion(t)
	repo := t.TempDir()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, "go.mod", ".gitignore", ".goreleaser.yaml", "LICENSE", "README.md") {
		if err := os.WriteFile(filepath.Join(repo, f), []byte(readFile(t, f)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(repo, "internal"), os.DirFS("internal")); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "init", "-q")
	gitOut(t, repo, "remote", "add", "origin", "https://github.com/extremenelson/doneness")
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-q", "-m", "release")
	gitOut(t, repo, "tag", tag)

	reportsTag := func(t *testing.T, bin string) {
		t.Helper()
		for _, arg := range []string{"version", "--version"} {
			out, err := exec.Command(bin, arg).CombinedOutput()
			if err != nil || string(out) != tag+"\n" {
				t.Errorf("doneness %s = %q, %v; want %s", arg, out, err, tag)
			}
		}
	}

	t.Run("go build", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "doneness")
		build := exec.Command("go", "build", "-trimpath", "-buildvcs=true", "-o", bin, ".")
		build.Dir = repo
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		reportsTag(t, bin)

		// One binary, two repositories: only the other pin gets a warning.
		for pin, warns := range map[string]bool{tag: false, "v0.0.1": true} {
			check := exec.Command(bin, "check")
			check.Dir = pinnedRepo(t, "true", pinnedFile("- **Harness version:** "+pin+"\n"))
			out, err := check.CombinedOutput()
			if err != nil || strings.Contains(string(out), "pins doneness "+pin+", but this is "+tag) != warns {
				t.Errorf("check with pin %s: %v, want warning = %v:\n%s", pin, err, warns, out)
			}
		}
	})

	// The real release build, short of publishing.
	t.Run("goreleaser", func(t *testing.T) {
		if _, err := exec.LookPath("goreleaser"); err != nil {
			t.Skip("goreleaser not on PATH")
		}
		release := exec.Command("goreleaser", "release", "--clean", "--skip=publish")
		release.Dir = repo
		if out, err := release.CombinedOutput(); err != nil {
			t.Fatalf("goreleaser: %v\n%s", err, out)
		}
		sums := readFile(t, filepath.Join(repo, "dist", "checksums.txt"))
		for _, target := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64"} {
			archive := "doneness_" + strings.TrimPrefix(tag, "v") + "_" + target + ".tar.gz"
			if _, err := os.Stat(filepath.Join(repo, "dist", archive)); err != nil {
				t.Error(err)
			}
			if !strings.Contains(sums, "  "+archive+"\n") {
				t.Errorf("checksums.txt does not list %s:\n%s", archive, sums)
			}
		}
		bins, err := filepath.Glob(filepath.Join(repo, "dist", "doneness_"+runtime.GOOS+"_"+runtime.GOARCH+"*", "doneness"))
		if err != nil || len(bins) != 1 {
			t.Fatalf("binaries for this platform = %q, %v; want one", bins, err)
		}
		reportsTag(t, bins[0])
	})
}
