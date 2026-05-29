package tea

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// quitKeyModel quits on "q", or right away without a key to wait for.
type quitKeyModel struct{ now bool }

func (m quitKeyModel) Init() Cmd {
	if m.now {
		return Quit
	}
	return nil
}

func (m quitKeyModel) Update(msg Msg) (Model, Cmd) {
	if key, ok := msg.(KeyPressMsg); ok && key.String() == "q" {
		return m, Quit
	}
	return m, nil
}

func (quitKeyModel) View() View { return NewView("") }

// Linux can't poll these files, unlike terminals and pipes. See #964.
func TestFileInput(t *testing.T) {
	t.Parallel()

	keys := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(keys, []byte("abq"), 0o600); err != nil {
		t.Skipf("no temporary files: %v", err)
	}
	for _, tc := range []struct {
		name, path string
		now        bool
	}{
		{"null device", os.DevNull, true},
		{"regular file", keys, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, err := os.Open(tc.path)
			if err != nil {
				t.Skipf("can't open the input: %v", err)
			}
			defer f.Close() //nolint:errcheck

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			p := NewProgram(quitKeyModel{tc.now}, WithContext(ctx), WithInput(f), WithOutput(io.Discard), WithoutSignals())
			if _, err := p.Run(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
