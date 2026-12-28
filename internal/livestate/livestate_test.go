package livestate

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// The step 2 tests of W-0033 slice 2 (the approved step 2 design; criteria 3 and 6).

func generation(t *testing.T, what string, r Reading) uint64 {
	t.Helper()
	g, ok := r.Generation()
	if !ok {
		t.Fatalf("%s: unresolved; want a resolved reading", what)
	}
	return g
}

func unresolved(t *testing.T, what string, r Reading) {
	t.Helper()
	if g, ok := r.Generation(); ok || r.Resolved() {
		t.Fatalf("%s: resolved at generation %d; want unresolved, with no generation", what, g)
	} else if g != 0 {
		t.Fatalf("%s: unresolved, yet it carries generation %d; want none", what, g)
	}
}

func mustPanic(t *testing.T, what, want string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		r := recover()
		if r == nil {
			t.Fatalf("%s did not panic", what)
		}
		if msg, _ := r.(string); !strings.Contains(msg, want) {
			t.Fatalf("%s panicked with %v; want %q", what, r, want)
		}
	}()
	f()
}

// A committed reservation: readings while it is held are unresolved; afterwards the generation is
// one more and the state carries the change, in the same reading.
func TestTracker_ACommittedReservation(t *testing.T) {
	tr := New()
	g0 := generation(t, "the first reading", tr.Read())
	c := tr.Reserve()
	unresolved(t, "while the change is reserved", tr.Read())
	c.Commit(func(s *State) { s.AppHeld = true })
	r := tr.Read()
	if g := generation(t, "after the commit", r); g != g0+1 || !r.State.AppHeld {
		t.Fatalf("after the commit: generation %d, app held %v; want %d and true in one reading", g, r.State.AppHeld, g0+1)
	}
}

// An abandoned reservation: unresolved while held; afterwards generation and state as before.
func TestTracker_AnAbandonedReservation(t *testing.T) {
	tr := New()
	before := tr.Read()
	g0 := generation(t, "the first reading", before)
	c := tr.Reserve()
	unresolved(t, "while the change is reserved", tr.Read())
	c.Abandon()
	after := tr.Read()
	if g := generation(t, "after the abandon", after); g != g0 || after.State != before.State {
		t.Fatalf("after the abandon: generation %d, state %+v; want %d and %+v", g, after.State, g0, before.State)
	}
}

// The overlap (codex-402, codex-404): A reserves; B reserves and commits; a reading is unresolved,
// with no generation; A is abandoned; the next reading has moved once, for B, with B's state only.
func TestTracker_AnOverlapWithTheFirstAbandoned(t *testing.T) {
	tr := New()
	g0 := generation(t, "the first reading", tr.Read())
	a := tr.Reserve()
	b := tr.Reserve()
	b.Commit(func(s *State) { s.Keying = true })
	unresolved(t, "after B's commit, with A unresolved", tr.Read())
	a.Abandon()
	r := tr.Read()
	if g := generation(t, "after A's abandon", r); g != g0+1 {
		t.Fatalf("after A's abandon: generation %d; want %d, B's move alone", g, g0+1)
	}
	if want := (State{Keying: true}); r.State != want {
		t.Fatalf("after A's abandon: state %+v; want B's change alone, %+v", r.State, want)
	}
}

// Two commits that overlap (codex-406): A reserves; B commits a change to another field; A then
// commits. The final reading shows both changes and two moves, so A cannot overwrite B with a
// state saved when it reserved.
func TestTracker_TwoCommitsThatOverlap(t *testing.T) {
	tr := New()
	g0 := generation(t, "the first reading", tr.Read())
	a := tr.Reserve()
	tr.Reserve().Commit(func(s *State) { s.Keying = true })
	a.Commit(func(s *State) { s.Ft8Armed = true })
	r := tr.Read()
	if g := generation(t, "after both commits", r); g != g0+2 {
		t.Fatalf("after both commits: generation %d; want %d", g, g0+2)
	}
	if !r.State.Keying || !r.State.Ft8Armed {
		t.Fatalf("after both commits: state %+v; want both changes", r.State)
	}
}

