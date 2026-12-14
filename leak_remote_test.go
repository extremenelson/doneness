package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/extremenelson/doneness/internal/leak"
)

// installEnv isolates the global git config and PATH for leakInstall.
func installEnv(t *testing.T) (bin string) {
	t.Helper()
	tmp := t.TempDir()
	bin = filepath.Join(tmp, "bin")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(tmp, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(git))
	list := filepath.Join(tmp, "denylist")
	if err := os.WriteFile(list, []byte("zebrafish-[0-9]+\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(leak.PathEnv, list)
	t.Chdir(tmp)
	return bin
}

func remotesBd(json string) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		return []byte(json), nil
	}
}

func runInstall(t *testing.T, bd func(context.Context, string, ...string) ([]byte, error), args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	err := leakInstall(args, "", &out, &errb, bd)
	return out.String() + errb.String(), err
}

func TestLeakInstall(t *testing.T) {
	bin := installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)

	out, err := runInstall(t, bd, "--bin", bin)
	if code(err) != 1 || !strings.Contains(out, "TO ADD") || !strings.Contains(out, "TO LINK") {
		t.Fatalf("dry run = %v:\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(bin, helperName)); err == nil {
		t.Fatal("the dry run wrote the link")
	}

	out, err = runInstall(t, bd, "--apply", "--bin", bin)
	if err != nil || !strings.Contains(out, "ADDED") || !strings.Contains(out, "LINKED") {
		t.Fatalf("apply = %v:\n%s", err, out)
	}
	rule, _ := exec.Command("git", "config", "--global", "--get", "url.doneness::ssh://git@example.com/o/r.git.pushinsteadof").Output()
	if strings.TrimSpace(string(rule)) != "ssh://git@example.com/o/r.git" {
		t.Errorf("rule = %q", rule)
	}

	// Idempotent, and --check agrees.
	if out, err := runInstall(t, bd, "--apply", "--bin", bin); err != nil || strings.Contains(out, "ADDED") {
		t.Errorf("second apply = %v:\n%s", err, out)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", bin); err != nil {
		t.Errorf("check = %v:\n%s", err, out)
	}
	rules, _ := exec.Command("git", "config", "--global", "--get-all", "url.doneness::ssh://git@example.com/o/r.git.pushinsteadof").Output()
	if n := strings.Count(string(rules), "\n"); n != 1 {
		t.Errorf("%d rules after two applies, want 1", n)
	}
}

