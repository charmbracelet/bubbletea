package tea

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// LayerPressMsg is sent when a mouse button is pressed over a layer with an
// ID in [View.Layers]. It comes right after the [MouseClickMsg] of the press.
//
// Use it to act as soon as the button goes down, for example to start
// dragging something. For buttons, use [LayerClickMsg].
//
// Example:
//
//	```go
//	case tea.LayerPressMsg:
//	    if msg.ID == "window" {
//	        // Start dragging the window, holding it where it was grabbed.
//	        m.dragging = true
//	        m.grabX, m.grabY = msg.X, msg.Y
//	    }
//	```
type LayerPressMsg struct {
	// ID is the ID of the layer.
	ID string

	// X and Y are where the mouse is in the layer, from its top-left cell.
	X, Y int

	// Mouse is the press, in screen coordinates.
	Mouse Mouse
}

// LayerClickMsg is sent when a mouse button is pressed and released over the
// same layer with an ID in [View.Layers], like a click on a button in a
// desktop app: moving off the layer before letting go cancels it.
//
// Unlike [MouseClickMsg], which is sent as soon as a button goes down, it's
// sent when the button comes back up, right after the [MouseReleaseMsg]. Any
// button can click: check Mouse.Button to tell them apart.
//
// Example:
//
//	```go
//	func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
//	    switch msg := msg.(type) {
//	    case tea.LayerClickMsg:
//	        switch msg.ID {
//	        case "add":
//	            m.count++
//	        case "quit":
//	            return m, tea.Quit
//	        }
//	    }
//	    return m, nil
//	}
//	```
type LayerClickMsg struct {
	// ID is the ID of the layer that was clicked.
	ID string

	// X and Y are where the click landed in the layer, from its top-left
	// cell.
	X, Y int

	// Mouse is the release that ended the click, in screen coordinates. Its
	// Button is the button that was pressed.
	Mouse Mouse
}

// LayerHoverMsg is sent when the layer under the mouse changes: the mouse
// moved onto a layer with an ID in [View.Layers], or off it. ID is the layer
// under the mouse now, or empty for none. Moving within a layer doesn't send
// it again.
//
// Hover needs the mouse's motion, so it's only sent with
// [MouseModeAllMotion]. It's also sent when the view changes under a mouse
// that stays put, and, with an empty ID, when the terminal window loses
// focus, which takes [View.ReportFocus]: terminals don't tell when the mouse
// leaves the window.
//
// Example:
//
//	```go
//	case tea.LayerHoverMsg:
//	    m.hovered = msg.ID // and highlight it in View
//	```
type LayerHoverMsg struct {
	// ID is the ID of the layer under the mouse, or empty for none.
	ID string

	// X and Y are where the mouse came onto the layer, from its top-left
	// cell. They're zero when ID is empty.
	X, Y int

	// Mouse is the mouse event that moved the mouse, in screen coordinates,
	// or the last one when the view moved instead.
	Mouse Mouse
}

// hoverCheckMsg tells the program to check which layer is under the mouse,
// see [cursedRenderer.noticeHover].
type hoverCheckMsg struct{}

// composeLayers draws layers over content, measured with method, and returns
// the result with the compositor that tells which layer is where.
func composeLayers(content string, layers []*lipgloss.Layer, method ansi.Method) (string, *lipgloss.Compositor) {
	comp := lipgloss.NewCompositor(layers...)
	var w, h int
	if content != "" {
		lines := strings.Split(content, "\n")
		h = len(lines)
		for _, l := range lines {
			w = max(w, method.StringWidth(l))
		}
	}
	// The view starts at its top-left cell, wherever the layers are.
	b := comp.Bounds()
	buf := uv.NewScreenBuffer(max(w, b.Max.X), max(h, b.Max.Y))
	buf.Method = method
	uv.NewStyledString(content).Draw(buf, buf.Bounds())
	comp.Draw(buf, buf.Bounds())
	return uv.TrimSpace(buf.Render()), comp
}

