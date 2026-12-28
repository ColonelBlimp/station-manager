// Package livestate holds what only the running daemon knows about whether the station is quiet
// (W-0033 slice 2; ADR 0105 decision 2 and its fourth amendment): a generation that moves on every
// change that makes the station not quiet, the current state, and the changes reserved but not yet
// resolved. It imports only the standard library, so any part of the daemon can report to it.
package livestate

import (
	"sync"
	"sync/atomic"
)

// ServiceName is the DI bean ID under which the daemon's one *Tracker is registered (via
// iocdi.RegisterInstance). It is made once for the process, not for each build of the daemon:
// the run identifier is the process's, so a second build must not start the generation again.
const ServiceName = "livestate"

// Work is a kind of work in flight (W-0033 slice 2, criteria 4 and 5).
type Work int

const (
	// WorkUpload is an upload claimed for sending, until it is finished or abandoned, its stamp
	// hook included when one runs.
	WorkUpload Work = iota
	// WorkReconcile is an SM Cloud reconcile pass.
	WorkReconcile
	// WorkAdoption is an SM Cloud adoption attempt.
	WorkAdoption
	// WorkArchive is an archive being created or activated.
	WorkArchive
	// WorkDefaultChange is a default-logbook change.
	WorkDefaultChange
	// WorkFirstSetup is first setup's completing save, from before its first write.
	WorkFirstSetup
	// WorkLogbookDelete is a logbook being deleted.
	WorkLogbookDelete

	numWork
)

// State is the current state of criterion 5. It holds no pointers, maps or slices, so a copy is
// a whole, independent value.
type State struct {
	AppHeld       bool         // an app lifetime admitted, or still held after a failed replacement
	Keying        bool         // tune or FT8 keying
	TxUncertain   bool         // uncertain TX
	Ft8Armed      bool         // FT8 armed, the presence grace included
	Work          [numWork]int // work in flight, by kind
	EvidenceSync  bool         // the saved evidence.sync
	EvidenceSlots int          // slots accepted and not yet written or counted as loss
	LossOpen      bool         // a loss interval open in memory
}

// Reading is one answer: a generation and a state from one instant, or, while any change is
// reserved, an unresolved answer with no generation.
type Reading struct {
	generation uint64
	resolved   bool
	// State is the state at the instant of the reading. In an unresolved reading it is
	// diagnostic only.
	State State
}

// Generation gives the reading's generation, and 0 and false for an unresolved reading, which
// carries none.
func (r Reading) Generation() (uint64, bool) {
	return r.generation, r.resolved
}

// Resolved reports whether no change was reserved at the instant of the reading.
func (r Reading) Resolved() bool { return r.resolved }

// published is one immutable snapshot, stored whole. A new one is stored on every transition and
// never changed after.
type published struct {
	gen      uint64
	reserved int
	state    State
}

// Tracker is the station's live state. Writers are ordered by a mutex; each transition publishes a
// fresh snapshot through an atomic pointer, and a reading is one load of it. A reading therefore
// never waits for a writer, and its generation and state come from one snapshot (W-0033 slice 2,
// criteria 3 and 6). The changes a writer applies are pure edits of the state: no I/O and no call
// back into another part of the daemon happens under the writers' lock.
type Tracker struct {
	mu       sync.Mutex // orders the writers; a reading never takes it
	gen      uint64     // guarded by mu
	reserved int        // guarded by mu: changes reserved and not yet resolved
	state    State      // guarded by mu
	reading  atomic.Pointer[published]
}

// New returns a tracker at generation 0, with nothing in flight.
func New() *Tracker {
	t := &Tracker{}
	t.publishLocked()
	return t
}

// Read gives the latest reading. It is one atomic load and never waits. While any change is
// reserved the reading is unresolved: it gives no generation, its state is diagnostic only, and it
// is no proof that the station is quiet (W-0033 slice 2, question 7).
func (t *Tracker) Read() Reading {
	p := t.reading.Load()
	if p.reserved > 0 {
		return Reading{State: p.state}
	}
	return Reading{generation: p.gen, resolved: true, State: p.state}
}

// publishLocked stores a fresh snapshot of the writers' copy. The caller holds mu.
func (t *Tracker) publishLocked() {
	t.reading.Store(&published{gen: t.gen, reserved: t.reserved, state: t.state})
}

// appliedLocked gives the state with apply's change made to a copy of the current one, so that a
// change applied under the lock always starts from every change committed before it, and a panic
// in apply changes nothing. The caller holds mu.
func (t *Tracker) appliedLocked(apply func(*State)) State {
	next := t.state
	if apply != nil {
		apply(&next)
	}
	return next
}

// Change is a change whose place is reserved. It is resolved exactly once, by Commit or Abandon;
// a second resolution is a bug and panics. A change never resolved keeps every reading unresolved,
// so a missed release refuses a backup and never passes one. Its copies share its one reservation,
// so resolving a change and then a copy of it is a second resolution too (the clean-room review of
// 8f700e43).
type Change struct {
	r *reservation
}

// reservation is the one record behind a change and all its copies.
type reservation struct {
	t        *Tracker
	resolved bool // guarded by t.mu
}

// Reserve takes a change's place before the change is admitted, and publishes the unresolved
// snapshot before it returns. A change whose effect reaches a file reserves before its
// transaction begins and commits after the transaction commits.
func (t *Tracker) Reserve() *Change {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.reserved++
	t.publishLocked()
	return &Change{r: &reservation{t: t}}
}

// Commit records that the change happened: it moves the generation by one, applies apply's change
// to the state (nil for none) and releases the reservation, in one snapshot.
func (c *Change) Commit(apply func(*State)) {
	t := c.r.t
	t.mu.Lock()
	defer t.mu.Unlock()
	next := t.appliedLocked(apply)
	c.resolveLocked()
	t.gen++
	t.state = next
	t.publishLocked()
}

// Abandon records that the change did not happen: it releases the reservation, moving nothing and
// changing nothing.
func (c *Change) Abandon() {
	t := c.r.t
	t.mu.Lock()
	defer t.mu.Unlock()
	c.resolveLocked()
	t.publishLocked()
}

// resolveLocked releases the reservation once. The caller holds the tracker's mu.
func (c *Change) resolveLocked() {
	if c.r.resolved {
		panic("livestate: a change was resolved twice")
	}
	c.r.resolved = true
	c.r.t.reserved--
}

// Move records a change seen only through the state (keying begun, FT8 armed): a reservation and
// a commit in one snapshot, made when the change's owner admits it, under the owner's own lock.
func (t *Tracker) Move(apply func(*State)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	next := t.appliedLocked(apply)
	t.gen++
	t.state = next
	t.publishLocked()
}

// Settle changes the state without moving the generation: an app's exit, a disarm, keying ended,
// work finished (W-0033 slice 2, criterion 4: nothing else moves it).
func (t *Tracker) Settle(apply func(*State)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state = t.appliedLocked(apply)
	t.publishLocked()
}

// Start records work of one kind beginning: a move that counts one more of that kind. It returns
// the release that settles the count when the work ends, finished or abandoned; a second release
// is a bug and panics.
func (t *Tracker) Start(kind Work) (release func()) {
	t.Move(func(s *State) { s.Work[kind]++ })
	var released atomic.Bool
	return func() {
		if released.Swap(true) {
			panic("livestate: work was released twice")
		}
		t.Settle(func(s *State) { s.Work[kind]-- })
	}
}
