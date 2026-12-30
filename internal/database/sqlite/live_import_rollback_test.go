package sqlite_test

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/ColonelBlimp/station-manager/internal/adif"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/forwarding"
	"github.com/ColonelBlimp/station-manager/internal/livestate"
	"github.com/ColonelBlimp/station-manager/internal/logging"
	"github.com/ColonelBlimp/station-manager/internal/qsoservice"
	"github.com/ColonelBlimp/station-manager/internal/types"
)

// W-0033 slice 2, step 3, group 3 (3a): a contact write whose rollback cannot be confirmed may
// have held, so it moves the generation once (the Operator's ruling of 2026-12-30 on Q2;
// codex-427). A genuine rollback failure needs a controllable driver, as in
// TestSubmitImportBatch_UncertainRollbackAbortsWithoutFallback, whose two sequences these are;
// the confirmed side is proven on a real database in qsoservice's TestLiveState_LQ3 and LQ5.
func TestLiveWrite_AnUnverifiedContactRollbackMovesOnce(t *testing.T) {
	cloud := types.ForwarderConfig{Name: "cloud", Type: "smcloud", Enabled: true, ActionFilter: []string{"insert"}}
	cases := []struct {
		name       string
		forwarders []types.ForwarderConfig
		trigger    error
		expect     func(mock sqlmock.Sqlmock)
	}{
		{
			name:    "the contact's insert fails",
			trigger: pt5InsertFault,
			expect: func(mock sqlmock.Sqlmock) {
				expectPreTx(mock)
				mock.ExpectBegin()
				mock.ExpectQuery("(?i)insert into .?qso").WillReturnError(pt5InsertFault)
				mock.ExpectRollback().WillReturnError(pt5RollbackFault)
			},
		},
		{
			name:       "after the contact's insert, the queue row's fails",
			forwarders: []types.ForwarderConfig{cloud},
			trigger:    pt5UploadFault,
			expect: func(mock sqlmock.Sqlmock) {
				expectPreTx(mock)
				mock.ExpectBegin()
				mock.ExpectQuery("(?i)insert into .?qso").WillReturnRows(qsoInsertReturning())
				mock.ExpectQuery("(?i)select exists").
					WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
				mock.ExpectExec("(?i)insert into .?qso_upload").WillReturnError(pt5UploadFault)
				mock.ExpectRollback().WillReturnError(pt5RollbackFault)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			hub := events.NewHub()
			t.Cleanup(hub.Close)

			dbSvc := sqlite.NewServiceWithDB(db)
			tr := livestate.New()
			dbSvc.SetLiveState(tr)
			var logbuf strings.Builder
			svc := &qsoservice.Service{DB: dbSvc, Logger: logging.NewForWriter(&logbuf), Config: newImportConfig(t, tc.forwarders...), Hub: hub}
			var routes []forwarding.BoundForwarder
			var forwardTo []string
			for _, fc := range tc.forwarders {
				routes = append(routes, forwarding.BoundForwarder{LogbookID: 1, Config: fc})
				forwardTo = append(forwardTo, fc.Name)
			}
			svc.SetDestinationRoutes(routes)
			tc.expect(mock)

			rec := adif.Record{
				ContactedStation: types.ContactedStation{Call: "K2BBB"},
				QsoDetails:       types.QsoDetails{Band: "20m", Mode: "SSB", Freq: "14.074", QsoDate: "20260101", TimeOn: "1300"},
				LoggingStation:   types.LoggingStation{StationCallsign: "G0XYZ"},
			}
			_, err = svc.SubmitImportBatch(context.Background(), 1, []adif.Record{rec}, forwardTo, 10, nil)
			require.ErrorIs(t, err, tc.trigger)
			require.ErrorIs(t, err, pt5RollbackFault)

			g, ok := tr.Read().Generation()
			require.True(t, ok, "the write is resolved: the reading is not left unresolved")
			require.Equal(t, uint64(1), g, "a rollback that cannot be confirmed may have left the write, so it moves once")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// panicOnWarning is a log sink that panics on the unverified-rollback warning and keeps the rest.
type panicOnWarning struct{ strings.Builder }

var errWarningSinkPanic = stderrors.New("live-state test: the log sink panicked on the warning")

func (w *panicOnWarning) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "write atomicity is unverified") {
		panic(errWarningSinkPanic)
	}
	return w.Builder.Write(p)
}

// The unverified rollback's move is recorded before its warning is logged, so a log sink that
// panics on the warning cannot lose it: the deferred End would otherwise abandon a write that
// may have held (codex-428).
func TestLiveWrite_AnUnverifiedRollbackMovesBeforeItsWarning(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	hub := events.NewHub()
	t.Cleanup(hub.Close)

	dbSvc := sqlite.NewServiceWithDB(db)
	tr := livestate.New()
	dbSvc.SetLiveState(tr)
	sink := &panicOnWarning{}
	svc := &qsoservice.Service{DB: dbSvc, Logger: logging.NewForWriter(sink), Config: newImportConfig(t), Hub: hub}
	svc.SetDestinationRoutes(nil)

	expectPreTx(mock)
	mock.ExpectBegin()
	mock.ExpectQuery("(?i)insert into .?qso").WillReturnError(pt5InsertFault)
	mock.ExpectRollback().WillReturnError(pt5RollbackFault)

	rec := adif.Record{
		ContactedStation: types.ContactedStation{Call: "K2BBB"},
		QsoDetails:       types.QsoDetails{Band: "20m", Mode: "SSB", Freq: "14.074", QsoDate: "20260101", TimeOn: "1300"},
		LoggingStation:   types.LoggingStation{StationCallsign: "G0XYZ"},
	}
	require.PanicsWithValue(t, errWarningSinkPanic, func() {
		_, _ = svc.SubmitImportBatch(context.Background(), 1, []adif.Record{rec}, nil, 10, nil)
	}, "the sink's panic reaches the caller, so the case proves the order")

	g, ok := tr.Read().Generation()
	require.True(t, ok, "the write is resolved: the reading is not left unresolved")
	require.Equal(t, uint64(1), g, "the unverified rollback's move is recorded before the warning that panicked")
	require.NoError(t, mock.ExpectationsWereMet())
}
