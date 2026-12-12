package api

import (
	"context"
	"crypto/tls"
	stderr "errors"
	stdlog "log"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ColonelBlimp/station-manager/frontend"
	"github.com/ColonelBlimp/station-manager/internal/api/httpkit"
	"github.com/ColonelBlimp/station-manager/internal/bridge"
	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/email"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/evidence"
	"github.com/ColonelBlimp/station-manager/internal/ft8"
	"github.com/ColonelBlimp/station-manager/internal/logging"
	"github.com/ColonelBlimp/station-manager/internal/lookup"
	"github.com/ColonelBlimp/station-manager/internal/qsoservice"
	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/ColonelBlimp/station-manager/manual"
)

// Server holds the HTTP server and its dependencies.
type Server struct {
	httpServer *http.Server
	listener   net.Listener
	// The desktop app's listener (ADR 0103; W-0027 C1c): a second http.Server sharing
	// httpServer's handler chain (one station, two listeners), serving TLS on loopback
	// with smd's own identity. Nil until BindApp succeeds; guarded by appMu.
	appMu       sync.Mutex
	appServer   *http.Server
	appListener net.Listener       // the TLS listener served by appServer
	appOwner    *closeOnceListener // close-once owner of the raw TCP listener beneath it
	appPort     int                // the bound port, which the app's Host and Origin must name
	appClosed   bool               // the stop has begun: BindApp refuses, as nothing would close it
	// bindDone is closed once ListenAndServe's bind has finished, bound or not (BindAttempted).
	bindDoneOnce, bindDoneClose sync.Once
	bindDone                    chan struct{}
	cfg                         *config.Service
	// servedArchiveID is the archive this daemon generation has open, read
	// from the file's identity at startup (SetServedArchive). Requests that
	// would act on an archive are checked against it (archive_guard.go).
	servedArchiveID string
	// startupForwarders is the set of forwarder names with a running worker:
	// derived from cfg at construction as a default, replaced by the daemon
	// with the active archive's enabled, unheld bindings (SetRunningForwarders).
	// It mirrors the enabled worker set built from cfg at daemon
	// startup. PUT /v1/config updates cfg immediately; workers change on restart.
	startupForwarders map[string]struct{}
	// queueNames is the ordered set of names the queue endpoints know: the
	// active archive's bindings (ADR 0082), resolved or not, in listing order;
	// derived from cfg at construction as a default, replaced by the daemon
	// (SetForwarderQueueNames). The readout lists them; clear and retry accept
	// only them.
	queueNames []string
	qso        *qsoservice.Service
	db         *sqlite.Service
	logger     *logging.Service
	// logHealth reports whether the durable log writer is currently failing, for
	// /v1/healthz. Wired from logger (the real implementer) in New; a test can
	// override it to drive the degraded branch without a failing file. Nil is
	// treated as healthy.
	logHealth logHealthReporter
	// dbHealth logs DB-ping health as transitions only, so /v1/healthz surfaces the
	// unhealthy cause + recovery duration without flooding under frequent polling (L10).
	dbHealth *dbHealthLog
	hub      *events.Hub
	enrich   *lookup.Orchestrator
	mailer   *email.Service
	bridge   *bridge.Service
	ft8      *ft8.Service
	evidence *evidence.Service
	// stopTxForRetune stops any SM-owned transmission before a command that moves
	// the rig off frequency. Injected by cmd/smd (same shape as ft8.SetTxKeyer /
	// SetDialSource) so internal/api can compose the two subsystems without either
	// importing the other. Nil when there is no FT8 subsystem to stop.
	stopTxForRetune func() error
	limits          *loadLimiter
	kit             *httpkit.Kit
	protocol        string
	// The operating-client check (W-0027 C2; operating_client.go), always applied. The
	// matcher is set once, before serving.
	operatingCredential atomic.Pointer[func(presented string) bool]
	// admission is the desktop app's current lifetime (W-0027 C4a; app_admission.go).
	admission appAdmission
	// sessionClock is the instant a session transition is recorded at; time.Now
	// unless a test sets it (operating_session.go).
	sessionClock func() time.Time
	// sessionReadGap, when non-nil, runs between the session read route's read
	// of the file and its naming of the state: the point a test uses to show
	// nothing can come between the two. Nil in production.
	sessionReadGap func()
	// sessionSelectionChecked, when non-nil, runs once the Session's email or
	// export check has passed and let go of the admission's order, before
	// anything is fetched (operating_session_delivery.go). Nil in production.
	sessionSelectionChecked func()
	// completionDrain waits for FT8 completion logging already earned
	// (SetCompletionDrain); nil when there is none to wait for.
	completionDrain func()
	// exitSeal is the exit report's own seal on the live-entry gate
	// (SetLiveEntryGate); nil when there is no gate.
	exitSeal *LiveEntrySeal
	// declaredRoutes is every pattern registered at construction (DeclaredRoutes).
	declaredRoutes []string
	// ft8ApplyTestGap, when non-nil, runs ONCE between the config snapshot and
	// the sequencer apply in applyCommittedFt8MaxRepeats — the deterministic
	// interleaving point for the stale-apply race test (codex 2026-08-08 P2).
	// The window is a few instructions wide, so a stress test never hits it;
	// nil in production.
	ft8ApplyTestGap func()
	// ft8ApplyMu serializes applyCommittedFt8MaxRepeats — see its comment.
	ft8ApplyMu               sync.Mutex
	defaultPageLimit         int
	maxPageLimit             int
	maxContactHistoryResults int
	daemonVersion            string
	// smcloudRec is the generation's SM Cloud reconcile set, one entry per
	// enabled binding (POST /v1/smcloud/reconcile). Injected by cmd/smd via
	// SetSmcloudReconcile; with no runnable entry the route answers 503.
	smcloudRec []SmcloudReconcileEntry
	// restart triggers a graceful daemon restart (POST /v1/restart). Injected by
	// cmd/smd via SetRestart; nil → the route answers 503.
	restart RestartFunc
	// archives is the QSO archive port (ADR 0071). Injected by cmd/smd via
	// SetArchiveManager; nil → the /v1/qso-archives routes answer 503.
	archives ArchiveManager
	// defaultChanger is the default-logbook change port (ADR 0097); liveEntry
	// the gate live Phone / CW submissions are admitted through (nil: no gate).
	defaultChanger DefaultChanger
	liveEntry      *LiveEntryGate
	// archiveSummaryNotifier is the active archive summary's dirty signal (ADR
	// 0084): called after a logbook is created, renamed or deleted. Non-blocking;
	// nil until SetArchiveSummaryNotifier.
	archiveSummaryNotifier atomic.Pointer[func()]
	// shutdownCh is closed by Shutdown to signal long-lived handlers
	// (the SSE event stream) that they should return promptly. r.Context()
	// alone does NOT fire on http.Server.Shutdown — only on connection
	// close — so without this signal an idle SSE subscriber keeps
	// Shutdown blocked until the configured graceful-shutdown timeout
	// expires and the listener force-closes the connection.
	shutdownCh chan struct{}
	// streams tracks the hijacked WebSocket stream handlers (ADR 0099 W1):
	// http.Server.Shutdown neither closes nor waits for them.
	streams streamRegistry
	// shutdownOnce guards the shutdownCh close so Shutdown is idempotent —
	// http.Server.Shutdown is itself safe to call repeatedly, but an
	// unguarded close(shutdownCh) panics ("close of closed channel") on a
	// second call (a future test, supervisor retry, or duplicated teardown).
	shutdownOnce sync.Once
	// listenerMu guards listener: it's assigned in ListenAndServe (serve
	// goroutine) and read by StopAccepting (shutdown goroutine).
	listenerMu sync.Mutex
	// boundListener is the close-once owner of the bound listener (W-0022): it
	// closes it once and keeps that close's result, which Shutdown reports
	// whichever caller closed first. Guarded by listenerMu.
	boundListener *closeOnceListener
	// innerListenerHook and listenerHook, when set, wrap the bound listener
	// beneath and above its close-once owner. Nil in production; package tests
	// use them to inject a close error and to drive the real ListenAndServe /
	// StopAccepting / Shutdown sequence in a chosen order (W-0022).
	innerListenerHook func(net.Listener) net.Listener
	listenerHook      func(net.Listener) net.Listener
	// wsWriteDone, when set, is called by each WebSocket stream handler with
	// the frame name and the error immediately after Conn.Write returns. Nil in
	// production; package tests set it before serving and leave it unchanged
	// until every handler has finished, to tell a completed write from one a
	// shutdown interrupted (ADR 0099 W1; W-0024 acceptance entry 27).
	wsWriteDone func(name string, err error)
	// Session-email mark seams (W-0010 outcome 11), nil in production: package
	// tests set them before the request and leave them unchanged until it
	// returns. sessionEmailAfterSend runs between a successful send and the first
	// marking attempt; sessionEmailBeforeMark runs before each attempt's marking
	// transaction, with the 1-based attempt number; sessionMarkContext replaces
	// the derivation of the marking budget; sessionVerifyRead, sessionMark and
	// sessionStampSync replace the verification read, the database mark and the
	// stamp-sync enqueue. sessionEmailMargin, when not 0, replaces
	// sessionEmailResponseMargin in the response's budget (sessionEmailBudget),
	// so that a test's wait can outlast that budget.
	sessionEmailMargin     time.Duration
	sessionEmailAfterSend  func()
	sessionEmailBeforeMark func(attempt int)
	sessionMarkContext     func(parent context.Context, deadline time.Time) (context.Context, context.CancelFunc)
	sessionVerifyRead      func(ctx context.Context, ids []int64) (map[int64]types.Qso, error)
	sessionMark            func(ctx context.Context, targets []sqlite.SessionEmailTarget, stampDate string) ([]int64, error)
	sessionStampSync       func(ctx context.Context, ids []int64) (int, error)
	// draining is set by StopAccepting at the very start of shutdown. The
	// rejectWhenDraining middleware turns it into a 503 for NEW requests: closing
	// the listener frees the port but leaves existing keep-alive connections
	// open, and the multi-second subsystem teardown runs before Shutdown drains
	// them — so without this gate a client could reach a stopping/stopped
	// subsystem over a held connection (review 2026-07-22 #3).
	draining atomic.Bool
	// shutdownLogged guards the shutdown-completion marker so it is emitted at
	// most once even though Shutdown is idempotent. Separate from shutdownOnce,
	// which is consumed by the shutdownCh close on the FIRST call regardless of
	// whether that call succeeded.
	shutdownLogged atomic.Bool
	// credCorruptWarned latches the A11b GET-side warning. The masked config view is
	// rebuilt on every GET /v1/config, so a forwarder whose stored credential blob
	// will not decode would otherwise log on every read. Each corrupt forwarder is
	// warned once per process (keyed by name); a restart re-arms it — which is fine,
	// because the only way to fix a corrupt blob is an out-of-band config.json edit
	// that needs a restart to take effect anyway. credCorruptMu guards the map.
	credCorruptMu     sync.Mutex
	credCorruptWarned map[string]bool
}

