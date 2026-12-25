package remote

import (
	"bytes"
	"sync"
)

// maxLine is how much of a line without an end lineWriter holds before
// passing it on. What arrives is up to the remote host.
const maxLine = 64 << 10

// lineWriter passes on what is written to it one line at a time, without the
// line endings.
type lineWriter struct {
	emit    func(line string)
	pending []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte("\n"))
		if room := maxLine - len(w.pending); len(line) >= room {
			w.pending = append(w.pending, p[:room]...)
			p = p[room:]
			w.flush()
			continue
		}
		w.pending, p = append(w.pending, line...), rest
		if found {
			w.end()
		}
	}
	return n, nil
}

// flush passes on a last line that had no newline.
func (w *lineWriter) flush() {
	if len(w.pending) > 0 {
		w.end()
	}
}

func (w *lineWriter) end() {
	w.emit(string(bytes.TrimSuffix(w.pending, []byte("\r"))))
	w.pending = w.pending[:0]
}

// outputWriters returns the writers that report a command's stdout and stderr
// to emit as they arrive, and a function that reports what is left at the
// end. The two streams are copied at the same time; emit is called for one
// line at a time.
func outputWriters(emit func(line string)) (stdout, stderr *lineWriter, flush func()) {
	var mu sync.Mutex
	one := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		emit(line)
	}
	stdout, stderr = &lineWriter{emit: one}, &lineWriter{emit: one}
	return stdout, stderr, func() {
		stdout.flush()
		stderr.flush()
	}
}
