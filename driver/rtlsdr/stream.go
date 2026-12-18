package rtlsdr

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/native"
)

// stream is one run of the producer: synchronous reads on a locked OS thread,
// or rtlsdr_read_async with the package callback. It never allocates per
// block (pool blocks) and never blocks on the sink (Sink.Push contract).
type stream struct {
	d    *Device
	sink driver.Sink
	pool *driver.Pool
	rate int
	rd   reader // sync mode
	slot int    // async mode: index in streams

	seq     uint64
	lastGen uint64

	cancel    context.CancelFunc
	done      chan struct{}
	stopping  atomic.Bool
	err       atomic.Pointer[error]
	stopOnce  sync.Once
	asyncDone chan struct{} // async: closed when rtlsdr_read_async returned
	// async: the watcher goroutine is the only caller of rtlsdr_cancel_async;
	// closed when it has returned, before done, so no cancel call can still
	// be running when Close reaches rtlsdr_close.
	cancelDone chan struct{}
}

func newStream(d *Device, sink driver.Sink) (*stream, error) {
	s := &stream{d: d, sink: sink, pool: d.pool, rate: d.rate, done: make(chan struct{}), slot: -1}
	// One behind the device: the stream's first block is marked Retuned. It
	// carried stale bytes after rtlsdr_reset_buffer on every bench unit (one
	// test-mode counter slip, always inside block 0), so consumers discard it
	// like the settling block after a retune.
	s.lastGen = d.gen.Load() - 1
	if d.opts.Mode == ReadAsync {
		slot, ok := register(s)
		if !ok {
			return nil, fmt.Errorf("%w: too many RTL-SDR async streams in this process", driver.ErrBusy)
		}
		s.slot = slot
	} else {
		s.rd = d.lib.newReader(d.h)
	}
	return s, nil
}

func (s *stream) start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	if s.d.opts.Mode == ReadAsync {
		s.asyncDone = make(chan struct{})
		s.cancelDone = make(chan struct{})
		go s.runAsync(ctx)
		return
	}
	go s.runSync(ctx)
}

// Err returns the reason the stream ended on its own, or nil.
func (s *stream) Err() error {
	if p := s.err.Load(); p != nil {
		return *p
	}
	return nil
}

func (s *stream) fail(err error) {
	s.err.CompareAndSwap(nil, &err)
}

// runSync: rtlsdr_read_sync in a loop on a goroutine pinned to its OS thread
// (no C callback needed).
func (s *stream) runSync(ctx context.Context) {
	defer close(s.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for ctx.Err() == nil {
		if !s.step() {
			return
		}
	}
}

// step reads one block and pushes it; false ends the stream (unit lost).
// Allocation-free (TestStep_DoesNotAllocate).
func (s *stream) step() bool {
	b := s.pool.Get()
	n, code := s.rd.read(b.Samples)
	if code < 0 {
		b.Release()
		if !s.stopping.Load() {
			s.fail(fmt.Errorf("%w: rtlsdr_read_sync returned %d", driver.ErrLost, code))
		}
		return false
	}
	n &^= 1
	if n == 0 {
		b.Release()
		return true
	}
	b.Samples = b.Samples[:n]
	s.emit(b, n)
	return true
}

// emit fills the metadata of a filled block and hands it to the sink.
func (s *stream) emit(b *driver.Block, n int) {
	now := time.Now().UnixNano()
	b.Format = driver.FormatCU8
	b.Seq = s.seq
	s.seq++
	b.CaptureNs = now - int64(n/2)*int64(time.Second)/int64(s.rate)
	b.Rate = s.rate
	b.Center = s.d.center.Load()
	gen := s.d.gen.Load()
	b.Retuned = gen != s.lastGen
	if s.slot >= 0 && b.CaptureNs < s.d.tuneDoneNs.Load() {
		// Asynchronous buffers are filled ahead of the consumer: one that began capturing before the retune finished
		// still holds the previous tuning, whatever centre the device reports now.
		b.Retuned = true
	}
	s.lastGen = gen
	s.sink.Push(b)
}

// runAsync: rtlsdr_read_async on a locked thread; the callback runs on this
// same thread inside libusb's event loop and only copies into pool blocks.
func (s *stream) runAsync(ctx context.Context) {
	defer close(s.done)
	defer unregister(s.slot)
	go func() { // the only canceller: ends the library loop when the context ends
		defer close(s.cancelDone)
		select {
		case <-ctx.Done():
			s.cancelLoop()
		case <-s.asyncDone:
		}
	}()
	runtime.LockOSThread()
	code := s.d.lib.readAsync(s.d.h, uintptr(s.slot), uint32(s.d.opts.AsyncBuffers), uint32(s.d.block))
	runtime.UnlockOSThread()
	close(s.asyncDone)
	<-s.cancelDone
	if !s.stopping.Load() && ctx.Err() == nil {
		s.fail(fmt.Errorf("%w: rtlsdr_read_async ended on its own (%d)", driver.ErrLost, code))
	}
}

// cancelLoop asks rtlsdr_read_async to return. rtlsdr_cancel_async only takes
// effect once the loop runs, so it is repeated until the loop has returned.
func (s *stream) cancelLoop() {
	for {
		s.d.lib.cancelAsync(s.d.h)
		select {
		case <-s.asyncDone:
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// deliver copies one library buffer into pool blocks (async mode).
func (s *stream) deliver(src []byte) {
	for len(src) > 0 {
		b := s.pool.Get()
		n := copy(b.Samples, src) &^ 1
		if n == 0 {
			b.Release()
			return
		}
		src = src[n:]
		b.Samples = b.Samples[:n]
		s.emit(b, n)
	}
}

// stop ends the stream and waits for the producer goroutine.
func (s *stream) stop() {
	s.stopOnce.Do(func() {
		s.stopping.Store(true)
		s.cancel() // async: the watcher cancels the library loop
		<-s.done
	})
}

// Async dispatch: one purego callback per process (callbacks are never
// freed), streams addressed by the C ctx value = slot index.
var (
	streams  [32]atomic.Pointer[stream]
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

// asyncCallback returns the C function pointer for rtlsdr_read_async_cb_t
// (void cb(unsigned char *buf, uint32_t len, void *ctx)).
func asyncCallback() uintptr {
	cbOnce.Do(func() { cbHandle = native.NewCallback(onAsync) })
	return cbHandle
}

func onAsync(buf uintptr, n uint32, ctx uintptr) uintptr {
	if buf != 0 && n > 0 {
		dispatch(ctx, unsafe.Slice((*byte)(native.Ptr(buf)), n))
	}
	return 0
}

func dispatch(slot uintptr, data []byte) {
	if slot >= uintptr(len(streams)) {
		return
	}
	if s := streams[slot].Load(); s != nil && !s.stopping.Load() {
		s.deliver(data)
	}
}
