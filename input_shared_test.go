package tea

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/muesli/cancelreader"
)

func TestSharedInputKeepsCanceledRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		in := &sharedInput{r: pr}

		first := in.newReader()
		canceled := make(chan error, 1)
		go func() {
			_, err := first.Read(make([]byte, 8))
			canceled <- err
		}()
		synctest.Wait()

		first.Cancel()
		if err := <-canceled; !errors.Is(err, cancelreader.ErrCanceled) {
			t.Fatalf("canceled read: got error %v, want %v", err, cancelreader.ErrCanceled)
		}

		// The read of the pipe is still running and takes this input.
		if _, err := io.WriteString(pw, "abc"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n, err := first.Read(make([]byte, 8)); n != 0 || !errors.Is(err, cancelreader.ErrCanceled) {
			t.Errorf("read after cancel: got %d, %v", n, err)
		}

		second := in.newReader()
		buf := make([]byte, 2)
		for _, want := range []string{"ab", "c"} {
			n, err := second.Read(buf)
			if err != nil || string(buf[:n]) != want {
				t.Errorf("got %q, %v, want %q", buf[:n], err, want)
			}
		}

		_ = pw.Close()
		if _, err := second.Read(buf); !errors.Is(err, io.EOF) {
			t.Errorf("at the end of the input: got error %v, want %v", err, io.EOF)
		}
	})
}

func TestSharedInputReportsErrorAfterData(t *testing.T) {
	// The last read returns both data and io.EOF.
	r := (&sharedInput{r: iotest.DataErrReader(bytes.NewBufferString("abc"))}).newReader()
	got, err := io.ReadAll(iotest.OneByteReader(r))
	if err != nil || string(got) != "abc" {
		t.Errorf("got %q, %v, want %q", got, err, "abc")
	}
}

type failingWriter struct{ accept int }

func (w failingWriter) Write(b []byte) (int, error) {
	return min(w.accept, len(b)), io.ErrClosedPipe
}

func TestSharedInputKeepsUnwrittenInput(t *testing.T) {
	in := &sharedInput{r: bytes.NewBufferString("abcdef")}
	if err := in.newReader().copyTo(failingWriter{accept: 2}); err != nil {
		t.Fatal(err)
	}

	got, err := io.ReadAll(in.newReader())
	if err != nil || string(got) != "cdef" {
		t.Errorf("got %q, %v, want %q", got, err, "cdef")
	}
}

func TestSharedInputKeepsUnreadDuringRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		in := &sharedInput{r: pr}

		r := in.newReader()
		go r.Read(make([]byte, 8)) //nolint:errcheck
		synctest.Wait()
		r.Cancel()

		in.unread([]byte("ab"))
		_, _ = io.WriteString(pw, "cd")
		_ = pw.Close()
		synctest.Wait()

		got, err := io.ReadAll(in.newReader())
		if err != nil || string(got) != "abcd" {
			t.Errorf("got %q, %v, want %q", got, err, "abcd")
		}
	})
}

// Input that arrives while the terminal is released is for the program once it
// has the terminal back.
func TestReleaseTerminalKeepsInput(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close() //nolint:errcheck
	m := newInputModel(nil)
	p := NewProgram(m, WithInput(pr), WithOutput(io.Discard), WithoutSignalHandler())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()

	_, _ = io.WriteString(pw, "a")
	m.expectKey(t, "a")

	if err := p.ReleaseTerminal(); err != nil {
		t.Fatal(err)
	}
	// The program may not be reading, in which case the pipe takes this only
	// once the terminal is restored.
	go io.WriteString(pw, "b") //nolint:errcheck
	if err := p.RestoreTerminal(); err != nil {
		t.Fatal(err)
	}
	m.expectKey(t, "b")

	p.Quit()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Input typed after the quit key is never read. Quitting must not wait for it.
func TestQuitWithPendingInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newInputModel(Quit)
		p := NewProgram(m, WithInput(bytes.NewBufferString("eabcdef")), WithOutput(io.Discard), WithoutSignalHandler())
		start := time.Now()
		if _, err := p.Run(); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d >= inputReadLoopTimeout {
			t.Errorf("quitting took %v", d)
		}

		// Let the read loop deliver the rest, so that it ends.
		for {
			select {
			case <-p.msgs:
			case <-p.readLoopDone:
				return
			}
		}
	})
}

// inputModel reports the keys it gets, and runs exec on "e".
type inputModel struct {
	exec Cmd
	keys chan string
}

func newInputModel(exec Cmd) *inputModel {
	return &inputModel{exec: exec, keys: make(chan string, 16)}
}

func (m *inputModel) Init() Cmd  { return nil }
func (m *inputModel) View() View { return NewView("") }

func (m *inputModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case KeyPressMsg:
		m.keys <- msg.String()
		if msg.String() == "e" {
			return m, m.exec
		}
	case execFinishedMsg:
		m.keys <- "finished"
	}
	return m, nil
}

func (m *inputModel) expectKey(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-m.keys:
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %q", want)
	}
}
