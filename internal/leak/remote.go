package leak

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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
// helper in GIT_DIR. It runs before the denylist is loaded, so an error that
// names a path is for the caller to show through Withhold.
func LedgerRoot(gitDir string) (string, error) {
	abs, err := filepath.Abs(gitDir)
	if err != nil {
		return "", err
	}
	i := strings.LastIndex(abs+string(filepath.Separator), remoteCacheDir)
	if i < 0 {
		return "", PushErr("%s is not a Dolt git-remote cache, so this is not a ledger push; "+
			"the doneness:: transport carries only those (push code with the remote's scp form, git@host:path)", abs)
	}
	for dir := abs[:i]; ; {
		if filepath.Base(dir) == ".beads" {
			return filepath.Dir(dir), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", PushErr("the Dolt database at %s is not inside a .beads ledger, so there is nothing doneness can scan", abs[:i])
		}
		dir = parent
	}
}

// bdRuntimeNames and bdRuntimeSuffixes name the files bd writes and removes
// beside the Dolt data while other bd processes run, none of which holds
// ledger content: the runtime entries of bd's own .beads/.gitignore (locks,
// sockets, pid, port and log files). Only outside the Dolt data do they
// count as volatile, so a Dolt file of the same shape is still copied.
var (
	bdRuntimeNames = map[string]bool{
		".exclusive-lock": true, "dolt-server.port": true, "dolt-server.activity": true,
	}
	bdRuntimeSuffixes = []string{".startlock", ".log"}
)

// skipInSnapshot reports whether the entry at rel (relative to .beads) stays
// out of the copy and the key: lock files anywhere (LOCK, *.lock; the
// pushing process holds them), *.pid and *.sock files, sql-server.info (it
// names a dolt sql-server running on the ledger, which the dolt CLI queries
// instead of the copy when another process has the copy locked), bd's
// runtime files above and *.gate.lock* files outside the Dolt data, other
// special files (pipes, devices), Dolt's git-remote-cache directories
// (large, and not ledger data) and its temptf directories, where Dolt writes
// a table file before it moves it into noms, which is all a scan of the
// database reads.
func skipInSnapshot(rel string, d fs.DirEntry) bool {
	name := d.Name()
	if d.IsDir() {
		return name == "git-remote-cache" || name == "temptf" && filepath.Base(filepath.Dir(rel)) == ".dolt"
	}
	if name == "LOCK" || strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".pid") ||
		strings.HasSuffix(name, ".sock") || name == "sql-server.info" {
		return true
	}
	if !inDoltData(rel) {
		if bdRuntimeNames[name] || strings.Contains(name, ".gate.lock") {
			return true
		}
		for _, s := range bdRuntimeSuffixes {
			if strings.HasSuffix(name, s) {
				return true
			}
		}
	}
	return d.Type()&fs.ModeType != 0 && d.Type()&fs.ModeSymlink == 0
}

// inDoltData reports whether rel (relative to .beads) is in a Dolt data
// directory: embeddeddolt/ or dolt/, or anything inside a .dolt directory.
// Names match in any case, as a case-insensitive file system opens them.
func inDoltData(rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	return strings.EqualFold(parts[0], "embeddeddolt") || strings.EqualFold(parts[0], "dolt") ||
		slices.ContainsFunc(parts, func(p string) bool { return strings.EqualFold(p, ".dolt") })
}

// vanished reports whether err says the entry at rel was removed after the
// walk listed it, by a bd process writing outside the Dolt lock (a temp
// file renamed into place, say), which counts as the entry being absent. A
// file gone from the Dolt data is still an error: it could hold ledger
// content the scan would then not see.
func vanished(rel string, err error) bool {
	return rel != "." && errors.Is(err, fs.ErrNotExist) && !inDoltData(rel)
}

// walkVisit, when set, is called with each entry's path relative to .beads
// just before walkLedger hands it to fn: a test seam for changing the
// ledger mid-walk. It is nil outside tests, and a test that sets it must
// not run in parallel.
var walkVisit func(rel string)

// walkLedger calls fn for every entry under root's .beads that is not
// skipped, with its path relative to .beads. A directory that vanished
// before it was read counts as absent where vanished says so. A symlink
// anywhere in it, .beads itself included, is an error: the copy would read
// through it to the live, locked ledger, and the key would not see the data
// behind it.
func walkLedger(root string, fn func(p, rel string, d fs.DirEntry) error) error {
	src := filepath.Join(root, ".beads")
	if info, err := os.Lstat(src); err != nil {
		return err
	} else if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink, which doneness does not follow; make it a directory", src)
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if walkErr != nil {
			if vanished(rel, walkErr) {
				return nil
			}
			return walkErr
		}
		if rel != "." && skipInSnapshot(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink, which doneness does not follow; make it a plain file or directory", p)
		}
		if walkVisit != nil {
			walkVisit(rel)
		}
		return fn(p, rel, d)
	})
}

