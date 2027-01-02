package tea

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/lucasb-eyer/go-colorful"
)

type cursedRenderer struct {
	w             io.Writer
	buf           bytes.Buffer // updates buffer to be flushed to [w]
	scr           *uv.TerminalRenderer
	cellbuf       uv.ScreenBuffer
	lastView      *View
	env           []string
	term          string // the terminal type $TERM
	resumeToken   string // the Program Resume Protocol token, see [View.ProgramResume]
	width, height int
	mu            sync.Mutex
	profile       colorprofile.Profile
	logger        uv.Logger
	view          View
	hardTabs      bool // whether to use hard tabs to optimize cursor movements
	backspace     bool // whether to use backspace to optimize cursor movements
	mapnl         bool
	syncdUpdates  bool   // whether to use synchronized output mode for updates
	starting      bool   // indicates whether the renderer is starting after being stopped
	pendingErase  bool   // an scr.Erase() is pending and hasn't been drained by flush yet
	viewStale     bool   // a resize occurred and we are waiting for render() to supply the new View
	noInput       bool   // whether input is disabled, in which case keyboard enhancement queries are pointless
	holdKeys      bool   // modifyOtherKeys is left off, see [cursedRenderer.holdModifyOtherKeys]
	keysOwed      bool   // modifyOtherKeys is turned back on with the next frame
	onQuery       func() // called when a terminal query is written, see [Program.noteQuery]

	// rows are the last alt screen frame's lines, and checked reports that
	// each one is independent ([uv.IndependentLine]): drawn on its own then,
	// a row comes out as it does in the whole frame, so only the rows that
	// changed are drawn again.
	rows     []string
	checked  bool
	failed   int            // the row that failed the check, -1 for none
	imgCaps  imageCaps      // how images are drawn
	images   []*screenImage // the images of the last frame
	imgDirty bool           // images must be drawn again, e.g. their caps changed
	kittyHi  uint8          // the high byte of the last Kitty image ID, see [cursedRenderer.nextKittyID]
	kittyLo  uint8          // the low byte of the last Kitty image ID
	spareRow bool           // the frame has a blank row below the view, see [cursedRenderer.sixelSpareRow]
}

var _ renderer = &cursedRenderer{}

func newCursedRenderer(w io.Writer, env []string, width, height int) (s *cursedRenderer) {
	s = new(cursedRenderer)
	s.w = w
	s.env = env
	s.term = uv.Environ(env).Getenv("TERM")
	s.resumeToken = uv.Environ(env).Getenv(ansi.ProgramResumeTokenEnv)
	s.width, s.height = width, height // This needs to happen before [cursedRenderer.reset].
	s.cellbuf = uv.NewScreenBuffer(s.width, s.height)
	s.failed = -1
	s.imgCaps = imageCaps{cellW: defaultCellWidth, cellH: defaultCellHeight}
	s.kittyHi = kittyImageBase()
	reset(s)
	return
}

// setLogger sets the logger for the renderer.
func (s *cursedRenderer) setLogger(logger uv.Logger) {
	s.mu.Lock()
	s.logger = logger
	s.mu.Unlock()
}

// setNoInput disables keyboard enhancement requests. When the program runs
// without input, the terminal's response to a keyboard enhancement query
// would arrive after the program has exited and leak into the shell.
func (s *cursedRenderer) setNoInput(noInput bool) {
	s.noInput = noInput
}

// holdModifyOtherKeys implements renderer. The image check turns
// modifyOtherKeys off inside tmux, which otherwise sends the answers of the
// terminal it runs in as key presses, and the renderer leaves it off until
// the check is done. The next frame turns it back on.
func (s *cursedRenderer) holdModifyOtherKeys(hold bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keysOwed = s.keysOwed || !hold && s.holdKeys
	s.holdKeys = hold
}

// resetKeyboardEnhancements writes the sequences that reset keyboard
// enhancement protocols when switching between the main and alt screens.
// modifyOtherKeys has no stack, so it is reset in place; the Kitty keyboard
// stack is popped, but only if we previously pushed an entry (i.e. this is
// not the first render). With input disabled the keyboard protocol is never
// touched.
func (s *cursedRenderer) resetKeyboardEnhancements(buf *bytes.Buffer) {
	if s.noInput {
		return
	}
	_, _ = buf.WriteString(ansi.ResetModifyOtherKeys)
	if s.lastView != nil {
		_, _ = buf.WriteString(ansi.PopKittyKeyboard(1))
	}
}

// setOptimizations sets the cursor movement optimizations.
func (s *cursedRenderer) setOptimizations(hardTabs, backspace, mapnl bool) {
	s.mu.Lock()
	s.hardTabs = hardTabs
	s.backspace = backspace
	s.mapnl = mapnl
	if s.hardTabs {
		s.scr.SetTabStops(s.width)
	} else {
		s.scr.SetTabStops(-1)
	}
	s.scr.SetBackspace(s.backspace)
	s.scr.SetMapNewline(s.mapnl)
	s.mu.Unlock()
}

// start implements renderer.
func (s *cursedRenderer) start() {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Mark that we're starting. This is used to restore some state when
	// starting the renderer again after it was stopped.
	s.starting = true

	// close disables Unicode mode; restore it for negotiated grapheme widths.
	if s.cellbuf.Method == ansi.GraphemeWidth {
		_, _ = s.scr.WriteString(ansi.SetModeUnicodeCore)
	}

	if s.lastView == nil {
		return
	}

	if s.lastView.AltScreen {
		enableAltScreen(s, true, true)
	}
	enableTextCursor(s, s.lastView.Cursor != nil)
	if s.lastView.Cursor != nil {
		if s.lastView.Cursor.Color != nil {
			col, ok := colorful.MakeColor(s.lastView.Cursor.Color)
			if ok {
				_, _ = s.scr.WriteString(ansi.SetCursorColor(col.Hex()))
			}
		}
		curStyle := encodeCursorStyle(s.lastView.Cursor.Shape, s.lastView.Cursor.Blink)
		if curStyle != 0 && curStyle != 1 {
			_, _ = s.scr.WriteString(ansi.SetCursorStyle(curStyle))
		}
	}
	if s.lastView.ForegroundColor != nil {
		col, ok := colorful.MakeColor(s.lastView.ForegroundColor)
		if ok {
			_, _ = s.scr.WriteString(ansi.SetForegroundColor(col.Hex()))
		}
	}
	if s.lastView.BackgroundColor != nil {
		col, ok := colorful.MakeColor(s.lastView.BackgroundColor)
		if ok {
			_, _ = s.scr.WriteString(ansi.SetBackgroundColor(col.Hex()))
		}
	}
	if !s.lastView.DisableBracketedPasteMode {
		_, _ = s.scr.WriteString(ansi.SetModeBracketedPaste)
	}
	if s.lastView.ReportFocus {
		_, _ = s.scr.WriteString(ansi.SetModeFocusEvent)
	}
	switch s.lastView.MouseMode {
	case MouseModeNone:
	case MouseModeCellMotion:
		_, _ = s.scr.WriteString(ansi.SetModeMouseButtonEvent + ansi.SetModeMouseExtSgr)
	case MouseModeAllMotion:
		_, _ = s.scr.WriteString(ansi.SetModeMouseAnyEvent + ansi.SetModeMouseExtSgr)
	}
	if s.lastView.WindowTitle != "" {
		_, _ = s.scr.WriteString(ansi.SetWindowTitle(s.lastView.WindowTitle))
	}
	if s.lastView.ProgressBar != nil {
		setProgressBar(s, s.lastView.ProgressBar)
	}
	if s.lastView.ProgramStatus != nil {
		setProgramStatus(s, nil, s.lastView.ProgramStatus)
	}
	if s.lastView.ProgramResume != nil {
		// Another program may have replaced the record while we were away.
		setProgramResume(s, s.lastView.ProgramResume)
	}
	if !s.noInput {
		// Enable modifyOtherKeys and Kitty keyboard protocol.
		// Both can coexist; terminals ignore what they don't support.
		if !s.holdKeys {
			_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)
		}

		kittyFlags := keyboardEnhancementsFlags(s.lastView.KeyboardEnhancements)
		// The entry was popped when the renderer was stopped, so push a fresh
		// one for the screen we're about to restore.
		_, _ = s.scr.WriteString(ansi.PushKittyKeyboard(kittyFlags))
	}
}

