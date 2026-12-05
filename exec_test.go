//go:build !js && !wasip1

package tea

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

type testExecModel struct {
	cmd string
	err error
}

type testExecNoInputModel struct{ testExecModel }

func (m *testExecModel) Init() Cmd {
	c := exec.Command(m.cmd) //nolint:gosec
	return ExecProcess(c, func(err error) Msg {
		return execFinishedMsg{err}
	})
}

func (m *testExecNoInputModel) Init() Cmd {
	return ExecProcess(successExecCommand(), func(err error) Msg {
		return execFinishedMsg{err}
	})
}

func (m *testExecModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case execFinishedMsg:
		if msg.err != nil {
			m.err = msg.err
		}
		return m, Quit
	}

	return m, nil
}

func (m *testExecModel) View() View {
	return NewView("\n")
}

type spyRenderer struct {
	renderer
	calledReset bool
}

func TestTeaExec(t *testing.T) {
	type test struct {
		name      string
		cmd       string
		expectErr bool
	}

	// TODO: add more tests for windows
	tests := []test{
		{
			name:      "invalid command",
			cmd:       "invalid",
			expectErr: true,
		},
	}

	if runtime.GOOS != "windows" {
		tests = append(tests, []test{
			{
				name:      "true",
				cmd:       "true",
				expectErr: false,
			},
			{
				name:      "false",
				cmd:       "false",
				expectErr: true,
			},
		}...)
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			var in bytes.Buffer

			m := &testExecModel{cmd: test.cmd}
			p := NewProgram(m,
				WithInput(&in),
				WithOutput(&buf),
			)
			if _, err := p.Run(); err != nil {
				t.Error(err)
			}
			p.renderer = &spyRenderer{renderer: p.renderer}

			if m.err != nil && !test.expectErr {
				t.Errorf("expected no error, got %v", m.err)

				if !p.renderer.(*spyRenderer).calledReset {
					t.Error("expected renderer to be reset")
				}
			}
			if m.err == nil && test.expectErr {
				t.Error("expected error, got nil")
			}
		})
	}
}

func TestTeaExecWithNilInput(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer

	m := &testExecNoInputModel{}
	p := NewProgram(m,
		WithInput(nil),
		WithOutput(&buf),
	)

	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if m.err != nil {
		t.Fatalf("expected no error, got %v", m.err)
	}
}

func TestReleaseTerminalWithNilInputDoesNotWait(t *testing.T) {
	p := NewProgram(&testExecNoInputModel{}, WithInput(nil))

	start := time.Now()
	if err := p.ReleaseTerminal(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
		t.Fatalf("ReleaseTerminal took %s without an input reader", elapsed)
	}
}

// execLeakModel renders a distinctive marker from View() so a test can detect
// whether the renderer flushes the View to stdout when ExecProcess hands the
// terminal to a subprocess. Before the fix for #431, the renderer's final
// flush on releaseTerminal wrote the last View() output to stdout, where it
// persisted after the subprocess exited.
type execLeakModel struct {
	done      bool
	altScreen bool
}

func (m *execLeakModel) Init() Cmd {
	return ExecProcess(successExecCommand(), func(err error) Msg {
		return execFinishedMsg{err}
	})
}

func (m *execLeakModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(execFinishedMsg); ok {
		m.done = true
		return m, Quit
	}
	return m, nil
}

func (m *execLeakModel) View() View {
	v := NewView("EXEC_MARKER")
	if m.done {
		v = NewView("QUIT_MARKER")
	}
	v.AltScreen = m.altScreen
	return v
}

// TestExecProcessDoesNotLeakViewOutput is a regression test for #431: when
// ExecProcess runs a subprocess, the renderer must not flush the last View()
// to stdout. The program renders EXEC_MARKER until the subprocess finishes and
// QUIT_MARKER afterwards, so EXEC_MARKER may only ever reach stdout through
// the exec hand-off. WithFPS(1) makes the renderer's ticker fire once per
// second, so during this short test the only flushes are the ones performed
// when releasing the terminal for the subprocess and when shutting down, which
// keeps the assertion deterministic.
func TestExecProcessDoesNotLeakViewOutput(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	var in bytes.Buffer

	m := &execLeakModel{}
	p := NewProgram(m,
		WithInput(&in),
		WithOutput(&buf),
		WithWindowSize(80, 24),
		WithFPS(1),
	)
	if _, err := p.Run(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "EXEC_MARKER") {
		t.Errorf("View output leaked to stdout before the subprocess ran; the renderer must not flush the last View() when handing the terminal to a subprocess (see #431)")
	}
	if !strings.Contains(out, "QUIT_MARKER") {
		t.Errorf("expected the final View() (QUIT_MARKER) to be rendered on shutdown, got output: %q", out)
	}
}

