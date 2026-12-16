package registry

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/remote"
)

// sustainShare is the part of the nominal rate a link must carry to count as sustaining the stream.
const sustainShare = 0.9

// Report is what a probe learnt about a receiver.
type Report struct {
	URL      string // the address, credentials masked
	Driver   string
	Info     driver.Info
	Caps     driver.Capabilities
	Rate     int           // the stream it would deliver
	Format   driver.Format // its sample format
	SpanHz   int           // the band it can show at Rate
	NeedMbps float64       // network traffic of that stream
	// Measured is true when the stream was received for a while: MeasuredMbps is then what arrived and
	// Sustains whether that reaches 90 % of NeedMbps.
	Measured     bool
	MeasuredMbps float64
	Sustains     bool
	ReadOnly     bool // another client controls the receiver (SpyServer)
}

// ProbeOptions configure Probe.
type ProbeOptions struct {
	OpenOptions
	// Measure streams for this long to measure the link (0: only connect and read the capabilities).
	// The measurement starts at the first block, so the server's start-up is not counted.
	Measure time.Duration
	// Now is the clock (tests); default time.Now.
	Now func() time.Time
}

// Probe opens s, reads what the receiver offers, optionally measures the link, and closes it again.
// ctx bounds the whole probe: a stream that stops early is reported with what arrived so far.
func (r *Registry) Probe(ctx context.Context, s string, o ProbeOptions) (Report, error) {
	u, err := remote.Parse(s)
	if err != nil {
		return Report{}, err
	}
	dev, err := r.OpenURL(ctx, u, o.OpenOptions)
	if err != nil {
		return Report{}, err
	}
	defer dev.Close()
	rep := Report{URL: u.String(), Driver: u.Driver, Info: dev.Info(), Caps: dev.Capabilities()}
	rep.Info.ID, rep.Info.Name, rep.Info.Serial = remote.Mask(rep.Info.ID), remote.Mask(rep.Info.Name), remote.Mask(rep.Info.Serial)
	rep.Rate = o.Rate
	if rr, ok := dev.(interface{ Rate() int }); ok {
		rep.Rate = rr.Rate()
	}
	if rep.Rate == 0 {
		rep.Rate = remote.DefaultRate
	}
	rep.Format = driver.FormatCU8
	if len(rep.Caps.Formats) > 0 {
		rep.Format = rep.Caps.Formats[0]
	}
	rep.SpanHz = remote.SpanHz(rep.Rate, rep.Caps)
	rep.NeedMbps = remote.Mbps(rep.Rate, rep.Format)
	if ro, ok := dev.(interface{ ReadOnly() bool }); ok {
		rep.ReadOnly = ro.ReadOnly()
	}
	if o.Measure <= 0 {
		return rep, nil
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	m := &meter{now: o.Now, span: o.Measure, done: make(chan struct{})}
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := dev.Start(sctx, m); err != nil {
		return rep, remote.MaskError(err)
	}
	var stopped <-chan struct{}
	if dn, ok := dev.(interface{ Done() <-chan struct{} }); ok {
		stopped = dn.Done()
	}
	select {
	case <-m.done:
	case <-ctx.Done():
	case <-stopped:
	}
	bytes, elapsed := m.result()
	if elapsed > 0 {
		rep.Measured = true
		rep.MeasuredMbps = float64(bytes) * 8 / elapsed.Seconds() / 1e6
		rep.Sustains = rep.MeasuredMbps >= sustainShare*rep.NeedMbps
		return rep, nil
	}
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		rep.Measured = true // nothing arrived in time: the link carries nothing
	}
	return rep, nil
}

// meter is the probe's sink: it counts the bytes after the first block until span has passed.
type meter struct {
	now  func() time.Time
	span time.Duration
	done chan struct{}

	mu       sync.Mutex
	t0, last time.Time
	bytes    int64
	finished bool
}

// Push counts one block; it never blocks.
func (m *meter) Push(b *driver.Block) {
	n := len(b.Samples)
	b.Release()
	t := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.finished {
		return
	}
	if m.t0.IsZero() {
		m.t0, m.last = t, t // the first block may hold what the server buffered: only a start mark
		return
	}
	m.bytes += int64(n)
	m.last = t
	if t.Sub(m.t0) >= m.span {
		m.finished = true
		close(m.done)
	}
}

func (m *meter) result() (int64, time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finished = true
	if m.t0.IsZero() {
		return 0, 0
	}
	return m.bytes, m.last.Sub(m.t0)
}
