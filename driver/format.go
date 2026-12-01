package driver

// Format is the wire layout of one IQ sample pair inside a Block.
type Format uint8

const (
	// FormatCU8 is unsigned 8-bit interleaved I,Q (RTL-SDR native, 127.5 = zero).
	FormatCU8 Format = iota + 1
	// FormatCS16 is signed 16-bit little-endian interleaved I,Q (Airspy, Soapy).
	FormatCS16
	// FormatCF32 is 32-bit little-endian float interleaved I,Q.
	FormatCF32
)

// BytesPerSample is the size in bytes of one complex sample (an I,Q pair).
// It returns 0 for an unknown format.
func (f Format) BytesPerSample() int {
	switch f {
	case FormatCU8:
		return 2
	case FormatCS16:
		return 4
	case FormatCF32:
		return 8
	}
	return 0
}

// String returns the short name used in configuration and logs.
func (f Format) String() string {
	switch f {
	case FormatCU8:
		return "cu8"
	case FormatCS16:
		return "cs16"
	case FormatCF32:
		return "cf32"
	}
	return "unknown"
}
