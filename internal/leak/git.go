package leak

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// binarySniff is how many leading bytes decide that a file is binary (it
// holds a NUL), as git does.
const binarySniff = 8000

// readFile reads a work-tree file; tests replace it.
var readFile = readRegular

// errNotRegular is a path that became a symlink, directory or other special
// file after Files read its type: skipped, as one found that way is.
var errNotRegular = errors.New("not a regular file")

// readRegular reads p only if it is still a regular file when opened: it
// does not follow a symlink, and a FIFO swapped in cannot block the read.
func readRegular(p string) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, errNotRegular
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	return io.ReadAll(f)
}

// gone reports whether err says a work-tree path is no longer there: deleted,
// or under a directory replaced by a file.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// Files scans every file git tracks under root, as it is in the working
// tree: its path and its text. Deleted files, symlinks and binary files'
// contents are skipped. A path that matches is withheld from every finding
// and named by its entry number in git ls-files. A path that sparse checkout
// or skip-worktree leaves out of the working tree is skipped as deleted;
// Commits and PrePushScan read its committed text.
func Files(ctx context.Context, root string, d *Denylist) ([]Finding, error) {
	out, err := git(ctx, root, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for i, rel := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if rel == "" {
			continue
		}
		label := rel
		if p, ok := d.match(rel); ok {
			label = fmt.Sprintf("(path withheld: git ls-files entry %d)", i+1)
			findings = append(findings, Finding{Where: label, Pattern: p})
		}
		p := filepath.Join(root, rel)
		info, err := os.Lstat(p)
		if gone(err) {
			continue // deleted from the work tree, or its directory replaced by a file
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", label, err)
		}
		if !info.Mode().IsRegular() {
			continue // a symlink or a submodule
		}
		body, err := readFile(p)
		if gone(err) || errors.Is(err, errNotRegular) {
			continue // deleted or replaced since the Lstat
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", label, err)
		}
		if isBinary(body) {
			continue
		}
		findings = append(findings, d.Scan(label, string(body))...)
	}
	return findings, nil
}

func isBinary(b []byte) bool {
	if len(b) > binarySniff {
		b = b[:binarySniff]
	}
	return bytes.IndexByte(b, 0) >= 0
}

// Commits scans what the commits selected by revs would publish: each
// commit object as git stores it (every header, mergetag and other extra
// headers included, and the whole message, past any NUL), and the paths and
// lines it adds. revs is passed to git rev-list, e.g. {"origin/main..HEAD"}.
// Removed lines, and the path of a file the commit deletes, are not scanned,
// so a commit that deletes a leak passes. A merge is read against its first
// parent, so its diff carries what the second parent brought in. Every file
// is read as text, whatever git or .gitattributes would say, and without
// textconv. Object names and timestamps in the headers, and the base64 lines
// of a signature there, are not scanned (see scrubHeaders and
// stripSignatures). A commit with an encoding header is scanned again as git
// log re-encodes it to UTF-8.
func Commits(ctx context.Context, root string, revs []string, d *Denylist) ([]Finding, error) {
	out, err := git(ctx, root, append([]string{"rev-list"}, revs...)...)
	if err != nil {
		return nil, err
	}
	return scanCommits(ctx, root, strings.Fields(string(out)), d)
}

