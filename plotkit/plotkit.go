// Package plotkit is the one source of the spectrum and waterfall shared by the web interfaces built on
// this library: the JavaScript, the style sheet, the markup and the translations of the plots, the
// binary spectrum frame they read and the display settings (levels) they keep. It also holds the
// period filter of the pages that show counters (js/period.js), so every application picks a period
// the same way, and the shell of their settings pages (js/setshell.js: panels by area, search and the
// Cancel / Apply / Save bar), and the look of the page (js/appstyle.js: colour theme, layout and density, chosen
// by the user or followed from a host page that embeds it).
//
// A page uses it by composing its own files with the kit's (Overlay). What the page must provide to the
// scripts (the host contract) is listed in docs/en/plotkit.md. The kit holds nothing of any product:
// what depends on the receiver engine stays in the application.
package plotkit

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"testing/fstest"
)

//go:embed assets
var embedded embed.FS

// Scripts are the kit's script files, in the order a page loads them.
var Scripts = []string{"js/appstyle.js", "js/plotview.js", "js/spectrum.js", "js/waterfall.js", "js/levels.js", "js/period.js", "js/setshell.js", "js/identity.js"}

// Locales are the languages the kit is translated into.
var Locales = []string{"en", "pt", "es"}

// htmlMarkers maps a marker line of a host page to the fragment that replaces it.
var htmlMarkers = map[string]string{
	"<!--plotkit:plots-->":    "assets/html/plots.html",    // the bar, the band tabs and the panels
	"<!--plotkit:popups-->":   "assets/html/popups.html",   // the tooltip and the context menu
	"<!--plotkit:settings-->": "assets/html/settings.html", // the two waterfall switches of a settings page
}

const cssMarker = "/* plotkit:css */"

func asset(name string) ([]byte, error) { return embedded.ReadFile(name) }

// Overlay returns the web files of a page that uses the kit: the host's files, plus the kit's scripts,
// with every marker line of the host's .html files replaced by the kit's markup, the line
// "/* plotkit:css */" of its style sheets replaced by the kit's rules, and the kit's translations merged
// into locales/<lang>.json. A host file or translation key that collides with one of the kit's is an
// error: each thing has a single source.
func Overlay(host fs.FS) (fs.FS, error) {
	out := fstest.MapFS{}
	err := fs.WalkDir(host, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(host, p)
		if err != nil {
			return err
		}
		switch path.Ext(p) {
		case ".html":
			for marker, fragment := range htmlMarkers {
				if b, err = replaceLine(b, marker, fragment); err != nil {
					return err
				}
			}
		case ".css":
			if b, err = replaceLine(b, cssMarker, "assets/css/plotkit.css"); err != nil {
				return err
			}
		}
		out[p] = &fstest.MapFile{Data: b, Mode: 0o444}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("plotkit: %w", err)
	}
	for _, name := range Scripts {
		if _, taken := out[name]; taken {
			return nil, fmt.Errorf("plotkit: the host has its own %s", name)
		}
		b, err := asset("assets/" + name)
		if err != nil {
			return nil, fmt.Errorf("plotkit: %w", err)
		}
		out[name] = &fstest.MapFile{Data: b, Mode: 0o444}
	}
	for _, lang := range Locales {
		name := "locales/" + lang + ".json"
		own, ok := out[name]
		if !ok {
			continue
		}
		b, err := mergeLocale(own.Data, lang)
		if err != nil {
			return nil, fmt.Errorf("plotkit: %s: %w", name, err)
		}
		out[name] = &fstest.MapFile{Data: b, Mode: 0o444}
	}
	return out, nil
}

// replaceLine replaces every line that holds only marker (indentation aside) with the fragment file.
func replaceLine(b []byte, marker, fragment string) ([]byte, error) {
	if !bytes.Contains(b, []byte(marker)) {
		return b, nil
	}
	f, err := asset(fragment)
	if err != nil {
		return nil, err
	}
	f = bytes.TrimSuffix(f, []byte("\n"))
	lines := bytes.Split(b, []byte("\n"))
	for i, l := range lines {
		if strings.TrimSpace(string(l)) == marker {
			lines[i] = f
		}
	}
	return bytes.Join(lines, []byte("\n")), nil
}

// Translations returns the kit's strings of one language.
func Translations(lang string) (map[string]string, error) {
	b, err := asset("assets/locales/" + lang + ".json")
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func mergeLocale(host []byte, lang string) ([]byte, error) {
	all := map[string]string{}
	if err := json.Unmarshal(host, &all); err != nil {
		return nil, err
	}
	kit, err := Translations(lang)
	if err != nil {
		return nil, err
	}
	for k, v := range kit {
		if _, dup := all[k]; dup {
			return nil, fmt.Errorf("key %q is the plot kit's: remove it from the host", k)
		}
		all[k] = v
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(all); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
