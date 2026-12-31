package leak

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLedgerRoot(t *testing.T) {
	cache := "/w/repo/.beads/embeddeddolt/dn/.dolt/git-remote-cache/abc/repo.git"
	for _, tc := range []struct {
		gitDir, want, err string
	}{
		{cache, "/w/repo", ""},
		{cache + "/", "/w/repo", ""},
		{"/w/repo/.beads/dolt/dn/.dolt/git-remote-cache/abc/repo.git", "/w/repo", ""}, // server mode
		{"/w/repo/.git", "", "not a Dolt git-remote cache"},
		{"/srv/db/.dolt/git-remote-cache/abc/repo.git", "", "not inside a .beads ledger"},
	} {
		got, err := LedgerRoot(tc.gitDir)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("LedgerRoot(%q) = %q, %v; want error %q", tc.gitDir, got, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("LedgerRoot(%q) = %q, %v; want %q", tc.gitDir, got, err, tc.want)
		}
	}
}

func TestHelperSession(t *testing.T) {
	in := strings.NewReader("capabilities\noption verbosity 1\nconnect git-receive-pack\nPACKDATA")
	var out bytes.Buffer
	if err := HelperSession(in, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "connect\n\nunsupported\n"; got != want {
		t.Errorf("replies = %q, want %q", got, want)
	}
	// Nothing past the connect line was consumed: it belongs to receive-pack.
	if rest, _ := io.ReadAll(in); string(rest) != "PACKDATA" {
		t.Errorf("left %q on stdin, want %q", rest, "PACKDATA")
	}

	for _, tc := range []struct{ in, err string }{
		{"capabilities\nconnect git-upload-pack\n", ErrNotPush.Error()},
		{"capabilities\n", "before asking to connect"},
		{"capabilities\n\n", "without connecting"},
		{"list\n", "unexpected helper command"},
		{strings.Repeat("x", maxHelperLine+2) + "\n", "too long"},
	} {
		err := HelperSession(strings.NewReader(tc.in), io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("HelperSession(%.20q) = %v, want %q", tc.in, err, tc.err)
		}
	}
	if err := HelperSession(strings.NewReader("connect git-upload-pack\n"), io.Discard); !errors.Is(err, ErrNotPush) {
		t.Errorf("a fetch = %v, want ErrNotPush", err)
	}
}

// unsetSSHEnv clears the variables git's ssh transport reads, for the test.
func unsetSSHEnv(t *testing.T) {
	for _, k := range []string{"GIT_SSH_COMMAND", "GIT_SSH", "GIT_SSH_VARIANT"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReceivePack(t *testing.T) {
	unsetSSHEnv(t)
	sh := func(c string, rest ...string) []string {
		return append([]string{"/bin/sh", "-c", c + ` "$@"`, c}, rest...)
	}
	for _, tc := range []struct {
		url   string
		cfg   SSHConfig
		env   map[string]string
		probe bool // the -G probe's result, for a program git does not know
		want  []string
		err   string
	}{
		{url: "file:///srv/r.git", want: []string{"git", "receive-pack", "/srv/r.git"}},
		{url: "file:///srv/r%2Bx.git?a#b", want: []string{"git", "receive-pack", "/srv/r+x.git?a#b"}},
		{url: "/srv/r%2B.git", want: []string{"git", "receive-pack", "/srv/r%2B.git"}},
		{url: "file://host/r.git", err: "names a host"},
		{url: "ssh://git@github.com/o/r.git", want: []string{"ssh", "git@github.com", "git-receive-pack '/o/r.git'"}},
		{url: "ssh://h:2222/it's!.git", want: []string{"ssh", "-p", "2222", "h", `git-receive-pack '/it'\''s'\!'.git'`}},
		// The path as git's connect.c takes it: decoded whole, ? and # kept,
		// %00 and a malformed escape left alone, /~ dropping its /.
		{url: "ssh://h/repo%2Bx.git", want: []string{"ssh", "h", "git-receive-pack '/repo+x.git'"}},
		{url: "ssh://h/r#1.git", want: []string{"ssh", "h", "git-receive-pack '/r#1.git'"}},
		{url: "ssh://h/r.git?x=1", want: []string{"ssh", "h", "git-receive-pack '/r.git?x=1'"}},
		{url: "ssh://h/a%zz%00%2", want: []string{"ssh", "h", "git-receive-pack '/a%zz%00%2'"}},
		{url: "ssh://h/~me/r.git", want: []string{"ssh", "h", "git-receive-pack '~me/r.git'"}},
		{url: "git+ssh://u%41@h/r.git", want: []string{"ssh", "uA@h", "git-receive-pack '/r.git'"}},
		{url: "ssh://u@[::1]:22/r.git", want: []string{"ssh", "-p", "22", "u@::1", "git-receive-pack '/r.git'"}},
		{url: "ssh://[h/x]/r.git", want: []string{"ssh", "h/x", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:/r.git", want: []string{"ssh", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:x/r.git", want: []string{"ssh", "h:x", "git-receive-pack '/r.git'"}},
		{url: "ssh://h", err: "no path"},
		{url: "ssh://-oProxyCommand=x/r.git", err: "unusable ssh URL"},
		{url: "ssh://-oProxyCommand=x@h/r.git", err: "unusable ssh URL"},
		{url: "ssh://[-oProxyCommand=x]/r.git", err: "unusable ssh URL"},
		{url: "ssh:///r.git", err: "unusable ssh URL"},
		{url: "https://github.com/o/r.git", err: `not "https"`},
		{url: "git@h:r.git", err: "not"},

		// The program, in git's order: GIT_SSH_COMMAND, core.sshCommand,
		// GIT_SSH, ssh.
		{url: "ssh://h/r.git", cfg: SSHConfig{Command: "ssh -i k"}, want: sh("ssh -i k", "h", "git-receive-pack '/r.git'")},
		{url: "ssh://h/r.git", cfg: SSHConfig{Command: "ssh -i k"}, env: map[string]string{"GIT_SSH_COMMAND": "ssh -v"}, want: sh("ssh -v", "h", "git-receive-pack '/r.git'")},
		{url: "ssh://h/r.git", cfg: SSHConfig{Command: "ssh -i k"}, env: map[string]string{"GIT_SSH": "/opt/ssh"}, want: sh("ssh -i k", "h", "git-receive-pack '/r.git'")},
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH": "/opt/ssh"}, want: []string{"/opt/ssh", "-p", "22", "h", "git-receive-pack '/r.git'"}},
		// An empty GIT_SSH_COMMAND or GIT_SSH counts as unset.
		{url: "ssh://h/r.git", cfg: SSHConfig{Command: "ssh -i k"}, env: map[string]string{"GIT_SSH_COMMAND": ""}, want: sh("ssh -i k", "h", "git-receive-pack '/r.git'")},
		{url: "ssh://h/r.git", env: map[string]string{"GIT_SSH": ""}, want: []string{"ssh", "h", "git-receive-pack '/r.git'"}},

		// The variant: by name, then probed.
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH": "/opt/PLINK.EXE"}, want: []string{"/opt/PLINK.EXE", "-P", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH": "/opt/tortoiseplink"}, want: []string{"/opt/tortoiseplink", "-batch", "-P", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", cfg: SSHConfig{Command: `"/opt/my dir/plink" -v`}, want: sh(`"/opt/my dir/plink" -v`, "-P", "22", "h", "git-receive-pack '/r.git'")},
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH": "/opt/myssh"}, probe: true, want: []string{"/opt/myssh", "-p", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH": "/opt/myssh"}, err: "simple variant"},
		{url: "ssh://h/r.git", env: map[string]string{"GIT_SSH": "/opt/myssh"}, want: []string{"/opt/myssh", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", cfg: SSHConfig{Command: `"unclosed`}, err: "simple variant"},
		// Set by GIT_SSH_VARIANT, else ssh.variant.
		{url: "ssh://h:22/r.git", cfg: SSHConfig{Variant: "putty"}, env: map[string]string{"GIT_SSH": "/opt/myssh"}, want: []string{"/opt/myssh", "-P", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", cfg: SSHConfig{Variant: "putty"}, env: map[string]string{"GIT_SSH_VARIANT": "ssh"}, want: []string{"ssh", "-p", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH_VARIANT": "simple"}, err: "simple variant"},
		// An empty GIT_SSH_VARIANT is the ssh variant, as any value git does
		// not know is.
		{url: "ssh://h:22/r.git", cfg: SSHConfig{Variant: "putty"}, env: map[string]string{"GIT_SSH": "/opt/myssh", "GIT_SSH_VARIANT": ""}, want: []string{"/opt/myssh", "-p", "22", "h", "git-receive-pack '/r.git'"}},
		// auto still goes on to the name, and probes only an unknown one.
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH_VARIANT": "auto"}, want: []string{"ssh", "-p", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", cfg: SSHConfig{Variant: "auto"}, env: map[string]string{"GIT_SSH": "/opt/plink"}, want: []string{"/opt/plink", "-P", "22", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h:22/r.git", env: map[string]string{"GIT_SSH": "/opt/myssh", "GIT_SSH_VARIANT": "auto"}, probe: true, want: []string{"/opt/myssh", "-p", "22", "h", "git-receive-pack '/r.git'"}},
	} {
		for k, v := range tc.env {
			t.Setenv(k, v)
		}
		var probed []string
		probe := func(argv []string) bool { probed = argv; return tc.probe }
		got, err := ReceivePack(tc.url, tc.cfg, probe)
		unsetSSHEnv(t)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("ReceivePack(%q) = %q, %v; want error %q", tc.url, got, err, tc.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ReceivePack(%q, %+v, %v) = %q, %v; want %q", tc.url, tc.cfg, tc.env, got, err, tc.want)
		}
		if tc.probe && len(probed) == 0 {
			t.Errorf("ReceivePack(%q, %v) did not probe the ssh program", tc.url, tc.env)
		}
	}
}

func TestReceivePackProbe(t *testing.T) {
	unsetSSHEnv(t)
	var probed []string
	_, _ = ReceivePack("ssh://h:22/r.git", SSHConfig{Command: "myssh -x"}, func(argv []string) bool { probed = argv; return true })
	if want := []string{"/bin/sh", "-c", `myssh -x "$@"`, "myssh -x", "-G", "-p", "22", "h"}; !reflect.DeepEqual(probed, want) {
		t.Errorf("probe ran %q, want %q", probed, want)
	}
	probed = nil
	_, _ = ReceivePack("ssh://h:22/r.git", SSHConfig{}, func(argv []string) bool { probed = argv; return true })
	if probed != nil {
		t.Errorf("probed %q for ssh, which git knows by name", probed)
	}
	_, _ = ReceivePack("ssh://h:22/r.git", SSHConfig{Variant: "auto"}, func(argv []string) bool { probed = argv; return true })
	if probed != nil {
		t.Errorf("probed %q for ssh with ssh.variant=auto; git still knows it by name", probed)
	}
	if _, err := ReceivePack("ssh://h:22/r.git", SSHConfig{Command: "myssh"}, nil); err == nil {
		t.Error("with no probe, an unknown program with a port was accepted")
	}
}

func TestReadSSHConfig(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(git, append([]string{"--git-dir", gitDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if out, err := exec.Command(git, "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if got, err := ReadSSHConfig(gitDir); err != nil || got != (SSHConfig{}) {
		t.Errorf("unset = %+v, %v; want zero", got, err)
	}
	run("config", "core.sshCommand", "ssh -i k")
	run("config", "ssh.variant", "plink")
	if got, err := ReadSSHConfig(gitDir); err != nil || got != (SSHConfig{Command: "ssh -i k", Variant: "plink"}) {
		t.Errorf("set = %+v, %v", got, err)
	}
	// git reads an empty ssh.variant as the ssh variant.
	run("config", "ssh.variant", "")
	if got, err := ReadSSHConfig(gitDir); err != nil || got.Variant != "ssh" {
		t.Errorf("empty ssh.variant = %q, %v; want ssh", got.Variant, err)
	}
	// A key with no value at all (no =) is an error to git, which then
	// refuses to connect; so does the helper.
	for _, key := range []string{"ssh.variant", "core.sshCommand"} {
		section, name, _ := strings.Cut(key, ".")
		f, err := os.OpenFile(filepath.Join(gitDir, "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("[" + section + "]\n\t" + name + "\n")
		_ = f.Close()
		if got, err := ReadSSHConfig(gitDir); err == nil || !strings.Contains(err.Error(), "no value") {
			t.Errorf("a valueless %s = %+v, %v; want an error", key, got, err)
		}
		run("config", "--unset-all", key)
	}
}

// TestLocalRepoEnv checks LocalRepoEnv against the list git itself clears
// before it runs a transport.
func TestLocalRepoEnv(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Skipf("git rev-parse --local-env-vars: %v", err)
	}
	have := map[string]bool{}
	for _, k := range LocalRepoEnv {
		have[k] = true
	}
	for _, k := range strings.Fields(string(out)) {
		if !have[k] {
			t.Errorf("LocalRepoEnv lacks %s, which git clears", k)
		}
	}
}

func TestFirstWord(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"ssh -i k", "ssh", true},
		{`"/a b/plink" -v`, "/a b/plink", true},
		{`'/a\b' x`, `/a\b`, true},
		{`/a\ b/ssh x`, "/a b/ssh", true},
		{" ssh", "", true},
		{"a\vb x", "a\vb", true}, // git's isspace is space, \t, \n and \r only
		{`ssh "x`, "", false},
		{`ssh x\`, "", false},
	} {
		got, ok := firstWord(tc.in)
		if ok != tc.ok || ok && got != tc.want {
			t.Errorf("firstWord(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParsePushRules(t *testing.T) {
	out := "url.doneness::ssh://h/r.git.pushinsteadof ssh://h/r.git\n" +
		"url.git@h:.insteadof https://h/\n" +
		"url.other::file:///x.pushInsteadOf file:///x\n"
	got := ParsePushRules(out)
	want := map[string]string{"ssh://h/r.git": "doneness::ssh://h/r.git", "file:///x": "other::file:///x"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePushRules = %v, want %v", got, want)
	}
}

func TestGitRemoteURL(t *testing.T) {
	if u, ok := GitRemoteURL("git+ssh://git@h/o/r.git"); !ok || u != "ssh://git@h/o/r.git" {
		t.Errorf("git+ssh = %q, %v", u, ok)
	}
	if _, ok := GitRemoteURL("https://doltremoteapi.dolthub.com/o/r"); ok {
		t.Error("a DoltHub remote counted as a git remote")
	}
}

// fakeLedger lays out a .beads directory as bd's embedded Dolt does.
func fakeLedger(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		".beads/config.yaml":                                    "x",
		".beads/embeddeddolt.gate.lock":                         "",
		".beads/embeddeddolt/dn/.dolt/noms/manifest":            "m1",
		".beads/embeddeddolt/dn/.dolt/noms/LOCK":                "",
		".beads/embeddeddolt/dn/.dolt/git-remote-cache/a/HEAD":  "ref",
		".beads/embeddeddolt/dn/.dolt/noms/vvvvvvvvvvvvvvvvvvv": "journal",
	}
	for p, c := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestSnapshot(t *testing.T) {
	root := fakeLedger(t)
	snap, err := Snapshot(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = filepath.WalkDir(snap, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(snap, p)
			got = append(got, rel)
		}
		return nil
	})
	want := []string{
		".beads/config.yaml",
		".beads/embeddeddolt/dn/.dolt/noms/manifest",
		".beads/embeddeddolt/dn/.dolt/noms/vvvvvvvvvvvvvvvvvvv",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot holds %q, want %q (no locks, no git-remote cache)", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(snap, ".beads/embeddeddolt/dn/.dolt/noms/vvvvvvvvvvvvvvvvvvv")); string(b) != "journal" {
		t.Errorf("journal copied as %q", b)
	}
}

func TestSnapshotRefusesSymlinks(t *testing.T) {
	root := fakeLedger(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(root, ".beads/embeddeddolt/elsewhere")); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(root, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("Snapshot = %v, want a symlink refusal", err)
	}
	if _, err := LedgerKey(root); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("LedgerKey = %v, want a symlink refusal", err)
	}

	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(fakeLedger(t), ".beads"), filepath.Join(linked, ".beads")); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(linked, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("Snapshot of a symlinked .beads = %v, want a refusal", err)
	}
}

func TestLedgerKey(t *testing.T) {
	root := fakeLedger(t)
	k1, err := LedgerKey(root, []byte("deny"))
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := LedgerKey(root, []byte("deny")); k != k1 {
		t.Error("the key is not stable")
	}
	if k, _ := LedgerKey(root, []byte("deny2")); k == k1 {
		t.Error("a new denylist kept the key")
	}
	// Locks and the git-remote cache change during a push without the
	// ledger changing.
	if err := os.WriteFile(filepath.Join(root, ".beads/embeddeddolt/dn/.dolt/noms/LOCK"), []byte("held"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k, _ := LedgerKey(root, []byte("deny")); k != k1 {
		t.Error("taking the lock changed the key")
	}
	journal := filepath.Join(root, ".beads/embeddeddolt/dn/.dolt/noms/vvvvvvvvvvvvvvvvvvv")
	if err := os.WriteFile(journal, []byte("journal+1"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(journal, future, future)
	if k, _ := LedgerKey(root, []byte("deny")); k == k1 {
		t.Error("a ledger write kept the key")
	}
}

func writeLedgerFiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, p := range files {
		full := filepath.Join(root, ".beads", p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// bd and Dolt write these while other bd processes run; none holds ledger
// content, so they stay out of the copy and the key.
func TestSnapshotSkipsVolatileFiles(t *testing.T) {
	root := fakeLedger(t)
	k1, err := LedgerKey(root)
	if err != nil {
		t.Fatal(err)
	}
	writeLedgerFiles(t, root,
		"bd.sock.startlock", ".exclusive-lock", "daemon.log", "daemon.pid",
		"dolt-server.log", "dolt-server.port", "dolt-server.activity",
		"dolt.gate.lock.1", "embeddeddolt/dn/.dolt/temptf/tf1",
		// A dolt sql-server on the ledger: with this file in the copy, the
		// dolt CLI could query that server instead of the copy. It sits
		// under the directory the server was started in.
		"embeddeddolt/dn/.dolt/sql-server.info", "embeddeddolt/.dolt/sql-server.info",
	)
	k, err := LedgerKey(root)
	if err != nil {
		t.Fatal(err)
	}
	if k != k1 {
		t.Errorf("LedgerKey = %s, want %s; volatile files changed the key", k, k1)
	}
	// The same shapes inside the Dolt data, and a temptf outside .dolt, are
	// not bd's runtime files, so they are copied and keyed.
	writeLedgerFiles(t, root, "embeddeddolt/dn/.dolt/noms/x.log", "temptf/t")
	if k, err := LedgerKey(root); err != nil || k == k1 {
		t.Errorf("LedgerKey = %s, %v; files that are not volatile left the key", k, err)
	}
	snap, err := Snapshot(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = filepath.WalkDir(snap, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(snap, p)
			got = append(got, rel)
		}
		return nil
	})
	want := []string{
		".beads/config.yaml",
		".beads/embeddeddolt/dn/.dolt/noms/manifest",
		".beads/embeddeddolt/dn/.dolt/noms/vvvvvvvvvvvvvvvvvvv",
		".beads/embeddeddolt/dn/.dolt/noms/x.log",
		".beads/temptf/t",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot holds %q, want %q", got, want)
	}
}

func TestInDoltData(t *testing.T) {
	for rel, want := range map[string]bool{
		"embeddeddolt/dn/x":      true,
		"EmbeddedDolt/dn/x":      true,
		"dolt/dn/x":              true,
		"other/db/.DOLT/noms/m":  true,
		"config.yaml":            false,
		"export-state/s.json":    false,
		"embeddeddolt.gate.lock": false,
	} {
		if got := inDoltData(filepath.FromSlash(rel)); got != want {
			t.Errorf("inDoltData(%q) = %v, want %v", rel, got, want)
		}
	}
}

// removeDuringWalk makes walkLedger remove victim (relative to .beads) when
// it reaches the entry at trigger, after the directory listing named both.
func removeDuringWalk(t *testing.T, root, trigger, victim string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".beads", victim)); err != nil {
		t.Fatalf("the victim must exist before the walk: %v", err)
	}
	prev := walkVisit
	fired := false
	t.Cleanup(func() {
		walkVisit = prev
		if !fired {
			t.Errorf("the walk never reached %s, so %s was not removed mid-walk", trigger, victim)
		}
	})
	walkVisit = func(rel string) {
		if rel == filepath.FromSlash(trigger) {
			fired = true
			if err := os.RemoveAll(filepath.Join(root, ".beads", victim)); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestSnapshotFileVanishesMidWalk(t *testing.T) {
	for _, victim := range []string{"issues.jsonl.tmp", "export-state"} {
		t.Run(victim, func(t *testing.T) {
			root := fakeLedger(t)
			writeLedgerFiles(t, root, "issues.jsonl.tmp", "export-state/s.json")
			removeDuringWalk(t, root, "config.yaml", victim)
			snap, err := Snapshot(root, t.TempDir())
			if err != nil {
				t.Fatalf("Snapshot = %v; a vanished non-Dolt entry counts as absent", err)
			}
			if _, err := os.Stat(filepath.Join(snap, ".beads", "embeddeddolt/dn/.dolt/noms/manifest")); err != nil {
				t.Errorf("the rest of the ledger was not copied: %v", err)
			}
			for _, gone := range []string{"issues.jsonl.tmp", "export-state/s.json"} {
				_, err := os.Stat(filepath.Join(snap, ".beads", gone))
				if copied := err == nil; copied == strings.HasPrefix(gone, victim) {
					t.Errorf("%s copied = %v after %s vanished", gone, copied, victim)
				}
			}
			writeLedgerFiles(t, root, "issues.jsonl.tmp", "export-state/s.json")
			if _, err := LedgerKey(root); err != nil {
				t.Errorf("LedgerKey = %v; a vanished non-Dolt entry counts as absent", err)
			}
		})
	}
}

// A file under the Dolt data directory that vanishes could hold ledger
// content the scan never sees, so the push is still refused.
func TestSnapshotDoltFileVanishesMidWalk(t *testing.T) {
	for _, c := range []struct{ trigger, victim string }{
		{"embeddeddolt/dn/.dolt/noms/manifest", "embeddeddolt/dn/.dolt/noms/vvvvvvvvvvvvvvvvvvv"},
		// bd's server-mode data directory, outside any .dolt directory.
		{"dolt/aa.json", "dolt/zz.json"},
	} {
		t.Run(c.victim, func(t *testing.T) {
			root := fakeLedger(t)
			writeLedgerFiles(t, root, c.trigger, c.victim)
			removeDuringWalk(t, root, c.trigger, c.victim)
			if _, err := Snapshot(root, t.TempDir()); err == nil {
				t.Error("Snapshot succeeded with a Dolt file gone mid-walk")
			}
			writeLedgerFiles(t, root, c.victim)
			if _, err := LedgerKey(root); err == nil {
				t.Error("LedgerKey succeeded with a Dolt file gone mid-walk")
			}
		})
	}
}