func scanCommits(ctx context.Context, root string, shas []string, d *Denylist) ([]Finding, error) {
	var findings []Finding
	for _, sha := range shas {
		short := sha[:min(12, len(sha))]
		raw, err := git(ctx, root, "cat-file", "commit", sha)
		if err != nil {
			return nil, err
		}
		// Headers end at the first empty line; a header's own blank
		// continuation line is a single space, so it does not end them.
		// Only the headers hold a commit's signatures (gpgsig, mergetag).
		headers, msg, _ := strings.Cut(string(raw), "\n\n")
		findings = append(findings, d.Scan(short+" (commit headers)", stripSignatures(scrubHeaders(headers)))...)
		findings = append(findings, d.Scan(short+" (commit message)", msg)...)
		if strings.HasPrefix(headers, "encoding ") || strings.Contains(headers, "\nencoding ") {
			// The raw bytes are in another encoding; git log re-encodes the
			// people and message to UTF-8, which the denylist is written in.
			enc, err := git(ctx, root, "log", "-1", "--encoding=UTF-8", "--no-show-signature",
				"--format=%an <%ae>%n%cn <%ce>%n%B", sha)
			if err != nil {
				return nil, err
			}
			findings = append(findings, d.Scan(short+" (people and message, re-encoded)", string(enc))...)
		}

		// The flags pin every diff setting scanAdded reads, so no user or
		// repository config (diff.noprefix, diff.submodule, diff.relative,
		// diff.ignoreSubmodules or a .gitmodules ignore, diff.interHunkContext,
		// log.showSignature) changes the paths, headers or lines it sees.
		diff, err := git(ctx, root, "-c", "core.quotePath=false", "-c", "log.showRoot=true", "show", "--format=", "--no-color",
			"--no-ext-diff", "--no-textconv", "--text", "--no-renames", "--diff-merges=first-parent", "-U0",
			"--inter-hunk-context=0", "--src-prefix=a/", "--dst-prefix=b/", "--submodule=short",
			"--ignore-submodules=none", "--no-relative", "--no-show-signature", sha)
		if err != nil {
			return nil, err
		}
		fs, err := scanAdded(short, diff, d)
		if err != nil {
			return nil, fmt.Errorf("reading commit %s: %w", short, err)
		}
		findings = append(findings, fs...)
	}
	return findings, nil
}

var hunkRE = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// scanAdded scans the paths and added lines of a unified diff, numbering
// each line by its line in the new file. "diff --git" starts a file and
// "@@" a hunk; inside a hunk every "+" line is text, even one that reads
// like a "+++" header. A path that matches is withheld and named by its
// place in the diff; a deleted file's path is not reported, since the
// commit no longer holds it.
func scanAdded(short string, diff []byte, d *Denylist) ([]Finding, error) {
	var findings []Finding
	var pathHit *Finding // the current file's path finding, kept until its header shows it is not a deletion
	flush := func() {
		if pathHit != nil {
			findings = append(findings, *pathHit)
			pathHit = nil
		}
	}
	label, next, nfile, inHunk := "", 0, 0, false
	sc := bufio.NewScanner(bytes.NewReader(diff))
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			nfile++
			inHunk = false
			label = diffPath(strings.TrimPrefix(line, "diff --git "))
			if p, ok := d.match(label); ok {
				label = fmt.Sprintf("(path withheld: file %d of the commit)", nfile)
				pathHit = &Finding{Where: short + " " + label, Pattern: p}
			}
		case !inHunk && strings.HasPrefix(line, "deleted file mode "):
			pathHit = nil
		case strings.HasPrefix(line, "@@"):
			flush()
			inHunk = true
			if m := hunkRE.FindStringSubmatch(line); m != nil {
				next, _ = strconv.Atoi(m[1])
			}
		case inHunk && strings.HasPrefix(line, "+"):
			if p, ok := d.match(line[1:]); ok {
				findings = append(findings, Finding{Where: short + " " + label, Line: next, Pattern: p})
			}
			next++
		}
	}
	flush()
	return findings, sc.Err()
}

// diffPath reads the path from the rest of a "diff --git a/<p> b/<p>" line.
// Without renames both halves name the same path; anything else (a quoted
// path) is returned whole, which still holds the name for matching.
func diffPath(rest string) string {
	if n := len(rest); n >= 5 && n%2 == 1 {
		a, b := rest[:n/2], rest[n/2+1:]
		if strings.HasPrefix(a, "a/") && strings.HasPrefix(b, "b/") && a[2:] == b[2:] {
			return b[2:]
		}
	}
	return rest
}

// zeroSHA is how git's pre-push hook spells "no object".
var zeroSHA = regexp.MustCompile(`^0+$`)

