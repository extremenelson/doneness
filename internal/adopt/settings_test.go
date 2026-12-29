package adopt

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
)

var testHook = hookEntry{Type: "command", Command: "doneness hook --budget 1770s", Timeout: 1800}

// testStop registers testHook alone.
var testStop = []gate.HookRegistration{{Kind: gate.StopHook, Command: testHook.Command, Timeout: 1800 * time.Second}}

// testAll is one short command per hook.
var testAll = append([]gate.HookRegistration{
	{Kind: gate.LandHook, Command: "doneness land hook", Timeout: time.Minute},
	{Kind: gate.HandbackHook, Command: "doneness handback", Timeout: time.Minute},
}, testStop...)

// Each hook goes under its own event; an older copy is replaced where it is, and
// the hooks and settings around it stay as they were.
func TestMergeSettingsEveryHook(t *testing.T) {
	old := `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "doneness leak hook"}]},
      {"matcher": "Bash|Monitor", "hooks": [{"type": "command", "command": "/old/doneness land hook"}, {"type": "command", "command": "say hi"}]}
    ]
  }
}
`
	const stop = `{"hooks": [{"type": "command", "command": "doneness hook --budget 1770s", "timeout": 1800}]}`
	want := `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "doneness leak hook"}]},
      {"matcher": "Bash|Monitor", "hooks": [{"type": "command", "command": "doneness land hook", "timeout": 60}, {"type": "command", "command": "say hi"}]}
    ],
    "SubagentStop": [{"hooks": [{"type": "command", "command": "doneness handback", "timeout": 60}]}],
    "Stop": [` + stop + `]
  }
}
`
	got, note, err := mergeSettings([]byte(old), testAll, true)
	if err != nil || note != "" || string(got) != want {
		t.Errorf("patched (note %q, err %v):\n%s\nwant:\n%s", note, err, got, want)
	}

	// The same through the re-marshaling path, compared as JSON.
	decode := func(b []byte) string {
		t.Helper()
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		canon, _ := json.Marshal(v)
		return string(canon)
	}
	got, _, err = mergeSettings([]byte(old), testAll, false)
	if err != nil || decode(got) != decode([]byte(want)) {
		t.Errorf("re-marshaled (err %v):\n%s\nwant:\n%s", err, got, want)
	}

	// Into a new file, the land hook gets its matcher, and again changes nothing.
	for _, minimal := range []bool{false, true} {
		first, _, err := mergeSettings([]byte(`{"hooks": {}}`), testAll, minimal)
		if err != nil {
			t.Fatal(err)
		}
		hooks, err := gate.ReadHooks(first)
		if err != nil || len(hooks) != 3 {
			t.Fatalf("minimal %v: %d hooks, want 3 (err %v):\n%s", minimal, len(hooks), err, first)
		}
		for _, h := range hooks {
			if h.Matcher != h.Kind.Matcher {
				t.Errorf("minimal %v: %s matcher = %q, want %q", minimal, h.Kind.Name, h.Matcher, h.Kind.Matcher)
			}
		}
		if again, _, err := mergeSettings(first, testAll, minimal); err != nil || string(again) != string(first) {
			t.Errorf("minimal %v: a second merge changed the file (err %v):\n%s", minimal, err, again)
		}
	}
}

