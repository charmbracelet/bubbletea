package tea

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// execMsg is used internally to run an ExecCommand sent with Exec.
type execMsg struct {
	cmd ExecCommand
	fn  ExecCallback
}

// Exec is used to perform arbitrary I/O in a blocking fashion, effectively
// pausing the Program while execution is running and resuming it when
// execution has completed.
//
// Most of the time you'll want to use ExecProcess, which runs an exec.Cmd.
//
// For non-interactive i/o you should use a Cmd (that is, a tea.Cmd).
//
// If c is nil, the terminal is left untouched and fn receives an error.
func Exec(c ExecCommand, fn ExecCallback) Cmd {
	return func() Msg {
		return execMsg{cmd: c, fn: fn}
	}
}

// ExecProcess runs the given *exec.Cmd in a blocking fashion, effectively
// pausing the Program while the command is running. After the *exec.Cmd exists
// the Program resumes. It's useful for spawning other interactive applications
// such as editors and shells from within a Program.
//
// To produce the command, pass an *exec.Cmd and a function which returns
// a message containing the error which may have occurred when running the
// ExecCommand.
//
//	type VimFinishedMsg struct { err error }
//
//	c := exec.Command("vim", "file.txt")
//
//	cmd := ExecProcess(c, func(err error) Msg {
//	    return VimFinishedMsg{err: err}
//	})
//
// Or, if you don't care about errors, you could simply:
//
//	cmd := ExecProcess(exec.Command("vim", "file.txt"), nil)
//
// For non-interactive i/o you should use a Cmd (that is, a tea.Cmd).
//
// If c is nil, the terminal is left untouched and fn receives an error.
func ExecProcess(c *exec.Cmd, fn ExecCallback) Cmd {
	return Exec(wrapExecCommand(c), fn)
}

// ExecCallback is used when executing an *exec.Command to return a message
// with an error, which may or may not be nil.
type ExecCallback func(error) Msg

// ExecCommand can be implemented to execute things in a blocking fashion in
// the current terminal.
type ExecCommand interface {
	Run() error
	SetStdin(io.Reader)
	SetStdout(io.Writer)
	SetStderr(io.Writer)
}

// wrapExecCommand wraps an exec.Cmd so that it satisfies the ExecCommand
// interface so it can be used with Exec.
func wrapExecCommand(c *exec.Cmd) ExecCommand {
	if c == nil {
		return nil
	}
	return &osExecCommand{Cmd: c}
}

// osExecCommand is a layer over an exec.Cmd that satisfies the ExecCommand
// interface.
type osExecCommand struct{ *exec.Cmd }

// Run runs the underlying exec.Cmd.
func (c *osExecCommand) Run() error {
	in, ok := c.Stdin.(*sharedInputReader)
	if !ok {
		return c.Cmd.Run() //nolint:wrapcheck
	}

	// [exec.Cmd.Wait] waits for the copying of Stdin, which only ends with the
	// next input after the command exits. Copy it here to stop right away.
	c.Stdin = nil
	stdin, err := c.StdinPipe()
	if err != nil {
		return err //nolint:wrapcheck
	}
	if err := c.Start(); err != nil {
		return err //nolint:wrapcheck
	}

	copied := make(chan error, 1)
	go func() {
		err := in.copyTo(stdin)
		_ = stdin.Close()
		copied <- err
	}()

	err = c.Wait()
	in.Cancel()
	if copyErr := <-copied; err == nil {
		err = copyErr
	}
	return err
}

// SetStdin sets stdin on underlying exec.Cmd to the given io.Reader.
func (c *osExecCommand) SetStdin(r io.Reader) {
	// If unset, have the command use the same input as the terminal.
	if c.Stdin == nil {
		c.Stdin = r
	}
}

// SetStdout sets stdout on underlying exec.Cmd to the given io.Writer.
func (c *osExecCommand) SetStdout(w io.Writer) {
	// If unset, have the command use the same output as the terminal.
	if c.Stdout == nil {
		c.Stdout = w
	}
}

// SetStderr sets stderr on the underlying exec.Cmd to the given io.Writer.
func (c *osExecCommand) SetStderr(w io.Writer) {
	// If unset, use stderr for the command's stderr
	if c.Stderr == nil {
		c.Stderr = w
	}
}

// exec runs an ExecCommand and delivers the results to the program as a Msg.
func (p *Program) exec(c ExecCommand, fn ExecCallback) {
	// A nil command cannot be run. Report it to the callback before touching
	// the terminal, so the program keeps running instead of panicking.
	if c == nil {
		if fn != nil {
			go p.Send(fn(errors.New("bubbletea: exec command is nil")))
		}
		return
	}

	// Blank the current view before releasing the terminal so the renderer's
	// final flush doesn't write the last View() output to stdout. Without
	// this, the view content leaks to the terminal and persists after the
	// subprocess exits. Terminal mode flags such as AltScreen are preserved so
	// the screen mode is restored correctly when the program resumes. See #431.
	if p.renderer != nil {
		p.renderer.clearView()
	}

	if err := p.handOffTerminal(false); err != nil {
		// If we can't release input, abort.
		if fn != nil {
			go p.Send(fn(err))
		}
		return
	}

	if in := p.shareInput(); in != nil {
		stdin := in.newReader()
		defer stdin.Cancel()
		c.SetStdin(stdin)
	} else {
		c.SetStdin(p.input)
	}
	c.SetStdout(p.output)
	c.SetStderr(os.Stderr)

	// A program that resumes itself brings back what it started, so the
	// child must not be resumed in its place.
	if oc, ok := c.(*osExecCommand); ok && p.renderer != nil && p.renderer.reportsProgramResume() {
		oc.Env = slices.DeleteFunc(oc.Environ(), func(kv string) bool {
			return strings.HasPrefix(kv, ansi.ProgramResumeTokenEnv+"=")
		})
	}

	// Execute system command.
	if err := c.Run(); err != nil {
		_ = p.takeBackTerminal() // also try to restore the terminal.
		if fn != nil {
			go p.Send(fn(err))
		}
		return
	}

	// Have the program re-capture input.
	err := p.takeBackTerminal()
	if fn != nil {
		go p.Send(fn(err))
	}
}
