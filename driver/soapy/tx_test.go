package soapy

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

type txSrc struct{ left int }

func (s *txSrc) Fill(dst []complex64) (int, error) {
	n := min(len(dst), s.left)
	for i := 0; i < n; i++ {
		dst[i] = complex(0.5, 0)
	}
	s.left -= n
	if s.left == 0 {
		return n, io.EOF
	}
	return n, nil
}

type endless struct{}

func (endless) Fill(dst []complex64) (int, error) {
	for i := range dst {
		dst[i] = 0.1
	}
	return len(dst), nil
}

func openTx(t *testing.T, m *mockLib) *Device {
	t.Helper()
	d, err := openWith(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func waitTx(t *testing.T, d *Device) {
	t.Helper()
	select {
	case <-d.TxDone():
	case <-time.After(5 * time.Second):
		t.Fatal("transmission did not end")
	}
}

func TestTxCapabilitiesAndSetters(t *testing.T) {
	m := newMock()
	d := openTx(t, m)
	c := d.TxCapabilities()
	if c.FreqMinHz != 1_000_000 || c.FreqMaxHz != 3_500_000_000 || !slices.Equal(c.SampleRates, []int{1e6, 2e6, 4e6}) ||
		c.RateMin != 1e6 || c.RateMax != 4e6 || !slices.Equal(c.Antennas, []string{"BAND1", "BAND2"}) {
		t.Fatalf("%+v", c)
	}
	m.reset()
	for _, err := range []error{d.SetTxRate(2e6), d.SetTxCenter(7_040_000), d.SetTxGain(10), d.SetTxAntenna("BAND1")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := m.log(); !slices.Equal(got, []string{"txrate 2000000", "txfreq 7040000", "txgain 10.0", "txantenna BAND1"}) {
		t.Fatalf("calls %v", got)
	}
	if err := d.SetTxCenter(1_000); err == nil {
		t.Error("a frequency below the transmit range was accepted")
	}
}

func TestTxOnAReceiveOnlyDevice(t *testing.T) {
	m := newMock()
	m.noTx = true
	d := openTx(t, m)
	if err := d.SetTxCenter(7_040_000); !errors.Is(err, driver.ErrUnavailable) {
		t.Errorf("got %v", err)
	}
	if err := d.StartTx(context.Background(), endless{}); !errors.Is(err, driver.ErrUnavailable) {
		t.Errorf("got %v", err)
	}
	if c := d.TxCapabilities(); c.FreqMaxHz != 0 {
		t.Errorf("%+v", c)
	}
}

func TestTxWritesEverythingAndEndsTheBurst(t *testing.T) {
	m := newMock()
	d := openTx(t, m)
	_ = d.SetTxRate(2e6)
	if err := d.StartTx(context.Background(), &txSrc{left: 20_000}); err != nil {
		t.Fatal(err)
	}
	waitTx(t, d)
	if err := d.TxErr(); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	n, eb := len(m.written), m.endBursts
	m.mu.Unlock()
	if n != 20_000 || eb < 1 {
		t.Errorf("written %d samples, end bursts %d", n, eb)
	}
	if s := d.TxStats(); s.Samples != 20_000 {
		t.Errorf("%+v", s)
	}
	log := m.log()
	for _, want := range []string{"txsetup", "deactivate", "closestream"} {
		if !slices.Contains(log, want) {
			t.Errorf("%q missing in %v", want, log)
		}
	}
}

func TestTxNeedsARateAndRefusesASecondStart(t *testing.T) {
	m := newMock()
	d := openTx(t, m)
	if err := d.StartTx(context.Background(), endless{}); err == nil {
		t.Fatal("started without a rate")
	}
	_ = d.SetTxRate(2e6)
	if err := d.StartTx(context.Background(), endless{}); err != nil {
		t.Fatal(err)
	}
	if err := d.StartTx(context.Background(), endless{}); !errors.Is(err, driver.ErrBusy) {
		t.Errorf("second start: %v", err)
	}
	if err := d.SetTxRate(1e6); !errors.Is(err, driver.ErrBusy) {
		t.Errorf("rate change: %v", err)
	}
	m.reset()
	if err := d.StopTx(); err != nil {
		t.Fatal(err)
	}
	waitTx(t, d)
	if log := m.log(); log[len(log)-1] != "txgain 0.0" {
		t.Errorf("the gain was not put back to zero after the stop: %v", log)
	}
	if err := d.StopTx(); err != nil {
		t.Errorf("a second stop: %v", err)
	}
}

func TestTxHalfDuplexTakesTurnsWithTheReceiver(t *testing.T) {
	m := newMock()
	d := openTx(t, m)
	_ = d.SetCenter(100_000_000)
	if err := d.Start(context.Background(), releaseSink{}); err != nil {
		t.Fatal(err)
	}
	m.reset()
	if err := errors.Join(d.SetTxRate(2e6), d.SetTxCenter(7_040_000), d.SetTxGain(10)); err != nil {
		t.Fatal(err)
	}
	if log := m.log(); slices.ContainsFunc(log, func(c string) bool { return strings.HasPrefix(c, "tx") && c != "txrange" }) {
		t.Errorf("the transmitter was set under the receiver: %v", log)
	}
	if err := d.StartTx(context.Background(), endless{}); err != nil {
		t.Fatal(err)
	}
	log := m.log()
	order := []string{"deactivate", "txrate 2000000", "txfreq 7040000", "txgain 10.0", "txsetup", "activate"}
	at := -1
	for _, want := range order {
		next := slices.Index(log[at+1:], want)
		if next < 0 {
			t.Fatalf("no %q after call %d: %v", want, at, log)
		}
		at += next + 1
	}
	// The receiver may ask for another frequency, but it must not move the transmission.
	m.reset()
	if err := d.SetCenter(101_000_000); err != nil {
		t.Fatal(err)
	}
	if err := d.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 20}); !errors.Is(err, driver.ErrBusy) {
		t.Errorf("gain of the receiver while it transmits: %v", err)
	}
	if log := m.log(); len(log) != 0 {
		t.Errorf("the radio was changed while it transmitted: %v", log)
	}
	if err := d.StopTx(); err != nil {
		t.Fatal(err)
	}
	log = m.log()
	silent, back := slices.Index(log, "txgain 0.0"), slices.Index(log, "activate")
	if silent < 0 || back < silent || !slices.ContainsFunc(log, func(c string) bool { return strings.Contains(c, "101000000") }) {
		t.Errorf("the receiver did not return, silent and to its new frequency: %v", log)
	}
	if err := d.Err(); err != nil {
		t.Error(err)
	}
}

// A library that takes everything at once has sent nothing yet: the end waits for the time that the samples take.
func TestTxWaitsForItsLastSample(t *testing.T) {
	d := openTx(t, newMock())
	_ = d.SetTxRate(100_000)
	began := time.Now()
	if err := d.StartTx(context.Background(), &txSrc{left: 100_000}); err != nil {
		t.Fatal(err)
	}
	waitTx(t, d)
	if took := time.Since(began); took < time.Second+txDrain {
		t.Errorf("1 s of samples ended after %v", took)
	}
}

func TestTxWriteErrorEndsWithErrLost(t *testing.T) {
	m := newMock()
	m.writeFail = errStream
	d := openTx(t, m)
	_ = d.SetTxRate(2e6)
	if err := d.StartTx(context.Background(), endless{}); err != nil {
		t.Fatal(err)
	}
	waitTx(t, d)
	if err := d.TxErr(); !errors.Is(err, driver.ErrLost) {
		t.Errorf("got %v", err)
	}
}

func TestTxSetupFailureLeavesNothingRunning(t *testing.T) {
	m := newMock()
	m.txSetupErr = "no tx stream"
	d := openTx(t, m)
	_ = d.SetTxRate(2e6)
	if err := d.StartTx(context.Background(), endless{}); err == nil {
		t.Fatal("expected an error")
	}
	m.txSetupErr = ""
	if err := d.StartTx(context.Background(), endless{}); err != nil {
		t.Errorf("a new start after the failure: %v", err)
	}
}

func TestCloseStopsATransmission(t *testing.T) {
	m := newMock()
	d := openTx(t, m)
	_ = d.SetTxRate(2e6)
	if err := d.StartTx(context.Background(), endless{}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.tx.done:
	default:
		t.Fatal("the transmission still runs after Close")
	}
}

// A LimeSDR sends a second transmission beside the receiver only if the receive stream stops in between.
func TestTxRefreshesTheReceiverOfALime(t *testing.T) {
	for _, c := range []struct {
		id   string
		want int
	}{{"soapy:driver=lime,serial=1", 1}, {"soapy:driver=plutosdr", 0}} {
		m := newMock()
		m.fullDuplex = true
		d := openTx(t, m)
		d.info.ID = c.id
		if err := d.Start(context.Background(), releaseSink{}); err != nil {
			t.Fatal(err)
		}
		_ = d.SetTxRate(2e6)
		m.reset()
		if err := d.StartTx(context.Background(), &txSrc{left: 20_000}); err != nil {
			t.Fatal(err)
		}
		waitTx(t, d)
		log := m.log()
		at := slices.Index(log, "closestream")
		if at < 0 {
			t.Fatalf("%s: %v", c.id, log)
		}
		again := 0
		for i := at; i+1 < len(log); i++ {
			if log[i] == "deactivate" && log[i+1] == "activate" {
				again++
			}
		}
		if again != c.want {
			t.Errorf("%s: the receiver started again %d times, want %d: %v", c.id, again, c.want, log)
		}
		if err := d.Err(); err != nil {
			t.Error(err)
		}
	}
}

// A radio that takes turns gets a new receive stream after each transmission, with the filter and the gains that the
// receiver had: SoapyHackRF delivers rubbish from one that only stopped, and the transmitter shares its amplifier.
func TestReceiverAfterATransmissionIsNew(t *testing.T) {
	m := newMock()
	d, err := openWith(extMock{m}, Options{Rate: 4_000_000})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.tx.fullDuplex = false
	if err := errors.Join(d.SetSampleRate(4_000_000), d.SetBandwidth(false, 2.5e6), d.Start(context.Background(), releaseSink{}), d.SetTxRate(4e6), d.SetTxCenter(7_040_000)); err != nil {
		t.Fatal(err)
	}
	m.reset()
	if err := d.StartTx(context.Background(), endless{}); err != nil {
		t.Fatal(err)
	}
	if err := d.StopTx(); err != nil {
		t.Fatal(err)
	}
	log, at := m.log(), -1
	for _, want := range []string{"deactivate", "closestream", "txsetup", "closestream", "elem false", "bw false 2500000", "setup CS16", "activate"} {
		next := slices.IndexFunc(log[at+1:], func(c string) bool { return strings.HasPrefix(c, want) })
		if next < 0 {
			t.Fatalf("no %q after call %d: %v", want, at, log)
		}
		at += next + 1
	}
	if err := d.Err(); err != nil {
		t.Error(err)
	}
}