// New constructs a Server from the resolved services and config. The
// daemonVersion string is served by /v1/version; "dev" is the usual
// placeholder when no build-time version is injected.
//
// cfgSvc is the live, mutex-guarded config.Service that GET/PUT
// /v1/config reads from and writes to. Distinct from the cfg snapshot
// used to materialise startup-time tunables (timeouts, limits,
// protocol) and the forwarder worker set; config saves do not restart workers.
func New(cfg config.Config, daemonVersion string, cfgSvc *config.Service, qso *qsoservice.Service, db *sqlite.Service, logger *logging.Service, hub *events.Hub, enrich *lookup.Orchestrator, mailer *email.Service, br *bridge.Service, ft8Svc *ft8.Service) *Server {
	startupForwarders := make(map[string]struct{})
	queueNames := make([]string, 0, len(cfg.Forwarders))
	for _, f := range cfg.Forwarders {
		queueNames = append(queueNames, f.Name)
		if f.Enabled {
			startupForwarders[f.Name] = struct{}{}
		}
	}
	s := &Server{
		cfg:               cfgSvc,
		startupForwarders: startupForwarders,
		queueNames:        queueNames,
		qso:               qso,
		db:                db,
		logger:            logger,
		logHealth:         logger,
		dbHealth:          newDBHealthLog(logger),
		hub:               hub,
		enrich:            enrich,
		mailer:            mailer,
		bridge:            br,
		ft8:               ft8Svc,
		// Wire the retune stop-hook here rather than leaving it to cmd/smd: both
		// halves of that behaviour pass in isolation whether or not they are
		// connected, so the fewer places the wire can be forgotten the better.
		stopTxForRetune:          retuneStopper(tuneStopper(br), ft8Stopper(ft8Svc)),
		limits:                   newLoadLimiter(cfg.Server.MaxConcurrentRequests, cfg.Server.MaxEventSubscribers, cfg.Server.SubmitRatePerSec, cfg.Server.SubmitRateBurst),
		kit:                      httpkit.New(logger, cfg.Server.MaxBodyBytes),
		protocol:                 cfg.Server.Protocol,
		defaultPageLimit:         cfg.Server.DefaultPageLimit,
		maxPageLimit:             cfg.Server.MaxPageLimit,
		maxContactHistoryResults: cfg.Server.MaxContactHistoryResults,
		daemonVersion:            daemonVersion,
		shutdownCh:               make(chan struct{}),
	}

	mux := newRouteMux()
	// FT8 is operated only by the admitted app lifetime, and a replacement seals and
	// stops it before the new lifetime is published.
	if ft8Svc != nil {
		// The FT8 stream is the scope's presence (W-0027 C4b): its handler is told how
		// to read the lifetime this server validated for the request.
		ft8Svc.SetStreamLifetime(appLifetime)
		s.admission.scopes = append(s.admission.scopes, ft8Svc)
	}
	apiMux := s.registerRoutes(mux, cfg, logger, br, ft8Svc)
	s.registerAppAdmission(apiMux)
	s.admission.sessions = serverSessions{s}
	s.registerOperatingSession(apiMux)
	s.registerOperatingSessionExit(apiMux)
	s.registerFt8State(apiMux)
	s.declaredRoutes = append(append([]string(nil), apiMux.patterns...), mux.patterns...)

	// Middleware chain — outermost first:
	//   securityHeaders   — browser-trust headers on EVERY response, incl. 403/500 (ST-2)
	//   logRequests       — access log; observes every completion (incl.
	//                       503 from limitConcurrent and 500 from recoverPanic)
	//   limitConcurrent   — non-SSE concurrent-request cap
	//   recoverPanic      — panic safety net + structured panic log
	//   requireSameOrigin — Host allowlist (all methods) + Origin (unsafe methods)
	//   requireOperatingClient — the operating-client check (W-0027 C2): default deny,
	//                       always. In front of the router, so of every route, page and stream
	//   apiRouter         — dispatches /v1/* to apiMux (re-emitting unmatched-route
	//                       404/405 as the JSON envelope, AW-4) and everything else to
	//                       mux; both carry their own per-route middleware like
	//                       limitSubmitRate / limitEventSubscribers
	s.httpServer = &http.Server{
		Handler: s.securityHeaders(s.logRequests(s.rejectWhenDraining(s.limitConcurrent(s.recoverPanic(s.requireSameOrigin(s.requireOperatingClient(s.apiRouter(apiMux.ServeMux, mux.ServeMux)))))))),
		// net/http writes its own diagnostics — accept errors, TLS handshake
		// failures, and panics on paths recoverPanic does not wrap — through
		// ErrorLog. Left nil it falls back to log.Default(), i.e. stderr, so those
		// land in the journal rather than smd.log: the file an operator is told to
		// read and a remote admin is sent. Warn, not Debug: these are transport
		// abnormalities, not routine access events, and Debug would hide them
		// under the default Info configuration — which is the whole fault being
		// fixed (operator, 2026-08-01).
		ErrorLog: stdlog.New(&httpErrorLogWriter{logger: s.logger}, "", 0),
		// ReadHeaderTimeout caps the pre-handler request-header read
		// independently of ReadTimeout (which budgets headers + body
		// together and is operator-tunable up to longer values for
		// slow clients). A short fixed cap here closes a
		// slowloris-style slow-headers DoS surface — a malicious or
		// buggy client holding the connection open in the headers
		// phase consumes a TCP socket but no MaxConcurrentRequests
		// slot until the handler runs, so without this cap the
		// concurrent-request limit doesn't protect the listener
		// itself. Review finding M3 (2026-05-07).
		ReadHeaderTimeout: time.Duration(cfg.Server.ReadHeaderTimeoutSec) * time.Second,
		ReadTimeout:       time.Duration(cfg.Server.ReadTimeoutSec) * time.Second,
		WriteTimeout:      time.Duration(cfg.Server.WriteTimeoutSec) * time.Second,
		IdleTimeout:       time.Duration(cfg.Server.IdleTimeoutSec) * time.Second,
	}

	return s
}

