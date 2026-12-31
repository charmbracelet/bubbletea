package tea

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

type rawModel struct{ cmd Cmd }

func (m rawModel) Init() Cmd               { return m.cmd }
func (m rawModel) Update(Msg) (Model, Cmd) { return m, nil }
func (rawModel) View() View {
	v := NewView("hello")
	v.AltScreen = true
	return v
}

type nopCommand struct{}

func (nopCommand) Run() error          { return nil }
func (nopCommand) SetStdin(io.Reader)  {}
func (nopCommand) SetStdout(io.Writer) {}
func (nopCommand) SetStderr(io.Writer) {}

// Output still queued when the program lets go of the terminal is written to
// the program's screen, even when no frame was drawn yet. See #1909.
func TestRawBeforeLeavingAltScreen(t *testing.T) {
	t.Parallel()

	const mark = "\x1b_RAWMARK\x1b\\"
	for _, tc := range []struct {
		name string
		next Cmd
	}{
		{"quit", Quit},
		{"exec", Exec(nopCommand{}, func(error) Msg { return QuitMsg{} })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			p := NewProgram(rawModel{Sequence(Raw(mark), tc.next)}, WithFPS(1), WithWindowSize(80, 24),
				WithEnvironment([]string{"TERM=xterm-256color"}), WithInput(&bytes.Buffer{}), WithOutput(&out))
			if _, err := p.Run(); err != nil {
				t.Fatal(err)
			}

			s := out.String()
			enter, raw, exit := strings.Index(s, ansi.SetModeAltScreenSaveCursor), strings.Index(s, mark), strings.Index(s, ansi.ResetModeAltScreenSaveCursor)
			if enter < 0 || raw < enter || exit < raw {
				t.Errorf("raw output at %d, want it between entering the alternate screen at %d and leaving it at %d: %q", raw, enter, exit, s)
			}
		})
	}
}
