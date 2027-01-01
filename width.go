package tea

import (
	"os"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// WidthMethodMsg tells how the terminal measures text. It is sent once the
// terminal answered, unless it measures one rune at a time, which is what
// programs start with. Lip Gloss follows by itself in a program that draws on
// the process's own terminal, so this is for programs that keep text they laid
// out earlier, or that serve many terminals.
type WidthMethodMsg struct {
	ansi.Method
}

// widthQuery is the check of how the terminal measures text. It's only used
// from the program's event loop.
type widthQuery struct {
	probe  uv.WidthProbe
	again  bool // the answers on their way are outdated, so ask again after them
	method ansi.Method
}

// probeWidth asks the terminal how it measures text. [Program.widthReply] takes
// in the answers.
func (p *Program) probeWidth() {
	if p.disableInput {
		return // the answers can't be read
	}
	p.widthQuery.probe = uv.WidthProbe{}
	p.widthQuery.again = false
	p.executeQuery(p.widthQuery.probe.Query())
	p.da1Pending.Add(1) // the probe ends with a DA1 request
}

// unicodeCoreSupported turns on grapheme clustering (mode 2027), which the
// terminal reported to have in the given state.
func (p *Program) unicodeCoreSupported(state ansi.ModeSetting) {
	p.renderer.enableUnicodeCore()
	p.setWidthMethod(ansi.GraphemeWidth)
	if state != ansi.ModeReset {
		return
	}
	// The terminal measures differently from now on.
	if p.widthQuery.probe.Done() {
		p.probeWidth()
	} else {
		p.widthQuery.again = true
	}
}

// widthReply takes in an answer to the width probe, and reports whether msg was
// one. The program doesn't get to see those.
func (p *Program) widthReply(msg Msg) bool {
	q := &p.widthQuery
	if !q.probe.Handle(msg) {
		return false
	}
	if !q.probe.Done() {
		return true
	}
	p.imageReply(msg) // it counts the DA1 answers
	if q.again {
		p.probeWidth()
		return true
	}
	if m, known := q.probe.Widths(); known {
		p.setWidthMethod(m)
	}
	if q.method != ansi.WcWidth {
		go p.Send(WidthMethodMsg{q.method})
	}
	return true
}

// setWidthMethod makes the renderer, and Lip Gloss if the terminal is ours,
// measure text like the terminal does.
func (p *Program) setWidthMethod(m ansi.Method) {
	p.widthQuery.method = m
	p.renderer.setWidthMethod(m)
	if p.ownsTerminal() {
		uv.SetDefaultWidthMethod(m)
	}
}

// ownsTerminal reports whether the program draws on the process's own terminal.
// Only then may it change how the whole process measures text: a server runs
// many programs at once, each on a different terminal.
func (p *Program) ownsTerminal() bool {
	return !p.disableRenderer && (p.output == os.Stdout || p.output == os.Stderr)
}
