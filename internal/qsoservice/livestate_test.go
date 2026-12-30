package qsoservice

// W-0033 slice 2, step 3, group 3 (3a): each of this package's write transactions takes its place
// in the live-state order before it begins and moves the generation once when it commits. A
// write that changes nothing, or is rolled back, moves nothing; an import batch that rolls back
// releases its place before the per-record fallback, so each replay counts on its own.

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/adif"
	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/enums/source"
	"github.com/ColonelBlimp/station-manager/internal/enums/upload/origin"
	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/livestate"
	"github.com/ColonelBlimp/station-manager/internal/logging"
	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/stretchr/testify/require"
)

// newLiveService is newTestService on a database file of the test's own, reporting to a fresh
// tracker, with an independent read-only connection to the same file (WAL lets it read while a
// write is open).
func newLiveService(t *testing.T, forwarders ...types.ForwarderConfig) (*Service, *livestate.Tracker, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log.db")
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Datastore.Path = path
	cfg.Forwarders = forwarders
	cfgSvc := config.New(cfg)
	require.NoError(t, cfgSvc.Initialize())

	logSvc := &logging.Service{}
	logSvc.ConfigService = cfgSvc
	logSvc.WorkingDir = cfgSvc.WorkingDir()
	require.NoError(t, logSvc.Initialize())

	dbSvc := &sqlite.Service{}
	dbSvc.ConfigService = cfgSvc
	dbSvc.LoggerService = logSvc
	require.NoError(t, dbSvc.Initialize())
	dbSvc.DatabaseConfig = &types.DatastoreConfig{
		Driver:                    "sqlite",
		Path:                      path,
		MaxOpenConns:              1,
		MaxIdleConns:              1,
		ContextTimeout:            10,
		TransactionContextTimeout: 10,
	}
	require.NoError(t, dbSvc.Open())
	require.NoError(t, dbSvc.Migrate())
	tr := livestate.New()
	dbSvc.SetLiveState(tr)

	ro, err := sql.Open(sqlite.SqliteDriver, "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	hub := events.NewHub()
	t.Cleanup(func() {
		_ = ro.Close()
		hub.Close()
		_ = dbSvc.Close()
		_ = logSvc.Close()
	})
	return &Service{DB: dbSvc, Logger: logSvc, Config: cfgSvc, Hub: hub}, tr, ro
}

// lqGen is the tracker's generation, failing the test when the reading is unresolved.
func lqGen(t *testing.T, tr *livestate.Tracker) uint64 {
	t.Helper()
	g, ok := tr.Read().Generation()
	require.True(t, ok, "the live-state reading is unresolved; want it resolved")
	return g
}

// lqCount runs a COUNT or other single-integer query on the independent connection.
func lqCount(t *testing.T, ro *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, ro.QueryRow(query, args...).Scan(&n))
	return n
}

func lqRec(call, timeOn string) adif.Record {
	return adif.Record{
		ContactedStation: types.ContactedStation{Call: call},
		QsoDetails:       types.QsoDetails{Band: "20m", Mode: "SSB", Freq: "14.074", QsoDate: "20260101", TimeOn: timeOn},
		LoggingStation:   types.LoggingStation{StationCallsign: "G0XYZ"},
	}
}

// lqSeen is what a reading and an independent reader showed at one stage of a write.
type lqSeen struct {
	resolved bool
	gen      uint64
	probe    int64
}

