//go:build !js && !wasip1

package tea

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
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
// ended, so that a test can act on the program meanwhile.
type blockingExecCommand struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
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

// end ends the command, or lets it end at once if it hasn't started yet.
func (c *blockingExecCommand) end() {
	c.once.Do(func() { close(c.release) })
}

// initCmdModel runs cmd at startup and otherwise does nothing: the program
// ends when it is killed, or when cmd quits it.
type initCmdModel struct {
	cmd       Cmd
	altScreen bool
}

func (m initCmdModel) Init() Cmd               { return m.cmd }
func (m initCmdModel) Update(Msg) (Model, Cmd) { return m, nil }

func (m initCmdModel) View() View {
	v := NewView("view")
	v.AltScreen = m.altScreen
	return v
}

// startExecProgram starts a program of m, which runs c. Its input is a pipe,
// so that it uses the native cancelreader rather than its no-op fallback.
// Cleanup stops the program, ends c and closes the pipe, should the test end
// before the program does.
func startExecProgram(t *testing.T, c *blockingExecCommand, m Model, opts ...ProgramOption) (*Program, <-chan error) {
	t.Helper()
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	opts = append([]ProgramOption{
		WithInput(in),
		WithOutput(io.Discard),
		WithWindowSize(80, 24),
		WithoutSignalHandler(),
	}, opts...)
	p := NewProgram(m, opts...)

	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := p.Run()
		result <- err
	}()
	t.Cleanup(func() {
		p.Kill()
		c.end()
		<-done
		_ = in.Close()
		_ = w.Close()
	})
	return p, result
}

// waitForExec waits for c to start.
func waitForExec(t *testing.T, c *blockingExecCommand) {
	t.Helper()
	select {
	case <-c.started:
	case <-time.After(5 * time.Second):
		t.Fatal("exec command did not start")
	}
}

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

// TestProgramShutdownDuringExec is a regression test for #1923. A program
// that is killed, or whose context is canceled, while an Exec command holds
// the terminal must leave the terminal released: its shutdown has restored
// the terminal, and nothing would restore it again after taking it back. Nor
// may the shutdown write the renderer's reset sequences a second time.
func TestProgramShutdownDuringExec(t *testing.T) {
	t.Parallel()
	for _, kill := range []bool{false, true} {
		name := "context"
		if kill {
			name = "kill"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var out safeBuffer
			c := newBlockingExecCommand()
			called := make(chan error, 1)
			m := initCmdModel{
				cmd: Exec(c, func(err error) Msg {
					called <- err
					return nil
				}),
				altScreen: true,
			}
			p, result := startExecProgram(t, c, m, WithContext(ctx), WithOutput(&out))

			waitForExec(t, c)
			if kill {
				p.Kill()
			} else {
				cancel()
			}
			c.end()
			runUntilKilled(t, result)

			if p.cancelReader != nil {
				t.Error("the program took the terminal back after it shut down")
			}
			select {
			case err := <-called:
				if err != nil {
					t.Errorf("expected the command's own result, got %v", err)
				}
			default:
				t.Error("the exec callback was not called")
			}

			const (
				enterAlt = "\x1b[?1049h"
				leaveAlt = "\x1b[?1049l"
			)
			output := out.since(0)
			enter := strings.Count(output, enterAlt)
			leave := strings.Count(output, leaveAlt)
			if enter == 0 {
				t.Errorf("expected the program to enter the alt screen, got output: %q", output)
			}
			if enter != leave {
				t.Errorf("alt screen enter/leave unbalanced: enters=%d leaves=%d (output: %q)", enter, leave, output)
			}
		})
	}
}

