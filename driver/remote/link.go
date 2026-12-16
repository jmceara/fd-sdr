package remote

import (
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// DefaultLinkWindow is how long Link averages before it judges the network.
const DefaultLinkWindow = 10 * time.Second

// Thresholds of Link: below slowShare of the nominal rate (or any lost block) the link is slow, and it is
// healthy again only at okShare with no loss, so a link at the edge does not flap.
const (
	slowShare = 0.9
	okShare   = 0.97
)

// LinkState is the judgement of the last complete window.
type LinkState struct {
	Ready    bool    `json:"ready"`     // at least one window was judged
	NeedMbps float64 `json:"need_mbps"` // the stream's nominal traffic
	GotMbps  float64 `json:"got_mbps"`  // what arrived in the last window
	Share    float64 `json:"share"`     // received ÷ nominal samples (1 = everything)
	Lost     uint64  `json:"lost"`      // blocks the driver reported lost (sequence gaps) in the last window
	Slow     bool    `json:"slow"`      // the network does not carry the stream
}

// Link tells a network that carries a remote stream from one that does not, from the samples that
// arrive and the blocks the driver reports lost. It is not safe for concurrent use: one stream feeds it.
type Link struct {
	window time.Duration
	t0     time.Time
	n      int64
	lost   uint64
	rate   int
	format driver.Format
	st     LinkState
}

// NewLink returns a judge that averages over window (0 = DefaultLinkWindow).
func NewLink(window time.Duration) *Link {
	if window <= 0 {
		window = DefaultLinkWindow
	}
	return &Link{window: window}
}

// Observe adds one block: its samples, the blocks lost just before it, its rate and format, at time now.
// A change of rate or format starts a new window.
func (l *Link) Observe(now time.Time, samples int, lost uint64, rate int, f driver.Format) {
	if rate <= 0 {
		return
	}
	if l.t0.IsZero() || rate != l.rate || f != l.format {
		l.t0, l.n, l.lost, l.rate, l.format = now, 0, 0, rate, f // the first block only marks the start
		return
	}
	l.n += int64(samples)
	l.lost += lost
	el := now.Sub(l.t0)
	if el < l.window {
		return
	}
	share := float64(l.n) / (float64(rate) * el.Seconds())
	slow := l.st.Slow
	switch {
	case share < slowShare || l.lost > 0:
		slow = true
	case share >= okShare:
		slow = false
	}
	need := Mbps(rate, f)
	l.st = LinkState{Ready: true, NeedMbps: need, GotMbps: need * share, Share: share, Lost: l.lost, Slow: slow}
	l.t0, l.n, l.lost = now, 0, 0
}

// State returns the judgement of the last complete window.
func (l *Link) State() LinkState { return l.st }
