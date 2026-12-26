package tea

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Fixes: https://github.com/charmbracelet/bubbletea/issues/1541
func TestCursedRenderer_viewTabs(t *testing.T) {
	t.Parallel()

	const w, h = 32, 3
	for _, tt := range []struct {
		name   string
		method ansi.Method
		view   string
		want   []string
	}{
		{"between words", ansi.WcWidth, "Hi\tthere", []string{"Hi      there"}},
		{"leading", ansi.WcWidth, "\tx", []string{"        x"}},
		{"on a tab stop", ansi.WcWidth, "12345678\tx", []string{"12345678        x"}},
		{"several on a line", ansi.WcWidth, "a\tb\t\tc", []string{"a       b               c"}},
		{"stops restart on each line", ansi.WcWidth, "abc\tx\nab\ty\r\n\tz", []string{"abc     x", "ab      y", "        z"}},
		{"styles take no columns", ansi.WcWidth, "\x1b[1;31mab\x1b[m\tx", []string{"ab      x"}},
		{"links take no columns", ansi.WcWidth, "\x1b]8;;https://a.b/\x07ab\x1b]8;;\x07\tx", []string{"ab      x"}},
		{"wide runes", ansi.WcWidth, "世界\tx", []string{"世界    x"}},
		{"grapheme clusters", ansi.GraphemeWidth, "👩‍🚀\tx", []string{"👩‍🚀      x"}},
		{"after a cut off CSI", ansi.WcWidth, "ab\x1b[3\txyz\nz", []string{"ab      xyz", "z"}},
		{"after a cut off DCS", ansi.WcWidth, "ab\x1bP\txyz\nz", []string{"ab      xyz", "z"}},
		{"after a lone escape", ansi.WcWidth, "ab\x1b\txyz\nz", []string{"ab      xyz", "z"}},
		{"past the right edge", ansi.WcWidth, "1234567890123456789012345678\tx", []string{"1234567890123456789012345678"}},
	} {
		for _, altScreen := range []bool{false, true} {
			name := tt.name + "/inline"
			if altScreen {
				name = tt.name + "/altscreen"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				em := newTestEmulator(w, h)
				r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
				r.setWidthMethod(tt.method)
				r.start()

				v := NewView(tt.view)
				v.AltScreen = altScreen
				r.render(v)
				if _, err := r.flush(false); err != nil {
					t.Fatal(err)
				}

				for y, want := range tt.want {
					if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
						t.Errorf("row %d:\n got %q\nwant %q", y, got, want)
					}
				}
			})
		}
	}
}

// A tab inside an escape sequence is data for the terminal, not text.
func TestCursedRenderer_viewTabsInSequence(t *testing.T) {
	t.Parallel()

	const seq = "\x1b_a\tb\x1b\\"
	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 32, 3)
	r.start()
	r.render(NewView(seq + "x\ty"))
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, seq) {
		t.Fatalf("output %q does not have the sequence %q", got, seq)
	}
}
