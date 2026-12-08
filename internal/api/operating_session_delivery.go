package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// The Session's email and export (ADR 0100 §7; W-0029 part 8). Each request
// names the open session and the contacts of it to send, and is served only
// when that session is open, held by the app admitted now, with no archive
// switch closing, and every contact named is its member. Otherwise the whole
// request is refused before any side effect: no mail, backup, stamp, event or
// file. What a request that passes does is the Logbook's email's, and the
// export's, unchanged (handler_session_email.go, handler_session_export.go).
//
// The Logbook keeps POST /v1/session/email, which names no session and checks
// none: its selection is any contacts of a logbook.

// The two refusals. A page that meets either reads the Session again; the
// operator sees the same words for both.
const (
	// operatingSessionChanged: the session a request names is not the one
	// open in this archive, held by the app admitted now.
	operatingSessionChanged = "operating_session_changed"
	// notSessionMember: a contact a request names is not stored as a member of
	// the session it names.
	notSessionMember = "not_session_member"
)

// OperatingSessionEmailRequest is the Logbook's email request with the open
// session it is of.
type OperatingSessionEmailRequest struct {
	SessionEmailRequest
	OperatingSessionID string `json:"operating_session_id"`
}

func (s *Server) registerSessionDelivery(apiMux *routeMux) {
	apiMux.Handle("POST /v1/operating-session/email", s.requireArchive(http.HandlerFunc(s.handleOperatingSessionEmail)))
	apiMux.Handle("POST /v1/operating-session/export", s.requireArchive(http.HandlerFunc(s.handleOperatingSessionExport)))
}

// handleOperatingSessionEmail is the Session's email. Its statuses are the
// Logbook's email's, and checkSessionSelection's.
func (s *Server) handleOperatingSessionEmail(w http.ResponseWriter, r *http.Request) {
	const op errors.Op = "api.handleOperatingSessionEmail"
	var req OperatingSessionEmailRequest
	if !s.readSessionEmail(w, r, op, &req) {
		return
	}
	s.emailSessionQsos(w, r, op, req.SessionEmailRequest, func(uuids []string) bool {
		return s.checkSessionSelection(w, r, op, "session email", req.OperatingSessionID, uuids, s.sessionEmailBudget())
	})
}

// checkSessionSelection decides whether a request of the Session's may be
// served, and answers it when it may not:
//
//	400  missing_required_field / invalid_field_value: no session id, or not a UUIDv7
//	409  operating_session_changed: the session named is not deliverable (sessionDeliverable)
//	409  not_session_member: one of uuids is not stored as its member
//	500  fetch_failed: the session or the membership could not be read
//
// It runs after the request's own validation, and uuids are distinct. The
// open session, its holder and the memberships are read in one snapshot, with
// the admission's order held, so that no start, exit, answer or archive switch
// comes between them; the order is let go before anything is fetched, mailed
// or written. The check and the delivery are not one transaction, and need
// not be: no contact ever leaves a session (ADR 0100 O2, O10), so a selection
// that passed is still that session's when it leaves, whatever closes after
// the check (criterion A5).
//
// The wait for the order is the caller's, not the response's: it ends when the
// caller goes (observeUnlessGone), and a caller that stays must still get what
// follows. Go does not extend a response's write deadline once it has passed
// (net/http, ResponseController.SetWriteDeadline), so no deadline runs through
// the wait: the one armed before it is cleared, and respond, the route's own
// budget, is armed from its end, before anything is written (codex-322). A
// respond of 0 leaves the response without one, as a listener with no
// WriteTimeout does.
func (s *Server) checkSessionSelection(w http.ResponseWriter, r *http.Request, op errors.Op, what, sessionID string, uuids []string, respond time.Duration) bool {
	switch {
	case sessionID == "":
		s.writeError(w, http.StatusBadRequest, "missing_required_field", "operating_session_id is required", op)
		return false
	case !utils.IsValidUUIDv7(sessionID):
		s.writeError(w, http.StatusBadRequest, "invalid_field_value", "operating_session_id must be a session's UUID", op)
		return false
	}
	caller := appLifetime(r)
	var (
		sel         sqlite.SessionSelection
		err         error
		deliverable bool
	)
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	answered := s.admission.observeUnlessGone(r.Context(), func(current string) {
		if sel, err = s.db.OperatingSessionSelectionWithContext(r.Context(), uuids); err != nil {
			return
		}
		deliverable = sessionDeliverable(sel, sessionID, caller, current, s.admission.closing)
	})
	if respond > 0 {
		_ = rc.SetWriteDeadline(time.Now().Add(respond))
	}
	switch {
	case !answered:
		// The caller went away while the check waited for the order: nothing
		// was read, and nothing is sent.
		s.writeAbandoned(w, op)
		return false
	case err != nil:
		s.logger.ErrorWith().Err(err).Msg(what + ": the operating session could not be read")
		s.writeError(w, http.StatusInternalServerError, "fetch_failed", "failed to load session QSOs", op)
		return false
	case !deliverable:
		s.logger.WarnWith().Str("code", operatingSessionChanged).Int("requested", len(uuids)).Msg(what + " refused")
		s.writeError(w, http.StatusConflict, operatingSessionChanged,
			"the session named is not the one open for this app; nothing was sent or written", op)
		return false
	case sel.NonMembers > 0:
		s.logger.WarnWith().Str("code", notSessionMember).Int("requested", len(uuids)).
			Int("not_members", sel.NonMembers).Msg(what + " refused")
		s.writeError(w, http.StatusConflict, notSessionMember,
			"a contact named is not a member of the session named; nothing was sent or written", op)
		return false
	}
	if s.sessionSelectionChecked != nil {
		s.sessionSelectionChecked()
	}
	return true
}

// sessionDeliverable is whether the session named may be emailed or exported
// now (W-0029 part 8, item 7, codex-320). It must be the open session, held by
// the app admitted now. A session held by nobody (a live contact opened it
// with no app running) waits for an app's answer, and in an archive switch's
// closing phase nothing is served.
//
// A process that has just started has admitted no app yet. The app that holds
// the session is then the one asking: its shell admits it again when it sees
// the restart, and until then the state read names the session open for that
// app alone (sessionResponse). Any other lifetime, or none, is refused. So is
// the holder when the start's own test could not close a session it owed a
// close, by an arrival or a later default: the start goes on, and the
// admission closes it before it admits an app (codex-321).
//
// The state read's own name for the state is not used here: it tells the app
// that held the session that the session is open even after a later app has
// been admitted and been asked the recovery question about it.
func sessionDeliverable(sel sqlite.SessionSelection, named, caller, current string, closing bool) bool {
	o := sel.Open
	if closing || o == nil || o.Holder == "" || sel.CloseOwed || !strings.EqualFold(o.ID, named) {
		return false
	}
	if current == "" {
		return o.Holder == caller
	}
	return o.Holder == current
}
