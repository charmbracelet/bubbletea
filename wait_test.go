package tea

import (
	"io"
	"testing"
	"time"
)

// waitAsync returns a channel closed when p.Wait returns.
func waitAsync(p *Program) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Wait()
	}()
	return done
}

func TestWaitBeforeRun(t *testing.T) {
	t.Parallel()
	p := NewProgram(quitModel{}, WithInput(nil), WithOutput(io.Discard), WithoutRenderer())

	waited := waitAsync(p)
	time.Sleep(50 * time.Millisecond) // let Wait block before Run starts
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	awaitQuitLifecycle(t, waited, "Wait called before Run")
}

func TestWaitDuringSecondRun(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	// Quit only after all startup messages: a leftover Send races the next Run.
	startup := 0
	onUpdate := func(msg Msg) Cmd {
		switch msg.(type) {
		case ColorProfileMsg, WindowSizeMsg, EnvMsg:
			if startup++; startup%3 == 0 {
				started <- struct{}{}
			}
		}
		return nil
	}
	p := NewProgram(
		quitLifecycleModel{onUpdate: onUpdate},
		WithInput(nil), WithOutput(io.Discard), WithoutRenderer(),
	)
	run := func() <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := p.Run(); err != nil {
				t.Errorf("Run failed: %v", err)
			}
		}()
		return done
	}

	first := run()
	awaitQuitLifecycle(t, started, "first Run to start")
	p.Quit()
	awaitQuitLifecycle(t, first, "first Run")
	awaitQuitLifecycle(t, waitAsync(p), "Wait between runs")

	second := run()
	awaitQuitLifecycle(t, started, "second Run to start")
	waited := waitAsync(p)
	select {
	case <-waited:
		t.Error("Wait returned while the second Run was still running")
	case <-time.After(50 * time.Millisecond):
	}
	p.Quit()
	awaitQuitLifecycle(t, second, "second Run")
	awaitQuitLifecycle(t, waited, "Wait during the second Run")
}
