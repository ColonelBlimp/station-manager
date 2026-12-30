package qsoservice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	stderr "errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/adif"
	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/enums/bands"
	"github.com/ColonelBlimp/station-manager/internal/enums/modes"
	"github.com/ColonelBlimp/station-manager/internal/enums/upload/action"
	"github.com/ColonelBlimp/station-manager/internal/enums/upload/origin"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// dedupeRefetchTimeout bounds the post-insert duplicate refetch on a fresh
// context — the row is already committed in sqlite by then, so this is a
// bounded pure-read; detaching from the request ctx keeps a request-deadline
// expiry from turning a known duplicate into a 500 (review 2026-05-02 M2).
const dedupeRefetchTimeout = 2 * time.Second

// cacheWarmTimeout bounds the post-commit contacted_station cache write, which
// also runs on a context detached from the request (see the call site). Same
// shape as dedupeRefetchTimeout: the QSO is already committed, so this is a
// bounded local write that must neither inherit the request's deadline nor
// outlive its usefulness.
const cacheWarmTimeout = 2 * time.Second

// Submit validates an ADIF record, checks for duplicates, and atomically
// stores the QSO and its upload-queue rows. It and SubmitLive are the PUBLIC
// entry points (POST /v1/qso): each always mints a fresh UUIDv7 and never
// honours a caller-supplied APP_SM_QSO_ID, so a client cannot choose a QSO's
// canonical identity (identity-spoofing guard — review 2026-06-04 H1).
//
// Submit is the DELIBERATE submit: one the default guard did not classify as
// live (POST /v1/qso naming a logbook the page does not assert as its
// default). It stores exactly as SubmitLive does and joins no operating
// session (W-0029 part 5, B4).
//
// If force is true, the dedupe check is skipped (contest edge case per
// api.md Section 4.2).
func (s *Service) Submit(ctx context.Context, logbookID int64, rec adif.Record, force bool) (SubmitResult, error) {
	return s.submit(ctx, logbookID, s.stampMyRig(rec), force, submitDeliberate, nil)
}

// SubmitLive is the submit of a contact made while operating: a Phone/CW
// submit the default guard classified as live, or an FT8 completed exchange.
// It is Submit, and once the membership is connected (SetSessionMembership)
// the contact also joins the open operating session, in its own transaction
// (ADR 0100 §2; W-0029 part 5, A). No session state refuses the contact; a
// database failure in that step rolls the contact back like any other.
func (s *Service) SubmitLive(ctx context.Context, logbookID int64, rec adif.Record, force bool) (SubmitResult, error) {
	return s.submit(ctx, logbookID, s.stampMyRig(rec), force, submitOperating, nil)
}

// stampMyRig stamps the derived MY_RIG on a record that is logged now
// (config.md §10): the active rig's per-rig override, else its rigdef Name.
// Authoritative — clients no longer set MY_RIG, and the one helper covers the
// phone/CW handler and the FT8 e4 sink. SubmitImport deliberately does NOT
// stamp (it preserves an imported QSO's own MY_RIG). Config is required
// (Initialize enforces it) and submit() dereferences it unconditionally, so
// there's no nil-guard here.
func (s *Service) stampMyRig(rec adif.Record) adif.Record {
	rec.MyRig = s.stampedMyRig(s.Config.Snapshot())
	return rec
}

// submitMode is the entry point a submit came through.
type submitMode int

const (
	// submitDeliberate is Submit: stored as a contact logged now, in no session.
	submitDeliberate submitMode = iota
	// submitOperating is SubmitLive: a contact made while operating.
	submitOperating
	// submitImport is SubmitImport and the batch import's record-by-record
	// fallback: the trusted import path.
	submitImport
)

// stampedMyRig is the MY_RIG a live submit stamps (config.md §10). Pinned to the
// rig the bridge actually connected to at startup, not the live default_rig_id —
// a runtime "Set as default" only reconnects the bridge on the next restart, so
// following the live default would mis-attribute QSOs still made on the
// connected rig (codex e539a080 P1). Unpinned (tests) → live.
func (s *Service) stampedMyRig(snap config.Config) string {
	if s.activeRigPinned {
		return snap.ResolveMyRigFor(s.activeRigID)
	}
	return snap.ResolveMyRig()
}

