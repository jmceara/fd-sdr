// Command sdrprobe lists SDR devices and reads from one for N seconds,
// printing the effective sample rate, drops and process CPU. It is the bench
// tool.
//
//	sdrprobe -list
//	sdrprobe -doctor [-v] [-json]   why no dongle is found: library, USB driver, access rules (reads only, changes nothing)
//	sdrprobe -driver rtlsdr -seconds 30 -rate 2048000 [-serial S] [-testmode] [-sync]
//	sdrprobe -driver airspy -seconds 30 -rate 3000000 -gain idx:10 [-format cf32]
//	sdrprobe -driver airspyhf -seconds 600 -rate 768000 -freq 8.942
//	sdrprobe -driver soapy -args driver=rtlsdr -seconds 30 -rate 2048000
//	sdrprobe -driver rtlsdr -rate 1024000 -gain 15 -freq 119.65 -levels 119.55,119.75
//	sdrprobe -driver airspy -biascycle   (antenna feed on/off + read back; only with nothing, or a bias-safe load, connected)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/diag"
	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/airspy"
	"github.com/jmceara/fd-sdr/driver/airspyhf"
	"github.com/jmceara/fd-sdr/driver/rtlsdr"
	"github.com/jmceara/fd-sdr/driver/soapy"
	"github.com/jmceara/fd-sdr/internal/cputime"
	"github.com/jmceara/fd-sdr/version"
)

type options struct {
	driver   string
	lib      string
	serial   string
	index    int
	rate     int
	freqMHz  float64
	gain     string
	ppm      int
	seconds  float64
	block    int
	sync     bool
	testMode bool
	format   driver.Format
	args     string // soapy device args
	biasTee  bool   // antenna feed on at open (default off)
	levels   []int64
}

// opener opens one device of a driver.
type opener struct {
	list func(lib string) ([]driver.Info, error)
	open func(o options) (driver.Device, error)
}

var drivers = map[string]opener{
	"rtlsdr": {
		list: rtlsdr.List,
		open: func(o options) (driver.Device, error) {
			return rtlsdr.Open(rtlsdr.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: o.rate,
				BlockBytes: o.block, Mode: rtlMode(o.sync), TestMode: o.testMode, BiasTee: o.biasTee})
		},
	},
	"airspy": {
		list: airspy.List,
		open: func(o options) (driver.Device, error) {
			return airspy.Open(airspy.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: o.rate,
				Format: o.format, BlockBytes: o.block, BiasTee: o.biasTee})
		},
	},
	"airspyhf": {
		list: airspyhf.List,
		open: func(o options) (driver.Device, error) {
			return airspyhf.Open(airspyhf.Options{LibPath: o.lib, Serial: o.serial, Index: o.index, Rate: o.rate,
				BlockBytes: o.block, BiasTee: o.biasTee})
		},
	},
	"soapy": {
		list: soapy.List,
		open: func(o options) (driver.Device, error) {
			bps := o.format.BytesPerSample()
			if bps == 0 {
				bps = driver.FormatCS16.BytesPerSample()
			}
			return soapy.Open(soapy.Options{LibPath: o.lib, Args: o.args, Rate: o.rate, Format: o.format,
				BlockSamples: o.block / bps, BiasTee: o.biasTee})
		},
	},
}

func rtlMode(sync bool) rtlsdr.ReadMode {
	if sync {
		return rtlsdr.ReadSync
	}
	return rtlsdr.ReadAsync
}

func parseFormat(s string) (driver.Format, error) {
	switch s {
	case "":
		return 0, nil
	case "cs16":
		return driver.FormatCS16, nil
	case "cf32":
		return driver.FormatCF32, nil
	}
	return 0, fmt.Errorf("format %q (cs16, cf32)", s)
}

// parseGain: "auto", "idx:N" (vendor preset, e.g. Airspy linearity) or dB.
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

