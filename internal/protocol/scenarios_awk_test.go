package protocol

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The /bead-loop skill reads the Scenarios line with an awk copy of this
// package's parser: scenarios_of, in its script. Where the copy says off and
// ReadScenarios does not, a run skips its scenarios without a word; where it
// says on and ReadScenarios refuses, every hand-back fails. So the copy itself
// is run here, on the same files.

const beadLoop = "../../skills/bead-loop/bin/bead-loop"

// scenariosOf returns what scenarios_of prints for each file.
func scenariosOf(t *testing.T, files []string) []string {
	t.Helper()
	b, err := os.ReadFile(beadLoop)
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^scenarios_of\(\) \{$.*?^\}$`).Find(b)
	if fn == nil {
		t.Fatalf("%s has no scenarios_of", beadLoop)
	}
	dir := t.TempDir()
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(paths[i], []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := string(fn) + "\nfor f; do scenarios_of <\"$f\"; done"
	type result struct {
		out []byte
		err error
	}
	var running []chan result
	for chunk := range slices.Chunk(paths, len(paths)/runtime.NumCPU()+1) {
		c := make(chan result, 1)
		running = append(running, c)
		go func() {
			out, err := exec.Command("sh", append([]string{"-c", script, "sh"}, chunk...)...).Output()
			c <- result{out, err}
		}()
	}
	var said []string
	for _, c := range running {
		r := <-c
		if r.err != nil {
			t.Fatal(r.err)
		}
		said = append(said, strings.Split(strings.TrimSuffix(string(r.out), "\n"), "\n")...)
	}
	if len(said) != len(files) {
		t.Fatalf("scenarios_of printed %d lines for %d files", len(said), len(files))
	}
	return said
}

// scenariosDiffer says how what scenarios_of printed for a file is not what
// ReadScenarios says of it, or "".
func scenariosDiffer(file, said string) string {
	want, err := ReadScenarios([]byte(file))
	value, on := strings.CutPrefix(said, "scenarios=on ")
	switch {
	case err != nil:
		// A file without the label is off in the script whatever else is wrong
		// with it: a repository without the line must see no change.
		labeled := slices.ContainsFunc(strings.Split(file, "\n"), func(line string) bool {
			return slices.ContainsFunc(labelsIn(line, 0), func(w writtenLabel) bool { return w.key == Scenarios })
		})
		labeled = labeled || strings.HasPrefix(encoding([]byte(file)), "the file is UTF-16") // nothing shows
		if labeled && strings.HasPrefix(said, "scenarios=invalid: ") || !labeled && said == "scenarios=off" {
			return ""
		}
		return fmt.Sprintf("ReadScenarios refuses it: %v", err)
	case want == nil:
		if said == "scenarios=off" {
			return ""
		}
		return "ReadScenarios finds no line"
	}
	// The script prints a control character as `?`, which parseScenarios refuses in a folder.
	printed := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r < ' ' && r != '\t' || r == 0x7f {
				return '?'
			}
			return r
		}, s)
	}
	m := scenariosRe.FindStringSubmatch(value)
	if !on || m == nil || strings.TrimSuffix(m[1], "/") != printed(want.Folder) ||
		m[2] != printed(want.Run) || m[3] != printed(want.Environment) {
		return fmt.Sprintf("ReadScenarios gives %+v", *want)
	}
	return ""
}

func TestScenariosOfAgrees(t *testing.T) {
	const line = "- **Scenarios:** folder: `s`; run: `make s`; environment: none"
	value := func(v string) string { return "- **Scenarios:** " + v }
	files := []string{
		"",
		scenariosLine,
		valid,
		valid + scenariosLine,
		valid + scenariosLine + scenariosLine,
		strings.ReplaceAll(valid+scenariosLine, "\n", "\r\n"),
		bom + scenariosLine,
		strings.TrimSuffix(scenariosLine, "\n"),
		"x\x00\n" + scenariosLine,
		"x\x00\n",
		"\xff\xfe-\x00 \x00",
		"\xfe\xff\x00-\x00 ",
		// A tab stop is 4 columns, and a closed block ends the paragraph before it.
		"-\t```\n    x\n    ```\n" + line + "\n",
		"- **Notes:** x\n  ```\n  ```\ntext\n  " + line + "\n",
	}
	for _, l := range []string{
		"- **Scenarios:**", "- **Scenarios**: x", "- **scenarios:** x", "- **SCENARIOS**: x", "- ** Scenarios:** x", "- **Scenarios :** x",
		"- **Scenarios: ** x", "- **Scenarios** : x", "- **Scenarios** x", "- *Scenarios:* x", "- __Scenarios:__ x", "- Scenarios: x", "Scenarios: x",
		"- **Scenarios for tests:** x", "- **Old Scenarios:** x", "> " + line, "| " + line, "text " + line, "- - " + line[2:], "- " + line,
		"* " + line[2:], "+ " + line[2:], "-\t" + line[2:], "-" + line[2:], "1. " + line[2:], "1) " + line[2:], line[2:], " " + line, "\t" + line, "    " + line,
		line + ".", line + " ", line + "\t", line + "..", line + "; more", line + " <!-- x -->", "<!-- x --> " + line, line + "\x01", line + "\r",
		value("folder:`s`;run:`r`;environment:none"), value("folder:\t`s`;\trun:\t`r`;\tenvironment:\t`e`"), value("folder: `s` ; run: `r`; environment: none"),
		value("Folder: `s`; run: `r`; environment: none"), value("folder: `s`; environment: none; run: `r`"), value("folder: `s`; run: `r`; environment: None"),
		value("folder: `s`; run: `r`; environment: `e`."), value("folder: `s`; run: `r`; environment: `none`"), value("folder: `s`; run: `r`; environment: `none `"),
		value("folder: `s`; run: ` `; environment: none"), value("folder: `s`; run: `\t`; environment: none"), value("folder: `s`; run: `r`; environment: ` `"),
		value("folder: `s`; run: ``; environment: none"), value("folder: s; run: r; environment: none"), value("none"), value("<folder>"),
		value("folder: `s`; run: `r <x>`; environment: none"), value("folder: `s`; run: `r > x`; environment: `e < y`"), value("folder: `s`; run: `echo \\`; environment: none"),
		value("folder: `s`; run: `r é`; environment: none"), value("folder: `é`; run: `r`; environment: none"),
	} {
		files = append(files, l+"\n")
	}
	// White space as strings.TrimSpace has it: a page or a wiki pastes the others.
	for _, r := range "\t\v\f\r \u0085\u00a0\u1680\u2000\u2005\u200a\u200b\u2028\u2029\u202f\u205f\u3000\ufeff" {
		w := string(r)
		files = append(files, value(w+"folder: `s`; run: `r`; environment: none"+w)+"\n", w+line+"\n",
			value("folder:"+w+"`s`; run: `r`; environment: none")+"\n", value("folder: `s`; run: `r`; environment: `e`"+w+".")+"\n",
			value("folder: `s`; run: `"+w+"`; environment: none")+"\n", value("folder: `s`; run: `r"+w+"`; environment: `"+w+"`")+"\n",
			line+"\n"+w+"\ntext\n", w+"```\n"+line+"\n```"+w+"\n")
	}
	for _, f := range []string{
		"", " ", "/", "//", ".", "..", "...", "./", "../", "./s", "../s", "/s", "s/", "s//", "s/.", "s/..", "s/./t", "s/../t", "s//t", "s/t/", ".s", "..s", "s.", "s..", "s/.t",
		"s/..t", "s\u00a0", "\u3000s", "s\u00a0t", "s\rt", "s\r", "s\vt", "s\f", "s\u2003/", " s", "s ", "s /", "s/ ", "s t", "\ts", "s*", "s?", "[s]", "s]", "<s>", "s>", `s\t`, "-s", "~", "$s", "é/ü",
	} {
		files = append(files, value("folder: `"+f+"`; run: `r`; environment: none")+"\n")
	}
	// Every order of a line with two or three others around it: what matters is
	// how code blocks, comments, lists and paragraphs before it change its place.
	around := []string{
		"", "text", "  text", "# head", "- item", "  - nested", "1. item", "- **Gate:** none.", "**Gate:** none.", "- **Notes:** x", "---", "> quote",
		"```", "```sh", "````", "~~~", "  ```", "    ```", "- ```sh", "1. - ~~~", "```a``` b", "``` a`b", "- ```", "\t```",
		"<!-- a -->", "<!--", "-->", "  <!--", "<!-- a --> b", "  <!-- a --> b", "- <!--",
	}
	nested := "  " + line
	for _, a := range around {
		for _, b := range around {
			files = append(files,
				strings.Join([]string{a, b}, "\n")+"\n",
				strings.Join([]string{a, b, line}, "\n")+"\n",
				strings.Join([]string{a, line, b}, "\n")+"\n",
				strings.Join([]string{line, a, b}, "\n")+"\n",
				strings.Join([]string{a, nested, b}, "\n")+"\n")
		}
	}
	bad := 0
	for i, said := range scenariosOf(t, files) {
		if why := scenariosDiffer(files[i], said); why != "" {
			if bad++; bad <= 20 {
				t.Errorf("%q: scenarios_of says %q; %s", files[i], said, why)
			}
		}
	}
	if bad > 20 {
		t.Errorf("%d of %d files read differently", bad, len(files))
	}
}