// A move changes generation and state together; a settle changes the state alone.
func TestTracker_AMoveAndASettle(t *testing.T) {
	tr := New()
	g0 := generation(t, "the first reading", tr.Read())
	tr.Move(func(s *State) { s.Keying = true })
	r := tr.Read()
	if g := generation(t, "after the move", r); g != g0+1 || !r.State.Keying {
		t.Fatalf("after the move: generation %d, keying %v; want %d and true", g, r.State.Keying, g0+1)
	}
	tr.Settle(func(s *State) { s.Keying = false })
	r = tr.Read()
	if g := generation(t, "after the settle", r); g != g0+1 || r.State.Keying {
		t.Fatalf("after the settle: generation %d, keying %v; want %d and false", g, r.State.Keying, g0+1)
	}
}

// Work started moves the generation and counts one of its kind; its release settles the count,
// moving nothing; two of one kind are counted apart.
func TestTracker_WorkIsCountedByKind(t *testing.T) {
	tr := New()
	g0 := generation(t, "the first reading", tr.Read())
	first := tr.Start(WorkReconcile)
	second := tr.Start(WorkReconcile)
	r := tr.Read()
	if g := generation(t, "with two passes started", r); g != g0+2 || r.State.Work[WorkReconcile] != 2 {
		t.Fatalf("with two passes started: generation %d, %d in flight; want %d and 2", g, r.State.Work[WorkReconcile], g0+2)
	}
	first()
	r = tr.Read()
	if g := generation(t, "with one released", r); g != g0+2 || r.State.Work[WorkReconcile] != 1 {
		t.Fatalf("with one released: generation %d, %d in flight; want %d and 1", g, r.State.Work[WorkReconcile], g0+2)
	}
	second()
	if r = tr.Read(); r.State.Work[WorkReconcile] != 0 {
		t.Fatalf("with both released: %d in flight; want 0", r.State.Work[WorkReconcile])
	}
}

// A second release, commit or abandon is a bug, and panics.
func TestTracker_ResolvingTwicePanics(t *testing.T) {
	tr := New()
	committed := tr.Reserve()
	committed.Commit(nil)
	mustPanic(t, "a second commit", "resolved twice", func() { committed.Commit(nil) })
	mustPanic(t, "an abandon after a commit", "resolved twice", committed.Abandon)
	abandoned := tr.Reserve()
	abandoned.Abandon()
	mustPanic(t, "a second abandon", "resolved twice", abandoned.Abandon)
	release := tr.Start(WorkUpload)
	release()
	mustPanic(t, "a second release", "released twice", release)
	generation(t, "after the refused second resolutions", tr.Read())
}

// A copy of a change shares its one resolution (the clean-room review of 8f700e43): abandoning a
// change and then a copy of it is a second resolution and panics, so another change still
// reserved keeps readings unresolved.
func TestTracker_ACopyOfAChangeSharesItsResolution(t *testing.T) {
	tr := New()
	a := tr.Reserve()
	duplicate := *a
	b := tr.Reserve()
	a.Abandon()
	mustPanic(t, "abandoning a copy of an abandoned change", "resolved twice", duplicate.Abandon)
	unresolved(t, "with B still reserved", tr.Read())
	b.Abandon()
	generation(t, "after B's abandon", tr.Read())
}

// A change whose state edit panics changes nothing: a move neither moves nor edits; a commit
// leaves its reservation held, so readings stay unresolved, until its owner abandons it.
func TestTracker_APanickingChangeChangesNothing(t *testing.T) {
	tr := New()
	g0 := generation(t, "the first reading", tr.Read())
	half := func(s *State) {
		s.Keying = true
		panic("an owner's bug")
	}
	mustPanic(t, "a move whose edit panics", "an owner's bug", func() { tr.Move(half) })
	if r := tr.Read(); generation(t, "after the panicking move", r) != g0 || r.State != (State{}) {
		t.Fatalf("after the panicking move: %+v; want generation %d and nothing changed", r, g0)
	}
	c := tr.Reserve()
	mustPanic(t, "a commit whose edit panics", "an owner's bug", func() { c.Commit(half) })
	if r := tr.Read(); r.State != (State{}) {
		t.Fatalf("after the panicking commit: state %+v; want nothing changed", r.State)
	}
	unresolved(t, "after the panicking commit, before the abandon", tr.Read())
	c.Abandon()
	if r := tr.Read(); generation(t, "after the abandon", r) != g0 || r.State != (State{}) {
		t.Fatalf("after the abandon: %+v; want generation %d and nothing changed", r, g0)
	}
}

