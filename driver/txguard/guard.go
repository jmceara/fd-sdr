// Package txguard keeps a transmission inside the limits its operator chose. It wraps a driver.Transmitter:
// transmitting is off until the policy enables it, only frequencies inside the listed bands are accepted,
// the gain and the digital level have ceilings, one transmission has a maximum length, and a dry run builds
// the whole stream without ever touching the radio. A request outside the policy is refused with an error
// that matches driver.ErrTxDenied and has no effect.
//
// The guard limits what the program asks for. It cannot measure what leaves the antenna: the power depends
// on the radio, the gain, any amplifier, and the filter that the operator puts after it. Operating a
// transmitter lawfully remains the operator's responsibility.
package txguard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// Band is an inclusive frequency range in Hz in which transmitting is allowed.
type Band struct{ MinHz, MaxHz int64 }

// Policy is the operator's permission. The zero value allows nothing.
type Policy struct {
	// Enabled is the explicit consent to transmit; false refuses everything, even in a dry run.
	Enabled bool
	// Bands lists where transmitting is allowed; empty allows no frequency.
	Bands []Band
	// OccupiedHz is the widest bandwidth the program will emit around the centre. The centre minus half
	// of it and the centre plus half of it must both lie inside one band. Zero is treated as 1 Hz.
	OccupiedHz int64
	// MaxGainDB is the highest transmit gain SetTxGain accepts. Zero allows only 0 dB or less.
	MaxGainDB float64
	// MaxAmplitude (0..1] is the highest digital magnitude that leaves the guard: louder samples are cut
	// down to it and counted in TxStats.Clamped. It must be above zero.
	MaxAmplitude float64
	// MaxDuration ends a transmission by itself after this long. It must be above zero.
	MaxDuration time.Duration
	// DryRun builds and consumes the stream, applies every check, and never touches the radio.
	DryRun bool
}

// DeniedError says why a request was refused. It matches driver.ErrTxDenied.
type DeniedError struct{ Reason string }

func (e *DeniedError) Error() string { return "sdr: transmission denied: " + e.Reason }

// Is reports a match with driver.ErrTxDenied.
func (e *DeniedError) Is(target error) bool { return target == driver.ErrTxDenied }

func deny(format string, a ...any) error { return &DeniedError{Reason: fmt.Sprintf(format, a...)} }

// Guarded is a driver.Transmitter that enforces a Policy over another one.
type Guarded struct {
	tx driver.Transmitter

	mu      sync.Mutex
	pol     Policy
	center  int64
	centerS bool
	gain    float64
	gainS   bool
	rate    int
	cancel  context.CancelFunc
	done    chan struct{}
	err     error
	running bool

	// dry-run counters
	dSamples, dUnder atomic.Uint64
	clamped          atomic.Uint64
}

// New wraps tx. The policy can be replaced later with SetPolicy.
func New(tx driver.Transmitter, p Policy) *Guarded {
	closed := make(chan struct{})
	close(closed)
	return &Guarded{tx: tx, pol: p, done: closed}
}

// activeLocked reports whether a transmission is still in progress.
func (g *Guarded) activeLocked() bool {
	if !g.running {
		return false
	}
	select {
	case <-g.done:
		g.running = false
		return false
	default:
		return true
	}
}

// SetPolicy replaces the policy. A transmission in progress that the new policy no longer allows is
// stopped at once. Revoking Enabled is the emergency stop.
func (g *Guarded) SetPolicy(p Policy) {
	g.mu.Lock()
	g.pol = p
	stop := g.activeLocked() && g.checkRunLocked() != nil
	g.mu.Unlock()
	if stop {
		_ = g.StopTx()
	}
}

// Policy returns the policy in force.
func (g *Guarded) Policy() Policy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pol
}

// checkRunLocked is the check of the things that can change while transmitting.
func (g *Guarded) checkRunLocked() error {
	if !g.pol.Enabled {
		return deny("transmitting is not enabled")
	}
	return g.checkCenterLocked(g.center)
}

func (g *Guarded) checkCenterLocked(hz int64) error {
	if !g.pol.Enabled {
		return deny("transmitting is not enabled")
	}
	if len(g.pol.Bands) == 0 {
		return deny("no band is allowed")
	}
	half := g.pol.OccupiedHz / 2
	if g.pol.OccupiedHz <= 0 {
		half = 0
	}
	for _, b := range g.pol.Bands {
		if hz-half >= b.MinHz && hz+half <= b.MaxHz {
			return nil
		}
	}
	return deny("%d Hz (occupying %d Hz) is outside the allowed bands", hz, g.pol.OccupiedHz)
}

// TxCapabilities reports the radio's own capabilities.
func (g *Guarded) TxCapabilities() driver.TxCapabilities { return g.tx.TxCapabilities() }

// SetTxCenter refuses a frequency the policy does not allow.
func (g *Guarded) SetTxCenter(hz int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkCenterLocked(hz); err != nil {
		return err
	}
	if g.activeLocked() {
		return fmt.Errorf("sdr: retuning during a transmission is not supported: %w", driver.ErrBusy)
	}
	if !g.pol.DryRun {
		if err := g.tx.SetTxCenter(hz); err != nil {
			return err
		}
	}
	g.center, g.centerS = hz, true
	return nil
}

// SetTxRate passes the rate on to the radio (the dry run only records it).
func (g *Guarded) SetTxRate(rate int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pol.Enabled {
		return deny("transmitting is not enabled")
	}
	if rate <= 0 {
		return deny("sample rate %d is not valid", rate)
	}
	if !g.pol.DryRun {
		if err := g.tx.SetTxRate(rate); err != nil {
			return err
		}
	}
	g.rate = rate
	return nil
}