// PrePushRevs turns the lines git's pre-push hook reads on stdin
// ("<local ref> <local sha> <remote ref> <remote sha>") into the revisions
// `git rev-list --ignore-missing --stdin` reads for every commit the push
// would publish: commits reachable from a pushed sha and not from a sha the
// remote already holds, at a pushed ref or at a sha in held (what
// RemoteHeads read from the remote itself). Local remote-tracking refs are
// not trusted, since a remote's URL can change; a remote sha this clone
// lacks (a force push over unfetched work) is ignored, not an error. A
// deleted ref publishes nothing, and a push of only deletions returns nil.
func PrePushRevs(stdin []byte, held []string) ([]string, error) {
	var tips []string
	have := append([]string(nil), held...)
	for _, line := range strings.Split(string(stdin), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 4 {
			return nil, fmt.Errorf("unexpected pre-push line %q", line)
		}
		local, remoteSHA := f[1], f[3]
		if !hexSHA.MatchString(local) || !hexSHA.MatchString(remoteSHA) {
			return nil, fmt.Errorf("unexpected pre-push line %q", line)
		}
		if zeroSHA.MatchString(local) {
			continue // deleting a remote ref
		}
		tips = append(tips, local)
		if !zeroSHA.MatchString(remoteSHA) {
			have = append(have, remoteSHA)
		}
	}
	if len(tips) == 0 {
		return nil, nil
	}
	// "^<sha>", not a "--not" line: git before 2.42 rejects any option on
	// rev-list's stdin.
	for _, h := range have {
		tips = append(tips, "^"+h)
	}
	return tips, nil
}

// lsRemoteTimeout bounds the listing, so a host that stalls or a credential
// prompt falls back to the full scan instead of hanging the push.
const lsRemoteTimeout = 30 * time.Second

// RemoteHeads lists the shas the push URL url (as git passes the pre-push
// hook) holds at a branch or tag, read with git ls-remote: what is already
// published there. Other refs (pull requests, review changes) can be ones
// only an authenticated user sees, so they are not counted. A doneness:: URL
// is listed at the URL it wraps. It refuses a URL that ls-remote's own
// insteadOf rules would send to another server than the push goes to, since
// that server's refs say nothing about what is public at the push URL. It
// turns off git's terminal prompt and runs OpenSSH in batch mode; a
// credential helper or askpass program the user set up can still ask. Its
// errors never name the URL, which can hold credentials.
func RemoteHeads(ctx context.Context, root, url string) ([]string, error) {
	url = strings.TrimPrefix(url, HelperScheme+"::")
	if url == "" || strings.HasPrefix(url, "-") {
		return nil, errors.New("no URL to list, or one that reads as an option")
	}
	ctx, cancel := context.WithTimeout(ctx, lsRemoteTimeout)
	defer cancel()
	got, err := git(ctx, root, "ls-remote", "--get-url", url)
	if err != nil {
		return nil, lsRemoteErr(ctx, "git ls-remote --get-url", err)
	}
	if strings.TrimSpace(string(got)) != url {
		return nil, errors.New("git's insteadOf rules would list another server than the push goes to")
	}
	// The hook runs in its own process group, where a prompt on the terminal
	// would stop it until the timeout.
	env := []string{"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never"}
	if c := batchSSH(ctx, root); c != "" {
		env = append(env, "GIT_SSH_COMMAND="+c)
	}
	out, err := gitInput(ctx, root, nil, env, "ls-remote", "--heads", "--tags", url)
	if err != nil {
		return nil, lsRemoteErr(ctx, "git ls-remote", err)
	}
	var shas []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		sha, ref, ok := strings.Cut(line, "\t")
		if !ok || !hexSHA.MatchString(sha) || seen[sha] ||
			!strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/tags/") {
			continue
		}
		seen[sha] = true
		shas = append(shas, sha)
	}
	return shas, nil
}

// lsRemoteErr is what failed in a listing, without git's stderr, which can
// name the URL: a timeout says so, anything else gives the exit status.
func lsRemoteErr(ctx context.Context, what string, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%s timed out", what)
	}
	return fmt.Errorf("%s failed (%w)", what, errors.Unwrap(err))
}

