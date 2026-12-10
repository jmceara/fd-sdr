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

### `-doctor`: no dongle found?

```bash
sdrprobe -doctor            # add -v for every place searched, -json for a machine-readable report
```

It only reads: it installs and changes nothing and never streams from a dongle. In the order things go wrong it checks that
the program is 64-bit; that the vendor library is where it is looked for, is the right architecture and loads; the USB driver
bound to each dongle (Windows: it must be **WinUSB** on interface 0 — install it with [Zadig](https://zadig.akeo.ie/);
Linux: no television (DVB-T) driver holding it and a USB access rule); and what each driver then lists. Every problem comes
with the steps to fix it. The exit code is 1 when something stops a wanted dongle from working. The report shows dongle serial
numbers: check them before pasting it in public.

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