// SetTxGain refuses a gain above the policy's ceiling.
func (g *Guarded) SetTxGain(db float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pol.Enabled {
		return deny("transmitting is not enabled")
	}
	if math.IsNaN(db) || db > g.pol.MaxGainDB {
		return deny("gain %.1f dB is above the allowed %.1f dB", db, g.pol.MaxGainDB)
	}
	if !g.pol.DryRun {
		if err := g.tx.SetTxGain(db); err != nil {
			return err
		}
	}
	g.gain, g.gainS = db, true
	return nil
}

// SetTxAntenna passes the port on to the radio.
func (g *Guarded) SetTxAntenna(name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pol.Enabled {
		return deny("transmitting is not enabled")
	}
	if g.pol.DryRun {
		return nil
	}
	return g.tx.SetTxAntenna(name)
}

// StartTx checks the whole policy, then starts the transmission. The frequency and the gain must have been
// set through the guard first: the radio's own defaults are never used.
func (g *Guarded) StartTx(ctx context.Context, src driver.TxSource) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.activeLocked() {
		return driver.ErrBusy
	}
	if err := g.checkRunLocked(); err != nil {
		return err
	}
	switch {
	case !g.centerS:
		return deny("the centre frequency was not set through the guard")
	case !g.gainS:
		return deny("the gain was not set through the guard")
	case g.pol.MaxAmplitude <= 0 || g.pol.MaxAmplitude > 1:
		return deny("the amplitude ceiling must be above 0 and at most 1")
	case g.pol.MaxDuration <= 0:
		return deny("the maximum duration must be above zero")
	case src == nil:
		return deny("no samples to transmit")
	}
	g.clamped.Store(0)
	g.dSamples.Store(0)
	g.dUnder.Store(0)
	g.err = nil
	cctx, cancel := context.WithTimeout(ctx, g.pol.MaxDuration)
	cs := &clampSource{src: src, max: float32(g.pol.MaxAmplitude), n: &g.clamped}
	done := make(chan struct{})
	if g.pol.DryRun {
		rate := g.rate
		if rate <= 0 {
			rate = 1
		}
		limit := uint64(g.pol.MaxDuration.Seconds() * float64(rate))
		go g.dry(cctx, cs, limit, done)
	} else {
		if err := g.tx.StartTx(cctx, cs); err != nil {
			cancel()
			return err
		}
		go func() {
			<-g.tx.TxDone()
			g.mu.Lock()
			g.err = g.tx.TxErr()
			g.mu.Unlock()
			cancel()
			close(done)
		}()
	}
	g.cancel, g.done, g.running = cancel, done, true
	return nil
}

// dry consumes the source as fast as it can, without a radio.
func (g *Guarded) dry(ctx context.Context, src driver.TxSource, limit uint64, done chan struct{}) {
	defer close(done)
	buf := make([]complex64, 4096)
	var err error
	for ctx.Err() == nil {
		n, e := src.Fill(buf)
		g.dSamples.Add(uint64(n))
		if n < len(buf) && e == nil {
			g.dUnder.Add(1)
		}
		if e != nil {
			if !errors.Is(e, io.EOF) {
				err = e
			}
			break
		}
		if g.dSamples.Load() >= limit {
			break
		}
	}
	g.mu.Lock()
	g.err = err
	g.mu.Unlock()
}

// StopTx ends the transmission and waits until it is over.
func (g *Guarded) StopTx() error {
	g.mu.Lock()
	cancel, done, dry := g.cancel, g.done, g.pol.DryRun
	g.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	var err error
	if !dry {
		err = g.tx.StopTx()
	}
	<-done
	g.mu.Lock()
	g.running = false
	g.mu.Unlock()
	return err
}

// TxDone is closed when the current transmission has ended (closed already when none ran).
func (g *Guarded) TxDone() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.done
}

// TxErr reports why the last transmission ended; nil for a clean end, a stop or the time limit.
func (g *Guarded) TxErr() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

// TxStats counts the last transmission (a dry run counts the samples it consumed).
func (g *Guarded) TxStats() driver.TxStats {
	g.mu.Lock()
	dry := g.pol.DryRun
	g.mu.Unlock()
	if dry {
		return driver.TxStats{Samples: g.dSamples.Load(), Underflows: g.dUnder.Load(), Clamped: g.clamped.Load()}
	}
	s := g.tx.TxStats()
	s.Clamped = g.clamped.Load()
	return s
}

// clampSource limits the magnitude of what its source supplies and replaces NaN and infinity by silence.
type clampSource struct {
	src driver.TxSource
	max float32
	n   *atomic.Uint64
}

func (c *clampSource) Fill(dst []complex64) (int, error) {
	n, err := c.src.Fill(dst)
	var cut uint64
	for i := 0; i < n; i++ {
		re, im := real(dst[i]), imag(dst[i])
		if isBad(re) || isBad(im) {
			dst[i] = 0
			cut++
			continue
		}
		if m2 := re*re + im*im; m2 > c.max*c.max*1.0001 { // slack for the float32 rounding of a unit phasor
			k := c.max / float32(math.Sqrt(float64(m2)))
			dst[i] = complex(re*k, im*k)
			cut++
		}
	}
	if cut > 0 {
		c.n.Add(cut)
	}
	return n, err
}

func isBad(v float32) bool { return v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 }