// TestExecProcessAltscreenNoLeak verifies the #431 fix also holds in alt screen
// mode and that the program leaves the terminal in a clean state. The fix
// preserves the AltScreen flag when blanking the view, so the screen mode is
// restored when the program resumes; every alt screen enter must therefore be
// paired with a leave.
func TestExecProcessAltscreenNoLeak(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	var in bytes.Buffer

	m := &execLeakModel{altScreen: true}
	p := NewProgram(m,
		WithInput(&in),
		WithOutput(&buf),
		WithWindowSize(80, 24),
		WithFPS(1),
	)
	if _, err := p.Run(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "EXEC_MARKER") {
		t.Errorf("alt screen View output leaked to stdout before the subprocess ran (see #431)")
	}
	const (
		enterAlt = "\x1b[?1049h"
		leaveAlt = "\x1b[?1049l"
	)
	enter := strings.Count(out, enterAlt)
	leave := strings.Count(out, leaveAlt)
	if enter == 0 {
		t.Errorf("expected the program to enter the alt screen at least once, got output: %q", out)
	}
	if enter != leave {
		t.Errorf("alt screen enter/leave unbalanced: enters=%d leaves=%d (output: %q)", enter, leave, out)
	}
}

// blockingExecCommand is an ExecCommand that holds the terminal until it is
// released, so that a test can act on the program meanwhile.
type blockingExecCommand struct {
	started chan struct{}
	release chan struct{}
}

func newBlockingExecCommand() *blockingExecCommand {
	return &blockingExecCommand{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (*blockingExecCommand) SetStdin(io.Reader)  {}
func (*blockingExecCommand) SetStdout(io.Writer) {}
func (*blockingExecCommand) SetStderr(io.Writer) {}

func (c *blockingExecCommand) Run() error {
	close(c.started)
	<-c.release
	return nil
}

// execKillModel runs cmd at startup and then does nothing, so that only Kill
// ends the program.
type execKillModel struct{ cmd Cmd }

func (m execKillModel) Init() Cmd               { return m.cmd }
func (m execKillModel) Update(Msg) (Model, Cmd) { return m, nil }
func (m execKillModel) View() View              { return NewView("view") }

// runUntilKilled waits for Run to return the error of a killed program.
func runUntilKilled(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if !errors.Is(err, ErrProgramKilled) {
			t.Fatalf("expected %v, got %v", ErrProgramKilled, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("program did not stop")
	}
}

// TestKillDuringExecKeepsTerminalReleased is a regression test for #1923. A
// program killed while an Exec command holds the terminal must not take the
// terminal back when the command ends: Kill has restored it already, and
// nothing would restore it again, so the shell would be left in raw mode.
func TestKillDuringExecKeepsTerminalReleased(t *testing.T) {
	t.Parallel()

	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer w.Close()

	c := newBlockingExecCommand()
	called := make(chan error, 1)
	cmd := Exec(c, func(err error) Msg {
		called <- err
		return nil
	})
	p := NewProgram(execKillModel{cmd},
		WithInput(in),
		WithOutput(io.Discard),
		WithWindowSize(80, 24),
		WithoutSignalHandler(),
	)
	result := make(chan error, 1)
	go func() { _, err := p.Run(); result <- err }()

	select {
	case <-c.started:
	case <-time.After(5 * time.Second):
		t.Fatal("exec command did not start")
	}
	p.Kill()
	close(c.release)
	runUntilKilled(t, result)

	if p.cancelReader != nil {
		t.Error("the program took the terminal back after it was killed")
	}
	select {
	case err := <-called:
		if err != nil {
			t.Errorf("expected the command's own result, got %v", err)
		}
	default:
		t.Error("the exec callback was not called")
	}
}

// TestKillRacesExec checks that Kill is safe to call while the event loop
// hands the terminal to an Exec command and takes it back (#1923). Kill is
// called as the command is sent, without waiting for the event loop, so it
// runs alongside both. Run it with -race.
func TestKillRacesExec(t *testing.T) {
	t.Parallel()
	for range 20 {
		in, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}

		c := newBlockingExecCommand()
		close(c.release) // The command ends at once.
		execCmd := Exec(c, nil)
		sent := make(chan struct{})
		cmd := func() Msg {
			close(sent)
			return execCmd()
		}
		p := NewProgram(execKillModel{cmd},
			WithInput(in),
			WithOutput(io.Discard),
			WithWindowSize(80, 24),
			WithoutSignalHandler(),
		)
		result := make(chan error, 1)
		go func() { _, err := p.Run(); result <- err }()
		go func() {
			<-sent
			p.Kill()
		}()
		runUntilKilled(t, result)

		if p.cancelReader != nil {
			t.Error("the program took the terminal back after it was killed")
		}
		_ = in.Close()
		_ = w.Close()
	}
}
