// Package tea provides a framework for building rich terminal user interfaces
// based on the paradigms of The Elm Architecture. It's well-suited for simple
// and complex terminal applications, either inline, full-window, or a mix of
// both. It's been battle-tested in several large projects and is
// production-ready.
//
// A tutorial is available at https://github.com/charmbracelet/bubbletea/tree/main/tutorials
//
// Example programs can be found at https://github.com/charmbracelet/bubbletea/tree/main/examples
//
// # WebAssembly
//
// Programs build for GOOS=js and GOOS=wasip1 with GOARCH=wasm. There, Bubble
// Tea doesn't open a TTY or put the terminal in raw mode, and the window size
// comes from COLUMNS and LINES (80x24 by default). There are no resize
// signals, so the host should send a [WindowSizeMsg] when the size changes.
//
// When a wasip1 program runs in a real terminal, for example under wasmtime,
// stdin stays in the terminal's line mode: keys are echoed and only arrive
// after Enter. Put the terminal in raw mode around the runtime instead:
//
//	stty raw -echo; wasmtime app.wasm; stty sane
package tea

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"log"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/cancelreader"
)

// ErrProgramPanic is returned by [Program.Run] when the program recovers from a panic.
var ErrProgramPanic = errors.New("program experienced a panic")

// ErrProgramKilled is returned by [Program.Run] when the program gets killed.
var ErrProgramKilled = errors.New("program was killed")

// ErrInterrupted is returned by [Program.Run] when the program get a SIGINT
// signal, or when it receives a [InterruptMsg].
var ErrInterrupted = errors.New("program was interrupted")

// Msg contain data from the result of a IO operation. Msgs trigger the update
// function and, henceforth, the UI.
type Msg = uv.Event

// Model contains the program's state as well as its core functions.
type Model interface {
	// Init is the first function that will be called. It returns an optional
	// initial command. To not perform an initial command return nil.
	Init() Cmd

	// Update is called when a message is received. Use it to inspect messages
	// and, in response, update the model and/or send a command.
	Update(Msg) (Model, Cmd)

	// View renders the program's UI as a [View]. The view is rendered after
	// every Update.
	View() View
}

// NewView is a helper function to create a new [View] with the given styled
// string. A styled string represents text with styles and hyperlinks encoded
// as ANSI escape codes.
//
// Example:
//
//	```go
//	v := tea.NewView("Hello, World!")
//	```
func NewView(s string) View {
	var view View
	view.SetContent(s)
	return view
}

// View represents a terminal view that can be composed of multiple layers.
// It can also contain a cursor that will be rendered on top of the layers.
type View struct {
	// Content is the screen content of the view. It holds styled strings that
	// will be rendered to the terminal when the view is rendered.
	//
	// A styled string represents text with styles and hyperlinks encoded as
	// ANSI escape codes.
	//
	// Tabs are drawn as spaces up to the next multiple of 8 columns.
	//
	// Example:
	//
	//  ```go
	//  v := tea.NewView("Hello, World!")
	//  ```
	Content string

	// OnMouse is an optional mouse message handler that can be used to
	// intercept mouse messages that depends on view content from last render.
	// It can be useful for implementing view-specific behavior without
	// breaking the unidirectional data flow of Bubble Tea.
	//
	// Example:
	//
	//  ```go
	//  content := "Hello, World!"
	//  v := tea.NewView(content)
	//  v.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
	//      return func() tea.Msg {
	//        m := msg.Mouse()
	//        // Check if the mouse is within the bounds of "World!"
	//        start := strings.Index(content, "World!")
	//        end := start + len("World!")
	//        if m.Y == 0 && m.X >= start && m.X < end {
	//          // Mouse is over "World!"
	//          return MyCustomMsg{
	//            MouseMsg: msg,
	//          }
	//		  }
	//      }
	//    }
	//    return nil
	//  }
	//  return v
	//  ```
	OnMouse func(msg MouseMsg) Cmd

	// Cursor represents the cursor position, style, and visibility on the
	// screen. When not nil, the cursor will be shown at the specified
	// position.
	Cursor *Cursor

	// Images are pictures shown in the view, over its Content. Each one is
	// placed in cells relative to the view's top-left cell. See [Image].
	//
	// Example:
	//
	//  ```go
	//  v := tea.NewView("Look at this cat:\n\n\n\n\n")
	//  v.Images = []tea.Image{{Image: m.cat, X: 0, Y: 1, Height: 4}}
	//  ```
	Images []Image

	// BackgroundColor when not nil, sets the terminal background color. Use
	// nil to reset to the terminal's default background color.
	BackgroundColor color.Color

	// ForegroundColor when not nil, sets the terminal foreground color. Use
	// nil to reset to the terminal's default foreground color.
	ForegroundColor color.Color

	// WindowTitle sets the terminal window title. Support depends on the
	// terminal.
	WindowTitle string

	// ProgressBar when not nil, shows a progress bar in the terminal's
	// progress bar section. Support depends on the terminal.
	ProgressBar *ProgressBar

	// ProgramStatus when not nil, reports the program status to the terminal
	// using the Program Status Protocol (OSC 7501): whether the program is
	// idle, working, waiting on the user, done, or failed. Support depends on
	// the terminal.
	//
	// The status usually addresses the root record (empty ID). Changing it
	// sends a new report, and setting it back to nil clears the record.
	//
	// When the program exits, is suspended, or runs another one with [Exec], a
	// done or error status is left for the user to find and any other status is
	// cleared. It is sent again when the program resumes.
	ProgramStatus *ProgramStatus

	// ProgramResume when not nil, tells the terminal how to resume the
	// program after the terminal restarts, using the Program Resume Protocol
	// (OSC 7577). Support depends on the terminal: one that supports it sets
	// the OSC7577_TOKEN environment variable (see [EnvMsg]), and nothing is
	// reported without it. Resuming is a hint the terminal may ignore.
	//
	// Changing it sends a new report, and setting it back to nil, or to a
	// command that can't be reported, clears the record. It is reported again
	// when the program gets the terminal back after a suspend or [Exec].
	// While it is set, programs started with [ExecProcess] don't inherit the
	// token, so they can't take the program's place.
	//
	// It is not cleared when the program exits, because a program that exits
	// as the terminal closes must keep it. When the user quits, leave it nil
	// in the last view so the terminal doesn't bring the program back.
	ProgramResume *ProgramResume

	// AltScreen puts the program in the alternate screen buffer
	// (i.e. the program goes into full window mode). Note that the altscreen will
	// be automatically exited when the program quits.
	//
	// Example:
	//
	//	func (m model) View() tea.View {
	//	    v := tea.NewView("Hello, World!")
	//	    v.AltScreen = true
	//	    return v
	//	}
	//
	AltScreen bool

	// ReportFocus enables reporting when the terminal gains and loses focus.
	// When this is enabled [FocusMsg] and [BlurMsg] messages will be sent to
	// your Update method.
	//
	// Note that while most terminals and multiplexers support focus reporting,
	// some do not. Also note that tmux needs to be configured to report focus
	// events.
	ReportFocus bool

	// DisableBracketedPasteMode disables bracketed paste mode for this view.
	DisableBracketedPasteMode bool

	// MouseMode sets the mouse mode for this view. It can be one of
	// [MouseModeNone], [MouseModeCellMotion], or [MouseModeAllMotion].
	MouseMode MouseMode

	// KeyboardEnhancements describes what keyboard enhancement features Bubble
	// Tea should request from the terminal.
	//
	// Bubble Tea supports requesting the following keyboard enhancement features:
	//   - ReportEventTypes: requests the terminal to report key repeat and
	//     release events.
	//
	// If the terminal supports any of these features, your program will
	// receive  a [KeyboardEnhancementsMsg] that indicates which features are
	// available.
	KeyboardEnhancements KeyboardEnhancements
}

