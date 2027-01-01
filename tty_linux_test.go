//go:build linux
// +build linux

package tea

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/term"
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

// openPty opens a pseudo-terminal and returns its terminal end. What is
// written to the terminal is read and dropped, so that writes don't block.
func openPty(t *testing.T) *os.File {
	t.Helper()
	ptm, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("cannot open a pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = ptm.Close() })

	// Use the descriptor through SyscallConn rather than Fd, which would put
	// it in blocking mode, and Close could no longer stop the read below.
	rc, err := ptm.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if cerr := rc.Control(func(fd uintptr) {
		if err = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); err == nil {
			n, err = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	}); cerr != nil {
		t.Fatal(cerr)
	}
	if err != nil {
		t.Fatal(err)
	}

	pts, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pts.Close() })
	go func() { _, _ = io.Copy(io.Discard, ptm) }()
	return pts
}

// isCanonical reports whether the terminal f is in canonical (cooked) mode.
func isCanonical(t *testing.T, f *os.File) bool {
	t.Helper()
	termios, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return termios.Lflag&unix.ICANON != 0
}

// A Program killed before Run starts must still leave the terminal as it
// found it: the killed Run enters raw mode and must restore it while shutting
// down, instead of returning with the terminal left raw.
func TestKillBeforeRunRestoresTerminal(t *testing.T) {
	t.Parallel()
	pts := openPty(t)
	if !isCanonical(t, pts) {
		t.Fatal("expected a new terminal to be in canonical mode")
	}

	p := NewProgram(&testModel{}, WithInput(pts), WithOutput(pts), WithoutSignals(),
		WithEnvironment([]string{"TERM=xterm-256color", "SSH_TTY=/dev/pts/0"}))
	p.Kill()
	_, err := p.Run()
	if !errors.Is(err, ErrProgramKilled) {
		t.Fatalf("expected ErrProgramKilled, got %v", err)
	}
	if !isCanonical(t, pts) {
		t.Error("Run after Kill left the terminal in raw mode")
	}
}

// rawModeExecCommand is an ExecCommand that, like an editor, puts the
// terminal in raw mode while it runs and restores it when it ends.
type rawModeExecCommand struct {
	*blockingExecCommand
	tty *os.File
}

func (c rawModeExecCommand) Run() error {
	state, err := term.MakeRaw(c.tty.Fd())
	if err != nil {
		return err //nolint:wrapcheck
	}
	defer term.Restore(c.tty.Fd(), state) //nolint:errcheck
	return c.blockingExecCommand.Run()
}

// TestKillDuringExecOnTerminal is a regression test for #1923 on a real
// terminal. A program killed while an Exec command runs must leave the
// command's terminal modes alone, and must not take the terminal back after
// the command: the terminal ends in the mode it started in.
func TestKillDuringExecOnTerminal(t *testing.T) {
	t.Parallel()
	pts := openPty(t)
	if !isCanonical(t, pts) {
		t.Fatal("expected a new terminal to be in canonical mode")
	}

	c := newBlockingExecCommand()
	m := initCmdModel{cmd: Exec(rawModeExecCommand{c, pts}, nil)}
	p, result := startExecProgram(t, c, m, WithInput(pts), WithOutput(pts))

	waitForExec(t, c)
	p.Kill()
	if isCanonical(t, pts) {
		t.Error("Kill changed the modes of the terminal the command is using")
	}
	c.end()
	runUntilKilled(t, result)

	if !isCanonical(t, pts) {
		t.Error("the program left the terminal in raw mode")
	}
}

// When stdin is not a TTY, Run opens the controlling terminal via OpenTTY and
// closes it on return. A subsequent Run on the same Program must open a fresh
// TTY instead of reusing the closed file.
func TestRunTwiceWithNonTTYStdin(t *testing.T) {
	if os.Getenv("BUBBLETEA_TEST_RERUN_OPENTTY") == "1" {
		p := NewProgram(quitModel{}, WithOutput(io.Discard), WithoutSignals())
		if _, err := p.Run(); err != nil {
			t.Fatalf("first Run failed: %v", err)
		}
		if _, err := p.Run(); err != nil {
			t.Fatalf("second Run failed: %v", err)
		}
		return
	}

	t.Parallel()
	pts := openPty(t)
	if !isCanonical(t, pts) {
		t.Fatal("expected a new terminal to be in canonical mode")
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devNull.Close() })

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRunTwiceWithNonTTYStdin$")
	cmd.Env = append(os.Environ(), "BUBBLETEA_TEST_RERUN_OPENTTY=1")
	cmd.Stdin = devNull
	cmd.ExtraFiles = []*os.File{pts}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    3,
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\n%s", err, out)
	}
	if !isCanonical(t, pts) {
		t.Error("program left the terminal in raw mode")
	}
}