// A reader held after its load while a move and a settle complete: its reading is unchanged, and
// a fresh reading shows both (codex-405).
func TestTracker_AHeldReadingIsUnchanged(t *testing.T) {
	tr := New()
	held := tr.Read()
	g0 := generation(t, "the held reading", held)
	tr.Move(func(s *State) { s.Work[WorkUpload]++ })
	tr.Settle(func(s *State) { s.LossOpen = true })
	if g := generation(t, "the held reading, later", held); g != g0 || held.State != (State{}) {
		t.Fatalf("the held reading changed: generation %d, state %+v", g, held.State)
	}
	r := tr.Read()
	if g := generation(t, "a fresh reading", r); g != g0+1 || r.State.Work[WorkUpload] != 1 || !r.State.LossOpen {
		t.Fatalf("a fresh reading: generation %d, state %+v; want %d with both changes", g, r.State, g0+1)
	}
}

// A reading never takes the writers' lock, so a writer holding it, or stalled while holding it,
// delays no reader (criterion 6).
func TestTracker_AReadingDoesNotWaitForTheWriters(t *testing.T) {
	tr := New()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	answered := make(chan Reading, 1)
	go func() { answered <- tr.Read() }()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("a reading waited for the writers' lock")
	}
}

// Coherence under load: goroutines reserve, commit, abandon, move and settle while others read.
// Every move adds one to a count in the state, so in every resolved reading the generation equals
// that count; and no reader sees the generation go back. The readers have all read before the
// writers start, and between two batches of writes, with every reservation closed, a reading must
// be resolved at the known generation and count (codex-407): so the test cannot pass on its final
// reading alone.
func TestTracker_CoherenceUnderLoad(t *testing.T) {
	tr := New()
	count := func(s *State) { s.EvidenceSlots++ }
	const writers, readers, rounds = 8, 4, 2000
	stop := make(chan struct{})
	failures := make(chan string, readers)
	var started, reading sync.WaitGroup
	started.Add(readers)
	for range readers {
		reading.Go(func() {
			var last uint64
			first := true
			for {
				r := tr.Read()
				if first {
					started.Done()
					first = false
				}
				if g, ok := r.Generation(); ok {
					if g != uint64(r.State.EvidenceSlots) {
						failures <- "a resolved reading's generation does not match its state"
						return
					}
					if g < last {
						failures <- "a reader saw the generation go back"
						return
					}
					last = g
				}
				select {
				case <-stop:
					return
				default:
				}
			}
		})
	}
	started.Wait()
	// The readers are stopped and joined on every way out, a failed checkpoint included, so none
	// is left spinning after the test ends (the clean-room review of 5e882f89).
	stopReaders := sync.OnceFunc(func() {
		close(stop)
		reading.Wait()
	})
	defer stopReaders()
	batch := func() {
		var writing sync.WaitGroup
		for w := range writers {
			writing.Go(func() {
				for i := range rounds {
					switch (w + i) % 4 {
					case 0:
						tr.Move(count)
					case 1:
						tr.Reserve().Commit(count)
					case 2:
						tr.Reserve().Abandon()
					case 3:
						tr.Settle(func(s *State) { s.Keying = !s.Keying })
					}
				}
			})
		}
		writing.Wait()
	}
	perBatch := uint64(writers * rounds / 2)
	batch()
	if r := tr.Read(); generation(t, "between the batches", r) != perBatch || r.State.EvidenceSlots != int(perBatch) {
		g, _ := r.Generation()
		t.Fatalf("between the batches: generation %d, count %d; want %d for both", g, r.State.EvidenceSlots, perBatch)
	}
	batch()
	stopReaders()
	close(failures)
	for f := range failures {
		t.Fatal(f)
	}
	r := tr.Read()
	if g := generation(t, "the final reading", r); g != 2*perBatch || r.State.EvidenceSlots != int(2*perBatch) {
		t.Fatalf("the final reading: generation %d, count %d; want %d for both", g, r.State.EvidenceSlots, 2*perBatch)
	}
}
