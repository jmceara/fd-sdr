package driver

import "strconv"

// SettingKind is the type of a device setting.
type SettingKind int

// The kinds of setting a device can offer.
const (
	SettingString SettingKind = iota
	SettingBool
	SettingInt
	SettingFloat
)

// SettingOption is one allowed value of a setting.
type SettingOption struct{ Value, Name string }

// SettingInfo describes one setting the device (its module) offers: an amplifier switch, a filter, a calibration,
// a clock source. Key is what SetSetting takes; Value is the current value as text.
type SettingInfo struct {
	Key, Name, Description, Units string
	Kind                          SettingKind
	Value                         string
	HasRange                      bool
	Min, Max, Step                float64
	Options                       []SettingOption
	ReadOnly                      bool // shown, but this client cannot change it
}

// GainElement is one stage of the gain chain (LNA, PGA, PAD, TIA, AMP...) with its range and current value.
type GainElement struct {
	Name           string
	TX             bool
	Min, Max, Step float64
	Value          float64
	Values         []float64 // the only values the stage takes, ascending, when it has a table
}

// BandwidthRange is the analogue filter bandwidth a device accepts, in Hz.
type BandwidthRange struct{ Min, Max, Step float64 }

// BandwidthReader is implemented by devices that know the width of the receive filter in use, in Hz, also when it
// was chosen automatically; 0 = unknown.
type BandwidthReader interface{ Bandwidth() float64 }

// FitBandwidth chooses, among the widths a device offers, the analogue filter for a band of wanted Hz around the
// centre, sampled at rate: the narrowest that lets the band through, and never wider than the rate, because what
// lies beyond it would fold back into the samples. When nothing that wide fits, the widest one inside the rate;
// when even the narrowest filter is wider than the rate, that one. 0 without ranges.
func FitBandwidth(ranges []BandwidthRange, wanted, rate float64) float64 {
	wanted = min(wanted, rate)
	enough, inside, least := 0.0, 0.0, 0.0
	for _, r := range ranges {
		if r.Max <= 0 {
			continue
		}
		if least == 0 || r.Min < least {
			least = r.Min
		}
		if r.Max >= wanted && r.Min <= rate {
			if v := max(wanted, r.Min); enough == 0 || v < enough {
				enough = v
			}
		}
		if r.Min <= rate {
			inside = max(inside, min(r.Max, rate))
		}
	}
	switch {
	case enough > 0:
		return enough
	case inside > 0:
		return inside
	}
	return least
}

// Keys of the settings that mean the same on every driver that offers them. A module may list others.
const (
	SettingRTLAGC         = "rtl_agc"         // digital AGC of the RTL2832
	SettingDirectSampling = "direct_sampling" // DirectOff, DirectI or DirectQ
	SettingOffsetTuning   = "offset_tuning"   // the tuner's own offset tuning
	SettingDCOffsetAuto   = "dc_offset_auto"  // DC offset removal in the device
	SettingIQBalanceAuto  = "iq_balance_auto" // I/Q balance correction in the device
	SettingAGC            = "agc"             // the device's automatic gain control
	SettingAGCThreshold   = "agc_threshold_high"
	SettingLNAAGC         = "lna_agc"
	SettingMixerAGC       = "mixer_agc"
	SettingGainIndex      = "gain_index" // position in a gain table: a vendor preset or a server's step
	SettingAntenna        = "antenna"    // the antenna port in use
)

// BoolSetting builds a switch for Settings.
func BoolSetting(key, name string, on bool) SettingInfo {
	return SettingInfo{Key: key, Name: name, Kind: SettingBool, Value: strconv.FormatBool(on)}
}

// DirectSamplingSetting builds the input selector for Settings.
func DirectSamplingSetting(mode int) SettingInfo {
	return SettingInfo{Key: SettingDirectSampling, Name: "Direct sampling", Kind: SettingInt, Value: strconv.Itoa(mode),
		Options: []SettingOption{{"0", "Off"}, {"1", "I input"}, {"2", "Q input"}}}
}

// GainIndexSetting builds the selector of a gain table position, 0 to last.
func GainIndexSetting(name string, current, last int) SettingInfo {
	return SettingInfo{Key: SettingGainIndex, Name: name, Kind: SettingInt, Value: strconv.Itoa(current),
		HasRange: true, Max: float64(last), Step: 1}
}

// UnknownSetting is the error of SetSetting for a key that Settings does not list.
func UnknownSetting(key string) error {
	return Unavailable("no setting called " + strconv.Quote(key))
}

// Configurable is implemented by devices that can describe and change everything the radio offers, so a program
// using the library can show and set it all: every gain stage with its range, the antenna ports, the filter
// bandwidth and every module setting (SoapySDR: whatever getSettingInfo lists, such as a bias tee, an LNA path,
// a calibration or a clock source). Nothing the radio offers is hidden behind the library.
type Configurable interface {
	// Settings lists the module settings with their current values.
	Settings() ([]SettingInfo, error)
	// SetSetting writes one setting by key.
	SetSetting(key, value string) error
	// GainElements lists the gain stages of the receive (tx=false) or transmit side, with ranges and values.
	GainElements(tx bool) ([]GainElement, error)
	// SetGainElement sets one stage in dB.
	SetGainElement(tx bool, name string, db float64) error
	// AntennaPorts lists the receive or transmit antenna ports.
	AntennaPorts(tx bool) []string
	// BandwidthRanges lists the filter bandwidths of the receive or transmit side.
	BandwidthRanges(tx bool) []BandwidthRange
	// SetBandwidth sets the analogue filter bandwidth in Hz ; 0 = automatic: the module's own
	// choice where it has one, otherwise the width that FitBandwidth gives for the sample rate.
	SetBandwidth(tx bool, hz float64) error
}
