package protocol

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const bom = "\ufeff"

// Error lists what is wrong with a protocol file.
type Error struct {
	Path     string
	Problems []string
}

func (e *Error) Error() string {
	if len(e.Problems) == 1 {
		return e.Path + ": " + e.Problems[0]
	}
	return fmt.Sprintf("%s: %d problems\n  - %s", e.Path, len(e.Problems), strings.Join(e.Problems, "\n  - "))
}

// CheckFile checks the protocol file of the repository at root. A repository
// with none is fine: the skills then use the default protocol.
func CheckFile(root string) error {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(File)))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) { // docs may be a file
		return nil
	}
	if err != nil {
		return err
	}
	return Check(File, b)
}

// Check reports as an *Error every missing or invalid value of the protocol
// file b, which path names in the message.
func Check(path string, b []byte) error { return check(path, b, false, false) }

// CheckPresent is Check without the missing values, which adopt says how to
// add.
func CheckPresent(path string, b []byte) error { return check(path, b, true, false) }

// CheckOverlay is Check for an org's overlay: the same lines in the same
// format, none of them required, and each a list item that Parse reads.
func CheckOverlay(path string, b []byte) error { return check(path, b, true, true) }

func check(path string, b []byte, partial, overlay bool) error {
	if p := encoding(b); p != "" {
		return &Error{Path: path, Problems: []string{p}}
	}
	d := parse(b)
	if partial { // adopt fills in the branch where an overlay leaves it open
		branch := d.values.Branch()
		if branch == "" || branch == DefaultBranchMark {
			branch = "main"
		}
		d = parse([]byte(strings.ReplaceAll(string(b), DefaultBranchMark, branch)))
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if v := formatVersion(b); v > Version {
		add("written in format v:%d, but this doneness knows up to v:%d; upgrade doneness", v, Version)
	}

	if d.openBlock > 0 { // it may hide labels
		add(neverClosed, d.openBlock)
	}

	// Labels that name a key but not as the skills look for it. Where the key
	// is also labelled properly, the other is prose.
	misspelled := map[string]bool{}
	for _, it := range d.items {
		for _, k := range keys {
			if len(d.at[k]) == 0 && k != AgentPreferences && strings.EqualFold(strings.TrimSpace(it.key), k) && (it.malformed || it.key != k) {
				misspelled[k] = true
				add("line %d: write the label exactly as **%s:**", it.start+1, k)
			}
		}
	}

	// A key labelled only where its value is not read. Without this it would
	// pass for missing, and adopt would ask for a second value beside it. Host,
	// Max agents and Agent preferences are read by rules of their own, and the
	// last two report every such line themselves.
	host, hostProblem := readHost(b)
	prefs, prefsProblem := readAgentPrefs(b)
	scriptProblem := map[string]string{Host: hostProblem, MaxAgents: maxAgentsProblem(b), AgentPreferences: prefsProblem}
	hostRead := host != "" || hostProblem != ""
	for _, w := range d.written {
		if d.reads(w) || misspelled[w.key] || w.key == Host && hostRead || w.key == MaxAgents || w.key == AgentPreferences {
			continue
		}
		misspelled[w.key] = true
		add("%s", notRead(w))
	}

	if !partial {
		for _, k := range keys {
			if why := requiredBy(k, d.landing); why != "" && len(d.at[k]) == 0 && !misspelled[k] {
				add("missing **%s:** (%s)", k, why)
			}
		}
	}
	for _, k := range keys {
		at, v := d.at[k], d.values[k]
		switch {
		case scriptLabels[k] != nil:
			line := d.nested[k]
			if len(at) > 0 {
				line = at[0]
			}
			switch p := scriptProblem[k]; {
			case p != "":
				add("%s", p)
			case overlay && d.nested[k] > 0:
				add(notReadHere, line, k, k)
			case k == AgentPreferences && placeholderRe.MatchString(prefs):
				add("line %d: **%s:** %s %s", line, k, placeholderLeft, prefs)
			}
		case len(at) == 0:
		case len(at) > 1:
			add("**%s:** appears %d times (lines %s); keep one", k, len(at), joinInts(at))
		case v == "":
			add("line %d: **%s:** has no value", at[0], k)
		default:
			if p := valueProblem(k, v, d.values, host); p != "" {
				add("line %d: **%s:** %s", at[0], k, p)
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return &Error{Path: path, Problems: problems}
}

// reads reports whether w needs no report: its key's value is read, so w is that
// label or prose. A Risk paths label is never prose, since a map that is not
// read could hold the higher level, nor is a Review before commit label, which
// could ask for the review, nor a Scenarios label, which could name the folder.
func (d *document) reads(w writtenLabel) bool {
	if w.key == RiskPaths || w.key == ReviewBeforeCommit || w.key == Scenarios {
		return slices.Contains(d.at[w.key], w.line)
	}
	return len(d.at[w.key]) > 0
}

// notRead says why the value at w is not read.
func notRead(w writtenLabel) string {
	switch {
	case !w.exact:
		return fmt.Sprintf("line %d: write the label exactly as **%s:**", w.line, w.key)
	case isLanding(w.key):
		return fmt.Sprintf("line %d: **%s:** is not read here; put it in the **%s:** item", w.line, w.key, LandingPath)
	}
	return fmt.Sprintf(notReadHere, w.line, w.key, w.key)
}

const (
	notReadHere     = "line %d: **%s:** is not read here; make it a list item of its own, `- **%s:** ...`"
	neverClosed     = "line %d: opens a code block that is never closed"
	placeholderLeft = "still holds the template's placeholder"
)

func encoding(b []byte) string {
	s := string(b)
	switch {
	case strings.HasPrefix(s, "\xff\xfe"), strings.HasPrefix(s, "\xfe\xff"):
		return "the file is UTF-16; save it as UTF-8"
	case strings.Contains(s, "\x00"):
		return "the file holds a NUL byte"
	}
	return ""
}

var versionRe = regexp.MustCompile("(?i)\\bformat(?:\\s+version)?:?\\s+`v:([0-9]+)`")

// formatVersion is the version the file says it is written in, or 0. Saying
// one is optional, since no skill reads it.
func formatVersion(b []byte) int {
	m := versionRe.FindSubmatch(b)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return Version + 1 // too many digits to be a version we know
	}
	return n
}

// Missing lists the required keys that b does not label.
func Missing(b []byte) []string {
	d := parse(b)
	var out []string
	for _, k := range keys {
		if _, ok := d.values[k]; !ok && requiredBy(k, d.landing) != "" {
			out = append(out, k)
		}
	}
	return out
}

// requiredBy says who stops when key is missing, or "" when it is optional.
// Which keys /land-mr needs depends on whether the Landing path uses it.
func requiredBy(key, landingPath string) string {
	switch key {
	case LandingPath:
		return "/bead-loop and /land-mr stop without it"
	case CloseContract:
		return "/land-mr and /bead-loop --cleanup stop without it"
	case Gate, CarveOuts, TargetBranch, CommitSubject, OpenMR, MRBody, PrePushAudit:
		if usesLandMR(landingPath) {
			return "/land-mr stops without it"
		}
	}
	return ""
}

var (
	// A skill as a command, where a trailing / makes it a path instead, or as
	// its file or directory.
	skillRe     = regexp.MustCompile("(?:(?:^|[\\s`(])/|\\bskills/)([a-z][a-z0-9-]*/?)")
	noLandingRe = regexp.MustCompile(`(?i)no landing skill|agents cannot land here`)
)

// usesLandMR reports whether a Landing path lands through /land-mr: it names
// it, or names no landing skill at all.
func usesLandMR(landingPath string) bool {
	if noLandingRe.MatchString(landingPath) {
		return false
	}
	other := false
	for _, m := range skillRe.FindAllStringSubmatch(landingPath, -1) {
		name, isDir := strings.CutSuffix(m[1], "/")
		switch name {
		case "land-mr":
			return true
		case "review", "verify", "code-review", "qa", "bead-loop", "bead-prep": // around landing, not landing skills
		default:
			other = other || !isDir || strings.HasPrefix(strings.TrimLeft(m[0], " \t\n`("), "skills/")
		}
	}
	return !other
}

var (
	placeholderRe = regexp.MustCompile(`(?s)^<.+>\.?$`)
	proseRe       = regexp.MustCompile("^[^\\s`]*[A-Za-z0-9]\\s+[A-Za-z0-9`]") // a plain word, then another or a code span
	targetRe      = regexp.MustCompile("merge_request\\.target=[\"']?(<[^>]*>|[^\\s`\"',;)]+)")
	poolListRe    = regexp.MustCompile("^`[^`]*`(?:\\s*\\(primary\\))?(?:(?:\\s*,|\\s+and\\b|\\s*,\\s*and\\b)\\s*`[^`]*`(?:\\s*\\(primary\\))?)*")
	branchRe      = regexp.MustCompile(`^[A-Za-z0-9._/][A-Za-z0-9._/-]*$`)
	poolRe        = regexp.MustCompile(`^[a-z0-9-]+$`)
	releaseRe     = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	spanRe        = regexp.MustCompile("`([^`]*)`")
)

// valueProblem checks one non-empty value; "" means it is fine. Keys whose
// value is prose for a model need only be filled in.
func valueProblem(key, v string, all Values, host string) string {
	asWritten := v // with the line break of a value below its label
	v = strings.TrimSpace(v)
	if placeholderRe.MatchString(v) {
		return placeholderLeft + " " + v
	}
	// Such a block would run on over the lines after the value.
	if _, open := codeBlocks(strings.Split(asWritten, "\n")[1:]); open > 0 {
		return "opens a code block that it does not close"
	}
	switch key {
	case TargetBranch:
		b := all.Branch()
		if proseRe.MatchString(v) {
			b = firstLine(v)
		}
		if !branchRe.MatchString(b) || strings.Contains(b, "..") || strings.HasSuffix(b, ".lock") {
			return fmt.Sprintf("must name one branch, not %q", b)
		}
	case OpenMR:
		options := strings.Contains(v, "merge_request.")
		glab, gh := strings.Contains(v, "glab mr create"), strings.Contains(v, "gh pr create")
		switch {
		case host == "github" && !gh && (options || glab):
			return "opens a GitLab merge request, but Host is github; use a push and then `gh pr create`"
		case host == "gitlab" && gh && !options && !glab:
			return "opens a GitHub pull request, but Host is gitlab; use push options or `glab mr create`"
		}
		for _, m := range targetRe.FindAllStringSubmatch(v, -1) {
			if b := all.Branch(); b != "" && strings.TrimRight(m[1], ".") != b {
				return fmt.Sprintf("targets %q, but Target branch is %q", m[1], b)
			}
		}
	case CarveOutsBlock:
		return oneOf(v, "yes", "no")
	case ClaimTool:
		return oneOf(v, "bops", "bd")
	case IssueSync:
		plain := strings.Join(strings.Fields(strings.ReplaceAll(v, "`", "")), " ")
		if word(strings.TrimPrefix(plain, "not ")) != "configured" {
			return fmt.Sprintf("must be configured or not configured, not %q", firstLine(v))
		}
	case LoopAutoMerge:
		return autoMergeProblem(v, all)
	case RoutinePaths, CarveOutPaths:
		return globsProblem(asWritten)
	case RiskPaths:
		if p := globsProblem(asWritten); p != "" {
			return p
		}
		_, p := parseRiskMap(asWritten)
		return p
	case ReviewBeforeCommit:
		return oneOf(v, "gstack", "none")
	case Scenarios:
		_, p := parseScenarios(asWritten)
		return p
	case Pools:
		return poolsProblem(v)
	case HarnessVersion:
		if w := word(v); w != "none" && !releaseRe.MatchString(w) {
			return fmt.Sprintf("must be a release such as v1.2.3, or none, not %q", w)
		}
	}
	return ""
}

// word is a value's first word, without backticks or closing punctuation.
func word(v string) string {
	f := strings.Fields(v)
	if len(f) == 0 {
		return ""
	}
	return strings.Trim(strings.TrimRight(f[0], ".,;:"), "`")
}

// Branch is the branch v's Target branch names, "" without one: what its
// opening backticks hold, else its first word. Prose may follow either.
func (v Values) Branch() string {
	t := strings.TrimSpace(v[TargetBranch])
	if strings.HasPrefix(t, DefaultBranchMark) { // the mark holds a space
		return DefaultBranchMark
	}
	if s := spans(t); len(s) > 0 && strings.HasPrefix(t, "`") {
		return s[0]
	}
	return word(t)
}

// HostName is the host v names, "" without one.
func (v Values) HostName() string { return word(v[Host]) }

// ReviewAsked reports whether the protocol file b asks for a gstack review
// before a commit. A line that seems to set it and is not read is an error.
func ReviewAsked(b []byte) (bool, error) {
	v, err := only(b, ReviewBeforeCommit)
	return word(v) == "gstack", err
}

// only returns the value of key in b, "" where there is no line for it. It is
// for a reader that must not take a line that Check refuses for no line.
func only(b []byte, key string) (string, error) {
	if p := encoding(b); p != "" {
		return "", &Error{Path: File, Problems: []string{p}}
	}
	d := parse(b)
	if d.openBlock > 0 {
		return "", &Error{Path: File, Problems: []string{fmt.Sprintf(neverClosed, d.openBlock)}}
	}
	at, v := d.at[key], d.values[key]
	for _, w := range d.written {
		if w.key == key && !d.reads(w) {
			return "", &Error{Path: File, Problems: []string{notRead(w)}}
		}
	}
	if len(at) == 0 {
		return "", nil
	}
	problem := ""
	if len(at) > 1 {
		problem = fmt.Sprintf("appears %d times (lines %s); keep one", len(at), joinInts(at))
	} else {
		problem = valueProblem(key, v, d.values, "")
	}
	if problem != "" {
		return "", &Error{Path: File, Problems: []string{fmt.Sprintf("**%s:** %s", key, problem)}}
	}
	return v, nil
}

func oneOf(v string, allowed ...string) string {
	if w := word(v); !slices.Contains(allowed, w) {
		return fmt.Sprintf("must be %s, not %q", strings.Join(allowed, " or "), w)
	}
	return ""
}

func firstLine(v string) string { return strings.SplitN(v, "\n", 2)[0] }

// spans returns the backticked parts of s.
func spans(s string) []string {
	var out []string
	for _, m := range spanRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

func autoMergeProblem(v string, all Values) string {
	if p := oneOf(v, "none", "routine"); p != "" || word(v) == "none" {
		return p
	}
	// The arm command: the backticked part that holds a placeholder, else
	// everything after the word.
	cmd := strings.TrimSpace(v[len(strings.Fields(v)[0]):])
	for _, s := range spans(cmd) {
		if strings.Contains(s, "<n>") || strings.Contains(s, "<head-sha>") {
			cmd = s
			break
		}
	}
	n, sha, rest := 0, 0, []string{}
	words := strings.Fields(cmd)
	for _, w := range words {
		switch w {
		case "<n>":
			n++
		case "<head-sha>":
			sha++
		default:
			rest = append(rest, w)
		}
	}
	switch {
	case n != 1 || sha != 1:
		return "routine needs an arm command holding <n> and <head-sha> once each, as words of their own"
	case strings.HasPrefix(words[0], "<") || strings.Contains(words[0], "="):
		return "the arm command must start with a program name"
	case strings.ContainsAny(strings.Join(rest, " "), "'\"\\|;&<>`") || strings.Contains(cmd, "$("):
		return "the arm command must be one simple command: no quotes, pipes, redirects or substitutions"
	}
	for _, k := range []string{RoutinePaths, CarveOutPaths} {
		if all[k] == "" {
			return fmt.Sprintf("routine also needs a **%s:** line", k)
		}
	}
	return ""
}

func globsProblem(v string) string {
	first := firstLine(v)
	globs := spans(first)
	switch {
	case strings.Contains(v[len(first):], "`"):
		return "every glob must be on the label's own line"
	case len(globs) == 0:
		return "must hold at least one glob in backticks"
	}
	for _, g := range globs {
		if g == "" || strings.ContainsAny(g, ",'\"$ \t") {
			return fmt.Sprintf("%q is not one glob; put each in its own backticks", g)
		}
	}
	return ""
}

func poolsProblem(v string) string {
	list := poolListRe.FindString(v) // prose may follow it
	names := spans(list)
	if len(names) == 0 {
		return "must name each pool in backticks, e.g. `laptop` (primary), `studio`"
	}
	for _, n := range names {
		if !poolRe.MatchString(n) {
			return fmt.Sprintf("pool name %q may hold only a-z, 0-9 and -", n)
		}
	}
	if n := strings.Count(list, "(primary)"); n != 1 {
		return fmt.Sprintf("must mark exactly one pool (primary), not %d", n)
	}
	return ""
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

// Host and Max agents are read by the bead-loop script, line by line over the
// whole file, code blocks included. These two functions follow its rules
// (`bead-loop host detect` and `bead-loop max-agents`), not the markdown's.

var hostRe = regexp.MustCompile(`^\s*(?:[-*+]\s+)?\*\*Host:\*\*`)

// scriptLabels finds the labels the script reads itself, at any depth.
var scriptLabels = map[string]*regexp.Regexp{
	Host:             hostRe,
	MaxAgents:        maxStrict,
	AgentPreferences: regexp.MustCompile(`^[ \t]*(?:[-*+][ \t]+)?\*\*Agent preferences:\*\*`),
}

// readHost returns the host the file names, "" when it names none.
func readHost(b []byte) (host, problem string) {
	var at []int
	for i, l := range strings.Split(string(b), "\n") {
		loc := hostRe.FindStringIndex(l)
		if loc == nil {
			continue
		}
		at = append(at, i+1)
		if f := strings.Fields(l[loc[1]:]); len(f) > 0 {
			host = f[0]
		}
	}
	if len(at) == 0 {
		return "", ""
	}
	if len(at) > 1 {
		return "", fmt.Sprintf("**Host:** appears %d times (lines %s); keep one", len(at), joinInts(at))
	}
	if n := len(host); n > 0 && strings.ContainsRune(".,", rune(host[n-1])) {
		host = host[:n-1]
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "`"), "`")
	if host != "gitlab" && host != "github" {
		return "", fmt.Sprintf("line %d: **Host:** must be gitlab or github, on the label's own line, not %q", at[0], host)
	}
	return host, ""
}

const notWord = `[^[:alnum:]]`

var (
	maxLoose = regexp.MustCompile(`(?i)(?:^|` + notWord + `)max(?:imum)?(?:` + notWord + `.*|[[:alnum:]]*)agents?` +
		`|agents?(?:` + notWord + `(?:.*` + notWord + `)?max(?:imum)?(?:` + notWord + `|$)|max)`)
	maxStrict = regexp.MustCompile(`^(?:` + bom + `)?\s*(?:[-*+]\s+)?\*\*Max agents:\*\*`)
	maxValue  = regexp.MustCompile(`^(?:none|[1-9][0-9]{0,2})$`)
)

// maxAgentsProblem follows the script in stopping on any second line that
// could be read as a cap, so that a cap is never dropped in silence.
func maxAgentsProblem(b []byte) string {
	lines := strings.Split(string(b), "\n")
	var at []int
	for i, l := range lines {
		if maxLoose.MatchString(l) {
			at = append(at, i+1)
		}
	}
	if len(at) == 0 {
		return ""
	}
	if len(at) > 1 {
		return fmt.Sprintf("lines %s all hold both \"max\" and \"agent\", so /bead-loop cannot tell which is the cap; keep one **%s:** line and reword the rest", joinInts(at), MaxAgents)
	}
	n := at[0]
	line := lines[n-1]
	loc := maxStrict.FindStringIndex(line)
	switch {
	case fenced(lines)[n-1]:
		return fmt.Sprintf("line %d: the cap is inside a code block; move it out", n)
	case loc == nil:
		return fmt.Sprintf("line %d holds both \"max\" and \"agent\" but is not a **%s:** line; reword it, or write the label exactly", n, MaxAgents)
	case strings.Contains(line[loc[1]:], "**"+MaxAgents+":**"):
		return fmt.Sprintf("line %d: **%s:** appears twice", n, MaxAgents)
	}
	w := ""
	if f := strings.Fields(line[loc[1]:]); len(f) > 0 {
		w = f[0]
	}
	if len(w) > 0 && strings.ContainsRune(".,", rune(w[len(w)-1])) {
		w = w[:len(w)-1]
	}
	if !maxValue.MatchString(w) {
		return fmt.Sprintf("line %d: **%s:** must be a whole number from 1 to 999, or none, not %q", n, MaxAgents, w)
	}
	return ""
}