func TestLeakInstallRefusals(t *testing.T) {
	bin := installEnv(t)

	out, err := runInstall(t, remotesBd(`[{"name":"hub","url":"https://doltremoteapi.dolthub.com/o/r"}]`), "--apply", "--bin", bin)
	if code(err) != 1 || !strings.Contains(out, "UNGUARDED hub") {
		t.Errorf("a DoltHub remote = %v:\n%s", err, out)
	}
	out, err = runInstall(t, remotesBd(`[{"name":"web","url":"git+https://example.com/o/r.git"}]`), "--apply", "--bin", bin)
	if code(err) != 1 || !strings.Contains(out, "UNGUARDED web") {
		t.Errorf("a git+https remote = %v:\n%s", err, out)
	}

	if err := exec.Command("git", "config", "--global", "url.mirror::ssh://h/r.git.pushInsteadOf", "ssh://h/r.git").Run(); err != nil {
		t.Fatal(err)
	}
	out, err = runInstall(t, remotesBd(`[{"name":"origin","url":"git+ssh://h/r.git"}]`), "--apply", "--bin", bin)
	if code(err) != 1 || !strings.Contains(out, "CONFLICT") {
		t.Errorf("a conflicting rule = %v:\n%s", err, out)
	}

	out, err = runInstall(t, remotesBd(`[]`), "--apply", "--bin", bin)
	if code(err) != 2 || !strings.Contains(out, "no Dolt remote") {
		t.Errorf("no remotes = %v:\n%s", err, out)
	}

	// The applies above linked the helper; put a plain file in its place.
	if err := os.Remove(filepath.Join(bin, helperName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, helperName), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err = runInstall(t, remotesBd(`[{"name":"o","url":"git+ssh://h2/r.git"}]`), "--apply", "--bin", bin)
	if code(err) != 2 || !strings.Contains(out, "not a symlink") {
		t.Errorf("a file in the link's place = %v:\n%s", err, out)
	}
}

func TestRemoteHelperRefusesWithoutLedger(t *testing.T) {
	var out, errb bytes.Buffer
	t.Setenv("GIT_DIR", t.TempDir())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("capabilities\nconnect git-receive-pack\n")
	_ = w.Close()
	err = remoteHelper([]string{"origin", "file:///nowhere.git"}, "", r, &out, &errb, nil)
	if code(err) != 2 || !strings.Contains(errb.String(), "not a Dolt git-remote cache") {
		t.Errorf("remoteHelper = %v: %s", err, errb.String())
	}
	if strings.Contains(out.String(), "\n\n\n") {
		t.Error("the helper told git it had connected")
	}
}

// TestRemoteHelperProbesOnlyAfterTheScan checks that a push the helper
// refuses never runs the user's ssh program for git's variant probe.
func TestRemoteHelperProbesOnlyAfterTheScan(t *testing.T) {
	probed := false
	old := probeSSH
	probeSSH = func([]string) bool { probed = true; return true }
	t.Cleanup(func() { probeSSH = old })
	// Only GIT_SSH names the program, an unknown one, so the probe is
	// reachable: nothing from the developer's environment or config.
	for _, k := range []string{"GIT_SSH_COMMAND", "GIT_SSH_VARIANT"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH", "/opt/myssh")
	if _, err := leak.ReceivePack("ssh://h:22/r.git", leak.SSHConfig{}, probeSSH); err != nil || !probed {
		t.Fatalf("control: ReceivePack = %v, probed %v; the probe must be reachable here", err, probed)
	}
	probed = false
	t.Setenv("GIT_DIR", t.TempDir())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("capabilities\nconnect git-receive-pack\n")
	_ = w.Close()
	var out, errb bytes.Buffer
	err = remoteHelper([]string{"origin", "ssh://h:22/r.git"}, "", r, &out, &errb, nil)
	if code(err) != 2 || !strings.Contains(errb.String(), "not a Dolt git-remote cache") {
		t.Errorf("remoteHelper = %v: %s", err, errb.String())
	}
	if probed {
		t.Error("the helper ran the ssh variant probe for a push it refused")
	}
}

// runHelperAt runs the remote helper for a push from gitDir with the
// denylist at listPath and returns what it printed on stderr.
func runHelperAt(t *testing.T, gitDir, listPath string) string {
	t.Helper()
	return runHelperFor(t, "file:///nowhere.git", gitDir, listPath)
}

// runHelperFor is runHelperAt for a push to target.
func runHelperFor(t *testing.T, target, gitDir, listPath string) string {
	t.Helper()
	t.Setenv("GIT_DIR", gitDir)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("capabilities\nconnect git-receive-pack\n")
	_ = w.Close()
	var out, errb bytes.Buffer
	if err := remoteHelper([]string{"origin", target}, listPath, r, &out, &errb, nil); code(err) != 2 {
		t.Fatalf("remoteHelper = %v: %s", err, errb.String())
	}
	return errb.String()
}

// TestRemoteHelperWithholdsLedgerNames checks that the refusals the helper
// makes before the scan, while it finds the pushing ledger and database,
// print no ledger path, database name or dolt_mode that the denylist
// matches, and print none at all when no denylist can be loaded.
func TestRemoteHelperWithholdsLedgerNames(t *testing.T) {
	tmp := t.TempDir()
	list := filepath.Join(tmp, "denylist")
	if err := os.WriteFile(list, []byte("zebrafish-[0-9]+\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clean := filepath.Join(tmp, "clean-denylist")
	if err := os.WriteFile(clean, []byte("nomatch-[0-9]+\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A denylist that loads but has no patterns matches nothing, so it must
	// count as no denylist, not as one that withholds nothing.
	empty := filepath.Join(tmp, "empty-denylist")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := func(meta string) string {
		root := filepath.Join(t.TempDir(), "zebrafish-1")
		if err := os.MkdirAll(filepath.Join(root, ".beads"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".beads", "metadata.json"), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
		return root
	}
	cache := func(root, db string) string {
		return filepath.Join(root, ".beads", "embeddeddolt", db, ".dolt", "git-remote-cache", "h", "repo.git")
	}
	for _, c := range []struct {
		name, gitDir, want string
	}{
		{"not a cache", filepath.Join(tmp, "zebrafish-2", ".git"), "not a Dolt git-remote cache"},
		{"not in a ledger", filepath.Join(tmp, "zebrafish-3", "db", ".dolt", "git-remote-cache", "h", "repo.git"), "not inside a .beads ledger"},
		{"another database", cache(ledger(`{"dolt_mode":"embedded","dolt_database":"zebrafish-4"}`), "zebrafish-5"), "the push comes from the Dolt database at"},
		{"another mode", cache(ledger(`{"dolt_mode":"zebrafish-6","dolt_database":"dn"}`), "dn"), "has dolt_mode"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for what, lp := range map[string]string{"denylisted": list, "no denylist": filepath.Join(tmp, "missing"), "empty denylist": empty} {
				got := runHelperAt(t, c.gitDir, lp)
				if !strings.Contains(got, c.want) || strings.Contains(got, "zebrafish") {
					t.Errorf("%s: want a refusal saying %q with no denylisted name:\n%s", what, c.want, got)
				}
				// Without a usable denylist the refusal says why it names nothing.
				if lp != list && !strings.Contains(got, "no usable denylist") {
					t.Errorf("%s: the refusal does not say the names were withheld for want of a denylist:\n%s", what, got)
				}
			}
			// A name the denylist does not match is still named.
			if got := runHelperAt(t, c.gitDir, clean); !strings.Contains(got, "zebrafish-") {
				t.Errorf("clean denylist: the refusal withheld a name it may print:\n%s", got)
			}
		})
	}
}

// TestRemoteHelperWithholdsTheRemoteURL checks that a refusal of the remote
// URL, made before the scan, prints no part of it the denylist matches.
func TestRemoteHelperWithholdsTheRemoteURL(t *testing.T) {
	tmp := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	list := write("denylist", "zebrafish-[0-9]+\n")
	clean := write("clean-denylist", "nomatch-[0-9]+\n")
	empty := write("empty-denylist", "\n")
	// An ssh URL with no path is refused with the whole URL quoted.
	const url = "ssh://zebrafish-7.example"
	for what, lp := range map[string]string{"denylisted": list, "no denylist": filepath.Join(tmp, "missing"), "empty denylist": empty} {
		got := runHelperFor(t, url, t.TempDir(), lp)
		if strings.Contains(got, "zebrafish") || !strings.Contains(got, "(withheld)") {
			t.Errorf("%s: the refusal printed or did not withhold the URL:\n%s", what, got)
		}
		if note := strings.Contains(got, "no usable denylist"); note != (lp != list) {
			t.Errorf("%s: the no-denylist note is %v:\n%s", what, note, got)
		}
	}
	if got := runHelperFor(t, url, t.TempDir(), clean); !strings.Contains(got, "zebrafish-7") {
		t.Errorf("clean denylist: the refusal withheld a URL it may print:\n%s", got)
	}
}

// With no usable denylist, a refusal that names nothing keeps its reason,
// and the note on why names were withheld names no denylist path.
func TestRemoteHelperNoDenylistKeepsFixedRefusals(t *testing.T) {
	t.Setenv("GIT_DIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("capabilities\nconnect git-upload-pack\n")
	_ = w.Close()
	var out, errb bytes.Buffer
	missing := filepath.Join(t.TempDir(), "zebrafish-1", "denylist")
	if err := remoteHelper([]string{"origin", "file:///nowhere.git"}, missing, r, &out, &errb, nil); code(err) != 2 {
		t.Fatalf("remoteHelper = %v: %s", err, errb.String())
	}
	if got := errb.String(); !strings.Contains(got, leak.ErrNotPush.Error()) {
		t.Errorf("a fetch with no denylist lost its reason:\n%s", got)
	}

	// A refusal that names something: the note says why, without the path.
	ledger := filepath.Join(t.TempDir(), "zebrafish-2")
	got := runHelperAt(t, filepath.Join(ledger, ".git"), missing)
	if strings.Contains(got, "zebrafish") || !strings.Contains(got, "no usable denylist, as there is no denylist at (withheld)") {
		t.Errorf("the no-denylist note printed the path or no reason:\n%s", got)
	}
}

func code(err error) int {
	if ec, ok := err.(exitCode); ok {
		return int(ec)
	}
	if err == nil {
		return 0
	}
	return -1
}

// TestStaleLink checks that a link's target is resolved as the kernel
// resolves it: a relative target against the link's own directory, not the
// working directory, with symlinked directories followed before "..".
func TestStaleLink(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()
	t.Chdir(cwd)
	linkDir := filepath.Join(root, "real", "bin")
	for _, dir := range []string{filepath.Join(linkDir, "sub"), filepath.Join(cwd, "sub"), filepath.Join(root, "locked")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// "other" exists only beside the link; "gone" exists only in the cwd.
	for _, f := range []string{
		filepath.Join(linkDir, "sub", "other"),
		filepath.Join(cwd, "sub", "gone"),
		filepath.Join(linkDir, "doneness"),
		filepath.Join(root, "real", "foreign"),
		filepath.Join(root, "locked", "other"),
	} {
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// "via" reaches real/bin through a symlinked directory, so "../foreign"
	// from a link in it names real/foreign, not via's sibling.
	via := filepath.Join(root, "via")
	if err := os.Symlink(linkDir, via); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, dir, target string
		want              bool
	}{
		{"relative target that exists beside the link", linkDir, filepath.Join("sub", "other"), false},
		{"relative target missing beside the link", linkDir, filepath.Join("sub", "gone"), true},
		{"absolute target that exists", linkDir, filepath.Join(linkDir, "sub", "other"), false},
		{"absolute target that is missing", linkDir, filepath.Join(linkDir, "missing"), true},
		{"existing doneness binary", linkDir, filepath.Join(linkDir, "doneness"), true},
		{"existing doneness binary, relative", linkDir, "doneness", true},
		{"dot-dot through a symlinked directory", via, filepath.Join("..", "foreign"), false},
	}
	if os.Geteuid() != 0 {
		// Root reads through any mode, so the unreadable case needs a user.
		cases = append(cases, struct {
			name, dir, target string
			want              bool
		}{"target behind an unsearchable directory", linkDir, filepath.Join(root, "locked", "other"), false})
		if err := os.Chmod(filepath.Join(root, "locked"), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "locked"), 0o755) })
	}
	for _, tc := range cases {
		link := filepath.Join(tc.dir, helperName)
		_ = os.Remove(link)
		if err := os.Symlink(tc.target, link); err != nil {
			t.Fatal(err)
		}
		if got := staleLink(link, tc.target); got != tc.want {
			t.Errorf("%s: staleLink(%q -> %q) = %v, want %v", tc.name, link, tc.target, got, tc.want)
		}
	}
}

// A relative link that resolves to this binary is already installed.
func TestLeakInstallRelativeLinkToSelf(t *testing.T) {
	bin := installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	if out, err := runInstall(t, bd, "--apply", "--bin", bin); err != nil {
		t.Fatalf("apply = %v:\n%s", err, out)
	}
	link := filepath.Join(bin, helperName)
	exe, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	// Relative to bin's real path: on macOS the temp dir sits under the
	// /var -> /private/var symlink, and ".." follows the real path.
	realBin, err := filepath.EvalSymlinks(bin)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(realBin, exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, link); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", bin); err != nil || !strings.Contains(out, "OK        "+link) {
		t.Errorf("check over a relative link to this binary = %v:\n%s", err, out)
	}
}

func TestLeakInstallReportsWhatIsMissing(t *testing.T) {
	bin := installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	if _, err := runInstall(t, bd, "--apply", "--bin", bin); err != nil {
		t.Fatal(err)
	}

	// The link's directory is not on PATH.
	git, _ := exec.LookPath("git")
	t.Setenv("PATH", filepath.Dir(git))
	if out, err := runInstall(t, bd, "--check", "--bin", bin); code(err) != 1 || !strings.Contains(out, "NOT FOUND") {
		t.Errorf("check off PATH = %v:\n%s", err, out)
	}

	// Another git-remote-doneness comes first on PATH.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, helperName), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", other+string(os.PathListSeparator)+bin+string(os.PathListSeparator)+filepath.Dir(git))
	if out, err := runInstall(t, bd, "--check", "--bin", bin); code(err) != 1 || !strings.Contains(out, "SHADOWED") {
		t.Errorf("check shadowed = %v:\n%s", err, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(git))

	// The link points at another binary: reported, not replaced.
	link := filepath.Join(bin, helperName)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, helperName), link); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--apply", "--bin", bin); code(err) != 1 || !strings.Contains(out, "CONFLICT") {
		t.Errorf("apply over another link = %v:\n%s", err, out)
	}
	if target, _ := os.Readlink(link); target != filepath.Join(other, helperName) {
		t.Errorf("apply replaced the other link with %s", target)
	}
	// A link to a doneness binary that is gone (an upgrade removed it) is
	// replaced, not reported as a conflict.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "old", "doneness"), link); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--apply", "--bin", bin); err != nil || !strings.Contains(out, "RELINKED") {
		t.Fatalf("apply over a dangling link = %v:\n%s", err, out)
	}

	// A '#' line that may be an unescaped literal is reported, by number.
	if err := os.WriteFile(os.Getenv(leak.PathEnv), []byte("zebrafish-[0-9]+\n#zchannel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", bin); err != nil ||
		!strings.Contains(out, "WARN      denylist") || !strings.Contains(out, "line 2 starts with '#'") || strings.Contains(out, "zchannel") {
		t.Errorf("check with a '#' literal = %v:\n%s", err, out)
	}
	// A list whose own path matches it is not named, on the OK line or in a
	// warning; the line number still prints.
	if err := os.WriteFile(os.Getenv(leak.PathEnv), []byte("/denylist$\n#zchannel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", bin); err != nil ||
		strings.Contains(out, os.Getenv(leak.PathEnv)) || !strings.Contains(out, "OK        denylist (path withheld) (1 patterns)") ||
		!strings.Contains(out, "WARN      denylist (path withheld) line 2 starts with '#'") {
		t.Errorf("check with a list matching its own path = %v:\n%s", err, out)
	}
	if err := os.WriteFile(os.Getenv(leak.PathEnv), []byte("#zchannel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", bin); code(err) != 1 ||
		!strings.Contains(out, "NO LIST") || !strings.Contains(out, "line 1 starts with '#'") {
		t.Errorf("check with only '#' lines = %v:\n%s", err, out)
	}

	// No denylist: every guarded push would be refused.
	if err := os.Remove(os.Getenv(leak.PathEnv)); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", bin); code(err) != 1 || !strings.Contains(out, "NO LIST") {
		t.Errorf("check without a denylist = %v:\n%s", err, out)
	}
}
