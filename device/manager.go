// Ported from SatWebReceiver crates/swr-device/src/manager.rs and discovery.rs (relicensed under Apache-2.0 by its author).

// Package device discovers receivers, gives each one a single owner and
// reconnects lost ones. Drivers are reached through injected
// Sources, so the manager is tested with driver/fake and never imports the
// host; the host injects its external reservations (dump1090,
// rtl_airband) as ExternalClaims.
package device

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
	"git.jonis.com.br/jmaurin/fd-sdr/internal/backoff"
)

// DefaultInterval is the periodic discovery period.
const DefaultInterval = 10 * time.Second

// DefaultFullEvery is the longest time between two complete listings when a
// Probe reports nothing new (network devices are only seen by a listing).
const DefaultFullEvery = 5 * time.Minute

// Target is what a Source needs to open one listed unit.
type Target struct {
	Info  driver.Info
	Index int // position in the driver's list (the library index)
	// Duplicate: another unit of the driver reports the same serial, so the
	// source must open by Index (opening by serial would pick the first).
	Duplicate bool
}

// Source enumerates and opens the units of one driver.
type Source interface {
	Driver() string
	// List returns the units in library-index order. An ErrUnavailable error
	// (library missing) leaves the driver's entries untouched.
	List(ctx context.Context) ([]driver.Info, error)
	Open(ctx context.Context, t Target) (driver.Device, error)
}

// SourceFuncs adapts two functions to a Source.
type SourceFuncs struct {
	Name   string
	ListFn func(ctx context.Context) ([]driver.Info, error)
	OpenFn func(ctx context.Context, t Target) (driver.Device, error)
}

// Driver returns Name.
func (s SourceFuncs) Driver() string { return s.Name }

// List calls ListFn.
func (s SourceFuncs) List(ctx context.Context) ([]driver.Info, error) { return s.ListFn(ctx) }

// Open calls OpenFn.
func (s SourceFuncs) Open(ctx context.Context, t Target) (driver.Device, error) {
	return s.OpenFn(ctx, t)
}

// Options configures New.
type Options struct {
	Sources  []Source
	Interval time.Duration // periodic discovery (default 10 s)
	// Probe returns a cheap token of the attached hardware (USBProbe on
	// Linux); nil lists every source on each pass. Listing is not free:
	// SoapySDR loads its modules and every RTL-SDR is opened for its strings,
	// a few hundred milliseconds of CPU on a small board. With a Probe a
	// periodic pass lists only when the token changed, a unit is Busy without
	// an external owner (waiting for its program to let go), or FullEvery
	// passed; the first pass and Rescan always list.
	Probe      func() string
	FullEvery  time.Duration // with Probe: longest time between listings (default 5 min)
	BackoffMin time.Duration // reconnection: first wait (default 1 s)
	BackoffMax time.Duration // reconnection: longest wait (default 30 s)

	clock backoff.Clock // tests: virtual time
	seed  uint64
}

// Entry is the public view of one device.
type Entry struct {
	// Key is the identity: "<driver>:<serial>" (or "<driver>:<id>" without a
	// serial); the second and later units sharing a serial get "#2", "#3"….
	Key        string
	Info       driver.Info
	Index      int
	State      State
	Owner      string // lease owner, or the external program when External
	External   bool
	Duplicate  bool
	Err        string // last open/stream error
	Reconnects int
}

type entry struct {
	Entry
	driver   string
	listed   bool // present in the last successful listing of its driver
	conflict bool
	lease    *Lease
}

func (e *entry) target() Target {
	return Target{Info: e.Info, Index: e.Index, Duplicate: e.Duplicate}
}

// Manager owns the device table.
type Manager struct {
	o       Options
	sources map[string]Source
	trigger chan struct{}

	mu       sync.Mutex
	entries  map[string]*entry
	order    []string
	external []ExternalClaim
	subs     map[int]chan Event
	nextSub  int
	dropped  atomic.Uint64
}

// New creates a manager; call Discover once or Run for the periodic loop.
func New(o Options) *Manager {
	if o.Interval == 0 {
		o.Interval = DefaultInterval
	}
	if o.FullEvery == 0 {
		o.FullEvery = DefaultFullEvery
	}
	if o.clock == nil {
		o.clock = backoff.Real{}
	}
	m := &Manager{o: o, sources: map[string]Source{}, trigger: make(chan struct{}, 1),
		entries: map[string]*entry{}, subs: map[int]chan Event{}}
	for _, s := range o.Sources {
		m.sources[s.Driver()] = s
	}
	return m
}

// Subscribe returns a channel of events (buffer n, default 64) and its cancel.
func (m *Manager) Subscribe(n int) (<-chan Event, func()) {
	if n <= 0 {
		n = 64
	}
	ch := make(chan Event, n)
	m.mu.Lock()
	id := m.nextSub
	m.nextSub++
	m.subs[id] = ch
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

// Dropped counts events lost to full subscriber channels.
func (m *Manager) Dropped() uint64 { return m.dropped.Load() }

func (m *Manager) emitLocked(ev Event) {
	for _, ch := range m.subs {
		select {
		case ch <- ev:
		default:
			m.dropped.Add(1)
		}
	}
}

func (m *Manager) setStateLocked(e *entry, s State, err error) {
	if err != nil {
		e.Err = err.Error()
	} else if s == Running || s == Detected {
		e.Err = ""
	}
	if e.State == s {
		return
	}
	prev := e.State
	e.State = s
	m.emitLocked(Event{Kind: KindState, Key: e.Key, Info: e.Info, Prev: prev, State: s, Owner: e.Owner, Err: err})
}

// Snapshot returns every known device in discovery order.
func (m *Manager) Snapshot() []Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Entry, 0, len(m.order))
	for _, k := range m.order {
		out = append(out, m.entries[k].Entry)
	}
	return out
}

