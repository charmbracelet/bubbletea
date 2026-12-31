package tea

import (
	"io"
	"os"
	"testing"
)

// killAsync returns a channel closed when p.Kill returns.
func killAsync(p *Program) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Kill()
	}()
	return done
}

func TestKillAfterInputReaderInitFailure(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Skipf("os.Pipe unavailable: %v", err)
	}
	_ = w.Close()
	_ = r.Close()

	p := NewProgram(quitModel{}, WithInput(r), WithOutput(io.Discard))
	if _, err := p.Run(); err == nil {
		// Only some platforms, such as Linux with epoll, reject a closed file.
		t.Skip("creating the input reader did not fail on this platform")
	}
	awaitQuitLifecycle(t, killAsync(p), "Kill after a failed Run")
}

// The state a failed Run leaves behind, reproduced on every platform.
func TestKillWithUnstartedRenderer(t *testing.T) {
	t.Parallel()
	p := NewProgram(quitModel{}, WithInput(nil), WithOutput(io.Discard))
	p.renderer = &nilRenderer{}
	awaitQuitLifecycle(t, killAsync(p), "Kill with an unstarted renderer")
}