// KeyboardEnhancements describes the requested keyboard enhancement features.
// If the terminal supports any of them, it will respond with a
// [KeyboardEnhancementsMsg] that indicates which features are supported.

// KeyboardEnhancements defines different keyboard enhancement features that
// can be requested from the terminal.

// KeyboardEnhancements defines different keyboard enhancement features that
// can be requested from the terminal.
//
// By default, Bubble Tea requests basic key disambiguation features from the
// terminal. If the terminal supports keyboard enhancements, or any of its
// additional features, it will respond with a [KeyboardEnhancementsMsg] that
// indicates which features are supported.
//
// Example:
//
//	```go
//	func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
//	  switch msg := msg.(type) {
//	  case tea.KeyboardEnhancementsMsg:
//	    // We have basic key disambiguation support.
//	    // We can handle "shift+enter", "ctrl+i", etc.
//		m.keyboardEnhancements = msg
//		if msg.ReportEventTypes {
//		  // Even better! We can now handle key repeat and release events.
//		}
//	  case tea.KeyPressMsg:
//	    switch msg.String() {
//	    case "shift+enter":
//	      // Handle shift+enter
//	      // This would not be possible without keyboard enhancements.
//	    case "ctrl+j":
//	      // Handle ctrl+j
//	    }
//	  case tea.KeyReleaseMsg:
//	    // Whoa! A key was released!
//	  }
//
//	  return m, nil
//	}
//
//	func (m model) View() tea.View {
//	  v := tea.NewView("Press some keys!")
//	  // Request reporting key repeat and release events.
//	  v.KeyboardEnhancements.ReportEventTypes = true
//	  return v
//	}
//	```
type KeyboardEnhancements struct {
	// ReportEventTypes requests the terminal to report key repeat and release
	// events.
	// If supported, your program will receive [KeyReleaseMsg]s and
	// [KeyPressMsg] with the [Key.IsRepeat] field set indicating that this is
	// a it's part of a key repeat sequence.
	ReportEventTypes bool

	// ReportAlternateKeys requests the terminal to report alternate key values
	// in addition to the main ones.
	// Note that only key events represented as escape codes will affected by
	// this enhancement.
	ReportAlternateKeys bool

	// ReportAllKeysAsEscapeCodes requests the terminal to report all key
	// events, including plain text keys, as escape codes.
	// When this is enabled, text won't be sent as plain text but instead as
	// escape codes that encode the key value and modifiers.
	ReportAllKeysAsEscapeCodes bool

	// ReportAssociatedText requests the terminal to report the text associated
	// with key events.
	// Note that this is an enhancement to
	// [KeyboardEnhancements.ReportAllKeysAsEscapeCodes] and only has an effect
	// if that is enabled.
	ReportAssociatedText bool
}

// SetContent is a helper method to set the content of a [View] with a styled
// string. A styled string represents text with styles and hyperlinks encoded
// as ANSI escape codes.
//
// Example:
//
//	```go
//	var v tea.View
//	v.SetContent("Hello, World!")
//	```
func (v *View) SetContent(s string) {
	v.Content = s
}

// MouseMode represents the mouse mode of a view.
type MouseMode int

const (
	// MouseModeNone disables mouse events.
	MouseModeNone MouseMode = iota

	// MouseModeCellMotion enables mouse click, release, and wheel events.
	// Mouse movement events are also captured if a mouse button is pressed
	// (i.e., drag events). Cell motion mode is better supported than all
	// motion mode.
	//
	// This will try to enable the mouse in extended mode (SGR), if that is not
	// supported by the terminal it will fall back to normal mode (X10).
	MouseModeCellMotion

	// MouseModeAllMotion enables all mouse events, including click, release,
	// wheel, and movement events. You will receive mouse movement events even
	// when no buttons are pressed.
	//
	// This will try to enable the mouse in extended mode (SGR), if that is not
	// supported by the terminal it will fall back to normal mode (X10).
	MouseModeAllMotion
)

// ProgressBarState represents the state of the progress bar.
type ProgressBarState int

// Progress bar states.
const (
	ProgressBarNone ProgressBarState = iota
	ProgressBarDefault
	ProgressBarError
	ProgressBarIndeterminate
	ProgressBarWarning
)

// String returns a human-readable name for the given [ProgressBarState].
// Values outside the known range return "Unknown".
func (s ProgressBarState) String() string {
	switch s {
	case ProgressBarNone:
		return "None"
	case ProgressBarDefault:
		return "Default"
	case ProgressBarError:
		return "Error"
	case ProgressBarIndeterminate:
		return "Indeterminate"
	case ProgressBarWarning:
		return "Warning"
	default:
		return "Unknown"
	}
}

// ProgressBar represents the terminal progress bar.
//
// Support depends on the terminal.
//
// See https://learn.microsoft.com/en-us/windows/terminal/tutorials/progress-bar-sequences
type ProgressBar struct {
	// State is the current state of the progress bar. It can be one of
	// [ProgressBarNone], [ProgressBarDefault], [ProgressBarError],
	// [ProgressBarIndeterminate], and [ProgressBarWarning].
	State ProgressBarState
	// Value is the current value of the progress bar. It should be between
	// 0 and 100.
	Value int
}

// NewProgressBar returns a new progress bar with the given state and value.
// The value is ignored if the state is [ProgressBarNone] or
// [ProgressBarIndeterminate].
func NewProgressBar(state ProgressBarState, value int) *ProgressBar {
	return &ProgressBar{
		State: state,
		Value: min(max(value, 0), 100),
	}
}

// Cursor represents a cursor on the terminal screen.
type Cursor struct {
	// Position is a [Position] that determines the cursor's position on the
	// screen relative to the top left corner of the frame.
	Position

	// Color is a [color.Color] that determines the cursor's color.
	Color color.Color

	// Shape is a [CursorShape] that determines the cursor's shape.
	Shape CursorShape

	// Blink is a boolean that determines whether the cursor should blink.
	Blink bool
}

// NewCursor returns a new cursor with the default settings and the given
// position.
func NewCursor(x, y int) *Cursor {
	return &Cursor{
		Position: Position{X: x, Y: y},
		Color:    nil,
		Shape:    CursorBlock,
		Blink:    true,
	}
}

// Cmd is an IO operation that returns a message when it's complete. If it's
// nil it's considered a no-op. Use it for things like HTTP requests, timers,
// saving and loading from disk, and so on.
//
// Note that there's almost never a reason to use a command to send a message
// to another part of your program. That can almost always be done in the
// update function.
type Cmd func() Msg

// channelHandlers manages the series of channels returned by various processes.
// It allows us to wait for those processes to terminate before exiting the
// program.
type channelHandlers struct {
	handlers []chan struct{}
	mu       sync.RWMutex
}

// Adds a channel to the list of handlers. We wait for all handlers to terminate
// gracefully on shutdown.
func (h *channelHandlers) add(ch chan struct{}) {
	h.mu.Lock()
	h.handlers = append(h.handlers, ch)
	h.mu.Unlock()
}

// shutdown waits for all handlers to terminate.
func (h *channelHandlers) shutdown() {
	var wg sync.WaitGroup

	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, ch := range h.handlers {
		wg.Add(1)
		go func(ch chan struct{}) {
			<-ch
			wg.Done()
		}(ch)
	}
	wg.Wait()
}