// close implements renderer.
func (s *cursedRenderer) close(done bool) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// What start wrote goes before the resets, which skip the screen's buffer.
	_ = s.scr.Flush()

	// Exit the altScreen and show cursor before closing. It's important that
	// we don't change the [cursedRenderer] altScreen and cursorHidden states
	// so that we can restore them when we start the renderer again. This is
	// used when the user suspends the program and then resumes it.
	if lv := s.lastView; lv != nil { //nolint:nestif
		// NOTE: The Kitty keyboard specs specify that the terminal should have
		// two registries for the main and alt screens. We disable keyboard
		// enhancements whenever we enter/exit alt screen mode in
		// [cursedRenderer.flush].
		// Here, we pop the keyboard protocol of the last screen used
		// assuming the other screen is already popped when we switched
		// screens. With input disabled we never pushed an entry, so there is
		// nothing to pop.
		if !s.noInput {
			_, _ = s.buf.WriteString(ansi.ResetModifyOtherKeys)
			_, _ = s.buf.WriteString(ansi.PopKittyKeyboard(1))
		}
		s.keysOwed = false

		// Remove images, so none is left behind on the screen.
		s.clearImages()

		// Go to the bottom of the screen.
		// We need to go to the bottom of the screen regardless of whether
		// we're in alt screen mode or not to avoid leaving the cursor in the
		// middle in terminals that don't support alt screen mode.
		s.scr.MoveTo(0, s.cellbuf.Height()-1)
		// Without the alt screen, the last frame stays once the program is
		// done. If its last line has text, keep that too and go below it.
		if done && !lv.AltScreen {
			if !blankLine(s.cellbuf.Line(s.cellbuf.Height() - 1)) {
				_, _ = s.scr.WriteString("\r\n")
			}
			s.scr.SetPosition(0, 0) // another Run draws below this frame
		}
		// Clear the bottom line regardless of the mode to keep the prompt line clean.
		_, _ = s.scr.WriteString(ansi.EraseScreenBelow)
		_ = s.scr.Flush() // we need to flush to write the cursor movement
		if lv.AltScreen {
			enableAltScreen(s, false, true)
		}
		if lv.Cursor == nil {
			enableTextCursor(s, true)
		}
		if !lv.DisableBracketedPasteMode {
			_, _ = s.scr.WriteString(ansi.ResetModeBracketedPaste)
		}
		if lv.ReportFocus {
			_, _ = s.scr.WriteString(ansi.ResetModeFocusEvent)
		}
		switch lv.MouseMode {
		case MouseModeNone:
		case MouseModeCellMotion, MouseModeAllMotion:
			_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent +
				ansi.ResetModeMouseAnyEvent +
				ansi.ResetModeMouseExtSgr)
		}

		if lv.WindowTitle != "" {
			// Clear the window title if it was set.
			_, _ = s.scr.WriteString(ansi.SetWindowTitle(""))
		}
		if lc := lv.Cursor; lc != nil {
			curShape := encodeCursorStyle(lc.Shape, lc.Blink)
			if curShape != 0 && curShape != 1 {
				// Reset the cursor style to default if it was set to something other
				// blinking block.
				_, _ = s.scr.WriteString(ansi.SetCursorStyle(0))
			}

			if lc.Color != nil {
				_, _ = s.scr.WriteString(ansi.ResetCursorColor)
			}
		}

		if lv.BackgroundColor != nil {
			_, _ = s.scr.WriteString(ansi.ResetBackgroundColor)
		}
		if lv.ForegroundColor != nil {
			_, _ = s.scr.WriteString(ansi.ResetForegroundColor)
		}
		if lv.ProgressBar != nil && lv.ProgressBar.State != ProgressBarNone {
			_, _ = s.scr.WriteString(ansi.ResetProgressBar)
		}
		// Done and error should outlive the program. Anything else would go
		// stale, as terminals only drop it when the process exits, which it
		// doesn't on suspend and exec. start sends the status again.
		if ps := lv.ProgramStatus; ps != nil && ps.State != ProgramStateDone && ps.State != ProgramStateError {
			_, _ = s.scr.WriteString(ansi.ClearProgramStatusID(ps.ID))
		}
		// The resume command is left in place: a closing terminal needs it,
		// and terminals drop it when the process exits.
	}

	if s.cellbuf.Method == ansi.GraphemeWidth {
		// Make sure to turn off Unicode mode (2027)
		_, _ = s.scr.WriteString(ansi.ResetModeUnicodeCore)
	}

	if err := s.scr.Flush(); err != nil {
		return fmt.Errorf("bubbletea: error closing screen writer: %w", err)
	}

	if s.buf.Len() > 0 {
		if s.logger != nil {
			s.logger.Printf("output: %q", s.buf.String())
		}
		if _, err := io.Copy(s.w, &s.buf); err != nil {
			return fmt.Errorf("bubbletea: error writing to screen: %w", err)
		}
		s.buf.Reset()
	}

	x, y := s.scr.Position()

	// We want to clear the renderer state but not the cursor position. This is
	// because we might be putting the tea process in the background, run some
	// other process, and then return to the tea process. We want to keep the
	// cursor position so that we can continue where we left off.
	reset(s)
	s.scr.SetPosition(x, y)

	return nil
}

// query writes a terminal query and reports it to onQuery.
func (s *cursedRenderer) query(seq string) {
	_, _ = s.scr.WriteString(seq)
	if s.onQuery != nil {
		s.onQuery()
	}
}