// A program that restores the terminal while a command runs has it back, so a
// shutdown has to clean it up.
func TestKillAfterRestoreTerminalDuringExec(t *testing.T) {
	t.Parallel()
	const (
		enterAlt = "\x1b[?1049h"
		leaveAlt = "\x1b[?1049l"
	)
	var out safeBuffer
	c := newBlockingExecCommand()
	m := initCmdModel{cmd: Exec(c, nil), altScreen: true}
	p, result := startExecProgram(t, c, m, WithOutput(&out))

	waitForExec(t, c)
	if err := p.RestoreTerminal(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for strings.Count(out.since(0), enterAlt) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the alt screen did not come back, got output: %q", out.since(0))
		}
		time.Sleep(time.Millisecond)
	}
	p.Kill()
	c.end()
	runUntilKilled(t, result)

	output := out.since(0)
	enter, leave := strings.Count(output, enterAlt), strings.Count(output, leaveAlt)
	if enter != leave {
		t.Errorf("alt screen enter/leave unbalanced: enters=%d leaves=%d (output: %q)", enter, leave, output)
	}
}

// TestShutdownAfterReleaseTerminalWritesOutput checks that a program that
// called ReleaseTerminal itself, and quits without RestoreTerminal, still
// writes its final output. Only a terminal lent to a command is left alone.
func TestShutdownAfterReleaseTerminalWritesOutput(t *testing.T) {
	t.Parallel()
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close() //nolint:errcheck
	defer w.Close()  //nolint:errcheck

	type releaseMsg struct{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var (
		p   *Program
		out safeBuffer
	)
	p = NewProgram(quitLifecycleModel{onUpdate: func(msg Msg) Cmd {
		if _, ok := msg.(releaseMsg); !ok {
			return nil
		}
		if err := p.ReleaseTerminal(); err != nil {
			t.Error(err)
		}
		return Sequence(Raw("QUEUED"), Println("PRINTED"), Quit)
	}},
		WithContext(ctx),
		WithInput(in),
		WithOutput(&out),
		WithWindowSize(80, 24),
		WithoutSignalHandler(),
	)
	go p.Send(releaseMsg{})
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}

	output := out.since(0)
	for _, want := range []string{"QUEUED", "PRINTED"} {
		if !strings.Contains(output, want) {
			t.Errorf("expected %q in the output, got %q", want, output)
		}
	}
}

// TestKillRacesExec checks that Kill is safe to call while the event loop
// hands the terminal to an Exec command and takes it back (#1923). Kill is
// called as the command is sent, without waiting for the event loop, so it
// runs alongside both. Run it with -race.
func TestKillRacesExec(t *testing.T) {
	t.Parallel()
	for range 20 {
		c := newBlockingExecCommand()
		c.end() // The command ends at once.
		execCmd := Exec(c, nil)
		sent := make(chan struct{})
		m := initCmdModel{cmd: func() Msg {
			close(sent)
			return execCmd()
		}}
		p, result := startExecProgram(t, c, m)
		go func() {
			select {
			case <-sent:
				p.Kill()
			case <-t.Context().Done():
			}
		}()
		runUntilKilled(t, result)

		if p.cancelReader != nil {
			t.Error("the program took the terminal back after it was killed")
		}
	}
}

// TestExecKeepsWithoutSignals checks that a program run WithoutSignals still
// ignores signals once an Exec command gives the terminal back.
func TestExecKeepsWithoutSignals(t *testing.T) {
	t.Parallel()
	c := newBlockingExecCommand()
	c.end()
	m := initCmdModel{cmd: Exec(c, func(error) Msg { return QuitMsg{} })}
	p, result := startExecProgram(t, c, m, WithoutSignals())

	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("program did not stop")
	}
	if !p.ignoringSignals() {
		t.Error("the program handles signals after an Exec command")
	}
}

// TestRunHandlesSignalsAfterKillDuringExec checks that a program killed while
// an Exec command holds the terminal handles signals again when it is run
// anew, although its terminal was left released.
func TestRunHandlesSignalsAfterKillDuringExec(t *testing.T) {
	t.Parallel()
	c := newBlockingExecCommand()
	var (
		p       *Program
		runs    int
		ignored bool
	)
	m := initCmdModel{cmd: func() Msg {
		runs++
		if runs == 1 {
			return Exec(c, nil)()
		}
		ignored = p.ignoringSignals()
		return QuitMsg{}
	}}
	p, result := startExecProgram(t, c, m)

	waitForExec(t, c)
	p.Kill()
	c.end()
	runUntilKilled(t, result)

	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if ignored {
		t.Error("the program ignores signals when run again")
	}
}