// Snapshot copies root's .beads directory into a new directory under tmp
// and returns that directory, which holds the copy as its own .beads.
// What skipInSnapshot names is left out, and so is an entry that vanished
// during the copy outside the Dolt data; a symlink is an error.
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
		in, err := os.Open(p)
		if err != nil {
			if vanished(rel, err) {
				return nil
			}
			return err
		}
		return copyFile(in, target)
	})
	if err != nil {
		_ = os.RemoveAll(dst)
		// The ledger's path and the cause, which names a path in it, are
		// names for Withhold.
		return "", PushErr("copying the ledger at %s: %s", root, err.Error())
	}
	return dst, nil
}

// copyFile copies in, which it closes, to a new file dst.
func copyFile(in *os.File, dst string) error {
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
// skipInSnapshot names, and what vanished names absent. Dolt appends each
// change to its journal or rewrites its manifest, so any change to the
// ledger changes the key. extra, whatever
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
			if vanished(rel, err) {
				return nil
			}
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
var ErrNotPush = PushErr("the doneness:: transport only pushes; fetch from the remote's own URL")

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
				return PushErr("git closed the helper's input before asking to connect")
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
			return PushErr("git ended the helper session without connecting")
		default:
			return PushErr("unexpected helper command %q", line)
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
				return "", PushErr("helper command line too long")
			}
			b.WriteByte(c[0])
			continue
		}
		if err != nil {
			return "", err
		}
	}
}

// remote is a push destination as git's connect.c reads it: a local path,
// or an ssh host, port and path.
type remote struct {
	ssh              bool
	host, port, path string
}

// parseRemote splits rawURL the way git's parse_connect_url and
// get_host_and_port do, so the helper connects where git itself would: a
// scheme:// URL is percent-decoded whole (%XX, but not %00 or a malformed
// escape), nothing is cut at ? or #, the path starts at the first / after
// the host (after a bracketed [host]), and a path of /~… drops its /.
// Other transports, and the scp form host:path, are refused. The URL can be
// denylisted text, so a refusal names it for Withhold to replace.
func parseRemote(rawURL string) (remote, error) {
	scheme, rest, ok := strings.Cut(rawURL, "://")
	if !ok {
		if strings.HasPrefix(rawURL, "/") {
			return remote{path: rawURL}, nil
		}
		return remote{}, PushErr("the doneness:: transport carries ssh:// and file:// remotes, not %q; "+
			"use a git+ssh:// remote for the ledger", rawURL)
	}
	rest = urlDecode(rest)
	switch scheme {
	case "file":
		if !strings.HasPrefix(rest, "/") {
			return remote{}, PushErr("unusable file URL %q: it names a host", rawURL)
		}
		return remote{path: rest}, nil
	case "ssh", "git+ssh", "ssh+git":
	default:
		return remote{}, PushErr("the doneness:: transport carries ssh:// and file:// remotes, not %q; "+
			"use a git+ssh:// remote for the ledger", scheme)
	}
	from := 0
	if _, end, ok := bracketedHost(rest); ok {
		from = end
	}
	i := strings.IndexByte(rest[from:], '/')
	if i < 0 {
		return remote{}, PushErr("unusable ssh URL %q: no path", rawURL)
	}
	i += from
	r := remote{ssh: true, path: rest[i:]}
	if len(r.path) > 1 && r.path[1] == '~' {
		r.path = r.path[1:]
	}
	r.host, r.port = hostAndPort(rest[:i])
	if r.host == "" || strings.HasPrefix(r.host, "-") {
		return remote{}, PushErr("unusable ssh URL %q", rawURL)
	}
	return r, nil
}

// bracketedHost finds a [host] as git's host_end does: at the start of s, or
// just after the first "@[" anywhere in it. start is the index of [ and end
// that of the matching ].
func bracketedHost(s string) (start, end int, ok bool) {
	if i := strings.Index(s, "@["); i >= 0 {
		start = i + 1
	}
	if start >= len(s) || s[start] != '[' {
		return 0, 0, false
	}
	j := strings.IndexByte(s[start+1:], ']')
	if j < 0 {
		return 0, 0, false
	}
	return start, start + 1 + j, true
}