// writeString implements renderer.
func (s *cursedRenderer) writeString(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.scr.WriteString(str) //nolint:wrapcheck
}

// flush implements renderer.
func (s *cursedRenderer) flush(closing bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.flushLocked(closing)
}

// changed implements renderer. It is what makes flushLocked draw: a first
// frame, an erase, images to draw again, or a view other than the last one.
func (s *cursedRenderer) changed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.starting || s.pendingErase || s.imgDirty || s.keysOwed || !viewEquals(s.lastView, &s.view)
}

// flushLocked is [cursedRenderer.flush] for callers that hold s.mu.
func (s *cursedRenderer) flushLocked(closing bool) (bool, error) {
	if !closing && s.viewStale {
		return false, nil
	}

	view := s.view
	frameArea := uv.Rect(0, 0, s.width, s.height)
	if len(view.Content) == 0 {
		// If the component is nil, we should clear the screen buffer.
		frameArea.Max.Y = 0
	}

	content := uv.NewStyledString(view.Content)
	if !view.AltScreen {
		// We need to resizes the screen based on the frame height and
		// terminal width. This is because the frame height can change based on
		// the content of the frame. For example, if the frame contains a list
		// of items, the height of the frame will be the number of items in the
		// list. This is different from the alt screen buffer, which has a
		// fixed height and width.
		frameHeight := content.Height()
		if frameHeight != frameArea.Dy() {
			frameArea.Max.Y = frameHeight
		}
	}
	s.spareRow = !view.AltScreen && s.sixelSpareRow(view.Images, frameArea.Dy())
	if s.spareRow {
		frameArea.Max.Y++
	}

	// An empty screen buffer has zero width as well as zero height.
	if frameArea.Dy() == 0 {
		frameArea.Max.X = 0
	}

	// Restore tab stops if we have tab optimizations enabled.
	if s.starting && s.hardTabs {
		_, _ = s.scr.WriteString(ansi.SetTabEvery8Columns)
	}

	// Oversized inline frames retain only the rows that fit on the screen.
	held := frameArea
	held.Max.Y = min(held.Max.Y, s.height)
	if !s.starting && !closing && !s.pendingErase && !s.imgDirty && !s.keysOwed && s.lastView != nil && viewEquals(s.lastView, &view) && held == s.cellbuf.Bounds() {
		// No changes, nothing to do.
		return false, nil
	}

	// Whether the text renderer clears the screen, taking images drawn over
	// the text with it.
	erased := s.starting || s.pendingErase || frameArea != s.cellbuf.Bounds()

	// Use the previous frame before replacing its cells, once per redraw even
	// if several resize events arrived since it was drawn.
	if !view.AltScreen {
		s.skipReflowedRows()
	}

	// We're no longer starting.
	s.starting = false
	s.pendingErase = false

	resized := frameArea != s.cellbuf.Bounds()
	if resized {
		s.scr.Erase() // Force a full redraw to avoid artifacts.

		// We need to reset the touched lines buffer to match the new height.
		s.cellbuf.Touched = nil

		// Resize the screen buffer to match the frame area. This is necessary
		// to ensure that the screen buffer is the same size as the frame area
		// and to avoid rendering issues when the frame area is smaller than
		// the screen buffer.
		s.cellbuf.Resize(frameArea.Dx(), frameArea.Dy())
	}

	// Rows the last frame's images covered hold image cells, not text, so
	// they are drawn again even when their text didn't change.
	imageCellRows := s.imageCellRows()

	// A frame of independent rows over one of the same shape draws only the
	// rows that changed: the others are in the buffer already, untouched, so
	// the renderer does not diff them either. A frame more than nine in ten
	// of whose rows changed, such as a scroll, is drawn whole, unchecked:
	// checking a row costs up to a tenth of drawing and diffing one, so the
	// few rows kept would not pay for checking the others.
	var rows []string
	var checked bool
	failed := -1
	if view.AltScreen && !closing {
		rows = strings.Split(view.Content, "\n")
		switch f := s.failed; {
		case changedRows(rows, s.rows)*10 > len(rows)*9:
		case f >= 0 && rows[f] == s.rows[f]: // it fails again
			failed = f
		default:
			checked = true
			for y, row := range rows {
				if (!s.checked || row != s.rows[y]) && !uv.IndependentLine(s.cellbuf.Method, row, y == len(rows)-1) {
					checked, failed = false, y
					break
				}
			}
		}
	}

	// The rows kept must have been drawn from checked rows too: a frame drawn
	// whole and unchecked may have carried something from one row into the
	// next, which drawing a row apart would not undo.
	//
	// Either way, every line drawn is touched whole first, so the renderer
	// diffs it whole: it is drawn into the cells alone, since comparing each
	// cell with the one it replaces, as the screen buffer does, would decide
	// nothing.
	cells := &untrackedCells{s.cellbuf.Buffer, s.cellbuf.Method}
	if checked && s.checked && !resized && len(rows) == len(s.rows) && len(rows) <= s.cellbuf.Height() {
		w := s.cellbuf.Width()
		for y, row := range rows {
			if row != s.rows[y] || imageCellRows[y] {
				s.cellbuf.TouchLine(0, y, w)
				uv.NewStyledString(row).Draw(cells, uv.Rect(0, y, w, 1))
			}
		}
	} else {
		// Clear our screen buffer before copying the new frame into it to
		// ensure we erase any old content.
		s.cellbuf.Clear()
		content.Draw(cells, s.cellbuf.Bounds())
	}

	s.rows, s.checked, s.failed = rows, checked, failed

	// If the frame height is greater than the screen height, we drop the
	// lines from the top of the buffer.
	var top int
	if frameHeight := frameArea.Dy(); frameHeight > s.height {
		top = frameHeight - s.height
		s.cellbuf.Lines = s.cellbuf.Lines[top:]
	}
	goneImages := s.layoutImages(view.Images, top)

	// Alt screen mode.
	shouldUpdateAltScreen := (s.lastView == nil && view.AltScreen) || (s.lastView != nil && s.lastView.AltScreen != view.AltScreen)
	deletes := s.drawImageCells(goneImages, shouldUpdateAltScreen)
	if shouldUpdateAltScreen {
		// We want to enter/exit altscreen mode but defer writing the actual
		// sequences until we flush the rest of the updates. This is because we
		// control the cursor visibility and we need to ensure that happens
		// after entering/exiting alt screen mode. Some terminals have
		// different cursor visibility states for main and alt screen modes and
		// this ensures we handle that correctly.
		enableAltScreen(s, view.AltScreen, false)
	}

	// bracketed paste mode.
	if s.lastView == nil || view.DisableBracketedPasteMode != s.lastView.DisableBracketedPasteMode {
		if !view.DisableBracketedPasteMode {
			_, _ = s.scr.WriteString(ansi.SetModeBracketedPaste)
		} else if s.lastView != nil {
			_, _ = s.scr.WriteString(ansi.ResetModeBracketedPaste)
		}
	}

	// report focus events mode.
	if s.lastView == nil || s.lastView.ReportFocus != view.ReportFocus {
		if view.ReportFocus {
			_, _ = s.scr.WriteString(ansi.SetModeFocusEvent)
		} else if s.lastView != nil {
			_, _ = s.scr.WriteString(ansi.ResetModeFocusEvent)
		}
	}

	// mouse events mode.
	if s.lastView == nil || view.MouseMode != s.lastView.MouseMode {
		switch view.MouseMode {
		case MouseModeNone:
			if s.lastView != nil && s.lastView.MouseMode != MouseModeNone {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent +
					ansi.ResetModeMouseAnyEvent +
					ansi.ResetModeMouseExtSgr)
			}
		case MouseModeCellMotion:
			if s.lastView != nil && s.lastView.MouseMode == MouseModeAllMotion {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseAnyEvent)
			}
			_, _ = s.scr.WriteString(ansi.SetModeMouseButtonEvent + ansi.SetModeMouseExtSgr)
		case MouseModeAllMotion:
			if s.lastView != nil && s.lastView.MouseMode == MouseModeCellMotion {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent)
			}
			_, _ = s.scr.WriteString(ansi.SetModeMouseAnyEvent + ansi.SetModeMouseExtSgr)
		}
	}

	// Set window title.
	if s.lastView == nil || view.WindowTitle != s.lastView.WindowTitle {
		if s.lastView != nil || view.WindowTitle != "" {
			_, _ = s.scr.WriteString(ansi.SetWindowTitle(view.WindowTitle))
		}
	}

	if s.keysOwed {
		s.keysOwed = false
		if !s.noInput && !s.holdKeys {
			_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)
		}
	}

	// kitty keyboard protocol. Skipped entirely when input is disabled: the
	// enhancements only affect keyboard input, and querying the terminal
	// would leave its response unconsumed, leaking into the shell after
	// the program exits.
	if !s.noInput && (s.lastView == nil || view.KeyboardEnhancements != s.lastView.KeyboardEnhancements ||
		view.AltScreen != s.lastView.AltScreen) {
		// NOTE: We need to reset the keyboard protocol when switching
		// between main and alt screen. This is because the specs specify
		// two different states for the main and alt screen.

		// Enable modifyOtherKeys and Kitty keyboard protocol.
		if !s.holdKeys {
			_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)
		}

		kittyFlags := keyboardEnhancementsFlags(view.KeyboardEnhancements)
		if s.lastView == nil || view.AltScreen != s.lastView.AltScreen {
			// First render or screen switch: the previous screen's entry
			// (if any) is popped below, so push a fresh one for this
			// screen.
			_, _ = s.scr.WriteString(ansi.PushKittyKeyboard(kittyFlags))
		} else {
			// Only the flags changed while the same screen stays active.
			// Update the topmost stack entry in place instead of popping
			// and re-pushing, so a keyboard change doesn't churn the
			// stack. Note that this overwrites whatever entry is currently
			// on top, which is normally ours.
			_, _ = s.scr.WriteString(ansi.KittyKeyboard(kittyFlags, 1))
		}
		if !closing {
			// Request keyboard enhancements when they change
			s.query(ansi.RequestKittyKeyboard)
		}
	}

	// Set terminal colors.
	var (
		cc, lcc  color.Color
		lfg, lbg color.Color
	)
	if view.Cursor != nil {
		cc = view.Cursor.Color
	}
	if s.lastView != nil {
		if s.lastView.Cursor != nil {
			lcc = s.lastView.Cursor.Color
		}
		lfg = s.lastView.ForegroundColor
		lbg = s.lastView.BackgroundColor
	}
	for _, c := range []struct {
		newColor color.Color
		oldColor color.Color
		reset    string
		setter   func(string) string
	}{
		{newColor: cc, oldColor: lcc, reset: ansi.ResetCursorColor, setter: ansi.SetCursorColor},
		{newColor: view.ForegroundColor, oldColor: lfg, reset: ansi.ResetForegroundColor, setter: ansi.SetForegroundColor},
		{newColor: view.BackgroundColor, oldColor: lbg, reset: ansi.ResetBackgroundColor, setter: ansi.SetBackgroundColor},
	} {
		if !colorEqual(c.newColor, c.oldColor) {
			if c.newColor == nil {
				// Reset the color if it was set to nil.
				_, _ = s.scr.WriteString(c.reset)
			} else {
				// Set the color.
				col, ok := colorful.MakeColor(c.newColor)
				if ok {
					_, _ = s.scr.WriteString(c.setter(col.Hex()))
				}
			}
		}
	}

	// Set cursor shape and blink if set.
	var ccStyle, lcStyle int
	var lcur *Cursor
	ccur := view.Cursor
	if lv := s.lastView; lv != nil {
		lcur = lv.Cursor
	}
	if ccur != nil {
		ccStyle = encodeCursorStyle(ccur.Shape, ccur.Blink)
	}
	if lcur != nil {
		lcStyle = encodeCursorStyle(lcur.Shape, lcur.Blink)
	}
	if ccStyle != lcStyle {
		_, _ = s.scr.WriteString(ansi.SetCursorStyle(ccStyle))
	}

	// Render progress bar if it's changed.
	if (s.lastView == nil && view.ProgressBar != nil && view.ProgressBar.State != ProgressBarNone) ||
		(s.lastView != nil && (s.lastView.ProgressBar == nil) != (view.ProgressBar == nil)) ||
		(s.lastView != nil && s.lastView.ProgressBar != nil && view.ProgressBar != nil && *s.lastView.ProgressBar != *view.ProgressBar) {
		// Render or clear the progress bar if it was added or removed.
		setProgressBar(s, view.ProgressBar)
	}

	// Report the program status if it's changed.
	var lps *ProgramStatus
	if s.lastView != nil {
		lps = s.lastView.ProgramStatus
	}
	if !programStatusEquals(lps, view.ProgramStatus) {
		setProgramStatus(s, lps, view.ProgramStatus)
	}

	// Report how to resume the program if it's changed.
	var lpr *ProgramResume
	if s.lastView != nil {
		lpr = s.lastView.ProgramResume
	}
	if !programResumeEquals(lpr, view.ProgramResume) {
		setProgramResume(s, view.ProgramResume)
	}

	// Render and queue changes to the screen buffer.
	s.scr.Render(s.cellbuf.RenderBuffer)
	if !shouldUpdateAltScreen {
		// Kitty images that are gone are deleted once nothing on screen shows
		// them. A terminal may show a frame before it's done, as some do when
		// resized during a synchronized update, and deleting them first would
		// leave holes until the rest of the frame arrives.
		_, _ = s.scr.WriteString(deletes)
	}
	// tmux loses Sixel images that arrive during a synchronized update, so
	// there they're drawn right after it.
	imagesAfterSync := s.imgCaps.tmux && s.syncdUpdates
	if !imagesAfterSync {
		s.drawImagesOver(goneImages, erased || shouldUpdateAltScreen)
	}

	if cur := view.Cursor; cur != nil {
		// MoveTo must come after [uv.TerminalRenderer.Render] because the
		// cursor position might get updated during rendering.
		// It is relative to the frame, whose first rows may not fit.
		s.scr.MoveTo(cur.X, max(cur.Y-top, 0))
	} else if !view.AltScreen {
		// We don't want the cursor to be dangling at the end of the line in
		// inline mode because it can cause unwanted line wraps in some
		// terminals. So we move it to the beginning of the next line if
		// necessary.
		// This is only needed when the cursor is hidden because when it's
		// visible, we already set its position above.
		x, y := s.scr.Position()
		if x >= s.width-1 {
			s.scr.MoveTo(0, y)
		}
	}

	if err := s.scr.Flush(); err != nil {
		return true, fmt.Errorf("bubbletea: error flushing screen writer: %w", err)
	}

	var afterSync []byte
	if imagesAfterSync {
		n := s.buf.Len()
		x, y := s.scr.Position()
		s.drawImagesOver(goneImages, erased || shouldUpdateAltScreen)
		s.scr.MoveTo(x, y)
		if err := s.scr.Flush(); err != nil {
			return true, fmt.Errorf("bubbletea: error flushing screen writer: %w", err)
		}
		afterSync = bytes.Clone(s.buf.Bytes()[n:])
		s.buf.Truncate(n)
	}

	// Check if we have any render updates to flush.
	hasUpdates := s.buf.Len() > 0

	// Cursor visibility.
	didShowCursor := s.lastView != nil && s.lastView.Cursor != nil
	showCursor := view.Cursor != nil
	hideCursor := !showCursor
	shouldUpdateCursorVis := (s.lastView == nil || didShowCursor != showCursor) || shouldUpdateAltScreen

	// Build final output buffer with synchronized output or hide/show cursor
	// updates. But first, enter/exit alt screen mode if needed.
	//
	// Here, we have two scenarios:
	// 1. Synchronized output updates are supported. In this case, we want to
	//    wrap all updates, unless it's just a cursor visibility change, in
	//    synchronized output mode. This is because synchronized output mode
	//    takes care of rendering the updates atomically. In the case of
	//    just a cursor visibility change, we don't need to enter
	//    synchronized output mode because it's just a single sequence to
	//    flush out to the terminal.
	//
	// 2. We don't have synchronized output updates support. In this case, and
	//    if the cursor is visible or should be visible, we wrap the updates
	//    with hide/show cursor sequences to try and mitigate cursor
	//    flickering. This is terminal dependent and may still result in
	//    flickering in some terminals. It's the best effort we can do instead
	//    of showing the cursor flying around the screen during updates.

	var buf bytes.Buffer
	if shouldUpdateAltScreen {
		// Images of the screen we're leaving are deleted while it's active.
		buf.WriteString(deletes)
		// We always reset keyboard enhancements when switching screens
		// because the terminal is expected to have two different keyboard
		// registries for main and alt screens.
		s.resetKeyboardEnhancements(&buf)
		if view.AltScreen {
			// Entering alt screen mode.
			buf.WriteString(ansi.SetModeAltScreenSaveCursor)
		} else {
			// Exiting alt screen mode.
			buf.WriteString(ansi.ResetModeAltScreenSaveCursor)
		}
	}

	if s.syncdUpdates {
		if hasUpdates {
			// We have synchronized output updates enabled.
			buf.WriteString(ansi.SetModeSynchronizedOutput)
		}
		if shouldUpdateCursorVis && hideCursor {
			// Do we need to update the cursor visibility to hidden? If so, do
			// it here before writing any updates to the buffer.
			_, _ = buf.WriteString(ansi.ResetModeTextCursorEnable)
		}
	} else if (shouldUpdateCursorVis && hideCursor) || (hasUpdates && showCursor && didShowCursor) {
		_, _ = buf.WriteString(ansi.ResetModeTextCursorEnable)
	}

	if hasUpdates {
		buf.Write(s.buf.Bytes())
	}

	if s.syncdUpdates {
		if shouldUpdateCursorVis && showCursor {
			// Do we need to update the cursor visibility to visible? If so, do
			// it here after writing any updates to the buffer.
			_, _ = buf.WriteString(ansi.SetModeTextCursorEnable)
		}
		if hasUpdates {
			// Close synchronized output mode.
			buf.WriteString(ansi.ResetModeSynchronizedOutput)
		}
	} else if (shouldUpdateCursorVis && showCursor) || (hasUpdates && showCursor && didShowCursor) {
		_, _ = buf.WriteString(ansi.SetModeTextCursorEnable)
	}
	buf.Write(afterSync)

	// Reset internal screen renderer buffer.
	s.buf.Reset()

	// If our updates flush buffer has content, write it to the output writer.
	if buf.Len() > 0 {
		if s.logger != nil {
			s.logger.Printf("output: %q", buf.String())
		}
		if _, err := io.Copy(s.w, &buf); err != nil {
			return true, fmt.Errorf("bubbletea: error flushing update to the writer: %w", err)
		}
	}

	s.lastView = &view
	s.imgDirty = false

	return true, nil
}

