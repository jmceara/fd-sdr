// Command txprobe tries the transmit path of a radio (HackRF, PlutoSDR, LimeSDR through SoapySDR).
//
// It is safe by default: without -enable nothing is ever sent, the whole stream is built and checked in a dry
// run and the plan is printed. To transmit you must say that you mean it, where, and how loud:
//
//	txprobe -list                                                  radios that can transmit
//	txprobe -mode cw -text "CQ CQ DE TEST" -freq 14050000          dry run, prints the plan
//	txprobe -enable -band 14000000-14350000 -freq 14050000 -gain 20 -mode cw -text "TEST" -seconds 10
//
// Connect a dummy load or a strong attenuator, and a low-pass filter before any antenna. You are responsible
// for transmitting within the rules of your licence and country.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
	"github.com/jmceara/fd-sdr/driver/soapy"
	"github.com/jmceara/fd-sdr/driver/txguard"
	"github.com/jmceara/fd-sdr/txkit"
	"github.com/jmceara/fd-sdr/version"
)

type options struct {
	list, enable                         bool
	lib, args, antenna, mode, text, band string
	freq                                 int64
	rate                                 int
	gain, amp, offset, wpm               float64
	seconds                              float64
}

// opener builds the transmitter: the real radio, or (for tests) something else.
type opener func(o options) (driver.Transmitter, func(), error)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, openSoapy))
}

func parse(args []string, errw io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("txprobe", flag.ContinueOnError)
	fs.SetOutput(errw)
	fs.BoolVar(&o.list, "list", false, "list the SoapySDR devices and their transmit range, then exit")
	fs.BoolVar(&o.enable, "enable", false, "really transmit (needs -band, -freq and -gain); without it nothing is sent")
	fs.StringVar(&o.lib, "lib", "", "SoapySDR library file or folder")
	fs.StringVar(&o.args, "args", "", "SoapySDR device arguments, e.g. driver=lime (default: the first device that can transmit)")
	fs.StringVar(&o.antenna, "antenna", "", "transmit port (default: the first the radio lists)")
	fs.StringVar(&o.mode, "mode", "cw", "cw, tone or carrier")
	fs.StringVar(&o.text, "text", "TEST", "text to send in cw mode")
	fs.StringVar(&o.band, "band", "", "allowed band in Hz as MIN-MAX, e.g. 14000000-14350000 (required with -enable)")
	fs.Int64Var(&o.freq, "freq", 0, "centre frequency in Hz")
	fs.IntVar(&o.rate, "rate", 1_000_000, "sample rate in samples/s")
	fs.Float64Var(&o.gain, "gain", 0, "transmit gain in dB (the radio's overall gain; start at 0)")
	fs.Float64Var(&o.amp, "amp", 0.5, "digital amplitude, 0..1")
	fs.Float64Var(&o.offset, "offset", 1000, "tone offset from the centre in Hz (cw and tone modes)")
	fs.Float64Var(&o.wpm, "wpm", 15, "words per minute in cw mode")
	fs.Float64Var(&o.seconds, "seconds", 5, "longest transmission in seconds (carrier and tone modes last this long)")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	return o, nil
}

func parseBand(s string) (txguard.Band, error) {
	lo, hi, ok := strings.Cut(s, "-")
	if !ok {
		return txguard.Band{}, fmt.Errorf("band %q: use MIN-MAX in Hz", s)
	}
	a, e1 := strconv.ParseInt(lo, 10, 64)
	b, e2 := strconv.ParseInt(hi, 10, 64)
	if e1 != nil || e2 != nil || a <= 0 || b < a {
		return txguard.Band{}, fmt.Errorf("band %q: use MIN-MAX in Hz", s)
	}
	return txguard.Band{MinHz: a, MaxHz: b}, nil
}

// source builds the signal and reports how many samples it has when it is finite.
func source(o options) (driver.TxSource, time.Duration, error) {
	d := time.Duration(o.seconds * float64(time.Second))
	switch o.mode {
	case "carrier":
		return &txkit.Carrier{Amp: o.amp, Rate: o.rate, Duration: d}, d, nil
	case "tone":
		return &txkit.Tone{OffsetHz: o.offset, Amp: o.amp, Rate: o.rate, Duration: d}, d, nil
	case "cw":
		c, err := txkit.NewCW(txkit.CWConfig{Text: o.text, WPM: o.wpm, OffsetHz: o.offset, Amp: o.amp, Rate: o.rate,
			LeadIn: 100 * time.Millisecond, LeadOut: 100 * time.Millisecond})
		if err != nil {
			return nil, 0, err
		}
		return c, time.Duration(float64(c.Len()) / float64(o.rate) * float64(time.Second)), nil
	}
	return nil, 0, fmt.Errorf("unknown mode %q (cw, tone, carrier)", o.mode)
}

