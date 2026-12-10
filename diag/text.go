package diag

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// WriteText prints the report for a person. Serial numbers are part of it: check them before pasting it in public.
func (r Report) WriteText(w io.Writer) {
	fmt.Fprintf(w, "SDR diagnostic (%s/%s)\n\n", r.OS, r.Arch)
	tag := map[Level]string{OK: "[ok]  ", Info: "[info]", Warn: "[warn]", Fail: "[FAIL]"}
	for _, it := range r.Items {
		fmt.Fprintf(w, "%s %s\n", tag[it.Level], it.Title)
		for _, d := range it.Detail {
			fmt.Fprintf(w, "         %s\n", d)
		}
		for _, f := range it.Fix {
			fmt.Fprintf(w, "       > %s\n", f)
		}
	}
	fmt.Fprintln(w)
	if len(r.Devices) == 0 {
		fmt.Fprintln(w, "Dongles listed by the drivers: none")
	} else {
		fmt.Fprintln(w, "Dongles listed by the drivers:")
		for _, d := range r.Devices {
			fmt.Fprintf(w, "  %-9s %s  serial %s  %s\n", d.Driver, d.ID, orNone(d.Serial), d.Name)
		}
	}
	fmt.Fprintln(w)
	switch {
	case r.Failed():
		fmt.Fprintln(w, "Result: something stops the dongle from working; follow the lines that start with '>'.")
	case len(r.Devices) == 0:
		fmt.Fprintln(w, "Result: nothing is wrong with the software, but no dongle was found.")
	default:
		fmt.Fprintln(w, "Result: ready.")
	}
	fmt.Fprintln(w, strings.Repeat("-", 3), "Nothing was installed or changed. Run with -v for every place searched.")
}

// WriteJSON prints the report as indented JSON.
func (r Report) WriteJSON(w io.Writer) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(r)
}
