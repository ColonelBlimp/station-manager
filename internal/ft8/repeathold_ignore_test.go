package ft8

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	goft8 "github.com/ColonelBlimp/go-ft8/ft8"
	"github.com/stretchr/testify/require"

	"github.com/ColonelBlimp/station-manager/internal/logging"
)

/*
	THE REPEAT HOLD AFTER IGNORE (W-0029 part 9; ADR 0100 §7; inbox item 2).

	JE1TRF, last worked months before on 12 m FT8, was held in a pile-up, Ignored,
	held again after a new Call CQ, Ignored again, and then skipped six times as
	declined. The ruling (2026-11-06, scoped by ADR 0100 §7): after Ignore, a held
	station with no contact on that band and mode in the session the Session panel
	shows is answered directly, without a hold, if it calls again in the run. One
	with such a contact stays out of the run, as before. The daemon decides.

	The first hold is unchanged: it still asks the whole logbook (repeathold_test.go).
	Ignore names the run and the hold it was pressed on; anything else is stale and
	changes nothing. The bypass is used only when the run itself picks the station,
	is rechecked then, is spent by its contact's commit, and ends with the run.
*/

// sessionView is the injected session read: "does the open operating session hold
// a qualifying QSO with this call, band, ADIF mode and submode?" It answers yes for
// the calls in holds, fails with err when set, and records what it was asked.
type sessionView struct {
	holds map[string]bool
	err   error
	asked []sessionQuery
}

type sessionQuery struct{ call, band, mode, submode string }

func withSession(s *Sequencer) *sessionView {
	v := &sessionView{holds: map[string]bool{}}
	s.sessionQso = func(_ context.Context, call, band, mode, submode string) (bool, error) {
		v.asked = append(v.asked, sessionQuery{call, band, mode, submode})
		if v.err != nil {
			return false, v.err
		}
		return v.holds[call], nil
	}
	return v
}

// ignoreOf is the Ignore the page sends for the hold a frame shows.
func ignoreOf(t *testing.T, st QsoStatus) HoldIgnore {
	t.Helper()
	require.NotNil(t, st.Held, "fixture: the frame must show a hold")
	require.NotEmpty(t, st.RunID, "fixture: a hold stands only in a live run")
	return HoldIgnore{
		RunID: st.RunID, HoldID: st.Held.HoldID,
		Call: st.Held.Call, Band: st.Held.Band, Mode: st.Held.Mode, Submode: st.Held.Submode,
	}
}

// pressIgnore is the operator's Ignore on the hold the frame shows, pressed a
// moment after the slot that last heard the held station: inside the hold's bound.
// With no hold standing the moment does not matter, and the epoch serves.
func pressIgnore(s *Sequencer, ign HoldIgnore) (IgnoreOutcome, error) {
	s.mu.Lock()
	at := time.Unix(0, 0).UTC()
	if h := s.repeatHold; h != nil {
		at = h.lastHeard.Add(time.Second)
	}
	s.mu.Unlock()
	return s.IgnoreHold(ign, clockAt(at))
}

// clockAt is a clock that reads at.
func clockAt(at time.Time) func() time.Time { return func() time.Time { return at } }

// frameCount is how many frames the run has published.
func frameCount(r *seqRecorder) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.statuses)
}

// contactCall is the active contact's partner, "" when there is none, so a check of
// it fails with a message instead of a nil dereference.
func contactCall(s *Sequencer) string {
	if s.caller == nil {
		return ""
	}
	return s.caller.TheirCall
}

// staleAfter is the first even slot at which a hold last heard at sec has expired.
func staleAfter(sec int64) int64 {
	late := sec + int64(cqAnswererStaleAfter/time.Second) + 30
	return late - late%30
}

