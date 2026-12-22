package eeprom

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Errors of the service; each has a stable code in the HTTP answers.
var (
	ErrNotFound   = errors.New("no such dongle: its place in the list changed, refresh the list")
	ErrNotRTLSDR  = errors.New("only RTL-SDR dongles have a serial that can be written here")
	ErrBadToken   = errors.New("the check has expired or was already used: start again")
	ErrConfirm    = errors.New("the confirmation does not match the serial the dongle will have")
	ErrSerialUsed = errors.New("another attached dongle already has this serial")
	ErrMismatch   = errors.New("the dongle at this place is not the one that was checked (its serial differs): refresh the list; a dongle renamed a moment ago keeps its old serial in the list until it is unplugged and plugged in again")
)

// Unit is one RTL-SDR dongle as its application's device manager lists it.
type Unit struct {
	// Index is the position in librtlsdr's list: the number rtl_eeprom takes with -d.
	Index  int    `json:"index"`
	Serial string `json:"serial"`
	// Name is the manufacturer and product as the driver lists them.
	Name string `json:"name,omitempty"`
	// Owner is who holds the dongle now: a module of the application or an external program the host knows of.
	Owner string `json:"owner,omitempty"`
	// Ours: the holder is a module of this application that Service.Release can stop.
	Ours bool `json:"ours,omitempty"`
	// External: a program outside this application holds it.
	External  bool `json:"external,omitempty"`
	Duplicate bool `json:"duplicate,omitempty"`
}

