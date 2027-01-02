package tea

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
)

// kittyQueryID is the image ID of the Kitty graphics query. The reply
// carries it, so it tells our reply apart from others.
const kittyQueryID = 7577

// kittyFeatureQueryID is the image ID of the Kitty feature query. It differs
// from [kittyQueryID] as terminals without feature queries may answer it like
// any other query, or not at all.
const kittyFeatureQueryID = 7578

// imageQueryTimeout is how long to wait for the terminal to answer the image
// support queries. Terminals answer the primary device attributes query last,
// so this is only reached when that answer doesn't come.
const imageQueryTimeout = time.Second

// tmuxTimeout is how long to wait for tmux to tell whether passthrough is on.
const tmuxTimeout = 500 * time.Millisecond

type imageQueryState int

const (
	imageQueryIdle imageQueryState = iota
	imageQueryRunning
	imageQueryDone
)

// imageQuery is the check of how the terminal draws images. It's only used
// from the program's event loop.
type imageQuery struct {
	state    imageQueryState
	protocol ImageProtocol // the result, once done
	timer    *time.Timer

	kitty         bool   // the terminal answered the Kitty graphics query
	kittyFeatures bool   // the terminal said it draws Kitty images the way we send them
	sixel         bool   // the terminal, or tmux, supports Sixel
	name          string // the terminal's name, from XTVERSION
	da1           int    // the primary device attributes answers so far
	da1Want       int    // the primary device attributes answers expected

	// answered is set once the terminal answered one of the check's queries
	// that it answers before the DA1 request: the Kitty query, the cell size,
	// or the window size. da1Ahead counts the DA1 requests sent before the
	// check that weren't answered yet. See [Program.imageReply].
	answered bool
	da1Ahead int64

	probing bool // tmux is being asked whether it allows passthrough

	sent ImageSupportMsg // the last result sent to the model

	cellW, cellH int // the cell size in pixels, from CSI 16 t
	pxW, pxH     int // the window size in pixels, from CSI 14 t
	cols, rows   int // the window size in cells
}

// imageQueryTimeoutMsg ends the image support check when the terminal
// doesn't answer.
type imageQueryTimeoutMsg struct{}

// imagePassthroughMsg tells the image check whether tmux allows passthrough.
type imagePassthroughMsg struct{ allowed bool }

// startImageQuery checks how the terminal draws images, once. When answer is
// set and the check is already done, the result is sent again.
//
// The check asks the terminal for Kitty graphics support, its name, its cell
// size, and its primary device attributes, which tell about Sixel support
// and come last, so their answer ends the check. Inside tmux, the Kitty,
// name, and a second device attributes query go through passthrough to the
// terminal tmux runs in, while tmux answers the others itself: it draws
// Sixel images itself. They're only sent when tmux allows passthrough, which
// it doesn't by default. tmux sends the answers through passthrough as key
// presses while modifyOtherKeys is on, with extended-keys set, so it's off
// until the check ends.
func (p *Program) startImageQuery(answer bool) {
	q := &p.imgQuery
	switch q.state {
	case imageQueryIdle:
	case imageQueryRunning:
		return
	case imageQueryDone:
		if answer {
			ctx, msg := p.ctx, q.support()
			go p.send(ctx, msg)
		}
		return
	}
	q.state = imageQueryRunning
	if p.disableInput || p.disableRenderer {
		p.finishImageQuery()
		return
	}
	if p.imageProtocol == ImageProtocolAuto && multiplexer(p.environ) == muxTmux {
		// Asking tmux starts a process, which the event loop doesn't wait
		// for.
		q.probing = true
		ctx := p.ctx
		go func() { p.send(ctx, imagePassthroughMsg{allowed: p.passthrough()}) }()
		return
	}
	p.sendImageQueries(false)
}

// imagePassthrough takes in whether tmux allows passthrough, and goes on with
// the image check.
func (p *Program) imagePassthrough(msg imagePassthroughMsg) {
	q := &p.imgQuery
	if !q.probing || q.state != imageQueryRunning {
		return
	}
	q.probing = false
	p.sendImageQueries(msg.allowed)
}

