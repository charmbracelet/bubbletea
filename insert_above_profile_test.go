package tea

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
)

// Fixes: https://github.com/charmbracelet/bubbletea/issues/1709
func TestCursedRenderer_insertAboveDownsamples(t *testing.T) {
	t.Parallel()

	const colored = "println: \x1b[38;2;255;0;0mred\x1b[m"
	env := []string{"TERM=xterm-256color"}

	t.Run("ascii", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		s := newCursedRenderer(&buf, env, 80, 24)
		s.setColorProfile(colorprofile.Ascii)

		if err := s.insertAbove(colored); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if strings.Contains(out, "\x1b[38;2;255;0;0m") {
			t.Errorf("insertAbove kept a color the profile cannot display: %q", out)
		}
		if !strings.Contains(out, "red") {
			t.Errorf("insertAbove dropped message content: %q", out)
		}
	})

	t.Run("truecolor", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		s := newCursedRenderer(&buf, env, 80, 24)
		s.setColorProfile(colorprofile.TrueColor)

		if err := s.insertAbove(colored); err != nil {
			t.Fatal(err)
		}
		if out := buf.String(); !strings.Contains(out, "\x1b[38;2;255;0;0mred") {
			t.Errorf("insertAbove altered content the profile can display: %q", out)
		}
	})
}

// Printed text can come from anywhere, so a broken style must not stop the
// program, and the others must come out as they do in a view.
func TestDownsampleStyles(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		profile colorprofile.Profile
		in      string
		want    string
	}{
		{"no color index", colorprofile.ANSI256, "\x1b[38;5mX", "\x1b[5mX"},
		{"no color", colorprofile.ANSI, "\x1b[38mX\x1b[48mY\x1b[58mZ", "\x1b[mX\x1b[mY\x1b[mZ"},
		{"cut off", colorprofile.ANSI256, "\x1b[31mred\x1b[3", "\x1b[31mred\x1b[3"},
		{"cut off before a dropped color", colorprofile.ASCII, "\x1b[7ma\x1b[3\x1b[31mb", "\x1b[7ma\x1b[3\x1b[7mb"},
		{"true color", colorprofile.ANSI256, "\x1b[38;2;255;0;0mred\x1b[m", "\x1b[38;5;196mred\x1b[m"},
		{"curly underline", colorprofile.ANSI256, "\x1b[4:3mcurly\x1b[m", "\x1b[4:3mcurly\x1b[m"},
		{"attributes stay", colorprofile.ASCII, "\x1b[1mbold\x1b[31mred\x1b[39mstill\x1b[m", "\x1b[1mbold\x1b[1mred\x1b[1mstill\x1b[m"},
		{"other sequences", colorprofile.ASCII, "\x1b]8;;http://charm.land\x07a\tb\x1b]8;;\x07", "\x1b]8;;http://charm.land\x07a\tb\x1b]8;;\x07"},
		{"no terminal", colorprofile.NoTTY, "\x1b[1mbold\x1b[m", "bold"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := downsample(tt.in, tt.profile); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
