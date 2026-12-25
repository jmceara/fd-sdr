// Package remote opens a receiver on another machine from one address, the way an operator pastes it:
// "rtl_tcp://host:1234", "spyserver://host:5555", "soapy://remote=host:55132", "sdrpp://host:5259" or
// "kiwisdr://host:8073".
// It parses and masks those addresses, gives the traffic and span of a stream, and tells a slow link
// from a healthy one. It loads no library: package registry opens and probes the receivers.
package remote

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
)

// Schemes and the driver names they open.
const (
	SchemeRTLTCP    = "rtl_tcp"
	SchemeSpyServer = "spyserver"
	SchemeSoapy     = "soapy"
	SchemeSDRPP     = "sdrpp"
	SchemeKiwiSDR   = "kiwisdr"
)

// Default ports of each protocol.
const (
	PortRTLTCP    = "1234"
	PortSpyServer = "5555"
	PortSoapy     = "55132"
	PortSDRPP     = "5259"
	PortKiwiSDR   = "8073"
)

var schemes = map[string]struct{ driver, port string }{
	SchemeRTLTCP:    {"rtltcp", PortRTLTCP},
	SchemeSpyServer: {"spyserver", PortSpyServer},
	SchemeSoapy:     {"soapy", PortSoapy},
	SchemeSDRPP:     {"sdrpp", PortSDRPP},
	SchemeKiwiSDR:   {"kiwisdr", PortKiwiSDR},
}

// aliases are other spellings accepted for a scheme.
var aliases = map[string]string{"rtltcp": SchemeRTLTCP, "sdr": SchemeSpyServer, "soapyremote": SchemeSoapy, "sdrplusplus": SchemeSDRPP, "kiwi": SchemeKiwiSDR}

// ErrAddress means the text is not a receiver address this package understands.
var ErrAddress = errors.New("remote: bad receiver address")

// URL is one parsed receiver address.
type URL struct {
	Scheme string // rtl_tcp, spyserver, soapy, sdrpp or kiwisdr
	Driver string // the driver name of the configuration: rtltcp, spyserver, soapy, sdrpp or kiwisdr
	Host   string
	Port   string
	// User and Password come from "user:password@host". A KiwiSDR gets them (the user is the name shown to its
	// owner; ":password@host" gives none). The other protocols do not send them, but an address copied from a
	// tunnel or a proxy may carry them; they are kept so the address round-trips.
	User     string
	Password string
	// Args are the extra SoapySDR arguments after the remote address ("remote:driver=rtlsdr,serial=…"), in order.
	Args []string
}

// Addr is "host:port".
func (u URL) Addr() string { return net.JoinHostPort(u.Host, u.Port) }

// String is the address with every secret replaced by "***": safe for logs and screens.
func (u URL) String() string {
	var b strings.Builder
	b.WriteString(u.Scheme)
	b.WriteString("://")
	if u.Scheme == SchemeSoapy {
		b.WriteString("remote=")
	}
	if u.User != "" || u.Password != "" {
		b.WriteString(u.User)
		if u.Password != "" {
			b.WriteByte(':')
			b.WriteString(masked)
		}
		b.WriteByte('@')
	}
	b.WriteString(u.Addr())
	for _, a := range u.Args {
		b.WriteByte(',')
		b.WriteString(maskArg(a))
	}
	return b.String()
}

// SoapyArgs are the SoapySDR device arguments that reach a SoapyRemote server: driver=remote, the
// server's address and the extra arguments (a "remote:driver=…" picks the unit behind the server).
func (u URL) SoapyArgs() string {
	addr := u.Addr()
	if u.User != "" || u.Password != "" {
		addr = u.User + ":" + u.Password + "@" + addr
	}
	parts := append([]string{"driver=remote", "remote=tcp://" + addr}, u.Args...)
	return strings.Join(parts, ",")
}