func main() {
	var o options
	listOnly := flag.Bool("list", false, "list the devices of every driver and exit")
	doctorOnly := flag.Bool("doctor", false, "diagnose why no dongle is found (library, USB driver, access rules) and exit; changes nothing")
	verbose := flag.Bool("v", false, "with -doctor: every place searched for a library and the environment")
	asJSON := flag.Bool("json", false, "with -doctor: print the report as JSON")
	flag.StringVar(&o.driver, "driver", "rtlsdr", "driver: "+strings.Join(driverNames(), ", "))
	flag.StringVar(&o.lib, "lib", "", "native library override (file or directory)")
	flag.StringVar(&o.serial, "serial", "", "device serial (default: -index)")
	flag.IntVar(&o.index, "index", 0, "device index when -serial is empty")
	flag.IntVar(&o.rate, "rate", 0, "sample rate in samples/s (0 = driver default: rtlsdr 2.048 MS/s, airspy its lowest)")
	flag.Float64Var(&o.freqMHz, "freq", 125.0, "centre frequency in MHz")
	flag.StringVar(&o.gain, "gain", "auto", `"auto", "idx:N" (preset, e.g. Airspy linearity 0..21) or a gain in dB`)
	formatName := flag.String("format", "", "airspy/soapy: cs16 (default) or cf32")
	flag.StringVar(&o.args, "args", "", `soapy: device args, e.g. "driver=rtlsdr,serial=00000001" or an ID from -list`)
	flag.IntVar(&o.ppm, "ppm", 0, "frequency correction in ppm")
	flag.Float64Var(&o.seconds, "seconds", 10, "read duration")
	flag.IntVar(&o.block, "block", 0, "block size in bytes (0 = driver default)")
	flag.BoolVar(&o.sync, "sync", false, "rtlsdr: use rtlsdr_read_sync instead of the default read_async")
	flag.BoolVar(&o.testMode, "testmode", false, "rtlsdr: 8-bit counter instead of samples, counts lost samples")
	flag.BoolVar(&o.biasTee, "biastee", false, "power the antenna port (bias-tee / rf bias) while reading; default off")
	biasCycle := flag.Bool("biascycle", false, "switch the antenna feed on then off, print the result and read-back, exit (leaves it off)")
	levels := flag.String("levels", "", "MHz list inside the captured band, e.g. 119.55,119.75: print averaged/peak level vs the floor (costs CPU)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `sdrprobe: lists SDR receivers, measures a read and explains why none is found.

Usage:
  sdrprobe -list                       list the receivers of every driver and exit
  sdrprobe -doctor [-v] [-json]        no dongle found? explains why: library, USB driver (WinUSB on Windows),
                                       access rules; reads only and changes nothing
  sdrprobe [-driver d] [options]       read from one receiver and print the rate, drops and CPU (default command)

Examples:
  sdrprobe -driver rtlsdr -freq 125 -rate 2048000 -seconds 30
  sdrprobe -driver airspy -rate 3000000 -gain idx:10 -format cf32
  sdrprobe -freq 119.65 -levels 119.55,119.75

Options:
`)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("sdrprobe", version.String())
		return
	}

	f, err := parseFormat(*formatName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sdrprobe:", err)
		os.Exit(2)
	}
	o.format = f
	if o.levels, err = parseFreqs(*levels); err != nil {
		fmt.Fprintln(os.Stderr, "sdrprobe:", err)
		os.Exit(2)
	}
	if *biasCycle {
		if err := cycleBias(o); err != nil {
			fmt.Fprintln(os.Stderr, "sdrprobe:", err)
			os.Exit(1)
		}
		return
	}
	if *doctorOnly {
		os.Exit(doctor(os.Stdout, o.lib, *verbose, *asJSON))
	}
	if *listOnly {
		os.Exit(list(o.lib))
	}
	if err := probe(o); err != nil {
		fmt.Fprintln(os.Stderr, "sdrprobe:", err)
		os.Exit(1)
	}
}

// doctor prints the diagnostic report; the exit code is 1 when something stops a dongle from working.
func doctor(w io.Writer, lib string, verbose, asJSON bool) int {
	r := diag.Run(context.Background(), diag.Options{Lib: lib, Verbose: verbose})
	if asJSON {
		if err := r.WriteJSON(w); err != nil {
			return 1
		}
	} else {
		r.WriteText(w)
	}
	if r.Failed() {
		return 1
	}
	return 0
}

func driverNames() []string {
	var n []string
	for _, k := range []string{"rtlsdr", "airspy", "airspyhf", "soapy"} {
		if _, ok := drivers[k]; ok {
			n = append(n, k)
		}
	}
	return n
}

func list(lib string) int {
	code := 0
	for _, name := range driverNames() {
		infos, err := drivers[name].list(lib)
		if err != nil {
			fmt.Printf("%s: %v\n", name, err)
			if !errors.Is(err, driver.ErrUnavailable) {
				code = 1
			}
			continue
		}
		fmt.Printf("%s: %d device(s)\n", name, len(infos))
		for _, i := range infos {
			fmt.Printf("  %-24s serial=%q name=%q\n", i.ID, i.Serial, i.Name)
		}
	}
	return code
}

// counter is the probe's sink: a bounded hand-off to a consumer goroutine,
// never blocking the driver (Sink contract).
type counter struct {
	ch                         chan *driver.Block
	testMode                   bool
	prev                       int
	bytes, blocks, gaps, drops atomic.Int64
	slips, retuned             atomic.Int64
	startSlips                 atomic.Int64 // slips inside block 0 (before the stream settled)
	bps, rate                  atomic.Int64 // format and rate of the blocks seen
	lastSeq                    int64
	// steady rate: bytes after the first block over first..last arrival
	// (the whole-run figure also counts open/Close time).
	firstNs, lastNs, steady int64
	spec                    *spectrum // -levels only
	centre                  int64
}

func (c *counter) Push(b *driver.Block) {
	select {
	case c.ch <- b:
	default:
		c.drops.Add(1)
		b.Release()
	}
}

func (c *counter) consume() {
	for b := range c.ch {
		if c.lastSeq >= 0 && int64(b.Seq) != c.lastSeq+1 {
			c.gaps.Add(int64(b.Seq) - c.lastSeq - 1)
		}
		c.lastSeq = int64(b.Seq)
		c.bps.Store(int64(b.Format.BytesPerSample()))
		c.rate.Store(int64(b.Rate))
		if b.Retuned {
			c.retuned.Add(1)
			c.prev = -1
		} else if c.testMode {
			for _, v := range b.Samples {
				if c.prev >= 0 && int(v) != (c.prev+1)&0xff {
					c.slips.Add(1)
					if b.Seq == 0 {
						c.startSlips.Add(1)
					}
				}
				c.prev = int(v)
			}
		}
		now := time.Now().UnixNano()
		if c.firstNs == 0 {
			c.firstNs = now
		} else {
			c.steady += int64(len(b.Samples))
		}
		c.lastNs = now
		if c.spec != nil && !b.Retuned {
			c.spec.add(b)
			c.centre = b.Center
		}
		c.bytes.Add(int64(len(b.Samples)))
		c.blocks.Add(1)
		b.Release()
	}
}

func probe(o options) error {
	op, ok := drivers[o.driver]
	if !ok {
		return fmt.Errorf("unknown driver %q (have %s)", o.driver, strings.Join(driverNames(), ", "))
	}
	dev, err := op.open(o)
	if err != nil {
		return err
	}
	defer dev.Close()
	inf, caps := dev.Info(), dev.Capabilities()
	fmt.Printf("device %s %q tuner=%s rates=%v formats=%v gains=%v stages=%v\n",
		inf.ID, inf.Name, inf.Tuner, caps.SampleRates, caps.Formats, caps.GainsDB, caps.GainStages)
	printBias(dev, caps)

	if err := dev.SetCenter(int64(o.freqMHz * 1e6)); err != nil {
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

	c := &counter{ch: make(chan *driver.Block, 256), testMode: o.testMode, prev: -1, lastSeq: -1}
	if len(o.levels) > 0 {
		c.spec = newSpectrum(1024)
	}
	consumed := make(chan struct{})
	go func() { c.consume(); close(consumed) }()

	cpu0 := cputime.Process()
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(o.seconds*float64(time.Second)))
	defer cancel()
	if err := dev.Start(ctx, c); err != nil {
		return err
	}
	var lostErr error
	if d, ok := dev.(interface{ Done() <-chan struct{} }); ok {
		select {
		case <-ctx.Done():
		case <-d.Done():
		}
	} else {
		<-ctx.Done()
	}
	if e, ok := dev.(interface{ Err() error }); ok {
		lostErr = e.Err()
	}
	_ = dev.Close()
	el := time.Since(t0).Seconds()
	cpu := cputime.Process() - cpu0
	close(c.ch)
	<-consumed

	bps := float64(c.bps.Load())
	if bps == 0 {
		bps = float64(caps.Formats[0].BytesPerSample())
	}
	fmt.Printf("read %.1f s: %.3f MS/s effective (block rate %d S/s), %d blocks, seq gaps %d, sink drops %d, retuned %d\n",
		el, float64(c.bytes.Load())/bps/el/1e6, c.rate.Load(), c.blocks.Load(), c.gaps.Load(), c.drops.Load(), c.retuned.Load())
	if span := float64(c.lastNs-c.firstNs) / 1e9; span > 0 {
		fmt.Printf("steady %.4f MS/s between first and last block (%.1f s)\n", float64(c.steady)/bps/span/1e6, span)
	}
	if o.testMode {
		fmt.Printf("test-mode counter slips: %d (%d in the first block)\n", c.slips.Load(), c.startSlips.Load())
	}
	if c.spec != nil {
		for _, l := range c.spec.read(c.centre, int(c.rate.Load()), o.levels, 5000) {
			if !l.inBand {
				fmt.Printf("level %.3f MHz: outside the captured band\n", float64(l.hz)/1e6)
				continue
			}
			fmt.Printf("level %.3f MHz: avg %+.1f dB, peak %+.1f dB over floor (floor %.1f dBFS/bin, %d frames)\n",
				float64(l.hz)/1e6, l.avgDB-l.floorDB, l.peakDB-l.floorDB, l.floorDB, c.spec.frames)
		}
	}
	fmt.Printf("process CPU %.2f s = %.1f%% of one core\n", cpu.Seconds(), 100*cpu.Seconds()/el)
	if lostErr != nil {
		return lostErr
	}
	return nil
}

// printBias shows the antenna-feed capability and, where the hardware can
// report it, the state read back.
func printBias(dev driver.Device, caps driver.Capabilities) {
	line := fmt.Sprintf("bias-tee: switchable=%v locked-on=%v", caps.BiasTee, caps.BiasTeeLocked)
	if r, ok := dev.(driver.BiasTeeReader); ok && caps.BiasTee {
		on, err := r.BiasTee()
		line += fmt.Sprintf(" read-back=%v", on)
		if err != nil {
			line += fmt.Sprintf(" (%v)", err)
		}
	} else {
		line += " read-back=n/a (library has no read)"
	}
	fmt.Println(line)
}

// cycleBias opens the device with the feed off, switches it on and off and
// prints each result with the read-back where available. It leaves it off.
func cycleBias(o options) error {
	op, ok := drivers[o.driver]
	if !ok {
		return fmt.Errorf("unknown driver %q", o.driver)
	}
	o.biasTee = false
	dev, err := op.open(o)
	if err != nil {
		return err
	}
	defer dev.Close()
	defer func() { _ = dev.SetBiasTee(false) }()
	caps := dev.Capabilities()
	fmt.Printf("device %s %q\n", dev.Info().ID, dev.Info().Name)
	printBias(dev, caps)
	if !caps.BiasTee {
		return nil
	}
	for _, on := range []bool{true, false} {
		err := dev.SetBiasTee(on)
		fmt.Printf("SetBiasTee(%v): err=%v; ", on, err)
		printBias(dev, caps)
		time.Sleep(500 * time.Millisecond)
	}
	return nil
}
