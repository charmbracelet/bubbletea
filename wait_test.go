package tea

import (
	"io"
	"testing"
	"time"
)

type waitQuitModel struct{}

func (waitQuitModel) Init() Cmd                 { return Quit }
func (m waitQuitModel) Update(Msg) (Model, Cmd) { return m, nil }
func (waitQuitModel) View() View                { return NewView("") }

// Wait called before (or concurrently with) Run must return once Run returns.
func TestWaitBeforeRunReturns(t *testing.T) {
	p := NewProgram(waitQuitModel{}, WithInput(nil), WithOutput(io.Discard), WithoutRenderer())
	done := make(chan struct{})
	go func() {
		p.Wait()
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Wait did not return after Run returned")
	}
}

// Wait called after a Run finished and before the next Run starts returns,
// and a Wait called during the second Run returns when it does.
func TestWaitAcrossRuns(t *testing.T) {
	p := NewProgram(waitQuitModel{}, WithInput(nil), WithOutput(io.Discard), WithoutRenderer())
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	p.Wait()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	p.Wait()
}
