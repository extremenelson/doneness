package leak

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// The ledger guard at publish time.
//
// bd keeps its ledger in an embedded Dolt database and publishes it to a git
// remote (git+ssh://…) by running `git push` from a cache repository inside
// the ledger: <ledger>/.beads/embeddeddolt/<db>/.dolt/git-remote-cache/<hash>/repo.git.
// bd dolt push, bd sync, bd's auto-push, bops and the dolt CLI all end in
// that push, and it skips git's client-side hooks. So the guard sits in git's
// transport: a url.<doneness::URL>.pushInsteadOf rule in the global git config
// sends every push to the ledger's URL through git-remote-doneness, a remote
// helper, which scans the ledger and only then connects git to the real
// remote's git-receive-pack. A missing helper makes the push fail: the guard
// fails closed.
//
// The scan reads a copy of the ledger, because the process that pushes holds
// the Dolt database locked for the whole push.

// HelperScheme is the transport name: git runs git-remote-<HelperScheme> for
// a URL of the form <HelperScheme>::<url>.
const HelperScheme = "doneness"

// HelperURL is url routed through the helper.
func HelperURL(u string) string { return HelperScheme + "::" + u }

var remoteCacheDir = string(filepath.Separator) + filepath.Join(".dolt", "git-remote-cache") + string(filepath.Separator)

// LedgerRoot returns the directory holding the .beads ledger that owns the
// Dolt git-remote cache repository gitDir, as git gives it to a remote
// helper in GIT_DIR.
func LedgerRoot(gitDir string) (string, error) {
	abs, err := filepath.Abs(gitDir)
	if err != nil {
		return "", err
	}
	i := strings.LastIndex(abs+string(filepath.Separator), remoteCacheDir)
	if i < 0 {
		return "", fmt.Errorf("%s is not a Dolt git-remote cache, so this is not a ledger push; "+
			"the doneness:: transport carries only those (push code with the remote's scp form, git@host:path)", abs)
	}
	for dir := abs[:i]; ; {
		if filepath.Base(dir) == ".beads" {
			return filepath.Dir(dir), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("the Dolt database at %s is not inside a .beads ledger, so there is nothing doneness can scan", abs[:i])
		}
		dir = parent
	}
}

// skipInSnapshot reports whether an entry under .beads stays out of the
// copy and the key: lock files (LOCK, *.lock; the pushing process holds
// them), *.pid and *.sock files, other special files (pipes, devices), and
// Dolt's git-remote-cache directories (large, and not ledger data).
func skipInSnapshot(d fs.DirEntry) bool {
	name := d.Name()
	if d.IsDir() {
		return name == "git-remote-cache"
	}
	return name == "LOCK" || strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".pid") ||
		strings.HasSuffix(name, ".sock") || d.Type()&fs.ModeType != 0 && d.Type()&fs.ModeSymlink == 0
}

// walkLedger calls fn for every entry under root's .beads that is not
// skipped, with its path relative to .beads. A symlink anywhere in it,
// .beads itself included, is an error: the copy would read through it to
// the live, locked ledger, and the key would not see the data behind it.
func walkLedger(root string, fn func(p, rel string, d fs.DirEntry) error) error {
	src := filepath.Join(root, ".beads")
	if info, err := os.Lstat(src); err != nil {
		return err
	} else if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink, which doneness does not follow; make it a directory", src)
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel != "." && skipInSnapshot(d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink, which doneness does not follow; make it a plain file or directory", p)
		}
		return fn(p, rel, d)
	})
}

