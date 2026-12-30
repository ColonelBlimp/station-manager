package main

// ADR 0070 phase 3 — the daemon lifecycle adapters.
//
// daemon holds the constructed services + shared holders; registerLifecycle binds each graph node
// (lifecycle.go) to one orchestrator.Adapter whose Initialize/Start/Stop hooks call the same service
// transitions run() drove by hand. The orchestrator owns the ordering; these hooks own the work.
//
// Per-service fatal-vs-fail-soft is PRESERVED exactly as run() had it: bridge/ft8/enrichment, the DB
// open/migrate glue, and worker spawn return their error (→ Failed → rollback → the daemon exits);
// evidence and psk swallow-and-log a start failure (capture/upload stays idle, the daemon runs on).
//
// Construction placement: bridge and ft8 are constructed BEFORE orchestrator.Start (run()), because
// http composes their handles even when those nodes are config-disabled (pruned). enrichment and
// mailer — always active — are constructed ONCE in their own node's Initialize (the operator ruling
// that promoted them to nodes); evidence and psk (also always active) construct in their Initialize
// too, so http's evidence handle is always present.

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/adif"
	"github.com/ColonelBlimp/station-manager/internal/api"
	"github.com/ColonelBlimp/station-manager/internal/archive"
	"github.com/ColonelBlimp/station-manager/internal/bridge"
	"github.com/ColonelBlimp/station-manager/internal/buildinfo"
	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/desktopid"
	"github.com/ColonelBlimp/station-manager/internal/email"
	"github.com/ColonelBlimp/station-manager/internal/enums/dxcc"
	"github.com/ColonelBlimp/station-manager/internal/enums/modes"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/evidence"
	"github.com/ColonelBlimp/station-manager/internal/forwarding"
	"github.com/ColonelBlimp/station-manager/internal/forwarding/smcloud"
	"github.com/ColonelBlimp/station-manager/internal/forwarding/smcloud/adoption"
	"github.com/ColonelBlimp/station-manager/internal/ft8"
	"github.com/ColonelBlimp/station-manager/internal/inhibit"
	"github.com/ColonelBlimp/station-manager/internal/iocdi"
	"github.com/ColonelBlimp/station-manager/internal/lifecycle/orchestrator"
	"github.com/ColonelBlimp/station-manager/internal/livestate"
	"github.com/ColonelBlimp/station-manager/internal/logging"
	"github.com/ColonelBlimp/station-manager/internal/lookup"
	"github.com/ColonelBlimp/station-manager/internal/lookup/refresher"
	"github.com/ColonelBlimp/station-manager/internal/pskreporter"
	"github.com/ColonelBlimp/station-manager/internal/qsoservice"
	"github.com/ColonelBlimp/station-manager/internal/safego"
	"github.com/ColonelBlimp/station-manager/internal/stationevents/recorder"
	"github.com/ColonelBlimp/station-manager/internal/types"
)

// daemon carries the daemon's constructed services + shared holders across the lifecycle hooks. Its
// fields are populated by run() (Wire + resolve + construct) and by the node Initialize hooks
// (enrichment/mailer/evidence/psk + the derived DB paths).
type daemon struct {
	// Configuration + the pre-logger startup facts the logging node narrates once it is up.
	cfg            config.Config
	cfgSvc         *config.Service
	cfgPath        string
	firstRunPath   string
	startupChanges []config.FieldChange

	// Beans resolved after Wire().
	logger *logging.Service
	hub    *events.Hub
	live   *livestate.Tracker // the station's live state, one for the process (run)
	db     *sqlite.Service    // log database
	refDB  *sqlite.Service    // enrichment-cache database (reference.db)
	qso    *qsoservice.Service

	// DB paths derived once the log-DB node initialises (its Initialize sets DatabaseConfig.Path).
	paths archive.Paths // resolved from the catalogue before the graph is built (ADR 0071)
	// activationFailure is set on a last-known-good generation: the pending
	// candidate this start was asked to activate did not come up (startGenerations).
	activationFailure *activationFailure
	// archives is the archive manager the HTTP port serves (ADR 0071): built in
	// initHTTP with the daemon's seals and restart trigger.
	archives *archive.Manager
	// creatingArtefacts names the .creating files an interrupted archive creation
	// left in the managed directory, as diagnosed at this start (never archives).
	creatingArtefacts []string
	// activeSummary is what the active archive holds (ADR 0084), built when the
	// archive opens and kept current by its worker (summaryStop / summaryDone),
	// which QSO commits and logbook changes notify.
	activeSummary *archive.ActiveSummary
	summaryStop   context.CancelFunc
	summaryDone   chan struct{}
	refPath       string

	// Fleet. bridge + ft8 are constructed pre-orchestrator; evidence + psk in their node Initialize.
	bridge        *bridge.Service
	ft8           *ft8.Service
	evidence      *evidence.Service
	psk           *pskreporter.Service
	events        *recorder.Recorder // Station Events recorder (W-0020), constructed in-node
	pskRxCall     string
	evidenceInit  bool // evidence.Initialize succeeded
	evidenceReady bool // evidence.Initialize AND Start both succeeded (⇒ capture sink may be wired)

	// Promoted infra, constructed once in-node.
	enrich    *lookup.Orchestrator
	refresher *refresher.Service
	// ft8Lookups is the per-contact enrichment handoff for FT8/FT4: each
	// contact's partner is looked up while its exchange runs, so the
	// completed-QSO sink never waits for a lookup (W-0028). Owned by the
	// enrichment node: built in initEnrichment, stopped with it.
	ft8Lookups *ft8Lookups
	mailer     *email.Service
	server     *api.Server
	// smcloudSet is this generation's reconcile set: one entry per enabled
	// SM Cloud binding of the start snapshot, in listing order.
	smcloudSet []reconcileEntry
	adopter    *adoption.Adopter
	// defaultChange is the default-change state this generation started with
	// and its later confirmations (ADR 0097 §1).
	defaultChange defaultChangeState
	// liveEntry admits live Phone / CW submissions; a default change seals it
	// (ADR 0097 §2 step 4).
	liveEntry *api.LiveEntryGate
	// support is this start's SM Cloud server support check (W-0021 5F.4,
	// ruling J3), run in the adoption node.
	support supportCheck
	// wires is each adopted SM Cloud binding's wire this generation, chosen in
	// startQso from the routing snapshot (identity forwarders, held bindings).
	wires wireSelection
	// routes is the start-time snapshot of the active archive's bindings
	// resolved against their station accounts (ADR 0082): the QSO service's
	// routing set and the workers node's worker set are this one slice.
	routes []forwarding.BoundForwarder
	// bindingNames is every binding name the active archive holds, resolved or
	// not: the set the workers node's unknown-name discard is judged against.
	bindingNames    map[string]struct{}
	queueNames      []string
	disabledNames   []string
	bindingsAtStart []types.LogbookDestination

	// Worker context + drains (owned by run(); the fleet binds long-lived work to workerCtx).
	workerCtx    context.Context
	workerCancel context.CancelFunc
	// forwarderCancel cancels ONLY the forwarder workers + reconciler (a child of workerCtx set in
	// startWorkers), so their Rollback can drain them without cancelling the orchestrator's rollback
	// context. run()'s workerCancel still cascades to it.
	forwarderCancel context.CancelFunc
	workerWG        sync.WaitGroup
	adoptionCancel  context.CancelFunc
	adoptionWG      sync.WaitGroup
	qsoLogWG        sync.WaitGroup

	// HTTP serving + planned self-restart.
	errCh       chan error
	restartCh   chan struct{}
	restartOnce sync.Once

	// cleanShutdown is set by run() immediately before orchestrator.Shutdown, so the logging node's
	// Stop emits "smd stopped" only on a real shutdown — never on a start-failure rollback that also
	// unwinds a Running logging node through the same Stop hook.
	cleanShutdown bool
}

