package tea

import (
	"context"
	"io"
	"os"
	"sync/atomic"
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

// slowSizeTerminal is a terminal that takes a while to give its file
// descriptor once, after it is armed.
type slowSizeTerminal struct {
	*os.File
	armed atomic.Bool
	done  atomic.Bool
}

func (f *slowSizeTerminal) Fd() uintptr {
	if f.armed.CompareAndSwap(true, false) {
		time.Sleep(300 * time.Millisecond)
		f.done.Store(true)
	}
	return f.File.Fd()
}

type armCommand struct {
	shortExecCommand
	out *slowSizeTerminal
}

func (c armCommand) Run() error { c.out.armed.Store(true); return nil }

type cmdModel struct{ cmd Cmd }

func (m cmdModel) Init() Cmd               { return m.cmd }
func (m cmdModel) Update(Msg) (Model, Cmd) { return m, nil }
func (cmdModel) View() View                { return NewView("") }

// The caller may close the terminal as soon as Run returns, so nothing may
// still be reading its size then.
func TestRunWaitsForWindowSize(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cmd  func(*slowSizeTerminal) Cmd
	}{
		{"request", func(out *slowSizeTerminal) Cmd {
			return func() Msg { out.armed.Store(true); return RequestWindowSize() }
		}},
		{"exec", func(out *slowSizeTerminal) Cmd {
			return Exec(armCommand{out: out}, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			pts := openPty(t)
			out := &slowSizeTerminal{File: pts}
			p := NewProgram(cmdModel{Sequence(tc.cmd(out), Quit)}, WithContext(ctx), WithInput(pts), WithOutput(out),
				WithEnvironment([]string{"TERM=xterm-256color", "SSH_TTY=/dev/pts/0"}))
			if _, err := p.Run(); err != nil {
				t.Fatal(err)
			}
			if !out.done.Load() {
				t.Error("Run returned before the window size was read")
			}
		})
	}
}
