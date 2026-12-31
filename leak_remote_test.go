package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// remotesBd is a bd whose ledger has the Dolt remotes json lists and no
// backup destination.
func remotesBd(json string) func(context.Context, string, ...string) ([]byte, error) {
	return backupBd(json, `{"backup":{},"dolt":{"configured":false}}`, nil)
}

// backupBd is remotesBd with the answer to `bd backup status --json`.
func backupBd(remotes, status string, statusErr error) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "dolt remote list --json":
			return []byte(remotes), nil
		case "--sandbox --readonly backup status --json":
			return []byte(status), statusErr
		}
		return nil, fmt.Errorf("unexpected bd %q", args)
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
	noTempLinks(t, bin)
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

// TestLeakInstallBackupDestination checks that install reports a backup
// destination that is not a local directory, or that it cannot read, and
// exits 1, on a ledger whose guard is otherwise in place.
func TestLeakInstallBackupDestination(t *testing.T) {
	bin := installEnv(t)
	const remotes = `[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`
	if out, err := runInstall(t, remotesBd(remotes), "--apply", "--bin", bin); err != nil {
		t.Fatalf("apply = %v:\n%s", err, out)
	}
	dest := func(url string) string {
		return `{"backup":{},"dolt":{"configured":true,"backup_url":"` + url + `","backup_name":"default"}}`
	}
	for _, tc := range []struct {
		name, status string
		statusErr    error
		want         string // "" for a check that passes with no backup line
	}{
		{"none", `{"dolt":{"configured":false}}`, nil, ""},
		{"a local directory", dest("file:///mnt/usb/beads"), nil, ""},
		{"DoltHub", dest("https://doltremoteapi.dolthub.com/o/r"), nil, "UNGUARDED backup: https://doltremoteapi.dolthub.com/o/r is not"},
		{"cloud storage", dest("gs://bucket/beads"), nil, "UNGUARDED backup: gs://bucket/beads is not"},
		{"a file URL with a host", dest("file://nas/share/beads"), nil, "UNGUARDED backup: file://nas/share/beads is not"},
		{"a URL with a password", dest("https://user:zebrafish/1?2@h.example/o/r"), nil, "UNGUARDED backup: (URL withheld, as it may hold a credential) is not"},
		{"a URL with a query", dest("https://h.example/o/r?user=a@b.example&sig=EXAMPLE"), nil, "UNGUARDED backup: (URL withheld, as it may hold a credential) is not"},
		{"a denylisted name", dest("https://zebrafish-42.example/o/r"), nil, "UNGUARDED backup: (URL withheld) is not"},
		{"a destination with no URL", `{"dolt":{"configured":true}}`, nil, "UNREAD    backup:"},
		{"no Dolt answer", `{"backup":{}}`, nil, "UNREAD    backup:"},
		{"not JSON", `No backup`, nil, "UNREAD    backup:"},
		{"bd fails", "", errors.New("zebrafish-42 is locked"), "UNREAD    backup:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"--check", "--apply"} {
				out, err := runInstall(t, backupBd(remotes, tc.status, tc.statusErr), mode, "--bin", bin)
				if strings.Contains(out, "zebrafish") {
					t.Errorf("%s printed a denylisted name:\n%s", mode, out)
				}
				if tc.want == "" {
					if err != nil || strings.Contains(out, "backup") {
						t.Errorf("%s = %v, want a pass with no backup line:\n%s", mode, err, out)
					}
					continue
				}
				if code(err) != 1 || !strings.Contains(out, tc.want) {
					t.Errorf("%s = %v, want exit 1 and %q:\n%s", mode, err, tc.want, out)
				}
			}
		})
	}
}