// registerLifecycle registers the plan nodes + one adapter per node and returns the orchestrator.
// Adapters bind by node id; nil hooks take the orchestrator's documented defaults (nil Active ⇒
// always active; nil Start ⇒ auto-promote to Running once Initialized; nil Stop ⇒ trivially Drained).
//
// It first hands the process's one live-state tracker to the config service (W-0033 slice 2, step
// 3, group 2), before this build starts: every build of the process shares it, so a config save
// between two builds, such as a fallback's activation-failure record, counts for the survivor.
// It hands the same tracker to this build's log database (group 3), whose writes to contacts and
// upload rows count from the build's first write.
func (d *daemon) registerLifecycle(c *iocdi.Container) (*orchestrator.Orchestrator, error) {
	d.cfgSvc.SetLiveState(d.live)
	d.db.SetLiveState(d.live)
	if err := registerLifecycleNodes(c); err != nil {
		return nil, err
	}
	o := orchestrator.New(c)

	stopErr := func(f func() error) func(context.Context) error {
		return func(context.Context) error { return f() }
	}
	stopVoid := func(f func()) func(context.Context) error {
		return func(context.Context) error { f(); return nil }
	}
	// rollbackVia adapts a resource closer to the Rollback hook. The orchestrator drives Rollback —
	// NOT Stop — for a node whose OWN Start returned an error (its milestone is still Initialized, not
	// Running). A node that opened a resource in Initialize or partway through Start (the log file,
	// an open DB connection, the refresher) must release it on that path too, or the handle leaks
	// until process exit. The cleanup is the same closer Stop uses (codex 3a850604 P2).
	rollbackVia := func(f func() error) func(orchestrator.Milestone) error {
		return func(orchestrator.Milestone) error { return f() }
	}

	adapters := []orchestrator.Adapter{
		// --- Beans ---
		{NodeID: nodeConfig, Initialize: d.cfgSvc.Initialize},
		{NodeID: nodeHub, Stop: stopVoid(d.hub.Close)},
		{NodeID: nodeLogging, Initialize: d.logger.Initialize, Start: d.startLogging,
			Stop: stopErr(d.stopLogging), Rollback: rollbackVia(d.logger.Close)},
		{NodeID: nodeLogDB, Initialize: d.db.Initialize, Start: d.startLogDB,
			Stop: d.stopLogDB, Rollback: rollbackVia(d.db.Close)},
		{NodeID: nodeRefDB, Initialize: d.refDB.Initialize, Start: d.startRefDB,
			Stop: stopErr(d.refDB.Close), Rollback: rollbackVia(d.refDB.Close)},
		{NodeID: nodeQso, Initialize: d.initQso, Start: d.startQso,
			Stop: stopVoid(d.stopArchiveSummary), Rollback: rollbackVia(func() error { d.stopArchiveSummary(); return nil })},

		// --- Fleet + promoted infra ---
		{NodeID: nodeBridge, Active: d.bridge.Enabled, Initialize: d.bridge.Initialize,
			Start: d.bridge.Start, Stop: stopErr(d.bridge.Stop), Rollback: rollbackVia(d.bridge.Stop)},
		{NodeID: nodeEnrichment, Initialize: d.initEnrichment, Start: d.startEnrichment,
			Stop: d.stopEnrichment, Rollback: rollbackVia(d.closeEnrichment)},
		{NodeID: nodeMailer, Initialize: d.initMailer},
		{NodeID: nodeEvidence, Initialize: d.initEvidence, Start: d.startEvidence, Stop: stopVoid(d.stopEvidenceSvc)},
		{NodeID: nodePsk, Initialize: d.initPsk, Start: d.startPsk, Stop: stopErr(d.stopPskSvc)},
		{NodeID: nodeEvents, Initialize: d.initEvents, Start: d.startEvents, Stop: stopErr(d.stopEvents)},
		{NodeID: nodeFt8, Active: d.ft8.Enabled, Initialize: d.initFt8, Start: d.ft8.Start, Stop: stopErr(d.ft8.Stop)},
		// Stop cancels before it waits (drainWorkers), not only Wait: a start-failure rollback of a
		// RUNNING node calls Stop without PrepareStop, and a wait alone would never return while the
		// workers tick (a pending legacy archive with forwarding admitted whose promotion cannot be
		// written). In a clean shutdown PrepareStop has already cancelled; the second cancel is a no-op.
		{NodeID: nodeWorkers, Start: d.startWorkers, PrepareStop: d.workerPrepareStop,
			Stop: stopErr(d.drainWorkers), Rollback: rollbackVia(d.drainWorkers)},
		{NodeID: nodeQsoLog, Stop: stopVoid(d.qsoLogWG.Wait)},
		{NodeID: nodePromote, Start: d.startArchivePromote},
		{NodeID: nodeSession, Start: d.startOperatingSession},
		{NodeID: nodeHTTP, Initialize: d.initHTTP, Start: d.startHTTP,
			PrepareStop: d.httpStopAccepting, Stop: d.stopHTTP},
		{NodeID: nodeAdoption, Start: d.startAdoption, PrepareStop: d.adoptionPrepareStop,
			Stop: stopErr(d.stopAdoption), Rollback: rollbackVia(d.stopAdoption)},
	}
	for _, a := range adapters {
		if err := o.Register(a); err != nil {
			return nil, err
		}
	}
	return o, nil
}

// ---- logging ----

// startLogging narrates the startup context once the log file is open, then loads the optional
// modes/DXCC overrides (loud-and-fatal, matching run()). These lines used to sit inline in run(),
// but the logger is a bean that only initialises here, so they move with it.
func (d *daemon) startLogging(context.Context) error {
	const op errors.Op = "smd.startLogging"
	if d.firstRunPath != "" {
		d.logger.InfoWith().Str("path", d.firstRunPath).Msg("first run: wrote default config to disk")
	}
	if len(d.startupChanges) > 0 {
		d.logger.InfoWith().Str("source", "startup").Int("change_count", len(d.startupChanges)).
			Interface("changes", d.startupChanges).Msg("config saved")
	}
	d.logger.InfoWith().Msg("smd starting")
	if f := d.activationFailure; f != nil {
		d.logger.ErrorWith().Err(f.Err).Str("archive_id", f.Candidate.ID).Str("label", f.Candidate.Label).
			Msg("archive: candidate activation FAILED; serving the last-known-good active archive (pending cleared, failure recorded on the entry)")
	}
	d.logger.InfoWith().Str("level", d.cfg.Logging.Level).Msg("logging configured")
	for _, w := range config.Warnings(d.cfg) {
		d.logger.WarnWith().Msg(w)
	}
	// Unknown config keys are now REJECTED by config.Load before the daemon starts
	// (ADR 0074 / W-0006), so a startup that reaches here has none to warn about —
	// the old advisory scan was dead the moment the reject gate landed.
	if err := modes.LoadOverride(d.cfg.DataDir); err != nil {
		d.logger.ErrorWith().Err(err).Msg("modes: override load failed")
		return errors.New(op).WithErr(err).WithMsg("load modes override")
	}
	if err := dxcc.LoadOverride(d.cfg.DataDir); err != nil {
		d.logger.ErrorWith().Err(err).Msg("dxcc: override load failed")
		return errors.New(op).WithErr(err).WithMsg("load dxcc override")
	}
	return nil
}