// batchSSH is the ssh command git would run in root, as git picks it
// (GIT_SSH_COMMAND, else core.sshCommand, else GIT_SSH, else ssh), with
// "-o BatchMode=yes" added, so a passphrase or keyboard-interactive prompt
// fails at once. It is "" where the command is not OpenSSH's ssh (a GIT_SSH
// program, or another command such as plink), which is then left alone;
// where git cannot read its configuration, which may name the command; where
// the command or GIT_SSH is set but empty, which git runs as it is; and
// where the command's first word holds an assignment, quoting or other
// shell syntax, which sh would not read as the program's name.
func batchSSH(ctx context.Context, root string) string {
	c, set := os.LookupEnv("GIT_SSH_COMMAND")
	if !set {
		out, err := git(ctx, root, "config", "--get", "core.sshCommand")
		var exit *exec.ExitError
		switch {
		case err == nil:
			c, set = strings.TrimSuffix(string(out), "\n"), true
		case !errors.As(err, &exit) || exit.ExitCode() != 1: // 1: not set
			return ""
		}
	}
	if !set {
		if _, ok := os.LookupEnv("GIT_SSH"); ok {
			return ""
		}
		c = "ssh"
	}
	if c == "" {
		return ""
	}
	// Words as sh splits them: on its default IFS only.
	c = strings.TrimLeft(c, shIFS)
	prog := c
	if i := strings.IndexAny(c, shIFS); i >= 0 {
		prog = c[:i]
	}
	if prog == "" || strings.ContainsAny(prog, shSyntax) || filepath.Base(prog) != "ssh" {
		return ""
	}
	// Right after the program: ssh keeps an option's first value, and a
	// trailing comment in the command would swallow anything appended.
	return prog + " -o BatchMode=yes" + c[len(prog):]
}

// shIFS is sh's default IFS, the only characters it splits words on.
const shIFS = " \t\n"

// shSyntax is what makes a word more than a plain name to sh: git's own
// list of shell metacharacters (run-command.c's prepare_shell_cmd), less
// the IFS; its = catches an assignment prefix.
const shSyntax = "|&;<>()$`\\\"'*?[#~=%"

var hexSHA = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// PrePushScan scans what a push would publish, from the lines git's
// pre-push hook reads on stdin: the names of each pushed ref, the text of
// each annotated tag pushed, and the commits (see PrePushRevs; held is what
// the remote already holds, from RemoteHeads, or nil). A pushed ref that
// points, through any tags, at a tree or a blob is an error: the lint does
// not read those.
func PrePushScan(ctx context.Context, root string, stdin []byte, held []string, d *Denylist) ([]Finding, error) {
	revs, err := PrePushRevs(stdin, held)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for i, line := range strings.Split(string(stdin), "\n") {
		f := strings.Fields(line)
		if len(f) != 4 || zeroSHA.MatchString(f[1]) {
			continue
		}
		where := fmt.Sprintf("(ref name, pre-push line %d)", i+1)
		for _, ref := range []string{f[0], f[2]} {
			if p, ok := d.match(ref); ok {
				findings = append(findings, Finding{Where: where, Pattern: p})
				break
			}
		}
		fs, err := tags(ctx, root, f[1], d)
		if err != nil {
			return nil, err
		}
		findings = append(findings, fs...)
	}
	if revs == nil {
		return findings, nil
	}
	// A remote can hold many refs, so the revisions go on stdin, not the
	// command line. In a partial clone a missing sha must not be fetched,
	// one round trip at a time: it is skipped, as --ignore-missing says.
	out, err := gitInput(ctx, root, []byte(strings.Join(revs, "\n")+"\n"), []string{"GIT_NO_LAZY_FETCH=1"},
		"rev-list", "--ignore-missing", "--stdin")
	if err != nil {
		return nil, err
	}
	fs, err := scanCommits(ctx, root, strings.Fields(string(out)), d)
	if err != nil {
		return nil, err
	}
	return append(findings, fs...), nil
}

// tags scans each annotated tag from sha down to the commit it names.
func tags(ctx context.Context, root, sha string, d *Denylist) ([]Finding, error) {
	var findings []Finding
	for range 10 {
		out, err := git(ctx, root, "cat-file", "-t", sha)
		if err != nil {
			return nil, err
		}
		switch typ := strings.TrimSpace(string(out)); typ {
		case "commit":
			return findings, nil
		case "tag":
			body, err := git(ctx, root, "cat-file", "tag", sha)
			if err != nil {
				return nil, err
			}
			// A signature is either a gpgsig-sha256 header or the block
			// that ends the message.
			headers, msg, _ := strings.Cut(string(body), "\n\n")
			findings = append(findings, d.Scan("tag "+sha[:min(12, len(sha))],
				stripSignatures(scrubHeaders(headers))+"\n\n"+stripTrailingSignature(msg))...)
			first, _, _ := strings.Cut(string(body), "\n")
			sha = strings.TrimPrefix(first, "object ")
		default:
			return nil, fmt.Errorf("a pushed ref points at a %s, which the lint does not read", typ)
		}
	}
	return nil, errors.New("a pushed tag nests too deeply to read")
}

