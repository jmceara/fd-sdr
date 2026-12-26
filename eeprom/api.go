package eeprom

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// maxBody bounds a request: the largest is a few hundred bytes.
const maxBody = 4 << 10

// requestTimeout bounds one request: a check opens the dongle and reads its EEPROM, a write takes a few seconds.
const requestTimeout = 90 * time.Second

// Handler returns the HTTP interface every application mounts the same way, under a prefix of its choosing
// (for example http.StripPrefix("/api/devices/identity", svc.Handler())):
//
//	GET  /status   whether rtl_eeprom is available (Status)
//	POST /check    CheckRequest  -> CheckResult      (is the dongle free? gives the ticket)
//	POST /apply    ApplyRequest  -> ApplyResult      (the write, after the typed confirmation)
//	POST /verify   VerifyRequest -> VerifyResult     (after the replug)
//
// Errors are {"error": code, "message": text}; the codes are no_tool, bad_request, bad_serial, bad_text,
// not_found, mismatch, not_rtlsdr, busy, bad_token, confirm, serial_used, no_change, no_eeprom and failed. The handler
// does not authenticate: the application mounts it behind its own login.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.Status()) })
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		var req CheckRequest
		if !readJSON(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		res, err := s.Check(ctx, req)
		if err != nil {
			writeFailure(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /apply", func(w http.ResponseWriter, r *http.Request) {
		var req ApplyRequest
		if !readJSON(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		res, err := s.Apply(ctx, req)
		if err != nil {
			s.logf("eeprom: rename failed: %v", err)
			writeFailure(w, err)
			return
		}
		s.logf("eeprom: dongle %q is now %q (%s / %s), backup %s", res.OldSerial, res.Serial, res.Manufacturer, res.Product, res.Backup)
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /verify", func(w http.ResponseWriter, r *http.Request) {
		var req VerifyRequest
		if !readJSON(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		res, err := s.Verify(ctx, req)
		if err != nil {
			writeFailure(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	return mux
}

type errorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Busy    []Busy `json:"busy,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "bad_request", Message: err.Error()})
		return false
	}
	return true
}

// writeFailure maps an error of the service to its status and code.
func writeFailure(w http.ResponseWriter, err error) {
	b := errorBody{Message: err.Error()}
	status := http.StatusInternalServerError
	var be *BusyError
	switch {
	case errors.Is(err, ErrNoTool):
		status, b.Error, b.Hint = http.StatusServiceUnavailable, "no_tool", InstallHint(goosNow())
	case errors.Is(err, ErrBadSerial):
		status, b.Error = http.StatusUnprocessableEntity, "bad_serial"
	case errors.Is(err, ErrBadText):
		status, b.Error = http.StatusUnprocessableEntity, "bad_text"
	case errors.Is(err, ErrNotFound):
		status, b.Error = http.StatusNotFound, "not_found"
	case errors.Is(err, ErrMismatch):
		status, b.Error = http.StatusConflict, "mismatch"
	case errors.Is(err, ErrNotRTLSDR):
		status, b.Error = http.StatusUnprocessableEntity, "not_rtlsdr"
	case errors.As(err, &be):
		status, b.Error, b.Busy = http.StatusConflict, "busy", be.Busy
	case errors.Is(err, ErrBusy):
		status, b.Error = http.StatusConflict, "busy"
	case errors.Is(err, ErrBadToken):
		status, b.Error = http.StatusConflict, "bad_token"
	case errors.Is(err, ErrConfirm):
		status, b.Error = http.StatusUnprocessableEntity, "confirm"
	case errors.Is(err, ErrSerialUsed):
		status, b.Error = http.StatusConflict, "serial_used"
	case errors.Is(err, ErrNoEEPROM):
		status, b.Error = http.StatusUnprocessableEntity, "no_eeprom"
	case errors.Is(err, ErrNoChange):
		status, b.Error = http.StatusUnprocessableEntity, "no_change"
	default:
		b.Error = "failed"
	}
	writeJSON(w, status, b)
}