// stopLogging is the logging node's Stop. Because logging DrainAfter every other node, by the time
// this runs a clean shutdown has drained everything else — so it emits the final "smd stopped" line
// immediately before closing the logger. On a start-failure rollback (cleanShutdown==false) it just
// closes, with no misleading "smd stopped". If any node was non-drained, logging is Skipped and this
// never runs (the logger is left open for process reclamation).
func (d *daemon) stopLogging() error {
	if d.cleanShutdown {
		d.logger.InfoWith().Msg("smd stopped")
	}
	return d.logger.Close()
}

// ---- databases ----

// startLogDB opens + migrates the log database. It first derives the log-DB directory and the
// reference.db path (its Initialize populated DatabaseConfig.Path), then runs the one-time reference
// split BEFORE either connection opens (it re-keys both DBs' migration tracking).
func (d *daemon) startLogDB(context.Context) error {
	const op errors.Op = "smd.startLogDB"
	// The QSO file and the global stores come from the catalogue (ADR 0071),
	// resolved once in run() before this graph existed; datastore.path is only
	// the pre-adoption fallback. A daemon assembled without run() (tests) resolves
	// here, through the same rule.
	if d.paths.QSO == "" {
		p, err := archive.Resolve(d.cfg, "")
		if err != nil {
			return errors.New(op).WithErr(err).WithMsg("resolve active archive")
		}
		d.paths = p
	}
	d.refPath = d.paths.Reference
	// The catalogue's path is a claim; the file's identity row is the proof.
	// Checked before the split and the migrations touch the file.
	if err := verifyArchiveIdentity(d.paths); err != nil {
		return errors.New(op).WithErr(err)
	}
	if err := sqlite.BootstrapReferenceSplit(d.paths.QSO, d.refPath, d.paths.Backups, d.logger); err != nil {
		return errors.New(op).WithErr(err).WithMsg("bootstrap reference split")
	}
	d.db.SetMigrationSets(sqlite.MigrationSetLog)
	d.db.SetDatabasePath(d.paths.QSO)
	if err := d.db.Open(); err != nil {
		return errors.New(op).WithErr(err).WithMsg("open database")
	}
	if err := d.db.Migrate(); err != nil {
		return errors.New(op).WithErr(err).WithMsg("run migrations")
	}
	return nil
}

// summarySource is what the active archive's summary RECOUNTS from (the opening
// build reads the database directly), a seam so a test can hold a recount.
var summarySource = func(d *daemon) archive.SummarySource { return d.db }

// startArchiveSummary builds what the active archive holds (ADR 0084) and starts
// the worker that keeps it current: QSO commits and logbook changes notify it,
// directly and without blocking. Keyed by the file's own archive id. Derived
// state: a failed build starts "unknown" and is recounted, never a failed start.
func (d *daemon) startArchiveSummary() {
	ctx := context.Background()
	// Once per start: an unusable sidecar costs only other archives' contents.
	archive.DiagnoseSummaries(archive.SummariesPath(d.cfg), d.logger)
	id := d.cfg.ActiveQsoArchiveID
	if ident, err := d.db.ArchiveIdentityWithContext(ctx); err == nil {
		id = ident.ArchiveUUID
	}
	lbs, err := archive.BuildLogbookSummaries(ctx, d.db)
	if err != nil {
		d.logger.WarnWith().Err(err).Msg("archive: could not summarise the active archive")
	}
	d.activeSummary = archive.NewActiveSummary(id, summarySource(d), lbs, err)
	d.activeSummary.Logger = d.logger
	d.qso.SetCommitNotifier(d.activeSummary.Notify)
	runCtx, stop := context.WithCancel(context.Background())
	d.summaryStop, d.summaryDone = stop, make(chan struct{})
	go func() {
		defer close(d.summaryDone)
		d.activeSummary.Run(runCtx)
	}()
}

// stopArchiveSummary ends the summary worker before the log database closes (this
// node's Stop runs before the log DB's).
func (d *daemon) stopArchiveSummary() {
	if d.summaryStop != nil {
		d.summaryStop()
		<-d.summaryDone
	}
}

// checkpointArchive is the pre-close checkpoint, a seam so a test can make it fail.
var checkpointArchive = func(ctx context.Context, db *sqlite.Service) error {
	return db.CheckpointTruncateWithContext(ctx)
}

// stopLogDB closes the log database. On a CLEAN shutdown — every writer has
// drained by now: this node's dependents stop first — it first records what the
// archive holds (ADR 0084): a final recount and the file's own identity, a
// wal_checkpoint(TRUNCATE), the close, and only then the file's signature and the
// sidecar merge, so the next start reads the summary as current. It works within
// ctx, the orchestrator's shutdown budget. If the checkpoint does not complete,
// WAL frames the main file's signature does not cover survive while the recount
// included them, so nothing is recorded. Every summary step is derived state: a
// failure is logged, never the close's error.
func (d *daemon) stopLogDB(ctx context.Context) error {
	if !d.cleanShutdown {
		return d.db.Close()
	}
	logbooks, err := archive.BuildLogbookSummaries(ctx, d.db)
	var identity sqlite.ArchiveIdentity
	if err == nil {
		identity, err = d.db.ArchiveIdentityWithContext(ctx)
	}
	if err == nil {
		if err = checkpointArchive(ctx, d.db); err != nil {
			err = fmt.Errorf("checkpoint before close did not complete: %w", err)
		}
	}
	if cerr := d.db.Close(); cerr != nil {
		return cerr
	}
	if err != nil {
		d.logger.WarnWith().Err(err).Msg("archive: the archive summary was not recorded at close")
		return nil
	}
	if rerr := archive.RecordClosedArchive(archive.SummariesPath(d.cfgSvc.Snapshot()),
		identity.ArchiveUUID, d.paths.QSO, logbooks, time.Now()); rerr != nil {
		d.logger.WarnWith().Err(rerr).Str("archive_id", identity.ArchiveUUID).
			Msg("archive: could not record the archive summary at close")
	}
	return nil
}

// startRefDB opens + migrates reference.db, then secures both DB files (both connections are open by
// now: this node waits on the log-DB node).
func (d *daemon) startRefDB(context.Context) error {
	const op errors.Op = "smd.startRefDB"
	d.refDB.SetMigrationSets(sqlite.MigrationSetReference)
	d.refDB.SetDatabasePath(d.refPath)
	if err := d.refDB.Open(); err != nil {
		return errors.New(op).WithErr(err).WithMsg("open reference database")
	}
	if err := d.refDB.Migrate(); err != nil {
		return errors.New(op).WithErr(err).WithMsg("run reference migrations")
	}
	if err := sqlite.SecureDataFiles(d.cfgSvc.WorkingDir(), d.paths.Backups,
		d.logger, d.db.DatabaseConfig.Path, d.refPath); err != nil {
		return errors.New(op).WithErr(err).WithMsg("secure database files")
	}
	d.logger.InfoWith().Msg("databases open and migrated")
	return nil
}

// ---- qso service ----

func (d *daemon) initQso() error {
	if err := d.qso.Initialize(); err != nil {
		return err
	}
	// Pin MY_RIG attribution to the startup rig (the one the bridge binds), not the live default.
	d.qso.SetActiveRig(d.cfg.DefaultRigID)
	return nil
}

