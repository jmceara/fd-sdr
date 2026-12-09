package plotkit

import "fmt"

// Display holds how a web interface draws the spectrum and the waterfall, kept in the application's
// configuration so that every browser shows the same picture. Nothing in the receiver reads it.
type Display struct {
	// Levels: "auto" (or absent) follows the noise floor of the band shown (the spectrum's scale and the
	// waterfall's colours move with it); "manual" uses the four values below, set with the sliders beside
	// the plots.
	Levels string `json:"levels,omitempty"`
	// SpectrumTopDB is the level at the top of the spectrum (dBFS, -60..20; absent = -15) and
	// SpectrumRangeDB the span down to the bottom (20..140 dB; absent = 90).
	SpectrumTopDB   *int `json:"spectrum_top_db,omitempty"`
	SpectrumRangeDB *int `json:"spectrum_range_db,omitempty"`
	// WaterfallMinDB and WaterfallMaxDB are the levels painted darkest and brightest (dBFS, -160..0, at
	// least 10 dB apart; absent = -95 and -45).
	WaterfallMinDB *int `json:"waterfall_min_db,omitempty"`
	WaterfallMaxDB *int `json:"waterfall_max_db,omitempty"`
	// WaterfallHeightPx is the height of the waterfall the operator dragged the corner of the plot to (80..1400
	// pixels); absent = the default height of the page. Kept here, in the file of the application that shows
	// the waterfall, never in a setting shared between applications.
	WaterfallHeightPx *int `json:"waterfall_height_px,omitempty"`
}

// Waterfall height limits in pixels (the page's own default sits between them).
const (
	MinWaterfallHeightPx = 80
	MaxWaterfallHeightPx = 1400
)

// Display levels modes.
const (
	LevelsAuto   = "auto"
	LevelsManual = "manual"
)

// Default manual levels (the same the page assumes for an absent value).
const (
	DefaultSpectrumTopDB   = -15
	DefaultSpectrumRangeDB = 90
	DefaultWaterfallMinDB  = -95
	DefaultWaterfallMaxDB  = -45
)

// Validate reports every problem of the section through add; field is the JSON name inside the section.
func (d Display) Validate(add func(field, message string)) {
	if d.Levels != "" && d.Levels != LevelsAuto && d.Levels != LevelsManual {
		add("levels", "must be auto or manual")
	}
	in := func(field string, p *int, lo, hi int) {
		if p != nil && (*p < lo || *p > hi) {
			add(field, fmt.Sprintf("must be within %d..%d", lo, hi))
		}
	}
	in("spectrum_top_db", d.SpectrumTopDB, -60, 20)
	in("spectrum_range_db", d.SpectrumRangeDB, 20, 140)
	in("waterfall_min_db", d.WaterfallMinDB, -160, 0)
	in("waterfall_max_db", d.WaterfallMaxDB, -160, 0)
	in("waterfall_height_px", d.WaterfallHeightPx, MinWaterfallHeightPx, MaxWaterfallHeightPx)
	lo, hi := DefaultWaterfallMinDB, DefaultWaterfallMaxDB
	if d.WaterfallMinDB != nil {
		lo = *d.WaterfallMinDB
	}
	if d.WaterfallMaxDB != nil {
		hi = *d.WaterfallMaxDB
	}
	if hi-lo < 10 {
		add("waterfall_max_db", "must be at least 10 dB above waterfall_min_db")
	}
}
