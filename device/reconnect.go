// Ported from SatWebReceiver crates/swr-device/src/reconnect.rs and stream.rs (relicensed under Apache-2.0 by its author).

package device

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/backoff"
)

// ender is the end-of-stream report every real driver offers (Done + Err).
type ender interface {
	Done() <-chan struct{}
	Err() error
}

// Lease is one owner's hold on a device, and itself a driver.Device: the
// owner configures and starts it like the raw device. When the stream breaks
// (the driver's Err matches ErrLost) the lease reopens the same identity
// with back-off (1 s → 30 s, jitter), re-applies the settings and resumes
// into the same sink; Seq stays monotonic with one value skipped at the cut.
// A device without Done/Err is never detected as lost. Close releases it.
type Lease struct {
	m     *Manager
	key   string
	owner string
	src   Source

	mu      sync.Mutex
	inner   driver.Device // nil while reconnecting
	info    driver.Info
	caps    driver.Capabilities
	st      leaseSettings
	sink    driver.Sink
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}

	seq atomic.Uint64
}

var (
	_ driver.Device        = (*Lease)(nil)
	_ driver.BlockSizer    = (*Lease)(nil)
	_ driver.DirectSampler = (*Lease)(nil)
)

var errNoBiasRead = errors.New("device: the antenna feed cannot be read back")

type leaseSettings struct {
	center    int64
	rate      int
	gain      driver.GainSpec
	gainSet   bool
	ppm       int
	ppmSet    bool
	bias      bool
	biasSet   bool
	centerSet bool
	rateSet   bool
	blockDur  time.Duration // SetBlockDuration (0 = the driver's default)
	direct    int
	directSet bool
}

// Key is the device identity this lease holds.
func (l *Lease) Key() string { return l.key }

// Owner is who claimed it.
func (l *Lease) Owner() string { return l.owner }

// Info returns the device's identity.
func (l *Lease) Info() driver.Info {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.info
}

// Capabilities of the open device (the last known ones while reconnecting).
func (l *Lease) Capabilities() driver.Capabilities {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inner != nil {
		l.caps = l.inner.Capabilities()
	}
	return l.caps
}

// forwardLocked calls f on the open device; while reconnecting it succeeds
// and the caller stores the setting for the reopened device.
func (l *Lease) forwardLocked(f func(driver.Device) error) error {
	if l.closed {
		return errClosed
	}
	if l.inner == nil {
		return nil // reconnecting: applied when the device is back
	}
	return f(l.inner)
}

// SetCenter retunes (kept for reconnection).
func (l *Lease) SetCenter(hz int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.forwardLocked(func(d driver.Device) error { return d.SetCenter(hz) })
	if err == nil {
		l.st.center, l.st.centerSet = hz, true
	}
	return err
}

// SetSampleRate changes the rate (kept for reconnection).
func (l *Lease) SetSampleRate(rate int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.forwardLocked(func(d driver.Device) error { return d.SetSampleRate(rate) })
	if err == nil {
		l.st.rate, l.st.rateSet = rate, true
	}
	return err
}

// SetGain sets the gain (kept for reconnection).
func (l *Lease) SetGain(g driver.GainSpec) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.forwardLocked(func(d driver.Device) error { return d.SetGain(g) })
	if err == nil {
		l.st.gain, l.st.gainSet = g, true
	}
	return err
}

// SetPPM sets the correction (kept for reconnection).
func (l *Lease) SetPPM(ppm int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.forwardLocked(func(d driver.Device) error { return d.SetPPM(ppm) })
	if err == nil {
		l.st.ppm, l.st.ppmSet = ppm, true
	}
	return err
}

// SetBiasTee switches the antenna feed (kept for reconnection).
func (l *Lease) SetBiasTee(on bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.forwardLocked(func(d driver.Device) error { return d.SetBiasTee(on) })
	if err == nil {
		l.st.bias, l.st.biasSet = on, true
	}
	return err
}

// SetDirectSampling selects the ADC input (kept for reconnection); a device without one refuses it.
func (l *Lease) SetDirectSampling(mode int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.forwardLocked(func(d driver.Device) error {
		s, ok := d.(driver.DirectSampler)
		if !ok {
			return driver.Unavailable("device: this receiver has no direct sampling")
		}
		return s.SetDirectSampling(mode)
	})
	if err == nil {
		l.st.direct, l.st.directSet = mode, true
	}
	return err
}

// DirectSamplingFor asks the open device (driver.DirectSampler); DirectOff without one or while reconnecting.
func (l *Lease) DirectSamplingFor(centerHz int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s, ok := l.inner.(driver.DirectSampler); ok {
		return s.DirectSamplingFor(centerHz)
	}
	return driver.DirectOff
}

// SetBlockDuration passes the block length to a device that takes one
// (driver.BlockSizer), now and after every reconnection; others ignore it.
func (l *Lease) SetBlockDuration(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st.blockDur = d
	if bs, ok := l.inner.(driver.BlockSizer); ok {
		bs.SetBlockDuration(d)
	}
}

// CanReadBiasTee reports whether the device behind the lease reads the antenna feed back from the
// hardware (driver.BiasTeeReader); false while it reconnects. Without it every lease would look like a reader.
func (l *Lease) CanReadBiasTee() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.inner.(driver.BiasTeeReader)
	return ok
}

// BiasTee reads the antenna feed back from the open device (driver.BiasTeeReader).
func (l *Lease) BiasTee() (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.inner.(driver.BiasTeeReader)
	if !ok {
		return false, errNoBiasRead
	}
	return r.BiasTee()
}

