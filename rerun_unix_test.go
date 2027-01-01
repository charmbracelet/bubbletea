//go:build darwin || linux

package tea

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// A Run that finds no terminal must not make the next one read stdin instead.
func TestRunAgainWithoutTerminal(t *testing.T) {
	if os.Getenv("BUBBLETEA_TEST_NO_TTY") == "1" {
		p := NewProgram(quitModel{}, WithOutput(io.Discard), WithoutSignals())
		for i := range 2 {
			if _, err := p.Run(); err == nil {
				t.Errorf("Run %d: expected an error without a terminal", i+1)
			}
		}
		return
	}

	t.Parallel()
	// Stdin is the null device, and a new session has no terminal to open.
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRunAgainWithoutTerminal$")
	cmd.Env = append(os.Environ(), "BUBBLETEA_TEST_NO_TTY=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
