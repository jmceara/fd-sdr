// Package channelizer is the fast-convolution (overlap-save) filter bank of the
// airband receiver. One forward FFT of size N runs every
// Hop input samples and is shared by every channel; each channel multiplies the
// M bins around its centre by its filter response, runs an M-point inverse FFT
// and keeps the valid Hop/D samples: complex baseband at M·fs/N (2.048 MS/s,
// N 16384, M 128 → 16 000 S/s exactly). The offset between the channel centre
// and its bin is removed by a residual NCO at the channel rate.
//
// Cost per input sample ≈ (N-point FFT)/Hop + C·(M-point IFFT)/Hop, instead of
// C full-rate mixers and decimating FIRs. Channels can be added and removed
// from any goroutine while the bank runs; Process allocates nothing.
package channelizer

import (
	"sync"
	"sync/atomic"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/fft"
)

// Bank is one filter bank (one per input stream). Process, Reset, Bins and
// Hops belong to one goroutine; AddChannel, RemoveChannel and Channels may be
// called from any goroutine.
type Bank struct {
	cfg Config
	fwd *fft.Plan // N
	inv *fft.Plan // M, shared by the channels (they run one after the other)

	input []complex64 // [Overlap previous | Hop new]
	fill  int         // new samples in input
	bins  []complex64 // forward FFT of the last block
	chBuf []complex64 // M: one channel at a time
	hops  uint64

	mu        sync.Mutex // serialises writers of channels and responses
	channels  atomic.Pointer[[]*Channel]
	responses map[filterKey]*response
}

// New returns a bank for cfg (see Config for the defaults).
func New(cfg Config) (*Bank, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	fwd, err := fft.NewPlan(cfg.FFTSize)
	if err != nil {
		return nil, ErrConfig
	}
	inv, err := fft.NewPlan(cfg.ChannelSize)
	if err != nil {
		return nil, ErrConfig
	}
	b := &Bank{
		cfg:       cfg,
		fwd:       fwd,
		inv:       inv,
		input:     make([]complex64, cfg.FFTSize),
		bins:      make([]complex64, cfg.FFTSize),
		chBuf:     make([]complex64, cfg.ChannelSize),
		responses: map[filterKey]*response{},
	}
	empty := []*Channel{}
	b.channels.Store(&empty)
	return b, nil
}

// Config returns the bank configuration with defaults filled in.
func (b *Bank) Config() Config { return b.cfg }

// AddChannel designs (or reuses) the channel filter and adds the channel; it
// takes part from the next hop on. sink may be nil. Safe while Process runs;
// it allocates (never call it per block).
func (b *Bank) AddChannel(spec ChannelSpec, sink Sink) (*Channel, error) {
	spec, err := spec.normalized(b.cfg)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	key := filterKey{spec.PassbandHz, spec.StopbandHz, spec.AttenuationDB}
	resp := b.responses[key]
	if resp == nil {
		if resp, err = newResponse(b.cfg, spec); err != nil {
			return nil, err
		}
		b.responses[key] = resp
	}
	c := newChannel(b.cfg, spec, resp, sink)
	old := *b.channels.Load()
	next := make([]*Channel, len(old), len(old)+1)
	copy(next, old)
	next = append(next, c)
	b.channels.Store(&next)
	return c, nil
}

// RemoveChannel removes c; it reports false when c is not in the bank. Safe
// while Process runs: a hop already in progress may still deliver to c's sink
// once, no later hop does.
func (b *Bank) RemoveChannel(c *Channel) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	old := *b.channels.Load()
	for i, x := range old {
		if x != c {
			continue
		}
		c.removed.Store(true)
		next := make([]*Channel, 0, len(old)-1)
		next = append(next, old[:i]...)
		next = append(next, old[i+1:]...)
		b.channels.Store(&next)
		return true
	}
	return false
}

// Channels returns a snapshot of the current channels (do not modify it).
func (b *Bank) Channels() []*Channel { return *b.channels.Load() }

// Hops returns the number of FFT blocks processed so far.
func (b *Bank) Hops() uint64 { return b.hops }

// Bins returns the N-point FFT of the last block (unnormalised, DC at index 0,
// rectangular window). Valid on the Process goroutine until the next hop, e.g.
// inside a Sink — for spectral noise-floor estimates around a channel.
func (b *Bank) Bins() []complex64 { return b.bins }

// Reset clears the history and restarts every channel's phase (a new stream,
// e.g. after a retune). Call it on the Process goroutine.
func (b *Bank) Reset() {
	clear(b.input)
	b.fill = 0
	for _, c := range *b.channels.Load() {
		c.reset(b.cfg)
	}
}

// Process consumes in (any length). Each time Hop new samples are complete it
// runs the forward FFT and every channel, calling the channel sinks. It
// allocates nothing.
func (b *Bank) Process(in []complex64) {
	ov := b.cfg.Overlap
	for len(in) > 0 {
		n := copy(b.input[ov+b.fill:], in)
		b.fill += n
		in = in[n:]
		if b.fill == b.cfg.Hop() {
			b.hop()
		}
	}
}

func (b *Bank) hop() {
	b.fwd.Forward(b.bins, b.input)
	copy(b.input, b.input[b.cfg.Hop():])
	b.fill = 0
	for _, c := range *b.channels.Load() {
		if !c.removed.Load() {
			c.run(b)
		}
	}
	b.hops++
}
