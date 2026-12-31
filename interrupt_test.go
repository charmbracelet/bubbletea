package tea

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The last view is drawn on interrupt, as it is on quit, even when the program
// ends before the next tick would have drawn it. See #1898.
func TestRendererDrawsLastFrameOnInterrupt(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, last, want string }{
		{"text", "last", "last"},
		// A form that is done leaves an empty view, which erases all its rows.
		{"empty", "", "\x1b[2A\x1b[J"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newParkHarness(t, 1)
			h.waitOutput(0, 5*time.Second, "first")
			time.Sleep(h.frame + h.frame/10)
			mark := h.out.Len()
			h.setView(func(v *View) { v.Content = "m1\nm2\nm3" })
			h.waitOutput(mark, 5*time.Second, "m3")

			// A frame was just drawn, so this one waits for the next tick.
			mark = h.out.Len()
			h.setView(func(v *View) { v.Content = tc.last })
			h.p.Send(InterruptMsg{})
			if err := h.waitDone(); !errors.Is(err, ErrInterrupted) || !errors.Is(err, ErrProgramKilled) {
				t.Errorf("Run returned %v, want ErrProgramKilled wrapping ErrInterrupted", err)
			}
			if out := h.out.since(mark); !strings.Contains(out, tc.want) {
				t.Errorf("last frame not drawn, got %q, want %q in it", out, tc.want)
			}
		})
	}
}
