package tea

import (
	uv "github.com/charmbracelet/ultraviolet"
)

// listenForResize sends messages (or errors) when the terminal resizes. Plan 9
// has no signal for this, so [uv.SizeNotifier] polls the size.
func (p *Program) listenForResize(done chan struct{}) {
	defer close(done)

	if p.ttyOutput == nil {
		return
	}
	n := uv.NewSizeNotifier(p.ttyOutput)
	if err := n.Start(); err != nil {
		return
	}
	defer n.Stop() //nolint:errcheck

	for {
		select {
		case <-p.ctx.Done():
			return
		case <-n.C:
		}

		p.checkResize()
	}
}
