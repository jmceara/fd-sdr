// Package registry opens a remote receiver from its address: rtl_tcp, SpyServer, SDR++ server and KiwiSDR in pure Go, SoapyRemote
// through the SoapySDR library, and probes one (model, ranges, rates, and whether the network carries the
// stream). Parsing and masking addresses live in the parent package remote, which loads no library.
package registry

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/kiwisdr"
	"github.com/jmceara/fd-sdr/driver/remote"
	"github.com/jmceara/fd-sdr/driver/rtltcp"
	"github.com/jmceara/fd-sdr/driver/sdrpp"
	"github.com/jmceara/fd-sdr/driver/soapy"
	"github.com/jmceara/fd-sdr/driver/spyserver"
)

// OpenOptions are what every remote driver takes.
type OpenOptions struct {
	// Rate is the sample rate wanted (0 = the driver's default). A SpyServer offers fixed decimation
	// stages: the smallest stream that is at least Rate is taken.
	Rate int
	// CU8 asks a SpyServer for 8-bit samples (half the traffic of 16-bit ones).
	CU8 bool
	// NoReconnect ends the stream with driver.ErrLost at the first loss, for a caller that reconnects by itself
	// (package device does); otherwise the pure-Go drivers redial on their own.
	NoReconnect bool
	// SoapyLib overrides where SoapySDR is loaded from ("" = the usual search).
	SoapyLib string
	// Dial replaces the TCP dialer of the pure-Go protocols (tests use net.Pipe).
	Dial func(ctx context.Context, addr string) (net.Conn, error)
}

// Opener opens one parsed address.
type Opener func(ctx context.Context, u remote.URL, o OpenOptions) (driver.Device, error)

// Registry maps a scheme to the driver that opens it.
type Registry struct {
	mu      sync.RWMutex
	openers map[string]Opener
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{openers: map[string]Opener{}} }

// Default returns a registry with the built-in drivers: rtl_tcp, SpyServer, the SDR++ server and KiwiSDR in pure
// Go, and SoapyRemote through the SoapySDR library (driver=remote).
func Default() *Registry {
	r := NewRegistry()
	r.Register(remote.SchemeRTLTCP, openRTLTCP)
	r.Register(remote.SchemeSpyServer, openSpyServer)
	r.Register(remote.SchemeSoapy, openSoapy)
	r.Register(remote.SchemeSDRPP, openSDRPP)
	r.Register(remote.SchemeKiwiSDR, openKiwiSDR)
	return r
}

// Register sets (or replaces) the opener of scheme.
func (r *Registry) Register(scheme string, o Opener) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.openers[scheme] = o
}

// Schemes lists the registered schemes, sorted.
func (r *Registry) Schemes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.openers))
	for s := range r.openers {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Open parses s and opens it. Errors never quote a credential (MaskError).
func (r *Registry) Open(ctx context.Context, s string, o OpenOptions) (driver.Device, error) {
	u, err := remote.Parse(s)
	if err != nil {
		return nil, err
	}
	return r.OpenURL(ctx, u, o)
}

// OpenURL opens an address already parsed.
func (r *Registry) OpenURL(ctx context.Context, u remote.URL, o OpenOptions) (driver.Device, error) {
	r.mu.RLock()
	op := r.openers[u.Scheme]
	r.mu.RUnlock()
	if op == nil {
		return nil, driver.Unavailable(fmt.Sprintf("no driver for %s:// addresses", u.Scheme))
	}
	d, err := op(ctx, u, o)
	if err != nil {
		return nil, remote.MaskError(err)
	}
	return d, nil
}

func openRTLTCP(ctx context.Context, u remote.URL, o OpenOptions) (driver.Device, error) {
	return rtltcp.Open(ctx, rtltcp.Options{Addr: u.Addr(), Rate: o.Rate, NoReconnect: o.NoReconnect, Dial: o.Dial})
}

func openSpyServer(ctx context.Context, u remote.URL, o OpenOptions) (driver.Device, error) {
	return spyserver.Open(ctx, spyserver.Options{Addr: u.Addr(), Rate: o.Rate, CU8: o.CU8, NoReconnect: o.NoReconnect, Dial: o.Dial})
}

func openSoapy(_ context.Context, u remote.URL, o OpenOptions) (driver.Device, error) {
	return soapy.Open(soapy.Options{LibPath: o.SoapyLib, Args: u.SoapyArgs(), Rate: o.Rate})
}

func openSDRPP(ctx context.Context, u remote.URL, o OpenOptions) (driver.Device, error) {
	return sdrpp.Open(ctx, sdrpp.Options{Addr: u.Addr(), NoReconnect: o.NoReconnect, Dial: o.Dial})
}

func openKiwiSDR(ctx context.Context, u remote.URL, o OpenOptions) (driver.Device, error) {
	return kiwisdr.Open(ctx, kiwisdr.Options{Addr: u.Addr(), Password: u.Password, ClientName: u.User, NoReconnect: o.NoReconnect, Dial: o.Dial})
}
