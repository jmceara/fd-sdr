// Command iqrec records N seconds of raw IQ from any driver into a sample file
// plus its JSON sidecar (driver/iqfile), for replay benchmarks and CI fixtures.
// Settling blocks (Retuned) are skipped.
//
//	iqrec -driver rtlsdr -freq 119.65 -rate 2048000 -gain 30 -seconds 10 -out tower.cu8
//	iqrec -driver rtltcp -addr rtl_tcp://pi.local:1234 -freq 125 -seconds 30 -out remote.cu8
//	iqrec -driver airspy -rate 3000000 -gain idx:12 -seconds 5 -out air.cs16
//	iqrec -driver soapy -args driver=rtlsdr -seconds 5 -out soapy.cs16
//	iqrec -driver fake -seconds 1 -out synthetic.cu8
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/airspy"
	"github.com/jmceara/fd-sdr/driver/airspyhf"
	"github.com/jmceara/fd-sdr/driver/fake"
	"github.com/jmceara/fd-sdr/driver/iqfile"
	"github.com/jmceara/fd-sdr/driver/rtlsdr"
	"github.com/jmceara/fd-sdr/driver/rtltcp"
	"github.com/jmceara/fd-sdr/driver/soapy"
	"github.com/jmceara/fd-sdr/version"
)

type options struct {
	driver  string
	lib     string
	serial  string
	index   int
	addr    string
	args    string
	rate    int
	freqMHz float64
	gain    string
	ppm     int
	seconds float64
	out     string
	biasTee bool
}

