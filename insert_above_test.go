package tea

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
)

func BenchmarkCursedRenderer_insertAbove(b *testing.B) {
	for _, tc := range []struct{ name, line string }{
		{"plain", "Downloaded 24 of 32 files (75%)"},
		{"styled", "Downloaded \x1b[32m24\x1b[0m of 32 files (75%)"},
		{"tabs", "Downloaded\t24 of 32 files\t75%\t"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 80, 24)
			r.setColorProfile(colorprofile.TrueColor)
			r.start()
			r.render(NewView("Downloading..."))
			if _, err := r.flush(false); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := r.insertAbove(tc.line); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Println is documented to print nothing on the alt screen. See #1384.
func TestCursedRenderer_insertAboveAltScreen(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 20, 4)
	r.start()
	v := NewView("one\ntwo\nthree")
	v.AltScreen = true
	r.render(v)
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := r.insertAbove("printed"); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("printing on the alt screen wrote %q", out.String())
	}
}

func TestCursedRenderer_insertAboveKeepsPromptCursor(t *testing.T) {
	t.Parallel()

	const w, h = 24, 8
	em := newTestEmulator(w, h)
	t.Cleanup(func() { _ = em.Close() })
	r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
	r.start()
	v := NewView("Messages\n> hello")
	v.Cursor = NewCursor(7, 1)
	r.render(v)
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if c := em.CursorPosition(); c.X != 7 || c.Y != 1 {
		t.Fatalf("unexpected initial cursor %v", c)
	}
	if err := r.insertAbove("log entry"); err != nil {
		t.Fatal(err)
	}
	r.render(v)
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	for y, want := range []string{"log entry", "Messages", "> hello"} {
		if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
			t.Fatalf("row %d: got %q, want %q", y, got, want)
		}
	}
	if c := em.CursorPosition(); c.X != 7 || c.Y != 2 {
		t.Fatalf("cursor after printing: got %v, want (7,2)", c)
	}
}

// A line with tabs that wraps takes more rows than it has characters for.
func TestCursedRenderer_insertAboveTabs(t *testing.T) {
	t.Parallel()

	const w, h = 20, 8
	em := newTestEmulator(w, h)
	r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
	r.start()
	r.render(NewView("v1\nv2"))
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if err := r.insertAbove("a\tb\tc\tddddd"); err != nil {
		t.Fatal(err)
	}
	r.render(NewView("v1\nv2!"))
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}

	for y, want := range []string{"a       b       c", "    ddddd", "v1", "v2!"} {
		if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
			t.Errorf("row %d: got %q, want %q", y, got, want)
		}
	}
}

// Tabs at the end of a full line must not add an empty row, also when a style,
// a link or a carriage return comes after them.
func TestCursedRenderer_insertAboveTrailingTabs(t *testing.T) {
	t.Parallel()

	const w, h = 20, 8
	full := strings.Repeat("x", w)
	for name, line := range map[string]string{
		"plain":           full + "\t\t",
		"style":           "\x1b[31m" + full + "\t\x1b[m",
		"link":            "\x1b]8;;http://charm.land\x07" + full + "\t\x1b]8;;\x07",
		"carriage return": full + "\t\r",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			em := newTestEmulator(w, h)
			r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
			r.setColorProfile(colorprofile.TrueColor) // keep the style and link
			r.start()
			r.render(NewView("view"))
			if _, err := r.flush(false); err != nil {
				t.Fatal(err)
			}
			if err := r.insertAbove(line + "\nnext"); err != nil {
				t.Fatal(err)
			}
			for y, want := range []string{full, "next", "view"} {
				if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
					t.Errorf("row %d: got %q, want %q", y, got, want)
				}
			}
		})
	}
}
