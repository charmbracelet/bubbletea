package tea

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// probeTerminal answers mode and width queries like a terminal does.
type probeTerminal struct {
	mu      sync.Mutex
	out     bytes.Buffer
	input   io.Writer
	mode    string   // the answer about mode 2027
	answers []string // the answers to the width probes
	probes  int
}

func (f *probeTerminal) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out.Write(b)
	var reply string
	if strings.Contains(string(b), ansi.RequestModeUnicodeCore) {
		reply += f.mode
	}
	for range strings.Count(string(b), ansi.SetModeAutoWrap+ansi.RequestPrimaryDeviceAttributes) {
		reply += f.answers[min(f.probes, len(f.answers)-1)]
		f.probes++
	}
	if reply != "" {
		go io.WriteString(f.input, reply) //nolint:errcheck
	}
	return len(b), nil
}

func (f *probeTerminal) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.String()
}

type probeModel struct {
	mu    *sync.Mutex
	stray *[]Msg
	width *[]ansi.Method
}

func (m probeModel) Init() Cmd {
	return Tick(300*time.Millisecond, func(time.Time) Msg { return Quit() })
}

func (m probeModel) Update(msg Msg) (Model, Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch msg := msg.(type) {
	case CursorPositionMsg, KeyPressMsg:
		*m.stray = append(*m.stray, msg)
	case WidthMethodMsg:
		*m.width = append(*m.width, msg.Method)
	}
	return m, nil
}

func (m probeModel) View() View {
	v := NewView("स्त्री|")
	v.AltScreen = true
	return v
}

func TestWidthProbe(t *testing.T) {
	t.Parallel()
	const (
		tmux    = "\x1b[1;1R\x1b[1;6R\x1b[1;3R\x1b[1;4R\x1b[?1;2c" // on the first row, where it looks like F3
		ghostty = "\x1b[4;1R\x1b[4;6R\x1b[4;3R\x1b[4;3R\x1b[?62c"
		vte     = "\x1b[4;1R\x1b[4;6R\x1b[4;2R\x1b[4;5R\x1b[?62c"
	)
	for _, tt := range []struct {
		name    string
		mode    string
		answers []string
		probes  int
		want    []ansi.Method
	}{
		{"no clustering", "\x1b[?2027;4$y", []string{vte}, 1, nil},
		{"clusters without saying so", "\x1b[?2027;0$y", []string{tmux}, 1, []ansi.Method{ansi.NoMarksWidth}},
		{"clustering on", "\x1b[?2027;1$y", []string{ghostty}, 1, []ansi.Method{ansi.CappedWidth}},
		{"clustering turned on", "\x1b[?2027;2$y", []string{vte, ghostty}, 2, []ansi.Method{ansi.CappedWidth}},
		{"no cursor reports", "", []string{"\x1b[?1;2c"}, 1, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			term := &probeTerminal{input: pw, mode: tt.mode, answers: tt.answers}
			var mu sync.Mutex
			var stray []Msg
			var got []ansi.Method
			p := NewProgram(probeModel{&mu, &stray, &got},
				WithContext(t.Context()),
				WithInput(pr),
				WithOutput(term),
				WithEnvironment([]string{"TERM=xterm-256color"}),
				WithWindowSize(20, 3),
				WithoutSignals(),
			)
			if _, err := p.Run(); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(stray) > 0 {
				t.Errorf("the program got the probe's answers: %v", stray)
			}
			if len(got) != len(tt.want) || len(got) > 0 && got[0] != tt.want[0] {
				t.Errorf("width methods = %v, want %v", got, tt.want)
			}
			if term.probes != tt.probes {
				t.Errorf("probed %d times, want %d", term.probes, tt.probes)
			}
			if out := term.String(); !strings.Contains(out, "|") {
				t.Errorf("the view wasn't drawn: %q", out)
			}
		})
	}
}

// Without input there is no answer to wait for.
func TestWidthProbeWithoutInput(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := NewProgram(quitModel{}, WithInput(nil), WithOutput(&out), WithEnvironment([]string{"TERM=xterm-256color"}))
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if p.da1Pending.Load() != 0 {
		t.Errorf("waiting for %d DA1 answers", p.da1Pending.Load())
	}
	if strings.Contains(out.String(), ansi.RequestCursorPositionReport) {
		t.Errorf("probed without input: %q", out.String())
	}
}