// nilExecModel runs cmd from Init, records any error delivered to the exec
// callback, and quits once the callback message arrives (or after initQuit).
type nilExecModel struct {
	cmd      Cmd
	err      error
	finished bool
}

func (m *nilExecModel) Init() Cmd { return m.cmd }

func (m *nilExecModel) Update(msg Msg) (Model, Cmd) {
	if msg, ok := msg.(execFinishedMsg); ok {
		m.err = msg.err
		m.finished = true
		return m, Quit
	}
	return m, nil
}

func (m *nilExecModel) View() View { return NewView("") }

// TestExecNilCommand is a regression test for #1958: a nil ExecCommand or a
// nil *exec.Cmd must be reported to the callback as an error instead of
// panicking in Program.exec after the terminal has already been released.
func TestExecNilCommand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		cmd  Cmd
	}{
		{
			name: "Exec nil",
			cmd: Exec(nil, func(err error) Msg {
				return execFinishedMsg{err}
			}),
		},
		{
			name: "ExecProcess nil",
			cmd: ExecProcess(nil, func(err error) Msg {
				return execFinishedMsg{err}
			}),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var in, out bytes.Buffer
			m := &nilExecModel{cmd: tc.cmd}
			p := NewProgram(m,
				WithInput(&in),
				WithOutput(&out),
			)
			if _, err := p.Run(); err != nil {
				t.Fatalf("unexpected program error: %v", err)
			}
			if !m.finished {
				t.Fatal("expected the exec callback to be called")
			}
			if m.err == nil {
				t.Fatal("expected an error for a nil exec command, got nil")
			}
		})
	}
}

// TestExecNilCommandNilCallback verifies that a nil callback is also safe.
func TestExecNilCommandNilCallback(t *testing.T) {
	t.Parallel()
	var in, out bytes.Buffer
	m := &nilExecModel{cmd: Batch(ExecProcess(nil, nil), Quit)}
	p := NewProgram(m,
		WithInput(&in),
		WithOutput(&out),
	)
	if _, err := p.Run(); err != nil {
		t.Fatalf("unexpected program error: %v", err)
	}
}

// firstReadCommand is an ExecCommand that reports its first read of stdin.
type firstReadCommand struct {
	stdin   io.Reader
	started chan struct{}
	got     chan string
}

func (c *firstReadCommand) SetStdin(r io.Reader) { c.stdin = r }
func (*firstReadCommand) SetStdout(io.Writer)    {}
func (*firstReadCommand) SetStderr(io.Writer)    {}
func (c *firstReadCommand) Run() error {
	close(c.started)
	buf := make([]byte, 16)
	n, err := c.stdin.Read(buf)
	c.got <- string(buf[:n])
	return err
}