// hostAndPort splits [user@]host[:port] as git's get_host_and_port and
// get_port do: brackets are removed, and what follows a colon is the port
// only when it is a number below 65536.
func hostAndPort(s string) (host, port string) {
	host, rest := s, s
	start, end, bracketed := bracketedHost(s)
	if bracketed {
		host, rest = s[:start]+s[start+1:end], s[end+1:]
	}
	if c := strings.IndexByte(rest, ':'); c >= 0 {
		p := rest[c+1:]
		if validPort(p) {
			port = p
		}
		if !bracketed && (port != "" || p == "") {
			host = s[:c]
		}
	}
	if port == "" {
		if c := strings.IndexByte(host, ':'); c >= 0 && validPort(host[c+1:]) {
			host, port = host[:c], host[c+1:]
		}
	}
	return host, port
}

// validPort is git's test of a port: all of p a number, 0 to 65535.
func validPort(p string) bool {
	n, err := strconv.ParseInt(strings.TrimLeft(p, " \t\n\v\f\r"), 10, 64)
	return err == nil && n >= 0 && n < 65536
}

// urlDecode is git's url_decode for the part of a URL after its scheme:
// each %XX becomes its byte, except %00 and an escape that is not hex.
func urlDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil && v > 0 {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// CheckRemoteURL reports whether the helper can connect to rawURL.
func CheckRemoteURL(rawURL string) error {
	_, err := parseRemote(rawURL)
	return err
}

// SSHConfig is the git configuration git's ssh transport reads besides the
// environment: core.sshCommand and ssh.variant.
type SSHConfig struct {
	Command, Variant string
}

// Probe runs argv with no input or output and reports whether it exited 0.
// git runs `<ssh> -G [-p <port>] <host>` this way to tell whether an ssh
// program it does not know by name takes OpenSSH's options.
type Probe func(argv []string) bool

// The ssh variants git knows (connect.c's enum ssh_variant).
const (
	variantAuto = iota
	variantSimple
	variantSSH
	variantPlink
	variantPutty
	variantTortoisePlink
)

// ReceivePack is the command that connects to git-receive-pack at rawURL, as
// git's connect.c builds it: `git receive-pack <path>` for a local path or
// file:// URL; for ssh, the ssh program from GIT_SSH_COMMAND, else
// core.sshCommand (cfg.Command), both run as shell text, else GIT_SSH, else
// ssh. Its variant comes from GIT_SSH_VARIANT, else ssh.variant
// (cfg.Variant), else (or where either says auto) the program's name; a
// program git does not know by
// name is probed with -G, and one that fails it (or has no probe) is the
// simple variant, which takes no port. Other transports are refused, which
// fails the push. An empty GIT_SSH_COMMAND or GIT_SSH counts as unset.
func ReceivePack(rawURL string, cfg SSHConfig, probe Probe) ([]string, error) {
	r, err := parseRemote(rawURL)
	if err != nil {
		return nil, err
	}
	if !r.ssh {
		return []string{"git", "receive-pack", r.path}, nil
	}
	ssh, shell := os.Getenv("GIT_SSH_COMMAND"), true
	if ssh == "" {
		ssh = cfg.Command
	}
	if ssh == "" {
		ssh, shell = os.Getenv("GIT_SSH"), false
	}
	if ssh == "" {
		ssh = "ssh"
	}
	prog := []string{ssh}
	if shell {
		// As git does: the command is shell text, the arguments follow.
		prog = []string{"/bin/sh", "-c", ssh + ` "$@"`, ssh}
	}
	variant := sshVariant(ssh, shell, cfg.Variant)
	if variant == variantAuto {
		variant = variantSimple
		detect := append(append(append([]string{}, prog...), "-G"), portArgs(variantSSH, r.port)...)
		if probe != nil && probe(append(detect, r.host)) {
			variant = variantSSH
		}
	}
	if variant == variantSimple && r.port != "" {
		return nil, PushErr("the ssh program %q is the simple variant, which does not take a port, so %q cannot be reached; "+
			"set ssh.variant or GIT_SSH_VARIANT as git's documentation says", ssh, rawURL)
	}
	argv := prog
	if variant == variantTortoisePlink {
		argv = append(argv, "-batch")
	}
	argv = append(argv, portArgs(variant, r.port)...)
	return append(argv, r.host, "git-receive-pack "+sq(r.path)), nil
}

// portArgs is the port option for an ssh variant, as git's push_ssh_options
// gives it.
func portArgs(variant int, port string) []string {
	switch {
	case port == "":
		return nil
	case variant == variantSSH:
		return []string{"-p", port}
	default:
		return []string{"-P", port}
	}
}

// sshVariant is git's determine_ssh_variant: GIT_SSH_VARIANT, else
// ssh.variant, else (and also when either is auto) the program's base name
// (from the first word of a command line), else variantAuto.
func sshVariant(ssh string, cmdline bool, configured string) int {
	v, ok := os.LookupEnv("GIT_SSH_VARIANT")
	if !ok && configured != "" {
		v, ok = configured, true
	}
	if ok && v != "auto" {
		switch v {
		case "plink":
			return variantPlink
		case "putty":
			return variantPutty
		case "tortoiseplink":
			return variantTortoisePlink
		case "simple":
			return variantSimple
		default:
			return variantSSH
		}
	}
	name := ssh
	if cmdline {
		if name, ok = firstWord(ssh); !ok {
			return variantAuto
		}
	}
	switch base := strings.ToLower(filepath.Base(name)); base {
	case "ssh", "ssh.exe":
		return variantSSH
	case "plink", "plink.exe":
		return variantPlink
	case "tortoiseplink", "tortoiseplink.exe":
		return variantTortoisePlink
	}
	return variantAuto
}

// firstWord is the first argument git's split_cmdline gives for s (quotes
// and backslashes as it reads them, and only space, \t, \n and \r as
// space, as git's isspace has it), and false where it refuses s for an
// unclosed quote or a trailing backslash.
func firstWord(s string) (string, bool) {
	var b strings.Builder
	var quoted byte
	done := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quoted == 0 && strings.IndexByte(" \t\n\r", c) >= 0:
			done = true
		case quoted == 0 && (c == '\'' || c == '"'):
			quoted = c
		case c == quoted:
			quoted = 0
		default:
			if c == '\\' && quoted != '\'' {
				i++
				if i == len(s) {
					return "", false
				}
				c = s[i]
			}
			if !done {
				b.WriteByte(c)
			}
		}
	}
	return b.String(), quoted == 0
}

