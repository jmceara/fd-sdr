package device

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
)

// fakeSource lists a mutable set of units and opens driver/fake devices.
type fakeSource struct {
	mu       sync.Mutex
	units    []driver.Info
	openErr  map[string]error // by serial
	listErr  error
	lists    int
	opened   []*fake.Device
	targets  []Target
	maxBlock int
	onList   func(n int) // called with the list count (outside mu)
}

func (s *fakeSource) Driver() string { return "fake" }

func (s *fakeSource) List(context.Context) ([]driver.Info, error) {
	s.mu.Lock()
	s.lists++
	n, hook := s.lists, s.onList
	units, err := append([]driver.Info(nil), s.units...), s.listErr
	s.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	return units, err
}

func (s *fakeSource) Open(_ context.Context, t Target) (driver.Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targets = append(s.targets, t)
	if err := s.openErr[t.Info.Serial]; err != nil {
		return nil, err
	}
	d := fake.New(fake.Config{ID: t.Info.ID, BlockSamples: 64, MaxBlocks: s.maxBlock})
	s.opened = append(s.opened, d)
	return d, nil
}

func (s *fakeSource) set(units ...driver.Info) {
	s.mu.Lock()
	s.units = units
	s.mu.Unlock()
}

func (s *fakeSource) last() *fake.Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opened[len(s.opened)-1]
}

func unit(serial string) driver.Info {
	return driver.Info{Driver: "fake", ID: "fake-" + serial, Serial: serial, Name: "Fake"}
}

// clock never sleeps; it records waits.
type clock struct {
	mu    sync.Mutex
	waits []time.Duration
	block bool
}

func (c *clock) Now() time.Time { return time.Unix(0, 0) }

func (c *clock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.waits = append(c.waits, d)
	block := c.block
	c.mu.Unlock()
	if block {
		<-ctx.Done()
	}
	return ctx.Err()
}

func newManager(t *testing.T, src *fakeSource) (*Manager, <-chan Event, *clock) {
	t.Helper()
	clk := &clock{}
	m := New(Options{Sources: []Source{src}, clock: clk, seed: 5})
	ev, cancel := m.Subscribe(256)
	t.Cleanup(cancel)
	return m, ev, clk
}

// waitFor reads events until one matches.
func waitFor(t *testing.T, ev <-chan Event, what string, ok func(Event) bool) Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-ev:
			if ok(e) {
				return e
			}
		case <-deadline:
			t.Fatalf("no %s event", what)
		}
	}
}

func drain(ev <-chan Event) []Event {
	var out []Event
	for {
		select {
		case e := <-ev:
			out = append(out, e)
		default:
			return out
		}
	}
}

func state(t *testing.T, m *Manager, key string) State {
	t.Helper()
	e, ok := m.Get(key)
	if !ok {
		t.Fatalf("%s unknown", key)
	}
	return e.State
}

func TestDiscover_AddLoseAndReturn(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"), unit("B"))
	m, ev, _ := newManager(t, src)
	m.Discover(context.Background())
	snap := m.Snapshot()
	if len(snap) != 2 || snap[0].Key != "fake:A" || snap[1].Key != "fake:B" || snap[1].Index != 1 || snap[0].State != Detected {
		t.Fatalf("snapshot %+v", snap)
	}
	if got := drain(ev); len(got) != 2 || got[0].Kind != KindAdded {
		t.Fatalf("events %+v", got)
	}

	src.set(unit("B"))
	m.Discover(context.Background())
	if state(t, m, "fake:A") != Lost || state(t, m, "fake:B") != Detected {
		t.Fatal("A should be lost, B detected")
	}
	if e := drain(ev); len(e) != 1 || e[0].Kind != KindState || e[0].Prev != Detected || e[0].State != Lost {
		t.Fatalf("events %+v", e)
	}
	if _, err := m.Claim(context.Background(), "fake:A", OwnerAirband); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("claim of a lost unit: %v", err)
	}

	src.set(unit("A"), unit("B"))
	m.Discover(context.Background())
	if state(t, m, "fake:A") != Detected {
		t.Fatal("A did not come back")
	}
	// A failing listing keeps what was known.
	src.mu.Lock()
	src.listErr = driver.Unavailable("library missing")
	src.mu.Unlock()
	m.Discover(context.Background())
	if state(t, m, "fake:A") != Detected || len(drain(ev)) != 1 {
		t.Fatal("an unavailable driver must not mark its units lost")
	}
}

