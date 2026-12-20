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

func TestEveryFollowsLocalClock(t *testing.T) {
	t.Parallel()
	ist := time.FixedZone("IST", 5*60*60+30*60)
	nst := time.FixedZone("NST", -(3*60*60 + 30*60))
	for _, tc := range []struct {
		now      time.Time
		duration time.Duration
		want     time.Duration
	}{
		{time.Date(2026, 12, 21, 12, 34, 20, 0, time.UTC), time.Minute, 40 * time.Second},
		{time.Date(2026, 12, 21, 12, 10, 0, 0, time.UTC), time.Hour, 50 * time.Minute},
		{time.Date(2026, 12, 21, 12, 10, 0, 0, ist), time.Hour, 50 * time.Minute},
		{time.Date(2026, 12, 21, 12, 10, 0, 0, nst), time.Hour, 50 * time.Minute},
		{time.Date(2026, 12, 21, 23, 0, 0, 0, ist), 24 * time.Hour, time.Hour},
	} {
		if got := untilNextTick(tc.now, tc.duration); got != tc.want {
			t.Errorf("untilNextTick(%s, %s) = %s, want %s", tc.now.Format(time.Kitchen+" MST"), tc.duration, got, tc.want)
		}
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