// render implements renderer.
func (s *cursedRenderer) render(v View) {
	s.mu.Lock()
	defer s.mu.Unlock()

	v.ForegroundColor = snapshotColor(v.ForegroundColor)
	v.BackgroundColor = snapshotColor(v.BackgroundColor)
	if v.Cursor != nil {
		c := *v.Cursor
		c.Color = snapshotColor(c.Color)
		v.Cursor = &c
	}
	if v.ProgressBar != nil {
		pb := *v.ProgressBar
		v.ProgressBar = &pb
	}
	if v.ProgramStatus != nil {
		ps := *v.ProgramStatus
		v.ProgramStatus = &ps
	}
	// Keep our own copy of the arguments, so a model that reuses its slice
	// can't change what we last reported.
	if pr := v.ProgramResume; pr != nil {
		v.ProgramResume = &ProgramResume{Args: slices.Clone(pr.Args), Dir: pr.Dir}
	}
	v.Images = slices.Clone(v.Images)
	for i, im := range v.Images {
		if im.Clip != nil {
			c := *im.Clip
			v.Images[i].Clip = &c
		}
	}
	v.Content = expandTabs(v.Content, s.cellbuf.Method)
	if viewEquals(s.lastView, &v) {
		// There may be no flush for an unchanged view, but its handler can
		// have captured newer model state.
		s.lastView.OnMouse = v.OnMouse
	}
	s.view = v
	s.viewStale = false
}

