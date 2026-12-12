package sqlite

import (
	"context"
	"reflect"
	"testing"
)

/*
   W-0029 part 9 (ADR 0100 §7): the verdict an FT8 Ignore asks for. Does the open
   session hold a qualifying contact with the held station? Qualifying is ADR
   0100's definition: a member of the open session, not deleted, with the CALL
   exactly, the BAND, and the MODE and SUBMODE (an absent submode read as empty).
   The read changes nothing.

   "The session" is the one the Session panel shows the app that operates FT8: the
   open session held by that app's lifetime (codex-334). Before the recovery answer
   the open session is still the earlier lifetime's, and the panel shows the
   question, not that session: its contacts do not count until Continue makes it
   this lifetime's.
*/

// logContact stores a contact with these fields through the logging step, so it
// joins the open session as a logged contact does. It returns the QSO's id.
func (b *sessBed) logContact(minutes int, call, band, mode, submode string) int64 {
	b.t.Helper()
	return b.logContactAs(lifeA, minutes, call, band, mode, submode)
}

// logContactAs is logContact by the lifetime holder ("" for none).
func (b *sessBed) logContactAs(holder string, minutes int, call, band, mode, submode string) int64 {
	b.t.Helper()
	ctx := context.Background()
	q := validTestQso(b.x, call, band, mode, "20261209", "0915")
	q.QsoDetails.Submode = submode
	tx, cancel, err := b.svc.BeginTxContext(ctx)
	if err != nil {
		b.t.Fatalf("begin: %v", err)
	}
	defer cancel()
	defer func() { _ = tx.Rollback() }()
	id, err := b.svc.InsertQsoTx(ctx, tx, q)
	if err != nil {
		b.t.Fatalf("insert %s: %v", call, err)
	}
	if _, _, err := b.logRest(ctx, tx, id, holder, minutes); err != nil {
		b.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		b.t.Fatalf("commit %s: %v", call, err)
	}
	return id
}

// holdsQso asks as lifeA, the lifetime that holds the bed's session.
func (b *sessBed) holdsQso(call, band, mode, submode string) bool {
	b.t.Helper()
	return b.holdsQsoAs(lifeA, call, band, mode, submode)
}

func (b *sessBed) holdsQsoAs(lifetime, call, band, mode, submode string) bool {
	b.t.Helper()
	got, err := b.svc.OperatingSessionHoldsQsoWithContext(context.Background(), lifetime, call, band, mode, submode)
	if err != nil {
		b.t.Fatalf("read as %q whether the session holds %s %s %s/%s: %v", lifetime, call, band, mode, submode, err)
	}
	return got
}

// An exact member qualifies, FT8 and FT4 alike; a near match on any field does not.
func TestSessionHoldsQso_AnExactMemberQualifiesAndANearMatchDoesNot(t *testing.T) {
	b := newSessBed(t, true)
	b.open(lifeA, 0, SessionApplied)
	b.logContact(1, "JE1TRF", "10m", "FT8", "")
	b.logContact(2, "K1ABC", "10m", "MFSK", "FT4")
	before := b.records()

	for _, c := range []struct {
		call, band, mode, submode string
		want                      bool
	}{
		{"JE1TRF", "10m", "FT8", "", true},
		{"K1ABC", "10m", "MFSK", "FT4", true},
		{"JE1TRF", "12m", "FT8", "", false},     // another band
		{"JE1TRF", "10m", "MFSK", "FT4", false}, // FT4, not FT8
		{"JE1TRF", "10m", "FT8", "FT4", false},  // a submode the contact has not
		{"K1ABC", "10m", "MFSK", "", false},     // the submode left out
		{"K1ABC", "10m", "FT8", "", false},      // FT8, not FT4
		{"JE1TRF", "10m", "SSB", "", false},     // another mode
		{"JE1TR", "10m", "FT8", "", false},      // not the call exactly
		{"JE1TRF/P", "10m", "FT8", "", false},   // nor this
		{"W9XYZ", "10m", "FT8", "", false},      // nobody of the session
	} {
		if got := b.holdsQso(c.call, c.band, c.mode, c.submode); got != c.want {
			t.Errorf("holds %q %q %q/%q = %v; want %v", c.call, c.band, c.mode, c.submode, got, c.want)
		}
	}
	if after := b.records(); !reflect.DeepEqual(after, before) {
		t.Fatal("the read changed the session's record")
	}
}

// A deleted member does not count.
func TestSessionHoldsQso_ADeletedMemberDoesNotCount(t *testing.T) {
	b := newSessBed(t, true)
	b.open(lifeA, 0, SessionApplied)
	id := b.logContact(1, "JE1TRF", "10m", "FT8", "")
	if !b.holdsQso("JE1TRF", "10m", "FT8", "") {
		t.Fatal("fixture: the member qualifies before it is deleted")
	}
	execT(t, b.svc, `UPDATE qso SET deleted_at = datetime('now') WHERE id = ?`, id)

	if b.holdsQso("JE1TRF", "10m", "FT8", "") {
		t.Fatal("a deleted member qualifies; it must not")
	}
}