// registerRoutes wires the /v1/ API namespace onto a dedicated ServeMux (returned to
// New) and the non-API surfaces — SPA root, operator manual, pprof — onto mux.
//
// The two-mux split is load-bearing for AW-4: the SPA catch-all (GET /) path-matches
// every request, so if the /v1/ routes shared its mux, ServeMux would classify an
// unmatched /v1/ request against GET / — a non-GET unknown path would 405 with a
// spurious Allow: GET instead of 404, and a real method mismatch would gain a phantom
// GET in its Allow set. On its own mux the API namespace classifies 404 vs 405 (with an
// accurate Allow) cleanly; New dispatches /v1/ to it through apiRouter, which re-emits
// those plain-text fallbacks as the JSON error envelope.
//
// Split out of New during the ADR 0062 build, when adding ONE route tripped the
// maintidx gate. The routing table is the part of New that grows with every
// endpoint and it is pure wiring — no state, no ordering relationship with the
// struct literal above it — so it is the natural seam. Middleware composition
// deliberately stays in New: that one HAS an order that matters, and reading it
// beside the server it wraps is the point.
// ft8RoutesServed is the ONE gate for the FT8 routes (ft8.Service.Enabled is fixed
// when the service is built, so it answers for this process). GET /v1/config reports
// it as ft8_running, so the SPA can tell the running daemon's FT8 surface apart
// from a saved ft8_enabled still awaiting a restart.
func ft8RoutesServed(svc *ft8.Service) bool {
	return svc != nil && svc.Enabled()
}

// SetArchiveSummaryNotifier wires the active archive summary's dirty signal.
func (s *Server) SetArchiveSummaryNotifier(f func()) {
	s.archiveSummaryNotifier.Store(&f)
}

func (s *Server) notifyArchiveSummary() {
	if f := s.archiveSummaryNotifier.Load(); f != nil && *f != nil {
		(*f)()
	}
}