// inOrder runs write with the stage hook installed and requires the three positions of W-0033's
// criterion 4 tests: before the reservation, the old generation, resolved; reserved and before
// COMMIT, unresolved, and the independent reader does not see the write; after COMMIT and before
// the move is recorded, unresolved, and the reader sees it; then one move.
func inOrder(t *testing.T, s *Service, tr *livestate.Tracker, probe func() int64, write func()) {
	t.Helper()
	g, before := lqGen(t, tr), probe()
	at := map[string][]lqSeen{}
	restore := s.DB.SetLiveHookForTest(func(stage string) {
		gen, ok := tr.Read().Generation()
		at[stage] = append(at[stage], lqSeen{resolved: ok, gen: gen, probe: probe()})
	})
	write()
	restore()
	after := probe()
	require.NotEqual(t, before, after, "the write changed what the probe reads")
	require.Equal(t, []lqSeen{{resolved: true, gen: g, probe: before}}, at["reserve"],
		"one place, taken before the write, while a reading still shows the old generation")
	require.Equal(t, []lqSeen{{probe: before}}, at["commit"],
		"reserved and before COMMIT: unresolved, and an independent reader does not see the write")
	require.Equal(t, []lqSeen{{probe: after}}, at["committed"],
		"after COMMIT and before the move is recorded: unresolved, and the reader sees the write")
	require.Equal(t, g+1, lqGen(t, tr), "the write moves the generation once")
}

func TestLiveState_LQ1_EachWriteMovesOnceInOrder(t *testing.T) {
	ctx := context.Background()
	t.Run("a contact logged", func(t *testing.T) {
		s, tr, ro := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT COUNT(*) FROM qso`) }, func() {
			seedStoredQso(t, s, lbID, "K1AAA", "1200")
		})
	})
	t.Run("a contact logged that queues an upload, in the same transaction", func(t *testing.T) {
		s, tr, ro := newLiveService(t, enabledQRZ())
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT COUNT(*) FROM qso_upload WHERE status = 'pending'`) }, func() {
			res, err := s.Submit(ctx, lbID, ssbRec("M0ABC", "K1ABC"), false)
			require.NoError(t, err)
			require.Equal(t, "stored", res.Status)
		})
	})
	t.Run("a contact edited", func(t *testing.T) {
		s, tr, ro := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		uuid, id := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		existing, err := s.DB.FetchQsoByUUIDWithContext(ctx, uuid)
		require.NoError(t, err)
		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT revision FROM qso WHERE id = ?`, id) }, func() {
			_, err := s.Update(ctx, existing, []byte(`{"rst_sent":"55"}`), source.API)
			require.NoError(t, err)
		})
	})
	t.Run("a contact deleted", func(t *testing.T) {
		s, tr, ro := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		existing, err := s.DB.FetchQsoByUUIDWithContext(ctx, uuid)
		require.NoError(t, err)
		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT COUNT(*) FROM qso WHERE deleted_at IS NOT NULL`) }, func() {
			require.NoError(t, s.Delete(ctx, existing, source.API))
		})
	})
	t.Run("uploads enqueued", func(t *testing.T) {
		s, tr, ro := newLiveService(t, enabledQRZ())
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT COUNT(*) FROM qso_upload WHERE forwarder_name = 'qrz'`) }, func() {
			res, err := s.EnqueueUploads(ctx, "qrz", []string{uuid}, false, origin.Manual)
			require.NoError(t, err)
			require.Equal(t, 1, res.Enqueued)
		})
	})
	// A pending row whose retry state another enqueue resets (W-0033 criterion 4's tests,
	// api_context.go:3386-3398; codex-428): the delete row is claimed and given a transient
	// retry, so it is pending with an attempt and an error; the reconcile repair re-arms the
	// same row, clearing both.
	t.Run("a pending row's retry state reset by the reconcile repair", func(t *testing.T) {
		s, tr, ro := newLiveService(t, enabledCloud())
		lbID := seedLogbook(t, s, "Main", "G0XYZ")
		uuid, qsoID := seedStoredQso(t, s, lbID, "DL9UW", "1200")
		existing, err := s.DB.FetchQsoByUUIDWithContext(ctx, uuid)
		require.NoError(t, err)
		require.NoError(t, s.Delete(ctx, existing, source.API))
		claimed, err := s.DB.ClaimPendingUploadsWithContext(ctx, "cloud", 10)
		require.NoError(t, err)
		require.Len(t, claimed, 1)
		rowID := claimed[0].ID
		require.NoError(t, s.DB.MarkUploadTransientRetryWithContext(ctx, rowID, time.Now().Add(time.Hour).Unix(), "timeout"))
		require.Equal(t, int64(1), lqCount(t, ro,
			`SELECT COUNT(*) FROM qso_upload WHERE id = ? AND status = 'pending' AND attempts = 1 AND last_error = 'timeout'`, rowID),
			"the row is pending with one attempt and its error before the repair")

		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT attempts FROM qso_upload WHERE id = ?`, rowID) }, func() {
			res, err := s.EnqueueDeleteUploads(ctx, "cloud", []string{uuid}, origin.Reconcile)
			require.NoError(t, err)
			require.Equal(t, 1, res.Enqueued)
		})
		require.Equal(t, int64(1), lqCount(t, ro,
			`SELECT COUNT(*) FROM qso_upload WHERE id = ? AND status = 'pending' AND attempts = 0 AND last_error IS NULL AND origin = 'reconcile'`, rowID),
			"the same row is re-armed: no attempts, no error")
		require.Equal(t, int64(1), lqCount(t, ro, `SELECT COUNT(*) FROM qso_upload WHERE qso_id = ?`, qsoID),
			"the repair re-armed the row in place, adding none")
	})
	t.Run("a stamp synced to the mirror", func(t *testing.T) {
		s, tr, ro := newLiveService(t, enabledMirror())
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		_, id := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		inOrder(t, s, tr, func() int64 {
			return lqCount(t, ro, `SELECT COUNT(*) FROM qso_upload WHERE forwarder_name = 'smcloud' AND action = 'update'`)
		}, func() {
			n, err := s.EnqueueStampSync(ctx, []int64{id})
			require.NoError(t, err)
			require.Equal(t, 1, n)
		})
	})
	t.Run("an import batch", func(t *testing.T) {
		s, tr, ro := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		inOrder(t, s, tr, func() int64 { return lqCount(t, ro, `SELECT COUNT(*) FROM qso`) }, func() {
			res, err := s.SubmitImportBatch(ctx, lbID, []adif.Record{lqRec("K1AAA", "1200"), lqRec("K2BBB", "1201")}, nil, 10, nil)
			require.NoError(t, err)
			require.Equal(t, 2, res.Stored)
		})
	})
}

