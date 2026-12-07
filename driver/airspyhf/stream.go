package airspyhf

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/native"
)

// stream is one airspyhf_start run. The callback runs on libairspyhf's consumer thread and only copies into pool
// blocks; a watcher goroutine owns the library stop (ctx, Close, or the library stopping on its own).
type stream struct {
	d    *Device
	sink driver.Sink
	pool *driver.Pool
	rate int
	slot int

	seq     uint64 // callback thread only
	lastGen uint64 // callback thread only

	libDropped atomic.Uint64
	transfers  atomic.Uint64 // callbacks seen, for the silence check
	stopping   atomic.Bool
	err        atomic.Pointer[error]
	quit       chan struct{}
	done       chan struct{}
	stopOnce   sync.Once
}

// pollEvery is how often the watcher asks airspyhf_is_streaming and looks for silence.
const pollEvery = 100 * time.Millisecond

// silentAfter: an unplugged unit may stay "streaming" for the library and simply stop calling back.
const silentAfter = 3 * time.Second

func newStream(d *Device, sink driver.Sink) (*stream, error) {
	s := &stream{d: d, sink: sink, pool: d.pool, rate: d.rate,
		quit: make(chan struct{}), done: make(chan struct{}), lastGen: d.gen.Load()}
	slot, ok := register(s)
	if !ok {
		return nil, fmt.Errorf("%w: too many Airspy HF+ streams in this process", driver.ErrBusy)
	}
	s.slot = slot
	return s, nil
}

// Err returns the reason the stream ended on its own, or nil.
func (s *stream) Err() error {
	if p := s.err.Load(); p != nil {
		return *p
	}
	return nil
}

func (s *stream) watch(ctx context.Context) {
	go func() {
		defer close(s.done)
		t := time.NewTicker(pollEvery)
		defer t.Stop()
		var seen uint64
		last := time.Now()
		for {
			select {
			case <-ctx.Done():
			case <-s.quit:
			case now := <-t.C:
				if n := s.transfers.Load(); n != seen {
					seen, last = n, now
				}
				streaming := s.d.lib.isStreaming(s.d.h)
				if streaming && now.Sub(last) < silentAfter {
					continue
				}
				why := "libairspyhf stopped streaming on its own"
				if streaming {
					why = "no samples from the unit"
				}
				err := fmt.Errorf("%w: %s", driver.ErrLost, why)
				s.err.CompareAndSwap(nil, &err)
			}
			s.stopping.Store(true)
			s.d.lib.stop(s.d.h) // joins the library threads: no callback after this
			unregister(s.slot)
			return
		}
	}()
}

// stop ends the stream and waits until the library threads are joined.
func (s *stream) stop() {
	s.stopOnce.Do(func() {
		s.stopping.Store(true)
		close(s.quit)
	})
	<-s.done
}

// deliver copies one transfer into pool blocks. A library-reported loss skips one sequence number so consumers see
// the gap.
func (s *stream) deliver(src []byte, dropped uint64) {
	s.transfers.Add(1)
	if dropped > 0 {
		s.libDropped.Add(dropped)
		s.seq++
	}
	bps := driver.FormatCF32.BytesPerSample()
	for len(src) > 0 {
		b := s.pool.Get()
		n := copy(b.Samples, src)
		n -= n % bps
		if n == 0 {
			b.Release()
			return
		}
		src = src[n:]
		b.Samples = b.Samples[:n]
		now := time.Now().UnixNano()
		b.Format = driver.FormatCF32
		b.Seq = s.seq
		s.seq++
		b.CaptureNs = now - int64(n/bps)*int64(time.Second)/int64(s.rate)
		b.Rate = s.rate
		b.Center = s.d.center.Load()
		gen := s.d.gen.Load()
		b.Retuned = gen != s.lastGen
		s.lastGen = gen
		s.sink.Push(b)
	}
}

// One purego callback per process, streams addressed by ctx = slot index.
var (
	streams  [8]atomic.Pointer[stream]
	cbOnce   sync.Once
	cbHandle uintptr
)

func register(s *stream) (int, bool) {
	for i := range streams {
		if streams[i].CompareAndSwap(nil, s) {
			return i, true
		}
	}
	return -1, false
}

func unregister(slot int) {
	if slot >= 0 && slot < len(streams) {
		streams[slot].Store(nil)
	}
}

// transferCallback returns the C pointer of int cb(airspyhf_transfer_t *).
func transferCallback() uintptr {
	cbOnce.Do(func() { cbHandle = native.NewCallback(onTransfer) })
	return cbHandle
}

// onTransfer reads airspyhf_transfer_t (64-bit layout: ctx at 8, samples at 16, int sample_count at 24,
// uint64 dropped_samples at 32) and dispatches it. A non-zero return asks the library to stop.
func onTransfer(t uintptr) uintptr {
	if t == 0 {
		return 1
	}
	ctx := *(*uintptr)(native.Ptr(t + transferCtxOff))
	samples := *(*uintptr)(native.Ptr(t + transferSamples))
	count := *(*int32)(native.Ptr(t + transferCountOff))
	dropped := *(*uint64)(native.Ptr(t + transferDropOff))
	return dispatch(ctx, samples, count, dropped)
}

func dispatch(slot, samples uintptr, count int32, dropped uint64) uintptr {
	if slot >= uintptr(len(streams)) {
		return 1
	}
	s := streams[slot].Load()
	if s == nil || s.stopping.Load() {
		return 1
	}
	if samples != 0 && count > 0 {
		n := int(count) * driver.FormatCF32.BytesPerSample()
		s.deliver(unsafe.Slice((*byte)(native.Ptr(samples)), n), dropped)
	}
	return 0
}
