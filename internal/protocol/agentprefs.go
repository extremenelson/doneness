package protocol

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	prefsLabel = regexp.MustCompile(`^(?:[-*+][ \t]+)?\*\*Agent preferences:\*\*`)
	// prefsNear is a line whose first words are the label, marked up in any
	// way or followed by a colon, once a list marker is dropped.
	prefsNear  = regexp.MustCompile(`(?i)^(?:[#>*_][#>*_ \t]*agent[ \t]+preferences?|agent[ \t]+preferences?[ \t]*:)`)
	listMarker = regexp.MustCompile(`^(?:[-*+]|[0-9]+[.)])[ \t]+`)
	// prefsEnd is a line that may follow the value: a heading or a label.
	prefsEnd  = regexp.MustCompile(`^(?:#{1,6}(?:[ \t]|$)|(?:[-*+][ \t]+)?\*\*[^*]+:\*\*)`)
	ruleLine  = regexp.MustCompile(`^(?:-{3,}|\*{3,}|_{3,})$`)
	fenceMark = regexp.MustCompile("^(?:`{3,}|~{3,})")
)

// readAgentPrefs returns the text of the file's Agent preferences, "" when it
// has none. It follows `bead-loop agent-prefs`, which stops the run on
// any reading of Agent preferences that could cut the owner's text short: a
// value may be followed only by a heading, a rule or another label. It does
// not ask, as the script does, whether the line has landed on origin.
func readAgentPrefs(b []byte) (text, problem string) {
	const (
		outside = iota
		inValue
		afterBlank
	)
	bad := func(i int, why string) string {
		return fmt.Sprintf("line %d: **%s:** %s", i+1, AgentPreferences, why)
	}
	state, first, at := outside, -1, 0
	var value []string
	fence := ""      // the open fence's marker
	comment := false // inside an HTML comment
	for i, line := range strings.Split(strings.TrimPrefix(string(b), bom), "\n") {
		line = strings.TrimSuffix(line, "\r")
		s := strings.TrimLeft(line, " \t")
		indent := len(line) - len(s)
		blank := s == ""
		mark := fenceMark.FindString(s)
		ends := prefsEnd.MatchString(s) || ruleLine.MatchString(strings.NewReplacer(" ", "", "\t", "").Replace(s))

		if state == inValue {
			switch {
			case blank:
				state = afterBlank
			case indent > at && mark != "":
				return "", bad(i, "may not hold a fenced code block")
			case indent > at && strings.Contains(line, "<!--"):
				return "", bad(i, "may not hold an HTML comment")
			case indent > at:
				value = append(value, s)
				continue
			case !ends:
				return "", bad(i, "goes on in a line that is not indented under it")
			default:
				state = outside
			}
		}
		if state == afterBlank && !blank {
			if indent > at || !ends {
				return "", bad(i, "goes on after a blank line; only a heading, a rule or another label may follow it")
			}
			state = outside
		}

		if mark != "" && !comment {
			switch {
			case fence == "":
				fence = mark
			case mark[0] == fence[0] && len(mark) >= len(fence) && strings.Trim(s[len(mark):], " \t") == "":
				fence = ""
			}
			continue
		}
		if prefsNear.MatchString(listMarker.ReplaceAllString(s, "")) {
			label := prefsLabel.FindString(s)
			switch {
			case label == "":
				return "", fmt.Sprintf("line %d: write the label exactly as **%s:**", i+1, AgentPreferences)
			case fence != "":
				return "", bad(i, "is inside a code block; move it out")
			case comment:
				return "", bad(i, "is inside an HTML comment; move it out")
			case strings.Contains(line, "<!--"):
				return "", bad(i, "may not hold an HTML comment")
			case first >= 0:
				return "", fmt.Sprintf("**%s:** appears twice (lines %d, %d); keep one", AgentPreferences, first+1, i+1)
			}
			first, at, state = i, indent, inValue
			value = []string{s[len(label):]}
		}
		if fence == "" {
			comment = commentOpen(s, comment)
		}
	}
	text = strings.Trim(strings.Join(value, " "), " \t")
	switch {
	case first >= 0 && text == "":
		return "", bad(first, "has no value")
	case strings.HasSuffix(text, ":"):
		return "", bad(first, "ends in a colon, so the text it introduces is not in the value")
	}
	return text, ""
}

// commentOpen reports whether an HTML comment is open after line s, given
// whether one was open before it.
func commentOpen(s string, open bool) bool {
	for {
		mark := "<!--"
		if open {
			mark = "-->"
		}
		_, rest, found := strings.Cut(s, mark)
		if !found {
			return open
		}
		s, open = rest, !open
	}
}
