package api

import (
	"context"
	stderrs "errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/adif"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/types"
)

// maxSessionQsoUUIDs caps how many QSO UUIDs one session email/export request
// may carry. The hard ceiling is already the 1 MiB request body (~26k UUIDs);
// this is an explicit sanity bound BELOW that (review 2026-07-22 #6), set
// generously so a legitimate long contest session still exports/emails through
// its normal end-of-session controls — the session accumulates for the
// browser-tab lifetime with no reset UI, so too low a cap silently strands a
// large session (codex review of e5da1945 #2). 10000 is far above any realistic
// single operating sitting yet still bounds the per-UUID fetch fan-out. Shared
// by the export and email handlers.
const maxSessionQsoUUIDs = 10000

// OperatingSessionExportRequest is the SPA's POST body for a download: the
// open session it is of, the canonical UUIDs of its contacts to export, and an
// optional filename. Same daemon-rebuilds-from-DB contract as the email path —
// the client sends identifiers, never a blob — so the downloaded ADIF carries
// the fully enriched stored record (MY_* block, DXCC, zones, lat/lon), not the
// SPA's pre-submit subset.
type OperatingSessionExportRequest struct {
	OperatingSessionID string   `json:"operating_session_id"`
	UUIDs              []string `json:"uuids"`
	Filename           string   `json:"filename,omitempty"`
}

// fetchSessionQsos loads QSOs by UUID in request order. A UUID that does not
// resolve in this archive is returned in omitted (and logged) rather than
// silently dropped: callers report it, so a short result never reads as a
// complete one (ADR 0095). A real fetch failure returns an error for the caller
// to map to a 500. Shared by the email and export session handlers so both rebuild from
// the same battle-tested path. `what` labels the log lines for the caller.
//
// One indexed point-lookup per UUID is deliberate: callers cap the list at
// maxSessionQsoUUIDs, so the round-trip count is bounded, and against
// in-process SQLite a batched `WHERE uuid IN (…)` would trade this simple
// skip-missing/preserve-order loop for extra complexity with no meaningful win
// at this scale (review 2026-07-22 #6, bulk-fetch sub-point — accepted, not a
// perf concern at the capped size).
func (s *Server) fetchSessionQsos(
	ctx context.Context, uuids []string, what string,
) (qsos types.QsoSlice, omitted []string, err error) {
	qsos = make(types.QsoSlice, 0, len(uuids))
	omitted = make([]string, 0)
	for _, uuid := range uuids {
		q, ferr := s.db.FetchQsoByUUIDWithContext(ctx, uuid)
		if ferr != nil {
			if stderrs.Is(ferr, errors.ErrNotFound) {
				s.logger.WarnWith().Str("uuid", uuid).
					Msg(what + ": QSO not found in this archive; reported as omitted")
				omitted = append(omitted, uuid)
				continue
			}
			s.logger.ErrorWith().Err(ferr).Str("uuid", uuid).
				Msg(what + ": failed to fetch QSO")
			return nil, nil, ferr
		}
		qsos = append(qsos, q)
	}
	return qsos, omitted, nil
}

// handleOperatingSessionExport rebuilds the session's ADIF from the live DB
// rows and returns it as a downloadable attachment. Mirrors handleSessionEmail's
// fetch+compose+archive, minus the SMTP send — so a download backs up to the
// same exports/sent-adif/ dir (best-effort) and carries identical, fully
// enriched records. Always-on route (no mailer gating); export never marks
// rows (only an email stamps "forwarded").
//
// POST /v1/operating-session/export (W-0029 part 8; it replaced POST
// /v1/session/export). The request names the open session, and is served only
// if checkSessionSelection passes it.
//
//	200  application/x-adif attachment
//	400  missing_required_field (no uuids, no session) / invalid_field_value (bad filename, session id) / no_qsos
//	409  operating_session_changed / not_session_member
//	500  fetch_failed / adif_compose_failed
func (s *Server) handleOperatingSessionExport(w http.ResponseWriter, r *http.Request) {
	const op errors.Op = "api.handleOperatingSessionExport"

	var req OperatingSessionExportRequest
	if !s.readJSONBody(w, r, op, &req) {
		return
	}
	req.Filename = strings.TrimSpace(req.Filename)

	if len(req.UUIDs) == 0 {
		s.writeError(w, http.StatusBadRequest, "missing_required_field",
			"uuids is required", op)
		return
	}
	if len(req.UUIDs) > maxSessionQsoUUIDs {
		s.writeError(w, http.StatusBadRequest, "invalid_field_value",
			fmt.Sprintf("too many QSOs in one request (max %d)", maxSessionQsoUUIDs), op)
		return
	}
	// Dedupe (first-occurrence order) so a repeated UUID isn't emitted twice.
	reqUUIDs := dedupeStrings(req.UUIDs)
	// After the wait for the order, the listener's own budget runs again.
	if !s.checkSessionSelection(w, r, op, "session export", req.OperatingSessionID, reqUUIDs, s.httpServer.WriteTimeout) {
		return
	}

	qsos, omitted, ferr := s.fetchSessionQsos(r.Context(), reqUUIDs, "session export")
	if ferr != nil {
		s.writeError(w, http.StatusInternalServerError, "fetch_failed",
			"failed to load session QSOs", op)
		return
	}
	if len(qsos) == 0 {
		s.writeError(w, http.StatusBadRequest, "no_qsos",
			"none of the supplied QSOs could be found", op)
		return
	}

	adifBody, err := adif.ComposeToAdifString(qsos)
	if err != nil {
		s.logger.ErrorWith().Err(err).Msg("session export: failed to compose ADIF")
		s.writeError(w, http.StatusInternalServerError, "adif_compose_failed",
			"failed to build ADIF for the session QSOs", op)
		return
	}

	// Filename: daemon default (UTC) unless the SPA supplied a bare name.
	now := time.Now().UTC()
	if req.Filename == "" {
		req.Filename = fmt.Sprintf("session-%s.adi", now.Format("20060102-150405"))
	} else {
		clean, cerr := safeArchiveFilename(req.Filename)
		if cerr != nil {
			s.writeError(w, http.StatusBadRequest, "invalid_field_value", cerr.Error(), op)
			return
		}
		req.Filename = clean
	}

	// Backup-on-export: archive under the working dir before responding, the
	// same best-effort local copy the email path writes (operator ask — a
	// download should leave a backup too). Reuses the email handler's helper.
	s.archiveSessionAdif(req.Filename, adifBody)

	w.Header().Set("Content-Type", "application/x-adif")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", req.Filename))
	// What the file holds, against what was asked (distinct UUIDs): the client
	// builds its message from these, never from its own row count (ADR 0095).
	w.Header().Set("X-SM-Requested-Count", strconv.Itoa(len(reqUUIDs)))
	w.Header().Set("X-SM-Exported-Count", strconv.Itoa(len(qsos)))
	w.Header().Set("X-SM-Omitted-Count", strconv.Itoa(len(omitted)))
	w.WriteHeader(http.StatusOK)
	if _, werr := w.Write([]byte(adifBody)); werr != nil {
		// Response already committed; nothing to do but log.
		s.logger.WarnWith().Err(werr).Msg("session export: failed to write ADIF response")
	}
}