// sigBegin and sigEnd are the armor lines of a PGP, SSH or x509 signature,
// as a tag's message or a commit's gpgsig or mergetag header holds them (a
// header's continuation lines start with a space).
var (
	sigBegin = regexp.MustCompile(`^(?:gpgsig(?:-sha256)? | )?-----BEGIN (?:PGP SIGNATURE|SSH SIGNATURE|SIGNED MESSAGE)-----\s*$`)
	sigEnd   = regexp.MustCompile(`^ ?-----END (?:PGP SIGNATURE|SSH SIGNATURE|SIGNED MESSAGE)-----\s*$`)
	base64RE = regexp.MustCompile(`^ ?[A-Za-z0-9+/=]*\s*$`)
)

// headerNoise is what a commit or tag header holds that is not text anyone
// wrote: object names (tree, parent, object, also inside a mergetag) and
// the time and zone after a person. A short pattern of hex letters or
// digits would match it at random.
var (
	objectLineRE = regexp.MustCompile(`^((?:mergetag | )?(?:tree|parent|object) )[0-9a-f]{40,64}$`)
	personTimeRE = regexp.MustCompile(`^( ?(?:author|committer|tagger) .*>) \d+ [+-]\d{4}$`)
)

// scrubHeaders blanks the object names and timestamps in a commit's or a
// tag's headers, keeping each line and its keyword, so a finding's line
// number stays right.
func scrubHeaders(headers string) string {
	lines := strings.Split(headers, "\n")
	for i, l := range lines {
		if m := objectLineRE.FindStringSubmatch(l); m != nil {
			lines[i] = m[1]
		} else if m := personTimeRE.FindStringSubmatch(l); m != nil {
			lines[i] = m[1]
		}
	}
	return strings.Join(lines, "\n")
}

// stripSignatures blanks the base64 lines of each signature in a commit's or
// a tag's headers, so a short pattern does not match inside random base64.
// Lines keep their numbers. A signature is a gpgsig header, or a block that
// ends a mergetag header's embedded tag (its next line is not another
// continuation line); an armor block typed inside that tag's message is
// scanned. Only a block with both armor lines counts, and inside it only a
// line of base64 characters is blanked: other text there is still scanned.
func stripSignatures(text string) string {
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		if !sigBegin.MatchString(lines[i]) {
			continue
		}
		end := -1
		for j := i + 1; j < len(lines); j++ {
			if sigEnd.MatchString(lines[j]) {
				end = j
				break
			}
		}
		if end < 0 {
			break // no end: not a signature, and no later block can close
		}
		if strings.HasPrefix(lines[i], " ") && end+1 < len(lines) && strings.HasPrefix(lines[end+1], " ") {
			i = end
			continue // inside an embedded tag's message, not at its end
		}
		for j := i + 1; j < end; j++ {
			if base64RE.MatchString(lines[j]) {
				lines[j] = ""
			}
		}
		i = end
	}
	return strings.Join(lines, "\n")
}

// stripTrailingSignature is stripSignatures for a tag, whose signature git
// appends to the end of its message: only a block that ends the text counts,
// so an armor block typed into the message is scanned in full.
func stripTrailingSignature(text string) string {
	lines := strings.Split(text, "\n")
	end := len(lines) - 1
	for end >= 0 && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	if end < 0 || !sigEnd.MatchString(lines[end]) {
		return text
	}
	for i := end - 1; i >= 0; i-- {
		if sigEnd.MatchString(lines[i]) {
			return text // another block closes first: no BEGIN pairs with the last END
		}
		if sigBegin.MatchString(lines[i]) {
			for j := i + 1; j < end; j++ {
				if base64RE.MatchString(lines[j]) {
					lines[j] = ""
				}
			}
			return strings.Join(lines, "\n")
		}
	}
	return text
}

// git runs git in dir and returns its stdout; a failure includes stderr.
// Replace refs are ignored: a push sends the real objects.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitInput(ctx, dir, nil, nil, args...)
}

// gitInput is git with stdin as git's standard input (none if nil) and env
// added to its environment.
func gitInput(ctx context.Context, dir string, stdin []byte, env []string, args ...string) ([]byte, error) {
	out, err := runInput(ctx, dir, stdin, env, "git", append([]string{"--no-replace-objects"}, args...)...)
	if err != nil {
		return nil, err
	}
	return out, nil
}
