// Package share is the neutral contract for letting a second receiver use a
// dongle a first receiver already holds, inside one process.
//
// A provider (the receiver that owns the open dongle) answers a Request with an
// Offer — the second receiver's channels either fit in the window the first one
// already uses (Simultaneous), can only be had by taking turns (TimeShared) or
// cannot be had (Refused, with the reason) — and hands over a Lease that delivers
// copies of the raw blocks. The consumer feeds them to its own channelizer. Neither
// program imports the other: the application that hosts both connects them.
//
// This package itself has no network or inter-process bridge. Package serve is the
// consumer that publishes a hub's blocks to other programs over the network.
package share

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// Mode says how a request is served.
type Mode int

// The modes of an Offer.
const (
	Refused      Mode = iota // not served; Offer.Reason says why
	Simultaneous             // the channels fit in the provider's window: no time lost
	TimeShared               // served only part of the time: Lease.Fraction is the measured share
)

// String returns the lower-case name of the mode.
func (m Mode) String() string {
	switch m {
	case Simultaneous:
		return "simultaneous"
	case TimeShared:
		return "time-shared"
	}
	return "refused"
}

// Request asks for baseband around some frequencies.
type Request struct {
	// Name identifies the consumer in the provider's status.
	Name string
	// FreqsHz are the channel frequencies wanted.
	FreqsHz []int64
	// AllowTimeShare accepts a TimeShared offer when the channels do not fit in the
	// provider's current window. Without it such a request is Refused.
	AllowTimeShare bool
}

// Offer is the provider's answer.
type Offer struct {
	Mode   Mode
	Reason string // why a request was refused or only time-shared; empty otherwise
	Device string // the provider's name for the dongle
	Center int64  // centre frequency of the blocks delivered, Hz (0: follows the provider)
	Rate   int    // sample rate of the blocks delivered
	// Centres are every window the blocks take turns between, for a TimeShared offer whose frequencies do not fit
	// in one (Center is the first). Each window gets that part of the time less.
	Centres []int64
}

// ErrRefused is returned with a Refused offer.
var ErrRefused = errors.New("share: request refused")

// Lease is a granted request. Blocks arrive on Blocks until Close; a consumer
// that falls behind loses blocks (counted in Dropped), it never slows the provider.
type Lease interface {
	// Offer is what was granted.
	Offer() Offer
	// Blocks delivers copies of the provider's blocks. The consumer owns each one
	// and gives it back with Block.Release.
	Blocks() <-chan *driver.Block
	// Dropped counts the blocks lost because the consumer was too slow.
	Dropped() uint64
	// Fraction is the share of wall-clock time the consumer's window was really
	// received, measured: 1 when Simultaneous.
	Fraction() float64
	// Close ends the lease.
	Close()
}

// Provider grants leases. Attach returns the Offer in the lease; a Refused request
// returns a nil lease and an error wrapping ErrRefused whose text is the reason.
type Provider interface {
	Attach(Request) (Lease, error)
}

// ProviderFunc adapts a function to Provider.
type ProviderFunc func(Request) (Lease, error)

// Attach implements Provider.
func (f ProviderFunc) Attach(r Request) (Lease, error) { return f(r) }

// Hub is the fan-out a provider uses: it copies each block of a device to every
// subscriber of that device, and costs nothing while nobody subscribes.
type Hub struct {
	mu   sync.RWMutex
	subs map[string][]*Sub
	n    atomic.Int32
	pool sync.Map // block size -> *driver.Pool
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{subs: map[string][]*Sub{}} }

// Sub is one subscription to a device's blocks.
type Sub struct {
	h       *Hub
	device  string
	ch      chan *driver.Block
	dropped atomic.Uint64
	got     atomic.Int64 // nanoseconds of signal delivered
	started time.Time
	once    sync.Once
}

// Subscribe returns a subscription to the blocks of device with room for queue blocks.
func (h *Hub) Subscribe(device string, queue int) *Sub {
	if queue < 1 {
		queue = 8
	}
	s := &Sub{h: h, device: device, ch: make(chan *driver.Block, queue), started: time.Now()}
	h.mu.Lock()
	h.subs[device] = append(h.subs[device], s)
	h.mu.Unlock()
	h.n.Add(1)
	return s
}

// Blocks is the channel of copies; it is closed by Close.
func (s *Sub) Blocks() <-chan *driver.Block { return s.ch }

// Dropped counts the blocks lost to a full queue.
func (s *Sub) Dropped() uint64 { return s.dropped.Load() }

// Received is the duration of signal delivered to the subscriber, and Since the time it has been subscribed: their
// ratio is the share of the time the subscriber was really served (1 for a subscription to a device that streams
// all the time, less when the provider only streams to it now and then).
func (s *Sub) Received() time.Duration { return time.Duration(s.got.Load()) }

// Since is how long the subscription has existed.
func (s *Sub) Since() time.Duration { return time.Since(s.started) }

// Fraction is Received over Since, at most 1.
func (s *Sub) Fraction() float64 {
	el := s.Since()
	if el <= 0 {
		return 0
	}
	return min(1, float64(s.Received())/float64(el))
}

// Close ends the subscription and gives back what is still queued.
func (s *Sub) Close() {
	s.once.Do(func() {
		h := s.h
		h.mu.Lock()
		list := h.subs[s.device]
		for i, x := range list {
			if x == s {
				h.subs[s.device] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
		if len(h.subs[s.device]) == 0 {
			delete(h.subs, s.device)
		}
		h.mu.Unlock()
		h.n.Add(-1)
		close(s.ch)
		for b := range s.ch {
			b.Release()
		}
	})
}

// Active reports whether anyone is subscribed (one atomic load: call it on the hot path).
func (h *Hub) Active() bool { return h.n.Load() > 0 }

// Publish copies b to every subscriber of device. b stays the caller's.
func (h *Hub) Publish(device string, b *driver.Block) {
	if h.n.Load() == 0 {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, s := range h.subs[device] {
		cp := h.copyOf(b)
		select {
		case s.ch <- cp:
			if b.Rate > 0 {
				s.got.Add(int64(time.Duration(b.Len()) * time.Second / time.Duration(b.Rate)))
			}
		default:
			s.dropped.Add(1)
			cp.Release()
		}
	}
}

func (h *Hub) copyOf(b *driver.Block) *driver.Block {
	size := len(b.Samples)
	v, ok := h.pool.Load(size)
	if !ok {
		v, _ = h.pool.LoadOrStore(size, driver.NewPool(size))
	}
	cp := v.(*driver.Pool).Get()
	cp.Format, cp.Seq, cp.CaptureNs, cp.Center, cp.Rate, cp.Retuned = b.Format, b.Seq, b.CaptureNs, b.Center, b.Rate, b.Retuned
	copy(cp.Samples, b.Samples)
	return cp
}

// Fits reports whether every frequency lies inside the usable part of a window of
// the given centre and rate: the edges roll off, so only UsableFraction of the
// band counts.
func Fits(freqsHz []int64, center int64, rate int) bool {
	half := int64(float64(rate) * UsableFraction / 2)
	for _, f := range freqsHz {
		d := f - center
		if d < 0 {
			d = -d
		}
		if d > half {
			return false
		}
	}
	return len(freqsHz) > 0
}

// UsableFraction is the part of the sample rate a window can use (the receivers' filters roll off at the edges).
const UsableFraction = 0.86