// Parse reads a receiver address. The scheme is required; the port defaults to the protocol's own.
func Parse(s string) (URL, error) {
	s = strings.TrimSpace(s)
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return URL{}, fmt.Errorf("%w: %q has no scheme (rtl_tcp://, spyserver://, soapy://, sdrpp://, kiwisdr://)", ErrAddress, Mask(s))
	}
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if a, ok := aliases[scheme]; ok {
		scheme = a
	}
	sc, ok := schemes[scheme]
	if !ok {
		return URL{}, fmt.Errorf("%w: unknown scheme %q", ErrAddress, scheme)
	}
	u := URL{Scheme: scheme, Driver: sc.driver}
	rest = strings.TrimSuffix(strings.TrimSpace(rest), "/")
	host := rest
	if scheme == SchemeSoapy {
		parts := strings.Split(rest, ",")
		host = ""
		for _, p := range parts {
			p = strings.TrimSpace(p)
			switch {
			case p == "":
			case host == "" && strings.HasPrefix(strings.ToLower(p), "remote="):
				host = strings.TrimPrefix(p[len("remote="):], "tcp://")
			case strings.HasPrefix(strings.ToLower(p), "driver="):
				// driver=remote is implied
			case host == "" && !strings.Contains(p, "="):
				host = strings.TrimPrefix(p, "tcp://")
			default:
				u.Args = append(u.Args, p)
			}
		}
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		cred := host[:at]
		host = host[at+1:]
		u.User, u.Password, _ = strings.Cut(cred, ":")
	}
	h, p, err := splitHostPort(host, sc.port)
	if err != nil {
		return URL{}, fmt.Errorf("%w: %v", ErrAddress, err)
	}
	u.Host, u.Port = h, p
	return u, nil
}

// ParseFor reads the address of a configured device of driver drv: the scheme may be left out
// ("host:1234" for rtltcp), and a present one must belong to drv.
func ParseFor(drv, s string) (URL, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		for scheme, sc := range schemes {
			if sc.driver == drv {
				s = scheme + "://" + s
				break
			}
		}
	}
	u, err := Parse(s)
	if err != nil {
		return URL{}, err
	}
	if u.Driver != drv {
		return URL{}, fmt.Errorf("%w: a %s address for driver %q", ErrAddress, u.Scheme, drv)
	}
	return u, nil
}

// IsRemote reports whether s starts with one of the remote schemes.
func IsRemote(s string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(s), "://")
	if !ok {
		return false
	}
	scheme = strings.ToLower(scheme)
	if a, ok := aliases[scheme]; ok {
		scheme = a
	}
	_, ok = schemes[scheme]
	return ok
}

// Drivers are the configuration driver names reached by an address.
func Drivers() []string { return []string{"rtltcp", "spyserver", "soapy", "sdrpp", "kiwisdr"} }

func splitHostPort(s, defPort string) (string, string, error) {
	if s == "" {
		return "", "", errors.New("empty host")
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		if h == "" || p == "" || !validPort(p) {
			return "", "", fmt.Errorf("bad host or port in %q", s)
		}
		return h, p, nil
	}
	h := strings.Trim(s, "[]")
	if strings.Contains(h, ":") && net.ParseIP(h) == nil {
		return "", "", fmt.Errorf("bad host %q", s)
	}
	if strings.ContainsAny(h, " /?#") {
		return "", "", fmt.Errorf("bad host %q", s)
	}
	return h, defPort, nil
}

func validPort(p string) bool {
	if len(p) > 5 {
		return false
	}
	n := 0
	for _, c := range p {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n > 0 && n < 65536
}

const masked = "***"

// secretArg matches an argument whose value is never shown (password, key, token, secret, auth…).
var secretArg = regexp.MustCompile(`(?i)^((?:[a-z0-9_]+:)?[a-z0-9_]*(?:pass|key|token|secret|auth)[a-z0-9_]*)=`)

func maskArg(a string) string {
	if m := secretArg.FindStringSubmatch(a); m != nil {
		return m[1] + "=" + masked
	}
	return a
}

var (
	userinfoRe = regexp.MustCompile(`(://(?:remote=)?(?:tcp://)?[^:@/\s,]*):[^@/\s,]*@`)
	argRe      = regexp.MustCompile(`(?i)\b((?:[a-z0-9_]+:)?[a-z0-9_]*(?:pass|key|token|secret|auth)[a-z0-9_]*)=[^,\s"']*`)
)

// Mask hides the credentials of every address inside s (a "user:password@" and the value of
// password-like arguments), so an error or a log line that quotes an address shows no secret.
func Mask(s string) string {
	s = userinfoRe.ReplaceAllString(s, "$1:"+masked+"@")
	return argRe.ReplaceAllString(s, "$1="+masked)
}

// maskedError keeps the cause for errors.Is but shows Mask(cause).
type maskedError struct{ err error }

func (e maskedError) Error() string { return Mask(e.err.Error()) }
func (e maskedError) Unwrap() error { return e.err }

// MaskError wraps err so its text carries no credentials; nil stays nil.
func MaskError(err error) error {
	if err == nil {
		return nil
	}
	return maskedError{err}
}
