# Drivers and native libraries

[← README](../../README.md) · *[Português](../pt/drivers.md)*

Vendor libraries are loaded **at run time** with purego (Linux, macOS) or the Windows loader. Nothing is linked and production builds use `CGO_ENABLED=0`. A missing library or symbol returns an `ErrUnavailable` error that lists every path tried.

## Where the library is searched

Order: the override you configure (file or folder), the application folders below, then the system search.

| System | Application folders |
|---|---|
| Windows x64 | `%LOCALAPPDATA%\FD\native`, `<exe>\native` |
| Linux amd64/arm64 | `<exe>/native`, `/usr/local/lib`, `/usr/local/lib64` |
| macOS | `<exe>/native`, `/opt/homebrew/lib`, `/usr/local/lib`, `/opt/local/lib` |

## File names

| | Linux | Windows | macOS |
|---|---|---|---|
| RTL-SDR | `librtlsdr.so.0` | `rtlsdr.dll` | `librtlsdr.0.dylib` |
| Airspy | `libairspy.so.0` | `airspy.dll` | `libairspy.0.dylib` |
| Airspy HF+ | `libairspyhf.so.1` | `airspyhf.dll` | `libairspyhf.1.dylib` |
| SoapySDR | `libSoapySDR.so.0.8` | `SoapySDR.dll` | `libSoapySDR.0.8.dylib` |

## Installing the libraries

- **Linux, RTL-SDR:** the RTL-SDR Blog V4 needs the RTL-SDR Blog library or osmocom 2.0.2 or newer. Build the release from its repository with CMake and run `ldconfig`. Add udev rules and blacklist the `dvb_usb_rtl28xxu` kernel driver.
- **Linux, Airspy and SoapySDR:** distribution packages `libairspy0`, `libsoapysdr0.8` and the SoapySDR modules.
- **Linux, Airspy HF+:** distribution package `libairspyhf1` (arm64 and amd64), which also installs the udev rule for the unit (USB `03eb:800c`).
- **Windows, Airspy HF+:** the 64-bit `airspyhf.dll` and its `libusb-1.0.dll`, from the library's project (<https://github.com/airspy/airspyhf>) or the airspy.com host packages, into `%LOCALAPPDATA%\FD\native`.
- **Windows:** the official release zips (x64 DLLs) into `%LOCALAPPDATA%\FD\native`. The device must use the WinUSB driver (Zadig).
- **macOS:** Homebrew `librtlsdr`, `airspy`, `airspyhf`, `soapysdr`.

