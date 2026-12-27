package protocol

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// valid is a complete file for a GitHub repository.
const valid = "# Agent protocol: x\n\nFormat `v:3`.\n\n" +
	"- **Gate:** `make check`\n" +
	"- **Landing path:** a branch and a PR; no auto-merge. `/land-mr`.\n" +
	"  **Target branch:** `main`.\n" +
	"  **Commit subject:** the bead ID at the end,\n" +
	"  in parentheses.\n" +
	"  **Open the MR with:** a push and then `gh pr create`.\n" +
	"  **MR body:** nothing required.\n" +
	"  **Pre-push audit:** none.\n" +
	"- **Host:** github\n" +
	"- **Carve-outs:** none.\n" +
	"- **Max agents:** 2, the gate is heavy\n" +
	"- **Close contract:** the post-merge sweep closes it.\n"

func readRepoFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParse(t *testing.T) {
	v := Parse([]byte(valid))
	for k, want := range map[string]string{
		Gate:          "`make check`",
		LandingPath:   "a branch and a PR; no auto-merge. `/land-mr`.",
		TargetBranch:  "`main`.",
		CommitSubject: "the bead ID at the end,\nin parentheses.",
		PrePushAudit:  "none.",
		Host:          "github",
	} {
		if v[k] != want {
			t.Errorf("%s = %q, want %q", k, v[k], want)
		}
	}
	if v.Branch() != "main" || v.HostName() != "github" {
		t.Errorf("Branch, HostName = %q, %q", v.Branch(), v.HostName())
	}
	if _, ok := v[Isolation]; ok {
		t.Error("a key the file leaves out has a value")
	}
}

// The files in use today must stay valid.
func TestThisRepositorysFileIsValid(t *testing.T) {
	if err := CheckFile(filepath.Join("..", "..")); err != nil {
		t.Error(err)
	}
	if err := CheckFile(t.TempDir()); err != nil {
		t.Errorf("a repository with no protocol file: %v", err)
	}
}

func TestDefaultsMatchTheReference(t *testing.T) {
	if !bytes.Contains(readRepoFile(t, "docs/reference-protocol-file.md"), append([]byte("```markdown\n"), append(defaultFile, "```\n"...)...)) {
		t.Error("default.md differs from the default protocol block in docs/reference-protocol-file.md")
	}
}