func main() {
	var o options
	flag.StringVar(&o.driver, "driver", "rtlsdr", "driver: rtlsdr, airspy, airspyhf, soapy, rtltcp, fake")
	flag.StringVar(&o.lib, "lib", "", "native library override (file or directory)")
	flag.StringVar(&o.serial, "serial", "", "device serial (default: -index)")
	flag.IntVar(&o.index, "index", 0, "device index when -serial is empty")
	flag.StringVar(&o.addr, "addr", "", "rtltcp: server, e.g. rtl_tcp://host:1234")
	flag.StringVar(&o.args, "args", "", `soapy: device args, e.g. "driver=rtlsdr"`)
	flag.IntVar(&o.rate, "rate", 0, "sample rate in samples/s (0 = driver default)")
	flag.Float64Var(&o.freqMHz, "freq", 125.0, "centre frequency in MHz")
	flag.StringVar(&o.gain, "gain", "auto", `"auto", "idx:N" (preset) or a gain in dB`)
	flag.IntVar(&o.ppm, "ppm", 0, "frequency correction in ppm")
	flag.Float64Var(&o.seconds, "seconds", 10, "recording length")
	flag.StringVar(&o.out, "out", "", "output file; the extension sets the format (.cu8, .cs16, .cf32); default capture.<native format>")
	flag.BoolVar(&o.biasTee, "biastee", false, "power the antenna port while recording (default off)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `iqrec: records seconds of raw IQ from a receiver into a sample file plus its JSON sidecar, to replay later.

Usage:
  iqrec [options]

Examples:
  iqrec -driver rtlsdr -freq 119.65 -rate 2048000 -gain 30 -seconds 10 -out tower.cu8
  iqrec -driver rtltcp -addr rtl_tcp://pi.local:1234 -freq 125 -seconds 30 -out remote.cu8
  iqrec -driver fake -seconds 1 -out synthetic.cu8

No dongle found? Run: sdrprobe -doctor

Options:
`)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("iqrec", version.String())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, o, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "iqrec:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options, log io.Writer) error {
	if o.seconds <= 0 {
		return errors.New("-seconds must be > 0")
	}
	dev, err := openDevice(ctx, o)
	if err != nil {
		return err
	}
	defer dev.Close()
	if err := configure(dev, o); err != nil {
		return err
	}
	out := o.out
	if out == "" {
		out = "capture." + nativeFormat(dev).String()
	}
	res, err := record(ctx, dev, out, o.seconds)
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "%s: %d samples (%.2f s at %d S/s), %s, centre %d Hz, %d blocks dropped, %d gaps\n",
		filepath.Base(out), res.samples, float64(res.samples)/float64(res.rate), res.rate,
		res.format, res.center, res.dropped, res.gaps)
	return nil
}

func openDevice(ctx context.Context, o options) (driver.Device, error) {
	switch o.driver {
	case "rtlsdr":
		return rtlsdr.Open(rtlsdr.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: o.rate, BiasTee: o.biasTee})
	case "airspy":
		return airspy.Open(airspy.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: o.rate, BiasTee: o.biasTee})
	case "airspyhf":
		return airspyhf.Open(airspyhf.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: o.rate, BiasTee: o.biasTee})
	case "soapy":
		return soapy.Open(soapy.Options{LibPath: o.lib, Args: o.args, Rate: o.rate, BiasTee: o.biasTee})
	case "rtltcp":
		return rtltcp.Open(ctx, rtltcp.Options{Addr: o.addr, Rate: o.rate, NoReconnect: true})
	case "fake":
		rate := o.rate
		if rate == 0 {
			rate = 2048000
		}
		return fake.New(fake.Config{Rate: rate, ToneHz: 10000, Realtime: true}), nil
	}
	return nil, fmt.Errorf("unknown driver %q", o.driver)
}

func configure(dev driver.Device, o options) error {
	if err := dev.SetCenter(int64(o.freqMHz*1e6 + 0.5)); err != nil {
		return err
	}
	g, err := parseGain(o.gain)
	if err != nil {
		return err
	}
	if err := dev.SetGain(g); err != nil {
		return err
	}
	if o.ppm != 0 {
		if err := dev.SetPPM(o.ppm); err != nil {
			return err
		}
	}
	if o.biasTee && o.driver == "rtltcp" {
		return dev.SetBiasTee(true)
	}
	return nil
}

func nativeFormat(dev driver.Device) driver.Format {
	if f := dev.Capabilities().Formats; len(f) > 0 {
		return f[0]
	}
	return driver.FormatCU8
}

// parseGain: "auto", "idx:N" or dB.
func parseGain(s string) (driver.GainSpec, error) {
	if s == "auto" {
		return driver.GainSpec{Mode: driver.GainAuto}, nil
	}
	if v, ok := strings.CutPrefix(s, "idx:"); ok {
		i, err := strconv.Atoi(v)
		if err != nil {
			return driver.GainSpec{}, fmt.Errorf("gain %q: %w", s, err)
		}
		return driver.GainSpec{Mode: driver.GainIndex, Index: i}, nil
	}
	db, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return driver.GainSpec{}, fmt.Errorf("gain %q: %w", s, err)
	}
	return driver.GainSpec{Mode: driver.GainDB, DB: db}, nil
}

type result struct {
	samples, center int64
	rate            int
	format          string
	dropped, gaps   uint64
}

// ender is the optional end-of-stream report of native drivers.
type ender interface {
	Done() <-chan struct{}
	Err() error
}

// record streams dev into out until seconds of samples are written, the
// stream ends or ctx is cancelled.
func record(ctx context.Context, dev driver.Device, out string, seconds float64) (result, error) {
	w, err := iqfile.Create(out, iqfile.Sidecar{Source: dev.Info().ID, CapturedAt: time.Now().UTC()})
	if err != nil {
		return result{}, err
	}
	rec := iqfile.NewRecorder(w, iqfile.RecorderOptions{Depth: 256, SkipRetuned: true, MaxSeconds: seconds})
	if err := dev.Start(ctx, rec); err != nil {
		_ = rec.Close()
		return result{}, err
	}
	var ended <-chan struct{}
	if e, ok := dev.(ender); ok {
		ended = e.Done()
	}
	var streamErr error
	select {
	case <-rec.Full():
	case <-ended:
		streamErr = dev.(ender).Err()
	case <-ctx.Done():
	}
	_ = dev.Close()
	if err := rec.Close(); err != nil {
		return result{}, err
	}
	if streamErr != nil {
		return result{}, streamErr
	}
	side, err := iqfile.ReadSidecar(iqfile.SidecarPath(out))
	if err != nil {
		return result{}, err
	}
	return result{samples: side.Samples, center: side.CenterHz, rate: side.Rate, format: side.Format,
		dropped: rec.Dropped(), gaps: rec.Gaps()}, nil
}