// reset implements renderer.
func (s *cursedRenderer) reset() {
	s.mu.Lock()
	reset(s)
	s.mu.Unlock()
}

func reset(s *cursedRenderer) {
	s.buf.Reset()
	scr := uv.NewTerminalRenderer(&s.buf, s.env)
	scr.SetColorProfile(s.profile)
	scr.SetRelativeCursor(true) // Always start in inline mode
	scr.SetFullscreen(false)    // Always start in inline mode
	if s.hardTabs {
		scr.SetTabStops(s.width)
	} else {
		scr.SetTabStops(-1)
	}
	scr.SetBackspace(s.backspace)
	scr.SetMapNewline(s.mapnl)
	scr.SetScrollOptim(runtime.GOOS != "windows") // disable scroll optimization on Windows due to bugs in some terminals
	s.scr = scr
}

// setColorProfile implements renderer.
func (s *cursedRenderer) setColorProfile(p colorprofile.Profile) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.profile == p {
		return
	}
	s.profile = p
	s.scr.SetColorProfile(p)
	// What is on screen was downsampled with the previous profile, so draw it
	// again even if the view is unchanged.
	if s.lastView != nil {
		s.scr.Erase()
		s.pendingErase = true
	}
}

// resize implements renderer.
func (s *cursedRenderer) resize(w, h int) {
	s.mu.Lock()
	// We need to mark the screen for clear to force a redraw. However, we
	// only do so if we're using alt screen or the width has changed.
	// That's because redrawing is expensive and we can avoid it if the
	// width hasn't changed in inline mode. On the other hand, when using
	// alt screen mode, we always want to redraw because some terminals
	// would scroll the screen and our content would be lost.
	s.scr.Erase()
	// A terminal that gets wider may have no tab stops in the new columns, so
	// set them again.
	if s.hardTabs && w != s.width {
		_, _ = s.scr.WriteString(ansi.SetTabEvery8Columns)
	}
	s.width, s.height = w, h
	s.scr.Resize(s.width, s.height)
	s.pendingErase = true
	s.viewStale = true
	s.mu.Unlock()
}

