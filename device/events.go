// Ported from SatWebReceiver crates/swr-device/src/events.rs and lifecycle.rs (relicensed under Apache-2.0 by its author).

package device

import (
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// State is where a device is in its life.
type State uint8

const (
	// Detected: listed by its driver, nobody owns it.
	Detected State = iota + 1
	// Connecting: a claim is opening it.
	Connecting
	// Running: open and owned by a lease.
	Running
	// Reconnecting: the lease's stream broke; the same identity is being reopened.
	Reconnecting
	// Lost: no longer listed (unplugged, server gone).
	Lost
	// Busy: held by another program (an injected external owner, or the
	// driver refused to open it).
	Busy
)

// String returns the lower-case name used in the API and logs.
func (s State) String() string {
	switch s {
	case Detected:
		return "detected"
	case Connecting:
		return "connecting"
	case Running:
		return "running"
	case Reconnecting:
		return "reconnecting"
	case Lost:
		return "lost"
	case Busy:
		return "busy"
	}
	return "unknown"
}

// Kind tells what an Event reports.
type Kind uint8

const (
	// KindAdded: a device was listed for the first time.
	KindAdded Kind = iota + 1
	// KindState: a device changed state (Prev → State); the planner re-plans
	// on Lost/Reconnecting and when a device comes back.
	KindState
	// KindDuplicate: two units of a driver report the same serial; the UI
	// tells the user to give them unique serials.
	KindDuplicate
	// KindReconnectAttempt: a reconnection wait started (Attempt, NextIn).
	KindReconnectAttempt
	// KindEnded: a lease's stream ended normally (an IQ file at its end).
	KindEnded
	// KindConflict: an external program was declared on a device a lease holds.
	KindConflict
)

// String names the kind.
func (k Kind) String() string {
	switch k {
	case KindAdded:
		return "added"
	case KindState:
		return "state"
	case KindDuplicate:
		return "duplicate"
	case KindReconnectAttempt:
		return "reconnect_attempt"
	case KindEnded:
		return "ended"
	case KindConflict:
		return "conflict"
	}
	return "unknown"
}

// Event is one change, delivered to every subscriber without blocking the
// manager (a full subscriber channel drops it; Dropped counts). A consumer
// that must not miss anything re-reads Snapshot on every event.
type Event struct {
	Kind    Kind
	Key     string
	Info    driver.Info
	Prev    State
	State   State
	Owner   string
	Err     error
	Attempt int           // KindReconnectAttempt: 1, 2, …
	NextIn  time.Duration // KindReconnectAttempt: wait before the attempt
}
