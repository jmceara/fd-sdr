package dsp

import (
	"encoding/binary"
	"math"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

func TestConvertCU8_EveryValueMatchesFormula(t *testing.T) {
	src := make([]byte, 512)
	for v := range 256 {
		src[2*v], src[2*v+1] = byte(v), byte(255-v)
	}
	dst := make([]complex64, 257)
	if n := ConvertCU8(dst, src); n != 256 {
		t.Fatalf("n=%d", n)
	}
	for v := range 256 {
		wantI := (float64(v) - 127.5) / 127.5
		wantQ := (float64(255-v) - 127.5) / 127.5
		if math.Abs(float64(real(dst[v]))-wantI) > 1e-7 || math.Abs(float64(imag(dst[v]))-wantQ) > 1e-7 {
			t.Fatalf("v=%d got %v", v, dst[v])
		}
	}
	if dst[0] != complex(-1, 1) || dst[256] != 0 {
		t.Fatalf("extremes %v / untouched %v", dst[0], dst[256])
	}
}

func TestConvertCS16_ExtremesAndZero(t *testing.T) {
	src := make([]byte, 8)
	binary.LittleEndian.PutUint16(src[0:], uint16(0x8000)) // −32768
	binary.LittleEndian.PutUint16(src[2:], 32767)
	binary.LittleEndian.PutUint16(src[6:], uint16(0xC000)) // −16384
	dst := make([]complex64, 2)
	if n := ConvertCS16(dst, src); n != 2 {
		t.Fatalf("n=%d", n)
	}
	if dst[0] != complex(-1, float32(32767.0/32768.0)) || dst[1] != complex(0, -0.5) {
		t.Fatalf("got %v", dst)
	}
}

func TestConvertCF32_CopiesAndDispatch(t *testing.T) {
	src := make([]byte, 16)
	binary.LittleEndian.PutUint32(src[0:], math.Float32bits(0.25))
	binary.LittleEndian.PutUint32(src[4:], math.Float32bits(-0.5))
	binary.LittleEndian.PutUint32(src[8:], math.Float32bits(3))
	binary.LittleEndian.PutUint32(src[12:], math.Float32bits(4))
	dst := make([]complex64, 2)
	if n := Convert(dst, driver.FormatCF32, src); n != 2 || dst[0] != complex(0.25, -0.5) || dst[1] != complex(3, 4) {
		t.Fatalf("n=%d %v", n, dst)
	}
	if Convert(dst, 0, src) != 0 {
		t.Fatal("unknown format must convert nothing")
	}
	if n := Convert(dst[:1], driver.FormatCU8, []byte{0, 0, 0, 0}); n != 1 {
		t.Fatalf("short dst: n=%d", n)
	}
}

func TestConvert_ZeroAllocs(t *testing.T) {
	src := make([]byte, 4*4096)
	dst := make([]complex64, 4096)
	if a := testing.AllocsPerRun(20, func() {
		ConvertCU8(dst, src)
		ConvertCS16(dst, src)
		ConvertCF32(dst, src)
	}); a != 0 {
		t.Fatalf("allocs=%v", a)
	}
}
