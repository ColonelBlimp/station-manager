package api

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/ft8"
	"github.com/ColonelBlimp/station-manager/internal/logging"
	"github.com/ColonelBlimp/station-manager/internal/types"
)

// ft8QsoTestServer is testServer with an enabled (keyer-less) FT8 service and a
// station callsign configured. No keyer ⇒ TX never armed ⇒ StartQso maps to
// ft8_tx_not_armed — the deepest handler path reachable without a rig. The armed
// happy path is pinned at the sequencer layer (ft8.TestSequencer_*).
func ft8QsoTestServer(t *testing.T, callsign string) *Server {
	t.Helper()
	srv := testServer(t)
	srv.ft8 = ownFt8(t, ft8.NewService(types.Ft8Config{Enabled: true}, &logging.Service{}, ""))
	if callsign != "" {
		if _, err := srv.cfg.Update(func(c *config.Config) error {
			c.LoggingStation.StationCallsign = callsign
			return nil
		}); err != nil {
			t.Fatalf("set callsign: %v", err)
		}
	}
	return srv
}

func postFt8Qso(t *testing.T, srv *Server, path, body string, h http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	// Calls the handler directly: the start routes' default guard is middleware
	// (requireDefault), exercised through the router in default_guard_test.go.
	req := asAdmittedApp(withServedArchive(httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))))
	// Arm and skip-off check the default in the handler: name the server's
	// default when it has one (never seeded here — several tests need none).
	if _, def, err := srv.effectiveDefault(context.Background()); err == nil && def != "" {
		req.Header.Set(defaultLogbookHeader, def)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

// TestCurrentStationCallsign_FromCurrentLogbook covers ADR 0055 Slice C: FT8's
// station callsign is the CURRENT logbook's callsign (default_logbook_id), so
// switching the current logbook re-points FT8's TX + logged identity. Falls back
// to the config station_callsign when no logbook can be read.
func TestCurrentStationCallsign_FromCurrentLogbook(t *testing.T) {
	srv := testServer(t)
	ctx := context.Background()

	// No logbook at the default id yet → falls back to the config callsign.
	if _, err := srv.cfg.Update(func(c *config.Config) error {
		c.LoggingStation.StationCallsign = "7Q5MLV"
		return nil
	}); err != nil {
		t.Fatalf("set config callsign: %v", err)
	}
	if got, _, err := srv.currentStationIdentity(ctx); err != nil || got != "7Q5MLV" {
		t.Errorf("fallback = %q, want config 7Q5MLV", got)
	}

	// Seed the default logbook (id 1 == default_logbook_id) under a DIFFERENT
	// callsign → FT8 now resolves the logbook's callsign, not the config field,
	// AND returns the logbook_id to pin at arm.
	createTestLogbook(t, srv, "Event", "7Q1XYZ")
	got, lbID, err := srv.currentStationIdentity(ctx)
	if err != nil {
		t.Fatalf("healthy db must not report a datastore fault: %v", err)
	}
	if got != "7Q1XYZ" {
		t.Errorf("current = %q, want the logbook's 7Q1XYZ", got)
	}
	if lbID != 1 {
		t.Errorf("logbookID = %d, want the default 1 (to pin at arm)", lbID)
	}
}

func TestHandleFt8QsoStart(t *testing.T) {
	t.Run("bad json", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start", `{`, srv.handleFt8QsoStart)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_json" {
			t.Fatalf("status=%d code=%q, want 400 invalid_json (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
	})

	t.Run("missing their_call", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start", `{"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500}`, srv.handleFt8QsoStart)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value", w.Code, decodeErrCode(t, w))
		}
	})

	t.Run("no station callsign configured", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "") // no callsign
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074}`, srv.handleFt8QsoStart)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "no_station_callsign" {
			t.Fatalf("status=%d code=%q, want 400 no_station_callsign", w.Code, decodeErrCode(t, w))
		}
	})

	t.Run("malformed slot_utc", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"not-a-time","offset_hz":1500}`, srv.handleFt8QsoStart)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
		// A stable, slot_utc-specific message — never Go's raw time.Parse text.
		if !strings.Contains(w.Body.String(), "slot_utc") {
			t.Errorf("message should name slot_utc; got %s", w.Body.String())
		}
	})

	t.Run("not armed", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074}`, srv.handleFt8QsoStart)
		if w.Code != http.StatusConflict || decodeErrCode(t, w) != "ft8_tx_not_armed" {
			t.Fatalf("status=%d code=%q, want 409 ft8_tx_not_armed (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
	})

	t.Run("invalid mode rejected before sequencer", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		// Every other field is valid, so a bad mode is the only reason to fail —
		// and it must fail at validation (400), NOT fall through to the standard
		// exchange (which would reach the sequencer → 409 ft8_tx_not_armed) and
		// transmit the wrong exchange type (review #2).
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074,"mode":"field-day-typo"}`, srv.handleFt8QsoStart)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "mode") {
			t.Errorf("message should name mode; got %s", w.Body.String())
		}
	})
}

// The start may name the ADDRESSEE of a heard line as the station to call (operator,
// 2026-11-17): `addressee: true` says slot_utc is the slot the CALLER's line was heard in.
// It is a standard answer only; with a Field Day or type-4 exchange it is refused, since
// both log a report of the other station's signal, which was not heard.
func TestHandleFt8QsoStart_Addressee(t *testing.T) {
	const base = `"their_call":"VK9XY","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074,"addressee":true`

	t.Run("a standard answer reaches the scope", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start", `{`+base+`}`, srv.handleFt8QsoStart)
		// TX is not armed in this fixture, so the scope refuses: the request was valid
		// and got that far.
		if w.Code != http.StatusConflict || decodeErrCode(t, w) != "ft8_tx_not_armed" {
			t.Fatalf("status=%d code=%q, want 409 ft8_tx_not_armed (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
	})

	for _, mode := range []string{"fd", "type4"} {
		t.Run("refused with the "+mode+" exchange", func(t *testing.T) {
			srv := ft8QsoTestServer(t, "G0TST")
			w := postFt8Qso(t, srv, "/v1/ft8/qso/start", `{`+base+`,"mode":"`+mode+`"}`, srv.handleFt8QsoStart)
			if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
				t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
			}
		})
	}

	t.Run("a grid sent with it is refused: the line's grid is the caller's", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/start", `{`+base+`,"their_grid":"RE78"}`, srv.handleFt8QsoStart)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
	})
}

