package tea

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// These tests cover the renderer stopping its ticker while nothing changes.
// Once the ticker is stopped, a change only reaches the output if whatever
// made it woke the renderer, so each test parks the renderer first and then
// checks that the change is drawn.

// safeBuffer is an output that can be read while the program writes to it.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck
}

func (b *safeBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

// since returns everything written after the first n bytes.
func (b *safeBuffer) since(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()[n:]
}

// tickRenderer records when the renderer goroutine flushes, which happens
// once per tick of the frame ticker, and when a change is drawn right away.
type tickRenderer struct {
	renderer

	mu    sync.Mutex
	ticks int
	drew  int // ticks that drew a frame
}

func (r *tickRenderer) flush(closing bool) (bool, error) {
	drew, err := r.renderer.flush(closing)
	if !closing {
		r.mu.Lock()
		r.ticks++
		if drew {
			r.drew++
		}
		r.mu.Unlock()
	}
	return drew, err
}

// count returns the number of ticks so far.
func (r *tickRenderer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ticks
}

// frames returns the number of frames drawn so far.
func (r *tickRenderer) frames() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drew
}

// idle returns the number of ticks so far that had nothing to draw.
func (r *tickRenderer) idle() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ticks - r.drew
}

type setViewMsg func(*View)

type runCmdMsg struct{ cmd Cmd }

type parkModel struct{ view View }

func (m *parkModel) Init() Cmd { return nil }

func (m *parkModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case setViewMsg:
		msg(&m.view)
	case runCmdMsg:
		return m, msg.cmd
	}
	return m, nil
}

func (m *parkModel) View() View { return m.view }

type parkHarness struct {
	t     *testing.T
	p     *Program
	out   *safeBuffer
	r     *tickRenderer
	frame time.Duration
	done  chan struct{}
	err   error // valid once done is closed
}

func newParkHarness(t *testing.T, fps int, opts ...ProgramOption) *parkHarness {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)

	h := &parkHarness{
		t:     t,
		out:   &safeBuffer{},
		frame: time.Second / time.Duration(fps),
		done:  make(chan struct{}),
	}
	h.r = &tickRenderer{renderer: newCursedRenderer(h.out, nil, 80, 24)}
	opts = append([]ProgramOption{
		WithContext(ctx),
		WithInput(&bytes.Buffer{}),
		WithOutput(h.out),
		WithFPS(fps),
		WithWindowSize(80, 24),
	}, opts...)
	h.p = NewProgram(&parkModel{view: NewView("first")}, opts...)
	h.p.renderer = h.r

	go func() {
		defer close(h.done)
		_, h.err = h.p.Run()
	}()
	t.Cleanup(func() {
		h.p.Kill()
		<-h.done
	})
	return h
}

// waitParked waits until the renderer has stopped ticking.
func (h *parkHarness) waitParked() {
	h.t.Helper()

	// Parked means no tick for well over a frame. The ticker runs for two
	// unchanged frames before it stops.
	quiet := 6 * h.frame
	deadline := time.Now().Add(10 * time.Second)
	n := h.r.count()
	for time.Now().Before(deadline) {
		time.Sleep(quiet)
		m := h.r.count()
		if m == n && n > 0 {
			return
		}
		n = m
	}
	h.t.Fatal("the renderer never stopped ticking")
}

// waitIdleTick waits for a tick with nothing to draw.
func (h *parkHarness) waitIdleTick() {
	h.t.Helper()

	n := h.r.idle()
	deadline := time.Now().Add(10 * time.Second)
	for h.r.idle() == n {
		if time.Now().After(deadline) {
			h.t.Fatal("the renderer never ticked with nothing to draw")
		}
		time.Sleep(time.Millisecond)
	}
}

// waitOutput waits until everything in want is written after mark and
// returns how long that took.
func (h *parkHarness) waitOutput(mark int, within time.Duration, want ...string) time.Duration {
	h.t.Helper()

	start := time.Now()
	for {
		got := h.out.since(mark)
		missing := ""
		for _, w := range want {
			if !strings.Contains(got, w) {
				missing = w
				break
			}
		}
		if missing == "" {
			return time.Since(start)
		}
		if time.Since(start) > within {
			h.t.Fatalf("%q not written within %v after waking a parked renderer; got %q", missing, within, got)
		}
		time.Sleep(time.Millisecond)
	}
}