// sendImageQueries sends the image check's queries, through tmux's
// passthrough as well when it's allowed.
func (p *Program) sendImageQueries(passthrough bool) {
	q := &p.imgQuery
	var seq strings.Builder
	q.da1Want = 1
	mux := multiplexer(p.environ)
	if p.imageProtocol == ImageProtocolAuto && mux != muxScreen && (mux != muxTmux || passthrough) {
		wrap := func(s string) string { return s }
		if mux == muxTmux {
			wrap = ansi.TmuxPassthrough
			seq.WriteString(ansi.ResetModifyOtherKeys)
			if p.renderer != nil {
				p.renderer.holdModifyOtherKeys(true)
			}
		}
		o := kitty.Options{Action: kitty.Query, ID: kittyQueryID, Format: kitty.RGB, ImageWidth: 1, ImageHeight: 1}
		seq.WriteString(wrap(ansi.KittyGraphics([]byte("AAAA"), o.Options()...)))
		// Ask about PNG images placed with Unicode placeholders, see
		// [kittyUpload]. The answer repeats the keys the terminal supports.
		seq.WriteString(wrap(ansi.KittyGraphics(nil, "a=q", fmt.Sprintf("i=%d", kittyFeatureQueryID), "e=T", "f=100", "U=1")))
		seq.WriteString(wrap(ansi.RequestNameVersion))
		if mux == muxTmux {
			seq.WriteString(wrap(ansi.RequestPrimaryDeviceAttributes))
			q.da1Want++
		}
	}
	seq.WriteString(ansi.WindowOp(16)) // cell size
	seq.WriteString(ansi.WindowOp(14)) // window size in pixels
	seq.WriteString(ansi.RequestPrimaryDeviceAttributes)
	q.da1Ahead = max(p.da1Pending.Load(), 0) + max(p.da1Owed.Load(), 0)
	p.executeQuery(seq.String())
	ctx := p.ctx
	q.timer = time.AfterFunc(imageQueryTimeout, func() {
		p.send(ctx, imageQueryTimeoutMsg{})
	})
}

// passthrough reports whether tmux passes the program's sequences through to
// the terminal it runs in, which it does when it can't tell. The tmux of
// another machine, such as an SSH client's with [WithEnvironment], can't be
// asked.
func (p *Program) passthrough() bool {
	check := p.tmuxPassthrough
	if check == nil {
		if p.environ.Getenv("TMUX") != os.Getenv("TMUX") {
			return true
		}
		check = tmuxPassthrough
	}
	allowed, known := check(p.environ)
	return allowed || !known
}

// tmuxPassthrough asks tmux whether the program's pane allows passthrough,
// and reports whether tmux said: tmux before 3.3 has no such option, and
// always passes sequences through.
func tmuxPassthrough(env uv.Environ) (allowed, known bool) {
	socket, _, _ := strings.Cut(env.Getenv("TMUX"), ",")
	args := []string{"-S", socket, "show", "-Apv"}
	if pane := env.Getenv("TMUX_PANE"); pane != "" {
		args = append(args, "-t", pane)
	}
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", append(args, "allow-passthrough")...).Output() //nolint:gosec // option values, no shell
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(out)) != "off", true
}

