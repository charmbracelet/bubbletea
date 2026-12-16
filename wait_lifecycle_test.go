package tea

import (
	"io"
	"sync/atomic"
	"testing"
	"time"
)

type waitLifecycleModel struct {
	init func() Cmd
}

func (m waitLifecycleModel) Init() Cmd {
	if m.init != nil {
		return m.init()
	}
	return nil
}

func (waitLifecycleModel) Update(msg Msg) (Model, Cmd) { return waitLifecycleModel{}, nil }
func (waitLifecycleModel) View() View                  { return NewView("running") }

func awaitWaitLifecycle(t *testing.T, done <-chan struct{}, operation string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", operation)
	}
}

func TestProgramWaitBeforeRun(t *testing.T) {
	t.Parallel()
	p := NewProgram(waitLifecycleModel{init: func() Cmd { return Quit }},
		WithInput(nil), WithOutput(io.Discard), WithoutRenderer())
	waitDone := make(chan struct{})
	go func() {
		p.Wait()
		close(waitDone)
	}()
	// Give Wait a chance to block on the channel NewProgram created,
	// before Run replaces it.
	time.Sleep(200 * time.Millisecond)
	if _, err := p.Run(); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	awaitWaitLifecycle(t, waitDone, "Wait started before Run")
}

func TestProgramWaitAfterRun(t *testing.T) {
	t.Parallel()
	p := NewProgram(waitLifecycleModel{init: func() Cmd { return Quit }},
		WithInput(nil), WithOutput(io.Discard), WithoutRenderer())
	if _, err := p.Run(); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	waitDone := make(chan struct{})
	go func() {
		p.Wait()
		close(waitDone)
	}()
	awaitWaitLifecycle(t, waitDone, "Wait after Run")
}

func TestProgramWaitDuringRun(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	started := make(chan struct{})
	var once atomic.Bool
	m := waitLifecycleModel{init: func() Cmd {
		if once.CompareAndSwap(false, true) {
			close(started)
			<-release
		}
		return Quit
	}}
	p := NewProgram(m, WithInput(nil), WithOutput(io.Discard), WithoutRenderer())
	runDone := make(chan struct{})
	go func() {
		_, _ = p.Run()
		close(runDone)
	}()
	<-started

	waitDone := make(chan struct{})
	go func() {
		p.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("Wait returned while the program was still running")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	awaitWaitLifecycle(t, waitDone, "Wait after Run finished")
	awaitWaitLifecycle(t, runDone, "Run")
}

func TestProgramWaitAcrossRerun(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	releaseSecond := make(chan struct{})
	m := waitLifecycleModel{init: func() Cmd {
		if runs.Add(1) == 2 {
			<-releaseSecond
		}
		return Quit
	}}
	p := NewProgram(m, WithInput(nil), WithOutput(io.Discard), WithoutRenderer())
	if _, err := p.Run(); err != nil {
		t.Fatalf("first Run failed: %v", err)
	}
	runDone := make(chan struct{})
	go func() {
		_, _ = p.Run()
		close(runDone)
	}()
	// Wait until the second run has started.
	for range 100 {
		if runs.Load() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runs.Load() != 2 {
		t.Fatal("second Run did not start")
	}
	waitDone := make(chan struct{})
	go func() {
		p.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("Wait returned while the second run was still running")
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseSecond)
	awaitWaitLifecycle(t, waitDone, "Wait after second Run finished")
	awaitWaitLifecycle(t, runDone, "second Run")
}
