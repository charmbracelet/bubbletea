//go:build linux
// +build linux

package tea

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type readyMsg struct{}

type readyModel struct{ ready chan struct{} }

func (m readyModel) Init() Cmd { return func() Msg { return readyMsg{} } }

func (m readyModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(readyMsg); ok {
		close(m.ready)
	}
	return m, nil
}

func (m readyModel) View() View { return NewView("") }

func countEpollFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("cannot inspect file descriptors: %v", err)
	}
	var n int
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err == nil && target == "anon_inode:[eventpoll]" {
			n++
		}
	}
	return n
}

// Every ReleaseTerminal/RestoreTerminal cycle (Exec, suspend) replaces the
// input cancel reader. The replaced reader must be closed, or its epoll file
// descriptor leaks.
//
// Not parallel: it counts process-wide file descriptors.
func TestReleaseRestoreTerminalClosesCancelReader(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck
	defer w.Close() //nolint:errcheck

	m := readyModel{ready: make(chan struct{})}
	var out bytes.Buffer
	p := NewProgram(m, WithInput(r), WithOutput(&out))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()
	select {
	case <-m.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("program did not start")
	}

	before := countEpollFDs(t)
	const cycles = 20
	for i := range cycles {
		if err := p.ReleaseTerminal(); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
		if err := p.RestoreTerminal(); err != nil {
			t.Fatalf("restore %d: %v", i, err)
		}
	}
	after := countEpollFDs(t)

	p.Quit()
	<-done

	if after > before {
		t.Fatalf("epoll file descriptors grew by %d over %d release/restore cycles (before=%d, after=%d)",
			after-before, cycles, before, after)
	}
}

// openPty opens a pseudo-terminal and returns its terminal side. What is
// written to it is discarded.
func openPty(t *testing.T) *os.File {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("cannot open a pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	conn, err := master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var ioctlErr error
	if err := conn.Control(func(fd uintptr) {
		if ioctlErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ioctlErr == nil {
			n, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if ioctlErr != nil {
		t.Fatal(ioctlErr)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	go func() { _, _ = io.Copy(io.Discard, master) }()
	return tty
}

// sizeCheckTerminal is a terminal whose next file descriptor lookup, once
// armed, blocks until released.
type sizeCheckTerminal struct {
	*os.File
	armed    atomic.Bool
	entered  chan struct{}
	release  chan struct{}
	finished bool // Written by the lookup, read after Run returns.
}

func (f *sizeCheckTerminal) Fd() uintptr {
	if f.armed.CompareAndSwap(true, false) {
		close(f.entered)
		<-f.release
		f.finished = true
	}
	return f.File.Fd()
}

type sizeRequestModel struct{ out *sizeCheckTerminal }

func (m sizeRequestModel) Init() Cmd { return func() Msg { return readyMsg{} } }

func (m sizeRequestModel) Update(msg Msg) (Model, Cmd) {
	if _, ok := msg.(readyMsg); ok {
		m.out.armed.Store(true)
		return m, RequestWindowSize
	}
	return m, nil
}

func (m sizeRequestModel) View() View { return NewView("") }

// RequestWindowSize reads the output terminal's size in a goroutine. Run must
// not return before that goroutine is done: the caller may close the terminal
// as soon as Run returns.
func TestRunWaitsForWindowSizeRequest(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck
	defer w.Close() //nolint:errcheck

	out := &sizeCheckTerminal{
		File:    openPty(t),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	p := NewProgram(sizeRequestModel{out: out}, WithInput(r), WithOutput(out))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()
	select {
	case <-out.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("window size was not requested")
	}

	// Let the size lookup finish only once the program is shutting down.
	p.Quit()
	<-p.ctx.Done()
	close(out.release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("program did not exit")
	}
	if !out.finished {
		t.Fatal("Run returned before the window size lookup finished")
	}
}