// Busy is one reason a dongle cannot be renamed now.
type Busy struct {
	// Kind is "claim" (a module of this or a sibling application), "process" (a known program is running) or
	// "open" (the dongle could not be opened).
	Kind   string `json:"kind"`
	Owner  string `json:"owner,omitempty"`
	PID    int    `json:"pid,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Service is the whole rename procedure of one application. Fields marked required must be set.
type Service struct {
	// Tool runs rtl_eeprom (zero value: discovered).
	Tool Tool
	// Dir keeps the EEPROM backups and the list of renames waiting for the dongle to be replugged. Required.
	Dir string
	// Units lists the RTL-SDR dongles the application knows, with who holds each. Required.
	Units func() []Unit
	// Rescan refreshes Units from the hardware and returns when done (after a replug). Optional.
	Rescan func(ctx context.Context)
	// Release stops the application's own module that holds the unit (Unit.Ours). Optional: without it a dongle
	// the application itself holds is only reported as in use.
	Release func(ctx context.Context, u Unit) error
	// OnRenamed is called once the new serial is seen after the replug, so the application can point its
	// configuration at it. It returns what it changed, for the person to read. Optional.
	OnRenamed func(oldSerial, newSerial string) []string
	// Probe tries to open the unit (default OpenProbe). Holders lists the programs that hold dongles (default:
	// the running processes). Tests replace both.
	Probe   func(ctx context.Context, index int) error
	Holders func(ctx context.Context) ([]Holder, error)
	Logf    func(format string, args ...any)
	Now     func() time.Time
	// GOOS names the system for the installation hint (default runtime.GOOS).
	GOOS string

	mu      sync.Mutex // one operation at a time
	tokMu   sync.Mutex
	tokens  map[string]ticket
	pending []Pending
	loaded  bool
}

// ticket is what a passed Check allows: one write to one dongle.
type ticket struct {
	index   int
	serial  string
	expires time.Time
}

// TokenTTL is how long a passed Check allows the write.
const TokenTTL = 5 * time.Minute

// releaseWait is how long Check waits for a released dongle to show as free.
const releaseWait = 10 * time.Second

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf(f, a...)
	}
}

func (s *Service) goos() string {
	if s.GOOS != "" {
		return s.GOOS
	}
	return runtime.GOOS
}

// Status is what the interface needs to decide whether to offer the rename.
type Status struct {
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	OS        string `json:"os"`
	Hint      string `json:"hint,omitempty"`
	// Pending are the renames written to a dongle that has not shown its new serial yet.
	Pending []Pending `json:"pending"`
}

// Pending is a rename waiting for the dongle to be unplugged and plugged in again.
type Pending struct {
	Old   string    `json:"old"`
	New   string    `json:"new"`
	Index int       `json:"index"`
	At    time.Time `json:"at"`
}

// Status reports whether rtl_eeprom is available, how to get it when it is not, and the renames waiting.
func (s *Service) Status() Status {
	st := Status{OS: s.goos(), Pending: s.Pending()}
	if p, err := s.Tool.Program(); err == nil {
		st.Available, st.Path = true, p
	} else {
		st.Hint = InstallHint(st.OS)
	}
	return st
}

// CheckRequest names the dongle: the pair the interface got from the list.
type CheckRequest struct {
	Index  int    `json:"index"`
	Serial string `json:"serial"`
	// Release asks the application to stop its own module that holds the dongle first.
	Release bool `json:"release,omitempty"`
}

// CheckResult is the answer of Check.
type CheckResult struct {
	// Free: nothing holds the dongle and it opened. Only then Token is set.
	Free  bool   `json:"free"`
	Token string `json:"token,omitempty"`
	Unit  Unit   `json:"unit"`
	Busy  []Busy `json:"busy,omitempty"`
	// CanRelease: the only holder is a module of this application, which the person may let the application stop.
	CanRelease bool `json:"can_release,omitempty"`
	// Current is what the EEPROM holds now (only when Free).
	Current *Config `json:"current,omitempty"`
	// Taken lists the serials of the other attached dongles, which the new serial cannot be.
	Taken []string `json:"taken,omitempty"`
}

func (s *Service) find(req CheckRequest) (Unit, []Unit, error) {
	all := s.Units()
	for _, u := range all {
		if u.Index == req.Index && (u.Serial == req.Serial) {
			return u, all, nil
		}
	}
	for _, u := range all {
		if u.Index == req.Index {
			return Unit{}, all, ErrMismatch
		}
	}
	return Unit{}, all, ErrNotFound
}

// busyReasons collects why u cannot be written now: claims, known programs, a failed open.
func (s *Service) busyReasons(ctx context.Context, u Unit) []Busy {
	var out []Busy
	if u.Owner != "" || u.External {
		out = append(out, Busy{Kind: "claim", Owner: u.Owner})
	}
	holders := s.Holders
	if holders == nil {
		holders = func(ctx context.Context) ([]Holder, error) {
			list, err := Processes(ctx)
			return FindHolders(list), err
		}
	}
	if hs, err := holders(ctx); err == nil {
		for _, h := range hs {
			out = append(out, Busy{Kind: "process", Owner: h.Name, PID: h.PID})
		}
	} else {
		s.logf("eeprom: the process list could not be read: %v", err)
	}
	if len(out) == 0 { // opening is the last test: a unit already known to be busy need not be opened
		probe := s.Probe
		if probe == nil {
			probe = OpenProbe
		}
		if err := probe(ctx, u.Index); err != nil {
			out = append(out, Busy{Kind: "open", Detail: err.Error()})
		}
	}
	return out
}

// Check is the first step: it finds out whether the dongle can be renamed and, when it can, returns the ticket the
// write requires. It reads the EEPROM (read only) so the person sees what the dongle holds now.
func (s *Service) Check(ctx context.Context, req CheckRequest) (CheckResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.Tool.Program(); err != nil {
		return CheckResult{}, err
	}
	u, all, err := s.find(req)
	if err != nil {
		return CheckResult{}, err
	}
	res := CheckResult{Unit: u}
	for _, o := range all {
		if o.Index != u.Index && o.Serial != "" {
			res.Taken = append(res.Taken, o.Serial)
		}
	}
	res.Busy = s.busyReasons(ctx, u)
	if len(res.Busy) > 0 && req.Release && u.Ours && s.Release != nil && len(res.Busy) == 1 && res.Busy[0].Kind == "claim" {
		if err := s.Release(ctx, u); err != nil {
			res.Busy[0].Detail = err.Error()
		} else {
			s.logf("eeprom: %s released for the rename of dongle %d", u.Owner, u.Index)
			res.Busy = nil
			deadline := s.now().Add(releaseWait)
			for {
				u2, _, err := s.find(req)
				if err == nil && u2.Owner == "" && !u2.External {
					u = u2
					res.Unit = u2
					break
				}
				if !s.now().Before(deadline) {
					break
				}
				select {
				case <-ctx.Done():
					return CheckResult{}, ctx.Err()
				case <-time.After(200 * time.Millisecond):
				}
			}
			res.Busy = s.busyReasons(ctx, u)
		}
	}
	if len(res.Busy) > 0 {
		res.CanRelease = u.Ours && s.Release != nil && len(res.Busy) == 1 && res.Busy[0].Kind == "claim"
		return res, nil
	}
	cur, err := s.Tool.Read(ctx, u.Index)
	if err != nil {
		if errors.Is(err, ErrBusy) { // the tool lost the race to a program the scan does not know
			res.Busy = []Busy{{Kind: "open", Detail: err.Error()}}
			return res, nil
		}
		return res, err
	}
	if u.Serial != "" && cur.Serial != u.Serial {
		return res, fmt.Errorf("%w (the list says %q, the EEPROM %q)", ErrMismatch, u.Serial, cur.Serial)
	}
	res.Current = &cur
	res.Free = true
	res.Token = s.issue(ticket{index: u.Index, serial: u.Serial, expires: s.now().Add(TokenTTL)})
	return res, nil
}

func (s *Service) issue(t ticket) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // the system's random source failing is not a state to continue in
	}
	tok := hex.EncodeToString(b[:])
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	if s.tokens == nil {
		s.tokens = map[string]ticket{}
	}
	for k, v := range s.tokens {
		if v.expires.Before(s.now()) {
			delete(s.tokens, k)
		}
	}
	s.tokens[tok] = t
	return tok
}

func (s *Service) redeem(tok string) (ticket, bool) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	t, ok := s.tokens[tok]
	delete(s.tokens, tok)
	return t, ok && !t.expires.Before(s.now())
}

// ApplyRequest is the second step: what to write and the person's typed confirmation.
type ApplyRequest struct {
	Token        string `json:"token"`
	Serial       string `json:"serial,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Product      string `json:"product,omitempty"`
	// Confirm is the serial the dongle will have after the write, typed by the person.
	Confirm string `json:"confirm"`
}