// heldCq starts a Call-CQ run (10 m FT8) in which JE1TRF, worked before, calls and
// is held at their slot 30.
func heldCq(t *testing.T, r *seqRecorder, s *Sequencer, others ...string) {
	t.Helper()
	workedOnly(s, append([]string{"JE1TRF"}, others...)...)
	startCq(t, s)
	driveTheir(s, 30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Nil(t, s.caller, "fixture: a worked station is held, not answered")
	require.NotNil(t, r.lastStatus().Held, "fixture: JE1TRF is held")
}

// A2 — the held frame names the hold. Two holds of one run never share a name, even
// of the same station.
func TestHoldIgnore_TheHeldFrameNamesTheHold(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	heldCq(t, r, s)
	first := r.lastStatus()
	require.Positive(t, first.Held.HoldID, "the hold has an identity")
	require.NotEmpty(t, first.RunID, "beside the frame's run")

	late := staleAfter(30)
	driveTheir(s, late, nil)
	require.Nil(t, r.lastStatus().Held, "fixture: the hold expired unheard")
	driveTheir(s, late+30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	again := r.lastStatus()
	require.NotNil(t, again.Held)
	require.Equal(t, "JE1TRF", again.Held.Call)
	require.NotEqual(t, first.Held.HoldID, again.Held.HoldID,
		"the same station held again is a different hold")
	require.Equal(t, first.RunID, again.RunID, "fixture: one run")
}

// A3 — an Ignore is applied only to the hold it names, in the run it names. Each
// refusal is ErrHoldStale and changes nothing: the standing hold, if any, keeps its
// identity, nobody is declined or let back, and the session is not even asked.
func TestHoldIgnore_AnIgnoreThatNamesAnotherHoldIsRefused(t *testing.T) {
	cases := []struct {
		name   string
		mangle func(*HoldIgnore)
	}{
		{"another run", func(i *HoldIgnore) { i.RunID = "01900000-0000-7000-8000-000000000000" }},
		{"another hold", func(i *HoldIgnore) { i.HoldID++ }},
		{"another call", func(i *HoldIgnore) { i.Call = "JE1TRG" }},
		{"another band", func(i *HoldIgnore) { i.Band = "12m" }},
		{"another mode", func(i *HoldIgnore) { i.Mode = "MFSK" }},
		{"another submode", func(i *HoldIgnore) { i.Submode = "FT4" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &seqRecorder{}
			s := newTestSeq(r)
			v := withSession(s)
			heldCq(t, r, s)
			standing := r.lastStatus()
			ign := ignoreOf(t, standing)
			c.mangle(&ign)

			_, err := pressIgnore(s, ign)

			require.ErrorIs(t, err, ErrHoldStale)
			require.Empty(t, v.asked, "a refused Ignore decides nothing")
			after := s.statusForTest()
			require.NotNil(t, after.Held, "the standing hold still stands")
			require.Equal(t, standing.Held.HoldID, after.Held.HoldID)
			// Neither declined nor let back: the station is still held when it calls.
			driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
			require.Nil(t, s.caller, "not let back")
			require.NotNil(t, r.lastStatus().Held, "not declined: still held")
			require.Equal(t, standing.Held.HoldID, r.lastStatus().Held.HoldID)
		})
	}
}

// A3 — each way a hold stops standing makes its Ignore stale.
func TestHoldIgnore_AnIgnoreAfterItsHoldEndedIsRefused(t *testing.T) {
	t.Run("the run ended", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s)
		ign := ignoreOf(t, r.lastStatus())
		s.Abandon()
		_, err := pressIgnore(s, ign)
		require.ErrorIs(t, err, ErrHoldStale)

		// A later run holding the same station is not the hold that was named.
		startCq(t, s)
		driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
		standing := r.lastStatus()
		require.NotNil(t, standing.Held, "fixture: held again in the new run")
		_, err = pressIgnore(s, ign)
		require.ErrorIs(t, err, ErrHoldStale)
		require.Equal(t, standing.Held.HoldID, s.statusForTest().Held.HoldID)
	})
	t.Run("the station went unheard", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s)
		ign := ignoreOf(t, r.lastStatus())
		driveTheir(s, staleAfter(30), nil)
		require.Nil(t, r.lastStatus().Held, "fixture: expired")
		_, err := pressIgnore(s, ign)
		require.ErrorIs(t, err, ErrHoldStale)
	})
	t.Run("a contact committed", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s)
		ign := ignoreOf(t, r.lastStatus())
		driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV DL9UW JO41", -8)})
		require.Equal(t, "DL9UW", contactCall(s), "fixture: another contact commits")
		_, err := pressIgnore(s, ign)
		require.ErrorIs(t, err, ErrHoldStale)
		require.Equal(t, "DL9UW", contactCall(s), "the contact is untouched")
		require.False(t, s.statusForTest().NextArmed, "and not armed to park")
	})
	t.Run("another station's hold replaced it", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s, "W8REP")
		ign := ignoreOf(t, r.lastStatus())
		late := staleAfter(30)
		driveTheir(s, late, []goft8.DecodedMessage{dm("7Q5MLV W8REP EM13", -9)})
		standing := r.lastStatus()
		require.Equal(t, "W8REP", standing.Held.Call, "fixture: W8REP holds now")
		_, err := pressIgnore(s, ign)
		require.ErrorIs(t, err, ErrHoldStale)
		require.Equal(t, standing.Held.HoldID, s.statusForTest().Held.HoldID)
		ign.Call = "W8REP" // W8REP's call on JE1TRF's hold
		_, err = pressIgnore(s, ign)
		require.ErrorIs(t, err, ErrHoldStale)
	})
}

// A3 (codex-325) — the hold's identity is proved apart from the station's: the same
// station held twice in one run is two holds, and the first one's Ignore, replayed,
// cannot act on the second.
func TestHoldIgnore_TheSameStationHeldAgainIsAnotherHold(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	heldCq(t, r, s)
	first := ignoreOf(t, r.lastStatus())
	late := staleAfter(30)
	driveTheir(s, late, nil)
	driveTheir(s, late+30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	second := ignoreOf(t, r.lastStatus())
	require.Equal(t, first.Call, second.Call, "fixture: the same station")

	_, err := pressIgnore(s, first)
	require.ErrorIs(t, err, ErrHoldStale)
	require.NotNil(t, s.statusForTest().Held, "the second hold still stands")

	out, err := pressIgnore(s, second)
	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out)
}

// A3 — an Ignore that was applied, sent again during a contact, is refused, and does
// not touch the contact: not parked, and an armed Next stays armed. Nor does a
// stale Ignore arm one.
func TestHoldIgnore_AReplayedIgnoreCannotTouchAContact(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	heldCq(t, r, s)
	ign := ignoreOf(t, r.lastStatus())
	_, err := pressIgnore(s, ign)
	require.NoError(t, err)
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV DL9UW JO41", -8)})
	require.Equal(t, "DL9UW", contactCall(s), "fixture: a contact is active")

	_, err = pressIgnore(s, ign)
	require.ErrorIs(t, err, ErrHoldStale)
	require.False(t, s.statusForTest().NextArmed, "a replay arms nothing")

	require.NoError(t, s.NextAnswerer())
	require.True(t, s.statusForTest().NextArmed, "fixture: Next armed")
	_, err = pressIgnore(s, ign)
	require.ErrorIs(t, err, ErrHoldStale)
	require.True(t, s.statusForTest().NextArmed, "the armed state is left as it was")
	require.Equal(t, "DL9UW", contactCall(s))
}

// A3 — /qso/next keeps its own meaning: it does not touch a hold. The old Ignore
// (Next with nothing named) while a hold stands declines nothing.
func TestHoldIgnore_NextDoesNotTouchAHold(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	v := withSession(s)
	heldCq(t, r, s)
	standing := r.lastStatus()

	require.ErrorIs(t, s.NextAnswerer(), ErrNoAnswerer, "a CQ run with no contact has nothing to park")

	require.Empty(t, v.asked)
	require.NotNil(t, s.statusForTest().Held, "the hold still stands")
	require.Equal(t, standing.Held.HoldID, s.statusForTest().Held.HoldID)
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Nil(t, s.caller)
	require.NotNil(t, r.lastStatus().Held, "not declined: still held when it calls")
}