func TestHandleFt8QsoWork(t *testing.T) {
	t.Run("missing their_call", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/work", `{"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500}`, srv.handleFt8QsoWork)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value", w.Code, decodeErrCode(t, w))
		}
	})

	t.Run("no station callsign configured", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/work",
			`{"their_call":"K1ABC","their_grid":"FN42","their_snr":-12,"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074}`, srv.handleFt8QsoWork)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "no_station_callsign" {
			t.Fatalf("status=%d code=%q, want 400 no_station_callsign", w.Code, decodeErrCode(t, w))
		}
	})

	t.Run("malformed slot_utc", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/work",
			`{"their_call":"K1ABC","their_grid":"FN42","their_snr":-12,"slot_utc":"nope","offset_hz":1500}`, srv.handleFt8QsoWork)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "slot_utc") {
			t.Errorf("message should name slot_utc; got %s", w.Body.String())
		}
	})

	t.Run("not armed", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/work",
			`{"their_call":"K1ABC","their_grid":"FN42","their_snr":-12,"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074}`, srv.handleFt8QsoWork)
		if w.Code != http.StatusConflict || decodeErrCode(t, w) != "ft8_tx_not_armed" {
			t.Fatalf("status=%d code=%q, want 409 ft8_tx_not_armed (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
	})

	t.Run("invalid mode rejected before sequencer", func(t *testing.T) {
		srv := ft8QsoTestServer(t, "G0TST")
		w := postFt8Qso(t, srv, "/v1/ft8/qso/work",
			`{"their_call":"K1ABC","their_grid":"FN42","their_snr":-12,"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074,"mode":"bogus"}`, srv.handleFt8QsoWork)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "mode") {
			t.Errorf("message should name mode; got %s", w.Body.String())
		}
	})
}

