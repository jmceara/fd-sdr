package fake

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"github.com/jmceara/fd-sdr/driver"
)

// TxConfig tunes the fake transmitter.
type TxConfig struct {
	BlockSamples int // complex samples asked from the source at a time (default 4096)
	MaxRecord    int // most samples kept for inspection (default 1<<20)
	FullDuplex   bool
}

// Tx is a software transmitter for tests: it pulls the samples from the source as fast as it can, keeps
// them for inspection and counts every call, so a test can prove that nothing reached it.
type Tx struct {
	cfg TxConfig

	mu      sync.Mutex
	center  int64
	rate    int
	gain    float64
	antenna string
	rec     []complex64
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
	err     error

	calls               atomic.Uint64
	samples, underflows atomic.Uint64
}

// NewTx creates a fake transmitter.
func NewTx(cfg TxConfig) *Tx {
	if cfg.BlockSamples == 0 {
		cfg.BlockSamples = 4096
	}
	if cfg.MaxRecord == 0 {
		cfg.MaxRecord = 1 << 20
	}
	closed := make(chan struct{})
	close(closed)
	return &Tx{cfg: cfg, done: closed, antenna: "TX"}
}

// Calls is how many times any method that configures or drives the radio was called.
func (t *Tx) Calls() uint64 { return t.calls.Load() }

// Settings returns what was set last.
func (t *Tx) Settings() (center int64, rate int, gain float64, antenna string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.center, t.rate, t.gain, t.antenna
}

// Recorded returns a copy of the samples transmitted so far.
func (t *Tx) Recorded() []complex64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]complex64(nil), t.rec...)
}

// TxCapabilities describes a wide, generic radio.
func (t *Tx) TxCapabilities() driver.TxCapabilities {
	return driver.TxCapabilities{FreqMinHz: 1_000_000, FreqMaxHz: 6_000_000_000, RateMin: 100_000, RateMax: 20_000_000,
		GainMinDB: -40, GainMaxDB: 0, Antennas: []string{"TX"}, FullDuplex: t.cfg.FullDuplex}
}

// SetTxCenter records the frequency.
func (t *Tx) SetTxCenter(hz int64) error {
	t.calls.Add(1)
	t.mu.Lock()
	t.center = hz
	t.mu.Unlock()
	return nil
}

// SetTxRate records the rate.
func (t *Tx) SetTxRate(rate int) error {
	t.calls.Add(1)
	t.mu.Lock()
	t.rate = rate
	t.mu.Unlock()
	return nil
}

// SetTxGain records the gain.
func (t *Tx) SetTxGain(db float64) error {
	t.calls.Add(1)
	t.mu.Lock()
	t.gain = db
	t.mu.Unlock()
	return nil
}

// SetTxAntenna records the port.
func (t *Tx) SetTxAntenna(name string) error {
	t.calls.Add(1)
	t.mu.Lock()
	t.antenna = name
	t.mu.Unlock()
	return nil
}

// StartTx starts pulling samples from src.
func (t *Tx) StartTx(ctx context.Context, src driver.TxSource) error {
	t.calls.Add(1)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running {
		return driver.ErrBusy
	}
	cctx, cancel := context.WithCancel(ctx)
	t.cancel, t.done, t.running, t.err = cancel, make(chan struct{}), true, nil
	t.rec = t.rec[:0]
	go t.run(cctx, src, t.done)
	return nil
}

func (t *Tx) run(ctx context.Context, src driver.TxSource, done chan struct{}) {
	defer close(done)
	buf := make([]complex64, t.cfg.BlockSamples)
	var err error
	for ctx.Err() == nil {
		n, e := src.Fill(buf)
		t.samples.Add(uint64(n))
		t.mu.Lock()
		if room := t.cfg.MaxRecord - len(t.rec); room > 0 {
			k := n
			if k > room {
				k = room
			}
			t.rec = append(t.rec, buf[:k]...)
		}
		t.mu.Unlock()
		if n < len(buf) && e == nil {
			t.underflows.Add(1)
		}
		if e != nil {
			if !errors.Is(e, io.EOF) {
				err = e
			}
			break
		}
	}
	t.mu.Lock()
	t.err, t.running = err, false
	t.mu.Unlock()
}

// StopTx ends the transmission and waits for it.
func (t *Tx) StopTx() error {
	t.calls.Add(1)
	t.mu.Lock()
	cancel, done := t.cancel, t.done
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return nil
}

// TxDone is closed when the transmission has ended.
func (t *Tx) TxDone() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done
}

// TxErr reports why the transmission ended.
func (t *Tx) TxErr() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// TxStats counts the samples and underflows.
func (t *Tx) TxStats() driver.TxStats {
	return driver.TxStats{Samples: t.samples.Load(), Underflows: t.underflows.Load()}
}