func (s *Server) registerRoutes(mux *routeMux, cfg config.Config, logger *logging.Service, br *bridge.Service, ft8Svc *ft8.Service) *routeMux {
	// apiMux owns the /v1/ namespace only — never the SPA catch-all — so its built-in
	// 404/405 classification (and Allow header) stay accurate.
	apiMux := newRouteMux()

	// QSO — POST /v1/qso carries the hottest per-endpoint cap (token
	// bucket). See docs/v2-design/api.md §6 for the threat model.
	// The archive guard (archive_guard.go) wraps every route that acts on the
	// archive; it runs outermost so a refused request spends no rate token.
	apiMux.Handle("POST /v1/qso", s.requireArchive(s.requireLiveSubmit(s.limitSubmitRate(http.HandlerFunc(s.handleSubmitQso)))))
	apiMux.Handle("GET /v1/qso/{uuid}", s.archiveIfSupplied(http.HandlerFunc(s.handleGetQso)))
	apiMux.Handle("PATCH /v1/qso/{uuid}", s.requireArchive(http.HandlerFunc(s.handleUpdateQso)))
	apiMux.Handle("DELETE /v1/qso/{uuid}", s.requireArchive(http.HandlerFunc(s.handleDeleteQso)))
	apiMux.HandleFunc("GET /v1/qso/{uuid}/uploads", s.handleListQsoUploads)

	// Manual upload backfill (ADR 0039) — the logbook SPA queues selected
	// stored QSOs for upload to one enabled forwarder. See
	// handler_forwarder_uploads.go.
	apiMux.HandleFunc("POST /v1/forwarder/{name}/uploads", s.handleEnqueueForwarderUploads)

	// Operator-triggered forwarder queue clearing (W-0005). The counts GET drives
	// Settings → Forwarding (clearable vs in-flight per forwarder); the clear POST
	// drops a named forwarder's pending+failed backlog, leaving the in-flight batch
	// and upload history. See handler_forwarder_queue.go.
	apiMux.HandleFunc("GET /v1/forwarder-queues", s.handleForwarderQueues)
	apiMux.HandleFunc("POST /v1/forwarder/{name}/queue/clear", s.handleClearForwarderQueue)
	apiMux.HandleFunc("POST /v1/forwarder/{name}/queue/retry", s.handleRetryForwarderQueue)

	// SM Cloud on-demand reconcile (ADR 0040 S4) — one detect+heal pass now.
	// 503 until cmd/smd wires an enabled smcloud forwarder's reconciler.
	apiMux.HandleFunc("POST /v1/smcloud/reconcile", s.handleSmcloudReconcile)
	apiMux.HandleFunc("POST /v1/restart", s.handleRestart)
	// QSO archives (ADR 0071): catalogue, provisioning, activation over the attended restart.
	apiMux.HandleFunc("GET /v1/qso-archives", s.handleListQsoArchives)
	apiMux.HandleFunc("POST /v1/qso-archives", s.handleCreateQsoArchive)
	apiMux.HandleFunc("POST /v1/qso-archives/{uuid}/activate", s.handleActivateQsoArchive)
	s.registerDefaultChangeRoutes(apiMux)
	// Destination bindings of the ACTIVE archive (ADR 0082, W-0021 5D).
	apiMux.HandleFunc("GET /v1/qso-archives/{uuid}/bindings", s.handleGetArchiveBindings)
	apiMux.HandleFunc("PUT /v1/qso-archives/{uuid}/bindings", s.handlePutArchiveBindings)

	// Logbook CRUD
	apiMux.HandleFunc("GET /v1/logbook", s.handleListLogbooks)
	apiMux.HandleFunc("GET /v1/logbook/{id}", s.handleGetLogbook)
	apiMux.HandleFunc("POST /v1/logbook", s.handleCreateLogbook)
	apiMux.HandleFunc("PATCH /v1/logbook/{id}", s.handleUpdateLogbook)
	apiMux.HandleFunc("DELETE /v1/logbook/{id}", s.handleDeleteLogbook)
	apiMux.HandleFunc("GET /v1/logbook/{id}/qso", s.handleListQsoByLogbook)
	apiMux.HandleFunc("GET /v1/logbook/{id}/count", s.handleLogbookCount)
	// The logbook's destination bindings (ADR 0082): what its backfill picker offers.
	apiMux.HandleFunc("GET /v1/logbook/{id}/destinations", s.handleLogbookDestinations)

	// Contest
	apiMux.HandleFunc("GET /v1/contest-dupe", s.handleContestDupe)
	// The durable sent-serial counter (W-0023 weekend slice): a write to the
	// active archive, so it carries the archive guard like a QSO write.
	apiMux.Handle("POST /v1/contest-serial", s.requireArchive(http.HandlerFunc(s.handleContestSerial)))

	// QSO draft support
	apiMux.HandleFunc("GET /v1/contact-history", s.handleContactHistory)

	// Enrichment pipeline (ADR 0017). Always-200; SPA fires this on
	// Tab-out from the Callsign field.
	apiMux.HandleFunc("GET /v1/enrich/callsign", s.handleEnrichCallsign)

	// The Logbook's email of selected contacts. Daemon owns SMTP creds. Body
	// shape and contract in handler_session_email.go. The Session's own email
	// and export are POST /v1/operating-session/email and /export
	// (operating_session_delivery.go); POST /v1/session/export is retired.
	apiMux.Handle("POST /v1/session/email", s.requireArchive(http.HandlerFunc(s.handleSessionEmail)))

	// Durable operator events (W-0001 / ADR 0076; W-0020). The browser records
	// an allowlisted, typed failure event that must survive toast expiry (the
	// POST is same-origin/CSRF protected by the mux-wide gate); the Station
	// Events page reads every category through one surface. GET
	// /v1/notifications was retired with it (W-0020 ruling 4).
	apiMux.HandleFunc("POST /v1/notifications", s.handleRecordNotification)
	apiMux.HandleFunc("GET /v1/station-events", s.handleListStationEvents)

	// Event stream (SSE firehose — see docs/v2-design/api.md §4.5).
	// Wrapped with its own subscriber cap (NOT counted against the
	// general concurrent-request limit since SSE connections are
	// long-lived by design).
	apiMux.Handle("GET /v1/events", s.limitEventSubscribers(http.HandlerFunc(s.handleEvents)))
	// Its WebSocket twin (ADR 0099 W1); origin is checked before the cap.
	apiMux.Handle("GET "+wsEventsRoute, s.requireStreamOrigin(s.limitEventSubscribers(http.HandlerFunc(s.handleEventsWS))))

	// Config — operator's writable subset (logging_station,
	// default_*_id) plus joined display details for the default
	// logbook/rig. See docs/v2-design/api.md.
	apiMux.HandleFunc("GET /v1/config", s.handleGetConfig)
	apiMux.HandleFunc("PUT /v1/config", s.handlePutConfig)

	// Hardware enumeration — serial ports + audio devices for the config
	// SPA's rig-profile pickers (friendly labels, no hand-typed ids).
	apiMux.HandleFunc("GET /v1/hardware", s.handleHardware)

	// Rig-profiles editor surface — configured rigs (overrides) + the rigdef
	// catalogue (defaults) for the config SPA's default-vs-override editing.
	apiMux.HandleFunc("GET /v1/rigs", s.handleRigs)

	// Data-driven forwarder-type descriptors for the config SPA's Forwarding tab
	// (display name, supported actions, credential field shapes).
	apiMux.HandleFunc("GET /v1/forwarder-types", s.handleForwarderTypes)
	apiMux.HandleFunc("GET /v1/lookup-types", s.handleLookupTypes)

	// Operational
	apiMux.HandleFunc("GET /v1/healthz", s.handleHealthz)
	apiMux.HandleFunc("GET /v1/version", s.handleVersion)

	// Rig SSE — opt-in via cfg.Bridge.Enabled (ADR 0013 + ADR 0019).
	// When the bridge subsystem is disabled (master smd / headless
	// deployments without a rig) the route is not registered, so
	// clients see 404 → SPA fallthrough rather than a stalled
	// EventSource. The bridge.Service.HTTPHandler closure subscribes
	// to the bridge's internal hub for each new SSE connection;
	// disconnect-safety + multi-subscriber fan-out are handled there.
	//
	// Wrapped with limitEventSubscribers — same cap (MaxEventSubscribers,
	// default 16) as /v1/events. Without this, a misbehaving client
	// could open unlimited rig SSE connections; limitConcurrent doesn't
	// apply to SSE by design (long-lived). The two SSE endpoints share
	// the cap because both consume the same "long-lived subscriber
	// slot" resource.
	if br != nil && br.Enabled() {
		apiMux.Handle("GET /v1/rig/events", s.limitEventSubscribers(br.HTTPHandler(s.shutdownCh)))
		apiMux.Handle("GET "+wsRigEventsRoute, s.requireStreamOrigin(s.limitEventSubscribers(s.rigEventsWSHandler(br))))
		// Inbound command path (ADR 0026) — same enablement gate as the
		// SSE route. A normal request (not long-lived), so the global
		// limitConcurrent middleware covers it; no per-route SSE cap.
		apiMux.HandleFunc("POST /v1/rig/command", s.handleRigCommand)
		// Tune-carrier control (ADR 0027) — the first TX endpoint. Same
		// enablement gate; a normal (not long-lived) request, so the global
		// limitConcurrent middleware covers it. The daemon owns the
		// guaranteed stop, so this can't strand a carrier.
		apiMux.HandleFunc("POST /v1/rig/tune", s.handleRigTune)
		// TX-alarm re-check (2026-07-21 stuck-TX incident). Obtains fresh
		// protocol evidence: a status query where supported, otherwise an
		// ACK-awaited safe CI-V tx_off.
		apiMux.HandleFunc("POST /v1/rig/tx/recheck", s.handleRigTxRecheck)
	}

	// Evidence capture status (spot-network design §4.1's local honesty
	// surface) — registered unconditionally: "disabled" is itself the answer
	// when no writer exists, and gating the route would make "capture off"
	// indistinguishable from "endpoint missing".
	apiMux.HandleFunc("GET /v1/evidence/status", s.handleEvidenceStatus)

	s.registerFt8Routes(apiMux, ft8Svc)

	// pprof — opt-in via cfg.Server.EnableProfiling. Off by default
	// because pprof exposes goroutine state, heap dumps, allocation
	// profiles, and a CPU-profile endpoint that can be used as a DoS
	// vector (`/debug/pprof/profile?seconds=N` blocks for the full
	// duration). Operators flip it on for stress / soak tests then
	// flip it back off. Lives outside /v1/* — it's a development
	// affordance, not a stable API contract, and isn't documented in
	// api.md. The handler registrations mirror what
	// `net/http/pprof.init()` does on http.DefaultServeMux, but
	// targeted at our mux so DefaultServeMux stays untouched.
	//
	// Method-specificity (GET on every entry, POST extra on symbol)
	// is load-bearing under Go 1.22 ServeMux conflict detection: the
	// SPA registers as `GET /`, which would clash with method-less
	// `/debug/pprof/` (the latter matches every method, neither is a
	// strict subset of the other → panic at register time). Making
	// pprof routes GET-only puts them inside `GET /`'s method-set,
	// resolving the conflict. POST /debug/pprof/symbol is registered
	// alongside GET because `go tool pprof`'s batched-address-
	// resolution flow uses POST.
	if cfg.Server.EnableProfiling {
		mux.HandleFunc("GET /debug/pprof/", pprof.Index)
		mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("POST /debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
		logger.WarnWith().Msg("server: pprof endpoints mounted at /debug/pprof/* — disable in production")
	}

	// SPA — served at the root. Anything not matched by /v1/* falls
	// through to the SPA's index.html so client-side routing handles
	// /log, /logbook, /config, etc. Conditional on TCP + opt-in so a
	// Unix-socket headless deployment stays a supported shape (browsers
	// can only reach TCP listeners). See docs/v2-design/frontend-spa.md
	// and docs/v2-design/topology.md.
	if cfg.Server.Protocol == "tcp" && cfg.Server.ServeSPA != nil && *cfg.Server.ServeSPA {
		// The app moved to the canonical root (W-0003), so the retired /app/
		// mount's URLs 301-redirect (PERMANENT — saved bookmarks survive) to their
		// root equivalents: /app and /app/ → /, and any /app/{path} → /{path},
		// preserving the query string (see redirectAppToRoot). The former /config
		// and /logbook 307-compat redirects are gone: those are now real shell
		// routes, served by index.html via the root mount below. Registered only
		// inside this SPA-serving block, so a headless daemon 404s them.
		mux.HandleFunc("GET /app", redirectAppToRoot)
		mux.HandleFunc("GET /app/", redirectAppToRoot)
		// Operator manual at /manual/ — a static, zero-JS Hugo page (ADR 0036), NOT
		// an SPA, so it uses manualHandler (plain file server, real 404s). Declared
		// before the root mount for readability; ServeMux precedence — not order —
		// is what routes /manual/* here rather than to the catch-all.
		mux.Handle("GET /manual/", http.StripPrefix("/manual", manualHandler(manual.FS())))
		// Consolidated app SPA (ADR 0044) at the CANONICAL ROOT — the sole embedded
		// operator client. Any GET not matched by a more-specific pattern
		// (/debug/pprof/*, /manual/*, /app, /app/) falls through to index.html so
		// client-side routing owns /operate, /logbook, /config, and deep-link reloads.
		// The /v1/* namespace never reaches this mux — apiRouter dispatches it to apiMux
		// upstream (see New) — so spaHandler now keeps only /debug/pprof* honest 404s
		// rather than SPA HTML (LOAD-BEARING: there is no /app prefix quarantining this
		// catch-all, so profiling-off pprof paths would otherwise become SPA HTML).
		mux.Handle("GET /", spaHandler(frontend.AppFS()))
	}

	return apiMux
}

// registerFt8Routes wires the FT8 routes, served only when ft8RoutesServed. Split out
// of registerRoutes as that was split out of New: adding the Ignore route (W-0029 part
// 9) took registerRoutes below the maintidx floor.
//
// FT8 occupancy SSE — opt-in via ft8.enabled (ADR 0029 step a). When the
// FT8 subsystem is disabled the route is not registered (404 → SPA
// fallthrough), same shape as the rig SSE. The ft8.Service.HTTPHandler
// closure subscribes to the subsystem's occupancy hub per connection, with
// a one-slot replay cache for late subscribers; disconnect-safety +
// multi-subscriber fan-out are handled there. Shares the SSE subscriber cap
// (limitEventSubscribers) with the other two long-lived streams. Live
// occupancy needs a CGO capture build; on the static build the subsystem is
// idle and the stream simply carries keepalives until a slot is processed.
func (s *Server) registerFt8Routes(apiMux *routeMux, ft8Svc *ft8.Service) {
	if !ft8RoutesServed(ft8Svc) {
		return
	}
	apiMux.Handle("GET /v1/ft8/events", s.limitEventSubscribers(ft8Svc.HTTPHandler(s.shutdownCh)))
	// FT8 transmit (ADR 0030 step e1) — arm/disarm the TX path and queue a
	// message on the next slot. Same enablement gate as the SSE route;
	// normal (not long-lived) requests, so the global limitConcurrent
	// middleware covers them. The daemon owns the guaranteed stop, and
	// arming is refused unless a rig is connected — neither can strand RF.
	// Profile claim (ADR 0080): the FT view names FT8 or FT4 before it
	// subscribes; refused with a distinct code while the other profile has
	// anything live. Same enablement gate.
	apiMux.HandleFunc("POST /v1/ft8/claim", s.handleFt8Claim)
	apiMux.HandleFunc("POST /v1/ft8/tx/arm", s.handleFt8TxArm)
	apiMux.Handle("POST /v1/ft8/tx/send", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8TxSend))))
	// Manual sequencer (ADR 0031 step e3) — start/abandon an answer-a-CQ
	// exchange the daemon then auto-advances. Same enablement gate.
	apiMux.Handle("POST /v1/ft8/qso/start", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8QsoStart))))
	// Work a station calling US, picked from the pile-up (ADR 0033 "work a
	// caller") — a caller-style exchange against the chosen station; idle on
	// completion. Abandon uses the shared qso/abandon route.
	apiMux.Handle("POST /v1/ft8/qso/work", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8QsoWork))))
	apiMux.Handle("POST /v1/ft8/qso/path", s.requireArchive(http.HandlerFunc(s.handleFt8QsoPath)))
	apiMux.HandleFunc("POST /v1/ft8/qso/abandon", s.handleFt8QsoAbandon)
	// Stop and reduce controls (disarm, abandon, autowork/stop, unbag, skip-on)
	// and claim are exempt from the archive guard, so a stale tab can always
	// stop; tx/arm and qso/skip guard only their TX-permitting value in-handler.
	// Stop the auto-work run only (ADR 0065) — abandon stops run AND contact.
	apiMux.HandleFunc("POST /v1/ft8/autowork/stop", s.handleFt8AutoWorkStop)
	apiMux.HandleFunc("POST /v1/ft8/qso/skip", s.handleFt8QsoSkip)
	apiMux.Handle("POST /v1/ft8/qso/next", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8QsoNext))))
	// Caller-side sequencer (ADR 0033) — start a Call-CQ session that works the
	// stations that answer (auto_first / operator_pick per ft8.tx.caller_answer_mode);
	// abandon uses the shared qso/abandon route. Same enablement gate.
	apiMux.Handle("POST /v1/ft8/cq/start", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8CqStart))))
	// Commit a listed operator_pick answerer into the run (ADR 0065) — the
	// candidate list rides the ft8-qso SSE (answerers).
	apiMux.Handle("POST /v1/ft8/cq/pick", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8CqPick))))
	apiMux.Handle("POST /v1/ft8/cq/bag", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8CqBag))))
	apiMux.HandleFunc("POST /v1/ft8/cq/unbag", s.handleFt8CqUnbag)
	apiMux.Handle("POST /v1/ft8/cq/resume", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8CqResume))))
	// Ignore a repeat hold (W-0029 part 9): names the run and the hold; the
	// daemon decides from the open session. /qso/next no longer touches a hold.
	apiMux.Handle("POST /v1/ft8/cq/hold/ignore", s.requireArchive(s.requireDefault(http.HandlerFunc(s.handleFt8CqHoldIgnore))))
}