// startQso self-heals the default logbook row (needs the log DB open), adopts the file as the
// station's archive, and refreshes the snapshot in case a corrected DefaultLogbookID or the
// catalogue was persisted.
func (d *daemon) startQso(context.Context) error {
	const op errors.Op = "smd.startQso"
	// A pending default change, or a removal's tombstone, is reconciled before
	// anything reads the default (ADR 0097 §1).
	report, err := reconcileDefaultChange(context.Background(), newDefaultPointer(d.db), d.cfgSvc, d.logger)
	if err != nil {
		return errors.New(op).WithErr(err).WithMsg("reconcile the default logbook change")
	}
	d.defaultChange.set(d.cfgSvc, report)
	if err := ensureDefaultLogbook(context.Background(), d.db, d.cfgSvc, d.logger); err != nil {
		return errors.New(op).WithErr(err).WithMsg("ensure default logbook")
	}
	// Then the file's identity and the catalogue (ADR 0071): the default logbook
	// row exists by now, so the archive can record it.
	if err := adoptArchive(context.Background(), d.db, d.cfgSvc, d.logger, d.paths); err != nil {
		return errors.New(op).WithErr(err).WithMsg("adopt archive")
	}
	d.cfg = d.cfgSvc.Snapshot()
	// The file's destination bindings are decided once (ADR 0082): the adopted
	// archive seeds from the legacy forwarder entries, any other records none.
	if err := seedDestinationBindings(context.Background(), d.db, d.cfg, d.paths, d.logger); err != nil {
		return errors.New(op).WithErr(err)
	}
	// Once Home's seed has committed, config.json sheds the fields the bindings
	// now own (config v6); never fatal.
	d.stripLegacyForwarderFieldsAfterSeed(context.Background())
	d.cfg = d.cfgSvc.Snapshot()
	// Then the one routing snapshot: every enqueue site routes a QSO by its
	// logbook from it, and the workers node builds the same set.
	snap, err := resolveDestinationRoutes(context.Background(), d.db, d.cfg, d.logger)
	if err != nil {
		return errors.New(op).WithErr(err)
	}
	d.routes = snap.routes
	d.bindingNames = snap.bindingNames
	d.queueNames = snap.orderedNames
	d.disabledNames = snap.disabledNames
	d.bindingsAtStart = snap.bindings
	d.qso.SetDestinationRoutes(snap.routes)
	// Each adopted SM Cloud binding's wire, from this same snapshot (ADR 0090
	// T1, ruling C1); a failed identity construction stops the start here.
	if d.wires, err = selectWires(context.Background(), d.db, d.cfg, snap); err != nil {
		return errors.New(op).WithErr(err)
	}
	// Leftovers of an interrupted archive creation are named at every start;
	// they are never archives and the operator removes them (ADR 0071).
	d.creatingArtefacts = archive.DiagnoseCreatingArtefacts(d.cfg, d.logger)
	d.startArchiveSummary()
	return nil
}

// ---- enrichment (promoted node) ----

// initEnrichment constructs the shared lookup runtime ONCE (the operator ruling: both ft8 and http
// consume this single instance). A construction error is FATAL — it prevents the dependent fleet
// Starts and the orchestrator attributes it to this node.
func (d *daemon) initEnrichment() error {
	const op errors.Op = "smd.initEnrichment"
	orch, ref, err := buildEnrichment(d.workerCtx, d.cfg, d.cfgSvc, d.db, d.refDB, d.logger)
	if err != nil {
		return errors.New(op).WithErr(err).WithMsg("build enrichment pipeline")
	}
	d.enrich, d.refresher = orch, ref
	d.ft8Lookups = newFt8Lookups(d.lookupFt8Partner, func(name string, pv any, stack []byte) {
		d.logger.ErrorWith().Str("goroutine", name).Interface("panic", pv).
			Str("stack", string(stack)).Msg("ft8: partner lookup goroutine panicked")
	})
	return nil
}

// lookupFt8Partner is one FT8/FT4 partner lookup. It reads d.enrich at call
// time; with no lookup provider enabled it finds nothing.
func (d *daemon) lookupFt8Partner(ctx context.Context, call string) lookup.Result {
	if d.enrich == nil {
		return lookup.Result{}
	}
	return d.enrich.Enrich(ctx, call)
}

// startEnrichment starts the refresher (buildEnrichment already Initialized it). With no providers
// enabled the refresher is nil and there is nothing to start.
func (d *daemon) startEnrichment(ctx context.Context) error {
	if d.refresher == nil {
		return nil
	}
	return d.refresher.Start(ctx)
}

func (d *daemon) closeEnrichment() error {
	// The partner lookups write to the enrichment cache: none outlives it.
	d.ft8Lookups.stop()
	if d.refresher == nil {
		return nil
	}
	return d.refresher.Stop()
}

func (d *daemon) stopEnrichment(context.Context) error { return d.closeEnrichment() }

// ---- mailer (promoted node) ----

func (d *daemon) initMailer() error {
	d.mailer = email.New(d.cfg.Smtp, d.logger)
	return nil
}

// ---- evidence (always active, fail-soft) ----

func (d *daemon) initEvidence() error {
	// Station-global: evidence never follows the QSO archive (ADR 0071).
	evidencePath := evidence.RelocateArchive(
		filepath.Join(d.cfgSvc.WorkingDir(), "evidence.db"),
		d.paths.Evidence,
		d.logger,
	)
	evCfg := evidence.Config{
		Capture:  d.cfg.Evidence.Capture,
		CapBytes: d.cfg.Evidence.CapBytes,
		Path:     evidencePath,
		Antennas: d.cfg.Evidence.Antennas,
	}
	if d.cfg.Evidence.Sync {
		if url, token, err := config.EvidenceSyncCredentials(d.cfg); err != nil {
			d.logger.ErrorWith().Err(err).Msg("evidence: sync enabled but credentials unresolved; sync stays off")
		} else {
			evCfg.Sync, evCfg.SyncURL, evCfg.SyncToken = true, url, token
		}
	}
	d.evidence = evidence.New(evCfg, d.logger)
	if err := d.evidence.Initialize(); err != nil {
		d.logger.ErrorWith().Err(err).Msg("evidence: init failed; capture stays idle") // fail-soft
		return nil
	}
	d.evidenceInit = true
	return nil
}

func (d *daemon) startEvidence(context.Context) error {
	if !d.evidenceInit {
		return nil
	}
	if err := d.evidence.Start(); err != nil {
		d.logger.ErrorWith().Err(err).Msg("evidence: start failed; capture stays idle") // fail-soft
		return nil
	}
	d.evidenceReady = true
	return nil
}

func (d *daemon) stopEvidenceSvc() {
	if d.evidence != nil {
		d.evidence.Stop()
	}
}

// ---- psk (always active, fail-soft start) ----

func (d *daemon) initPsk() error {
	d.pskRxCall = strings.TrimSpace(d.cfg.LoggingStation.StationCallsign)
	if d.pskRxCall == "" {
		d.pskRxCall = strings.TrimSpace(d.cfg.LoggingStation.Operator)
	}
	d.psk = pskreporter.New(
		pskreporter.Config{
			Enabled:   d.cfg.PskReporter.Enabled,
			Host:      d.cfg.PskReporter.Host,
			Port:      d.cfg.PskReporter.Port,
			StatePath: filepath.Join(d.cfgSvc.WorkingDir(), "pskreporter.id"),
		},
		pskreporter.Receiver{
			Call:     d.pskRxCall,
			Locator:  strings.TrimSpace(d.cfg.LoggingStation.MyGridsquare),
			Software: "StationManager " + buildinfo.Version,
			Antenna:  strings.TrimSpace(d.cfg.LoggingStation.MyAntenna),
		},
		d.logger,
	)
	return nil
}

func (d *daemon) startPsk(ctx context.Context) error {
	if err := d.psk.Start(ctx); err != nil {
		d.logger.WarnWith().Err(err).Msg("pskreporter: start failed; FT8 spot upload disabled") // fail-soft
	}
	return nil
}

func (d *daemon) stopPskSvc() error {
	if d.psk == nil {
		return nil
	}
	return d.psk.Stop()
}

// ---- station events (W-0020) ----

