package dsp

import (
	"math"
	"testing"
)

func TestEnvelope_ReturnsMagnitudeAndClampsToShorterSlice(t *testing.T) {
	src := []complex64{complex(3, 4), complex(0, -2), complex(1, 0), complex(0, 0)}
	dst := make([]float32, 3)
	if n := (Envelope{}).Process(dst, src); n != 3 {
		t.Fatalf("n = %d, want 3", n)
	}
	for i, want := range []float64{5, 2, 1} {
		if math.Abs(float64(dst[i])-want) > 1e-5 {
			t.Errorf("dst[%d] = %v, want %v", i, dst[i], want)
		}
	}
}
