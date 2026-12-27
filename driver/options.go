package driver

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
}

// GainElement is one stage of the gain chain (LNA, PGA, PAD, TIA, AMP...) with its range and current value.
type GainElement struct {
	Name           string
	TX             bool
	Min, Max, Step float64
	Value          float64
}

// BandwidthRange is the analogue filter bandwidth a device accepts, in Hz.
type BandwidthRange struct{ Min, Max, Step float64 }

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
	// SetBandwidth sets the analogue filter bandwidth in Hz (0 = automatic where the module supports it).
	SetBandwidth(tx bool, hz float64) error
}
