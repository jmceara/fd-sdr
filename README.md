# FD SDR

*[Português](README.pt.md)*

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="branding/svg/logo-on-dark.svg">
    <img src="branding/svg/logo-on-light.svg" alt="fd-sdr" width="420">
  </picture>
</p>

**A software-defined-radio library for Go, with no cgo:** receiver drivers, a device manager with
automatic reconnection, and the DSP building blocks of a multichannel receiver. It is the base of
[fd-airband](https://github.com/jmceara/fd-airband) and [fd-datalink](https://github.com/jmceara/fd-datalink).

> [!WARNING]
> **This software was created with artificial intelligence tools. It comes with no warranty, and you use
> it entirely at your own risk.** It must not be used for aviation or safety purposes. Receiving,
> recording or sharing radio communications may be restricted where you live: complying with the law is
> your responsibility. Read the full [disclaimer](DISCLAIMER.md).

## What is inside

| Package | What it does |
|---|---|
| `driver` | `Device`, `Sink`, `Block` and `Pool` interfaces, sample formats, errors |
| `driver/rtlsdr`, `driver/airspy`, `driver/airspyhf`, `driver/soapy` | RTL-SDR, Airspy R2/Mini, Airspy HF+ and SoapySDR (with antenna, gain per stage and module settings; transmission with HackRF, LimeSDR and PlutoSDR); libraries loaded at run time |
| `driver/rtltcp` | pure-Go `rtl_tcp` client with reconnection |
| `driver/spyserver` | pure-Go SpyServer client (decimation, read-only mode, reconnection) |
| `driver/sdrpp` | pure-Go client of an SDR++ server (`sdrpp --server`), with reconnection |
| `driver/kiwisdr` | pure-Go client of a KiwiSDR shortwave receiver (I/Q of one of its channels), with reconnection |
| `driver/remote`, `driver/remote/registry` | one address opens any remote receiver (`rtl_tcp://`, `spyserver://`, `soapy://remote=`, `sdrpp://`, `kiwisdr://`): parsing, credential masking, a connection test that measures the link, and a slow-network judge |
| `driver/iqfile` | IQ file replay and recording, with a JSON sidecar |
| `driver/txguard` | safety policy of a transmitter: allowed bands, ceilings of gain and amplitude, time limits |
| `txkit`, `cwrx` | samples to transmit (carrier, tone, Morse, tone sequences, audio in USB, LSB, AM or FM) and a Morse receiver |
| `driver/fake` | synthetic source for tests |
| `device` | discovery, exclusive claims, duplicate serials, reconnection, events |
| `eeprom` | renames a dongle (serial, optionally manufacturer and product) with the external `rtl_eeprom`: tool discovery, free check, EEPROM backup, typed confirmation, read-back and a ready-made HTTP interface ([page](docs/en/eeprom.md)) |
| `channelizer` | overlap-save filter bank: many narrow channels from one wide capture |
| `autogain` | smart gain: steps the gain table of 8-bit receivers from the clipping and the noise floor, or follows the strongest signal of any receiver and shares the gain among its stages |
| `calib` | a receiver's frequency error measured on a carrier of known frequency, and its slow drift |
| `plotkit` | the spectrum and waterfall of a web interface: scripts, styles, translations, the binary frame, the level settings, the period filter of a page of counters, the shell of a settings page and the look of the page (themes, layouts, density, followed from a host page) ([contract](docs/en/plotkit.md)) |
| `rx` | processing on the receive path of any device: DC offset removal and I/Q balance ([page](docs/en/drivers.md#dc-offset-and-iq-balance-rx)) |
| `dsp`, `dsp/fft`, `dsp/spectrum`, `dsp/simd` | filters, resamplers, AGC, AM and FM detectors, a `complex64` FFT and a double-precision one for sizes with factors 2, 3 and 5, spectrum frames, SSE2/AVX2/NEON kernels |
| `dsp/voice` | cleans demodulated voice: notch, automatic notch, noise reduction |

## Quick look

```bash
go run ./cmd/sdrprobe -list                       # receivers found on this computer
go run ./cmd/sdrprobe -doctor                     # why no dongle is found: library, USB driver, access rules
go run ./cmd/sdrprobe -freq 125 -seconds 10       # read 10 s from the first RTL-SDR
go run ./cmd/iqrec -freq 125 -seconds 5 -out capture.cu8
go test ./...                                     # no radio needed
```

## Troubleshooting: diagnostic commands

| Command | What it does |
|---|---|
| `sdrprobe -list` | Lists the receivers of every driver and exits. |
| `sdrprobe -doctor` | Explains why no dongle is found and **only reads**: 64-bit program, library present with the right architecture and loading, USB driver (Windows: **WinUSB** on interface 0, installed with [Zadig](https://zadig.akeo.ie/); Linux: no DVB-T television driver holding the dongle, access rule) and what each driver lists, with the steps to fix each problem. Exit code 1 when something stops a wanted dongle. |
| `sdrprobe -doctor -v` | Also lists every place searched for a library, and the environment. |
| `sdrprobe -doctor -json` | The same report as JSON (it shows dongle serial numbers: check before pasting it in public). |
| `sdrprobe -lib <file or folder>` | Use a library that is not in the usual places. |
| `sdrprobe -h`, `iqrec -h` | Every option, with examples. |
| `txprobe -h` | Tries a transmitter. Dry run by default: it transmits only with `-enable`, a band, a frequency and a gain. |

The same report is in Go as the package `diag` (`diag.Run`), for a host application that wants to offer it.

## Sharing a device inside one process

Package `share` is a small neutral contract: a provider that owns an open dongle answers a request (frequencies) with an
offer (simultaneous, time-shared or refused with the reason) and a lease that delivers copies of the blocks. Neither
receiver imports the other; the host application connects them. Separate programs cannot share a dongle.
`share.Group` splits frequencies that do not fit in one window into the windows a receiver takes turns between.

## Documentation

| Topic | |
|---|---|
| [Getting started](docs/en/getting-started.md) | add the library to a program, first samples |
| [Drivers and native libraries](docs/en/drivers.md) | installation per system, search order, behaviour of each driver |
| [Command-line tools](docs/en/tools.md) | `sdrprobe` and `iqrec` |
| [Serving a dongle](docs/en/serve.md) | rtl_tcp and SpyServer servers on a shared dongle |
| [Renaming a dongle](docs/en/eeprom.md) | the serial in the EEPROM: why, the risks, the safeguards, the HTTP interface |
| [Plot kit](docs/en/plotkit.md) | spectrum and waterfall for a web interface |
| [Building and testing](docs/en/building.md) | platforms, tests, benchmarks |
| [Contributing](CONTRIBUTING.md) | coding standards |

## Status

Early development (`v0.x`): interfaces may change. 64-bit only: Linux amd64/arm64, Windows amd64 and
macOS amd64/arm64 (macOS has not been tested on hardware). While the first versions are not tagged,
projects that use this library expect it cloned next to them (`../fd-sdr`).

## Licence

[Apache License 2.0](LICENSE) · [third-party notices](THIRD_PARTY_NOTICES.md) · [disclaimer](DISCLAIMER.md)