func TestLiveState_LQ2_WritesThatChangeNothingMoveNothing(t *testing.T) {
	ctx := context.Background()
	t.Run("a refused duplicate", func(t *testing.T) {
		s, tr, _ := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		seedStoredQso(t, s, lbID, "K1AAA", "1200")
		g := lqGen(t, tr)
		res, err := s.SubmitImport(ctx, lbID, lqRec("K1AAA", "1200"), false, nil)
		require.NoError(t, err)
		require.Equal(t, "duplicate", res.Status)
		require.Equal(t, g, lqGen(t, tr), "a duplicate is refused before any write")
	})
	t.Run("a no-op edit", func(t *testing.T) {
		s, tr, _ := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		existing, err := s.DB.FetchQsoByUUIDWithContext(ctx, uuid)
		require.NoError(t, err)
		g := lqGen(t, tr)
		_, err = s.Update(ctx, existing, []byte(fmt.Sprintf(`{"rst_sent":%q}`, existing.QsoDetails.RstSent)), source.API)
		require.NoError(t, err)
		require.Equal(t, g, lqGen(t, tr), "an edit that changes nothing returns before its transaction")
	})
	t.Run("an enqueue with nothing to insert", func(t *testing.T) {
		s, tr, _ := newLiveService(t, enabledQRZ())
		seedLogbook(t, s, "Main", "M0ABC")
		g := lqGen(t, tr)
		res, err := s.EnqueueUploads(ctx, "qrz", []string{"0197f9a0-9999-7999-8999-999999999999"}, false, origin.Manual)
		require.NoError(t, err)
		require.Zero(t, res.Enqueued)
		require.Equal(t, g, lqGen(t, tr), "an enqueue of no rows opens no transaction")
	})
	t.Run("a stamp sync with no mirror", func(t *testing.T) {
		s, tr, _ := newLiveService(t, enabledQRZ())
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		_, id := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		g := lqGen(t, tr)
		n, err := s.EnqueueStampSync(ctx, []int64{id})
		require.NoError(t, err)
		require.Zero(t, n)
		require.Equal(t, g, lqGen(t, tr), "with no enabled mirror nothing is written")
	})
	// A write that reaches its transaction and matches no row rolls back, with the rollback
	// confirmed, and moves nothing (the Operator's ruling of 2026-12-30 on Q2).
	conflict := func(t *testing.T, write func(s *Service, stale types.Qso) error) {
		t.Helper()
		s, tr, _ := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
		stale, err := s.DB.FetchQsoByUUIDWithContext(ctx, uuid)
		require.NoError(t, err)
		_, err = s.Update(ctx, stale, []byte(`{"rst_sent":"55"}`), source.API)
		require.NoError(t, err)
		g := lqGen(t, tr)
		var stages []string
		restore := s.DB.SetLiveHookForTest(func(stage string) { stages = append(stages, stage) })
		err = write(s, stale)
		restore()
		require.NotNil(t, IsSubmitError(err), "the superseded snapshot is refused as a conflict: %v", err)
		require.Equal(t, []string{"reserve"}, stages, "the write reached its transaction and never its COMMIT")
		require.Equal(t, g, lqGen(t, tr), "a write that matched no row and was rolled back moves nothing")
	}
	t.Run("an edit against a superseded snapshot", func(t *testing.T) {
		conflict(t, func(s *Service, stale types.Qso) error {
			_, err := s.Update(ctx, stale, []byte(`{"rst_sent":"57"}`), source.API)
			return err
		})
	})
	t.Run("a delete against a superseded snapshot", func(t *testing.T) {
		conflict(t, func(s *Service, stale types.Qso) error {
			return s.Delete(ctx, stale, source.API)
		})
	})
	t.Run("an import of only duplicates", func(t *testing.T) {
		s, tr, _ := newLiveService(t)
		lbID := seedLogbook(t, s, "Main", "M0ABC")
		seedStoredQso(t, s, lbID, "K1AAA", "1200")
		g := lqGen(t, tr)
		res, err := s.SubmitImportBatch(ctx, lbID, []adif.Record{lqRec("K1AAA", "1200")}, nil, 10, nil)
		require.NoError(t, err)
		require.Equal(t, 1, res.Duplicate)
		require.Equal(t, g, lqGen(t, tr), "a batch with nothing to insert opens no transaction")
	})
}