// TestLeakInstallBackupWithoutRemote checks that a ledger with no Dolt
// remote still has its remote backup reported.
func TestLeakInstallBackupWithoutRemote(t *testing.T) {
	bin := installEnv(t)
	bd := backupBd(`[]`, `{"dolt":{"configured":true,"backup_url":"gs://bucket/beads"}}`, nil)
	out, err := runInstall(t, bd, "--check", "--bin", bin)
	if code(err) != 2 || !strings.Contains(out, "UNGUARDED backup: gs://bucket/beads is not") || !strings.Contains(out, "no Dolt remote") {
		t.Errorf("check = %v, want exit 2, the backup and the missing remote:\n%s", err, out)
	}
}

// TestLeakInstallHidesURLCredentials checks that a remote's URL that holds
// credentials is not printed.
func TestLeakInstallHidesURLCredentials(t *testing.T) {
	bin := installEnv(t)
	out, err := runInstall(t, remotesBd(`[{"name":"hub","url":"https://user:EXAMPLE@h.example/o/r"}]`), "--check", "--bin", bin)
	if code(err) != 1 || strings.Contains(out, "EXAMPLE") || !strings.Contains(out, "UNGUARDED hub: (URL withheld, as it may hold a credential) is not") {
		t.Errorf("check = %v, want exit 1 and the URL withheld:\n%s", err, out)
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

// symlinkedInstall lays out a package-manager install: the binary in a
// versioned directory off PATH, and a doneness symlink to it in a directory
// on PATH. It returns both paths.
func symlinkedInstall(t *testing.T) (onPath, versioned string) {
	t.Helper()
	root := t.TempDir()
	versioned = filepath.Join(root, "Cellar", "doneness", "1.0", "bin", "doneness")
	onPath = filepath.Join(root, "bin", "doneness")
	for _, dir := range []string{filepath.Dir(versioned), filepath.Dir(onPath)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(versioned, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(versioned, onPath); err != nil {
		t.Fatal(err)
	}
	git, _ := exec.LookPath("git")
	t.Setenv("PATH", filepath.Dir(onPath)+string(os.PathListSeparator)+filepath.Dir(git))
	return onPath, versioned
}

func withExecutable(t *testing.T, path string) {
	t.Helper()
	old := selfExecutable
	selfExecutable = func() (string, error) { return path, nil }
	t.Cleanup(func() { selfExecutable = old })
}

// A binary run through a symlink on PATH is linked by that path, in that
// directory, not by the versioned path the next upgrade deletes. On Linux
// os.Executable already gives the resolved path, so the doneness on PATH,
// when it is this binary, is preferred to it.
func TestLeakInstallSymlinkedBinary(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	for _, tc := range []struct{ name, run string }{
		{"run as the symlink", "onPath"},
		{"run as the resolved path", "versioned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onPath, versioned := symlinkedInstall(t)
			run := onPath
			if tc.run == "versioned" {
				run = versioned
			}
			withExecutable(t, run)
			out, err := runInstall(t, bd, "--apply")
			if err != nil {
				t.Fatalf("apply = %v:\n%s", err, out)
			}
			link := filepath.Join(filepath.Dir(onPath), helperName)
			if target, err := os.Readlink(link); err != nil || target != onPath {
				t.Errorf("link %s -> %q (%v), want %s:\n%s", link, target, err, onPath, out)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(versioned), helperName)); err == nil {
				t.Errorf("install linked the helper in the versioned directory:\n%s", out)
			}
			if out, err := runInstall(t, bd, "--check"); err != nil {
				t.Errorf("check = %v:\n%s", err, out)
			}
		})
	}
}

// A link an earlier install left on the versioned path resolves to this
// binary today, but the next upgrade deletes its target: it is reported and
// replaced, not taken as installed.
func TestLeakInstallRelinksVersionedTarget(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	onPath, versioned := symlinkedInstall(t)
	withExecutable(t, onPath)
	link := filepath.Join(filepath.Dir(onPath), helperName)
	if err := os.Symlink(versioned, link); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check"); code(err) != 1 || !strings.Contains(out, "TO LINK") {
		t.Errorf("check over a link to the versioned path = %v:\n%s", err, out)
	}
	if out, err := runInstall(t, bd, "--apply"); err != nil || !strings.Contains(out, "RELINKED") {
		t.Fatalf("apply over a link to the versioned path = %v:\n%s", err, out)
	}
	if target, _ := os.Readlink(link); target != onPath {
		t.Errorf("link -> %q, want %s", target, onPath)
	}
	noTempLinks(t, filepath.Dir(onPath))
}

// noTempLinks fails if a temporary link install renames into place is left
// in dir.
func noTempLinks(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("install left %s in %s", e.Name(), dir)
		}
	}
}