// What is replaced, and what is not: every copy of a hook, but not its other keys,
// a command that runs something else too, or the bytes of anyone else's hook.
func TestMergeSettingsExistingCopies(t *testing.T) {
	const old = `{"hooks": {"PreToolUse": [
  {"matcher": "Edit", "hooks": [{"type": "command", "command": "say hi", "timeout": 2.5}]},
  {"matcher": "Bash", "hooks": [{"statusMessage": "Checking", "type": "command", "command": "/old/doneness land hook"}]},
  {"matcher": "Monitor", "hooks": [{"type": "command", "command": "/old/doneness land hook"}]}
]}}`
	// With one of these the hook could refuse nothing, or not run at all.
	voided := strings.Replace(old, `"command": "/old/doneness land hook"}`,
		`"command": "/old/doneness land hook", "async": true, "asyncRewake": true, "if": "Bash(git *)", "args": ["x"], "shell": "bash"}`, 1)
	for _, minimal := range []bool{false, true} {
		plain, _, err := mergeSettings([]byte(old), testAll[:1], minimal)
		if err != nil {
			t.Fatal(err)
		}
		if got, _, err := mergeSettings([]byte(voided), testAll[:1], minimal); err != nil || string(got) != string(plain) {
			t.Errorf("minimal %v: kept a key that voids the hook (err %v):\n%s", minimal, err, got)
		}
	}

	want := strings.ReplaceAll(old, `{"statusMessage": "Checking", "type": "command", "command": "/old/doneness land hook"}`,
		`{"type": "command", "command": "doneness land hook", "timeout": 60, "statusMessage": "Checking"}`)
	want = strings.ReplaceAll(want, `"/old/doneness land hook"}`, `"doneness land hook", "timeout": 60}`)
	land := testAll[:1]
	if got, note, err := mergeSettings([]byte(old), land, true); err != nil || note != "" || string(got) != want {
		t.Errorf("patched (note %q, err %v):\n%s\nwant:\n%s", note, err, got, want)
	}
	got, _, err := mergeSettings([]byte(old), land, false)
	if err != nil || strings.Contains(string(got), "/old/") || !strings.Contains(string(got), `"statusMessage": "Checking"`) {
		t.Errorf("re-marshaled (err %v):\n%s", err, got)
	}

	const guarded = `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "./guard.sh && doneness land hook"}]}]}}`
	if got, note, err := mergeSettings([]byte(guarded), land, true); err != nil || note != "" || string(got) != guarded {
		t.Errorf("patched a command that runs a guard too (note %q, err %v):\n%s", note, err, got)
	}
	got, _, err = mergeSettings([]byte(guarded), land, false)
	if err != nil || strings.Count(string(got), "land hook") != 1 || !strings.Contains(string(got), "./guard.sh && doneness land hook") {
		t.Errorf("re-marshaled a command that runs a guard too (err %v):\n%s", err, got)
	}
}

// stopCommands decodes a settings file and returns every Stop hook command.
func stopCommands(t *testing.T, b []byte) []string {
	t.Helper()
	var s struct {
		Hooks struct {
			Stop []struct {
				Hooks []hookEntry `json:"hooks"`
			} `json:"Stop"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("result is not valid JSON: %v\n%s", err, b)
	}
	var cmds []string
	for _, g := range s.Hooks.Stop {
		for _, h := range g.Hooks {
			cmds = append(cmds, h.Command)
		}
	}
	return cmds
}

func TestMergeSettingsLocal(t *testing.T) {
	tests := []struct {
		name string
		old  string // "" = no file
		want []string
	}{
		{name: "new file", want: []string{testHook.Command}},
		{name: "keeps other settings and hooks", old: `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}],"PreToolUse":[]}}`,
			want: []string{"say done", testHook.Command}},
		{name: "replaces an existing gate hook", old: `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/old/doneness hook --budget 30s","timeout":60}]}]}}`,
			want: []string{testHook.Command}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var old []byte
			if tt.old != "" {
				old = []byte(tt.old)
			}
			out, _, err := mergeSettings(old, testStop, false)
			if err != nil {
				t.Fatal(err)
			}
			if got := stopCommands(t, out); strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Errorf("Stop commands = %q, want %q", got, tt.want)
			}
			if strings.Contains(string(out), `&`) || strings.Contains(string(out), `>`) {
				t.Errorf("HTML-escaped output:\n%s", out)
			}
			if tt.old != "" && strings.Contains(tt.old, `"model"`) && !strings.Contains(string(out), `"model": "opus"`) {
				t.Errorf("other settings dropped:\n%s", out)
			}
			// Idempotent: merging again changes nothing.
			again, _, err := mergeSettings(out, testStop, false)
			if err != nil || string(again) != string(out) {
				t.Errorf("second merge changed the file:\n%s\nvs\n%s", out, again)
			}
		})
	}
}

