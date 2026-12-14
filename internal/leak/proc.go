package leak

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// pipeGrace is how long to keep reading a command's output after it exits:
// a child it leaves behind can hold the pipe open, and the hook must not
// outlive Claude Code's timeout, which would let the command run unscanned.
const pipeGrace = 2 * time.Second

// run runs name with args in dir, in its own process group, and returns its
// stdout. When ctx ends the whole group is killed, and so is anything left in
// it after the command exits. A failure returns stdout too, with stderr in
// the error, since bd reports some errors on stdout as JSON.
func run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	return runInput(ctx, dir, nil, nil, name, args...)
}

// runInput is run with stdin as the command's standard input (none if nil)
// and env added to its environment.
func runInput(ctx context.Context, dir string, stdin []byte, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = pipeGrace
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // reap what it left (ESRCH when none)
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
