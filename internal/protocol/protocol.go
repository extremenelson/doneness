// Package protocol is the schema of a repository's agent protocol file,
// docs/agent-protocol.md: the labelled lines the landing and loop skills read
// (`- **Gate:** ...`), which of them are required, and what each may hold.
// The format is specified in docs/reference-protocol-file.md; this package
// parses, checks, layers and writes that same markdown, never another form.
package protocol

import (
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// File is the protocol file's path, relative to the repository's top level.
	File = "docs/agent-protocol.md"
	// Version is the newest format version this package knows, written `v:4`.
	Version = 4
)

// The keys of the format, spelled as their labels are.
const (
	Gate           = "Gate"
	Isolation      = "Isolation"
	LandingPath    = "Landing path"
	TargetBranch   = "Target branch"
	CommitSubject  = "Commit subject"
	OpenMR         = "Open the MR with"
	MRBody         = "MR body"
	PrePushAudit   = "Pre-push audit"
	Host           = "Host"
	CarveOuts      = "Carve-outs"
	CarveOutsBlock = "Carve-outs block dispatch"
	BlockingLabels = "Blocking labels"
	MaxAgents      = "Max agents"
	LoopAutoMerge  = "Loop auto-merge"
	RoutinePaths   = "Routine paths"
	CarveOutPaths  = "Carve-out paths"
	Pools          = "Pools"
	ClaimTool      = "Claim tool"
	// AgentPreferences is the owner's standing text for every dispatched agent.
	AgentPreferences = "Agent preferences"
	IssueSync        = "GitLab issue sync"
	CloseContract    = "Close contract"
	// HarnessVersion pins the harness release a repository runs. No skill
	// reads it, so it is not one of the keys of v:4.
	HarnessVersion = "Harness version"
	// RiskPaths maps globs to risk levels for `doneness risk`, which /land-mr
	// runs. No skill reads the line itself.
	RiskPaths = "Risk paths"
	// ReviewBeforeCommit names the review that `doneness land hook` asks for
	// before a commit. The agent that /write-scenarios starts follows it too.
	ReviewBeforeCommit = "Review before commit"
	// Scenarios says where the acceptance scenarios are and how `doneness
	// scenarios` runs them. /write-scenarios, /land-mr and /bead-loop read the
	// line too.
	Scenarios = "Scenarios"
)

// keys is every key in the order a file is written.
var keys = []string{
	Gate, Isolation, LandingPath, TargetBranch, CommitSubject, OpenMR, MRBody, PrePushAudit,
	Host, CarveOuts, CarveOutsBlock, BlockingLabels, MaxAgents, LoopAutoMerge, RoutinePaths,
	CarveOutPaths, RiskPaths, ReviewBeforeCommit, Scenarios, Pools, ClaimTool, AgentPreferences, IssueSync, CloseContract, HarnessVersion,
}

// landingKeys are the values labelled inside the Landing path item.
var landingKeys = []string{TargetBranch, CommitSubject, OpenMR, MRBody, PrePushAudit}

func isLanding(key string) bool { return slices.Contains(landingKeys, key) }

// Values holds the text after each label. Continuation lines keep their line
// breaks, without the indentation they share. A value that starts below its
// label starts with a line break, as some keys are read on the label's line only.
type Values map[string]string

// Layer merges layers, later ones winning key by key: harness defaults, then
// an org's overlay, then the repository's own file.
func Layer(layers ...Values) Values {
	out := Values{}
	for _, l := range layers {
		for k, v := range l {
			out[k] = v
		}
	}
	return out
}

//go:embed default.md
var defaultFile []byte

// DefaultBranchMark stands for the repository's default branch in Defaults.
const DefaultBranchMark = "<default branch>"

// Defaults is the default protocol, the lowest layer. It is the block in
// docs/reference-protocol-file.md that the skills use for a repository with
// no file, and holds DefaultBranchMark where the branch belongs.
func Defaults() Values { return Parse(defaultFile) }

// Parse returns the values b labels. Of a label given twice, the first counts;
// Check reports the second.
func Parse(b []byte) Values { return parse(b).values }

// item is one labelled list item of the file.
type item struct {
	key        string // the label as written
	malformed  bool   // the colon is outside the bold
	indent     int
	start, end int // lines [start, end), trailing blank lines excluded
	text       []string
}

type document struct {
	lines  []string
	items  []item
	values Values
	at     map[string][]int // 1-based lines of each known label
	// landing is the whole Landing path item, landing values included: a
	// landing skill may be named anywhere in it.
	landing string
	written []writtenLabel
	// openBlock is the 1-based line of a code block that is never closed, or 0.
	openBlock int
	// nested is the 1-based line of each scriptLabels key that only the script
	// finds. Its value holds that line's text alone.
	nested map[string]int
}