func TestMergeSettingsMinimalPatch(t *testing.T) {
	tests := []struct {
		name, old, want string
	}{
		{
			name: "append to a Stop array, other bytes untouched",
			old: `{
    "permissions": {"allow": ["Bash(make *)"]},
    "hooks": {
        "Stop": [
            {"hooks": [{"type": "command", "command": "say done"}]}
        ]
    }
}
`,
			want: `{
    "permissions": {"allow": ["Bash(make *)"]},
    "hooks": {
        "Stop": [
            {"hooks": [{"type": "command", "command": "say done"}]},
            {"hooks": [{"type": "command", "command": "doneness hook --budget 1770s", "timeout": 1800}]}
        ]
    }
}
`,
		},
		{
			name: "add Stop to an existing hooks object",
			old: `{
  "hooks": {
    "PreToolUse": []
  }
}
`,
			want: `{
  "hooks": {
    "PreToolUse": [],
    "Stop": [{"hooks": [{"type": "command", "command": "doneness hook --budget 1770s", "timeout": 1800}]}]
  }
}
`,
		},
		{
			name: "empty Stop array",
			old: `{
  "hooks": {
    "Stop": []
  }
}
`,
			want: `{
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "command", "command": "doneness hook --budget 1770s", "timeout": 1800}]}
    ]
  }
}
`,
		},
		{
			name: "replace an existing gate hook in place",
			old: `{
	"hooks": {
		"Stop": [
			{
				"hooks": [
					{ "type": "command", "command": "'/old/doneness' hook --budget 30s", "timeout": 60 }
				]
			}
		]
	}
}
`,
			want: `{
	"hooks": {
		"Stop": [
			{
				"hooks": [
					{"type": "command", "command": "doneness hook --budget 1770s", "timeout": 1800}
				]
			}
		]
	}
}
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, note, err := mergeSettings([]byte(tt.old), testStop, true)
			if err != nil {
				t.Fatal(err)
			}
			if note != "" {
				t.Errorf("unexpected fallback: %s", note)
			}
			if string(out) != tt.want {
				t.Errorf("patched file:\n%s\nwant:\n%s", out, tt.want)
			}
			again, note, err := mergeSettings(out, testStop, true)
			if err != nil || note != "" || string(again) != string(out) {
				t.Errorf("second patch changed the file (note %q):\n%s", note, again)
			}
		})
	}
}

func TestMergeSettingsMinimalFallsBack(t *testing.T) {
	out, note, err := mergeSettings([]byte(`{"model": "opus"}`), testStop, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "rewrote the whole file") {
		t.Errorf("note = %q, want a rewrite notice", note)
	}
	if got := stopCommands(t, out); len(got) != 1 || got[0] != testHook.Command {
		t.Errorf("Stop commands = %q", got)
	}
}

func TestMergeSettingsRejectsInvalid(t *testing.T) {
	for _, old := range []string{"{not json", `{"hooks": []}`, `{"hooks": {"Stop": {}}}`} {
		if _, _, err := mergeSettings([]byte(old), testStop, false); err == nil {
			t.Errorf("accepted %s", old)
		}
	}
}

// TestMinimalPatchVerified: when the in-place patch would not produce the
// intended settings (here: duplicate "Stop" keys, where the patch edits the
// first but decoders keep the last), the result is re-marshaled instead.
func TestMinimalPatchVerified(t *testing.T) {
	old := `{"hooks": {"Stop": [], "Stop": []}}`
	out, note, err := mergeSettings([]byte(old), testStop, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "rewrote the whole file") {
		t.Errorf("note = %q, want the rewrite fallback", note)
	}
	if got := stopCommands(t, out); len(got) != 1 || got[0] != testHook.Command {
		t.Errorf("Stop commands after fallback = %q", got)
	}
}
