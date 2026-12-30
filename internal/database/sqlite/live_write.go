package sqlite

import (
	"database/sql"

	"github.com/ColonelBlimp/station-manager/internal/livestate"
)

// SetLiveState sets the tracker that a write which changes the archive reports to (W-0033 slice 2,
// step 3, group 3). The daemon sets its one tracker in registerLifecycle; with none set, nothing
// is reported, as for the CLI and most tests.
func (s *Service) SetLiveState(t *livestate.Tracker) { s.live.Store(t) }

// SetLiveHookForTest installs a hook that a write calls at each stage of its place in the
// live-state order: "reserve" (before the reservation), "commit" (reserved, before COMMIT) and
// "committed" (after COMMIT returns, before the tracker records the move). It is for tests only,
// nil in production, and returns the restore.
func (s *Service) SetLiveHookForTest(hook func(stage string)) (restore func()) {
	old := s.liveHook.Swap(&hook)
	return func() { s.liveHook.Store(old) }
}

// LiveWrite is one archive write's place in the live-state order (W-0033 slice 2, step 3, group
// 3). It is reserved before the write's transaction begins and resolved once: as a move when the
// write may have taken effect, as an abandon only when it is known not to have. A commit that
// returns, with or without an error, may have taken effect (the Operator's ruling of 2026-12-30,
// Q2); a confirmed rollback did not, an unverified one may have. With no tracker set it reports
// nothing. Its methods are safe on a write already resolved, so End can always be deferred.
type LiveWrite struct {
	change     *livestate.Change
	hook       func(stage string)
	committing bool // COMMIT of a transaction that wrote has been called
	resolved   bool
}

// ReserveLive takes a write's place before its transaction begins. Defer End on the result.
func (s *Service) ReserveLive() *LiveWrite {
	w := &LiveWrite{}
	if h := s.liveHook.Load(); h != nil {
		w.hook = *h
	}
	w.at("reserve")
	if t := s.live.Load(); t != nil {
		w.change = t.Reserve()
	}
	return w
}

// CommitTx commits tx and resolves the write. One that wrote moves, whatever COMMIT returns,
// since a failed COMMIT may still have taken effect; one that wrote nothing (a stamp that matched
// no row, a request answered from what was already there) abandons. The move is recorded as soon
// as COMMIT returns, so a reading between the two is unresolved, never stale.
func (w *LiveWrite) CommitTx(tx *sql.Tx, wrote bool) error {
	w.at("commit")
	w.committing = wrote
	err := tx.Commit()
	w.at("committed")
	if wrote {
		w.move()
	} else {
		w.abandon()
	}
	return err
}

// RolledBack resolves the write after its transaction was rolled back: rbErr nil is a confirmed
// rollback, which abandons; any other is unverified, and the write may then have held, so it
// moves.
func (w *LiveWrite) RolledBack(rbErr error) {
	if rbErr != nil {
		w.move()
		return
	}
	w.abandon()
}

// End resolves a write no other call resolved: a return before COMMIT, or a panic. A panic inside
// COMMIT of a transaction that wrote cannot be known not to have committed, so it moves; anything
// earlier never reached COMMIT, and SQLite makes nothing visible without one, so it abandons.
func (w *LiveWrite) End() {
	if w.committing {
		w.move()
		return
	}
	w.abandon()
}

func (w *LiveWrite) at(stage string) {
	if w.hook != nil {
		w.hook(stage)
	}
}

func (w *LiveWrite) move() {
	if w.resolved {
		return
	}
	w.resolved = true
	if w.change != nil {
		w.change.Commit(nil)
	}
}

func (w *LiveWrite) abandon() {
	if w.resolved {
		return
	}
	w.resolved = true
	if w.change != nil {
		w.change.Abandon()
	}
}