// ApplyResult is what was written.
type ApplyResult struct {
	Old          Config `json:"old"`
	New          Config `json:"new"`
	OldSerial    string `json:"old_serial"`
	Serial       string `json:"serial"`
	Manufacturer string `json:"manufacturer"`
	Product      string `json:"product"`
	// Backup is the file with the whole EEPROM as it was.
	Backup string `json:"backup"`
	// Restore is the command that puts the backup back.
	Restore string `json:"restore"`
	// Replug: the new strings show only after the dongle is unplugged and plugged in again.
	Replug bool `json:"replug"`
}

// Apply writes the changes. It repeats the free test (a module may have taken the dongle since the check), saves
// the EEPROM, writes only the fields asked for and reads the EEPROM back.
func (s *Service) Apply(ctx context.Context, req ApplyRequest) (ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prog, err := s.Tool.Program()
	if err != nil {
		return ApplyResult{}, err
	}
	tk, ok := s.redeem(req.Token)
	if !ok {
		return ApplyResult{}, ErrBadToken
	}
	chg := Change{Serial: req.Serial, Manufacturer: req.Manufacturer, Product: req.Product}
	if chg.Serial != "" && !ValidSerial(chg.Serial) {
		return ApplyResult{}, ErrBadSerial
	}
	for _, t := range []string{chg.Manufacturer, chg.Product} {
		if t != "" && !ValidText(t) {
			return ApplyResult{}, ErrBadText
		}
	}
	u, all, err := s.find(CheckRequest{Index: tk.index, Serial: tk.serial})
	if err != nil {
		return ApplyResult{}, err
	}
	final := cmpOr(chg.Serial, u.Serial)
	if final == "" {
		return ApplyResult{}, ErrBadSerial
	}
	if req.Confirm != final {
		return ApplyResult{}, ErrConfirm
	}
	for _, o := range all {
		if o.Index != u.Index && o.Serial != "" && sameSerial(o.Serial, chg.Serial) {
			return ApplyResult{}, ErrSerialUsed
		}
	}
	if b := s.busyReasons(ctx, u); len(b) > 0 {
		return ApplyResult{}, &BusyError{Busy: b}
	}
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return ApplyResult{}, fmt.Errorf("eeprom: backup folder: %w", err)
	}
	backup := BackupPath(s.Dir, s.now(), u.Serial, u.Index)
	old, err := s.Tool.Dump(ctx, u.Index, backup)
	if err != nil {
		return ApplyResult{}, err
	}
	if u.Serial != "" && old.Serial != u.Serial {
		return ApplyResult{}, fmt.Errorf("%w (the list says %q, the EEPROM %q)", ErrMismatch, u.Serial, old.Serial)
	}
	// Only what changes is written.
	if chg.Serial == old.Serial {
		chg.Serial = ""
	}
	if chg.Manufacturer == old.Manufacturer {
		chg.Manufacturer = ""
	}
	if chg.Product == old.Product {
		chg.Product = ""
	}
	if chg.empty() {
		return ApplyResult{}, ErrNoChange
	}
	res := ApplyResult{Old: old, OldSerial: old.Serial, Backup: backup, Replug: true,
		Restore: fmt.Sprintf(`%s -d %d -w "%s"`, strings.TrimSuffix(filepath.Base(prog), ".exe"), u.Index, backup)}
	s.logf("eeprom: writing dongle %d (serial %q): %+v, backup %s", u.Index, old.Serial, chg, backup)
	if err := s.Tool.Write(ctx, u.Index, chg); err != nil {
		return res, fmt.Errorf("%w (backup kept in %s)", err, backup)
	}
	got, err := s.Tool.Read(ctx, u.Index)
	if err != nil {
		return res, fmt.Errorf("the write ended but the EEPROM could not be read back (backup in %s): %w", backup, err)
	}
	want := old
	if chg.Serial != "" {
		want.Serial = chg.Serial
	}
	if chg.Manufacturer != "" {
		want.Manufacturer = chg.Manufacturer
	}
	if chg.Product != "" {
		want.Product = chg.Product
	}
	if got.Serial != want.Serial || got.Manufacturer != want.Manufacturer || got.Product != want.Product {
		return res, fmt.Errorf("the EEPROM reads back %q / %q / %q, not %q / %q / %q: restore the backup (%s)",
			got.Manufacturer, got.Product, got.Serial, want.Manufacturer, want.Product, want.Serial, res.Restore)
	}
	res.New, res.Serial, res.Manufacturer, res.Product = got, got.Serial, got.Manufacturer, got.Product
	if chg.Serial != "" && old.Serial != got.Serial {
		s.addPending(Pending{Old: old.Serial, New: got.Serial, Index: u.Index, At: s.now()})
	}
	return res, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// BusyError is returned by Apply when the dongle became busy after the check.
