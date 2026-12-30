package protocol

import (
	"strings"
	"testing"
)

const scenariosLine = "- **Scenarios:** folder: `test/scenarios`; run: `go test ./test/scenarios/...`; environment: `./start; true`\n"

func TestReadScenarios(t *testing.T) {
	for _, tt := range []struct {
		name, file string
		want       *ScenarioSetup
	}{
		{"no file", "", nil},
		{"no line", valid, nil},
		{"environment", valid + scenariosLine,
			&ScenarioSetup{Folder: "test/scenarios", Run: "go test ./test/scenarios/...", Environment: "./start; true"}},
		{"no environment", valid + "- **Scenarios:** folder: `s/`; run: `make s`; environment: none.\n",
			&ScenarioSetup{Folder: "s", Run: "make s"}},
	} {
		got, err := ReadScenarios([]byte(tt.file))
		if err != nil || (got == nil) != (tt.want == nil) || got != nil && *got != *tt.want {
			t.Errorf("%s: %+v, %v; want %+v", tt.name, got, err, tt.want)
		}
		if tt.file != "" {
			if err := Check(File, []byte(tt.file)); err != nil {
				t.Errorf("%s: %v", tt.name, err)
			}
		}
	}
}

func TestScenariosRefused(t *testing.T) {
	const shape = "must be folder: "
	line := func(value string) string { return "- **Scenarios:** " + value + "\n" }
	for _, tt := range []struct{ name, lines, want string }{
		{"twice", scenariosLine + scenariosLine, "appears 2 times"},
		{"placeholder", line("<folder, run command and environment>"), "placeholder"},
		{"empty", line(""), "has no value"},
		{"prose", line("in `scenarios`, run with `make s`"), shape},
		{"no environment", line("folder: `s`; run: `make s`"), shape},
		{"no run command", line("folder: `s`; environment: none"), shape},
		{"blank run command", line("folder: `s`; run: ` `; environment: none"), shape},
		{"blank environment", line("folder: `s`; run: `make s`; environment: ` `"), shape},
		{"none as a command", line("folder: `s`; run: `make s`; environment: `none`"), shape},
		{"text after it", line("folder: `s`; run: `make s`; environment: none, for now"), shape},
		{"wrapped", line("folder: `s`; run: `make s`;\n  environment: none"), shape},
		{"wrapped folder", line("folder: `test/\n  s`; run: `make s`; environment: none"), shape},
		{"wrapped run command", line("folder: `s`; run: `make s\n  true`; environment: none"), shape},
		{"wrapped environment", line("folder: `s`; run: `make s`; environment: `./start\n  true`"), shape},
		{"whole repository", line("folder: `.`; run: `make s`; environment: none"), "`.` is not a folder"},
		{"absolute", line("folder: `/s`; run: `make s`; environment: none"), "`/s` is not a folder"},
		{"outside", line("folder: `../s`; run: `make s`; environment: none"), "`../s` is not a folder"},
		{"not clean", line("folder: `./s`; run: `make s`; environment: none"), "`./s` is not a folder"},
		{"glob", line("folder: `s/*`; run: `make s`; environment: none"), "`s/*` is not a folder"},
		{"misspelled", "- **scenarios:** folder: `s`; run: `make s`; environment: none\n", "write the label exactly as **Scenarios:**"},
		{"nested", "- **Notes:** x\n  - **Scenarios:** folder: `s`; run: `make s`; environment: none\n", "**Scenarios:** is not read here"},
		{"nested beside one that is read", scenariosLine + "- **Notes:** x\n  - **Scenarios:** folder: `s`; run: `make s`; environment: none\n", "**Scenarios:** is not read here"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := []byte(valid + tt.lines)
			if err := Check(File, file); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Check: %v, want %q", err, tt.want)
			}
			if tt.name == "empty" {
				return // ReadScenarios has the same problem in other words
			}
			if _, err := ReadScenarios(file); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("ReadScenarios: %v, want %q", err, tt.want)
			}
		})
	}
	// Not "no line": the repository does ask for scenarios.
	if got, err := ReadScenarios([]byte(valid + line(""))); err == nil {
		t.Errorf("empty: %+v, want an error", got)
	}
}