// initEvents constructs the recorder against the open log DB and wires the two producer seams.
// Both services are constructed pre-orchestrator, and the graph starts this node before either of
// them (lifecycle.go), so no alarm or session end can fire before the recorder is listening.
func (d *daemon) initEvents() error {
	d.events = recorder.New(d.db, d.logger, buildinfo.Version)
	d.bridge.SetAlarmObserver(d.events)
	d.ft8.SetSessionObserver(d.events)
	return nil
}

func (d *daemon) startEvents(ctx context.Context) error {
	if err := d.events.Start(ctx); err != nil {
		return err
	}
	// A last-known-good generation records the candidate's failure here — the
	// first point the recovered archive's events store is up (the failure
	// belongs in the archive the daemon fell back to). Best-effort enqueue;
	// it cannot affect the start.
	if f := d.activationFailure; f != nil {
		d.events.ArchiveActivationFailed(f.Candidate.ID, f.Candidate.Label, archive.FailureCode(f.Err), f.At)
	}
	return nil
}

func (d *daemon) stopEvents() error {
	if d.events == nil {
		return nil
	}
	return d.events.Stop()
}

// ---- ft8 ----

// initFt8 wires the FT8 subsystem's seams (all constructed by now) and runs its Initialize. Pruned
// when FT8 is config-disabled, so this never wires against a rig that is off.
func (d *daemon) initFt8() error {
	const op errors.Op = "smd.initFt8"
	d.ft8.SetTxKeyer(ft8Keyer{d.bridge})
	if types.ResolveFt8InhibitIdle(d.cfg.ActiveFt8().TX) {
		d.ft8.SetIdleInhibitor(inhibit.New(d.logger))
	}
	if d.bridge.Enabled() {
		d.ft8.SetCatGate(d.bridge.RigConnected)
		d.ft8.SetDialSource(d.bridge.CurrentDialMHz)
		d.ft8.SetCaptureListener(d.bridge.SetFt8CaptureLive)
	}
	d.ft8.SetQsoLogger(d.ft8QsoLogger())
	// Each contact reports its identity and partner as soon as they are known,
	// and its lookup starts then, alongside the ladder (W-0028).
	d.ft8.SetPartnerSink(d.ft8Lookups.partner)
	// The runs' view of the logbook for the same-band/profile repeat hold
	// (ft8/repeathold.go): the storage contest-dupe read, one-way import.
	d.ft8.SetWorkedBefore(d.db.IsContestDuplicateByLogbookIDWithContext)
	// The session an Ignore's verdict is read from (W-0029 part 9; ADR 0100 §7):
	// the open session's contacts, as the Session panel shows them.
	d.ft8.SetSessionQso(d.db.OperatingSessionHoldsQsoWithContext)
	if d.evidenceReady && d.cfg.Evidence.Capture {
		d.ft8.SetEvidenceSink(d.evidenceSink())
	}
	d.ft8.SetDecodeSink(d.pskDecodeSink())
	if err := d.ft8.Initialize(); err != nil {
		return errors.New(op).WithErr(err).WithMsg("initialize ft8")
	}
	return nil
}

func (d *daemon) evidenceSink() func(ft8.EvidenceSlot) {
	return func(es ft8.EvidenceSlot) {
		start, err := time.Parse(time.RFC3339, es.Slot.StartUTC)
		if err != nil {
			return // a malformed slot ref cannot be archived honestly
		}
		d.evidence.CaptureSlot(evidence.SlotCapture{
			SlotStart:   start,
			DialMHz:     es.DialMHz,
			DialTracked: es.DialTracked,
			Outcome:     evidence.SlotOutcome(es.Outcome),
			Decodes:     es.Decodes,
		})
	}
}

func (d *daemon) pskDecodeSink() func(ft8.DecodeReport) {
	return func(r ft8.DecodeReport) {
		if !d.cfg.PskReporter.Enabled || d.pskRxCall == "" {
			return
		}
		dialMHz := r.DialMHz
		if dialMHz == 0 {
			return
		}
		t, err := time.Parse(time.RFC3339, r.Slot.StartUTC)
		if err != nil {
			return
		}
		dialHz := uint32(dialMHz * 1e6)
		unix := uint32(t.Unix())
		// The report's own mode (the profile the slot was decoded on, ADR
		// 0080): PSK Reporter's mode names follow WSJT-X's (FT8, FT4), not the
		// ADIF pair a QSO is logged under (MFSK/FT4). FT8 for a daemon
		// predating the field.
		mode := r.Mode
		if mode == "" {
			mode = ft8.ProfileFT8.Name
		}
		for _, dec := range r.Decodes {
			call, grid, ok := ft8.SpotFrom(dec.Text)
			if !ok || call == d.pskRxCall {
				continue
			}
			d.psk.AddSpot(pskreporter.Spot{
				Call:     call,
				Grid:     grid,
				FreqHz:   dialHz + uint32(dec.FreqHz),
				SNR:      int8(dec.SNR),
				Mode:     mode,
				TimeUnix: unix,
			})
		}
	}
}

// ft8QsoLogger builds the completed-FT8-exchange log+enrich sink (run's off-pipeline goroutine).
func (d *daemon) ft8QsoLogger() func(context.Context, ft8.CompletedQso) {
	ft8LogPanic := func(name string, pv any, stack []byte) {
		d.logger.ErrorWith().Str("goroutine", name).Interface("panic", pv).
			Str("stack", string(stack)).Msg("ft8: qso-log goroutine panicked")
	}
	return func(_ context.Context, c ft8.CompletedQso) {
		launchFt8QsoLog(&d.qsoLogWG, ft8LogPanic, func(ctx context.Context) {
			snap := d.cfgSvc.Snapshot()
			c.DialFreqMHz = resolveQsoDialMHz(c.DialFreqMHz, d.bridge.CurrentDialMHz)
			logbookID := c.LogbookID
			if logbookID < 1 {
				logbookID = snap.DefaultLogbookID
			}
			q := ft8.BuildQso(c, snap.LoggingStation, logbookID, time.Now().UTC(), d.logger)
			if q.ContestId == "ARRL-FD" && q.RstRcvd == "" && snap.Ft8.FieldDay != nil {
				q.RstRcvd = strings.TrimSpace(snap.Ft8.FieldDay.DefaultRstRcvd)
			}
			// Enrichment never delays logging (W-0028, operator ruling
			// 2026-11-12): only THIS contact's lookup is used, and only if it
			// already answered during the ladder; otherwise the contact is
			// logged without its details, which a later edit can add. Taking it
			// ends the contact in the handoff, ready or not.
			if enr, ok := d.ft8Lookups.take(c.ContactID, c.TheirCall); ok {
				grid := q.Gridsquare
				q.ContactedStation = enr.Station
				q.Call = c.TheirCall
				if grid != "" {
					q.Gridsquare = grid
				}
				q.CountryDetails = enr.Country
			}
			rawW := float64(d.bridge.CurrentPowerW())
			if rawW == 0 {
				rawW = snap.Station.DefaultPower
			}
			if rawW > 0 {
				mult := 1.0
				if snap.Station.AmpEnabled && snap.Station.AmpMultiplier > 0 {
					mult = snap.Station.AmpMultiplier
				}
				q.TxPwr = strconv.Itoa(int(math.Round(rawW * mult)))
			}
			rec := adif.QsoToRecord(q)
			rec.ApplyQslDefaults(snap.Qsl)
			// The write has its own context (W-0028): the lookup above may have
			// used up the job's deadline, and enrichment never prevents logging.
			// Without a deadline here the database's own statement and
			// transaction limits bound the write, as for a Phone / CW submit.
			//
			// A completed exchange is a contact made while operating, whatever
			// app is or is not running: it may join the operating session
			// (W-0029 part 5, A2). The step itself leaves a contact outside the
			// file's default logbook in no session.
			res, err := d.qso.SubmitLive(context.WithoutCancel(ctx), q.LogbookID, rec, c.AllowDuplicate)
			if err != nil {
				d.logger.ErrorWith().Err(err).Str("call", c.TheirCall).
					Msg("ft8: failed to log completed QSO")
				return
			}
			if res.Status == "duplicate" {
				d.logger.WarnWith().Str("call", c.TheirCall).Str("band", q.Band).Str("uuid", res.UUID).
					Msg("ft8: completed QSO matched an existing row and was NOT stored — same station, band and minute")
			}
			d.logger.InfoWith().Str("call", c.TheirCall).Str("band", q.Band).
				Str("country", q.Country).Msg("ft8: completed QSO logged")
			d.ft8.PublishQsoLogged(ft8.NewLoggedQso(q, res.UUID, d.logger))
		})
	}
}

