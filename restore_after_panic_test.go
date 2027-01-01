package tea

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

type stuckMsg struct{}

// stuckModel waits in Update until release is closed.
type stuckModel struct {
	cmd     Cmd
	stuck   chan struct{}
	release chan struct{}
}

func (m stuckModel) Init() Cmd { return m.cmd }
func (m stuckModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(stuckMsg); ok {
		close(m.stuck)
		<-m.release
	}
	return m, nil
}

func (stuckModel) View() View {
	v := NewView("view")
	v.AltScreen = true
	return v
}

// waitForOutput waits until out has s and reports whether it does.
func waitForOutput(out *safeBuffer, s string) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.since(0), s) {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// A program whose Update never returns can't restore the terminal at the end
// of Run, so a command that panics meanwhile has to.
func TestPanicRestoresTerminalWhileUpdateIsStuck(t *testing.T) {
	t.Parallel()

	for name, wrap := range map[string]func(Cmd) Cmd{
		"command":  func(cmd Cmd) Cmd { return cmd },
		"sequence": func(cmd Cmd) Cmd { return Sequence(cmd, cmd) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out safeBuffer
			m := stuckModel{stuck: make(chan struct{}), release: make(chan struct{})}
			m.cmd = Batch(
				func() Msg { return stuckMsg{} },
				wrap(func() Msg {
					<-m.stuck
					waitForOutput(&out, ansi.SetModeBracketedPaste) // the first frame
					panic("expected by the test")
				}),
			)
			p := NewProgram(m, WithInput(nil), WithOutput(&out), WithWindowSize(20, 5),
				WithEnvironment([]string{"TERM=xterm-256color"}), WithoutSignals())
			done := make(chan error, 1)
			go func() {
				_, err := p.Run()
				done <- err
			}()

			<-m.stuck
			if !waitForOutput(&out, ansi.ResetModeBracketedPaste) {
				t.Errorf("the terminal was not restored: %q", out.since(0))
			}

			close(m.release)
			if err := <-done; !errors.Is(err, ErrProgramPanic) {
				t.Errorf("expected ErrProgramPanic, got %v", err)
			}
		})
	}
}

// dyingCommand changes the terminal and ends without changing it back, as one
// that is killed does.
type dyingCommand struct {
	out io.Writer
	end func()
}

func (c *dyingCommand) SetStdin(io.Reader)    {}
func (c *dyingCommand) SetStdout(w io.Writer) { c.out = w }
func (c *dyingCommand) SetStderr(io.Writer)   {}
func (c *dyingCommand) Run() error {
	_, err := io.WriteString(c.out, ansi.SetModeAltScreenSaveCursor+ansi.HideCursor+ansi.SetModeBracketedPaste)
	c.end()
	return err //nolint:wrapcheck
}

func TestTerminalRestoredWhenExecEndsTheProgram(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		end  func(context.CancelFunc)
		want error
	}{
		{"cancel", func(cancel context.CancelFunc) { cancel() }, context.Canceled},
		{"panic", func(context.CancelFunc) { panic("expected by the test") }, ErrProgramPanic},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var out safeBuffer
			m := stuckModel{cmd: Exec(&dyingCommand{end: func() { tt.end(cancel) }}, nil)}
			_, err := NewProgram(m, WithContext(ctx), WithInput(&bytes.Buffer{}), WithOutput(&out), WithWindowSize(20, 5),
				WithEnvironment([]string{"TERM=xterm-256color"}), WithoutSignals()).Run()
			if !errors.Is(err, tt.want) {
				t.Fatalf("expected %v, got %v", tt.want, err)
			}

			s := out.since(0)
			for _, mode := range []struct{ name, set, reset string }{
				{"alt screen", ansi.SetModeAltScreenSaveCursor, ansi.ResetModeAltScreenSaveCursor},
				{"hidden cursor", ansi.HideCursor, ansi.ShowCursor},
				{"bracketed paste", ansi.SetModeBracketedPaste, ansi.ResetModeBracketedPaste},
				{"modifyOtherKeys", ansi.SetModifyOtherKeys2, ansi.ResetModifyOtherKeys},
				{"Kitty keyboard", ansi.PushKittyKeyboard(1), ansi.PopKittyKeyboard(1)},
			} {
				if !strings.Contains(s, mode.set) {
					t.Errorf("%s was never on: %q", mode.name, s)
				}
				if strings.LastIndex(s, mode.set) > strings.LastIndex(s, mode.reset) {
					t.Errorf("%s was left on: %q", mode.name, s)
				}
			}
			if push, pop := strings.Count(s, ansi.PushKittyKeyboard(1)), strings.Count(s, ansi.PopKittyKeyboard(1)); push != pop {
				t.Errorf("%d pushes and %d pops of the Kitty keyboard", push, pop)
			}
		})
	}
}
