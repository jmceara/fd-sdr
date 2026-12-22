// Command adsbprobe receives Mode S and ADS-B at 1090 MHz from a receiver or a
// recording, prints statistics every second and serves the messages to other
// programs over TCP.
//
//	adsbprobe                                       first RTL-SDR, highest gain, statistics on the screen
//	adsbprobe -beast :30005 -avr :30002             the same, with Beast and raw outputs
//	adsbprobe -file capture.cu8 -print              the messages of a recording, as fast as possible
//	adsbprobe -simulate test.cu8 -seconds 10        writes a synthetic recording to try without an antenna
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/jmceara/fd-sdr/adsb"
	"github.com/jmceara/fd-sdr/adsb/adsbtest"
	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/airspy"
	"github.com/jmceara/fd-sdr/driver/airspyhf"
	"github.com/jmceara/fd-sdr/driver/remote/registry"
	"github.com/jmceara/fd-sdr/driver/rtlsdr"
	"github.com/jmceara/fd-sdr/driver/soapy"
	"github.com/jmceara/fd-sdr/internal/cputime"
	"github.com/jmceara/fd-sdr/version"
)

type options struct {
	driver, lib, serial, args, url string
	index                          int
	file                           string
	realtime, loop                 bool
	simulate                       string
	seconds                        float64

	rx     adsb.ReceiverConfig
	filter adsb.Filter

	beast, avr, avrTime string
	print, printTime    bool
	stats               time.Duration
}

func main() {
	o, err := parse(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "adsbprobe:", err)
		os.Exit(2)
	}
	if o == nil {
		fmt.Println("adsbprobe", version.String())
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *o, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "adsbprobe:", err)
		os.Exit(1)
	}
}