// A link whose own directory is reached through a symlink resolves ".." as
// the kernel does: from the real directory, not the spelling.
func TestLeakInstallRelativeTargetThroughSymlinkedBin(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	onPath, versioned := symlinkedInstall(t)
	withExecutable(t, onPath)
	// alias, beside the PATH bin, is a symlink to the versioned bin. From a
	// link in alias, "../bin/doneness" spells the PATH symlink, but the kernel
	// takes ".." from the versioned directory and reaches the versioned file.
	alias := filepath.Join(filepath.Dir(filepath.Dir(onPath)), "alias")
	if err := os.Symlink(filepath.Dir(versioned), alias); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(alias, helperName)
	if err := os.Symlink(filepath.Join("..", "bin", "doneness"), link); err != nil {
		t.Fatal(err)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", alias); code(err) != 1 || !strings.Contains(out, "TO LINK   "+link) {
		t.Errorf("check over a link the kernel resolves to the versioned binary = %v, want exit 1 and TO LINK:\n%s", err, out)
	}
}

// passesThrough follows links as the kernel does, and takes a link for the
// helper link only by its own directory entry.
func TestPassesThrough(t *testing.T) {
	root := t.TempDir()
	realBin := filepath.Join(root, "opt", "bin")
	if err := os.MkdirAll(realBin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Through via, "../bin" names opt/bin, not a sibling of via.
	via := filepath.Join(root, "via")
	binary := filepath.Join(root, "binary")
	link := filepath.Join(via, helperName)
	path := filepath.Join(via, "doneness")
	if err := os.WriteFile(binary, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][2]string{
		{realBin, via},
		{binary, link},
		{filepath.Join("..", "bin", helperName), path},
	} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	if !passesThrough(path, link) {
		t.Error("missed the helper link behind a symlinked directory")
	}
	if passesThrough(binary, link) {
		t.Error("took the binary itself for a path through the link")
	}

	t.Run("other letter case", func(t *testing.T) {
		upper := strings.ToUpper(helperName)
		if _, err := os.Lstat(filepath.Join(via, upper)); err != nil {
			t.Skip("case-sensitive filesystem")
		}
		other := filepath.Join(via, "other")
		if err := os.Symlink(upper, other); err != nil {
			t.Fatal(err)
		}
		if !passesThrough(other, link) {
			t.Error("missed the helper link spelled in another letter case")
		}
	})

	t.Run("hard link to the helper link", func(t *testing.T) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(link, path); err != nil {
			t.Skipf("no hard link: %v", err)
		}
		if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Skip("this system's hard links follow the symlink")
		}
		if passesThrough(path, link) {
			t.Error("took another name of the link's inode for the link")
		}
	})
}

// A helper link to a directory named doneness is not an old doneness binary:
// replacing it could loop through a PATH doneness that lies inside it.
func TestLeakInstallHelperLinkToDirectory(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	onPath, versioned := symlinkedInstall(t)
	withExecutable(t, versioned)
	dir := filepath.Join(t.TempDir(), "doneness")
	link := filepath.Join(filepath.Dir(onPath), helperName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(onPath); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][2]string{
		{versioned, filepath.Join(dir, "doneness")},
		{dir, link},
		{filepath.Join(helperName, "doneness"), onPath},
	} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runInstall(t, bd, "--apply")
	if code(err) != 1 || !strings.Contains(out, "CONFLICT  "+link) {
		t.Errorf("apply = %v, want exit 1 and CONFLICT:\n%s", err, out)
	}
	if !linksTo(onPath, versioned) {
		t.Errorf("the PATH doneness no longer resolves to the binary:\n%s", out)
	}
}

