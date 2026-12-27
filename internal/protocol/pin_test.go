package protocol

import (
	"strings"
	"testing"
)

func TestPinWarning(t *testing.T) {
	const differs, cannot = "pins doneness", "cannot be compared"
	for _, tt := range []struct {
		name, pin, running string
		want               string // "" for no warning
	}{
		{"same", "v1.2.3", "v1.2.3", ""},
		{"same without the v", "`1.2.3`.", "v1.2.3", ""},
		{"same prerelease", "v1.2.3-rc.1", "v1.2.3-rc.1", ""},
		{"older pin", "v1.2.2", "v1.2.3", differs},
		{"newer pin", "v1.3.0, on purpose", "v1.2.3", differs},
		{"prerelease of the pin", "v1.2.3", "v1.2.3-rc.1", differs},
		{"no stamp", "v1.2.3", "(devel)", cannot},
		{"commit after a tag", "v1.2.3", "v1.2.4-0.20261227101112-0123456789ab", cannot},
		{"commit after a prerelease", "v1.2.3", "v1.2.3-rc.1.0.20261227101112-0123456789ab", cannot},
		{"commit with no tag", "v1.2.3", "v0.0.0-20261227101112-0123456789ab", cannot},
		{"edited tag", "v1.2.3", "v1.2.3+dirty", cannot},
		{"none", "none", "v1.2.3", ""},
		{"none, untagged", "none.", "(devel)", ""},
		{"not a version", "latest", "v1.2.3", ""}, // Check reports it
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := PinWarning([]byte(valid+"- **Harness version:** "+tt.pin+"\n"), tt.running)
			if (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	for _, running := range []string{"v1.2.3", "(devel)"} {
		if got := PinWarning([]byte(valid), running); got != "" {
			t.Errorf("no pin, running %s: %q", running, got)
		}
	}
}

func TestOlder(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"v0.9.0", "0.10.0", true}, {"v0.10.0", "v0.9.0", false}, {"v1.2.3", "v1.2.4-rc.1", true},
		{"v1.2.4", "v1.2.4-rc.1", false}, {"v1.0.0", "v1.0.0", false}, {"v0.1.0", "none", false},
	} {
		if got := Older(tt.a, tt.b); got != tt.want {
			t.Errorf("Older(%s, %s) = %v", tt.a, tt.b, got)
		}
	}
}

func TestSetPin(t *testing.T) {
	const label = "- **Harness version:**"
	for _, tt := range []struct{ name, file, want string }{
		{"plain", valid + label + " v1.2.3\n", valid + label + " v2.0.0\n"},
		{"backticks and prose", valid + label + " `v1.2.3`, since v1.2.3 fixed it\n- **Claim tool:** bd\n", valid + label + " `v2.0.0`, since v1.2.3 fixed it\n- **Claim tool:** bd\n"},
		{"none", valid + label + " none.\n", valid + label + " v2.0.0.\n"},
		{"below the label", valid + label + "\n\n  v1.2.3\n", valid + label + "\n\n  v2.0.0\n"},
		{"no final newline", valid + label + " 1.2.3", valid + label + " v2.0.0"},
		{"first line, byte-order mark", bom + label + " v1.2.3\n" + valid, bom + label + " v2.0.0\n" + valid},
		{"CRLF", strings.ReplaceAll(valid+label+" v1.2.3\n", "\n", "\r\n"), strings.ReplaceAll(valid+label+" v2.0.0\n", "\n", "\r\n")},
		{"also in a code block", "```\n" + label + " v1.2.3\n```\n" + valid + label + " v1.2.3\n", "```\n" + label + " v1.2.3\n```\n" + valid + label + " v2.0.0\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SetPin([]byte(tt.file), "v2.0.0")
			if err != nil || string(got) != tt.want {
				t.Errorf("got %v\n%q\nwant\n%q", err, got, tt.want)
			}
		})
	}
	for name, file := range map[string]string{
		"no pin":        valid,
		"two pins":      valid + label + " v1.0.0\n" + label + " v1.0.0\n",
		"empty":         valid + label + "\n",
		"comment first": valid + label + "\n  <!-- why -->\n  v1.2.3\n",
	} {
		if got, err := SetPin([]byte(file), "v2.0.0"); err == nil {
			t.Errorf("%s: no error, got\n%s", name, got)
		}
	}
}
