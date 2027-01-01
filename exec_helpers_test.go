package tea

import (
	"os/exec"
	"runtime"
)

type execFinishedMsg struct{ err error }

func successExecCommand() *exec.Cmd {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("cmd", "/c", "exit 0")
	case "plan9":
		return exec.Command("rc", "-c", "exit")
	}
	return exec.Command("true")
}
