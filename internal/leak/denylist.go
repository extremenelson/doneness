// Package leak finds text that must not be published: words, names or IDs
// listed in a private denylist kept outside the repository. It scans tracked
// files, the commits a push would publish, and a beads ledger, every past
// version included, because a Dolt push publishes history, not just the
// latest text.
//
// A finding names where the text is (file and line, commit, or bead and
// field) and the denylist line that matched. It never prints the pattern or
// the matched text, so a report is safe to show in a public CI log.
package leak

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// PathEnv names the environment variable that overrides the denylist path.
const PathEnv = "DONENESS_DENYLIST"

// ErrNoDenylist reports that the denylist file does not exist. Callers warn
// once and pass, since without a denylist there is nothing to look for,
// unless DenylistRequired says this machine must have one.
var ErrNoDenylist = errors.New("no denylist")

// RequireSetting names the git setting that makes a denylist required. It
// lives in git config, not beside the denylist, so losing the denylist's
// directory does not turn it off.
const RequireSetting = "doneness.requireDenylist"

// DenylistRequired is nil where RequireSetting is false or unset in the git
// config as read from dir, and otherwise an error saying why a missing or
// empty denylist must be refused. Where git can read no config from dir (it
// is gone, or a worktree whose repository is), the machine's own config
// decides. A value git cannot read as a boolean, or a git that cannot be
// asked at all, requires one too: the machine may be a guarded one. The error
// leaves out what git said, which can quote the value.
func DenylistRequired(ctx context.Context, dir string) error {
	read := func(dir string, flags ...string) (out []byte, unset bool, err error) {
		out, err = git(ctx, dir, append(append([]string{"config"}, flags...), "--get", RequireSetting)...)
		var exit *exec.ExitError
		return out, errors.As(err, &exit) && exit.ExitCode() == 1, err
	}
	out, unset, err := read(dir, "--type=bool")
	if err != nil && !unset {
		// Without --type, a value that is no boolean still reads.
		if _, _, rawErr := read(dir); rawErr != nil {
			out, unset, err = read("/", "--type=bool")
		}
	}
	switch {
	case unset:
		return nil
	case err != nil:
		return fmt.Errorf("git could not read the setting %s as true or false, so a denylist is required "+
			"(git config --type=bool --get %[1]s says why)", RequireSetting)
	case strings.TrimSpace(string(out)) == "false":
		return nil
	}
	return fmt.Errorf("the git setting %s requires a denylist with patterns on this machine", RequireSetting)
}

// Denylist is a compiled list of case-insensitive patterns, one per line of
// the file it came from.
type Denylist struct {
	patterns []pattern
	path     string // the file Load read, for warnings
	hashes   []int  // lines read as comments that may be \# literals
}

type pattern struct {
	re   *regexp.Regexp
	line int // line number in the denylist file
}

// DefaultPath is the denylist location: $DONENESS_DENYLIST, else
// $XDG_CONFIG_HOME/doneness/denylist, else ~/.config/doneness/denylist.
func DefaultPath() (string, error) {
	if p := os.Getenv(PathEnv); p != "" {
		return p, nil
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "doneness", "denylist"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding the denylist: %w", err)
	}
	return filepath.Join(home, ".config", "doneness", "denylist"), nil
}

