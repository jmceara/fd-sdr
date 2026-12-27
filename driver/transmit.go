package driver

import (
	"context"
	"errors"
)

// ErrTxDenied means a transmission was refused by a safety policy (see package txguard) or by the
// device itself because the request is outside what it may emit. Nothing was transmitted.
var ErrTxDenied = errors.New("sdr: transmission denied")

// TxSource supplies the complex baseband samples to transmit, at the rate set with SetTxRate. The
// driver calls Fill from its own goroutine, one block at a time.
type TxSource interface {
	// Fill writes up to len(dst) samples into dst and returns how many. Returning fewer than
	// len(dst) without an error is an underflow: the driver counts it and sends silence for the rest.
	// io.EOF (with or without samples) ends the transmission cleanly; any other error ends it and
	// is reported by TxErr. Samples are full scale at magnitude 1.
	Fill(dst []complex64) (int, error)
}

// TxCapabilities lists what a device can transmit.
type TxCapabilities struct {
	FreqMinHz   int64    // tunable range for transmission
	FreqMaxHz   int64    //
	SampleRates []int    // supported rates in samples/s; empty with RateMin/RateMax set means a range
	RateMin     int      //
	RateMax     int      //
	GainMinDB   float64  // overall transmit gain range
	GainMaxDB   float64  //
	Antennas    []string // transmit antennas (ports), preferred first
	// FullDuplex: the device can receive and transmit at once. When false (HackRF) a running
	// receive stream is stopped while transmitting.
	FullDuplex bool
}

// TxStats counts what a transmission has done so far.
type TxStats struct {
	Samples    uint64 // complex samples handed to the device
	Underflows uint64 // times the source or the device could not keep up
	Clamped    uint64 // samples cut down to a level ceiling by a safety policy
}

// Transmitter is implemented by devices that can transmit (Soapy TX-capable radios such as HackRF, PlutoSDR and
// LimeSDR). It is separate from Device: a receiver never transmits by accident. Wrap a Transmitter with
// txguard before giving it to a program: the guard is what keeps a transmission inside the operator's limits.
type Transmitter interface {
	TxCapabilities() TxCapabilities
	SetTxCenter(hz int64) error
	SetTxRate(rate int) error
	// SetTxGain sets the overall transmit gain in dB (snapped to the nearest supported step).
	SetTxGain(db float64) error
	SetTxAntenna(name string) error
	// StartTx begins transmitting what src supplies and returns at once. The transmission ends when src
	// returns io.EOF or an error, when ctx is cancelled, or on StopTx. One transmission at a time:
	// a second StartTx returns ErrBusy.
	StartTx(ctx context.Context, src TxSource) error
	// StopTx ends the transmission, waits until the radio is silent (and its transmit gain is back to its
	// minimum) and returns. It is safe to call when nothing is transmitting.
	StopTx() error
	// TxDone is closed when the current transmission has ended; TxErr then reports why (nil for a clean end).
	TxDone() <-chan struct{}
	TxErr() error
	TxStats() TxStats
}