func (h *parkHarness) setView(fn func(*View)) {
	h.p.Send(setViewMsg(fn))
}

// waitDone waits for Run to return.
func (h *parkHarness) waitDone() error {
	h.t.Helper()

	const within = 2 * time.Second
	select {
	case <-h.done:
		return h.err
	case <-time.After(within):
		h.t.Fatalf("Run did not return within %v", within)
		return nil
	}
}

// nopExecCommand is an ExecCommand that does nothing.
type nopExecCommand struct{}

func (nopExecCommand) Run() error          { return nil }
func (nopExecCommand) SetStdin(io.Reader)  {}
func (nopExecCommand) SetStdout(io.Writer) {}
func (nopExecCommand) SetStderr(io.Writer) {}

func TestRendererStopsTickingWhenIdle(t *testing.T) {
	t.Parallel()

	h := newParkHarness(t, 60)
	h.waitOutput(0, 5*time.Second, "first")
	h.waitParked()

	n := h.r.count()
	time.Sleep(time.Second)
	if ticks := h.r.count() - n; ticks != 0 {
		t.Errorf("an idle program ticked %d times in a second, want 0", ticks)
	}
}

// The ticker stops after two frames with nothing to draw, whatever the frame
// rate, so a program that changes once a second doesn't tick in between.
func TestRendererStopsTickingSoonAfterDrawing(t *testing.T) {
	t.Parallel()

	for _, fps := range []int{30, 60, 120} {
		t.Run(strconv.Itoa(fps), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				h := newParkHarness(t, fps, WithoutSignalHandler())
				h.waitParked()

				frames, idle := h.r.frames(), h.r.idle()
				h.setView(func(v *View) { v.Content = "second" })
				time.Sleep(time.Second)

				if drew := h.r.frames() - frames; drew != 1 {
					t.Errorf("drew %d frames for one change, want 1", drew)
				}
				if ticks := h.r.idle() - idle; ticks != 2 {
					t.Errorf("ticked %d times with nothing to draw, want 2", ticks)
				}
			})
		})
	}
}

// Every way of giving the renderer work must wake it.
func TestRendererWakes(t *testing.T) {
	t.Parallel()

	cmd := func(c Cmd) func(h *parkHarness) {
		return func(h *parkHarness) { h.p.Send(runCmdMsg{c}) }
	}

	tests := []struct {
		name string
		do   func(h *parkHarness)
		want []string
	}{
		{"content", func(h *parkHarness) { h.setView(func(v *View) { v.Content = "second" }) }, []string{"second"}},
		{"Println", cmd(Println("printed")), []string{"printed"}},
		{"raw", cmd(Raw("\x1b]2;raw\x07")), []string{"\x1b]2;raw\x07"}},
		{"exec", cmd(Exec(nopExecCommand{}, nil)), []string{ansi.SetModeBracketedPaste, "first"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newParkHarness(t, 60)
			h.waitOutput(0, 5*time.Second, "first")
			h.waitParked()

			mark := h.out.Len()
			tc.do(h)
			took := h.waitOutput(mark, 2*time.Second, tc.want...)
			t.Logf("drawn %v after waking", took)
		})
	}
}

func TestRendererQuitWhileParked(t *testing.T) {
	t.Parallel()

	h := newParkHarness(t, 60)
	h.waitParked()

	mark := h.out.Len()
	h.setView(func(v *View) { v.Content = "last" })
	h.p.Quit()
	if err := h.waitDone(); err != nil {
		t.Errorf("Run returned %v, want nil", err)
	}
	if !strings.Contains(h.out.since(mark), "last") {
		t.Error("final frame not drawn")
	}
}

// A woken renderer draws right away if the last frame is at least a frame
// old, and otherwise on the next tick, so it never draws more frames a second
// than its frame rate.