[fd-airband](https://github.com/jmceara/fd-airband) ships scripts that check and install these for you.

## Behaviour worth knowing

- **RTL-SDR on Windows:** use the library of [RTL-SDR Blog](https://github.com/rtlsdrblog/rtl-sdr-blog/releases) (V1.4.1 tested). `rtlsdr.dll` v0.7.0-190 of librtlsdr, the one in PothosSDR 2021.07.25, crashed the process in `rtlsdr_close` after 9 of 10 asynchronous streams of an RTL-SDR v3; V1.4.1 after none of 12.
- **RTL-SDR** reads with `read_async` by default: `read_sync` keeps a single transfer in flight and lost samples in tests. Blocks last 32 ms unless the host asks otherwise before `Start` (`driver.BlockSizer`): longer blocks cost less per second, shorter ones lose less after a retune. The bias-tee is off unless requested; some units force it on through their EEPROM (`BiasTeeLocked`). Identical dongles need different serials (`rtl_eeprom -s`). A manual gain may be set before the first `SetCenter`: the RTL-SDR Blog library samples directly by itself while the stored frequency is below the tuner's range (0 Hz right after opening) and re-initialises the tuner when a tune brings it back, which drops the gain to the tuner's own AGC, so the driver applies the gain again on a tune from below 30 MHz to above it and when direct sampling is switched off.
- **Direct sampling** (`driver.DirectSampler`, RTL-SDR and rtl_tcp) feeds the ADC without the tuner: `DirectOff`, `DirectI` or `DirectQ`, set before the gain and the centre. `DirectSamplingFor` gives the automatic choice: the Q input below 24 MHz on an R820T (RTL-SDR Blog V3), the tuner otherwise; an RTL-SDR Blog V4 has a converter in front and is never switched. On an ADC input there is no tuner gain (none is offered; the last one is applied again on the way back). The ADC samples at 28.8 MHz, so above 14.4 MHz two images overlap and the antenna or a filter has to separate them.
- **Airspy** corrects frequency in software (libairspy has no PPM call). The RF bias **stays on after the program exits**; opening always writes the configured state.
- **Airspy HF+** (`driver/airspyhf`, library `libairspyhf`, not `libairspy`) delivers `cf32` only, at the rates the unit lists (about 192 to 912 kS/s), and tunes 0.5 kHz–31 MHz and 60–260 MHz, with nothing in between. `GainAuto` is the HF AGC; the stage `ATT` (attenuation, 0–48 dB in 6 dB steps) switches the AGC off; the stage `LNA` (0 or 6 dB) leaves it as it is; the stages `AGC` (0 or 1) and `AGC_THRESHOLD` (0 low, 1 high) let one `GainSpec` hold the whole front end (with `AGC` set, `ATT` does not switch it off by itself). `SetPPM` adds to the calibration stored in the unit and never rewrites it. The antenna feed exists only with a libairspyhf newer than 1.6.8 and a unit that reports one; closing switches it off.
- **SoapySDR** requires API 0.8. The bias-tee switch is offered only when the module answers the setting.
- **rtl_tcp** reconnects to the same address with back-off (1 s to 30 s) and re-applies the settings. 2.048 MS/s needs about 32 Mbit/s.
- **SpyServer** (`spyserver://host:5555`) streams only the rates the server decimates to; one client controls the receiver, the others are read-only (they may tune inside the band the server allows, and otherwise receive what the controller chose, reported in `Block.Center`). The protocol has no gain in dB, no ppm and no antenna feed.
- **Remote receivers by address** (`driver/remote`, which loads no library, and `driver/remote/registry`): `registry.Default().Open(ctx, url, opts)` opens `rtl_tcp://host[:1234]`, `spyserver://host[:5555]` (also `sdr://`), `soapy://remote=host[:55132][,remote:driver=…]` (SoapyRemote through the SoapySDR library, `driver=remote`; it needs the SoapyRemote module on this machine) and `sdrpp://host[:5259]` (`driver/sdrpp`) and `kiwisdr://[name[:password]@]host[:8073]` (also `kiwi://`; `driver/kiwisdr`). `OpenOptions.NoReconnect` leaves the reconnection to the caller, for example to a `device.Lease`, which then reports it. `ParseFor(driver, s)` also takes a bare `host:port` for a configured driver. `URL.String()`, `Mask` and `MaskError` hide a `user:password@` and the value of password-like arguments, so errors and logs never show them. `registry.Registry.Probe` connects, reads the model, ranges and rates and, with `Measure`, streams for a while to compare what arrives with what the stream needs (`Mbps`: 2.048 MS/s in cu8 ≈ 32.8 Mbit/s, cs16 doubles it). `SmallestCovering` picks the lightest SpyServer stage that still covers a rate, `SpanHz` the band a stream shows. `Link` judges a running stream over 10 s windows: slow below 90 % of the nominal rate or with any block lost on the way, healthy again at 97 %.
- **SDR++ server** (`driver/sdrpp`, `sdrpp://host:5259`, a computer running `sdrpp --server`): pure Go, written from the interface facts of the server (no published specification, and the interface changes between SDR++ revisions; this client follows the revision of December 2026). The server takes one client (a second one gets `ErrBusy`) and owns the sample rate, the source and the gain (they are widgets of its own interface): `Capabilities` offers only the rate it announces, `SetSampleRate` accepts only that one, gain is automatic only, no ppm, no antenna feed, no tuning range is known. It asks for 16-bit samples (`Samples8` halves the traffic, `SamplesFloat` doubles it) **without compression**, and delivers `cf32` blocks because the server rescales every block. A rate change on the server marks the next block `Retuned`; error answers and unrequested compressed blocks are counted (`Refused`); reconnection as rtl_tcp (the centre is tuned again and the stream restarted).
- **KiwiSDR** (`driver/kiwisdr`, `kiwisdr://host:8073`): pure Go, over WebSocket (`internal/wsclient`, RFC 6455). The project publishes no protocol specification; the client is written from public descriptions and permissively licensed clients, listed in `protocol.go`, and was tested only against a simulated server. Each connection takes one channel of the receiver and tunes it on its own, 10 kHz to 30 MHz. The stream is `cs16` at the server's only rate, 12 or 20.25 kS/s (`MeasuredRate` is the one it measured with GPS), in blocks of 512 samples (43 ms at 12 kS/s). Gain: the server's AGC, or 0 to 120 dB, for this connection only. No ppm (the server corrects itself), no antenna feed. A server with every channel taken, switched off, or that already has the only connection it takes from each address, gives `ErrBusy`; a refused password `ErrPassword`. TLS, compressed samples and the redirection of a proxy are not supported. The receivers belong to other people: the client does not ask to lift their time limits, sends a name (`ClientName`), and waits longer and longer for a server that accepts and then drops.
- **IQ files:** raw interleaved I,Q (`.cu8`, `.cs16`, `.cf32`) plus a `.json` sidecar with `center_hz`, `rate`, `format` and `captured_at`.

## Calling rules for contributors

- Use `native.Call` on control paths and `native.CallArgs` with a preallocated slice in hot loops.
- Pass out-parameters through `native.Out`; the address of a local converted to `uintptr` does not escape.
- `purego` callbacks are never freed: create one per driver and dispatch by the C context pointer.
- A Linux binary that imports purego is dynamically linked even with `CGO_ENABLED=0`.

## Transmitting (work in progress)

`driver.Transmitter` is the interface of a device that can transmit. It is separate from `driver.Device`: a receiver never
transmits by accident. A program does not use it directly: it wraps it with `txguard.New(tx, policy)`, which keeps the
transmission inside what the operator allowed.

- **Off by default.** The zero `txguard.Policy` allows nothing. `Enabled` is the explicit consent; with it off every call
  is refused (`errors.Is(err, driver.ErrTxDenied)`) and the radio is never called.
- **Frequency.** Only a centre frequency whose occupied bandwidth (`OccupiedHz`) fits inside one of `Bands` is accepted.
- **Level.** `MaxGainDB` caps the transmit gain; `MaxAmplitude` caps the digital magnitude (louder samples are cut down and
  counted, NaN becomes silence); `MaxDuration` ends a transmission by itself.
- **Set through the guard.** The centre frequency and the gain must be set through the guard before `StartTx`; the radio's
  own defaults are never used. Revoking `Enabled` with `SetPolicy` stops a running transmission at once.
- **Dry run.** With `DryRun` the guard builds and consumes the whole stream, applies every check, and never calls the radio.

The guard limits what the program asks for. It cannot measure what leaves the antenna: the power depends on the radio, the
gain, any amplifier and the filter after it. Transmitting lawfully (licence, band plan, filtering) is the operator's
responsibility. `driver/fake` has a transmitter (`fake.NewTx`) for tests. The Soapy driver implements `Transmitter` for
HackRF, PlutoSDR and LimeSDR (stream `CF32`, half duplex on the HackRF: a running receiver waits during a
transmission and goes on by itself, with a gap in `Block.Seq`; what is set for the transmitter meanwhile takes effect at `StartTx`;
stopping resets the gain to 0). On a LimeSDR the receiver stops for an instant after each transmission, because its library
otherwise leaves the next one in the queue. A HackRF with a PortaPack must be in HackRF mode. A receive-only module is detected by its number of transmit channels. `txkit` builds the samples (carrier, tone,
Morse with a smooth envelope, Gaussian continuous-phase tone sequences for FT8/FT4-style modes, audio in USB, LSB, AM or FM, UTC slot timing; it encodes no
messages) and `cmd/txprobe` tries it: dry run by default, `-enable` needs `-band`, `-freq` and `-gain`. Transmit range of the
radios: LimeSDR Mini from 10 MHz, PlutoSDR from 70 MHz (325 MHz on stock firmware), HackRF from 1 MHz.

## Everything the radio offers (`driver.Configurable`)

A device that implements `driver.Configurable` describes and changes every control its module has, so a program can show
and set it all and nothing is hidden behind the library: `Settings()` (every module setting with type, current value, range
and options: bias tee, LNA path, calibration, clock source...), `SetSetting`, `GainElements(tx)` (every stage of the gain chain
with range and value: LNA, TIA, PGA, PAD, IAMP...), `SetGainElement`, `AntennaPorts(tx)`, `BandwidthRanges(tx)` and
`SetBandwidth`. The Soapy driver implements it for every radio it opens; `TestHW_DescribeRadio` prints it for a real device
(LimeSDR Mini: RX LNA/TIA/PGA, TX PAD/IAMP, five RX and four TX ports, filter ranges).

`cwrx` is the receiving side of Morse: `cwrx.Envelope` mixes the tone to DC and measures the keyed envelope, `cwrx.Decode` returns the text and the speed (estimated from the signal, no setting needed). Verified on real radios: a LimeSDR Mini sent `CQ TEST` at 15 wpm and an RTL-SDR decoded it back.

Every driver but `sdrpp` (its server owns the settings) implements it. The keys that mean the same everywhere are the
`driver.Setting*` constants. What the others offer:

| Driver | Settings | Gain stages | Filter bandwidth |
|---|---|---|---|
| `rtlsdr` | RTL AGC, direct sampling, offset tuning (where the tuner has it) | `TUNER` | yes, when the library has `rtlsdr_set_tuner_bandwidth` |
| `airspy` | LNA AGC, mixer AGC | `LNA`, `MIX`, `VGA` | follows the sample rate |
| `airspyhf` | AGC, AGC threshold | `ATT` (attenuation), `LNA` | follows the sample rate |
| `rtltcp` | RTL AGC, direct sampling, offset tuning (the values last sent) | none: the protocol does not list them | no |
| `spyserver` | gain index, when this client controls the server | none | follows the sample rate |
| `kiwisdr` | AGC | `GAIN` | no |
| `soapy` | what the module lists, plus its DC offset and IQ balance corrections | what the module lists | what the module lists |

## DC offset and IQ balance (`rx`)

Direct-conversion receivers show a spike at the centre of the spectrum. A radio that can remove it by itself offers the
`dc_offset_auto` setting; for any other device, local or remote, put an `rx.Corrector` on the receive path:

```go
cor := rx.NewCorrector(rx.DCOnly) // or rx.DCAndIQ, rx.Off
// in the goroutine that consumes the sink's blocks
b = cor.Process(b) // releases the block it replaces
```

The corrected blocks are `FormatCF32`; read `Block.Format`. `SetMode` changes it while streaming. It removes the
constant offset only: noise of the local oscillator around the centre stays, and only tuning away from the signal
avoids it.

## Describing every control

A program can build its screen from what the device says, without a table of its own:

| Source | What it gives |
|---|---|
| `Capabilities` | sample rates, tuning range, overall gain values, automatic gain, bias tee (and whether it is locked), ppm and its limit |
| `Configurable.Settings` | switches and choices with current value, range or options, unit, read-only |
| `Configurable.GainElements` | each gain stage: range, step or table of values, current value |
| `Configurable.BandwidthRanges`, `AntennaPorts` | filter widths, ports (also the `antenna` setting) |
| `rx.Corrector.Setting` | the DC removal of the receive path, for any device |

`SetBandwidth(false, 0)` is automatic: the module chooses when its range begins at 0, and otherwise the driver takes the
width that `driver.FitBandwidth` gives for the sample rate, again after each new rate. A HackRF or LimeSDR module does not
choose: told 0, the first takes its narrowest filter and the second the last one. `driver.BandwidthReader` tells the width in use.

What cannot be known:

| Device | Unknown |
|---|---|
| `rtltcp` | the gains in dB (only how many: the `gain_index` setting) and every current value (the last one sent is shown) |
| `spyserver` | gains in dB: only the index |
| `sdrpp` | gain, ppm and bias tee belong to the server and are not reported |
| `soapy` | ppm limit, current bandwidth and antenna until set, settings the module lists without a range or options |
| `airspy`, `airspyhf` | current gains until set: the libraries do not report them. The HF+ keeps the front end of whoever had it before, so it is opened with AGC on, no attenuation and no preamplifier |
