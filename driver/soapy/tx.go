package soapy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// txBlockSamples is how many complex samples one writeStream call carries.
const txBlockSamples = 8192

// txDrain is how long a finished transmission waits for the radio to send what it still buffers.
const txDrain = 800 * time.Millisecond

// txTimeoutUs bounds one writeStream call; the loop checks for a stop between calls.
const txTimeoutUs = 100000

var _ driver.Transmitter = (*Device)(nil)

// txState is the transmit side of a Device (guarded by Device.mu, except the atomics).
type txState struct {
	rates      []int
	fmin, fmax float64
	antennas   []string
	fullDuplex bool
	probed     bool

	rate    int
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
	err     atomic.Pointer[error]

	samples, underflows atomic.Uint64
}

// probeTx reads what the module offers for transmitting; called with d.mu held.
func (d *Device) probeTx() {
	if d.tx.probed {
		return
	}
	d.tx.probed = true
	if d.lib.txChannels(d.h) == 0 {
		return // receive only: the ranges below would be the receive ones
	}
	for _, r := range d.lib.txSampleRates(d.h) {
		d.tx.rates = append(d.tx.rates, int(math.Round(r)))
	}
	slices.Sort(d.tx.rates)
	d.tx.fmin, d.tx.fmax = d.lib.txFreqRange(d.h)
	d.tx.antennas = d.lib.txAntennas(d.h)
	d.tx.fullDuplex = d.lib.txFullDuplex(d.h)
}

func (d *Device) txCheck() error {
	if err := d.check(); err != nil {
		return err
	}
	d.probeTx()
	if d.tx.fmax <= 0 {
		return driver.Unavailable("soapy: this device cannot transmit")
	}
	return nil
}

// TxCapabilities reports the transmit side; an empty frequency range means the device cannot transmit.
func (d *Device) TxCapabilities() driver.TxCapabilities {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return driver.TxCapabilities{}
	}
	d.probeTx()
	c := driver.TxCapabilities{FreqMinHz: int64(d.tx.fmin), FreqMaxHz: int64(d.tx.fmax),
		SampleRates: append([]int(nil), d.tx.rates...), Antennas: append([]string(nil), d.tx.antennas...),
		FullDuplex: d.tx.fullDuplex}
	if n := len(d.tx.rates); n > 0 {
		c.RateMin, c.RateMax = d.tx.rates[0], d.tx.rates[n-1]
	}
	return c
}

// SetTxCenter tunes the transmitter.
func (d *Device) SetTxCenter(hz int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.txCheck(); err != nil {
		return err
	}
	if float64(hz) < d.tx.fmin || float64(hz) > d.tx.fmax {
		return fmt.Errorf("soapy: %d Hz outside the transmit range %.0f-%.0f Hz", hz, d.tx.fmin, d.tx.fmax)
	}
	if code := d.lib.txSetFrequency(d.h, float64(hz)); code != 0 {
		return d.codeErr("setFrequency(TX)", code)
	}
	return nil
}

// SetTxRate sets the transmit sample rate; only while not transmitting.
func (d *Device) SetTxRate(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.txCheck(); err != nil {
		return err
	}
	if d.tx.running {
		return fmt.Errorf("%w: stop the transmission before changing the rate", driver.ErrBusy)
	}
	if code := d.lib.txSetSampleRate(d.h, float64(rate)); code != 0 {
		return d.codeErr("setSampleRate(TX)", code)
	}
	d.tx.rate = rate
	return nil
}

// SetTxGain sets the overall transmit gain in dB.
func (d *Device) SetTxGain(db float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.txCheck(); err != nil {
		return err
	}
	if code := d.lib.txSetGain(d.h, db); code != 0 {
		return d.codeErr("setGain(TX)", code)
	}
	return nil
}

// SetTxAntenna selects the transmit port ("BAND1", "BAND2", "TX/RX", "A"...; the module lists its own).
func (d *Device) SetTxAntenna(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.txCheck(); err != nil {
		return err
	}
	if code := d.lib.txSetAntenna(d.h, name); code != 0 {
		return d.codeErr("setAntenna(TX) "+name, code)
	}
	return nil
}

