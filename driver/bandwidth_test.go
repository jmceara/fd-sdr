package driver

import "testing"

func TestFitBandwidth(t *testing.T) {
	var hackrf []BandwidthRange
	for _, w := range []float64{1.75e6, 2.5e6, 3.5e6, 5e6, 5.5e6, 6e6, 7e6, 8e6, 28e6} {
		hackrf = append(hackrf, BandwidthRange{Min: w, Max: w})
	}
	lime := []BandwidthRange{{Min: 1.4001e6, Max: 130e6}}
	for _, c := range []struct {
		name               string
		of                 []BandwidthRange
		wanted, rate, want float64
	}{
		{"all of the rate, without folding", hackrf, 4e6, 4e6, 3.5e6},
		{"half of the rate", hackrf, 2e6, 4e6, 2.5e6},
		{"narrower than the least", hackrf, 250e3, 4e6, 1.75e6},
		{"a rate below every filter", hackrf, 1e6, 1e6, 1.75e6},
		{"exactly one of them", hackrf, 8e6, 8e6, 8e6},
		{"a range", lime, 4e6, 4e6, 4e6},
		{"below a range", lime, 1e6, 4e6, 1.4001e6},
		{"more than the rate", lime, 9e6, 4e6, 4e6},
		{"nothing offered", nil, 4e6, 4e6, 0},
	} {
		if got := FitBandwidth(c.of, c.wanted, c.rate); got != c.want {
			t.Errorf("%s: %g, want %g", c.name, got, c.want)
		}
	}
}