// A4, D — the session holds a qualifying contact: declined for the rest of the run,
// as before. The session is asked the hold's own call, band, mode and submode, and
// the verdict and its basis are logged.
func TestHoldIgnore_AStationInTheSessionIsDeclinedForTheRun(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	v := withSession(s)
	v.holds["JE1TRF"] = true
	heldCq(t, r, s)
	ign := ignoreOf(t, r.lastStatus())

	out, err := pressIgnore(s, ign)

	require.NoError(t, err)
	require.Equal(t, IgnoreDeclined, out)
	require.Equal(t, []sessionQuery{{"JE1TRF", "10m", "FT8", ""}}, v.asked)
	require.Nil(t, r.lastStatus().Held, "the hold ends, published at once")
	before := len(r.sentMsgs())
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Nil(t, s.caller, "declined: not answered")
	require.Nil(t, r.lastStatus().Held, "and not held again")
	require.Len(t, r.sentMsgs(), before+1, "fixture: one transmission this slot")
	require.Equal(t, "CQ 7Q5MLV KH78", lastSent(r), "only the CQ goes out")
	driveTheir(s, 90, []goft8.DecodedMessage{
		dm("7Q5MLV JE1TRF PM95", -12),
		dm("7Q5MLV DL9UW JO41", -8),
	})
	require.Equal(t, "DL9UW", contactCall(s), "the run works the others")

	rec, ok := sink.record(t, "ft8 seq: Ignore decided")
	require.True(t, ok, "the verdict is logged")
	require.Equal(t, "JE1TRF", rec["call"])
	require.Equal(t, "10m", rec["band"])
	require.Equal(t, "FT8", rec["mode"])
	require.Equal(t, ign.RunID, rec["run_id"])
	require.EqualValues(t, ign.HoldID, rec["hold_id"])
	require.Equal(t, "declined", rec["outcome"])
	require.Equal(t, "in_session", rec["basis"])
}

// A4, A5, B1, B6, D — no qualifying contact (no session open reads the same): the
// station is let back. Its next call is answered directly, with no hold, as an
// explicit repeat; that permission is its contact's alone.
func TestHoldIgnore_AStationNotInTheSessionIsAnsweredWhenItCallsAgain(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	withSession(s)
	heldCq(t, r, s)
	ign := ignoreOf(t, r.lastStatus())

	out, err := pressIgnore(s, ign)

	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out)
	require.Nil(t, r.lastStatus().Held, "the hold ends, published at once")
	rec, ok := sink.record(t, "ft8 seq: Ignore decided")
	require.True(t, ok)
	require.Equal(t, "bypassed", rec["outcome"])
	require.Equal(t, "not_in_session", rec["basis"])

	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.NotNil(t, s.caller, "answered directly")
	require.Equal(t, "JE1TRF", contactCall(s))
	require.Nil(t, r.lastStatus().Held, "without a hold")
	require.Equal(t, "JE1TRF 7Q5MLV -12", lastSent(r))
	used, ok := sink.record(t, "ft8 seq: bypass used")
	require.True(t, ok, "the bypass's use is logged")
	requireHoldFields(t, used, ign) // codex-334: the hold it came from
	require.Equal(t, "not_in_session", used["basis"])

	driveTheir(s, 90, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF R-10", -12)})
	require.Len(t, r.completed, 1)
	require.True(t, r.completed[0].AllowDuplicate, "the let-back contact is an explicit repeat")

	driveTheir(s, 120, []goft8.DecodedMessage{dm("7Q5MLV DL9UW JO41", -8)})
	driveTheir(s, 150, []goft8.DecodedMessage{dm("7Q5MLV DL9UW R-05", -8)})
	require.Len(t, r.completed, 2)
	require.False(t, r.completed[1].AllowDuplicate, "the next ordinary contact has no such permission")
}

// A6 (question 3) — a lookup that fails at the Ignore lets the station back, and
// the failure is logged.
func TestHoldIgnore_ALookupThatFailsLetsTheStationBack(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	v := withSession(s)
	v.err = errors.New("db away")
	heldCq(t, r, s)

	out, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))

	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out)
	rec, ok := sink.record(t, "ft8 seq: Ignore decided")
	require.True(t, ok)
	require.Equal(t, "lookup_failed", rec["basis"])
	require.Contains(t, rec["error"], "db away")
}

// B1 (codex-325) — the bypass waits its turn: a scan in which a stronger caller wins
// leaves it unspent, a contact in progress is not interrupted, and the station is
// answered directly on a later slot.
func TestHoldIgnore_TheBypassDoesNotJumpTheQueue(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	workedOnly(s, "JE1TRF")
	require.NoError(t, s.StartCallCq("7q5mlv", "kh78", 2700, 28.074, "auto_strongest", "", time.Unix(0, 0).UTC(), ""))
	driveTheir(s, 30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	_, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))
	require.NoError(t, err)

	driveTheir(s, 60, []goft8.DecodedMessage{
		dm("7Q5MLV JE1TRF PM95", -12),
		dm("7Q5MLV DL9UW JO41", -3), // stronger
	})
	require.Equal(t, "DL9UW", contactCall(s), "the run's own order: never ahead of a stronger caller")
	driveTheir(s, 90, []goft8.DecodedMessage{
		dm("7Q5MLV JE1TRF PM95", -12),
		dm("7Q5MLV DL9UW JO41", -3), // DL9UW has not advanced
	})
	require.Equal(t, "DL9UW", contactCall(s), "a contact in progress is not interrupted")
	driveTheir(s, 120, []goft8.DecodedMessage{dm("7Q5MLV DL9UW R-05", -3)})
	require.Len(t, r.completed, 1)
	require.False(t, r.completed[0].AllowDuplicate)

	driveTheir(s, 150, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Equal(t, "JE1TRF", contactCall(s), "unspent: answered directly when it wins")
	require.Nil(t, r.lastStatus().Held)
	driveTheir(s, 180, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF R-10", -12)})
	require.Len(t, r.completed, 2)
	require.True(t, r.completed[1].AllowDuplicate)
}

// B1, B6 — the rescan after a parked contact uses the bypass like the first pick;
// and a contact the rescan picks carries no permission left over from the contact
// it replaced.
func TestHoldIgnore_TheRescanAfterAParkUsesTheBypass(t *testing.T) {
	t.Run("the let-back station is the rescan's pick", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s)
		_, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))
		require.NoError(t, err)
		driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV DL9UW JO41", -8)})
		require.Equal(t, "DL9UW", contactCall(s), "fixture: JE1TRF was not calling")
		require.NoError(t, s.NextAnswerer())

		driveTheir(s, 90, []goft8.DecodedMessage{
			dm("7Q5MLV DL9UW JO41", -8), // stuck
			dm("7Q5MLV JE1TRF PM95", -12),
		})
		require.Equal(t, "JE1TRF", contactCall(s), "the rescan answers the let-back station")
		require.Nil(t, r.lastStatus().Held)
		driveTheir(s, 120, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF R-10", -12)})
		require.Len(t, r.completed, 1)
		require.True(t, r.completed[0].AllowDuplicate)
	})
	t.Run("the rescan's ordinary pick has no permission", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s)
		_, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))
		require.NoError(t, err)
		driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
		require.Equal(t, "JE1TRF", contactCall(s), "fixture: the let-back contact")
		require.NoError(t, s.NextAnswerer())

		driveTheir(s, 90, []goft8.DecodedMessage{
			dm("7Q5MLV JE1TRF PM95", -12), // stuck
			dm("7Q5MLV DL9UW JO41", -8),
		})
		require.Equal(t, "DL9UW", contactCall(s), "fixture: the rescan picks DL9UW")
		driveTheir(s, 120, []goft8.DecodedMessage{dm("7Q5MLV DL9UW R-05", -8)})
		require.Len(t, r.completed, 1)
		require.False(t, r.completed[0].AllowDuplicate,
			"the parked contact's permission must not pass to the next one")
	})
}