func TestClaim_ConflictingOwners(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	m, _, _ := newManager(t, src)
	m.Discover(context.Background())
	ctx := context.Background()
	if _, err := m.Claim(ctx, "fake:nope", OwnerAirband); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}
	l, err := m.Claim(ctx, "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	if state(t, m, "fake:A") != Running || l.Owner() != OwnerAirband || l.Key() != "fake:A" {
		t.Fatal("lease not running")
	}
	if _, err := m.Claim(ctx, "fake:A", OwnerADSB); !errors.Is(err, driver.ErrBusy) || !strings.Contains(err.Error(), "airband") {
		t.Fatalf("second owner: %v", err)
	}
	if again, err := m.Claim(ctx, "fake:A", OwnerAirband); err != nil || again != l {
		t.Fatalf("same owner should get the same lease: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if state(t, m, "fake:A") != Detected {
		t.Fatal("release did not free the device")
	}
	if err := l.SetCenter(1); err == nil {
		t.Fatal("closed lease accepted a command")
	}
	l2, err := m.Claim(ctx, "fake:A", OwnerADSB)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	_ = l2.Close()
}

func TestExternalOwner_BlocksClaimAndConflicts(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"), unit("B"))
	m, ev, _ := newManager(t, src)
	m.SetExternal([]ExternalClaim{{Driver: "fake", Index: 0, Owner: OwnerDump1090}, {Driver: "fake", Serial: "B", Index: -1, Owner: OwnerRTLAirband}})
	m.Discover(context.Background())
	for key, owner := range map[string]string{"fake:A": OwnerDump1090, "fake:B": OwnerRTLAirband} {
		e, _ := m.Get(key)
		if e.State != Busy || !e.External || e.Owner != owner {
			t.Fatalf("%s %+v", key, e)
		}
		if _, err := m.Claim(context.Background(), key, OwnerAirband); !errors.Is(err, driver.ErrBusy) || !strings.Contains(err.Error(), owner) {
			t.Fatalf("%s claim: %v", key, err)
		}
	}
	m.SetExternal(nil)
	if state(t, m, "fake:A") != Detected || state(t, m, "fake:B") != Detected {
		t.Fatal("dropping the reservations should free both")
	}
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	drain(ev)
	m.SetExternal([]ExternalClaim{{Index: -1, Driver: "fake", Serial: "A", Owner: OwnerDump1090}})
	c := waitFor(t, ev, "conflict", func(e Event) bool { return e.Kind == KindConflict })
	if c.Key != "fake:A" || c.Owner != OwnerDump1090 || state(t, m, "fake:A") != Running {
		t.Fatalf("conflict %+v", c)
	}
	// rtlsdr is the default driver of a claim.
	if (ExternalClaim{Index: 0}).matches(&entry{driver: "fake", Entry: Entry{Index: 0}}) {
		t.Fatal("an rtlsdr reservation matched another driver")
	}
}

func TestClaim_DriverSaysBusy(t *testing.T) {
	src := &fakeSource{openErr: map[string]error{"A": driver.ErrBusy}}
	src.set(unit("A"))
	m, _, _ := newManager(t, src)
	m.Discover(context.Background())
	if _, err := m.Claim(context.Background(), "fake:A", OwnerAirband); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("got %v", err)
	}
	if e, _ := m.Get("fake:A"); e.State != Busy || e.Err == "" || e.External {
		t.Fatalf("%+v", e)
	}
	src.mu.Lock()
	src.openErr = nil
	src.mu.Unlock()
	m.Discover(context.Background())
	if state(t, m, "fake:A") != Detected {
		t.Fatal("next discovery should allow a retry")
	}
}