// apply re-sends the stored settings to a reopened device (rate first: some
// drivers refuse a rate change while streaming).
func (s leaseSettings) apply(d driver.Device) error {
	if s.rateSet {
		if err := d.SetSampleRate(s.rate); err != nil {
			return err
		}
	}
	if ds, ok := d.(driver.DirectSampler); ok && s.directSet { // before the gain and the centre
		if err := ds.SetDirectSampling(s.direct); err != nil {
			return err
		}
	}
	if s.ppmSet {
		if err := d.SetPPM(s.ppm); err != nil {
			return err
		}
	}
	if s.gainSet {
		if err := d.SetGain(s.gain); err != nil {
			return err
		}
	}
	if s.biasSet {
		if err := d.SetBiasTee(s.bias); err != nil {
			return err
		}
	}
	if bs, ok := d.(driver.BlockSizer); ok && s.blockDur > 0 {
		bs.SetBlockDuration(s.blockDur)
	}
	if s.centerSet {
		return d.SetCenter(s.center)
	}
	return nil
}

// seqSink renumbers blocks so Seq is monotonic across reconnections.
type seqSink struct{ l *Lease }

func (s seqSink) Push(b *driver.Block) {
	b.Seq = s.l.seq.Add(1) - 1
	s.l.sink.Push(b)
}

// Start streams into sink and supervises the stream.
func (l *Lease) Start(ctx context.Context, sink driver.Sink) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return errClosed
	}
	if l.started {
		return driver.ErrBusy
	}
	if l.inner == nil {
		return driver.ErrLost
	}
	l.sink = sink
	ctx, cancel := context.WithCancel(ctx)
	if err := l.inner.Start(ctx, seqSink{l}); err != nil {
		cancel()
		return err
	}
	l.started, l.cancel = true, cancel
	l.done = make(chan struct{})
	go l.supervise(ctx, l.done)
	return nil
}

// Close stops the stream, closes the device and releases the claim.
func (l *Lease) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	cancel, done, inner := l.cancel, l.done, l.inner
	l.inner = nil
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var err error
	if inner != nil {
		err = inner.Close()
	}
	if done != nil {
		<-done
	}
	l.m.release(l)
	return err
}

func (l *Lease) current() driver.Device {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.inner
}

func (l *Lease) supervise(ctx context.Context, done chan struct{}) {
	defer close(done)
	o := l.m.o
	policy := backoff.Policy{Initial: o.BackoffMin, Max: o.BackoffMax}.Bounded()
	bo := backoff.New(policy, o.seed)
	since := o.clock.Now()
	for {
		inner := l.current()
		if inner == nil {
			return // closed
		}
		e, ok := inner.(ender)
		if !ok {
			<-ctx.Done()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-e.Done():
		}
		if ctx.Err() != nil {
			return
		}
		err := e.Err()
		if err == nil {
			l.m.event(l.key, Event{Kind: KindEnded, Owner: l.owner})
			<-ctx.Done()
			return
		}
		if !errors.Is(err, driver.ErrLost) {
			err = errors.Join(driver.ErrLost, err)
		}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return
		}
		l.inner = nil
		l.mu.Unlock()
		_ = inner.Close()
		l.m.setState(l.key, Reconnecting, err)
		// A stream that breaks soon after each opening (a server that accepts and then drops, a loose plug)
		// is tried less and less often; one that lasted starts again from the shortest wait.
		if o.clock.Now().Sub(since) >= policy.Max {
			bo.Reset()
		}
		if !l.reconnect(ctx, bo) {
			return
		}
		since = o.clock.Now()
	}
}

// reconnect reopens the same identity until it works or ctx ends.
func (l *Lease) reconnect(ctx context.Context, bo *backoff.Backoff) bool {
	o := l.m.o
	for attempt := 1; ; attempt++ {
		wait := bo.Next()
		l.m.event(l.key, Event{Kind: KindReconnectAttempt, Owner: l.owner, Attempt: attempt, NextIn: wait, State: Reconnecting})
		if o.clock.Sleep(ctx, wait) != nil {
			return false
		}
		infos, err := l.src.List(ctx)
		if err != nil {
			continue
		}
		t, ok := lookup(l.src.Driver(), l.key, infos)
		if !ok {
			continue
		}
		dev, err := l.src.Open(ctx, t)
		if err != nil {
			l.m.setErr(l.key, err)
			continue
		}
		l.mu.Lock()
		if l.closed || ctx.Err() != nil {
			l.mu.Unlock()
			_ = dev.Close()
			return false
		}
		if err := l.st.apply(dev); err != nil {
			l.mu.Unlock()
			_ = dev.Close()
			l.m.setErr(l.key, err)
			continue
		}
		l.seq.Add(1) // one Seq left out: consumers see the cut
		if err := dev.Start(ctx, seqSink{l}); err != nil {
			l.mu.Unlock()
			_ = dev.Close()
			l.m.setErr(l.key, err)
			continue
		}
		l.inner, l.info = dev, dev.Info()
		l.mu.Unlock()
		l.m.reconnected(l.key, t)
		return true
	}
}

// event emits an event about key with its current info and state.
func (m *Manager) event(key string, ev Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[key]; e != nil {
		ev.Key, ev.Info = key, e.Info
		if ev.State == 0 {
			ev.State = e.State
		}
	}
	m.emitLocked(ev)
}

func (m *Manager) setState(key string, s State, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[key]; e != nil {
		m.setStateLocked(e, s, err)
	}
}

func (m *Manager) setErr(key string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[key]; e != nil {
		e.Err = err.Error()
	}
}

func (m *Manager) reconnected(key string, t Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[key]; e != nil {
		e.Info, e.Index, e.listed = t.Info, t.Index, true
		e.Reconnects++
		m.setStateLocked(e, Running, nil)
	}
}
