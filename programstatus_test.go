package tea

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestCursedRenderer_programStatus(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 80, 24)
	r.start()

	step := func(name string, ps *ProgramStatus) string {
		t.Helper()
		out.Reset()
		v := NewView("hello")
		v.ProgramStatus = ps
		r.render(v)
		if _, err := r.flush(false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out.String()
	}

	working := &ProgramStatus{State: ProgramStateWorking, App: "tea", Message: "Building"}
	if got := step("first", working); !strings.Contains(got, ansi.SetProgramStatus(*working)) {
		t.Fatalf("first frame: missing report in %q", got)
	}

	same := *working
	if got := step("unchanged", &same); strings.Contains(got, "7501") {
		t.Fatalf("unchanged status was written again: %q", got)
	}

	changed := same
	changed.Message = "Linking"
	if got := step("changed", &changed); !strings.Contains(got, ansi.SetProgramStatus(changed)) {
		t.Fatalf("changed status not written: %q", got)
	}

	child := &ProgramStatus{State: ProgramStateBlocked, ID: "job", Kind: ProgramStatusKindQuestion}
	got := step("id change", child)
	if strings.Contains(got, ansi.ClearProgramStatusID("job")) {
		t.Fatalf("new record should not be cleared: %q", got)
	}
	assertInOrder(t, got, ansi.ClearProgramStatus, ansi.SetProgramStatus(*child))

	if got := step("removed", nil); !strings.Contains(got, ansi.ClearProgramStatusID("job")) {
		t.Fatalf("removed status not cleared: %q", got)
	}

	if got := step("invalid", &ProgramStatus{State: ProgramStateIdle, ID: "bad id"}); strings.Contains(got, "7501") {
		t.Fatalf("invalid status was written: %q", got)
	}

	done := &ProgramStatus{State: ProgramStateDone, App: "tea"}
	step("done", done)
	out.Reset()
	if err := r.close(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "7501") {
		t.Fatalf("close should leave the status in place, got %q", got)
	}

	// Resuming re-sends the last status.
	out.Reset()
	r.start()
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, ansi.SetProgramStatus(*done)) {
		t.Fatalf("restart did not restore the status: %q", got)
	}
}

func TestProgramReportsMutatedStatus(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	status := ProgramStatus{State: ProgramStateWorking, App: "tea"}
	working := ansi.SetProgramStatus(status)
	done := ansi.SetProgramStatus(ProgramStatus{State: ProgramStateDone, App: "tea"})
	out := &programStatusOutput{report: []byte(working), seen: make(chan struct{})}
	m := &mutableProgramStatusModel{ctx: ctx, workingReported: out.seen, status: status}
	p := NewProgram(m, WithContext(ctx), WithInput(nil), WithOutput(out),
		WithEnvironment([]string{"TERM=xterm-256color"}), WithWindowSize(80, 24), WithoutSignalHandler())
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}

	assertInOrder(t, out.String(), working, done)
}

type mutableProgramStatusModel struct {
	ctx             context.Context
	workingReported <-chan struct{}
	status          ProgramStatus
}

type finishProgramStatusMsg struct{}

func (m *mutableProgramStatusModel) Init() Cmd {
	return func() Msg {
		select {
		case <-m.workingReported:
			return finishProgramStatusMsg{}
		case <-m.ctx.Done():
			return nil
		}
	}
}

func (m *mutableProgramStatusModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(finishProgramStatusMsg); ok {
		m.status.State = ProgramStateDone
		return m, Quit
	}
	return m, nil
}

func (m *mutableProgramStatusModel) View() View {
	v := NewView("hello")
	v.ProgramStatus = &m.status
	return v
}

type programStatusOutput struct {
	bytes.Buffer
	report []byte
	seen   chan struct{}
}

func (out *programStatusOutput) Write(p []byte) (int, error) {
	n, err := out.Buffer.Write(p)
	if out.report != nil && bytes.Contains(out.Bytes(), out.report) {
		close(out.seen)
		out.report = nil
	}
	return n, err
}

func TestTranslateProgramStatusSupport(t *testing.T) {
	var p Program
	if got := p.translateInputEvent(uv.ProgramStatusSupportEvent{}); got != (ProgramStatusSupportMsg{}) {
		t.Fatalf("got %T, want ProgramStatusSupportMsg", got)
	}
}