// skipReflowedRows accounts for terminal reflow before the relative cursor
// move to the top of the previous frame. This assumes the terminal reflows
// using the rendered cell widths. GNU screen truncates instead, so adjusting
// there could erase output above the frame.
func (s *cursedRenderer) skipReflowedRows() {
	width := s.width
	if width <= 0 || width >= s.cellbuf.Width() || s.lastView == nil || s.lastView.AltScreen {
		return
	}
	if uv.Environ(s.env).Getenv("STY") != "" {
		return
	}

	// Use the clipped cells actually drawn above the cursor, not the source
	// view or the unused columns at the end of each row.
	_, y := s.scr.Position()
	var reflowed int
	for i := 0; i < y && i < len(s.cellbuf.Lines); i++ {
		row := s.cellbuf.Lines[i]
		end := len(row)
		for end > 0 && (row[end-1].Width == 0 || row[end-1].Equal(&uv.EmptyCell)) {
			end--
		}
		var col int
		for _, cell := range row[:end] {
			if cell.Width <= 0 || cell.Width > width {
				continue
			}
			// A wide cell moves whole to the next row, leaving a gap.
			if col+cell.Width > width {
				reflowed++
				col = 0
			}
			col += cell.Width
		}
	}
	if reflowed > 0 {
		// Leave the logical cursor alone so the redraw's relative move
		// adds to this one.
		_, _ = s.scr.WriteString(ansi.CursorUp(reflowed))
	}
}

// clearScreen implements renderer.
func (s *cursedRenderer) clearScreen() {
	s.mu.Lock()
	// Move the cursor to the top left corner of the screen and trigger a full
	// screen redraw.
	s.scr.MoveTo(0, 0)
	s.scr.Erase()
	s.pendingErase = true
	s.mu.Unlock()
}

// clearView implements renderer.
func (s *cursedRenderer) clearView() {
	s.mu.Lock()
	// Blank the view content so the next flush writes nothing to the output.
	// Terminal mode flags such as AltScreen are preserved so that the screen
	// mode is restored correctly when the program resumes after the subprocess
	// exits (see close and start). See issue #431.
	s.view.Content = ""
	s.view.Cursor = nil
	s.view.Images = nil
	s.mu.Unlock()
}

// enableAltScreen sets the alt screen mode.
// Note that this writes to the buffer directly if write is true.
func enableAltScreen(s *cursedRenderer, enable bool, write bool) {
	if enable {
		enterAltScreen(s, write)
	} else {
		exitAltScreen(s, write)
	}
}

func enterAltScreen(s *cursedRenderer, write bool) {
	s.scr.SaveCursor()
	if write {
		s.buf.WriteString(ansi.SetModeAltScreenSaveCursor)
	}
	s.scr.SetFullscreen(true)
	s.scr.SetRelativeCursor(false)
	s.scr.Erase()
}

func exitAltScreen(s *cursedRenderer, write bool) {
	s.scr.Erase()
	s.scr.SetRelativeCursor(true)
	s.scr.SetFullscreen(false)
	if write {
		s.buf.WriteString(ansi.ResetModeAltScreenSaveCursor)
	}
	s.scr.RestoreCursor()
}

// enableTextCursor sets the text cursor mode.
func enableTextCursor(s *cursedRenderer, enable bool) {
	if enable {
		_, _ = s.scr.WriteString(ansi.SetModeTextCursorEnable)
	} else {
		_, _ = s.scr.WriteString(ansi.ResetModeTextCursorEnable)
	}
}

// setSyncdUpdates implements renderer.
func (s *cursedRenderer) setSyncdUpdates(syncd bool) {
	s.mu.Lock()
	s.syncdUpdates = syncd
	s.mu.Unlock()
}

// setWidthMethod implements renderer.
func (s *cursedRenderer) setWidthMethod(method ansi.Method) {
	s.mu.Lock()
	if method == ansi.GraphemeWidth {
		// Turn on Unicode mode (2027) for accurate grapheme width calculation.
		// This is needed for proper rendering of wide characters and emojis.
		_, _ = s.scr.WriteString(ansi.SetModeUnicodeCore)
	} else if s.cellbuf.Method == ansi.GraphemeWidth {
		// Turn off Unicode mode if we're switching away from grapheme width
		// calculation to avoid issues with some terminals that might still be
		// in Unicode mode and render characters incorrectly.
		_, _ = s.scr.WriteString(ansi.ResetModeUnicodeCore)
	}
	s.cellbuf.Method = method
	s.checked, s.failed = false, -1 // the rows measure differently: check them again
	s.mu.Unlock()
}