// B1, B6 — an auto-work run between contacts uses the bypass too.
func TestHoldIgnore_AnAutoWorkRunUsesTheBypass(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	v := withSession(s)
	workedOnly(s, "W9XYZ")
	autoWorkRun(t, s, "auto_first")
	driveTheir(s, 90, []goft8.DecodedMessage{dm("G0XYZ W9XYZ EM12", -8)})
	ign := ignoreOf(t, r.lastStatus())
	out, err := pressIgnore(s, ign)
	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out)
	require.Equal(t, sessionQuery{"W9XYZ", "20m", "FT8", ""}, v.asked[0])

	driveTheir(s, 120, []goft8.DecodedMessage{dm("G0XYZ W9XYZ EM12", -8)})
	require.NotNil(t, s.caller)
	require.Equal(t, "W9XYZ", contactCall(s), "answered directly")
	driveTheir(s, 150, []goft8.DecodedMessage{dm("G0XYZ W9XYZ R-05", -7)})
	require.Len(t, r.completed, 2, "the seeding contact and this one")
	require.True(t, r.completed[1].AllowDuplicate)

	driveTheir(s, 180, []goft8.DecodedMessage{dm("G0XYZ DL9UW JO41", -9)})
	driveTheir(s, 210, []goft8.DecodedMessage{dm("G0XYZ DL9UW R-05", -9)})
	require.Len(t, r.completed, 3)
	require.False(t, r.completed[2].AllowDuplicate, "the next ordinary contact has none")
}

// B2, D — the bypass is rechecked when it is used: a qualifying contact in the
// session by then voids it, and the station meets the hold as any repeat.
func TestHoldIgnore_TheBypassIsRecheckedWhenUsed(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	v := withSession(s)
	heldCq(t, r, s)
	first := ignoreOf(t, r.lastStatus())
	_, err := pressIgnore(s, first)
	require.NoError(t, err)

	v.holds["JE1TRF"] = true // logged since, by any path, or brought back by Continue
	v.asked = nil
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})

	require.Nil(t, s.caller, "a void bypass answers nobody")
	require.Equal(t, []sessionQuery{{"JE1TRF", "10m", "FT8", ""}}, v.asked, "asked at use, on the run's axis")
	held := r.lastStatus().Held
	require.NotNil(t, held, "held as any repeat")
	require.NotEqual(t, first.HoldID, held.HoldID, "a new hold")
	voided, ok := sink.record(t, "ft8 seq: bypass voided")
	require.True(t, ok, "the voiding is logged")
	requireHoldFields(t, voided, first)
	require.Equal(t, "in_session", voided["basis"])
}

// B2 — the session is asked on the run profile's axis: FT4 is MFSK/FT4.
func TestHoldIgnore_FT4IsAskedAsMfskFt4(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	s.profile = ProfileFT4
	v := withSession(s)
	workedOnly(s, "JE1TRF")
	require.NoError(t, s.StartCallCq("7q5mlv", "kh78", 2700, 28.180, "auto_first", "", time.Unix(0, 0).UTC(), ""))
	driveTheirOn(ProfileFT4, s, 15, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	ign := ignoreOf(t, r.lastStatus())
	require.Equal(t, "MFSK", ign.Mode)
	require.Equal(t, "FT4", ign.Submode)

	_, err := pressIgnore(s, ign)
	require.NoError(t, err)
	require.Equal(t, []sessionQuery{{"JE1TRF", "10m", "MFSK", "FT4"}}, v.asked)
}

// B3 — a recheck whose lookup fails uses the bypass, and says so in the log.
func TestHoldIgnore_ARecheckThatFailsUsesTheBypass(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	v := withSession(s)
	heldCq(t, r, s)
	_, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))
	require.NoError(t, err)

	v.err = errors.New("db away")
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})

	require.NotNil(t, s.caller)
	require.Equal(t, "JE1TRF", contactCall(s), "a lookup never blocks operation")
	rec, ok := sink.record(t, "ft8 seq: bypass used")
	require.True(t, ok)
	require.Equal(t, "lookup_failed", rec["basis"])
}

