package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/fake"
)

func neverOpen(t *testing.T) opener {
	return func(options) (driver.Transmitter, func(), error) {
		t.Error("the radio was opened")
		return nil, nil, errors.New("must not open")
	}
}

func TestDryRunByDefaultNeverOpensTheRadio(t *testing.T) {
	var out, errw bytes.Buffer
	code := run(context.Background(), []string{"-freq", "14050000", "-text", "CQ TEST", "-wpm", "20"}, &out, &errw, neverOpen(t))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	if !strings.Contains(out.String(), "DRY RUN") || !strings.Contains(out.String(), "done:") {
		t.Errorf("output: %s", out.String())
	}
}

func TestEnableNeedsABand(t *testing.T) {
	var out, errw bytes.Buffer
	if code := run(context.Background(), []string{"-enable", "-freq", "14050000"}, &out, &errw, neverOpen(t)); code != 2 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(errw.String(), "-band") {
		t.Errorf("%s", errw.String())
	}
}

func TestEnableTransmitsThroughTheGuard(t *testing.T) {
	tx := fake.NewTx(fake.TxConfig{})
	open := func(options) (driver.Transmitter, func(), error) { return tx, func() {}, nil }
	var out, errw bytes.Buffer
	args := []string{"-enable", "-band", "14000000-14350000", "-freq", "14050000", "-gain", "10", "-rate", "48000", "-text", "E", "-wpm", "30"}
	if code := run(context.Background(), args, &out, &errw, open); code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	center, rate, gain, _ := tx.Settings()
	if center != 14_050_000 || rate != 48000 || gain != 10 || len(tx.Recorded()) == 0 {
		t.Errorf("radio got %d Hz, %d S/s, %v dB, %d samples", center, rate, gain, len(tx.Recorded()))
	}
}

func TestFrequencyOutsideTheBandIsRefused(t *testing.T) {
	tx := fake.NewTx(fake.TxConfig{})
	open := func(options) (driver.Transmitter, func(), error) { return tx, func() {}, nil }
	var out, errw bytes.Buffer
	args := []string{"-enable", "-band", "14000000-14350000", "-freq", "7040000", "-gain", "10"}
	if code := run(context.Background(), args, &out, &errw, open); code != 1 {
		t.Errorf("exit %d", code)
	}
	if center, _, gain, _ := tx.Settings(); center != 0 || gain != 0 || len(tx.Recorded()) != 0 {
		t.Errorf("the radio was tuned to %d Hz, gain %v, %d samples", center, gain, len(tx.Recorded()))
	}
}

func TestBadInputs(t *testing.T) {
	for _, args := range [][]string{
		{}, {"-freq", "1", "-amp", "2"}, {"-freq", "1", "-mode", "voice"}, {"-freq", "1", "-text", "A #"},
	} {
		var out, errw bytes.Buffer
		if code := run(context.Background(), args, &out, &errw, neverOpen(t)); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if _, err := parseBand("5-1"); err == nil {
		t.Error("reversed band accepted")
	}
}