// insertAbove implements renderer.
func (s *cursedRenderer) insertAbove(str string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(str) == 0 {
		return nil
	}

	// render only queues the latest view; the frame ticker draws it later, so
	// a print can arrive before the view the program just returned is on the
	// terminal. Draw that view first, so the lines go above what is actually
	// on screen: scrolling with the old frame's geometry can move rows of the
	// old frame into the scrollback, and a view that leaves the alt screen
	// hasn't left it yet, so the lines would be printed on the alt screen and
	// lost. A view that enters the alt screen is left for later: until then,
	// the lines are still printed on the normal screen, where they persist.
	if !s.view.AltScreen {
		if _, err := s.flushLocked(false); err != nil {
			return fmt.Errorf("bubbletea: error flushing before insert above: %w", err)
		}
	}

	// There is nothing above a view on the alt screen: writing there would
	// only overwrite it.
	if s.lastView != nil && s.lastView.AltScreen {
		return nil
	}

	if s.profile != colorprofile.TrueColor {
		// Views are downsampled when they're drawn, but this is written as is.
		str = downsample(str, s.profile)
	}

	var sb strings.Builder
	w, h := s.cellbuf.Width(), s.cellbuf.Height()
	_, y := s.scr.Position()
	// Before the first flush, the cell buffer still has the terminal height
	// rather than the height of the current inline view.
	if s.lastView == nil && !s.view.AltScreen {
		h = uv.NewStyledString(s.view.Content).Height()
		if y < 0 {
			y = 0
		}
	}

	lines := strings.Split(str, "\n")
	offset := len(lines)
	for i, line := range lines {
		// Write tabs as spaces, as in a view, so their columns can be counted.
		// Tabs after the last text show nothing, but as spaces they could wrap.
		if strings.Contains(line, "\t") {
			line = expandTabs(trimTabs(line, s.cellbuf.Method), s.cellbuf.Method)
			lines[i] = line
		}
		// Count the rows the terminal uses for the line, measured with the
		// active width method (#1802); a wide character that does not fit in
		// the last column wraps early, so the total width alone under-counts.
		// Hardwrap starts a new row for a control character after a full row,
		// but the terminal doesn't, so count without them. A line is never wider
		// than its number of bytes, so most don't need counting.
		if w > 0 && len(line) > w {
			text := strings.Map(func(r rune) rune {
				if r < 0x20 || r == 0x7f {
					return -1
				}
				return r
			}, ansi.Strip(line))
			offset += strings.Count(s.cellbuf.Method.Hardwrap(text, w, true), "\n")
		}
	}

	// Making room for the lines scrolls the screen, which pushes the top of
	// an inline frame into the scrollback when the lines don't fit on the
	// screen with it. Then the frame is erased instead, the lines are written
	// where it was, and it's drawn again below them, so the lines that don't
	// fit above it go into the scrollback.
	redraw := offset+h > s.height

	sb.WriteByte('\r')
	if redraw {
		if y > 0 {
			sb.WriteString(ansi.CursorUp(y))
		}
		// Erase the frame without starting in its top left cell. When the
		// frame fills the screen, that's the screen's corner, and tmux takes
		// an erase from there for a clear and first copies the screen into
		// its scrollback.
		sb.WriteString(ansi.EraseLineRight + ansi.CursorForward(1) + ansi.EraseScreenBelow + "\r")
	} else {
		// We need to scroll the screen up by the number of lines in the queue.
		down := h - y - 1
		if down > 0 {
			sb.WriteString(ansi.CursorDown(down))
		}

		// Scroll the screen up by the offset to make room for the new lines.
		sb.WriteString(strings.Repeat("\n", offset))

		// XXX: Now go to the top of the screen, insert new lines, and write
		// the queued strings. It is important to use [Screen.moveCursor]
		// instead of [Screen.move] because we don't want to perform any checks
		// on the cursor position.
		up := offset + h - 1
		sb.WriteString(ansi.CursorUp(up))
		sb.WriteString(ansi.InsertLine(offset))
	}
	for _, line := range lines {
		sb.WriteString(ansi.EraseLineRight)
		sb.WriteString(line)
		sb.WriteString("\r\n")
	}

	s.scr.SetPosition(0, 0)
	if redraw {
		s.scr.Erase()
		s.pendingErase = true
	}

	// Scrolling and inserting lines may move images drawn over the text
	// differently than the text, so the next frame draws everything again.
	if s.hasImagesOver() {
		s.scr.Erase()
		s.pendingErase = true
	}

	if s.logger != nil {
		s.logger.Printf("insert above: %q", sb.String())
	}

	// A view that enters the alt screen is drawn there by the next flush,
	// which must not take the lines with it.
	if redraw && !s.view.AltScreen {
		// The lines go out in the same update as the frame drawn below them.
		_, _ = s.scr.WriteString(sb.String())
		if _, err := s.flushLocked(false); err != nil {
			return fmt.Errorf("bubbletea: error flushing after insert above: %w", err)
		}
		return nil
	}

	_, err := io.WriteString(s.w, sb.String())
	if err != nil {
		return fmt.Errorf("bubbletea: error writing insert above to the writer: %w", err)
	}

	return nil
}

// onMouse implements renderer.
func (s *cursedRenderer) onMouse(m MouseMsg) Cmd {
	var onMouse func(MouseMsg) Cmd
	s.mu.Lock()
	if s.lastView != nil {
		onMouse = s.lastView.OnMouse
	}
	s.mu.Unlock()
	if onMouse != nil {
		return onMouse(m)
	}
	return nil
}

func setProgressBar(s *cursedRenderer, pb *ProgressBar) {
	if pb == nil {
		_, _ = s.scr.WriteString(ansi.ResetProgressBar)
		return
	}

	var seq string
	switch pb.State {
	case ProgressBarNone:
		seq = ansi.ResetProgressBar
	case ProgressBarDefault:
		seq = ansi.SetProgressBar(pb.Value)
	case ProgressBarError:
		seq = ansi.SetErrorProgressBar(pb.Value)
	case ProgressBarIndeterminate:
		seq = ansi.SetIndeterminateProgressBar
	case ProgressBarWarning:
		seq = ansi.SetWarningProgressBar(pb.Value)
	}
	if seq != "" {
		_, _ = s.scr.WriteString(seq)
	}
}

func programStatusEquals(a, b *ProgramStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// setProgramStatus reports cur to the terminal. When cur is nil, or addresses
// a different record than prev, the record of prev is cleared first.
func setProgramStatus(s *cursedRenderer, prev, cur *ProgramStatus) {
	if prev != nil && (cur == nil || cur.ID != prev.ID) {
		_, _ = s.scr.WriteString(ansi.ClearProgramStatusID(prev.ID))
	}
	if cur != nil {
		_, _ = s.scr.WriteString(ansi.SetProgramStatus(*cur))
	}
}

func programResumeEquals(a, b *ProgramResume) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Dir == b.Dir && slices.Equal(a.Args, b.Args)
}

// setProgramResume reports pr to the terminal. When pr is nil, or can't be
// reported, the record is cleared so an outdated command isn't resumed.
// Nothing is sent when the terminal didn't give us a token.
func setProgramResume(s *cursedRenderer, pr *ProgramResume) {
	if s.resumeToken == "" {
		return
	}
	pid, now := os.Getpid(), time.Now()
	var seq string
	if pr != nil {
		seq = ansi.SetProgramResume(s.resumeToken, pid, now, *pr)
	}
	if seq == "" {
		seq = ansi.ClearProgramResume(s.resumeToken, pid, now)
	}
	_, _ = s.scr.WriteString(seq)
}