type BusyError struct{ Busy []Busy }

func (e *BusyError) Error() string { return "the dongle is in use: " + describeBusy(e.Busy) }

func describeBusy(b []Busy) string {
	s := ""
	for i, x := range b {
		if i > 0 {
			s += "; "
		}
		switch x.Kind {
		case "claim":
			s += "held by " + cmpOr(x.Owner, "another module")
		case "process":
			s += fmt.Sprintf("%s (process %d) is running", x.Owner, x.PID)
		default:
			s += "it could not be opened: " + x.Detail
		}
	}
	return s
}

// VerifyRequest asks whether the new serial shows after the replug.
type VerifyRequest struct {
	Serial string `json:"serial"`
}

// VerifyResult is the answer of Verify.
type VerifyResult struct {
	// Found: a dongle with the new serial is attached.
	Found bool `json:"found"`
	Index int  `json:"index"`
	// OldPresent: a dongle still shows the old serial (not replugged yet, or another one has it).
	OldPresent bool `json:"old_present"`
	// Updated is what the application changed in its configuration to follow the new serial.
	Updated []string `json:"updated,omitempty"`
}

// Verify rescans and looks for the new serial. When it is there, the application's configuration is pointed at it
// (OnRenamed) and the rename is no longer pending.
func (s *Service) Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !ValidSerial(req.Serial) {
		return VerifyResult{}, ErrBadSerial
	}
	if s.Rescan != nil {
		s.Rescan(ctx)
	}
	return s.reconcile(req.Serial), nil
}

