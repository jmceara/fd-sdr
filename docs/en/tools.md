# Command-line tools

[← README](../../README.md) · *[Português](../pt/ferramentas.md)*

## sdrprobe

Lists receivers and measures a read: MS/s, gaps, drops and CPU use.

```bash
go run ./cmd/sdrprobe -list
go run ./cmd/sdrprobe -driver rtlsdr -freq 125 -rate 2048000 -seconds 30
go run ./cmd/sdrprobe -testmode -seconds 30        # RTL-SDR: a counter that reveals lost samples
go run ./cmd/sdrprobe -freq 125 -levels 124.8,125.3
```

Other options: `-list`, `-levels`, `-testmode`, `-sync`, `-block`, `-format`, `-biascycle`.

## iqrec

Records a few seconds into an IQ file with its sidecar, to replay later.

```bash
go run ./cmd/iqrec -driver rtlsdr -freq 125 -rate 2048000 -seconds 5 -out capture.cu8
go run ./cmd/iqrec -driver rtltcp -addr rtl_tcp://server:1234 -freq 125 -out remote.cu8
```

## Common options

| Option | Meaning |
|---|---|
| `-driver` | `rtlsdr` (default), `airspy`, `airspyhf`, `soapy`; iqrec also `rtltcp`, `fake` |
| `-serial / -index` | which unit |
| `-freq` | centre frequency in MHz (default 125) |
| `-rate` | samples per second (0 = driver default) |
| `-gain` | `auto`, a value in dB, or `idx:N` (preset) |
| `-ppm` | frequency correction |
| `-seconds` | duration (default 10) |
| `-lib` | native library file or folder |
| `-args` | SoapySDR device arguments |
| `-biastee` | power the antenna port (default off; read the disclaimer) |
