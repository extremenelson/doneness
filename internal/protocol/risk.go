package protocol

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// RiskLevels is every level a Risk paths line may give globs for, lowest first.
var RiskLevels = []string{"docs/tests", "internal", "schema", "auth", "infra"}

// Unclassified is the level of a change that the map does not wholly cover, or
// that touches no file.
const Unclassified = "unclassified"

// Risk is the risk level of a set of changed files, and the files behind it.
type Risk struct {
	Level string `json:"level"`
	// DecidedBy is the files at Level: for Unclassified, those no level matches.
	DecidedBy []string `json:"decided_by"`
	// HighestMatched is the highest level any file matches, "" when none does.
	HighestMatched      string   `json:"highest_matched"`
	HighestMatchedFiles []string `json:"highest_matched_files"`
}

// RiskMap maps paths to risk levels, as a Risk paths line does.
type RiskMap []riskRule

type riskRule struct {
	level         int            // an index of RiskLevels
	exact, folded *regexp.Regexp // the glob, as written and with letter case ignored
}

// ReadRiskMap returns the map in the protocol file b, empty when it has none.
func ReadRiskMap(b []byte) (RiskMap, error) {
	d := parse(b)
	at, v := d.at[RiskPaths], d.values[RiskPaths]
	for _, w := range d.written {
		if w.key == RiskPaths && !d.reads(w) {
			return nil, &Error{Path: File, Problems: []string{notRead(w)}}
		}
	}
	if len(at) == 0 {
		return nil, nil
	}
	problem := ""
	if len(at) > 1 {
		problem = fmt.Sprintf("appears %d times (lines %s); keep one", len(at), joinInts(at))
	} else {
		problem = valueProblem(RiskPaths, v, d.values, "")
	}
	if problem != "" {
		return nil, &Error{Path: File, Problems: []string{fmt.Sprintf("**%s:** %s", RiskPaths, problem)}}
	}
	m, _ := parseRiskMap(v)
	return m, nil
}

// Assess gives the highest level that any of paths matches, or Unclassified
// when one of them matches none, or there are none.
func (m RiskMap) Assess(paths []string) Risk {
	byLevel := make([][]string, len(RiskLevels))
	unmatched := []string{}
	highest := -1
	for _, p := range paths {
		level := m.level(p)
		if level < 0 {
			unmatched = append(unmatched, p)
			continue
		}
		byLevel[level] = append(byLevel[level], p)
		highest = max(highest, level)
	}
	r := Risk{Level: Unclassified, DecidedBy: unmatched, HighestMatchedFiles: []string{}}
	if highest >= 0 {
		r.HighestMatched, r.HighestMatchedFiles = RiskLevels[highest], byLevel[highest]
		if len(unmatched) == 0 {
			r.Level, r.DecidedBy = r.HighestMatched, r.HighestMatchedFiles
		}
	}
	return r
}

// level is the highest level that path matches, or -1. A path that git would
// quote matches none, as for Routine paths and Carve-out paths.
func (m RiskMap) level(path string) int {
	if strings.ContainsFunc(path, func(r rune) bool { return !printable(r) || r == '"' || r == '\\' }) {
		return -1
	}
	exact, folded := -1, -1
	for _, rule := range m {
		if rule.exact.MatchString(path) {
			exact = max(exact, rule.level)
		}
		if rule.folded.MatchString(path) {
			folded = max(folded, rule.level)
		}
	}
	// Some systems keep one file for both spellings of a path, so a match that
	// ignores letter case can raise the level. It cannot fill a gap in the map.
	if exact < 0 {
		return -1
	}
	return max(exact, folded)
}

func printable(r rune) bool { return r >= ' ' && r <= '~' }

// parseRiskMap reads a Risk paths value that globsProblem accepts: each level's
// name and a colon, then its globs. Nothing else may stand there, prose
// included: it could be a level or a glob written wrongly, whose globs would
// count for another level, or be dropped, and the risk read too low.
func parseRiskMap(v string) (m RiskMap, problem string) {
	level, globs := -1, 0 // the current level, and how many globs it has
	noGlobs := func() string {
		if level >= 0 && globs == 0 {
			return RiskLevels[level] + ": has no glob in backticks"
		}
		return ""
	}
	// readText takes the text before a glob, or after the last one.
	readText := func(text string) string {
		words := strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == ';' || r == ',' })
		for _, w := range words {
			name, ok := strings.CutSuffix(w, ":")
			if !ok {
				return fmt.Sprintf("%q is neither a level with its colon nor a glob in backticks", w)
			}
			if p := noGlobs(); p != "" {
				return p
			}
			level, globs = slices.Index(RiskLevels, name), 0
			if level < 0 {
				return fmt.Sprintf("%q is not a risk level; the levels are %s", name, strings.Join(RiskLevels, ", "))
			}
		}
		return ""
	}
	end := 0
	for _, at := range spanRe.FindAllStringSubmatchIndex(v, -1) {
		text, glob := v[end:at[0]], v[at[2]:at[3]]
		end = at[1]
		if p := readText(text); p != "" {
			return nil, p
		}
		if level < 0 {
			return nil, fmt.Sprintf("`%s` comes before any level; write one first, such as `auth: `", glob)
		}
		if strings.ContainsFunc(glob, func(r rune) bool { return !printable(r) }) {
			return nil, fmt.Sprintf("`%s` holds a character outside printable ASCII, and no glob matches such a path", glob)
		}
		if strings.HasPrefix(glob, "/") || strings.HasPrefix(glob, "./") || strings.HasSuffix(glob, "/") {
			return nil, fmt.Sprintf("`%s` matches no path; write it from the repository's root, and a directory as `docs/*`", glob)
		}
		pattern := `\A` + globPattern(glob) + `\z`
		exact, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Sprintf("`%s` is not a valid glob: %v", glob, err)
		}
		m = append(m, riskRule{level: level, exact: exact, folded: regexp.MustCompile(`(?i)` + pattern)})
		globs++
	}
	if p := readText(v[end:]); p != "" {
		return nil, p
	}
	return m, noGlobs()
}

// globPattern is the regular expression for a shell `case` pattern, in which *
// crosses /.
func globPattern(glob string) string {
	var b strings.Builder
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; {
		case c == '*':
			b.WriteString(".*")
		case c == '?':
			b.WriteString(".")
		case c == '\\' && i+1 < len(glob):
			i++
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		case c == '[':
			class, size := bracket(glob[i:])
			b.WriteString(class)
			i += size - 1
		default:
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	return b.String()
}

// bracket is the regular expression for the bracket expression that glob starts
// with, and its length in glob. A [ that is never closed stands for itself.
func bracket(glob string) (class string, size int) {
	i := 1
	class = "["
	if i < len(glob) && (glob[i] == '!' || glob[i] == '^') {
		class += "^"
		i++
	}
	for first := i; i < len(glob); i++ {
		switch c := glob[i]; {
		case c == ']' && i > first:
			return class + "]", i + 1
		case c == '-':
			class += "-"
		case c == '\\' && i+1 < len(glob):
			i++
			if glob[i] == '-' { // QuoteMeta leaves it, and it would make a range
				class += `\`
			}
			class += regexp.QuoteMeta(glob[i : i+1])
		default:
			if named := namedClass.FindString(glob[i:]); named != "" {
				class += named
				i += len(named) - 1
				continue
			}
			class += regexp.QuoteMeta(glob[i : i+1])
		}
	}
	return `\[`, 1
}

var namedClass = regexp.MustCompile(`^\[:[a-z]+:\]`)