// effectiveOperatorAndName applies ADR 0055's live-submit defaults: OPERATOR
// from default_operator when the record omits it (a supplied OPERATOR wins);
// MY_NAME from the roster entry matching the EFFECTIVE operator whenever the
// record omits it, even if OPERATOR itself was supplied (codex review of
// c391ff3b).
func effectiveOperatorAndName(cfg config.Config, operator, myName string) (string, string) {
	if strings.TrimSpace(operator) == "" {
		operator = strings.TrimSpace(cfg.DefaultOperator)
	}
	if op := strings.TrimSpace(operator); op != "" && strings.TrimSpace(myName) == "" {
		for i := range cfg.Operators {
			if strings.EqualFold(cfg.Operators[i].Callsign, op) {
				myName = cfg.Operators[i].Name
				break
			}
		}
	}
	return operator, myName
}

// SubmitImport is the restore/import entry point (cmd/smd import). Unlike
// Submit it PRESERVES a valid caller-supplied UUIDv7 — carried onto qso.UUID
// by adif.RecordToQso from the record's APP_SM_QSO_ID — so an exported logbook
// re-imports with its canonical identities intact (ADR 0016; H1). A missing or
// malformed supplied UUID falls back to a freshly minted one. Kept distinct
// from Submit so only the trusted import path, never the public endpoint, can
// set a QSO's identity from the wire.
//
// forwardTo names the forwarders (by config name, case-insensitive) the
// imported QSO should be QUEUED to upload to. It is normally empty: importing
// a historical logbook must never auto-upload to QRZ/ClubLog (retrospective
// backfill is operator-driven, never automatic — ADR 0022). `smd import
// --forward qrz,…` is the explicit opt-in; bulk backfill of an already-stored
// log is the logbook SPA's job, not the importer's. A destination that forbids
// bulk backfill entirely refuses up front (refuseBulkBackfillImport).
func (s *Service) SubmitImport(ctx context.Context, logbookID int64, rec adif.Record, force bool, forwardTo []string) (SubmitResult, error) {
	if err := refuseBulkBackfillImport(forwardTo, s.routesFor(logbookID)); err != nil {
		return SubmitResult{}, err
	}
	return s.submit(ctx, logbookID, rec, force, submitImport, forwardTo)
}

// resolveSubmitUUID applies the UUID policy (ADR 0016; review 2026-06-04 H1):
// preserve=false (public submit) always mints a fresh UUIDv7; preserve=true
// (import/restore) keeps the supplied UUID when it is a valid UUIDv7, and mints
// otherwise. Pure + free so the policy is unit-testable without the DB path.
func resolveSubmitUUID(supplied string, preserve bool) string {
	if preserve && utils.IsValidUUIDv7(supplied) {
		return supplied
	}
	return utils.NewUUIDv7()
}