// Only the open session counts: New leaves a match out of scope, a contact in no
// session never counts, and Continue brings the match back into scope.
func TestSessionHoldsQso_OnlyTheOpenSessionCounts(t *testing.T) {
	b := newSessBed(t, true)
	st := b.open(lifeA, 0, SessionApplied)
	first := st.Open.ID
	b.logContact(1, "JE1TRF", "10m", "FT8", "")
	st = b.newSession(lifeA, st.Generation, 5, SessionApplied)

	if b.holdsQso("JE1TRF", "10m", "FT8", "") {
		t.Fatal("after New, the earlier session's contact qualifies; it must not")
	}
	imported := validTestQso(b.x, "W9XYZ", "10m", "FT8", "20261209", "0930")
	if _, err := b.svc.InsertQsoWithContext(context.Background(), imported); err != nil {
		t.Fatalf("a contact stored with no logging step: %v", err)
	}
	if b.holdsQso("W9XYZ", "10m", "FT8", "") {
		t.Fatal("a contact in no session qualifies; it must not")
	}

	b.continueSession(lifeA, st.Generation, first, 10, SessionApplied)
	if !b.holdsQso("JE1TRF", "10m", "FT8", "") {
		t.Fatal("after Continue, the continued session's contact does not qualify; it must")
	}
}

// With no session open there is no qualifying contact (O5).
func TestSessionHoldsQso_NoSessionOpenHoldsNone(t *testing.T) {
	b := newSessBed(t, true)
	st := b.open(lifeA, 0, SessionApplied)
	b.logContact(1, "JE1TRF", "10m", "FT8", "")
	b.exit(lifeA, st.Generation, true, 2, SessionApplied)

	if b.holdsQso("JE1TRF", "10m", "FT8", "") {
		t.Fatal("with no session open a contact qualifies; none may")
	}
}

// Only the session the asking lifetime holds counts (codex-334). A matching contact
// in an earlier lifetime's session does not count before the recovery answer;
// Continue makes it count; New leaves it out. A session nobody holds is nobody's.
func TestSessionHoldsQso_OnlyTheSessionTheLifetimeHoldsCounts(t *testing.T) {
	t.Run("before the recovery answer, then Continue", func(t *testing.T) {
		b := newSessBed(t, true)
		b.open(lifeA, 0, SessionApplied)
		b.logContact(1, "JE1TRF", "10m", "FT8", "")
		if !b.holdsQsoAs(lifeA, "JE1TRF", "10m", "FT8", "") {
			t.Fatal("fixture: the contact qualifies for the lifetime that holds the session")
		}
		st := b.open(lifeB, 5, SessionRecoveryPending)
		before := b.records()

		if b.holdsQsoAs(lifeB, "JE1TRF", "10m", "FT8", "") {
			t.Fatal("before the recovery answer the earlier lifetime's contact qualifies; it must not")
		}
		if b.holdsQsoAs("", "JE1TRF", "10m", "FT8", "") {
			t.Fatal("asked for no lifetime, a contact qualifies; none may")
		}
		if after := b.records(); !reflect.DeepEqual(after, before) {
			t.Fatal("the read changed the session's record")
		}

		b.continueSession(lifeB, st.Generation, st.Open.ID, 6, SessionApplied)
		if !b.holdsQsoAs(lifeB, "JE1TRF", "10m", "FT8", "") {
			t.Fatal("after Continue the continued session's contact does not qualify; it must")
		}
		if b.holdsQsoAs(lifeA, "JE1TRF", "10m", "FT8", "") {
			t.Fatal("after Continue the earlier lifetime still holds the session; it must not")
		}
	})
	t.Run("New", func(t *testing.T) {
		b := newSessBed(t, true)
		b.open(lifeA, 0, SessionApplied)
		b.logContact(1, "JE1TRF", "10m", "FT8", "")
		st := b.open(lifeB, 5, SessionRecoveryPending)
		b.newSession(lifeB, st.Generation, 6, SessionApplied)
		if b.holdsQsoAs(lifeB, "JE1TRF", "10m", "FT8", "") {
			t.Fatal("after New the earlier session's contact qualifies; it must not")
		}
	})
	t.Run("a session nobody holds", func(t *testing.T) {
		b := newSessBed(t, true)
		b.logContactAs("", 1, "JE1TRF", "10m", "FT8", "")
		if b.holdsQsoAs(lifeA, "JE1TRF", "10m", "FT8", "") {
			t.Fatal("a session opened by a contact with no app holds it for lifeA; it must not")
		}
		if b.holdsQsoAs("", "JE1TRF", "10m", "FT8", "") {
			t.Fatal("an empty holder is nobody: asked for no lifetime, a contact qualifies")
		}
	})
}