// ---- forwarder workers + smcloud reconciler ----

// startWorkers runs the orphan sweep + disabled-forwarder discard + auth-failure re-arm, spawns the
// forwarder workers, and launches the first enabled smcloud reconciler (which rides the workers'
// WaitGroup lifecycle).
func (d *daemon) startWorkers(ctx context.Context) error {
	const op errors.Op = "smd.startWorkers"

	// The workers + reconciler run on their OWN cancelable child of ctx so drainWorkers (the node's
	// Rollback) can drain them WITHOUT cancelling ctx — which is also the orchestrator's Start/rollback
	// context; cancelling it would make runBounded see rollback as timed out and halt the rest of the
	// unwind (codex 1fbbd41d P2). run()'s workerCancel cancels ctx's parent, which still cascades here.
	fctx, fcancel := context.WithCancel(ctx)
	d.forwarderCancel = fcancel

	sweepCtx, sweepCancel := context.WithTimeout(context.Background(), 10*time.Second)
	n, err := d.db.ResetOrphanedUploadsWithContext(sweepCtx)
	sweepCancel()
	if err != nil {
		return errors.New(op).WithErr(err).WithMsg("reset orphaned upload rows")
	}
	if n > 0 {
		d.logger.InfoWith().Int64("reset", n).Msg("forwarder: orphaned in_progress rows reset to pending")
	}
	// The worker set is the active archive's bindings (ADR 0082 part 5): a
	// disabled binding, and any queued name no binding carries, has no worker —
	// its undrained rows are discarded loudly (ADR 0039's rule, per binding);
	// `uploaded` rows keep their upstream ids. A new archive has no bindings and
	// so starts no worker, no re-arm and no reconciler.
	fwds := routeConfigs(d.routes)
	bound := d.bindingNames // every binding the file holds, resolved or not
	namesCtx, namesCancel := context.WithTimeout(context.Background(), 10*time.Second)
	queued, qerr := d.db.QueuedForwarderNamesWithContext(namesCtx)
	namesCancel()
	if qerr != nil {
		return errors.New(op).WithErr(qerr).WithMsg("list queued forwarder names")
	}
	discardFor := func(name, why string) error {
		discardCtx, discardCancel := context.WithTimeout(context.Background(), 10*time.Second)
		discarded, derr := d.db.DiscardQueuedUploadsForForwarderWithContext(discardCtx, name)
		discardCancel()
		if derr != nil {
			return errors.New(op).WithErr(derr).WithMsgf("discard queued uploads for %s %q", why, name)
		}
		if discarded > 0 {
			d.logger.WarnWith().Str("forwarder", name).Int64("discarded", discarded).
				Msg("forwarder: " + why + "; discarded queued uploads (re-upload via the logbook app)")
		}
		return nil
	}
	for _, name := range queued {
		if _, ok := bound[name]; !ok {
			if err := discardFor(name, "no binding of this name in the active archive"); err != nil {
				return err
			}
		}
	}
	// Every disabled binding, whether or not its station account resolves: an
	// enabled binding without an account keeps its rows for the day the account
	// is fixed, a disabled one has chosen not to upload (ADR 0039, per binding).
	for _, name := range d.disabledNames {
		if err := discardFor(name, "binding disabled"); err != nil {
			return err
		}
	}

	// Boot re-arm (W-0010 outcome 9, ruling (b)): rows a rejected credential
	// stranded get one more attempt per restart, with whatever credential this
	// start loaded. Done here — after the orphan sweep and disabled discard,
	// before any worker can claim — and never on a config save, since the
	// running worker still holds the old credential until the restart.
	for _, fc := range fwds {
		if !fc.Enabled {
			continue
		}
		rearmCtx, rearmCancel := context.WithTimeout(context.Background(), 10*time.Second)
		rearmed, rerr := d.db.RearmAuthFailedUploadsForForwarderWithContext(rearmCtx, fc.Name)
		rearmCancel()
		if rerr != nil {
			return errors.New(op).WithErr(rerr).WithMsgf("re-arm auth-failed uploads for forwarder %q", fc.Name)
		}
		if rearmed > 0 {
			d.logger.InfoWith().Str("forwarder", fc.Name).Int64("rearmed", rearmed).
				Msg("forwarder: credential-rejected uploads re-armed for one attempt with the loaded credential")
		}
	}

	if err := spawnForwarderWorkers(fctx, &d.workerWG, fwds, d.wires, d.db, d.qso, d.logger, d.hub); err != nil {
		return errors.New(op).WithErr(err).WithMsg("spawn forwarder workers")
	}

	if err := d.startReconciler(fctx); err != nil {
		return errors.New(op).WithErr(err)
	}
	return nil
}

// drainWorkers cancels the (partially-spawned) forwarder workers then waits them out. It is the
// workers node's Rollback: on a startWorkers failure the workers are not yet cancelled (run()'s
// deferred workerCancel fires only after run returns). It cancels ONLY the forwarder child context,
// never ctx/workerCtx, so it cannot halt the orchestrator's rollback of the remaining nodes.
func (d *daemon) drainWorkers() error {
	if d.forwarderCancel != nil {
		d.forwarderCancel()
	}
	d.workerWG.Wait()
	return nil
}

// workerPrepareStop is the workers node's non-blocking PrepareStop: it cancels the forwarder child
// context so the workers begin exiting before the drain reaches workers.Stop (which Wait()s them).
func (d *daemon) workerPrepareStop() {
	if d.forwarderCancel != nil {
		d.forwarderCancel()
	}
}

// Reconciler construction and its loop; test seams.
var (
	newNameReconciler     = smcloud.NewReconciler
	newIdentityReconciler = smcloud.NewIdentityReconciler
	runReconcileLoop      = (*smcloud.Reconciler).Run
)

// reconcileEntry is one enabled SM Cloud binding in the reconcile set: a
// running reconciler, or the fixed text saying why it has none.
type reconcileEntry struct {
	name        string
	logbookUUID string
	rec         *smcloud.Reconciler
	identity    bool
	fault       string
}

// The fixed texts of a binding without a reconciler (ruling G2); the cause, if
// any, goes to the log under the binding's name.
const (
	reconcileFaultHeld       = "uploads are held until adoption is confirmed for the current station account"
	reconcileFaultConflict   = "conflicting identity and adoption markers; manual recovery required"
	reconcileFaultUnresolved = "the binding cannot be resolved against a station account"
	reconcileFaultBuild      = "the reconciler could not be built; the daemon log has the cause"
)

