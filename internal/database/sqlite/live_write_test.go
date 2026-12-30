package sqlite

// W-0033 slice 2, step 3, group 3 (3a): a write's place in the live-state order. A write moves
// the generation once when it may have taken effect and abandons only when it is known not to
// have: a commit that returns, even with an error, moves; a confirmed rollback abandons and an
// unverified one moves; a panic before COMMIT abandons and one after it moves.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	stderr "errors"
	"testing"

	"github.com/ColonelBlimp/station-manager/internal/livestate"
	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/stretchr/testify/require"
)

var errLiveInjected = stderr.New("live-state test: injected")

// liveGenOf is the tracker's generation, failing the test when the reading is unresolved.
func liveGenOf(t *testing.T, tr *livestate.Tracker) uint64 {
	t.Helper()
	g, ok := tr.Read().Generation()
	require.True(t, ok, "the live-state reading is unresolved; want it resolved")
	return g
}

// liveFileService is a migrated file database reporting to a fresh tracker, with an independent
// read-only connection to the same file (WAL lets it read while a write is open).
func liveFileService(t *testing.T) (*Service, *livestate.Tracker, *sql.DB) {
	t.Helper()
	svc, path := testMigratedFileService(t)
	tr := livestate.New()
	svc.SetLiveState(tr)
	ro, err := sql.Open(SqliteDriver, "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ro.Close() })
	return svc, tr, ro
}

func liveLogbook(t *testing.T, svc *Service) int64 {
	t.Helper()
	id, err := svc.InsertLogbook(types.Logbook{Name: "L", Callsign: "G4ABC"})
	require.NoError(t, err)
	return id
}

// describedAs reads a logbook's description through the independent connection.
func describedAs(t *testing.T, ro *sql.DB, id int64) string {
	t.Helper()
	var d sql.NullString
	require.NoError(t, ro.QueryRow(`SELECT description FROM logbook WHERE id = ?`, id).Scan(&d))
	return d.String
}

// describe opens a transaction that sets a logbook's description, for the test to resolve.
func describe(t *testing.T, svc *Service, id int64, desc string) *sql.Tx {
	t.Helper()
	tx, cancel, err := svc.BeginTxContext(context.Background())
	require.NoError(t, err)
	t.Cleanup(cancel)
	_, err = tx.Exec(`UPDATE logbook SET description = ? WHERE id = ?`, desc, id)
	require.NoError(t, err)
	return tx
}

func TestLiveWrite_LW1_ACommitResolvesTheWrite(t *testing.T) {
	t.Run("a committed write moves once", func(t *testing.T) {
		svc, tr, ro := liveFileService(t)
		id := liveLogbook(t, svc)
		g := liveGenOf(t, tr)
		w := svc.ReserveLive()
		require.NoError(t, w.CommitTx(describe(t, svc, id, "after"), true))
		require.Equal(t, g+1, liveGenOf(t, tr), "a committed write moves the generation once")
		require.Equal(t, "after", describedAs(t, ro, id))
		w.End()
		w.RolledBack(errLiveInjected)
		require.Equal(t, g+1, liveGenOf(t, tr), "a resolved write is resolved once")
	})
	t.Run("a commit that wrote nothing moves nothing", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		g := liveGenOf(t, tr)
		w := svc.ReserveLive()
		tx, cancel, err := svc.BeginTxContext(context.Background())
		require.NoError(t, err)
		defer cancel()
		require.NoError(t, w.CommitTx(tx, false))
		require.Equal(t, g, liveGenOf(t, tr), "a change that does not happen moves nothing")
	})
	t.Run("a failed commit after a write moves once", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		q := seedMarkQsos(t, svc, "M0CMA")[0]
		g := liveGenOf(t, tr)
		w := svc.ReserveLive()
		tx, cancel, err := svc.BeginTxContext(context.Background())
		require.NoError(t, err)
		defer cancel()
		_, err = tx.Exec(`PRAGMA defer_foreign_keys = ON`)
		require.NoError(t, err)
		// Deferred: no error here; the violation is reported at COMMIT.
		_, err = tx.Exec(`UPDATE qso SET logbook_id = 987654321 WHERE id = ?`, q.ID)
		require.NoError(t, err)
		require.Error(t, w.CommitTx(tx, true), "the deferred violation fails the commit")
		_ = tx.Rollback()
		require.Equal(t, g+1, liveGenOf(t, tr), "a commit that returns an error may have taken effect, so it moves")
	})
}