// Program is a terminal user interface.
type Program struct {
	// disableInput disables all input. This is useful for programs that
	// don't need input, like a progress bar or a spinner.
	disableInput bool

	// disableSignalHandler disables the signal handler that Bubble Tea sets up
	// for Programs. This is useful if you want to handle signals yourself.
	disableSignalHandler bool

	// disableCatchPanics disables the panic catching that Bubble Tea does by
	// default. If panic catching is disabled the terminal will be in a fairly
	// unusable state after a panic because Bubble Tea will not perform its usual
	// cleanup on exit.
	disableCatchPanics bool

	// filter supplies an event filter that will be invoked before Bubble Tea
	// processes a tea.Msg. The event filter can return any tea.Msg which will
	// then get handled by Bubble Tea instead of the original event. If the
	// event filter returns nil, the event will be ignored and Bubble Tea will
	// not process it.
	//
	// As an example, this could be used to prevent a program from shutting
	// down if there are unsaved changes.
	//
	// Example:
	//
	//	func filter(m tea.Model, msg tea.Msg) tea.Msg {
	//		if _, ok := msg.(tea.QuitMsg); !ok {
	//			return msg
	//		}
	//
	//		model := m.(myModel)
	//		if model.hasChanges {
	//			return nil
	//		}
	//
	//		return msg
	//	}
	//
	//	p := tea.NewProgram(Model{});
	//	p.filter = filter
	//
	//	if _,err := p.Run(context.Background()); err != nil {
	//		fmt.Println("Error running program:", err)
	//		os.Exit(1)
	//	}
	filter func(Model, Msg) Msg

	// fps sets a custom maximum fps at which the renderer should run. If less
	// than 1, the default value of 60 will be used. If over 120, the fps will
	// be capped at 120.
	fps int

	// initialModel is the initial model for the program and is the only
	// required field when creating a new program.
	initialModel Model

	// disableRenderer prevents the program from rendering to the terminal.
	// This can be useful for running daemon-like programs that don't require a
	// UI but still want to take advantage of Bubble Tea's architecture.
	disableRenderer bool

	// handlers is a list of channels that need to be waited on before the
	// program can exit.
	handlers channelHandlers

	// ctx is the programs's internal context for signalling internal teardown.
	// It is built and derived from the externalCtx in NewProgram().
	ctx    context.Context
	cancel context.CancelFunc

	// externalCtx is a context that was passed in via WithContext, otherwise defaulting
	// to ctx.Background() (in case it was not), the internal context is derived from it.
	externalCtx context.Context

	msgs         chan Msg
	errs         chan error
	writeErr     error // first error writing to the output; guarded by writeErrMu
	writeErrMu   sync.Mutex
	finished     chan struct{} // closed when Run returns; guarded by runMu
	runMu        sync.Mutex
	ctxMu        sync.Mutex // guards ctx, which Run replaces while Send may read it
	shutdownOnce sync.Once
	started      atomic.Bool

	// run is the state of the current run, see [runState].
	run *runState

	// ranOnce reports whether [Program.Run] has been called before, so its
	// per-run state can be reinitialized on subsequent runs.
	ranOnce bool

	profile *colorprofile.Profile // the terminal color profile

	// forcedProfile reports that the color profile came from
	// [WithColorProfile] rather than from detection. A forced profile is not
	// upgraded when the terminal reports that it supports more colors.
	forcedProfile bool

	// where to send output, this will usually be os.Stdout.
	output    io.Writer
	outputBuf bytes.Buffer // buffer used to queue commands to be sent to the output

	// ttyOutput is null if output is not a TTY. It is set only once, as the
	// resize listener reads it while the terminal is restored.
	ttyOutput           term.File
	previousOutputState *term.State
	renderer            renderer

	// the environment variables for the program, defaults to os.Environ().
	environ uv.Environ
	// the program's logger for debugging.
	logger    uv.Logger
	tracePath string

	// where to read inputs from, this will usually be os.Stdin.
	input io.Reader
	// sharedInput wraps input if reads of it can't be interrupted. See
	// [Program.shareInput].
	sharedInput *sharedInput
	// ttyInput is null if input is not a TTY.
	ttyInput              term.File
	previousTtyInputState *term.State
	cancelReader          cancelreader.CancelReader
	inputScanner          *uv.TerminalReader
	readLoopDone          chan struct{}

	// lastQuery is when a terminal query was last written, in Unix
	// nanoseconds, or 0 once its reply has been read. See
	// [Program.drainQueryReplies].
	lastQuery atomic.Int64

	// da1Pending counts the primary device attributes (DA1) requests written
	// for anyone but the image check that haven't been answered: the
	// program's own, sent with [Raw], and the one [Program.drainQueryReplies]
	// sends. See [Program.imageReply].
	da1Pending atomic.Int64
	// da1Owed counts the image check's DA1 requests it ended without the
	// answers of. Inside tmux, they may never come, so a drain forgets them.
	da1Owed atomic.Int64

	// modes keeps track of terminal modes that have been enabled or disabled.
	ignoreSignals uint32

	// terminalReleased reports whether the terminal is released to another
	// process, see [Program.releaseTerminal]. The program ignores signals
	// meanwhile.
	terminalReleased atomic.Bool

	// terminalLent reports whether the program itself lent the terminal to
	// another process, see [Program.handOffTerminal]. The program leaves the
	// terminal alone when it shuts down meanwhile. That's not so after a call
	// to [Program.ReleaseTerminal]: the program still writes its final output.
	terminalLent atomic.Bool

	// rendererRunning reports whether there is a renderer goroutine to stop.
	rendererRunning atomic.Bool

	// rendererDone is used to stop the renderer.
	rendererDone chan struct{}

	// rendererWake tells the renderer there is something to draw. See
	// [Program.startRenderer].
	rendererWake chan struct{}

	// Initial window size. Mainly used for testing.
	width, height int

	// whether to use hard tabs to optimize cursor movements
	useHardTabs bool
	// whether to use backspace to optimize cursor movements
	useBackspace bool

	// imageProtocol is how images are drawn, see [WithImageProtocol].
	imageProtocol ImageProtocol
	// imgQuery is the check of how the terminal draws images.
	imgQuery imageQuery

	// widthQuery is the check of how the terminal measures text.
	widthQuery widthQuery
	// tmuxPassthrough replaces [tmuxPassthrough] in tests.
	tmuxPassthrough func(uv.Environ) (allowed, known bool)

	// Desktop notification state. Only touched by the event loop and Run.
	notifyProto  notifyProtocol
	notifyClicks bool // the terminal said it reports clicks
	notifyCount  int  // used to make OSC 99 IDs unique
	// The notification support check, run once the program first sends a
	// notification or asks for [NotificationSupportMsg].
	notifyQuery   notifyQueryState
	notifyTimer   *time.Timer
	notifyPending []Notification // held until the check picks a protocol
	notifyAnswer  bool           // the program asked for NotificationSupportMsg

	// IDs of notifications that report clicks, closed when the terminal is
	// released. Guarded by notifyMu since Kill may release it concurrently.
	notifyMu        sync.Mutex
	notifyClickable []string

	// Last focus state reported by the terminal, if any.
	focusKnown, focused bool

	mu sync.Mutex
}

// Quit is a special command that tells the Bubble Tea program to exit.
func Quit() Msg {
	return QuitMsg{}
}

// QuitMsg signals that the program should quit. You can send a [QuitMsg] with
// [Quit].
type QuitMsg struct{}

// Suspend is a special command that tells the Bubble Tea program to suspend.
func Suspend() Msg {
	return SuspendMsg{}
}

// SuspendMsg signals the program should suspend.
// This usually happens when ctrl+z is pressed on common programs, but since
// bubbletea puts the terminal in raw mode, we need to handle it in a
// per-program basis.
//
// You can send this message with [Suspend()].
type SuspendMsg struct{}

// ResumeMsg can be listen to do something once a program is resumed back
// from a suspend state.
type ResumeMsg struct{}

// InterruptMsg signals the program should suspend.
// This usually happens when ctrl+c is pressed on common programs, but since
// bubbletea puts the terminal in raw mode, we need to handle it in a
// per-program basis.
//
// You can send this message with [Interrupt()].
type InterruptMsg struct{}

// Interrupt is a special command that tells the Bubble Tea program to
// interrupt.
func Interrupt() Msg {
	return InterruptMsg{}
}