// sq quotes s for a POSIX shell as git's sq_quote_buf does, ' and ! included,
// for the path it sends over ssh.
func sq(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == '\'' || c == '!' {
			b.WriteString(`'\`)
			b.WriteByte(c)
			b.WriteByte('\'')
			continue
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('\'')
	return b.String()
}

// LocalRepoEnv lists the variables that point git at a repository; they are
// cleared before running anything for a helper, which git starts with
// GIT_DIR set to the pushing repository (as git clears them for its own
// local transport).
var LocalRepoEnv = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_PREFIX",
	"GIT_GRAFT_FILE", "GIT_NAMESPACE", "GIT_SHALLOW_FILE", "GIT_CONFIG",
	"GIT_IMPLICIT_WORK_TREE", "GIT_INTERNAL_SUPER_PREFIX", "GIT_QUARANTINE_PATH",
	"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_NO_REPLACE_OBJECTS",
	"GIT_REPLACE_REF_BASE",
}

// ReadSSHConfig reads core.sshCommand and ssh.variant from the git
// configuration in effect for gitDir; an unset one is "". An ssh.variant
// that is set but empty is "ssh", the variant git reads it as. A key written
// with no value at all (no =) is an error, as it is to git, which refuses
// to connect.
func ReadSSHConfig(gitDir string) (SSHConfig, error) {
	command, _, err := gitConfigValue(gitDir, "core.sshCommand")
	if err != nil {
		return SSHConfig{}, err
	}
	variant, set, err := gitConfigValue(gitDir, "ssh.variant")
	if err != nil {
		return SSHConfig{}, err
	}
	if set && variant == "" {
		variant = "ssh"
	}
	return SSHConfig{Command: command, Variant: variant}, nil
}

// gitConfigValue is the last value of key in the git configuration for
// gitDir, and whether it is set. `git config --null --get-regexp` writes
// each entry as the key, then a newline and the value only when there is
// one, then a NUL; plain --get prints an empty line for both an empty and a
// missing value, which git itself tells apart.
func gitConfigValue(gitDir, key string) (string, bool, error) {
	pattern := "^" + strings.ReplaceAll(key, ".", `\.`) + "$"
	out, err := exec.Command("git", "--git-dir", gitDir, "config", "--null", "--get-regexp", pattern).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading %s from the git config: %w", key, err)
	}
	entries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	_, value, ok := strings.Cut(entries[len(entries)-1], "\n")
	if !ok {
		return "", false, PushErr(key + " in the git config has no value, which git refuses")
	}
	return value, true, nil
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
