//go:build (linux && (amd64 || arm64)) || (darwin && (amd64 || arm64)) || (windows && amd64)

package native

// The part of the calling-convention checks that needs no radio: a Go callback made with
// purego.NewCallback runs on threads the C side created (what libairspy's
// libusb thread does), a C library calling back into Go many times works and
// costs a bounded amount per call, and calling C with heap pointers does not
// allocate (the RTL-SDR read loop calls rtlsdr_read_sync this way).

import (
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

var (
	spikeOnce sync.Once
	spikeHits atomic.Int64
	spikeSum  atomic.Int64
	// one callback per process for each shape (callbacks are never freed)
	threadCB  uintptr
	compareCB uintptr
	compares  atomic.Int64
)

func spikeInit() {
	spikeOnce.Do(func() {
		threadCB = NewCallback(func(arg uintptr) uintptr {
			spikeHits.Add(1)
			spikeSum.Add(int64(arg))
			return 0
		})
		compareCB = NewCallback(func(a, b uintptr) uintptr {
			compares.Add(1)
			x := *(*int32)(ptr(a))
			y := *(*int32)(ptr(b))
			switch {
			case x < y:
				return ^uintptr(0) // -1 as C int
			case x > y:
				return 1
			}
			return 0
		})
	})
}

func TestSpike_CallbackFromForeignThreads(t *testing.T) {
	spikeInit()
	spikeHits.Store(0)
	spikeSum.Store(0)
	const n = 64
	want := int64(0)
	for i := 1; i <= n; i++ {
		if err := runForeignThread(t, threadCB, uintptr(i), 0); err != nil {
			t.Fatalf("foreign thread %d: %v", i, err)
		}
		want += int64(i)
	}
	// and several alive at once
	var wg sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := runForeignThread(t, threadCB, uintptr(1000*i), i); err != nil {
				t.Errorf("concurrent foreign thread: %v", err)
			}
		}(i)
		want += int64(1000 * i)
	}
	wg.Wait()
	if spikeHits.Load() != n+8 || spikeSum.Load() != want {
		t.Fatalf("callbacks: hits=%d sum=%d, want %d/%d", spikeHits.Load(), spikeSum.Load(), n+8, want)
	}
}

func TestSpike_CallbackCostThroughCQsort(t *testing.T) {
	spikeInit()
	qsort := qsortFn(t)
	const n = 100000
	data := make([]int32, n)
	s := uint32(12345)
	for i := range data {
		s = s*1664525 + 1013904223
		data[i] = int32(s >> 1)
	}
	compares.Store(0)
	start := time.Now()
	Call(qsort, uintptr(unsafe.Pointer(&data[0])), n, 4, compareCB)
	el := time.Since(start)
	if !sort.SliceIsSorted(data, func(i, j int) bool { return data[i] < data[j] }) {
		t.Fatal("C qsort with a Go comparator did not sort")
	}
	c := compares.Load()
	t.Logf("spike: %d C->Go callbacks in %v = %.0f ns/callback", c, el, float64(el.Nanoseconds())/float64(c))

	small := make([]int32, 64)
	compares.Store(0)
	allocs := testing.AllocsPerRun(50, func() {
		for i := range small {
			small[i] = int32(len(small) - i)
		}
		Call(qsort, uintptr(unsafe.Pointer(&small[0])), uintptr(len(small)), 4, compareCB)
	})
	// Not asserted: purego's Linux/macOS callback trampoline dispatches through
	// reflect and allocates ~3 small objects per callback (Windows: 0). Fine at
	// Airspy's ~150 transfers/s; recorded in drivers.md.
	perCB := allocs / (float64(compares.Load()) / 51)
	t.Logf("spike: %.2f allocations per C->Go callback", perCB)
}

func TestSpike_CallWithHeapPointerDoesNotAllocate(t *testing.T) {
	call := clockCall(t)
	allocs := testing.AllocsPerRun(1000, call)
	if allocs != 0 {
		t.Fatalf("CallArgs allocated %.1f per call; the read loop must not allocate", allocs)
	}
	start := time.Now()
	const n = 100000
	for i := 0; i < n; i++ {
		call()
	}
	t.Logf("spike: Go->C call %.0f ns", float64(time.Since(start).Nanoseconds())/n)
}