// NewProgram creates a new [Program].
func NewProgram(model Model, opts ...ProgramOption) *Program {
	p := &Program{
		initialModel: model,
		msgs:         make(chan Msg),
		errs:         make(chan error, 1),
		finished:     make(chan struct{}),
		rendererDone: make(chan struct{}),
		rendererWake: make(chan struct{}, 1),
	}

	// Apply all options to the program.
	for _, opt := range opts {
		opt(p)
	}

	// A context can be provided with a ProgramOption, but if none was provided
	// we'll use the default background context.
	if p.externalCtx == nil {
		p.externalCtx = context.Background()
	}
	// Initialize context and teardown channel.
	p.ctx, p.cancel = context.WithCancel(p.externalCtx)

	// if no output was set, set it to stdout
	if p.output == nil {
		p.output = os.Stdout
	}

	// if no environment was set, set it to os.Environ()
	if p.environ == nil {
		p.environ = os.Environ()
	}

	if p.fps < 1 {
		p.fps = defaultFPS
	} else if p.fps > maxFPS {
		p.fps = maxFPS
	}

	tracePath, traceOk := os.LookupEnv("TEA_TRACE")
	if traceOk && len(tracePath) > 0 {
		p.tracePath = tracePath
	}

	return p
}

func (p *Program) handleSignals() chan struct{} {
	ch := make(chan struct{})

	// Run sets finished before it starts the handlers. Read it here, not in
	// the goroutine below, which may still be running when Run is called
	// again and replaces it.
	finished := p.finished

	// Listen for SIGINT and SIGTERM.
	//
	// In most cases ^C will not send an interrupt because the terminal will be
	// in raw mode and ^C will be captured as a keystroke and sent along to
	// Program.Update as a KeyMsg. When input is not a TTY, however, ^C will be
	// caught here.
	//
	// SIGTERM is sent by unix utilities (like kill) to terminate a process.
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sig)

		for {
			select {
			case <-p.ctx.Done():
				// The program is shutting down: report the handler done so
				// shutdown can proceed, but keep the signal subscription
				// alive until Run returns. A second SIGINT/SIGTERM arriving
				// while the terminal is being restored is then caught and
				// dropped instead of taking the runtime's default path,
				// which kills the process before the terminal is restored.
				close(ch)
				if finished != nil {
					<-finished
				}
				return

			case s := <-sig:
				if p.ignoringSignals() {
					continue
				}
				var msg Msg = QuitMsg{}
				if s == syscall.SIGINT {
					msg = InterruptMsg{}
				}
				select {
				case p.msgs <- msg:
				case <-p.ctx.Done():
				}
			}
		}
	}()

	return ch
}

// handleResize handles terminal resize events.
func (p *Program) handleResize() chan struct{} {
	ch := make(chan struct{})

	if p.ttyOutput != nil {
		// Listen for window resizes.
		go p.listenForResize(ch)
	} else {
		close(ch)
	}

	return ch
}

// handleCommands runs commands in a goroutine and sends the result to the
// program's message channel.
func (p *Program) handleCommands(cmds chan Cmd) chan struct{} {
	ch := make(chan struct{})
	run := p.run

	go func() {
		defer close(ch)

		for {
			select {
			case <-p.ctx.Done():
				return

			case cmd := <-cmds:
				if cmd == nil {
					continue
				}

				// Don't wait on these goroutines, otherwise the shutdown
				// latency would get too large as a Cmd can run for some time
				// (e.g. tick commands that sleep for half a second). It's not
				// possible to cancel them so we'll have to leak the goroutine
				// until Cmd returns.
				go func() {
					// Recover from panics.
					if !p.disableCatchPanics {
						defer p.recoverCmdPanic(run)
					}

					msg := cmd() // this can be long.
					p.send(run.ctx, msg)
				}()
			}
		}
	}()

	return ch
}

// eventLoop is the central message loop. It receives and handles the default
// Bubble Tea messages, update the model and triggers redraws.
func (p *Program) eventLoop(model Model, cmds chan Cmd) (Model, error) {
	for {
		select {
		case <-p.ctx.Done():
			return model, nil

		case err := <-p.errs:
			return model, err

		case msg := <-p.msgs:
			// A command run by a Sequence or a Batch waits to hear whether its
			// message ended the program, which the filter decides: it may drop
			// or replace a QuitMsg, or turn another message into one.
			var ack chan<- bool
			if m, ok := msg.(awaitedMsg); ok {
				msg, ack = m.msg, m.done
			}
			if ack == nil && p.widthReply(msg) { // answers don't come from a command
				if p.widthQuery.probe.Done() {
					p.render(model)
				}
				continue
			}
			msg = p.translateInputEvent(msg)

			if size, ok := msg.(WindowSizeMsg); ok && !isPlausibleWindowSize(size.Width, size.Height) {
				if ack != nil {
					ack <- false
				}
				continue
			}

			// Filter messages.
			if p.filter != nil {
				msg = p.filter(model, msg)
			}
			if ack != nil {
				ack <- isTerminalMsg(msg)
			}
			if msg == nil {
				continue
			}

			// Handle special internal messages.
			switch msg := msg.(type) {
			case QuitMsg:
				return model, nil

			case InterruptMsg:
				return model, ErrInterrupted

			case SuspendMsg:
				if suspendSupported {
					p.suspend()
				}

			case CapabilityMsg:
				if reportsTrueColor(msg.Content) && !p.forcedProfile && *p.profile != colorprofile.TrueColor {
					tc := colorprofile.TrueColor
					p.profile = &tc
					go p.Send(ColorProfileMsg{*p.profile})
				}

			case ModeReportMsg:
				switch msg.Mode {
				case ansi.ModeSynchronizedOutput:
					if msg.Value == ansi.ModeReset {
						// The terminal supports synchronized output and it's
						// currently disabled, so we can enable it on the renderer.
						p.renderer.setSyncdUpdates(true)
					}
				case ansi.ModeUnicodeCore:
					if msg.Value == ansi.ModeReset || msg.Value == ansi.ModeSet || msg.Value == ansi.ModePermanentlySet {
						p.unicodeCoreSupported(msg.Value)
					}
				}

			case MouseMsg:
				switch msg.(type) {
				case MouseClickMsg, MouseReleaseMsg, MouseWheelMsg, MouseMotionMsg:
					// Only send mouse messages to the renderer if they are an
					// actual mouse event. Run the returned Cmd like any
					// other, off the event loop.
					if cmd := p.renderer.onMouse(msg); cmd != nil {
						select {
						case <-p.ctx.Done():
							return model, nil
						case cmds <- cmd:
						}
					}
				}

			case readClipboardMsg:
				p.executeQuery(ansi.RequestSystemClipboard)

			case setClipboardMsg:
				p.execute(ansi.SetSystemClipboard(string(msg)))

			case notificationMsg:
				p.notify(Notification(msg))

			case requestNotificationSupportMsg:
				p.startNotifyQuery(true)

			case notificationQueryReplyMsg:
				p.notifyProto, p.notifyClicks = notifyOSC99, msg.clicks
				p.notifySupportChanged()

			case notifyQueryTimeoutMsg:
				if p.notifyQuery == notifyQueryRunning {
					p.finishNotifyQuery()
				}
				continue

			case TerminalVersionMsg:
				p.imageReply(msg)
				if p.notifyProto == notifyNone {
					if p.notifyProto = notifyProtocolFromVersion(msg.Name); p.notifyProto != notifyNone {
						p.notifySupportChanged()
					}
				}

			case FocusMsg:
				p.focusKnown, p.focused = true, true

			case BlurMsg:
				p.focusKnown, p.focused = true, false

			case readPrimaryClipboardMsg:
				p.executeQuery(ansi.RequestPrimaryClipboard)

			case setPrimaryClipboardMsg:
				p.execute(ansi.SetPrimaryClipboard(string(msg)))

			case backgroundColorMsg:
				p.executeQuery(ansi.RequestBackgroundColor)

			case foregroundColorMsg:
				p.executeQuery(ansi.RequestForegroundColor)

			case cursorColorMsg:
				p.executeQuery(ansi.RequestCursorColor)

			case programStatusSupportMsg:
				p.executeQuery(ansi.RequestProgramStatusSupport)

			case execMsg:
				// NB: this blocks.
				p.exec(msg.cmd, msg.fn)

			case terminalVersion:
				p.executeQuery(ansi.RequestNameVersion)

			case requestCapabilityMsg:
				p.executeQuery(ansi.RequestTermcap(string(msg)))

			case requestImageSupportMsg:
				p.startImageQuery(true)

			case imagePassthroughMsg:
				p.imagePassthrough(msg)
				continue

			case imageQueryTimeoutMsg:
				p.finishImageQuery()
				continue

			case uv.KittyGraphicsEvent, uv.PrimaryDeviceAttributesEvent, uv.CellSizeEvent,
				uv.PixelSizeEvent:
				p.imageReply(msg)

			case BatchMsg:
				go p.execBatchMsg(p.run, msg)
				continue

			case sequenceMsg:
				go p.execSequenceMsg(p.run, msg)
				continue

			case WindowSizeMsg:
				p.width, p.height = msg.Width, msg.Height
				p.renderer.resize(msg.Width, msg.Height)
				p.imageResize(msg)

			case windowSizeMsg:
				if p.ttyOutput == nil {
					// There is no terminal to ask, so answer with the last size.
					go p.Send(WindowSizeMsg{Width: p.width, Height: p.height})
				} else {
					go p.sendWindowSize(p.windowSize())
				}

			case requestCursorPosMsg:
				p.executeQuery(ansi.RequestCursorPositionReport)

			case RawMsg:
				raw := fmt.Sprint(msg.Msg)
				p.noteDA1Requests(raw)
				p.execute(raw)

			case printLineMessage:
				if p.disableRenderer {
					// There is no view to print above, so print like any
					// command line program.
					p.execute(msg.messageBody + "\n")
					break
				}
				p.keepWriteErr(p.renderer.insertAbove(msg.messageBody))

			case clearScreenMsg:
				p.renderer.clearScreen()

			case ColorProfileMsg:
				p.renderer.setColorProfile(msg.Profile)
			}

			var cmd Cmd
			model, cmd = model.Update(msg) // run update

			select {
			case <-p.ctx.Done():
				return model, nil
			case cmds <- cmd: // process command (if any)
			}

			p.render(model) // render view
		}
	}
}