func openSoapy(o options) (driver.Transmitter, func(), error) {
	args := o.args
	if args == "" {
		infos, err := soapy.List(o.lib)
		if err != nil {
			return nil, nil, err
		}
		for _, in := range infos {
			if strings.Contains(in.ID, "driver=rtlsdr") {
				continue // receive only
			}
			args = strings.TrimPrefix(in.ID, "soapy:")
			break
		}
		if args == "" {
			return nil, nil, errors.New("no SoapySDR radio found (only receivers?); use -args")
		}
	}
	d, err := soapy.Open(soapy.Options{LibPath: o.lib, Args: args, Rate: o.rate})
	if err != nil {
		return nil, nil, err
	}
	return d, func() { d.Close() }, nil
}

func listDevices(w io.Writer, o options) int {
	infos, err := soapy.List(o.lib)
	if err != nil {
		fmt.Fprintln(w, "txprobe:", err)
		return 1
	}
	for _, in := range infos {
		fmt.Fprintf(w, "%s  %s", in.ID, in.Name)
		d, err := soapy.Open(soapy.Options{LibPath: o.lib, Args: strings.TrimPrefix(in.ID, "soapy:")})
		if err != nil {
			fmt.Fprintf(w, "  (not opened: %v)\n", err)
			continue
		}
		c := d.TxCapabilities()
		d.Close()
		if c.FreqMaxHz == 0 {
			fmt.Fprintln(w, "  receive only")
			continue
		}
		fmt.Fprintf(w, "  TX %.3f-%.3f MHz, rates %d-%d, ports %v, full duplex %v\n", float64(c.FreqMinHz)/1e6,
			float64(c.FreqMaxHz)/1e6, c.RateMin, c.RateMax, c.Antennas, c.FullDuplex)
	}
	if len(infos) == 0 {
		fmt.Fprintln(w, "no SoapySDR device found")
	}
	return 0
}

func run(ctx context.Context, args []string, out, errw io.Writer, open opener) int {
	o, err := parse(args, errw)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fmt.Fprintf(out, "txprobe %s\n", version.String())
	if o.list {
		return listDevices(out, o)
	}
	if o.freq <= 0 {
		fmt.Fprintln(errw, "txprobe: -freq is required")
		return 2
	}
	if o.amp <= 0 || o.amp > 1 {
		fmt.Fprintln(errw, "txprobe: -amp must be above 0 and at most 1")
		return 2
	}
	src, dur, err := source(o)
	if err != nil {
		fmt.Fprintln(errw, "txprobe:", err)
		return 2
	}
	pol := txguard.Policy{Enabled: true, OccupiedHz: 3000, MaxGainDB: o.gain, MaxAmplitude: o.amp,
		MaxDuration: dur + 2*time.Second, DryRun: !o.enable}
	if o.enable {
		b, err := parseBand(o.band)
		if err != nil {
			fmt.Fprintln(errw, "txprobe: -enable needs -band:", err)
			return 2
		}
		pol.Bands = []txguard.Band{b}
	} else {
		pol.Bands = []txguard.Band{{MinHz: o.freq - 100_000, MaxHz: o.freq + 100_000}}
	}
	var tx driver.Transmitter = fake.NewTx(fake.TxConfig{})
	if o.enable {
		var closeTx func()
		tx, closeTx, err = open(o)
		if err != nil {
			fmt.Fprintln(errw, "txprobe:", err)
			return 1
		}
		defer closeTx()
	}
	g := txguard.New(tx, pol)
	steps := []func() error{
		func() error { return g.SetTxRate(o.rate) },
		func() error { return g.SetTxCenter(o.freq) },
		func() error { return g.SetTxGain(o.gain) },
	}
	if o.antenna != "" {
		steps = append(steps, func() error { return g.SetTxAntenna(o.antenna) })
	}
	for _, s := range steps {
		if err := s(); err != nil {
			fmt.Fprintln(errw, "txprobe:", err)
			return 1
		}
	}
	mode := "DRY RUN (nothing is sent; add -enable to transmit)"
	if o.enable {
		mode = "TRANSMITTING"
	}
	fmt.Fprintf(out, "%s: %s at %.6f MHz, %d S/s, gain %.1f dB, amplitude %.2f, %.1f s\n", mode, o.mode, float64(o.freq)/1e6,
		o.rate, o.gain, o.amp, dur.Seconds())
	if err := g.StartTx(ctx, src); err != nil {
		fmt.Fprintln(errw, "txprobe:", err)
		return 1
	}
	select {
	case <-g.TxDone():
	case <-ctx.Done():
		fmt.Fprintln(out, "interrupted: stopping")
	}
	if err := g.StopTx(); err != nil {
		fmt.Fprintln(errw, "txprobe: stop:", err)
		return 1
	}
	s := g.TxStats()
	fmt.Fprintf(out, "done: %d samples (%.2f s), %d underflows, %d clamped\n", s.Samples, float64(s.Samples)/float64(o.rate), s.Underflows, s.Clamped)
	if err := g.TxErr(); err != nil {
		fmt.Fprintln(errw, "txprobe:", err)
		return 1
	}
	return 0
}