func TestDuplicateSerials_WarnAndOpenByIndex(t *testing.T) {
	src := &fakeSource{}
	a, b := unit("00000001"), unit("00000001")
	b.ID = "fake-second"
	src.set(a, b)
	m, ev, _ := newManager(t, src)
	m.Discover(context.Background())
	snap := m.Snapshot()
	if len(snap) != 2 || snap[0].Key != "fake:00000001" || snap[1].Key != "fake:00000001#2" || !snap[0].Duplicate || !snap[1].Duplicate {
		t.Fatalf("%+v", snap)
	}
	dups := 0
	for _, e := range drain(ev) {
		if e.Kind == KindDuplicate {
			dups++
		}
	}
	if dups != 1 {
		t.Fatalf("%d duplicate warnings", dups)
	}
	m.Discover(context.Background())
	for _, e := range drain(ev) {
		if e.Kind == KindDuplicate {
			t.Fatal("the warning repeats on every discovery")
		}
	}
	l, err := m.Claim(context.Background(), "fake:00000001#2", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	src.mu.Lock()
	tg := src.targets[0]
	src.mu.Unlock()
	if !tg.Duplicate || tg.Index != 1 {
		t.Fatalf("target %+v", tg)
	}
}

type chanSink chan *driver.Block

func (c chanSink) Push(b *driver.Block) {
	select {
	case c <- b:
	default:
		b.Release()
	}
}

func TestLease_ReconnectsAfterLossAndRestoresSettings(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	m, ev, clk := newManager(t, src)
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetCenter(119650000); err != nil {
		t.Fatal(err)
	}
	if err := l.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: 30}); err != nil {
		t.Fatal(err)
	}
	sink := make(chanSink, 4)
	if err := l.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	if err := l.Start(context.Background(), sink); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("second Start: %v", err)
	}
	first := <-sink
	if first.Center != 119650000 {
		t.Fatalf("centre %d", first.Center)
	}
	first.Release()

	// The unit vanishes, is absent for one reconnection attempt, then returns.
	src.mu.Lock()
	src.units = nil
	base := src.lists
	src.onList = func(n int) {
		if n == base+1 { // this listing is already copied (empty); the next one has A
			src.mu.Lock()
			src.units = []driver.Info{unit("A")}
			src.mu.Unlock()
		}
	}
	src.mu.Unlock()
	src.last().Lose()

	waitFor(t, ev, "reconnecting", func(e Event) bool { return e.Kind == KindState && e.State == Reconnecting })
	waitFor(t, ev, "running again", func(e Event) bool { return e.Kind == KindState && e.State == Running })
	en, _ := m.Get("fake:A")
	if en.Reconnects != 1 || en.State != Running {
		t.Fatalf("%+v", en)
	}
	src.mu.Lock()
	opened := len(src.opened)
	src.mu.Unlock()
	if opened != 2 {
		t.Fatalf("opened %d devices", opened)
	}
	clk.mu.Lock()
	waits := append([]time.Duration(nil), clk.waits...)
	clk.mu.Unlock()
	if len(waits) != 2 || waits[1] < waits[0] {
		t.Fatalf("waits %v", waits)
	}

	// Blocks resume from the new device, with the stored centre, Seq monotonic.
	var prev uint64
	for i := range 8 {
		b := <-sink
		if b.Center != 119650000 {
			t.Fatalf("centre after reconnect %d", b.Center)
		}
		if i > 0 && b.Seq <= prev {
			t.Fatalf("Seq went back: %d after %d", b.Seq, prev)
		}
		prev = b.Seq
		b.Release()
	}
}