// Get returns one device.
func (m *Manager) Get(key string) (Entry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	if !ok {
		return Entry{}, false
	}
	return e.Entry, true
}

// Rescan asks Run for a discovery pass now (non-blocking).
func (m *Manager) Rescan() {
	select {
	case m.trigger <- struct{}{}:
	default:
	}
}

// Run discovers at once, then every Interval and on Rescan, until ctx ends.
// With a Probe the periodic passes skip the listing while nothing changed
// (see Options.Probe).
func (m *Manager) Run(ctx context.Context) {
	forced := true
	var token string
	var last time.Time
	for {
		if forced || m.needsListing(&token, last) {
			if m.o.Probe != nil {
				token = m.o.Probe()
			}
			m.Discover(ctx)
			last = m.o.clock.Now()
		}
		sctx, cancel := context.WithCancel(ctx)
		woken := make(chan bool, 1)
		go func() {
			select {
			case <-m.trigger:
				woken <- true
				cancel()
			case <-sctx.Done():
				woken <- false
			}
		}()
		_ = m.o.clock.Sleep(sctx, m.o.Interval)
		cancel()
		forced = <-woken
		if ctx.Err() != nil {
			return
		}
	}
}

// needsListing decides a periodic pass: always without a Probe; with one,
// when its token moved from *token, a unit waits for another program to
// release it, or the last listing (at last) is FullEvery old.
func (m *Manager) needsListing(token *string, last time.Time) bool {
	if m.o.Probe == nil {
		return true
	}
	if m.o.Probe() != *token || m.o.clock.Now().Sub(last) >= m.o.FullEvery {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.State == Busy && !e.External {
			return true
		}
	}
	return false
}

// listed is one unit of a listing with its identity.
type listed struct {
	key string
	t   Target
}

// identify gives every listed unit its key; units sharing a serial are
// Duplicate and numbered in list order.
func identify(drv string, infos []driver.Info) []listed {
	count := map[string]int{}
	for _, inf := range infos {
		if inf.Serial != "" {
			count[inf.Serial]++
		}
	}
	seen := map[string]int{}
	out := make([]listed, 0, len(infos))
	for i, inf := range infos {
		id := inf.Serial
		if id == "" {
			id = inf.ID
		}
		key := drv + ":" + id
		dup := inf.Serial != "" && count[inf.Serial] > 1
		if dup {
			seen[inf.Serial]++
			if n := seen[inf.Serial]; n > 1 {
				key += "#" + strconv.Itoa(n)
			}
		}
		out = append(out, listed{key: key, t: Target{Info: inf, Index: i, Duplicate: dup}})
	}
	return out
}

// Discover lists every source once and updates the table: new units are
// Detected (KindAdded), missing unowned ones Lost, returning ones Detected
// again. A unit a lease holds is judged by its stream, not by the listing (a
// held RTL-SDR is listed without strings on Windows): an unnamed entry at the
// index of a held unit of the same driver is ignored.
func (m *Manager) Discover(ctx context.Context) {
	type result struct {
		drv   string
		units []listed
	}
	var results []result
	for _, s := range m.o.Sources {
		infos, err := s.List(ctx)
		if err != nil {
			continue // unavailable or failing: keep what we knew
		}
		results = append(results, result{s.Driver(), identify(s.Driver(), infos)})
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range results {
		held := map[int]bool{}
		for _, k := range m.order {
			if e := m.entries[k]; e.driver == r.drv && e.lease != nil {
				held[e.Index] = true
			}
		}
		present := map[string]bool{}
		dupSerials := map[string]bool{}
		for _, u := range r.units {
			if u.t.Info.Serial == "" && held[u.t.Index] {
				if _, known := m.entries[u.key]; !known {
					continue
				}
			}
			present[u.key] = true
			e := m.entries[u.key]
			wasDup := e != nil && e.Duplicate
			if e == nil {
				e = &entry{driver: r.drv, Entry: Entry{Key: u.key, Info: u.t.Info, Index: u.t.Index, Duplicate: u.t.Duplicate}}
				e.listed = true
				m.entries[u.key] = e
				m.order = append(m.order, u.key)
				e.State = Detected
				m.emitLocked(Event{Kind: KindAdded, Key: u.key, Info: e.Info, State: Detected})
			} else {
				e.listed = true
				if e.lease == nil {
					e.Info, e.Index = u.t.Info, u.t.Index
				}
				if e.State == Lost {
					m.setStateLocked(e, Detected, nil)
				}
				if e.State == Busy && !e.External && e.lease == nil {
					m.setStateLocked(e, Detected, nil) // held elsewhere last time: retry allowed
				}
			}
			if u.t.Duplicate && !wasDup {
				dupSerials[u.t.Info.Serial] = true
			}
			e.Duplicate = u.t.Duplicate
		}
		for s := range dupSerials {
			m.emitLocked(Event{Kind: KindDuplicate, Key: r.drv + ":" + s, Info: driver.Info{Driver: r.drv, Serial: s}})
		}
		for _, k := range m.order {
			e := m.entries[k]
			if e.driver != r.drv || present[k] {
				continue
			}
			e.listed = false
			if e.lease == nil && e.State != Lost {
				m.setStateLocked(e, Lost, nil)
			}
		}
	}
	m.applyExternalLocked()
}

// lookup finds key in a fresh listing (used by reconnection).
func lookup(drv, key string, infos []driver.Info) (Target, bool) {
	for _, u := range identify(drv, infos) {
		if u.key == key {
			return u.t, true
		}
	}
	return Target{}, false
}

var errClosed = errors.New("device: lease closed")
