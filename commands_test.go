package tea

import (
	"testing"
	"testing/synctest"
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

func TestEveryWithNonPositiveInterval(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		for _, interval := range []time.Duration{0, -time.Second} {
			want := time.Now()
			got := Every(interval, func(ts time.Time) Msg { return ts })().(time.Time)
			if !got.Equal(want) || !time.Now().Equal(want) {
				t.Errorf("Every(%s) fired at %v and returned at %v, want %v", interval, got, time.Now(), want)
			}
		}
	})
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

func TestTimerCommandReuse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		newCmd func(time.Duration, func(time.Time) Msg) Cmd
		first  time.Duration
	}{
		{"Tick", Tick, time.Second},
		{"Every", Every, time.Second / 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cmd := tc.newCmd(time.Second, func(ts time.Time) Msg { return ts })
				time.Sleep(1500 * time.Millisecond)

				for _, delay := range []time.Duration{tc.first, time.Second} {
					want := time.Now().Add(delay)
					got := cmd().(time.Time)
					if !got.Equal(want) || !time.Now().Equal(want) {
						t.Fatalf("tick at %v, returned at %v, want %v", got, time.Now(), want)
					}
				}

				results := make(chan Msg, 2)
				want := time.Now().Add(time.Second)
				for range 2 {
					go func() { results <- cmd() }()
				}
				for range 2 {
					if got := (<-results).(time.Time); !got.Equal(want) || !time.Now().Equal(want) {
						t.Fatalf("tick at %v, returned at %v, want %v", got, time.Now(), want)
					}
				}
			})
		})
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

func TestEveryAcrossClockChanges(t *testing.T) {
	t.Parallel()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	havana, err := time.LoadLocation("America/Havana")
	if err != nil {
		t.Skip(err)
	}
	for _, tc := range []struct {
		now      time.Time
		duration time.Duration
		want     time.Time
	}{
		{time.Date(2026, 3, 8, 0, 30, 0, 0, ny), 24 * time.Hour, time.Date(2026, 3, 9, 0, 0, 0, 0, ny)},
		{time.Date(2026, 11, 1, 0, 30, 0, 0, ny), 24 * time.Hour, time.Date(2026, 11, 2, 0, 0, 0, 0, ny)},
		{time.Date(2026, 3, 8, 1, 30, 0, 0, ny), time.Hour, time.Date(2026, 3, 8, 3, 0, 0, 0, ny)},
		{time.Date(2026, 3, 8, 1, 30, 0, 0, ny), 2 * time.Hour, time.Date(2026, 3, 8, 3, 0, 0, 0, ny)},
		// 2:00 doesn't exist that day, and neither does midnight in Havana.
		{time.Date(2026, 3, 8, 0, 10, 0, 0, ny), 2 * time.Hour, time.Date(2026, 3, 8, 3, 0, 0, 0, ny)},
		{time.Date(2026, 3, 7, 12, 0, 0, 0, havana), 24 * time.Hour, time.Date(2026, 3, 8, 1, 0, 0, 0, havana)},
		// 1:30 EDT, half an hour before 1:00 EST.
		{time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(ny), time.Hour, time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)},
		// 1:45 EDT, 45 minutes before the repeated 1:30 EST boundary.
		{time.Date(2026, 11, 1, 5, 45, 0, 0, time.UTC).In(ny), 90 * time.Minute, time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)},
	} {
		if got := tc.now.Add(untilNextTick(tc.now, tc.duration)); !got.Equal(tc.want) {
			t.Errorf("%s after %s: got %s, want %s", tc.duration, tc.now, got, tc.want)
		}
	}
}

func TestEveryAtLeapYearEnd(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2040, 12, 31, 12, 0, 0, 0, time.UTC).In(loc)
	for _, tc := range []struct{ interval, wait time.Duration }{
		{time.Hour, time.Hour},
		{90 * time.Minute, 30 * time.Minute},
	} {
		if got := untilNextTick(now, tc.interval); got != tc.wait {
			t.Errorf("untilNextTick(%v, %v) = %v, want %v", now, tc.interval, got, tc.wait)
		}
	}
}
