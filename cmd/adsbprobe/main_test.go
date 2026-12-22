package main

import (
	"bytes"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/adsb"
	"github.com/jmceara/fd-sdr/internal/testtmp"
)

func options4(t *testing.T, argv ...string) options {
	t.Helper()
	o, err := parse(argv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return *o
}

func TestRun_SimulatedRecordingAndBack(t *testing.T) {
	path := filepath.Join(testtmp.Dir(t), "test.cu8")
	var out, log bytes.Buffer
	if err := run(t.Context(), options4(t, "-simulate", path, "-seconds", "1"), &out, &log); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), options4(t, "-file", path, "-mlat", "-squitters", "-stats", "0"), &out, &log); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 100 {
		t.Fatalf("%d messages printed\n%s", len(lines), log.String())
	}
	re := regexp.MustCompile(`^@[0-9A-F]{12}(8|9)[0-9A-F]{27};$`)
	for _, l := range lines {
		if !re.MatchString(l) {
			t.Fatalf("line %q", l)
		}
	}
	m := regexp.MustCompile(`(\d+)   DF17`).FindStringSubmatch(log.String())
	if m == nil {
		t.Fatalf("no summary:\n%s", log.String())
	}
	if n, _ := strconv.Atoi(m[1]); n != len(lines) {
		t.Errorf("%d DF17 in the summary, %d printed", n, len(lines))
	}
}

func TestListen_ServesTheChosenFormats(t *testing.T) {
	servers, err := listen(options{beast: "127.0.0.1:0", avr: "127.0.0.1:0"}, io.Discard)
	if err != nil || len(servers) != 2 {
		t.Fatal(len(servers), err)
	}
	f := &adsb.Frame{Len: 7, DF: 11}
	for i, want := range []string{"\x1a2", "*0000"} {
		c, err := net.Dial("tcp", servers[i].Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		got := make([]byte, len(want))
		done := make(chan error, 1)
		go func() { _, err := io.ReadFull(c, got); done <- err }()
		tick := time.NewTicker(5 * time.Millisecond)
	wait:
		for {
			select {
			case err := <-done:
				if err != nil || string(got) != want {
					t.Errorf("server %d: %q %v", i, got, err)
				}
				break wait
			case <-tick.C: // until the client is accepted
				servers[i].Publish(f)
			}
		}
		tick.Stop()
		c.Close()
		if err := servers[i].Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestParse_RefusesNonsense(t *testing.T) {
	for _, argv := range [][]string{{"-gain", "loud"}, {"file.cu8"}, {"-nope"}} {
		if _, err := parse(argv, io.Discard); err == nil {
			t.Errorf("%v accepted", argv)
		}
	}
}

func TestStatsLine(t *testing.T) {
	var a, b adsb.ReceiverStats
	b.Accepted, b.SignalSum, b.Noise, b.GainDB, b.Dropped = 200, 20, 0.001, 49.6, 1
	got := statsLine(a, b, 2*time.Second, time.Second)
	for _, want := range []string{"100 msg/s", "noise -30.0", "signal -10.0", "gain 49.6 dB", "LOST 0 samples, 1 blocks", "CPU 50 %"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q not in %q", want, got)
		}
	}
}