// Snapshot copies root's .beads directory into a new directory under tmp
// and returns that directory, which holds the copy as its own .beads.
// What skipInSnapshot names is left out; a symlink is an error.
func Snapshot(root, tmp string) (string, error) {
	dst, err := os.MkdirTemp(tmp, "doneness-ledger-")
	if err != nil {
		return "", err
	}
	err = walkLedger(root, func(p, rel string, d fs.DirEntry) error {
		target := filepath.Join(dst, ".beads", rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		return copyFile(p, target)
	})
	if err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("copying the ledger at %s: %w", root, err)
	}
	return dst, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// LedgerKey fingerprints the ledger at root as Dolt stores it: the path,
// size and modification time of every file in .beads except what
// skipInSnapshot names. Dolt appends each change to its journal or rewrites its
// manifest, so any change to the ledger changes the key. extra, whatever
// else the cached result depends on (the denylist, the scanner's version,
// and for the push guard whether tags and wisp commits were checked), is
// mixed in.
func LedgerKey(root string, extra ...[]byte) (string, error) {
	h := sha256.New()
	var lines []string
	err := walkLedger(root, func(_, rel string, d fs.DirEntry) error {
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%q %d %d", rel, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(lines)
	_, _ = fmt.Fprintf(h, "%s\n%s\n", root, strings.Join(lines, "\n"))
	for _, e := range extra {
		_, _ = fmt.Fprintf(h, "%d:", len(e))
		_, _ = h.Write(e)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ErrNotPush is a helper session for anything but a push.
var ErrNotPush = errors.New("the doneness:: transport only pushes; fetch from the remote's own URL")

// HelperSession speaks git's remote-helper protocol on in and out (see
// gitremote-helpers(7)) up to the point where the helper must connect git to
// git-receive-pack: it answers `capabilities` with `connect`, declines
// options, and returns when git asks to connect. The caller scans, answers
// with Connected, and hands its stdin and stdout to the transport.
//
// in is read one byte at a time, so nothing past the connect line is taken
// from it: from there on the bytes belong to git-receive-pack.
func HelperSession(in io.Reader, out io.Writer) error {
	for {
		line, err := readLine(in)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return errors.New("git closed the helper's input before asking to connect")
			}
			return err
		}
		switch {
		case line == "capabilities":
			if _, err := io.WriteString(out, "connect\n\n"); err != nil {
				return err
			}
		case strings.HasPrefix(line, "option "):
			if _, err := io.WriteString(out, "unsupported\n"); err != nil {
				return err
			}
		case line == "connect git-receive-pack":
			return nil
		case strings.HasPrefix(line, "connect "):
			return ErrNotPush
		case line == "":
			return errors.New("git ended the helper session without connecting")
		default:
			return fmt.Errorf("unexpected helper command %q", line)
		}
	}
}

// Connected tells git the connection is up; after it, out carries
// git-receive-pack's output.
func Connected(out io.Writer) error {
	_, err := io.WriteString(out, "\n")
	return err
}

// maxHelperLine is the longest command line HelperSession accepts from git.
const maxHelperLine = 4096

func readLine(in io.Reader) (string, error) {
	var b strings.Builder
	var c [1]byte
	for {
		n, err := in.Read(c[:])
		if n == 1 {
			if c[0] == '\n' {
				return b.String(), nil
			}
			if b.Len() > maxHelperLine {
				return "", errors.New("helper command line too long")
			}
			b.WriteByte(c[0])
			continue
		}
		if err != nil {
			return "", err
		}
	}
}

// ReceivePack is the command that connects to git-receive-pack at rawURL:
// `git receive-pack <path>` for a local path or file:// URL, and the ssh
// command git itself would run for ssh:// (GIT_SSH_COMMAND, else GIT_SSH,
// else sshCommand, from core.sshCommand, else ssh). Other transports are
// refused, which fails the push.
func ReceivePack(rawURL, sshCommand string) ([]string, error) {
	if strings.HasPrefix(rawURL, "/") {
		return []string{"git", "receive-pack", rawURL}, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("reading the remote URL: %w", err)
	}
	switch u.Scheme {
	case "file":
		return []string{"git", "receive-pack", u.Path}, nil
	case "ssh":
		host := u.Hostname()
		if host == "" || strings.HasPrefix(host, "-") || u.Path == "" {
			return nil, fmt.Errorf("unusable ssh URL %q", rawURL)
		}
		if u.User != nil {
			if strings.HasPrefix(u.User.Username(), "-") {
				return nil, fmt.Errorf("unusable ssh URL %q", rawURL)
			}
			host = u.User.Username() + "@" + host
		}
		var args []string
		if p := u.Port(); p != "" {
			args = append(args, "-p", p)
		}
		args = append(args, host, "git-receive-pack "+sq(u.Path))
		if c := os.Getenv("GIT_SSH_COMMAND"); c != "" {
			sshCommand = c
		} else if p := os.Getenv("GIT_SSH"); p != "" {
			return append([]string{p}, args...), nil
		}
		if sshCommand != "" {
			// As git does: the command is shell text, the arguments follow.
			return append([]string{"/bin/sh", "-c", sshCommand + ` "$@"`, sshCommand}, args...), nil
		}
		return append([]string{"ssh"}, args...), nil
	default:
		return nil, fmt.Errorf("the doneness:: transport carries ssh:// and file:// remotes, not %q; "+
			"use a git+ssh:// remote for the ledger", u.Scheme)
	}
}

// sq quotes s for a POSIX shell, as git quotes the path it sends over ssh.
func sq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// LocalRepoEnv lists the variables that point git at a repository; they are
// cleared before running anything for a helper, which git starts with
// GIT_DIR set to the pushing repository (as git clears them for its own
// local transport).
var LocalRepoEnv = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_PREFIX",
	"GIT_GRAFT_FILE", "GIT_NAMESPACE", "GIT_SHALLOW_FILE", "GIT_CONFIG",
	"GIT_IMPLICIT_WORK_TREE", "GIT_INTERNAL_SUPER_PREFIX", "GIT_QUARANTINE_PATH",
}

// SSHCommand reads core.sshCommand from the git configuration in effect for
// gitDir, or "" when it is unset.
func SSHCommand(gitDir string) string {
	cmd := exec.Command("git", "--git-dir", gitDir, "config", "--get", "core.sshCommand")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ParsePushRules reads `git config --get-regexp` output for
// url.*.pushinsteadof and returns, for each original URL, the URL git
// pushes to instead.
func ParsePushRules(out string) map[string]string {
	rules := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		const pre, suf = "url.", ".pushinsteadof"
		if !strings.HasPrefix(key, pre) || !strings.HasSuffix(strings.ToLower(key), suf) {
			continue
		}
		rules[val] = key[len(pre) : len(key)-len(suf)]
	}
	return rules
}

// GitRemoteURL is the URL Dolt's git-remote cache pushes to for a Dolt
// remote URL (git+ssh://… becomes ssh://…), and false for a remote that is
// not a git remote (DoltHub, cloud storage), which no git setting can guard.
func GitRemoteURL(doltURL string) (string, bool) {
	if rest, ok := strings.CutPrefix(doltURL, "git+"); ok {
		return rest, true
	}
	return "", false
}
