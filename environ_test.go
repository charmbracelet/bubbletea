package tea

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestEnvMsgDoesNotChangeTerminalEnvironment(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	env := []string{"TERM=xterm", "TMUX=/tmp/tmux"}
	p := NewProgram(&testModel{}, WithContext(ctx), WithEnvironment(env),
		WithInput(nil), WithOutput(io.Discard), WithoutRenderer(), WithoutSignalHandler(),
		WithFilter(func(_ Model, msg Msg) Msg {
			if vars, ok := msg.(EnvMsg); ok {
				// A model may filter the environment in place before passing it on.
				clear(vars)
				return Quit()
			}
			return msg
		}))
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if got := multiplexer(p.environ); got != muxTmux {
		t.Errorf("multiplexer after clearing EnvMsg = %q, want %q", got, muxTmux)
	}
	if env[1] != "TMUX=/tmp/tmux" {
		t.Errorf("WithEnvironment input was modified: %q", env)
	}
}
