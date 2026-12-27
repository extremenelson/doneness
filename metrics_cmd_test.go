package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestMetricsExitCodes: 0 complete, 1 printed without the host's data, 2
// error, with stand-ins for bd and gh on PATH.
func TestMetricsExitCodes(t *testing.T) {
	const (
		bead = `[{"id":"t-1","status":"closed","comments":[{"created_at":"2026-12-02T10:00:00Z",` +
			`"text":"loop-run:20261202T100000Z-11 mr: https://github.com/o/r/pull/1"}]}]`
		bdOK   = "#!/bin/sh\necho '" + bead + "'\n"
		ghOK   = "#!/bin/sh\necho '[]'\n"
		failed = "#!/bin/sh\necho no >&2\nexit 1\n"
	)
	for _, tt := range []struct {
		name, bd, gh string
		args         []string
		want         int
	}{
		{"complete", bdOK, ghOK, nil, 0},
		{"complete JSON", bdOK, ghOK, []string{"--json"}, 0},
		{"host unreadable", bdOK, failed, []string{"--json"}, 1},
		{"ledger unreadable", failed, ghOK, nil, 2},
		{"no days", bdOK, ghOK, []string{"--days", "0"}, 2},
		{"too many days", bdOK, ghOK, []string{"--days", "36501"}, 2},
		{"stray argument", bdOK, ghOK, []string{"extra"}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			repo, bin := t.TempDir(), t.TempDir()
			gitOut(t, repo, "init", "-q")
			gitOut(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
			for name, script := range map[string]string{"bd": tt.bd, "gh": tt.gh} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Chdir(repo)

			err := run(append([]string{"metrics"}, tt.args...))
			got := 0
			var ec exitCode
			if errors.As(err, &ec) {
				got = int(ec)
			} else if err != nil {
				t.Fatalf("run returned a non-exit error: %v", err)
			}
			if got != tt.want {
				t.Errorf("exit code = %d, want %d", got, tt.want)
			}
		})
	}
}
