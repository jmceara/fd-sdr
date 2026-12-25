package remote

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestParse_EverySchemeAndDefaultPort(t *testing.T) {
	cases := []struct {
		in, driver, addr, str string
	}{
		{"rtl_tcp://192.0.2.20:1234", "rtltcp", "192.0.2.20:1234", "rtl_tcp://192.0.2.20:1234"},
		{"rtl_tcp://192.0.2.20", "rtltcp", "192.0.2.20:1234", "rtl_tcp://192.0.2.20:1234"},
		{"RTLTCP://host.example:7373/", "rtltcp", "host.example:7373", "rtl_tcp://host.example:7373"},
		{"spyserver://spy.example", "spyserver", "spy.example:5555", "spyserver://spy.example:5555"},
		{"sdr://spy.example:5556", "spyserver", "spy.example:5556", "spyserver://spy.example:5556"},
		{"soapy://remote=192.0.2.30", "soapy", "192.0.2.30:55132", "soapy://remote=192.0.2.30:55132"},
		{"soapy://remote=tcp://192.0.2.30:5000,remote:driver=rtlsdr", "soapy", "192.0.2.30:5000", "soapy://remote=192.0.2.30:5000,remote:driver=rtlsdr"},
		{"soapy://192.0.2.30", "soapy", "192.0.2.30:55132", "soapy://remote=192.0.2.30:55132"},
		{"sdrpp://[2001:db8::1]", "sdrpp", "[2001:db8::1]:5259", "sdrpp://[2001:db8::1]:5259"},
		{"sdrpp://[2001:db8::1]:6000", "sdrpp", "[2001:db8::1]:6000", "sdrpp://[2001:db8::1]:6000"},
		{"kiwisdr://kiwi.example", "kiwisdr", "kiwi.example:8073", "kiwisdr://kiwi.example:8073"},
		{"kiwi://:pw@kiwi.example:80", "kiwisdr", "kiwi.example:80", "kiwisdr://:***@kiwi.example:80"},
	}
	for _, c := range cases {
		u, err := Parse(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if u.Driver != c.driver || u.Addr() != c.addr || u.String() != c.str {
			t.Errorf("%s: got driver %s addr %s str %s", c.in, u.Driver, u.Addr(), u.String())
		}
	}
}

func TestParse_Rejects(t *testing.T) {
	for _, in := range []string{"", "host:1234", "http://host", "rtl_tcp://", "rtl_tcp://host:0", "rtl_tcp://host:99999",
		"rtl_tcp://host:abc", "soapy://remote=", "spyserver://a b"} {
		if _, err := Parse(in); !errors.Is(err, ErrAddress) {
			t.Errorf("%q: got %v, want ErrAddress", in, err)
		}
	}
}

func TestParseFor_AddsSchemeAndChecksDriver(t *testing.T) {
	u, err := ParseFor("rtltcp", "host.example:1234")
	if err != nil || u.Scheme != SchemeRTLTCP || u.Addr() != "host.example:1234" {
		t.Fatalf("got %+v %v", u, err)
	}
	if _, err := ParseFor("spyserver", "rtl_tcp://host"); !errors.Is(err, ErrAddress) {
		t.Fatalf("a scheme of another driver was taken: %v", err)
	}
	if u, err := ParseFor("soapy", "remote=host"); err != nil || u.Addr() != "host:55132" {
		t.Fatalf("soapy without scheme: %+v %v", u, err)
	}
}

func TestIsRemote(t *testing.T) {
	for in, want := range map[string]bool{"rtl_tcp://h": true, " SDR://h": true, "soapy://remote=h": true,
		"soapy:driver=hackrf": false, "/tmp/x.cu8": false, "http://h": false} {
		if got := IsRemote(in); got != want {
			t.Errorf("%q: got %v", in, got)
		}
	}
}

func TestMask_HidesCredentials(t *testing.T) {
	u, err := Parse("soapy://remote=op:s3cret@192.0.2.30,remote:password=hunter2,remote:driver=rtlsdr")
	if err != nil {
		t.Fatal(err)
	}
	if u.Password != "s3cret" || u.User != "op" {
		t.Fatalf("credentials not kept: %+v", u)
	}
	s := u.String()
	if strings.Contains(s, "s3cret") || strings.Contains(s, "hunter2") || !strings.Contains(s, "op:***@") ||
		!strings.Contains(s, "remote:password=***") || !strings.Contains(s, "remote:driver=rtlsdr") {
		t.Fatalf("String: %s", s)
	}
	// SoapyArgs carries them to the library…
	if a := u.SoapyArgs(); !strings.Contains(a, "s3cret") || !strings.HasPrefix(a, "driver=remote,remote=tcp://op:s3cret@192.0.2.30:55132,") {
		t.Fatalf("SoapyArgs: %s", a)
	}
	// …and Mask removes them from any text that quotes them (an error of the library, a log line).
	line := fmt.Sprintf("open %q failed; also rtl_tcp://u:pw@h:1 and token=abc, key=k1 apikey=z", u.SoapyArgs())
	m := Mask(line)
	for _, secret := range []string{"s3cret", "hunter2", ":pw@", "abc", "k1", "=z"} {
		if strings.Contains(m, secret) {
			t.Errorf("Mask left %q in %s", secret, m)
		}
	}
	if !strings.Contains(m, "rtl_tcp://u:***@h:1") {
		t.Errorf("Mask: %s", m)
	}
	if Mask("rtl_tcp://192.0.2.20:1234 timed out") != "rtl_tcp://192.0.2.20:1234 timed out" {
		t.Error("Mask changed an address without credentials")
	}
}

func TestMaskError_KeepsCause(t *testing.T) {
	base := fmt.Errorf("%w: remote=tcp://a:pw@h", ErrAddress)
	err := MaskError(base)
	if !errors.Is(err, ErrAddress) || strings.Contains(err.Error(), "pw") {
		t.Fatalf("got %v", err)
	}
	if MaskError(nil) != nil {
		t.Fatal("nil must stay nil")
	}
}
