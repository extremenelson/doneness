package leak

import "testing"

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
