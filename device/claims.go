package device

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jmceara/fd-sdr/driver"
)

// Owners used across the products. Any string is accepted.
const (
	OwnerAirband    = "airband"
	OwnerADSB       = "adsb"
	OwnerDump1090   = "dump1090"
	OwnerRTLAirband = "rtl_airband-plugin"
	OwnerRFScan     = "rfscan"
)

// ExternalClaim declares a unit an external program uses, so the native
// receiver never opens it. The host builds these from its dump1090 /
// rtl_airband reservations (index 0 = dump1090, 1 = rtl_airband) and passes
// them in: this module never imports the host.
type ExternalClaim struct {
	Driver string // "rtlsdr" when empty
	Serial string // match by serial when set …
	Index  int    // … else by library index (position in the driver's list); < 0 = none
	Owner  string // shown as "in use by …"
}

func (c ExternalClaim) matches(e *entry) bool {
	drv := c.Driver
	if drv == "" {
		drv = "rtlsdr"
	}
	if c.Serial != "" {
		// A serial names the unit whatever driver lists it (the same HF+ is "airspyhf" for one receiver and a
		// SoapySDR unit for another).
		return strings.EqualFold(c.Serial, e.Info.Serial)
	}
	if drv != e.driver {
		return false
	}
	return c.Index >= 0 && c.Index == e.Index
}

// SetExternal replaces the external reservations (call again on hot-reload).
// Unleased matching devices become Busy; a leased one keeps running and a
// KindConflict event is raised.
func (m *Manager) SetExternal(claims []ExternalClaim) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.external = append([]ExternalClaim(nil), claims...)
	m.applyExternalLocked()
}

// applyExternalLocked recomputes the external owner of every entry.
func (m *Manager) applyExternalLocked() {
	for _, k := range m.order {
		e := m.entries[k]
		var owner string
		for _, c := range m.external {
			if c.matches(e) {
				owner = c.Owner
				break
			}
		}
		if e.lease != nil {
			if owner != "" && !e.conflict {
				e.conflict = true
				m.emitLocked(Event{Kind: KindConflict, Key: k, Info: e.Info, State: e.State, Owner: owner})
			}
			if owner == "" {
				e.conflict = false
			}
			continue
		}
		switch {
		case owner != "":
			e.External, e.Owner = true, owner
			if e.State != Lost {
				m.setStateLocked(e, Busy, nil)
			}
		case e.External:
			e.External, e.Owner = false, ""
			if e.State == Busy {
				m.setStateLocked(e, Detected, nil)
			}
		}
	}
}

// errNoSource: an entry whose driver has no Source (cannot happen through Discover).
var errNoSource = errors.New("device: no source for this driver")

// Claim gives owner exclusive use of the device key and opens it. It fails
// with ErrNotFound (unknown or Lost), ErrBusy (another lease, an external
// program, or the driver says the unit is held elsewhere) or the open error.
// The same owner claiming again gets its existing lease.
func (m *Manager) Claim(ctx context.Context, key, owner string) (*Lease, error) {
	m.mu.Lock()
	e := m.entries[key]
	switch {
	case e == nil:
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", driver.ErrNotFound, key)
	case e.lease != nil:
		l := e.lease
		m.mu.Unlock()
		if l.owner == owner {
			return l, nil
		}
		return nil, fmt.Errorf("%w: %s is claimed by %s", driver.ErrBusy, key, l.owner)
	case e.External:
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s is in use by %s", driver.ErrBusy, key, e.Owner)
	case e.State == Lost:
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s is not present", driver.ErrNotFound, key)
	}
	src := m.sources[e.driver]
	if src == nil {
		m.mu.Unlock()
		return nil, errNoSource
	}
	l := &Lease{m: m, key: key, owner: owner, src: src, info: e.Info}
	e.lease, e.Owner = l, owner
	t := e.target()
	m.setStateLocked(e, Connecting, nil)
	m.mu.Unlock()

	dev, err := src.Open(ctx, t)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.lease, e.Owner = nil, ""
		if errors.Is(err, driver.ErrBusy) {
			e.Owner = "another program"
			m.setStateLocked(e, Busy, err)
		} else {
			m.setStateLocked(e, Detected, err)
		}
		m.applyExternalLocked()
		return nil, err
	}
	l.inner = dev
	l.info = dev.Info()
	m.setStateLocked(e, Running, nil)
	return l, nil
}

// release is called by Lease.Close.
func (m *Manager) release(l *Lease) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[l.key]
	if e == nil || e.lease != l {
		return
	}
	e.lease, e.Owner, e.conflict = nil, "", false
	next := Detected
	if !e.listed {
		next = Lost
	}
	m.setStateLocked(e, next, nil)
	m.applyExternalLocked()
}
