package tea

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A panic log must not be written through a link someone put at a name they
// guessed, and must not replace the log of another panic in the same second.
func TestPanicLogIsNewFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TEA_DEBUG", "1")

	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for i := range int64(10) {
		if err := os.Symlink(target, fmt.Sprintf("bubbletea-panic-%d.log", now+i)); err != nil {
			t.Skipf("cannot create links: %v", err)
		}
	}

	logPanic("first", nil, false)
	logPanic("second", nil, false)

	if got, err := os.ReadFile(target); err != nil || string(got) != "keep" {
		t.Errorf("the log was written through a link: %q, %v", got, err)
	}
	logs, err := filepath.Glob("bubbletea-panic-*-*.log")
	if err != nil || len(logs) != 2 {
		t.Errorf("expected a log for each panic, got %q, %v", logs, err)
	}
}
