package plotkit

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func TestAppendFrame_HeaderAndMaxPool(t *testing.T) {
	bins := make([]byte, 1000)
	bins[333] = 200
	out := AppendFrame(nil, Frame{Seq: 7, CentreHz: 118e6, SpanHz: 2e6, NoiseDB: -100, Bins: bins}, 3, 100)
	if len(out) != HeaderLen+100 || out[0] != FrameVersion || out[1] != FrameKind {
		t.Fatalf("len %d header % x", len(out), out[:4])
	}
	if binary.LittleEndian.Uint16(out[2:]) != 3 || binary.LittleEndian.Uint32(out[4:]) != 7 || binary.LittleEndian.Uint32(out[24:]) != 100 {
		t.Fatalf("header % x", out[:HeaderLen])
	}
	if math.Float64frombits(binary.LittleEndian.Uint64(out[8:])) != 118e6 || math.Float32frombits(binary.LittleEndian.Uint32(out[36:])) != -100 {
		t.Fatalf("header % x", out[:HeaderLen])
	}
	if out[HeaderLen+33] != 200 {
		t.Fatal("the narrow carrier was lost by pooling")
	}
	if full := AppendFrame(nil, Frame{Bins: bins}, 0, 4096); len(full) != HeaderLen+1000 {
		t.Fatalf("bins are never interpolated up: %d", len(full)-HeaderLen)
	}
}

func TestParamsClamp(t *testing.T) {
	p := Params{}
	p.Clamp(30)
	if p != (Params{Width: DefaultWidth, FPS: DefaultFPS}) {
		t.Fatalf("defaults %+v", p)
	}
	p = Params{Width: 1, FPS: 99}
	p.Clamp(30)
	if p != (Params{Width: MinWidth, FPS: 30}) {
		t.Fatalf("limits %+v", p)
	}
}

func TestPacer_DegradesAndRecovers(t *testing.T) {
	var p Pacer
	if !p.Take() {
		t.Fatal("the zero value sends every frame")
	}
	for range 5 {
		p.Sent(time.Second, 10)
	}
	if p.Stride() != MaxStride {
		t.Fatalf("stride %d", p.Stride())
	}
	sent := 0
	for range 2 * MaxStride {
		if p.Take() {
			sent++
		}
	}
	if sent != 2 {
		t.Fatalf("sent %d of %d", sent, 2*MaxStride)
	}
	for range 100 {
		p.Sent(0, 10)
	}
	if p.Stride() != 1 {
		t.Fatalf("stride after fast sends %d", p.Stride())
	}
	p.Sent(time.Second, 10)
	p.Reset()
	if p.Stride() != 1 {
		t.Fatal("reset")
	}
}
