package tea

import (
	"io"
	"os"
	"testing"
	"time"
)

// If initializing the input reader fails, Run returns before the renderer
// goroutine starts. A later Kill must not block waiting for it to stop.
func TestKillAfterInputReaderInitFailure(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Skipf("os.Pipe unavailable: %v", err)
	}
	_ = w.Close()
	_ = r.Close()

	p := NewProgram(initFailModel{}, WithInput(r), WithOutput(io.Discard))
	if _, err := p.Run(); err == nil {
		// Only some platforms (e.g. epoll on Linux) reject a closed file
		// when creating the cancelable reader.
		t.Skip("creating the input reader did not fail on this platform")
	}

	done := make(chan struct{})
	go func() {
		p.Kill()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Kill blocked after Run failed to initialize the input reader")
	}
}

// Same state as above without depending on the platform: the renderer is set
// but its goroutine was never started.
func TestKillWithUnstartedRenderer(t *testing.T) {
	p := NewProgram(initFailModel{}, WithInput(nil), WithOutput(io.Discard))
	p.renderer = &nilRenderer{}

	done := make(chan struct{})
	go func() {
		p.Kill()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Kill blocked on a renderer that was never started")
	}
}

type initFailModel struct{}

func (initFailModel) Init() Cmd                 { return Quit }
func (m initFailModel) Update(Msg) (Model, Cmd) { return m, nil }
func (initFailModel) View() View                { return NewView("") }