// layerHit is a layer with an ID under a cell of the screen, and where the
// cell is in it.
type layerHit struct {
	id   string
	x, y int
}

// layerAt returns the layer with an ID at x, y on the screen, in the frame on
// screen. Only the program's goroutine calls it, the one that calls View, as
// it reads the layers the program made. The caller holds s.mu.
func (s *cursedRenderer) layerAt(x, y int) layerHit {
	lv := s.lastView
	if lv == nil || lv.layers == nil {
		return layerHit{}
	}
	// An inline frame starts on some row of the screen, and may have rows
	// above it.
	top, skip := 0, 0
	if !lv.AltScreen {
		if !s.rowKnown {
			return layerHit{}
		}
		top, skip = s.row, s.skip
	}
	y += skip - top
	if x < 0 || x >= s.cellbuf.Width() || y < skip || y >= skip+s.cellbuf.Height() {
		return layerHit{}
	}
	h := lv.layers.Hit(x, y)
	if h.Empty() {
		return layerHit{}
	}
	b := h.Bounds()
	return layerHit{id: h.ID(), x: x - b.Min.X, y: y - b.Min.Y}
}

// hoverChange returns a [LayerHoverMsg] if the layer under the mouse isn't
// the one last reported. There's none when the mouse's motion isn't reported
// or where the mouse is isn't known. The caller holds s.mu.
func (s *cursedRenderer) hoverChange() []Msg {
	var h layerHit
	if s.mouseKnown && s.lastView != nil && s.lastView.MouseMode == MouseModeAllMotion {
		h = s.layerAt(s.mouse.X, s.mouse.Y)
	}
	if h.id == s.hover {
		return nil
	}
	s.hover = h.id
	return []Msg{LayerHoverMsg{ID: h.id, X: h.x, Y: h.y, Mouse: s.mouse}}
}

// noticeHover asks the program to check which layer is under the mouse, when
// the view on screen may have changed under it. The program checks in order
// with the mouse messages. The caller holds s.mu.
func (s *cursedRenderer) noticeHover() {
	lv := s.lastView
	if s.onHover != nil && (s.hover != "" ||
		s.mouseKnown && lv != nil && lv.layers != nil && lv.MouseMode == MouseModeAllMotion) {
		s.onHover()
	}
}

// onMouse implements renderer.
func (s *cursedRenderer) onMouse(msg MouseMsg) (Cmd, []Msg) {
	s.mu.Lock()
	var onMouse func(MouseMsg) Cmd
	if s.lastView != nil {
		onMouse = s.lastView.OnMouse
	}

	m := msg.Mouse()
	s.mouse, s.mouseKnown = m, true
	msgs := s.hoverChange()
	switch msg.(type) {
	case MouseClickMsg:
		hit := s.layerAt(m.X, m.Y)
		s.press, s.pressed = hit.id, m.Button
		if hit.id != "" {
			msgs = append(msgs, LayerPressMsg{ID: hit.id, X: hit.x, Y: hit.y, Mouse: m})
		}
	case MouseReleaseMsg:
		if hit := s.layerAt(m.X, m.Y); hit.id != "" && hit.id == s.press {
			if m.Button == MouseNone {
				// Some terminals don't say which button was released.
				m.Button = s.pressed
			}
			msgs = append(msgs, LayerClickMsg{ID: hit.id, X: hit.x, Y: hit.y, Mouse: m})
		}
		s.press = ""
	}
	s.mu.Unlock()

	var cmd Cmd
	if onMouse != nil {
		cmd = onMouse(msg)
	}
	return cmd, msgs
}

// layerHover implements renderer.
func (s *cursedRenderer) layerHover(left bool) []Msg {
	s.mu.Lock()
	defer s.mu.Unlock()
	if left {
		s.mouseKnown = false
	}
	return s.hoverChange()
}