func TestLiveWrite_LW2_TheOrderOfAWrite(t *testing.T) {
	svc, tr, ro := liveFileService(t)
	id := liveLogbook(t, svc)
	g := liveGenOf(t, tr)
	type seen struct {
		resolved bool
		gen      uint64
		desc     string
	}
	at := map[string]seen{}
	restore := svc.SetLiveHookForTest(func(stage string) {
		r := tr.Read()
		gen, ok := r.Generation()
		at[stage] = seen{resolved: ok, gen: gen, desc: describedAs(t, ro, id)}
	})
	defer restore()

	w := svc.ReserveLive()
	require.NoError(t, w.CommitTx(describe(t, svc, id, "after"), true))

	require.Equal(t, seen{resolved: true, gen: g}, at["reserve"], "before its place is reserved, a reading shows the generation from before it")
	require.False(t, at["commit"].resolved, "reserved and not yet resolved, a reading is unresolved")
	require.Empty(t, at["commit"].desc, "before COMMIT an independent reader does not see the write")
	require.False(t, at["committed"].resolved, "once the write is visible and not yet recorded, a reading is unresolved")
	require.Equal(t, "after", at["committed"].desc, "after COMMIT an independent reader sees the write")
	require.Equal(t, g+1, liveGenOf(t, tr), "once recorded, a reading shows the move")
}

func TestLiveWrite_LW3_RollbacksAndUnresolvedEnds(t *testing.T) {
	t.Run("a confirmed rollback moves nothing", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		id := liveLogbook(t, svc)
		g := liveGenOf(t, tr)
		w := svc.ReserveLive()
		require.NoError(t, describe(t, svc, id, "after").Rollback())
		w.RolledBack(nil)
		w.End()
		require.Equal(t, g, liveGenOf(t, tr), "a write rolled back moves nothing")
	})
	t.Run("an unverified rollback moves once", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		g := liveGenOf(t, tr)
		w := svc.ReserveLive()
		w.RolledBack(errLiveInjected)
		w.End()
		require.Equal(t, g+1, liveGenOf(t, tr), "a rollback that cannot be confirmed may have left the write, so it moves")
	})
	t.Run("a write that ends before its commit moves nothing", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		g := liveGenOf(t, tr)
		w := svc.ReserveLive()
		require.False(t, tr.Read().Resolved(), "a reserved write keeps the reading unresolved")
		w.End()
		require.Equal(t, g, liveGenOf(t, tr), "a write that never reached COMMIT moves nothing")
	})
	t.Run("a panic before COMMIT moves nothing", func(t *testing.T) {
		svc, tr, ro := liveFileService(t)
		id := liveLogbook(t, svc)
		g := liveGenOf(t, tr)
		restore := svc.SetLiveHookForTest(func(stage string) {
			if stage == "commit" {
				panic(errLiveInjected)
			}
		})
		defer restore()
		tx := describe(t, svc, id, "after")
		require.Panics(t, func() {
			w := svc.ReserveLive()
			defer w.End()
			_ = w.CommitTx(tx, true)
		})
		_ = tx.Rollback()
		require.Equal(t, g, liveGenOf(t, tr), "COMMIT was never reached, so nothing moved")
		require.Empty(t, describedAs(t, ro, id))
	})
	t.Run("a panic after COMMIT moves once", func(t *testing.T) {
		svc, tr, ro := liveFileService(t)
		id := liveLogbook(t, svc)
		g := liveGenOf(t, tr)
		restore := svc.SetLiveHookForTest(func(stage string) {
			if stage == "committed" {
				panic(errLiveInjected)
			}
		})
		defer restore()
		require.Panics(t, func() {
			w := svc.ReserveLive()
			defer w.End()
			_ = w.CommitTx(describe(t, svc, id, "after"), true)
		})
		require.Equal(t, g+1, liveGenOf(t, tr), "the write is visible, so the move is recorded")
		require.Equal(t, "after", describedAs(t, ro, id))
	})
}

