package eeprom

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmceara/fd-sdr/internal/testtmp"
)

func post(t *testing.T, h http.Handler, path, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("%s content type %q", path, ct)
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("%s: %v: %s", path, err, rec.Body)
	}
	return rec.Code, m
}

func TestHandler_WholeFlow(t *testing.T) {
	r := two(t)
	h := r.svc.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	var st Status
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != 200 || !st.Available || st.OS != "linux" || st.Pending == nil {
		t.Fatalf("status %d %+v", rec.Code, st)
	}

	code, m := post(t, h, "/check", `{"index":1,"serial":"00000020"}`)
	if code != 200 || m["free"] != true || m["token"] == "" {
		t.Fatalf("check %d %v", code, m)
	}
	tok := m["token"].(string)

	code, m = post(t, h, "/apply", `{"token":"`+tok+`","serial":"ADSB0001","confirm":"nope"}`)
	if code != http.StatusUnprocessableEntity || m["error"] != "confirm" {
		t.Errorf("wrong confirmation: %d %v", code, m)
	}
	_, m = post(t, h, "/check", `{"index":1,"serial":"00000020"}`)
	tok = m["token"].(string)
	code, m = post(t, h, "/apply", `{"token":"`+tok+`","serial":"ADSB0001","confirm":"ADSB0001"}`)
	if code != 200 || m["serial"] != "ADSB0001" || m["old_serial"] != "00000020" || m["replug"] != true || m["backup"] == "" {
		t.Fatalf("apply %d %v", code, m)
	}
	r.units[1].Serial = "ADSB0001"
	code, m = post(t, h, "/verify", `{"serial":"ADSB0001"}`)
	if code != 200 || m["found"] != true || len(m["updated"].([]any)) != 1 {
		t.Errorf("verify %d %v", code, m)
	}
}

func TestHandler_ErrorCodes(t *testing.T) {
	r := two(t)
	h := r.svc.Handler()
	cases := []struct {
		path, body string
		status     int
		code       string
	}{
		{"/check", `{"index":9,"serial":"x"}`, 404, "not_found"},
		{"/check", `{"index":0,"serial":"WRONG"}`, 409, "mismatch"},
		{"/check", `{"index":0,"serial":"00000001","extra":1}`, 400, "bad_request"},
		{"/check", `not json`, 400, "bad_request"},
		{"/apply", `{"token":"x","serial":"a","confirm":"a"}`, 409, "bad_token"},
		{"/verify", `{"serial":"no way"}`, 422, "bad_serial"},
	}
	for _, c := range cases {
		code, m := post(t, h, c.path, c.body)
		if code != c.status || m["error"] != c.code || m["message"] == "" {
			t.Errorf("%s %s: %d %v", c.path, c.body, code, m)
		}
	}
}

func TestHandler_BusyIsAnAnswerNotAnError(t *testing.T) {
	r := two(t)
	r.holders = []Holder{{PID: 7, Name: "readsb"}}
	code, m := post(t, r.svc.Handler(), "/check", `{"index":0,"serial":"00000001"}`)
	busy, _ := m["busy"].([]any)
	if code != 200 || m["free"] != false || len(busy) != 1 || m["token"] != nil {
		t.Errorf("%d %v", code, m)
	}
}

func TestHandler_NoToolIs503WithTheInstallHint(t *testing.T) {
	r := two(t)
	r.svc.Tool = Tool{Path: filepath.Join(testtmp.Dir(t), "absent")}
	code, m := post(t, r.svc.Handler(), "/check", `{"index":0,"serial":"00000001"}`)
	if code != 503 || m["error"] != "no_tool" || m["hint"] == "" {
		t.Errorf("%d %v", code, m)
	}
}

func TestHandler_ApplyBusyAfterTheCheckIs409WithTheReasons(t *testing.T) {
	r := two(t)
	h := r.svc.Handler()
	_, m := post(t, h, "/check", `{"index":1,"serial":"00000020"}`)
	r.units[1].Owner = "airband"
	code, m := post(t, h, "/apply", `{"token":"`+m["token"].(string)+`","serial":"ADSB0001","confirm":"ADSB0001"}`)
	if code != 409 || m["error"] != "busy" || m["busy"] == nil {
		t.Errorf("%d %v", code, m)
	}
}

func TestHandler_OnlyTheDocumentedMethods(t *testing.T) {
	h := two(t).svc.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/apply", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /apply: %d", rec.Code)
	}
}
