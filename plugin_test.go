package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const pluginRoot = "plugins/doneness"

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() != ".DS_Store" { // Finder leaves these; .gitignore hides them
			names = append(names, e.Name())
		}
	}
	return names
}

// The marketplace entry and the manifest must agree on the name: users install
// by the first, and Claude Code namespaces the skills under the second.
func TestPluginManifests(t *testing.T) {
	market := readJSON(t, ".claude-plugin/marketplace.json")
	if market["name"] != "doneness" {
		t.Errorf("marketplace name = %v, want doneness: the README installs doneness@doneness", market["name"])
	}
	plugins, _ := market["plugins"].([]any)
	if len(plugins) != 1 {
		t.Fatalf("marketplace lists %d plugins, want 1", len(plugins))
	}
	entry, _ := plugins[0].(map[string]any)
	if got, want := entry["source"], "./"+pluginRoot; got != want {
		t.Errorf("entry source = %v, want %v", got, want)
	}
	manifest := readJSON(t, pluginRoot+"/.claude-plugin/plugin.json")
	if entry["name"] != "doneness" || manifest["name"] != "doneness" {
		t.Errorf("names differ or changed: entry %v, manifest %v", entry["name"], manifest["name"])
	}
	// Claude Code silently prefers the manifest's version over the entry's.
	if _, ok := entry["version"]; ok {
		t.Error("the marketplace entry sets a version; keep it in plugin.json only")
	}
	if v, _ := manifest["version"].(string); v == "" {
		t.Error("plugin.json has no version")
	}
}

// Every skill in skills/ ships in the plugin, and so do the files a skill
// reaches as ../../docs/ from its own directory.
func TestPluginShipsEverySkill(t *testing.T) {
	want := []string{"bead-loop", "bead-prep", "land-mr", "prove-it", "task-brief", "write-scenarios"}
	if got := dirNames(t, "skills"); !slices.Equal(got, want) {
		t.Errorf("skills/ holds %v, want %v: update the README's list too", got, want)
	}
	if got := dirNames(t, pluginRoot+"/skills"); !slices.Equal(got, want) {
		t.Errorf("the plugin ships %v, want %v", got, want)
	}
	for _, name := range want {
		if _, err := os.Stat(filepath.Join(pluginRoot, "skills", name, "SKILL.md")); err != nil {
			t.Error(err)
		}
	}
	// The two references link to agent-protocol.md beside them.
	for _, doc := range []string{"agent-protocol.md", "reference-agent-dispatch.md", "reference-protocol-file.md"} {
		if _, err := os.Stat(filepath.Join(pluginRoot, "docs", doc)); err != nil {
			t.Error(err)
		}
	}
}

// The skill starts the writer by the definition's name, and the writer refuses a
// brief that names another contract. The skill stops on a report in a form it does
// not know. So the two files must agree on all of these.
func TestScenarioWriterDefinition(t *testing.T) {
	skill := readFile(t, "skills/write-scenarios/SKILL.md")
	agent := readFile(t, "skills/write-scenarios/agents/scenario-writer.md")
	parts := strings.SplitN(agent, "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		t.Fatal("the agent definition has no frontmatter")
	}
	for _, want := range []string{"name: scenario-writer\n", "isolation: worktree\n"} {
		if !strings.Contains(parts[1], want) {
			t.Errorf("the agent's frontmatter lacks %q", want)
		}
	}
	if !strings.Contains(skill, "`subagent_type: \"scenario-writer\"`") {
		t.Error("SKILL.md does not start the agent by its name")
	}
	_, rest, _ := strings.Cut(parts[2], "Contract of these rules: ")
	contract, _, _ := strings.Cut(rest, "\n")
	if contract == "" || !strings.Contains(skill, "\nContract: "+contract+"\n") {
		t.Errorf("the rules carry contract %q, and the brief in SKILL.md names another", contract)
	}
	if !strings.Contains(agent, "\n# Scenario writer rules\n") || !strings.Contains(skill, `headed "Scenario writer rules"`) {
		t.Error("the brief and the rules disagree on the rules' heading")
	}
	for _, form := range []string{
		"```text\nscenario commit: <full SHA>\n- covers: <criterion, in the bead's words>: <file>, <scenario name>\n- not covered: <criterion>: <why>\n```",
		"```text\nno scenarios: <reason>\n```",
		"```text\nstopped: <reason>\n```",
		"`stopped: dispute declined, for the owner to decide:",
	} {
		if !strings.Contains(skill, form) || !strings.Contains(agent, form) {
			t.Errorf("SKILL.md and the agent's rules do not both hold the report form %q", form)
		}
	}
}

// land-mr finds the recorded commit in the comment write-scenarios adds to the bead,
// and gives back a dispute in the parts that its revision mode needs. In a form that
// only one of them knows, a record would read as none.
func TestLandMRReadsScenarioRecord(t *testing.T) {
	land := readFile(t, "skills/land-mr/SKILL.md")
	write := readFile(t, "skills/write-scenarios/SKILL.md")
	for _, form := range []string{
		"`Acceptance scenarios:`",
		"`Acceptance scenarios, revised:`",
		"scenario commit: <full SHA>",
		"no scenarios: <reason>",
		"stopped: <reason>",
		"names the scenario, the criterion it tests, and why the scenario is wrong",
	} {
		for name, text := range map[string]string{"land-mr": land, "write-scenarios": write} {
			if !strings.Contains(strings.Join(strings.Fields(text), " "), form) {
				t.Errorf("%s does not hold the form %q", name, form)
			}
		}
	}
	// What `doneness scenarios` prints for a pass (scenarios_cmd.go).
	if !strings.Contains(land, "`scenarios: passed:`") {
		t.Error("land-mr does not name the result line that is a pass")
	}
}

// A repository that ran `doneness adopt` already wires the Stop hook in its own
// settings, so a hook here would run the gate twice. A bin/ would put the
// author's helper scripts on the PATH of every session.
func TestPluginShipsNoHooksOrBin(t *testing.T) {
	want := []string{".claude-plugin", "commands", "docs", "skills"}
	if got := dirNames(t, pluginRoot); !slices.Equal(got, want) {
		t.Errorf("%s holds %v, want %v", pluginRoot, got, want)
	}
	if _, ok := readJSON(t, pluginRoot+"/.claude-plugin/plugin.json")["hooks"]; ok {
		t.Error("plugin.json declares hooks")
	}
}

// The plugin finds doneness on PATH, and its command says how to install it
// when it is not there.
func TestPluginCommandHandlesMissingBinary(t *testing.T) {
	data, err := os.ReadFile(pluginRoot + "/commands/check.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"command -v doneness", "go install github.com/extremenelson/doneness@latest"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("commands/check.md does not mention %q", want)
		}
	}
}
