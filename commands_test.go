package tea

import (
	"testing"
	"time"
)

func TestEvery(t *testing.T) {
	t.Parallel()
	expected := "every ms"
	msg := Every(time.Millisecond, func(t time.Time) Msg {
		return expected
	})()
	if expected != msg {
		t.Fatalf("expected a msg %v but got %v", expected, msg)
	}
}

func TestTick(t *testing.T) {
	t.Parallel()
	expected := "tick"
	msg := Tick(time.Millisecond, func(t time.Time) Msg {
		return expected
	})()
	if expected != msg {
		t.Fatalf("expected a msg %v but got %v", expected, msg)
	}
}

func TestTickStartsWhenInvoked(t *testing.T) {
	t.Parallel()
	cmd := Tick(100*time.Millisecond, func(t time.Time) Msg {
		return "tick"
	})
	// The timer should not run while the command is merely being held.
	time.Sleep(150 * time.Millisecond)
	start := time.Now()
	if msg := cmd(); msg != "tick" {
		t.Fatalf("expected a msg tick but got %v", msg)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("tick fired after %v, the timer started before the command was invoked", elapsed)
	}
}

func TestEveryStartsWhenInvoked(t *testing.T) {
	t.Parallel()
	duration := 200 * time.Millisecond
	cmd := Every(duration, func(t time.Time) Msg {
		return "every"
	})
	// Hold the command past the boundary it would have fired on if the
	// timer had started when the command was created.
	time.Sleep(250 * time.Millisecond)
	// Invoke just after a boundary so the deferred timer has most of the
	// interval left to run instead of firing almost immediately.
	now := time.Now()
	time.Sleep(now.Truncate(duration).Add(duration).Add(20 * time.Millisecond).Sub(now))
	start := time.Now()
	if msg := cmd(); msg != "every" {
		t.Fatalf("expected a msg every but got %v", msg)
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("every fired after %v, the timer started before the command was invoked", elapsed)
	}
}

func TestBatch(t *testing.T) {
	t.Parallel()
	testMultipleCommands[BatchMsg](t, Batch)
}

func TestSequence(t *testing.T) {
	t.Parallel()
	testMultipleCommands[sequenceMsg](t, Sequence)
}

func testMultipleCommands[T ~[]Cmd](t *testing.T, createFn func(cmd ...Cmd) Cmd) {
	t.Run("nil cmd", func(t *testing.T) {
		t.Parallel()
		if b := createFn(nil); b != nil {
			t.Fatalf("expected nil, got %+v", b)
		}
	})
	t.Run("empty cmd", func(t *testing.T) {
		t.Parallel()
		if b := createFn(); b != nil {
			t.Fatalf("expected nil, got %+v", b)
		}
	})
	t.Run("single cmd", func(t *testing.T) {
		t.Parallel()
		b := createFn(Quit)()
		if _, ok := b.(QuitMsg); !ok {
			t.Fatalf("expected a QuitMsg, got %T", b)
		}
	})
	t.Run("mixed nil cmds", func(t *testing.T) {
		t.Parallel()
		b := createFn(nil, Quit, nil, Quit, nil, nil)()
		if l := len(b.(T)); l != 2 {
			t.Fatalf("expected a []Cmd with len 2, got %d", l)
		}
	})
}