// writtenLabel is a place where b seems to label a key, whether or not the
// value there is read: the label may be misspelled or in the wrong place.
type writtenLabel struct {
	key   string
	exact bool // spelled as the key is
	line  int  // 1-based
}

var (
	labelLine = regexp.MustCompile(`^([ \t]*)(?:[-*+][ \t]+)?\*\*([^*]+?)(:\*\*|\*\*[ \t]*:)[ \t]*(.*)$`)
	landingRe = regexp.MustCompile(`\*\*(` + strings.Join(landingKeys, "|") + `):\*\*[ \t]*`)
	// anyLabel is a key's label however it is spelled: any key's at the start
	// of a line, in any kind of list, and a landing value's anywhere.
	anyLabel = regexp.MustCompile(`(?i)(?:^[ \t]*(?:(?:[-*+]|[0-9]+[.)])[ \t]+)?\*\*[ \t]*(` + strings.Join(keys, "|") +
		`)|\*\*[ \t]*(` + strings.Join(landingKeys, "|") + `))[ \t]*(:[ \t]*\*\*|\*\*[ \t]*:)`)
	// marker is the list marker of the next landing label, left at a value's end.
	marker = regexp.MustCompile(`(?:^|\n)[ \t]*(?:[-*+]|[0-9]+[.)])[ \t]*$`)
	// blockStart is a line that ends the paragraph before it: a list item,
	// heading, quote, table row, code fence or thematic break.
	blockStart = regexp.MustCompile("^[ \t]*(?:[-*+][ \t]|[0-9]+[.)][ \t]|#{1,6}(?:[ \t]|$)|>|\\||```|~~~|(?:-{3,}|\\*{3,}|_{3,})$)")
)

func parse(b []byte) *document {
	text := strings.TrimPrefix(string(b), bom)
	d := &document{lines: strings.Split(text, "\n"), values: Values{}, at: map[string][]int{}, nested: map[string]int{}}
	fences, open := codeBlocks(d.lines)
	d.openBlock = open
	cur := -1
	paragraph := false // the line before is text of the current item
	comment := false   // inside an HTML comment that began a line
	commentPad := ""   // the indentation of that line
	inItem := false    // that comment began inside the current item
	for i, line := range d.lines {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			if cur >= 0 {
				d.items[cur].text = append(d.items[cur].text, "")
			}
			paragraph = false
			continue
		}
		indent := indentOf(line)
		inside := cur >= 0 && indent > d.items[cur].indent
		if comment || !fences[i] && strings.HasPrefix(line[indent:], "<!--") {
			if !comment {
				inItem, commentPad = inside, line[:indent]
			}
			_, after, closed := strings.Cut(line, "-->")
			comment = !closed
			paragraph = false
			if inItem { // a blank line keeps the line count
				if after = strings.TrimSpace(after); after != "" {
					after = commentPad + after
				}
				d.items[cur].text = append(d.items[cur].text, after)
				d.items[cur].end = i + 1
			} else {
				cur = -1
			}
			continue
		}
		if !fences[i] {
			d.written = append(d.written, labelsIn(line, i+1)...)
		}
		label := labelLine.FindStringSubmatch(line)
		if inside || paragraph && label == nil && !blockStart.MatchString(line) {
			d.items[cur].text = append(d.items[cur].text, line)
			d.items[cur].end = i + 1
			paragraph = !fences[i]
			continue
		}
		// At or left of the current item's marker: that item is over.
		cur, paragraph = -1, false
		if label != nil && !fences[i] {
			d.items = append(d.items, item{key: label[2], malformed: label[3] != ":**", indent: indent, start: i, end: i + 1, text: []string{label[4]}})
			cur, paragraph = len(d.items)-1, true
		}
	}
	for _, it := range d.items {
		d.addItem(it)
	}
	for k, re := range scriptLabels {
		for i, line := range d.lines {
			if loc := re.FindStringIndex(line); loc != nil && len(d.at[k]) == 0 {
				d.nested[k] = i + 1
				d.values[k] = strings.TrimSpace(line[loc[1]:])
				break
			}
		}
	}
	return d
}

func labelsIn(line string, n int) []writtenLabel {
	var out []writtenLabel
	for _, m := range anyLabel.FindAllStringSubmatch(line, -1) {
		name := m[1] + m[2]
		i := slices.IndexFunc(keys, func(k string) bool { return strings.EqualFold(k, name) })
		exact := strings.HasSuffix(m[0], "**"+keys[i]+":**")
		out = append(out, writtenLabel{key: keys[i], exact: exact, line: n})
	}
	return out
}