func (s *Service) reconcile(serial string) VerifyResult {
	var res VerifyResult
	units := s.Units()
	for _, u := range units {
		if u.Serial == serial {
			res.Found, res.Index = true, u.Index
		}
	}
	var pend []Pending
	for _, p := range s.Pending() {
		if p.New == serial {
			pend = append(pend, p)
		}
	}
	for _, p := range pend {
		for _, u := range units {
			if u.Serial == p.Old {
				res.OldPresent = true
			}
		}
	}
	if !res.Found {
		return res
	}
	for _, p := range pend {
		if res.OldPresent {
			// another dongle still has the old serial: the configuration named an ambiguous unit; leave it to the person
			s.dropPending(p)
			continue
		}
		if s.OnRenamed != nil {
			res.Updated = append(res.Updated, s.OnRenamed(p.Old, p.New)...)
		}
		s.dropPending(p)
	}
	return res
}

// Reconcile checks the waiting renames against the units now listed and follows those whose dongle has been replugged. A
// host calls it from the place it lists dongles, so the configuration follows even when nobody presses Verify.
func (s *Service) Reconcile() []string {
	if len(s.Pending()) == 0 || !s.mu.TryLock() { // polled: never wait behind a write in progress
		return nil
	}
	defer s.mu.Unlock()
	var out []string
	for _, p := range s.Pending() {
		out = append(out, s.reconcile(p.New).Updated...)
	}
	return out
}

// Pending lists the renames written to a dongle that has not shown its new serial yet.
func (s *Service) Pending() []Pending {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	s.loadLocked()
	return slices.Clone(s.pending)
}

func (s *Service) pendingFile() string { return filepath.Join(s.Dir, "pending-renames.json") }

func (s *Service) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if b, err := os.ReadFile(s.pendingFile()); err == nil {
		_ = json.Unmarshal(b, &s.pending)
	}
	if s.pending == nil {
		s.pending = []Pending{}
	}
}

func (s *Service) saveLocked() {
	b, _ := json.Marshal(s.pending)
	if err := os.MkdirAll(s.Dir, 0o750); err == nil {
		if err := os.WriteFile(s.pendingFile(), b, 0o640); err != nil {
			s.logf("eeprom: cannot save the pending renames: %v", err)
		}
	}
}

func (s *Service) addPending(p Pending) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	s.loadLocked()
	s.pending = slices.DeleteFunc(s.pending, func(x Pending) bool { return x.New == p.New })
	s.pending = append(s.pending, p)
	s.saveLocked()
}

func (s *Service) dropPending(p Pending) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	s.loadLocked()
	s.pending = slices.DeleteFunc(s.pending, func(x Pending) bool { return x.New == p.New && x.Old == p.Old })
	s.saveLocked()
}
