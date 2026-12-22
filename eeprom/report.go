package eeprom

import "strings"

// Config is what rtl_eeprom reports about a dongle's EEPROM.
type Config struct {
	VendorID      string `json:"vendor_id,omitempty"`
	ProductID     string `json:"product_id,omitempty"`
	Manufacturer  string `json:"manufacturer"`
	Product       string `json:"product"`
	Serial        string `json:"serial"`
	SerialEnabled bool   `json:"serial_enabled"`
	BiasTeeOn     bool   `json:"bias_tee_always_on"`
}

// ParseReport reads the first "Current configuration" block of rtl_eeprom's output (a write prints the new one
// after it). It reports false when there is no block with a serial line: the tool could not read an EEPROM.
func ParseReport(out string) (Config, bool) {
	var c Config
	var seenSerial, inBlock bool
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Current configuration") {
			inBlock = true
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "New configuration") {
			break
		}
		if !inBlock {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Vendor ID":
			c.VendorID = v
		case "Product ID":
			c.ProductID = v
		case "Manufacturer":
			c.Manufacturer = v
		case "Product":
			c.Product = v
		case "Serial number":
			c.Serial, seenSerial = v, true
		case "Serial number enabled":
			c.SerialEnabled = strings.EqualFold(v, "yes")
		case "Bias Tee always on":
			c.BiasTeeOn = strings.EqualFold(v, "yes")
		}
	}
	return c, seenSerial
}

// dumped reports whether a read-only run saved the EEPROM. rtl_eeprom ends a run that changes nothing with exit
// status 1 even after a good dump, so the exit status alone cannot tell a failed read.
func dumped(out string) bool {
	return strings.Contains(out, "Dump to ") && strings.Contains(out, " successful.")
}

// tail keeps the last lines of a tool's output for an error message.
func tail(out string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r", "")), "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	return strings.Join(lines, " | ")
}
