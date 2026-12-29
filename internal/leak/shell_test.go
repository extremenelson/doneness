package leak

import (
	"slices"
	"strings"
	"testing"
)

// TestWrappedShellScripts: a wrapper skips a leading number (timeout 60,
// nice 5), and a shell name after a wrapper is the command, not a number,
// so the script of its -c still counts.
func TestWrappedShellScripts(t *testing.T) {
	for _, c := range []string{
		`env sh -c 'bops claim x'`,
		`nohup sh -c 'bops claim x'`,
		`nice sh -c 'bd dolt push'`,
		`sudo sh -c 'bd dolt push'`,
		`timeout 60 sh -c 'bd sync'`,
		`timeout .5 sh -c 'bops claim x'`,
		`timeout 5.s sh -c 'bops claim x'`,
		`timeout 60 bd dolt push`,
		`timeout 1.5 bd dolt push`,
		`timeout 10s bd dolt push`,
		`nice 5 bd sync`,
	} {
		if !MentionsBd(c) {
			t.Errorf("MentionsBd(%q) = false, want true", c)
		}
		if !PublishesLedger(c) {
			t.Errorf("PublishesLedger(%q) = false, want true", c)
		}
	}
}

// Only the commands named end may follow or make a write to a file.
func TestCommandWrites(t *testing.T) {
	for _, tc := range []struct {
		line          string
		writes, wrote bool // of the last command
	}{
		{"end", false, false},
		{"end > f", true, false},
		{"end >>f 2>&1", true, false},
		{"end &> f", true, false},
		{"end >&f", true, false},
		{"end >| f", true, false},
		{`end > "$F"`, true, false},
		{"> f end", true, false},
		{"end 2>/dev/null >&2 2>&1 2>&-", false, false},
		{"end 2>&1 | end", false, false},
		{"end < f", false, false},
		{"end 'a > b' # > f", false, false},
		{"end <<'EOF'\ndon't > f\nEOF", false, false},
		{"echo > f; end", false, false},
		{"> f; end", false, true},
		{"(echo) > f && end", false, true},
		{"> f; end > g", true, true},
		{"> /dev/null; end", false, false},
	} {
		cmds, ok := ReadCommands(tc.line)
		if !ok || len(cmds) == 0 {
			t.Fatalf("%s: %v, %v", tc.line, cmds, ok)
		}
		if c := cmds[len(cmds)-1]; c.Writes != tc.writes || c.Wrote != tc.wrote {
			t.Errorf("%s: Writes %v, Wrote %v; want %v, %v", tc.line, c.Writes, c.Wrote, tc.writes, tc.wrote)
		}
	}
	cmds, _ := ReadCommands("echo > f; echo > $(end)")
	if len(cmds) != 3 || !cmds[0].Writes || !cmds[1].Writes || cmds[2].Writes {
		t.Errorf("got %+v", cmds)
	}
}

// The commands read from a quoted substitution, and the words around it, are
// those the shell runs, whatever quotes stand inside it.
func TestQuotedSubstitution(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string // each command's words, joined with a |
	}{
		{`end "$(a "b; c" d)" e`, []string{`a|b; c|d`, `end|$(a "b; c" d)|e`}},
		{`end "x $(a) y $(b "(") z" e`, []string{`a`, `b|(`, `end|x $(a) y $(b "(") z|e`}},
		{`end "$(a "$(b ")")")" e`, []string{`b|)`, `a|$(b ")")`, `end|$(a "$(b ")")")|e`}},
		{`end "$(a \" ')' $'\')' $((1 + 2)))" e`, []string{`a|"|)|\')|$(`, `1|+|2`, `end|$(a \" ')' $'\')' $((1 + 2)))|e`}},
		{"end \"$(a # it's )\nb \"$#\")\" e", []string{`a`, `b|$#`, "end|$(a # it's )\nb \"$#\")|e"}},
		{"end \"`a \"b; c\" \\`d\\``\" e", []string{`a|b; c|$(`, `d|$(`, "end|`a \"b; c\" `d``|e"}},
		{"end \"$(a \"`b \"c) d\"`\")\" e", []string{`b|c) d`, "a|`b \"c) d\"`", "end|$(a \"`b \"c) d\"`\")|e"}},
		{`end "$(a "b \" ) c")" e`, []string{`a|b " ) c`, `end|$(a "b \" ) c")|e`}},
		{"end \"$(a \\\n# it's )\nb \"c; d\")\" e", []string{`a`, `b|c; d`, "end|$(a \\\n# it's )\nb \"c; d\")|e"}},
		{`end "\$(a" "b; c)" e`, []string{`end|$(a|b; c)|e`}},
	} {
		cmds, ok := ReadCommands(tc.line)
		var got []string
		for _, c := range cmds {
			var words []string
			for _, w := range c.Words {
				words = append(words, w.Text)
			}
			got = append(got, strings.Join(words, "|"))
		}
		if !ok || !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got  %q, %v\n want %q", tc.line, got, ok, tc.want)
		}
	}
	for _, line := range []string{`end "$(a "b)"`, `end "$(a`, "end \"`a", `end "$(a 'b)"`, `end "$(a \`} {
		if cmds, ok := ReadCommands(line); ok {
			t.Errorf("%s: read as %+v, want it unread", line, cmds)
		}
	}
}

func TestIsNumberish(t *testing.T) {
	for s, want := range map[string]bool{
		"60":    true,
		"5":     true,
		"1.5":   true,
		"10s":   true,
		"2m":    true,
		"1h":    true,
		"3d":    true,
		"0.5s":  true,
		".5":    true,
		".5s":   true,
		"5.":    true,
		"":      false,
		".":     false,
		".s":    false,
		"sh":    false,
		"s":     false,
		"hd":    false,
		"5ss":   false,
		"5sh":   false,
		"1.2.3": false,
		"1..s":  false,
		"bd":    false,
	} {
		if got := isNumberish(s); got != want {
			t.Errorf("isNumberish(%q) = %v, want %v", s, got, want)
		}
	}
}
