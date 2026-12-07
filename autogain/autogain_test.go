package autogain

import (
	"testing"
	"time"
)

var table = []float64{0, 10, 20, 25, 30, 40}

func TestClippingStepsDownAndQuietStepsUp(t *testing.T) {
	c := New(table, StartDB)
	if c.Gain() != 25 {
		t.Fatalf("starts at %g", c.Gain())
	}
	c.Observe(100, 1000, 0.1)
	if _, step := c.Decide(5 * time.Second); step {
		t.Fatal("stepped before the window ended")
	}
	if db, step := c.Decide(10 * time.Second); !step || db != 20 {
		t.Fatalf("clipping: %g %v", db, step)
	}
	c.Observe(0, 1000, 1e-6)
	if _, step := c.Decide(20 * time.Second); step {
		t.Fatal("stepped up right after a step down")
	}
	c.Observe(0, 1000, 1e-6)
	if db, step := c.Decide(3 * time.Minute); !step || db != 25 {
		t.Fatalf("quiet floor: %g %v", db, step)
	}
	// the floor rose as much as the step: the gain bought nothing and is undone
	c.Observe(0, 1000, 1e-5)
	if db, step := c.Decide(4 * time.Minute); !step || db != 20 {
		t.Fatalf("ceiling: %g %v", db, step)
	}
}

func TestStatsCountsClippedBytes(t *testing.T) {
	if n, p := Stats([]byte{0, 255, 128, 127}); n != 2 || p <= 0 {
		t.Fatalf("%d %g", n, p)
	}
	if New([]float64{1}, 1) != nil {
		t.Fatal("one gain is not a table")
	}
}