// An input that isn't a file, such as an SSH session, can't be interrupted.
// The read the program leaves behind must not take the command's first key.
func TestExecGetsFirstInput(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close() //nolint:errcheck
	c := &firstReadCommand{started: make(chan struct{}), got: make(chan string, 1)}
	m := newInputModel(Exec(c, func(err error) Msg { return execFinishedMsg{err} }))
	p := NewProgram(m, WithInput(pr), WithOutput(io.Discard), WithoutSignalHandler())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()

	_, _ = io.WriteString(pw, "e")
	m.expectKey(t, "e")
	<-c.started
	_, _ = io.WriteString(pw, "a")
	select {
	case got := <-c.got:
		if got != "a" {
			t.Errorf("command read %q, want %q", got, "a")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("command got no input")
	}

	m.expectKey(t, "finished")
	_, _ = io.WriteString(pw, "b")
	m.expectKey(t, "b")
	p.Quit()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestExecProcessInput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	for _, tc := range []struct {
		name, script, input, output string
	}{
		// Nothing is typed: the command's exit alone must resume the program.
		{name: "no input", script: "exit 0"},
		{name: "input", script: "read x; echo got $x", input: "abc\n", output: "got abc\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer pw.Close() //nolint:errcheck
			var out bytes.Buffer
			c := exec.Command("sh", "-c", tc.script)
			c.Stdout = &out
			m := newInputModel(ExecProcess(c, func(err error) Msg { return execFinishedMsg{err} }))
			p := NewProgram(m, WithInput(pr), WithOutput(io.Discard), WithoutSignalHandler())
			done := make(chan error, 1)
			go func() { _, err := p.Run(); done <- err }()

			_, _ = io.WriteString(pw, "e")
			m.expectKey(t, "e")
			if tc.input != "" {
				// Let the program hand off its input first.
				for deadline := time.Now().Add(5 * time.Second); !p.terminalLent.Load(); {
					if time.Now().After(deadline) {
						t.Fatal("program did not hand off the terminal")
					}
					time.Sleep(time.Millisecond)
				}
				_, _ = io.WriteString(pw, tc.input)
			}
			m.expectKey(t, "finished")
			if out.String() != tc.output {
				t.Errorf("command printed %q, want %q", out.String(), tc.output)
			}

			_, _ = io.WriteString(pw, "a")
			m.expectKey(t, "a")
			p.Quit()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExecProcessReportsInputError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs cat")
	}
	want := errors.New("connection reset")
	c := &osExecCommand{Cmd: exec.Command("cat")}
	c.SetStdin((&sharedInput{r: iotest.ErrReader(want)}).newReader())
	if err := c.Run(); !errors.Is(err, want) {
		t.Errorf("got error %v, want %v", err, want)
	}
}

func TestRestoreTerminalBeforeRunDoesNotPanic(t *testing.T) {
	t.Parallel()
	p := NewProgram(&testExecNoInputModel{}, WithInput(nil), WithOutput(io.Discard))
	if err := p.RestoreTerminal(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreTerminalDuringExecDoesNotLeakRendererOrReadLoop(t *testing.T) {
	t.Parallel()
	var out safeBuffer
	c := newBlockingExecCommand()
	m := initCmdModel{cmd: Exec(c, func(error) Msg { return QuitMsg{} })}
	p, result := startExecProgram(t, c, m, WithOutput(&out))

	waitForExec(t, c)
	if err := p.RestoreTerminal(); err != nil {
		t.Fatal(err)
	}
	firstReadLoop := p.readLoopDone

	// Let Exec complete normally; takeBackTerminal calls RestoreTerminal again.
	c.end()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("program did not exit")
	}

	// Unbuffered p.rendererDone must have zero remaining receivers after Run returns.
	select {
	case p.rendererDone <- struct{}{}:
		t.Fatal("leaked renderer goroutine still running after Run returned")
	case <-time.After(50 * time.Millisecond):
	}

	// On Unix, os.Pipe is cancelable by cancelreader, so the first readLoop
	// started before takeBackTerminal must also have exited. On Windows,
	// cancelreader cannot cancel anonymous pipes (only console handles).
	if runtime.GOOS != "windows" {
		select {
		case <-firstReadLoop:
		case <-time.After(time.Second):
			t.Fatal("leaked readLoop goroutine still running after Run returned")
		}
	}
}

func TestRestoreTerminalCancelsActiveCancelReader(t *testing.T) {
	t.Parallel()
	p := NewProgram(&testExecNoInputModel{}, WithInput(strings.NewReader("")), WithOutput(io.Discard))
	r := &shutdownInputReader{cancelable: true}
	p.cancelReader = r
	p.readLoopDone = make(chan struct{})
	close(p.readLoopDone)

	if err := p.RestoreTerminal(); err != nil {
		t.Fatal(err)
	}
	defer p.shutdownInput()

	if r.cancels != 1 || r.closes != 1 {
		t.Fatalf("expected active cancelReader to be canceled and closed once, got cancels=%d closes=%d", r.cancels, r.closes)
	}
}
