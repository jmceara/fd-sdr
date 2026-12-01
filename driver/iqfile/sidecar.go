// Package iqfile records and replays raw IQ: a sample file (.cu8, .cs16 or
// .cf32, interleaved I,Q, little-endian for the wider formats) next to a JSON
// sidecar with the same base name (capture.cu8 + capture.json). The reader is a
// driver.Device that replays at the real rate or as fast as possible, so the
// whole airband engine runs in CI without hardware.
package iqfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// Sidecar describes a recording.
type Sidecar struct {
	CenterHz   int64     `json:"center_hz"`
	Rate       int       `json:"rate"`
	Format     string    `json:"format"` // "cu8", "cs16" or "cf32"
	CapturedAt time.Time `json:"captured_at"`
	// Samples is the number of complex samples written (filled by Writer.Close).
	Samples int64 `json:"samples,omitempty"`
	// Source is the recording device ID (for example "rtl-00000001").
	Source string `json:"source,omitempty"`
}

// ParseFormat maps "cu8", "cs16", "cf32" (any case) to a driver.Format.
func ParseFormat(s string) (driver.Format, error) {
	switch strings.ToLower(strings.TrimPrefix(s, ".")) {
	case "cu8":
		return driver.FormatCU8, nil
	case "cs16":
		return driver.FormatCS16, nil
	case "cf32":
		return driver.FormatCF32, nil
	}
	return 0, fmt.Errorf("iqfile: unknown sample format %q (cu8, cs16, cf32)", s)
}

// FormatOf returns the format named by the file extension.
func FormatOf(path string) (driver.Format, error) {
	return ParseFormat(filepath.Ext(path))
}

// SidecarPath is the sidecar of a sample file: same base name, ".json".
func SidecarPath(data string) string {
	return strings.TrimSuffix(data, filepath.Ext(data)) + ".json"
}

// Validate checks the fields a reader needs.
func (s Sidecar) Validate() error {
	if s.Rate <= 0 {
		return errors.New("iqfile: sidecar rate must be > 0")
	}
	if s.CenterHz <= 0 {
		return errors.New("iqfile: sidecar center_hz must be > 0")
	}
	if _, err := ParseFormat(s.Format); err != nil {
		return err
	}
	return nil
}

// ReadSidecar loads and validates a sidecar file.
func ReadSidecar(path string) (Sidecar, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Sidecar{}, fmt.Errorf("iqfile: %w", err)
	}
	var s Sidecar
	if err := json.Unmarshal(raw, &s); err != nil {
		return Sidecar{}, fmt.Errorf("iqfile: sidecar %s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return Sidecar{}, fmt.Errorf("%w (%s)", err, path)
	}
	return s, nil
}

// WriteSidecar writes the sidecar atomically (temporary file + rename).
func WriteSidecar(path string, s Sidecar) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("iqfile: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("iqfile: %w", err)
	}
	return nil
}
