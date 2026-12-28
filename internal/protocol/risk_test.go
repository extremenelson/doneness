package protocol

import (
	"slices"
	"strings"
	"testing"
)

const riskLine = "- **Risk paths:** docs/tests: `docs/*` `*_test.go`; internal: `internal/*`; schema: `*.sql`; " +
	"auth: `internal/auth/*`; infra: `.github/*` `Makefile`\n"

func riskMap(t *testing.T, file string) RiskMap {
	t.Helper()
	m, err := ReadRiskMap([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAssess(t *testing.T) {
	m := riskMap(t, valid+riskLine)
	for _, tt := range []struct {
		name  string
		paths []string
		want  Risk
	}{
		{"one level", []string{"docs/a.md", "docs/b/c.md"},
			Risk{"docs/tests", []string{"docs/a.md", "docs/b/c.md"}, "docs/tests", []string{"docs/a.md", "docs/b/c.md"}}},
		{"the highest file wins", []string{"Makefile", "docs/a.md", "internal/x.go"},
			Risk{"infra", []string{"Makefile"}, "infra", []string{"Makefile"}}},
		{"the highest level of one file wins", []string{"internal/auth/x_test.go"},
			Risk{"auth", []string{"internal/auth/x_test.go"}, "auth", []string{"internal/auth/x_test.go"}}},
		{"one unmatched file", []string{"db/1.sql", "docs/a.md", "main.go"},
			Risk{Unclassified, []string{"main.go"}, "schema", []string{"db/1.sql"}}},
		{"nothing matched", []string{"main.go"},
			Risk{Unclassified, []string{"main.go"}, "", []string{}}},
		{"no files", nil, Risk{Unclassified, []string{}, "", []string{}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := m.Assess(tt.paths)
			if got.Level != tt.want.Level || got.HighestMatched != tt.want.HighestMatched ||
				!slices.Equal(got.DecidedBy, tt.want.DecidedBy) || !slices.Equal(got.HighestMatchedFiles, tt.want.HighestMatchedFiles) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// No line is no map, in a file or without one.
func TestAssessWithoutAMap(t *testing.T) {
	for _, file := range []string{"", valid} {
		if got := riskMap(t, file).Assess([]string{"docs/a.md"}); got.Level != Unclassified || got.HighestMatched != "" {
			t.Errorf("got %+v", got)
		}
	}
}

// Globs are shell `case` patterns on the whole path.
func TestRiskGlobs(t *testing.T) {
	for _, tt := range []struct {
		glob, path string
		want       bool
	}{
		{"docs/*", "docs/a/b.md", true}, // * crosses /
		{"docs/*", "x/docs/a.md", false},
		{"*.md", "a/b.md", true},
		{"a.go", "abgo", false},
		{"a+b", "a+b", true},
		{"?.go", "a.go", true},
		{"?.go", "ab.go", false},
		{"[ab].go", "b.go", true},
		{"[!ab].go", "b.go", false},
		{"[!ab].go", "c.go", true},
		{"[^ab].go", "b.go", false},
		{"[^ab].go", "c.go", true},
		{"[]x]", "]", true},
		{"[[:digit:]]*.sql", "1/a.sql", true},
		{"[[:digit:]]*.sql", "a.sql", false},
		{"[a", "[a", true}, // never closed, so not a class
		{`a\*`, "a*", true},
		{`a\*`, "ab", false},
		{`[.\-_]`, "-", true}, // an escaped - is no range
		{`[.\-_]`, "A", false},
		{"infra/*", "Infra/x", false},
		{"[!A-Z]", "a", true},
		{"*", "café", false}, // a path that git quotes
		{"*", "a\nb", false},
		{"*", `a"b`, false},
		{"*", `a\b`, false},
		{"*", "a b", true},
	} {
		m := riskMap(t, "- **Risk paths:** auth: `"+tt.glob+"`\n")
		if got := m.Assess([]string{tt.path}).Level == "auth"; got != tt.want {
			t.Errorf("%q matches %q: %v, want %v", tt.glob, tt.path, got, tt.want)
		}
	}
}

// A path that differs from a mapped one only in letter case is the same file on
// some systems, so it has the higher level. That never makes up for a gap.
func TestRiskLetterCase(t *testing.T) {
	m := riskMap(t, "- **Risk paths:** docs/tests: `*_test.go`; internal: `internal/*`; auth: `internal/auth/*`\n")
	for path, want := range map[string]string{
		"internal/Auth/x.go": "auth", "internal/x.go": "internal", "main_TEST.go": Unclassified,
	} {
		if got := m.Assess([]string{path}).Level; got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

// A label that is not read is reported, alone or beside one that is: its map
// could hold the higher level.
func TestRiskPathsLabel(t *testing.T) {
	for _, tt := range []struct{ line, want string }{
		{"- **Risk Paths:** auth: `a`\n", "write the label exactly as **Risk paths:**"},
		{"- **Risk paths**: auth: `a`\n", "write the label exactly as **Risk paths:**"},
		{"- **Notes:** x\n  - **Risk paths:** auth: `a`\n", "**Risk paths:** is not read here"},
	} {
		for _, file := range []string{valid + tt.line, valid + riskLine + tt.line} {
			_, readErr := ReadRiskMap([]byte(file))
			for _, err := range []error{Check(File, []byte(file)), readErr} {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%q: got %v, want %q", strings.TrimPrefix(file, valid), err, tt.want)
				}
			}
		}
	}
}

func TestCheckRiskPaths(t *testing.T) {
	for _, tt := range []struct{ name, value, want string }{
		{"every level", strings.TrimPrefix(strings.TrimSpace(riskLine), "- **Risk paths:** "), ""},
		{"levels in another order, with commas", "auth: `a/*`, `b/*`, docs/tests: `docs/*`;", ""},
		{"no space after the colon", "auth:`a/*`", ""},
		{"placeholder", "<globs by level>", "placeholder"},
		{"no globs", "none", "at least one glob"},
		{"globs on the next line", "auth: `a`\n  infra: `b`", "label's own line"},
		{"two globs in one", "auth: `a b`", "is not one glob"},
		{"glob before a level", "`a`; auth: `b`", "`a` comes before any level"},
		{"unknown level", "docs/tests: `a`; infrastructure: `b`", `"infrastructure" is not a risk level; the levels are docs/tests, internal, schema, auth, infra`},
		{"level case", "Auth: `a`", `"Auth" is not a risk level`},
		{"level without its colon", "schema: `a`, auth `b`", `"auth" is neither`},
		{"level spaced from its colon", "schema: `a`; auth : `b`", `"auth" is neither`},
		{"level after its glob", "docs/tests: `a`; `b` (auth)", `"(auth)" is neither`},
		{"level after a label", "docs/tests:auth `b`", `"docs/tests:auth" is neither`},
		{"prose", "docs/tests: `a` and `b`", `"and" is neither`},
		{"glob without backticks", "internal: `a`; auth: `b` go.mod", `"go.mod" is neither`},
		{"last backtick missing", "internal: `a`; auth: `b` `c", "\"`c\" is neither"},
		{"level on the next line", "internal: `a`\n  auth: b", `"b" is neither`},
		{"glob in a comment", "docs/tests: `a` <!-- `b` moved -->", `"<!--" is neither`},
		{"level without globs", "auth: docs/tests: `b`", "auth: has no glob in backticks"},
		{"last level without globs", "docs/tests: `b`; auth:", "auth: has no glob in backticks"},
		{"glob from the file system's root", "auth: `/auth/*`", "`/auth/*` matches no path"},
		{"glob from the current directory", "auth: `./auth/*`", "`./auth/*` matches no path"},
		{"directory", "auth: `auth/`", "`auth/` matches no path"},
		{"bad class", "auth: `[z-a]`", "`[z-a]` is not a valid glob"},
		{"glob that no path can match", "auth: `café/*`", "outside printable ASCII"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := []byte(valid + "- **Risk paths:** " + tt.value + "\n")
			_, readErr := ReadRiskMap(file)
			for _, err := range []error{Check(File, file), readErr} {
				if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
					t.Errorf("got %v, want %q", err, tt.want)
				}
			}
		})
	}
	// A second map would be ignored, and could hold the higher level.
	if _, err := ReadRiskMap([]byte(riskLine + riskLine)); err == nil || !strings.Contains(err.Error(), "appears 2 times (lines 1, 2)") {
		t.Errorf("two lines: %v", err)
	}
}