func TestLease_CloseDuringReconnect(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	m, ev, clk := newManager(t, src)
	clk.block = true
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Start(context.Background(), make(chanSink, 4)); err != nil {
		t.Fatal(err)
	}
	src.last().Lose()
	waitFor(t, ev, "attempt", func(e Event) bool { return e.Kind == KindReconnectAttempt && e.Attempt == 1 })
	if err := l.SetCenter(121500000); err != nil {
		t.Fatalf("setting while reconnecting: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if st := state(t, m, "fake:A"); st != Detected {
		t.Fatalf("after close %v", st)
	}
}

// A stream that breaks right after each opening is tried less and less often.
func TestLease_WaitsGrowWhileTheStreamDoesNotLast(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	m, ev, clk := newManager(t, src) // its time stands still: no stream ever lasts
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.Start(context.Background(), make(chanSink, 4)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		src.last().Lose()
		waitFor(t, ev, "running again", func(e Event) bool { return e.Kind == KindState && e.Prev == Reconnecting && e.State == Running })
	}
	clk.mu.Lock()
	defer clk.mu.Unlock()
	if w := clk.waits; len(w) != 3 || w[1] < 3*w[0]/2 || w[2] < 3*w[1]/2 {
		t.Fatalf("waits %v", w)
	}
}

func TestLease_NormalEndIsNotALoss(t *testing.T) {
	src := &fakeSource{maxBlock: 2}
	src.set(unit("A"))
	m, ev, _ := newManager(t, src)
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.Start(context.Background(), make(chanSink, 4)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ev, "ended", func(e Event) bool { return e.Kind == KindEnded })
	if state(t, m, "fake:A") != Running {
		t.Fatal("a normal end must not reconnect")
	}
}

func TestDiscover_IgnoresAnUnnamedEntryAtAHeldIndex(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	m, _, _ := newManager(t, src)
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// Windows lists a unit we hold without its strings.
	src.set(driver.Info{Driver: "fake", ID: "fake-idx0"})
	m.Discover(context.Background())
	if len(m.Snapshot()) != 1 || state(t, m, "fake:A") != Running {
		t.Fatalf("%+v", m.Snapshot())
	}
}

func TestRun_PeriodicAndOnDemand(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("A"))
	clk := &clock{block: true}
	m := New(Options{Sources: []Source{src}, clock: clk})
	listed := make(chan int, 8)
	src.onList = func(n int) { listed <- n }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	if n := <-listed; n != 1 {
		t.Fatalf("first pass %d", n)
	}
	m.Rescan()
	if n := <-listed; n != 2 {
		t.Fatalf("rescan pass %d", n)
	}
	cancel()
	<-done
	clk.mu.Lock()
	defer clk.mu.Unlock()
	if len(clk.waits) == 0 || clk.waits[0] != DefaultInterval {
		t.Fatalf("waits %v", clk.waits)
	}
}

func TestStateAndKindNames(t *testing.T) {
	for s, want := range map[State]string{Detected: "detected", Connecting: "connecting", Running: "running",
		Reconnecting: "reconnecting", Lost: "lost", Busy: "busy", 0: "unknown"} {
		if s.String() != want {
			t.Errorf("%d: %q", s, s.String())
		}
	}
	if KindReconnectAttempt.String() != "reconnect_attempt" || Kind(0).String() != "unknown" {
		t.Fatal("kind names")
	}
}

// readerSource opens fake devices wrapped so they read the antenna feed back, like Airspy and SoapySDR.
type readerDevice struct {
	*fake.Device
	on atomicBool
}

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (d *readerDevice) SetBiasTee(on bool) error {
	d.on.mu.Lock()
	d.on.v = on
	d.on.mu.Unlock()
	return nil
}

func (d *readerDevice) BiasTee() (bool, error) {
	d.on.mu.Lock()
	defer d.on.mu.Unlock()
	return d.on.v, nil
}

type readerSource struct{ fakeSource }

func (s *readerSource) Open(ctx context.Context, t Target) (driver.Device, error) {
	d, err := s.fakeSource.Open(ctx, t)
	if err != nil {
		return nil, err
	}
	return &readerDevice{Device: d.(*fake.Device)}, nil
}