// A PATH doneness that reaches the binary through the helper link is never
// the link's target: the two would point at each other. The path the binary
// ran by is linked instead, or, where that loops too, install refuses.
func TestLeakInstallPathDonenessThroughHelperLink(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	for _, tc := range []struct {
		name, target string
		asPath       bool
	}{
		{"run as the binary", helperName, false},
		{"run as the binary, dot-dot target", filepath.Join("..", "bin", helperName), false},
		{"run as the PATH symlink", helperName, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onPath, versioned := symlinkedInstall(t)
			link := filepath.Join(filepath.Dir(onPath), helperName)
			if err := os.Remove(onPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, onPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(versioned, link); err != nil {
				t.Fatal(err)
			}
			run := versioned
			if tc.asPath {
				run = onPath
			}
			withExecutable(t, run)

			out, err := runInstall(t, bd, "--apply")
			if !linksTo(link, versioned) {
				t.Fatalf("after apply = %v, the link no longer resolves to the binary:\n%s", err, out)
			}
			check, checkErr := runInstall(t, bd, "--check")
			if tc.asPath {
				if code(err) != 1 || !strings.Contains(out, "CONFLICT  "+onPath+" reaches doneness through "+link) {
					t.Errorf("apply = %v, want exit 1 and the reason:\n%s", err, out)
				}
				if code(checkErr) != 1 || !strings.Contains(check, "CONFLICT  "+onPath) {
					t.Errorf("check = %v, want exit 1 and the reason:\n%s", checkErr, check)
				}
				return
			}
			if err != nil {
				t.Errorf("apply = %v:\n%s", err, out)
			}
			if checkErr != nil || !strings.Contains(check, "OK        "+link) {
				t.Errorf("check = %v, want OK:\n%s", checkErr, check)
			}
		})
	}
}

// A link that names the PATH symlink by another spelling, a relative path or
// a symlinked directory, already names it: it is current, not relinked.
func TestLeakInstallOtherSpellingOfPathSymlink(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	onPath, _ := symlinkedInstall(t)
	withExecutable(t, onPath)
	link := filepath.Join(filepath.Dir(onPath), helperName)
	via := filepath.Join(t.TempDir(), "via")
	if err := os.Symlink(filepath.Dir(onPath), via); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"doneness", filepath.Join("..", "bin", "doneness"), filepath.Join(via, "doneness")} {
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if out, err := runInstall(t, bd, "--apply"); err != nil || strings.Contains(out, "RELINKED") || !strings.Contains(out, "OK        "+link) {
			t.Errorf("apply over a link -> %s = %v:\n%s", target, err, out)
		}
	}
}