// prepareQso runs all of a submit's validation + normalization for one ADIF
// record and returns an insert-ready Qso (with DedupeKey + UUID set) plus its
// dedupe key. It performs NO database access — the logbook callsign is passed in
// (the caller looks it up: submit once per record, the bulk importer once for
// the whole run, hoisting that query out of its per-record loop). A caller-facing
// validation failure is returned as a *SubmitError. Shared by the live submit
// path and SubmitImportBatch so both validate IDENTICALLY (no drift).
func (s *Service) prepareQso(rec adif.Record, logbookID int64, logbookCallsign string, force, isImport bool) (types.Qso, string, error) {
	const op errors.Op = "qsoservice.prepareQso"

	// ---- Validate required fields ----
	call := strings.ToUpper(strings.TrimSpace(rec.Call))
	if call == "" {
		return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "CALL is required"}
	}
	if !IsValidCallsign(call) {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: "CALL must be 3-32 characters and contain at least one digit"}
	}

	band := strings.ToLower(strings.TrimSpace(rec.Band))
	if band == "" {
		return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "BAND is required"}
	}

	mode, submode, err := resolveModePair(rec.Mode, rec.Submode)
	if err != nil {
		return types.Qso{}, "", err
	}

	qsoDate := strings.TrimSpace(rec.QsoDate)
	if qsoDate == "" {
		return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "QSO_DATE is required"}
	}

	timeOn := strings.TrimSpace(rec.TimeOn)
	if timeOn == "" {
		return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "TIME_ON is required"}
	}

	// STATION_CALLSIGN (ADR 0055): for a LIVE submit it is the logbook's OWN
	// callsign — daemon-authoritative, never client-supplied — so a QSO always
	// records the call the logbook represents. This dissolves the former
	// callsign_mismatch gate: a derived value can't disagree with the logbook,
	// and the client can only pick which of its own logbooks to log into. An
	// IMPORT keeps the record's own STATION_CALLSIGN (a historical/mixed log may
	// carry a different callsign), still requiring it present + well-formed.
	var stationCallsign string
	if isImport {
		stationCallsign = strings.ToUpper(strings.TrimSpace(rec.StationCallsign))
		if stationCallsign == "" {
			return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "STATION_CALLSIGN is required"}
		}
		if !IsValidCallsign(stationCallsign) {
			return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: "STATION_CALLSIGN must be 3-32 characters and contain at least one digit"}
		}
	} else {
		// The logbook's callsign is NOT NULL and CHECK(length BETWEEN 3 AND 32)
		// at the schema, so it is always present + valid here; the guard covers a
		// logbook-less caller (a direct test that passes an empty logbookCallsign).
		stationCallsign = strings.ToUpper(strings.TrimSpace(logbookCallsign))
		if stationCallsign == "" {
			return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "the logbook has no callsign to stamp as STATION_CALLSIGN"}
		}
	}

	// ---- Validate field values ----
	if !bands.IsValidBand(band) {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: fmt.Sprintf("BAND %q is not a recognised band", band)}
	}
	if !modes.IsValidMode(mode) {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: fmt.Sprintf("MODE %q is not a recognised mode", mode)}
	}

	qsoDate = utils.SanitizeDateToYYYYMMDD(qsoDate)
	if qsoDate == "" || !utils.IsValidDateYYYYMMDD(qsoDate) {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: "QSO_DATE is not a valid date (expected YYYYMMDD)"}
	}

	// Store the validated time at its native precision — HHMM or HHMMSS (ADIF
	// allows either). Seconds are preserved (FT8's real slot seconds, imported
	// HHMMSS) rather than truncated, so downstream matching (the QSL manager's
	// OQRS, LoTW's time window, chronological order) keeps the fidelity. Dedupe
	// stays at minute precision — see the dedupe key below.
	timeOn = utils.SanitizeTimeToADIF(timeOn)
	if timeOn == "" || !utils.IsValidTimeADIF(timeOn) {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: "TIME_ON is not a valid time (expected HHMM or HHMMSS)"}
	}

	// TIME_OFF is optional. A NON-EMPTY value that won't parse (e.g. "99:99") is
	// malformed garbage — reject it (mirroring the QSO_DATE_OFF guard below and the
	// Update path) rather than silently substituting TIME_ON, which would store a
	// fabricated end time for genuinely bad input. An EMPTY TIME_OFF defaults to
	// TIME_ON: adif.Parse right-trims field values, so an omitted tag, a `<TIME_OFF:0>`
	// tag, and a whitespace-only tag all arrive here as "" and are indistinguishable
	// (codex ef77a7b8 P2) — but every one of them means "no end time given", for which
	// TIME_ON is the correct default, not an error; rejecting an empty tag would break
	// valid ADIF imports. SanitizeTimeToADIF returns a valid time or "", so a non-empty
	// result needs no further format check.
	rawTimeOff := strings.TrimSpace(rec.TimeOff)
	timeOff := utils.SanitizeTimeToADIF(rawTimeOff)
	if rawTimeOff != "" && timeOff == "" {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: "TIME_OFF is not a valid time (expected HHMM or HHMMSS)"}
	}
	if timeOff == "" {
		timeOff = timeOn
	}

	rawDateOff := strings.TrimSpace(rec.QsoDateOff)
	qsoDateOff := utils.SanitizeDateToYYYYMMDD(rawDateOff)
	// A non-empty value that sanitizes to empty is a malformed date — reject it
	// rather than silently dropping it (which would then mis-report an overnight
	// QSO as "TIME_ON is after TIME_OFF without a QSO_DATE_OFF").
	if rawDateOff != "" && qsoDateOff == "" {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: "QSO_DATE_OFF is not a valid date"}
	}

	// ---- Validate time coherence ----
	// Both directions, seconds-aware where both times carry them — the shared
	// validateTimeCoherence (review 2026-08-07 #4).
	if err := validateTimeCoherence(timeOn, timeOff, qsoDate, qsoDateOff, true); err != nil {
		return types.Qso{}, "", err
	}

	// ---- Normalize frequency ----
	freqStr := strings.TrimSpace(rec.Freq)
	if freqStr == "" {
		return types.Qso{}, "", &SubmitError{Code: "missing_required_field", Message: "FREQ is required"}
	}
	freqKHz, err := utils.ParseFreqMHz(freqStr)
	if err != nil {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: fmt.Sprintf("FREQ %q: %v", freqStr, err)}
	}
	freqMHz := utils.FormatFreqMHz(freqKHz)

	// BAND is a function of FREQ, so derive it from the canonical freq — the operator
	// or an import can supply a BAND that contradicts FREQ, and an impossible pair
	// corrupts the dedupe key below and the forwarded ADIF. FREQ is authoritative (the
	// SPA/rig sets it directly). A freq in no recognised band is rejected outright:
	// IsValidBand and the freq→band table cover the SAME 17 bands (160m–23cm), so an
	// unmapped freq is genuinely out-of-band, not a valid band the table merely misses
	// — live/edit never hit this (rig freqs are in-band), and an out-of-band import
	// record is flagged (per-record error) rather than stored as a corrupt pair.
	// Symmetric with Update (review 2026-06-19 M2; 2026-07-21 review finding 2).
	derivedBand := utils.FrequencyToBand(freqMHz)
	if derivedBand == "" {
		return types.Qso{}, "", &SubmitError{Code: "invalid_field_value", Message: fmt.Sprintf("FREQ %s is not within a recognised amateur band", freqMHz)}
	}
	band = strings.ToLower(derivedBand)

	// ---- Build the Qso ----
	qso := adif.RecordToQso(rec, logbookID)
	qso.ContactedStation.Call = call
	qso.QsoDetails.Band = band
	qso.QsoDetails.Mode = mode
	// Store the SUBMODE we actually validated, not the raw record value — MODE,
	// BAND and CALL are all canonicalised here, and leaving SUBMODE un-normalised
	// meant Update (which does normalise it) would silently rewrite the stored
	// value on the first unrelated edit.
	qso.QsoDetails.Submode = submode
	qso.QsoDetails.QsoDate = qsoDate
	qso.QsoDetails.TimeOn = timeOn
	qso.QsoDetails.TimeOff = timeOff
	qso.QsoDetails.QsoDateOff = qsoDateOff
	qso.QsoDetails.Freq = freqMHz
	qso.LoggingStation.StationCallsign = stationCallsign

	// OPERATOR + MY_NAME (ADR 0055): the roster is the fallback identity, so
	// configuring it actually takes effect. Live submit only — an import keeps its
	// own OPERATOR/MY_NAME. The two fields default INDEPENDENTLY (codex review of
	// c391ff3b): OPERATOR defaults from default_operator when the record omits it
	// (a supplied OPERATOR — the SPA's current-op pick, or a guest — wins); MY_NAME
	// fills from the roster entry matching the EFFECTIVE OPERATOR whenever it's
	// absent, even if OPERATOR itself was supplied.
	if !isImport && s.Config != nil {
		qso.LoggingStation.Operator, qso.LoggingStation.MyName = effectiveOperatorAndName(
			s.Config.Snapshot(), qso.LoggingStation.Operator, qso.LoggingStation.MyName)
	}

	if strings.TrimSpace(qso.ContactedStation.Country) == "" {
		qso.ContactedStation.Country = "Unknown"
	}

	// RST defaults (skipped for FT8, whose reports are dB SNR; see review M3).
	if !snrReportMode(mode, qso.QsoDetails.Submode) {
		if strings.TrimSpace(qso.QsoDetails.RstSent) == "" {
			qso.QsoDetails.RstSent = "59"
		}
		if strings.TrimSpace(qso.QsoDetails.RstRcvd) == "" {
			qso.QsoDetails.RstRcvd = "59"
		}
	}

	// Schema-mirroring length caps, after the defaults so the final values are
	// what is checked (review 2026-08-07 #3).
	if err := validateSchemaLengths(qso.QsoDetails.RstSent, qso.QsoDetails.RstRcvd,
		qso.ContactedStation.Country, true); err != nil {
		return types.Qso{}, "", err
	}

	// ---- Dedupe key ----
	// Minute precision (TimeToHHMM) so dedupe behaviour is unchanged by the move
	// to HHMMSS storage: a QRZ re-import (HHMM, seconds stripped) of a QSO stored
	// with HHMMSS hashes identically and is caught as a duplicate — it never
	// overwrites the seconds. Existing stored dedupe keys stay valid too.
	dedupeKey := ComputeDedupeKey(call, band, mode, strconv.FormatInt(freqKHz, 10), qsoDate, utils.TimeToHHMM(timeOn))
	if force {
		// Force mode: a random key so the UNIQUE index never blocks the insert
		// (this QSO won't be deduplicated).
		nonce := make([]byte, dedupeKeyBytes)
		if _, err = rand.Read(nonce); err != nil {
			return types.Qso{}, "", errors.New(op).WithErr(err).WithMsg("generating force nonce")
		}
		dedupeKey = hex.EncodeToString(nonce)
	}
	qso.DedupeKey = dedupeKey

	// UUID policy (ADR 0016; H1): public Submit always mints; import preserves a
	// valid supplied UUIDv7 (carried onto qso.UUID by RecordToQso).
	qso.UUID = resolveSubmitUUID(qso.UUID, isImport)

	return qso, dedupeKey, nil
}

