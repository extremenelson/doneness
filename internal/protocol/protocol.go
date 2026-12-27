// Package protocol is the schema of a repository's agent protocol file,
// docs/agent-protocol.md: the labelled lines the landing and loop skills read
// (`- **Gate:** ...`), which of them are required, and what each may hold.
// The format is specified in docs/reference-protocol-file.md; this package
// parses, checks, layers and writes that same markdown, never another form.
package protocol

import (
	_ "embed"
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
)

// keys is every key in the order a file is written.
var keys = []string{
	Gate, Isolation, LandingPath, TargetBranch, CommitSubject, OpenMR, MRBody, PrePushAudit,
	Host, CarveOuts, CarveOutsBlock, BlockingLabels, MaxAgents, LoopAutoMerge, RoutinePaths,
	CarveOutPaths, Pools, ClaimTool, AgentPreferences, IssueSync, CloseContract, HarnessVersion,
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
	// bullet is the marker of the next nested bullet, left at a value's end.
	bullet = regexp.MustCompile(`(?:^|\n)[ \t]*[-*+][ \t]*$`)
	// blockStart is a line that ends the paragraph before it: a list item,
	// heading, quote, table row, code fence or thematic break.
	blockStart = regexp.MustCompile("^[ \t]*(?:[-*+][ \t]|[0-9]+[.)][ \t]|#{1,6}(?:[ \t]|$)|>|\\||```|~~~|(?:-{3,}|\\*{3,}|_{3,})$)")
)

func parse(b []byte) *document {
	text := strings.TrimPrefix(string(b), bom)
	d := &document{lines: strings.Split(text, "\n"), values: Values{}, at: map[string][]int{}, nested: map[string]int{}}
	fences := fenced(strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n"))
	cur := -1
	paragraph := false // the line before is text of the current item
	comment := false   // inside an HTML comment that began a line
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
				inItem = inside
			}
			comment = !strings.Contains(line, "-->")
			paragraph = false
			if inItem { // a blank line keeps the line count
				d.items[cur].text = append(d.items[cur].text, "")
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
	body := it.body()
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
		d.set(LandingPath, body[:first], it.start+1)
	}
	for i, m := range at {
		end := len(body)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		d.set(body[m[2]:m[3]], body[m[1]:end], it.start+1+strings.Count(body[:m[0]], "\n"))
	}
}

func (d *document) set(key, value string, line int) {
	d.at[key] = append(d.at[key], line)
	if _, ok := d.values[key]; !ok {
		value = bullet.ReplaceAllString(value, "")
		text := strings.TrimSpace(value)
		if before, _, _ := strings.Cut(value, text); strings.Contains(before, "\n") {
			text = "\n" + text
		}
		d.values[key] = text
	}
}

// body is the item's text without the indentation its continuation lines share.
func (it item) body() string {
	shared := -1
	for _, l := range it.text[1:] {
		if n := indentOf(l); l != "" && (shared < 0 || n < shared) {
			shared = n
		}
	}
	out := []string{it.text[0]}
	for _, l := range it.text[1:] {
		if l != "" {
			l = l[shared:]
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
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

// Render writes v as a protocol file under header, keys in the format's order.
func Render(header string, v Values) []byte {
	return []byte(strings.TrimRight(header, "\n") + "\n\n" + strings.Join(topLevel(v), "\n") + "\n")
}

// topLevel renders the list items for v; landing values go in Landing path's.
func topLevel(v Values) []string {
	var out []string
	for _, k := range keys {
		if text, ok := v[k]; ok && !isLanding(k) {
			out = append(out, labelled("- ", k, text)...)
			if k == LandingPath {
				out = append(out, landing(v, "  ")...)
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
	pad := strings.Repeat(" ", len(prefix))
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = pad + lines[i]
		}
	}
	return lines
}

// Fill adds the values of add that the file b does not label, and changes no
// line b already has: landing values at the end of the Landing path item, Agent
// preferences before the last item, since only a label, a heading or a rule may
// follow it, and the rest after the last item.
func Fill(b []byte, add Values) []byte {
	d := parse(b)
	missing := Values{}
	for k, v := range add {
		if _, ok := d.values[k]; !ok {
			missing[k] = v
		}
	}
	if len(missing) == 0 {
		return b
	}
	lines := slices.Clone(d.lines)
	end := 0 // where the last known item ends
	landingAt, landingIndent := -1, 0
	prefsAt, prefsIndent := -1, 0
	for _, it := range d.items {
		if it.malformed || !slices.Contains(keys, it.key) {
			continue
		}
		end = max(end, it.end)
		if it.key == LandingPath && landingAt < 0 {
			landingAt, landingIndent = it.end, it.indent
		}
		if !isLanding(it.key) { // those belong to the item before them
			prefsAt, prefsIndent = it.start, it.indent
		}
	}
	var prefs []string
	if text, ok := missing[AgentPreferences]; ok && prefsAt >= 0 {
		prefs = labelled(strings.Repeat(" ", prefsIndent)+"- ", AgentPreferences, text)
		delete(missing, AgentPreferences)
	}
	tail := topLevel(missing)
	if end == 0 {
		end = len(strings.Split(strings.TrimRight(strings.Join(lines, "\n"), " \t\r\n"), "\n"))
		tail = append([]string{""}, tail...)
	}
	eol := ""
	if strings.HasSuffix(d.lines[0], "\r") {
		eol = "\r"
	}
	insert := func(at int, add []string) {
		if len(add) == 0 {
			return
		}
		for i := range add {
			add[i] += eol
		}
		if at == len(lines) { // no newline ended the file
			lines[at-1] += eol
			add = append(add, "")
		}
		lines = slices.Insert(lines, at, add...)
	}
	// The later position first, so the earlier ones stay right.
	insert(end, tail)
	if prefsAt >= landingAt {
		insert(prefsAt, prefs)
	}
	if landingAt >= 0 {
		insert(landingAt, landing(missing, strings.Repeat(" ", landingIndent+2)))
	}
	if prefsAt < landingAt {
		insert(prefsAt, prefs)
	}
	out := strings.Join(lines, "\n")
	if strings.HasPrefix(string(b), bom) {
		out = bom + out
	}
	return []byte(out)
}
