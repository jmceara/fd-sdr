// Package dsp holds the scalar DSP primitives of the library: sample
// conversion into complex64 (full scale 1.0), DC blocker, NCO mixer, FIR and
// decimating FIR filters, Kaiser filter design, rational and arbitrary-ratio
// resamplers, AGC, the AM envelope and FM quadrature detectors and analysis
// windows. Resample and Shift work on a whole signal at once.
//
// Every Process-style method allocates nothing: buffers are sized at
// construction and the caller owns the input and output slices. Constructors
// validate their parameters and return an error; hot-path methods never
// return an error, they process min(len(dst), needed) samples and report the
// count, so a caller sizes its buffers once with the matching helper.
package dsp
