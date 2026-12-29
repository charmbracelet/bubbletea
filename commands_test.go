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

func TestSequenceKeepsCommands(t *testing.T) {
	first := func() Msg { return 1 }
	second := func() Msg { return 2 }
	cmds := []Cmd{nil, first, nil, second}
	run := Sequence(cmds...)
	cmds[1] = second
	got := run().(sequenceMsg)
	if len(got) != 2 || got[0]() != 1 || got[1]() != 2 {
		t.Fatal("expected the original commands in order")
	}
}

var batchResult Cmd

func BenchmarkBatch(b *testing.B) {
	for _, tc := range []struct {
		name string
		cmds []Cmd
	}{
		{"one active", []Cmd{nil, Quit, nil, nil}},
		{"two active", []Cmd{Quit, nil, Quit, nil}},
		{"four active", []Cmd{Quit, Quit, Quit, Quit}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				batchResult = Batch(tc.cmds...)
			}
		})
	}
}
