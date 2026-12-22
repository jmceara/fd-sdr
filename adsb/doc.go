// Package adsb receives Mode S and ADS-B at 1090 MHz: it turns the IQ samples
// of a receiver tuned to 1090 MHz into Mode S frames with a 12 MHz timestamp
// and a signal level, ready for a decoder or for a Beast / AVR output.
//
// The signal and the frame formats are implemented from the public standards:
//
//   - ICAO Annex 10 Vol. IV, §3.1.2.2 (reply signal: preamble and pulse
//     position modulation), §3.1.2.3 (frames, parity and error protection),
//     §3.1.2.4 to §3.1.2.8 (downlink formats)
//   - ICAO Doc 9684, Manual on the Secondary Surveillance Radar Systems
//   - RTCA DO-260B, 1090 MHz extended squitter
//
// Demodulator is the synchronous core (samples in, frames out, no goroutine);
// Receiver runs it behind a driver.Device; the outputs are in output.go.
//
// How it works. Time is counted in ticks of 12 MHz, so at 2.4 MS/s a sample
// lasts 5 ticks, at 2.0 MS/s 6, and a half bit always 6: the position of a
// message on the sampling grid (its phase) is one of 5 or 6 whole numbers.
//
//  1. Magnitude (magnitude.go) and a running estimate of the noise.
//  2. A coarse test of every sample against the preamble, relative to the
//     noise, to the silence inside the preamble and between its four pulses
//     (preamble.go). Almost everything ends here, in vector code.
//  3. The start is refined to one tick with a matched filter.
//  4. Each bit is the sign of the difference between its two halves, the
//     samples weighted by how much of each half they hold (slicer.go). The
//     distance to the decision level is the confidence of the bit.
//  5. The parity decides (frame.go). When it fails, the interference between
//     neighbouring bits is removed with the first decisions and the message
//     decided again; then other start ticks are tried, unless the bits did not
//     look like bits at all; single errors (double
//     ones on request) are located by the syndrome.
package adsb