// B4, B6 — spent once its contact is committed, whether or not the contact
// completes: an exchange that stalls stores nothing, and afterwards the station is
// under the ordinary rules again, held on its next call.
func TestHoldIgnore_TheBypassIsSpentByItsCommit(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	heldCq(t, r, s)
	_, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))
	require.NoError(t, err)
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Equal(t, "JE1TRF", contactCall(s), "fixture: the let-back contact")

	sec := int64(60)
	for s.caller != nil && sec < 600 {
		sec += 30
		driveTheir(s, sec, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)}) // never advances
	}
	require.Nil(t, s.caller, "fixture: the contact stalled at the cap")
	require.Empty(t, r.completed, "an exchange that does not complete stores nothing")

	driveTheir(s, sec+30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Nil(t, s.caller, "spent: not answered directly again")
	require.NotNil(t, r.lastStatus().Held, "held as any repeat")
	require.Equal(t, "JE1TRF", r.lastStatus().Held.Call)
}

// B5, D — the bypass ends with its run.
func TestHoldIgnore_TheBypassEndsWithTheRun(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	withSession(s)
	heldCq(t, r, s)
	ign := ignoreOf(t, r.lastStatus())
	_, err := pressIgnore(s, ign)
	require.NoError(t, err)

	s.Abandon()
	startCq(t, s)
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})

	require.Nil(t, s.caller, "a new run owes the old run's bypass nothing")
	require.NotNil(t, r.lastStatus().Held, "held as any repeat")
	rec, ok := sink.record(t, "ft8 seq: bypass ended with its run")
	require.True(t, ok)
	requireHoldFields(t, rec, ign)
}

// requireHoldFields checks that a bypass's log line names the hold the Ignore was
// pressed on: the call, its axis, the run and the hold (D; codex-334). Two bypasses
// for one station in one run are then told apart by their holds.
func requireHoldFields(t *testing.T, rec map[string]any, ign HoldIgnore) {
	t.Helper()
	require.Equal(t, ign.Call, rec["call"])
	require.Equal(t, ign.Band, rec["band"])
	require.Equal(t, ign.Mode, rec["mode"])
	require.Equal(t, ign.Submode, rec["submode"])
	require.Equal(t, ign.RunID, rec["run_id"])
	require.EqualValues(t, ign.HoldID, rec["hold_id"])
}

// A3 (codex-334) — every contact commit releases the hold, an operator's start of
// any kind included. An idle auto-work run holds W9XYZ, and the operator starts a
// contact with another station. The frame that announces it shows no hold, and the hold's
// Ignore, arriving late, is refused and leaves the contact alone.
func TestHoldIgnore_AnOperatorStartReleasesTheHold(t *testing.T) {
	slot := time.Unix(90, 0).UTC().Format(time.RFC3339)
	now := ourSlotAfter(90)
	starts := []struct {
		name  string
		start func(s *Sequencer) error
	}{
		{"answer a CQ", func(s *Sequencer) error {
			return s.StartQso("G0XYZ", "IO91", "DL9UW", "JO41", slot, 1500, 14.074, now)
		}},
		{"answer a CQ, Field Day", func(s *Sequencer) error {
			return s.StartQsoFd("G0XYZ", "1D", "EMA", "DL9UW", "JO41", -8, slot, 1500, 14.074, now)
		}},
		{"work a caller, Field Day", func(s *Sequencer) error {
			return s.StartWorkCallerFd("G0XYZ", "1D", "EMA", "DL9UW", "JO41", "2A", "DX", -8, slot, 1500, 14.074, now)
		}},
		{"answer a CQ, type 4", func(s *Sequencer) error {
			return s.StartQsoT4("G0XYZ", "PJ4/NA2AA", "", -8, slot, 1500, 14.074, now) // type 4: a compound call
		}},
		{"work a caller, type 4", func(s *Sequencer) error {
			return s.StartWorkCallerT4("G0XYZ", "PJ4/NA2AA", "", -8, slot, 1500, 14.074, now)
		}},
	}
	for _, c := range starts {
		t.Run(c.name, func(t *testing.T) {
			r := &seqRecorder{}
			s := newTestSeq(r)
			v := withSession(s)
			workedOnly(s, "W9XYZ")
			autoWorkRun(t, s, "auto_first")
			driveTheir(s, 90, []goft8.DecodedMessage{dm("G0XYZ W9XYZ EM12", -8)})
			ign := ignoreOf(t, r.lastStatus())
			frames := frameCount(r)

			require.NoError(t, c.start(s))
			r.mu.Lock()
			since := append([]QsoStatus(nil), r.statuses[frames:]...)
			r.mu.Unlock()
			require.NotEmpty(t, since, "fixture: the start announces its contact")
			for i, st := range since {
				require.Nil(t, st.Held, "frame %d from the start shows a hold", i)
			}
			// The type-4 work start sends its only rung, RR73, at once, and is over
			// by now; every other start's contact is live.
			before := s.statusForTest()

			_, err := s.IgnoreHold(ign, clockAt(now))
			require.ErrorIs(t, err, ErrHoldStale)
			require.Empty(t, v.asked, "a refused Ignore decides nothing")
			after := s.statusForTest()
			require.Equal(t, before.Active, after.Active, "the contact is untouched")
			require.Equal(t, before.TheirCall, after.TheirCall)
			require.False(t, after.NextArmed, "and not armed to park")
			require.Equal(t, frames+len(since), frameCount(r), "a refused Ignore publishes nothing")
		})
	}
}

// A3 (codex-334) — a hold past its bound is not there to Ignore, though no slot has
// run its expiry yet. An Ignore after the bound is refused and lets nobody back; the
// hold goes at once. One at the bound is applied.
func TestHoldIgnore_AnIgnorePastTheHoldsBoundIsRefused(t *testing.T) {
	heard := ourSlotAfter(30) // the slot that heard JE1TRF
	t.Run("past the bound", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		v := withSession(s)
		heldCq(t, r, s)
		ign := ignoreOf(t, r.lastStatus())

		_, err := s.IgnoreHold(ign, clockAt(heard.Add(cqAnswererStaleAfter+time.Second)))

		require.ErrorIs(t, err, ErrHoldStale)
		require.Empty(t, v.asked, "nothing is decided")
		require.Nil(t, r.lastStatus().Held, "the expired hold goes, published at once")
		driveTheir(s, staleAfter(30), []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
		require.Nil(t, s.caller, "not let back")
		held := r.lastStatus().Held
		require.NotNil(t, held, "held again as any repeat")
		require.NotEqual(t, ign.HoldID, held.HoldID)
	})
	t.Run("at the bound", func(t *testing.T) {
		r := &seqRecorder{}
		s := newTestSeq(r)
		withSession(s)
		heldCq(t, r, s)

		out, err := s.IgnoreHold(ignoreOf(t, r.lastStatus()), clockAt(heard.Add(cqAnswererStaleAfter)))

		require.NoError(t, err)
		require.Equal(t, IgnoreBypassed, out)
	})
}