// tuneStopper and ft8Stopper adapt each SM-owned transmitter to the retune
// stop-hook. Typed nil is checked explicitly: a nil *Service assigned straight into
// a func value would still produce a NON-nil closure, which would then panic on
// call rather than being skipped.
func tuneStopper(br *bridge.Service) func() error {
	if br == nil {
		return nil
	}
	// StopTune is idempotent and a no-op when no carrier is up, so a band change
	// with nothing tuning costs exactly nothing.
	return func() error { return br.StopTune(context.Background()) }
}

func ft8Stopper(ft8Svc *ft8.Service) func() error {
	if ft8Svc == nil {
		return nil
	}
	return ft8Svc.StopForRetune
}

// retuneStopper composes the stop-hook from every SM-owned transmitter. A tune
// carrier and an FT8 transmission are owned by DIFFERENT subsystems and either one
// keys the rig, so stopping just the one you thought of still leaves relays
// switching under RF — the first cut covered only FT8, while the very error it
// replaced said "tune or FT8" (codex P1 on 4773f506).
//
// Every stop is attempted even after one fails: getting the rig unkeyed matters
// more than an early return, and any failure still cancels the retune (rule 20).
// Nil when there is nothing to stop — a hook with no transmitter behind it could
// only fail confusingly.
func retuneStopper(stops ...func() error) func() error {
	live := make([]func() error, 0, len(stops))
	for _, fn := range stops {
		if fn != nil {
			live = append(live, fn)
		}
	}
	if len(live) == 0 {
		return nil
	}
	return func() error {
		var firstErr error
		for _, fn := range live {
			if err := fn(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
}

// Enrichment returns the lookup runtime this server composes. Test-support for the ADR 0070
// phase-3 characterization that ft8 and http share ONE enrichment instance (not two constructions).
func (s *Server) Enrichment() *lookup.Orchestrator { return s.enrich }

// ListenAndServe binds the listener and starts serving.
func (s *Server) ListenAndServe(socketPath string) error {
	const op errors.Op = "api.ListenAndServe"

	ln, err := s.bindListener(socketPath)
	if err != nil {
		s.markBindAttempted()
		return err
	}
	// One close, whoever asks first: StopAccepting closes the listener directly,
	// and Shutdown closes it again through http.Server's own wrapper while Serve
	// still tracks it. A second real close fails ("use of closed network
	// connection") and would fail the drain (W-0022).
	if s.innerListenerHook != nil {
		ln = s.innerListenerHook(ln)
	}
	owner := &closeOnceListener{Listener: ln}
	ln = owner
	if s.listenerHook != nil {
		ln = s.listenerHook(ln)
	}
	s.listenerMu.Lock()
	s.boundListener = owner
	s.listener = ln
	s.listenerMu.Unlock()
	s.markBindAttempted()

	s.logger.InfoWith().Str("protocol", s.protocol).Str("address", socketPath).Msg("HTTP server listening")

	// http.ErrServerClosed is the clean-stop signal from Shutdown; net.ErrClosed
	// is the clean-stop signal from StopAccepting closing the listener directly.
	if err = s.httpServer.Serve(ln); err != nil &&
		!stderr.Is(err, http.ErrServerClosed) && !stderr.Is(err, net.ErrClosed) {
		return errors.New(op).WithErr(err)
	}

	return nil
}

// BindAttempted is closed once ListenAndServe's bind has finished, whether it bound or not;
// Listening then says which. The desktop app's listener binds only after the browser's, so it can
// never take the browser listener's port (codex-058).
func (s *Server) BindAttempted() <-chan struct{} {
	s.bindDoneOnce.Do(func() { s.bindDone = make(chan struct{}) })
	return s.bindDone
}

func (s *Server) markBindAttempted() {
	_ = s.BindAttempted() // makes bindDone
	s.bindDoneClose.Do(func() { close(s.bindDone) })
}

// Listening reports whether ListenAndServe's bind succeeded.
func (s *Server) Listening() bool {
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()
	return s.boundListener != nil
}

// appConnKey marks a request that arrived on the desktop app's listener.
type appConnKey struct{}

// BindApp binds the desktop app's listener: TLS 1.3 or later on 127.0.0.1:port with smd's
// desktop identity (ADR 0103 point 2). Port 0 binds an ephemeral port (tests). A bind failure
// is returned for the caller to report; it is never fatal to the station before C2 (operator
// ruling 2026-11-10). Serve it with ServeApp.
func (s *Server) BindApp(port int, cert tls.Certificate) error {
	const op errors.Op = "api.BindApp"
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return errors.New(op).WithErr(err)
	}
	owner := &closeOnceListener{Listener: ln}
	main := s.httpServer
	srv := &http.Server{
		Handler:           main.Handler, // the same station: services, admission, drain gate, streams
		ErrorLog:          main.ErrorLog,
		ReadHeaderTimeout: main.ReadHeaderTimeout,
		ReadTimeout:       main.ReadTimeout,
		WriteTimeout:      main.WriteTimeout,
		IdleTimeout:       main.IdleTimeout,
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			return context.WithValue(ctx, appConnKey{}, true)
		},
	}
	tlsLn := tls.NewListener(owner, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	})
	bound := ln.Addr().(*net.TCPAddr).Port
	s.appMu.Lock()
	if s.appClosed {
		s.appMu.Unlock()
		_ = owner.Close()
		return errors.New(op).WithMsg("the server is stopping; the desktop app listener is not started")
	}
	s.appServer, s.appListener, s.appOwner = srv, tlsLn, owner
	s.appPort = bound
	s.appMu.Unlock()
	s.logger.InfoWith().Int("port", bound).Msg("desktop app listener listening (TLS, loopback)")
	return nil
}