// imageReply takes in a terminal answer to the image support queries.
//
// Terminals answer in order, so the answers to DA1 requests sent before the
// check, by the program or [Program.drainQueryReplies], come before the
// check's own and don't end it. Once the terminal answered one of the
// check's other queries, the next DA1 answer is the check's. A terminal that
// answers none of them, such as one that doesn't report its cell size, ends
// the check with its first DA1 answer once those sent before the check were
// answered.
//
// Kitty and name answers that come after the check ended, e.g. over a slow
// connection, still change how images are drawn when the check timed out
// before receiving all expected DA1 replies (q.da1 < q.da1Want). Once all
// expected DA1 replies have arrived, late answers are ignored so replies
// forwarded through an intermediate layer such as Windows ConPTY cannot
// override the completed check. Inside tmux with extended-keys they don't come
// as answers, but as key presses: the check turned modifyOtherKeys back on when
// it ended. Late DA1 answers don't change how images are drawn: inside tmux,
// they can't be told from tmux's answers to the program's own. They're counted
// in [Program.da1Owed] instead.
func (p *Program) imageReply(msg Msg) {
	q := &p.imgQuery
	running := q.state == imageQueryRunning
	switch msg := msg.(type) {
	case uv.KittyGraphicsEvent:
		o := msg.Options
		if (o.ID == kittyQueryID || o.ID == kittyFeatureQueryID) && (q.state != imageQueryDone || q.da1 < q.da1Want) {
			q.answered = q.answered || running
			ok := string(msg.Payload) == "OK"
			if o.ID == kittyQueryID {
				q.kitty = q.kitty || ok
			} else {
				q.kittyFeatures = q.kittyFeatures || ok && o.VirtualPlacement && o.Format == kitty.PNG
			}
			p.pickImageProtocol()
		}
	case TerminalVersionMsg:
		if !strings.HasPrefix(strings.ToLower(msg.Name), "tmux") && (q.state != imageQueryDone || q.da1 < q.da1Want) {
			q.name = msg.Name
			p.pickImageProtocol()
		}
	case uv.PrimaryDeviceAttributesEvent:
		switch {
		case !running || q.probing:
			// While tmux is checking passthrough, no image query has been sent.
			p.da1Answered()
			return
		case !q.answered && q.da1Ahead > 0:
			// The answer to a request sent before the check.
			q.da1Ahead--
			p.da1Answered()
			return
		}
		q.da1++
		switch q.da1 {
		case 1:
			q.sixel = slices.Contains(msg, 4)
		case 2:
			// Inside tmux, tmux and the terminal it runs in both answer.
			// tmux reports Sixel whenever it's built with it, but only
			// draws it in a terminal that does, and a placeholder text
			// otherwise.
			q.sixel = q.sixel && slices.Contains(msg, 4)
		}
		if q.da1 >= q.da1Want {
			p.finishImageQuery()
		}
	case uv.CellSizeEvent:
		q.answered = q.answered || running
		q.cellW, q.cellH = msg.Width, msg.Height
		p.updateImageCaps()
	case uv.PixelSizeEvent:
		q.answered = q.answered || running
		q.pxW, q.pxH = msg.Width, msg.Height
		p.updateImageCaps()
	}
}

// noteDA1Requests counts the DA1 requests the program writes with [Raw], so
// the image check can tell their answers from its own.
func (p *Program) noteDA1Requests(raw string) {
	n := strings.Count(raw, ansi.RequestPrimaryDeviceAttributes) + strings.Count(raw, "\x1b[0c")
	p.da1Pending.Add(int64(n))
}

// da1Answered records that a DA1 request counted in [Program.da1Pending] or
// [Program.da1Owed] was answered. The program's requests come first: their
// answers always come, while the image check's late ones may not, so a lost
// one can't leave the program waiting for an answer it already got.
func (p *Program) da1Answered() {
	if !decrement(&p.da1Pending) {
		decrement(&p.da1Owed)
	}
}

// decrement takes one from n unless it's 0, and reports whether it did.
func decrement(n *atomic.Int64) bool {
	for {
		v := n.Load()
		if v <= 0 {
			return false
		}
		if n.CompareAndSwap(v, v-1) {
			return true
		}
	}
}

// imageResize takes in a new window size. The cell size may have changed
// with it, e.g. when the font size did, so it's asked for again.
func (p *Program) imageResize(msg WindowSizeMsg) {
	q := &p.imgQuery
	q.cols, q.rows = msg.Width, msg.Height
	if q.state == imageQueryDone && !p.disableInput {
		p.executeQuery(ansi.WindowOp(16) + ansi.WindowOp(14))
	}
}

// stopImageQueryTimer stops any pending image support timeout timer.
func (p *Program) stopImageQueryTimer() {
	if p.imgQuery.timer != nil {
		p.imgQuery.timer.Stop()
		p.imgQuery.timer = nil
	}
}

// resetImageQuery stops any pending image support timeout timer and resets the
// check without sending anything.
func (p *Program) resetImageQuery() {
	p.stopImageQueryTimer()
	p.imgQuery = imageQuery{}
}

// finishImageQuery picks how images are drawn and tells the renderer and the
// model.
func (p *Program) finishImageQuery() {
	q := &p.imgQuery
	if q.state == imageQueryDone {
		return
	}
	q.state = imageQueryDone
	p.stopImageQueryTimer()
	if p.renderer != nil {
		p.renderer.holdModifyOtherKeys(false)
	}
	if owed := q.da1Want - q.da1; owed > 0 {
		// The answers may still come, so they're read before the terminal
		// is handed on, see [Program.drainQueryReplies].
		p.da1Owed.Add(int64(owed))
		p.noteQuery()
	}
	if multiplexer(p.environ) == muxTmux && q.da1 < 2 {
		// The terminal tmux runs in didn't tell whether it draws the Sixel
		// tmux reports: passthrough is off, or it didn't answer in time.
		q.sixel = false
	}
	p.pickImageProtocol()
}

