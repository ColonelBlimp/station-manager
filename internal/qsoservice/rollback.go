package qsoservice

import (
	"database/sql"

	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/database/txutil"
	"github.com/ColonelBlimp/station-manager/internal/errors"
)

// rollbackTx rolls tx back and CLASSIFIES the result, reusing txutil.Rollback so every
// transaction owner shares one policy (EH-6): a clean rollback and a benign
// sql.ErrTxDone (the tx already completed — after an in-flight insert failure that
// means the driver already rolled back) are CONFIRMED and return nil; any other
// rollback error is UNVERIFIED and is returned so the caller can decide.
//
// This package owns one-fails-all-fail for QSO writes — a QSO row and its upload-queue
// rows are atomic — so a rollback that itself fails is precisely the case where that
// promise may not have held, and these call sites are the only place that can observe
// it (Q6). An unverified rollback is warn-logged here (tagged with the triggering
// operation) and returned; the caller preserves the triggering error alongside it and
// must not take another mutation path on the same rows. A confirmed rollback is silent.
//
// live is the write's place in the live-state order, resolved here from the same
// classification (W-0033 slice 2, step 3, group 3): a confirmed rollback abandons it, an
// unverified one moves it, since the write may then have held. Resolving it here, not at each
// call site, leaves no site able to pass the wrong outcome. It is resolved as soon as the outcome
// is known, before the warning, so a log writer that panics cannot lose the move (codex-428).
func (s *Service) rollbackTx(tx *sql.Tx, op errors.Op, live *sqlite.LiveWrite) error {
	var rbErr error
	txutil.Rollback(tx, &rbErr) // nil on clean / benign sql.ErrTxDone; joins the cause otherwise
	live.RolledBack(rbErr)
	if rbErr != nil {
		s.Logger.WarnWith().
			Str("op", string(op)).
			Str("error", rbErr.Error()).
			Msg("transaction rollback failed after an error; write atomicity is unverified")
	}
	return rbErr
}