// startReconciler builds the generation's reconcile set from the start
// snapshot (W-0021 5F.4, AC 1): every enabled SM Cloud binding gets an entry,
// and every one that is neither held nor unresolved its own reconciler, on
// the wire selectWires chose. Held is judged before unresolved, as there.
func (d *daemon) startReconciler(ctx context.Context) error {
	const op errors.Op = "smd.startReconciler"
	routes := make(map[string]forwarding.BoundForwarder, len(d.routes))
	for _, r := range d.routes {
		routes[r.Config.Name] = r
	}
	logbooks, err := d.db.FetchAllLogbooksWithContext(ctx)
	if err != nil {
		return errors.New(op).WithErr(err).WithMsg("list the logbooks")
	}
	uuidOf := make(map[int64]string, len(logbooks))
	for _, lb := range logbooks {
		uuidOf[lb.ID] = lb.UUID
	}
	reconcilePanic := func(name string, pv any, stack []byte) {
		d.logger.ErrorWith().Str("goroutine", name).Interface("panic", pv).
			Bytes("stack", stack).Msg("smcloud reconciler panic recovered")
	}
	for _, b := range d.bindingsAtStart {
		if b.Destination != smcloud.Type || !b.Enabled {
			continue
		}
		e := reconcileEntry{name: b.ForwarderName, logbookUUID: uuidOf[b.LogbookID]}
		route, routed := routes[b.ForwarderName]
		target, identity := d.wires.targets[b.ForwarderName]
		_, held := d.wires.held[b.ForwarderName]
		_, conflict := d.wires.conflicts[b.ForwarderName]
		switch {
		case conflict:
			// Neither a confirmation nor a restart repairs it (ruling H2).
			e.fault = reconcileFaultConflict
			d.logger.ErrorWith().Str("forwarder", e.name).
				Msg("smcloud binding holds both the identity stamp and an adoption marker; its uploads are held until manual recovery")
		case held:
			// No reconciliation, periodic or on demand (ruling C3): its repairs
			// could not leave anyway.
			e.fault = reconcileFaultHeld
			d.logger.InfoWith().Str("forwarder", e.name).
				Msg("smcloud reconciler not started: the binding's uploads are held until adoption is confirmed")
		case !routed:
			e.fault = reconcileFaultUnresolved
		case identity:
			e.rec, err = newIdentityReconciler(route.Config, route.LogbookID, target, d.db, d.qso, d.logger)
			e.identity = true
		default:
			e.rec, err = newNameReconciler(route.Config, route.LogbookID, d.db, d.qso, d.logger)
		}
		if err != nil {
			d.logger.ErrorWith().Err(err).Str("forwarder", e.name).Msg("smcloud reconciler build failed")
			e.rec, e.fault, err = nil, reconcileFaultBuild, nil
		}
		if rec := e.rec; rec != nil {
			safego.GoTracked(ctx, e.name+"-reconcile", reconcilePanic, func() { runReconcileLoop(rec, ctx) }, true, &d.workerWG)
			d.logger.InfoWith().Str("forwarder", e.name).Int64("logbook_id", route.LogbookID).Bool("identity", e.identity).
				Msg("smcloud reconciler started")
		}
		d.smcloudSet = append(d.smcloudSet, e)
	}
	return nil
}

// ---- SM Cloud adoption ----

// checkSmcloudSupport is the start's SM Cloud support check (ruling J3); a
// seam for tests.
var checkSmcloudSupport = smcloud.CheckSupport

// supportCheck holds the result a start's check published (ruling J3). Until
// then every new identity enable reads "checking"; a cancelled check (drain)
// publishes nothing.
type supportCheck struct {
	mu   sync.Mutex
	res  smcloud.SupportResult
	done bool
	// expected: the generation started with an SM Cloud account, so a check
	// runs. Without one, an account saved later is never checked this run.
	expected bool
}

func (c *supportCheck) expect(expected bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expected = expected
}

func (c *supportCheck) publish(res smcloud.SupportResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.res, c.done = res, true
}

// published is the result the check published, if any.
func (c *supportCheck) published() (smcloud.SupportResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.res, c.done
}

// stateFor is the support a new identity enable is judged by, for the config
// saved now: the result while the saved account names the server checked.
func (c *supportCheck) stateFor(cfg config.Config) smcloud.SupportState {
	c.mu.Lock()
	expected := c.expected
	c.mu.Unlock()
	if !expected {
		return smcloud.SupportChanged
	}
	res, done := c.published()
	if !done {
		return smcloud.SupportChecking
	}
	account, ok := smcloudAccount(cfg)
	if !ok {
		return smcloud.SupportChanged
	}
	return res.For(account)
}

// smcloudAccount is the SM Cloud station account cfg holds.
func smcloudAccount(cfg config.Config) (types.ForwarderConfig, bool) {
	for _, fc := range cfg.Forwarders {
		if fc.Type == smcloud.Type {
			return fc, true
		}
	}
	return types.ForwarderConfig{}, false
}

// startSupportCheck runs the start's SM Cloud support check in the background
// on ctx, tracked by the adoption node's wait group (ruling J3): any active
// archive, one check per start with an account, never in the start's path. A
// check ended by the drain publishes nothing.
func (d *daemon) startSupportCheck(ctx context.Context, cfg config.Config) {
	account, ok := smcloudAccount(cfg)
	if !ok {
		return
	}
	onPanic := func(name string, pv any, stack []byte) {
		d.logger.ErrorWith().Str("goroutine", name).Interface("panic", pv).
			Bytes("stack", stack).Msg("smcloud support check panic recovered")
	}
	safego.GoTracked(ctx, nodeAdoption+"-support", onPanic, func() {
		res, err := checkSmcloudSupport(ctx, account)
		if ctx.Err() != nil {
			return
		}
		d.support.publish(res)
		ev := d.logger.InfoWith()
		if err != nil {
			ev = d.logger.WarnWith().Err(err)
		}
		ev.Str("state", string(res.State)).Msg("smcloud: server identity support checked")
	}, true, &d.adoptionWG)
}

// startAdoption starts the start's SM Cloud support check, whatever the active
// archive (W-0021 5F.4, ruling J3), and Home's SM Cloud adopter (ADR 0090, T1)
// when Home is the active archive, giving the bindings view its status. Both
// run on one child of ctx, so stopping the node cancels the requests in
// flight and waits for them before the log database closes.
func (d *daemon) startAdoption(ctx context.Context) error {
	cfg := d.cfgSvc.Snapshot()
	actx, cancel := context.WithCancel(ctx)
	d.adoptionCancel = cancel
	d.startSupportCheck(actx, d.cfg) // the generation's snapshot, as initHTTP expected
	entry := cfg.QsoArchiveByID(cfg.ActiveQsoArchiveID)
	if entry == nil || entry.Ownership != types.QsoArchiveOwnershipLegacy || d.archives == nil {
		return nil
	}
	d.adopter = adoption.New(d.cfgSvc, d.archives, d.db, d.bindingsAtStart, d.logger)
	d.archives.SetAdoptionStatus(d.adopter.StatusFor)
	onPanic := func(name string, pv any, stack []byte) {
		d.logger.ErrorWith().Str("goroutine", name).Interface("panic", pv).
			Bytes("stack", stack).Msg("smcloud adoption panic recovered")
	}
	adopter := d.adopter
	safego.GoTracked(actx, nodeAdoption, onPanic, func() { adopter.Run(actx) }, true, &d.adoptionWG)
	return nil
}

// adoptionPrepareStop cancels the adopter without waiting.
func (d *daemon) adoptionPrepareStop() {
	if d.adoptionCancel != nil {
		d.adoptionCancel()
	}
}

// stopAdoption cancels the adopter and waits for it.
func (d *daemon) stopAdoption() error {
	d.adoptionPrepareStop()
	d.adoptionWG.Wait()
	return nil
}

// ---- http server ----