// A batch whose transaction fails rolls back, with the rollback confirmed, and replays its rows
// one by one. The batch's place is released before the first replay, so each replay that stores
// a row moves on its own, the first seen resolved before the second begins (codex-426, codex-427).
// An ordinary duplicate is filtered before the batch's transaction, so a UUID collision on another
// dedupe key forces the fallback, as TestSubmitImportBatch_FallbackLogsTriggeringError does.
func TestLiveState_LQ3_AnImportFallbackMovesOncePerStoredReplay(t *testing.T) {
	ctx := context.Background()
	s, tr, _ := newLiveService(t)
	lbID := seedLogbook(t, s, "Main", "M0ABC")
	const uuid = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	seeded := lqRec("K1AAA", "1200")
	seeded.AppSmQsoID = uuid
	_, err := s.SubmitImport(ctx, lbID, seeded, false, nil)
	require.NoError(t, err)
	g := lqGen(t, tr)

	collision := lqRec("K3CCC", "1400")
	collision.AppSmQsoID = uuid
	batch := []adif.Record{lqRec("K2BBB", "1300"), lqRec("K4DDD", "1500"), lqRec("K1AAA", "1200"), collision}

	var reserved []lqSeen
	restore := s.DB.SetLiveHookForTest(func(stage string) {
		if stage == "reserve" {
			gen, ok := tr.Read().Generation()
			reserved = append(reserved, lqSeen{resolved: ok, gen: gen})
		}
	})
	res, err := s.SubmitImportBatch(ctx, lbID, batch, nil, len(batch), nil)
	restore()
	require.NoError(t, err, "a confirmed rollback enters the per-record fallback")
	require.Equal(t, 2, res.Stored)
	require.Equal(t, 1, res.Duplicate)
	require.Len(t, res.Errors, 1)
	require.Contains(t, res.Errors[0].Reason, "uuid_conflict")

	require.Equal(t, []lqSeen{
		{resolved: true, gen: g},     // the batch, before its transaction
		{resolved: true, gen: g},     // K2BBB's replay: the batch's place was released first
		{resolved: true, gen: g + 1}, // K4DDD's replay: K2BBB's move is already recorded
		{resolved: true, gen: g + 2}, // the collision's replay, which rolls back
	}, reserved, "each write reserves on its own, after the one before it resolved; the duplicate is refused before reserving")
	require.Equal(t, g+2, lqGen(t, tr), "two stored replays move twice; the rolled-back batch and the collision move nothing")
}