// render renders the given view to the renderer.
func (p *Program) render(model Model) {
	if p.renderer != nil {
		view := model.View()
		if !view.ReportFocus {
			// Reports stopped, so the last one may be stale.
			p.focusKnown = false
		}
		if len(view.Images) > 0 {
			p.startImageQuery(false)
		}
		p.renderer.render(view) // send view to renderer
		p.wakeRenderer()
	}
}

// wakeRenderer tells the renderer there is something to draw. It draws right
// away if the last frame is at least a frame old, and otherwise on the next
// tick, restarting its ticker if it was stopped because nothing was changing.
// It never blocks.
func (p *Program) wakeRenderer() {
	select {
	case p.rendererWake <- struct{}{}:
	default:
	}
}

// awaitedMsg carries the message of a command run by a Sequence or a Batch to
// the event loop, which answers on done whether the message, once the filter
// has seen it, ended the program.
type awaitedMsg struct {
	msg  Msg
	done chan<- bool
}

// isTerminalMsg reports whether msg ends the event loop.
func isTerminalMsg(msg Msg) bool {
	switch msg.(type) {
	case QuitMsg, InterruptMsg:
		return true
	}
	return false
}

// sendAndAwait sends msg to the event loop and reports whether it ended the
// program, or whether the run is over.
func (p *Program) sendAndAwait(run *runState, msg Msg) bool {
	done := make(chan bool, 1)
	p.send(run.ctx, awaitedMsg{msg: msg, done: done})
	select {
	case stopped := <-done:
		return stopped
	case <-run.ctx.Done():
		return true
	}
}

// execSequenceMsg runs the commands of a Sequence one at a time, in order. It
// stops when one of them ends the program, so that later commands don't run
// after Quit, and reports whether it did.
func (p *Program) execSequenceMsg(run *runState, msg sequenceMsg) (stop bool) {
	if !p.disableCatchPanics {
		defer p.recoverCmdPanic(run)
	}

	for _, cmd := range msg {
		if cmd == nil {
			continue
		}
		if run.ctx.Err() != nil || p.execCmdMsg(run, cmd()) {
			return true
		}
	}
	return false
}

// execCmdMsg delivers the message of a command run by a Sequence or a Batch,
// running a nested Batch or Sequence, and reports whether the program ended.
func (p *Program) execCmdMsg(run *runState, msg Msg) bool {
	switch msg := msg.(type) {
	case BatchMsg:
		return p.execBatchMsg(run, msg)
	case sequenceMsg:
		return p.execSequenceMsg(run, msg)
	default:
		return p.sendAndAwait(run, msg)
	}
}

// execBatchMsg runs the commands of a Batch concurrently, waits for them, and
// reports whether one of them ended the program.
func (p *Program) execBatchMsg(run *runState, msg BatchMsg) bool {
	var wg sync.WaitGroup
	var stopped atomic.Bool
	for _, cmd := range msg {
		if cmd == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()

			if !p.disableCatchPanics {
				defer p.recoverCmdPanic(run)
			}

			if p.execCmdMsg(run, cmd()) {
				stopped.Store(true)
			}
		}()
	}

	wg.Wait()
	return stopped.Load()
}

// shouldQuerySynchronizedOutput determines whether the terminal should be
// queried for various capabilities.
//
// This function checks for terminals that are known to support mode 2026,
// while excluding SSH sessions which may be unreliable, unless it's a
// known-good terminal like Windows Terminal.
//
// The function returns true for:
//   - Terminals without TERM_PROGRAM set and not in SSH sessions
//   - Windows Terminal (WT_SESSION is set)
//   - Terminals with TERM_PROGRAM set (except Apple Terminal) and not in SSH sessions
//   - Specific terminal types: ghostty, wezterm, alacritty, kitty, rio
func shouldQuerySynchronizedOutput(environ uv.Environ) bool {
	termType := environ.Getenv("TERM")
	termProg, okTermProg := environ.LookupEnv("TERM_PROGRAM")
	_, okSSHTTY := environ.LookupEnv("SSH_TTY")
	_, okWTSession := environ.LookupEnv("WT_SESSION")

	return (!okTermProg && !okSSHTTY) ||
		okWTSession ||
		(okTermProg && !strings.Contains(termProg, "Apple") && !okSSHTTY) ||
		strings.Contains(termType, "ghostty") ||
		strings.Contains(termType, "wezterm") ||
		strings.Contains(termType, "alacritty") ||
		strings.Contains(termType, "kitty") ||
		strings.Contains(termType, "rio")
}

