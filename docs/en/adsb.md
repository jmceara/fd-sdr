# ADS-B receiver

*[Português](../pt/adsb.md)*

Package `adsb` turns the IQ samples of a receiver tuned to 1090 MHz into Mode S frames, each with a 12 MHz timestamp and
a signal level. It is written from the public standards (ICAO Annex 10 Vol. IV, ICAO Doc 9684, RTCA DO-260B). It stops at
the frame: the meaning of the messages (positions, callsigns) is for the program that uses it.

## Using it

`Demodulator` is the core: samples in, frames out, no goroutine. `Receiver` runs it behind any `driver.Device`, sets the
frequency, the rate and the gain, and keeps the clock right when samples are lost.

```go
dev, err := rtlsdr.Open(rtlsdr.Options{Rate: adsb.Rate24})
// ...
rx, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Demod: adsb.Config{Fix: 1}}, func(f *adsb.Frame) {
	fmt.Printf("%x %.1f dBFS\n", f.Bytes(), f.SignalDBFS())
})
err = rx.Run(ctx)
```

`OpenRecording` replays a file of samples in place of a receiver. `Server` with `AppendBeast`, `AppendAVR` or
`AppendAVRTime` feeds other programs over TCP.

`ReceiverConfig.Tap` sees every block of samples before it is demodulated (for a spectrum display or a
recorder). It runs on the goroutine of `Run`: it must return at once and copy what it keeps.

`Update` changes the gain, its automatic controls, the demodulator options, the frequency, the correction,
the bias-tee and the digital AGC while `Run` goes on; the clock, the counters and the addresses heard are kept.
Another sample rate is `ErrRestart`. `Gains` lists the gain steps of the device.

## What it receives

| | |
|---|---|
| Sample rates | 2.4 MS/s (recommended) and 2.0 MS/s |
| Sample formats | unsigned 8-bit, signed 16-bit, 32-bit float |
| Downlink formats | 0, 4, 5, 11, 16, 17, 18, 19, 20, 21; 24 on request |
| Mode A/C | on request, at 2.4 MS/s; there is no parity, so expect false replies |
| Error correction | one bit in DF 11, 17 and 18 (`Fix: 1`), two with `Fix: 2`; none by default |
| Timestamp | 12 MHz count of samples, continuous; `Discontinuity` marks the first frame after a loss |
| Gain | searched for (`auto`, below); highest; the tuner's AGC; fixed |

Formats 0, 4, 5, 16, 20, 21 and 24 carry no check of their own: the parity holds the address of the aircraft. They are
accepted only when that address was announced by an intact all-call reply or squitter in the last minute.

A corrected message needs a second proof, because random bits look like a message with one error once in 150 000 times:
the aircraft is already known, or the corrected bit was an uncertain one. Two corrections need both.

When two messages overlap, the clearly stronger one is received.

`AcceptBad` also delivers what the parity refuses, marked `Bad`. Almost all of it is noise that looks like aircraft that do
not exist, so it is for experiments only.

## Automatic gain

`Adaptive` sets how `GainAuto` works, from one measurement per second of the levels the receiver has anyway:

- **Range** (on in `DefaultAdaptive`): the highest gain whose noise stays 30 dB under full scale. With more gain the noise
  takes the room of the strong messages, with less the weak ones drown in the noise of the converter. More noise later
  lowers the gain; higher ones are tried again after five minutes, and every hour.
- **Burst** (off): too many loud pieces of signal that give no message mean aircraft so close that they overload the
  receiver; the gain goes down one step at a time and returns after a quiet minute.

Limits (`MinDB`, `MaxDB`), delays, smoothing and thresholds can be changed.

## Sensitivity

Share of the simulated messages received, `Fix: 1`, by the peak power of the pulses over the noise in the sampled band
(`go test -v -run Sensitivity ./adsb`):

| Signal to noise | 2.4 MS/s | 2.0 MS/s |
|---|---|---|
| 10 dB | 34 % | |
| 12 dB | 82 % | 31 % |
| 15 dB | 99 % | 73 % |
| 20 dB | 100 % | 99 % |

At 2.0 MS/s a pulse is exactly one sample long; when it falls between two of them, half of its contrast is lost.

## CPU

Processor time per second of signal at 2.4 MS/s, one bit corrected, of one core: on a Raspberry Pi 4 held at 1.5 GHz
2.2 % on a quiet band, 3.1 % with 1500 messages per second, 4.8 % with 5000; on a Raspberry Pi 3 held at 1.2 GHz 4.0 %,
5.4 % and 9.5 %. On a desktop processor of 2017 it is under 1 % in every case. Everything that sees each sample or each
bit has a NEON (arm64) and an SSE2 (amd64) kernel.
