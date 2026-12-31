package tea

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

type altScreenPanicMsg struct{}

// altScreenPanicModel runs cmd once its first view is on the alternate screen.
type altScreenPanicModel struct{ cmd Cmd }

func (altScreenPanicModel) Init() Cmd {
	return Tick(100*time.Millisecond, func(time.Time) Msg { return altScreenPanicMsg{} })
}

func (m altScreenPanicModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(altScreenPanicMsg); ok {
		return m, m.cmd
	}
	return m, nil
}

func (altScreenPanicModel) View() View {
	v := NewView("hello")
	v.AltScreen = true
	return v
}

// Traces printed on the alternate screen are lost when the program leaves it.
//
// Not parallel: it replaces os.Stderr.
func TestPanicTraceAfterAltScreen(t *testing.T) {
	boom := func() Msg { panic("boom") }
	for _, tc := range []struct {
		name string
		cmd  Cmd
	}{
		{"command", boom},
		// One panic only: a second may be logged after Run returns, and race the
		// restoring of os.Stderr.
		{"batch", func() Msg { return BatchMsg{boom} }},
		{"sequence", func() Msg { return sequenceMsg{boom} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "output")
			if err != nil {
				t.Skipf("no temporary files: %v", err)
			}
			defer f.Close() //nolint:errcheck

			stderr := os.Stderr
			os.Stderr = f
			defer func() { os.Stderr = stderr }()

			p := NewProgram(altScreenPanicModel{tc.cmd}, WithInput(nil), WithOutput(f),
				WithWindowSize(80, 24), WithEnvironment([]string{"TERM=xterm-256color"}))
			if _, err := p.Run(); err == nil {
				t.Fatal("Run returned no error after a panic")
			}

			out, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			trace := strings.Index(string(out), "Caught panic")
			exit := strings.LastIndex(string(out), ansi.ResetModeAltScreenSaveCursor)
			if trace < 0 || exit < 0 {
				t.Fatalf("missing trace (%d) or alternate screen exit (%d)", trace, exit)
			}
			if trace < exit {
				t.Error("trace was printed before leaving the alternate screen")
			}
		})
	}
}

type lateMsg struct{}

func TestLateMessageAcrossRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wrap func(Cmd) Cmd
	}{
		{"command", func(c Cmd) Cmd { return c }},
		{"batch", func(c Cmd) Cmd { return func() Msg { return BatchMsg{c} } }},
		{"sequence", func(c Cmd) Cmd { return func() Msg { return sequenceMsg{c} } }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const late = 50 // enough that a random select would deliver some
			started, release := make(chan struct{}, late), make(chan struct{})
			cmds := make(BatchMsg, late)
			for i := range cmds {
				cmds[i] = tc.wrap(func() Msg {
					started <- struct{}{}
					<-release
					return lateMsg{}
				})
			}

			m := &lateModel{init: func() Msg { return cmds }}
			p := NewProgram(m, WithInput(nil), WithOutput(io.Discard), WithoutRenderer(), WithoutSignals())
			go func() {
				for range late {
					<-started
				}
				p.Quit()
			}()
			if _, err := p.Run(); err != nil {
				t.Fatalf("first run: %v", err)
			}

			m.init = func() Msg {
				close(release)
				time.Sleep(100 * time.Millisecond)
				return Quit()
			}
			if _, err := p.Run(); err != nil {
				t.Fatalf("second run: %v", err)
			}
			if m.late > 0 {
				t.Errorf("second run got %d messages of the first", m.late)
			}
		})
	}
}

type lateModel struct {
	init Cmd
	late int
}

func (m *lateModel) Init() Cmd { return m.init }

func (m *lateModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(lateMsg); ok {
		m.late++
	}
	return m, nil
}

func (*lateModel) View() View { return NewView("") }