// TestHandleFt8Qso_RejectsUnloggableFrequency guards review 2026-06-19 M2: a
// sequenced QSO must not be accepted with a frequency that can't be logged
// (0 / out-of-band) — the contact would be made on air and only then fail
// logging. All three start paths enforce it before committing the sequencer.
func TestHandleFt8Qso_RejectsUnloggableFrequency(t *testing.T) {
	cases := []struct {
		name, path, body string
		h                func(*Server) http.HandlerFunc
	}{
		{"qso/start missing freq", "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8QsoStart }},
		{"qso/start zero freq", "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":0}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8QsoStart }},
		{"qso/start out-of-band freq", "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":9999.0}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8QsoStart }},
		{"cq/start missing freq", "/v1/ft8/cq/start",
			`{"offset_hz":1500}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8CqStart }},
		{"qso/work missing freq", "/v1/ft8/qso/work",
			`{"their_call":"K1ABC","their_grid":"FN42","their_snr":-12,"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8QsoWork }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := ft8QsoTestServer(t, "G0TST")
			w := postFt8Qso(t, srv, tc.path, tc.body, tc.h(srv))
			if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "ft8_no_frequency" {
				t.Fatalf("status=%d code=%q, want 400 ft8_no_frequency (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
			}
		})
	}
}

// ADR 0066 H-rule: a junk session answer_mode is a client bug and 400s at all
// three start surfaces — silently resolving it to a default the operator never
// chose is the confusable state (an "I pick" operator suddenly auto-working).
// Empty stays valid (the config default; old clients).
func TestHandleFt8Qso_RejectsJunkAnswerMode(t *testing.T) {
	cases := []struct {
		name, path, body string
		h                func(*Server) http.HandlerFunc
	}{
		{"cq/start junk answer_mode", "/v1/ft8/cq/start",
			`{"offset_hz":1500,"operating_freq_mhz":14.074,"answer_mode":"bogus"}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8CqStart }},
		{"qso/start junk answer_mode", "/v1/ft8/qso/start",
			`{"their_call":"K1ABC","their_grid":"FN42","slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074,"answer_mode":"bogus"}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8QsoStart }},
		{"qso/work junk answer_mode", "/v1/ft8/qso/work",
			`{"their_call":"K1ABC","their_grid":"FN42","their_snr":-12,"slot_utc":"2026-06-10T14:30:00Z","offset_hz":1500,"operating_freq_mhz":14.074,"answer_mode":"bogus"}`,
			func(s *Server) http.HandlerFunc { return s.handleFt8QsoWork }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := ft8QsoTestServer(t, "G0TST")
			w := postFt8Qso(t, srv, tc.path, tc.body, tc.h(srv))
			if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
				t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
			}
		})
	}
}

