package tea

import (
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// layerView is a view in the alt screen of layers that take the mouse.
func layerView(mode MouseMode, layers ...*lipgloss.Layer) View {
	return View{Layers: layers, MouseMode: mode, AltScreen: true}
}

// showFrame renders v and draws it, so it's the frame on screen.
func showFrame(t *testing.T, r *cursedRenderer, v View) {
	t.Helper()
	r.render(v)
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
}

// mouseLayers sends a mouse message to the renderer and checks the layer
// messages it returns.
func mouseLayers(t *testing.T, r *cursedRenderer, m MouseMsg, want ...Msg) {
	t.Helper()
	_, got := r.onMouse(m)
	if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Fatalf("after %#v got %#v, want %#v", m, got, want)
	}
}

func TestComposeLayers(t *testing.T) {
	t.Parallel()

	got, _ := composeLayers("aaaaaaaa\nbbbbbbbb", []*lipgloss.Layer{
		lipgloss.NewLayer("XY").X(2).Y(1),
		// Past the content, which grows to hold it.
		lipgloss.NewLayer("Z").X(10).Y(3),
		// A layer inside another is stacked by its own Z.
		lipgloss.NewLayer("+--+").Z(1).AddLayers(lipgloss.NewLayer("OK").X(1).Z(2)),
	}, ansi.WcWidth)
	if want := "+OK+aaaa\nbbXYbbbb\n\n          Z"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLayersClick(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	showFrame(t, r, layerView(MouseModeCellMotion, lipgloss.NewLayer("[ OK ]").ID("ok").X(4).Y(2)))

	press := MouseClickMsg{X: 6, Y: 2, Button: MouseLeft}
	mouseLayers(t, r, press, LayerPressMsg{ID: "ok", X: 2, Y: 0, Mouse: Mouse(press)})
	release := MouseReleaseMsg{X: 9, Y: 2, Button: MouseLeft}
	mouseLayers(t, r, release, LayerClickMsg{ID: "ok", X: 5, Y: 0, Mouse: Mouse(release)})

	// Outside every layer, the plain mouse messages are all there is.
	for _, p := range [][2]int{{3, 2}, {10, 2}, {6, 1}, {6, 3}} {
		mouseLayers(t, r, MouseClickMsg{X: p[0], Y: p[1], Button: MouseLeft})
		mouseLayers(t, r, MouseReleaseMsg{X: p[0], Y: p[1], Button: MouseLeft})
	}

	// A terminal that doesn't say which button was released clicks with the
	// button that was pressed.
	mouseLayers(t, r, MouseClickMsg{X: 4, Y: 2, Button: MouseRight},
		LayerPressMsg{ID: "ok", Mouse: Mouse{X: 4, Y: 2, Button: MouseRight}})
	mouseLayers(t, r, MouseReleaseMsg{X: 4, Y: 2},
		LayerClickMsg{ID: "ok", Mouse: Mouse{X: 4, Y: 2, Button: MouseRight}})
}

func TestLayersOverlap(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	showFrame(t, r, layerView(MouseModeCellMotion,
		lipgloss.NewLayer("bottom----").ID("bottom").Z(1),
		lipgloss.NewLayer("top").ID("top").X(2).Z(2),
		// A layer without an ID lets the mouse through.
		lipgloss.NewLayer("glass").X(6).Z(3),
		// Only the topmost layer gets the message, not the one it's in.
		lipgloss.NewLayer("dialog\n------").ID("dialog").Y(2).Z(1).
			AddLayers(lipgloss.NewLayer("ok").ID("ok").X(2).Y(1).Z(2)),
	))

	for _, c := range []struct {
		x, y   int
		id     string
		lx, ly int // where the mouse is in the layer
	}{
		{0, 0, "bottom", 0, 0},
		{2, 0, "top", 0, 0},
		{4, 0, "top", 2, 0},
		{5, 0, "bottom", 5, 0},
		{7, 0, "bottom", 7, 0},
		{0, 3, "dialog", 0, 1},
		{3, 3, "ok", 1, 0},
		{4, 3, "dialog", 4, 1},
	} {
		mouseLayers(t, r, MouseClickMsg{X: c.x, Y: c.y, Button: MouseLeft},
			LayerPressMsg{ID: c.id, X: c.lx, Y: c.ly, Mouse: Mouse{X: c.x, Y: c.y, Button: MouseLeft}})
	}
}

func TestLayersPressAndReleaseOnDifferentLayers(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	showFrame(t, r, layerView(MouseModeCellMotion,
		lipgloss.NewLayer("aa").ID("a"),
		lipgloss.NewLayer("bb").ID("b").X(4),
	))

	// Letting go somewhere else cancels the click: it's no click on either.
	mouseLayers(t, r, MouseClickMsg{X: 0, Button: MouseLeft}, LayerPressMsg{ID: "a", Mouse: Mouse{Button: MouseLeft}})
	mouseLayers(t, r, MouseReleaseMsg{X: 4, Button: MouseLeft})
	// Pressed outside every layer, it isn't a click on the one it ends on.
	mouseLayers(t, r, MouseClickMsg{X: 2, Button: MouseLeft})
	mouseLayers(t, r, MouseReleaseMsg{X: 5, Button: MouseLeft})
	// The next click on b is one.
	mouseLayers(t, r, MouseClickMsg{X: 5, Button: MouseLeft}, LayerPressMsg{ID: "b", X: 1, Mouse: Mouse{X: 5, Button: MouseLeft}})
	mouseLayers(t, r, MouseReleaseMsg{X: 4, Button: MouseLeft}, LayerClickMsg{ID: "b", Mouse: Mouse{X: 4, Button: MouseLeft}})
}

func TestLayersHover(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	v := layerView(MouseModeAllMotion, lipgloss.NewLayer("aaa").ID("a"), lipgloss.NewLayer("bbb").ID("b").X(3))
	showFrame(t, r, v)

	mouseLayers(t, r, MouseMotionMsg{X: 8})
	mouseLayers(t, r, MouseMotionMsg{X: 1}, LayerHoverMsg{ID: "a", X: 1, Mouse: Mouse{X: 1}})
	// Moving within the layer sends nothing more.
	mouseLayers(t, r, MouseMotionMsg{X: 2})
	mouseLayers(t, r, MouseMotionMsg{X: 0})
	mouseLayers(t, r, MouseMotionMsg{X: 3}, LayerHoverMsg{ID: "b", Mouse: Mouse{X: 3}})
	mouseLayers(t, r, MouseMotionMsg{X: 3, Y: 1}, LayerHoverMsg{Mouse: Mouse{X: 3, Y: 1}})
	mouseLayers(t, r, MouseMotionMsg{X: 4, Y: 1})
	// Any mouse message moves the mouse, a wheel too.
	mouseLayers(t, r, MouseWheelMsg{X: 4, Button: MouseWheelUp},
		LayerHoverMsg{ID: "b", X: 1, Mouse: Mouse{X: 4, Button: MouseWheelUp}})

	// The window losing focus is the mouse leaving it.
	if got, want := r.layerHover(true), []Msg{LayerHoverMsg{Mouse: Mouse{X: 4, Button: MouseWheelUp}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("on blur got %#v, want %#v", got, want)
	}
	if got := r.layerHover(true); got != nil {
		t.Fatalf("on a second blur got %#v", got)
	}

	// Without the mouse's motion, there's no hover.
	v.MouseMode = MouseModeCellMotion
	showFrame(t, r, v)
	mouseLayers(t, r, MouseMotionMsg{X: 1, Button: MouseLeft})
	mouseLayers(t, r, MouseClickMsg{X: 1, Button: MouseLeft}, LayerPressMsg{ID: "a", X: 1, Mouse: Mouse{X: 1, Button: MouseLeft}})
}

// The mouse is on the frame on screen, not on a newer view that isn't drawn
// yet. When a frame changes what's under the mouse, the renderer asks the
// program to check.
func TestLayersMoveAndDisappear(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	var checks int
	r.onHover = func() { checks++ }

	showFrame(t, r, layerView(MouseModeAllMotion, lipgloss.NewLayer("aa").ID("a")))
	mouseLayers(t, r, MouseMotionMsg{X: 1}, LayerHoverMsg{ID: "a", X: 1, Mouse: Mouse{X: 1}})

	r.render(layerView(MouseModeAllMotion, lipgloss.NewLayer("aa").ID("a").X(10)))
	mouseLayers(t, r, MouseClickMsg{X: 0, Button: MouseLeft}, LayerPressMsg{ID: "a", Mouse: Mouse{Button: MouseLeft}})
	mouseLayers(t, r, MouseReleaseMsg{X: 0, Button: MouseLeft}, LayerClickMsg{ID: "a", Mouse: Mouse{Button: MouseLeft}})
	if checks != 0 {
		t.Fatalf("asked to check the hover %d times before the frame changed", checks)
	}

	// Drawn, it moved from under the mouse.
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if checks == 0 {
		t.Fatal("not asked to check the hover after the frame changed")
	}
	if got, want := r.layerHover(false), []Msg{LayerHoverMsg{Mouse: Mouse{Button: MouseLeft}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after the layer moved got %#v, want %#v", got, want)
	}
	mouseLayers(t, r, MouseClickMsg{X: 0, Button: MouseLeft})
	mouseLayers(t, r, MouseMotionMsg{X: 11}, LayerHoverMsg{ID: "a", X: 1, Mouse: Mouse{X: 11}})

	// A view that looks the same takes the place of the one on screen,
	// without a frame being drawn.
	r.render(layerView(MouseModeAllMotion, lipgloss.NewLayer("aa").ID("renamed").X(10)))
	if got, want := r.layerHover(false), []Msg{LayerHoverMsg{ID: "renamed", X: 1, Mouse: Mouse{X: 11}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after the layer was renamed got %#v, want %#v", got, want)
	}

	// Gone, it isn't under the mouse anymore.
	showFrame(t, r, View{Content: "nothing", MouseMode: MouseModeAllMotion, AltScreen: true})
	if got, want := r.layerHover(false), []Msg{LayerHoverMsg{Mouse: Mouse{X: 11}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after the layer went away got %#v, want %#v", got, want)
	}
	mouseLayers(t, r, MouseClickMsg{X: 11, Button: MouseLeft})
}

// A layer partly off the screen takes the mouse on the part that's on it.
func TestLayersOffScreen(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 20, 5)
	r.start()
	showFrame(t, r, layerView(MouseModeCellMotion,
		lipgloss.NewLayer("0123456789").ID("right").X(15),
		lipgloss.NewLayer("abcdef").ID("left").X(-3).Y(2),
		lipgloss.NewLayer("low").ID("low").Y(4).AddLayers(lipgloss.NewLayer("below").Y(2)),
	))

	mouseLayers(t, r, MouseClickMsg{X: 19}, LayerPressMsg{ID: "right", X: 4, Mouse: Mouse{X: 19}})
	mouseLayers(t, r, MouseClickMsg{X: 20})
	mouseLayers(t, r, MouseClickMsg{X: 0, Y: 2}, LayerPressMsg{ID: "left", X: 3, Mouse: Mouse{Y: 2}})
	mouseLayers(t, r, MouseClickMsg{X: 0, Y: 4}, LayerPressMsg{ID: "low", Mouse: Mouse{Y: 4}})
	mouseLayers(t, r, MouseClickMsg{X: 0, Y: 5})
}

// settled lets the renderer ask where an inline view is right away, as if the
// screen had stopped changing a while ago.
func settled(r *cursedRenderer) {
	r.askAfter = time.Time{}
}

// flushOutput draws the frame and returns what the renderer wrote.
func flushOutput(t *testing.T, r *cursedRenderer, out *bytes.Buffer) string {
	t.Helper()
	out.Reset()
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// An inline view is on some row of the screen, which the renderer asks the
// terminal for. Lines printed above it move it down, and aren't part of it.
func TestLayersInline(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	view := View{
		Content:   "title\n\nfooter",
		Layers:    []*lipgloss.Layer{lipgloss.NewLayer("[ OK ]").ID("ok").Y(1)},
		MouseMode: MouseModeCellMotion,
	}
	query := ansi.CursorHorizontalAbsolute(40) + ansi.RequestCursorPositionReport

	// It waits for the screen to settle, then asks once, and puts the cursor
	// back.
	r.render(view)
	if got := flushOutput(t, r, &out); strings.Contains(got, query) {
		t.Fatalf("asked where the view is before the screen settled: %q", got)
	}
	settled(r)
	x, y := r.scr.Position()
	if got, want := flushOutput(t, r, &out), query+ansi.CursorHorizontalAbsolute(x+1); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := flushOutput(t, r, &out); got != "" {
		t.Fatalf("got %q before the terminal answered", got)
	}

	// Until the terminal answers, nothing takes the mouse.
	mouseLayers(t, r, MouseClickMsg{X: 1, Y: 5})
	// The answer to the program's own request isn't the renderer's.
	if r.cursorPosition(CursorPositionMsg{X: 3, Y: 4}) {
		t.Fatal("took the answer to the program's request")
	}
	// The view is on rows 4 to 6.
	if !r.cursorPosition(CursorPositionMsg{X: 39, Y: 4 + y}) {
		t.Fatal("didn't take the answer to its request")
	}

	press := func(y int, want ...Msg) {
		t.Helper()
		mouseLayers(t, r, MouseClickMsg{X: 1, Y: y, Button: MouseLeft}, want...)
	}
	ok := func(y int) Msg {
		return LayerPressMsg{ID: "ok", X: 1, Mouse: Mouse{X: 1, Y: y, Button: MouseLeft}}
	}
	press(3)
	press(4)
	press(5, ok(5))
	press(6)

	// Two lines printed above push the view to rows 6 to 8.
	if err := r.insertAbove("printed\nprinted"); err != nil {
		t.Fatal(err)
	}
	press(4)
	press(5)
	press(7, ok(7))
	// Three more push it to the bottom of the screen, rows 7 to 9.
	if err := r.insertAbove("1\n2\n3"); err != nil {
		t.Fatal(err)
	}
	press(7)
	press(8, ok(8))

	// After a resize, the view may be anywhere: it asks again once the
	// screen settles.
	r.resize(40, 12)
	press(8)
	r.render(view)
	settled(r)
	if got := flushOutput(t, r, &out); !strings.Contains(got, query) {
		t.Fatalf("didn't ask where the view is after a resize: %q", got)
	}
	_, y = r.scr.Position()
	// Another resize before the terminal answers makes the answer useless.
	r.resize(40, 10)
	r.render(view)
	if got := flushOutput(t, r, &out); strings.Contains(got, query) {
		t.Fatalf("asked where the view is before the screen settled: %q", got)
	}
	if !r.cursorPosition(CursorPositionMsg{X: 39, Y: 7 + y}) {
		t.Fatal("didn't take the answer to its request")
	}
	press(8)

	// An answer that never comes doesn't keep it from asking again.
	r.resize(40, 11)
	r.render(view)
	settled(r)
	if got := flushOutput(t, r, &out); !strings.Contains(got, query) {
		t.Fatalf("didn't ask where the view is after a resize: %q", got)
	}
	r.resize(40, 10)
	r.render(view)
	settled(r)
	if got := flushOutput(t, r, &out); !strings.Contains(got, query) {
		t.Fatalf("didn't ask where the view is again: %q", got)
	}
	_, y = r.scr.Position()
	if !r.cursorPosition(CursorPositionMsg{X: 39, Y: 2 + y}) {
		t.Fatal("didn't take the answer to its request")
	}
	press(2)
	press(3, ok(3))
}

// An inline view taller than the screen shows its last rows: the mouse is on
// those.
func TestLayersInlineTallView(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 20, 4)
	r.start()
	settled(r)
	showFrame(t, r, View{
		Content: "0\n1\n2\n3\n4\n5",
		Layers: []*lipgloss.Layer{
			lipgloss.NewLayer("top").ID("top").X(2),
			lipgloss.NewLayer("low").ID("low").X(2).Y(4),
		},
		MouseMode: MouseModeCellMotion,
	})
	_, y := r.scr.Position()
	if !r.cursorPosition(CursorPositionMsg{X: 19, Y: y}) {
		t.Fatal("didn't take the answer to its request")
	}
	mouseLayers(t, r, MouseClickMsg{X: 2})
	mouseLayers(t, r, MouseClickMsg{X: 2, Y: 2}, LayerPressMsg{ID: "low", Mouse: Mouse{X: 2, Y: 2}})
}

// The renderer asks where the view is only when it's an inline view with
// layers that take the mouse, and the answer can be read.
func TestLayersInlineQueryOnlyWhenNeeded(t *testing.T) {
	t.Parallel()

	layers := []*lipgloss.Layer{lipgloss.NewLayer("ok").ID("ok")}
	for _, c := range []struct {
		name    string
		view    View
		noInput bool
	}{
		{"alt screen", View{Layers: layers, MouseMode: MouseModeCellMotion, AltScreen: true}, false},
		{"no layers", View{Content: "ok", MouseMode: MouseModeCellMotion}, false},
		{"no mouse", View{Layers: layers}, false},
		{"no input", View{Layers: layers, MouseMode: MouseModeCellMotion}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 40, 10)
			r.setNoInput(c.noInput)
			r.start()
			settled(r)
			for range 2 {
				showFrame(t, r, c.view)
			}
			if strings.Contains(out.String(), ansi.RequestCursorPositionReport) {
				t.Fatalf("asked where the view is: %q", out.String())
			}
		})
	}
}

// Apps with Content and OnMouse but no layers get what they got before: the
// OnMouse command, no layer messages, and no hover checks.
func TestLayersNoneWithOnMouse(t *testing.T) {
	t.Parallel()

	r := newCursedRenderer(io.Discard, []string{"TERM=xterm-256color"}, 40, 10)
	r.start()
	var checks int
	r.onHover = func() { checks++ }
	v := NewView("click me")
	v.MouseMode = MouseModeAllMotion
	v.OnMouse = func(msg MouseMsg) Cmd {
		return func() Msg { return msg }
	}
	showFrame(t, r, v)

	for _, m := range []MouseMsg{
		MouseMotionMsg{X: 1}, MouseClickMsg{X: 1, Button: MouseLeft}, MouseReleaseMsg{X: 1, Button: MouseLeft},
	} {
		cmd, msgs := r.onMouse(m)
		if cmd == nil || cmd() != m || msgs != nil {
			t.Fatalf("after %#v got command %v and messages %#v", m, cmd, msgs)
		}
	}
	if err := r.insertAbove("printed"); err != nil {
		t.Fatal(err)
	}
	showFrame(t, r, NewView("changed"))
	if got := r.layerHover(true); got != nil || checks != 0 {
		t.Fatalf("got %#v and %d hover checks", got, checks)
	}
}

// buttonModel shows a button until it's clicked, and records the mouse,
// focus, and layer messages it gets.
type buttonModel struct {
	got    chan<- Msg
	inline bool
	gone   bool
}

func (m *buttonModel) Init() Cmd { return nil }

func (m *buttonModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case LayerClickMsg:
		m.gone = msg.ID == "x"
		m.got <- msg
	case MouseMsg, LayerPressMsg, LayerHoverMsg, BlurMsg, CursorPositionMsg:
		m.got <- msg
	}
	return m, nil
}

func (m *buttonModel) View() View {
	v := NewView("button:")
	if !m.gone {
		v.Layers = []*lipgloss.Layer{lipgloss.NewLayer("[x]").ID("x").X(8)}
	}
	v.MouseMode = MouseModeAllMotion
	v.AltScreen = !m.inline
	return v
}

// runLayerProgram runs a program that writes to out and reads from the
// returned pipe, and stops it when the test ends.
func runLayerProgram(t *testing.T, m Model, out io.Writer) *io.PipeWriter {
	t.Helper()
	pr, pw := io.Pipe()
	p := NewProgram(m,
		WithContext(t.Context()),
		WithInput(pr),
		WithOutput(out),
		WithEnvironment([]string{"TERM=xterm-256color"}),
		WithoutSignals(),
		WithWindowSize(80, 24),
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()
	t.Cleanup(func() {
		p.Quit()
		_ = pw.Close()
		<-done
	})
	return pw
}

// waitForOutput waits until out has s.
func waitForOutput(t *testing.T, out *safeBuffer, s string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.since(0), s) {
		if time.Now().After(deadline) {
			t.Fatalf("waited for %q in %q", s, out.since(0))
		}
		time.Sleep(time.Millisecond)
	}
}

// expectMsgs checks the next messages from got.
func expectMsgs(t *testing.T, got <-chan Msg, want ...Msg) {
	t.Helper()
	for i, w := range want {
		select {
		case g := <-got:
			if !reflect.DeepEqual(g, w) {
				t.Fatalf("message %d is %#v, want %#v", i, g, w)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("waited for message %d, %#v", i, w)
		}
	}
}

// The layer messages come right after the mouse message that caused them,
// and a frame that changes what's under the mouse sends a hover.
func TestLayersProgram(t *testing.T) {
	t.Parallel()

	got := make(chan Msg, 64)
	var out safeBuffer
	in := runLayerProgram(t, &buttonModel{got: got}, &out)
	waitForOutput(t, &out, "button:")

	// Over the button, in SGR mouse sequences: moving, the window losing
	// focus, then a click.
	if _, err := io.WriteString(in, "\x1b[<35;10;1M\x1b[O\x1b[<35;10;1M\x1b[<0;10;1M\x1b[<0;10;1m"); err != nil {
		t.Fatal(err)
	}
	at := Mouse{X: 9}
	left := Mouse{X: 9, Button: MouseLeft}
	expectMsgs(t, got,
		MouseMotionMsg(at), LayerHoverMsg{ID: "x", X: 1, Mouse: at},
		BlurMsg{}, LayerHoverMsg{Mouse: at},
		MouseMotionMsg(at), LayerHoverMsg{ID: "x", X: 1, Mouse: at},
		MouseClickMsg(left), LayerPressMsg{ID: "x", X: 1, Mouse: left},
		MouseReleaseMsg(left), LayerClickMsg{ID: "x", X: 1, Mouse: left},
		// The click took the button away from under the mouse.
		LayerHoverMsg{Mouse: left},
	)
}

// In an inline view, the renderer asks where the view is, and the program
// doesn't get the answer.
func TestLayersProgramInline(t *testing.T) {
	t.Parallel()

	got := make(chan Msg, 64)
	var out safeBuffer
	in := runLayerProgram(t, &buttonModel{got: got, inline: true}, &out)
	waitForOutput(t, &out, ansi.CursorHorizontalAbsolute(80)+ansi.RequestCursorPositionReport)

	// The view is on row 6, and the mouse clicks the button there. It comes
	// onto the button as it presses it.
	if _, err := io.WriteString(in, "\x1b[6;80R\x1b[<0;10;6M\x1b[<0;10;6m"); err != nil {
		t.Fatal(err)
	}
	left := Mouse{X: 9, Y: 5, Button: MouseLeft}
	expectMsgs(t, got,
		MouseClickMsg(left), LayerHoverMsg{ID: "x", X: 1, Mouse: left}, LayerPressMsg{ID: "x", X: 1, Mouse: left},
		MouseReleaseMsg(left), LayerClickMsg{ID: "x", X: 1, Mouse: left},
		LayerHoverMsg{Mouse: left},
	)
}

// sentinelMsg marks the end of the messages a test sends.
type sentinelMsg struct{}

// legacyModel has Content and OnMouse, and no layers.
type legacyModel struct{ got chan<- Msg }

func (m *legacyModel) Init() Cmd { return nil }

func (m *legacyModel) Update(msg Msg) (Model, Cmd) {
	switch msg.(type) {
	case MouseMsg, onMouseMsg, sentinelMsg, LayerPressMsg, LayerClickMsg, LayerHoverMsg, CursorPositionMsg:
		m.got <- msg
	}
	return m, nil
}

// onMouseMsg is what the OnMouse handler of legacyModel returns.
type onMouseMsg struct{ Mouse }

func (m *legacyModel) View() View {
	v := NewView("click me")
	v.MouseMode = MouseModeAllMotion
	v.OnMouse = func(msg MouseMsg) Cmd {
		return func() Msg { return onMouseMsg{msg.Mouse()} }
	}
	return v
}

// An app with Content and OnMouse gets the same messages as before.
func TestLayersProgramNoneWithOnMouse(t *testing.T) {
	t.Parallel()

	got := make(chan Msg, 64)
	var out safeBuffer
	in := runLayerProgram(t, &legacyModel{got: got}, &out)
	waitForOutput(t, &out, "click me")

	if _, err := io.WriteString(in, "\x1b[<35;2;1M\x1b[<0;2;1M\x1b[<0;2;1m"); err != nil {
		t.Fatal(err)
	}
	at, left := Mouse{X: 1}, Mouse{X: 1, Button: MouseLeft}
	want := map[Msg]int{
		MouseMotionMsg(at): 1, MouseClickMsg(left): 1, MouseReleaseMsg(left): 1,
		onMouseMsg{at}: 1, onMouseMsg{left}: 2,
	}
	for n := 6; n > 0; n-- {
		select {
		case m := <-got:
			if want[m]--; want[m] < 0 {
				t.Fatalf("got %#v, which isn't one of the messages left: %#v", m, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("waited for the messages left: %#v", want)
		}
	}
	// The mouse messages are all in: anything else would come before this.
	if _, err := io.WriteString(in, "\x1b[<35;3;1M"); err != nil {
		t.Fatal(err)
	}
	expectMsgs(t, got, MouseMotionMsg{X: 2})
	if m := <-got; m != (onMouseMsg{Mouse{X: 2}}) {
		t.Fatalf("got %#v after the last mouse message", m)
	}
	if strings.Contains(out.since(0), ansi.RequestCursorPositionReport) {
		t.Fatalf("asked where the view is: %q", out.since(0))
	}
}