// cprQuery is a cursor position report the renderer asked for to find the
// screen row of an inline frame. The terminal answers from column x, where
// the cursor was on row y of the frame. The frame may move before the answer
// comes: its row is then the one the answer gives, moved down by down rows,
// but no lower than limit. The answer to a stale query can't be used, as the
// screen changed in a way that can't be followed.
type cprQuery struct {
	x, y        int
	down, limit int
	stale       bool
}

// frameRowSettle is how long the renderer waits to ask where an inline frame
// is after the frame moved in a way that can't be followed. By then, the
// answers to earlier queries have come, so they aren't taken for the new one,
// and a resize by dragging the window's edge has likely ended. It's shorter
// than the half second the renderer keeps ticking after a frame, so the query
// isn't left for the next frame.
const frameRowSettle = 250 * time.Millisecond

// moveFrame records that an inline frame moved down by down rows, but no
// lower than row limit. The caller holds s.mu.
func (s *cursedRenderer) moveFrame(down, limit int) {
	s.row = min(s.row+down, limit)
	if q := s.cpr; q != nil {
		q.down += down
		q.limit = min(q.limit+down, limit)
	}
}

// forgetFrameRow records that an inline frame may have moved in a way that
// can't be followed, such as a resize, which may rewrap the screen. The
// caller holds s.mu.
func (s *cursedRenderer) forgetFrameRow() {
	s.rowKnown = false
	s.askAfter = time.Now().Add(frameRowSettle)
	if s.cpr != nil {
		s.cpr.stale = true
	}
}

// queryFrameRow adds to buf a request for the cursor position, which tells
// the screen row of the inline frame of view, if it has layers that take the
// mouse and the row isn't known. It doesn't ask again before the terminal
// answers, unless the query went stale: its answer may never come, as when
// the terminal narrowed before answering, which moves the cursor off the
// column it answers from. The caller holds s.mu.
func (s *cursedRenderer) queryFrameRow(buf *bytes.Buffer, view *View) {
	x, y := s.scr.Position()
	if view == nil || view.AltScreen || view.layers == nil || view.MouseMode == MouseModeNone ||
		s.noInput || s.rowKnown || s.cpr != nil && !s.cpr.stale || s.width <= 16 || x < 0 || y < 0 ||
		time.Now().Before(s.askAfter) {
		return
	}
	// The terminal answers from the last column. That tells the answer from
	// those to the program's own requests, as an inline frame without a
	// cursor never leaves it there, and keeps an answer from the top row
	// from reading as a press of F3, which takes one of the first 16 columns.
	buf.WriteString(ansi.CursorHorizontalAbsolute(s.width))
	buf.WriteString(ansi.RequestCursorPositionReport)
	buf.WriteString(ansi.CursorHorizontalAbsolute(x + 1))
	s.cpr = &cprQuery{x: s.width - 1, y: y, limit: s.height - s.cellbuf.Height()}
	if s.onQuery != nil {
		s.onQuery()
	}
}

// askFrameRow writes the query of [cursedRenderer.queryFrameRow] for the frame
// on screen, when there's no new frame to add it to. The caller holds s.mu.
func (s *cursedRenderer) askFrameRow() error {
	var buf bytes.Buffer
	s.queryFrameRow(&buf, s.lastView)
	if buf.Len() == 0 {
		return nil
	}
	if s.logger != nil {
		s.logger.Printf("output: %q", buf.String())
	}
	if _, err := io.Copy(s.w, &buf); err != nil {
		return fmt.Errorf("bubbletea: error flushing update to the writer: %w", err)
	}
	return nil
}

// cursorPosition implements renderer.
func (s *cursedRenderer) cursorPosition(msg CursorPositionMsg) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.cpr
	if q == nil || msg.X != q.x {
		return false
	}
	s.cpr = nil
	if !q.stale {
		s.row = min(msg.Y-q.y+q.down, q.limit)
		s.rowKnown = true
		s.noticeHover()
	}
	return true
}
