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

## adsbprobe

Receives Mode S and ADS-B at 1090 MHz ([how](adsb.md)), prints statistics every second and serves the messages to other
programs.

```bash
go run ./cmd/adsbprobe                                   # first RTL-SDR, automatic gain
go run ./cmd/adsbprobe -beast :30005 -avr :30002         # feed other programs
go run ./cmd/adsbprobe -file capture.cu8 -print          # the messages of a recording
go run ./cmd/adsbprobe -simulate test.cu8 -seconds 10    # a synthetic recording, to try without an antenna
```

| Option | Meaning |
|---|---|
| `-beast`, `-avr`, `-avrmlat` | TCP outputs: Beast binary, raw text, raw text with timestamps. An address without a host (`:30005`) is open to the network |
| `-print`, `-mlat` | print every message, without or with its timestamp |
| `-trusted`, `-squitters`, `-nofixed`, `-only` | what the outputs carry: only messages proven by their parity, only DF17/18, no corrected ones, only some aircraft |
| `-file`, `-rate`, `-realtime`, `-loop` | a recording instead of a receiver |
| `-url` | a remote receiver, e.g. `rtl_tcp://host:1234` |
| `-gain` | `auto` ([how](adsb.md#automatic-gain)), `max`, `agc` or dB |
| `-adaptive-…` | how `auto` works: range and burst controls, limits, duty cycle; 0 is the default of each |
| `-digitalagc` | RTL-SDR: the RTL2832 scales the samples; not together with `-gain auto` |
| `-freq` | centre frequency in Hz |
| `-fix` | wrong bits corrected per message: 0, 1 (default) or 2 |
| `-sensitivity`, `-tries` | search harder for weak messages, for more CPU |
| `-modeac`, `-df24`, `-nofixdf`, `-nodc` | Mode A/C replies; DF24; no correction of the format field; keep the DC offset |
| `-nocrc` | also deliver messages whose parity proves nothing; almost all are noise, for experiments only |
| `-stats` | interval of the statistics (default 1 s; 0 = only the summary) |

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