func (d *document) addItem(it item) {
	if it.malformed || !slices.Contains(keys, it.key) {
		return
	}
	body := strings.Join(it.text, "\n")
	if it.key != LandingPath && !isLanding(it.key) {
		d.set(it.key, body, it.start+1)
		return
	}
	// The five landing values are labels inside the Landing path item's text.
	// Unindented, the first of them starts an item, which may hold the others.
	if it.key != LandingPath {
		body = "**" + it.key + ":** " + body
	} else if d.landing == "" {
		d.landing = body
	}
	at := landingRe.FindAllStringSubmatchIndex(body, -1)
	first := len(body)
	if len(at) > 0 {
		first = at[0][0]
	}
	if it.key == LandingPath {
		text := body[:first]
		if len(at) > 0 {
			text = marker.ReplaceAllString(text, "")
		}
		d.set(LandingPath, text, it.start+1)
	}
	for i, m := range at {
		text := body[m[1]:]
		if i+1 < len(at) {
			text = marker.ReplaceAllString(body[m[1]:at[i+1][0]], "")
		}
		d.set(body[m[2]:m[3]], text, it.start+1+strings.Count(body[:m[0]], "\n"))
	}
}

// set records the text after key's label, without the indentation that the
// lines below the label share.
func (d *document) set(key, text string, line int) {
	d.at[key] = append(d.at[key], line)
	if _, ok := d.values[key]; ok {
		return
	}
	first, rest, _ := strings.Cut(strings.TrimRight(text, " \t\n"), "\n")
	first = strings.TrimSpace(first)
	if first == "" {
		rest = strings.TrimLeft(rest, "\n") // blank lines
	}
	if rest != "" {
		first += "\n" + dedent(rest)
	}
	d.values[key] = first
}

// dedent removes the indentation that every line of text has.
func dedent(text string) string {
	lines := strings.Split(text, "\n")
	shared, found := "", false
	for _, l := range lines {
		pad := l[:indentOf(l)]
		if pad == l { // blank
			continue
		}
		if !found {
			shared, found = pad, true
		}
		for !strings.HasPrefix(pad, shared) {
			shared = shared[:len(shared)-1]
		}
	}
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, shared)
	}
	return strings.Join(lines, "\n")
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

// fenced marks the lines inside a fenced code block, its closing line
// included and its opening line not, by the rule `bead-loop max-agents` uses.
func fenced(lines []string) []bool {
	in := make([]bool, len(lines))
	var open byte
	size := 0
	for i, l := range lines {
		in[i] = size > 0
		s := l
		for k := 0; k < 3 && strings.HasPrefix(s, " "); k++ {
			s = s[1:]
		}
		if s == "" || (s[0] != '`' && s[0] != '~') {
			continue
		}
		run := len(s) - len(strings.TrimLeft(s, s[:1]))
		switch {
		case size == 0 && run >= 3:
			open, size = s[0], run
		case size > 0 && s[0] == open && run >= size && strings.Trim(s[run:], " \t") == "":
			size = 0
		}
	}
	return in
}

// codeBlocks marks the lines inside a fenced code block as markdown has them:
// one may open at any depth, even on a list marker's own line, and ends with
// the list item that holds it. A closing line counts as inside, an opening one
// does not. open is the 1-based line of a block the last line is still in, or 0.
func codeBlocks(lines []string) (in []bool, open int) {
	in = make([]bool, len(lines))
	items := []int{0} // the column where the text of each list item around starts
	fence := ""       // the open block's marker
	comment := false  // inside an HTML comment that began a line
	for i, line := range lines {
		s := strings.Trim(line, " \t\r")
		if s == "" {
			in[i] = fence != ""
			continue
		}
		col := column(line[:indentOf(line)], 0)
		if fence != "" && col >= items[len(items)-1] {
			in[i] = true
			mark := fenceMark.FindString(s)
			if mark == s && mark[0] == fence[0] && len(mark) >= len(fence) {
				fence = ""
			}
			continue
		}
		fence = ""
		if comment || strings.HasPrefix(s, "<!--") {
			comment = !strings.Contains(s, "-->")
			continue
		}
		for col < items[len(items)-1] {
			items = items[:len(items)-1]
		}
		for m := listMarker.FindString(s); m != ""; m = listMarker.FindString(s) {
			col = column(m, col)
			items = append(items, col)
			s = s[len(m):]
		}
		if mark := fenceMark.FindString(s); mark != "" && (mark[0] == '~' || !strings.Contains(s[len(mark):], "`")) {
			fence, open = mark, i+1
		}
	}
	if fence == "" {
		open = 0
	}
	return in, open
}

