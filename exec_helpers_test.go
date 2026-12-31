package tea

import (
	"os/exec"
	"runtime"
)

type execFinishedMsg struct{ err error }

func successExecCommand() *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("cmd", "/c", "exit 0")
	}
	return exec.Command("true")
}
