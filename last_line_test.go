package tea

import (
	"strings"
	"testing"
)

// What's printed after the program ends must not overwrite the last line of
// its view. See #304.
func TestCursedRenderer_closeKeepsLastLine(t *testing.T) {
	t.Parallel()

	const w, h = 20, 4
	for name, tt := range map[string]struct {
		view      string
		altScreen bool
		want      []string
	}{
		"no newline":         {"one\ntwo", false, []string{"one", "two", "$", ""}},
		"newline":            {"one\ntwo\n", false, []string{"one", "two", "$", ""}},
		"blank line":         {"one\n\n", false, []string{"one", "", "$", ""}},
		"style after it":     {"one\n\x1b[m", false, []string{"one", "$", "", ""}},
		"full line":          {strings.Repeat("x", w), false, []string{strings.Repeat("x", w), "$", "", ""}},
		"fills the terminal": {"1\n2\n3\n4", false, []string{"2", "3", "4", "$"}},
		"empty":              {"", false, []string{"$", "", "", ""}},
		"alt screen":         {"one\ntwo", true, []string{"$", "", "", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			em := newTestEmulator(w, h)
			r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
			r.start()
			v := NewView(tt.view)
			v.AltScreen = tt.altScreen
			r.render(v)
			if _, err := r.flush(true); err != nil {
				t.Fatal(err)
			}
			if err := r.close(true); err != nil {
				t.Fatal(err)
			}
			_, _ = em.Write([]byte("$"))

			for y, want := range tt.want {
				if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
					t.Errorf("row %d: got %q, want %q", y, got, want)
				}
			}
		})
	}
}

// A program that releases the terminal and takes it back draws its view where
// it was, and one that runs again draws below the last frame.
func TestLastLineOnResumeAndRerun(t *testing.T) {
	t.Parallel()

	const w, h = 20, 6
	em := newTestEmulator(w, h)
	r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
	draw := func(view string) {
		t.Helper()
		r.start()
		r.render(NewView(view))
		if _, err := r.flush(true); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string, rows ...string) {
		t.Helper()
		for y, want := range rows {
			if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
				t.Errorf("%s: row %d: got %q, want %q", when, y, got, want)
			}
		}
	}

	draw("one\ntwo")
	if err := r.close(false); err != nil {
		t.Fatal(err)
	}
	draw("one\ntwo")
	check("resume", "one", "two", "", "")
	if err := r.close(true); err != nil {
		t.Fatal(err)
	}
	draw("1\n2\n")
	check("rerun", "one", "two", "1", "2", "")
	if err := r.close(true); err != nil {
		t.Fatal(err)
	}
	draw("end")
	check("rerun after a newline", "one", "two", "1", "2", "end")
}

type lastLineModel struct{ init Cmd }

func (m lastLineModel) Init() Cmd               { return m.init }
func (m lastLineModel) Update(Msg) (Model, Cmd) { return m, nil }
func (lastLineModel) View() View                { return NewView("one\ntwo") }

// The same through a program, also when it ends without taking the terminal
// back.
func TestProgramKeepsLastLine(t *testing.T) {
	t.Parallel()

	for _, released := range []bool{false, true} {
		em := newTestEmulator(20, 6)
		var p *Program
		p = NewProgram(lastLineModel{init: func() Msg {
			if released {
				if err := p.ReleaseTerminal(); err != nil {
					t.Error(err)
				}
			}
			return Quit()
		}}, WithInput(nil), WithOutput(em), WithWindowSize(20, 6),
			WithEnvironment([]string{"TERM=xterm-256color"}))
		if _, err := p.Run(); err != nil {
			t.Fatal(err)
		}
		_, _ = em.Write([]byte("\r$"))
		for y, want := range []string{"one", "two", "$"} {
			if got := strings.TrimSpace(emulatorRow(em, y)); got != want {
				t.Errorf("released %v: row %d: got %q, want %q", released, y, got, want)
			}
		}
	}
}