// A2, A3 (codex-334) — a Stop meant for an auto-work run that has already given way
// to a Call-CQ run changes nothing. The CQ run keeps its identity and its hold, and
// the hold still answers to its Ignore.
func TestHoldIgnore_AStopForAnEndedAutoWorkRunLeavesTheCqRunAlone(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	autoWorkRun(t, s, "auto_first")
	heldCq(t, r, s) // the operator's Call CQ replaces the auto-work run
	standing := r.lastStatus()
	frames := frameCount(r)

	s.StopAutoWorkRun() // the Auto-work pill's Stop, delivered late

	require.Equal(t, frames, frameCount(r), "nothing to stop: nothing is published")
	after := s.statusForTest()
	require.Equal(t, standing.RunID, after.RunID, "the CQ run keeps its identity")
	require.NotNil(t, after.Held, "and its hold")
	require.Equal(t, standing.Held.HoldID, after.Held.HoldID)
	out, err := pressIgnore(s, ignoreOf(t, standing))
	require.NoError(t, err, "the hold still answers to its Ignore")
	require.Equal(t, IgnoreBypassed, out)
}

// B1, B2 (codex-334) — the bypass is decided when its station wins, after every
// candidate has been read. A contact with JE1TRF that joins the session while a
// weaker caller's logbook read is under way voids JE1TRF's bypass, and the next
// candidate wins.
func TestHoldIgnore_TheBypassIsDecidedWhenItsStationWins(t *testing.T) {
	sink, log := newLogSink()
	r := &seqRecorder{}
	s := newTestSeqLogged(r, log)
	v := withSession(s)
	s.workedBefore = func(_ context.Context, _ int64, call, _, _, _ string) (bool, error) {
		if call == "DL9UW" {
			v.holds["JE1TRF"] = true // a contact with JE1TRF joins the session meanwhile
		}
		return call == "JE1TRF", nil
	}
	require.NoError(t, s.StartCallCq("7q5mlv", "kh78", 2700, 28.074, "auto_strongest", "", time.Unix(0, 0).UTC(), ""))
	driveTheir(s, 30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	first := ignoreOf(t, r.lastStatus())
	out, err := pressIgnore(s, first)
	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out, "fixture: let back")

	driveTheir(s, 60, []goft8.DecodedMessage{
		dm("7Q5MLV JE1TRF PM95", -3), // the strongest, and read first
		dm("7Q5MLV DL9UW JO41", -12),
	})

	require.Equal(t, "DL9UW", contactCall(s), "the void bypass answers nobody; the next candidate wins")
	voided, ok := sink.record(t, "ft8 seq: bypass voided")
	require.True(t, ok, "decided when JE1TRF won, after DL9UW was read")
	requireHoldFields(t, voided, first)
	_, used := sink.record(t, "ft8 seq: bypass used")
	require.False(t, used)
}