// Run initializes the program and runs its event loops, blocking until it gets
// terminated by either [Program.Quit], [Program.Kill], or its signal handler.
// Returns the final model.
func (p *Program) Run() (returnModel Model, returnErr error) {
	if p.initialModel == nil {
		return nil, errors.New("bubbletea: InitialModel cannot be nil")
	}

	// Acquire runMu for the duration of initialization. Kill() will also
	// acquire runMu before calling shutdown(), preventing data races between
	// Run() writing to fields like p.handlers, p.renderer, and
	// p.cancelReader and Kill() reading them.
	p.runMu.Lock()
	initialized := false
	defer func() {
		if !initialized {
			p.runMu.Unlock()
		}
	}()

	// The first run keeps NewProgram's channel: Wait may already be using it.
	if p.ranOnce {
		p.finished = make(chan struct{})
	}
	defer close(p.finished)

	if p.tracePath != "" {
		if f, err := os.OpenFile(p.tracePath, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
			defer f.Close() //nolint:errcheck
			p.logger = log.New(f, "bubbletea: ", log.LstdFlags|log.Lshortfile)
		}
	}

	// Initialize context and teardown channel.
	//
	// When a previous run already tore down its per-run state, recreate it so
	// the Program can be run again. The context is only recreated after an
	// actual run: replacing it unconditionally would swallow a
	// [Program.Kill] issued before the program started, which works by
	// cancelling the context created in NewProgram.
	//
	// Reset the shutdown guard on every run: a Kill before the first Run
	// already consumed it, and this run still has to stop its renderer and
	// restore the terminal on the way out.
	p.shutdownOnce = sync.Once{}
	if p.ranOnce {
		p.ctxMu.Lock()
		p.ctx, p.cancel = context.WithCancel(p.externalCtx)
		p.ctxMu.Unlock()
		p.errs = make(chan error, 1)
		p.writeErrMu.Lock()
		p.writeErr = nil
		p.writeErrMu.Unlock()
		p.imgQuery = imageQuery{}
		p.widthQuery = widthQuery{}
		if p.renderer != nil {
			// A check the last run didn't finish may still hold it.
			p.renderer.holdModifyOtherKeys(false)
		}
	}
	p.ranOnce = true

	// A previous run may have ended while its terminal was released, see
	// [Program.takeBackTerminal]. This run takes the terminal anew.
	p.terminalReleased.Store(false)
	p.terminalLent.Store(false)

	p.handlers = channelHandlers{}
	cmds := make(chan Cmd)

	defer p.cancel()
	p.started.Store(true)

	run := &runState{ctx: p.ctx, cancel: p.cancel, errs: p.errs}
	p.run = run
	defer run.end() // after the terminal is restored

	if p.disableInput {
		p.input = nil
	} else if p.input == nil {
		in := os.Stdin
		// WebAssembly uses runtime-managed stdin without a TTY to open.
		if ttySupported && !term.IsTerminal(os.Stdin.Fd()) {
			ttyIn, ttyOut, err := OpenTTY()
			if err != nil {
				return p.initialModel, fmt.Errorf("bubbletea: error opening TTY: %w", err)
			}
			// Nothing else owns these files: close them when Run returns so
			// each Run doesn't leak a /dev/tty fd (on Windows, CONIN$ and
			// CONOUT$ handles). Clear references to ttyIn so a subsequent Run
			// opens a fresh TTY instead of reusing the closed file.
			defer p.closeOpenedTTY(ttyIn, ttyOut)
			in = ttyIn
		}
		p.input = in
	}

	// Handle signals.
	if !p.disableSignalHandler {
		p.handlers.add(p.handleSignals())
	}

	// Recover from panics.
	if !p.disableCatchPanics {
		defer func() {
			if r := recover(); r != nil {
				returnErr = fmt.Errorf("%w: %w", ErrProgramKilled, ErrProgramPanic)
				p.shutdown(true)
				if p.terminalLent.Load() {
					_ = p.takeBackTerminal() // the panic ended an Exec command
				}
				run.reportPanic(r, debug.Stack())
			}
		}()
	}

	// Check if output is a TTY before entering raw mode, hiding the cursor and
	// so on.
	if err := p.initTerminal(); err != nil {
		// The input may already be in raw mode at this point (on Windows it
		// is made raw before the output console-mode setup), so restore the
		// terminal before returning the error.
		_ = p.restoreTerminalState()
		return p.initialModel, err
	}

	// Get the initial window size.
	width, height := p.width, p.height
	if p.ttyOutput != nil {
		// Set the initial size of the terminal.
		w, h, err := term.GetSize(p.ttyOutput.Fd())
		if err != nil {
			_ = p.restoreTerminalState()
			return p.initialModel, fmt.Errorf("bubbletea: error getting terminal size: %w", err)
		}

		width, height = p.fallbackDimensions(w, h)
	} else if !ttySupported {
		// WebAssembly has no terminal to query, so fall back to
		// COLUMNS/LINES or the defaults. Elsewhere non-TTY output keeps 0x0.
		width, height = p.fallbackDimensions(width, height)
	}

	p.width, p.height = width, height
	resizeMsg := WindowSizeMsg{Width: p.width, Height: p.height}

	if p.renderer == nil {
		if p.disableRenderer {
			p.renderer = &nilRenderer{}
		} else {
			// If no renderer is set use the cursed one.
			r := newCursedRenderer(
				p.output,
				p.environ,
				p.width,
				p.height,
			)
			r.setLogger(p.logger)
			r.setNoInput(p.disableInput)
			// XXX: This breaks many things especially when we want the output
			// to be compatible with terminals that are not necessary a TTY.
			// This was originally done to work around a Wish emulated-pty
			// issue where when a PTY session is detected, and we don't
			// allocate a real PTY, the terminal settings (Termios and WinCon)
			// don't change and the we end up working in cooked mode instead of
			// raw mode. See issue #1572.
			mapNl := runtime.GOOS != "windows" && p.ttyInput == nil
			r.setOptimizations(p.useHardTabs, p.useBackspace, mapNl)
			r.onQuery = p.noteQuery
			p.renderer = r
		}
	}

	// Get the color profile and send it to the program.
	if p.profile == nil {
		cp := colorprofile.Detect(p.output, p.environ)
		p.profile = &cp
	}

	// Set the color profile on the renderer and send it to the program.
	p.renderer.setColorProfile(*p.profile)
	go p.send(run.ctx, ColorProfileMsg{*p.profile})

	// Send the initial size to the program.
	go p.send(run.ctx, resizeMsg)
	p.renderer.resize(resizeMsg.Width, resizeMsg.Height)

	// Send the environment variables used by the program.
	go p.send(run.ctx, EnvMsg(slices.Clone(p.environ)))

	// Pick a notification protocol from the environment. The terminal's
	// replies to the support check may upgrade it. See [notifyProtocolFromEnv].
	p.notifyProto = notifyProtocolFromEnv(p.environ)
	p.notifyClicks = p.notifyProto == notifyOSC99
	p.notifyCount = 0
	p.resetNotifyQuery()
	p.focusKnown, p.focused = false, false

	// Init the input reader and initial model.
	model := p.initialModel
	if p.input != nil {
		if err := p.initInputReader(false); err != nil {
			_ = p.restoreTerminalState()
			return model, err
		}
	}

	// Start the renderer.
	p.startRenderer()

	if !p.disableRenderer && shouldQuerySynchronizedOutput(p.environ) {
		// Query for synchronized updates support (mode 2026) and unicode core
		// (mode 2027). If the terminal supports it, the renderer will enable
		// it once we get the response.
		p.executeQuery(ansi.RequestModeSynchronizedOutput +
			ansi.RequestModeUnicodeCore)
		p.probeWidth()
	}

	// Initialize the program.
	initCmd := model.Init()
	if initCmd != nil {
		ch := make(chan struct{})
		p.handlers.add(ch)

		go func() {
			defer close(ch)

			select {
			case cmds <- initCmd:
			case <-p.ctx.Done():
			}
		}()
	}

	// Lay out text the way the renderer measures it, until the terminal says
	// how it does.
	if p.ownsTerminal() {
		defer uv.SetDefaultWidthMethod(uv.DefaultWidthMethod())
		uv.SetDefaultWidthMethod(ansi.WcWidth)
	}

	// Render the initial view.
	p.render(model)

	// Handle resize events.
	p.handlers.add(p.handleResize())

	// Process commands.
	p.handlers.add(p.handleCommands(cmds))

	// Initialization is complete. Release the lock so Kill() can proceed.
	p.runMu.Unlock()
	initialized = true

	// Run event loop, handle updates and draw.
	var err error
	model, err = p.eventLoop(model, cmds)

	if err == nil && len(p.errs) > 0 {
		err = <-p.errs // Drain a leftover error in case eventLoop crashed.
	}

	// An interrupted program still draws its last frame, as one that quits.
	killed := p.externalCtx.Err() != nil || p.ctx.Err() != nil || (err != nil && !errors.Is(err, ErrInterrupted))
	if !killed {
		p.render(model)
	}

	switch {
	case err != nil:
		err = fmt.Errorf("%w: %w", ErrProgramKilled, err)
	case p.externalCtx.Err() != nil:
		// Return the error of the context the user knows about as well.
		err = fmt.Errorf("%w: %w", ErrProgramKilled, p.externalCtx.Err())
	case p.ctx.Err() != nil:
		err = ErrProgramKilled
	}

	// Restore terminal state.
	p.shutdown(killed)

	if err == nil {
		// Report a failure to write to the output, if there was one.
		err = p.firstWriteErr()
	}

	return model, err
}

