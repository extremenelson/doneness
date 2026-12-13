package leak

import (
	"bytes"
	"errors"
	"io"
	"os"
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

func TestReceivePack(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	for _, tc := range []struct {
		url, sshCommand string
		env             map[string]string
		want            []string
		err             string
	}{
		{url: "file:///srv/r.git", want: []string{"git", "receive-pack", "/srv/r.git"}},
		{url: "/srv/r.git", want: []string{"git", "receive-pack", "/srv/r.git"}},
		{url: "ssh://git@github.com/o/r.git", want: []string{"ssh", "git@github.com", "git-receive-pack '/o/r.git'"}},
		{url: "ssh://h:2222/it's.git", want: []string{"ssh", "-p", "2222", "h", `git-receive-pack '/it'\''s.git'`}},
		{url: "ssh://h/r.git", sshCommand: "ssh -i k", want: []string{"/bin/sh", "-c", `ssh -i k "$@"`, "ssh -i k", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h/r.git", sshCommand: "ignored", env: map[string]string{"GIT_SSH_COMMAND": "myssh"}, want: []string{"/bin/sh", "-c", `myssh "$@"`, "myssh", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://h/r.git", env: map[string]string{"GIT_SSH": "/opt/ssh"}, want: []string{"/opt/ssh", "h", "git-receive-pack '/r.git'"}},
		{url: "ssh://-oProxyCommand=x/r.git", err: "unusable ssh URL"},
		{url: "ssh://-oProxyCommand=x@h/r.git", err: "unusable ssh URL"},
		{url: "https://github.com/o/r.git", err: `not "https"`},
	} {
		for k, v := range tc.env {
			t.Setenv(k, v)
		}
		got, err := ReceivePack(tc.url, tc.sshCommand)
		for k := range tc.env {
			t.Setenv(k, "")
		}
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("ReceivePack(%q) = %q, %v; want error %q", tc.url, got, err, tc.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ReceivePack(%q, %q) = %q, %v; want %q", tc.url, tc.sshCommand, got, err, tc.want)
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