// ServeApp serves the listener BindApp bound, returning when it is stopped. A clean stop
// (StopAccepting or Shutdown) returns nil.
func (s *Server) ServeApp() error {
	const op errors.Op = "api.ServeApp"
	s.appMu.Lock()
	srv, ln := s.appServer, s.appListener
	s.appMu.Unlock()
	if srv == nil {
		return errors.New(op).WithMsg("no desktop app listener is bound")
	}
	if err := srv.Serve(ln); err != nil &&
		!stderr.Is(err, http.ErrServerClosed) && !stderr.Is(err, net.ErrClosed) {
		return errors.New(op).WithErr(err)
	}
	return nil
}

// AppPort is the desktop app listener's bound port, or 0 when there is none.
func (s *Server) AppPort() int {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	return s.appPort
}

func isAppRequest(r *http.Request) bool {
	v, _ := r.Context().Value(appConnKey{}).(bool)
	return v
}

// closeOnceListener closes its listener on the first Close only and keeps
// that close's result. A later Close returns nil — a repeated close is benign,
// not a failure — and result reports the one real close to Shutdown (W-0022).
type closeOnceListener struct {
	net.Listener
	once sync.Once
	mu   sync.Mutex
	err  error
}

func (l *closeOnceListener) Close() error {
	first := false
	l.once.Do(func() {
		first = true
		err := l.Listener.Close()
		l.mu.Lock()
		l.err = err
		l.mu.Unlock()
	})
	if !first {
		return nil
	}
	return l.result()
}

