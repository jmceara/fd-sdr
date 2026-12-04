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
//
// Large banks (N ≥ 4096) prune the forward FFT: the block is split into
// splitCols decimated columns (sample n goes to column n mod 16), each column
// gets its own N/16-point FFT — small enough to stay in the first-level
// cache, where the whole N-point FFT streamed through memory — and only the
// M bins of each channel are combined from the column spectra, X[k] =
// Σ_c e^(−j2π·c·k/N)·Z_c[k mod N/16] (one radix-16 decimation-in-time step,
// computed for the bins in use). The full spectrum (Bins) is completed on
// demand. Same transform as the full FFT, so the output differs by rounding
// only.
package channelizer

import (
	"cmp"
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/fft"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// splitCols is the number of columns of a pruned bank, and splitMin the
// smallest FFT size that uses one.
const (
	splitCols = 16
	splitMin  = 4096
	colPad    = 8 // complex samples (64 bytes) between columns
)

// Bank is one filter bank (one per input stream). Process, Reset, Bins and
// Hops belong to one goroutine; AddChannel, RemoveChannel and Channels may be
// called from any goroutine.
type Bank struct {
	cfg Config
	fwd *fft.Plan // N
	inv *fft.Plan // M, shared by the channels (they run one after the other)

	input []complex64 // [Overlap previous | Hop new] (full FFT only)
	fill  int         // new samples in the block
	bins  []complex64 // forward FFT of the last block
	chBuf []complex64 // M: one channel at a time
	hops  uint64

	momentShare int // ProcessCU8 measures the moments on 1/momentShare of each call (≤ 1: all)

	// Pruned FFT (split > 0): colIn holds the block column by column (column
	// c, row r = block sample c + split·r, at c·colStride + r), colZ the
	// column spectra of the last block (same layout); Bins fills bins from
	// them when asked. The stride is padded past colN so the 16 columns do
	// not fall in the same cache sets (a power-of-two stride thrashes them).
	split, colN, colShift int
	colStride             int
	colPlan               *fft.Plan // colN points
	colIn, colZ           []complex64
	binsHop               uint64         // hops+1 of the block in bins (0 = none)
	binTw                 []complex64    // Bins: e^(−j2π·c·k2/N), column-major
	binBuf                [2][]complex64 // Bins: one radix-16 step
	binW, ones            []complex64    // BinsRange: e^(−j2π·k/N) for every k, and ones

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
		bins:      make([]complex64, cfg.FFTSize),
		chBuf:     make([]complex64, cfg.ChannelSize),
		responses: map[filterKey]*response{},
	}
	if cfg.FFTSize >= splitMin && cfg.Overlap%splitCols == 0 {
		b.split, b.colN = splitCols, cfg.FFTSize/splitCols
		b.colShift = int(math.Log2(splitCols))
		if b.colPlan, err = fft.NewPlan(b.colN); err != nil {
			return nil, ErrConfig
		}
		b.colStride = b.colN + colPad
		b.colIn = make([]complex64, splitCols*b.colStride)
		b.colZ = make([]complex64, splitCols*b.colStride)
	} else {
		b.input = make([]complex64, cfg.FFTSize)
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
	c := newChannel(b.cfg, spec, resp, sink, b.split)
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

// BinsRange writes bins k0…k0+len(dst)−1 (mod N) of the last block's forward
// FFT into dst: the values Bins would hold there. A pruned bank computes only
// those bins (simd.Horner over the column spectra, 16 multiply-adds a bin),
// so a caller that needs a few bands of the spectrum — discovery reads about a
// quarter of it — pays for them alone. Its tables are allocated on the first
// call. Call it on the Process goroutine.
func (b *Bank) BinsRange(dst []complex64, k0 int) {
	n := b.cfg.FFTSize
	if b.split == 0 {
		for i := range dst {
			dst[i] = b.bins[((k0+i)%n+n)%n]
		}
		return
	}
	if b.binW == nil {
		b.binW = make([]complex64, n)
		for k := range b.binW {
			b.binW[k] = twiddle(k, n)
		}
		b.ones = make([]complex64, b.colN)
		for i := range b.ones {
			b.ones[i] = 1
		}
	}
	for len(dst) > 0 {
		k := ((k0 % n) + n) % n
		r := k % b.colN
		m := min(len(dst), n-k, b.colN-r)
		simd.Horner(dst[:m], b.colZ[r:], b.colStride, b.split, b.binW[k:k+m], b.ones[:m])
		dst, k0 = dst[m:], k0+m
	}
}

// Band is a run of N consecutive bins of the forward FFT from bin K0
// (BinsBands).
type Band struct{ K0, N int }

// BinsBands writes bins[x.K0 : x.K0+x.N] for every band x, the values
// BinsRange gives (0 ≤ K0, K0+N ≤ FFTSize, len(bins) = FFTSize). A pruned
// bank visits the bands by their row in the column spectra, so bands that read
// the same cache lines follow each other: active-frequency discovery's ~200
// bands cost about half what they cost in frequency order. To keep that order
// it sorts bands in place (once: an already sorted slice is only checked).
// Call it on the Process goroutine.
func (b *Bank) BinsBands(bins []complex64, bands []Band) {
	if b.split > 0 {
		cn := b.colN
		byRow := func(x, y Band) int { return cmp.Compare(x.K0%cn, y.K0%cn) }
		if !slices.IsSortedFunc(bands, byRow) {
			slices.SortFunc(bands, byRow)
		}
	}
	for _, x := range bands {
		b.BinsRange(bins[x.K0:x.K0+x.N], x.K0)
	}
}

// Bins returns the N-point FFT of the last block (unnormalised, DC at index 0,
// rectangular window). Valid on the Process goroutine until the next hop, e.g.
// inside a Sink — for spectral noise-floor estimates around a channel. A
// pruned bank completes the spectrum on the first call after each hop
// (N/16 sixteen-point FFTs) and allocates its tables on the first call.
func (b *Bank) Bins() []complex64 {
	if b.split > 0 && b.binsHop != b.hops+1 {
		b.fullBins()
		b.binsHop = b.hops + 1
	}
	return b.bins
}

// fullBins runs the radix-16 step of the pruned FFT for every bin, in tiles
// of 16 consecutive column bins: gather the tile (times the twiddles), one
// 16-point DFT per bin across the columns (dft16, all sixteen at once), and
// write sixteen output rows. The strided reads and writes (one column or one
// output row apart, a power of two) stay within a few cache lines per tile.
func (b *Bank) fullBins() {
	const t = splitCols
	n, cn, cs := b.cfg.FFTSize, b.colN, b.colStride
	if b.binTw == nil {
		b.binTw = make([]complex64, n) // binTw[k2·16+c] = e^(−j2π·c·k2/N)
		for k2 := range cn {
			for c := range splitCols {
				b.binTw[k2*splitCols+c] = twiddle(c*k2, n)
			}
		}
		b.binBuf = [2][]complex64{make([]complex64, t*splitCols), make([]complex64, t*splitCols)}
	}
	y, x := b.binBuf[0], b.binBuf[1] // y[c·16+j]: column c, bin k0+j
	for k0 := 0; k0 < cn; k0 += t {
		tw := b.binTw[k0*splitCols : (k0+t)*splitCols]
		for c := range splitCols {
			yc := y[c*t : (c+1)*t]
			for j, v := range b.colZ[c*cs+k0 : c*cs+k0+t] {
				w := tw[j*splitCols+c] // spelled out: see scale
				yc[j] = complex(real(v)*real(w)-imag(v)*imag(w), real(v)*imag(w)+imag(v)*real(w))
			}
		}
		dft16(x, y)
		for k1 := range splitCols {
			copy(b.bins[cn*k1+k0:cn*k1+k0+t], x[k1*t:(k1+1)*t])
		}
	}
}

// dft16 writes X[k·16+j] = Σ_c y[c·16+j]·e^(−j2π·c·k/16) for the sixteen
// lanes j, as two radix-4 passes (c = 4·c1+c2, k = k1+4·k2) with the
// twiddles e^(−j2π·c2·k1/16) between them, in float32 (see scale). y is
// overwritten.
func dft16(x, y []complex64) {
	const l = 16
	x, y = x[:256], y[:256]
	// Pass 1: for each c2, the 4-point DFT over c1 into y[(4·c2+k1)·16+j].
	for c2 := range 4 {
		r0, r1, r2, r3 := y[c2*l:c2*l+l], y[(4+c2)*l:(4+c2)*l+l], y[(8+c2)*l:(8+c2)*l+l], y[(12+c2)*l:(12+c2)*l+l]
		o := x[4*c2*l : 4*c2*l+4*l]
		for j := range l {
			a, b, c, d := r0[j], r1[j], r2[j], r3[j]
			s0, s1 := a+c, a-c
			s2, s3 := b+d, b-d
			o[j] = s0 + s2
			o[l+j] = complex(real(s1)+imag(s3), imag(s1)-real(s3)) // s1 − j·s3
			o[2*l+j] = s0 - s2
			o[3*l+j] = complex(real(s1)-imag(s3), imag(s1)+real(s3)) // s1 + j·s3
		}
	}
	// Twiddles e^(−j2π·c2·k1/16) on x[(4·c2+k1)·16+j].
	for c2 := 1; c2 < 4; c2++ {
		for k1 := 1; k1 < 4; k1++ {
			w := dft16Tw[c2*k1]
			wr, wi := real(w), imag(w)
			r := x[(4*c2+k1)*l : (4*c2+k1)*l+l]
			for j, v := range r {
				r[j] = complex(real(v)*wr-imag(v)*wi, real(v)*wi+imag(v)*wr)
			}
		}
	}
	// Pass 2: for each k1, the 4-point DFT over c2 into X[(k1+4·k2)·16+j].
	for k1 := range 4 {
		r0, r1, r2, r3 := x[k1*l:k1*l+l], x[(4+k1)*l:(4+k1)*l+l], x[(8+k1)*l:(8+k1)*l+l], x[(12+k1)*l:(12+k1)*l+l]
		o0, o1, o2, o3 := y[k1*l:k1*l+l], y[(k1+4)*l:(k1+4)*l+l], y[(k1+8)*l:(k1+8)*l+l], y[(k1+12)*l:(k1+12)*l+l]
		for j := range l {
			a, b, c, d := r0[j], r1[j], r2[j], r3[j]
			s0, s1 := a+c, a-c
			s2, s3 := b+d, b-d
			o0[j] = s0 + s2
			o1[j] = complex(real(s1)+imag(s3), imag(s1)-real(s3))
			o2[j] = s0 - s2
			o3[j] = complex(real(s1)-imag(s3), imag(s1)+real(s3))
		}
	}
	copy(x, y)
}

// dft16Tw holds e^(−j2π·m/16) for m < 16.
var dft16Tw = func() (t [16]complex64) {
	for m := range t {
		t[m] = twiddle(m, 16)
	}
	return t
}()

// twiddle returns e^(−j2π·k/n).
func twiddle(k, n int) complex64 {
	s, c := math.Sincos(-2 * math.Pi * float64((k%n+n)%n) / float64(n))
	return complex(float32(c), float32(s))
}

// Reset clears the history and restarts every channel's phase (a new stream,
// e.g. after a retune). Call it on the Process goroutine.
func (b *Bank) Reset() {
	clear(b.input)
	clear(b.colIn)
	b.fill = 0
	for _, c := range *b.channels.Load() {
		c.reset(b.cfg)
	}
}

// Process consumes in (any length). Each time Hop new samples are complete it
// runs the forward FFT and every channel, calling the channel sinks. It
// allocates nothing.
func (b *Bank) Process(in []complex64) {
	ov, hop := b.cfg.Overlap, b.cfg.Hop()
	for len(in) > 0 {
		var n int
		if b.split > 0 {
			n = min(len(in), hop-b.fill)
			b.scatter(in[:n])
		} else {
			n = copy(b.input[ov+b.fill:], in)
		}
		b.fill += n
		in = in[n:]
		if b.fill == hop {
			b.hop()
		}
	}
}

// SetMomentShare makes ProcessCU8 measure the byte moments on the first
// 1/share of the samples of each call only (at least 64) and scale them to
// the whole call: means and covariances of a stationary stream are kept, for
// a fifth less conversion work on the rest. share ≤ 1 (the default) measures
// every sample, exactly.
func (b *Bank) SetMomentShare(share int) { b.momentShare = share }

// ProcessCU8 is Process for interleaved offset-binary bytes (RTL-SDR),
// converted on the way in through the affine map k of simd.CU8Affine (a DC
// and I/Q correction, see dsp.IQCorrector.CU8Map). A pruned bank converts
// straight into its columns (simd.CU8AffineCols: no separate transpose pass).
// It returns the byte moments of src, for dsp.IQCorrector.ObserveCU8
// (estimated from part of src after SetMomentShare).
func (b *Bank) ProcessCU8(src []byte, k [5]float32) (m [5]float64) {
	ov, hop := b.cfg.Overlap, b.cfg.Hop()
	src = src[:len(src)&^1]
	total := len(src) / 2
	measure := total
	if b.momentShare > 1 {
		measure = min(total, max(64, (total/b.momentShare+63)&^63))
	}
	for done := 0; len(src) > 0; {
		n := min(len(src)/2, hop-b.fill)
		if done < measure {
			n = min(n, measure-done)
		}
		var t [5]float64
		switch {
		case done >= measure && b.split > 0:
			simd.CU8AffineColsNoMoments(b.colIn, b.colStride, ov+b.fill, src[:2*n], k)
		case b.split > 0:
			t = simd.CU8AffineCols(b.colIn, b.colStride, ov+b.fill, src[:2*n], k)
		default:
			t = simd.CU8Affine(b.input[ov+b.fill:ov+b.fill+n], src[:2*n], k)
		}
		if done < measure {
			for j := range m {
				m[j] += t[j]
			}
		}
		done += n
		b.fill += n
		src = src[2*n:]
		if b.fill == hop {
			b.hop()
		}
	}
	if measure < total {
		f := float64(total) / float64(measure)
		for j := range m {
			m[j] *= f
		}
	}
	return m
}

// scatter writes in to the columns from block sample Overlap+fill on: whole
// tiles of four rows (64 samples, four consecutive values per column) while
// the position is on a row boundary, sample by sample otherwise.
func (b *Bank) scatter(in []complex64) {
	p, mask, sh, cs := b.cfg.Overlap+b.fill, b.split-1, b.colShift, b.colStride
	col := b.colIn
	if b.split == splitCols {
		for len(in) >= 4*splitCols && p&mask == 0 {
			t := in[:4*splitCols]
			r := p >> sh
			for c := range splitCols {
				d := col[c*cs+r : c*cs+r+4]
				d[0], d[1], d[2], d[3] = t[c], t[c+splitCols], t[c+2*splitCols], t[c+3*splitCols]
			}
			in, p = in[4*splitCols:], p+4*splitCols
		}
	}
	for i, x := range in {
		q := p + i
		col[(q&mask)*cs+q>>sh] = x
	}
}

func (b *Bank) hop() {
	if b.split > 0 {
		cn, cs, keep, step := b.colN, b.colStride, b.cfg.Overlap/b.split, b.cfg.Hop()/b.split
		for c := range b.split {
			col := b.colIn[c*cs : c*cs+cn]
			b.colPlan.Forward(b.colZ[c*cs:c*cs+cn], col)
			copy(col[:keep], col[step:step+keep])
		}
	} else {
		b.fwd.Forward(b.bins, b.input)
		copy(b.input, b.input[b.cfg.Hop():])
	}
	b.fill = 0
	for _, c := range *b.channels.Load() {
		if !c.removed.Load() {
			c.run(b)
		}
	}
	b.hops++
}