// TestWriteFt8QsoError_Mapping pins the error-classification surface directly
// (review 2026-06-19 L2): each known FT8 sentinel maps to its stable
// status+code, and an unknown error becomes a generic 500 internal_error that
// does NOT leak the raw error text to the client (review 2026-06-19 M2). Driving
// every sentinel through the live service would need a rig, so the mapper is
// exercised here rather than only indirectly via the ft8_tx_not_armed path.
func TestWriteFt8QsoError_Mapping(t *testing.T) {
	srv := testServer(t)
	const op errors.Op = "api.test"

	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"not armed", ft8.ErrTxNotArmed, http.StatusConflict, "ft8_tx_not_armed"},
		{"not ready", ft8.ErrTxNotReady, http.StatusServiceUnavailable, "rig_not_ready"},
		{"in progress", ft8.ErrQsoInProgress, http.StatusConflict, "ft8_qso_in_progress"},
		{"no offset", ft8.ErrNoOffset, http.StatusBadRequest, "ft8_no_offset"},
		// A stale decode is a CONFLICT, not bad input: the request was well formed and
		// was valid when the row was rendered — the world moved on. 400 would tell the
		// operator they sent something wrong, which would send them looking at the SPA.
		{"stale decode", ft8.ErrStaleDecode, http.StatusConflict, "ft8_stale_decode"},
		// A future slot is BAD INPUT, not a conflict: unlike a stale decode it was
		// never valid, and the operator's action is to fix a clock rather than wait
		// for a fresh decode.
		{"slot in future", ft8.ErrSlotInFuture, http.StatusBadRequest, "ft8_slot_in_future"},
		{"bad message", ft8.ErrTxBadMessage, http.StatusBadRequest, "ft8_tx_bad_message"},
		// The pop's three refusals (ADR 0065; operatorpick_test.go rule 5) must stay
		// DISTINCT on the wire — the operator's next action differs: nothing to do /
		// wait for a fresh answer / finish or press Next first. Not-listed is a 404
		// (the named resource is gone — the station left), the other two conflicts.
		// ft8_caller_mode_unsupported (501) retired with review H2's rejection.
		{"no cq pick run", ft8.ErrNoCqPickRun, http.StatusConflict, "ft8_no_cq_pick_run"},
		{"answerer not listed", ft8.ErrAnswererNotListed, http.StatusNotFound, "ft8_answerer_not_listed"},
		{"cq contact in flight", ft8.ErrCqContactInFlight, http.StatusConflict, "ft8_cq_contact_in_flight"},
		// These two must stay DISTINCT on the wire: "there is no QSO" and "this rung
		// cannot be skipped" are different facts, and the operator acts differently on
		// them (start something / abandon what is running).
		{"no active qso", ft8.ErrNoActiveQso, http.StatusConflict, "ft8_no_active_qso"},
		{"rung not skippable", ft8.ErrRungNotSkippable, http.StatusConflict, "ft8_rung_not_skippable"},
		// Next's refusal is a THIRD distinct fact: a Call-CQ run is active and is on a
		// skippable-shaped rung, but nobody is being worked, so there is no answerer to
		// move on from. Collapsing it into either neighbour tells the operator to do
		// the wrong thing.
		{"no answerer", ft8.ErrNoAnswerer, http.StatusConflict, "ft8_no_answerer"},
		{"unknown maps to generic 500", stderrors.New("boom: internal detail"), http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			srv.writeFt8QsoError(w, op, tc.err)
			if w.Code != tc.wantStatus || decodeErrCode(t, w) != tc.wantCode {
				t.Fatalf("status=%d code=%q, want %d %q (body %s)",
					w.Code, decodeErrCode(t, w), tc.wantStatus, tc.wantCode, w.Body.String())
			}
			if tc.wantCode == "internal_error" && strings.Contains(w.Body.String(), "boom") {
				t.Errorf("generic 500 must not leak raw error text; got %s", w.Body.String())
			}
		})
	}
}

func TestHandleFt8QsoAbandon(t *testing.T) {
	srv := ft8QsoTestServer(t, "G0TST")
	w := postFt8Qso(t, srv, "/v1/ft8/qso/abandon", ``, srv.handleFt8QsoAbandon)
	if w.Code != http.StatusAccepted {
		t.Fatalf("abandon status=%d, want 202", w.Code)
	}
}