// column is where text that starts at column from ends; a tab goes to the next
// multiple of four.
func column(text string, from int) int {
	for _, c := range text {
		if c == '\t' {
			from += 3 - from%4
		}
		from++
	}
	return from
}

// Changed is the first key whose value in the file b is not the one in want, ""
// when they all agree. adopt asks it of what it is about to write or ask for.
func Changed(b []byte, want Values) string {
	got := Parse(b)
	for _, k := range keys {
		text, ok := got[k]
		if wanted, stated := want[k]; ok != stated || text != wanted {
			return k
		}
	}
	return ""
}

// Render writes v as a protocol file under header, keys in the format's order.
func Render(header string, v Values) []byte {
	return []byte(strings.TrimRight(header, "\n") + "\n\n" + strings.Join(topLevel(v, ""), "\n") + "\n")
}

// topLevel renders the list items for v; landing values go in Landing path's.
func topLevel(v Values, indent string) []string {
	var out []string
	for _, k := range keys {
		if text, ok := v[k]; ok && !isLanding(k) {
			out = append(out, labelled(indent+"- ", k, text)...)
			if k == LandingPath {
				out = append(out, landing(v, indent+"  ")...)
			}
		}
	}
	return out
}

func landing(v Values, indent string) []string {
	var out []string
	for _, k := range landingKeys {
		if text, ok := v[k]; ok {
			out = append(out, labelled(indent, k, text)...)
		}
	}
	return out
}

// labelled renders one value; continuation lines line up under the label.
func labelled(prefix, key, text string) []string {
	sep := " "
	if strings.HasPrefix(text, "\n") {
		sep = ""
	}
	lines := strings.Split(prefix+"**"+key+":**"+sep+text, "\n")
	pad := strings.ReplaceAll(prefix, "-", " ")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = pad + lines[i]
		}
	}
	return lines
}

// Paste is lines for a person to add to a protocol file, and where they go.
type Paste struct {
	Where string
	Lines []string
	at    int // the index of the line they go above
}

// Pastes lists what to add to the file b so that it labels every value of add,
// the place furthest down first, so that adding one leaves the line numbers of
// the next right. text is b with all of them added, to check that they fit.
func Pastes(b []byte, add Values) (pastes []Paste, text []byte) {
	d := parse(b)
	missing := Values{}
	for k, v := range add {
		if _, ok := d.values[k]; !ok {
			missing[k] = v
		}
	}
	if len(missing) == 0 {
		return nil, b
	}
	// Landing values go in the Landing path item. The rest go above the last
	// labelled line: a label ends any value, even one that may not be followed
	// by prose, and the lines above it are left together.
	var path, last *item
	for i := range d.items {
		it := &d.items[i]
		if it.malformed || !slices.Contains(keys, it.key) {
			continue
		}
		if it.key == LandingPath && path == nil {
			path = it
		}
		if last == nil || !isLanding(it.key) { // those belong to the item before them
			last = it
		}
	}
	if last == nil {
		end := len(strings.Split(strings.TrimRight(strings.Join(d.lines, "\n"), " \t\r\n"), "\n"))
		pastes = append(pastes, Paste{Where: "at the end of the file, after a blank line", Lines: topLevel(missing, ""), at: end})
	} else if lines := topLevel(missing, d.lines[last.start][:last.indent]); len(lines) > 0 {
		pastes = append(pastes, Paste{Where: fmt.Sprintf("directly above line %d", last.start+1), Lines: lines, at: last.start})
	}
	if path != nil {
		if lines := landing(missing, d.lines[path.start][:path.indent]+"  "); len(lines) > 0 {
			where := fmt.Sprintf("at the end of the **%s:** item that starts on line %d", LandingPath, path.start+1)
			if path.end < len(d.lines) {
				// Text right below would read on as part of what is added.
				if next := strings.TrimSpace(d.lines[path.end]); next != "" && !labelLine.MatchString(next) {
					where += ", with a blank line after them"
					lines = append(lines, "")
				}
			}
			pastes = append(pastes, Paste{Where: where, Lines: lines, at: path.end})
		}
	}
	slices.SortStableFunc(pastes, func(a, b Paste) int { return b.at - a.at })
	out := slices.Clone(d.lines)
	for _, p := range pastes {
		lines := p.Lines
		if last == nil {
			lines = append([]string{""}, lines...)
		}
		out = slices.Insert(out, p.at, lines...)
	}
	return pastes, []byte(strings.Join(out, "\n"))
}