// Send sends a message to the main update function, effectively allowing
// messages to be injected from outside the program for interoperability
// purposes.
//
// If the program hasn't started yet this will be a blocking operation.
// If the program has already been terminated this will be a no-op, so it's safe
// to send messages after the program has exited.
func (p *Program) Send(msg Msg) {
	p.ctxMu.Lock()
	ctx := p.ctx
	p.ctxMu.Unlock()
	p.send(ctx, msg)
}

// send sends msg unless ctx, the context of the run it belongs to, is done.
func (p *Program) send(ctx context.Context, msg Msg) {
	// A later run may be receiving already, and select picks at random.
	if ctx.Err() != nil {
		return
	}
	select {
	case <-ctx.Done():
	case p.msgs <- msg:
	}
}

// Quit is a convenience function for quitting Bubble Tea programs. Use it
// when you need to shut down a Bubble Tea program from the outside.
//
// If you wish to quit from within a Bubble Tea program use the Quit command.
//
// If the program is not running this will be a no-op, so it's safe to call
// if the program is unstarted or has already exited.
func (p *Program) Quit() {
	if !p.started.Load() {
		return
	}
	p.Send(Quit())
}

// Kill stops the program immediately and restores the former terminal state.
// The final render that you would normally see when quitting will be skipped.
// [program.Run] returns a [ErrProgramKilled] error.
//
// If [Program.Run] is concurrently initializing, Kill will wait for it to
// finish before performing shutdown. This prevents data races that could
// occur when Kill reads fields that Run is still setting up. For the same
// reason, Kill waits for the program to finish handing the terminal to an
// [Exec] command or taking it back, which can take up to about a second when
// the terminal is slow to reply.
func (p *Program) Kill() {
	// Wait for Run() to finish initializing before calling shutdown().
	// This prevents data races between Run() writing to fields like
	// p.handlers, p.renderer, and p.cancelReader and Kill() reading them.
	p.runMu.Lock()
	defer p.runMu.Unlock()
	p.shutdown(true)
}

// Wait waits/blocks until the underlying Program finished shutting down.
func (p *Program) Wait() {
	p.runMu.Lock()
	finished := p.finished
	p.runMu.Unlock()
	<-finished
}

// execute writes the given sequence to the program output.
func (p *Program) execute(seq string) {
	p.mu.Lock()
	_, _ = p.outputBuf.WriteString(seq)
	p.mu.Unlock()
	p.wakeRenderer()
}

// executeQuery writes a terminal query to the program output. Queries expect a
// reply on p.input, so when input is disabled the query is skipped: the
// program cannot read the response, and the terminal's reply would leak into
// the shell once the program exits (#1590).
//
// This covers every query that expects a reply, not just the startup
// capability probe: background, foreground, and cursor color requests, cursor
// position reports, clipboard reads, and terminal version and termcap
// queries.
func (p *Program) executeQuery(seq string) {
	if p.disableInput {
		return
	}
	p.noteQuery()
	p.execute(seq)
}

// noteQuery records that a terminal query is about to be written, so its
// reply can be read before the terminal is handed back. See
// [Program.drainQueryReplies].
func (p *Program) noteQuery() {
	p.lastQuery.Store(time.Now().UnixNano())
}

// hasQueuedOutput reports whether there is output waiting for the next flush.
func (p *Program) hasQueuedOutput() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.outputBuf.Len() > 0
}

// flush flushes the output buffer to the program output.
func (p *Program) flush() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.outputBuf.Len() == 0 {
		return nil
	}
	if p.logger != nil {
		p.logger.Printf("output: %q", p.outputBuf.String())
	}
	_, err := p.output.Write(p.outputBuf.Bytes())
	p.outputBuf.Reset()
	if err != nil {
		return fmt.Errorf("error writing to output: %w", err)
	}
	return nil
}

// keepWriteErr remembers err as the error to return from [Program.Run] if it
// is the first error writing to the output. Later errors are dropped so they
// do not hide the first one.
func (p *Program) keepWriteErr(err error) {
	if err == nil {
		return
	}
	p.writeErrMu.Lock()
	defer p.writeErrMu.Unlock()
	if p.writeErr == nil {
		p.writeErr = err
	}
}

// firstWriteErr returns the first error kept by keepWriteErr.
func (p *Program) firstWriteErr() error {
	p.writeErrMu.Lock()
	defer p.writeErrMu.Unlock()
	return p.writeErr
}

// shutdown performs operations to free up resources and restore the terminal
// to its original state.
func (p *Program) shutdown(kill bool) {
	p.shutdownOnce.Do(func() {
		p.cancel()

		// Wait for all handlers to finish.
		p.handlers.shutdown()

		p.shutdownInput()

		// A lent terminal was restored when it was handed off, and another
		// process, such as an Exec command, may be using it now: leave it
		// alone. Closing the renderer again would write its reset sequences
		// once more, and restoring the terminal would undo the modes the other
		// process set.
		if p.terminalLent.Load() {
			return
		}

		if p.renderer != nil {
			p.stopRenderer(kill, true)
		}

		// Read the replies to queries that are still in flight, so they don't
		// end up in the shell as typed input once the program exits. The
		// program's context is already canceled, so give the drain its own.
		_ = p.drainQueryReplies(context.Background())

		_ = p.restoreTerminalState()
	})
}

// recoverCmdPanic recovers from a panic of a command of run, and ends the run.
// It must be deferred.
func (p *Program) recoverCmdPanic(run *runState) {
	if v := recover(); v != nil {
		run.reportPanic(v, debug.Stack())
		p.shutdownAfterPanic(run)
	}
}

// shutdownAfterPanic restores the terminal and logs the panic right away. Run
// does so as well, but only once Update returns, which it may never do.
func (p *Program) shutdownAfterPanic(run *runState) {
	p.runMu.Lock()
	defer p.runMu.Unlock()

	if p.run != run {
		return // the program is running again
	}
	p.shutdown(true)
	if !p.terminalLent.Load() {
		run.end()
	}
}

// logPanic prints a panic and its stack trace.
func logPanic(r any, trace []byte, restoring bool) {
	// We use "\r\n" to ensure the output is formatted even when restoring the
	// terminal does not work or when raw mode is still active.
	rec := strings.ReplaceAll(fmt.Sprintf("%s", r), "\n", "\r\n")
	fmt.Fprintf(os.Stderr, "Caught panic:\r\n\r\n%s\r\n\r\n", rec)
	if restoring {
		fmt.Fprint(os.Stderr, "Restoring terminal...\r\n\r\n")
	}
	stack := strings.ReplaceAll(fmt.Sprintf("%s\n", trace), "\n", "\r\n")
	fmt.Fprint(os.Stderr, stack)
	if v, err := strconv.ParseBool(os.Getenv("TEA_DEBUG")); err == nil && v {
		f, err := os.CreateTemp(".", fmt.Sprintf("bubbletea-panic-%d-*.log", time.Now().Unix()))
		if err == nil {
			defer f.Close()        //nolint:errcheck
			fmt.Fprintln(f, rec)   //nolint:errcheck
			fmt.Fprintln(f)        //nolint:errcheck
			fmt.Fprintln(f, stack) //nolint:errcheck
		}
	}
}