// A lease reads the antenna feed back only when the device behind it can; a plain device is not a reader.
func TestLease_BiasTeeReadBackFollowsTheDevice(t *testing.T) {
	plain := &fakeSource{}
	plain.set(unit("A"))
	m, _, _ := newManager(t, plain)
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.CanReadBiasTee() {
		t.Error("a device without read-back reports CanReadBiasTee")
	}
	if _, err := l.BiasTee(); err == nil {
		t.Error("BiasTee on a device without read-back succeeded")
	}

	rs := &readerSource{}
	rs.set(unit("B"))
	m2 := New(Options{Sources: []Source{rs}, clock: &clock{}, seed: 5})
	m2.Discover(context.Background())
	l2, err := m2.Claim(context.Background(), "fake:B", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if !l2.CanReadBiasTee() {
		t.Fatal("a reader device is not reported as one")
	}
	if err := l2.SetBiasTee(true); err != nil {
		t.Fatal(err)
	}
	if on, err := l2.BiasTee(); err != nil || !on {
		t.Errorf("read-back %v %v, want true", on, err)
	}
}

// sizerDevice records the block length it is given (driver.BlockSizer, like the RTL-SDR driver).
type sizerDevice struct {
	*fake.Device
	mu  sync.Mutex
	dur time.Duration
}

func (d *sizerDevice) SetBlockDuration(dur time.Duration) {
	d.mu.Lock()
	d.dur = dur
	d.mu.Unlock()
}

func (d *sizerDevice) blockDuration() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dur
}

type sizerSource struct {
	fakeSource
	devs []*sizerDevice
}

func (s *sizerSource) Open(ctx context.Context, t Target) (driver.Device, error) {
	d, err := s.fakeSource.Open(ctx, t)
	if err != nil {
		return nil, err
	}
	sd := &sizerDevice{Device: d.(*fake.Device)}
	s.mu.Lock()
	s.devs = append(s.devs, sd)
	s.mu.Unlock()
	return sd, nil
}

// The block length set on a lease reaches the device and the device reopened after a loss.
func TestLease_BlockDurationSurvivesReconnect(t *testing.T) {
	src := &sizerSource{}
	src.set(unit("A"))
	m := New(Options{Sources: []Source{src}, clock: &clock{}, seed: 5})
	ev, cancel := m.Subscribe(256)
	defer cancel()
	m.Discover(context.Background())
	l, err := m.Claim(context.Background(), "fake:A", OwnerAirband)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetBlockDuration(80 * time.Millisecond)
	sink := make(chanSink, 4)
	if err := l.Start(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	(<-sink).Release()
	src.mu.Lock()
	first := src.devs[0]
	src.mu.Unlock()
	if got := first.blockDuration(); got != 80*time.Millisecond {
		t.Fatalf("device block length %v", got)
	}
	first.Lose()
	waitFor(t, ev, "reconnecting", func(e Event) bool { return e.Kind == KindState && e.State == Reconnecting })
	waitFor(t, ev, "running again", func(e Event) bool { return e.Kind == KindState && e.State == Running })
	src.mu.Lock()
	again := src.devs[len(src.devs)-1]
	n := len(src.devs)
	src.mu.Unlock()
	if n != 2 || again.blockDuration() != 80*time.Millisecond {
		t.Fatalf("%d devices, reopened one has %v", n, again.blockDuration())
	}
}

func TestExternalClaimBySerial_RegressionOtherDriverAndCase(t *testing.T) {
	src := &fakeSource{}
	src.set(unit("c8524e5dca224ad1"))
	m, _, _ := newManager(t, src)
	m.SetExternal([]ExternalClaim{{Driver: "airspyhf", Serial: "C8524E5DCA224AD1", Index: -1, Owner: "Datalink"}})
	m.Discover(context.Background())
	if e, _ := m.Get("fake:c8524e5dca224ad1"); e.State != Busy || e.Owner != "Datalink" {
		t.Fatalf("a serial claim must match whatever driver lists the unit, ignoring case: %+v", e)
	}
}
