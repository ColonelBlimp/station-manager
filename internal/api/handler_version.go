package api

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"runtime"
	"strconv"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/buildinfo"
)

// processInstance identifies this run of the daemon: minted ONCE per process, at start,
// and published as `instance` in /v1/version, as `daemon_instance` in /v1/app/lifetime and
// in the X-Sm-Daemon-Instance header on credentialed responses from the app listener. A
// restart mints a new one, so a client can tell the freshly-respawned daemon from the
// still-shutting-down old process even if a poll lands on the old one over a reused
// keep-alive connection — it waits for the instance to CHANGE, not merely for any 200
// (codex 85997b79 P2). It is also the run identifier of ADR 0105 decision 2 (fourth
// amendment; W-0033 slice 2, criterion 2): two live-state readings that differ in it span
// a restart. Clients compare it for equality only.
var processInstance = mintProcessInstance(time.Now())

// processInstanceRandomBytes is the random part of a run identifier: 128 bits, so two
// starts sharing one is extremely unlikely.
const processInstanceRandomBytes = 16

// mintProcessInstance makes one run's identifier: the start time in base 36, which shows
// when the run began, then sixteen random bytes as base64url. The random part, generated
// independently at every start, makes reuse extremely unlikely, even when two starts read
// the same clock; an identifier made from the clock alone repeated then.
func mintProcessInstance(start time.Time) string {
	var b [processInstanceRandomBytes]byte
	// crypto/rand.Read never returns an error and always fills b: it ends the program
	// if the operating system's source fails (Go 1.24 and later).
	_, _ = rand.Read(b[:])
	return strconv.FormatInt(start.UnixNano(), 36) + "." + base64.RawURLEncoding.EncodeToString(b[:])
}

// handleVersion returns daemon-build, Go-runtime, and schema-migration
// version info. Diagnostic endpoint: lets operators confirm which
// daemon build is running and which DB migration level is applied.
//
// Shape:
//
//	{
//	  "daemon":  "1.2.3" | "dev",
//	  "env":     "dev" | "release",   // build provenance (source vs packaged)
//	  "go":      "go1.24.0",
//	  "schema":  { "version": 1, "dirty": false }
//	}
//
// If the schema query fails, the schema field is omitted but the
// endpoint still responds 200 — failing to report schema version
// shouldn't mask the rest of the info.
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	type schemaInfo struct {
		Version uint64 `json:"version"`
		Dirty   bool   `json:"dirty"`
	}
	// archiveInfo names the active QSO archive (ADR 0071): identity, label and
	// ownership only — the file path is server-side information and stays off
	// the wire.
	type archiveInfo struct {
		ID        string `json:"id"`
		Label     string `json:"label"`
		Ownership string `json:"ownership"`
		// DefaultLogbookUUID is the default this generation serves (ADR 0097
		// §4): a reconnecting tab compares it with the default it asserts.
		DefaultLogbookUUID string `json:"default_logbook_uuid,omitempty"`
	}
	type versionResponse struct {
		Daemon   string       `json:"daemon"`
		Env      string       `json:"env"`
		Go       string       `json:"go"`
		Instance string       `json:"instance"`
		Schema   *schemaInfo  `json:"schema,omitempty"`
		Archive  *archiveInfo `json:"archive,omitempty"`
	}

	resp := versionResponse{
		Daemon:   s.daemonVersion,
		Env:      buildinfo.Env,
		Go:       runtime.Version(),
		Instance: processInstance,
	}
	if snap := s.cfg.Snapshot(); snap.ActiveQsoArchiveID != "" {
		if a := snap.QsoArchiveByID(snap.ActiveQsoArchiveID); a != nil {
			resp.Archive = &archiveInfo{ID: a.ID, Label: a.Label, Ownership: string(a.Ownership)}
			if _, def, err := s.effectiveDefault(r.Context()); err == nil {
				resp.Archive.DefaultLogbookUUID = def
			} else {
				s.logger.WarnWith().Err(err).Msg("failed to read the effective default logbook")
			}
		}
	}

	if ver, dirty, err := s.db.SchemaVersionWithContext(r.Context()); err == nil {
		resp.Schema = &schemaInfo{Version: ver, Dirty: dirty}
	} else {
		s.logger.WarnWith().Err(err).Msg("failed to read schema version")
	}

	s.writeJSON(w, http.StatusOK, resp)
}
