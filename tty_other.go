//go:build js || wasip1 || wasip2

package tea

// initInput on WebAssembly: there is no raw mode and no /dev/tty; the program
// runs with non-TTY input (a pipe, or a JavaScript bridge), which Bubble Tea
// supports natively.
func (p *Program) initInput() (err error) { return nil }

const (
	// ttySupported: there is no TTY to open or query on WebAssembly.
	ttySupported = false
	// suspendSupported: no SIGTSTP or process groups on WebAssembly.
	suspendSupported = false
)

func suspendProcess() {}
