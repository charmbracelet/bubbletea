package tea

import (
	"errors"
	"io"
	"slices"
	"sync"

	"github.com/muesli/cancelreader"
)

// sharedInputBufSize is how much is read from the input at a time.
const sharedInputBufSize = 4096

// sharedInput lets several readers take turns reading an input whose reads
// can't be interrupted, such as an SSH session.
//
// A canceled reader leaves its read of the input running. What that read
// returns goes to whichever reader comes next, instead of being lost.
type sharedInput struct {
	r io.Reader

	mu      sync.Mutex
	buf     []byte        // read from r, but not by any reader yet
	err     error         // returned by r, reported once buf is empty
	reading chan struct{} // closed when the running read of r ends, nil if none
}

// newReader returns a reader that can be canceled without losing input.
func (s *sharedInput) newReader() *sharedInputReader {
	return &sharedInputReader{in: s, canceled: make(chan struct{})}
}

// read reads into b, waiting for input until canceled is closed.
func (s *sharedInput) read(b []byte, canceled <-chan struct{}) (int, error) {
	for {
		s.mu.Lock()
		select {
		case <-canceled:
			s.mu.Unlock()
			return 0, cancelreader.ErrCanceled
		default:
		}
		if len(s.buf) > 0 || len(b) == 0 {
			n := copy(b, s.buf)
			s.buf = s.buf[n:]
			s.mu.Unlock()
			return n, nil
		}
		if err := s.err; err != nil {
			s.err = nil
			s.mu.Unlock()
			return 0, err
		}
		if s.reading == nil {
			s.reading = make(chan struct{})
			go s.fill()
		}
		reading := s.reading
		s.mu.Unlock()

		select {
		case <-reading:
		case <-canceled:
		}
	}
}

// fill reads from the input once.
func (s *sharedInput) fill() {
	buf := make([]byte, sharedInputBufSize)
	n, err := s.r.Read(buf)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf, s.err = append(s.buf, buf[:n]...), err // unread may have added to buf
	close(s.reading)
	s.reading = nil
}

// unread puts b back in front of the input that is still to be read.
func (s *sharedInput) unread(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = slices.Concat(b, s.buf)
}

// sharedInputReader reads a [sharedInput] until it is canceled.
type sharedInputReader struct {
	in       *sharedInput
	canceled chan struct{}
	once     sync.Once
}

var _ cancelreader.CancelReader = (*sharedInputReader)(nil)

// Read implements [io.Reader].
func (r *sharedInputReader) Read(b []byte) (int, error) {
	return r.in.read(b, r.canceled)
}

// Cancel implements [cancelreader.CancelReader]. It returns false because the
// running read of the input goes on, so shutdown has nothing to wait for.
func (r *sharedInputReader) Cancel() bool {
	r.once.Do(func() { close(r.canceled) })
	return false
}

// Close implements [io.Closer]. It leaves the input itself open.
func (r *sharedInputReader) Close() error {
	r.Cancel()
	return nil
}

// copyTo copies the input to w until the reader is canceled, the input ends or
// w fails. What w didn't take stays in the input. It returns the error of the
// input, if any.
func (r *sharedInputReader) copyTo(w io.Writer) error {
	buf := make([]byte, sharedInputBufSize)
	for {
		n, err := r.Read(buf)
		if errors.Is(err, io.EOF) || errors.Is(err, cancelreader.ErrCanceled) {
			return nil
		}
		if err != nil {
			return err
		}
		if m, err := w.Write(buf[:n]); err != nil {
			// The command closed its stdin, which is not an error.
			r.in.unread(buf[m:n])
			return nil //nolint:nilerr
		}
	}
}