// parse reads the command line; nil options ask for the version.
func parse(argv []string, out io.Writer) (*options, error) {
	var o options
	fs := flag.NewFlagSet("adsbprobe", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.driver, "driver", "rtlsdr", "driver: rtlsdr, airspy, airspyhf, soapy")
	fs.StringVar(&o.lib, "lib", "", "native library override (file or directory)")
	fs.StringVar(&o.serial, "serial", "", "device serial (default: -index)")
	fs.IntVar(&o.index, "index", 0, "device index when -serial is empty")
	fs.StringVar(&o.args, "args", "", `soapy: device args, e.g. "driver=hackrf"`)
	fs.StringVar(&o.url, "url", "", "remote receiver instead of -driver, e.g. rtl_tcp://host:1234")
	fs.StringVar(&o.file, "file", "", "recording instead of a receiver (.cu8, .cs16, .cf32; other extensions are unsigned 8-bit)")
	fs.BoolVar(&o.realtime, "realtime", false, "with -file: replay at the speed of the recording")
	fs.BoolVar(&o.loop, "loop", false, "with -file: start again at the end")
	fs.StringVar(&o.simulate, "simulate", "", "write a synthetic recording of -seconds to this file and exit")
	fs.Float64Var(&o.seconds, "seconds", 0, "stop after this long (0 = until interrupted; -simulate: 10)")

	fs.IntVar(&o.rx.Demod.Rate, "rate", 0, "sample rate: 2400000 or 2000000 (0 = the best the receiver has; -file: what the recording says, else 2400000)")
	fs.IntVar(&o.rx.Demod.Fix, "fix", 1, "wrong bits to correct per squitter: 0, 1 or 2")
	fs.BoolVar(&o.rx.Demod.NoFixDF, "nofixdf", false, "do not correct the format field")
	fs.Float64Var(&o.rx.Demod.Sensitivity, "sensitivity", 0, "dB below the default detection threshold (more weak messages, more CPU)")
	fs.IntVar(&o.rx.Demod.MaxTries, "tries", 0, "start positions tried per message (0 = default)")
	fs.BoolVar(&o.rx.Demod.ModeAC, "modeac", false, "also decode Mode A/C replies")
	fs.BoolVar(&o.rx.Demod.CommD, "df24", false, "also accept DF24")
	fs.BoolVar(&o.rx.Demod.NoDCRemoval, "nodc", false, "keep the DC offset of the receiver")
	fs.BoolVar(&o.rx.Demod.AcceptBad, "nocrc", false, "also deliver messages whose parity proves nothing: almost all are noise, for experiments only")
	gain := fs.String("gain", "auto", "auto (see -adaptive-*), max, agc (the tuner decides) or dB")
	a := &o.rx.Adaptive
	fs.BoolVar(&a.Range, "adaptive-range", true, "gain auto: the highest gain that leaves -adaptive-range-target above the noise")
	fs.Float64Var(&a.RangeTarget, "adaptive-range-target", 0, "dynamic range wanted, in dB (0 = 30)")
	fs.IntVar(&a.RangePercentile, "adaptive-range-percentile", 0, "percentile of the levels that counts as the noise (0 = 40)")
	fs.Float64Var(&a.RangeAlpha, "adaptive-range-alpha", 0, "weight of the newest second in the noise (0 = 0.3)")
	fs.DurationVar(&a.RangeChangeDelay, "adaptive-range-change-delay", 0, "wait after a change of gain (0 = 10s)")
	fs.DurationVar(&a.RangeScanDelay, "adaptive-range-scan-delay", 0, "after noise lowered the gain, try higher ones again after this (0 = 5m)")
	fs.DurationVar(&a.RangeRescanDelay, "adaptive-range-rescan-delay", 0, "try a higher gain this often (0 = 1h)")
	fs.BoolVar(&a.Burst, "adaptive-burst", false, "gain auto: less gain when many loud bursts give no message (aircraft too close)")
	fs.Float64Var(&a.BurstLoudRate, "adaptive-burst-loud-rate", 0, "bursts per second that are too many (0 = 5)")
	fs.IntVar(&a.BurstLoudRun, "adaptive-burst-loud-runlength", 0, "seconds in a row of them before the gain goes down (0 = 10)")
	fs.Float64Var(&a.BurstQuietRate, "adaptive-burst-quiet-rate", 0, "bursts per second that are few (0 = 1)")
	fs.IntVar(&a.BurstQuietRun, "adaptive-burst-quiet-runlength", 0, "seconds in a row of them before it goes up (0 = 60)")
	fs.Float64Var(&a.BurstAlpha, "adaptive-burst-alpha", 0, "weight of the newest second in the rate (0 = 0.3)")
	fs.DurationVar(&a.BurstChangeDelay, "adaptive-burst-change-delay", 0, "wait after a change of gain (0 = 5s)")
	fs.Float64Var(&a.MinDB, "adaptive-min-gain", 0, "gain auto: lowest gain, in dB")
	fs.Float64Var(&a.MaxDB, "adaptive-max-gain", 0, "gain auto: highest gain, in dB (0 = the receiver's)")
	fs.IntVar(&a.DutyCycle, "adaptive-duty-cycle", 0, "gain auto: percentage of the signal that is measured (0 = 100)")
	fs.BoolVar(&o.rx.DigitalAGC, "digitalagc", false, "RTL-SDR: let the RTL2832 scale the samples; not with -gain auto")
	fs.Int64Var(&o.rx.Frequency, "freq", 0, "centre frequency in Hz (0 = 1090000000)")
	fs.IntVar(&o.rx.PPM, "ppm", 0, "frequency correction in ppm")
	fs.BoolVar(&o.rx.BiasTee, "biastee", false, "power the antenna port; only with an amplifier that needs it")

	fs.StringVar(&o.beast, "beast", "", "serve Beast binary on this address, e.g. :30005")
	fs.StringVar(&o.avr, "avr", "", "serve raw text (*...;) on this address, e.g. :30002")
	fs.StringVar(&o.avrTime, "avrmlat", "", "serve raw text with timestamps (@...;) on this address")
	fs.BoolVar(&o.print, "print", false, "print every message (*...;)")
	fs.BoolVar(&o.printTime, "mlat", false, "print every message with its timestamp (@...;)")
	fs.BoolVar(&o.filter.TrustedOnly, "trusted", false, "outputs: only messages whose parity proves them (squitters)")
	fs.BoolVar(&o.filter.SquittersOnly, "squitters", false, "outputs: only DF17 and DF18")
	fs.BoolVar(&o.filter.NoFixed, "nofixed", false, "outputs: no corrected messages")
	only := fs.String("only", "", "outputs: only these aircraft (addresses in hexadecimal, separated by commas)")
	fs.DurationVar(&o.stats, "stats", time.Second, "interval of the statistics lines (0 = only the summary)")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprint(out, `adsbprobe: receives Mode S and ADS-B at 1090 MHz, prints statistics and serves the messages over TCP.

Usage:
  adsbprobe [options]

Examples:
  adsbprobe                                  first RTL-SDR, statistics every second
  adsbprobe -beast :30005 -avr :30002        feed other programs
  adsbprobe -file capture.cu8 -print         the messages of a recording
  adsbprobe -simulate test.cu8 -seconds 10   a synthetic recording, to try without an antenna

No dongle found? Run: sdrprobe -doctor

Options:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(argv); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *showVersion {
		return nil, nil
	}
	var err error
	if o.rx.Gain, err = adsb.ParseGain(*gain); err != nil {
		return nil, err
	}
	if o.filter.Addresses, err = adsb.ParseAddresses(*only); err != nil {
		return nil, err
	}
	o.rx.Lossless = o.file != "" && !o.realtime
	return &o, nil
}

func open(ctx context.Context, o options) (driver.Device, error) {
	rate := o.rx.Demod.Rate
	switch {
	case o.file != "":
		return adsb.OpenRecording(o.file, rate, o.realtime, o.loop)
	case o.url != "":
		if rate == 0 {
			rate = adsb.Rate24
		}
		return registry.Default().Open(ctx, o.url, registry.OpenOptions{Rate: rate, CU8: true, SoapyLib: o.lib})
	}
	// The antenna feed is switched by the Receiver.
	switch o.driver {
	case "rtlsdr":
		if rate == 0 {
			rate = adsb.Rate24
		}
		return rtlsdr.Open(rtlsdr.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: rate})
	case "airspy":
		return airspy.Open(airspy.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: rate})
	case "airspyhf":
		return airspyhf.Open(airspyhf.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: rate})
	case "soapy":
		return soapy.Open(soapy.Options{LibPath: o.lib, Args: o.args, Rate: rate})
	}
	return nil, fmt.Errorf("unknown driver %q", o.driver)
}

func run(ctx context.Context, o options, out, log io.Writer) error {
	if o.simulate != "" {
		return simulate(o, log)
	}
	if o.seconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(o.seconds*float64(time.Second)))
		defer cancel()
	}
	dev, err := open(ctx, o)
	if err != nil {
		return err
	}
	defer dev.Close()

	w := bufio.NewWriter(out)
	defer w.Flush()
	servers, err := listen(o, log)
	defer func() {
		for _, s := range servers {
			_ = s.Close()
		}
	}()
	if err != nil {
		return err
	}
	var line []byte
	rx, err := adsb.NewReceiver(dev, o.rx, func(f *adsb.Frame) {
		for _, s := range servers {
			s.Publish(f)
		}
		if (o.print || o.printTime) && o.filter.Pass(f) {
			encode := adsb.AppendAVR
			if o.printTime {
				encode = adsb.AppendAVRTime
			}
			line = encode(line[:0], f)
			_, _ = w.Write(line)
			if !o.rx.Lossless {
				_ = w.Flush()
			}
		}
	})
	if err != nil {
		return err
	}
	info := dev.Info()
	fmt.Fprintf(log, "%s (%s), %.1f MS/s\n", info.Name, info.ID, float64(rx.Stats().Rate)/1e6)

	start, cpu := time.Now(), cputime.Process()
	stop := make(chan struct{})
	reported := make(chan struct{})
	go func() {
		defer close(reported)
		report(rx, o.stats, stop, log)
	}()
	err = rx.Run(ctx)
	close(stop)
	<-reported
	summary(log, rx.Stats(), time.Since(start), cputime.Process()-cpu)
	return err
}

func listen(o options, log io.Writer) ([]*adsb.Server, error) {
	var servers []*adsb.Server
	for _, s := range []struct {
		name, addr string
		encode     adsb.Encoder
	}{{"Beast", o.beast, adsb.AppendBeast}, {"raw", o.avr, adsb.AppendAVR}, {"raw with time", o.avrTime, adsb.AppendAVRTime}} {
		if s.addr == "" {
			continue
		}
		l, err := net.Listen("tcp", s.addr)
		if err != nil {
			return servers, err
		}
		fmt.Fprintf(log, "%s output on %s\n", s.name, l.Addr())
		servers = append(servers, adsb.NewServer(l, s.encode, o.filter))
	}
	return servers, nil
}

func report(rx *adsb.Receiver, every time.Duration, stop <-chan struct{}, log io.Writer) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	last, at, cpu := rx.Stats(), time.Now(), cputime.Process()
	for {
		select {
		case <-stop:
			return
		case now := <-t.C:
			s, c := rx.Stats(), cputime.Process()
			fmt.Fprintln(log, statsLine(last, s, now.Sub(at), c-cpu))
			last, at, cpu = s, now, c
		}
	}
}

// statsLine describes what changed between two snapshots.
func statsLine(a, b adsb.ReceiverStats, wall, cpu time.Duration) string {
	sec := wall.Seconds()
	n := b.Accepted - a.Accepted
	var s strings.Builder
	fmt.Fprintf(&s, "%5.0f msg/s, noise %5.1f dBFS", float64(n)/sec, adsb.DB(b.Noise))
	if n > 0 {
		fmt.Fprintf(&s, ", signal %5.1f", adsb.DB((b.SignalSum-a.SignalSum)/float64(n)))
	}
	fmt.Fprintf(&s, ", fixed %d, strong %d, bad crc %d, unknown %d", b.Fixed1+b.Fixed2-a.Fixed1-a.Fixed2,
		b.Strong-a.Strong, b.BadCRC-a.BadCRC, b.UnknownICAO-a.UnknownICAO)
	if ac := b.ModeAC - a.ModeAC; ac > 0 {
		fmt.Fprintf(&s, ", mode A/C %d", ac)
	}
	if bad := b.Bad - a.Bad; bad > 0 {
		fmt.Fprintf(&s, ", UNCHECKED %d", bad)
	}
	if b.GainDB == b.GainDB { // not NaN
		fmt.Fprintf(&s, ", gain %.1f dB", b.GainDB)
	}
	if lost := b.Lost - a.Lost + b.Dropped - a.Dropped; lost > 0 {
		fmt.Fprintf(&s, ", LOST %d samples, %d blocks", b.Lost-a.Lost, b.Dropped-a.Dropped)
	}
	fmt.Fprintf(&s, ", CPU %.0f %%", 100*cpu.Seconds()/sec)
	return s.String()
}

func summary(w io.Writer, s adsb.ReceiverStats, wall, cpu time.Duration) {
	stream := float64(s.Samples) / float64(max(1, s.Rate))
	fmt.Fprintf(w, "\n%.1f s of signal in %.2f s, CPU %.2f s", stream, wall.Seconds(), cpu.Seconds())
	if stream > 0 {
		fmt.Fprintf(w, " (%.1f %% of a core at real time)", 100*cpu.Seconds()/stream)
	}
	fmt.Fprintf(w, "\n%8d messages accepted\n%8d   with one corrected bit\n%8d   with two\n", s.Accepted, s.Fixed1, s.Fixed2)
	for df, n := range s.ByDF {
		if n > 0 {
			fmt.Fprintf(w, "%8d   DF%d\n", n, df)
		}
	}
	fmt.Fprintf(w, "%8d Mode A/C replies\n%8d preambles\n%8d with a bad CRC\n%8d with an unknown address\n%8d of an unknown format\n%8d repeated detections\n",
		s.ModeAC, s.Preambles, s.BadCRC, s.UnknownICAO, s.BadFormat, s.Duplicates)
	fmt.Fprintf(w, "%8d samples lost in %d gaps, %d blocks dropped\n", s.Lost, s.Gaps, s.Dropped)
	fmt.Fprintf(w, "%8.1f dBFS noise\n", adsb.DB(s.Noise))
	if s.Accepted > 0 {
		fmt.Fprintf(w, "%8.1f dBFS mean signal\n%8.1f dBFS peak signal\n%8d strong signals (above -3 dBFS)\n",
			adsb.DB(s.SignalSum/float64(s.Accepted)), adsb.DB(s.SignalPeak), s.Strong)
	}
}

func simulate(o options, log io.Writer) error {
	t := adsbtest.Traffic{Rate: o.rx.Demod.Rate, Seconds: o.seconds, PerSec: 500, Aircraft: 40, Noise: 0.03,
		SNR: [2]float64{6, 30}, Seed: 1}
	if t.Rate == 0 {
		t.Rate = adsb.Rate24
	}
	if t.Seconds == 0 {
		t.Seconds = 10
	}
	sig, sent := t.Build()
	if err := os.WriteFile(o.simulate, sig.Render(), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(log, "%s: %d messages of %d aircraft in %.0f s at %d samples/s\n", o.simulate, len(sent), t.Aircraft, t.Seconds, t.Rate)
	return nil
}