// B1, B2 (codex-334) — a scan another caller wins neither rechecks nor voids the
// bypass. JE1TRF's match in the session, there when DL9UW won, is put out of scope
// by New before JE1TRF wins, and JE1TRF is answered directly then.
func TestHoldIgnore_AScanAnotherWinsLeavesTheBypassUndecided(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	v := withSession(s)
	workedOnly(s, "JE1TRF")
	require.NoError(t, s.StartCallCq("7q5mlv", "kh78", 2700, 28.074, "auto_strongest", "", time.Unix(0, 0).UTC(), ""))
	driveTheir(s, 30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	_, err := pressIgnore(s, ignoreOf(t, r.lastStatus()))
	require.NoError(t, err)

	v.holds["JE1TRF"] = true // in the session, for now
	v.asked = nil
	driveTheir(s, 60, []goft8.DecodedMessage{
		dm("7Q5MLV JE1TRF PM95", -12),
		dm("7Q5MLV DL9UW JO41", -3), // stronger
	})
	require.Equal(t, "DL9UW", contactCall(s), "fixture: the stronger caller wins")
	require.Empty(t, v.asked, "the bypass of a station that did not win is not decided")
	driveTheir(s, 90, []goft8.DecodedMessage{dm("7Q5MLV DL9UW R-05", -3)})
	require.Len(t, r.completed, 1, "fixture: DL9UW's contact completes")

	v.holds["JE1TRF"] = false // New: the match is out of scope
	driveTheir(s, 120, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	require.Equal(t, "JE1TRF", contactCall(s), "the bypass stood: answered directly")
	require.Nil(t, r.lastStatus().Held)
}

// B6 (codex-334) — an auto-work commit's permission is its pick's bypass and nothing
// else. A permission an operator start staged, pending when the run commits, does
// not reach the run's contact; that start is then refused, a contact being live.
func TestHoldIgnore_AnAutoWorkCommitTakesNoStagedPermission(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	autoWorkRun(t, s, "auto_first")
	s.setPendingAllowDuplicate(true) // staged by an operator start not yet begun

	driveTheir(s, 90, []goft8.DecodedMessage{dm("G0XYZ DL9UW JO41", -8)})
	require.Equal(t, "DL9UW", contactCall(s), "fixture: the run commits DL9UW")
	require.ErrorIs(t, s.StartWorkCaller("G0XYZ", "K1ABC", "FN42", -12,
		time.Unix(90, 0).UTC().Format(time.RFC3339), 1500, 14.074, ourSlotAfter(90)), ErrQsoInProgress,
		"the start that staged it is refused")
	driveTheir(s, 120, []goft8.DecodedMessage{dm("G0XYZ DL9UW R-05", -7)})
	require.Len(t, r.completed, 2, "the seeding contact and DL9UW's")
	require.False(t, r.completed[1].AllowDuplicate, "the staged permission is not the run contact's")
}

// A4, B2 (codex-334) — the session asked is the one held by the app lifetime that
// operates FT8, the session its Session panel shows. The service gives the read that
// lifetime as it stands at each read: none once it is retired, and the replacement's
// once that is published.
func TestHoldIgnore_TheSessionIsReadForTheLifetimeThatOperates(t *testing.T) {
	s := newOwnedService(t, lifeA)
	var asked []string
	s.SetSessionQso(func(_ context.Context, lifetime, _, _, _, _ string) (bool, error) {
		asked = append(asked, lifetime)
		return false, nil
	})
	read := func() {
		s.seq.mu.Lock()
		defer s.seq.mu.Unlock()
		_, _, _ = s.seq.sessionHoldsLocked("JE1TRF", "10m", "FT8", "")
	}

	read()
	s.RetireOperating()
	read()
	s.PublishOperating(lifeB)
	read()

	require.Equal(t, []string{lifeA, "", lifeB}, asked)
}

// heldSince reports whether a frame published from index from on shows call held,
// under a hold other than notID.
func heldSince(r *seqRecorder, from int, call string, notID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, st := range r.statuses[from:] {
		if st.Held != nil && st.Held.Call == call && st.Held.HoldID != notID {
			return true
		}
	}
	return false
}

// letBackRun is a Call-CQ run in which JE1TRF, worked before, was held, Ignored and
// let back. The logbook answers yes for JE1TRF and the calls in worked, and fails
// every read once down is set; asked records whom it was asked about, and log what
// the run wrote.
type letBackRun struct {
	r     *seqRecorder
	log   *logSink
	s     *Sequencer
	v     *sessionView
	first HoldIgnore
	down  bool
	asked []string
}

func letBack(t *testing.T, mode string, worked ...string) *letBackRun {
	t.Helper()
	run := &letBackRun{r: &seqRecorder{}}
	var log logging.Logger
	run.log, log = newLogSink()
	run.s = newTestSeqLogged(run.r, log)
	run.v = withSession(run.s)
	run.s.workedBefore = func(_ context.Context, _ int64, call, _, _, _ string) (bool, error) {
		run.asked = append(run.asked, call)
		if run.down {
			return false, errors.New("logbook away")
		}
		return call == "JE1TRF" || slices.Contains(worked, call), nil
	}
	require.NoError(t, run.s.StartCallCq("7q5mlv", "kh78", 2700, 28.074, mode, "", time.Unix(0, 0).UTC(), ""))
	driveTheir(run.s, 30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	run.first = ignoreOf(t, run.r.lastStatus())
	out, err := pressIgnore(run.s, run.first)
	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out, "fixture: let back")
	return run
}

// B2, B3 (codex-335, codex-337) — a recheck that finds the station in the session
// makes it a repeat on that answer. The logbook is not asked again, so a logbook
// read that fails cannot overturn it (B3 is a recheck that fails, not this): the
// station gets no contact. It is held, or skipped while another station's hold
// stands, and another caller can win. JE1TRF calls with two grids in the slot: two
// payloads, which the decoder does not merge. The verdict holds for the second
// decode too, and a second decode of the station just held is not logged as
// skipped for another station's hold.
func TestHoldIgnore_AVoidBypassIsHeldOnTheSessionsAnswer(t *testing.T) {
	twice := func(other ...goft8.DecodedMessage) []goft8.DecodedMessage {
		return append([]goft8.DecodedMessage{
			dm("7Q5MLV JE1TRF PM95", -3), // first heard and strongest: the run's winner
			dm("7Q5MLV JE1TRF PM96", -5), // the same caller, another grid
		}, other...)
	}
	for _, mode := range []string{"auto_first", "auto_strongest"} {
		t.Run(mode+": another caller wins", func(t *testing.T) {
			run := letBack(t, mode)
			run.v.holds["JE1TRF"] = true // the recheck finds JE1TRF in the session
			run.down, run.asked = true, nil
			from := frameCount(run.r)

			driveTheir(run.s, 60, twice(dm("7Q5MLV DL9UW JO41", -12)))

			require.Equal(t, "DL9UW", contactCall(run.s), "JE1TRF gets no contact; the next caller wins")
			require.True(t, heldSince(run.r, from, "JE1TRF", run.first.HoldID),
				"JE1TRF is held again, on the session's answer")
			require.NotContains(t, run.asked, "JE1TRF", "the logbook is not asked again")
			require.False(t, run.log.skippedForAnother(t, "JE1TRF"),
				"JE1TRF's own hold is not another station's")
		})
		t.Run(mode+": another station's hold stands", func(t *testing.T) {
			run := letBack(t, mode, "G4ABC")
			driveTheir(run.s, 60, []goft8.DecodedMessage{dm("7Q5MLV G4ABC IO91", -10)})
			other := run.r.lastStatus().Held
			require.NotNil(t, other, "fixture: G4ABC is held")
			require.Equal(t, "G4ABC", other.Call, "fixture: G4ABC is held")
			run.v.holds["JE1TRF"] = true
			run.down, run.asked = true, nil

			driveTheir(run.s, 90, twice(dm("7Q5MLV G4ABC IO91", -10)))

			require.Equal(t, "", contactCall(run.s), "JE1TRF gets no contact")
			held := run.s.statusForTest().Held
			require.NotNil(t, held)
			require.Equal(t, other.HoldID, held.HoldID, "G4ABC's hold stands; JE1TRF is skipped")
			require.NotContains(t, run.asked, "JE1TRF", "the logbook is not asked again")
		})
	}
}

// skippedForAnother reports whether the log names call skipped while another
// station's hold stands.
func (l *logSink) skippedForAnother(t *testing.T, call string) bool {
	t.Helper()
	require.NoError(t, l.w.Flush())
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if strings.Contains(line, `"repeat_while_another_held"`) && strings.Contains(line, `"`+call+`"`) {
			return true
		}
	}
	return false
}

// A4, B2 (codex-335) — a retirement does not hand the outgoing run an empty lifetime.
// Until that run can no longer commit (disarmed and abandoned), its rechecks read the
// outgoing lifetime's session, which still holds the open session then: a bypass that
// session voids is not used. A transmission in flight holds the retirement at its
// wait, and the slot is driven then.
func TestHoldIgnore_RetirementKeepsTheOutgoingSessionUntilTheRunEnds(t *testing.T) {
	svc := newOwnedService(t, lifeA)
	seq := svc.seq
	r := &seqRecorder{} // the frames, as the service publishes them
	publish := seq.publish
	seq.publish = func(st QsoStatus) { r.publish(st); publish(st) }
	inSession := false
	var asked []string
	svc.SetSessionQso(func(_ context.Context, lifetime, call, _, _, _ string) (bool, error) {
		asked = append(asked, lifetime)
		return inSession && lifetime == lifeA && call == "JE1TRF", nil
	})
	workedOnly(seq, "JE1TRF")
	require.NoError(t, svc.OperatingAs(lifeA).ArmTx(true), "fixture: a run transmits only armed")
	require.NoError(t, seq.StartCallCq("7q5mlv", "kh78", 2700, 28.074, "auto_first", "", time.Unix(0, 0).UTC(), ""))
	driveTheir(seq, 30, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	first := ignoreOf(t, seq.statusForTest())
	out, err := pressIgnore(seq, first)
	require.NoError(t, err)
	require.Equal(t, IgnoreBypassed, out, "fixture: let back")
	inSession = true // a contact with JE1TRF joins lifeA's session

	// A transmission in flight: the retirement disarms, then waits for it.
	svc.txWg.Add(1)
	retired := make(chan struct{})
	go func() { svc.RetireOperating(); close(retired) }()
	require.Eventually(t, func() bool { return !svc.armedNow() }, 5*time.Second, time.Millisecond,
		"fixture: the retirement reaches its wait")
	asked = nil
	from := frameCount(r)
	driveTheir(seq, 60, []goft8.DecodedMessage{dm("7Q5MLV JE1TRF PM95", -12)})
	svc.txWg.Done()
	<-retired

	require.Equal(t, []string{lifeA}, asked, "the recheck reads the outgoing lifetime's session")
	require.True(t, heldSince(r, from, "JE1TRF", first.HoldID), "the bypass is void: JE1TRF meets the hold")
	r.mu.Lock()
	since := append([]QsoStatus(nil), r.statuses[from:]...)
	r.mu.Unlock()
	for _, st := range since {
		require.NotEqual(t, "JE1TRF", st.TheirCall, "and is not answered")
	}
	require.Equal(t, "", svc.operatingNow(), "once the run is over, no lifetime's session is read")
}

// A3 (codex-335) — an Ignore is matched against the standing hold before anything
// else. A stale one (here a replay of an Ignore already decided) changes nothing,
// even when the hold standing is past its bound: that hold is the next slot's to let
// go, and no frame follows the refusal.
func TestHoldIgnore_AStaleIgnoreLeavesAnOverdueHoldToItsSlot(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	heldCq(t, r, s, "G4ABC")
	replay := ignoreOf(t, r.lastStatus())
	_, err := pressIgnore(s, replay)
	require.NoError(t, err, "fixture: JE1TRF let back")
	driveTheir(s, 60, []goft8.DecodedMessage{dm("7Q5MLV G4ABC IO91", -10)})
	standing := r.lastStatus().Held
	require.NotNil(t, standing, "fixture: G4ABC is held")
	frames := frameCount(r)

	_, err = s.IgnoreHold(replay, clockAt(ourSlotAfter(60).Add(cqAnswererStaleAfter+time.Second)))

	require.ErrorIs(t, err, ErrHoldStale)
	require.Equal(t, frames, frameCount(r), "nothing is published")
	held := s.statusForTest().Held
	require.NotNil(t, held, "G4ABC's hold is left to the slot")
	require.Equal(t, standing.HoldID, held.HoldID)
}

// A3 (codex-335) — the Ignore's moment is read once the sequencer's lock is held, so
// an Ignore that waited behind a slot is judged at the time it is decided, not the
// time it arrived.
func TestHoldIgnore_TheMomentIsReadUnderTheLock(t *testing.T) {
	r := &seqRecorder{}
	s := newTestSeq(r)
	withSession(s)
	heldCq(t, r, s)
	ign := ignoreOf(t, r.lastStatus())
	reads := 0
	_, err := s.IgnoreHold(ign, func() time.Time {
		reads++
		if s.mu.TryLock() {
			s.mu.Unlock()
			t.Error("the moment was read before the sequencer's lock was held")
		}
		return ourSlotAfter(30).Add(time.Second)
	})
	require.NoError(t, err)
	require.Equal(t, 1, reads, "read once")
}

// The held-frame probe (codex-334). An Ignore names the run and the hold, and the page
// drops a frame that shows a hold it could not name. So every frame that shows a hold
// must name a run and a positive hold. Probed in the test publishers a test hands a
// sequencer it builds (seqRecorder.publish, which newTestSeq's wrapper also calls,
// and the lock probe: codex-335). A sequencer a Service builds publishes to the hub
// and is not probed. Collected, attributed to the driving test, and reported by
// TestMain, as the contact probe is.
var heldViolations = struct {
	sync.Mutex
	seen map[string]int
}{seen: map[string]int{}}

func probeHeld(st QsoStatus) {
	if st.Held == nil || (st.RunID != "" && st.Held.HoldID > 0) {
		return
	}
	msg := fmt.Sprintf("%s: a frame shows the hold of %s (hold %d) in run %q",
		drivingTest(), st.Held.Call, st.Held.HoldID, st.RunID)
	heldViolations.Lock()
	heldViolations.seen[msg]++
	heldViolations.Unlock()
}

// heldViolationReport is TestMain's summary; empty when every hold named its run.
func heldViolationReport() []string {
	heldViolations.Lock()
	defer heldViolations.Unlock()
	out := make([]string, 0, len(heldViolations.seen))
	for k, n := range heldViolations.seen {
		out = append(out, fmt.Sprintf("%s  x%d", k, n))
	}
	return out
}
