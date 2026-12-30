package protocol

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ScenarioSetup is what a Scenarios line gives.
type ScenarioSetup struct {
	Folder      string // from the repository's root, without a trailing slash
	Run         string // the shell command that runs the scenarios
	Environment string // the shell command that starts what they run against, or ""
}

var scenariosRe = regexp.MustCompile("^folder:[ \t]*`([^`\r\n]+)`;[ \t]*run:[ \t]*`([^`\r\n]+)`;[ \t]*environment:[ \t]*(?:`([^`\r\n]+)`|none)\\.?$")

// ReadScenarios returns what the Scenarios line of the protocol file b gives,
// nil when it has none.
func ReadScenarios(b []byte) (*ScenarioSetup, error) {
	v, err := only(b, Scenarios)
	if err != nil || v == "" { // a line with no value is an error
		return nil, err
	}
	s, _ := parseScenarios(v)
	return s, nil
}

// parseScenarios reads a Scenarios value. Nothing else may stand on the line, so
// that a part written wrongly is refused and not dropped.
func parseScenarios(v string) (s *ScenarioSetup, problem string) {
	m := scenariosRe.FindStringSubmatch(v)
	if m == nil || strings.TrimSpace(m[2]) == "" || m[3] != "" && strings.TrimSpace(m[3]) == "" || m[3] == "none" {
		return nil, "must be folder: `<path>`; run: `<command>`; environment: `<start command>`, or environment: none, all on the label's own line"
	}
	folder := strings.TrimSuffix(m[1], "/")
	if folder != path.Clean(folder) || folder == "." || folder == ".." || strings.HasPrefix(folder, "../") || path.IsAbs(folder) ||
		strings.ContainsAny(folder, `*?[]<>\`) || strings.TrimSpace(folder) != folder {
		return nil, fmt.Sprintf("`%s` is not a folder; write its path from the repository's root, such as `test/scenarios`", m[1])
	}
	return &ScenarioSetup{Folder: folder, Run: m[2], Environment: m[3]}, ""
}