// StartTx sets up and activates a TX stream and starts the writer goroutine.
func (d *Device) StartTx(ctx context.Context, src driver.TxSource) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.txCheck(); err != nil {
		return err
	}
	if d.tx.running {
		return driver.ErrBusy
	}
	if d.started && !d.tx.fullDuplex {
		return fmt.Errorf("%w: this radio cannot receive and transmit at once; stop the receiver first", driver.ErrBusy)
	}
	if d.tx.rate == 0 {
		return errors.New("soapy: set the transmit rate before StartTx")
	}
	st, msg := d.lib.txSetupStream(d.h)
	if st == 0 {
		return fmt.Errorf("soapy: setupStream(TX): %s", msg)
	}
	w := d.lib.newWriter(d.h, st)
	if code := d.lib.activate(d.h, st); code != 0 {
		d.lib.closeStream(d.h, st)
		return d.codeErr("activateStream(TX)", code)
	}
	d.tx.samples.Store(0)
	d.tx.underflows.Store(0)
	d.tx.err.Store(nil)
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	d.tx.cancel, d.tx.done, d.tx.running = cancel, done, true
	go d.txRun(cctx, src, w, st, done)
	return nil
}

func (d *Device) txRun(ctx context.Context, src driver.TxSource, w writer, st uintptr, done chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	buf := make([]complex64, txBlockSamples)
	var runErr error
	ended := false
loop:
	for ctx.Err() == nil && !ended {
		n, e := src.Fill(buf)
		if e != nil {
			ended = true
			if !errors.Is(e, io.EOF) {
				runErr = e
			}
		} else if n < len(buf) {
			d.tx.underflows.Add(1)
			clear(buf[n:])
			n = len(buf) // the rest of the block goes out as silence
		}
		for off := 0; off < n && ctx.Err() == nil; {
			flags := int32(0)
			if ended && off+len(buf[off:n]) == n {
				flags = flagEndBurst
			}
			k := d.tx.write(w, buf[off:n], flags)
			switch {
			case k > 0:
				d.tx.samples.Add(uint64(k))
				off += int(k)
			case k == errTimeout || k == 0:
				// try again; the loop checks the context
			case k == errUnderflow:
				d.tx.underflows.Add(1)
			default:
				runErr = fmt.Errorf("%w: writeStream returned %d (%s)", driver.ErrLost, k, errName(k))
				break loop
			}
		}
	}
	if ended && runErr == nil && ctx.Err() == nil {
		// The radio still holds the last samples in its FIFOs (hundreds of ms on a USB radio); deactivating now
		// would cut the end of the message. A stop or a cancel skips the wait.
		select {
		case <-ctx.Done():
		case <-time.After(txDrain):
		}
	}
	d.lib.deactivate(d.h, st)
	d.lib.closeStream(d.h, st)
	if runErr != nil {
		d.tx.err.Store(&runErr)
	}
	d.mu.Lock()
	d.tx.running = false
	d.mu.Unlock()
	close(done)
}

func (t *txState) write(w writer, b []complex64, flags int32) int32 {
	return w.write(b, flags, txTimeoutUs)
}

// StopTx ends the transmission, waits for the stream to close and puts the transmit gain back to zero.
func (d *Device) StopTx() error {
	d.mu.Lock()
	cancel, done := d.tx.cancel, d.tx.done
	d.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	<-done
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	if code := d.lib.txSetGain(d.h, 0); code != 0 {
		return d.codeErr("setGain(TX) to 0", code)
	}
	return nil
}

// TxDone is closed when the transmission has ended (nil before the first one).
func (d *Device) TxDone() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tx.done == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return d.tx.done
}

// TxErr reports why the last transmission ended; nil for a clean end or a stop.
func (d *Device) TxErr() error {
	if p := d.tx.err.Load(); p != nil {
		return *p
	}
	return nil
}

// TxStats counts the samples written and the underflows of the last transmission.
func (d *Device) TxStats() driver.TxStats {
	return driver.TxStats{Samples: d.tx.samples.Load(), Underflows: d.tx.underflows.Load()}
}