func TestLiveWrite_LW4_WithNoTrackerNothingIsReported(t *testing.T) {
	svc, _ := testMigratedFileService(t)
	id := liveLogbook(t, svc)
	w := svc.ReserveLive()
	require.NoError(t, w.CommitTx(describe(t, svc, id, "after"), true))
	w.RolledBack(errLiveInjected)
	w.End()
}

// The email stamp edits contacts in its own transaction (codex-426), so it is a write of its own.
func TestLiveWrite_LW5_TheEmailStamp(t *testing.T) {
	stamp := func(t *testing.T, svc *Service, q types.Qso, revision int64) ([]int64, error) {
		t.Helper()
		return svc.MarkSessionEmailedAtRevisionWithContext(context.Background(),
			[]SessionEmailTarget{{ID: q.ID, Revision: revision}}, "20261230")
	}
	t.Run("a committed stamp moves once, in order", func(t *testing.T) {
		svc, tr, ro := liveFileService(t)
		q := seedMarkQsos(t, svc, "M0CMA")[0]
		g := liveGenOf(t, tr)
		status := func() string {
			var s sql.NullString
			require.NoError(t, ro.QueryRow(`SELECT json_extract(additional_data, '$.sm_fwrd_by_email_status') FROM qso WHERE id = ?`, q.ID).Scan(&s))
			return s.String
		}
		var atReserve, atCommit, atCommitted string
		var genAtReserve uint64
		var resolvedAtReserve, resolvedAtCommitted bool
		restore := svc.SetLiveHookForTest(func(stage string) {
			switch stage {
			case "reserve":
				atReserve = status()
				genAtReserve, resolvedAtReserve = tr.Read().Generation()
			case "commit":
				atCommit = status()
			case "committed":
				atCommitted, resolvedAtCommitted = status(), tr.Read().Resolved()
			}
		})
		defer restore()
		stamped, err := stamp(t, svc, q, q.Revision)
		require.NoError(t, err)
		require.Equal(t, []int64{q.ID}, stamped)
		require.True(t, resolvedAtReserve && genAtReserve == g && atReserve == "",
			"before its place is reserved, a reading shows the old generation and no stamp")
		require.Empty(t, atCommit, "before COMMIT an independent reader does not see the stamp")
		require.NotEmpty(t, atCommitted, "after COMMIT an independent reader sees the stamp")
		require.False(t, resolvedAtCommitted, "visible and not yet recorded, a reading is unresolved")
		require.Equal(t, g+1, liveGenOf(t, tr), "a committed stamp moves the generation once")
	})
	t.Run("a stamp of only stale targets moves nothing", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		q := seedMarkQsos(t, svc, "M0CMA")[0]
		g := liveGenOf(t, tr)
		stamped, err := stamp(t, svc, q, q.Revision+1)
		require.NoError(t, err)
		require.Empty(t, stamped)
		require.Equal(t, g, liveGenOf(t, tr), "a stamp that matched no row moves nothing")
	})
	t.Run("a statement fault with a confirmed rollback moves nothing", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		q := seedMarkQsos(t, svc, "M0CMA")[0]
		g := liveGenOf(t, tr)
		setMarkFault(t, func(context.Context, *sql.Tx) error { return errLiveInjected })
		_, err := stamp(t, svc, q, q.Revision)
		require.ErrorIs(t, err, errLiveInjected)
		require.Equal(t, g, liveGenOf(t, tr), "a confirmed rollback moves nothing")
	})
	t.Run("a failed commit moves once", func(t *testing.T) {
		svc, tr, _ := liveFileService(t)
		q := seedMarkQsos(t, svc, "M0CMA")[0]
		g := liveGenOf(t, tr)
		setMarkFault(t, func(ctx context.Context, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE qso SET logbook_id = 987654321 WHERE id = ?`, q.ID)
			return err
		})
		_, err := stamp(t, svc, q, q.Revision)
		require.ErrorIs(t, err, ErrSessionMarkUncertain)
		require.Equal(t, g+1, liveGenOf(t, tr), "an uncertain commit may have taken effect, so it moves")
	})
	t.Run("an unverified rollback moves once", func(t *testing.T) {
		svc, mock := rowsAffectedTestService(t)
		tr := livestate.New()
		svc.SetLiveState(tr)
		mock.ExpectBegin()
		mock.ExpectQuery("UPDATE qso").WillReturnError(errLiveInjected)
		mock.ExpectRollback().WillReturnError(stderr.New("rollback fault"))
		_, err := svc.MarkSessionEmailedAtRevisionWithContext(context.Background(),
			[]SessionEmailTarget{{ID: 1, Revision: 0}}, "20261230")
		require.ErrorIs(t, err, ErrSessionRollbackFailed)
		require.Equal(t, uint64(1), liveGenOf(t, tr), "a rollback that cannot be confirmed moves")
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("a failed begin moves nothing", func(t *testing.T) {
		svc, mock := rowsAffectedTestService(t)
		tr := livestate.New()
		svc.SetLiveState(tr)
		mock.ExpectBegin().WillReturnError(errLiveInjected)
		_, err := svc.MarkSessionEmailedAtRevisionWithContext(context.Background(),
			[]SessionEmailTarget{{ID: 1, Revision: 0}}, "20261230")
		require.ErrorIs(t, err, errLiveInjected)
		require.Equal(t, uint64(0), liveGenOf(t, tr), "a transaction that never began moves nothing")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// panicCommitConnector opens connections whose transactions panic inside the driver's COMMIT, so
// the panic happens after COMMIT is called and before it returns (codex-428).
type panicCommitConnector struct{}

var errCommitPanic = stderr.New("live-state test: the driver panicked inside COMMIT")

func (panicCommitConnector) Connect(context.Context) (driver.Conn, error) {
	return panicCommitConn{}, nil
}
func (panicCommitConnector) Driver() driver.Driver { return nil }

type panicCommitConn struct{}

func (panicCommitConn) Prepare(string) (driver.Stmt, error) { return nil, errLiveInjected }
func (panicCommitConn) Close() error                        { return nil }
func (panicCommitConn) Begin() (driver.Tx, error)           { return panicCommitTx{}, nil }

type panicCommitTx struct{}

func (panicCommitTx) Commit() error   { panic(errCommitPanic) }
func (panicCommitTx) Rollback() error { return nil }

// A panic inside COMMIT cannot be known not to have committed a transaction that wrote, so it
// moves once; one that wrote nothing moves nothing.
func TestLiveWrite_LW6_APanicInsideTheDriversCommit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		wrote bool
		want  uint64
		why   string
	}{
		{"of a transaction that wrote moves once", true, 1, "COMMIT was called and may have committed"},
		{"of a transaction that wrote nothing moves nothing", false, 0, "nothing was written to commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sql.OpenDB(panicCommitConnector{})
			t.Cleanup(func() { _ = db.Close() })
			svc := &Service{}
			tr := livestate.New()
			svc.SetLiveState(tr)
			tx, err := db.Begin()
			require.NoError(t, err)
			require.PanicsWithValue(t, errCommitPanic, func() {
				w := svc.ReserveLive()
				defer w.End()
				_ = w.CommitTx(tx, tc.wrote)
			})
			require.Equal(t, tc.want, liveGenOf(t, tr), tc.why)
		})
	}
}