// A write whose context is done before its transaction begins moves nothing (the Operator's
// ruling of 2026-12-30 on Q2): the hook cancels the context once the place is taken, so each
// write reaches BeginTxContext with it done.
func TestLiveState_LQ4_AWriteWhoseContextIsDoneBeforeItBeginsMovesNothing(t *testing.T) {
	cases := []struct {
		name       string
		forwarders []types.ForwarderConfig
		write      func(t *testing.T, s *Service, lbID int64) func(ctx context.Context) error
	}{
		{name: "a contact logged", write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := s.SubmitImport(ctx, lbID, lqRec("K2BBB", "1300"), false, nil)
				return err
			}
		}},
		{name: "a contact edited", write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
			existing, err := s.DB.FetchQsoByUUIDWithContext(context.Background(), uuid)
			require.NoError(t, err)
			return func(ctx context.Context) error {
				_, err := s.Update(ctx, existing, []byte(`{"rst_sent":"55"}`), source.API)
				return err
			}
		}},
		{name: "a contact deleted", write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
			existing, err := s.DB.FetchQsoByUUIDWithContext(context.Background(), uuid)
			require.NoError(t, err)
			return func(ctx context.Context) error { return s.Delete(ctx, existing, source.API) }
		}},
		{name: "uploads enqueued", forwarders: []types.ForwarderConfig{enabledQRZ()}, write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
			return func(ctx context.Context) error {
				_, err := s.EnqueueUploads(ctx, "qrz", []string{uuid}, false, origin.Manual)
				return err
			}
		}},
		{name: "a delete row re-armed", forwarders: []types.ForwarderConfig{enabledCloud()}, write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			uuid, _ := seedStoredQso(t, s, lbID, "K1AAA", "1200")
			existing, err := s.DB.FetchQsoByUUIDWithContext(context.Background(), uuid)
			require.NoError(t, err)
			require.NoError(t, s.Delete(context.Background(), existing, source.API))
			return func(ctx context.Context) error {
				_, err := s.EnqueueDeleteUploads(ctx, "cloud", []string{uuid}, origin.Reconcile)
				return err
			}
		}},
		{name: "a stamp synced to the mirror", forwarders: []types.ForwarderConfig{enabledMirror()}, write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			_, id := seedStoredQso(t, s, lbID, "K1AAA", "1200")
			return func(ctx context.Context) error {
				_, err := s.EnqueueStampSync(ctx, []int64{id})
				return err
			}
		}},
		{name: "an import batch", write: func(t *testing.T, s *Service, lbID int64) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := s.SubmitImportBatch(ctx, lbID, []adif.Record{lqRec("K2BBB", "1300")}, nil, 10, nil)
				return err
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, tr, _ := newLiveService(t, tc.forwarders...)
			lbID := seedLogbook(t, s, "Main", "M0ABC")
			write := tc.write(t, s, lbID)
			g := lqGen(t, tr)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var stages []string
			restore := s.DB.SetLiveHookForTest(func(stage string) {
				stages = append(stages, stage)
				cancel()
			})
			err := write(ctx)
			restore()
			require.ErrorIs(t, err, context.Canceled, "the write stops at BeginTxContext with its context done")
			require.Equal(t, []string{"reserve"}, stages, "the write took its place and never reached COMMIT")
			require.Equal(t, g, lqGen(t, tr), "a transaction that never began moves nothing")
		})
	}
}

