package leak

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// binarySniff is how many leading bytes decide that a file is binary (it
// holds a NUL), as git does.
const binarySniff = 8000

// Files scans every file git tracks under root, as it is in the working
// tree: its path and its text. Deleted files, symlinks and binary files'
// contents are skipped. A path that matches is withheld from every finding
// and named by its entry number in git ls-files.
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
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue // deleted from the work tree, or its directory replaced by a file
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", label, err)
		}
		if !info.Mode().IsRegular() {
			continue // a symlink or a submodule
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return nil, err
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
// commit's author and committer, its message, and the paths and lines it
// adds. revs is passed to git rev-list, e.g. {"origin/main..HEAD"}.
// Removed lines are not scanned, so a commit that deletes a leak passes.
// A merge is read against its first parent. Every file is read as text,
// whatever git or .gitattributes would say, and without textconv.
func Commits(ctx context.Context, root string, revs []string, d *Denylist) ([]Finding, error) {
	out, err := git(ctx, root, append([]string{"rev-list"}, revs...)...)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, sha := range strings.Fields(string(out)) {
		short := sha[:min(12, len(sha))]
		meta, err := git(ctx, root, "log", "-1", "--format=%an <%ae>%n%cn <%ce>%x00%B", sha)
		if err != nil {
			return nil, err
		}
		people, msg, _ := strings.Cut(string(meta), "\x00")
		findings = append(findings, d.Scan(short+" (author and committer)", people)...)
		findings = append(findings, d.Scan(short+" (commit message)", msg)...)

		diff, err := git(ctx, root, "-c", "core.quotePath=false", "-c", "log.showRoot=true", "show", "--format=", "--no-color",
			"--no-ext-diff", "--no-textconv", "--text", "--no-renames", "--diff-merges=first-parent", "-U0", sha)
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
// place in the diff.
func scanAdded(short string, diff []byte, d *Denylist) ([]Finding, error) {
	var findings []Finding
	label, next, nfile, inHunk := "", 0, 0, false
	sc := bufio.NewScanner(bytes.NewReader(diff))
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "diff --git "):
			nfile++
			inHunk = false
			label = diffPath(strings.TrimPrefix(line, "diff --git "))
			if p, ok := d.match(label); ok {
				label = fmt.Sprintf("(path withheld: file %d of the commit)", nfile)
				findings = append(findings, Finding{Where: short + " " + label, Pattern: p})
			}
		case strings.HasPrefix(line, "@@"):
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
// ("<local ref> <local sha> <remote ref> <remote sha>") into the rev-list
// arguments for every commit the push would publish: commits reachable from
// a pushed sha and not from a sha the remote already holds at a pushed ref.
// Local remote-tracking refs are not trusted, since a remote's URL can
// change; a remote sha this clone lacks (a force push over unfetched work)
// is ignored, not an error. A deleted ref publishes nothing.
func PrePushRevs(stdin []byte) ([]string, error) {
	var tips, have []string
	for _, line := range strings.Split(string(stdin), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 4 {
			return nil, fmt.Errorf("unexpected pre-push line %q", line)
		}
		local, remoteSHA := f[1], f[3]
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
	revs := append([]string{"--ignore-missing"}, tips...)
	return append(append(revs, "--not"), have...), nil
}

// PrePushScan scans what a push would publish, from the lines git's
// pre-push hook reads on stdin: the names of each pushed ref, the text of
// each annotated tag pushed, and the commits (see PrePushRevs). A pushed ref
// that points, through any tags, at a tree or a blob is an error: the lint
// does not read those.
func PrePushScan(ctx context.Context, root string, stdin []byte, d *Denylist) ([]Finding, error) {
	revs, err := PrePushRevs(stdin)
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
	fs, err := Commits(ctx, root, revs, d)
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
			body, err := git(ctx, root, "cat-file", "-p", sha)
			if err != nil {
				return nil, err
			}
			findings = append(findings, d.Scan("tag "+sha[:min(12, len(sha))], string(body))...)
			first, _, _ := strings.Cut(string(body), "\n")
			sha = strings.TrimPrefix(first, "object ")
		default:
			return nil, fmt.Errorf("a pushed ref points at a %s, which the lint does not read", typ)
		}
	}
	return nil, errors.New("a pushed tag nests too deeply to read")
}

// git runs git in dir and returns its stdout; a failure includes stderr.
// Replace refs are ignored: a push sends the real objects.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	out, err := run(ctx, dir, "git", append([]string{"--no-replace-objects"}, args...)...)
	if err != nil {
		return nil, err
	}
	return out, nil
}