// ReleaseTerminal restores the original terminal state and cancels the input
// reader. You can return control to the Program with RestoreTerminal.
func (p *Program) ReleaseTerminal() error {
	return p.releaseTerminal(false)
}

func (p *Program) releaseTerminal(reset bool) error {
	p.terminalReleased.Store(true)
	if p.cancelReader != nil {
		p.cancelReader.Cancel()
		p.waitForReadLoop()
	}

	if p.renderer != nil {
		p.stopRenderer(false, false)
		if reset {
			p.renderer.reset()
		}
	}

	// Replies to queries we sent may still be in flight. Read them now, while
	// the terminal is still in raw mode, so they don't end up as input for
	// whoever gets the terminal next, e.g. an exec'd process. The program gets
	// them once its event loop resumes.
	if events := p.drainQueryReplies(p.ctx); len(events) > 0 {
		go func() {
			for _, ev := range events {
				p.Send(ev)
			}
		}()
	}

	return p.restoreTerminalState()
}

// handOffTerminal releases the terminal to another process, such as an Exec
// command, or the shell when the program suspends. It holds runMu, as Kill
// does, so that a concurrent Kill doesn't tear down the input the release is
// still using. Once the program is shutting down there is nothing to hand off,
// and it returns [ErrProgramKilled].
func (p *Program) handOffTerminal(reset bool) error {
	p.runMu.Lock()
	defer p.runMu.Unlock()

	if p.ctx.Err() != nil {
		return ErrProgramKilled
	}
	if err := p.releaseTerminal(reset); err != nil {
		return err
	}
	p.terminalLent.Store(true)
	return nil
}

// takeBackTerminal restores the terminal after [Program.handOffTerminal],
// holding runMu like it. If the program started shutting down meanwhile, it
// leaves the terminal lent. Shutdown restores the terminal once, and
// taking it back after that would leave it in raw mode when the program exits.
// Shutdown in turn leaves a lent terminal alone.
func (p *Program) takeBackTerminal() error {
	p.runMu.Lock()
	defer p.runMu.Unlock()

	if p.ctx.Err() != nil {
		// The other process is gone, but may have been killed before it could
		// clean up. Turn the modes of the view on, so that closing turns them
		// off.
		if p.renderer != nil {
			p.renderer.start()
			p.keepWriteErr(p.renderer.close(false))
		}
		return p.restoreInput()
	}
	return p.RestoreTerminal()
}

// ignoringSignals reports whether the program ignores SIGINT and SIGTERM: when
// it runs [WithoutSignals], or while its terminal is released to another
// process, which gets the signals instead.
func (p *Program) ignoringSignals() bool {
	return atomic.LoadUint32(&p.ignoreSignals) != 0 || p.terminalReleased.Load()
}

// RestoreTerminal reinitializes the Program's input reader, restores the
// terminal to the former state when the program was running, and repaints.
// Use it to reinitialize a Program after running ReleaseTerminal.
func (p *Program) RestoreTerminal() error {
	p.terminalReleased.Store(false)
	p.terminalLent.Store(false)

	if err := p.initTerminal(); err != nil {
		return err
	}
	if p.input != nil {
		if err := p.initInputReader(false); err != nil {
			return err
		}
	}

	p.startRenderer()

	// If the output is a terminal, it may have been resized while another
	// process was at the foreground, in which case we may not have received
	// SIGWINCH. Detect any size change now and propagate the new size as
	// needed.
	go p.sendWindowSize(p.windowSize())

	// Flush queued commands.
	return p.flush()
}

// Println prints above the Program. This output is unmanaged by the program
// and will persist across renders by the Program.
//
// If the altscreen is active no output will be printed.
// If the program has already exited this is a no-op.
func (p *Program) Println(args ...any) {
	p.Send(printLineMessage{
		messageBody: fmt.Sprint(args...),
	})
}

// Printf prints above the Program. It takes a format template followed by
// values similar to fmt.Printf. This output is unmanaged by the program and
// will persist across renders by the Program.
//
// Unlike fmt.Printf (but similar to log.Printf) the message will be print on
// its own line.
//
// If the altscreen is active no output will be printed.
// If the program has already exited this is a no-op.
func (p *Program) Printf(template string, args ...any) {
	p.Send(printLineMessage{
		messageBody: fmt.Sprintf(template, args...),
	})
}

// startRenderer starts the renderer.
func (p *Program) startRenderer() {
	framerate := time.Second / time.Duration(p.fps)
	// Stop ticking after this many frames in a row with nothing to draw. After
	// only one, a view that changes every other frame would stop and restart
	// the ticker for every change.
	const idleFrames = 2

	// Each run of the renderer gets its own ticker, so a goroutine that is
	// still exiting can't stop the ticker of the next one.
	ticker := time.NewTicker(framerate)

	// Start the renderer.
	p.renderer.start()
	p.rendererRunning.Store(true)
	go func() {
		defer ticker.Stop()

		var (
			idle   int  // consecutive frames with nothing to draw
			parked bool // whether the ticker is stopped
			// When the last frame was drawn, or a wake last flushed. The
			// renderer starts as if it had just drawn one, so the first
			// frame waits a tick for the program's first messages, such as
			// its window size.
			drawn = time.Now()
		)
		for {
			var now time.Time
			select {
			case <-p.rendererDone:
				return

			case <-p.rendererWake:
				now = time.Now()
				if now.Sub(drawn) < framerate || !p.renderer.changed() {
					// The last frame is too recent to draw another one, or
					// the view is as drawn: the next tick flushes whatever
					// there is, as it would without the wake. A tick with
					// nothing to draw doesn't count as a frame, or a change
					// would always wait for the next tick.
					//
					// Only start the ticker again if there is something for
					// that tick to flush, or a message that leaves the view
					// as it was would cost an idle wakeup each.
					if parked && (p.renderer.changed() || p.hasQueuedOutput()) {
						parked = false
						ticker.Reset(framerate)
					}
					continue
				}
				// Draw right away rather than on the next tick, and tick on
				// from now.
				drawn, parked = now, false
				ticker.Reset(framerate)

			case now = <-ticker.C:
			}

			drew, ok := p.flushFrame()
			if !ok {
				// The renderer panicked and the program is shutting down.
				// Stop drawing and wait for stopRenderer.
				<-p.rendererDone
				return
			}
			if drew {
				idle, drawn = 0, now
			} else if idle++; idle >= idleFrames {
				// Nothing is changing. Stop waking up every frame until
				// there is something to draw, see [Program.wakeRenderer].
				ticker.Stop()
				parked = true
			}
		}
	}()
}

// flushFrame writes the queued output and the current frame, and reports
// whether a frame was drawn. If the renderer panics, ok is false and the panic
// is recovered so the terminal still gets restored. Run logs it after stopping
// the renderer.
func (p *Program) flushFrame() (drew, ok bool) {
	if !p.disableCatchPanics {
		defer func() {
			if r := recover(); r != nil {
				ok = false
				p.run.reportPanic(r, debug.Stack())
				go p.shutdownAfterPanic(p.run) // it waits for this goroutine
			}
		}()
	}
	p.keepWriteErr(p.flush())
	drew, err := p.renderer.flush(false)
	p.keepWriteErr(err)
	return drew, true
}

// stopRenderer stops the renderer.
// If kill is true, the renderer will be stopped immediately without flushing
// the last frame. done is false when the program may start the renderer again.
func (p *Program) stopRenderer(kill, done bool) {
	// Stop the renderer before acquiring the mutex to avoid a deadlock.
	if p.rendererRunning.CompareAndSwap(true, false) {
		p.rendererDone <- struct{}{}
	}

	if !kill {
		// flush locks the mutex
		_, err := p.renderer.flush(true)
		p.keepWriteErr(err)
	}

	// Queued output, such as a [Raw] sent before [Quit] or [Exec], is meant for
	// the program's screen: write it before the renderer leaves that.
	p.keepWriteErr(p.flush())

	p.keepWriteErr(p.renderer.close(done))
}
