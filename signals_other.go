//go:build js || wasip1 || wasip2

package tea

// listenForResize on WebAssembly: no SIGWINCH; report immediately done.
func (p *Program) listenForResize(done chan struct{}) { close(done) }