// An enqueue whose insert fails inside its transaction is rolled back, with the rollback
// confirmed, and moves nothing. As a test device, the hook removes the selected contact outright
// once the place is taken, so the queue row's insert breaks fk_qso_upload_qso.
func TestLiveState_LQ5_ARolledBackEnqueueMovesNothing(t *testing.T) {
	ctx := context.Background()
	s, tr, ro := newLiveService(t, enabledQRZ())
	lbID := seedLogbook(t, s, "Main", "M0ABC")
	uuid, id := seedStoredQso(t, s, lbID, "K1AAA", "1200")
	rw, err := sql.Open(sqlite.SqliteDriver, "file:"+s.DB.DatabaseConfig.Path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(on)")
	require.NoError(t, err)
	defer func() { _ = rw.Close() }()
	g := lqGen(t, tr)

	var stages []string
	restore := s.DB.SetLiveHookForTest(func(stage string) {
		stages = append(stages, stage)
		if stage == "reserve" {
			_, err := rw.Exec(`DELETE FROM qso WHERE id = ?`, id)
			require.NoError(t, err)
		}
	})
	_, err = s.EnqueueUploads(ctx, "qrz", []string{uuid}, false, origin.Manual)
	restore()
	// The driver's message, the fallback sqlite's own foreign-key matcher uses: a failed begin, or
	// any other error, would not prove the rollback inside the transaction (codex-428).
	require.ErrorContains(t, err, "FOREIGN KEY constraint failed", "the queue row's insert fails once its contact is gone")
	require.Equal(t, []string{"reserve"}, stages, "the enqueue reached its transaction and never its COMMIT")
	require.Zero(t, lqCount(t, ro, `SELECT COUNT(*) FROM qso_upload`))
	require.Equal(t, g, lqGen(t, tr), "a rolled-back enqueue moves nothing")
}

// The email stamp and its mirror enqueue are two transactions, so they move twice: the stamp
// once its revision is visible to an independent reader, the enqueue once its row is.
func TestLiveState_LQ6_AnEmailStampThenItsMirrorEnqueueMovesTwice(t *testing.T) {
	ctx := context.Background()
	s, tr, ro := newLiveService(t, enabledMirror())
	lbID := seedLogbook(t, s, "Main", "M0ABC")
	uuid, id := seedStoredQso(t, s, lbID, "K1AAA", "1200")
	q, err := s.DB.FetchQsoByUUIDWithContext(ctx, uuid)
	require.NoError(t, err)
	g := lqGen(t, tr)

	stamped, err := s.DB.MarkSessionEmailedAtRevisionWithContext(ctx,
		[]sqlite.SessionEmailTarget{{ID: id, Revision: q.Revision}}, "20261230")
	require.NoError(t, err)
	require.Equal(t, []int64{id}, stamped)
	require.Equal(t, q.Revision+1, lqCount(t, ro, `SELECT revision FROM qso WHERE id = ?`, id),
		"an independent reader sees the stamp's revision before the enqueue")
	require.Equal(t, g+1, lqGen(t, tr), "the stamp moves once")

	n, err := s.EnqueueStampSync(ctx, stamped)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, g+2, lqGen(t, tr), "the mirror enqueue moves again")
}