// reportsProgramResume implements renderer.
func (s *cursedRenderer) reportsProgramResume() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumeToken != "" && s.lastView != nil && s.lastView.ProgramResume != nil
}

// snapshotColor keeps a model from changing a previous frame by reusing a color.
func snapshotColor(c color.Color) color.Color {
	if c == nil {
		return nil
	}
	return color.RGBA64Model.Convert(c)
}

// colorEqual reports whether two colors are equal. Colors are compared by
// their RGBA values, which is all the terminal ever sees, rather than with ==,
// which panics on [color.Color] implementations whose dynamic type is
// uncomparable (e.g. a struct containing a slice). A nil color stays distinct
// from any other color so that resetting a color still works.
func colorEqual(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

// downsample converts the colors in str to ones that the profile has. It reads
// styles as a view does, so broken ones are left out.
func downsample(str string, profile colorprofile.Profile) string {
	if profile <= colorprofile.NoTTY {
		return ansi.Strip(str)
	}

	var b strings.Builder
	var pen, last uv.Style
	var state byte
	p := ansi.GetParser()
	defer ansi.PutParser(p)
	for len(str) > 0 {
		p.Reset() // a sequence that is cut off leaves the last command in place
		seq, _, n, newState := ansi.DecodeSequence(str, state, p)
		if ansi.HasCsiPrefix(seq) && p.Command() == 'm' {
			uv.ReadStyle(p.Params(), &pen)
			style := uv.ConvertStyle(pen, profile)
			diff := style.Diff(&last)
			if diff == "" {
				// Repeat the style instead of writing nothing: a sequence cut
				// off before this one would take the next text with it.
				diff = style.String()
			}
			if style.IsZero() {
				diff = ansi.ResetStyle // also ends a style of an earlier print
			}
			b.WriteString(diff)
			last = style
		} else {
			b.WriteString(seq)
		}
		str, state = str[n:], newState
	}
	return b.String()
}

// tabWidth is the number of columns between the tab stops of a view.
const tabWidth = 8

// expandTabs replaces each tab in str with spaces up to the next tab stop. The
// cell buffer has no cell for a tab, so drawing one would drop it. Tabs inside
// escape sequences are left alone.
func expandTabs(str string, method ansi.Method) string {
	if !strings.Contains(str, "\t") {
		return str
	}

	var b strings.Builder
	var state byte
	var prev string
	var start, col int // the text not written yet, and the column it starts at
	for i := 0; i < len(str); {
		seq, _, n, newState := method.DecodeSequenceInString(str[i:], state, nil)
		switch seq {
		case "\n", "\r":
			b.WriteString(str[start : i+n])
			start, col = i+n, 0
		case "\t":
			text := str[start:i]
			col += method.StringWidth(text)
			b.WriteString(text)
			// A tab ends an escape sequence that was cut off, but a space can
			// continue it and take the text after it along. Cancel it instead.
			if _, _, m, _ := method.DecodeSequenceInString(prev+" ", 0, nil); prev != "" && m > len(prev) {
				b.WriteByte(ansi.CAN)
			}
			spaces := tabWidth - col%tabWidth
			b.WriteString(strings.Repeat(" ", spaces))
			start, col = i+n, col+spaces
		}
		prev, state = seq, newState
		i += n
	}
	b.WriteString(str[start:])
	return b.String()
}

// trimTabs removes the tabs after the last text in line, and keeps the escape
// sequences between them.
func trimTabs(line string, method ansi.Method) string {
	var tail strings.Builder
	var state byte
	var end int // the end of the last text
	for i := 0; i < len(line); {
		seq, width, n, newState := method.DecodeSequenceInString(line[i:], state, nil)
		i, state = i+n, newState
		if width > 0 {
			end = i
			tail.Reset()
		} else if seq != "\t" {
			tail.WriteString(seq)
		}
	}
	return line[:end] + tail.String()
}

// blankLine reports whether nothing is drawn on a line.
func blankLine(line uv.Line) bool {
	for i := range line {
		if !line[i].Equal(&uv.EmptyCell) {
			return false
		}
	}
	return true
}

func viewEquals(a, b *View) bool {
	if a == nil || b == nil {
		return false
	}

	if !programStatusEquals(a.ProgramStatus, b.ProgramStatus) ||
		!programResumeEquals(a.ProgramResume, b.ProgramResume) {
		return false
	}

	if a.Content != b.Content ||
		a.AltScreen != b.AltScreen ||
		a.DisableBracketedPasteMode != b.DisableBracketedPasteMode ||
		a.ReportFocus != b.ReportFocus ||
		a.MouseMode != b.MouseMode ||
		a.WindowTitle != b.WindowTitle ||
		!colorEqual(a.ForegroundColor, b.ForegroundColor) ||
		!colorEqual(a.BackgroundColor, b.BackgroundColor) ||
		a.KeyboardEnhancements != b.KeyboardEnhancements ||
		!imagesEqual(a.Images, b.Images) {
		return false
	}

	if (a.Cursor == nil) != (b.Cursor == nil) {
		return false
	}
	if a.Cursor != nil && b.Cursor != nil {
		if a.Cursor.X != b.Cursor.X ||
			a.Cursor.Y != b.Cursor.Y ||
			a.Cursor.Shape != b.Cursor.Shape ||
			a.Cursor.Blink != b.Cursor.Blink ||
			!colorEqual(a.Cursor.Color, b.Cursor.Color) {
			return false
		}
	}

	if (a.ProgressBar == nil) != (b.ProgressBar == nil) {
		return false
	}
	if a.ProgressBar != nil && b.ProgressBar != nil {
		if *a.ProgressBar != *b.ProgressBar {
			return false
		}
	}

	return true
}

func keyboardEnhancementsFlags(ke KeyboardEnhancements) int {
	flags := 1 // always enable basic key disambiguation
	if ke.ReportEventTypes {
		flags |= ansi.KittyReportEventTypes
	}
	if ke.ReportAlternateKeys {
		flags |= ansi.KittyReportAlternateKeys
	}
	if ke.ReportAllKeysAsEscapeCodes {
		flags |= ansi.KittyReportAllKeysAsEscapeCodes
	}
	if ke.ReportAssociatedText {
		flags |= ansi.KittyReportAssociatedKeys
	}
	return flags
}

// changedRows is how many of rows differ from was, row for row: all of them
// when the frame changed shape.
func changedRows(rows, was []string) int {
	if len(rows) != len(was) {
		return len(rows)
	}
	n := 0
	for y := range rows {
		if rows[y] != was[y] {
			n++
		}
	}
	return n
}

// untrackedCells is a cell buffer as a [uv.Screen], without the change
// tracking of a [uv.RenderBuffer]: what is drawn into it is not compared with
// what it replaces, and no line is touched.
type untrackedCells struct {
	*uv.Buffer
	method ansi.Method
}

// WidthMethod returns the width method used to measure the cells.
func (c *untrackedCells) WidthMethod() uv.WidthMethod {
	return c.method
}
