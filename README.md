# FD SDR

*[Português](README.pt.md)*

**A software-defined-radio library for Go, with no cgo:** receiver drivers, a device manager with
automatic reconnection, and the DSP building blocks of a multichannel receiver. It is the base of
[fd-airband](https://git.jonis.com.br/jmaurin/fd-airband).

> [!WARNING]
> **This software was created with artificial intelligence tools. It comes with no warranty, and you use
> it entirely at your own risk.** It must not be used for aviation or safety purposes. Receiving,
> recording or sharing radio communications may be restricted where you live: complying with the law is
> your responsibility. Read the full [disclaimer](DISCLAIMER.md).

## What is inside

| Package | What it does |
|---|---|
| `driver` | `Device`, `Sink`, `Block` and `Pool` interfaces, sample formats, errors |
| `driver/rtlsdr`, `driver/airspy`, `driver/soapy` | RTL-SDR, Airspy R2/Mini and SoapySDR; libraries loaded at run time |
| `driver/rtltcp` | pure-Go `rtl_tcp` client with reconnection |
| `driver/iqfile` | IQ file replay and recording, with a JSON sidecar |
| `driver/fake` | synthetic source for tests |
| `device` | discovery, exclusive claims, duplicate serials, reconnection, events |
| `channelizer` | overlap-save filter bank: many narrow channels from one wide capture |
| `dsp`, `dsp/fft`, `dsp/spectrum`, `dsp/simd` | filters, resamplers, AGC, a `complex64` FFT, spectrum frames, SSE2/AVX2/NEON kernels |

## Quick look

```bash
go run ./cmd/sdrprobe -list                       # receivers found on this computer
go run ./cmd/sdrprobe -freq 125 -seconds 10       # read 10 s from the first RTL-SDR
go run ./cmd/iqrec -freq 125 -seconds 5 -out capture.cu8
go test ./...                                     # no radio needed
```

## Documentation

| Topic | |
|---|---|
| [Getting started](docs/en/getting-started.md) | add the library to a program, first samples |
| [Drivers and native libraries](docs/en/drivers.md) | installation per system, search order, behaviour of each driver |
| [Command-line tools](docs/en/tools.md) | `sdrprobe` and `iqrec` |
| [Building and testing](docs/en/building.md) | platforms, tests, benchmarks |
| [Contributing](CONTRIBUTING.md) | coding standards |

## Status

Early development (`v0.x`): interfaces may change. 64-bit only: Linux amd64/arm64, Windows amd64 and
macOS amd64/arm64 (macOS has not been tested on hardware). While the first versions are not tagged,
projects that use this library expect it cloned next to them (`../fd-sdr`).

## About the name

The **fd** (common potoo, *Nyctibius griseus*) is a nocturnal bird found in Brazil and across much of
Central and South America. By day it sits motionless on a branch stub, looking like a piece of broken wood,
and small slits in its eyelids let it notice movement with its eyes closed. A quiet watcher that misses
little: that is the idea behind this receiver software.

This is an independent open-source project. It is not affiliated with, sponsored by or endorsed by any
company or product that uses the name FD.

## Licence

[Apache License 2.0](LICENSE) · [third-party notices](THIRD_PARTY_NOTICES.md) · [disclaimer](DISCLAIMER.md)