// submit is the shared implementation. submitImport marks the trusted import/restore
// path (SubmitImport) and drives every divergence from a live/public submit:
// it preserves a valid supplied UUIDv7 (vs. always minting), relaxes the
// logbook-callsign match (a historical/mixed log may carry a different
// callsign), and enqueues upload rows only for forwarders named in forwardTo
// (default none) — importing a historical logbook must never auto-upload
// (retrospective backfill is operator-driven, never automatic; ADR 0022).
// submitOperating differs from submitDeliberate in one thing: the logging step.
func (s *Service) submit(ctx context.Context, logbookID int64, rec adif.Record, force bool, mode submitMode, forwardTo []string) (SubmitResult, error) {
	const op errors.Op = "qsoservice.Submit"
	isImport := mode == submitImport

	// Logbook must exist; the callsign-match check (live submits only) lives in
	// prepareQso, which takes the callsign as a param. Looked up once here per
	// submit (SubmitImportBatch hoists this same lookup out of its per-record loop).
	logbookCallsign, lberr := s.DB.LogbookCallsignByIDWithContext(ctx, logbookID)
	if lberr != nil {
		if stderr.Is(lberr, errors.ErrNotFound) {
			return SubmitResult{}, &SubmitError{Code: "logbook_not_found", Message: "logbook does not exist"}
		}
		return SubmitResult{}, errors.New(op).WithErr(lberr).WithMsg("looking up logbook callsign")
	}

	qso, dedupeKey, err := s.prepareQso(rec, logbookID, logbookCallsign, force, isImport)
	if err != nil {
		return SubmitResult{}, err
	}
	call := qso.ContactedStation.Call

	// ---- Dedupe ----
	// Every key the record may already be stored under (dedupeKeysFor): its own,
	// and the legacy one for a pair such as MFSK/FT4 — a contact stored as
	// MODE=FT4 before the catalogue moved FT4 under MFSK keeps its old key until
	// an edit recomputes it, and a re-import must find it rather than add a copy
	// that then blocks the original's next edit (codex 40238d47 P2). The bulk
	// import shares findStored.
	if !force {
		existing, found, derr := s.findStored(ctx, logbookID, qso)
		if derr != nil {
			return SubmitResult{}, errors.New(op).WithErr(derr).WithMsg("dedupe check failed")
		}
		if found {
			s.logDuplicateRefused(logbookID, call, qso.QsoDetails.QsoDate,
				qso.QsoDetails.TimeOn, existing.UUID, existing.ID)
			return SubmitResult{Status: "duplicate", UUID: existing.UUID, ID: existing.ID}, nil
		}
	}

	// ---- Atomic write: QSO + upload-queue rows ----
	// The write's place in the live-state order, taken before its transaction (W-0033
	// slice 2, step 3, group 3); End resolves any path that does not.
	live := s.DB.ReserveLive()
	defer live.End()
	tx, cancel, err := s.DB.BeginTxContext(ctx)
	if err != nil {
		return SubmitResult{}, errors.New(op).WithErr(err).WithMsg("failed to begin transaction")
	}
	defer cancel()

	qsoID, err := s.DB.InsertQsoTx(ctx, tx, qso)
	if err != nil {
		s.rollbackTx(tx, op, live)

		// The logbook was deleted between the preflight above and the insert
		// (InsertQsoTx re-checks the parent inside the tx — 2026-07-22 sqlite
		// review, finding 2). Same outcome the preflight would have produced
		// had the delete landed a moment earlier, so report it identically
		// rather than as a daemon error.
		if stderr.Is(err, errors.ErrNotFound) {
			return SubmitResult{}, &SubmitError{Code: "logbook_not_found", Message: "logbook does not exist"}
		}

		// Race window: two submits with identical dedupe-key inputs
		// can both pass the pre-transaction FetchQsoByDedupeKey check
		// above and both try to insert. The second to hit the UNIQUE
		// index on (logbook_id, dedupe_key) WHERE deleted_at IS NULL
		// fails here. From the client's point of view this is a
		// duplicate, not a daemon error — the submit path is
		// advertised as idempotent (see api.md §4.2; the text-file
		// fallback relies on this). Translate the constraint violation
		// into a duplicate outcome.
		//
		// Refetch uses a fresh context detached from the request: by
		// this point the duplicate row is committed in sqlite, so the
		// lookup is bounded and pure-read. Inheriting `ctx` would let
		// a request-deadline expiry turn a known-duplicate into a
		// generic 500 — the M2 finding from the 2026-05-02 review.
		// No `!force` guard here: force skips the dedupe PRE-CHECK, but the
		// DB's unique indexes still fire — a forced submit that collides can
		// never insert, so classifying the violation (duplicate / uuid_conflict)
		// beats surfacing a generic insert error. (Review 2026-07-05: the old
		// `&& !force` made uuid_conflict unreachable under a future --force
		// import.)
		if sqlite.IsUniqueConstraintError(err) {
			refetchCtx, refetchCancel := context.WithTimeout(context.Background(), dedupeRefetchTimeout)
			existing, ferr := s.DB.FetchQsoByDedupeKeyWithContext(refetchCtx, logbookID, dedupeKey)
			refetchCancel()
			if ferr == nil {
				s.logDuplicateRefused(logbookID, call, qso.QsoDetails.QsoDate,
					qso.QsoDetails.TimeOn, existing.UUID, existing.ID)
				return SubmitResult{Status: "duplicate", UUID: existing.UUID, ID: existing.ID}, nil
			}
			// The dedupe refetch missed, so the violated index wasn't
			// (logbook_id, dedupe_key) — it's the global UNIQUE(uuid). Only
			// the import/restore path preserves a supplied UUID, so only it
			// can collide here: re-importing an exported log whose QSO was
			// edited after export (dedupe key changed, UUID unchanged).
			// Classify as a per-record uuid_conflict so a batch import reports
			// the one offender and continues (importBatchFallback) instead of
			// aborting the whole run. Restore-from-export is the designed P1
			// backup workflow (ADR 0016 / ADR 0040), so this path is real.
			if isImport {
				return SubmitResult{}, &SubmitError{
					Code:    "uuid_conflict",
					Message: "a QSO with this UUID already exists",
				}
			}
			// For a public submit (fresh-minted UUID) a missing row on the
			// follow-up query is a genuine anomaly — fall through to surface
			// the original insert error.
		}

		return SubmitResult{}, errors.New(op).WithErr(err).WithMsg("failed to insert QSO")
	}

	// Insert upload-queue rows for each ENABLED binding of the QSO's logbook
	// whose action_filter includes 'insert' (ADR 0082 routing; ADR 0039:
	// `enabled` gates enqueue — a disabled binding gets no rows).
	// Inside the same transaction as the QSO insert per the one-fails-all-fail
	// invariant (see docs/v2-design/forwarding.md §1). No enabled forwarders →
	// the loop is a no-op and only the QSO row is committed.
	// Names of the forwarders this QSO was actually queued to — recorded on the
	// "QSO stored" line so "why did this QSO never reach ClubLog?" is answerable:
	// queued-and-failed, queued-and-pending, and never-queued are three different
	// problems and were one identical log (Q5). Non-nil so an empty fan-out logs an
	// explicit [] ("queued nowhere"), not a missing field.
	routes := s.routesFor(logbookID)
	forwardedTo := make([]string, 0, len(routes))
	for _, fwd := range routes {
		if !shouldEnqueue(fwd, action.Insert) {
			continue
		}
		// Import enqueues only for forwarders the operator explicitly named via
		// `smd import --forward`; default import (empty forwardTo) uploads
		// nothing. The live/public path passes nil forwardTo and isImport=false,
		// so this gate never trips for it.
		if isImport && !forwarderNamed(forwardTo, fwd.Name) {
			continue
		}
		// live vs import from the SAME flag that already distinguishes the two
		// callers of this function — SubmitImport(true) and the batch fallback set
		// it, Submit(false) does not. Deriving it here covers the fallback path for
		// free (submit_batch.importBatchFallback re-runs through here).
		org := origin.Live
		if isImport {
			org = origin.Import
		}
		if err = s.DB.InsertQsoUploadTx(ctx, tx, qsoID, action.Insert, fwd.Name, fwd.Type, org); err != nil {
			s.rollbackTx(tx, op, live)
			return SubmitResult{}, errors.New(op).WithErr(err).WithMsg("failed to insert upload-queue row")
		}
		forwardedTo = append(forwardedTo, fwd.Name)
	}

	// The logging step, last in the transaction (ADR 0100 §2; W-0029 part 5,
	// C1): the QSO's row has held the writer's position since its insert.
	sessionID, sessionChanged, err := s.joinSession(ctx, tx, qsoID, mode)
	if err != nil {
		s.rollbackTx(tx, op, live)
		return SubmitResult{}, errors.New(op).WithErr(err).WithMsg("failed to put the QSO into the operating session")
	}

	if err = live.CommitTx(tx, true); err != nil {
		return SubmitResult{}, errors.New(op).WithErr(err).WithMsg("failed to commit transaction")
	}

	s.logStored(qsoID, qso, forwardedTo, force, isImport)

	s.Hub.Publish(events.NameQsoStored, events.QsoStoredPayload{
		QsoUUID:            qso.UUID,
		QsoID:              qsoID,
		LogbookID:          logbookID,
		OperatingSessionID: sessionID,
	})
	s.notifyCommitted()
	sessionChanged()

	// Best-effort contacted_station upsert — the second write path
	// per ADR 0017 #10. Outside the QSO transaction (cache writes
	// are best-effort per the one-fails-all-fail invariant): the QSO
	// is already committed, so a cache-write failure here logs a
	// warning but doesn't fail the submit response.
	//
	// Subsequent enrichment Tabs may overwrite the country fields
	// with hamnut's truth per ADR 0017 #11; the operator's QSO row
	// preserves what they typed regardless.
	//
	// Runs on a FRESH context, detached from the request — same reasoning as the
	// post-insert dedupe refetch above. By this point the QSO is committed and
	// the response is decided, so this write's only job is to warm the cache; it
	// must not be abandoned because the client went away (a closed SPA tab, a
	// curl ^C, a request deadline). Inheriting ctx meant the operator's own
	// disconnect silently skipped warming the cache for the callsign they had
	// just worked. SubmitImportBatch deliberately keeps the request ctx: there a
	// cancel is the operator's Ctrl-C on `smd import`, where stopping IS correct.
	warmCtx, warmCancel := context.WithTimeout(context.Background(), cacheWarmTimeout)
	uerr := s.refCacheDB().UpsertContactedStationWithContext(warmCtx, qso.ContactedStation)
	warmCancel()
	if uerr != nil {
		s.Logger.WarnWith().
			Err(uerr).
			Str("call", call).
			Msg("contacted_station upsert failed (best-effort, QSO already stored)")
	}

	return SubmitResult{Status: "stored", UUID: qso.UUID, ID: qsoID}, nil
}

