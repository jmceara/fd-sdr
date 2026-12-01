package iqfile

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// Writer records blocks into a sample file and writes the sidecar on Close.
// Not safe for concurrent use; Recorder puts it behind a non-blocking Sink.
type Writer struct {
	path   string
	f      *os.File
	bw     *bufio.Writer
	side   Sidecar
	format driver.Format
	n      int64
	first  bool
	closed bool
}

// ErrMismatch means a block does not fit the recording (format, centre or rate changed).
var ErrMismatch = errors.New("iqfile: block does not match the recording")

// Create opens path for writing; the extension sets the format. Sidecar
// CenterHz and Rate may be zero: the first block fills them.
func Create(path string, side Sidecar) (*Writer, error) {
	format, err := FormatOf(path)
	if err != nil {
		return nil, err
	}
	if side.Format != "" && side.Format != format.String() {
		return nil, fmt.Errorf("iqfile: %s is %s but the sidecar says %s", path, format, side.Format)
	}
	side.Format = format.String()
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("iqfile: %w", err)
	}
	return &Writer{path: path, f: f, bw: bufio.NewWriterSize(f, 256*1024), side: side, format: format, first: true}, nil
}

// Samples is the number of complex samples written so far.
func (w *Writer) Samples() int64 { return w.n }

// Write appends a block's samples (up to limit complex samples; limit < 0 = all)
// and returns how many it wrote.
func (w *Writer) Write(b *driver.Block, limit int64) (int64, error) {
	if w.closed {
		return 0, errors.New("iqfile: writer closed")
	}
	if b.Format != w.format {
		return 0, fmt.Errorf("%w: the file is %s, the block %s", ErrMismatch, w.format, b.Format)
	}
	if w.first {
		if w.side.CenterHz == 0 {
			w.side.CenterHz = b.Center
		}
		if w.side.Rate == 0 {
			w.side.Rate = b.Rate
		}
		if w.side.CapturedAt.IsZero() && b.CaptureNs != 0 {
			w.side.CapturedAt = unixNano(b.CaptureNs)
		}
		w.first = false
	}
	if b.Center != w.side.CenterHz || b.Rate != w.side.Rate {
		return 0, fmt.Errorf("%w: %d Hz / %d S/s, recording %d Hz / %d S/s", ErrMismatch, b.Center, b.Rate, w.side.CenterHz, w.side.Rate)
	}
	bps := w.format.BytesPerSample()
	n := int64(len(b.Samples) / bps)
	if limit >= 0 && n > limit {
		n = limit
	}
	if _, err := w.bw.Write(b.Samples[:n*int64(bps)]); err != nil {
		return 0, fmt.Errorf("iqfile: %w", err)
	}
	w.n += n
	return n, nil
}

// Close flushes, syncs and closes the file, then writes the sidecar with the
// sample count. A recording that received no block has no centre: its
// sidecar is still written but will not validate until the fields are set.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	err := w.bw.Flush()
	if serr := w.f.Sync(); err == nil {
		err = serr
	}
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	w.side.Samples = w.n
	if serr := WriteSidecar(SidecarPath(w.path), w.side); err == nil {
		err = serr
	}
	return err
}

// RecorderOptions configures NewRecorder.
type RecorderOptions struct {
	Depth      int   // blocks queued between the driver and the disk (default 64)
	MaxSamples int64 // stop writing after this many samples (0 = no limit); Full closes
	// MaxSeconds limits by duration at the blocks' own rate (used when
	// MaxSamples is 0 and the rate is known only from the stream).
	MaxSeconds  float64
	SkipRetuned bool // drop blocks flagged Retuned (settling samples)
}

// Recorder is a driver.Sink that hands blocks to a writer goroutine. Push
// never blocks: a full queue drops the block (Dropped counts it).
type Recorder struct {
	w    *Writer
	o    RecorderOptions
	ch   chan *driver.Block
	full chan struct{}
	done chan struct{}

	mu      sync.RWMutex // guards closing ch against Push
	closed  bool
	dropped atomic.Uint64
	gaps    atomic.Uint64
	err     error
}

// NewRecorder starts the writer goroutine.
func NewRecorder(w *Writer, o RecorderOptions) *Recorder {
	if o.Depth <= 0 {
		o.Depth = 64
	}
	r := &Recorder{w: w, o: o, ch: make(chan *driver.Block, o.Depth), full: make(chan struct{}), done: make(chan struct{})}
	go r.loop()
	return r
}

// Push queues a block without blocking.
func (r *Recorder) Push(b *driver.Block) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		b.Release()
		return
	}
	select {
	case r.ch <- b:
	default:
		r.dropped.Add(1)
		b.Release()
	}
}

// Full is closed once MaxSamples (or MaxSeconds) have been written (or a write failed).
func (r *Recorder) Full() <-chan struct{} { return r.full }

// Dropped counts blocks lost to a full queue.
func (r *Recorder) Dropped() uint64 { return r.dropped.Load() }

// Gaps counts Seq discontinuities seen by the writer (driver-side drops).
func (r *Recorder) Gaps() uint64 { return r.gaps.Load() }

func (r *Recorder) loop() {
	defer close(r.done)
	fullClosed := false
	markFull := func() {
		if !fullClosed {
			fullClosed = true
			close(r.full)
		}
	}
	var next uint64
	seen := false
	for b := range r.ch {
		if seen && b.Seq != next {
			r.gaps.Add(1)
		}
		seen, next = true, b.Seq+1
		if fullClosed || (r.o.SkipRetuned && b.Retuned) {
			b.Release()
			continue
		}
		lim := r.o.MaxSamples
		if lim == 0 && r.o.MaxSeconds > 0 {
			lim = int64(r.o.MaxSeconds*float64(b.Rate) + 0.5)
		}
		limit := int64(-1)
		if lim > 0 {
			limit = lim - r.w.Samples()
		}
		_, err := r.w.Write(b, limit)
		b.Release()
		if err != nil {
			r.err = err
			markFull()
			continue
		}
		if lim > 0 && r.w.Samples() >= lim {
			markFull()
		}
	}
}

// Close stops accepting blocks, drains the queue, closes the writer and
// returns the first write or close error.
func (r *Recorder) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		<-r.done
		return r.err
	}
	r.closed = true
	close(r.ch)
	r.mu.Unlock()
	<-r.done
	if err := r.w.Close(); r.err == nil {
		r.err = err
	}
	return r.err
}

func unixNano(ns int64) time.Time { return time.Unix(0, ns).UTC() }
