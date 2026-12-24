package leak

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	cmd, stderr := command(ctx, dir, stdin, env, name, args)
	out, err := cmd.Output()
	if cmd.Process != nil {
		killGroup(cmd) // reap what it left
	}
	return out, cmdErr(cmd, err, stderr)
}

// runStream is runInput for output too large to hold: read is given the
// command's stdout as it is written, and must read it to its end or return
// an error, which stops the command and is returned, with its stderr, in
// place of the command's own; ctx's error is returned in place of both, since
// a stopped command cuts read's input short. After the command exits, a child
// that keeps stdout open is waited for until ctx ends (and pipeGrace more, if
// it left the process group), where runInput stops at pipeGrace: output cut
// short here must not read as a clean scan.
func runStream(ctx context.Context, dir string, stdin []byte, read func(io.Reader) error, name string, args ...string) error {
	cmd, stderr := command(ctx, dir, stdin, nil, name, args)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return cmdErr(cmd, err, stderr)
	}
	readErr := read(stdout)
	if readErr != nil {
		killGroup(cmd)
	}
	err = cmd.Wait()
	killGroup(cmd) // reap what it left
	why := strings.TrimSpace(stderr.String())
	switch {
	case readErr != nil && ctx.Err() != nil:
		return cmdErr(cmd, ctx.Err(), stderr)
	case readErr != nil && why != "":
		return fmt.Errorf("%w: %s", readErr, why)
	case readErr != nil:
		return readErr
	}
	return cmdErr(cmd, err, stderr)
}

// command is the command run, runInput and runStream start, in its own
// process group, which is killed when ctx ends, with its stderr.
func command(ctx context.Context, dir string, stdin []byte, env []string, name string, args []string) (*exec.Cmd, *bytes.Buffer) {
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
	return cmd, &stderr
}

// killGroup kills a started command's process group (ESRCH when none).
func killGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// cmdErr is how a command's failure is reported: with its arguments and
// stderr. A command that exited but left its pipes open did not fail.
func cmdErr(cmd *exec.Cmd, err error, stderr *bytes.Buffer) error {
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, strings.TrimSpace(stderr.String()))
}