// result is the first close's error; nil before any close.
func (l *closeOnceListener) result() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// bindListener binds the network listener for s.protocol, hardening a Unix socket so
// filesystem permissions are a real authorization boundary (ST-5). It is separated from
// ListenAndServe (which then Serves) so the bind + permission guarantees are testable
// without a live server. For unix it validates/creates an owner-private parent BEFORE
// binding, removes a stale socket, binds, then chmods the socket 0600 and verifies —
// unlinking and refusing to serve if the guarantee cannot be established.
func (s *Server) bindListener(socketPath string) (net.Listener, error) {
	const op errors.Op = "api.bindListener"

	if s.protocol == "unix" {
		if err := prepareUnixSocketParent(socketPath); err != nil {
			// Sanitized: name the policy, never the (possibly attacker-influenced) path.
			// Each directory from the socket up to "/" must be a non-symlink directory
			// owned by root or this user, with no group/other write unless sticky; the
			// immediate parent must be 0700.
			return nil, errors.New(op).WithErr(err).WithMsg(
				"unix socket path is not owner-private (see the socket-parent policy)")
		}
		if err := s.removeStaleSocket(socketPath, op); err != nil {
			return nil, err
		}
	}

	ln, err := net.Listen(s.protocol, socketPath)
	if err != nil {
		return nil, errors.New(op).WithErr(err).WithMsgf("binding %s listener on %s", s.protocol, socketPath)
	}

	if s.protocol == "unix" {
		if err := secureUnixSocket(socketPath); err != nil {
			_ = ln.Close()
			_ = os.Remove(socketPath)
			return nil, errors.New(op).WithErr(err).WithMsgf("securing socket %s", socketPath)
		}
	}
	return ln, nil
}

// removeStaleSocket clears a leftover socket at socketPath before binding — but only
// if the existing path is actually a socket. A typo'd socket_path aimed at a regular
// file the daemon can delete (config.json, an ADIF export, another user file) would
// otherwise be unlinked on startup, which is destructive since the same config can
// hold secrets. lstat first; refuse to start if the path exists as anything other than
// a socket (review 2026-06-19 H1).
func (s *Server) removeStaleSocket(socketPath string, op errors.Op) error {
	fi, statErr := os.Lstat(socketPath)
	switch {
	case statErr != nil && !os.IsNotExist(statErr):
		return errors.New(op).WithErr(statErr).WithMsgf("inspecting socket path %s", socketPath)
	case statErr == nil && fi.Mode()&os.ModeSocket == 0:
		return errors.New(op).WithMsgf(
			"socket_path %s exists and is not a socket (refusing to remove it); "+
				"point socket_path at a free path or remove the file by hand", socketPath)
	case statErr == nil:
		if err := os.Remove(socketPath); err != nil {
			return errors.New(op).WithErr(err).WithMsg("removing stale socket")
		}
	}
	return nil
}