func TestCheck(t *testing.T) {
	line := func(prefix string) string { // the line of valid that starts with prefix
		for _, l := range strings.SplitAfter(valid, "\n") {
			if strings.HasPrefix(l, prefix) {
				return l
			}
		}
		t.Fatalf("no line %q", prefix)
		return ""
	}
	replace := func(prefix, with string) string { return strings.Replace(valid, line(prefix), with, 1) }
	gitlab := func(target string) string {
		f := strings.Replace(valid, "**Host:** github", "**Host:** gitlab", 1)
		return strings.Replace(f, "a push and then `gh pr create`", "push options, `-o merge_request.create -o merge_request.target="+target+"`", 1)
	}
	landing := "- **Landing path:** direct, with `/ship-it`.\n- **Close contract:** x\n"
	routine := "- **Loop auto-merge:** routine `scripts/arm.sh <n> <head-sha>`\n"
	paths := "- **Routine paths:** `docs/*` and prose\n- **Carve-out paths:** `ci/*` `x`\n"

	tests := []struct {
		name, file string
		want       string // "" for valid
	}{
		{"valid", valid, ""},
		{"CRLF", strings.ReplaceAll(valid, "\n", "\r\n"), ""},
		{"byte-order mark", bom + valid, ""},
		{"no version stated", strings.Replace(valid, "Format `v:3`.", "", 1), ""},
		{"older version", strings.Replace(valid, "v:3", "v:1", 1), ""},
		{"newer version", strings.Replace(valid, "v:3", "v:5", 1), "format v:5, but this doneness knows up to v:4"},
		{"current version", strings.Replace(valid, "v:3", "v:4", 1), ""},
		{"agent preferences", valid + "- **Agent preferences:** Fix small findings here;\n  file the rest.\n", ""},
		{"agent preferences cut short", valid + "- **Agent preferences:** Never touch these:\n", "ends in a colon"},
		{"agent preferences misspelled", valid + "- **Agent Preferences:** Be brief.\n", "write the label exactly as **Agent preferences:**"},
		{"agent preferences placeholder", valid + "- **Agent preferences:** <standing text for\n  every agent>\n", "line 17: **Agent preferences:** still holds the template's placeholder"},
		{"agent preferences placeholder, nested", valid + "- **Loop:** x\n  - **Agent preferences:** <standing text for\n    every agent>\n", "line 18: **Agent preferences:** still holds the template's placeholder"},
		{"globs below the label", valid + "- **Routine paths:**\n  `docs/*`\n", "every glob must be on the label's own line"},
		{"branch below the label", replace("  **Target", "  **Target branch:**\n  `main`\n"), ""},
		{"empty file", "", "missing **Landing path:** (/bead-loop and /land-mr stop without it)"},
		{"missing gate", replace("- **Gate", ""), "missing **Gate:** (/land-mr stops without it)"},
		{"missing landing value", replace("  **MR body", ""), "missing **MR body:** (/land-mr stops without it)"},
		{"missing close contract", replace("- **Close", ""), "missing **Close contract:**"},
		{"another landing skill needs no /land-mr values", landing, ""},
		{"a path is not a landing skill", strings.Replace(landing, "/ship-it", "/usr/bin/x", 1), "missing **Gate:**"},
		{"empty value", replace("- **Gate", "- **Gate:**\n"), "line 5: **Gate:** has no value"},
		{"value on the next line", replace("- **Gate", "- **Gate:**\n  `make check`\n"), ""},
		{"value in a code block", replace("- **Gate", "- **Gate:**\n  ```sh\n  make check\n  ```\n"), ""},
		{"code block left open", replace("- **Close", "- **Close contract:**\n  ```\n  bd close\n"), "**Close contract:** opens a code block that it does not close"},
		{"code block cut by an unindented line", replace("- **Close", "- **Close contract:**\n  ```\n  bd\nclose\n  ```\n"), "**Close contract:** opens a code block that it does not close"},
		{"code block in a nested step", replace("- **Close", "- **Close contract:** steps:\n  - ```sh\n    bd close\n    ```\n  - then push\n") + "- **Claim tool:** git\n", "must be bops or bd"},
		{"code blocks in numbered steps", "1. ```sh\n   npm ci\n   ```\n\n" + replace("- **Max", "") + "- **Claim tool:** git\n1. ```sh\n   make clean\n   ```\n", "must be bops or bd"},
		{"code block left open in another item", "- **Notes:**\n  ```\n  x\n" + replace("- **Max", "- **Claim tool:** git\n"), "must be bops or bd"},
		{"code block left open for good", valid + "\n```\n- **Claim tool:** bd\n", "line 18: opens a code block that is never closed"},
		{"code fence in a comment", "<!--\n```\n-->\n" + valid + "- **Claim tool:** git\n", "must be bops or bd"},
		{"three backticks inside a line", replace("- **Close", "- **Close contract:** see\n  ```bd close``` for it.\n") + "- **Claim tool:** git\n", "must be bops or bd"},
		{"template placeholder", replace("- **Gate", "- **Gate:** <the commands>\n"), "placeholder <the commands>"},
		{"duplicate", valid + "- **Gate:** other\n", "**Gate:** appears 2 times (lines 5, 17)"},
		{"label case", replace("- **Gate", "- **gate:** x\n"), "line 5: write the label exactly as **Gate:**"},
		{"colon outside the bold", replace("- **Gate", "- **Gate**: x\n"), "line 5: write the label exactly as **Gate:**"},
		{"unknown label", valid + "- **Notes:** hello\n", ""},
		{"label in a code block", valid + "\n```\n- **Gate:** x\n```\n", ""},
		{"branch with a space", replace("  **Target", "  **Target branch:** `my main`\n"), "must name one branch"},
		{"host value", replace("- **Host", "- **Host:** bitbucket\n"), `must be gitlab or github, on the label's own line, not "bitbucket"`},
		{"host twice", valid + "- **Host:** github\n", "**Host:** appears 2 times"},
		{"host in a code block counts", valid + "\n```\n**Host:** gitlab\n```\n", "**Host:** appears 2 times"},
		{"no host", replace("- **Host", ""), ""},
		{"host against create", replace("- **Host", "- **Host:** gitlab\n"), "but Host is gitlab"},
		{"push options on github", replace("  **Open", "  **Open the MR with:** `-o merge_request.create`\n"), "but Host is github"},
		{"max none", replace("- **Max", "- **Max agents:** none.\n"), ""},
		{"max range", replace("- **Max", "- **Max agents:** 2-3\n"), `must be a whole number from 1 to 999, or none, not "2-3"`},
		{"max zero", replace("- **Max", "- **Max agents:** 0\n"), "whole number"},
		{"max 1000", replace("- **Max", "- **Max agents:** 1000\n"), "whole number"},
		{"max in prose too", valid + "\nAt most the maximum of agents.\n", "lines 15, 18 all hold both"},
		{"max only in prose", replace("- **Max", "- **Notes:** max two agents\n"), "is not a **Max agents:** line"},
		{"carve-outs block", valid + "- **Carve-outs block dispatch:** maybe\n", `must be yes or no, not "maybe"`},
		{"carve-outs block with prose", valid + "- **Carve-outs block dispatch:** no. They are marked.\n", ""},
		{"claim tool", valid + "- **Claim tool:** git\n", "must be bops or bd"},
		{"issue sync", valid + "- **GitLab issue sync:** off\n", "must be configured or not configured"},
		{"issue sync ok", valid + "- **GitLab issue sync:** not configured.\n", ""},
		{"routine", valid + routine + paths, ""},
		{"routine without paths", valid + routine, "routine also needs a **Routine paths:** line"},
		{"routine without a sha", valid + "- **Loop auto-merge:** routine `arm <n>`\n" + paths, "<n> and <head-sha> once each"},
		{"routine with a pipe", valid + "- **Loop auto-merge:** routine `arm <n> <head-sha> | tee x`\n" + paths, "one simple command"},
		{"auto-merge value", valid + "- **Loop auto-merge:** always\n", "must be none or routine"},
		{"wrapped globs", valid + "- **Routine paths:** `a`\n  `b`\n", "label's own line"},
		{"no globs", valid + "- **Routine paths:** docs\n", "at least one glob"},
		{"pools", valid + "- **Pools:** `laptop` (primary), `studio`\n", ""},
		{"pools without a primary", valid + "- **Pools:** `laptop`, `studio`\n", "exactly one pool (primary), not 0"},
		{"pool name", valid + "- **Pools:** `Laptop` (primary)\n", "may hold only"},
		{"harness version", valid + "- **Harness version:** v0.1.0\n", ""},
		{"harness version value", valid + "- **Harness version:** latest\n", `must be a release such as v1.2.3, or none, not "latest"`},
		{"bare branch, then prose with backticks", replace("  **Target", "  **Target branch:** main (what `git symbolic-ref` prints).\n"), ""},
		{"branch as prose", replace("  **Target", "  **Target branch:** the default branch.\n"), `must name one branch, not "the default branch."`},
		{"push options at the target", gitlab("main"), ""},
		{"push options at a second branch", gitlab("trunk"), `targets "trunk", but Target branch is "main"`},
		{"push options at the template's mark", gitlab("<default branch>"), `targets "<default branch>", but Target branch is "main"`},
		{"issue sync in backticks", valid + "- **GitLab issue sync:** `not configured`\n", ""},
		{"landing skill by path", strings.Replace(landing, "/ship-it", ".claude/skills/ship-it/SKILL.md", 1), ""},
		{"landing skill after the labels", "- **Landing path:** a branch.\n  **Target branch:** `main`.\n  Lands through `/ship-it`.\n- **Close contract:** x\n", ""},
		{"a gate skill is not a landing skill", strings.Replace(landing, "/ship-it", "/verify", 1), "missing **Gate:**"},
		{"commented-out duplicate", valid + "\n<!--\n- **Gate:** old\n-->\n", ""},
		{"commented-out key", replace("- **Close", "<!-- - **Close contract:** x -->\n"), "missing **Close contract:**"},
		{"comment inside an item", replace("  **MR body", "  <!-- **MR body:** old -->\n  **MR body:** new\n"), ""},
		{"pools, then prose with backticks", valid + "- **Pools:** `laptop` (primary), `studio`. Set with `git config bead-loop.pool <name>`.\n", ""},
		{"pools not first", valid + "- **Pools:** see `laptop` (primary)\n", "must name each pool"},
		{"placeholder holding a placeholder", replace("- **Gate", "- **Gate:** <pattern, `refs/heads/<branch>`>\n"), "placeholder"},
		{"landing label case", replace("  **Target", "  **Target Branch:** `main`\n"), "line 7: write the label exactly as **Target branch:**"},
		{"landing label with the colon outside", replace("  **Pre-push", "  **Pre-push audit**: none\n"), "line 12: write the label exactly as **Pre-push audit:**"},
		{"key in a numbered list", replace("- **Gate", "1. **Gate:** `make check`\n"), "line 5: **Gate:** is not read here"},
		{"key nested in another item", replace("- **Gate", "- **Checks:** below\n  - **Gate:** `make check`\n"), "line 6: **Gate:** is not read here"},
		{"key named again in prose", replace("- **Close", "- **Close contract:** see\n  **Gate:** above.\n"), ""},
		{"landing labels unindented", strings.NewReplacer("  **Target branch:** `main`.\n  **Commit", "**Target branch:** `main`. **Commit").Replace(valid), ""},
		{"landing values as nested bullets", strings.ReplaceAll(valid, "\n  **", "\n  - **"), ""},
		{"empty nested bullet", strings.ReplaceAll(replace("  **MR body", "  **MR body:**\n"), "\n  **", "\n  - **"), "**MR body:** has no value"},
		{"placeholder nested bullet", strings.ReplaceAll(replace("  **MR body", "  **MR body:** <where>\n"), "\n  **", "\n  - **"), "placeholder <where>"},
		{"agents cannot land directly", strings.Replace(replace("  **Pre-push", ""), "a branch and a PR", "agents cannot land directly on main; a PR", 1), "missing **Pre-push audit:**"},
		{"agents cannot land here", "- **Landing path:** agents cannot land here.\n- **Close contract:** x\n", ""},
		{"target in parentheses", strings.Replace(gitlab("main"), "`-o merge_request.create -o merge_request.target=main`", "(-o merge_request.target=main).", 1), ""},
		{"pools joined by and", valid + "- **Pools:** `studio` and `laptop` (primary)\n", ""},
		{"two primaries joined by and", valid + "- **Pools:** `laptop` (primary) and `studio` (primary)\n", "exactly one pool (primary), not 2"},
		{"branch named in prose", replace("  **Target", "  **Target branch:** the `develop` branch.\n"), "must name one branch, not \"the `develop` branch.\""},
		{"host label with the colon outside, nested", replace("- **Host", "  **Host**: gitlab\n"), "write the label exactly as **Host:**"},
		{"host in a numbered list", replace("- **Host", "1. **Host:** gitlab\n"), "**Host:** is not read here"},
		{"key also in later prose", valid + "\n## Notes\n\n**Gate**: CI runs it too.\n", ""},
		{"NUL", valid + "\x00", "NUL byte"},
		{"UTF-16", "\xff\xfe" + valid, "UTF-16"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(File, []byte(tt.file))
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("got %v, want valid", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("got %v, want %q", err, tt.want)
			case err != nil && !strings.HasPrefix(err.Error(), File+": "):
				t.Errorf("%q does not name the file", err)
			}
		})
	}
}

func TestCheckFileWhereDocsIsAFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "docs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(root); err != nil {
		t.Errorf("a repository with no protocol file: %v", err)
	}
}

func TestBranch(t *testing.T) {
	for text, want := range map[string]string{
		"`main`.": "main", "main. Never push to `release`.": "main", "main": "main",
		"main (the default)": "main", "`release/1.x`, not `main`": "release/1.x", "": "",
	} {
		if got := (Values{TargetBranch: text}).Branch(); got != want {
			t.Errorf("Branch of %q = %q, want %q", text, got, want)
		}
	}
}

func TestCheckReportsEveryProblem(t *testing.T) {
	err := Check(File, []byte("- **Landing path:** `/land-mr`\n- **Host:** x\n"))
	if err == nil {
		t.Fatal("valid")
	}
	for _, want := range []string{"9 problems", "**Gate:**", "**Pre-push audit:**", "**Carve-outs:**", "**Close contract:**", "**Host:**"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestOverlayRequiresNothing(t *testing.T) {
	if err := CheckOverlay("org.md", []byte("- **Max agents:** 3\n")); err != nil {
		t.Error(err)
	}
	for _, target := range []string{"`<default branch>`", "<default branch>", "`develop`"} {
		text := "- **Landing path:** a branch.\n  **Target branch:** " + target + ".\n  **Open the MR with:** `-o merge_request.target=<default branch>`\n"
		if err := CheckOverlay("org.md", []byte(text)); err != nil {
			t.Error(err)
		}
	}
	if err := CheckOverlay("org.md", []byte("- **Max agents:** many\n")); err == nil || !strings.HasPrefix(err.Error(), "org.md: ") {
		t.Errorf("err = %v", err)
	}
}

func TestLayerOrder(t *testing.T) {
	org := Parse([]byte("- **Max agents:** 3\n- **Blocking labels:** `frozen`\n"))
	repo := Parse([]byte("- **Max agents:** 2\n"))
	got := Layer(Defaults(), org, repo)
	for k, want := range map[string]string{
		MaxAgents:      "2",        // the repo beats the org
		BlockingLabels: "`frozen`", // the org beats the defaults
		CarveOuts:      "none.",    // the defaults fill the rest
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
}

func TestRenderRoundTrips(t *testing.T) {
	v := Defaults()
	v[Pools] = "`a` (primary)"
	if got := Parse(Render("# x", v)); !maps.Equal(got, v) {
		t.Errorf("got  %q\nwant %q", got, v)
	}
	// A value that opens with a block stays a block, on lines of its own.
	v = Parse([]byte("- **Isolation:**\n  ```sh\n  git worktree add ../wt\n  ```\n- **Carve-outs:**\n  - CI files\n  - hook files\n- **Host:** github\n"))
	want := "# x\n\n- **Isolation:**\n  ```sh\n  git worktree add ../wt\n  ```\n- **Host:** github\n- **Carve-outs:**\n  - CI files\n  - hook files\n"
	if got := string(Render("# x", v)); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// A value stays on its label's line, or below it, as it was written: some keys
// are read from the label's own line only.
func TestRenderKeepsAValueWhereItWas(t *testing.T) {
	for _, line := range []string{
		"- **Max agents:** 3. The CI has few runners.",
		"- **Host:** github",
		"- **Routine paths:** 1. `docs/*`",
		"- **Carve-out paths:** - `ci/*`",
		"- **Blocking labels:** # `frozen`",
		"- **Agent preferences:**\n  Be brief.",
		"- **Landing path:** a branch.\n  **MR body:**\n  a summary",
	} {
		if err := CheckOverlay("org.md", []byte(line+"\n")); err != nil {
			t.Error(err)
		}
		if got := string(Render("# x", Parse([]byte(line+"\n")))); got != "# x\n\n"+line+"\n" {
			t.Errorf("got:\n%s\nwant:\n%s", got, line)
		}
	}
}

func TestCodeBlocks(t *testing.T) {
	for text, want := range map[string]string{ // x marks a line inside a block
		"```\na\n```\nb":                      ".xx.",
		"- ```\n  a\n  ```\n- b":              ".xx.",
		"1. ```sh\n   a\n   ```\nb":           ".xx.",
		"- 1. ```\n     a\n     ```\n  b":     ".xx.",
		"- a\n  - b\n    ```\n    c\n    ```": "...xx",
		"-\t```\n\ta\n\t```\n- b":             ".xx.",
		"- a\n  ```\n  b\n\n  c\n- d":         "..xxx.", // the item's end is the block's
		"- a\n  ```\n  b\n- ```\n  c\n  ```":  "..x.xx",
		"````\n```\n````\n~~~\n```\n~~~":      ".xx.xx",
		"```a``` b\nc":                        "..",
		"<!--\n```\n-->\na":                   "....",
		"```\n<!--\n```\na":                   ".xx.",
		"```\na\nb":                           ".xx",
	} {
		in, _ := codeBlocks(strings.Split(text, "\n"))
		got := ""
		for _, b := range in {
			got += map[bool]string{true: "x", false: "."}[b]
		}
		if got != want {
			t.Errorf("%q: got %s, want %s", text, got, want)
		}
	}
	for text, want := range map[string]int{"a\n```\nb": 2, "```\n```": 0, "- ```\n  a\nb": 0, "a": 0, "- a\n  ```": 2} {
		if _, got := codeBlocks(strings.Split(text, "\n")); got != want {
			t.Errorf("%q: open since line %d, want %d", text, got, want)
		}
	}
}

// However deep an overlay nests a value, its lines keep their text and their
// indentation relative to one another.
func TestParseKeepsAValuesShape(t *testing.T) {
	fence := []string{"```md", "## Summary", "", "  - deeper", "<!-- why -->", "```"}
	list := []string{"- a summary", "  that wraps", "- a test plan"}
	nest := func(pad string, lines []string) string {
		return "\n" + pad + strings.ReplaceAll(strings.Join(lines, "\n"+pad), pad+"\n", "\n")
	}
	for _, pad := range []string{"    ", "      ", "        ", "\t\t"} {
		for name, lines := range map[string][]string{"fence": fence, "list": list} {
			v := Parse([]byte("- **Landing path:** a branch.\n  - **MR body:**" + nest(pad, lines) + "\n  - **Pre-push audit:** none.\n"))
			if want := "\n" + strings.Join(lines, "\n"); v[MRBody] != want {
				t.Errorf("%s under %q: got %q, want %q", name, pad, v[MRBody], want)
			}
			if v[PrePushAudit] != "none." || v[LandingPath] != "a branch." {
				t.Errorf("%s under %q: the values beside it are %q, %q", name, pad, v[LandingPath], v[PrePushAudit])
			}
			v = Parse([]byte("- **Landing path:** a branch.\n  - **MR body:** holds" + nest(pad, lines) + "\n"))
			if want := "holds\n" + strings.Join(lines, "\n"); v[MRBody] != want {
				t.Errorf("%s under %q, after text: got %q, want %q", name, pad, v[MRBody], want)
			}
		}
	}
	for text, want := range map[string]Values{
		"- **Landing path:** x\n  1. **MR body:** a\n  2. **Pre-push audit:** b\n": {LandingPath: "x", MRBody: "a", PrePushAudit: "b"},
		"- **Carve-outs:** at most\n  3.\n":                                        {CarveOuts: "at most\n3."},
		"- **Carve-outs:**\n  <!-- note --> CI files\n  and hooks\n":               {CarveOuts: "\nCI files\nand hooks"},
		"- **Carve-outs:** a\n  <!-- one\ntwo --> b\n  c\n":                        {CarveOuts: "a\n\nb\nc"}, // a comment leaves a blank line
	} {
		if got := Parse([]byte(text)); !maps.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

// A line that Fill adds takes nothing that follows it into its own value.
func TestFillLeavesWhatFollowsAlone(t *testing.T) {
	const fenced = "- **Carve-outs:**\n  ```\n  ci/\n  ```\n"
	for in, want := range map[string]string{
		"- Values\n  - **Gate:** a\n  - other\n":         "- Values\n  - **Gate:** a\n  - **Pools:** x\n  - other\n",
		fenced + "Prose.\n":                              fenced + "- **Pools:** x\n\nProse.\n",
		fenced + "- **Notes:** y\n":                      fenced + "- **Pools:** x\n- **Notes:** y\n",
		"- **Landing path:**\n  ```\n  a\n  ```\nEnd.\n": "- **Landing path:**\n  ```\n  a\n  ```\n  **MR body:** z\n- **Pools:** x\n\nEnd.\n",
	} {
		add := Values{Pools: "x"}
		if strings.Contains(in, "Landing") {
			add[MRBody] = "z"
		}
		got := Fill([]byte(in), add)
		if string(got) != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
		if k := Changed(got, Layer(add, Parse([]byte(in)))); k != "" {
			t.Errorf("%s changed in:\n%s", k, got)
		}
	}
	const landing = "- **Landing path:**\n  ```\n  a\n  ```\nEnd.\n"
	if got := string(Fill([]byte(landing), Values{MRBody: "z"})); got != strings.Replace(landing, "End.", "  **MR body:** z\n\nEnd.", 1) {
		t.Errorf("a landing value before prose:\n%s", got)
	}
}

// Every shape of value, in every shape of file: what was there and what was
// added both read back as they were, and a second Fill does nothing.
func TestFillChangesNoValue(t *testing.T) {
	shapes := []string{
		"plain", "two\nlines", "two\n  indented", "\nbelow", "\n- a\n  - b\n- c", "- a\n- b", "3. three", "\n1. a\n2. b", "# x", "> q",
		"\n```\ncode\n\n  deeper\n```", "steps:\n- ```sh\n  code\n  ```\n- then", "\n1. ```\n   code\n   ```", "text\n```\n- **Gate:** no\n```\nmore", "\n~~~~\n```\n~~~~", "a\n\nsecond paragraph", "a\n\n    indented code",
		"\n| a |\n|---|", "ends in a rule\n\n---", "\n\ttab\n\t\ttabs",
	}
	const code = "\n  ```\n  x\n  ```\n"
	inputs := []string{
		"", "# Title\n", "# Title\n\nProse", valid, strings.TrimSuffix(valid, "\n"), valid + "\nProse.\n", valid + "* other\n", valid + "---\nx\n",
		"- **Landing path:** x\n", "- **Landing path:** x\n- **Host:** github\n", "- **Host:** github\n- **Landing path:** x\n\nProse.\n",
		"- **Landing path:**" + code + "Prose.\n", "- **Landing path:** x\n- **Carve-outs:**" + code + "Prose.\n",
		"- All\n  - **Landing path:** x\n    - **Target branch:** y\n  - **Host:** github\n  - other\n- more\n",
		"-  All\n\t- **Landing path:** x\n\t- **Host:** github\n\t- other\n", "**Landing path:** x\n**Host:** github\nprose\n",
		"- **Landing path:** x\n**Target branch:** y\n**MR body:** z\n",
		"1. ```sh\n   npm ci\n   ```\n- **Landing path:** x\n- **Host:** github\n1. ```sh\n   make clean\n   ```\n",
	}
	for _, in := range inputs {
		for _, eol := range []string{"\n", "\r\n"} {
			in := strings.ReplaceAll(in, "\n", eol)
			for _, shape := range shapes {
				// Each value as Parse would give it.
				v := Parse(Render("# x", Values{Isolation: shape}))[Isolation]
				add := Values{LandingPath: v, CommitSubject: v, PrePushAudit: v, Isolation: v, AgentPreferences: v, IssueSync: v}
				got := Fill([]byte(in), add)
				if k := Changed(got, Layer(add, Parse([]byte(in)))); k != "" {
					t.Errorf("%q into %q changes %s:\n%s", v, in, k, got)
				}
				if again := Fill(got, add); !bytes.Equal(again, got) {
					t.Errorf("%q into %q: a second Fill changed the file:\n%s", v, in, again)
				}
				kept, lines := 0, strings.SplitAfter(string(got), "\n")
				for _, l := range strings.SplitAfter(strings.TrimRight(in, "\r\n"), "\n") {
					for kept < len(lines) && strings.TrimRight(lines[kept], "\r\n") != strings.TrimRight(l, "\r\n") {
						kept++
					}
					kept++
				}
				if kept > len(lines) {
					t.Errorf("%q into %q: a line of the file is gone or moved:\n%s", v, in, got)
				}
			}
		}
	}
}

func TestChanged(t *testing.T) {
	for _, tt := range []struct {
		want Values
		key  string
	}{
		{Values{Gate: "a", Pools: "b"}, ""},
		{Values{Gate: "a\nc", Pools: "b"}, Gate},
		{Values{Gate: "a", Pools: "b", Host: "github"}, Host},
		{Values{Gate: "a"}, Pools},
	} {
		if got := Changed([]byte("- **Gate:** a\n- **Pools:** b\n"), tt.want); got != tt.key {
			t.Errorf("%q: got %q, want %q", tt.want, got, tt.key)
		}
	}
}

// The script reads these three at any depth, in comments and mostly in code
// blocks. adopt takes only list items from an overlay, so there it says so.
func TestOverlayReportsNestedLabels(t *testing.T) {
	for _, tt := range []struct{ text, want string }{
		{"- **Loop:** settings\n  - **Host:** github\n", "line 2: **Host:** is not read here"},
		{"- **Loop:** settings\n  - **Max agents:** 3\n", "line 2: **Max agents:** is not read here"},
		{"- **Loop:** settings\n  - **Agent preferences:** Be brief.\n", "line 2: **Agent preferences:** is not read here"},
		{"```\n- **Host:** github\n```\n", "line 2: **Host:** is not read here"},
		{"<!--\n- **Max agents:** 3\n-->\n", "line 2: **Max agents:** is not read here"},
	} {
		err := CheckOverlay("org.md", []byte(tt.text))
		if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "problems") {
			t.Errorf("%q: got %v, want %q alone", tt.text, err, tt.want)
		}
		if err := Check(File, []byte(valid+tt.text)); err != nil && strings.Contains(err.Error(), "is not read here") {
			t.Errorf("a repository's own file may nest it: %v", err)
		}
	}
}

// Only a label, a heading or a rule may follow Agent preferences.
func TestFillPutsAgentPreferencesBeforeALabel(t *testing.T) {
	add := Values{AgentPreferences: "Be brief;\nbe kind.", MRBody: "x", Pools: "`a` (primary)"}
	const line = "- **Agent preferences:** Be brief;\n  be kind.\n"
	noBody := strings.Replace(valid, "  **MR body:** nothing required.\n", "", 1)
	for _, in := range []string{
		noBody, noBody + "\nTrailing prose.\n", noBody + "* other\n", noBody + "\n<!-- note -->\n",
		strings.ReplaceAll(noBody+"\nTrailing prose.\n", "\n", "\r\n"),
		strings.ReplaceAll(noBody, "\n- ", "\n  - ") + "\nTrailing prose.\n",
	} {
		got := Fill([]byte(in), add)
		if err := Check(File, got); err != nil {
			t.Errorf("%v\n%s", err, got)
		}
		for k, want := range add {
			if v := Parse(got)[k]; strings.ReplaceAll(v, "\r", "") != want {
				t.Errorf("%s = %q, want %q", k, v, want)
			}
		}
	}
	// The Landing path is the only item, so both insertions meet there.
	in := "- **Landing path:** `/ship-it`\n\nProse.\n"
	want := line + "- **Landing path:** `/ship-it`\n  **MR body:** x\n- **Pools:** `a` (primary)\n\nProse.\n"
	if got := string(Fill([]byte(in), add)); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// Beside it, the landing values still go inside the Landing path item.
	in = "- **Landing path:** `/ship-it`\n- **Close contract:** x\n\nProse.\n"
	want = "- **Landing path:** `/ship-it`\n  **MR body:** x\n" + line + "- **Close contract:** x\n- **Pools:** `a` (primary)\n\nProse.\n"
	if got := string(Fill([]byte(in), add)); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestFill(t *testing.T) {
	add := Values{Gate: "other", MRBody: "two\nlines", Pools: "`a` (primary)"}
	old := strings.Replace(valid, "  **MR body:** nothing required.\n", "", 1) + "\nTrailing prose.\n"
	for name, eol := range map[string]string{"LF": "\n", "CRLF": "\r\n"} {
		t.Run(name, func(t *testing.T) {
			in := strings.ReplaceAll(old, "\n", eol)
			got := string(Fill([]byte(in), add))
			want := strings.ReplaceAll(strings.NewReplacer(
				"  **Pre-push audit:** none.\n", "  **Pre-push audit:** none.\n  **MR body:** two\n  lines\n",
				"sweep closes it.\n", "sweep closes it.\n- **Pools:** `a` (primary)\n",
			).Replace(old), "\n", eol)
			if got != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
			if again := string(Fill([]byte(got), add)); again != got {
				t.Errorf("a second Fill changed the file:\n%s", again)
			}
		})
	}
	for _, in := range []string{"", "# Title\n", "# Title", "- **Host:** github"} {
		got := Fill([]byte(in), Values{LandingPath: "x", TargetBranch: "y"})
		v := Parse(got)
		if !strings.HasPrefix(string(got), in) || v[LandingPath] != "x" || v[TargetBranch] != "y" {
			t.Errorf("Fill(%q) = %q", in, got)
		}
	}
}

// Fill never lands inside a paragraph or a comment.
func TestFillKeepsParagraphsAndCommentsWhole(t *testing.T) {
	const wrapped = "- **Close contract:** do not close\nthe bead at hand-off; `x` does.\n"
	const add = "- **Carve-outs:** none.\n"
	const comment = "\n<!-- examples\n- **Pools:** `a` (primary)\n-->\n"
	for in, want := range map[string]string{
		wrapped:               wrapped + add,
		wrapped + "# Next\n":  wrapped + add + "# Next\n",
		wrapped + "* other\n": wrapped + add + "* other\n",
		wrapped + comment:     wrapped + add + comment,
		"- **Gate:** a\n  <!-- revisit\nlater -->\n": "- **Gate:** a\n  <!-- revisit\nlater -->\n" + add,
		"- **Gate:** a\n**Host:** github":            "- **Gate:** a\n**Host:** github\n" + add,
	} {
		got := string(Fill([]byte(in), Values{CarveOuts: "none."}))
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	}
	if got := Parse([]byte(wrapped))[CloseContract]; got != "do not close\nthe bead at hand-off; `x` does." {
		t.Errorf("Close contract = %q", got)
	}
}

// Host and Max agents are read by skills/bead-loop/bin/bead-loop. This runs
// that script on the same lines, so the two readings cannot drift apart.
func TestAgreesWithTheBeadLoopScript(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "skills", "bead-loop", "bin", "bead-loop"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "p.md")
	run := func(args ...string) string {
		cmd := exec.Command("sh", append([]string{script}, args...)...)
		cmd.Dir = filepath.Dir(file)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	for _, text := range []string{
		"- **Max agents:** none", "- **Max agents:** none.", "**Max agents:** 4, heavy", "    * **Max agents:** 999",
		"- **Max agents:** 0", "- **Max agents:** 1000", "- **Max agents:** 2-3", "- **Max agents:** `2`", "- **Max agents:**",
		"- **Max Agents:** 2", "- **Max agents**: 2", "Max agents: 2", "1. **Max agents:** 2", bom + "- **Max agents:** 3",
		"- **Max agents:** 2 **Max agents:** 3", "- **Max agents:** 2\n- **Max agents:** 2",
		"```\n- **Max agents:** 2\n```", "```\nx\n```\n- **Max agents:** 2", "~~~\n```\n~~~\n- **Max agents:** 2",
		"max_agents", "MaxSubagents", "AgentsMax", "agents (max 2)", "maximal agent", "maxed agents", "--maxWorkers for an agent", "agentic maximal",
		"- **Max agents:** 2\r", "at most 2 agents", "MAXIMUM of ten AGENTS",
	} {
		if err := os.WriteFile(file, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := run("max-agents", file)
		if !strings.HasPrefix(out, "max-agents=") {
			t.Fatalf("%q: the script did not run: %s", text, out)
		}
		ours := maxAgentsProblem([]byte(text + "\n"))
		if strings.Contains(out, "=invalid") != (ours != "") {
			t.Errorf("%q: the script says %q, we say %q", text, strings.TrimSpace(out), ours)
		}
	}
	for _, text := range []string{
		"- **Host:** github", "**Host:** `gitlab`.", "  * **Host:** github, public", "- **Host:** GitHub", "- **Host:**",
		"- **Host:** github\n- **Host:** github", "```\n- **Host:** gitlab\n```", "- **Host:** github;", "- **Host:** `github.`",
	} {
		if err := os.WriteFile(file, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := strings.TrimSpace(run("host", "--protocol", file, "detect"))
		host, problem := readHost([]byte(text + "\n"))
		if ok := out == "host="+host; ok != (problem == "") {
			t.Errorf("%q: the script says %q, we say %q %q", text, out, host, problem)
		}
	}
}

// The same for Agent preferences, which the script reads as landed on origin's
// default branch: each text is a file of one commit that origin/HEAD names, so
// only the text decides.
func TestAgentPreferencesAgreeWithTheBeadLoopScript(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "skills", "bead-loop", "bin", "bead-loop"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	dir := t.TempDir()
	run := func(name string, args ...string) string {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %q: %v\n%s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const l = "- **Agent preferences:** "
	texts := []string{
		"", l + "none.", l + "Be brief.", "**Agent preferences:** Be brief.", "  * **Agent preferences:** Be brief.",
		l + "File beads for\n  nothing small.", l + "a\n\n- **Pools:** x", l + "a\n- **Pools:** x", l + "a\n\n## Notes\nProse.", l + "a\n---",
		bom + l + "a", l + "a\r\n  b\r", "- **Agent preferences:**\n  Be brief.", "- **Agent preferences:**\n  - Be brief.\n  - Be kind.",
		"- **Agent preferences:**", l + "Never touch:", l + "a\nb", l + "a\n- b", l + "a\n\n  b", l + "a\n\nb",
		l + "a\n" + l + "b", l + "a <!-- b -->", l + "a\n  <!-- b -->", "<!--\n" + l + "a\n-->", "<!-- a --> <!--\n-->\n" + l + "b",
		"```\n" + l + "a\n```", "```sh\nx\n```\n" + l + "a", "````\n```\n" + l + "a\n````", "~~~\n```\n~~~\n" + l + "a", l + "a\n  ```\n  b\n  ```",
		"- **Agent Preferences:** a", "- **Agent preferences**: a", "1. **Agent preferences:** a", "Agent preferences: a", "## Agent preferences",
		"> **Agent preferences:** a", "__Agent preferences:__ a", "- **Agent  preferences:** a", "Our agent preferences are below.",
	}
	for i, text := range texts {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)+".md"), []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("git", "init", "-q")
	run("git", "add", "-A")
	run("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "x")
	run("git", "update-ref", "refs/remotes/origin/HEAD", "HEAD")
	for i, text := range texts {
		out := run("sh", script, "agent-prefs", strconv.Itoa(i)+".md")
		if !strings.HasPrefix(out, "prefs=") || strings.Contains(out, "differs from the one on origin") {
			t.Fatalf("%q: the script did not judge the text: %s", text, out)
		}
		if _, ours := readAgentPrefs([]byte(text + "\n")); strings.HasPrefix(out, "prefs=invalid") != (ours != "") {
			t.Errorf("%q: the script says %q, we say %q", text, out, ours)
		}
	}
}

func TestMissing(t *testing.T) {
	if got := Missing([]byte(valid)); len(got) != 0 {
		t.Errorf("valid file is missing %q", got)
	}
	if got := Missing([]byte("- **Landing path:** `/other`\n")); !slices.Equal(got, []string{CloseContract}) {
		t.Errorf("missing = %q", got)
	}
}