// logStored is the "QSO stored" line of a committed submit. forced records the
// deliberate dedupe bypass (force skips the duplicate check entirely — a core
// storage invariant), and source distinguishes a live QSO from an import;
// neither is otherwise recoverable (the access log drops RawQuery, a
// credential-leak defence). Feeds the FT8 deliberate-vs-accidental duplicate
// item (Q9). forwardedTo is non-nil, so an empty fan-out logs an explicit [].
func (s *Service) logStored(qsoID int64, qso types.Qso, forwardedTo []string, force, isImport bool) {
	source := "live"
	if isImport {
		source = "import"
	}
	s.Logger.InfoWith().
		Int64("qso_id", qsoID).
		Str("uuid", qso.UUID).
		Int64("logbook_id", qso.LogbookID).
		Str("call", qso.ContactedStation.Call).
		Str("qso_date", qso.QsoDetails.QsoDate).
		Str("time_on", qso.QsoDetails.TimeOn).
		Str("freq_mhz", qso.QsoDetails.Freq).
		Str("band", qso.QsoDetails.Band).
		Str("mode", qso.QsoDetails.Mode).
		Strs("forwarded_to", forwardedTo).
		Bool("forced", force).
		Str("source", source).
		Msg("QSO stored")
}

// (isUniqueConstraintError moved to sqlite.IsUniqueConstraintError —
// see docs/decisions/0018-sqlite-driver-modernc.md. The previous
// local copy detected the wrong driver's typed error type — daemon
// uses modernc.org/sqlite, not mattn/go-sqlite3 — and fell through
// to the substring fallback at runtime.)

// logDuplicateRefused records a submit the dedupe check turned away
// (logging-gaps Q3): the QSO that was NOT written is the one the operator
// will ask about — they saw the rejection — yet only the stored path logged,
// which is backwards for diagnosis. Info, naming the refused submission and
// the row it collided with. Shared by the pre-transaction dedupe check and
// the unique-index race path so the two records cannot drift apart.
func (s *Service) logDuplicateRefused(logbookID int64, call, qsoDate, timeOn, existingUUID string, existingID int64) {
	s.Logger.InfoWith().
		Int64("logbook_id", logbookID).
		Str("call", call).
		Str("qso_date", qsoDate).
		Str("time_on", timeOn).
		Str("existing_uuid", existingUUID).
		Int64("existing_qso_id", existingID).
		Msg("QSO duplicate refused")
}