// A change made right after a tick with nothing to draw is drawn right away
// rather than a frame later on the next tick.
func TestRendererDrawsRightAway(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		idleTicks int
	}{
		// The ticker keeps running after one tick with nothing to draw and
		// stops after two.
		{"ticking", 1},
		{"parked", 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newParkHarness(t, 4)
			h.waitOutput(0, 5*time.Second, "first")
			for range tc.idleTicks {
				h.waitIdleTick()
			}

			mark := h.out.Len()
			h.setView(func(v *View) { v.Content = "second" })
			if took := h.waitOutput(mark, 5*time.Second, "second"); took >= h.frame/2 {
				t.Errorf("change drawn after %v, want right away", took)
			}
		})
	}
}

// However often the view changes, frames are drawn no faster than the frame
// rate, and keep being drawn.
func TestRendererCapsFrameRate(t *testing.T) {
	t.Parallel()

	const fps = 20
	h := newParkHarness(t, fps)
	h.waitOutput(0, 5*time.Second, "first")

	before := h.r.frames()
	start := time.Now()
	for i := 0; time.Since(start) < time.Second; i++ {
		h.setView(func(v *View) { v.Content = strconv.Itoa(i) })
		time.Sleep(time.Millisecond)
	}
	took := time.Since(start)
	frames := h.r.frames() - before

	// One frame more than fits may be drawn at either end of the changes.
	if most := int(took/h.frame) + 2; frames > most {
		t.Errorf("drew %d frames in %v at %d FPS, want at most %d", frames, took, fps, most)
	}
	if least := fps / 2; frames < least {
		t.Errorf("drew %d frames in %v at %d FPS, want at least %d", frames, took, fps, least)
	}
}

// Messages that leave the view as it was flush no more often than the frame
// rate: only a change is drawn right away.
func TestRendererCapsFlushesOfUnchangedViews(t *testing.T) {
	t.Parallel()

	const fps = 20
	h := newParkHarness(t, fps)
	h.waitOutput(0, 5*time.Second, "first")

	before := h.r.count()
	start := time.Now()
	for time.Since(start) < time.Second {
		h.setView(func(*View) {})
		time.Sleep(time.Millisecond)
	}
	took := time.Since(start)
	flushes := h.r.count() - before

	if most := int(took/h.frame) + 2; flushes > most {
		t.Errorf("flushed %d times in %v at %d FPS for messages that changed nothing, want at most %d", flushes, took, fps, most)
	}
}

// A wake with nothing to draw or flush leaves the ticker stopped, so messages
// that change nothing don't cost an idle tick each.
func TestRendererStaysParkedOnUnchangedWake(t *testing.T) {
	t.Parallel()

	h := newParkHarness(t, 60)
	h.waitOutput(0, 5*time.Second, "first")
	h.waitParked()

	n := h.r.count()
	for range 20 {
		h.setView(func(*View) {})
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(10 * h.frame)
	if ticks := h.r.count() - n; ticks != 0 {
		t.Errorf("messages that changed nothing ticked a parked renderer %d times, want 0", ticks)
	}

	// The renderer still wakes for a change afterwards.
	mark := h.out.Len()
	h.setView(func(v *View) { v.Content = "second" })
	h.waitOutput(mark, 2*time.Second, "second")
}

// Output queued by execute is flushed after the renderer parks, even though
// the view did not change.
func TestRendererFlushesQueuedOutputWhileParked(t *testing.T) {
	t.Parallel()

	h := newParkHarness(t, 60)
	h.waitOutput(0, 5*time.Second, "first")
	h.waitParked()

	mark := h.out.Len()
	h.p.execute("\x1b]2;queued\x07")
	h.waitOutput(mark, 2*time.Second, "\x1b]2;queued\x07")
}

// Images are drawn again when their caps change, which can happen long after
// the renderer parked, e.g. when the font size changes.
func TestRendererRedrawsImagesWhileParked(t *testing.T) {
	t.Parallel()

	h := newParkHarness(t, 60)
	h.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 4})
	h.setView(func(v *View) {
		v.Images = []Image{{Image: testPicture(4, 8), Width: 2, Height: 2}}
	})
	h.waitOutput(0, 5*time.Second, sixelSeq)
	h.waitParked()

	mark := h.out.Len()
	h.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 4, cellH: 8})
	h.p.wakeRenderer()
	h.waitOutput(mark, 2*time.Second, sixelSeq)
}