// A doneness on PATH that is another binary is not linked: the link names
// this binary, in its own directory.
func TestLeakInstallForeignDonenessOnPath(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	onPath, versioned := symlinkedInstall(t)
	if err := os.Remove(onPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(onPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withExecutable(t, versioned)
	out, _ := runInstall(t, bd, "--apply")
	link := filepath.Join(filepath.Dir(versioned), helperName)
	if target, err := os.Readlink(link); err != nil || target != versioned {
		t.Errorf("link %s -> %q (%v), want %s:\n%s", link, target, err, versioned, out)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(onPath), helperName)); err == nil {
		t.Errorf("linked beside a foreign doneness:\n%s", out)
	}
}

// A --bin the shell did not tilde-expand is refused, not made into a
// directory named ~ under the working directory.
func TestLeakInstallRefusesUnexpandedTilde(t *testing.T) {
	installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	out, err := runInstall(t, bd, "--apply", "--bin", "~/bin")
	if code(err) != 2 || !strings.Contains(out, "doneness leak install: --bin ~/bin starts with ~, which the shell did not expand; give the directory in full") {
		t.Errorf("apply with an unexpanded ~ = %v:\n%s", err, out)
	}
	if _, err := os.Lstat("~"); err == nil {
		t.Error("install made a directory named ~")
	}
	// A directory whose own name starts with ~ is not a tilde to expand.
	if out, err := runInstall(t, bd, "--check", "--bin", "~build"); code(err) == 2 {
		t.Errorf("check with --bin ~build = %v:\n%s", err, out)
	}
}

// A relative --bin is made absolute: the link is made in it, not relative to
// some other directory, and the PATH check does not read it as shadowed. Nor
// does a PATH entry that reaches --bin through a symlink.
func TestLeakInstallRelativeBin(t *testing.T) {
	bin := installEnv(t)
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	out, err := runInstall(t, bd, "--apply", "--bin", "bin")
	if err != nil || strings.Contains(out, "SHADOWED") {
		t.Fatalf("apply with a relative --bin = %v:\n%s", err, out)
	}
	if !strings.Contains(out, "LINKED    "+bin+string(filepath.Separator)+helperName) {
		t.Errorf("the link is not reported by its absolute path:\n%s", out)
	}
	if out, err := runInstall(t, bd, "--check", "--bin", "bin"); err != nil {
		t.Errorf("check with a relative --bin = %v:\n%s", err, out)
	}

	via := filepath.Join(t.TempDir(), "via")
	if err := os.Symlink(bin, via); err != nil {
		t.Fatal(err)
	}
	git, _ := exec.LookPath("git")
	t.Setenv("PATH", via+string(os.PathListSeparator)+filepath.Dir(git))
	if out, err := runInstall(t, bd, "--check", "--bin", bin); err != nil || strings.Contains(out, "SHADOWED") {
		t.Errorf("check with PATH reaching --bin through a symlink = %v:\n%s", err, out)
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

// TestLeakInstallWithholdsDenylistedNames checks that install prints no
// remote name, URL or path the denylist matches, on any of its lines, with
// --check (a likely CI step) and with --apply.
func TestLeakInstallWithholdsDenylistedNames(t *testing.T) {
	installEnv(t)
	bin := filepath.Join(t.TempDir(), "zebrafish-9", "bin")
	git, _ := exec.LookPath("git")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(git))
	bd := remotesBd(`[{"name":"zebrafish-1","url":"git+ssh://git@zebrafish-42.example/o/r.git"},` +
		`{"name":"hub","url":"https://zebrafish-43.example/o/r"},` +
		`{"name":"bare","url":"git+ssh://zebrafish-44.example"}]`)
	leaked := func(step, out string) {
		t.Helper()
		if strings.Contains(out, "zebrafish") {
			t.Errorf("%s printed a denylisted name:\n%s", step, out)
		}
	}

	out, err := runInstall(t, bd, "--check", "--bin", bin)
	if code(err) != 1 || !strings.Contains(out, "TO ADD") || !strings.Contains(out, "TO LINK   (path withheld)") ||
		!strings.Contains(out, "UNGUARDED hub") || !strings.Contains(out, "UNGUARDED bare") {
		t.Fatalf("check = %v:\n%s", err, out)
	}
	leaked("check", out)

	out, err = runInstall(t, bd, "--apply", "--bin", bin)
	if !strings.Contains(out, "ADDED") || !strings.Contains(out, "LINKED") {
		t.Fatalf("apply = %v:\n%s", err, out)
	}
	leaked("apply", out)

	out, _ = runInstall(t, bd, "--check", "--bin", bin)
	if !strings.Contains(out, "OK        (name withheld): pushes to (URL withheld)") {
		t.Errorf("check after apply does not say what it withheld:\n%s", out)
	}
	leaked("check after apply", out)

	// Another helper first on PATH, and a link to another binary.
	other := filepath.Join(t.TempDir(), "zebrafish-5")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, helperName), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", other+string(os.PathListSeparator)+bin+string(os.PathListSeparator)+filepath.Dir(git))
	link := filepath.Join(bin, helperName)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, helperName), link); err != nil {
		t.Fatal(err)
	}
	out, err = runInstall(t, bd, "--check", "--bin", bin)
	if !strings.Contains(out, "SHADOWED") || !strings.Contains(out, "CONFLICT") || !strings.Contains(out, "(path withheld)") {
		t.Errorf("check shadowed = %v:\n%s", err, out)
	}
	leaked("check shadowed", out)

	// A remote the global config already rewrites elsewhere.
	if err := exec.Command("git", "config", "--global", "url.zebrafish-7::ssh://h/r.git.pushInsteadOf", "ssh://h/r.git").Run(); err != nil {
		t.Fatal(err)
	}
	out, _ = runInstall(t, remotesBd(`[{"name":"o","url":"git+ssh://h/r.git"}]`), "--check", "--bin", bin)
	if !strings.Contains(out, "CONFLICT  o:") {
		t.Errorf("check with a conflicting rule:\n%s", out)
	}
	leaked("check with a conflicting rule", out)

	// No remotes: the failure names the working directory.
	t.Chdir(filepath.Dir(bin))
	out, _ = runInstall(t, remotesBd(`[]`), "--check", "--bin", bin)
	if !strings.Contains(out, "no Dolt remote") {
		t.Errorf("no remotes:\n%s", out)
	}
	leaked("no remotes", out)

	// A list that exists but does not load cannot be checked against, so
	// every name, URL and path is withheld.
	if err := os.WriteFile(os.Getenv(leak.PathEnv), []byte("zebrafish-[0-9]+\n(unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ = runInstall(t, bd, "--check", "--bin", bin)
	if !strings.Contains(out, "NO LIST") || !strings.Contains(out, "CONFLICT  (path withheld) points at (path withheld), not (path withheld)") ||
		!strings.Contains(out, "UNGUARDED (name withheld): (URL withheld)") {
		t.Errorf("check with a list that does not load:\n%s", out)
	}
	leaked("check with a list that does not load", out)
	// An early failure says why its names are withheld, and withholds the
	// list's own path too.
	t.Chdir(filepath.Dir(bin))
	out, err = runInstall(t, remotesBd(`[]`), "--check", "--bin", bin)
	if code(err) != 2 || !strings.Contains(out, "(path withheld) has no Dolt remote") || !strings.Contains(out, "names withheld, as the denylist did not load") ||
		strings.Contains(out, os.Getenv(leak.PathEnv)) {
		t.Errorf("a failure with a list that does not load = %v:\n%s", err, out)
	}
	leaked("a failure with a list that does not load", out)

	// With no patterns there is nothing to withhold against.
	if err := os.WriteFile(os.Getenv(leak.PathEnv), []byte("#only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := runInstall(t, bd, "--check", "--bin", bin); !strings.Contains(out, "zebrafish-42.example") {
		t.Errorf("a list with no patterns withheld a name:\n%s", out)
	}
}

// TestLeakInstallWithholdsSpanningLine checks that a pattern matching only
// across a name and the text beside it withholds the whole line, keeping its
// status, on stdout and in a failure on stderr.
func TestLeakInstallWithholdsSpanningLine(t *testing.T) {
	bin := installEnv(t)
	if err := os.WriteFile(os.Getenv(leak.PathEnv), []byte("origin: pushes\ninstall: the ledger\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bd := remotesBd(`[{"name":"origin","url":"git+ssh://git@example.com/o/r.git"}]`)
	if _, err := runInstall(t, bd, "--apply", "--bin", bin); err != nil {
		t.Fatal(err)
	}
	out, err := runInstall(t, bd, "--check", "--bin", bin)
	if err != nil || !strings.Contains(out, "OK        (line withheld: it matches the denylist)") || strings.Contains(out, "origin: pushes") {
		t.Errorf("check with a pattern spanning a name = %v:\n%s", err, out)
	}
	out, err = runInstall(t, remotesBd(`[]`), "--check", "--bin", bin)
	if code(err) != 2 || !strings.Contains(out, "doneness leak install: the error is withheld") || strings.Contains(out, "install: the ledger") {
		t.Errorf("a failure matching the list = %v:\n%s", err, out)
	}
}
