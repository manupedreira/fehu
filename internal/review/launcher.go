package review

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Process is a running agent. Stdin and Stdout carry the protocol.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.Reader
	// Wait releases the process; Kill stops it if it does not exit on its own.
	Wait func() error
	Kill func()
}

// Launcher starts one agent process for one review.
type Launcher interface {
	Launch(ctx context.Context) (Process, error)
}

// ExecLauncher starts the agent as a child process.
type ExecLauncher struct {
	Command []string // program and arguments
	Dir     string
	Env     []string // extra variables, for example the API key
	Stderr  io.Writer
}

var ErrNoAgent = errors.New("no agent command is configured (agent.command)")

func (l ExecLauncher) Launch(ctx context.Context) (Process, error) {
	if len(l.Command) == 0 {
		return Process{}, ErrNoAgent
	}
	cmd := exec.CommandContext(ctx, l.Command[0], l.Command[1:]...)
	cmd.Dir = l.Dir
	cmd.Env = append(os.Environ(), l.Env...)
	cmd.Stderr = l.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Process{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Process{}, err
	}
	if err := cmd.Start(); err != nil {
		return Process{}, fmt.Errorf("start agent: %w", err)
	}
	return Process{
		Stdin: stdin, Stdout: stdout,
		Wait: cmd.Wait,
		Kill: func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		},
	}, nil
}