// Load reads the denylist at path. Blank lines and lines starting with '#'
// are ignored; every other line is a regular expression (Go RE2 syntax,
// matched case-insensitively). A UTF-8 byte-order mark at the start of a
// line is dropped. A pattern that begins with a literal '#', such as a
// channel name, is written \#. A comment line whose '#' run is followed by
// text with no space, which may be such a pattern left unescaped, is still
// skipped, but recorded in Warnings. A missing file is ErrNoDenylist. An
// invalid line is reported by number only, so the error does not print the
// pattern.
func Load(path string) (*Denylist, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w at %s", ErrNoDenylist, path)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	d := &Denylist{path: path}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		// A UTF-8 BOM (U+FEFF) opens the file, or a later line where two files
		// were joined; TrimSpace keeps it, and no pattern means one at either end.
		line := strings.TrimFunc(sc.Text(), func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if rest := strings.TrimLeft(line, "#"); rest != "" && rest == strings.TrimSpace(rest) {
				d.hashes = append(d.hashes, n)
			}
			continue
		}
		re, err := regexp.Compile("(?i)" + line)
		if err != nil {
			return nil, fmt.Errorf("denylist %s line %d is not a valid regular expression", path, n)
		}
		d.patterns = append(d.patterns, pattern{re: re, line: n})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading denylist %s: %w", path, err)
	}
	return d, nil
}

// Len is the number of patterns.
func (d *Denylist) Len() int { return len(d.patterns) }

// Warnings lists the comment lines that may be patterns missing their \#
// escape. Each names the line by number only, never its text, and names the
// denylist by path unless the path itself matches a pattern, since a warning
// prints on every run and can reach a public CI log.
func (d *Denylist) Warnings() []string {
	shown := d.WithholdPath(d.path)
	out := make([]string, 0, len(d.hashes))
	for _, n := range d.hashes {
		out = append(out, fmt.Sprintf(
			"denylist %s line %d starts with '#' and no space, so it is read as a comment; "+
				`write \# to match a literal '#', or "# " for a comment`, shown, n))
	}
	return out
}

// Finding is one line of text that matches the denylist.
type Finding struct {
	Where   string // the file, commit or bead field
	Line    int    // 1-based line within Where; 0 when not meaningful
	Pattern int    // the matching denylist line
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d: matches denylist line %d", f.Where, f.Line, f.Pattern)
	}
	return fmt.Sprintf("%s: matches denylist line %d", f.Where, f.Pattern)
}

// Scan reports each line of text that matches a pattern, once per line
// (the first matching pattern wins). where labels the findings; a label
// that itself matches is withheld.
func (d *Denylist) Scan(where, text string) []Finding {
	where = d.name(where)
	var out []Finding
	for i, line := range strings.Split(text, "\n") {
		if p, ok := d.match(strings.TrimSuffix(line, "\r")); ok {
			out = append(out, Finding{Where: where, Line: i + 1, Pattern: p})
		}
	}
	return out
}

// name returns s, or a stand-in when s itself matches, so a label built
// from a path, key or ID never prints forbidden text.
func (d *Denylist) name(s string) string {
	if _, ok := d.match(s); ok {
		return "(name withheld)"
	}
	return s
}

// WithholdPath returns path, or "(path withheld)" when a pattern matches it,
// whole or on any of its lines, for output printed on a successful run. Both
// checks are needed for a path holding a newline: patterns are compiled
// without (?m), so an anchored one matches a single line only through Scan,
// and one spanning the newline matches only the whole.
func (d *Denylist) WithholdPath(path string) string {
	if _, ok := d.match(path); ok || len(d.Scan("", path)) > 0 {
		return "(path withheld)"
	}
	return path
}

// SafeErr returns err, or a stand-in when its text matches, whole or on any
// of its lines, since an error from bd or git can quote an ID, a path or bead
// text. Both checks are needed, as in WithholdPath: an anchored pattern
// matches one line of a multi-line error only through Scan, and one whose
// match spans a line break only the whole text.
func (d *Denylist) SafeErr(err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if fs := d.Scan("", text); len(fs) > 0 {
		return fmt.Errorf("an error whose text matches denylist line %d (withheld)", fs[0].Pattern)
	}
	if p, ok := d.match(text); ok {
		return fmt.Errorf("an error whose text matches denylist line %d (withheld)", p)
	}
	return err
}

// match returns the denylist line of the first pattern matching s.
func (d *Denylist) match(s string) (int, bool) {
	for _, p := range d.patterns {
		if p.re.MatchString(s) {
			return p.line, true
		}
	}
	return 0, false
}
