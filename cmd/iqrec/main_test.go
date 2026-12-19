package main

import (
	"bytes"
	"context"
	"github.com/jmceara/fd-sdr/internal/testtmp"
	"path/filepath"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
	"github.com/jmceara/fd-sdr/driver/iqfile"
)

func TestRecord_FakeIntoFileAndBack(t *testing.T) {
	out := filepath.Join(testtmp.Dir(t), "syn.cu8")
	dev := fake.New(fake.Config{Rate: 256000, BlockSamples: 4096, ToneHz: 5000})
	if err := configure(dev, options{freqMHz: 119.65, gain: "auto"}); err != nil {
		t.Fatal(err)
	}
	res, err := record(context.Background(), dev, out, 0.25)
	if err != nil {
		t.Fatal(err)
	}
	if res.samples != 64000 || res.rate != 256000 || res.center != 119650000 || res.format != "cu8" {
		t.Fatalf("result %+v", res)
	}
	r, err := iqfile.Open(iqfile.Options{Path: out})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var n int
	done := make(chan struct{})
	sink := sinkFunc(func(b *driver.Block) { n += b.Len(); b.Release() })
	if err := r.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	go func() { <-r.Done(); close(done) }()
	<-done
	if n != 64000 {
		t.Fatalf("replayed %d samples", n)
	}
}

type sinkFunc func(*driver.Block)

func (f sinkFunc) Push(b *driver.Block) { f(b) }

func TestRun_RejectsBadInput(t *testing.T) {
	var buf bytes.Buffer
	if err := run(context.Background(), options{driver: "fake", seconds: 0}, &buf); err == nil {
		t.Fatal("zero seconds accepted")
	}
	if err := run(context.Background(), options{driver: "nope", seconds: 1}, &buf); err == nil {
		t.Fatal("unknown driver accepted")
	}
	if _, err := parseGain("loud"); err == nil {
		t.Fatal("bad gain accepted")
	}
	if g, _ := parseGain("idx:3"); g.Mode != driver.GainIndex || g.Index != 3 {
		t.Fatal("idx gain")
	}
}