// The Call-CQ Next endpoint: short-circuit the repeat cap on a stuck contact and
// carry on with the run (see internal/ft8/nextanswerer_test.go for the sequencing
// rules). Driven through the full server handler so the ROUTE REGISTRATION is
// covered — a handler that exists but is never wired answers 404, and the SPA's
// only symptom would be a Next button that silently does nothing.
//
// With no keyer there is no session, so the reachable assertion is the refusal; that
// it is ft8_no_answerer rather than 404/405 proves both the route and the mapping.
func TestHandleFt8QsoNext_RouteIsWiredAndRefusesWithoutAnAnswerer(t *testing.T) {
	srv := appTestServer(t, nil, ft8.NewService(types.Ft8Config{Enabled: true}, &logging.Service{}, ""))
	req := withLiveContext(t, srv, httptest.NewRequest(http.MethodPost, "/v1/ft8/qso/next", strings.NewReader(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	serveAsApp(srv, w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d, want %d (body %s)", w.Code, http.StatusConflict, w.Body.String())
	}
	if got := decodeErrCode(t, w); got != "ft8_no_answerer" {
		t.Fatalf("code=%q, want ft8_no_answerer (body %s)", got, w.Body.String())
	}
}

// The Ignore of a repeat hold (W-0029 part 9; sequencing rules in
// internal/ft8/repeathold_ignore_test.go). Driven through the full server handler,
// as Next is, so the route registration is covered. With no keyer there is no run
// and no hold, so the reachable answer is the stale refusal: 409 ft8_hold_stale,
// which proves route, body parsing and mapping in one pass.
func TestHandleFt8CqHoldIgnore_RouteIsWiredAndRefusesAHoldThatIsNotStanding(t *testing.T) {
	srv := appTestServer(t, nil, ft8.NewService(types.Ft8Config{Enabled: true}, &logging.Service{}, ""))
	body := `{"run_id":"01900000-0000-7000-8000-000000000000","hold_id":3,"call":"JE1TRF","band":"10m","mode":"FT8","submode":""}`
	req := withLiveContext(t, srv, httptest.NewRequest(http.MethodPost, "/v1/ft8/cq/hold/ignore", strings.NewReader(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	serveAsApp(srv, w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d, want %d (body %s)", w.Code, http.StatusConflict, w.Body.String())
	}
	if got := decodeErrCode(t, w); got != "ft8_hold_stale" {
		t.Fatalf("code=%q, want ft8_hold_stale (body %s)", got, w.Body.String())
	}
}

// An Ignore must name the hold: the run, the hold, and the held station's call,
// band, mode and submode. The submode is named even when it is empty, as FT8's is
// (codex-334): an Ignore that leaves it out has not named the hold. Anything less
// is 400, before the FT8 service is asked.
func TestHandleFt8CqHoldIgnore_AnIgnoreThatDoesNotNameAHoldIsRefused(t *testing.T) {
	srv := appTestServer(t, nil, ft8.NewService(types.Ft8Config{Enabled: true}, &logging.Service{}, ""))
	for name, body := range map[string]string{
		"no run":     `{"hold_id":3,"call":"JE1TRF","band":"10m","mode":"FT8","submode":""}`,
		"no hold":    `{"run_id":"r","call":"JE1TRF","band":"10m","mode":"FT8","submode":""}`,
		"a bad hold": `{"run_id":"r","hold_id":0,"call":"JE1TRF","band":"10m","mode":"FT8","submode":""}`,
		"no call":    `{"run_id":"r","hold_id":3,"band":"10m","mode":"FT8","submode":""}`,
		"no band":    `{"run_id":"r","hold_id":3,"call":"JE1TRF","mode":"FT8","submode":""}`,
		"no mode":    `{"run_id":"r","hold_id":3,"call":"JE1TRF","band":"10m","submode":""}`,
		"no submode": `{"run_id":"r","hold_id":3,"call":"JE1TRF","band":"10m","mode":"FT8"}`,
	} {
		req := withLiveContext(t, srv, httptest.NewRequest(http.MethodPost, "/v1/ft8/cq/hold/ignore", strings.NewReader(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		serveAsApp(srv, w, req)
		if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
			t.Errorf("%s: %d %s; want 400 invalid_field_value", name, w.Code, w.Body.String())
		}
	}
}

// The operator_pick pop endpoint (ADR 0065; sequencing rules in
// internal/ft8/operatorpick_test.go). Driven through the full server handler for
// the same reason as Next above: an unwired route answers 404 and the drawer's
// only symptom would be a Work button that silently does nothing. With no keyer
// there is no run, so the reachable assertion is the ft8_no_cq_pick_run refusal —
// which proves route, body parsing and mapping in one pass.
func TestHandleFt8CqPick_RouteIsWiredAndRefusesWithoutARun(t *testing.T) {
	srv := appTestServer(t, nil, ft8.NewService(types.Ft8Config{Enabled: true}, &logging.Service{}, ""))
	req := withLiveContext(t, srv, httptest.NewRequest(http.MethodPost, "/v1/ft8/cq/pick", strings.NewReader(`{"call":"DL9UW"}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	serveAsApp(srv, w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d, want %d (body %s)", w.Code, http.StatusConflict, w.Body.String())
	}
	if got := decodeErrCode(t, w); got != "ft8_no_cq_pick_run" {
		t.Fatalf("code=%q, want ft8_no_cq_pick_run (body %s)", got, w.Body.String())
	}
}

// A pop without a call names nothing to work — 400 before the service is asked,
// matching the start handlers' invalid_field_value convention.
func TestHandleFt8CqPick_MissingCallIs400(t *testing.T) {
	srv := appTestServer(t, nil, ft8.NewService(types.Ft8Config{Enabled: true}, &logging.Service{}, ""))
	req := withLiveContext(t, srv, httptest.NewRequest(http.MethodPost, "/v1/ft8/cq/pick", strings.NewReader(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	serveAsApp(srv, w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400 (body %s)", w.Code, w.Body.String())
	}
	if got := decodeErrCode(t, w); got != "invalid_field_value" {
		t.Fatalf("code=%q, want invalid_field_value (body %s)", got, w.Body.String())
	}
}

// TestHandleFt8CqStart_CqModifier: the optional cq_modifier is checked at the wire
// before anything else happens (400 invalid_field_value naming the field), and a
// legal one — any case, padded, digits — passes the wire check and reaches the
// sequencer path, here the arm gate (409 ft8_tx_not_armed is the deepest point a
// keyer-less test server can reach). The CQ text itself is pinned in
// internal/ft8 (TestCallerSequencer_CqModifier); the pass-through is one argument.
func TestHandleFt8CqStart_CqModifier(t *testing.T) {
	for _, bad := range []string{"AFRICA", "AF1", "A-F", "59"} {
		t.Run("rejects "+bad, func(t *testing.T) {
			srv := ft8QsoTestServer(t, "G0TST")
			w := postFt8Qso(t, srv, "/v1/ft8/cq/start",
				`{"offset_hz":1500,"operating_freq_mhz":14.074,"cq_modifier":"`+bad+`"}`, srv.handleFt8CqStart)
			if w.Code != http.StatusBadRequest || decodeErrCode(t, w) != "invalid_field_value" {
				t.Fatalf("status=%d code=%q, want 400 invalid_field_value (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "cq_modifier") {
				t.Errorf("message should name cq_modifier; got %s", w.Body.String())
			}
		})
	}
	for _, good := range []string{"AF", " af ", "590", "TEST", ""} {
		t.Run("accepts "+strings.TrimSpace(good), func(t *testing.T) {
			srv := ft8QsoTestServer(t, "G0TST")
			w := postFt8Qso(t, srv, "/v1/ft8/cq/start",
				`{"offset_hz":1500,"operating_freq_mhz":14.074,"cq_modifier":"`+good+`"}`, srv.handleFt8CqStart)
			if w.Code != http.StatusConflict || decodeErrCode(t, w) != "ft8_tx_not_armed" {
				t.Fatalf("status=%d code=%q, want 409 ft8_tx_not_armed past the wire check (body %s)", w.Code, decodeErrCode(t, w), w.Body.String())
			}
		})
	}
}
