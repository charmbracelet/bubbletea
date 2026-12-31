package tea

import (
	"context"
	"runtime/debug"
	"sync"
)

// runState is the state of one [Program.Run]. Command goroutines hold on to
// it because they may outlive the run that started them.
type runState struct {
	ctx    context.Context
	cancel context.CancelFunc
	errs   chan error

	mu     sync.Mutex
	ended  bool
	panics []panicTrace // logged when the run ends
}

type panicTrace struct {
	value any
	stack []byte
}

// recoverPanic reports a panic of the calling goroutine. It must be deferred.
func (r *runState) recoverPanic() {
	if v := recover(); v != nil {
		r.reportPanic(v, debug.Stack())
	}
}

// reportPanic stops the run and leaves the trace for [runState.end] to log. If
// the run is over already, it only logs the trace.
func (r *runState) reportPanic(v any, stack []byte) {
	r.mu.Lock()
	ended := r.ended
	if !ended {
		r.panics = append(r.panics, panicTrace{v, stack})
	}
	r.mu.Unlock()

	if ended {
		logPanic(v, stack, false)
		return
	}
	select {
	case r.errs <- ErrProgramPanic:
	default:
	}
	r.cancel()
}

// end logs the panics of the run. Call it once the terminal is restored, or
// the traces are lost with the alternate screen.
func (r *runState) end() {
	r.mu.Lock()
	r.ended = true
	panics := r.panics
	r.mu.Unlock()

	for _, p := range panics {
		logPanic(p.value, p.stack, true)
	}
}