// StopAccepting closes the network listener, releasing the bound address
// IMMEDIATELY without draining in-flight connections. Call it at the very start
// of shutdown so the port frees before the (possibly multi-second) subsystem
// teardown — otherwise the listener stays bound until Shutdown runs last, and a
// replacement process racing the old one's teardown fails to bind ("address
// already in use"). Active connections are drained later by Shutdown; the Serve
// loop's resulting net.ErrClosed is treated as a clean stop. Safe if never bound,
// and idempotent (a second close is a harmless error we ignore).
func (s *Server) StopAccepting() {
	// Raise the drain gate FIRST so rejectWhenDraining turns away any request
	// arriving over an already-established keep-alive connection while the
	// listener closes and subsystems tear down (review 2026-07-22 #3).
	// Swap rather than Store so the lifecycle marker below is emitted EXACTLY
	// once. This method is idempotent and is called on paths that may repeat, so
	// logging on entry would produce duplicate opening markers — and a duplicate
	// opening destroys the only signal that distinguishes "drain began and did
	// not complete" from "drain completed", which is what the marker exists for.
	// Everything after this point stays unconditional: the operations are
	// themselves idempotent and the log must not change teardown behaviour.
	alreadyDraining := s.draining.Swap(true)
	if !alreadyDraining {
		// The TRIGGER (signal / restart request / serve error) is deliberately not
		// carried here — cmd/smd already logs it immediately before calling this,
		// so recording it again would widen this package's interface for a fact
		// that is already in the log (operator, 2026-08-01).
		s.logger.InfoWith().Msg("HTTP server draining")
	}
	// Stop honouring keep-alive too: in-flight responses get Connection: close so
	// a client can't reuse a connection into the dying daemon after this returns.
	if s.httpServer != nil {
		s.httpServer.SetKeepAlivesEnabled(false)
	}
	s.listenerMu.Lock()
	ln := s.listener
	s.listenerMu.Unlock()
	if ln != nil {
		_ = ln.Close() // the close-once owner keeps the result for Shutdown
	}
	s.appMu.Lock()
	s.appClosed = true
	app, appLn := s.appServer, s.appListener
	s.appMu.Unlock()
	if app != nil {
		app.SetKeepAlivesEnabled(false)
		_ = appLn.Close() // its close-once owner keeps the result for Shutdown
	}
}

// Shutdown gracefully shuts down the HTTP server.
//
// shutdownCh is closed first so long-lived handlers (the SSE event
// stream) can observe the shutdown signal and return promptly;
// without this, http.Server.Shutdown would block on idle SSE
// connections until ctx expired and the listener force-closed them,
// turning every shutdown into a full graceful-timeout wait. Closing
// shutdownCh is a no-op for short-lived request handlers — they
// don't watch it.
//
// On Unix-socket deployments the socket file needs NO removal here:
// Go unlinks a net-created Unix socket when the listener closes
// (net.UnixListener.SetUnlinkOnClose — "The default behavior is to
// unlink the socket file only when package net created it"), and
// http.Server.Shutdown closes listeners before draining, so the path
// is free by the time Shutdown returns. An explicit os.Remove here
// raced a REPLACEMENT daemon binding the same path in that window and
// deleted the successor's live socket (codex 2026-08-08 P1); a crash
// leftover — the one case unlink-on-close misses — is the pre-bind
// cleanup's job in ListenAndServe.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shutdownOnce.Do(func() {
		// Stream registration closes BEFORE the shutdown signal, so no WebSocket
		// handler can upgrade untracked after this point (ADR 0099 W1).
		deadline, _ := ctx.Deadline()
		s.streams.beginShutdown(deadline)
		close(s.shutdownCh)
	})
	// The desktop app's listener drains concurrently, so a stalled drain on either server
	// never holds the other's shutdown (codex-056).
	appDone := make(chan error, 1)
	s.appMu.Lock()
	s.appClosed = true
	app, appOwner := s.appServer, s.appOwner
	s.appMu.Unlock()
	if app != nil {
		go func() { appDone <- shutdownApp(ctx, app, appOwner) }()
	} else {
		appDone <- nil
	}
	// The drain's result and the listener's one close result are both reported,
	// whichever caller closed first: after a drain timeout, net/http returns
	// only the deadline, and once Serve has returned it no longer tracks the
	// listener at all.
	err := s.httpServer.Shutdown(ctx)
	s.listenerMu.Lock()
	owner := s.boundListener
	s.listenerMu.Unlock()
	if owner != nil {
		if closeErr := owner.result(); closeErr != nil && !stderr.Is(err, closeErr) {
			err = stderr.Join(err, closeErr)
		}
	}
	if appErr := <-appDone; appErr != nil {
		err = stderr.Join(err, appErr)
	}
	// Hijacked stream handlers are invisible to httpServer.Shutdown: wait for
	// them here. Success means every tracked handler has ended; an expired
	// context reports the deadline and promises nothing.
	if werr := s.streams.wait(ctx); werr != nil && err == nil {
		err = werr
	}
	// Completion is logged only on SUCCESS, and only once. A failed Shutdown
	// (deadline exceeded with connections still open) has NOT completed the
	// transition, so recording it would assert something untrue; leaving the
	// opening marker unmatched is the accurate report. shutdownOnce cannot serve
	// here — it is consumed by the channel close on the first call, which may be
	// the call that failed.
	if err == nil && !s.shutdownLogged.Swap(true) {
		s.logger.InfoWith().Msg("HTTP server shutdown complete")
	}
	return err
}

// shutdownApp drains the desktop app's server and reports its listener's one close result
// with the drain's, as Shutdown does for the main listener. A server that was bound but never
// served still has its listener closed here.
func shutdownApp(ctx context.Context, app *http.Server, owner *closeOnceListener) error {
	err := app.Shutdown(ctx)
	if owner != nil {
		_ = owner.Close()
		if closeErr := owner.result(); closeErr != nil && !stderr.Is(err, closeErr) {
			err = stderr.Join(err, closeErr)
		}
	}
	return err
}

// SetRunningForwarders replaces the running-worker set with the names of the
// active archive's enabled bindings (ADR 0082), less any SM Cloud binding held
// at start (ADR 0091): only those get a worker, so a retry is admitted only for one of
// these names. Called by cmd/smd after the workers node has its snapshot.
func (s *Server) SetRunningForwarders(names []string) {
	set := make(map[string]struct{}, len(names))
	for _, n := range names {
		set[n] = struct{}{}
	}
	s.startupForwarders = set
}

// SetForwarderQueueNames replaces the names the queue endpoints know with the
// active archive's binding names in listing order (ADR 0082): every binding,
// enabled or not, resolved or not — a binding that could not be resolved still
// has rows to show and to clear. Called by cmd/smd after the seed.
func (s *Server) SetForwarderQueueNames(names []string) {
	s.queueNames = append([]string(nil), names...)
}