func (d *daemon) initHTTP() error {
	const op errors.Op = "smd.initHTTP"
	d.server = api.New(d.cfg, buildinfo.Version, d.cfgSvc, d.qso, d.db, d.logger, d.hub, d.enrich, d.mailer, d.bridge, d.ft8)
	d.server.SetEvidence(d.evidence)
	d.server.SetLiveState(d.live)
	// The archive guard compares requests with the archive this generation has
	// OPEN — the file's own identity, adopted before this node — never the
	// catalogue's selectors. Unreadable here means the file cannot be proven,
	// so the generation fails rather than serve unguarded.
	identity, err := d.db.ArchiveIdentityWithContext(context.Background())
	if err != nil {
		return errors.New(op).WithErr(err).WithMsg("read the served archive's identity")
	}
	d.server.SetServedArchive(identity.ArchiveUUID)
	// The FT8 stream names the same archive in its identity frame, so the SPA
	// can attribute logged rows and engagement to it.
	d.ft8.SetServedArchive(identity.ArchiveUUID)
	// A held binding keeps its route and its queue, but has no worker, so a
	// retry is refused for it like a disabled one's.
	running := make([]string, 0, len(d.routes))
	for _, r := range d.routes {
		if _, held := d.wires.held[r.Config.Name]; r.Config.Enabled && !held {
			running = append(running, r.Config.Name)
		}
	}
	d.server.SetRunningForwarders(running)
	d.server.SetForwarderQueueNames(d.queueNames)
	entries := make([]api.SmcloudReconcileEntry, 0, len(d.smcloudSet))
	for _, e := range d.smcloudSet {
		entry := api.SmcloudReconcileEntry{ForwarderName: e.name, LogbookUUID: e.logbookUUID, Fault: e.fault}
		if rec := e.rec; rec != nil {
			entry.Run = func(ctx context.Context) (any, error) { return rec.RunOnce(ctx, smcloud.TriggerManual) }
		}
		entries = append(entries, entry)
	}
	d.server.SetSmcloudReconcile(entries)
	// The archive port (ADR 0071): provisioning and activation over the attended
	// restart. The activation's restart request is the SAME trigger as
	// POST /v1/restart, wired only under the respawn contract (SM_SELF_RESTART=1);
	// without it an activation is refused before anything is sealed or written.
	d.archives = archive.NewManager(d.cfgSvc, d.logger, qsoservice.IsValidCallsign)
	var restart func() error
	if os.Getenv("SM_SELF_RESTART") == "1" {
		trigger := func() {
			d.restartOnce.Do(func() {
				restartRequested.Store(true)
				close(d.restartCh)
			})
		}
		d.server.SetRestart(trigger)
		restart = func() error { trigger(); return nil }
	}
	d.archives.SetActivation(ft8Seal{d.ft8}, bridgeSeal{d.bridge}, restart)
	// The bindings port: the active archive's open database and the bindings
	// this generation started with (restart_required is judged against them).
	d.archives.SetActiveBindings(d.db, d.bindingsAtStart)
	d.archives.SetHeldUploads(d.wires.heldNames())
	_, hasAccount := smcloudAccount(d.cfg)
	d.support.expect(hasAccount)
	d.archives.SetSmcloudSupport(d.support.stateFor)
	d.server.SetArchiveManager(d.archives)
	// The default logbook's change at an attended restart (ADR 0097): the same
	// manager, seals and restart port; its routes are registered when
	// released (api.DefaultChangeRoutesReleased).
	d.liveEntry = api.NewLiveEntryGate()
	d.server.SetLiveEntryGate(d.liveEntry)
	// A confirmed exit of the app waits for FT8 completion logging already
	// earned before it closes the session (ADR 0100 §3).
	d.server.SetCompletionDrain(d.drainFt8Completions)
	// Live logging joins the operating session, and an app's start waits for
	// logging already earned before it judges a leftover session (ADR 0100 §2,
	// §3; W-0029 part 6, G1). This is the one place it is connected: from here
	// the Session the operator sees is the daemon's, and the page reads it.
	d.server.ConnectSessionMembership()
	d.archives.SetLiveEntrySeal(d.liveEntry)
	// An archive switch ends the sitting in the archive it leaves (ADR 0100
	// §4; W-0029 part 3): its own seal on live entry, the same wait for FT8
	// completions, the close, and the closing phase after it.
	d.archives.SetSwitch(d.liveEntry.SwitchOwner(), d.server.SwitchSession())
	// A default change and an activation are ordered with the app's starts
	// and exits (W-0029 part 2, G6).
	d.archives.SetSessionOrder(d.server.HoldSessionOrder)
	d.archives.SetDefaultChangeReport(d.defaultChange.startReport)
	d.server.SetDefaultChanger(d.archives)
	if d.activeSummary != nil {
		d.archives.SetActiveSummary(d.activeSummary)
		d.server.SetArchiveSummaryNotifier(d.activeSummary.Notify)
	}
	return nil
}

// startHTTP launches ListenAndServe on the daemon socket; a bind error lands on errCh, which run()'s
// wait loop selects on (exactly as before). The desktop app's listener starts only once the
// browser listener holds its port (codex-058).
//
// smd serves only the desktop app (W-0027 C2a, permanent since C2e), so a problem with the
// desktop app's side ends the daemon: an unusable credential, a refused identity, an app port
// that cannot be bound, or the app listener stopping with an error later. The error goes to
// errCh, the
// path a failed browser bind already takes, so the daemon comes down in order and an archive
// activation in flight is not blamed for it. Until it is down, nothing but the health check
// is served: after a credential failure the server holds no credential; after an identity or
// bind failure it holds one, but there is no app listener to present it on.
func (d *daemon) startHTTP(ctx context.Context) error {
	loadOperatingCredential(d.server, desktopid.EnsureCredential, d.cfgSvc.WorkingDir(),
		d.reportDesktopListener, d.failOperatingClientStart)
	d.logger.InfoWith().Msg("operating-client check: only the desktop app is served, with this install's operating credential")
	go func() { d.errCh <- serveBrowser(d) }()
	startAppAfterBrowser(ctx, d.server, desktopid.Ensure, d.cfgSvc.WorkingDir(),
		d.cfg.Server.EffectiveAppPort(), d.reportDesktopListener, d.failOperatingClientStart)
	return nil
}

// reportDesktopListener writes a desktop app listener or operating credential problem to
// smd.log, and nowhere else (operator ruling 2026-11-11). It is never fatal.
func (d *daemon) reportDesktopListener(msg string, err error) {
	ev := d.logger.WarnWith()
	if err != nil {
		ev = ev.Err(err)
	}
	ev.Msg(msg)
}

// failOperatingClientStart ends a daemon that cannot serve the desktop app: at
// the start, or later if the app listener stops with an error. The reason is logged here,
// because errCh holds one error and the first one wins.
func (d *daemon) failOperatingClientStart(err error) {
	d.logger.ErrorWith().Err(err).Msg("the station cannot serve the desktop app; smd is stopping")
	select {
	case d.errCh <- err:
	default:
	}
}

func (d *daemon) httpStopAccepting() {
	if d.server != nil {
		d.server.StopAccepting()
	}
}

func (d *daemon) stopHTTP(ctx context.Context) error {
	if d.server == nil {
		return nil
	}
	return d.server.Shutdown(ctx)
}

// drainFt8Completions waits for FT8 completion logging already earned, for a
// caller that has stopped FT8 operation. In order: a contact the decode loop
// earned in a slot still under way is handed to its job (a stop does not wait
// for that hand-over; ft8.Service.AwaitCompletionHandover), then every tracked
// job finishes: the same set shutdown drains (nodeQsoLog). It cancels none.
func (d *daemon) drainFt8Completions() {
	if d.ft8 != nil {
		d.ft8.AwaitCompletionHandover()
	}
	d.qsoLogWG.Wait()
}
