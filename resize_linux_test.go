package tea

import (
	"context"
	"io"
	"syscall"
	"testing"
	"time"
)

// sizeRequestsModel asks for the window size several times at once. It quits
// when it has the answer to each request and the size the program starts with.
type sizeRequestsModel struct{ requests, answers int }

func (m sizeRequestsModel) Init() Cmd {
	cmds := make([]Cmd, m.requests)
	for i := range cmds {
		cmds[i] = RequestWindowSize
	}
	return Batch(cmds...)
}

func (m sizeRequestsModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(WindowSizeMsg); ok {
		m.answers++
		if m.answers == m.requests+1 {
			return m, Quit
		}
	}
	return m, nil
}

func (m sizeRequestsModel) View() View { return NewView("") }

// TestConcurrentWindowSizeRequests checks that window size requests can run at
// the same time. Each one checks the size in a goroutine of its own, so this
// fails under the race detector if they share state.
func TestConcurrentWindowSizeRequests(t *testing.T) {
	t.Parallel()
	pts := openPty(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	p := NewProgram(sizeRequestsModel{requests: 20}, WithContext(ctx), WithInput(pts), WithOutput(pts))
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
}

type shortExecCommand struct{}

func (shortExecCommand) Run() error          { time.Sleep(2 * time.Millisecond); return nil }
func (shortExecCommand) SetStdin(io.Reader)  {}
func (shortExecCommand) SetStdout(io.Writer) {}
func (shortExecCommand) SetStderr(io.Writer) {}

// execLoopModel runs that many commands in a row, then quits.
type execLoopModel int

func (m execLoopModel) Init() Cmd {
	return Exec(shortExecCommand{}, func(err error) Msg { return execFinishedMsg{err} })
}

func (m execLoopModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(execFinishedMsg); ok {
		if m--; m == 0 {
			return m, Quit
		}
		return m, m.Init()
	}
	return m, nil
}

func (m execLoopModel) View() View { return NewView("") }

// The resize listener keeps running while Exec restores the terminal, so this
// fails under the race detector if they share state. See #1943.
func TestResizeDuringExec(t *testing.T) {
	pts := openPty(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			_ = syscall.Kill(syscall.Getpid(), syscall.SIGWINCH)
			time.Sleep(300 * time.Microsecond)
		}
	}()

	p := NewProgram(execLoopModel(30), WithContext(ctx), WithInput(pts), WithOutput(pts),
		WithEnvironment([]string{"TERM=xterm-256color", "SSH_TTY=/dev/pts/0"}))
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
}
