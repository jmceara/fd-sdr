package soapy

import "sync/atomic"

// The transmit side of the mock: a radio with a TX range, two ports and a writer that records.

func (m *mockLib) txFreqRange(handle) (float64, float64) {
	m.rec("txrange")
	if m.noTx {
		return 0, 0
	}
	return 1e6, 3.5e9
}
func (m *mockLib) txSampleRates(handle) []float64 {
	if m.noTx {
		return nil
	}
	return []float64{4e6, 1e6, 2e6}
}
func (m *mockLib) txAntennas(handle) []string {
	if m.noTx {
		return nil
	}
	return []string{"BAND1", "BAND2"}
}
func (m *mockLib) txChannels(handle) int {
	if m.noTx {
		return 0
	}
	return 1
}
func (m *mockLib) txFullDuplex(handle) bool { return m.fullDuplex }
func (m *mockLib) txSetSampleRate(_ handle, r float64) int32 {
	m.rec("txrate %.0f", r)
	return 0
}
func (m *mockLib) txSetFrequency(_ handle, hz float64) int32 { m.rec("txfreq %.0f", hz); return 0 }
func (m *mockLib) txSetGain(_ handle, db float64) int32      { m.rec("txgain %.1f", db); return 0 }
func (m *mockLib) txSetAntenna(_ handle, n string) int32     { m.rec("txantenna %s", n); return 0 }
func (m *mockLib) txSetupStream(handle) (uintptr, string) {
	m.rec("txsetup")
	if m.txSetupErr != "" {
		return 0, m.txSetupErr
	}
	return 88, ""
}
func (m *mockLib) newWriter(handle, uintptr) writer { return &mockWriter{m: m} }

type mockWriter struct{ m *mockLib }

func (w *mockWriter) write(buf []complex64, flags int32, _ int) int32 {
	m := w.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writeFail != 0 {
		return m.writeFail
	}
	m.written = append(m.written, buf...)
	if flags&flagEndBurst != 0 {
		m.endBursts++
	}
	return int32(len(buf))
}

var _ = atomic.Int32{}