// pickImageProtocol picks how images are drawn once the check is done, from
// what the terminal told so far.
func (p *Program) pickImageProtocol() {
	q := &p.imgQuery
	if q.state != imageQueryDone {
		return
	}
	q.protocol = p.imageProtocol
	if q.protocol == ImageProtocolAuto {
		profile := colorprofile.TrueColor
		if p.profile != nil {
			profile = *p.profile
		}
		q.protocol = chooseImageProtocol(p.environ, profile, q)
	}
	p.updateImageCaps()
}

// updateImageCaps tells the renderer how to draw images, and the model when
// that changed, once the check is done.
func (p *Program) updateImageCaps() {
	q := &p.imgQuery
	if q.state != imageQueryDone {
		return
	}
	msg := q.support()
	if p.renderer != nil {
		p.renderer.setImageCaps(imageCaps{
			protocol: msg.Protocol,
			cellW:    msg.CellWidth,
			cellH:    msg.CellHeight,
			tmux:     multiplexer(p.environ) == muxTmux,
		})
		p.wakeRenderer()
	}
	if msg != q.sent {
		q.sent = msg
		ctx := p.ctx
		go p.send(ctx, msg)
	}
}

// support returns the result of the check.
func (q *imageQuery) support() ImageSupportMsg {
	msg := ImageSupportMsg{Protocol: q.protocol, CellWidth: defaultCellWidth, CellHeight: defaultCellHeight}
	switch {
	case q.cellW > 0 && q.cellH > 0:
		msg.CellWidth, msg.CellHeight = q.cellW, q.cellH
	case q.cols > 0 && q.rows > 0 && q.pxW >= q.cols && q.pxH >= q.rows:
		msg.CellWidth, msg.CellHeight = q.pxW/q.cols, q.pxH/q.rows
	}
	return msg
}

// chooseImageProtocol picks the best way to draw images from what the
// terminal told about itself. In order of preference:
//
//   - Kitty graphics, when the terminal says it supports the Unicode
//     placeholders images are placed with. Kitty, Ghostty and Rex are also
//     known by name, for versions that support them but can't say so. Images
//     are placed with colored text, so it needs at least 256 colors.
//   - iTerm2 inline images, in iTerm2, WezTerm, and mintty, outside tmux:
//     it can't place them.
//   - Sixel, when the terminal reports it. Inside tmux, that's when both
//     tmux and the terminal it runs in report it in time: without
//     passthrough, the terminal can't, and it's half blocks.
//   - Half blocks, which work everywhere.
//
// Inside GNU screen, which can't pass graphics through, it's always half
// blocks.
func chooseImageProtocol(env uv.Environ, profile colorprofile.Profile, q *imageQuery) ImageProtocol {
	mux := multiplexer(env)
	if mux == muxScreen {
		return ImageProtocolHalfBlocks
	}
	term := strings.ToLower(strings.Join([]string{
		q.name, env.Getenv("TERM"), env.Getenv("TERM_PROGRAM"), env.Getenv("LC_TERMINAL"),
	}, " "))
	is := func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.Contains(term, n) })
	}
	placeholders := q.kittyFeatures || q.kitty && (is("kitty", "ghostty") || isRex(env, q.name))
	switch {
	case placeholders && profile >= colorprofile.ANSI256:
		return ImageProtocolKitty
	case mux == "" && is("iterm", "wezterm", "mintty"):
		return ImageProtocolITerm2
	case q.sixel:
		return ImageProtocolSixel
	default:
		return ImageProtocolHalfBlocks
	}
}

// isRex reports whether the terminal is Rex, by its XTVERSION name or
// TERM_PROGRAM. The name is matched whole, as "rex" is short enough to occur
// inside other terminal names.
func isRex(env uv.Environ, name string) bool {
	n := strings.ToLower(name)
	return n == "rex" || strings.HasPrefix(n, "rex ") || strings.EqualFold(env.Getenv("TERM_PROGRAM"), "rex")
}

// Terminal multiplexers, see [multiplexer].
const (
	muxTmux   = "tmux"
	muxScreen = "screen"
)

// multiplexer returns [muxTmux] or [muxScreen] when the program runs inside
// one.
func multiplexer(env uv.Environ) string {
	switch {
	case env.Getenv("TMUX") != "":
		return muxTmux
	case env.Getenv("STY") != "":
		return muxScreen
	default:
		return ""
	}
}
